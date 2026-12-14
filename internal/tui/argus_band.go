package tui

import (
	"fmt"
	"image/color"
	"strings"

	lipgloss "charm.land/lipgloss/v2"
	xansi "github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/transcript"
)

type argusKindStyle struct {
	verb     string // what the heading's name did, e.g. "sent a reply"
	color    color.Color
	markdown bool
}

// argusKindOf follows the argus-ui Claude Code plugin: messages draw their
// body as markdown, notices keep their lines (tool input) as written. It reads
// the colors on each call, so they follow the current theme.
func argusKindOf(kind string) argusKindStyle {
	switch kind {
	case "text":
		return argusKindStyle{"sent a message", ColorContextOk, true}
	case "task":
		return argusKindStyle{"sent a task", ColorInfo, true}
	case "reply":
		return argusKindStyle{"sent a reply", ColorContextOk, true}
	case "interaction":
		return argusKindStyle{"needs input", ColorContextWarn, false}
	case "turn_ended":
		return argusKindStyle{"finished its turn", ColorTextDim, false}
	case "interaction_ended":
		return argusKindStyle{"closed a prompt", ColorTextDim, false}
	}
	return argusKindStyle{"sent a " + kind, ColorTextDim, false}
}

// argusInnerWidth is the text width inside a message frame of width iw: the
// border and one column of padding on each side.
func argusInnerWidth(iw int) int { return max(iw-4, 10) }

// argusBody draws a message's body at width w, one string per line.
func (m tview) argusBody(msg transcript.ArgusMessage, w int) []string {
	if argusKindOf(msg.Kind).markdown {
		// glamour leaves long words (URLs, paths) and code lines wider than w;
		// the frame would wrap them, past what the fold and the spans count.
		return strings.Split(hardWrap(m.c.m.renderMD(msg.Body, w), w), "\n")
	}
	var out []string
	for _, l := range strings.Split(strings.ReplaceAll(msg.Body, "\r", ""), "\n") {
		out = append(out, strings.Split(xansi.Wrap(l, w, ""), "\n")...)
	}
	return out
}

// argusWho is who a message's heading names: the child for a notice about
// one, else the sender.
func argusWho(msg transcript.ArgusMessage) (name, session string) {
	if msg.Child != "" {
		return msg.Child, msg.ChildSession
	}
	return msg.From, msg.Session
}

// argusHeadingText is the heading's words, as a copy takes them.
func argusHeadingText(msg transcript.ArgusMessage) string {
	name, session := argusWho(msg)
	parts := []string{name, argusKindOf(msg.Kind).verb}
	if session != "" {
		parts = append(parts, session)
	}
	return strings.Join(append(parts, msg.ID), " ")
}

// argusIcon is the heading's icon in the kind's color: the user's for a
// message from the owner, else the agent's.
func argusIcon(msg transcript.ArgusMessage) string {
	glyph := Icon.Teammate.Glyph
	if name, _ := argusWho(msg); name == "owner" {
		glyph = Icon.User.Glyph
	}
	return fgStyle(argusKindOf(msg.Kind).color).Render(glyph)
}

// argusHeading is a message's heading at width w, with clock (if any) on the
// right: the icon, who, and what they did. Expanded, the session and the ID
// follow, and the session is cut first when they do not fit. Folded, a dim
// preview of the body follows instead.
func argusHeading(msg transcript.ArgusMessage, clock, preview string, expanded bool, w int) string {
	ks := argusKindOf(msg.Kind)
	name, session := argusWho(msg)
	dim := StyleDim
	head := argusIcon(msg) + " " + lipgloss.NewStyle().Bold(true).Foreground(ColorTextPrimary).Render(name) +
		" " + StyleSecondary.Render(ks.verb)
	var tail string
	switch {
	case expanded:
		tail = " " + dim.Render(msg.ID)
		room := w - lipgloss.Width(head) - lipgloss.Width(tail)
		if clock != "" {
			room -= lipgloss.Width(clock) + 1
		}
		if session != "" && room > 1 {
			head += " " + dim.Render(xansi.Truncate(session, room-1, "…"))
		}
	case preview != "":
		tail = dim.Render("  ·  " + preview)
	}
	head = xansi.Truncate(head+tail, w-lipgloss.Width(clock)-min(1, len(clock)), "…")
	if clock == "" {
		return head
	}
	return head + strings.Repeat(" ", max(1, w-lipgloss.Width(head)-lipgloss.Width(clock))) + clock
}

// argusMarkerCell is where the fold marker of e's band at width iw sits,
// relative to the band's first line: the last text cell of the first frame's
// heading, past the border and the padding.
func argusMarkerCell(e transcript.Entry, iw int) (x, y int) {
	y = 1 // the frame's top border
	if len(e.ArgusMessages) > 1 {
		y++ // the "argus · N messages" line
	}
	return 2 + argusInnerWidth(iw) - 1, y
}

// argusBand draws a user entry that holds argus messages: a framed block for
// each message. Folded, each frame holds one line: the heading, with a dim
// preview of the body. The first frame's heading ends in the fold marker.
func (m tview) argusBand(e transcript.Entry, expanded bool, iw int) (string, []cardSpan) {
	return m.argusFrames(e, expanded, true, iw)
}

// argusFrames is argusBand, with the fold marker only if marker is set: the
// detail frame cannot fold, so it draws none.
func (m tview) argusFrames(e transcript.Entry, expanded, marker bool, iw int) (string, []cardSpan) {
	inner := argusInnerWidth(iw)
	dim := StyleDim
	var blocks []string
	var spans []cardSpan
	if len(e.ArgusMessages) > 1 {
		blocks = append(blocks, dim.Render(fmt.Sprintf("argus · %d messages", len(e.ArgusMessages))))
		spans = append(spans, chromeSpans(1)...)
	}
	for i, msg := range e.ArgusMessages {
		ks := argusKindOf(msg.Kind)
		var preview string
		switch {
		case expanded:
		case ks.markdown:
			preview = m.mdPreview(msg.Body, inner)
		default:
			preview = firstTextLine(msg.Body)
		}
		var heading string
		switch {
		case i == 0 && marker:
			mk := rowMarker(expanded)
			heading = withMarker(argusHeading(msg, dim.Render(clockTime(e.Timestamp)), preview, expanded, inner-lipgloss.Width(mk)-1), mk, inner)
		case i == 0:
			heading = argusHeading(msg, dim.Render(clockTime(e.Timestamp)), preview, expanded, inner)
		default:
			heading = argusHeading(msg, "", preview, expanded, inner)
		}
		var body []string
		if expanded {
			body = m.argusBody(msg, inner)
		}
		content := append([]string{heading}, body...)
		frame := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(ks.color).
			Padding(0, 1).Width(inner + 4).Render(strings.Join(content, "\n"))
		blocks = append(blocks, frame)
		// A copy takes the heading's words and the body, not the frame.
		spans = append(spans, cardSpan{kind: spanSkip, lines: 1}, cardSpan{kind: spanWhole, lines: 1, src: argusHeadingText(msg)})
		if len(body) > 0 {
			sp := textSpan(strings.Join(body, "\n"), msg.Body)
			sp.framed = true
			spans = append(spans, sp)
		}
		spans = append(spans, cardSpan{kind: spanSkip, lines: 1})
	}
	return strings.Join(blocks, "\n"), spans
}
