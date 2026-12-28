package tui

import (
	"cmp"
	"encoding/json"
	"fmt"
	"image/color"
	"strconv"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/glamour/v2"
	lipgloss "charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
	xansi "github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/config"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/transcript"
)

// Transcript viewer: a flat stream of display rows (entries, with groups
// of thinking/tool calls folded; see buildRows) and a row-level cursor.
// Expansion is keyed by stable entry id or group key so it survives the 1s
// refresh. Full per-entry bodies live in the detail drill-down (detail.go).

const (
	maxContentWidth   = 160 // cap the file view's width on very wide terminals
	maxCollapsedLines = 12  // lines shown for a collapsed text preview
	maxUserLines      = 10  // wrapped lines a prompt shows before it folds
)

// containerWidth is the content column's width: the whole body.
func (m *model) containerWidth() int { return containerWidthOf(m.bodyWidth()) }

func containerWidthOf(w int) int {
	if w < 24 {
		w = 24
	}
	return w
}

// transcriptWidth is the content column width, gutter included: the
// container, less the one blank cell a bare frame keeps off the terminal's
// edge. In a frame, the right divider's blank cell keeps the text off the bar.
func (m *model) transcriptWidth() int {
	w := m.containerWidth()
	if m.layout().bare {
		w--
	}
	return max(20, w)
}

// selectedFill is the cells a selected block of a width-wide entry fills: the
// raised fill also takes the blank cell past the column, as the cursor bar
// takes the gutter at the left.
func selectedFill(width int) int { return width + 1 }

// renderMD renders markdown at a wrap width. Caches both the per-width renderer
// and the output (keyed by width+content) so the refresh re-renders only changes.
func (m model) renderMD(text string, width int) string {
	if width < 10 {
		width = 10
	}
	key := strconv.Itoa(width) + "\x00" + text
	if v, ok := m.render.mdCache[key]; ok {
		return v
	}
	r := m.render.mdRenderers[width]
	if r == nil {
		registerCodeStyle()
		nr, err := glamour.NewTermRenderer(
			glamour.WithStyles(glamourStyleConfig(currentTokens)),
			glamour.WithChromaFormatter(highlightFormatter()),
			glamour.WithWordWrap(width),
		)
		if err != nil {
			return strings.TrimRight(text, "\n")
		}
		m.render.mdRenderers[width] = nr
		r = nr
	}
	out, err := r.Render(prepareTables(text, width))
	if err != nil {
		out = text
	}
	out = drawTableRules(strings.Trim(out, "\n"), width)
	m.render.mdCache[key] = out
	return out
}

// rowHasMarker reports whether row r of es ends its head line in a › or ⌄
// (⌃ on a group's foot): every control row, and the entries entryHasMarker
// names. The renderers, the fold hit zones and the copy all ask this.
func (m tview) rowHasMarker(es []transcript.Entry, r displayRow) bool {
	return r.isControl() || m.entryHasMarker(es[r.entry])
}

// entryHasMarker reports whether e's row takes a marker: a row that expands or
// drills. A workflow agent only drills. An argus band draws its marker inside
// its first frame (see argusMarkerCell), so its head line takes none.
func (m tview) entryHasMarker(e transcript.Entry) bool {
	switch e.Kind {
	case transcript.EntryUser, transcript.EntryText, transcript.EntryTurnEnd, transcript.EntryCompact:
		return false
	case transcript.EntryThinking, transcript.EntrySystem, transcript.EntryShell:
		return m.entryExpandable(e)
	}
	if isTeammate(e) {
		return m.entryExpandable(e)
	}
	return drillable(e) || m.entryExpandable(e)
}

func (m tview) entryExpandable(e transcript.Entry) bool {
	switch e.Kind {
	case transcript.EntryThinking:
		return strings.TrimSpace(e.Text) != ""
	case transcript.EntryTool, transcript.EntrySkill:
		return true
	case transcript.EntrySubagent:
		if s, ok := soleSubagent(e); ok && s.IsTeammate {
			// An agent message (a teammate's, or a subagent's report) folds to
			// a one-line preview.
			return !s.Idle && strings.TrimSpace(e.Text) != ""
		}
		return !isWorkflowAgent(e) // a workflow agent only drills
	case transcript.EntryUser:
		if len(e.ArgusMessages) > 0 {
			return true // folds to a one-line preview per message
		}
		return userLineCount(e.Text, m.c.m.transcriptWidth()) > maxUserLines
	case transcript.EntrySystem:
		return e.Detail != ""
	case transcript.EntryShell:
		return e.Detail != "" || strings.Count(e.Text, "\n") >= maxCollapsedLines
	default:
		return false
	}
}

func (m tview) entryExpanded(e transcript.Entry) bool {
	return m.transcript.expanded[e.ID]
}

func (m tview) setExpanded(i int, on bool) {
	if i < 0 || i >= len(m.transcript.entries) {
		return
	}
	e := m.transcript.entries[i]
	if !m.entryExpandable(e) {
		return
	}
	m.transcript.expanded[e.ID] = on
}

func (m tview) displayRows() []displayRow {
	working := m.live && m.c.m.sessions[m.sessionID].Status == session.StatusWorking
	return buildRows(m.transcript.entries, m.c.m.verboseTranscript, m.transcript.groups, working)
}

func (m tview) cursorRow() (displayRow, bool) {
	rows := m.displayRows()
	if m.transcript.cursor < 0 || m.transcript.cursor >= len(rows) {
		return displayRow{}, false
	}
	return rows[m.transcript.cursor], true
}

// currentRowID returns the cursor row's identity and whether it is the last row.
func (m tview) currentRowID() (ref rowRef, last bool) {
	rows, c := m.displayRows(), m.transcript.cursor
	if c < 0 || c >= len(rows) {
		return rowRef{}, false
	}
	return rowID(m.transcript.entries, rows[c]), c == len(rows)-1
}

// setGroup expands or collapses group key, keeping the cursor on the group's summary
// or head row, and fetches the bodies of expanded tools it reveals.
func (m tview) setGroup(key string, on bool) tea.Cmd {
	m.transcript.groups[key] = on
	rows := m.displayRows()
	if i := groupRowIndex(rows, key); i >= 0 {
		m.transcript.cursor = i
	}
	m.ensureEntryVisible()
	if !on {
		return nil
	}
	m.revealGroup(key)
	var cmds []tea.Cmd
	for _, r := range rows {
		if r.kind == entryRow && r.group.key == key {
			cmds = append(cmds, m.fetchIfExpandedTool(r.entry))
		}
	}
	return tea.Batch(cmds...)
}

