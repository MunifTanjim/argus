package claudecode

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
)

func TestStatusFor(t *testing.T) {
	cases := map[string]session.Status{
		"SessionStart":     session.StatusIdle,
		"UserPromptSubmit": session.StatusWorking,
		"PreToolUse":       session.StatusWorking,
		"PostToolUse":      session.StatusWorking,
		"Notification":     session.StatusAwaitingInput,
		"Stop":             session.StatusAwaitingInput,
		"SessionEnd":       session.StatusDead,
	}
	for event, want := range cases {
		got, ok := statusFor(event)
		if !ok || got != want {
			t.Errorf("%s: want %q, got %q (ok=%v)", event, want, got, ok)
		}
	}
	if _, ok := statusFor("Whatever"); ok {
		t.Error("unknown event should not set status")
	}
}

func TestServerFromSocket(t *testing.T) {
	if session.ServerFor("argus", "%1") != session.TmuxServerArgus {
		t.Error("argus socket -> argus server")
	}
	if session.ServerFor("/private/tmp/tmux-501/default", "%1") != session.TmuxServerDefault {
		t.Error("default socket -> default server")
	}
}

func TestProcessHookDrivesStatus(t *testing.T) {
	reg := registry.New()
	reg.ReconcileSessions(Agent, []registry.DiscoveredSession{
		{HasPane: true, Server: session.TmuxServerDefault, PaneID: "%0", SessionName: "a", Frontend: session.FrontendTmux},
	})

	mk := func(event string) HookEvent {
		payload, _ := json.Marshal(map[string]string{
			"session_id":      "sess-1",
			"transcript_path": "/t/sess-1.jsonl",
			"cwd":             "/work",
		})
		return HookEvent{Event: event, TmuxPane: "%0", TmuxSocket: "default", Payload: payload}
	}

	got, _ := ProcessHook(reg, mk("UserPromptSubmit"))
	if got.Status != session.StatusWorking {
		t.Fatalf("want working, got %q", got.Status)
	}
	got, _ = ProcessHook(reg, mk("Notification"))
	if got.Status != session.StatusAwaitingInput {
		t.Fatalf("want awaiting_input, got %q", got.Status)
	}
	got, _ = ProcessHook(reg, mk("Stop"))
	if got.Status != session.StatusAwaitingInput {
		t.Fatalf("want awaiting_input, got %q", got.Status)
	}
	if got.AgentSessionID != "sess-1" || got.TranscriptPath == "" {
		t.Fatalf("hook fields not propagated: %+v", got)
	}

	_, alive := ProcessHook(reg, mk("SessionEnd"))
	if alive {
		t.Fatal("SessionEnd should remove the session")
	}
}

func TestIdlePromptReplacesStaleInteraction(t *testing.T) {
	reg := registry.New()
	reg.ReconcileSessions(Agent, []registry.DiscoveredSession{
		{HasPane: true, Server: session.TmuxServerDefault, PaneID: "%0", SessionName: "a", Frontend: session.FrontendTmux},
	})
	ev := func(event string, extra map[string]any) HookEvent {
		m := map[string]any{"session_id": "s", "transcript_path": "/t/s.jsonl", "cwd": "/w"}
		for k, v := range extra {
			m[k] = v
		}
		raw, _ := json.Marshal(m)
		return HookEvent{Event: event, TmuxPane: "%0", TmuxSocket: "default", Payload: raw}
	}
	q := map[string]any{"tool_name": "AskUserQuestion", "tool_input": json.RawMessage(`{"questions":[{"question":"Pick","options":[{"label":"A"},{"label":"B"}]}]}`)}

	got, _ := ProcessHook(reg, ev("PreToolUse", q))
	if got.Interaction == nil || got.Interaction.Kind != session.InteractionQuestion {
		t.Fatalf("want pending question, got %+v", got.Interaction)
	}
	// idle_prompt (Claude returned to the user after an interrupt) replaces the stale question.
	got, _ = ProcessHook(reg, ev("Notification", map[string]any{"notification_type": "idle_prompt"}))
	if got.Interaction == nil || got.Interaction.Kind != session.InteractionIdle {
		t.Fatalf("idle_prompt should replace with idle composer, got %+v", got.Interaction)
	}

	// permission_prompt must NOT clobber a genuinely pending question.
	_, _ = ProcessHook(reg, ev("PreToolUse", q))
	got, _ = ProcessHook(reg, ev("Notification", map[string]any{"notification_type": "permission_prompt"}))
	if got.Interaction == nil || got.Interaction.Kind != session.InteractionQuestion {
		t.Fatalf("permission_prompt must not replace the question, got %+v", got.Interaction)
	}
}

