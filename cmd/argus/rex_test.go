package main

import (
	"context"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/creack/pty"

	"github.com/MunifTanjim/argus/internal/mux"
	"github.com/MunifTanjim/argus/internal/rex"
	"github.com/MunifTanjim/argus/internal/rexmux"
)

// rexBlockSize reads the block's terminal size with a control call on the
// server, which has only the test's session.
func rexBlockSize(t *testing.T, sock, block string) (int, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	c, err := rex.Dial(ctx, sock, "argus-test")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var sl struct {
		Sessions []struct {
			SessionID string `json:"session_id"`
		} `json:"sessions"`
	}
	if err := c.Call(ctx, "session.list", nil, &sl); err != nil {
		t.Fatal(err)
	}
	if len(sl.Sessions) != 1 {
		t.Fatalf("sessions: got %d, want 1", len(sl.Sessions))
	}
	sid := sl.Sessions[0].SessionID
	if err := c.Call(ctx, "session.attach", map[string]string{"session_id": sid}, nil); err != nil {
		t.Fatal(err)
	}
	var sz struct {
		Columns int `json:"columns"`
		Rows    int `json:"rows"`
	}
	req := map[string]any{"session_id": sid, "block_id": block, "method": "size"}
	if err := c.Call(ctx, "block.method", req, &sz); err != nil {
		t.Fatal(err)
	}
	return sz.Columns, sz.Rows
}

// stopRexAt stops the Rex server on sock at the end of the test.
func stopRexAt(t *testing.T, sock string) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if c, err := rex.Dial(ctx, sock, "argus-test"); err == nil {
			_ = c.Call(ctx, "server.stop", nil, nil)
			_ = c.Close()
		}
	})
}

func TestRexAttachInPTY(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a Rex server")
	}
	bin := rexmux.FindBinary("")
	if bin == "" {
		t.Skip("no rex binary")
	}
	dir := shortTempDir(t)
	sock := filepath.Join(dir, "rex.sock")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rexmux.StartPrivate(ctx, bin, dir); err != nil {
		t.Fatal(err)
	}
	stopRexAt(t, sock)
	m := rexmux.New(rexmux.Options{Socket: sock, Private: true})
	t.Cleanup(m.Close)
	block, err := m.NewSession(ctx, mux.NewSessionOpts{
		Name: "attach", Command: "sh", Args: []string{"-c", "printf ready; while read l; do echo got:$l; done"}, Width: 80, Height: 24,
	})
	if err != nil {
		t.Fatal(err)
	}

	cmd := argusCommand(nil, "rex", "attach", "--socket", sock, "--block", block)
	stderr := &syncBuffer{}
	cmd.Stderr = stderr // pty.StartWithSize keeps a set Stderr
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: 100, Rows: 30})
	if err != nil {
		t.Fatal(err)
	}
	defer ptmx.Close()
	out := &syncBuffer{}
	go func() { _, _ = io.Copy(out, ptmx) }()
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-exited
	})

	waitFor(t, `"ready" on the PTY`, 2*time.Second, func() bool { return strings.Contains(out.String(), "ready") }, out.String)
	if _, err := ptmx.Write([]byte("hi\r")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, `"got:hi" on the PTY`, 2*time.Second, func() bool { return strings.Contains(out.String(), "got:hi") }, out.String)

	if err := pty.Setsize(ptmx, &pty.Winsize{Cols: 90, Rows: 20}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the block size 90×20", 2*time.Second, func() bool {
		c, r := rexBlockSize(t, sock, block)
		return c == 90 && r == 20
	}, out.String)

	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-exited:
		exited <- err // for the cleanup
		if err != nil {
			t.Fatalf("argus rex attach after SIGTERM: %v; stderr: %q", err, stderr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("argus rex attach did not exit after SIGTERM; output: %q", out.String())
	}

	if s := stderr.String(); s != "" {
		t.Fatalf("argus rex attach stderr: %q", s)
	}
	// The terminal gets its modes back, and its main screen. The view does
	// not enter the alternate screen, so the scrollback of the node's view
	// stays.
	waitFor(t, "the mode reset at the end of the output", 2*time.Second, func() bool {
		return strings.HasSuffix(out.String(), attachReset+ansi.ResetModeAltScreenSaveCursor)
	}, out.String)
	if strings.Contains(out.String(), ansi.SetModeAltScreenSaveCursor) {
		t.Errorf("output %q enters the alternate screen", out.String())
	}
	if !strings.HasPrefix(out.String(), ansi.SetModeFocusEvent) {
		t.Errorf("output %q does not start with focus reporting on", out.String())
	}

	panes, err := m.ListPanes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(panes, func(p mux.Pane) bool { return p.PaneID == block && !p.Dead }) {
		t.Fatalf("the block is gone after attach ended: %+v", panes)
	}
}