func groupEdges(rows []displayRow, key string) (head, foot int, ok bool) {
	head, foot = -1, -1
	for i, r := range rows {
		if r.group.key != key {
			continue
		}
		switch r.kind {
		case groupHead:
			head = i
		case groupFoot:
			foot = i
		}
	}
	return head, foot, head >= 0 && foot >= 0
}

// revealGroup scrolls a just-expanded group into view: as much of it as fits, from
// its head down.
func (m tview) revealGroup(key string) {
	head, foot, ok := groupEdges(m.displayRows(), key)
	if !ok {
		return
	}
	lines, first, ends := m.layoutEntries()
	start, _ := itemSpan(head, first, ends)
	_, end := itemSpan(foot, first, ends)
	m.transcript.scroll = windowScroll(len(lines), start, end, m.viewportHeight(), m.transcript.scroll)
}

func (m tview) toggleGroupRow(r displayRow) tea.Cmd {
	return m.setGroup(r.group.key, r.kind == groupSummary)
}

// -- Rendering helpers --------------------------------------------------------

// spaceBetween lays out left and right with gap-fill spacing to span width.
func spaceBetween(left, right string, width int) string {
	gap := width - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 1 {
		gap = 1
	}
	return left + strings.Repeat(" ", gap) + right
}

// indentBlock prefixes every line of a block with indent.
func indentBlock(text, indent string) string {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		lines[i] = indent + l
	}
	return strings.Join(lines, "\n")
}

// center places a view's content column in the middle of the view's width (the
// pane when framed).
func (m model) center(content string, contentWidth int) string {
	return centerBlock(content, contentWidth, m.bodyWidth())
}

// transcriptText places s where the transcript's text goes.
func (m model) transcriptText(s string) string {
	return m.center(indentBlock(s, strings.Repeat(" ", detailGutter)), m.containerWidth())
}

func centerGutter(contentWidth, termWidth int) int { return max(0, (termWidth-contentWidth)/2) }

// transcriptTextX is the screen column where the transcript's content starts,
// past the centering margin and the accent gutter.
func (m model) transcriptTextX() int {
	return centerGutter(m.containerWidth(), m.bodyWidth()) + detailGutter
}

// centerBlock left-pads each line so a contentWidth-wide block sits centered in
// termWidth. No-op when content already fills the terminal.
func centerBlock(content string, contentWidth, termWidth int) string {
	gutter := centerGutter(contentWidth, termWidth)
	if gutter == 0 {
		return content
	}
	pad := strings.Repeat(" ", gutter)
	lines := strings.Split(content, "\n")
	for i, l := range lines {
		lines[i] = pad + l
	}
	return strings.Join(lines, "\n")
}

// centerLine left-pads a single line so it sits centered in width. No-op when the
// line already fills width.
func centerLine(line string, width int) string {
	pad := (width - lipgloss.Width(line)) / 2
	if pad <= 0 {
		return line
	}
	return strings.Repeat(" ", pad) + line
}

// pinFooter stacks body and a width-centered footer on the last rows of a
// height-tall viewport. A footer wider than the terminal wraps onto multiple lines
// (rather than clipping) and the gap shrinks to keep them all on-screen.
func pinFooter(body, footer string, width, height int) string {
	return pinFooterUnder(body, footer, "", width, height)
}

// pinFooterUnder is pinFooter with row in the last row of the gap over the
// footer. If a wrapped footer leaves no row to spare, row covers the body's
// last rows.
func pinFooterUnder(body, footer, row string, width, height int) string {
	footer = xansi.Wrap(footer, max(1, width), "")
	fLines := strings.Split(footer, "\n")
	for i, l := range fLines {
		fLines[i] = centerLine(l, width)
	}
	if row != "" {
		if keep := height - 1 - len(fLines); keep > 0 {
			if lines := strings.Split(body, "\n"); len(lines) > keep {
				body = strings.Join(lines[:keep], "\n")
			}
		}
	}
	// Reserve fH rows for the footer: total = bodyH + gap + (fH-1) == height.
	gap := max(1, height-lipgloss.Height(body)-(len(fLines)-1))
	if row != "" && gap > 1 {
		return body + strings.Repeat("\n", gap-1) + row + "\n" + strings.Join(fLines, "\n")
	}
	return body + strings.Repeat("\n", gap) + strings.Join(fLines, "\n")
}

// truncateLines caps content to maxLines, returning the text and hidden count.
func truncateLines(content string, maxLines int) (string, int) {
	lines := strings.Split(content, "\n")
	if len(lines) <= maxLines {
		return content, 0
	}
	return strings.Join(lines[:maxLines], "\n"), len(lines) - maxLines
}

func hiddenText(n int) string { return fmt.Sprintf("%s (%d lines hidden)", Icon.Ellipsis.Glyph, n) }

func hiddenHint(n int) string { return StyleDim.Render(hiddenText(n)) }

// -- Entry rendering ----------------------------------------------------------

// gutterBlock draws an entry block's cursor column. An unselected block gets
// detailGutter blank cells; a selected one is raised (see selectedBlock).
func gutterBlock(block string, selected, focused bool, w int) string {
	if !selected {
		return indentBlock(block, strings.Repeat(" ", detailGutter))
	}
	return selectedBlock(block, focused, w)
}

// cursorGutter draws a transcript row's cursor column. An unselected block
// gets detailGutter blank cells. A selected block takes the bar and
// ColorTranscriptCursor, or only the bar, on its own background, when
// transcript.cursor_background is none (see transcriptCursorFill).
func cursorGutter(block string, selected, focused bool, w int) string {
	switch {
	case !selected:
		return gutterBlock(block, false, focused, w)
	case !transcriptCursorFill():
		return indentBlock(block, sideMarker(true, focused))
	}
	return selectedBlockOn(block, focused, w, ColorTranscriptCursor, transcriptCursorBg)
}

// selectedBlock draws every line of block as the sidebar's selected row: the
// bar in the gutter, then the line on the raised fill out to w cells.
func selectedBlock(block string, focused bool, w int) string {
	return selectedBlockOn(block, focused, w, ColorSurfaceRaised, raisedBg)
}

// selectedBlockOn is selectedBlock on the fill c, whose bgPrefix is bg.
func selectedBlockOn(block string, focused bool, w int, c color.Color, bg string) string {
	lines := strings.Split(block, "\n")
	for i, l := range lines {
		lines[i] = selectedRowOn(l, focused, w, c, bg)
	}
	return strings.Join(lines, "\n")
}

// renderRow renders a display row of the main stream (no centering).
func (m tview) renderRow(r displayRow, selected bool) string {
	if r.isControl() {
		w := m.c.m.transcriptWidth()
		return controlBlock(r, m.c.m.groupSummary, selected, m.c.m.mainFocused(), w, selectedFill(w))
	}
	return m.renderEntryRow(r, selected)
}

