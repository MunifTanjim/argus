package tui

import (
	"fmt"
	"strings"

	lipgloss "charm.land/lipgloss/v2"

	"github.com/MunifTanjim/argus/internal/session"
)

// A live transcript is a history region over the session region: the input, or
// the pending prompt in its place.

// mainFocused reports whether the main pane draws as focused: it has the keys,
// the terminal window has focus, and no popup covers it.
func (m model) mainFocused() bool {
	return m.lit(mainPane) && len(m.popups) == 0
}

// leftFocused reports whether the left sidebar draws as focused: it has the
// keys, the terminal window has focus, and no popup covers it.
func (m model) leftFocused() bool {
	return m.lit(leftSidebar) && len(m.popups) == 0
}

// historyBody renders the top region (transcript or detail sub-view).
func (m tview) historyBody() string {
	if m.historyView == histDetail {
		return m.detailBody()
	}
	return m.transcriptBody()
}

// sessionLayout returns the history and region heights; the region expands to
// its content only when focused.
func (m *model) sessionLayout() (historyH, dockH int) {
	avail := m.sessionRows()
	if !m.dockShown() {
		return avail, 0
	}
	dockH = m.dock.dockHeight(&ctx{m: m}, avail)
	return max(1, avail-dockH), dockH
}

// sessionRows is the height the history region and the dock share: the body
// less the footer rows.
func (m model) sessionRows() int { return max(1, m.bodyHeight()-footerRows) }

// dockChrome is the rows the region spends around its body: a blank margin
// that sets it off from the transcript, then the top and bottom rules.
const dockChrome = 3

// dockHeight is the region's height out of avail rows, its chrome and the
// chips above it included.
func (d dockComp) dockHeight(c *ctx, avail int) int {
	h, _ := d.dockLayout(c, avail)
	return h
}

// dockLayout is the region's height out of avail rows and the rows of it the
// chips take. The chips drop when they would leave the body under one row.
func (d dockComp) dockLayout(c *ctx, avail int) (h, chips int) {
	chips = c.m.chipRows()
	h = d.heightWith(c, avail, chips)
	if chips > 0 && h-dockChrome-chips < 1 {
		chips = 0
		h = d.heightWith(c, avail, 0)
	}
	return h, chips
}

func (d dockComp) heightWith(c *ctx, avail, chips int) int {
	switch {
	case c.m.focused == sessionDock:
		return min(max(d.dockContentLines(c)+dockChrome, dockChrome+1)+chips, avail-1)
	case c.m.composing():
		return min(len(d.composeLines(c))+dockChrome+chips, max(dockChrome+1+chips, avail/3))
	default:
		return dockChrome + 1 + chips
	}
}

// dockChips is the rows the chips take in the drawn region.
func (d dockComp) dockChips(c *ctx) int {
	_, chips := d.dockLayout(c, c.m.sessionRows())
	return chips
}

// dockBodyHeight is the rows the region's body gets: its height less the
// chrome and the chips.
func (d dockComp) dockBodyHeight(c *ctx) int {
	h, chips := d.dockLayout(c, c.m.sessionRows())
	return h - dockChrome - chips
}

// dockSummary is the one-line description shown in the collapsed dock.
func dockSummary(agent string, ix *session.Interaction) string {
	switch ix.Kind {
	case session.InteractionQuestion:
		if len(ix.Questions) > 1 {
			return fmt.Sprintf("%d questions", len(ix.Questions))
		}
		if len(ix.Questions) == 1 && ix.Questions[0].Question != "" {
			return ix.Questions[0].Question
		}
		return "Question"
	case session.InteractionPermission:
		if ix.Title != "" {
			return ix.Title
		}
		if ix.ToolName != "" {
			return "Allow " + toolDisplayName(agent, ix.ToolName) + "?"
		}
		return "Permission request"
	case session.InteractionPlan:
		return "Review plan"
	default: // idle
		if ix.Message != "" {
			return ix.Message
		}
		return "Waiting for input"
	}
}

