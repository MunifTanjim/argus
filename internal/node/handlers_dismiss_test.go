package node

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/MunifTanjim/argus/internal/adapter"
	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/mux"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/tmux"
)

type fakeDismisser struct {
	adapter.Adapter
	called bool
}

func (f *fakeDismisser) Dismiss(context.Context, session.Session) error { f.called = true; return nil }
func (f *fakeDismisser) IsHeadless() bool                               { return true }

// A paneless session is removed via the unified sessions.kill verb, unconditionally
// (matching pane kill for other agents) regardless of its status or interaction.
func TestHandleSessionKillDismissesPanelessSession(t *testing.T) {
	fd := &fakeDismisser{}
	d := newNode(map[session.TmuxServer]mux.Mux{})
	d.adapters["opencode"] = fd

	set := func(status session.Status, in *session.Interaction) session.Session {
		s, _ := d.reg.ApplyHook(registry.HookUpdate{
			Agent:              "opencode",
			AgentSessionID:     "ses_1",
			Status:             status,
			Interaction:        in,
			ReplaceInteraction: true,
		})
		return s
	}
	call := func(id string) error {
		params, _ := json.Marshal(api.SessionRef{SessionID: id})
		_, err := d.handleSessionKill(context.Background(), params)
		return err
	}

	cases := []struct {
		name   string
		status session.Status
		in     *session.Interaction
	}{
		{"idle", session.StatusAwaitingInput, &session.Interaction{Kind: session.InteractionIdle}},
		{"working", session.StatusWorking, nil},
		{"permission", session.StatusAwaitingInput, &session.Interaction{Kind: session.InteractionPermission}},
		{"question", session.StatusAwaitingInput, &session.Interaction{Kind: session.InteractionQuestion}},
	}
	for _, tc := range cases {
		fd.called = false
		s := set(tc.status, tc.in)
		if err := call(s.ID); err != nil || !fd.called {
			t.Fatalf("%s: want unconditional dismiss, got err=%v called=%v", tc.name, err, fd.called)
		}
	}
}

func TestKillsViewerPane(t *testing.T) {
	for _, tc := range []struct {
		name string
		s    session.Session
		want bool
	}{
		{"argus server pane", session.Session{Tmux: session.TmuxLocation{Server: session.TmuxServerArgus, PaneID: "%3"}}, true},
		{"user's own pane", session.Session{Tmux: session.TmuxLocation{Server: session.TmuxServerDefault, PaneID: "%3"}}, false},
		{"no pane", session.Session{}, false},
	} {
		if got := killsViewerPane(tc.s); got != tc.want {
			t.Errorf("%s: killsViewerPane = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestHandleSessionKillKeepsUserPane(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		server    session.TmuxServer
		paneAlive bool
	}{
		{session.TmuxServerDefault, true},
		{session.TmuxServerArgus, false},
	} {
		c, _ := newTestClientSocket(t)
		paneID, err := c.NewSession(ctx, tmux.NewSessionOpts{Name: "u", Cwd: t.TempDir(), Command: "sleep", Args: []string{"300"}})
		if err != nil {
			t.Fatal(err)
		}
		fd := &fakeDismisser{}
		d := newNode(map[session.TmuxServer]mux.Mux{tc.server: c})
		d.adapters["pi"] = fd
		s, _ := d.reg.ApplyHook(registry.HookUpdate{
			Agent: "pi", AgentSessionID: "p1", Server: tc.server, PaneID: paneID,
			Input: session.InputAPI, Status: session.StatusAwaitingInput,
		})
		params, _ := json.Marshal(api.SessionRef{SessionID: s.ID})
		if _, err := d.handleSessionKill(ctx, params); err != nil || !fd.called {
			t.Fatalf("%s: kill err=%v dismissed=%v", tc.server, err, fd.called)
		}
		panes, _ := c.ListPanes(ctx)
		alive := false
		for _, p := range panes {
			if p.PaneID == paneID {
				alive = true
			}
		}
		if alive != tc.paneAlive {
			t.Fatalf("%s: pane alive = %v, want %v", tc.server, alive, tc.paneAlive)
		}
	}
}
