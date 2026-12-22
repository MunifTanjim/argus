package tui

import (
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/MunifTanjim/argus/internal/session"
)

// View and the size functions that input handling reads both come from
// layout, so drawing and scroll math agree.
type frameLayout struct {
	full  bool // the top asked for the full screen: no left sidebar, no margin
	bare  bool // the top takes the whole terminal and draws its own title
	left  int  // the left sidebar's width; 0 when it does not show
	right int  // the right sidebar's width; 0 when it does not show
	x     int  // the main pane's screen column
	w, h  int  // the main pane's size, its footer rows included
	// joined: the pane draws against the left divider, or the terminal edge
	// with no left sidebar (see dividerJoiner).
	joined bool
	// dockX and dockW place the dock under the pane on screen.
	dockX, dockW int
	// leftBar and rightBar are the screen columns of the divider bars; 0
	// when the divider does not show.
	leftBar, rightBar int
}

func (m *model) layout() frameLayout {
	full := m.topFull()
	if full == fullTerminal {
		return frameLayout{full: true, bare: true, w: m.width, h: m.height, dockW: m.width}
	}
	l := frameLayout{full: full >= fullWidth, h: m.framedHeight()}
	if m.filesVisible() {
		l.right = m.projectsFilesW()
	}
	switch {
	case l.full && l.right > 0:
		l.w = max(1, m.width-m.rightCols()-screenMargin)
	case l.full:
		l.w = m.width
	case m.sidebarVisible():
		l.left = m.projectsLeftW()
		l.x = l.left + screenMargin + dividerWidth
		l.w = m.bodyWidthFor(l.left)
	default:
		l.x = screenMargin
		l.w = m.bodyWidthFor(-dividerWidth)
	}
	if !l.full && m.joinsDivider() {
		// A joined pane starts in the divider's trailing space, or at the
		// terminal edge.
		l.joined = true
		x := l.x - 1
		if l.left == 0 {
			x = 0
		}
		l.w += l.x - x
		l.x = x
	}
	// In a frame, the dock also takes the cell past the pane, so its rules
	// reach the divider bar or the terminal edge on both sides (see
	// joinRules). A joined pane already reaches them on the left.
	l.dockX, l.dockW = l.x, l.w
	if !l.full {
		l.dockW++
	}
	// Each bar is the second cell of its divider (see composeH).
	if l.left > 0 {
		l.leftBar = l.left + screenMargin + 1
	}
	if l.right > 0 {
		// The right sidebar takes its marker cell, its width and the margin.
		l.rightBar = m.width - screenMargin - l.right - markerCells - 1
	}
	return l
}

// dividerJoiner is a pane that draws its cursor marker against the divider on
// its left, or against the terminal edge with no left sidebar.
type dividerJoiner interface{ joinsDivider() }

func (m *model) joinsDivider() bool {
	_, ok := m.main.top().(dividerJoiner)
	return ok
}

func (m *model) topFull() fullLevel { return m.main.top().fullScreen(&ctx{m: m}) }

func (m *model) framedHeight() int { return max(1, m.height-2) }

// screenMargin is the blank cell at each side of the frame, so content never
// touches the terminal edge and nothing shifts when the sidebar toggles. A
// cursor bar may fill it.
const screenMargin = 1

// markerCells is the blank cell before the text of a row in the right
// sidebar, the divider's trailing space; the cursor bar fills it on the
// selected row.
const markerCells = 1

// frameWidth is the width between the frame's margins.
func (m *model) frameWidth() int { return max(1, m.width-2*screenMargin) }

// footerRows is the height a pinned footer takes: a blank row and the footer.
const footerRows = 2

func (m model) View() tea.View {
	v := tea.NewView(m.frame())
	v.AltScreen = true
	v.ReportFocus = true // gaining focus re-queries the palette
	// The live screen takes the wheel for its program even with the mouse off.
	if _, live := m.liveScreen(); live || m.mouse {
		v.MouseMode = tea.MouseModeCellMotion
	}
	if _, hovers := m.popups.front().(popupHoverer); hovers && m.mouse {
		v.MouseMode = tea.MouseModeAllMotion
	}
	v.Cursor = m.screenCursor()
	return v
}

