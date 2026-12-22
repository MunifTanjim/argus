package claudecode

import (
	"encoding/json"
	"time"

	"github.com/MunifTanjim/argus/internal/adapter"
)

// promptTool reports whether PreToolUse shows a prompt for the tool (see
// interactionFor).
func promptTool(name string) bool {
	return name == "AskUserQuestion" || name == "ExitPlanMode"
}

// promptKey names a prompt call by what both PreToolUse and PermissionRequest
// carry. The tool input is decoded and encoded again, so key order and spacing
// do not matter.
func promptKey(p hookPayload) (string, bool) {
	if p.SessionID == "" || !promptTool(p.ToolName) {
		return "", false
	}
	var v any
	if err := json.Unmarshal(p.ToolInput, &v); err != nil {
		return "", false
	}
	in, err := json.Marshal(v)
	if err != nil {
		return "", false
	}
	return p.SessionID + "\x00" + p.AgentID + "\x00" + p.ToolName + "\x00" + string(in), true
}

// observePrompt keeps promptUses, which maps a prompt call's key to the tool
// use id its PreToolUse gave. PermissionRequest has no tool_use_id, so argus
// parks it under this id, and both hooks show the prompt with one RequestID. A
// newer call with the same key replaces an older one that never ended.
func observePrompt(m *toolUseMap, event string, p hookPayload, now time.Time) {
	if p.ToolUseID == "" {
		return
	}
	key, ok := promptKey(p)
	if !ok {
		return
	}
	switch event {
	case "PreToolUse":
		m.put(key, p.ToolUseID, now)
	case "PostToolUse", "PostToolUseFailure":
		m.drop(key, p.ToolUseID)
	}
}

// DecisionID parks a PermissionRequest for AskUserQuestion or ExitPlanMode
// under the tool use id of its PreToolUse prompt.
func (a ccAdapter) DecisionID(ev adapter.HookEvent) string {
	p := decodeHook(ev)
	if eventOf(ev, p) != "PermissionRequest" {
		return ""
	}
	key, ok := promptKey(p)
	if !ok {
		return ""
	}
	id, _ := a.promptUses.take(key, time.Now())
	return id
}
