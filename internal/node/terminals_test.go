package node

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/db"
	"github.com/MunifTanjim/argus/internal/mux"
	"github.com/MunifTanjim/argus/internal/projectreg"
	"github.com/MunifTanjim/argus/internal/rexmux"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/tmux"
)

var termSockets sync.Map // *tmux.Client -> socket name

func testSocketOf(t *testing.T, c *tmux.Client) string {
	t.Helper()
	s, ok := termSockets.Load(c)
	if !ok {
		t.Fatal("client was not made by terminalNode")
	}
	return s.(string)
}

// terminalNode returns a node whose argus server is a throwaway tmux socket,
// with HOME on a temp dir so cwds compare against "~".
func terminalNode(t *testing.T) (*Node, *tmux.Client) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	c, socket := newTestClientSocket(t)
	termSockets.Store(c, socket)
	d := newNode(map[session.TmuxServer]mux.Mux{session.TmuxServerArgus: c})
	d.mirrorPrefix, d.mirrorSuffix = "_", "_"
	if !d.caps.Terminal {
		t.Skip("tmux unavailable")
	}
	return d, c
}

// rexTerminalNode returns a node whose only server is a throwaway private Rex
// server that holds the terminals, with HOME on a temp dir.
func rexTerminalNode(t *testing.T) *Node {
	t.Helper()
	m := privateRex(t)
	// The codex adapter makes a socket under HOME, so HOME must be short.
	home, err := filepath.EvalSymlinks(shortTempDir(t, "argus-home-"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	bin, err := buildArgus()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(rexmux.SetExecutableForTest(bin))
	d := newNodeWith(map[session.TmuxServer]mux.Mux{session.TmuxServerRexArgus: m}, muxChoice{terminals: session.TmuxServerRexArgus})
	t.Cleanup(d.bg.Stop)
	if !d.caps.Terminal {
		t.Fatal("caps.Terminal: got false for a private Rex server")
	}
	return d
}

// eachTerminalKind runs f in a subtest on a tmux terminal node and on a Rex
// terminal node.
func eachTerminalKind(t *testing.T, f func(t *testing.T, d *Node)) {
	t.Run("tmux", func(t *testing.T) {
		d, _ := terminalNode(t)
		f(t, d)
	})
	t.Run("rex", func(t *testing.T) {
		f(t, rexTerminalNode(t))
	})
}

func listTerminals(t *testing.T, d *Node) []api.Terminal {
	t.Helper()
	res, err := d.handleTerminalList(context.Background(), nil)
	if err != nil {
		t.Fatalf("terminal.list: %v", err)
	}
	return res.(api.TerminalListResult).Terminals
}

func createTerminal(t *testing.T, d *Node) api.Terminal {
	t.Helper()
	res, err := d.handleTerminalCreate(context.Background(), mustJSON(api.TerminalCreateParams{}))
	if err != nil {
		t.Fatalf("terminal.create: %v", err)
	}
	return res.(api.Terminal)
}

// notesOf waits briefly for n's background notifications and counts method.
func notesOf(n *recordingNotifier, method string) int {
	c := 0
	quiet := 2 * time.Second
	for {
		select {
		case note := <-n.other:
			if note.Method == method {
				c++
				quiet = 100 * time.Millisecond
			}
		case <-time.After(quiet):
			return c
		}
	}
}

func TestTerminalCreateListRenameKill(t *testing.T) {
	eachTerminalKind(t, testTerminalCreateListRenameKill)
}

func testTerminalCreateListRenameKill(t *testing.T, d *Node) {
	ctx := context.Background()
	if got := listTerminals(t, d); len(got) != 0 {
		t.Fatalf("list before create = %+v, want empty", got)
	}

	a := createTerminal(t, d)
	b := createTerminal(t, d)
	if a.ID == "" || a.Cwd != "~" || a.Command == "" || a.Name != "" {
		t.Fatalf("created = %+v, want an id, cwd ~, a command, no name", a)
	}
	got := listTerminals(t, d)
	if len(got) != 2 || got[0].ID != a.ID || got[1].ID != b.ID {
		t.Fatalf("list = %+v, want [%s %s]", got, a.ID, b.ID)
	}

	if _, err := d.handleTerminalRename(ctx, mustJSON(api.TerminalRenameParams{TerminalID: a.ID, Name: " build "})); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if got := listTerminals(t, d); got[0].Name != "build" {
		t.Errorf("name after rename = %q, want build", got[0].Name)
	}
	_, err := d.handleTerminalRename(ctx, mustJSON(api.TerminalRenameParams{TerminalID: a.ID, Name: "  "}))
	wantErr(t, "rename to a blank name", err, "name required")

	if _, err := d.handleTerminalKill(ctx, mustJSON(api.TerminalRef{TerminalID: a.ID})); err != nil {
		t.Fatalf("kill: %v", err)
	}
	if got := listTerminals(t, d); len(got) != 1 || got[0].ID != b.ID {
		t.Fatalf("list after kill = %+v, want only %s", got, b.ID)
	}
}

func TestTerminalCreateInWorkspace(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	eachTerminalKind(t, testTerminalCreateInWorkspace)
}

func testTerminalCreateInWorkspace(t *testing.T, d *Node) {
	ctx := context.Background()
	sqlDB, err := db.Open(filepath.Join(t.TempDir(), "argus.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	d.SetProjectRegistry(projectreg.New(sqlDB))
	dir := filepath.Join(os.Getenv("HOME"), "repo")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "init", "-b", "main")
	wsID, err := d.projreg.AdoptSession(ctx, dir)
	if err != nil || wsID == "" {
		t.Fatalf("adopt = %q, %v", wsID, err)
	}

	res, err := d.handleTerminalCreate(ctx, mustJSON(api.TerminalCreateParams{WorkspaceID: wsID}))
	if err != nil {
		t.Fatalf("terminal.create in workspace: %v", err)
	}
	created := res.(api.Terminal)
	if created.Cwd != "~/repo" || created.WorkspaceID != wsID {
		t.Fatalf("created = %+v, want cwd ~/repo in workspace %s", created, wsID)
	}
	plain := createTerminal(t, d)
	got := listTerminals(t, d)
	if len(got) != 2 || got[0].WorkspaceID != wsID || got[1].ID != plain.ID || got[1].WorkspaceID != "" {
		t.Fatalf("list = %+v, want only %s in workspace %s", got, created.ID, wsID)
	}

	_, err = d.handleTerminalCreate(ctx, mustJSON(api.TerminalCreateParams{WorkspaceID: "nope"}))
	wantErr(t, "create in an unknown workspace", err, "unknown workspace: nope")
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	_, err = d.handleTerminalCreate(ctx, mustJSON(api.TerminalCreateParams{WorkspaceID: wsID}))
	wantErr(t, "create in a gone workspace", err, "workspace directory is gone: "+dir)
	if got := listTerminals(t, d); len(got) != 2 {
		t.Fatalf("list after failed creates = %+v, want 2 terminals", got)
	}
}

func TestTerminalsUnsupportedWithoutTmux(t *testing.T) {
	d := newNode(map[session.TmuxServer]mux.Mux{})
	if got := listTerminals(t, d); len(got) != 0 {
		t.Fatalf("list = %+v, want empty", got)
	}
	_, err := d.handleTerminalCreate(context.Background(), mustJSON(api.TerminalCreateParams{}))
	if err == nil || err.Error() != "terminals not supported on this node" {
		t.Fatalf("create err = %v, want not supported", err)
	}
}

func TestTerminalManagementRefusesAgentWindows(t *testing.T) {
	d, c := terminalNode(t)
	ctx := context.Background()
	pane, err := c.NewSession(ctx, tmux.NewSessionOpts{Name: "agent", Command: "sh"})
	if err != nil {
		t.Fatal(err)
	}
	agentWin, err := c.PaneWindowID(ctx, pane)
	if err != nil {
		t.Fatal(err)
	}
	_, err = d.handleTerminalKill(ctx, mustJSON(api.TerminalRef{TerminalID: agentWin}))
	wantErr(t, "kill of an agent window", err, "unknown terminal: "+agentWin)
	_, err = d.handleTerminalRename(ctx, mustJSON(api.TerminalRenameParams{TerminalID: agentWin, Name: "x"}))
	wantErr(t, "rename of an agent window", err, "unknown terminal: "+agentWin)
	if ws, _ := c.ListWindows(ctx, "agent"); len(ws) != 1 || !ws[0].AutoRename {
		t.Fatalf("agent windows = %+v, want the window kept and unrenamed", ws)
	}
}

func TestTerminalChangesNotifyConnections(t *testing.T) {
	eachTerminalKind(t, testTerminalChangesNotifyConnections)
}

func testTerminalChangesNotifyConnections(t *testing.T, d *Node) {
	n := newRecordingNotifier()
	d.registerConn(n)
	a := createTerminal(t, d)
	if _, err := d.handleTerminalKill(context.Background(), mustJSON(api.TerminalRef{TerminalID: a.ID})); err != nil {
		t.Fatal(err)
	}
	if got := notesOf(n, api.MethodTerminalChanged); got != 2 {
		t.Errorf("terminal.changed sent %d times, want 2 (create, kill)", got)
	}
}

func TestTerminalListJSON(t *testing.T) {
	d, _ := terminalNode(t)
	createTerminal(t, d)
	res, _ := d.handleTerminalList(context.Background(), nil)
	b, _ := json.Marshal(res)
	var back api.TerminalListResult
	if err := json.Unmarshal(b, &back); err != nil || len(back.Terminals) != 1 {
		t.Fatalf("round trip = %s, %v", b, err)
	}
}

func TestTerminalListKeepsCreationOrderAfterAKill(t *testing.T) {
	eachTerminalKind(t, testTerminalListKeepsCreationOrderAfterAKill)
}

func testTerminalListKeepsCreationOrderAfterAKill(t *testing.T, d *Node) {
	a := createTerminal(t, d)
	b := createTerminal(t, d)
	c := createTerminal(t, d)
	if _, err := d.handleTerminalKill(context.Background(), mustJSON(api.TerminalRef{TerminalID: a.ID})); err != nil {
		t.Fatal(err)
	}
	n := createTerminal(t, d)
	var got []string
	for _, x := range listTerminals(t, d) {
		got = append(got, x.ID)
	}
	if want := []string{b.ID, c.ID, n.ID}; !slices.Equal(got, want) {
		t.Fatalf("order = %v, want %v (creation order)", got, want)
	}
}

func wantErr(t *testing.T, what string, err error, want string) {
	t.Helper()
	if err == nil || err.Error() != want {
		t.Errorf("%s: err = %v, want %q", what, err, want)
	}
}
