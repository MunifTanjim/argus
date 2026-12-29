package claudecode

import (
	"encoding/json"
	"strings"

	"github.com/MunifTanjim/argus/internal/adapter"
	"github.com/MunifTanjim/argus/internal/gittree"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
)

type HookEvent = adapter.HookEvent

// hookPayload is the subset of Claude Code's hook stdin JSON that argus uses.
type hookPayload struct {
	SessionID        string          `json:"session_id"`
	TranscriptPath   string          `json:"transcript_path"`
	Cwd              string          `json:"cwd"`
	HookEventName    string          `json:"hook_event_name"`
	AgentID          string          `json:"agent_id"`
	ToolName         string          `json:"tool_name"`
	ToolInput        json.RawMessage `json:"tool_input"`
	ToolUseID        string          `json:"tool_use_id"`
	NotificationType string          `json:"notification_type"`
	Message          string          `json:"message"`
	// Reason is SessionEnd's end cause. "clear" is special: /clear ends in place
	// and immediately starts a fresh session, so it is not a real death.
	Reason string `json:"reason"`
	// Source is SessionStart's start cause. "clear" is the second half of /clear's
	// end-then-start pair.
	Source string `json:"source"`
	// Name is SessionRename's new name.
	Name string `json:"name"`
	// ModelInfo's model id and effort (nil: not reported; "": none).
	Model  string  `json:"model"`
	Effort *string `json:"effort"`
	// CostUSD is the Usage event's session cost so far.
	CostUSD *float64 `json:"cost_usd"`
	// Context is the Usage event's live context window, as Claude's status
	// line shows it.
	Context *usageContext `json:"context"`
	// The PreModelSwitch event's switch.
	ToModel                string  `json:"to_model"`
	ContextTokens          int     `json:"context_tokens"`
	PromptCacheWarm        bool    `json:"prompt_cache_warm"`
	EstimatedCacheWriteUSD float64 `json:"estimated_cache_write_usd"`
	// The TerminalDialog event's dialog title.
	Title string `json:"title"`
	// Subagents is the Subagents event's snapshot of running subagents.
	Subagents []session.RunningSubagent `json:"subagents"`
	// Shells is the Shells event's snapshot of running background shells.
	Shells []session.RunningShell `json:"shells"`
}

// usageContext is Claude's live context window: its size, and its fill once an
// answer reported one (none after a compaction or /clear, until the next
// answer). Claude's status line shows that unknown fill as 0 tokens (0%).
type usageContext struct {
	Tokens *int `json:"tokens"`
	Window int  `json:"window"`
}

// statusFor maps a hook event to a session status. ok is false when the event
// should not change the status.
func statusFor(event string) (session.Status, bool) {
	switch event {
	case "SessionStart":
		return session.StatusIdle, true
	case "UserPromptSubmit", "PreToolUse", "PostToolUse", "PostToolUseFailure", "PreCompact":
		return session.StatusWorking, true
	case "Notification":
		// Waiting on the user; ProcessHook exempts permission_prompt.
		return session.StatusAwaitingInput, true
	case "Stop":
		// Turn ended; surface awaiting-input immediately rather than waiting for
		// the delayed idle Notification (see replacesInteraction).
		return session.StatusAwaitingInput, true
	case "SessionEnd":
		return session.StatusDead, true
	default:
		return "", false
	}
}

func isToolEvent(event string) bool {
	switch event {
	case "PreToolUse", "PostToolUse", "PostToolUseFailure":
		return true
	}
	return false
}

// interactionFor builds the pending user interaction implied by a hook event, or
// nil when none.
func interactionFor(event string, p hookPayload, autoMode bool) *session.Interaction {
	switch event {
	case "PreToolUse":
		// The tool use id is the RequestID that PermissionRequest parks under
		// (see observePrompt), so both hooks show one prompt. Keep these cases
		// in step with promptTool.
		var ix *session.Interaction
		switch p.ToolName {
		case "AskUserQuestion":
			ix = parseQuestion(p.ToolInput)
		case "ExitPlanMode":
			ix = parsePlan(p.ToolInput, autoMode)
		}
		if ix != nil {
			ix.RequestID = p.ToolUseID
		}
		return ix
	case "Notification", "Stop":
		// Both resolve to an idle "waiting for input" prompt.
		return classifyNotification(p)
	}
	return nil
}

