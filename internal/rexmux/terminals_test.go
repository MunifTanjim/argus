package rexmux

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/MunifTanjim/argus/internal/mux"
	"github.com/MunifTanjim/argus/internal/rex"
)

// terminalMux is privateMux with a terminal state file and a REX_SERVER marker.
// It returns the mux and the path of the state file.
func terminalMux(t *testing.T) (*Mux, string) {
	t.Helper()
	m, _ := privateMux(t, nil)
	path := filepath.Join(t.TempDir(), "rex-terminals.json")
	m.opts.TerminalState = path
	m.opts.Env = map[string]string{"REX_SERVER": "test-marker"}
	return m, path
}

func testCtl(t *testing.T, m *Mux) *rex.Control {
	t.Helper()
	ctl, err := m.conn(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	return ctl
}

func newTerminal(t *testing.T, m *Mux, cwd, workspaceID string) string {
	t.Helper()
	id, err := m.NewTerminal(context.Background(), cwd, workspaceID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(id, "block:") {
		t.Fatalf("NewTerminal: got %q, want a block ID", id)
	}
	return id
}

func listTerminals(t *testing.T, m *Mux) []mux.Terminal {
	t.Helper()
	ts, err := m.ListTerminals(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

func terminalIDs(ts []mux.Terminal) []string {
	ids := make([]string, 0, len(ts))
	for _, tm := range ts {
		ids = append(ids, tm.ID)
	}
	return ids
}

func terminalSessions(t *testing.T, m *Mux) []sessionInfo {
	t.Helper()
	var sl sessionList
	if err := testCtl(t, m).Call(context.Background(), "session.list", nil, &sl); err != nil {
		t.Fatal(err)
	}
	return sl.Sessions
}

// hasSession reports whether the server of m has the session sid.
func hasSession(t *testing.T, m *Mux, sid string) bool {
	t.Helper()
	return slices.ContainsFunc(terminalSessions(t, m), func(s sessionInfo) bool { return s.SessionID == sid })
}

// hasBlock reports whether the session sid on the server of m has block.
func hasBlock(t *testing.T, m *Mux, sid, block string) bool {
	t.Helper()
	blocks, err := listBlocks(context.Background(), testCtl(t, m), sid)
	if err != nil {
		t.Fatal(err)
	}
	return slices.ContainsFunc(blocks, func(b blockInfo) bool { return b.BlockID == block })
}

func stateOf(t *testing.T, path string) terminalState {
	t.Helper()
	s, err := loadTerminalState(path)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestRexTerminalsLifecycle(t *testing.T) {
	m, path := terminalMux(t)
	ctx := context.Background()
	dirA, dirB := realDir(t), realDir(t)
	a := newTerminal(t, m, dirA, "")
	b := newTerminal(t, m, dirB, "")

	var ts []mux.Terminal
	waitFor(t, "the paths of both terminals", func() bool {
		ts = listTerminals(t, m)
		return len(ts) == 2 && ts[0].CurrentPath == dirA && ts[1].CurrentPath == dirB
	})
	if got := terminalIDs(ts); !slices.Equal(got, []string{a, b}) {
		t.Fatalf("ListTerminals: got %v, want %v", got, []string{a, b})
	}
	for _, tm := range ts {
		if tm.Name != "" || tm.CurrentCommand == "" {
			t.Fatalf("terminal: got %+v, want no name and a command", tm)
		}
	}
	ss := terminalSessions(t, m)
	if len(ss) != 1 || ss[0].Label != mux.TerminalSession {
		t.Fatalf("sessions: got %+v, want one session labeled %q", ss, mux.TerminalSession)
	}

	if err := m.RenameTerminal(ctx, a, "build"); err != nil {
		t.Fatal(err)
	}
	ts = listTerminals(t, m)
	if len(ts) != 2 || ts[0].ID != a || ts[0].Name != "build" || ts[1].Name != "" {
		t.Fatalf("ListTerminals after rename: got %+v", ts)
	}
	var view sessionView
	if err := testCtl(t, m).Call(ctx, "session.view", map[string]string{"session_id": stateOf(t, path).SessionID}, &view); err != nil {
		t.Fatal(err)
	}
	if len(view.Windows) != 2 || view.Windows[0].Label != "build" {
		t.Fatalf("session.view after rename: got %+v, want the first window labeled build", view.Windows)
	}

	if err := m.KillTerminal(ctx, a); err != nil {
		t.Fatal(err)
	}
	if got := terminalIDs(listTerminals(t, m)); !slices.Equal(got, []string{b}) {
		t.Fatalf("ListTerminals after kill: got %v, want %v", got, []string{b})
	}
	if s := stateOf(t, path); len(s.Terminals) != 1 {
		t.Fatalf("state after kill: got %+v, want only %s", s, b)
	}
}

func TestRexTerminalsWorkspace(t *testing.T) {
	m, path := terminalMux(t)
	id := newTerminal(t, m, t.TempDir(), "ws1")
	ts := listTerminals(t, m)
	if len(ts) != 1 || ts[0].ID != id || ts[0].WorkspaceID != "ws1" {
		t.Fatalf("ListTerminals: got %+v, want %s in ws1", ts, id)
	}
	if s := stateOf(t, path); s.Terminals[id] != "ws1" {
		t.Fatalf("state: got %+v, want %s in ws1", s, id)
	}
}

func TestRexTerminalKeepsEnv(t *testing.T) {
	m, _ := terminalMux(t)
	ctx := context.Background()
	id := newTerminal(t, m, t.TempDir(), "")
	if err := m.SendText(ctx, id, `echo "[$REX_SERVER]"`); err != nil {
		t.Fatal(err)
	}
	if err := m.SendKeys(ctx, id, "Enter"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "REX_SERVER in the shell", func() bool {
		s, err := m.CapturePane(ctx, id, mux.CaptureOpts{})
		if err != nil {
			t.Fatal(err)
		}
		return strings.Contains(s, "[test-marker]")
	})
}

func TestRexTerminalsIgnoreUserBlocks(t *testing.T) {
	m, path := terminalMux(t)
	ctx := context.Background()
	a := newTerminal(t, m, t.TempDir(), "")
	sid := stateOf(t, path).SessionID
	var split struct {
		BlockIDs []string `json:"block_ids"`
	}
	err := testCtl(t, m).Call(ctx, "session.new_split", map[string]any{
		"session_id": sid, "anchor_id": a, "direction": "horizontal", "side": "after",
		"layout": map[string]any{"block": map[string]any{"flavor": shellFlavor}},
	}, &split)
	if err != nil {
		t.Fatal(err)
	}
	if len(split.BlockIDs) != 1 {
		t.Fatalf("session.new_split: got %+v, want one block", split)
	}
	user := split.BlockIDs[0]

	if got := terminalIDs(listTerminals(t, m)); !slices.Equal(got, []string{a}) {
		t.Fatalf("ListTerminals: got %v, want only %s", got, a)
	}
	if err := m.KillTerminal(ctx, a); err != nil {
		t.Fatal(err)
	}
	if !hasBlock(t, m, sid, user) {
		t.Fatalf("blocks after KillTerminal: the user block %s is gone", user)
	}
	if ts := listTerminals(t, m); len(ts) != 0 {
		t.Fatalf("ListTerminals after kill: got %+v, want none", ts)
	}
}

func TestRexTerminalsSurviveSessionRename(t *testing.T) {
	m, path := terminalMux(t)
	ctx := context.Background()
	a := newTerminal(t, m, t.TempDir(), "")
	sid := stateOf(t, path).SessionID
	if err := testCtl(t, m).Call(ctx, "session.set_label", map[string]string{"session_id": sid, "label": "renamed"}, nil); err != nil {
		t.Fatal(err)
	}
	if got := terminalIDs(listTerminals(t, m)); !slices.Equal(got, []string{a}) {
		t.Fatalf("ListTerminals after session rename: got %v, want %s", got, a)
	}
	b := newTerminal(t, m, t.TempDir(), "")
	ss := terminalSessions(t, m)
	if len(ss) != 1 || ss[0].SessionID != sid {
		t.Fatalf("sessions: got %+v, want only %s", ss, sid)
	}
	if got := terminalIDs(listTerminals(t, m)); !slices.Equal(got, []string{a, b}) {
		t.Fatalf("ListTerminals: got %v, want %v", got, []string{a, b})
	}
}

func TestRexTerminalsSessionGone(t *testing.T) {
	m, path := terminalMux(t)
	ctx := context.Background()
	newTerminal(t, m, t.TempDir(), "")
	sid := stateOf(t, path).SessionID
	if err := testCtl(t, m).Call(ctx, "session.destroy", map[string]string{"session_id": sid}, nil); err != nil {
		t.Fatal(err)
	}
	if ts := listTerminals(t, m); len(ts) != 0 {
		t.Fatalf("ListTerminals after session.destroy: got %+v, want none", ts)
	}
	if s := stateOf(t, path); len(s.Terminals) != 0 {
		t.Fatalf("state after session.destroy: got %+v, want no terminals", s)
	}
	b := newTerminal(t, m, t.TempDir(), "")
	if s := stateOf(t, path); s.SessionID == sid || s.SessionID == "" {
		t.Fatalf("state: got session %q, want a new session", s.SessionID)
	}
	if got := terminalIDs(listTerminals(t, m)); !slices.Equal(got, []string{b}) {
		t.Fatalf("ListTerminals: got %v, want %s", got, b)
	}
}

func TestRexTerminalsConcurrentCreate(t *testing.T) {
	m, _ := terminalMux(t)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = m.NewTerminal(context.Background(), t.TempDir(), "")
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if ss := terminalSessions(t, m); len(ss) != 1 {
		t.Fatalf("sessions: got %+v, want one", ss)
	}
	if ts := listTerminals(t, m); len(ts) != 2 {
		t.Fatalf("ListTerminals: got %+v, want two", ts)
	}
}

func TestRexTerminalHolds(t *testing.T) {
	m := New(Options{TerminalState: filepath.Join(t.TempDir(), "rex-terminals.json")})
	ctx := context.Background()
	if ok, err := m.TerminalHolds(ctx, "block:a", "block:a"); err != nil || !ok {
		t.Fatalf("TerminalHolds(own ID): got (%v, %v), want true", ok, err)
	}
	if ok, err := m.TerminalHolds(ctx, "block:a", "block:b"); err != nil || ok {
		t.Fatalf("TerminalHolds(other ID): got (%v, %v), want false", ok, err)
	}
}

func TestRexTerminalsNeedStateFile(t *testing.T) {
	m := New(Options{})
	ctx := context.Background()
	if _, err := m.ListTerminals(ctx); err == nil {
		t.Fatal("ListTerminals: got no error with no state file")
	}
	if _, err := m.NewTerminal(ctx, "", ""); err == nil {
		t.Fatal("NewTerminal: got no error with no state file")
	}
	if err := m.KillTerminal(ctx, "block:a"); err == nil {
		t.Fatal("KillTerminal: got no error with no state file")
	}
	if err := m.RenameTerminal(ctx, "block:a", "x"); err == nil {
		t.Fatal("RenameTerminal: got no error with no state file")
	}
	if _, err := m.TerminalHolds(ctx, "block:a", "block:a"); err == nil {
		t.Fatal("TerminalHolds: got no error with no state file")
	}
}

// TestRexTerminalMissingCwdKeepsSession checks that a create in a directory
// that does not exist never replaces the stored session. Rex accepts such a
// cwd, so the create can succeed.
func TestRexTerminalMissingCwdKeepsSession(t *testing.T) {
	m, path := terminalMux(t)
	a := newTerminal(t, m, t.TempDir(), "")
	sid := stateOf(t, path).SessionID
	id, err := m.NewTerminal(context.Background(), filepath.Join(t.TempDir(), "missing"), "")
	if s := stateOf(t, path); s.SessionID != sid {
		t.Fatalf("state after create in a missing cwd (%q, %v): got session %q, want %q", id, err, s.SessionID, sid)
	}
	if ss := terminalSessions(t, m); len(ss) != 1 || ss[0].SessionID != sid {
		t.Fatalf("sessions: got %+v, want only %s", ss, sid)
	}
	if got := terminalIDs(listTerminals(t, m)); !slices.Contains(got, a) {
		t.Fatalf("ListTerminals: got %v, want %s in it", got, a)
	}
}

func TestRexTerminalKillAfterExit(t *testing.T) {
	m, path := terminalMux(t)
	ctx := context.Background()
	a := newTerminal(t, m, t.TempDir(), "")
	b := newTerminal(t, m, t.TempDir(), "") // keeps the session
	sid := stateOf(t, path).SessionID
	if err := m.SendText(ctx, a, "exit"); err != nil {
		t.Fatal(err)
	}
	if err := m.SendKeys(ctx, a, "Enter"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the block of the exited shell to close", func() bool {
		return !hasBlock(t, m, sid, a)
	})
	if err := m.KillTerminal(ctx, a); err != nil {
		t.Fatalf("KillTerminal of a closed block: %v", err)
	}
	s := stateOf(t, path)
	if _, ok := s.Terminals[b]; !ok || len(s.Terminals) != 1 {
		t.Fatalf("state: got %+v, want only %s", s, b)
	}
}

func TestRexTerminalKillWithoutServer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rex-terminals.json")
	if err := saveTerminalState(path, terminalState{SessionID: "session:s", Terminals: map[string]string{"block:a": "ws1"}}); err != nil {
		t.Fatal(err)
	}
	m := New(Options{Socket: filepath.Join(t.TempDir(), "none.sock"), TerminalState: path})
	if err := m.KillTerminal(context.Background(), "block:a"); err != nil {
		t.Fatalf("KillTerminal with no server: %v", err)
	}
	if s := stateOf(t, path); len(s.Terminals) != 0 {
		t.Fatalf("state: got %+v, want no terminals", s)
	}
}

// realDir returns a new directory with no symbolic links in its path, as the
// shell gives its working directory.
func realDir(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestRexTerminalCreateAfterRestart(t *testing.T) {
	m, path := terminalMux(t)
	ctx := context.Background()
	newTerminal(t, m, t.TempDir(), "")
	sid := stateOf(t, path).SessionID
	// The private server starts with --restore=false, so a restart loses the
	// session. No list runs before the next create.
	if err := testCtl(t, m).Call(ctx, "server.stop", nil, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the server to stop", func() bool {
		_, err := m.conn(ctx, false)
		return errors.Is(err, errNoServer)
	})
	b := newTerminal(t, m, t.TempDir(), "")
	if s := stateOf(t, path); s.SessionID == sid || s.SessionID == "" {
		t.Fatalf("state: got session %q, want a new session", s.SessionID)
	}
	if got := terminalIDs(listTerminals(t, m)); !slices.Equal(got, []string{b}) {
		t.Fatalf("ListTerminals: got %v, want %s", got, b)
	}
}

func TestRexTerminalsDropGoneEntries(t *testing.T) {
	m, path := terminalMux(t)
	a := newTerminal(t, m, t.TempDir(), "")
	s := stateOf(t, path)
	s.Terminals["block:gone"] = "ws1"
	if err := saveTerminalState(path, s); err != nil {
		t.Fatal(err)
	}
	if got := terminalIDs(listTerminals(t, m)); !slices.Equal(got, []string{a}) {
		t.Fatalf("ListTerminals: got %v, want %s", got, a)
	}
	if s := stateOf(t, path); len(s.Terminals) != 1 || s.Terminals[a] != "" {
		t.Fatalf("state: got %+v, want only %s", s.Terminals, a)
	}
}

func TestRexTerminalsCorruptState(t *testing.T) {
	m, path := terminalMux(t)
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ts := listTerminals(t, m); len(ts) != 0 {
		t.Fatalf("ListTerminals: got %+v, want none", ts)
	}
	a := newTerminal(t, m, t.TempDir(), "")
	if s := stateOf(t, path); len(s.Terminals) != 1 || s.SessionID == "" {
		t.Fatalf("state: got %+v, want %s in a new session", s, a)
	}
}

func TestRexTerminalsUnreadableState(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads any file")
	}
	m, path := terminalMux(t)
	newTerminal(t, m, t.TempDir(), "") // starts the server
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o000); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ListTerminals(context.Background()); err == nil {
		t.Fatal("ListTerminals: got no error for a state file that cannot be read")
	}
	if _, err := m.NewTerminal(context.Background(), t.TempDir(), ""); err == nil {
		t.Fatal("NewTerminal: got no error for a state file that cannot be read")
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != string(want) {
		t.Fatalf("state file: got %q, want it unchanged", got)
	}
}

func TestRexTerminalLastKillDropsSession(t *testing.T) {
	m, path := terminalMux(t)
	ctx := context.Background()
	a := newTerminal(t, m, t.TempDir(), "")
	sid := stateOf(t, path).SessionID
	if err := m.KillTerminal(ctx, a); err != nil {
		t.Fatal(err)
	}
	if hasSession(t, m, sid) {
		t.Fatalf("session %s still exists after the last kill", sid)
	}
	if s := stateOf(t, path); s.SessionID != "" {
		t.Fatalf("state: got session %q, want none", s.SessionID)
	}
	newTerminal(t, m, t.TempDir(), "")
}

// TestRexTerminalSessionNotDestroyedByScan checks that ListPanes leaves the
// empty terminal session alone, so that a scan cannot destroy it while a create
// adds a tab. ListTerminals removes it instead.
func TestRexTerminalSessionNotDestroyedByScan(t *testing.T) {
	m, path := terminalMux(t)
	ctx := context.Background()
	a := newTerminal(t, m, t.TempDir(), "")
	sid := stateOf(t, path).SessionID
	if err := closeBlock(ctx, testCtl(t, m), sid, a); err != nil {
		t.Fatal(err)
	}
	m.dropPanes()
	if _, err := m.ListPanes(ctx); err != nil {
		t.Fatal(err)
	}
	if !hasSession(t, m, sid) {
		t.Fatalf("ListPanes destroyed the terminal session %s", sid)
	}
	if ts := listTerminals(t, m); len(ts) != 0 {
		t.Fatalf("ListTerminals: got %+v, want none", ts)
	}
	if hasSession(t, m, sid) {
		t.Fatalf("ListTerminals kept the empty terminal session %s", sid)
	}
}