// renderEntryRow renders entry row r of the main stream (no centering).
func (m tview) renderEntryRow(r displayRow, selected bool) string {
	return m.entryBlockIn(m.transcript.entries, r, m.entryExpanded(m.transcript.entries[r.entry]), selected, m.c.m.mainFocused(), false, m.c.m.transcriptWidth())
}

// entryBlockIn renders entry row r of es, the list being drawn (the main
// stream or a trace frame's items), gutter included, at width. full shows a
// tool's whole body (the focused detail frame) instead of the first lines. A
// group member draws as a timeline row (see rowSlot).
func (m tview) entryBlockIn(es []transcript.Entry, r displayRow, expanded, selected, focused, full bool, width int) string {
	block, _ := m.entryLayoutIn(es, r, expanded, selected, focused, full, width)
	return block
}

// entryLayoutIn is entryBlockIn plus what each run of its lines copies in a
// line selection (see cardSpan).
func (m tview) entryLayoutIn(es []transcript.Entry, r displayRow, expanded, selected, focused, full bool, width int) (string, []cardSpan) {
	e := es[r.entry]
	fill := transcriptCursorFill()
	iw := max(width-detailGutter, 10)
	var body string
	var spans []cardSpan
	if e.Kind == transcript.EntryUser && len(e.ArgusMessages) > 0 {
		body, spans = m.argusBand(e, expanded, iw)
	} else if e.Kind == transcript.EntryUser {
		bg := ColorUserBg
		if selected && fill {
			bg = ColorTranscriptCursor // the cursor fill replaces the band's surface
		}
		body, spans = userBandOn(e, expanded, iw, bg)
		if !selected {
			// Unselected, the band starts at the text column: the gutter
			// cell stays blank, as the cell past its right end does.
			return indentBlock(body, strings.Repeat(" ", detailGutter)), spans
		}
	} else if groupIndented(r) {
		body, spans = m.entryContent(es, r, expanded, full, iw-groupIndent)
		body = indentBlock(body, groupGuide())
	} else {
		body, spans = m.entryContent(es, r, expanded, full, iw)
	}
	return cursorGutter(body, selected, focused, selectedFill(width)), spans
}

func (m tview) entryContent(es []transcript.Entry, r displayRow, expanded, full bool, iw int) (string, []cardSpan) {
	i := r.entry
	e := es[i]
	slot, onTimeline := rowSlot(r)
	switch e.Kind {
	case transcript.EntryText:
		block := m.c.m.renderMD(e.Text, max(iw, 10))
		return block, []cardSpan{textSpan(block, e.Text)}
	case transcript.EntryThinking:
		head := Icon.Thinking.Render() + " " + StyleDim.Render("Thinking")
		if strings.TrimSpace(e.Text) == "" {
			if onTimeline {
				return timelineTile(head, "", "", slot, iw), chromeSpans(2)
			}
			return head, chromeSpans(1)
		}
		if m.entryHasMarker(e) {
			head = withMarker(head, rowMarker(expanded), iw)
		}
		// Claude ends each thinking block with a blank line. Only blank lines
		// go: the first line keeps its indent.
		text := strings.TrimRight(strings.TrimLeft(e.Text, "\n"), " \t\n")
		var body string
		if expanded {
			body = wrapDim(text, iw-2)
		}
		if onTimeline && body != "" {
			// The body's first line takes line 2, so it does not repeat.
			return timelineBody(head, body, slot), append(chromeSpans(1), textSpan(body, text))
		}
		if onTimeline {
			return timelineTile(head, firstTextLine(text), "", slot, iw), chromeSpans(2)
		}
		if !expanded {
			return head, chromeSpans(1)
		}
		body = indentBlock(body, "  ")
		return head + "\n" + body, append(chromeSpans(1), textSpan(body, text))
	case transcript.EntryTurnEnd:
		return turnEndLine(e, turnEndShowsModel(es, i), iw), nil
	case transcript.EntrySystem:
		return systemRow(e, expanded, m.entryHasMarker(e), iw)
	case transcript.EntryShell:
		return m.shellRow(e, expanded, iw)
	case transcript.EntryCompact:
		return renderCompact(e, iw), nil
	case transcript.EntrySubagent:
		if s, ok := soleSubagent(e); ok && s.IsTeammate {
			return m.teammateRow(e, s, expanded || full, iw)
		}
	}
	if onTimeline {
		return m.callRow(e, &slot, expanded, full, iw)
	}
	return m.callRow(e, nil, expanded, full, iw)
}

// callRow renders a tool, skill, or subagent op; a timeline row when slot is
// not nil.
func (m tview) callRow(e transcript.Entry, slot *timelineSlot, expanded, full bool, iw int) (string, []cardSpan) {
	row, subtitle := itemRow(m.agent(), e), ""
	if slot != nil {
		row, subtitle = itemParts(m.agent(), e)
	}
	// A workflow agent never expands in place; it only drills.
	expands := !isWorkflowAgent(e)
	if m.entryHasMarker(e) {
		row = withMarker(row, rowMarker(expanded && expands), iw)
	} else {
		row = truncateLine(row, iw)
	}
	if !expanded || !expands {
		if slot != nil {
			return timelineTile(row, subtitle, "", *slot, iw), chromeSpans(2)
		}
		return row, chromeSpans(1)
	}
	var body string
	var spans []cardSpan
	if s, ok := soleSubagent(e); ok && e.Kind == transcript.EntrySubagent && !transcript.IsAgentRefTool(e.ToolName) {
		// The row above already names the agent; under it go only the status
		// and the Input section from the spawn's header block.
		parts := subagentHeaderLines(s.Type, s.Name, "", s.Desc, iw-2)[1:]
		if len(parts) > 0 { // the Input label, then the input
			full, _ := m.filledTool(e)
			spans = append(chromeSpans(1), wholeSpan(linesIn(parts[0])-1, full.ToolInput))
		}
		if s.Status != "" {
			parts = append([]string{StyleSecondary.Render("[" + s.Status + "]")}, parts...)
			spans = append(chromeSpans(1), spans...)
		}
		if !s.HasTrace {
			if b := m.toolBody(e, iw-2); b != "" {
				parts = append(parts, b)
				spans = append(spans, m.toolSpan(e, b, iw-2, false))
			}
		}
		body = strings.Join(parts, "\n")
	} else {
		body = hardWrap(m.toolBody(e, iw-2), iw-2)
		spans = []cardSpan{m.toolSpan(e, body, iw-2, true)}
	}
	if !full {
		if t, hidden := truncateLines(body, maxCollapsedLines); hidden > 0 {
			body = t + "\n" + hiddenHint(hidden)
			spans = append(clipSpans(spans, maxCollapsedLines), chromeSpans(1)...)
		}
	}
	if slot != nil {
		if body == "" {
			return timelineTile(row, subtitle, "", *slot, iw), chromeSpans(2)
		}
		return timelineTile(row, subtitle, body, *slot, iw), append(chromeSpans(2), spans...)
	}
	if body == "" {
		return row, chromeSpans(1)
	}
	return row + "\n" + indentBlock(body, "  "), append(chromeSpans(1), spans...)
}