// screenCursor shows the live screen program's cursor while the screen has the
// keys, and marks the cursor end of a visual selection.
func (m *model) screenCursor() *tea.Cursor {
	if m.focused != mainPane || len(m.popups) > 0 || m.helpShown() {
		return nil
	}
	s, ok := m.liveScreen()
	if !ok {
		return m.visualScreenCursor()
	}
	l := m.layout()
	_, rows := termDimsFor(l.w, l.h-m.dockRows())
	return s.cursor(m.mainRect().Min, rows)
}

func (m model) frame() string {
	m.hits.reset()
	if m.helpShown() {
		return m.helpScreen()
	}
	l := m.layout()
	c := &ctx{m: &m}
	pane := m.mainColumn(c, l)
	footer := m.currentFooter()
	if len(m.popups) > 0 {
		footer = m.popupFooter()
	}
	var out string
	if l.bare {
		out = pinFooter(pane, footer, m.width, m.height)
	} else {
		out = m.pinFramed(m.framedBody(c, l, pane), footer, l.leftBar, l.rightBar)
	}
	return m.drawOverlays(out)
}

// pinFramed puts the top bar over body and pins footer under it, with a
// border row under the top bar and over the footer. The vertical dividers at
// cols meet both rows.
func (m model) pinFramed(body, footer string, cols ...int) string {
	top := m.frameTitle() + "\n" + frameRule(m.width, '┬', cols...) + "\n" + body
	return pinFooterUnder(top, footer, frameRule(m.width, '┴', cols...), m.width, m.height)
}

// withScreenClose adds the live screen's close button to right, the right
// part of the top bar, with the mouse on. The button goes over the pane's
// right edge, before the right divider. If right reaches that column, or
// without the right sidebar, the button goes just before right. x is the
// button's column once right ends the top bar; -1 without the button.
func (m model) withScreenClose(right string) (_ string, x int) {
	if _, live := m.liveScreen(); !live || !m.mouse {
		return right, -1
	}
	button := StyleDim.Render(glyphClose)
	end, rightW := m.width-screenMargin, lipgloss.Width(right)
	if bar := m.layout().rightBar; bar > 0 && bar < end-rightW {
		return spaceBetween(button, right, end-bar+1), bar - 1
	}
	if right = strings.TrimLeft(right, " "); right != "" {
		button += " "
	}
	right = button + right
	return right, end - lipgloss.Width(right)
}

func (m *model) mainRect() uv.Rectangle {
	l := m.layout()
	h := max(1, l.h-footerRows)
	if l.bare {
		return uv.Rect(0, 0, l.w, h)
	}
	// The body starts below the title row and a blank row.
	return uv.Rect(l.x, 2, l.w, h)
}

// A flow opened from the tree or over a row's pane stays in front of the help
// overlay.
func (m *model) helpShown() bool {
	f, ok := m.main.top().(flow)
	return m.showHelp && !(ok && (m.onRowPane() || f.backFocus() == leftSidebar))
}

func (m model) mainColumn(c *ctx, l frameLayout) string {
	dockH := m.dockRows()
	r := m.mainRect()
	area := r
	if _, live := m.liveScreen(); live {
		// The screen draws one column past the pane (see termDimsFor).
		area.Max.X++
	}
	mc := &ctx{m: c.m, area: m.hits.add(regMain, area)}
	pane := m.main.top().view(mc, l.w, l.h-dockH)
	if dockH > 0 {
		// Pad a short pane so the region sits at the bottom.
		if pad := m.sessionRows() - dockH - lipgloss.Height(pane); pad > 0 {
			pane += strings.Repeat("\n", pad)
		}
		paneH := lipgloss.Height(pane)
		if mc.area != nil {
			mc.area.rect.Max.Y = r.Min.Y + paneH
		}
		dc := &ctx{m: c.m, area: m.hits.add(regDock, uv.Rect(l.dockX, r.Min.Y+paneH, l.dockW, dockH))}
		pane += "\n" + indentBlock(m.dock.view(dc, l.dockW, dockH), strings.Repeat(" ", l.dockX-l.x))
	}
	return pane
}

