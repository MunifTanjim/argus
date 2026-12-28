package node

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/adapter"
	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/config"
	"github.com/MunifTanjim/argus/internal/mux"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/rex"
	"github.com/MunifTanjim/argus/internal/rexmux"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/tmux"
)

func serversOf(d *Node) []string {
	var out []string
	for s := range d.clients {
		out = append(out, string(s))
	}
	sort.Strings(out)
	return out
}

func TestNewWithMuxServers(t *testing.T) {
	// The private Rex server is scanned with or without the rex CLI.
	withRexArgus := func(s ...string) []string {
		s = append(s, "rex-argus")
		sort.Strings(s)
		return s
	}
	tmuxRex := []config.MuxKind{config.MuxTmux, config.MuxRex}
	cases := []struct {
		name  string
		cfg   config.MuxConfig
		want  []string
		spawn session.TmuxServer
	}{
		{"defaults", config.MuxConfig{Discover: tmuxRex, Spawn: config.MuxTmux, Terminal: config.MuxTmux}, withRexArgus("argus", "default", "rex"), session.TmuxServerArgus},
		{"tmux only", config.MuxConfig{Discover: []config.MuxKind{config.MuxTmux}}, []string{"argus", "default"}, session.TmuxServerArgus},
		// The private server of spawn and terminal is scanned without discovery.
		{"no discovery", config.MuxConfig{}, []string{"argus"}, session.TmuxServerArgus},
		{"rex spawn only", config.MuxConfig{Spawn: config.MuxRex}, withRexArgus("argus"), session.TmuxServerRexArgus},
		{"rex everywhere", config.MuxConfig{Discover: []config.MuxKind{config.MuxRex}, Spawn: config.MuxRex, Terminal: config.MuxRex}, withRexArgus("rex"), session.TmuxServerRexArgus},
	}
	for _, c := range cases {
		d := NewWithMux(c.cfg, config.RexConfig{})
		if got := serversOf(d); strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("%s: servers %v, want %v", c.name, got, c.want)
		}
		if d.spawnServer != c.spawn {
			t.Errorf("%s: spawn server %q, want %q", c.name, d.spawnServer, c.spawn)
		}
	}
}

func TestNewWithMuxTerminalOnRex(t *testing.T) {
	d := NewWithMux(config.MuxConfig{Terminal: config.MuxRex}, config.RexConfig{})
	if d.terminalServer != session.TmuxServerRexArgus {
		t.Fatalf("terminal server %q, want %q", d.terminalServer, session.TmuxServerRexArgus)
	}
	if _, ok := d.clients[session.TmuxServerRexArgus]; !ok {
		t.Fatalf("servers %v, want rex-argus", serversOf(d))
	}
	// With the rex CLI, the private server can start, so terminals are on
	// even with no server that runs.
	if rexmux.FindBinary("") != "" && !d.caps.Terminal {
		t.Fatal("caps.Terminal: got false with mux.terminal rex and a rex CLI")
	}
}

// privateRex starts a private Rex server in a new directory for the test.
func privateRex(t *testing.T) *rexmux.Mux {
	t.Helper()
	if testing.Short() {
		t.Skip("starts a Rex server")
	}
	bin := rexmux.FindBinary("")
	if bin == "" {
		t.Skip("no rex binary")
	}
	dir := shortTempDir(t, "argus-node-rex-")
	sock := filepath.Join(dir, "rex.sock")
	m := rexmux.New(rexmux.Options{
		Socket:        sock,
		Start:         func(ctx context.Context) error { return rexmux.StartPrivate(ctx, bin, dir) },
		Env:           map[string]string{"REX_SERVER": "unix://" + sock},
		Private:       true,
		TerminalState: filepath.Join(t.TempDir(), "rex-terminals.json"),
	})
	t.Cleanup(func() {
		m.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if c, err := rex.Dial(ctx, sock, "argus-test"); err == nil {
			_ = c.Call(ctx, "server.stop", nil, nil)
			_ = c.Close()
		}
	})
	return m
}

