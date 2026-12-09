package tui

import (
	"encoding/json"
	"fmt"
	"image/color"
	"strings"
	"unicode/utf8"

	lipgloss "charm.land/lipgloss/v2"
	xansi "github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/session"
)

// interactionLabel names what a pending interaction asks of the user, as the
// app's interactionLabel does.
func interactionLabel(agent string, ix *session.Interaction) string {
	switch ix.Kind {
	case session.InteractionPermission:
		if ix.ToolName != "" {
			return "Permission: " + toolDisplayName(agent, ix.ToolName)
		}
		return "Permission"
	case session.InteractionPlan:
		return "Plan review"
	case session.InteractionQuestion:
		return "Question"
	case session.InteractionIdle:
		return "Reply"
	case session.InteractionTerminal:
		if ix.Title != "" {
			return ix.Title
		}
		return "Terminal dialog"
	}
	return "Respond"
}

// blockedMessage is the interaction's message; "" when it is blank or, on a
// question, repeats the kind label or the question text.
func blockedMessage(agent string, ix *session.Interaction) string {
	m := ix.Message
	if strings.TrimSpace(m) == "" {
		return ""
	}
	if ix.Kind != session.InteractionQuestion {
		return m
	}
	norm := func(s string) string { return strings.ToLower(strings.TrimSpace(s)) }
	label := norm(interactionLabel(agent, ix))
	got := norm(m)
	if got == label || got == label+"s" {
		return ""
	}
	if len(ix.Questions) > 0 && got == norm(ix.Questions[0].Question) {
		return ""
	}
	return m
}

// maxParsedInput is the largest tool input parsed as JSON for its command.
const maxParsedInput = 64 << 10

// cutBytes cuts s to at most n bytes, on a rune boundary.
func cutBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// blockedPreview is the command a permission asks to run, or the start of a
// plan, as at most three lines.
func blockedPreview(ix *session.Interaction) []string {
	switch ix.Kind {
	case session.InteractionPermission:
		in := ix.ToolInput
		if in == "" {
			return nil
		}
		var j struct {
			Command *string `json:"command"`
		}
		// A huge input is not parsed on every render; its start is shown as is.
		if len(in) <= maxParsedInput && json.Unmarshal([]byte(in), &j) == nil && j.Command != nil {
			in = *j.Command
		}
		in = cutBytes(in, 1000)
		if strings.TrimSpace(in) == "" {
			return nil
		}
		ls := strings.Split(strings.ReplaceAll(in, "\r", ""), "\n")
		if len(ls) > 3 {
			ls = ls[:3]
		}
		for i, l := range ls {
			ls[i] = strings.ReplaceAll(l, "\t", "    ")
		}
		return ls
	case session.InteractionPlan:
		var ls []string
		for _, l := range strings.Split(cutBytes(ix.Plan, 1000), "\n") {
			if l = strings.TrimRight(l, " \t\r"); strings.TrimSpace(l) != "" {
				ls = append(ls, strings.ReplaceAll(l, "\t", "    "))
				if len(ls) == 3 {
					break
				}
			}
		}
		return ls
	}
	return nil
}

func blockedIcon(k session.InteractionKind) string {
	switch k {
	case session.InteractionPermission:
		return glyphShield
	case session.InteractionQuestion:
		return glyphHelp
	case session.InteractionPlan:
		return glyphDocument
	case session.InteractionTerminal:
		return glyphTerminal
	case session.InteractionIdle:
		return glyphBell
	}
	return glyphBell
}

// blockedBody is the app's BlockedCard body: header, kind line, message,
// question, options and preview. w is the card's inner width.
func (m model) blockedBody(s session.Session, w int, showNode bool) []string {
	ix := s.Interaction
	fg := func(c color.Color) lipgloss.Style {
		if s.Offline {
			c = ColorTextMuted
		}
		return lipgloss.NewStyle().Foreground(c)
	}
	blocked := fg(ColorBlocked)

	mark, markColor := statusGlyph(s.Status), ColorBlocked
	if s.Offline {
		mark, markColor = "○", ColorBorder
	}
	var trailing []string
	if t := cardTime(s); t != "" {
		trailing = append(trailing, fg(ColorTextDim).Render(t))
	}
	if showNode {
		trailing = append(trailing, fg(ColorTextDim).Render(Icon.Node.Glyph+" "+hostName(s.NodeLabel)))
	}
	lines := m.cardHeader(s, w, mark, markColor, fg(ColorCardText).Bold(true), trailing)

	var question *session.QuestionSpec
	if ix.Kind == session.InteractionQuestion && len(ix.Questions) > 0 {
		question = &ix.Questions[0]
	}

	label := interactionLabel(s.Agent, ix)
	if question != nil && len(ix.Questions) > 1 {
		label += fmt.Sprintf(" · 1 of %d", len(ix.Questions))
	}
	lines = append(lines, blocked.Render(cutText(blockedIcon(ix.Kind)+" "+label, w)))

	for _, l := range wrapLines(blockedMessage(s.Agent, ix), w, 4) {
		lines = append(lines, fg(ColorTextSecondary).Render(l))
	}
	if question != nil {
		for _, l := range wrapLines(question.Question, w, 2) {
			lines = append(lines, fg(ColorCardText).Render(l))
		}
		if n := len(question.Options); n > 0 {
			opts := question.Options
			if n > 3 {
				opts = append(append([]string{}, opts[:3]...), fmt.Sprintf("+%d", n-3))
			}
			lines = append(lines, fg(ColorTextSecondary).Render(cutText(strings.Join(opts, "  "), w)))
		}
	}

	// The preview is one span per row, padded to w. It sets the default
	// background (SGR 49) so it reads as inset against the card surface; the
	// span holds no reset, so onSurface restores the surface only after it.
	prev := fg(ColorCardText)
	for _, l := range blockedPreview(ix) {
		l = stripControls(xansi.Strip(l))
		row := " " + cutText(l, w-2) + " "
		row += strings.Repeat(" ", max(0, w-lipgloss.Width(row)))
		lines = append(lines, "\x1b[49m"+prev.Render(row))
	}
	return lines
}
