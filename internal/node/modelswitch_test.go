package node

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MunifTanjim/argus/internal/adapter"
	"github.com/MunifTanjim/argus/internal/adapter/claudecode"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
)

// sendModel is argus sending "/model opus" to Claude session s1.
func sendModel(t *testing.T, d *Node) {
	t.Helper()
	p, ok := d.adapters[claudecode.Agent].(adapter.Prompter)
	if !ok {
		t.Fatal("the claude adapter does not send prompts")
	}
	// The send itself fails with no mod to take it; the switch is still expected.
	_ = p.SendPrompt(context.Background(), session.Session{ID: "n:s1", AgentSessionID: "s1"}, "/model opus")
}

// preModelSwitch is Claude's PreModelSwitch event for session s1, and what the
// node answers it with.
func preModelSwitch(t *testing.T, srv *httptest.Server, warm bool) modEventResult {
	t.Helper()
	var out modEventResult
	modPost(t, context.Background(), srv.URL+"/claude/event", map[string]any{
		"event": "PreModelSwitch",
		"payload": map[string]any{
			"session_id": "s1", "cwd": "/w", "hook_event_name": "PreModelSwitch",
			"from_model": "claude-sonnet-5-5", "to_model": "claude-opus-5-5",
			"context_tokens": 355600, "prompt_cache_warm": warm, "estimated_cache_write_usd": 6.11,
		},
	}, &out)
	return out
}

func TestModelSwitchAskedInArgusIsAnsweredInArgus(t *testing.T) {
	for _, tc := range []struct{ answer, want string }{
		{"allow", `"permissionDecision":"allow"`},
		{"deny", `"permissionDecision":"deny"`},
	} {
		t.Run(tc.answer, func(t *testing.T) {
			d, srv := modTestNode(t)
			sendModel(t, d)
			out := preModelSwitch(t, srv, true)
			if out.RequestID == "" {
				t.Fatalf("a switch argus asked for was not parked: %+v", out)
			}
			sid := registry.AgentSessionKey(claudecode.Agent, "s1")
			waitFor(t, func() bool { return parked(d, sid) })

			s, _ := d.reg.Get(sid)
			if s.Interaction == nil || s.Interaction.Title != "Switch model?" ||
				s.Interaction.Kind != session.InteractionPermission {
				t.Fatalf("interaction = %+v, want the Switch model? question", s.Interaction)
			}
			if !strings.Contains(s.Interaction.Message, "Opus 5.5") {
				t.Errorf("message = %q", s.Interaction.Message)
			}

			got := make(chan modDecisionResult, 1)
			go func() {
				var res modDecisionResult
				modPost(t, context.Background(), srv.URL+"/claude/decision", map[string]any{"requestId": out.RequestID}, &res)
				got <- res
			}()
			params, _ := json.Marshal(map[string]any{"session_id": sid, "option_value": tc.answer})
			if _, err := d.handleSessionRespond(context.Background(), params); err != nil {
				t.Fatal(err)
			}
			res := <-got
			if !res.Done || !strings.Contains(res.Output, tc.want) ||
				!strings.Contains(res.Output, `"hookEventName":"PreModelSwitch"`) {
				t.Fatalf("decision = %+v, want done with %s", res, tc.want)
			}
			waitFor(t, func() bool { return promptCleared(d, sid) })
		})
	}
}

// A switch typed in the terminal, or one with a cold cache, raises no question:
// the hook returns at once and Claude's own flow runs.
func TestModelSwitchNotAskedInArgusIsLeftToClaude(t *testing.T) {
	d, srv := modTestNode(t)
	if out := preModelSwitch(t, srv, true); out.RequestID != "" {
		t.Errorf("a switch argus did not ask for was parked: %+v", out)
	}
	sendModel(t, d)
	if out := preModelSwitch(t, srv, false); out.RequestID != "" {
		t.Errorf("a switch with a cold cache was parked: %+v", out)
	}
	s, _ := d.reg.Get(registry.AgentSessionKey(claudecode.Agent, "s1"))
	if s.Interaction != nil {
		t.Errorf("interaction = %+v, want none", s.Interaction)
	}
}

// preModelSwitchInPane is the PreModelSwitch event of session s1 in tmux pane %3.
func preModelSwitchInPane(t *testing.T, srv *httptest.Server) modEventResult {
	t.Helper()
	var out modEventResult
	modPost(t, context.Background(), srv.URL+"/claude/event", map[string]any{
		"event":    "PreModelSwitch",
		"tmuxPane": "%3",
		"payload": map[string]any{
			"session_id": "s1", "cwd": "/w", "hook_event_name": "PreModelSwitch",
			"to_model": "claude-opus-5-5", "prompt_cache_warm": true, "context_tokens": 1000,
		},
	}, &out)
	return out
}

// In a pane the question shows in argus while Claude draws its own dialog: the
// hook is not held, and the mod takes the question down once the dialog is done.
func TestModelSwitchInAPaneIsAskedInBothPlaces(t *testing.T) {
	d, srv := modTestNode(t)
	sendModel(t, d)
	out := preModelSwitchInPane(t, srv)
	if out.RequestID == "" || !out.Keys {
		t.Fatalf("event = %+v, want a request answered by keys", out)
	}
	var sid string
	waitFor(t, func() bool {
		for _, s := range d.reg.Snapshot() {
			if s.AgentSessionID == "s1" && s.Interaction != nil && s.Interaction.Title == "Switch model?" {
				sid = s.ID
				return true
			}
		}
		return false
	})
	if s, _ := d.reg.Get(sid); !s.Controllable() {
		t.Fatalf("session %+v has no pane", s)
	}
	// The dialog was answered in Claude: the mod takes argus's question down.
	modPost(t, context.Background(), srv.URL+"/claude/cancel", map[string]any{"requestId": out.RequestID}, nil)
	waitFor(t, func() bool { s, _ := d.reg.Get(sid); return s.Interaction == nil })
}

// An answer in argus clears the question at once; with no tmux here, typing it
// into the pane fails and is only logged.
func TestModelSwitchInAPaneAnsweredInArgus(t *testing.T) {
	d, srv := modTestNode(t)
	sendModel(t, d)
	out := preModelSwitchInPane(t, srv)
	if !out.Keys {
		t.Fatalf("event = %+v, want keys", out)
	}
	var sid string
	waitFor(t, func() bool {
		for _, s := range d.reg.Snapshot() {
			if s.AgentSessionID == "s1" && s.Interaction != nil {
				sid = s.ID
				return true
			}
		}
		return false
	})
	params, _ := json.Marshal(map[string]any{"session_id": sid, "option_value": "allow"})
	if _, err := d.handleSessionRespond(context.Background(), params); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { s, _ := d.reg.Get(sid); return s.Interaction == nil })
	d.modPermsMu.Lock()
	n := len(d.modPerms)
	d.modPermsMu.Unlock()
	if n != 0 {
		t.Errorf("%d requests still held after the answer", n)
	}
}

// A switch typed in the terminal of a pane session shows in argus too.
func TestModelSwitchTypedInAPaneShowsInArgus(t *testing.T) {
	_, srv := modTestNode(t)
	if out := preModelSwitchInPane(t, srv); out.RequestID == "" || !out.Keys {
		t.Fatalf("event = %+v, want a request answered by keys", out)
	}
}
