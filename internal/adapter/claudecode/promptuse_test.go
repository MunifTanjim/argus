package claudecode

import (
	"encoding/json"
	"testing"
	"time"
)

func promptPayload(toolUseID, input string) hookPayload {
	return hookPayload{SessionID: "s1", ToolName: "AskUserQuestion", ToolUseID: toolUseID, ToolInput: json.RawMessage(input)}
}

func takePrompt(m *toolUseMap, input string, now time.Time) string {
	key, _ := promptKey(promptPayload("", input))
	id, _ := m.take(key, now)
	return id
}

func TestPromptUseTakesPreToolUseID(t *testing.T) {
	var m toolUseMap
	now := time.Now()
	observePrompt(&m, "PreToolUse", promptPayload("toolu_1", `{"a":1,"b":2}`), now)
	if got := takePrompt(&m, `{ "b": 2, "a": 1 }`, now); got != "toolu_1" {
		t.Fatalf("take = %q, want toolu_1", got)
	}
	if got := takePrompt(&m, `{"a":1,"b":2}`, now); got != "" {
		t.Fatalf("second take = %q, want none", got)
	}
}

func TestPromptUseNewerCallReplacesOlder(t *testing.T) {
	var m toolUseMap
	now := time.Now()
	observePrompt(&m, "PreToolUse", promptPayload("toolu_1", `{"a":1}`), now)
	observePrompt(&m, "PreToolUse", promptPayload("toolu_2", `{"a":1}`), now)
	if got := takePrompt(&m, `{"a":1}`, now); got != "toolu_2" {
		t.Fatalf("take = %q, want toolu_2", got)
	}
}

func TestPromptUseEndsWithTool(t *testing.T) {
	for _, event := range []string{"PostToolUse", "PostToolUseFailure"} {
		var m toolUseMap
		now := time.Now()
		observePrompt(&m, "PreToolUse", promptPayload("toolu_1", `{"a":1}`), now)
		observePrompt(&m, event, promptPayload("toolu_1", `{"a":1}`), now)
		if got := takePrompt(&m, `{"a":1}`, now); got != "" {
			t.Fatalf("%s: take = %q, want none", event, got)
		}
	}
}

// The end of an older call leaves a newer call with the same key alone.
func TestPromptUseOlderEndKeepsNewer(t *testing.T) {
	var m toolUseMap
	now := time.Now()
	observePrompt(&m, "PreToolUse", promptPayload("toolu_1", `{"a":1}`), now)
	observePrompt(&m, "PreToolUse", promptPayload("toolu_2", `{"a":1}`), now)
	observePrompt(&m, "PostToolUse", promptPayload("toolu_1", `{"a":1}`), now)
	if got := takePrompt(&m, `{"a":1}`, now); got != "toolu_2" {
		t.Fatalf("take = %q, want toolu_2", got)
	}
}

func TestPromptKeySkipsOtherTools(t *testing.T) {
	p := promptPayload("toolu_1", `{"command":"ls"}`)
	p.ToolName = "Bash"
	if _, ok := promptKey(p); ok {
		t.Fatal("promptKey accepted Bash")
	}
}

func TestPromptUseExpires(t *testing.T) {
	var m toolUseMap
	now := time.Now()
	observePrompt(&m, "PreToolUse", promptPayload("toolu_1", `{"a":1}`), now)
	if got := takePrompt(&m, `{"a":1}`, now.Add(toolUseTTL+time.Second)); got != "" {
		t.Fatalf("take = %q, want none", got)
	}
}