// subagentHookEnv is a session whose hooks may come from a subagent (agent_id
// set) or the main thread: in tmux pane pane, or paneless when pane is "".
func subagentHookEnv(pane string) (*registry.Registry, func(event string, extra map[string]any) HookEvent) {
	reg := registry.New()
	if pane != "" {
		reg.ReconcileSessions(Agent, []registry.DiscoveredSession{
			{HasPane: true, Server: session.TmuxServerDefault, PaneID: pane, SessionName: "a", Frontend: session.FrontendTmux},
		})
	}
	ev := func(event string, extra map[string]any) HookEvent {
		m := map[string]any{"session_id": "s", "transcript_path": "/t/s.jsonl", "cwd": "/w"}
		for k, v := range extra {
			m[k] = v
		}
		raw, _ := json.Marshal(m)
		if pane == "" {
			return HookEvent{Event: event, Payload: raw}
		}
		return HookEvent{Event: event, TmuxPane: pane, TmuxSocket: "default", Payload: raw}
	}
	return reg, ev
}

func TestSubagentToolEventsLeaveMainSessionIdle(t *testing.T) {
	reg, ev := subagentHookEnv("%0")
	sub := map[string]any{"agent_id": "a1", "agent_type": "general-purpose", "tool_name": "Bash"}

	if got, _ := ProcessHook(reg, ev("Stop", nil)); !got.TakesPrompt(false) {
		t.Fatalf("main Stop should take a prompt: %+v", got)
	}
	for _, event := range []string{"PreToolUse", "PostToolUse", "PostToolUseFailure"} {
		got, _ := ProcessHook(reg, ev(event, sub))
		if got.Status != session.StatusAwaitingInput || got.Interaction == nil ||
			got.Interaction.Kind != session.InteractionIdle || !got.TakesPrompt(false) {
			t.Fatalf("subagent %s changed the idle main session: status %q interaction %+v", event, got.Status, got.Interaction)
		}
	}

	// The main thread's own tool call still means it is working.
	if got, _ := ProcessHook(reg, ev("PreToolUse", map[string]any{"tool_name": "Bash"})); got.Status != session.StatusWorking {
		t.Fatalf("main PreToolUse should mean working, got %q", got.Status)
	}
}

func TestSubagentToolEventKeepsPendingPrompt(t *testing.T) {
	// A paneless session (VSCode, external) is found by session id, not pane.
	for name, pane := range map[string]string{"tmux": "%0", "paneless": ""} {
		t.Run(name, func(t *testing.T) {
			reg, ev := subagentHookEnv(pane)
			ask := map[string]any{"tool_name": "AskUserQuestion", "tool_input": map[string]any{
				"questions": []any{map[string]any{"question": "Pick", "options": []any{map[string]any{"label": "A"}, map[string]any{"label": "B"}}}},
			}}

			asked, _ := ProcessHook(reg, ev("PreToolUse", ask))
			if asked.Interaction == nil || asked.Interaction.Kind != session.InteractionQuestion {
				t.Fatalf("want pending question, got %+v", asked.Interaction)
			}
			got, _ := ProcessHook(reg, ev("PostToolUse", map[string]any{"agent_id": "a1", "tool_name": "Read"}))
			if got.ID != asked.ID {
				t.Fatalf("subagent hook hit another session: %q, want %q", got.ID, asked.ID)
			}
			if got.Status != session.StatusAwaitingInput || got.Interaction == nil ||
				got.Interaction.Kind != session.InteractionQuestion || len(got.Interaction.Questions) != 1 {
				t.Fatalf("subagent tool call dropped the main thread's prompt: status %q interaction %+v", got.Status, got.Interaction)
			}
		})
	}
}

func TestSubagentHookKeepsMainCwd(t *testing.T) {
	for _, event := range []string{"PostToolUse", "PermissionRequest"} {
		reg, ev := subagentHookEnv("%0")
		_, _ = ProcessHook(reg, ev("Stop", nil))

		got, _ := ProcessHook(reg, ev(event, map[string]any{
			"agent_id": "a1", "tool_name": "Bash", "cwd": "/w/.worktrees/a1", "transcript_path": "/t/other.jsonl",
		}))
		if got.Cwd != "/w" || got.TranscriptPath != "/t/s.jsonl" {
			t.Fatalf("subagent %s moved the main session: cwd %q transcript %q", event, got.Cwd, got.TranscriptPath)
		}
	}
}

