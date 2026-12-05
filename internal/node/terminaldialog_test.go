package node

import (
	"context"
	"testing"

	"github.com/MunifTanjim/argus/internal/adapter/claudecode"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
)

func TestTerminalDialogIsParkedAndCancelled(t *testing.T) {
	d, srv := modTestNode(t)
	var out modEventResult
	modPost(t, context.Background(), srv.URL+"/claude/event", map[string]any{
		"event":   "TerminalDialog",
		"payload": map[string]any{"session_id": "s1", "cwd": "/w", "title": "Switch model?"},
	}, &out)
	if out.RequestID == "" {
		t.Fatalf("event = %+v, want a request", out)
	}
	sid := registry.AgentSessionKey(claudecode.Agent, "s1")
	waitFor(t, func() bool {
		s, _ := d.reg.Get(sid)
		return s.Interaction != nil && s.Interaction.Kind == session.InteractionTerminal &&
			s.Status == session.StatusAwaitingInput
	})
	modPost(t, context.Background(), srv.URL+"/claude/cancel", map[string]any{"requestId": out.RequestID}, nil)
	waitFor(t, func() bool { s, _ := d.reg.Get(sid); return s.Interaction == nil })
}
