package rexmux

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/mux"
	"github.com/MunifTanjim/argus/internal/rex"
)

func TestKeyPart(t *testing.T) {
	cases := []struct {
		in        string
		key, text string
	}{
		{in: "Enter", key: "enter"},
		{in: "BSpace", key: "backspace"},
		{in: "BTab", key: "shift+tab"},
		{in: "C-c", key: "ctrl+c"},
		{in: "C-M-x", key: "ctrl+alt+x"},
		{in: "M-Enter", key: "alt+enter"},
		{in: "NPage", key: "pagedown"},
		{in: "i", text: "i"},
		{in: "hello", text: "hello"},
		{in: "C-", text: "C-"},
	}
	for _, c := range cases {
		p := keyPart(c.in)
		switch {
		case c.key != "" && (p.Key == nil || *p.Key != c.key || p.Text != nil):
			t.Errorf("keyPart(%q): got %+v, want key %q", c.in, p, c.key)
		case c.text != "" && (p.Text == nil || *p.Text != c.text || p.Key != nil):
			t.Errorf("keyPart(%q): got %+v, want text %q", c.in, p, c.text)
		}
	}
}

func TestPrivateServer(t *testing.T) {
	sock := privateSocket()
	for _, v := range []string{sock, "unix://" + sock, "unix://" + strings.ReplaceAll(sock, " ", "%20")} {
		if !isPrivateServer(v) {
			t.Errorf("isPrivateServer(%q) = false", v)
		}
	}
	for _, v := range []string{"", "/tmp/other.sock", "unix:///tmp/other.sock"} {
		if isPrivateServer(v) {
			t.Errorf("isPrivateServer(%q) = true", v)
		}
	}
}

func TestUserMuxWithoutServer(t *testing.T) {
	m := New(Options{Socket: filepath.Join(t.TempDir(), "none.sock")})
	ctx := context.Background()
	if m.Available(ctx) {
		t.Fatal("Available: got true with no server")
	}
	if panes, err := m.ListPanes(ctx); err != nil || len(panes) != 0 {
		t.Fatalf("ListPanes: got (%v, %v), want no panes and no error", panes, err)
	}
	if _, err := m.NewSession(ctx, mux.NewSessionOpts{Name: "x", Command: "true"}); err == nil {
		t.Fatal("NewSession: got no error for the user's server that does not run")
	}
}

