package tui

import (
	"image/color"
	"strings"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/session"
)

// addSessionCard adds session s's card to l as item i, painted only when the
// list shows it (see itemLines.addLazy).
func (m model) addSessionCard(l *itemLines, i int, s session.Session, selected bool, cardW int, showAgent, showNode bool) {
	f, body := m.sessionCardParts(s, selected, cardW, showAgent, showNode)
	l.addLazy(i, cardHeight(body), func() string { return m.statusCard(f, body, cardW) })
}

// sessionCardParts is the frame and body sessionCard draws.
func (m model) sessionCardParts(s session.Session, selected bool, cardW int, showAgent, showNode bool) (cardFrame, []string) {
	f := cardFrame{mark: sessionColor(s), border: ColorBorder, selected: selected}
	if s.Offline {
		f.mark = ColorBorder
	}
	filled := m.appearance.statusStyle == styleFilled
	w := m.cardInnerWidth(cardW)
	if s.Blocked() {
		if filled {
			f.border = ColorBlockedBorder
		}
		return f, m.blockedBody(s, w, showNode)
	}
	if filled && s.Status == session.StatusAwaitingInput {
		f.border = ColorWaitingBorder
	}
	return f, m.sessionBody(s, w, showAgent, showNode)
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

// cardHeader is the app's SessionHeader: line 1 holds the mark, the title, the
// tag (none when "") and the trailing group (at most half of w; the title is
// cut first). A named session puts the title on line 1 as a dim label and the
// name on line 2.
func (m model) cardHeader(s session.Session, w int, mark string, markColor color.Color, titleStyle lipgloss.Style, tag string, trailing []string) []string {
	title, name := cardTitle(s)
	st := titleStyle
	if name != "" {
		st = StyleDim
		if s.Offline {
			st = StyleMuted
		}
	}
	lines := []string{cardHeaderLine(w, mark, markColor, title, st, tag, trailing)}
	if name != "" {
		lines = append(lines, titleStyle.Render(cutText(name, w)))
	}
	return lines
}

// cardHeaderLine is a card's line 1: the mark (none when ""), the title, a
// styled tag right after it (none when ""), and the trailing group at the
// right (at most half of w). The tag takes at most two thirds of the title's
// room; the title is cut first.
func cardHeaderLine(w int, mark string, markColor color.Color, title string, titleStyle lipgloss.Style, tag string, trailing []string) string {
	var parts []string
	for _, t := range trailing {
		if t != "" {
			parts = append(parts, t)
		}
	}
	trail := cutText(strings.Join(parts, "  "), w/2)
	room, lead := w, ""
	if mark != "" {
		room -= lipgloss.Width(mark) + 1 // the mark and a space
		lead = fgStyle(markColor).Render(mark) + " "
	}
	if trail != "" {
		room -= lipgloss.Width(trail) + 1
	}
	if tag != "" {
		tag = cutText(tag, max(room, 0)*2/3)
		room -= lipgloss.Width(tag)
	}
	left := lead + titleStyle.Render(cutText(title, room)) + tag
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
	fg, dim := cardStyles(s.Offline)

	mark, markColor := m.sessionMark(s)

	showMeta := !m.appearance.hideSessionCardMeta
	var titleStyle lipgloss.Style
	var trailing []string
	// A hidden meta line keeps a context that needs attention at the right
	// edge of the first line.
	if sum := s.Summary; !showMeta && sum != nil && sum.HasContext && sum.ContextPct >= highContextPct {
		trailing = append(trailing, contextPart(sum.ContextPct, fg))
	}
	tag := ""
	if filled {
		titleStyle = fg(ColorTextPrimary).Bold(true)
		if showAgent {
			if label, st := agentLabel(s.Agent); label != "" {
				if s.Offline {
					st = fgStyle(ColorTextMuted)
				}
				trailing = append(trailing, st.Render(label))
			}
		}
	} else {
		titleStyle = fg(ColorTextPrimary)
		quiet := s.Offline
		switch s.Status {
		case session.StatusIdle, session.StatusDead, session.StatusDiscovered:
			quiet = true
			if !s.Offline {
				titleStyle = fgStyle(ColorQuietTitle) // faint in the fallback
			}
		}
		if t := cardTime(s); t != "" {
			trailing = append(trailing, dim.Render(t))
		}
		// The meta line leads with the agent; when it is hidden the agent
		// sits beside the title, in its own color unless the card is dim.
		if showAgent && !showMeta {
			if label, st := agentLabel(s.Agent); label != "" {
				if quiet {
					st = dim
				}
				tag = st.Render(" · " + label)
			}
		}
	}
	if showNode {
		trailing = append(trailing, dim.Render(Icon.Node.Glyph+" "+hostName(s.NodeLabel)))
	}
	lines := m.cardHeader(s, w, mark, markColor, titleStyle, tag, trailing)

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
	}
	if showMeta {
		if label, _ := agentLabel(s.Agent); label != "" && !filled {
			meta = append(meta, dim.Render(label))
		}
		if sum := s.Summary; sum != nil {
			if sum.ModelName != "" {
				meta = append(meta, fg(modelColorOf(sum.ModelColor)).Render(sum.ModelName))
			}
			if sum.HasContext {
				meta = append(meta, contextPart(sum.ContextPct, fg))
			}
			if showsTokens(sum) {
				meta = append(meta, dim.Render(formatTokens(sum.Tokens)+" tok"))
			}
		}
	}
	if len(meta) > 0 {
		lines = append(lines, cutText(strings.Join(meta, dim.Render(sep)), w))
	}
	return lines
}

// contextPart is a card's context entry, in its threshold color.
func contextPart(pct float64, fg func(color.Color) lipgloss.Style) string {
	return fg(contextUsageColor(pct)).Render(formatPct(pct) + " ctx")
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
