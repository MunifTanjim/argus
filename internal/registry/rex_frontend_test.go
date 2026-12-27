package registry

import (
	"testing"

	"github.com/MunifTanjim/argus/internal/session"
)

// A pane on a Rex server is a Rex block, so its session has the rex frontend,
// also when discovery or a hook reports tmux.
func TestRexPaneFrontend(t *testing.T) {
	r := New()
	r.ReconcileSessions("a", []DiscoveredSession{
		{HasPane: true, Server: session.TmuxServerRexArgus, PaneID: "block:1", Frontend: session.FrontendTmux},
		{HasPane: true, Server: session.TmuxServerArgus, PaneID: "%1", Frontend: session.FrontendTmux},
	})
	got := map[string]session.Frontend{}
	for _, s := range r.Snapshot() {
		got[s.Tmux.PaneID] = s.Frontend
	}
	if got["block:1"] != session.FrontendRex || got["%1"] != session.FrontendTmux {
		t.Fatalf("frontends: %v", got)
	}

	s, _ := r.ApplyHook(HookUpdate{Agent: "b", AgentSessionID: "x", Server: session.TmuxServerRex, PaneID: "block:2", Frontend: session.FrontendTmux})
	if s.Frontend != session.FrontendRex {
		t.Fatalf("hook on a Rex block: frontend %q, want rex", s.Frontend)
	}
}