// rowMarker is the dim marker at the right end of a row that expands or
// drills: › folded, ⌄ expanded.
func rowMarker(expanded bool) string {
	if expanded {
		return StyleDim.Render("⌄")
	}
	return StyleDim.Render("›")
}

// withMarker puts marker in the last of w cells after head. head is cut first
// so the marker always shows.
func withMarker(head, marker string, w int) string {
	mw := lipgloss.Width(marker)
	room := max(w-mw-1, 0) // one space before the marker
	if lipgloss.Width(head) > room {
		head = xansi.Truncate(head, room, Icon.Ellipsis.Glyph)
	}
	return head + strings.Repeat(" ", max(w-mw-lipgloss.Width(head), 0)) + marker
}

// userBandPadX is the cells between the text column and a prompt's text: the
// band pads its content as the app's user message does.
const userBandPadX = 1

// userTextWidth is the wrap width of a user prompt inside its band: the
// gutter and the band's pad cell on each side come off.
func userTextWidth(width int) int { return max(width-detailGutter-2*userBandPadX, 10) }

func userLineCount(text string, width int) int {
	return strings.Count(xansi.Wrap(strings.TrimRight(strings.ReplaceAll(text, "\r", ""), "\n"), userTextWidth(width), ""), "\n") + 1
}

// userBandOn renders a prompt as a full-width band on the surface c (see
// youBand), with the clock at the right of its head.
func userBandOn(e transcript.Entry, expanded bool, iw int, c color.Color) (string, []cardSpan) {
	return youBand(bandLook{
		bg:        lipgloss.NewStyle().Background(c),
		icon:      Icon.User.Glyph,
		iconColor: ColorAccent,
		textColor: ColorTextPrimary,
		trailing:  clockTime(e.Timestamp),
	}, e.Text, expanded, iw)
}

// queuedBand renders a prompt that waits for the session's turn to end: laid
// out as a user band, but unfilled, dim, and without the pad rows, which are
// blank with no fill.
func queuedBand(p transcript.QueuedPrompt, iw int) string {
	band, _ := youBand(bandLook{
		bg:        lipgloss.NewStyle(),
		icon:      Icon.Queued.Glyph,
		iconColor: Icon.Queued.Color,
		textColor: ColorTextSecondary,
		trailing:  "Queued",
	}, p.Text, false, iw)
	lines := strings.Split(band, "\n")
	return strings.Join(lines[1:len(lines)-1], "\n")
}

// bandLook is what tells a user band from a queued one.
type bandLook struct {
	bg                   lipgloss.Style // the fill, on every piece of the band
	icon                 string
	iconColor, textColor color.Color
	trailing             string // at the right of the head
}

// youBand renders a prompt as a full-width band, without its leading pad cell
// (the entry's gutter cell): the head (icon, You, the trailing text at the
// right), then the body, both from the text column; one pad cell ends each
// line. Every piece carries the background so inner style resets don't punch
// holes in the band.
func youBand(look bandLook, text string, expanded bool, iw int) (string, []cardSpan) {
	bg := look.bg
	dim := StyleDim.Inherit(bg)
	lead := bg.Render(strings.Repeat(" ", userBandPadX))
	right := userBandPadX
	textW := max(iw-right-userBandPadX, 10)
	blank := bg.Render(strings.Repeat(" ", textW+right+userBandPadX))
	head := bg.Foreground(look.iconColor).Render(look.icon) +
		bg.Bold(true).Foreground(look.textColor).Render(" You")
	trailing := dim.Render(look.trailing)
	gap := max(1, textW-lipgloss.Width(head)-lipgloss.Width(trailing))
	headLine := lead + head + bg.Render(strings.Repeat(" ", gap)) + trailing + bg.Render(strings.Repeat(" ", right))

	body := xansi.Wrap(strings.TrimRight(strings.ReplaceAll(text, "\r", ""), "\n"), textW, "")
	spans := append(chromeSpans(2), textSpan(body, text)) // the top pad row and the head
	if !expanded {
		if t, hidden := truncateLines(body, maxUserLines); hidden > 0 {
			body = t + "\n" + dim.Render(hiddenText(hidden))
			spans = append(clipSpans(spans, 2+maxUserLines), chromeSpans(1)...)
		}
	}
	spans = append(spans, chromeSpans(1)...) // the bottom pad row
	fg := bg.Foreground(look.textColor)
	lines := []string{blank, headLine}
	for _, l := range strings.Split(body, "\n") {
		if !strings.Contains(l, "\x1b[") {
			l = fg.Render(l)
		}
		pad := max(0, textW-lipgloss.Width(l))
		lines = append(lines, lead+l+bg.Render(strings.Repeat(" ", pad+right)))
	}
	lines = append(lines, blank)
	return strings.Join(lines, "\n"), spans
}

// turnEndShowsModel reports whether turn end i of es names its model: when
// the model differs from the last model an earlier turn end of es named.
func turnEndShowsModel(es []transcript.Entry, i int) bool {
	for j := i - 1; j >= 0; j-- {
		if es[j].Kind == transcript.EntryTurnEnd && es[j].ModelName != "" {
			return es[j].ModelName != es[i].ModelName
		}
	}
	return true
}

// turnEndLine renders a finished turn's footer, all dim: a short rule, how the
// turn went, a rule that fills, the clock, a short rule.
func turnEndLine(e transcript.Entry, showModel bool, width int) string {
	var parts []string
	if e.Interrupted {
		parts = append(parts, "interrupted")
	}
	if showModel && e.ModelName != "" {
		parts = append(parts, e.ModelName)
	}
	if e.DurationMs > 0 {
		parts = append(parts, formatDuration(e.DurationMs))
	}
	if e.HasContext {
		parts = append(parts, contextLabel(e.ContextPct))
	}
	rule := func(n int) string { return strings.Repeat(GlyphHRule, max(0, n)) }
	left := rule(2)
	if len(parts) > 0 {
		left += " " + strings.Join(parts, " · ") + " "
	}
	right := ""
	if ts := clockTime(e.Timestamp); ts != "" {
		right = " " + ts + " " + rule(2)
	}
	fill := width - lipgloss.Width(left) - lipgloss.Width(right)
	if fill < 2 && right != "" {
		right, fill = "", width-lipgloss.Width(left) // too narrow: the clock goes first
	}
	return StyleDim.Render(truncateLine(left+rule(fill)+right, width))
}