func (m model) mainSize() (w, h int) {
	l := m.layout()
	return l.w, l.h - m.dockRows()
}

func (m model) dockRows() int {
	if !m.dockDrawn() {
		return 0
	}
	_, dockH := m.sessionLayout()
	return dockH
}

func (m *model) dockDrawn() bool {
	return !m.paneCovered() && m.dockShown()
}

func (m model) framedBody(c *ctx, l frameLayout, pane string) string {
	h := max(1, l.h-footerRows)
	var panels []hpanel
	switch {
	case l.full:
		panels = append(panels, flexPanel(pane))
	case l.left == 0:
		panels = append(panels, flexPanel(indentBlock(pane, strings.Repeat(" ", l.x))))
	default:
		tc := &ctx{m: c.m, area: m.hits.add(regTree, uv.Rect(0, 2, l.left+screenMargin, h))}
		main := flexPanel(pane)
		main.joined = l.joined
		divX := l.leftBar - 1
		m.hits.add(regTreeDivider, uv.Rect(divX, 2, l.x-divX, h))
		panels = append(panels, fixedPanel(m.left.view(tc, l.left, h), l.left+screenMargin), main)
	}
	if l.right > 0 {
		w := l.right + markerCells
		x := l.rightBar + 1
		rc := &ctx{m: c.m, area: m.hits.add(regRight, uv.Rect(x, 2, w+screenMargin, h))}
		divX := x - dividerWidth + 1
		if _, live := m.liveScreen(); live {
			// The screen draws in the divider's blank cell (see termDimsFor).
			divX = l.rightBar
		}
		m.hits.add(regFilesDivider, uv.Rect(divX, 2, x-divX, h))
		panels = append(panels, joinedPanel(m.right.view(rc, w, h), w+screenMargin))
	}
	return composeH(m.width, h, panels...)
}

// frameTitle is the status bar.
func (m model) frameTitle() string {
	if m.single != "" {
		return m.singleTitle()
	}
	left := strings.Repeat(" ", screenMargin) + m.brandIcon() + " " + headerStyle.Render("Argus")
	var parts []string
	nBlocked, nWaiting := m.attentionCounts()
	if nBlocked > 0 {
		parts = append(parts, awaitingBadge(true, strconv.Itoa(nBlocked)+" blocked"))
	}
	if nWaiting > 0 {
		parts = append(parts, awaitingBadge(false, strconv.Itoa(nWaiting)+" waiting"))
	}
	right := strings.Join(append(parts, m.linkStatus()...), dimStyle.Render(" · "))
	if !m.bare() && m.width >= sidebarMinWidth {
		right += m.sidebarIcons()
	}
	right, closeX := m.withScreenClose(right)
	headX, headW := 0, 0
	if header, col, detail := m.paneTitle(); header != "" {
		left, headX, headW = m.titlePaneAt(left, header, detail, col, lipgloss.Width(right))
	}
	if right == "" {
		m.hitPaneTitle(headX, headW)
		return left
	}
	gap := max(1, m.width-screenMargin-lipgloss.Width(left)-lipgloss.Width(right))
	title := left + strings.Repeat(" ", gap) + right
	if lipgloss.Width(title) <= m.width-screenMargin {
		m.hitTitleCell(screenMargin, brandIcon)
		m.hitTitleCell(closeX, screenCloseIcon)
		m.hitPaneTitle(headX, headW)
	}
	return truncateLeft(title, max(1, m.width-screenMargin))
}