// shortTempDir returns a new directory under /tmp that the test removes at
// the end. macOS limits a socket path to 104 bytes, and t.TempDir is too long
// there.
func shortTempDir(t *testing.T, prefix string) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", prefix)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestLaunchPaneOnRex(t *testing.T) {
	m := privateRex(t)
	d := newNodeWith(map[session.TmuxServer]mux.Mux{session.TmuxServerRexArgus: m}, muxChoice{spawn: session.TmuxServerRexArgus})
	t.Cleanup(d.bg.Stop)
	if !d.caps.SpawnSession {
		t.Fatal("caps.SpawnSession: got false for a private Rex server")
	}
	ctx := context.Background()
	pane, err := d.launchPane(ctx, "", "sh", []string{"-c", "exec cat"}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(pane, session.RexBlockPrefix) {
		t.Fatalf("launchPane: got pane %q, want a Rex block", pane)
	}
	panes, err := m.ListPanes(ctx)
	if err != nil || len(panes) != 1 || panes[0].PaneID != pane {
		t.Fatalf("ListPanes: got (%+v, %v), want the launched block", panes, err)
	}
	if err := m.KillPane(ctx, pane); err != nil {
		t.Fatal(err)
	}
}

// capsAdapter attaches images and, when headless, resumes its sessions in a
// viewer pane.
type capsAdapter struct {
	*fakeImagePrompter
	headless bool
}

func (a capsAdapter) IsHeadless() bool { return a.headless }

func (a capsAdapter) ResumeCommand(string) (string, []string, bool) { return "sh", nil, true }

// TestRexSessionCaps checks that a session offers the terminal and image
// attach only when its mux has them: tmux has both, Rex has the terminal only.
func TestRexSessionCaps(t *testing.T) {
	d := newNode(map[session.TmuxServer]mux.Mux{
		session.TmuxServerDefault: tmux.New("caps-test"),
		session.TmuxServerRex:     rexmux.New(rexmux.Options{}),
	})
	d.adapters["claude"] = capsAdapter{fakeImagePrompter: &fakeImagePrompter{canAttach: true}}
	d.reg.ReconcileSessions("claude", []registry.DiscoveredSession{
		{HasPane: true, Server: session.TmuxServerDefault, PaneID: "%1", AgentSessionID: "t1", Frontend: session.FrontendTmux},
		{HasPane: true, Server: session.TmuxServerRex, PaneID: "block:1", AgentSessionID: "r1", Frontend: session.FrontendRex},
	})
	for _, s := range d.reg.Snapshot() {
		s = d.withCaps(s)
		wantImage := s.Tmux.Server == session.TmuxServerDefault
		if !s.CanOpenTerminal || s.CanAttachImage != wantImage {
			t.Errorf("%s on %s: CanOpenTerminal=%v CanAttachImage=%v, want true and %v", s.AgentSessionID, s.Tmux.Server, s.CanOpenTerminal, s.CanAttachImage, wantImage)
		}
	}
}

func TestRexSessionCanOpenTerminal(t *testing.T) {
	d := newNode(map[session.TmuxServer]mux.Mux{
		session.TmuxServerRex:      rexmux.New(rexmux.Options{}),
		session.TmuxServerRexArgus: rexmux.New(rexmux.Options{}),
	})
	for _, server := range []session.TmuxServer{session.TmuxServerRex, session.TmuxServerRexArgus} {
		s := session.Session{Tmux: session.TmuxLocation{Server: server, PaneID: "block:1"}}
		if !d.canOpenTerminal(s) {
			t.Errorf("%s: canOpenTerminal = false, want true", server)
		}
	}
	s := session.Session{Tmux: session.TmuxLocation{Server: session.TmuxServerDefault, PaneID: "%1"}}
	if d.canOpenTerminal(s) {
		t.Error("server without a client: canOpenTerminal = true, want false")
	}
}

