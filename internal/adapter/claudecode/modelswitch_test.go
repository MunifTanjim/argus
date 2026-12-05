package claudecode

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/adapter"
	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/modbridge"
	"github.com/MunifTanjim/argus/internal/session"
)

func switchEvent(sessionID string, warm bool) adapter.HookEvent {
	payload, _ := json.Marshal(map[string]any{
		"hook_event_name":           "PreModelSwitch",
		"session_id":                sessionID,
		"from_model":                "claude-sonnet-5-5",
		"to_model":                  "claude-opus-5-5",
		"context_tokens":            355600,
		"prompt_cache_warm":         warm,
		"estimated_cache_write_usd": 6.11,
	})
	return adapter.HookEvent{Event: "PreModelSwitch", Payload: payload}
}

func TestIsModelCommand(t *testing.T) {
	for text, want := range map[string]bool{
		"/model opus":       true,
		"/model sonnet[1m]": true,
		"  /model haiku  ":  true,
		"/model":            false, // opens Claude's own picker
		"/model ":           false,
		"/modelx opus":      false,
		"/effort high":      false,
		"model opus":        false,
		"":                  false,
	} {
		if got := isModelCommand(text); got != want {
			t.Errorf("isModelCommand(%q) = %v, want %v", text, got, want)
		}
	}
}

func TestSwitchExpectIsSpentOnce(t *testing.T) {
	now := time.Now()
	var s switchExpect
	if s.take("s1", now) {
		t.Fatal("took an expectation nobody set")
	}
	s.expect("s1", now)
	if !s.take("s1", now.Add(time.Second)) {
		t.Fatal("did not take a fresh expectation")
	}
	if s.take("s1", now.Add(time.Second)) {
		t.Fatal("took an expectation twice")
	}
	s.expect("s1", now)
	if s.take("s1", now.Add(switchWindow+time.Second)) {
		t.Fatal("took a stale expectation")
	}
	s.expect("s1", now)
	if s.take("s2", now) {
		t.Fatal("took another session's expectation")
	}
	// A nil set and an empty id are harmless.
	var nilSet *switchExpect
	nilSet.expect("s1", now)
	if nilSet.take("s1", now) {
		t.Fatal("a nil set took one")
	}
	s.expect("", now)
	if s.take("", now) {
		t.Fatal("took an expectation for no session")
	}
}

func TestShouldBlockModelSwitch(t *testing.T) {
	a := New().(*ccAdapter)
	if !a.ShouldBlock(adapter.HookEvent{Event: "PermissionRequest"}) {
		t.Error("a permission request must still block")
	}
	if a.ShouldBlock(adapter.HookEvent{Event: "Stop"}) {
		t.Error("Stop must not block")
	}
	// Nothing asked for it: Claude's own dialog is the only one.
	if a.ShouldBlock(switchEvent("s1", true)) {
		t.Error("a switch argus did not ask for was parked")
	}
	// Asked for, but the cache is cold: Claude shows no dialog.
	a.switches.expect("s1", time.Now())
	if a.ShouldBlock(switchEvent("s1", false)) {
		t.Error("a switch with a cold cache was parked")
	}
	// Asked for with the cache warm: parked, once.
	a.switches.expect("s1", time.Now())
	if !a.ShouldBlock(switchEvent("s1", true)) {
		t.Error("a switch argus asked for, cache warm, was not parked")
	}
	if a.ShouldBlock(switchEvent("s1", true)) {
		t.Error("the expectation was not spent")
	}
	// A switch typed in a pane's terminal is Claude's alone, as with no pane.
	ev := switchEvent("s1", true)
	ev.TmuxPane = "%3"
	if a.ShouldBlock(ev) {
		t.Error("a switch typed in a pane was parked")
	}
}

// fakeMod is a mod that takes every command sent to session s1. ran says it
// acks each as ran, not as accepted to run later: a /model whose switch waits
// on argus is still running when the ack window ends.
func fakeMod(t *testing.T, a *ccAdapter, ran bool) {
	t.Helper()
	a.bridge = modbridge.New(time.Minute, time.Second, func(string) {})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		for ctx.Err() == nil {
			for _, c := range a.bridge.Wait(ctx, "s1", time.Second, nil) {
				a.bridge.Ack(c.ID, "", ran, nil)
			}
		}
	}()
	for end := time.Now().Add(time.Second); !a.bridge.Reachable("s1"); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the fake mod never polled")
		}
	}
}

func TestSendPromptExpectsAModelSwitch(t *testing.T) {
	a := New().(*ccAdapter)
	fakeMod(t, a, false)
	sess := session.Session{ID: "n:%1", AgentSessionID: "s1"}
	if err := a.SendPrompt(context.Background(), sess, "/model opus"); err != nil {
		t.Fatal(err)
	}
	if !a.ShouldBlock(switchEvent("s1", true)) {
		t.Error("a /model prompt did not raise an expectation")
	}
	for _, text := range []string{"/model", "/effort high", "hello"} {
		_ = a.SendPrompt(context.Background(), sess, text)
		if a.ShouldBlock(switchEvent("s1", true)) {
			t.Errorf("%q raised an expectation", text)
		}
	}
}

