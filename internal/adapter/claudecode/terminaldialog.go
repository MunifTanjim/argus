package claudecode

import (
	"strings"

	"github.com/MunifTanjim/argus/internal/session"
)

// terminalDialogEvent is the mod's report that Claude shows its own dialog in
// its terminal ("Switch model?"), which argus cannot answer. It is parked as a
// request so the card shows while the dialog is open; the mod takes it down
// once the dialog closes.
const terminalDialogEvent = "TerminalDialog"

// terminalDialogInteraction is the card for a TerminalDialog: the dialog's
// title, and where to answer it. It has no options.
func terminalDialogInteraction(p hookPayload) *session.Interaction {
	title := strings.TrimSpace(p.Title)
	if title == "" {
		title = "Terminal dialog"
	}
	return &session.Interaction{
		Kind:    session.InteractionTerminal,
		Title:   title,
		Message: "Claude Code is waiting for an answer in its terminal.",
	}
}
