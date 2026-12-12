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
// the session's own stream, live or past, not a drilled subagent or the
// detail view.
func (m tview) headerShown() bool {
	return m.sessionSub.subID == "" && m.historyView != histDetail
}

// headerLines is the session header as the pane draws it; empty when the
// header does not apply (see headerShown).
func (m tview) headerLines() []string {
	if !m.headerShown() {
		return nil
	}
	return m.streamHeader()
}

// streamHeader is the session header at the top of the stream: the header
// block (see sessionHeaderBlock, or historyHeaderBlock for a past session), a
// rule, and a blank line. The text spans the rows' text column. The stream's
// layout holds it under the detail view too, so the stream's scroll holds
// while a frame covers it.
func (m tview) streamHeader() []string {
	lines, _, _ := m.streamHeaderRows()
	return lines
}

// streamHeaderRows is streamHeader, with text, the header block's rows, and
// drawn, the rows above the blank line.
func (m tview) streamHeaderRows() (lines []string, text, drawn int) {
	w := m.c.m.textColumnWidth()
	if m.live {
		s, ok := m.c.m.sessions[m.sessionID]
		if !ok {
			return nil, 0, 0
		}
		lines = m.c.m.sessionHeaderBlock(s, w)
	} else {
		lines = m.c.m.historyHeaderBlock(m.history.openSession, m.history.project, w, true)
	}
	text = len(lines)
	lines = m.c.m.textColumn(append(lines, fgStyle(ColorBorder).Render(strings.Repeat("─", w))))
	return append(lines, ""), text, len(lines)
}

// textColumnWidth is the width of the transcript rows' text column.
func (m model) textColumnWidth() int { return max(m.transcriptWidth()-detailGutter, 10) }

// textColumn places lines, each at most textColumnWidth wide, in the
// transcript rows' text column: past the gutter, centered in the pane.
func (m model) textColumn(lines []string) []string {
	gutter := strings.Repeat(" ", detailGutter)
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = gutter + l
	}
	return strings.Split(centerBlock(strings.Join(out, "\n"), m.containerWidth(), m.bodyWidth()), "\n")
}

// headerScrolledOut reports whether the stream's header has left the view,
// so the top bar names the session instead. A file over the transcript
// hides it. The header's blank last line does not count.
func (m tview) headerScrolledOut() bool {
	if _, onTop := m.c.m.main.top().(transcriptComp); !onTop || !m.headerShown() {
		return true
	}
	_, _, n := m.streamHeaderRows()
	scroll := m.transcript.scroll
	// The drawn scroll is clamped to the layout. Each row takes a line at
	// least, so with as many rows as the viewport the clamp cannot bring a
	// scroll of n or more under n; only a shorter stream needs the layout.
	if scroll >= n && len(m.displayRows()) < m.viewportHeight() {
		scroll = min(scroll, m.maxScroll())
	}
	return scroll >= n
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