// linkStatus is the top bar's word on this TUI's own connection.
func (m model) linkStatus() []string {
	var parts []string
	if m.reconnecting {
		parts = append(parts, dimStyle.Render("reconnecting…"))
	}
	if m.quarantined() {
		parts = append(parts, StyleErrorBold.Render("⚠ QUARANTINED")+dimStyle.Render(" · argus lock pin"))
	}
	return parts
}

// singleTitle is the status bar of a single session: the pane title over the
// transcript text, and the connection status.
func (m model) singleTitle() string {
	room := max(1, m.width-screenMargin)
	right, closeX := m.withScreenClose(strings.Join(m.linkStatus(), dimStyle.Render(" · ")))
	rightW := lipgloss.Width(right)
	left := strings.Repeat(" ", screenMargin)
	if header, col, detail := m.paneTitle(); header != "" {
		avail := room - rightW - 1
		x := max(screenMargin, col)
		if x+lipgloss.Width(header) > avail {
			x = screenMargin
		}
		if w := avail - x; w > 0 {
			header = fitHeader(header, detail, w)
			left = strings.Repeat(" ", x) + header
			m.hitPaneTitle(x, lipgloss.Width(header))
		}
	}
	if right == "" {
		return left
	}
	if lipgloss.Width(left)+rightW < room {
		m.hitTitleCell(closeX, screenCloseIcon)
	}
	return truncateLeft(spaceBetween(left, right, room), room)
}

// hitPaneTitle records the w cells of the pane header at column x as a zone
// that opens the session info, or a past session's details, when the header
// names the session's own stream (see headerShown).
func (m model) hitPaneTitle(x, w int) {
	t, ok := m.titleTranscript()
	if !ok || w <= 0 || !t.bind(&ctx{m: &m}).headerShown() {
		return
	}
	m.hitTitleSpan(x, w, paneTitleIcon)
}

// titleTranscript is the transcript the top bar's pane header names: a past
// one on top of the pane once its header scrolls out (see paneTitle), else
// the context's.
func (m *model) titleTranscript() (transcriptComp, bool) {
	if t, ok := m.baseComp().(transcriptComp); ok && !t.live && t.bind(&ctx{m: m}).headerScrolledOut() {
		return t, true
	}
	t, ok := m.contextComp().(transcriptComp)
	return t, ok
}

// paneHeader is a pane that names its context in the top bar; col is the
// column of the pane content the header lines up with.
type paneHeader interface {
	paneHeader(c *ctx, w int) (header string, col int)
}

// paneDetailer is a pane header with parts the top bar adds after it when it
// has the room, most important first.
type paneDetailer interface {
	paneDetail(c *ctx) []string
}

// paneTitle is the context's header (see contextComp), except that a past
// transcript's own header wins when it names the session. detail is the
// header's optional parts (see paneDetailer).
func (m model) paneTitle() (header string, col int, detail []string) {
	if m.paneCovered() {
		return "", 0, nil
	}
	c, r := &ctx{m: &m}, m.mainRect()
	if t, ok := m.baseComp().(transcriptComp); ok && !t.live {
		if header, col = t.paneHeader(c, r.Dx()); header != "" {
			return header, r.Min.X + col, t.paneDetail(c)
		}
	}
	p, ok := m.contextComp().(paneHeader)
	if !ok {
		return "", 0, nil
	}
	header, col = p.paneHeader(c, r.Dx())
	if d, ok := p.(paneDetailer); ok && header != "" {
		detail = d.paneDetail(c)
	}
	return header, r.Min.X + col, detail
}

// withDetail is header with the parts of detail that fit in w cells, each
// dim after two spaces, as the workspace header shows its branch. It stops
// at the first part that does not fit, so a later part never shows without
// an earlier one.
func withDetail(header string, detail []string, w int) string {
	for _, d := range detail {
		next := header + StyleDim.Render("  "+d)
		if lipgloss.Width(next) > w {
			break
		}
		header = next
	}
	return header
}

