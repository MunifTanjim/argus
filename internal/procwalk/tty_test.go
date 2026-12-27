package procwalk

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"testing"

	"github.com/MunifTanjim/argus/internal/mux"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/tmux"
)

func TestNormalizeTTY(t *testing.T) {
	for in, want := range map[string]string{
		"/dev/ttys002": "ttys002",
		"ttys002\n":    "ttys002",
		"pts/3":        "pts/3",
		"??":           "",
		"?\n":          "",
		"":             "",
	} {
		if got := NormalizeTTY(in); got != want {
			t.Errorf("NormalizeTTY(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPaneOnTTY(t *testing.T) {
	panes := []mux.Pane{{PaneID: "%7", TTY: "/dev/ttys003"}, {PaneID: "%8", TTY: "/dev/ttys004", Dead: true}}
	for _, tc := range []struct {
		tty  string
		want string
	}{
		{"ttys003", "%7"},
		{"ttys009", ""},
		{"ttys004", ""}, // dead
		{"", ""},
	} {
		if got, _ := paneOnTTY(panes, tc.tty); got != tc.want {
			t.Errorf("paneOnTTY(%q) = %q, want %q", tc.tty, got, tc.want)
		}
	}
}

func TestPaneOf(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	ctx := context.Background()
	c := tmux.New("procwalk-test-" + strconv.Itoa(os.Getpid()))
	t.Cleanup(func() { _ = c.KillServer(context.Background()) })
	pane, err := c.NewSession(ctx, tmux.NewSessionOpts{Name: "s", Command: "/bin/sh"})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	panes, err := c.ListPanes(ctx)
	if err != nil || len(panes) != 1 {
		t.Fatalf("ListPanes: err=%v len=%d", err, len(panes))
	}
	clients := map[session.TmuxServer]mux.Mux{session.TmuxServerArgus: c}

	server, got, err := PaneOf(ctx, clients, panes[0].PanePID)
	if err != nil || server != session.TmuxServerArgus || got != pane {
		t.Errorf("pane's shell: (%q, %q, %v), want (%q, %q)", server, got, err, session.TmuxServerArgus, pane)
	}
	// This test process runs in no pane on that server.
	if server, got, err := PaneOf(ctx, clients, os.Getpid()); err != nil || got != "" {
		t.Errorf("test process: (%q, %q, %v), want no pane", server, got, err)
	}
}

// TestPaneTTY checks that a pane with no terminal, such as a dead Rex block,
// gives no TTY, so it never matches a process with no terminal.
func TestPaneTTY(t *testing.T) {
	for _, c := range []struct {
		tty  string
		want string
		ok   bool
	}{
		{"/dev/ttys003", "ttys003", true},
		{"pts/3", "pts/3", true},
		{"", "", false},
		{"??", "", false},
	} {
		got, ok := PaneTTY(mux.Pane{PaneID: "p", TTY: c.tty})
		if got != c.want || ok != c.ok {
			t.Errorf("PaneTTY(%q) = (%q, %v), want (%q, %v)", c.tty, got, ok, c.want, c.ok)
		}
	}
}

// TestTTYs checks that TTYs reads the terminal of a live pid and skips a pid
// that is gone.
func TestTTYs(t *testing.T) {
	self := os.Getpid()
	want, err := TTY(context.Background(), self)
	if err != nil {
		t.Fatal(err)
	}
	got := TTYs(context.Background(), []int{self, 999999})
	if got[self] != want {
		t.Errorf("TTYs[self] = %q, want %q", got[self], want)
	}
	if _, ok := got[999999]; ok {
		t.Error("TTYs has an entry for a pid that is gone")
	}
}
