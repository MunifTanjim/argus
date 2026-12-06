package antigravity

import (
	"encoding/json"
	"fmt"
	"path/filepath"

	"github.com/MunifTanjim/argus/internal/adapter"
	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/gittree"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
)

type HookEvent = adapter.HookEvent

// hookPayload is the subset of agy's hook stdin JSON that argus reads.
type hookPayload struct {
	ConversationID string   `json:"conversationId"`
	TranscriptPath string   `json:"transcriptPath"`
	ModelName      string   `json:"modelName"`
	WorkspacePaths []string `json:"workspacePaths"`
	// Cwd is the agent's working directory (agy 1.5+).
	Cwd string `json:"cwd"`
	// ToolCall is the tool a PreToolUse or PostToolUse event is for.
	ToolCall struct {
		Name string          `json:"name"`
		Args json.RawMessage `json:"args"`
	} `json:"toolCall"`
}

func parsePayload(ev HookEvent) hookPayload {
	var p hookPayload
	_ = json.Unmarshal(ev.Payload, &p)
	return p
}

func EventName(ev HookEvent) string { return ev.Event }

// RescanOnHook triggers a discovery rescan when a conversation starts. agy's
// invocationNum restarts at 0 every turn, so it is not a session-start signal.
func RescanOnHook(ev HookEvent) bool {
	return EventName(ev) == "SessionStart"
}

// PermissionPayload is a no-op: argus does not drive agy's permission prompts.
func PermissionPayload(HookEvent) (toolName string, toolInput json.RawMessage) { return "", nil }

// ShouldBlock is always false. argus answers ask_question through agy server,
// not through a parked hook.
func ShouldBlock(HookEvent) bool { return false }

// FormatDecision is never called: argus answers no agy permission requests.
func FormatDecision(string, json.RawMessage, api.RespondParams) string { return "" }

// HookOutput returns stdout for a non-blocking agy hook. Stop needs {"decision":""}
// (empty lets stop proceed). A tool event must allow the call: agy reads {}
// on PreToolUse as a deny. Other events accept {}.
func HookOutput(event string) string {
	switch {
	case event == "Stop":
		return `{"decision":""}`
	case isToolEvent(event):
		return `{"decision":"allow"}`
	}
	return `{}`
}

func statusFor(event string) (session.Status, bool) {
	switch event {
	case "SessionStart":
		return session.StatusIdle, true
	case "PreInvocation":
		return session.StatusWorking, true
	case "Stop":
		return session.StatusAwaitingInput, true
	}
	return "", false
}

func serverFromSocket(socketBasename string) session.TmuxServer {
	if filepath.Base(socketBasename) == "argus" {
		return session.TmuxServerArgus
	}
	return session.TmuxServerDefault
}

// ProcessHook applies an Antigravity hook event to the registry, correlating by
// tmux pane or conversation id.
func ProcessHook(reg *registry.Registry, ev HookEvent) (session.Session, bool) {
	p := parsePayload(ev)
	event := EventName(ev)
	status, _ := statusFor(event)

	var ix *session.Interaction
	replace := false
	switch {
	case event == "Stop":
		ix = &session.Interaction{Kind: session.InteractionIdle}
		replace = true
	case isToolEvent(event) && p.ToolCall.Name == askQuestionTool:
		// PreToolUse shows the question; PostToolUse (answered, skipped, or
		// cancelled) takes it down.
		if event == "PreToolUse" {
			status = session.StatusAwaitingInput
			ix = askInteraction(p.ToolCall.Args, servesHook(ev.ParentPID))
		} else {
			status = session.StatusWorking
		}
		replace = true
	}

	convID := p.ConversationID
	if convID == "" {
		convID = ev.Env["ANTIGRAVITY_CONVERSATION_ID"]
	}
	cwd := p.Cwd
	if cwd == "" && len(p.WorkspacePaths) > 0 {
		cwd = p.WorkspacePaths[0]
	}

	// Must match discovery's path; a mismatch causes summary wipes.
	transcriptPath := transcriptPathFor(convID)
	if transcriptPath == "" {
		transcriptPath = p.TranscriptPath
	}

	var summary *session.Summary
	if refreshesSummary(event) {
		summary = buildSummary(convID, transcriptPath, p.ModelName)
	}

	paneID := ev.TmuxPane
	frontend := session.FrontendExternal
	if paneID != "" {
		frontend = session.FrontendTmux
	}

	return reg.ApplyHook(registry.HookUpdate{
		Agent:              Agent,
		Server:             serverFromSocket(ev.TmuxSocket),
		PaneID:             paneID,
		AgentSessionID:     convID,
		Cwd:                cwd,
		Repo:               gittree.RepoName(cwd),
		TranscriptPath:     transcriptPath,
		Frontend:           frontend,
		Status:             status,
		Summary:            summary,
		Interaction:        ix,
		ReplaceInteraction: replace,
	})
}

// askInteraction is the card for an ask_question call. When agy server runs
// the session, argus answers it through the server. When not, the user must
// answer it in the agy terminal.
func askInteraction(args json.RawMessage, viaServer bool) *session.Interaction {
	var a struct {
		Questions []struct {
			Question      string   `json:"question"`
			Options       []string `json:"options"`
			IsMultiSelect bool     `json:"is_multi_select"`
		} `json:"questions"`
	}
	_ = json.Unmarshal(args, &a)
	qs := make([]session.QuestionSpec, 0, len(a.Questions))
	for _, q := range a.Questions {
		qs = append(qs, session.QuestionSpec{Question: q.Question, Options: q.Options, MultiSelect: q.IsMultiSelect})
	}
	if viaServer && len(qs) > 0 {
		// agy can skip any question.
		return &session.Interaction{Kind: session.InteractionQuestion, Questions: qs, AllowUnanswered: true}
	}
	title := "Question"
	if len(qs) == 1 && qs[0].Question != "" {
		title = qs[0].Question
	} else if len(qs) > 1 {
		title = fmt.Sprintf("%d questions", len(qs))
	}
	return &session.Interaction{
		Kind:        session.InteractionTerminal,
		AgentOpened: true,
		Title:       title,
		Message:     "Antigravity is waiting for an answer in its terminal. To answer in argus, run agy server (AGY_ENABLE_SHARED_SERVER=1).",
	}
}