// TestViewerOnSpawnServer checks that a headless session offers a viewer
// terminal when the spawn server can show the viewer: tmux with its mirror,
// or Rex with the attach helper.
func TestViewerOnSpawnServer(t *testing.T) {
	for _, spawn := range []session.TmuxServer{session.TmuxServerArgus, session.TmuxServerRexArgus} {
		d := newNodeWith(map[session.TmuxServer]mux.Mux{
			session.TmuxServerArgus:    tmux.New("caps-argus"),
			session.TmuxServerRexArgus: rexmux.New(rexmux.Options{}),
		}, muxChoice{spawn: spawn})
		d.caps.SpawnSession = true
		d.adapters["claude"] = capsAdapter{fakeImagePrompter: &fakeImagePrompter{}, headless: true}
		s := session.Session{Agent: "claude", AgentSessionID: "h1", Cwd: t.TempDir()}
		if !d.canOpenTerminal(s) {
			t.Errorf("spawn on %s: canOpenTerminal = false, want true", spawn)
		}
	}
}

func TestOpenCodeViewerOnRexSpawn(t *testing.T) {
	d := newNodeWith(map[session.TmuxServer]mux.Mux{
		session.TmuxServerRexArgus: rexmux.New(rexmux.Options{}),
	}, muxChoice{spawn: session.TmuxServerRexArgus})
	d.caps.SpawnSession = true
	d.adapters["opencode"] = capsAdapter{fakeImagePrompter: &fakeImagePrompter{}, headless: true}
	s := session.Session{Agent: "opencode", AgentSessionID: "o1", Cwd: t.TempDir()}
	if !d.canSpawnViewer(s) {
		t.Fatal("canSpawnViewer = false on a Rex spawn server, want true")
	}
}

// buildArgus builds the argus binary once per test run, for the Rex live
// terminal, which runs `argus rex attach`. TestMain removes config.DataDir.
var buildArgus = sync.OnceValues(func() (string, error) {
	bin := filepath.Join(config.DataDir, "bin", "argus")
	out, err := exec.Command("go", "build", "-o", bin, "../../cmd/argus").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("go build: %v\n%s", err, out)
	}
	return bin, nil
})

// rexTerm is a live terminal t1, open on a block of a private Rex server that
// runs script.
type rexTerm struct {
	m    *rexmux.Mux
	d    *Node
	n    *recordingNotifier
	nctx context.Context
	bin  string
	pane string
	seen strings.Builder
}

func openRexTerm(t *testing.T, script string) *rexTerm {
	t.Helper()
	m := privateRex(t)
	bin, err := buildArgus()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(rexmux.SetExecutableForTest(bin))
	d := newNodeWith(map[session.TmuxServer]mux.Mux{session.TmuxServerRexArgus: m}, muxChoice{spawn: session.TmuxServerRexArgus})
	t.Cleanup(d.bg.Stop)
	ctx := context.Background()
	pane, err := d.launchPane(ctx, "", "sh", []string{"-c", script}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.KillPane(context.Background(), pane) })
	sessionID := seedSession(t, d, session.TmuxLocation{Server: session.TmuxServerRexArgus, PaneID: pane})

	n := newRecordingNotifier()
	nctx := api.WithNotifier(ctx, n)
	if _, err := d.handleTerminalOpen(nctx, mustJSON(api.TerminalOpenParams{TermID: "t1", SessionID: sessionID, Cols: 80, Rows: 24})); err != nil {
		t.Fatal(err)
	}
	return &rexTerm{m: m, d: d, n: n, nctx: nctx, bin: bin, pane: pane}
}

// waitOutput waits for want in the output since the last reset of seen.
func (r *rexTerm) waitOutput(t *testing.T, want string) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for !strings.Contains(r.seen.String(), want) {
		select {
		case o := <-r.n.outputs:
			r.seen.Write(o.Data)
		case <-deadline:
			t.Fatalf("no %q in the output %q", want, r.seen.String())
		}
	}
}

func (r *rexTerm) input(t *testing.T, data string) {
	t.Helper()
	if _, err := r.d.handleTerminalInput(r.nctx, mustJSON(api.TerminalInputParams{TermID: "t1", Data: []byte(data)})); err != nil {
		t.Fatal(err)
	}
}

