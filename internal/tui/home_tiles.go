package tui

import (
	"image/color"
	"strconv"
	"strings"

	lipgloss "charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// tileLabelChipW is the narrowest chip that holds its label: the stripe, a
// space, a two-digit count, a space, the seven-cell label and a space. A
// narrower chip drops the label.
const tileLabelChipW = 13

var tileLabels = [3]string{"BLOCKED", "WAITING", "WORKING"}

func tileColor(t tileStatus) color.Color {
	switch t {
	case tileBlocked:
		return ColorBlocked
	case tileWaiting:
		return ColorWaiting
	}
	return ColorOngoing
}

// tileRow is a row of status tiles, cardW cells wide: three equal chips with
// a hit zone each that toggles scope's filter. The row is drawn at (x, y).
func (m model) tileRow(c *ctx, x, y, cardW int, scope string) string {
	counts, active := m.tileCountsFor(scope), m.statusFilterFor(scope)
	chipW := max(cardW-2, 3) / 3
	rem := max(cardW-2-3*chipW, 0)
	var sb strings.Builder
	off := 0
	for i := range 3 {
		if i > 0 {
			gap := 1
			if i <= rem {
				gap++
			}
			sb.WriteString(strings.Repeat(" ", gap))
			off += gap
		}
		t := tileStatus(i)
		sb.WriteString(tileChip(t, counts[t], active[t], chipW))
		c.hitZone(uv.Rect(x+off, y, chipW, 1), hitTarget{kind: hitStatusTile, index: i, scope: scope})
		off += chipW
	}
	return sb.String()
}

// tileChip is one tile: the stripe on the canvas, then the count and label on
// the card surface, raised when the tile is active. The stripe and count are
// dim at 0; the label is dim unless the tile is active. The fallback theme has no
// surfaces, so the active chip is reverse video there.
func tileChip(t tileStatus, n int, active bool, w int) string {
	var bg string
	if fallbackDim(ColorSurface) {
		if active {
			bg = sgrPrefix(lipgloss.NewStyle().Reverse(true))
		}
	} else if active {
		bg = raisedBg
	} else {
		bg = surfaceBg
	}
	count := strconv.Itoa(n)
	stripe := fgStyle(tileColor(t))
	countSt := lipgloss.NewStyle().Bold(true).Foreground(tileColor(t))
	if n == 0 {
		stripe, countSt = fgStyle(ColorTextDim), fgStyle(ColorTextDim)
	}
	labelSt := StyleDim
	if active {
		labelSt = fgStyle(tileColor(t))
	}
	body := " " + countSt.Render(count)
	if w >= tileLabelChipW {
		body += strings.Repeat(" ", max(1, 3-len(count))) + labelSt.Render(tileLabels[t])
	}
	inner := max(w-1, 0)
	body = ansi.Truncate(body, inner, "")
	body += strings.Repeat(" ", max(inner-lipgloss.Width(body), 0))
	return stripe.Render("▐") + onSurface(body, bg)
}

// sgrPrefix returns the escape sequence st opens with.
func sgrPrefix(st lipgloss.Style) string {
	s := st.Render("x")
	return s[:strings.Index(s, "x")]
}
