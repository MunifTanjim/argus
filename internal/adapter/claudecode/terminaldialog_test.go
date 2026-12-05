package claudecode

import (
	"encoding/json"
	"testing"

	"github.com/MunifTanjim/argus/internal/adapter"
	"github.com/MunifTanjim/argus/internal/session"
)

func dialogEvent(title string) adapter.HookEvent {
	payload, _ := json.Marshal(map[string]any{"session_id": "s1", "title": title})
	return adapter.HookEvent{Event: "TerminalDialog", Payload: payload}
}

func TestTerminalDialogBlocksAndBuildsTheCard(t *testing.T) {
	a := New().(*ccAdapter)
	if !a.ShouldBlock(dialogEvent("Switch model?")) {
		t.Fatal("a terminal dialog was not parked")
	}
	ix, _ := a.PermissionPrompt(dialogEvent("Switch model?"))
	if ix == nil || ix.Kind != session.InteractionTerminal || ix.Title != "Switch model?" ||
		ix.Message != "Claude Code is waiting for an answer in its terminal." || len(ix.Options) != 0 {
		t.Fatalf("interaction = %+v", ix)
	}
	if ix, _ := a.PermissionPrompt(dialogEvent("")); ix == nil || ix.Title != "Terminal dialog" {
		t.Fatalf("untitled interaction = %+v", ix)
	}
}