func systemRow(e transcript.Entry, expanded, marked bool, iw int) (string, []cardSpan) {
	icon, label := Icon.System, StyleSecondary.Render("System")
	if e.IsError {
		icon, label = Icon.SystemErr, lipgloss.NewStyle().Foreground(ColorError).Render("System")
	}
	head := icon.Render() + " " + label + "  " + StyleDim.Render(clockTime(e.Timestamp))
	if e.Label != "" { // preview after the timestamp (e.g. "Recap")
		head += "  " + StyleDim.Render(e.Label)
	}
	if marked {
		head = withMarker(head, rowMarker(expanded), iw)
	}
	spans := chromeSpans(1)
	if expanded && e.Detail != "" {
		body := indentBlock(wrapDim(strings.TrimRight(e.Detail, "\n"), iw-2), "  ")
		head += "\n" + body
		spans = append(spans, textSpan(body, e.Detail))
	}
	return head, spans
}

func (m tview) shellRow(e transcript.Entry, expanded bool, iw int) (string, []cardSpan) {
	label := StylePrimaryBold.Render("Shell")
	if e.IsError {
		label = lipgloss.NewStyle().Bold(true).Foreground(ColorError).Render("Shell")
	}
	out := Icon.Shell.Render() + " " + label + "  " + StyleDim.Render(clockTime(e.Timestamp))
	if m.entryHasMarker(e) {
		out = withMarker(out, rowMarker(expanded), iw)
	}
	cmd, hidden := e.Text, 0
	if !expanded {
		cmd, hidden = truncateLines(cmd, maxCollapsedLines)
	}
	out += "\n" + indentBlock(StyleSecondaryBold.Render("$")+" "+cmd, "  ")
	spans := append(chromeSpans(1), wholeSpan(linesIn(cmd), e.Text))
	if hidden > 0 {
		out += "\n" + indentBlock(hiddenHint(hidden), "  ")
		spans = append(spans, chromeSpans(1)...)
	}
	if expanded && e.Detail != "" {
		res := "Result"
		if e.IsError {
			res = "Error"
		}
		result := m.c.m.execCommandResultBody(e.Detail, iw-2)
		out += "\n\n" + indentBlock(sectionLabel(res, e.IsError)+"\n"+result, "  ")
		spans = append(spans, chromeSpans(2)...) // the blank line and the label
		spans = append(spans, textSpan(result, e.Detail))
	}
	return out, spans
}

// teammateRow renders an agent message: a teammate's, or a subagent's report.
// The icon and the name take the team color. The head names what happened:
// the sender's own summary when it wrote one, else "sent a message". Folded,
// a message without a summary adds a dim preview of its first line.
func (m tview) teammateRow(e transcript.Entry, s transcript.Subagent, expanded bool, iw int) (string, []cardSpan) {
	tc := teamColor(s.Color)
	head := Icon.Teammate.WithColor(tc) + " " + lipgloss.NewStyle().Bold(true).Foreground(tc).Render(s.Name)
	if s.Idle {
		return head + " " + StyleSecondary.Render("is done"), chromeSpans(1)
	}
	if strings.TrimSpace(e.Text) == "" {
		return head, chromeSpans(1)
	}
	if sum := firstTextLine(s.Summary); sum != "" {
		head += "  " + StyleSecondary.Render(sum)
	} else {
		head += " " + StyleSecondary.Render("sent a message")
		if !expanded {
			head += StyleDim.Render("  ·  " + m.mdPreview(e.Text, max(iw-2, 10)))
		}
	}
	head = withMarker(head, rowMarker(expanded), iw)
	if !expanded {
		return head, chromeSpans(1)
	}
	body := m.c.m.renderMD(e.Text, max(iw-2, 10))
	spans := append(chromeSpans(1), textSpan(body, e.Text))
	return head + "\n" + indentBlock(body, "  "), spans
}

// mdPreview is the first non-blank line of markdown text drawn at width w,
// without styles or a heading's # marks: a folded message's preview.
func (m tview) mdPreview(text string, w int) string {
	var l string
	// A rule or a table border has no words: the preview is the first line
	// that has a letter or a digit.
	for line := range strings.Lines(xansi.Strip(m.c.m.renderMD(text, max(w, 10)))) {
		if strings.IndexFunc(line, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) >= 0 {
			l = strings.TrimSpace(line)
			break
		}
	}
	if t := strings.TrimLeft(l, "#"); t != l && strings.HasPrefix(t, " ") {
		l = strings.TrimSpace(t)
	}
	return l
}

func renderCompact(e transcript.Entry, width int) string {
	text := e.Summary
	if text == "" {
		text = "Context compressed"
	}
	tw := lipgloss.Width(text) + 2
	leftPad := max(0, (width-tw)/2)
	rightPad := max(0, width-leftPad-tw)
	return StyleMuted.Render(strings.Repeat(GlyphHRule, leftPad) + " " + text + " " + strings.Repeat(GlyphHRule, rightPad))
}

// rowLabel is a tool row's label: bold in the accent color, or the error
// color on a failed call.
func rowLabel(label string, failed bool) string {
	c := ColorAccent
	if failed {
		c = ColorError
	}
	return lipgloss.NewStyle().Bold(true).Foreground(c).Render(label)
}

// callIcon is a tool's category icon, in the error color on a failed call.
func callIcon(agent, tool string, failed bool) string {
	icon := toolIcon(agent, tool)
	if failed {
		return icon.WithColor(ColorError)
	}
	return icon.Render()
}

// itemRow is a tool, skill or subagent row: icon, label, two spaces, a dim
// preview. callRow cuts it to the width.
func itemRow(agent string, it transcript.Entry) string {
	head, subtitle := itemParts(agent, it)
	switch {
	case isWorkflowAgent(it): // the status column, even when empty
	case it.Kind == transcript.EntrySubagent, subtitle == "":
		// A subagent's description shows only on a timeline row.
		return head
	}
	return head + "  " + StyleDim.Render(subtitle)
}