// A /model that never reached the mod raises no switch, so a later /model
// typed in the terminal must not be taken for argus's.
func TestSendPromptFailureForgetsTheSwitch(t *testing.T) {
	a := New().(*ccAdapter) // no mod bridge: the send fails
	sess := session.Session{ID: "n:%1", AgentSessionID: "s1"}
	if err := a.SendPrompt(context.Background(), sess, "/model opus"); err == nil {
		t.Fatal("the send did not fail")
	}
	if a.switches.take("s1", time.Now()) {
		t.Error("a /model that failed to send left an expectation")
	}
}

// A /model that already ran, as one with a cold cache or a bad name does,
// raised no switch for argus, so its expectation must not outlive it.
func TestSendPromptThatRanForgetsTheSwitch(t *testing.T) {
	a := New().(*ccAdapter)
	fakeMod(t, a, true)
	sess := session.Session{ID: "n:%1", AgentSessionID: "s1"}
	if err := a.SendPrompt(context.Background(), sess, "/model opuss"); err != nil {
		t.Fatal(err)
	}
	if a.switches.take("s1", time.Now()) {
		t.Error("a /model that already ran left an expectation")
	}
}

func TestModelSwitchInteraction(t *testing.T) {
	ix, _ := PermissionPrompt(switchEvent("s1", true))
	if ix == nil {
		t.Fatal("no interaction for a model switch")
	}
	if ix.Kind != session.InteractionPermission || ix.Title != "Switch model?" {
		t.Errorf("kind/title = %q/%q", ix.Kind, ix.Title)
	}
	for _, want := range []string{"cached for the current model", "**Opus 5.5**", "355.6k tokens", "$6.11"} {
		if !strings.Contains(ix.Message, want) {
			t.Errorf("message missing %q in %q", want, ix.Message)
		}
	}
	if len(ix.Options) != 2 || ix.Options[0].Value != "allow" || ix.Options[1].Value != "deny" ||
		!strings.Contains(ix.Options[0].Label, "Opus 5.5") {
		t.Errorf("options = %+v", ix.Options)
	}
	for _, o := range ix.Options {
		if o.Reject {
			t.Errorf("option %q asks for a reason; a switch needs none", o.Label)
		}
	}
	// No tokens or price known: the message still reads.
	raw, _ := json.Marshal(map[string]any{"hook_event_name": "PreModelSwitch", "to_model": "claude-opus-5-5"})
	bare, _ := PermissionPrompt(adapter.HookEvent{Event: "PreModelSwitch", Payload: raw})
	if strings.Contains(bare.Message, "tokens") || strings.Contains(bare.Message, "$") {
		t.Errorf("unknown cost shown: %q", bare.Message)
	}
}

func TestModelSwitchPayloadAndDecision(t *testing.T) {
	tool, input := PermissionPayload(switchEvent("s1", true))
	if tool != modelSwitchTool || input != nil {
		t.Errorf("payload = %q, %s", tool, input)
	}
	a := New()
	for _, tc := range []struct {
		p    api.RespondParams
		want string
	}{
		{api.RespondParams{OptionValue: "allow"}, `"permissionDecision":"allow"`},
		{api.RespondParams{OptionValue: "deny"}, `"permissionDecision":"deny"`},
		{api.RespondParams{Behavior: "allow"}, `"permissionDecision":"allow"`},
		{api.RespondParams{}, `"permissionDecision":"ask"`},
		{api.RespondParams{OptionValue: "acceptEdits"}, `"permissionDecision":"ask"`},
	} {
		out := a.FormatDecision(tool, input, tc.p)
		if !strings.Contains(out, tc.want) || !strings.Contains(out, `"hookEventName":"PreModelSwitch"`) {
			t.Errorf("%+v -> %s, want %s", tc.p, out, tc.want)
		}
	}
	deny := a.FormatDecision(tool, input, api.RespondParams{OptionValue: "deny"})
	if !strings.Contains(deny, "permissionDecisionReason") {
		t.Errorf("a deny names no reason: %s", deny)
	}
	allow := a.FormatDecision(tool, input, api.RespondParams{OptionValue: "allow"})
	if strings.Contains(allow, "permissionDecisionReason") {
		t.Errorf("an allow carries a reason: %s", allow)
	}
	// A permission request is still formatted as before.
	perm := a.FormatDecision("Bash", nil, api.RespondParams{Behavior: "allow"})
	if !strings.Contains(perm, `"hookEventName":"PermissionRequest"`) {
		t.Errorf("permission request output changed: %s", perm)
	}
}
