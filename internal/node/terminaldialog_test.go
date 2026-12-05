package node

import (
	"context"
	"encoding/json"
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

// The card is outside any turn too: an answer from an app that does not know
// the kind leaves the session at its prompt.
func TestAnsweredTerminalDialogLeavesTheSessionAtItsPrompt(t *testing.T) {
	d, srv := modTestNode(t)
	sid := atPrompt(t, d, srv)
	var out modEventResult
	modPost(t, context.Background(), srv.URL+"/claude/event", map[string]any{
		"event":   "TerminalDialog",
		"payload": map[string]any{"session_id": "s1", "cwd": "/w", "title": "Switch model?"},
	}, &out)
	waitFor(t, func() bool { return parked(d, sid) })

	done := make(chan struct{})
	go func() {
		modPost(t, context.Background(), srv.URL+"/claude/decision", map[string]any{"requestId": out.RequestID}, nil)
		close(done)
	}()
	params, _ := json.Marshal(map[string]any{"session_id": sid, "option_value": "allow"})
	if _, err := d.handleSessionRespond(context.Background(), params); err != nil {
		t.Fatal(err)
	}
	<-done
	waitFor(t, func() bool { return released(d, sid) })
	if s, _ := d.reg.Get(sid); !idleAtPrompt(d, sid) {
		t.Fatalf("status=%s interaction=%+v, want awaiting_input at the idle prompt", s.Status, s.Interaction)
	}
}