// dockSummaryLine renders the collapsed dock body: accent marker + summary left,
// dim "Tab to answer" hint right.
func (m model) dockSummaryLine(width int) string {
	ix := m.interaction()
	if ix == nil {
		return ""
	}
	hint := StyleDim.Render("⇥ Tab to answer")
	leftW := max(1, width-lipgloss.Width(hint)-1)
	left := Icon.Collapsed.WithColor(ColorAccent) + " " + dockSummary(m.liveAgent(), ix)
	leftBlock := lipgloss.NewStyle().Width(leftW).Render(truncateLine(left, leftW))
	return lipgloss.JoinHorizontal(lipgloss.Top, leftBlock, " ", hint)
}

func (m model) dockWidth() int { return containerWidthOf(m.layout().dockW) }

// inputWidth is the input's width: the dock's, less a blank cell at the right
// edge. Its marker sits on the rules' left edge.
func (m model) inputWidth() int { return max(1, m.dockWidth()-1) }

// dockBodyIndent is where the dock body starts: on the transcript text column,
// past the transcript's gutter.
func (m model) dockBodyIndent() int {
	l := m.layout()
	return l.x + detailGutter - l.dockX
}

// dockContentWidth is the dock body's width: the transcript text width.
func (m model) dockContentWidth() int { return max(1, m.transcriptWidth()-detailGutter) }

// dockWidths splits the dock into an option-list column and a preview column.
// side is false (single full-width column) when there's no preview or the
// terminal is too narrow to split.
func (d dockComp) dockWidths(c *ctx) (leftW, rightW int, side bool) {
	W := c.m.dockContentWidth()
	if d.focusedOptionPreview(c) == "" {
		return W, 0, false
	}
	leftW = W * 2 / 5
	rightW = W - leftW - 1 // 1-column gap
	if leftW < 24 || rightW < 24 {
		return W, 0, false
	}
	return leftW, rightW, true
}

// dockContentLines is the unclamped line count of the dock body: the option
// list, plus any preview (beside it = taller column; stacked = sum).
func (d dockComp) dockContentLines(c *ctx) int {
	preview := d.focusedOptionPreview(c)
	leftW, _, side := d.dockWidths(c)
	leftLines, _, _ := d.promptLinesWidth(c, leftW)
	if preview == "" {
		return len(leftLines)
	}
	previewLines := strings.Count(preview, "\n") + 1 + 2 // + border rows
	if side {
		return max(len(leftLines), previewLines)
	}
	return len(leftLines) + previewLines // stacked
}

// dockBody composes the dock body within height rows: a single option column,
// or options + boxed preview (side-by-side, or stacked when too narrow). The
// option column is windowed around its active control so controls stay visible.
func (d dockComp) dockBody(c *ctx, height int) string {
	preview := d.focusedOptionPreview(c)
	leftW, rightW, side := d.dockWidths(c)
	lines, anchor, ctrlStart := d.promptLinesWidth(c, leftW)
	left := d.dockScrollBody(lines, height, anchor, ctrlStart, leftW)

	switch {
	case preview == "":
		return left
	case side:
		right := previewBox(preview, rightW, height)
		return lipgloss.JoinHorizontal(lipgloss.Top, left, " ", right)
	default: // too narrow: stack a compact preview box under the options
		stacked := strings.Join(lines, "\n") + "\n" + previewBox(preview, leftW, max(3, height/2))
		return windowLines(stacked, height, anchor)
	}
}

// splitDock divides the dock lines into a scrollable body (above the controls)
// and the pinned control block, for a dock of totalH rows. ok is false when the
// content all fits, or the controls alone fill the dock (no room to pin and
// scroll) — callers then fall back to the non-scrolling windowLines path.
func splitDock(lines []string, totalH, ctrlStart int) (body, ctrl []string, ok bool) {
	if totalH <= 0 || len(lines) <= totalH {
		return nil, nil, false
	}
	if ctrlStart < 0 || ctrlStart > len(lines) {
		ctrlStart = len(lines)
	}
	ctrl = lines[ctrlStart:]
	// Empty controls = nothing to pin; controls filling the dock = nothing left to
	// scroll. Either way, fall through to the non-scrolling path.
	if len(ctrl) == 0 || len(ctrl) >= totalH {
		return nil, nil, false
	}
	return lines[:ctrlStart], ctrl, true
}