func TestTerminalOpenOnRex(t *testing.T) {
	r := openRexTerm(t, "printf ready; cat")
	r.waitOutput(t, "ready")
	r.seen.Reset()
	r.input(t, "x\r")
	r.waitOutput(t, "x")
	if !helperRuns(t, r.bin, r.pane) {
		t.Fatal("no argus rex attach runs for the open terminal")
	}
	if _, err := r.d.handleTerminalClose(r.nctx, mustJSON(api.TerminalCloseParams{TermID: "t1"})); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return !helperRuns(t, r.bin, r.pane) })
	panes, err := r.m.ListPanes(context.Background())
	if err != nil || len(panes) != 1 || panes[0].PaneID != r.pane || panes[0].Dead {
		t.Fatalf("ListPanes after close: got (%+v, %v), want the block running", panes, err)
	}
}

// helperRuns reports whether an `argus rex attach` of bin for pane runs.
func helperRuns(t *testing.T, bin, pane string) bool {
	t.Helper()
	out, err := exec.Command("ps", "-axo", "stat=,command=").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		stat, cmd, _ := strings.Cut(strings.TrimSpace(line), " ")
		if !strings.HasPrefix(stat, "Z") && strings.Contains(cmd, bin+" rex attach") && strings.HasSuffix(cmd, "--block "+pane) {
			return true
		}
	}
	return false
}

// rexViewerDiscoverer reports the headless session h1 of agent claude, with
// the running block of m as its viewer pane. With no running block, it reports
// the stale pane, as a scan that has not seen the block close yet.
type rexViewerDiscoverer struct {
	reg *registry.Registry
	m   *rexmux.Mux
	cwd string

	mu    sync.Mutex
	stale string
}

func (f *rexViewerDiscoverer) setStale(pane string) {
	f.mu.Lock()
	f.stale = pane
	f.mu.Unlock()
}

func (f *rexViewerDiscoverer) ScanOnce(ctx context.Context) error {
	panes, err := f.m.ListPanes(ctx)
	if err != nil {
		return err
	}
	f.mu.Lock()
	pane := f.stale
	f.mu.Unlock()
	for _, p := range panes {
		if !p.Dead {
			pane = p.PaneID
			break
		}
	}
	found := registry.DiscoveredSession{AgentSessionID: "h1", Cwd: f.cwd}
	if pane != "" {
		found.HasPane, found.Server, found.PaneID, found.Frontend = true, session.TmuxServerRexArgus, pane, session.FrontendRex
	}
	f.reg.ReconcileSessions("claude", []registry.DiscoveredSession{found})
	return nil
}

// TestTerminalOpenOnRexRespawnsViewer checks that an open whose viewer block
// was closed out of band spawns a new viewer and shows it.
func TestTerminalOpenOnRexRespawnsViewer(t *testing.T) {
	m := privateRex(t)
	bin, err := buildArgus()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(rexmux.SetExecutableForTest(bin))
	d := newNodeWith(map[session.TmuxServer]mux.Mux{session.TmuxServerRexArgus: m}, muxChoice{spawn: session.TmuxServerRexArgus})
	t.Cleanup(d.bg.Stop)
	d.adapters["claude"] = capsAdapter{fakeImagePrompter: &fakeImagePrompter{}, headless: true}
	cwd := t.TempDir()
	disc := &rexViewerDiscoverer{reg: d.reg, m: m, cwd: cwd}
	d.discs = []adapter.Discoverer{disc}
	ctx := context.Background()
	old, err := d.launchPane(ctx, "", "sh", nil, cwd)
	if err != nil {
		t.Fatal(err)
	}
	disc.setStale(old)
	d.scan(ctx)
	s, ok := d.reg.FindByAgentSession("claude", "h1")
	if !ok || s.Tmux.PaneID != old {
		t.Fatalf("session h1: got (%+v, %v), want pane %s", s.Tmux, ok, old)
	}
	if err := m.KillPane(ctx, old); err != nil {
		t.Fatal(err)
	}

	n := newRecordingNotifier()
	nctx := api.WithNotifier(ctx, n)
	if _, err := d.handleTerminalOpen(nctx, mustJSON(api.TerminalOpenParams{TermID: "t1", SessionID: s.ID, Cols: 80, Rows: 24})); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.handleTerminalClose(nctx, mustJSON(api.TerminalCloseParams{TermID: "t1"})) })
	s2, _ := d.reg.FindByAgentSession("claude", "h1")
	if s2.Tmux.PaneID == "" || s2.Tmux.PaneID == old {
		t.Fatalf("viewer pane after open: got %q, want a new block", s2.Tmux.PaneID)
	}
	t.Cleanup(func() { _ = m.KillPane(context.Background(), s2.Tmux.PaneID) })
	waitFor(t, func() bool { return helperRuns(t, bin, s2.Tmux.PaneID) })
}

