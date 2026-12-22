package tui

import (
	"image/color"
	"regexp"
	"strings"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// cardFrame is what statusCard needs to know about a card besides its body.
type cardFrame struct {
	mark     color.Color // stripe color: sessionColor, or ColorBlocked
	border   color.Color // filled style only; ColorBorder unless waiting/blocked
	selected bool        // the cursor's card: ColorCardCursor and the cursor color (filled: border, dot: bar, stripe: full-width stripe, dim without focus)
}

func (m model) cardGap() bool { return m.appearance.statusStyle == styleFilled }

func (m model) cardInnerWidth(cardW int) int {
	if m.appearance.statusStyle == styleFilled {
		return max(cardW-4, 0)
	}
	// col0 (stripe or blank), one space of padding, the line, one space.
	return max(cardW-3, 0)
}

// bgPrefix returns the escape sequence that sets c as the background.
func bgPrefix(c color.Color) string { return sgrPrefix(lipgloss.NewStyle().Background(c)) }

// surfaceBg and raisedBg are bgPrefix of ColorSurface and ColorSurfaceRaised,
// set by initTheme.
var surfaceBg, raisedBg string

// cardSurfaceBg, cardCursorBg and transcriptCursorBg are bgPrefix of
// ColorCardSurface, ColorCardCursor and ColorTranscriptCursor, set by
// initTheme.
var cardSurfaceBg, cardCursorBg, transcriptCursorBg string

// sgrReset matches an SGR sequence that starts with a reset: \x1b[m, \x1b[0m
// or \x1b[0;31m.
var sgrReset = regexp.MustCompile(`\x1b\[0*(?:[;:][0-9;:]*)?m`)

// onSurface paints s on the surface background. Styled spans in s end with a
// reset, so the background is set again after each one.
func onSurface(s string, bg string) string {
	s = sgrReset.ReplaceAllStringFunc(s, func(r string) string { return r + bg })
	return bg + s + "\x1b[m"
}

// statusCard draws body inside the frame. Every row is exactly cardW wide;
// when cardW is smaller than the frame chrome, rows are cut to cardW.
func (m model) statusCard(f cardFrame, body []string, cardW int) string {
	rows := m.cardRows(f, body, cardW)
	for i, r := range rows {
		rows[i] = ansi.Truncate(r, cardW, "")
	}
	return strings.Join(rows, "\n")
}

// cardHeight is the rows statusCard draws body in: the body's and the two edge
// rows. It is 0 when a body line holds a newline, which only drawing measures.
func cardHeight(body []string) int {
	for _, l := range body {
		if strings.Contains(l, "\n") {
			return 0
		}
	}
	return len(body) + 2
}

func (m model) cardRows(f cardFrame, body []string, cardW int) []string {
	surface, bg := ColorCardSurface, cardSurfaceBg
	if f.selected {
		surface, bg = ColorCardCursor, cardCursorBg
	}
	inner := m.cardInnerWidth(cardW)
	edge := func(c color.Color) lipgloss.Style { return lipgloss.NewStyle().Foreground(c) }
	fill := lipgloss.NewStyle().Background(surface)
	// cell is a body line cut to inner width, on the surface, followed by
	// one trailing space and padding that carry the surface background.
	cell := func(line string) string {
		if inner == 0 {
			line = ""
		} else {
			line = truncateLine(line, inner)
		}
		n := max(inner-lipgloss.Width(line), 0) + 1
		return onSurface(line, bg) + fill.Render(strings.Repeat(" ", n))
	}
	// glyphs renders each glyph separately so each carries its own color.
	glyphs := func(st lipgloss.Style, gs ...string) string {
		var sb strings.Builder
		for _, g := range gs {
			sb.WriteString(st.Render(g))
		}
		return sb.String()
	}

	// The selected card gets the cursor color, as the sidebar trees do:
	// bright while the main pane has focus, dim otherwise. The filled style
	// draws its border in it and the dot style a bar at the left edge. The
	// stripe style keeps the status color while focused and goes dim
	// otherwise.
	var cursor color.Color
	mark := f.mark
	if f.selected {
		cursor = ColorTextDim
		if m.mainFocused() {
			cursor = ColorFocus
		} else {
			mark = cursor
		}
	}

	rows := make([]string, 0, len(body)+2)
	if m.appearance.statusStyle == styleFilled {
		// The border cells carry the surface, so no terminal background
		// shows between the line and the fill.
		// The selected card draws its whole border in the cursor color.
		line := f.border
		if cursor != nil {
			line = cursor
		}
		b := edge(line).Background(surface)
		h := strings.Repeat("─", max(cardW-2, 0))
		rows = append(rows, glyphs(b, "┌", h, "┐"))
		v := b.Render("│") + fill.Render(" ")
		for _, l := range body {
			rows = append(rows, v+cell(l)+b.Render("│"))
		}
		rows = append(rows, glyphs(b, "└", h, "┘"))
		return rows
	}

	top, bot := strings.Repeat("▄", cardW), strings.Repeat("▀", cardW)
	topRow, botRow := edge(surface).Render(top), edge(surface).Render(bot)
	var col0 string
	switch {
	case m.appearance.statusStyle == styleStripe:
		// The stripe is the right half of col0, on the terminal background,
		// so the surface starts in the next cell. Each cell then holds two
		// colors only, and the stripe runs through the edge rows to span the
		// card's whole height.
		// The selected card's stripe fills all of col0 instead.
		bar, topCorner, botCorner := "▐", "▗", "▝"
		if f.selected {
			bar, topCorner, botCorner = "█", "▄", "▀"
		}
		stripe := fgStyle(mark)
		col0 = stripe.Render(bar)
		if cardW > 0 {
			topRow = stripe.Render(topCorner) + edge(surface).Render(strings.Repeat("▄", cardW-1))
			botRow = stripe.Render(botCorner) + edge(surface).Render(strings.Repeat("▀", cardW-1))
		}
	case cursor != nil:
		col0 = edge(cursor).Background(surface).Render("▌")
	default:
		col0 = bg + " " + "\x1b[m"
	}
	pad := fill.Render(" ")
	if cardW < 2 {
		pad = ""
	}
	rows = append(rows, topRow)
	for _, l := range body {
		rows = append(rows, col0+pad+cell(l))
	}
	rows = append(rows, botRow)
	return rows
}