func TestProcessHookClearSurfacesRespondPrompt(t *testing.T) {
	reg := registry.New()
	reg.ReconcileSessions(Agent, []registry.DiscoveredSession{
		{HasPane: true, Server: session.TmuxServerDefault, PaneID: "%0", SessionName: "a", Frontend: session.FrontendTmux},
	})
	hook := func(event string, payload map[string]any) HookEvent {
		raw, _ := json.Marshal(payload)
		return HookEvent{Event: event, TmuxPane: "%0", TmuxSocket: "default", Payload: raw}
	}

	// Drive the session into awaiting-input with a pending plan interaction.
	s, _ := ProcessHook(reg, hook("PreToolUse", map[string]any{
		"tool_name":  "ExitPlanMode",
		"tool_input": map[string]any{"plan": "do the thing"},
	}))
	if s.Status != session.StatusAwaitingInput || s.Interaction == nil {
		t.Fatalf("setup: want awaiting with interaction, got %v / %+v", s.Status, s.Interaction)
	}

	// /clear = SessionEnd(reason=clear) then SessionStart(source=clear): end goes
	// idle without removing the session, start lands fresh on awaiting-input.
	mid, alive := ProcessHook(reg, hook("SessionEnd", map[string]any{"reason": "clear"}))
	if !alive {
		t.Fatal("SessionEnd(reason=clear) must not remove the session")
	}
	if mid.Status != session.StatusIdle {
		t.Fatalf("want idle after SessionEnd(clear), got %q", mid.Status)
	}
	if mid.Interaction != nil {
		t.Fatalf("SessionEnd(clear) must drop the stale prompt, got %+v", mid.Interaction)
	}

	// SessionStart(source=clear) brings up the fresh session's respond prompt.
	got, alive := ProcessHook(reg, hook("SessionStart", map[string]any{"source": "clear"}))
	if !alive {
		t.Fatal("SessionStart(source=clear) must keep the session")
	}
	if got.Status != session.StatusAwaitingInput {
		t.Fatalf("want awaiting-input after SessionStart(clear), got %q", got.Status)
	}
	if got.Interaction == nil || got.Interaction.Kind != session.InteractionIdle {
		t.Fatalf("respond prompt must show after SessionStart(clear), got %+v", got.Interaction)
	}
}

func TestProcessHookSessionStartStartupIsIdle(t *testing.T) {
	reg := registry.New()
	reg.ReconcileSessions(Agent, []registry.DiscoveredSession{
		{HasPane: true, Server: session.TmuxServerDefault, PaneID: "%0", SessionName: "a", Frontend: session.FrontendTmux},
	})
	raw, _ := json.Marshal(map[string]any{"source": "startup"})
	got, alive := ProcessHook(reg, HookEvent{Event: "SessionStart", TmuxPane: "%0", TmuxSocket: "default", Payload: raw})
	if !alive {
		t.Fatal("SessionStart(source=startup) must keep the session")
	}
	// Startup surfaces the idle compose prompt but keeps the status idle (not
	// awaiting-input) so it doesn't fire a push on every launch.
	if got.Status != session.StatusIdle {
		t.Fatalf("want idle after startup, got %q", got.Status)
	}
	if got.Interaction == nil || got.Interaction.Kind != session.InteractionIdle {
		t.Fatalf("startup must surface the compose prompt, got %+v", got.Interaction)
	}
}

func TestProcessHookSessionStartResumeSurfacesRespondPrompt(t *testing.T) {
	reg := registry.New()
	reg.ReconcileSessions(Agent, []registry.DiscoveredSession{
		{HasPane: true, Server: session.TmuxServerDefault, PaneID: "%0", SessionName: "a", Frontend: session.FrontendTmux},
	})
	raw, _ := json.Marshal(map[string]any{"source": "resume"})
	got, alive := ProcessHook(reg, HookEvent{Event: "SessionStart", TmuxPane: "%0", TmuxSocket: "default", Payload: raw})
	if !alive {
		t.Fatal("SessionStart(source=resume) must keep the session")
	}
	// A resumed session is waiting for the user to continue: surface awaiting-input
	// with the compose prompt, like /clear.
	if got.Status != session.StatusAwaitingInput {
		t.Fatalf("want awaiting-input after resume, got %q", got.Status)
	}
	if got.Interaction == nil || got.Interaction.Kind != session.InteractionIdle {
		t.Fatalf("respond prompt must show after SessionStart(resume), got %+v", got.Interaction)
	}
}

func TestProcessHookSessionEndRemovesOnGenuineEnd(t *testing.T) {
	reg := registry.New()
	reg.ReconcileSessions(Agent, []registry.DiscoveredSession{
		{HasPane: true, Server: session.TmuxServerDefault, PaneID: "%0", SessionName: "a", Frontend: session.FrontendTmux},
	})
	end := func(reason string) HookEvent {
		raw, _ := json.Marshal(map[string]any{"reason": reason})
		return HookEvent{Event: "SessionEnd", TmuxPane: "%0", TmuxSocket: "default", Payload: raw}
	}
	if _, alive := ProcessHook(reg, end("logout")); alive {
		t.Fatal("SessionEnd(reason=logout) should remove the session")
	}
}

