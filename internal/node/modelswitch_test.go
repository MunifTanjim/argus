package node

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MunifTanjim/argus/internal/adapter"
	"github.com/MunifTanjim/argus/internal/adapter/claudecode"
	"github.com/MunifTanjim/argus/internal/modbridge"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
)

// sendModel is argus sending "/model opus" to Claude session s1, taken by a
// mod that acks it as accepted: its switch waits on argus past the ack window.
func sendModel(t *testing.T, d *Node, srv *httptest.Server) {
	t.Helper()
	p, ok := d.adapters[claudecode.Agent].(adapter.Prompter)
	if !ok {
		t.Fatal("the claude adapter does not send prompts")
	}
	go func() {
		var r struct {
			Commands []modbridge.Command `json:"commands"`
		}
		modPost(t, context.Background(), srv.URL+"/claude/poll", map[string]any{"sessionId": "s1"}, &r)
		for _, c := range r.Commands {
			modPost(t, context.Background(), srv.URL+"/claude/ack", map[string]any{"id": c.ID}, nil)
		}
	}()
	bridge := d.adapterFor(claudecode.Agent).(adapter.ModBridged).ModBridge()
	waitFor(t, func() bool { return bridge.Reachable("s1") })
	if err := p.SendPrompt(context.Background(), session.Session{ID: "n:s1", AgentSessionID: "s1"}, "/model opus"); err != nil {
		t.Fatal(err)
	}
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
			sendModel(t, d, srv)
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
	sendModel(t, d, srv)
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

// A switch argus asked for in a pane session waits for argus's answer through
// the hook, as with no pane: no keys are typed.
func TestModelSwitchAskedInArgusInAPaneIsAnsweredInArgus(t *testing.T) {
	d, srv := modTestNode(t)
	sendModel(t, d, srv)
	out := preModelSwitchInPane(t, srv)
	if out.RequestID == "" {
		t.Fatalf("a switch argus asked for was not parked: %+v", out)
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
	got := make(chan modDecisionResult, 1)
	go func() {
		var res modDecisionResult
		modPost(t, context.Background(), srv.URL+"/claude/decision", map[string]any{"requestId": out.RequestID}, &res)
		got <- res
	}()
	params, _ := json.Marshal(map[string]any{"session_id": sid, "option_value": "allow"})
	if _, err := d.handleSessionRespond(context.Background(), params); err != nil {
		t.Fatal(err)
	}
	if res := <-got; !res.Done || !strings.Contains(res.Output, `"permissionDecision":"allow"`) {
		t.Fatalf("decision = %+v, want done with allow", res)
	}
}

// A switch typed in the terminal of a pane session is Claude's alone.
func TestModelSwitchTypedInAPaneIsLeftToClaude(t *testing.T) {
	d, srv := modTestNode(t)
	if out := preModelSwitchInPane(t, srv); out.RequestID != "" {
		t.Fatalf("a switch typed in a pane was parked: %+v", out)
	}
	for _, s := range d.reg.Snapshot() {
		if s.Interaction != nil {
			t.Errorf("session %s has interaction %+v, want none", s.ID, s.Interaction)
		}
	}
}

// atPrompt puts session s1 at its prompt, as a turn's Stop does.
func atPrompt(t *testing.T, d *Node, srv *httptest.Server) string {
	t.Helper()
	modPost(t, context.Background(), srv.URL+"/claude/event", map[string]any{
		"event":   "Stop",
		"payload": map[string]any{"session_id": "s1", "cwd": "/w", "stop_hook_active": false},
	}, nil)
	sid := registry.AgentSessionKey(claudecode.Agent, "s1")
	waitFor(t, func() bool { return idleAtPrompt(d, sid) })
	return sid
}

func idleAtPrompt(d *Node, sid string) bool {
	s, _ := d.reg.Get(sid)
	return s.Status == session.StatusAwaitingInput && s.Interaction != nil &&
		s.Interaction.Kind == session.InteractionIdle
}

// A switch is asked outside any turn: answering it resumes nothing, so the
// session stays at its prompt instead of showing as working.
func TestAnsweredModelSwitchLeavesTheSessionAtItsPrompt(t *testing.T) {
	for _, answer := range []string{"allow", "deny"} {
		t.Run(answer, func(t *testing.T) {
			d, srv := modTestNode(t)
			sid := atPrompt(t, d, srv)
			sendModel(t, d, srv)
			out := preModelSwitch(t, srv, true)
			waitFor(t, func() bool { return parked(d, sid) })

			done := make(chan struct{})
			go func() {
				modPost(t, context.Background(), srv.URL+"/claude/decision", map[string]any{"requestId": out.RequestID}, nil)
				close(done)
			}()
			params, _ := json.Marshal(map[string]any{"session_id": sid, "option_value": answer})
			if _, err := d.handleSessionRespond(context.Background(), params); err != nil {
				t.Fatal(err)
			}
			<-done
			waitFor(t, func() bool { return released(d, sid) })
			if s, _ := d.reg.Get(sid); !idleAtPrompt(d, sid) {
				t.Fatalf("after %s: status=%s interaction=%+v, want awaiting_input at the idle prompt", answer, s.Status, s.Interaction)
			}
		})
	}
}
