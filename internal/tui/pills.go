package tui

import (
	"slices"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	xansi "github.com/charmbracelet/x/ansi"
)

// markerSpan is a marker of a draft image in one line of the draft: runes
// [start, end).
type markerSpan struct{ start, end, n int }

// markerSpans returns the markers of the images in imgs in line, in order.
// A marker of no image is plain text.
func markerSpans(line string, imgs []draftImage) []markerSpan {
	var spans []markerSpan
	for _, loc := range markerRe.FindAllStringSubmatchIndex(line, -1) {
		n, err := strconv.Atoi(line[loc[2]:loc[3]])
		if err != nil || line[loc[0]:loc[1]] != markerText(n) {
			continue
		}
		if !slices.ContainsFunc(imgs, func(im draftImage) bool { return im.n == n }) {
			continue
		}
		start := len([]rune(line[:loc[0]]))
		spans = append(spans, markerSpan{start: start, end: start + len([]rune(line[loc[0]:loc[1]])), n: n})
	}
	return spans
}

// imagePill is image im's pill: one cell narrower than its marker, whose first cell
// stays a gap before the pill, where the cursor can show. It reads
// " <state> #n <close> ", and the close button shows only with the mouse on.
func imagePill(m model, im draftImage) string {
	st := chipStyle()
	var icon string
	switch {
	case im.pending():
		icon = st.Foreground(ColorOngoing).Render(spinnerFrame(m))
	case im.state == imgFailed:
		icon = st.Foreground(ColorError).Render("✗")
	default:
		icon = st.Render(GlyphImage)
	}
	end := st.Render("  ")
	if m.mouse {
		end = st.Render(" " + glyphClose)
	}
	return st.Render(" ") + icon + st.Render(" #"+strconv.Itoa(im.n)) + end + st.Render(" ")
}

// pillCloseCol is the close button's cell in image n's marker.
func pillCloseCol(n int) int { return len(markerText(n)) - 2 }

// pillSpot is the close button of image n's pill, at a cell of the input's
// drawn lines.
type pillSpot struct{ line, col, n int }

// pillLines draws a pill over each image marker that lines show whole. The
// pill takes the marker's cells, so the wrap and the cursor stay where the
// input put them.
func pillLines(m model, lines []string, imgs []draftImage) ([]string, []pillSpot) {
	var spots []pillSpot
	for i, line := range lines {
		plain := xansi.Strip(line)
		locs := markerRe.FindAllStringSubmatchIndex(plain, -1)
		for j := len(locs) - 1; j >= 0; j-- {
			loc := locs[j]
			n, err := strconv.Atoi(plain[loc[2]:loc[3]])
			if err != nil || plain[loc[0]:loc[1]] != markerText(n) {
				continue
			}
			k := slices.IndexFunc(imgs, func(im draftImage) bool { return im.n == n })
			if k < 0 {
				continue
			}
			c0 := xansi.StringWidth(plain[:loc[0]])
			c1 := c0 + len(markerText(n))
			gap := blankCell(xansi.Cut(line, c0, c0+1))
			line = xansi.Cut(line, 0, c0) + gap + imagePill(m, imgs[k]) + xansi.Cut(line, c1, xansi.StringWidth(line))
			spots = append(spots, pillSpot{line: i, col: c0 + pillCloseCol(n), n: n})
		}
		lines[i] = line
	}
	return lines, spots
}

// blankCell is cell, a marker's styled "[", with the "[" made a space. The
// style stays, so a cursor drawn on the cell still shows.
func blankCell(cell string) string {
	for i := len(cell) - 1; i >= 0; i-- {
		if cell[i] == '[' && (i == 0 || cell[i-1] != '\x1b') {
			return cell[:i] + " " + cell[i+1:]
		}
	}
	return cell
}

// cursorSpans returns the image markers in the cursor's line of the input.
func (d dockComp) cursorSpans() []markerSpan {
	lines := strings.Split(d.reply.Value(), "\n")
	row := d.reply.Line()
	if row >= len(lines) {
		return nil
	}
	return markerSpans(lines[row], d.imgs)
}

// deleteMarker removes a whole image marker for a backspace just after it or a
// delete just before it, and reports whether it did.
func (d *dockComp) deleteMarker(msg tea.KeyPressMsg) bool {
	col := d.reply.Column()
	back := key.Matches(msg, d.reply.KeyMap.DeleteCharacterBackward)
	fwd := key.Matches(msg, d.reply.KeyMap.DeleteCharacterForward)
	if !back && !fwd {
		return false
	}
	for _, sp := range d.cursorSpans() {
		if (back && sp.end == col) || (fwd && sp.start == col) {
			d.removeSpans(func(row int, s markerSpan) bool { return row == d.reply.Line() && s == sp })
			return true
		}
	}
	return false
}

// snapMarker moves a cursor that landed inside an image marker to the
// marker's edge: its start when it moved back, its end otherwise.
func (d *dockComp) snapMarker(prevRow, prevCol int) {
	row, col := d.reply.Line(), d.reply.Column()
	back := row < prevRow || (row == prevRow && col < prevCol)
	for _, sp := range d.cursorSpans() {
		if col > sp.start && col < sp.end {
			if back {
				d.reply.SetCursorColumn(sp.start)
			} else {
				d.reply.SetCursorColumn(sp.end)
			}
			return
		}
	}
}

// removeImage removes every marker of image n from the input.
func (d *dockComp) removeImage(n int) {
	d.removeSpans(func(_ int, s markerSpan) bool { return s.n == n })
}

// removeSpans removes the image markers that drop reports, and keeps the
// cursor on the text it was on.
func (d *dockComp) removeSpans(drop func(row int, s markerSpan) bool) {
	lines := strings.Split(d.reply.Value(), "\n")
	row, col := d.reply.Line(), d.reply.Column()
	changed := false
	for r, line := range lines {
		runes := []rune(line)
		spans := markerSpans(line, d.imgs)
		for i := len(spans) - 1; i >= 0; i-- {
			sp := spans[i]
			if !drop(r, sp) {
				continue
			}
			runes = append(runes[:sp.start:sp.start], runes[sp.end:]...)
			changed = true
			if r == row {
				switch {
				case col >= sp.end:
					col -= sp.end - sp.start
				case col > sp.start:
					col = sp.start
				}
			}
		}
		lines[r] = string(runes)
	}
	if !changed {
		return
	}
	d.reply.SetValue(strings.Join(lines, "\n"))
	d.setCursor(row, col)
}

// setCursor puts the input's cursor at rune col of line row. The input moves
// only by drawn lines, so it steps down from the top to the row.
func (d *dockComp) setCursor(row, col int) {
	d.reply.MoveToBegin()
	for range len(d.reply.Value()) {
		if d.reply.Line() >= row {
			break
		}
		d.reply.CursorDown()
	}
	d.reply.SetCursorColumn(col)
}

// hitPills records the close buttons of the input's pills, from cell (x, y) of
// c, when the input shows whole in rows.
func (d dockComp) hitPills(c *ctx, x, y, rows int, focused bool) {
	var lines []string
	var spots []pillSpot
	if focused {
		w, _, _ := d.dockWidths(c)
		lines, spots, _ = d.idleInput(c, w)
	} else {
		lines, spots = d.composeInput(c)
	}
	if len(lines) > rows {
		return
	}
	for _, s := range spots {
		c.hitZone(uv.Rect(x+s.col, y+s.line, 1, 1), hitTarget{kind: hitImageClose, index: s.n})
	}
}