// itemParts is a tool, skill or subagent row in two: the head (icon and
// label) and the subtitle (the input preview's first line, a workflow agent's
// status, a subagent's description), unstyled.
func itemParts(agent string, it transcript.Entry) (head, subtitle string) {
	if it.IsWorkflow() {
		return workflowRow(it.Workflow.Name, it.Workflow.Status), ""
	}
	failed := it.ResultIsError
	if isWorkflowScript(it) {
		return callIcon(agent, it.ToolName, failed) + " " + rowLabel("Script", failed), ""
	}
	if isWorkflowAgent(it) {
		s, _ := soleSubagent(it)
		return Icon.Subagent.Render() + " " + rowLabel(cmp.Or(s.Name, s.ID), false), s.Status
	}
	if it.Kind == transcript.EntrySubagent {
		var name string
		s, _ := soleSubagent(it)
		if transcript.IsAgentRefTool(it.ToolName) {
			name = agentToolLabel(it)
		} else {
			name = spawnAgentLabel(s.Type, s.Name)
		}
		return Icon.Subagent.Render() + " " + rowLabel(name, false), firstTextLine(s.Desc)
	}
	head = callIcon(agent, it.ToolName, failed) + " " + rowLabel(toolDisplayName(agent, it.ToolName), failed)
	subtitle, _, _ = strings.Cut(strings.TrimSpace(it.InputPreview), "\n")
	return head, subtitle
}

// -- Layout, view, scrolling --------------------------------------------------

// rowKey holds the inputs besides the entry itself that a rendered block
// depends on. Entry content changes drop the cached block instead (setEntries,
// applyEntryDelta). A control row's content is its group and summary style.
// theme is the themeGen the block was drawn with.
type rowKey struct {
	width                       int
	theme                       int
	selected, focused, expanded bool
	timeline                    bool         // a group member, drawn as a timeline row
	slot                        timelineSlot // the member's place in its group
	group                       *transcript.Group
	style                       config.GroupSummaryStyle
}

type rowEntry struct {
	key   rowKey
	lines []string
}

// gapBefore reports whether row r of es takes a blank line above it: a user
// band, assistant text, a turn end, and the system, shell, compact, Argus,
// teammate and subagent spawn rows.
func gapBefore(es []transcript.Entry, r displayRow) bool {
	if r.isControl() {
		return false
	}
	switch e := es[r.entry]; e.Kind {
	case transcript.EntryUser, transcript.EntryText, transcript.EntryTurnEnd,
		transcript.EntrySystem, transcript.EntryShell, transcript.EntryCompact:
		return true
	default:
		return standsApart(e)
	}
}

// gapAfter reports whether row r of es, drawn n lines tall, takes a blank
// line below it: a user band, assistant text, the system, shell, compact, Argus,
// teammate and subagent spawn rows, and an expanded tool or thinking body. Collapsed tool,
// thinking and group rows stack. The rows of a group take a member gap
// instead, so the timeline's line runs on (see memberGap).
func gapAfter(es []transcript.Entry, r displayRow, n int) bool {
	if r.isControl() {
		return false
	}
	if _, ok := rowSlot(r); ok {
		return false
	}
	switch e := es[r.entry]; e.Kind {
	case transcript.EntryTurnEnd:
		return false
	case transcript.EntryUser, transcript.EntryText, transcript.EntrySystem, transcript.EntryShell, transcript.EntryCompact:
		return true
	default:
		return standsApart(e) || n > 1
	}
}

// controlGap reports whether rows prev and r of es take a blank line between
// them: the live tail tool (see buildRows) under its group's summary, and a
// control row next to a call that never joins a group (a subagent spawn or a
// workflow), which would read as one more member.
func controlGap(es []transcript.Entry, prev, r displayRow) bool {
	if r.liveTail && prev.kind == groupSummary {
		return true
	}
	ungrouped := func(r displayRow) bool {
		return !r.isControl() && es[r.entry].IsToolCall() && !transcript.InGroup(es[r.entry])
	}
	return prev.isControl() && ungrouped(r) || r.isControl() && ungrouped(prev)
}

// standsApart reports whether e is a teammate or a subagent spawn row, which
// takes a blank line on each side. A workflow agent row and a codex
// wait_agent or close_agent row stack.
func standsApart(e transcript.Entry) bool {
	return e.Kind == transcript.EntrySubagent && !isWorkflowAgent(e) && !transcript.IsAgentRefTool(e.ToolName)
}

func isTeammate(e transcript.Entry) bool {
	s, ok := soleSubagent(e)
	return e.Kind == transcript.EntrySubagent && ok && s.IsTeammate
}

// layoutEntries stacks the rows under the session header (see streamHeader),
// one blank line between those that take one (see gapBefore and gapAfter),
// and a member gap inside an expanded group (see memberGap). Row i takes the
// lines [first[i], ends[i]).
func (m tview) layoutEntries() (lines []string, first, ends []int) {
	lines, first, ends, _ = m.layoutRows()
	return lines, first, ends
}

// layoutRows is layoutEntries, with the display rows it laid out.
func (m tview) layoutRows() (lines []string, first, ends []int, rows []displayRow) {
	bodyW, containerW := m.c.m.bodyWidth(), m.c.m.containerWidth()
	focused := m.c.m.mainFocused()
	rows = m.displayRows()
	first, ends = make([]int, len(rows)), make([]int, len(rows))
	lines, m.transcript.headerText, _ = m.streamHeaderRows() // not cached in rows
	gap := false                                             // the row above takes a blank line below it
	gaps := memberGaps{containerW: containerW, bodyW: bodyW}
	for i, dr := range rows {
		if i > 0 {
			if l, ok := gaps.at(rows[i-1], dr); ok {
				lines = append(lines, l)
			} else if gap || gapBefore(m.transcript.entries, dr) || controlGap(m.transcript.entries, rows[i-1], dr) {
				lines = append(lines, "")
			}
		}
		first[i] = len(lines)
		selected := i == m.transcript.cursor
		key := rowKey{width: bodyW, theme: themeGen, selected: selected, focused: focused && selected}
		if dr.isControl() {
			key.group, key.style = dr.group.group, m.c.m.groupSummary
		} else {
			key.expanded = m.entryExpanded(m.transcript.entries[dr.entry])
			key.slot, key.timeline = rowSlot(dr)
		}
		id := rowID(m.transcript.entries, dr)
		r, ok := m.transcript.rows[id]
		if !ok || r.key != key {
			block := centerBlock(m.renderRow(dr, selected), containerW, bodyW)
			r = rowEntry{key: key, lines: strings.Split(block, "\n")}
			m.transcript.rows[id] = r
		}
		lines = append(lines, r.lines...)
		ends[i] = len(lines)
		gap = gapAfter(m.transcript.entries, dr, len(r.lines))
	}
	return append(lines, m.queuedLines()...), first, ends, rows
}

// queuedLines draws the live session's queued prompts below the last row,
// apart from the rows: the cursor never lands on them. A drilled subagent's
// stream has no queue. The bands are few and short, so they are not cached.
func (m tview) queuedLines() []string {
	if !m.live || m.sessionSub.subID != "" {
		return nil
	}
	var lines []string
	for _, p := range m.c.m.liveQueue() {
		band := m.c.m.transcriptText(queuedBand(p, m.c.m.textColumnWidth()))
		lines = append(lines, "")
		lines = append(lines, strings.Split(band, "\n")...)
	}
	return lines
}