func TestInteractionDetection(t *testing.T) {
	reg := registry.New()
	reg.ReconcileSessions(Agent, []registry.DiscoveredSession{
		{HasPane: true, Server: session.TmuxServerDefault, PaneID: "%0", SessionName: "a", Frontend: session.FrontendTmux},
	})
	hook := func(event string, payload map[string]any) HookEvent {
		raw, _ := json.Marshal(payload)
		return HookEvent{Event: event, TmuxPane: "%0", TmuxSocket: "default", Payload: raw}
	}

	// Notification → idle "awaiting input" interaction (never a permission; those
	// are owned by the PermissionRequest hook).
	s, _ := ProcessHook(reg, hook("Notification", map[string]any{
		"message": "Claude needs your permission to use Bash",
	}))
	if s.Status != session.StatusAwaitingInput || s.Interaction == nil ||
		s.Interaction.Kind != session.InteractionIdle {
		t.Fatalf("notification idle: %+v / %+v", s.Status, s.Interaction)
	}

	// PreToolUse(AskUserQuestion) → question interaction with parsed options.
	s, _ = ProcessHook(reg, hook("PreToolUse", map[string]any{
		"tool_name": "AskUserQuestion",
		"tool_input": map[string]any{"questions": []map[string]any{{
			"header":      "Choice",
			"question":    "Pick one",
			"multiSelect": false,
			"options": []map[string]any{
				{"label": "A", "description": "first choice", "preview": "preview-A"},
				{"label": "B", "description": "second choice", "preview": "preview-B"},
			},
		}}},
	}))
	if s.Status != session.StatusAwaitingInput || s.Interaction == nil ||
		s.Interaction.Kind != session.InteractionQuestion ||
		len(s.Interaction.Questions) != 1 {
		t.Fatalf("question: %+v", s.Interaction)
	}
	q := s.Interaction.Questions[0]
	if q.Header != "Choice" || q.Question != "Pick one" || len(q.Options) != 2 {
		t.Fatalf("question[0]: %+v", q)
	}
	if len(q.OptionDescriptions) != 2 ||
		q.OptionDescriptions[0] != "first choice" || q.OptionDescriptions[1] != "second choice" {
		t.Fatalf("question descriptions: %+v", q.OptionDescriptions)
	}
	if len(q.OptionPreviews) != 2 ||
		q.OptionPreviews[0] != "preview-A" || q.OptionPreviews[1] != "preview-B" {
		t.Fatalf("question previews: %+v", q.OptionPreviews)
	}

	// PreToolUse(ExitPlanMode) → plan interaction.
	s, _ = ProcessHook(reg, hook("PreToolUse", map[string]any{
		"tool_name":  "ExitPlanMode",
		"tool_input": map[string]any{"plan": "do the thing"},
	}))
	if s.Interaction == nil || s.Interaction.Kind != session.InteractionPlan ||
		s.Interaction.Plan != "do the thing" {
		t.Fatalf("plan: %+v", s.Interaction)
	}

	// A normal tool keeps working and clears any prior interaction.
	s, _ = ProcessHook(reg, hook("PreToolUse", map[string]any{"tool_name": "Bash"}))
	if s.Status != session.StatusWorking || s.Interaction != nil {
		t.Fatalf("normal tool: status=%v interaction=%+v", s.Status, s.Interaction)
	}

	// Stop marks the session waiting for input with an idle prompt, replacing any
	// stale prompt the user may have already answered in their own terminal (here
	// a plan from the ExitPlanMode above).
	s, _ = ProcessHook(reg, hook("PreToolUse", map[string]any{
		"tool_name":  "ExitPlanMode",
		"tool_input": map[string]any{"plan": "stale plan"},
	}))
	if s.Interaction == nil || s.Interaction.Kind != session.InteractionPlan {
		t.Fatalf("expected a plan interaction before stop, got %+v", s.Interaction)
	}
	s, _ = ProcessHook(reg, hook("Stop", map[string]any{}))
	if s.Status != session.StatusAwaitingInput ||
		s.Interaction == nil || s.Interaction.Kind != session.InteractionIdle {
		t.Fatalf("stop: status=%v interaction=%+v", s.Status, s.Interaction)
	}
}

func TestPermissionInteractionHasOptions(t *testing.T) {
	p := hookPayload{ToolName: "Bash", ToolInput: json.RawMessage(`{"command":"ls"}`)}
	ix := permissionInteraction(p, false)
	if ix == nil || ix.Kind != session.InteractionPermission {
		t.Fatalf("want permission interaction, got %+v", ix)
	}
	if len(ix.Options) != 2 {
		t.Fatalf("want 2 options, got %d", len(ix.Options))
	}
	if ix.Options[0].Value != "allow" || ix.Options[1].Value != "deny" {
		t.Fatalf("unexpected option values: %+v", ix.Options)
	}
	if !ix.Options[1].Reject {
		t.Fatalf("deny option must be the reject choice")
	}
}

