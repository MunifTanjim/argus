package tui

import (
	"image/color"
	"strings"

	lipgloss "charm.land/lipgloss/v2"

	"github.com/MunifTanjim/argus/internal/session"
)

// sessionMark is session s's status mark as the card draws it: the spinner
// while it works, a hollow dot while its node is offline.
func (m model) sessionMark(s session.Session) (mark string, c color.Color) {
	mark, c = statusGlyph(s.Status), sessionColor(s)
	if s.Status == session.StatusWorking {
		mark, c = SpinnerFrames[m.spin%len(SpinnerFrames)], ColorOngoing
	}
	if s.Offline {
		mark, c = "○", ColorBorder
	}
	return mark, c
}

// headerShown reports whether the transcript starts with the session header:
// the live session's own stream, not a drilled subagent or the detail view.
func (m tview) headerShown() bool {
	return m.live && m.sessionSub.subID == "" && m.historyView != histDetail
}

// headerLines is the session header as the pane draws it; empty when the
// header does not apply (see headerShown).
func (m tview) headerLines() []string {
	if !m.headerShown() {
		return nil
	}
	return m.streamHeader()
}

// streamHeader is the session header at the top of the live stream: the
// header block (see sessionHeaderBlock), a rule, and a blank line. The text
// spans the rows' text column. The stream's layout holds it under the detail
// view too, so the stream's scroll holds while a frame covers it.
func (m tview) streamHeader() []string {
	s, ok := m.c.m.sessions[m.sessionID]
	if !m.live || !ok {
		return nil
	}
	w := max(m.c.m.transcriptWidth()-detailGutter, 10)
	lines := append(m.c.m.sessionHeaderBlock(s, w), fgStyle(ColorBorder).Render(strings.Repeat("─", w)))

	gutter := strings.Repeat(" ", detailGutter)
	for i, l := range lines {
		lines[i] = gutter + l
	}
	block := centerBlock(strings.Join(lines, "\n"), m.c.m.containerWidth(), m.c.m.bodyWidth())
	return append(strings.Split(block, "\n"), "")
}

// sessionHeaderBlock is session s's header in w cells: the mark and title
// (the repo as a dim label over the bold name for a named session), the node
// when grouped, and the meta line.
func (m model) sessionHeaderBlock(s session.Session, w int) []string {
	mark, markColor := m.sessionMark(s)
	bold := lipgloss.NewStyle().Bold(true)

	var trailing []string
	if m.grouped() && s.NodeLabel != "" {
		trailing = append(trailing, dimStyle.Render(Icon.Node.Glyph+" "+hostName(s.NodeLabel)))
	}
	title, name := cardTitle(s)
	titleStyle := bold
	if name != "" {
		titleStyle = dimStyle
	}
	lines := []string{cardHeaderLine(w, mark, markColor, title, titleStyle, trailing)}
	if name != "" {
		lines = append(lines, bold.Render(cutText(name, w)))
	}
	if meta := headerMeta(s); meta != "" {
		lines = append(lines, cutText(meta, w))
	}
	return lines
}

// headerMeta is the header's meta line: branch, model, context, tokens, and
// the frontend when it is not tmux; "" when it has no part.
func headerMeta(s session.Session) string {
	var parts []string
	if s.Branch != "" {
		parts = append(parts, dimStyle.Render(Icon.Branch.Glyph+" "+s.Branch))
	}
	if sum := s.Summary; sum != nil {
		if sum.ModelName != "" {
			parts = append(parts, fgStyle(modelColorOf(sum.ModelColor)).Render(sum.ModelName))
		}
		if sum.HasContext {
			parts = append(parts, fgStyle(contextUsageColor(sum.ContextPct)).Render(formatPct(sum.ContextPct)+" ctx"))
		}
		if sum.Tokens > 0 {
			parts = append(parts, dimStyle.Render(formatTokens(sum.Tokens)+" tok"))
		}
	}
	if s.Frontend != "" && s.Frontend != session.FrontendTmux {
		parts = append(parts, dimStyle.Render(string(s.Frontend)))
	}
	return strings.Join(parts, dimStyle.Render(" · "))
}