func TestAgentKeyShapedRejectsPanes(t *testing.T) {
	for key, want := range map[string]bool{
		"claude:abc":        true,
		"argus:%3":          false,
		"rex-argus:block:1": false,
		"rex:block:1":       false,
	} {
		if got := agentKeyShaped(key); got != want {
			t.Errorf("agentKeyShaped(%q) = %v, want %v", key, got, want)
		}
	}
}

func TestScanFailingLogsOnce(t *testing.T) {
	d := &Node{}
	steps := []struct{ failed, again bool }{{true, false}, {true, true}, {false, false}, {true, false}}
	for i, s := range steps {
		if got := d.scanFailing(0, s.failed); got != s.again {
			t.Fatalf("step %d: again = %v, want %v", i, got, s.again)
		}
	}
	if d.scanFailing(1, true) {
		t.Fatal("another discoverer: again = true on its first failure")
	}
}

// TestTerminalOpenOnRexBlockEnds checks the open path end to end: the helper
// runs for the block, and when the block ends, the viewer gets
// terminal.exited.
func TestTerminalOpenOnRexBlockEnds(t *testing.T) {
	r := openRexTerm(t, "printf ready; read x; exit 3")
	r.waitOutput(t, "ready")
	if !helperRuns(t, r.bin, r.pane) {
		t.Fatal("no argus rex attach runs for the open terminal")
	}
	r.input(t, "q\r")
	if !waitExited(r.n, "t1", 10*time.Second) {
		t.Fatal("no terminal.exited after the block ended")
	}
	waitFor(t, func() bool { return !helperRuns(t, r.bin, r.pane) })
}

// TestModKeysToRexBlock checks that /claude/keys from an agent in a block on
// the private Rex server types into that block.
func TestModKeysToRexBlock(t *testing.T) {
	m := privateRex(t)
	d := newNodeWith(map[session.TmuxServer]mux.Mux{session.TmuxServerRexArgus: m}, muxChoice{spawn: session.TmuxServerRexArgus})
	t.Cleanup(d.bg.Stop)
	ctx := context.Background()
	pane, err := d.launchPane(ctx, "", "sh", []string{"-c", "exec cat"}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.KillPane(context.Background(), pane) })
	d.paneOf = func(context.Context, int) (session.TmuxServer, string, error) {
		return session.TmuxServerRexArgus, pane, nil
	}
	fromPID := context.WithValue(ctx, hookPeerKey{}, 42)
	for _, body := range []string{`{"text":"bash-mode"}`, `{"keys":["Enter"]}`} {
		if code, text := postModKeys(fromPID, d, body); code != http.StatusNoContent {
			t.Fatalf("%s: status %d (%s), want 204", body, code, text)
		}
	}
	// cat echoes the line once the Enter ends it: the text, then the keys,
	// reached the block.
	waitFor(t, func() bool {
		s, err := m.CapturePane(ctx, pane, mux.CaptureOpts{})
		return err == nil && strings.Count(s, "bash-mode") == 2
	})
}

// openRexTerminal opens the terminal id of d as the live terminal t1, with
// clientPane.
func openRexTerminal(t *testing.T, d *Node, id, clientPane string) (*rexTerm, error) {
	t.Helper()
	n := newRecordingNotifier()
	nctx := api.WithNotifier(context.Background(), n)
	_, err := d.handleTerminalOpen(nctx, mustJSON(api.TerminalOpenParams{TermID: "t1", TerminalID: id, ClientPane: clientPane, Cols: 80, Rows: 24}))
	if err == nil {
		t.Cleanup(func() { _, _ = d.handleTerminalClose(nctx, mustJSON(api.TerminalCloseParams{TermID: "t1"})) })
	}
	return &rexTerm{d: d, n: n, nctx: nctx}, err
}