// fitHeader is withDetail clipped to w cells.
func fitHeader(header string, detail []string, w int) string {
	return truncateLine(withDetail(header, detail, w), w)
}

// paneCovered is true while the spawn flow covers the pane and its chrome.
func (m *model) paneCovered() bool {
	top := m.main.top()
	return top == nil || top.layer() == overLayer
}

// titlePaneAt sets the dot over the tree divider and the pane header at
// column headX. Without the tree, or without the room, the header follows the
// brand, clipped so that the brand and the right side stay. x and w are the
// column and width the header takes in the title; w is 0 when it is left out.
// The parts of detail that fit follow the header (see withDetail).
func (m model) titlePaneAt(brand, header string, detail []string, headX, rightW int) (title string, x, w int) {
	dot := dimStyle.Render("·")
	room := m.width - screenMargin - 1 - rightW
	if dotX := m.layout().leftBar; dotX > 0 {
		if dotX > lipgloss.Width(brand) && headX > dotX+1 && headX+lipgloss.Width(header) <= room {
			header = withDetail(header, detail, room-headX)
			return brand + strings.Repeat(" ", dotX-lipgloss.Width(brand)) + dot +
				strings.Repeat(" ", headX-dotX-1) + header, headX, lipgloss.Width(header)
		}
	}
	prefix := brand + " " + dot + " "
	if avail := room - lipgloss.Width(prefix); avail > 0 {
		header = fitHeader(header, detail, avail)
		return prefix + header, lipgloss.Width(prefix), lipgloss.Width(header)
	}
	return brand, 0, 0
}

const (
	treeIcon = iota
	filesIcon
	brandIcon
	paneTitleIcon
	screenCloseIcon
)

// hitTitleCell records the top bar's cell at column x as the zone of icon;
// a negative x records nothing.
func (m model) hitTitleCell(x, icon int) {
	if x >= 0 {
		m.hitTitleSpan(x, 1, icon)
	}
}

// hitTitleSpan records the w cells of the top bar at column x as the zone of
// icon.
func (m model) hitTitleSpan(x, w, icon int) {
	if a := m.hits.add(regTitle, uv.Rect(x, 0, w, 1)); a != nil {
		a.zones = []hitZone{{rect: uv.Rect(0, 0, w, 1), target: hitTarget{kind: hitTab, index: icon}}}
	}
}

// sidebarIcons ends the title row, so the zones sit at the frame's right edge.
func (m *model) sidebarIcons() string {
	icon := func(on bool, shown, hidden string) string {
		if on {
			return shown
		}
		return dimStyle.Render(hidden)
	}
	x := m.width - screenMargin - 3
	if a := m.hits.add(regTitle, uv.Rect(x, 0, 3, 1)); a != nil {
		a.zones = []hitZone{
			{rect: uv.Rect(0, 0, 1, 1), target: hitTarget{kind: hitTab, index: treeIcon}},
			{rect: uv.Rect(2, 0, 1, 1), target: hitTarget{kind: hitTab, index: filesIcon}},
		}
	}
	return "  " + icon(m.sidebarVisible(), glyphSidebarLeft, glyphSidebarLeftOff) +
		" " + icon(m.filesVisible(), glyphSidebarRight, glyphSidebarRightOff)
}

// attentionCounts counts the online sessions awaiting the user: blocked on a
// prompt, and waiting for the next one.
func (m model) attentionCounts() (blockedN, waitingN int) {
	for _, s := range m.sessions {
		switch {
		case s.Offline || s.Status != session.StatusAwaitingInput:
		case s.Blocked():
			blockedN++
		default:
			waitingN++
		}
	}
	return blockedN, waitingN
}

// footerPrompter is a component that can ask a question or take text in the
// footer; its prompt, when not "", takes the whole footer.
type footerPrompter interface {
	footerPrompt(c *ctx) string
}

// footerTexter is a component whose footer draws more than its bindings.
type footerTexter interface {
	footerText(c *ctx) string
}