// viewportHeight is the layout's history height for a live transcript, and
// the session rows for a past one (less the offline viewer's title or the
// resume bar), so scroll math matches what the frame draws. NOTE:
// sessionLayout must not call this (recursion).
func (m tview) viewportHeight() int {
	if m.live {
		h, _ := m.c.m.sessionLayout()
		return h
	}
	if m.c.m.viewer {
		return max(1, m.c.m.sessionRows()-viewerTitleRows)
	}
	if m.resumeBarShown() {
		return max(1, m.c.m.sessionRows()-resumeBarRows)
	}
	return m.c.m.sessionRows()
}

func (m tview) ensureEntryVisible() {
	lines, first, ends := m.layoutEntries()
	if m.transcript.cursor < 0 || m.transcript.cursor >= len(first) {
		return
	}
	start, end := spanWithHeader(m.transcript.cursor, first, ends)
	m.transcript.scroll = windowScroll(len(lines), start, end, m.viewportHeight(), m.transcript.scroll)
}

// spanWithHeader is itemSpan, with the first row's span taking the header above
// it so that moving to the first row brings the header back into view.
func spanWithHeader(i int, first, ends []int) (int, int) {
	start, end := itemSpan(i, first, ends)
	if i == 0 {
		start = 0
	}
	return start, end
}

// cursorVisible reports whether the selected entry overlaps the current viewport.
func (m tview) cursorVisible() bool {
	_, first, ends := m.layoutEntries()
	if m.transcript.cursor < 0 || m.transcript.cursor >= len(first) {
		return false
	}
	start, end := spanWithHeader(m.transcript.cursor, first, ends)
	return start < m.transcript.scroll+m.viewportHeight() && end > m.transcript.scroll
}

// keepCursorVisible moves the cursor one entry at a time toward the viewport,
// stopping at the first entry not wholly outside it.
func (m tview) keepCursorVisible() {
	_, first, ends := m.layoutEntries()
	c := &m.transcript.cursor
	if *c < 0 || *c >= len(first) {
		return
	}
	top, bottom := m.transcript.scroll, m.transcript.scroll+m.viewportHeight()
	for *c < len(first)-1 {
		if _, end := itemSpan(*c, first, ends); end > top {
			break
		}
		*c++
	}
	for *c > 0 && first[*c] >= bottom {
		*c--
	}
}

// entryAtLine returns the index of the entry whose span contains the given line
// (the fallback when a single entry is taller than the viewport).
func (m tview) entryAtLine(line int) int {
	_, first, _ := m.layoutEntries()
	return rowAtLine(first, line)
}

// firstVisibleEntry/lastVisibleEntry return the first/last entry starting within
// the viewport, falling back to entryAtLine(scroll) when a tall entry fills it.
func (m tview) firstVisibleEntry() int {
	_, first, _ := m.layoutEntries()
	h := m.viewportHeight()
	for i, s := range first {
		if s >= m.transcript.scroll && s < m.transcript.scroll+h {
			return i
		}
	}
	return m.entryAtLine(m.transcript.scroll)
}

func (m tview) lastVisibleEntry() int {
	_, first, _ := m.layoutEntries()
	h := m.viewportHeight()
	last := -1
	for i, s := range first {
		if s >= m.transcript.scroll && s < m.transcript.scroll+h {
			last = i
		}
	}
	if last < 0 {
		return m.entryAtLine(m.transcript.scroll)
	}
	return last
}

// clampScrollNow clamps the line scroll to the current layout's valid range.
func (m tview) clampScrollNow() {
	m.transcript.scroll = max(0, min(m.transcript.scroll, m.maxScroll()))
}

// maxScroll returns the largest valid top-line offset for the current layout.
func (m tview) maxScroll() int {
	lines, _, _ := m.layoutEntries()
	return max(0, len(lines)-m.viewportHeight())
}

func (m tview) clampCursor() {
	if n := len(m.displayRows()); m.transcript.cursor >= n {
		m.transcript.cursor = max(0, n-1)
	}
	if m.transcript.cursor < 0 {
		m.transcript.cursor = 0
	}
}

// restoreEntryCursor re-resolves the cursor to the same row identity (see
// rowID) after a refresh without moving the viewport. When follow is true the
// view pins to the bottom so a live session keeps tailing, and a cursor that was
// on the last row (wasLast) moves to the new last row.
func (m tview) restoreEntryCursor(ref rowRef, follow, wasLast bool) {
	m.transcript.cursor = restoreRowCursor(m.transcript.entries, m.displayRows(), ref, m.transcript.cursor, follow && wasLast)
	maxScroll := m.maxScroll()
	m.transcript.follow = follow
	if follow {
		m.transcript.scroll = maxScroll
	}
	m.transcript.scroll = max(0, min(m.transcript.scroll, maxScroll))
}

// transcriptBody renders the transcript pane.
func (m tview) transcriptBody() string {
	var b strings.Builder

	if m.transcript.err != nil && len(m.transcript.entries) == 0 {
		b.WriteString(m.headerAbove(m.c.m.transcriptText(dimStyle.Render("transcript unavailable: " + m.transcript.err.Error()))))
		return b.String()
	}
	if len(m.transcript.entries) == 0 {
		empty := "(no transcript yet)"
		if _, ok := m.c.m.syncSince[m.activeSub.subID]; ok {
			empty = "loading transcript…"
		}
		b.WriteString(m.headerAbove(m.c.m.transcriptText(dimStyle.Render(empty))))
		for _, l := range m.queuedLines() {
			b.WriteString("\n" + l)
		}
		return b.String()
	}

	lines, first, ends, rows := m.layoutRows()
	h := m.viewportHeight()
	scroll := m.transcript.scroll
	if maxScroll := max(0, len(lines)-h); scroll > maxScroll {
		scroll = maxScroll
	}
	end := min(len(lines), scroll+h)
	hitStarts(m.c, len(first), func(i int) (int, int) { return itemSpan(i, first, ends) }, scroll, end)
	m.c.hitText(0, 0, scroll, end)
	m.hitFoldMarkers(rows, first, scroll, end)
	m.hitHeader(m.transcript.headerText, scroll, end)
	b.WriteString(strings.Join(m.paintVisual(lines[scroll:end]), "\n"))
	return b.String()
}

// headerAbove puts the session header, when shown, above a notice.
func (m tview) headerAbove(notice string) string {
	var header []string
	text := 0
	if m.headerShown() {
		header, text, _ = m.streamHeaderRows()
	}
	m.hitHeader(text, 0, len(header))
	return strings.Join(append(header, notice), "\n")
}

