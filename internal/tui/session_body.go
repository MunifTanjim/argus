package tui

import (
	"image/color"
	"strings"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/session"
)

// sessionCard draws a session as the app's SessionCard: the status frame
// around the session body.
func (m model) sessionCard(s session.Session, selected bool, cardW int, showAgent, showNode bool) string {
	f := cardFrame{mark: sessionColor(s), border: ColorLine, selected: selected}
	if s.Offline {
		f.mark = ColorBorder
	}
	filled := m.appearance.statusStyle == styleFilled
	w := m.cardInnerWidth(cardW)
	if s.Blocked() {
		if filled {
			f.border = ColorBlockedBorder
		}
		return m.statusCard(f, m.blockedBody(s, w, showNode), cardW)
	}
	if filled && s.Status == session.StatusAwaitingInput {
		f.border = ColorWaitingBorder
	}
	return m.statusCard(f, m.sessionBody(s, w, showAgent, showNode), cardW)
}

// cutText cuts s to w cells, ending with … when it is cut.
func cutText(s string, w int) string {
	if w <= 0 {
		return ""
	}
	return ansi.Truncate(s, w, "…")
}

// cardTitle is the app's displayTitle and displayName: the repo, else the
// session name, else the ID; and the name when it is not already the title.
func cardTitle(s session.Session) (title, name string) {
	name = s.Name
	if name == "" {
		name = s.Tmux.SessionName
	}
	switch {
	case s.Repo != "":
		title = s.Repo
	case name != "":
		title = name
	default:
		title = s.ID
	}
	if name == title {
		name = ""
	}
	return title, name
}

// cardHeader is the app's SessionHeader: line 1 holds the mark, the title and
// the trailing group (at most half of w; the title is cut first). A named
// session puts the title on line 1 as a dim label and the name on line 2.
func (m model) cardHeader(s session.Session, w int, mark string, markColor color.Color, titleStyle lipgloss.Style, trailing []string) []string {
	title, name := cardTitle(s)
	st := titleStyle
	if name != "" {
		st = StyleDim
		if s.Offline {
			st = StyleMuted
		}
	}
	lines := []string{cardHeaderLine(w, mark, markColor, title, st, trailing)}
	if name != "" {
		lines = append(lines, titleStyle.Render(cutText(name, w)))
	}
	return lines
}

// cardHeaderLine is a card's line 1: the mark, the title, and the trailing
// group at the right (at most half of w; the title is cut first).
func cardHeaderLine(w int, mark string, markColor color.Color, title string, titleStyle lipgloss.Style, trailing []string) string {
	var parts []string
	for _, t := range trailing {
		if t != "" {
			parts = append(parts, t)
		}
	}
	trail := cutText(strings.Join(parts, "  "), w/2)
	room := w - lipgloss.Width(mark) - 1 // the mark and a space
	if trail != "" {
		room -= lipgloss.Width(trail) + 1
	}
	left := lipgloss.NewStyle().Foreground(markColor).Render(mark) + " " + titleStyle.Render(cutText(title, room))
	if trail == "" {
		return left
	}
	return spaceBetween(left, trail, w)
}

// cardTime is the time since the session last moved; "" when unknown.
func cardTime(s session.Session) string {
	if s.Summary != nil {
		if t := relTime(s.Summary.LastActivity); t != "" {
			return t
		}
	}
	return relTime(s.StatusSince)
}

// sessionBody is the app's SessionCard body: header, task, meta. w is the
// card's inner width.
func (m model) sessionBody(s session.Session, w int, showAgent, showNode bool) []string {
	filled := m.appearance.statusStyle == styleFilled
	// An offline node renders all text muted, as the app's 50% opacity does.
	fg := func(c color.Color) lipgloss.Style {
		if s.Offline {
			c = ColorTextMuted
		}
		return lipgloss.NewStyle().Foreground(c)
	}
	dim := fg(ColorTextDim)

	mark, markColor := statusGlyph(s.Status), sessionColor(s)
	if s.Status == session.StatusWorking {
		mark, markColor = SpinnerFrames[m.spin%len(SpinnerFrames)], ColorOngoing
	}
	if s.Offline {
		mark, markColor = "○", ColorBorder
	}

	var titleStyle lipgloss.Style
	var trailing []string
	if filled {
		titleStyle = fg(ColorCardText).Bold(true)
		if showAgent {
			if label, accent := agentLabel(s.Agent); label != "" {
				trailing = append(trailing, fg(accent).Render(label))
			}
		}
	} else {
		c := ColorCardText
		switch s.Status {
		case session.StatusIdle, session.StatusDead, session.StatusDiscovered:
			c = ColorQuietTitle
		}
		titleStyle = fg(c)
		if t := cardTime(s); t != "" {
			trailing = append(trailing, dim.Render(t))
		}
	}
	if showNode {
		trailing = append(trailing, dim.Render(Icon.Node.Glyph+" "+hostName(s.NodeLabel)))
	}
	lines := m.cardHeader(s, w, mark, markColor, titleStyle, trailing)

	task := ""
	if s.Summary != nil {
		task = s.Summary.Task
	}
	if task == "" && s.Interaction != nil {
		task = s.Interaction.Message
	}
	taskStyle := dim
	if filled {
		taskStyle = fg(ColorTextSecondary)
	}
	for _, l := range taskLines(task, w) {
		lines = append(lines, taskStyle.Render(l))
	}

	sep := " · "
	var meta []string
	if filled {
		sep = "  ·  "
	} else if label, _ := agentLabel(s.Agent); label != "" {
		meta = append(meta, dim.Render(label))
	}
	if sum := s.Summary; sum != nil {
		if sum.ModelName != "" {
			meta = append(meta, fg(modelColorOf(sum.ModelColor)).Render(sum.ModelName))
		}
		if sum.HasContext {
			meta = append(meta, fg(contextUsageColor(sum.ContextPct)).Render(formatPct(sum.ContextPct)+" ctx"))
		}
		if sum.Tokens > 0 {
			meta = append(meta, dim.Render(formatTokens(sum.Tokens)+" tok"))
		}
	}
	if len(meta) > 0 {
		lines = append(lines, cutText(strings.Join(meta, dim.Render(sep)), w))
	}
	return lines
}

// taskLines wraps a task to at most two lines of w cells; a longer task ends
// the second line with ….
func taskLines(task string, w int) []string { return wrapLines(task, w, 2) }

// wrapLines wraps text to at most n lines of w cells; longer text ends the
// last line with ….
func wrapLines(text string, w, n int) []string {
	text = strings.Join(strings.Fields(text), " ")
	if text == "" || w <= 0 {
		return nil
	}
	ls := strings.Split(ansi.Wrap(text, w, ""), "\n")
	for i, l := range ls {
		ls[i] = strings.TrimRight(l, " ")
	}
	if len(ls) <= n {
		return ls
	}
	last := ls[n-1]
	if lipgloss.Width(last) >= w {
		last = ansi.Truncate(last, w-1, "")
	}
	return append(ls[:n-1:n-1], last+"…")
}