// replacesInteraction reports whether an event's interaction overwrites any prior
// one outright rather than deferring to mergeInteraction. Stop and an idle_prompt
// Notification both mean the turn ended and Claude returned to the user, so the
// idle prompt supersedes a stale permission/question/plan. idle_prompt is the only
// such signal after an interrupt, which fires no Stop hook.
func replacesInteraction(event string, p hookPayload) bool {
	return event == "Stop" || (event == "Notification" && p.NotificationType == "idle_prompt")
}

// permissionInteraction builds the interaction for a PermissionRequest from its
// tool_name + tool_input.
func permissionInteraction(p hookPayload, autoMode bool) *session.Interaction {
	switch p.ToolName {
	case "AskUserQuestion":
		return parseQuestion(p.ToolInput)
	case "ExitPlanMode":
		return parsePlan(p.ToolInput, autoMode)
	default:
		return &session.Interaction{
			Kind:      session.InteractionPermission,
			ToolName:  p.ToolName,
			ToolInput: string(p.ToolInput),
			Options: []session.DecisionOption{
				{Label: "Allow", Value: "allow"},
				{Label: "Deny", Value: "deny", Reject: true, Placeholder: "Tell Claude why"},
			},
		}
	}
}

// modelUpdate is the live model a ModelInfo event reports, or nil when it
// names neither a model nor an effort.
func modelUpdate(p hookPayload) *registry.ModelUpdate {
	if p.Model == "" && p.Effort == nil {
		return nil
	}
	u := &registry.ModelUpdate{Effort: p.Effort}
	if p.Model != "" {
		u.Name, u.Color = modelDisplayName(p.Model), modelColorHex(p.Model)
	}
	return u
}

// EventName returns the resolved hook event name (the explicit arg, else the
// payload's hook_event_name).
func EventName(ev HookEvent) string {
	if ev.Event != "" {
		return ev.Event
	}
	return decodeHook(ev).HookEventName
}

func decodeHook(ev HookEvent) hookPayload {
	var p hookPayload
	_ = json.Unmarshal(ev.Payload, &p)
	return p
}

func eventOf(ev HookEvent, p hookPayload) string {
	if ev.Event != "" {
		return ev.Event
	}
	return p.HookEventName
}

// PermissionPayload returns the tool name and raw tool input from a hook event
// (used to build the decision's updatedInput).
func PermissionPayload(ev HookEvent) (toolName string, toolInput json.RawMessage) {
	switch EventName(ev) {
	case modelSwitchEvent:
		return modelSwitchTool, nil
	case terminalDialogEvent:
		return terminalDialogEvent, nil
	}
	var p hookPayload
	_ = json.Unmarshal(ev.Payload, &p)
	return p.ToolName, p.ToolInput
}

// PermissionPrompt builds the prompt for a PermissionRequest event and returns
// the raising subagent's id ("" for the main thread).
func PermissionPrompt(ev HookEvent) (*session.Interaction, string) {
	var p hookPayload
	switch EventName(ev) {
	case "PermissionRequest":
		_ = json.Unmarshal(ev.Payload, &p)
		return permissionInteraction(p, ev.AutoMode), p.AgentID
	case modelSwitchEvent:
		_ = json.Unmarshal(ev.Payload, &p)
		return switchInteraction(p), p.AgentID
	case terminalDialogEvent:
		_ = json.Unmarshal(ev.Payload, &p)
		return terminalDialogInteraction(p), p.AgentID
	}
	return nil, ""
}

