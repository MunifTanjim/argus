package tui

import (
	"strings"

	lipgloss "charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/ultraviolet/layout"
)

// Panels compose the way Crush does: each draws into its own rectangle of an
// ultraviolet buffer, which clips to the rectangle so styles cannot bleed
// between columns.

type hpanel struct {
	content string
	con     layout.Constraint
	joined  bool // takes the trailing space of the divider before it
}

func fixedPanel(content string, w int) hpanel { return hpanel{content: content, con: layout.Len(w)} }

func flexPanel(content string) hpanel { return hpanel{content: content, con: layout.Fill(1)} }

func joinedPanel(content string, w int) hpanel {
	return hpanel{content: content, con: layout.Len(w), joined: true}
}

func composeH(width, height int, panels ...hpanel) string {
	if width < 1 || height < 1 || len(panels) == 0 {
		return ""
	}
	cons := make([]layout.Constraint, 0, 2*len(panels)-1)
	for i, p := range panels {
		switch {
		case i == 0:
		case p.joined:
			cons = append(cons, layout.Len(dividerWidth-1))
		default:
			cons = append(cons, layout.Len(dividerWidth))
		}
		cons = append(cons, p.con)
	}
	rects := layout.Horizontal(cons...).Split(uv.Rect(0, 0, width, height))

	scr := uv.NewScreenBuffer(width, height)
	for i, p := range panels {
		r := rects[2*i] // panels at even indices
		if i+1 < len(panels) {
			// A panel may draw into the divider's blank cell before the bar
			// (a selected row's fill), as the panel after it draws into the
			// one past the bar.
			r.Max.X++
		}
		uv.NewStyledString(p.content).Draw(scr, r)
	}
	for i := 1; i < len(panels); i++ {
		drawVDivider(scr, rects[2*i-1]) // dividers at odd indices
	}
	return scr.Render()
}

// drawVDivider draws the bar in the divider's second cell and blanks the cells
// after it; the first cell is the panel before it's to draw.
func drawVDivider(scr uv.ScreenBuffer, rect uv.Rectangle) {
	bar := lipgloss.NewStyle().Foreground(ColorBorder).Render("│")
	line := bar + strings.Repeat(" ", rect.Dx()-2)
	content := strings.TrimRight(strings.Repeat(line+"\n", rect.Dy()), "\n")
	rect.Min.X++
	uv.NewStyledString(content).Draw(scr, rect)
}

// frameRule is a border row between the frame's margins. At each column of
// cols, a vertical divider meets it with junction: '┬' under the top bar, '┴'
// over the footer. A column of 0 or less has no divider.
func frameRule(width int, junction rune, cols ...int) string {
	cells := []rune(strings.Repeat(GlyphHRule, max(0, width-2*screenMargin)))
	for _, x := range cols {
		if i := x - screenMargin; x > 0 && i >= 0 && i < len(cells) {
			cells[i] = junction
		}
	}
	return strings.Repeat(" ", screenMargin) + lipgloss.NewStyle().Foreground(ColorBorder).Render(string(cells))
}