// openReadyRexTerminal opens the terminal id of d as the live terminal t1, and
// waits until its shell answers.
func openReadyRexTerminal(t *testing.T, d *Node, id string) *rexTerm {
	t.Helper()
	r, err := openRexTerminal(t, d, id, "")
	if err != nil {
		t.Fatalf("terminal.open: %v", err)
	}
	r.input(t, "echo ready\r")
	r.waitOutput(t, "ready")
	return r
}

func TestRexTerminalOpen(t *testing.T) {
	d := rexTerminalNode(t)
	a := createTerminal(t, d)
	r, err := openRexTerminal(t, d, a.ID, "")
	if err != nil {
		t.Fatalf("terminal.open: %v", err)
	}
	r.input(t, "echo hi-rex\r")
	r.waitOutput(t, "hi-rex")
	if got := listTerminals(t, d); len(got) != 1 || !got[0].Attached {
		t.Fatalf("list while open = %+v, want %s attached", got, a.ID)
	}
	if _, err := d.handleTerminalClose(r.nctx, mustJSON(api.TerminalCloseParams{TermID: "t1"})); err != nil {
		t.Fatal(err)
	}
	if got := listTerminals(t, d); len(got) != 1 || got[0].Attached {
		t.Fatalf("list after close = %+v, want %s not attached", got, a.ID)
	}
}

func TestRexTerminalOpenEndsWhenTheShellExits(t *testing.T) {
	d := rexTerminalNode(t)
	a := createTerminal(t, d)
	b := createTerminal(t, d)
	r := openReadyRexTerminal(t, d, a.ID)
	r.input(t, "exit\r")
	if !waitExited(r.n, "t1", 10*time.Second) {
		t.Fatal("the view did not end when the shell exited")
	}
	if got := listTerminals(t, d); len(got) != 1 || got[0].ID != b.ID {
		t.Fatalf("list after exit = %+v, want only %s", got, b.ID)
	}
}

func TestRexTerminalKillWhileOpen(t *testing.T) {
	d := rexTerminalNode(t)
	a := createTerminal(t, d)
	r := openReadyRexTerminal(t, d, a.ID)
	if _, err := d.handleTerminalKill(context.Background(), mustJSON(api.TerminalRef{TerminalID: a.ID})); err != nil {
		t.Fatalf("terminal.kill: %v", err)
	}
	if !waitExited(r.n, "t1", 10*time.Second) {
		t.Fatal("the view did not end when the terminal was killed")
	}
	if got := listTerminals(t, d); len(got) != 0 {
		t.Fatalf("list after kill = %+v, want none", got)
	}
}

func TestRexTerminalOpenRefusesOwnBlock(t *testing.T) {
	d := rexTerminalNode(t)
	a := createTerminal(t, d)
	_, err := openRexTerminal(t, d, a.ID, a.ID)
	wantErr(t, "open of the terminal that holds the client", err, "this terminal holds your client; use it directly")
	if _, err := openRexTerminal(t, d, a.ID, "block:other"); err != nil {
		t.Fatalf("open from another block: %v", err)
	}
}

func TestRexTerminalRefusesAgentBlocks(t *testing.T) {
	d := rexTerminalNode(t)
	d.spawnServer = session.TmuxServerRexArgus
	ctx := context.Background()
	pane, err := d.launchPane(ctx, "", "sh", []string{"-c", "exec cat"}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := d.clients[session.TmuxServerRexArgus]
	t.Cleanup(func() { _ = m.KillPane(context.Background(), pane) })
	_, err = d.handleTerminalKill(ctx, mustJSON(api.TerminalRef{TerminalID: pane}))
	wantErr(t, "kill of an agent block", err, "unknown terminal: "+pane)
	_, err = d.handleTerminalRename(ctx, mustJSON(api.TerminalRenameParams{TerminalID: pane, Name: "x"}))
	wantErr(t, "rename of an agent block", err, "unknown terminal: "+pane)
	panes, err := m.ListPanes(ctx)
	if err != nil || len(panes) != 1 || panes[0].PaneID != pane || panes[0].Dead {
		t.Fatalf("ListPanes: got (%+v, %v), want the agent block running", panes, err)
	}
}
