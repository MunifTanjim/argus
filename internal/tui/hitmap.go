package tui

import (
	"image"

	lipgloss "charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
)

type region int

const (
	regTree region = iota
	regTreeDivider
	regMain
	regDock
	regRight
	regFilesDivider
	regPopup
	regTitle
)

func (r region) container() (container, bool) {
	switch r {
	case regTree:
		return leftSidebar, true
	case regMain:
		return mainPane, true
	case regDock:
		return sessionDock, true
	case regRight:
		return rightSidebar, true
	}
	return 0, false
}

func (k container) region() region {
	switch k {
	case leftSidebar:
		return regTree
	case rightSidebar:
		return regRight
	case sessionDock:
		return regDock
	}
	return regMain
}

type hitKind int

const (
	hitRow hitKind = iota
	hitTab
	hitFold
	hitClose
	hitBrand
	// hitChip is a chip above the dock; index is its chipKind.
	hitChip
	// hitStatusTile is a status tile; index is its tileStatus and scope its
	// filter scope.
	hitStatusTile
	// hitInfo opens the details of the session, or of History's project.
	hitInfo
	// hitResume resumes the open past session.
	hitResume
	// hitImageClose is the close button of an image pill in the input; index
	// is the image's number.
	hitImageClose
)

type hitTarget struct {
	kind  hitKind
	index int
	scope string // a status tile's filter scope
}

// rowSpan is the lines [top, bottom) of item index. A lead row is one the
// cursor skips (see itemLines.addRow).
type rowSpan struct {
	index, top, bottom int
	lead               bool
}

type hitZone struct {
	rect   uv.Rectangle
	target hitTarget
}

// textHit maps screen cells to a pane's line buffer: buffer line
// scroll+(y-top), buffer column x-left. Lines [scroll, end) show.
type textHit struct{ top, left, scroll, end int }

// hitArea rows and zones are relative to rect.Min.
type hitArea struct {
	region region
	rect   uv.Rectangle
	rows   []rowSpan
	zones  []hitZone
	text   *textHit
}

// textAt is the buffer point under a screen cell, unclamped so a drag past
// the edge keeps going; inside reports whether it is on a shown text line.
func (a *hitArea) textAt(x, y int) (line, col int, inside bool) {
	t := a.text
	line = t.scroll + y - a.rect.Min.Y - t.top
	col = x - a.rect.Min.X - t.left
	return line, col, line >= t.scroll && line < t.end
}

func (a *hitArea) target(x, y int) (hitTarget, bool) {
	p := image.Pt(x, y).Sub(a.rect.Min)
	for i := len(a.zones) - 1; i >= 0; i-- {
		if p.In(a.zones[i].rect) {
			return a.zones[i].target, true
		}
	}
	for _, s := range a.rows {
		if p.Y >= s.top && p.Y < s.bottom {
			return hitTarget{kind: hitRow, index: s.index}, true
		}
	}
	return hitTarget{}, false
}

// hitMap is rebuilt on every render, so a click acts on what the user saw.
type hitMap struct{ areas []*hitArea }

func (h *hitMap) reset() {
	if h != nil {
		h.areas = h.areas[:0]
	}
}

func (h *hitMap) add(r region, rect uv.Rectangle) *hitArea {
	if h == nil {
		return nil
	}
	a := &hitArea{region: r, rect: rect}
	h.areas = append(h.areas, a)
	return a
}

// at: a later area covers an earlier one.
func (h *hitMap) at(x, y int) (*hitArea, bool) {
	if h == nil {
		return nil, false
	}
	p := image.Pt(x, y)
	for i := len(h.areas) - 1; i >= 0; i-- {
		if p.In(h.areas[i].rect) {
			return h.areas[i], true
		}
	}
	return nil, false
}

// rowStart is the screen cell where item index of region r starts.
func (h *hitMap) rowStart(r region, index int) (uv.Position, bool) {
	if h == nil {
		return uv.Position{}, false
	}
	for _, a := range h.areas {
		if a.region != r {
			continue
		}
		for _, s := range a.rows {
			if s.index == index {
				return uv.Pos(a.rect.Min.X, a.rect.Min.Y+s.top), true
			}
		}
	}
	return uv.Position{}, false
}

func (c *ctx) recording() bool { return c.area != nil }

func (c *ctx) below(dy int) *ctx { return &ctx{m: c.m, area: c.area, dx: c.dx, dy: c.dy + dy} }

func (c *ctx) right(dx int) *ctx { return &ctx{m: c.m, area: c.area, dx: c.dx + dx, dy: c.dy} }

func (c *ctx) hitRows(spans ...rowSpan) {
	if c.area == nil {
		return
	}
	for _, s := range spans {
		c.area.rows = append(c.area.rows, rowSpan{index: s.index, top: s.top + c.dy, bottom: s.bottom + c.dy})
	}
}

func (c *ctx) hitZone(r uv.Rectangle, t hitTarget) {
	if c.area != nil {
		c.area.zones = append(c.area.zones, hitZone{rect: r.Add(image.Pt(c.dx, c.dy)), target: t})
	}
}

func (c *ctx) hitText(top, left, scroll, end int) {
	if c.area != nil {
		c.area.text = &textHit{top: top + c.dy, left: left + c.dx, scroll: scroll, end: end}
	}
}

func (c *ctx) hitTabs(x, y, sep int, labels ...string) {
	for i, l := range labels {
		w := lipgloss.Width(l)
		c.hitZone(uv.Rect(x, y, w, 1), hitTarget{kind: hitTab, index: i})
		x += w + sep
	}
}

// hitRect is for a popup that centers itself while it draws.
func (c *ctx) hitRect(r uv.Rectangle) {
	if c.area != nil {
		c.area.rect = r
	}
}

// hitStarts records the rows of n items, item i spanning lines span(i), of
// which lines [scroll, end) show.
func hitStarts(c *ctx, n int, span func(i int) (int, int), scroll, end int) {
	for i := range n {
		s, e := span(i)
		if top, bottom := max(s, scroll), min(e, end); top < bottom {
			c.hitRows(rowSpan{index: i, top: top - scroll, bottom: bottom - scroll})
		}
	}
}