// privateMux starts a private Rex server in a new directory, and stops it at
// the end of the test.
func privateMux(t *testing.T, onChange func()) (*Mux, string) {
	t.Helper()
	if testing.Short() {
		t.Skip("starts a Rex server")
	}
	bin := FindBinary("")
	if bin == "" {
		t.Skip("no rex binary")
	}
	dir := shortDir(t)
	sock := socketIn(dir)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if c, err := rex.Dial(ctx, sock, "argus-test"); err == nil {
			_ = c.Call(ctx, "server.stop", nil, nil)
			_ = c.Close()
		}
	})
	m := New(Options{
		Socket:  sock,
		Start:   func(ctx context.Context) error { return StartPrivate(ctx, bin, dir) },
		Private: true,
		Env:     map[string]string{"REX_SERVER": "unix://" + sock},
	})
	if onChange != nil {
		m.OnChange(onChange)
	}
	t.Cleanup(m.Close)
	return m, sock
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestPrivateMux(t *testing.T) {
	changes := make(chan struct{}, 16)
	m, _ := privateMux(t, func() {
		select {
		case changes <- struct{}{}:
		default:
		}
	})
	ctx := context.Background()

	if panes, err := m.ListPanes(ctx); err != nil || len(panes) != 0 {
		t.Fatalf("ListPanes before start: got (%v, %v), want no panes; it must not start the server", panes, err)
	}

	block, err := m.NewSession(ctx, mux.NewSessionOpts{
		Name: "work", Command: "sh", Args: []string{"-c", `echo "server=$REX_SERVER foo=$FOO"; exec cat`},
		Cwd: os.TempDir(), Env: []string{"FOO=bar"}, Width: 100, Height: 30,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(block, "block:") {
		t.Fatalf("NewSession: got pane %q, want a block ID", block)
	}

	var pane mux.Pane
	waitFor(t, "the block in ListPanes", func() bool {
		m.dropPanes()
		panes, err := m.ListPanes(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range panes {
			if p.PaneID == block && p.TTY != "" {
				pane = p
				return true
			}
		}
		return false
	})
	if pane.SessionName != "work" || pane.PanePID == 0 || pane.Dead || !strings.HasPrefix(pane.TTY, "/dev/") {
		t.Fatalf("pane: got %+v", pane)
	}

	screen := func() string {
		s, err := m.CapturePane(ctx, block, mux.CaptureOpts{})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	waitFor(t, "the env in the block", func() bool {
		return strings.Contains(screen(), "server=unix://") && strings.Contains(screen(), "foo=bar")
	})

	if err := m.SendText(ctx, block, "typed-text"); err != nil {
		t.Fatal(err)
	}
	if err := m.SendKeys(ctx, block, "Enter"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the typed text echoed by cat", func() bool { return strings.Count(screen(), "typed-text") >= 2 })

	if err := m.PasteText(ctx, block, "pasted-text"); err != nil {
		t.Fatal(err)
	}
	if err := m.SendKeys(ctx, block, "Enter"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the pasted text echoed by cat", func() bool { return strings.Count(screen(), "pasted-text") >= 2 })

	if inMode, err := m.PaneInMode(ctx, block); err != nil || inMode {
		t.Fatalf("PaneInMode: got (%v, %v)", inMode, err)
	}

	for len(changes) > 0 {
		<-changes
	}
	if err := m.KillPane(ctx, block); err != nil {
		t.Fatal(err)
	}
	panes, err := m.ListPanes(ctx)
	if err != nil || len(panes) != 0 {
		t.Fatalf("ListPanes after KillPane: got (%v, %v), want none", panes, err)
	}
	var sl sessionList
	ctl, _ := m.conn(ctx, false)
	if err := ctl.Call(ctx, "session.list", nil, &sl); err != nil || len(sl.Sessions) != 0 {
		t.Fatalf("sessions after KillPane: got (%+v, %v), want none", sl, err)
	}
	select {
	case <-changes:
	case <-time.After(5 * time.Second):
		t.Fatal("OnChange not called after the block closed")
	}
}

// TestPrivateMuxExitedPaneCloses checks that a block closes when its program
// exits, and that its empty session goes away, as on the private tmux server.
func TestPrivateMuxExitedPaneCloses(t *testing.T) {
	m, _ := privateMux(t, nil)
	ctx := context.Background()
	// Rex closes the block of a slow exit itself. It keeps the block of an
	// exit at once, which ListPanes closes.
	for _, script := range []string{"sleep 0.5; exit 3", "exit 3"} {
		block, err := m.NewSession(ctx, mux.NewSessionOpts{Name: "done", Command: "sh", Args: []string{"-c", script}})
		if err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the block of "+script+" to close", func() bool {
			m.dropPanes()
			panes, err := m.ListPanes(ctx)
			if err != nil {
				return false
			}
			for _, p := range panes {
				if p.PaneID == block {
					return false
				}
			}
			return true
		})
	}
	ctl, err := m.conn(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	var sl sessionList
	if err := ctl.Call(ctx, "session.list", nil, &sl); err != nil || len(sl.Sessions) != 0 {
		t.Fatalf("sessions after the block closed: got (%+v, %v), want none", sl, err)
	}
}

func TestUserSocketWithoutServer(t *testing.T) {
	t.Setenv("REX_SERVER", "")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	want := userSocketCandidates()[0]
	if got := userSocket(); got != want {
		t.Fatalf("userSocket() = %q, want the first default socket %q", got, want)
	}
}

func TestChangeAfterClose(t *testing.T) {
	called := make(chan struct{}, 2)
	m := New(Options{})
	m.OnChange(func() { called <- struct{}{} })
	m.changed()
	m.Close() // stops the pending change
	m.changed()
	select {
	case <-called:
	case <-time.After(2 * time.Second):
		t.Fatal("OnChange was not called for a change after Close")
	}
}

// shortDir returns a temporary directory with a path short enough for a Unix
// socket: macOS limits a socket path to 104 bytes, and t.TempDir is too long.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "argus-rexmux-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// TestStartPrivateKeepsBusyServer checks that a server that listens but does
// not answer keeps its socket: it can still run agents.
func TestStartPrivateKeepsBusyServer(t *testing.T) {
	dir := shortDir(t)
	sock := filepath.Join(dir, "rex.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			defer c.Close() // accepts, never answers
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if err := StartPrivate(ctx, "/nonexistent/rex", dir); err == nil {
		t.Fatal("StartPrivate: got no error for a server that does not answer")
	}
	if _, err := os.Stat(sock); err != nil {
		t.Fatalf("the busy server's socket was removed: %v", err)
	}
}

// TestStartPrivateReplacesStaleSocket checks that a socket with no listener is
// replaced by a new server.
func TestStartPrivateReplacesStaleSocket(t *testing.T) {
	dir := shortDir(t)
	sock := filepath.Join(dir, "rex.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	l.Close() // the socket file stays, with no listener
	err = StartPrivate(context.Background(), "/nonexistent/rex", dir)
	if err == nil || !strings.Contains(err.Error(), "start server") {
		t.Fatalf("StartPrivate: got %v, want it to try to start a server", err)
	}
}

// TestRefusingServer checks that each ListPanes reports a server that answers
// but refuses argus, so that callers keep the panes they found before, and that
// no other server is started on its socket.
func TestRefusingServer(t *testing.T) {
	dir := shortDir(t)
	sock := filepath.Join(dir, "rex.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_ = c.Close() // refuses the handshake
		}
	}()
	started := false
	m := New(Options{Socket: sock, Start: func(context.Context) error { started = true; return nil }})
	ctx := context.Background()
	for i := range 2 {
		if _, err := m.ListPanes(ctx); err == nil {
			t.Fatalf("ListPanes %d: got no error for a server that refuses argus", i+1)
		}
	}
	if _, err := m.NewSession(ctx, mux.NewSessionOpts{Name: "x"}); err == nil || started {
		t.Fatalf("NewSession: got err %v, started %v; want an error and no new server", err, started)
	}
}

// TestIsRex checks that only a binary that prints a Rex version counts as the
// Rex CLI.
func TestIsRex(t *testing.T) {
	dir := t.TempDir()
	write := func(name, out string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\necho '"+out+"'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if !isRex(write("rex-cli", "rex 1.1.0-preview.4")) {
		t.Error("isRex: false for a binary that prints a Rex version")
	}
	if isRex(write("rex-other", "No Rexfile found")) {
		t.Error("isRex: true for another rex command")
	}
}

// TestStartPrivateKeepsLastLog checks that a start moves the log of the run
// before to server.log.1.
func TestStartPrivateKeepsLastLog(t *testing.T) {
	dir := shortDir(t)
	if err := os.WriteFile(filepath.Join(dir, "server.log"), []byte("old run\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "rex")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho new run\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := StartPrivate(context.Background(), bin, dir); err == nil {
		t.Fatal("StartPrivate: got no error for a server that exits")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "server.log.1")); string(b) != "old run\n" {
		t.Errorf("server.log.1 = %q, want the old run", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "server.log")); string(b) != "new run\n" {
		t.Errorf("server.log = %q, want only the new run", b)
	}
}

func TestHookPane(t *testing.T) {
	private := PrivateServerURL()
	cases := []struct {
		name               string
		env                map[string]string
		wantPane, wantSock string
	}{
		{"tmux", map[string]string{"TMUX": "/tmp/tmux-501/argus,1,0", "TMUX_PANE": "%3"}, "%3", "argus"},
		{"tmux inside a Rex block", map[string]string{"TMUX": "/tmp/tmux-501/default,1,0", "TMUX_PANE": "%3", "REX_BLOCK": "block:1"}, "%3", "default"},
		{"user Rex block", map[string]string{"REX_BLOCK": "block:1"}, "block:1", "rex"},
		{"private Rex block", map[string]string{"REX_BLOCK": "block:1", "REX_SERVER": private}, "block:1", "rex-argus"},
		{"other Rex server", map[string]string{"REX_BLOCK": "block:1", "REX_SERVER": "unix:///tmp/other.sock"}, "block:1", "rex"},
		{"no pane", map[string]string{}, "", ""},
	}
	for _, c := range cases {
		pane, sock := HookPane(func(k string) string { return c.env[k] })
		if pane != c.wantPane || sock != c.wantSock {
			t.Errorf("%s: got (%q, %q), want (%q, %q)", c.name, pane, sock, c.wantPane, c.wantSock)
		}
	}
}

// TestConnWaitStopsWithContext checks that a call that waits for another
// connect returns when its context ends.
func TestConnWaitStopsWithContext(t *testing.T) {
	m := New(Options{Socket: filepath.Join(shortDir(t), "rex.sock")})
	m.dialing <- struct{}{} // another call connects
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := m.ListPanes(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ListPanes: got %v, want the context error", err)
	}
}

func TestViewCommandNeedsServer(t *testing.T) {
	started := false
	m := New(Options{
		Socket: filepath.Join(shortDir(t), "rex.sock"),
		Start:  func(context.Context) error { started = true; return nil },
	})
	if _, err := m.ViewCommand(context.Background(), context.Background(), "block:1"); err == nil {
		t.Fatal("ViewCommand: got no error with no server")
	}
	if started {
		t.Fatal("ViewCommand started the server")
	}
}

// TestViewCommandStopsWithSigterm checks that the end of the context stops the
// view with SIGTERM, which lets the helper give the block back its size.
func TestViewCommandStopsWithSigterm(t *testing.T) {
	m, sock := privateMux(t, nil)
	ctx := context.Background()
	pane, err := m.NewSession(ctx, mux.NewSessionOpts{Name: "view", Command: "sh", Args: []string{"-c", "exec cat"}, Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	ready, out := filepath.Join(dir, "ready"), filepath.Join(dir, "out")
	script := filepath.Join(dir, "argus")
	body := "#!/bin/sh\ntrap 'echo term > " + out + "; exit 0' TERM\necho \"$@\" > " + ready + "\nwhile :; do sleep 0.05; done\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(SetExecutableForTest(script))

	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd, err := m.ViewCommand(ctx, cctx, pane)
	if err != nil {
		t.Fatal(err)
	}
	if cmd.WaitDelay <= leaveWait {
		t.Errorf("WaitDelay %v, want more than leaveWait %v, so SIGKILL does not cut the leave", cmd.WaitDelay, leaveWait)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the view to start", func() bool { _, err := os.Stat(ready); return err == nil })
	args, _ := os.ReadFile(ready)
	if got, want := strings.TrimSpace(string(args)), "rex attach --socket "+sock+" --block "+pane; got != want {
		t.Errorf("args: got %q, want %q", got, want)
	}
	cancel()
	_ = cmd.Wait()
	if got, _ := os.ReadFile(out); strings.TrimSpace(string(got)) != "term" {
		t.Fatalf("out: got %q, want %q", got, "term")
	}
}

// TestViewCommandNeedsBlock checks that ViewCommand fails for a block that is
// gone, so the node can respawn a viewer.
func TestViewCommandNeedsBlock(t *testing.T) {
	m, _ := privateMux(t, nil)
	ctx := context.Background()
	pane, err := m.NewSession(ctx, mux.NewSessionOpts{Name: "view", Command: "sh", Args: []string{"-c", "exec cat"}, Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.KillPane(ctx, pane); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ViewCommand(ctx, ctx, pane); !errors.Is(err, errNoBlock) {
		t.Fatalf("ViewCommand of a closed block: got %v, want errNoBlock", err)
	}
}

// TestViewCommandCheckIsBounded checks that the server check of ViewCommand
// ends on its own, though its contexts never end.
func TestViewCommandCheckIsBounded(t *testing.T) {
	prev := viewCheckTimeout
	viewCheckTimeout = 50 * time.Millisecond
	t.Cleanup(func() { viewCheckTimeout = prev })
	m := New(Options{Socket: filepath.Join(shortDir(t), "rex.sock")})
	m.dialing <- struct{}{} // another call connects
	done := make(chan error, 1)
	go func() {
		_, err := m.ViewCommand(context.Background(), context.Background(), "block:1")
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("ViewCommand: got %v, want the deadline error", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ViewCommand did not return while another call connects")
	}
}

// TestViewCommandCheckEndsWithCtx checks that the end of ctx ends the server
// check before the cap, while life stays open.
func TestViewCommandCheckEndsWithCtx(t *testing.T) {
	m := New(Options{Socket: filepath.Join(shortDir(t), "rex.sock")})
	m.dialing <- struct{}{} // another call connects
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := m.ViewCommand(ctx, context.Background(), "block:1")
		done <- err
	}()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("ViewCommand: got %v, want the cancel error", err)
		}
	case <-time.After(viewCheckTimeout / 2):
		t.Fatal("ViewCommand did not return when ctx ended")
	}
}

func TestRexPasteBuffer(t *testing.T) {
	m, _ := privateMux(t, nil)
	// With echo off, the screen shows only what cat -v read. With icrnl off, a
	// CR reaches cat as ^M. C-j ends the line in both cases.
	for _, tc := range []struct {
		name, setup, text, want string
		bracketed               bool
	}{
		{"bracketed", `printf '\033[?2004h'; `, "/tmp/a.png /tmp/b.png", "^[[200~/tmp/a.png /tmp/b.png^[[201~", true},
		{"unbracketed", "", "/tmp/a.png /tmp/b.png", "/tmp/a.png /tmp/b.png", false},
		{"unbracketed LF becomes CR", "", "a\nb", "a^Mb", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			block := newBlock(t, m, tc.setup+"stty -echo -icrnl; echo ready; exec cat -v", 0, 0)
			screen := func() string {
				s, err := m.CapturePane(ctx, block, mux.CaptureOpts{})
				if err != nil {
					t.Fatal(err)
				}
				return s
			}
			waitFor(t, "the program to start", func() bool { return strings.Contains(screen(), "ready") })
			if err := m.PasteBuffer(ctx, block, tc.text); err != nil {
				t.Fatal(err)
			}
			if err := m.SendKeys(ctx, block, "C-j"); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "the paste printed by cat -v", func() bool { return strings.Contains(screen(), tc.want) })
			if got := strings.Contains(screen(), "[200~"); got != tc.bracketed {
				t.Fatalf("bracketed: got %v, want %v; screen %q", got, tc.bracketed, screen())
			}
		})
	}
}