// parseQuestion extracts every question (with its header + option labels) from
// AskUserQuestion tool input into the interaction's Questions list.
func parseQuestion(raw json.RawMessage) *session.Interaction {
	var in struct {
		Questions []struct {
			Header      string `json:"header"`
			Question    string `json:"question"`
			MultiSelect bool   `json:"multiSelect"`
			Options     []struct {
				Label       string `json:"label"`
				Description string `json:"description"`
				Preview     string `json:"preview"`
			} `json:"options"`
		} `json:"questions"`
	}
	ix := &session.Interaction{Kind: session.InteractionQuestion}
	if json.Unmarshal(raw, &in) == nil {
		for _, q := range in.Questions {
			qs := session.QuestionSpec{
				Header:      q.Header,
				Question:    q.Question,
				MultiSelect: q.MultiSelect,
			}
			for _, o := range q.Options {
				qs.Options = append(qs.Options, o.Label)
				qs.OptionDescriptions = append(qs.OptionDescriptions, o.Description)
				qs.OptionPreviews = append(qs.OptionPreviews, o.Preview)
			}
			ix.Questions = append(ix.Questions, qs)
		}
	}
	return ix
}

// parsePlan extracts the plan text from ExitPlanMode tool input and builds the
// approve/reject options. Approving carries a permission-mode switch; "auto"
// mode is offered only when the Claude session has it enabled (autoMode).
func parsePlan(raw json.RawMessage, autoMode bool) *session.Interaction {
	var in struct {
		Plan string `json:"plan"`
	}
	_ = json.Unmarshal(raw, &in)
	// Elevated option first: auto mode supersedes auto-accept-edits, so only one
	// is offered. Manual approve follows, reject last.
	var opts []session.DecisionOption
	if autoMode {
		opts = append(opts, session.DecisionOption{Label: "Yes, and use auto mode", Value: "auto"})
	} else {
		opts = append(opts, session.DecisionOption{Label: "Yes, auto-accept edits", Value: "acceptEdits"})
	}
	opts = append(opts,
		session.DecisionOption{Label: "Yes, manually approve edits", Value: "default"},
		session.DecisionOption{
			Label:       "No, keep planning",
			Value:       "deny",
			Reject:      true,
			Placeholder: "Tell Claude what to change",
		},
	)
	return &session.Interaction{Kind: session.InteractionPlan, Plan: in.Plan, Options: opts}
}

// classifyNotification turns a Notification payload into an idle "awaiting input"
// interaction carrying only the message. It never derives tool details: a
// Notification fires concurrently with PermissionRequest/PreToolUse but can't
// reliably name the right tool, so it must not clobber the authoritative
// tool-specific interactions from those hooks (see registry.mergeInteraction).
func classifyNotification(p hookPayload) *session.Interaction {
	return &session.Interaction{Kind: session.InteractionIdle, Message: p.Message}
}

// frontendFor classifies a session's UI host from its launch entrypoint and
// whether it has a real tmux pane. "claude-vscode" is the paneless VSCode
// extension; "cli" (and unknown) is the terminal, which may run in a tmux pane.
func frontendFor(entrypoint string, hasPane bool) session.Frontend {
	if entrypoint == "claude-vscode" {
		return session.FrontendVSCode
	}
	if hasPane {
		return session.FrontendTmux
	}
	return session.FrontendExternal
}

// ProcessHook parses a hook event and applies it to the registry, returning the
// resulting session and whether it still exists.
func ProcessHook(reg *registry.Registry, ev HookEvent) (session.Session, bool) {
	return processHook(reg, ev, decodeHook(ev))
}