func TestFrontendFor(t *testing.T) {
	cases := []struct {
		entrypoint string
		hasPane    bool
		want       session.Frontend
	}{
		{"cli", true, session.FrontendTmux},
		{"cli", false, session.FrontendExternal},
		{"claude-vscode", false, session.FrontendVSCode},
		{"claude-vscode", true, session.FrontendVSCode},
		{"", true, session.FrontendTmux},      // unknown entrypoint trusts the pane
		{"", false, session.FrontendExternal}, // unknown, no pane
	}
	for _, c := range cases {
		if got := frontendFor(c.entrypoint, c.hasPane); got != c.want {
			t.Errorf("frontendFor(%q,%v)=%q want %q", c.entrypoint, c.hasPane, got, c.want)
		}
	}
}

func TestProcessHookVSCodeIgnoresInheritedPane(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(SetSessionsDirForTest(dir))
	if err := os.WriteFile(filepath.Join(dir, "111.json"),
		[]byte(`{"pid":111,"sessionId":"vs-1","entrypoint":"claude-vscode"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := registry.New()
	payload := []byte(`{"session_id":"vs-1","hook_event_name":"UserPromptSubmit"}`)
	s, alive := ProcessHook(reg, HookEvent{Event: "UserPromptSubmit", TmuxPane: "%5", TmuxSocket: "default", Payload: payload})
	if !alive {
		t.Fatal("session should be alive")
	}
	if s.Tmux.PaneID != "" {
		t.Fatalf("vscode session must be paneless, got pane %q", s.Tmux.PaneID)
	}
	if s.Frontend != session.FrontendVSCode {
		t.Fatalf("want vscode frontend, got %q", s.Frontend)
	}
	if s.ID != "claude:vs-1" {
		t.Fatalf("want claude:vs-1 key, got %q", s.ID)
	}

	// A discovery scan that does not list pane %5 must NOT prune the session;
	// the unified scan still reports the live VSCode session (by claude id).
	reg.ReconcileSessions(Agent, []registry.DiscoveredSession{
		{AgentSessionID: "vs-1", Frontend: session.FrontendVSCode},
	})
	if _, ok := reg.Get("claude:vs-1"); !ok {
		t.Fatal("vscode session was pruned by reconcile — regression")
	}
}

func TestProcessHookCLIKeepsPane(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(SetSessionsDirForTest(dir))
	if err := os.WriteFile(filepath.Join(dir, "222.json"),
		[]byte(`{"pid":222,"sessionId":"cli-1","entrypoint":"cli"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := registry.New()
	payload := []byte(`{"session_id":"cli-1","hook_event_name":"UserPromptSubmit"}`)
	s, alive := ProcessHook(reg, HookEvent{Event: "UserPromptSubmit", TmuxPane: "%7", TmuxSocket: "default", Payload: payload})
	if !alive {
		t.Fatal("session should be alive")
	}
	if s.Tmux.PaneID != "%7" {
		t.Fatalf("cli session must keep its pane, got %q", s.Tmux.PaneID)
	}
	if s.Frontend != session.FrontendTmux {
		t.Fatalf("want tmux frontend, got %q", s.Frontend)
	}
}

func TestProcessHookUnknownEntrypointTrustsPane(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(SetSessionsDirForTest(dir))
	// No proc-session file for this session id.

	reg := registry.New()
	payload := []byte(`{"session_id":"ghost","hook_event_name":"UserPromptSubmit"}`)
	s, alive := ProcessHook(reg, HookEvent{Event: "UserPromptSubmit", TmuxPane: "%9", TmuxSocket: "default", Payload: payload})
	if !alive {
		t.Fatal("session should be alive")
	}
	if s.Tmux.PaneID != "%9" {
		t.Fatalf("unknown entrypoint must trust the pane, got %q", s.Tmux.PaneID)
	}
	if s.Frontend != session.FrontendTmux {
		t.Fatalf("want tmux frontend, got %q", s.Frontend)
	}
}

func TestNotificationAlwaysIdle(t *testing.T) {
	reg := registry.New()
	reg.ReconcileSessions(Agent, []registry.DiscoveredSession{
		{HasPane: true, Server: session.TmuxServerDefault, PaneID: "%0", SessionName: "a", Frontend: session.FrontendTmux},
	})
	notify := func(msg string) session.Session {
		payload, _ := json.Marshal(map[string]any{"message": msg})
		s, _ := ProcessHook(reg, HookEvent{Event: "Notification", TmuxPane: "%0", TmuxSocket: "default", Payload: payload})
		return s
	}

	for _, msg := range []string{"Claude needs your permission to use Bash", "Claude is waiting for your input", ""} {
		s := notify(msg)
		if s.Status != session.StatusAwaitingInput || s.Interaction == nil ||
			s.Interaction.Kind != session.InteractionIdle {
			t.Fatalf("notification %q: status=%v interaction=%+v", msg, s.Status, s.Interaction)
		}
		if s.Interaction.ToolName != "" || s.Interaction.ToolInput != "" || len(s.Interaction.Questions) != 0 {
			t.Fatalf("notification %q leaked tool details: %+v", msg, s.Interaction)
		}
		if s.Interaction.Message != msg {
			t.Errorf("notification %q message = %q", msg, s.Interaction.Message)
		}
	}
}

func TestProcessHookModelInfoSetsLiveModel(t *testing.T) {
	reg := registry.New()
	mk := func(fields map[string]any) HookEvent {
		fields["session_id"] = "sess-1"
		fields["hook_event_name"] = "ModelInfo"
		payload, _ := json.Marshal(fields)
		return HookEvent{Event: "ModelInfo", Payload: payload}
	}

	got, _ := ProcessHook(reg, mk(map[string]any{"model": "claude-opus-5-5[1m]"}))
	if got.Summary == nil || got.Summary.ModelName != modelDisplayName("claude-opus-5-5[1m]") ||
		got.Summary.ModelColor != modelColorHex("claude-opus-5-5[1m]") || got.Summary.Effort != "" {
		t.Fatalf("model not applied: %+v", got.Summary)
	}

	got, _ = ProcessHook(reg, mk(map[string]any{"model": "claude-opus-5-5[1m]", "effort": "xhigh"}))
	if got.Summary.Effort != "xhigh" {
		t.Fatalf("effort not applied: %+v", got.Summary)
	}

	before := got.Status
	got, _ = ProcessHook(reg, mk(map[string]any{"model": "claude-sonnet-5-5"}))
	if got.Summary.Effort != "xhigh" || got.Status != before {
		t.Fatalf("a model-only report should keep effort and status: %+v %q", got.Summary, got.Status)
	}
}

func TestProcessHookUsageSetsCost(t *testing.T) {
	reg := registry.New()
	start, _ := ProcessHook(reg, HookEvent{Event: "ModelInfo", Payload: []byte(`{"session_id":"sess-1","model":"claude-opus-5-5"}`)})
	got, _ := ProcessHook(reg, HookEvent{Event: "Usage", Payload: []byte(`{"session_id":"sess-1","hook_event_name":"Usage","cost_usd":0.42}`)})
	if got.Summary == nil || !got.Summary.HasCost || got.Summary.CostUSD != 0.42 {
		t.Fatalf("cost not applied: %+v", got.Summary)
	}
	if got.Status != start.Status || got.Summary.ModelName != start.Summary.ModelName {
		t.Fatalf("a usage report should keep status and model: %q %+v", got.Status, got.Summary)
	}
}

func TestProcessHookUsageSetsContext(t *testing.T) {
	reg := registry.New()
	usage := func(fields string) session.Session {
		got, _ := ProcessHook(reg, HookEvent{Event: "Usage", Payload: []byte(`{"session_id":"sess-1","hook_event_name":"Usage"` + fields + `}`)})
		return got
	}
	got := usage(`,"cost_usd":0.5,"context":{"tokens":26224,"window":200000}`)
	if sum := got.Summary; sum == nil || !sum.HasContext || sum.Tokens != 26224 || sum.ContextPct != 13.112 || sum.CostUSD != 0.5 {
		t.Fatalf("context not applied: %+v", got.Summary)
	}
	// After a compaction Claude reports the window with no fill.
	got = usage(`,"context":{"window":1000000}`)
	if sum := got.Summary; !sum.HasContext || sum.Tokens != 0 || sum.ContextPct != 0 || sum.CostUSD != 0.5 {
		t.Fatalf("an unknown fill should show 0 (0%%) and keep the cost: %+v", sum)
	}
	// A report without context keeps the last one.
	got = usage(`,"cost_usd":0.6`)
	if sum := got.Summary; !sum.HasContext || sum.Tokens != 0 || sum.CostUSD != 0.6 {
		t.Fatalf("a cost-only report should keep the context: %+v", sum)
	}
}

func TestProcessHookSubagentsSetsRunning(t *testing.T) {
	reg := registry.New()
	mk := func(list []map[string]any) HookEvent {
		payload, _ := json.Marshal(map[string]any{
			"session_id": "sess-1", "hook_event_name": "Subagents", "subagents": list,
		})
		return HookEvent{Event: "Subagents", Payload: payload}
	}
	a1 := map[string]any{"id": "a1", "type": "Explore", "desc": "map code"}
	a2 := map[string]any{"id": "a2", "type": "Plan", "desc": "plan it"}

	before, _ := ProcessHook(reg, HookEvent{Event: "ModelInfo", Payload: []byte(`{"session_id":"sess-1","model":"claude-opus-5-5"}`)})
	got, _ := ProcessHook(reg, mk([]map[string]any{a1}))
	if len(got.Subagents) != 1 || got.Subagents[0].ID != "a1" || got.Subagents[0].Type != "Explore" ||
		got.Subagents[0].Desc != "map code" || got.Subagents[0].Since == "" || got.Status != before.Status {
		t.Fatalf("subagent not recorded: %+v status %q", got.Subagents, got.Status)
	}
	since := got.Subagents[0].Since

	got, _ = ProcessHook(reg, mk([]map[string]any{a1, a2}))
	if len(got.Subagents) != 2 || got.Subagents[0].Since != since || got.Subagents[1].ID != "a2" || got.Subagents[1].Since == "" {
		t.Fatalf("a1 should keep its Since: %+v", got.Subagents)
	}

	got, _ = ProcessHook(reg, mk([]map[string]any{a2}))
	if len(got.Subagents) != 1 || got.Subagents[0].ID != "a2" {
		t.Fatalf("finished subagent not dropped: %+v", got.Subagents)
	}

	got, _ = ProcessHook(reg, mk([]map[string]any{}))
	if len(got.Subagents) != 0 {
		t.Fatalf("empty snapshot should clear: %+v", got.Subagents)
	}
}

func TestProcessHookShellsSetsRunning(t *testing.T) {
	reg := registry.New()
	mk := func(list []map[string]any) HookEvent {
		payload, _ := json.Marshal(map[string]any{
			"session_id": "sess-1", "hook_event_name": "Shells", "shells": list,
		})
		return HookEvent{Event: "Shells", Payload: payload}
	}
	b1 := map[string]any{"id": "b1", "tool_use_id": "t1", "command": "make test", "desc": "run tests"}
	b2 := map[string]any{"id": "b2", "tool_use_id": "t2", "command": "npm run dev"}

	before, _ := ProcessHook(reg, HookEvent{Event: "ModelInfo", Payload: []byte(`{"session_id":"sess-1","model":"claude-opus-5-5"}`)})
	got, _ := ProcessHook(reg, mk([]map[string]any{b1}))
	if len(got.Shells) != 1 || got.Shells[0].ID != "b1" || got.Shells[0].ToolUseID != "t1" ||
		got.Shells[0].Command != "make test" || got.Shells[0].Desc != "run tests" ||
		got.Shells[0].Since == "" || got.Status != before.Status {
		t.Fatalf("shell not recorded: %+v status %q", got.Shells, got.Status)
	}
	since := got.Shells[0].Since

	got, _ = ProcessHook(reg, mk([]map[string]any{b1, b2}))
	if len(got.Shells) != 2 || got.Shells[0].Since != since || got.Shells[1].ID != "b2" || got.Shells[1].Since == "" {
		t.Fatalf("b1 should keep its Since: %+v", got.Shells)
	}

	got, _ = ProcessHook(reg, mk([]map[string]any{b2}))
	if len(got.Shells) != 1 || got.Shells[0].ID != "b2" {
		t.Fatalf("finished shell not dropped: %+v", got.Shells)
	}

	got, _ = ProcessHook(reg, mk([]map[string]any{}))
	if len(got.Shells) != 0 {
		t.Fatalf("empty snapshot should clear: %+v", got.Shells)
	}
}

func TestPermissionPrompt(t *testing.T) {
	for payload, wantAgentID := range map[string]string{
		`{"agent_id":"a1","tool_name":"Bash","tool_input":{"command":"ls"}}`: "a1",
		`{"tool_name":"Bash","tool_input":{"command":"ls"}}`:                 "",
	} {
		raw := json.RawMessage(payload)
		ix, agentID := PermissionPrompt(HookEvent{Event: "PermissionRequest", Payload: raw})
		if agentID != wantAgentID {
			t.Errorf("agentID = %q, want %q", agentID, wantAgentID)
		}
		if ix == nil || ix.Kind != session.InteractionPermission || ix.ToolName != "Bash" {
			t.Errorf("unexpected interaction: %+v", ix)
		}
		if ix, id := PermissionPrompt(HookEvent{Event: "PreToolUse", Payload: raw}); ix != nil || id != "" {
			t.Errorf("non-permission event: got %+v, %q", ix, id)
		}
	}
}

func TestPermissionRequestLeavesSessionInteraction(t *testing.T) {
	reg := registry.New()
	reg.ReconcileSessions(Agent, []registry.DiscoveredSession{
		{HasPane: true, Server: session.TmuxServerDefault, PaneID: "%0", SessionName: "a", Frontend: session.FrontendTmux},
	})
	raw := json.RawMessage(`{"tool_name":"Bash","tool_input":{"command":"ls"}}`)
	before := reg.Snapshot()[0]
	s, _ := ProcessHook(reg, HookEvent{Event: "PermissionRequest", TmuxPane: "%0", TmuxSocket: "default", Payload: raw})
	if s.Interaction != nil {
		t.Errorf("interaction = %+v, want nil", s.Interaction)
	}
	if s.Status != before.Status {
		t.Errorf("status = %q, want %q", s.Status, before.Status)
	}

	q := json.RawMessage(`{"tool_name":"AskUserQuestion","tool_input":{"questions":[{"question":"Pick","options":[{"label":"A"},{"label":"B"}]}]}}`)
	ProcessHook(reg, HookEvent{Event: "PreToolUse", TmuxPane: "%0", TmuxSocket: "default", Payload: q})
	s, _ = ProcessHook(reg, HookEvent{Event: "PermissionRequest", TmuxPane: "%0", TmuxSocket: "default", Payload: raw})
	if s.Interaction == nil || s.Interaction.Kind != session.InteractionQuestion || len(s.Interaction.Questions) != 1 {
		t.Errorf("question base = %+v, want it kept", s.Interaction)
	}
	if s.Status != session.StatusAwaitingInput {
		t.Errorf("status = %q, want awaiting_input", s.Status)
	}
}

func TestPermissionPromptNotificationLeavesSession(t *testing.T) {
	reg := registry.New()
	reg.ReconcileSessions(Agent, []registry.DiscoveredSession{
		{HasPane: true, Server: session.TmuxServerDefault, PaneID: "%0", SessionName: "a", Frontend: session.FrontendTmux},
	})
	hook := func(event string, payload string) session.Session {
		s, _ := ProcessHook(reg, HookEvent{Event: event, TmuxPane: "%0", TmuxSocket: "default", Payload: json.RawMessage(payload)})
		return s
	}
	notify := `{"notification_type":"permission_prompt","message":"Claude needs your permission to use Bash"}`

	hook("PreToolUse", `{"tool_name":"Bash"}`)
	s := hook("Notification", notify)
	if s.Status != session.StatusWorking || s.Interaction != nil {
		t.Errorf("working base: status=%q interaction=%+v, want working and nil", s.Status, s.Interaction)
	}

	hook("PreToolUse", `{"tool_name":"ExitPlanMode","tool_input":{"plan":"p"}}`)
	s = hook("Notification", notify)
	if s.Status != session.StatusAwaitingInput || s.Interaction == nil || s.Interaction.Kind != session.InteractionPlan {
		t.Errorf("plan base: status=%q interaction=%+v, want the plan kept", s.Status, s.Interaction)
	}
}

func TestSessionStartSetsStarted(t *testing.T) {
	for source, want := range map[string]bool{"resume": true, "startup": true, "clear": false, "compact": false} {
		reg := registry.New()
		raw, _ := json.Marshal(map[string]any{"source": source, "session_id": "s1"})
		got, _ := ProcessHook(reg, HookEvent{Event: "SessionStart", TmuxPane: "%0", TmuxSocket: "default", Payload: raw})
		if started := !reg.ProcStart(got.ID).IsZero(); started != want {
			t.Errorf("source %q: started = %v, want %v", source, started, want)
		}
	}
}

func TestTurnEndWithRunningSubagentsStaysWorking(t *testing.T) {
	reg, ev := subagentHookEnv("")
	hook := func(event string, extra map[string]any) session.Session {
		s, _ := ProcessHook(reg, ev(event, extra))
		return s
	}
	running := map[string]any{"subagents": []map[string]any{{"id": "a1", "type": "general-purpose"}}}
	none := map[string]any{"subagents": []map[string]any{}}
	working := func(step string, s session.Session) {
		t.Helper()
		if s.Status != session.StatusWorking || s.Interaction != nil {
			t.Fatalf("%s: want working with no prompt, got %v %+v", step, s.Status, s.Interaction)
		}
	}
	awaiting := func(step string, s session.Session) {
		t.Helper()
		if s.Status != session.StatusAwaitingInput || s.Interaction == nil || s.Interaction.Kind != session.InteractionIdle {
			t.Fatalf("%s: want awaiting input with an idle prompt, got %v %+v", step, s.Status, s.Interaction)
		}
	}

	hook("UserPromptSubmit", nil)
	hook("Subagents", running)
	working("stop with a subagent running", hook("Stop", nil))
	working("idle notification with a subagent running", hook("Notification", map[string]any{"notification_type": "idle_prompt"}))

	// The subagent's hand-back starts a main turn before its set empties.
	working("hand-back", hook("UserPromptSubmit", nil))
	working("set empties mid-turn", hook("Subagents", none))
	awaiting("stop after the subagents ended", hook("Stop", nil))

	// A held turn end shows once the set empties with no turn started.
	hook("UserPromptSubmit", nil)
	hook("Subagents", running)
	working("held stop", hook("Stop", nil))
	awaiting("set empties while held", hook("Subagents", none))
}