// hitHeader records the session header's text lines, the first n stream
// lines, among the lines [scroll, end) as a zone that opens the session info,
// or a past session's details.
func (m tview) hitHeader(n, scroll, end int) {
	if !m.c.recording() || !m.headerShown() {
		return
	}
	x0, w := m.c.m.transcriptTextX(), max(m.c.m.transcriptWidth()-detailGutter, 10)
	for y := max(0, scroll); y < min(n, end); y++ {
		m.c.hitZone(uv.Rect(x0, y-scroll, w, 1), hitTarget{kind: hitInfo})
	}
}

// hitFoldMarkers records the stream's fold zones (see hitFoldZones).
func (m tview) hitFoldMarkers(rows []displayRow, first []int, scroll, end int) {
	if !m.c.recording() {
		return
	}
	m.hitFoldZones(m.c, m.transcript.entries, rows, first, scroll, end)
}

// hitFoldZones records the fold zones of es's rows (see hitFolds), the
// "<icon> You" label of a user band, and the marker inside an argus band's
// first frame.
func (m tview) hitFoldZones(c *ctx, es []transcript.Entry, rows []displayRow, first []int, scroll, end int) {
	m.hitFolds(c, es, rows, first, scroll, end)
	x0 := m.c.m.transcriptTextX()
	for i, top := range first {
		if top < scroll || top >= end || m.rowHasMarker(es, rows[i]) {
			continue
		}
		e := es[rows[i].entry]
		if e.Kind != transcript.EntryUser || !m.entryExpandable(e) {
			continue
		}
		// The whole "<icon> You" label, on the line under the band's pad row.
		w, x, y := lipgloss.Width(Icon.User.Glyph)+len(" You"), x0+userBandPadX, top+1
		if len(e.ArgusMessages) > 0 {
			dx, dy := argusMarkerCell(e, m.c.m.textColumnWidth())
			w, x, y = 1, x0+dx, top+dy
		}
		if y >= end {
			continue
		}
		c.hitZone(uv.Rect(x, y-scroll, w, 1), hitTarget{kind: hitFold, index: i})
	}
}

// hitFolds records, on the first line of each visible row of es, what
// toggles it: the whole of a group control row, and the marker cell (the
// text area's last cell) of a row with a marker.
func (m tview) hitFolds(c *ctx, es []transcript.Entry, rows []displayRow, first []int, scroll, end int) {
	x0 := m.c.m.transcriptTextX()
	iw := max(m.c.m.transcriptWidth()-detailGutter, 10)
	for i, top := range first {
		switch {
		case top < scroll || top >= end:
		case rows[i].isControl():
			c.hitZone(uv.Rect(x0, top-scroll, iw, 1), hitTarget{kind: hitFold, index: i})
		case m.rowHasMarker(es, rows[i]):
			c.hitZone(uv.Rect(x0+iw-1, top-scroll, 1, 1), hitTarget{kind: hitFold, index: i})
		}
	}
}

// -- Edit diff rendering (used by the detail drill-down view) ------------------

// editDiff renders the input of an edit-like tool (Edit/MultiEdit/NotebookEdit)
// as a colored diff. Returns ok=false for any other tool. Write is not a diff:
// see writeDetail.
func editDiff(name, input string) (string, bool) {
	switch name {
	case "Edit", "MultiEdit", "NotebookEdit", // claude
		"edit": // opencode
	default:
		return "", false
	}
	if input == "" {
		return "", false
	}
	var in map[string]any
	if err := json.Unmarshal([]byte(input), &in); err != nil {
		return "", false
	}

	var sb strings.Builder
	// OpenCode uses "path"/"filePath"; the field name varies by agent model.
	if path := str(in["file_path"], in["notebook_path"], in["path"], in["filePath"]); path != "" {
		sb.WriteString(dimStyle.Render("● "+path) + "\n")
	}

	switch name {
	case "Edit", "edit":
		oldS, newS := str(in["old_string"], in["oldString"]), str(in["new_string"], in["newString"])
		if oldS == "" && newS == "" {
			return "", false
		}
		if ra, _ := in["replace_all"].(bool); ra {
			sb.WriteString(dimStyle.Render("  (replace all)") + "\n")
		}
		sb.WriteString(strings.Join(lineDiff(oldS, newS), "\n"))
	case "MultiEdit":
		edits, ok := in["edits"].([]any)
		if !ok || len(edits) == 0 {
			return "", false
		}
		for i, e := range edits {
			em, _ := e.(map[string]any)
			if i > 0 {
				sb.WriteString("\n" + dimStyle.Render("  ─── edit "+strconv.Itoa(i+1)+" ───") + "\n")
			}
			sb.WriteString(strings.Join(lineDiff(str(em["old_string"]), str(em["new_string"])), "\n"))
		}
	case "NotebookEdit":
		src := str(in["new_source"])
		if src == "" {
			return "", false
		}
		sb.WriteString(strings.Join(addedLines(src), "\n"))
	}
	return sb.String(), true
}

// lineDiff produces a line-level diff (LCS) between old and new text: context
// lines are plain, removals are red "- ", additions are green "+ ".
func lineDiff(oldS, newS string) []string {
	a, b := splitLines(oldS), splitLines(newS)
	n, mm := len(a), len(b)
	diffDel := lipgloss.NewStyle().Foreground(ColorDiffDel)
	diffAdd := lipgloss.NewStyle().Foreground(ColorDiffAdd)
	if n+mm > 2000 {
		out := make([]string, 0, n+mm)
		for _, l := range a {
			out = append(out, diffDel.Render("- "+l))
		}
		return append(out, addedLines(newS)...)
	}
	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, mm+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := mm - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else {
				dp[i][j] = max(dp[i+1][j], dp[i][j+1])
			}
		}
	}
	var out []string
	i, j := 0, 0
	for i < n && j < mm {
		switch {
		case a[i] == b[j]:
			out = append(out, "  "+a[i])
			i, j = i+1, j+1
		case dp[i+1][j] >= dp[i][j+1]:
			out = append(out, diffDel.Render("- "+a[i]))
			i++
		default:
			out = append(out, diffAdd.Render("+ "+b[j]))
			j++
		}
	}
	for ; i < n; i++ {
		out = append(out, diffDel.Render("- "+a[i]))
	}
	for ; j < mm; j++ {
		out = append(out, diffAdd.Render("+ "+b[j]))
	}
	return out
}

func addedLines(s string) []string {
	diffAdd := lipgloss.NewStyle().Foreground(ColorDiffAdd)
	lines := splitLines(s)
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = diffAdd.Render("+ " + l)
	}
	return out
}

func splitLines(s string) []string {
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

// str returns the first non-empty string among the given values.
func str(vals ...any) string {
	for _, v := range vals {
		if s, ok := v.(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i] + " …"
	}
	return s
}
