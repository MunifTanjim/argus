package tui

import (
	"strings"

	lipgloss "charm.land/lipgloss/v2"

	"github.com/MunifTanjim/argus/internal/session"
)

// historyHeaderBlock is past session s's header in w cells, the live header's
// layout (see sessionHeaderBlock) without a status mark: the project label
// with the node at the right, the bold title, and the meta line, which ends
// with the last-activity time when withTime. The offline viewer has no node.
func (m model) historyHeaderBlock(s session.HistorySession, p session.HistoryProject, w int, withTime bool) []string {
	var lines []string
	var trailing []string
	if !m.viewer {
		trailing = append(trailing, dimStyle.Render(Icon.Node.Glyph+" "+historyNodeLabel(s, p)))
	}
	if p.Label != "" || len(trailing) > 0 {
		lines = append(lines, cardHeaderLine(w, "", nil, p.Label, dimStyle, "", trailing))
	}
	lines = append(lines, lipgloss.NewStyle().Bold(true).Render(cutText(historySessionTitle(s), w)))
	if meta := historyHeaderMeta(s, withTime); meta != "" {
		lines = append(lines, cutText(meta, w))
	}
	return lines
}

// historyHeaderMeta is the past header's meta line: agent, model, turns,
// duration, tokens, and the last-activity time when withTime; "" when it has
// no part.
func historyHeaderMeta(s session.HistorySession, withTime bool) string {
	var parts []string
	if label, style := agentLabel(s.Agent); label != "" {
		parts = append(parts, style.Render(label))
	}
	if s.ModelName != "" {
		parts = append(parts, fgStyle(modelColorOf(s.ModelColor)).Render(s.ModelName))
	}
	if s.TurnCount > 0 {
		parts = append(parts, dimStyle.Render(plural(s.TurnCount, "turn")))
	}
	if d := compactDuration(s.DurationMs); d != "" {
		parts = append(parts, dimStyle.Render(d))
	}
	if s.Tokens > 0 {
		parts = append(parts, dimStyle.Render(formatTokens(s.Tokens)+" tok"))
	}
	if t, ok := sessionTime(s); ok && withTime {
		parts = append(parts, dimStyle.Render(dayLabel(t, clockNow())+" "+hhmm(t)))
	}
	return strings.Join(parts, dimStyle.Render(" · "))
}
