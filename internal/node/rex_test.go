package node

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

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

func TestNewWithMuxTerminalOnRexHasNoTerminals(t *testing.T) {
	d := NewWithMux(config.MuxConfig{Terminal: config.MuxRex}, config.RexConfig{})
	if d.caps.Terminal {
		t.Fatal("caps.Terminal: got true with mux.terminal rex, which has no terminals yet")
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
	// macOS limits a socket path to 104 bytes, and t.TempDir is too long there.
	dir, err := os.MkdirTemp("/tmp", "argus-node-rex-")
	if err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "rex.sock")
	m := rexmux.New(rexmux.Options{
		Socket:  sock,
		Start:   func(ctx context.Context) error { return rexmux.StartPrivate(ctx, bin, dir) },
		Env:     map[string]string{"REX_SERVER": "unix://" + sock},
		Private: true,
	})
	t.Cleanup(func() {
		m.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if c, err := rex.Dial(ctx, sock, "argus-test"); err == nil {
			_ = c.Call(ctx, "server.stop", nil, nil)
			_ = c.Close()
		}
		_ = os.RemoveAll(dir)
	})
	return m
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
// attach only when its mux has them: tmux has both, Rex has neither.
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
		want := s.Tmux.Server == session.TmuxServerDefault
		if s.CanOpenTerminal != want || s.CanAttachImage != want {
			t.Errorf("%s on %s: CanOpenTerminal=%v CanAttachImage=%v, want both %v", s.AgentSessionID, s.Tmux.Server, s.CanOpenTerminal, s.CanAttachImage, want)
		}
	}
}

// TestViewerNeedsMirror checks that a headless session offers a viewer
// terminal only when the spawn server is tmux, which can mirror the viewer.
func TestViewerNeedsMirror(t *testing.T) {
	for _, c := range []struct {
		spawn session.TmuxServer
		want  bool
	}{
		{session.TmuxServerArgus, true},
		{session.TmuxServerRexArgus, false},
	} {
		d := newNodeWith(map[session.TmuxServer]mux.Mux{
			session.TmuxServerArgus:    tmux.New("caps-argus"),
			session.TmuxServerRexArgus: rexmux.New(rexmux.Options{}),
		}, muxChoice{spawn: c.spawn})
		d.caps.SpawnSession = true
		d.adapters["claude"] = capsAdapter{fakeImagePrompter: &fakeImagePrompter{}, headless: true}
		s := session.Session{Agent: "claude", AgentSessionID: "h1", Cwd: t.TempDir()}
		if got := d.canOpenTerminal(s); got != c.want {
			t.Errorf("spawn on %s: canOpenTerminal = %v, want %v", c.spawn, got, c.want)
		}
	}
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
