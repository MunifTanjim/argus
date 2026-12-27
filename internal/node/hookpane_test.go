package node

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/MunifTanjim/argus/internal/adapter"
	"github.com/MunifTanjim/argus/internal/mux"
	"github.com/MunifTanjim/argus/internal/rexmux"
	"github.com/MunifTanjim/argus/internal/session"
)

func TestHookPane(t *testing.T) {
	type answer struct {
		pane string
		err  error
	}
	setup := func(answers ...answer) (*Node, *int) {
		d := newNode(map[session.TmuxServer]mux.Mux{})
		calls := 0
		d.paneOf = func(context.Context, int) (session.TmuxServer, string, error) {
			a := answers[min(calls, len(answers)-1)]
			calls++
			if a.pane == "" {
				return "", "", a.err
			}
			return session.TmuxServerArgus, a.pane, nil
		}
		return d, &calls
	}
	fromPID := context.WithValue(context.Background(), hookPeerKey{}, 42)
	reported := adapter.HookEvent{TmuxPane: "%0", TmuxSocket: "default"}

	for _, tc := range []struct {
		name       string
		answer     answer
		pane, sock string
	}{
		{"agent in the pane", answer{"%0", nil}, "%0", "argus"},
		{"agent in another pane", answer{"%3", nil}, "%3", "argus"},
		{"agent in no pane", answer{"", nil}, "", ""},
		{"lookup failed: reported pane kept", answer{"", errors.New("ps failed")}, "%0", "default"},
	} {
		d, _ := setup(tc.answer)
		got := d.hookPane(fromPID, reported)
		if got.TmuxPane != tc.pane || got.TmuxSocket != tc.sock {
			t.Errorf("%s: pane %q on %q, want %q on %q", tc.name, got.TmuxPane, got.TmuxSocket, tc.pane, tc.sock)
		}
	}

	t.Run("nothing to check", func(t *testing.T) {
		d, calls := setup(answer{"%3", nil})
		if got := d.hookPane(context.Background(), reported); got.TmuxPane != "%0" {
			t.Errorf("no peer: pane %q, want the reported %%0", got.TmuxPane)
		}
		if got := d.hookPane(fromPID, adapter.HookEvent{}); got.TmuxPane != "" {
			t.Errorf("no reported pane: pane %q, want none", got.TmuxPane)
		}
		if *calls != 0 {
			t.Errorf("paneOf ran %d times", *calls)
		}
	})

	t.Run("kept per process until its session ends", func(t *testing.T) {
		d, calls := setup(answer{"", errors.New("ps failed")}, answer{"%3", nil}, answer{"%5", nil})
		d.hookPane(fromPID, reported) // failed: not kept
		d.hookPane(fromPID, reported)
		if got := d.hookPane(fromPID, reported); got.TmuxPane != "%3" || *calls != 2 {
			t.Errorf("pane %q after %d lookups, want %%3 after 2", got.TmuxPane, *calls)
		}
		end := reported
		end.Event = "SessionEnd"
		d.hookPane(fromPID, end)
		if got := d.hookPane(fromPID, reported); got.TmuxPane != "%5" || *calls != 3 {
			t.Errorf("after SessionEnd: pane %q after %d lookups, want %%5 after 3", got.TmuxPane, *calls)
		}
	})
}

// The mod socket hands the node the PID of the process that connected.
func TestModPeerPID(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	t.Setenv("HOME", t.TempDir())

	d := newNode(map[session.TmuxServer]mux.Mux{})
	var pid atomic.Int64
	d.paneOf = func(_ context.Context, p int) (session.TmuxServer, string, error) {
		pid.Store(int64(p))
		return "", "", errors.New("not looked up in this test")
	}
	socket := shortSocket(t)
	serveNode(t, ctx, d, socket)

	client := modSocketClient(socket)
	body := `{"event":"UserPromptSubmit","tmuxPane":"%0","payload":{"session_id":"s1"}}`
	var res *http.Response
	waitFor(t, func() bool {
		var err error
		res, err = client.Post("http://argus/claude/event", "application/json", strings.NewReader(body))
		return err == nil
	})
	res.Body.Close()
	if pid.Load() != int64(os.Getpid()) {
		t.Fatalf("pid = %d, want %d", pid.Load(), os.Getpid())
	}
}

// A mod event from a Rex block carries the block, not a tmux pane.
func TestModEventFromRexBlock(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	t.Setenv("HOME", t.TempDir())

	d := newNode(map[session.TmuxServer]mux.Mux{})
	d.paneOf = func(context.Context, int) (session.TmuxServer, string, error) {
		return "", "", errors.New("not looked up in this test")
	}
	socket := shortSocket(t)
	serveNode(t, ctx, d, socket)

	client := modSocketClient(socket)
	body := `{"event":"UserPromptSubmit","rexBlock":"block:1","rexServer":"` + rexmux.PrivateServerURL() + `","payload":{"session_id":"s1"}}`
	waitFor(t, func() bool {
		res, err := client.Post("http://argus/claude/event", "application/json", strings.NewReader(body))
		if err != nil {
			return false
		}
		res.Body.Close()
		return true
	})
	for _, s := range d.reg.Snapshot() {
		if s.AgentSessionID == "s1" {
			if s.Tmux.PaneID != "block:1" || s.Tmux.Server != session.TmuxServerRexArgus {
				t.Fatalf("pane %q on %q, want block:1 on rex-argus", s.Tmux.PaneID, s.Tmux.Server)
			}
			return
		}
	}
	t.Fatal("no session s1")
}