// dockGeom resolves splitDock plus the visible body height: bodyH is the rows
// available to the scrolling body, one fewer than the region when a scroll-hint
// row is reserved (region >= 2). Shared by rendering and scroll-offset math so
// the two can't drift. ok mirrors splitDock (false = body doesn't scroll).
func dockGeom(lines []string, totalH, ctrlStart int) (body, ctrl []string, bodyH int, ok bool) {
	body, ctrl, ok = splitDock(lines, totalH, ctrlStart)
	if !ok {
		return nil, nil, 0, false
	}
	region := totalH - len(ctrl) // >= 1 (splitDock guarantees len(ctrl) < totalH)
	bodyH = region
	if region >= 2 {
		bodyH = region - 1 // reserve a row for the scroll hint
	}
	return body, ctrl, bodyH, true
}

// dockScrollBody renders the focused dock within height rows: the control block
// (options / reply field) pins to the bottom while the body above scrolls by
// d.scroll, with a ▲/▼ overflow hint. When the body fits it's returned
// whole; when the controls themselves overflow it falls back to anchor windowing.
func (d dockComp) dockScrollBody(lines []string, height, anchor, ctrlStart, width int) string {
	body, ctrl, bodyH, ok := dockGeom(lines, height, ctrlStart)
	if !ok {
		if len(lines) <= height {
			return strings.Join(lines, "\n")
		}
		return windowLines(strings.Join(lines, "\n"), height, anchor)
	}
	scroll := max(0, min(d.scroll, len(body)-bodyH))
	end := scroll + bodyH
	out := strings.Join(body[scroll:end], "\n")
	if bodyH < height-len(ctrl) { // a hint row was reserved
		out += "\n" + scrollHint(scroll, len(body)-end, width)
	}
	return out + "\n" + strings.Join(ctrl, "\n")
}

// dockScrollGeom returns the max scroll offset and the half-page step for the
// focused dock body at the given total height (0 / 1 when the body doesn't scroll).
func (d dockComp) dockScrollGeom(c *ctx, height int) (maxScroll, page int) {
	leftW, _, _ := d.dockWidths(c)
	lines, _, ctrlStart := d.promptLinesWidth(c, leftW)
	body, _, bodyH, ok := dockGeom(lines, height, ctrlStart)
	if !ok {
		return 0, 1
	}
	return max(0, len(body)-bodyH), max(1, bodyH/2)
}

// dockScrolls reports whether the focused dock body currently overflows (so the
// footer should advertise the scroll keys).
func (d dockComp) dockScrolls(c *ctx) bool {
	if c.m.focused != sessionDock || c.m.composing() {
		return false
	}
	maxScroll, _ := d.dockScrollGeom(c, d.dockBodyHeight(c))
	return maxScroll > 0
}

// scrollDock moves the dock body scroll offset by dir half-pages, clamped.
func (d dockComp) scrollDock(c *ctx, dir int) dockComp {
	maxScroll, page := d.dockScrollGeom(c, d.dockBodyHeight(c))
	cur := min(d.scroll, maxScroll) // re-clamp first: a resize may have shrunk the body
	d.scroll = max(0, min(cur+dir*page, maxScroll))
	return d
}

// windowLines returns at most height lines from s, scrolled so the anchor stays
// visible: keeps the top (and heading) while the anchor fits, else slides down to
// make the anchor the last visible line. Keeps controls on screen when context is tall.
func windowLines(s string, height, anchor int) string {
	if height <= 0 {
		return ""
	}
	lines := strings.Split(s, "\n")
	if len(lines) <= height {
		return s
	}
	offset := 0
	if anchor >= height {
		offset = anchor - height + 1
	}
	if maxOffset := len(lines) - height; offset > maxOffset {
		offset = maxOffset
	}
	if offset < 0 {
		offset = 0
	}
	return strings.Join(lines[offset:offset+height], "\n")
}

// liveScreenKey is the key that opens the live screen from the focused part of
// the session, the transcript or the dock.
func (m model) liveScreenKey() string {
	if screenHas(m.screen(), sessionKeys.Raw.name) {
		return m.keyText(sessionKeys.Raw)
	}
	return m.keyTextOn("transcript", sessionKeys.Raw)
}

// startingNotice renders the startup-gate message centered in place of the
// absent transcript.
func startingNotice(m model) string {
	lines := []string{
		"Session is starting or waiting at a startup prompt.",
		"Press " + m.liveScreenKey() + " to open the live screen and continue.",
	}
	return m.transcriptText(dimStyle.Render(strings.Join(lines, "\n")))
}