func processHook(reg *registry.Registry, ev HookEvent, p hookPayload) (session.Session, bool) {
	event := eventOf(ev, p)
	status, _ := statusFor(event) // empty status leaves it unchanged

	// A pending interaction forces awaiting-input; no interaction clears the field
	// (see ApplyHook).
	ix := interactionFor(event, p, ev.AutoMode)
	if ix != nil {
		status = session.StatusAwaitingInput
	}
	replace := replacesInteraction(event, p)

	// A subagent hook carries the subagent's cwd (its worktree, say). Its tool
	// calls say nothing about the main thread, and its prompts arrive as
	// PermissionRequest decisions.
	cwd, transcriptPath := p.Cwd, p.TranscriptPath
	if p.AgentID != "" {
		cwd, transcriptPath = "", ""
		if isToolEvent(event) {
			status, ix = "", nil
		}
	}

	// /clear resets in place: SessionEnd(reason=clear) then SessionStart(source=
	// clear). Map each to its true meaning instead of removing the session. End →
	// idle, stale prompt cleared (ix nil). Start → awaiting-input with an idle
	// interaction so the compose prompt shows (list flags only awaiting-input;
	// dock needs an interaction); replace forces it over anything still pending.
	// resume (--resume/--continue//resume) reopens an existing conversation waiting
	// on the user, so it surfaces the same compose prompt.
	//
	// A plain startup surfaces the idle interaction so clients can start the
	// conversation, but keeps the status idle — awaiting-input would fire a push
	// on every launch.
	switch {
	case event == "SessionEnd" && p.Reason == "clear":
		status = session.StatusIdle
	case event == "SessionStart" && (p.Source == "clear" || p.Source == "resume"):
		status = session.StatusAwaitingInput
		ix = &session.Interaction{Kind: session.InteractionIdle}
		replace = true
	case event == "SessionStart" && p.Source == "startup":
		ix = &session.Interaction{Kind: session.InteractionIdle}
	case event == "Notification" && p.NotificationType == "permission_prompt":
		// The permission itself is a decision overlay; an idle base here would
		// outlive the request and show awaiting-input for the whole tool run.
		status, ix, replace = "", nil, false
	}

	// Refresh the transcript digest only on summary-relevant events.
	var sum *session.Summary
	if refreshesSummary(event) && p.TranscriptPath != "" {
		sum = summarize(p.TranscriptPath)
	}

	// $TMUX/$TMUX_PANE are inherited by every child of the tmux-starting process,
	// including a `claude` in a VSCode terminal opened from a tmux pane. Trust the
	// inherited pane only for a cli session; a non-cli (vscode) session must stay
	// paneless or discovery prunes it from a pane it never occupied. Unknown
	// entrypoint (file missing/racy at first SessionStart) trusts the pane to avoid
	// racing the scan and duplicating a real cli session; a later hook resolves it.
	entry, _ := findProcSessionByID(claudeSessionsDir(), p.SessionID)
	terminal := entry.Entrypoint == "" || entry.Entrypoint == "cli"
	paneID := ev.TmuxPane
	server := session.ServerFor(ev.TmuxSocket, ev.TmuxPane)
	if !terminal {
		paneID, server = "", ""
	}

	var name string
	if event == "SessionRename" {
		name = strings.TrimSpace(p.Name)
	}
	var model *registry.ModelUpdate
	if event == "ModelInfo" {
		model = modelUpdate(p)
	}

	var cost *float64
	var liveContext *registry.ContextUpdate
	if event == "Usage" {
		cost = p.CostUSD
		if c := p.Context; c != nil {
			tokens := c.Tokens
			if tokens == nil {
				tokens = new(int) // shown as Claude shows it: 0 (0%)
			}
			liveContext = &registry.ContextUpdate{Tokens: tokens, Window: c.Window}
		}
	}

	var subagents *[]session.RunningSubagent
	if event == "Subagents" {
		subagents = &p.Subagents
	}
	var shells *[]session.RunningShell
	if event == "Shells" {
		shells = &p.Shells
	}

	return reg.ApplyHook(registry.HookUpdate{
		Agent:              Agent,
		Name:               name,
		Server:             server,
		PaneID:             paneID,
		AgentSessionID:     p.SessionID,
		Cwd:                cwd,
		Repo:               gittree.RepoName(cwd),
		TranscriptPath:     transcriptPath,
		Frontend:           frontendFor(entry.Entrypoint, paneID != ""),
		Status:             status,
		Summary:            sum,
		Interaction:        ix,
		ReplaceInteraction: replace,
		Model:              model,
		CostUSD:            cost,
		Context:            liveContext,
		Subagents:          subagents,
		Shells:             shells,
		Started:            event == "SessionStart" && (p.Source == "startup" || p.Source == "resume"),
		Cleared:            event == "SessionStart" && p.Source == "clear",
		// Claude ends its turn while background subagents run, and they start
		// the next one when they end. Not replace: a cleared or resumed
		// session's start sets that too.
		TurnEnded: replacesInteraction(event, p),
	})
}