func (m *model) currentFooter() string {
	c := &ctx{m: m}
	comp := m.focusedComp()
	if p, ok := comp.(footerPrompter); ok {
		if s := p.footerPrompt(c); s != "" {
			return s
		}
	}
	switch {
	case len(m.keyBuf) > 0:
		return asstStyle.Render(m.keyHint())
	case m.flash != "":
		return asstStyle.Render(firstLine(m.flash))
	case m.showHelp:
		return m.plainFooter(hint("esc", "close"))
	}
	if f, ok := comp.(footerTexter); ok {
		return f.footerText(c)
	}
	return m.footer(comp.footer(c)...)
}

func (m model) cardListPageStep() int { return m.focusedComp().pageStep(&ctx{m: &m}) }

// cardPageStep is how many cards a half-page jump moves in rows rows, from a
// card's nominal line count (~5).
func cardPageStep(rows int) int { return max(1, max(1, rows)/5/2) }

// basePageStep is the page step of a pane that pages with the base pane.
// Home, workspace and history sessions page by their session card height; the panes over them
// keep the card step.
func (m model) basePageStep(c *ctx) int {
	switch b := m.baseComp().(type) {
	case homeComp:
		return cardPageStep(m.homeListRows())
	case workspaceComp:
		return cardPageStep(m.wsListRows(b.ws))
	case historyComp:
		return m.listPageStep()
	default:
		return b.pageStep(c)
	}
}

// sessionCardPageStep is cardPageStep for a session card list: a session
// card's typical height is 2 edge rows and about 4 content rows.
func sessionCardPageStep(rows int) int { return max(1, max(1, rows)/6/2) }

func (m model) paneRows() int { return m.layout().h - footerRows }

// homeListRows is the height of home's card list: the pane less the title,
// and the tile row when there are sessions, each with a blank line after it.
func (m model) homeListRows() int {
	if len(m.sessions) == 0 {
		return m.paneRows() - 2
	}
	return m.paneRows() - 4
}

// wsHasSessions reports whether workspace ws has a session, before any filter.
func (m model) wsHasSessions(ws string) bool {
	for _, s := range m.sessions {
		if s.WorkspaceID == ws {
			return true
		}
	}
	return false
}

// wsListRows is the page-step height of the workspace view's card list: the
// pane less the tile row and the blank after it, when the workspace has
// sessions.
func (m model) wsListRows(ws string) int {
	if m.wsHasSessions(ws) {
		return m.paneRows() - 2
	}
	return m.paneRows()
}

// listPageStep is the page step of a card list below a title and a blank line.
func (m model) listPageStep() int { return cardPageStep(m.paneRows() - 2) }

// The help overlay covers every component, so nothing spins under it.
func (m *model) spinShown() bool {
	if m.helpShown() {
		return false
	}
	c := &ctx{m: m}
	if p := m.popups.front(); p != nil && p.spins(c) {
		return true
	}
	l := m.layout()
	if top := m.main.top(); top != nil && top.spins(c) {
		return true
	}
	return l.left > 0 && m.left.current().spins(c) ||
		l.right > 0 && m.right.current().spins(c) ||
		m.dockDrawn() && m.dock.spins(c)
}

// visualScreenCursor is the terminal cursor on the cursor end of the main
// pane's visual selection, when that cell is on screen.
func (m model) visualScreenCursor() *tea.Cursor {
	t, ok := m.focusedComp().(transcriptComp)
	if !ok || !t.visualActive() {
		return nil
	}
	a := m.textAreaOf(mainPane)
	if a == nil {
		return nil
	}
	line, col, ok := t.bind(&ctx{m: &m}).visualCursor()
	if !ok || line < a.text.scroll || line >= a.text.end {
		return nil
	}
	return tea.NewCursor(a.rect.Min.X+a.text.left+col, a.rect.Min.Y+a.text.top+line-a.text.scroll)
}
