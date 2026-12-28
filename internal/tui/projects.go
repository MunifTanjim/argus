package tui

import (
	"cmp"
	"fmt"
	"image/color"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	xansi "github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/wsscript"
)

type projInputMode int

const (
	pmNone projInputMode = iota
	pmRename
	pmFilter
)

type projRowKind int

const (
	rowNode projRowKind = iota
	rowProject
	rowWorkspace
	rowHome
)

const homeRowID = "home"

func homeRow() projectsRow { return projectsRow{kind: rowHome, id: homeRowID} }

// projectsRow is one flattened line of the tree, honoring the collapsed set.
type projectsRow struct {
	kind    projRowKind
	depth   int
	id      string // node id, composite project id, or composite workspace id
	label   string
	branch  string   // workspace only
	plain   bool     // workspace only: the directory of a plain project
	target  string   // workspace only: resolved target branch
	ws      []string // workspace ids under this row (itself for a workspace row)
	isGone  bool
	gitErr  bool // project only: git failed on it this list
	isMain  bool
	hidden  bool   // project only
	pinned  bool   // project only
	hasKids bool   // node/project: whether it can collapse
	setup   string // workspace only: "running" or "failed"; "" otherwise
}

func (m model) fetchProjects() tea.Cmd { return m.left.tree.fetch(m.client) }

func (m *model) loadProjects() tea.Cmd { return m.left.tree.load(m.client) }

func buildProjectRows(st projectTreeComp) []projectsRow {
	q := strings.ToLower(st.filter)
	folded := func(id string) bool { return q == "" && st.collapsed[id] }
	var order []string
	byNode := map[string][]api.ProjectNode{}
	label := map[string]string{}
	for _, p := range st.data {
		if (p.Hidden && !st.showHidden) || (p.IsGone && !st.showGone) {
			continue
		}
		p.Workspaces = visibleWorkspaces(p.Workspaces, st.showGone)
		if q != "" {
			var ok bool
			if p, ok = matchProject(p, q); !ok {
				continue
			}
		}
		if _, ok := byNode[p.NodeID]; !ok {
			order = append(order, p.NodeID)
		}
		byNode[p.NodeID] = append(byNode[p.NodeID], p)
		label[p.NodeID] = projNodeLabel(p)
	}
	sort.Slice(order, func(i, j int) bool {
		if label[order[i]] != label[order[j]] {
			return label[order[i]] < label[order[j]]
		}
		return order[i] < order[j]
	})
	var rows []projectsRow
	for _, nid := range order {
		var ws []string
		for _, p := range byNode[nid] {
			ws = append(ws, workspaceIDs(p)...)
		}
		rows = append(rows, projectsRow{kind: rowNode, id: nid, label: label[nid], ws: ws, hasKids: true})
		if folded(nid) {
			continue
		}
		depth := 1
		for _, p := range byNode[nid] {
			rows = append(rows, projectsRow{
				kind: rowProject, depth: depth, id: p.ID, label: p.Name, ws: workspaceIDs(p),
				isGone: p.IsGone, gitErr: p.Error != "", hidden: p.Hidden, pinned: p.Pinned, hasKids: len(p.Workspaces) > 0,
			})
			if folded(p.ID) {
				continue
			}
			for _, w := range p.Workspaces {
				rows = append(rows, projectsRow{
					kind: rowWorkspace, depth: depth + 1, id: w.ID, label: filepath.Base(w.Dir),
					branch: w.Branch, plain: p.Kind == "plain", target: w.TargetBranch, ws: []string{w.ID}, isGone: w.IsGone,
					isMain: w.IsMain, setup: setupState(w.Setup),
				})
			}
		}
	}
	return rows
}

func visibleWorkspaces(ws []api.WorkspaceNode, showGone bool) []api.WorkspaceNode {
	if showGone {
		return ws
	}
	var out []api.WorkspaceNode
	for _, w := range ws {
		if !w.IsGone {
			out = append(out, w)
		}
	}
	return out
}

func matchProject(p api.ProjectNode, q string) (api.ProjectNode, bool) {
	if strings.Contains(strings.ToLower(p.Name), q) {
		return p, true
	}
	var ws []api.WorkspaceNode
	for _, w := range p.Workspaces {
		if strings.Contains(strings.ToLower(filepath.Base(w.Dir)), q) || strings.Contains(strings.ToLower(w.Branch), q) {
			ws = append(ws, w)
		}
	}
	p.Workspaces = ws
	return p, len(ws) > 0
}

func workspaceIDs(p api.ProjectNode) []string {
	ids := make([]string, len(p.Workspaces))
	for i, w := range p.Workspaces {
		ids[i] = w.ID
	}
	return ids
}

func setupState(run *api.ScriptRun) string {
	if run == nil || run.State == "ok" {
		return ""
	}
	return run.State
}

func (m model) workspaceSetup(wsID string) *api.ScriptRun {
	w, _ := m.findWorkspace(wsID)
	return w.Setup
}

func (m model) setupRunningAt(dir string) bool {
	for _, p := range m.left.tree.data {
		for _, w := range p.Workspaces {
			if w.Dir == dir && w.Setup != nil && w.Setup.State == "running" {
				return true
			}
		}
	}
	return false
}

// setupBlock heads the pane of workspace ws.
func (m model) setupBlock(ws string, w int) string {
	run := m.workspaceSetup(ws)
	if run == nil || run.State == "ok" {
		return ""
	}
	cmd := commandLine(run.Command)
	var head string
	switch {
	case run.State == "failed" && run.ExitCode > 0:
		head = StyleErrorBold.Render(fmt.Sprintf("setup failed (exit %d) · %s", run.ExitCode, cmd))
	case run.State == "failed" && cmd == "":
		head = StyleErrorBold.Render("setup failed")
	case run.State == "failed":
		head = StyleErrorBold.Render("setup failed · " + cmd)
	case cmd == "":
		head = StyleSecondaryBold.Render("setup running")
	default:
		head = StyleSecondaryBold.Render("setup running · " + cmd)
	}
	lines := []string{truncateLine(head, w)}
	tail := strings.Split(wsscript.CleanOutput(run.OutputTail), "\n")
	for _, l := range tail[max(0, len(tail)-8):] {
		if l != "" {
			lines = append(lines, truncateLine(dimStyle.Render(l), w))
		}
	}
	lines = append(lines, truncateLine(dimStyle.Render(m.setupLogHint()), w))
	return strings.Join(lines, "\n") + "\n\n"
}

// setupLogHint names the keys that act on the selected workspace's setup run.
// The tree and the workspace pane both act on it, so a key comes from the
// focused one when the command runs there, else from the tree.
func (m model) setupLogHint() string {
	return m.hereOrTreeKey(projectsKeys.RunSetup) + " runs setup again · " + m.hereOrTreeKey(projectsKeys.SetupLog) + " shows the full log"
}

func (m model) hereOrTreeKey(b binding) string {
	if screenHas(m.screen(), b.name) {
		return m.keyText(b)
	}
	return m.keyTextOn("project-tree", b) + " in the tree"
}

// sidebarMinWidth is the terminal width below which the left sidebar auto-
// collapses (compact mode), mirroring Crush's breakpoint behavior.
const sidebarMinWidth = 80

func (m *model) projectsLeftW() int { return clampWidth(m.rawLeftW(), 20, m.leftMaxW()) }

func (m *model) rawLeftW() int { return m.left.rawWidth() }

func (m *model) rawFilesW() int { return m.right.rawWidth() }

// minPaneWidth is the room the center pane keeps however wide the sidebars get.
const minPaneWidth = 30

// leftMaxW and filesMaxW bound each sidebar so that, with the other one at its
// own width, the pane keeps minPaneWidth columns.
func (m *model) leftMaxW() int {
	w := m.frameWidth() - dividerWidth - minPaneWidth
	if m.filesVisible() {
		w -= m.rawFilesW() + dividerWidth
	}
	return w
}

func (m *model) filesMaxW() int {
	w := m.frameWidth() - dividerWidth - minPaneWidth
	if m.sidebarVisible() {
		w -= m.rawLeftW() + dividerWidth
	}
	return w
}

func (m *model) toggleSidebar() {
	if m.width < sidebarMinWidth {
		m.flash = fmt.Sprintf("the tree needs %d columns", sidebarMinWidth)
		return
	}
	m.left.hidden = !m.left.hidden
}

func (m *model) toggleFiles() {
	if m.width < filesMinWidth {
		m.flash = fmt.Sprintf("the right sidebar needs %d columns", filesMinWidth)
		return
	}
	m.right.hidden = !m.right.hidden
}

func (m *model) sidebarVisible() bool {
	return !m.left.hidden && m.width >= sidebarMinWidth
}

func projNodeLabel(p api.ProjectNode) string {
	if p.NodeLabel != "" {
		return p.NodeLabel
	}
	if p.NodeID != "" {
		return p.NodeID
	}
	return "this machine"
}

func (m model) wsSessions(ws string) []session.Session {
	if ws == "" {
		return nil
	}
	var out []session.Session
	for _, s := range m.sessions {
		if s.WorkspaceID == ws && m.passesStatusFilter(ws, s) && m.passesListFilters(s) {
			out = append(out, s)
		}
	}
	slices.SortFunc(out, cmpStatusThenActivity)
	return out
}

// cmpStatusThenActivity orders sessions as the app's status sections do:
// blocked, then waiting, then by statusOrder, the most recently active first
// in each.
func cmpStatusThenActivity(a, b session.Session) int {
	return cmp.Or(
		cmp.Compare(statusRank(a), statusRank(b)),
		cmpBlocked(a, b),
		byActivity(a, b),
	)
}

// statusRank puts awaiting input before the statusOrder statuses.
func statusRank(s session.Session) int {
	if s.Status == session.StatusAwaitingInput {
		return -1
	}
	return statusIndex(s.Status)
}

func (m model) wsTerminals(ws string) []api.Terminal {
	var out []api.Terminal
	for _, t := range m.terminals {
		if t.WorkspaceID == ws {
			out = append(out, t)
		}
	}
	return out
}

// wsRow builds the row of workspace ws even when the tree does not show it.
func (m model) wsRow(ws string) (projectsRow, bool) {
	for _, p := range m.left.tree.data {
		for _, w := range p.Workspaces {
			if w.ID == ws {
				return projectsRow{
					kind: rowWorkspace, id: w.ID, label: filepath.Base(w.Dir), branch: w.Branch, plain: p.Kind == "plain",
					target: w.TargetBranch, ws: []string{w.ID}, isGone: w.IsGone, isMain: w.IsMain,
					setup: setupState(w.Setup),
				}, true
			}
		}
	}
	return projectsRow{}, false
}

type wsActivity struct{ live, working, waiting, blocked, idle int }

func (a *wsActivity) add(b wsActivity) {
	a.live, a.working, a.waiting, a.blocked, a.idle = a.live+b.live, a.working+b.working, a.waiting+b.waiting, a.blocked+b.blocked, a.idle+b.idle
}

// count tallies one live session.
func (a *wsActivity) count(s session.Session) {
	a.live++
	switch {
	case s.Status == session.StatusWorking:
		a.working++
	case s.Blocked():
		a.blocked++
	case s.Status == session.StatusAwaitingInput:
		a.waiting++
	default:
		a.idle++
	}
}

func (m model) workspaceActivity() map[string]wsActivity {
	out := map[string]wsActivity{}
	for _, s := range m.sessions {
		if s.WorkspaceID == "" || !countsActive(s) {
			continue
		}
		a := out[s.WorkspaceID]
		a.count(s)
		out[s.WorkspaceID] = a
	}
	return out
}

func (m model) activityBadge(act map[string]wsActivity, ws []string) string {
	var a wsActivity
	for _, id := range ws {
		a.add(act[id])
	}
	return m.badgeFor(a)
}

// sessionsBadge counts the live sessions among ids, as homeBadge does.
func (m model) sessionsBadge(ids []string) string {
	var a wsActivity
	for _, id := range ids {
		if s := m.sessions[id]; countsActive(s) {
			a.count(s)
		}
	}
	return m.badgeFor(a)
}

// countsActive reports whether s counts toward an activity badge: online and
// not dead.
func countsActive(s session.Session) bool { return !s.Offline && s.Status != session.StatusDead }

// homeBadge counts every live session, with or without a workspace.
func (m model) homeBadge() string {
	var a wsActivity
	for _, s := range m.sessions {
		if countsActive(s) {
			a.count(s)
		}
	}
	return m.badgeFor(a)
}

// badgeFor is one pill per state with sessions: blocked, waiting, working,
// idle.
func (m model) badgeFor(a wsActivity) string {
	if a.live == 0 {
		return ""
	}
	var pills []string
	for _, p := range []struct {
		n int
		c color.Color
	}{{a.blocked, ColorBlocked}, {a.waiting, ColorWaiting}, {a.working, ColorWorkingBadge}, {a.idle, ColorTextDim}} {
		if p.n > 0 {
			pills = append(pills, pill(p.n, p.c))
		}
	}
	return strings.Join(pills, "")
}

// fitBadge drops whole pills from the idle end of badge until it is at most
// w cells wide, so a row keeps a name cell and the gap and never shows a cut
// pill. A pill is " N " and pills touch.
func fitBadge(badge string, w int) string {
	if lipgloss.Width(badge) <= w {
		return badge
	}
	end := 0
	for _, n := range strings.Fields(xansi.Strip(badge)) {
		next := end + len(n) + 2
		if next > w {
			break
		}
		end = next
	}
	if end == 0 {
		return ""
	}
	return xansi.Truncate(badge, end, "")
}

// pill is a count on the state's color. Without an RGB canvas (the middle and
// fallback themes) it is reverse video in the state's ANSI color, faint and
// with no color for idle.
func pill(n int, c color.Color) string {
	return pillStyleFor(c).Render(" " + strconv.Itoa(n) + " ")
}

func pillStyleFor(c color.Color) lipgloss.Style {
	st := lipgloss.NewStyle().Bold(true)
	switch {
	case currentTokens.mode == themeFull:
		return st.Foreground(currentTokens.canvas).Background(c)
	case c == ColorTextDim:
		return st.Reverse(true).Faint(true)
	}
	return st.Foreground(c).Reverse(true)
}

func (m model) helpScreen() string {
	lines := strings.Split(m.helpView(), "\n")
	rows := m.helpRows()
	top := min(m.helpScroll, max(0, len(lines)-rows))
	help := indentBlock(strings.Join(lines[top:min(len(lines), top+rows)], "\n"), strings.Repeat(" ", screenMargin))
	return m.pinFramed(composeH(m.width, rows, flexPanel(help)), m.helpFooter(len(lines)))
}

// The bar dims without focus instead of hiding, so the selection stays visible
// after focus moves to another pane.
func cursorLine(text string, sel, focused bool) string {
	switch {
	case !sel:
		return "  " + text
	case focused:
		return lipgloss.NewStyle().Foreground(ColorFocus).Render(GlyphAccentBarFocused) + " " + cursorStyle.Render(text)
	}
	return StyleDim.Render(GlyphAccentBarFocused) + " " + text
}

// indent is the row's drawn level. The node row is a section header, so its
// projects sit at its indent and their workspaces one level in; depth stays
// the tree level that moving left and removal walk.
func (r projectsRow) indent() int { return max(r.depth-1, 0) }

func (m model) projRowLine(r projectsRow, act map[string]wsActivity, w int) string {
	text, branch, marks, badge := m.rowParts(r, act)
	switch r.kind {
	case rowWorkspace:
		return workspaceRowLine(text, branch, marks, badge, w)
	case rowNode:
		indent := strings.Repeat("  ", r.indent())
		return foldHeader(indent, r.label, m.left.tree.isFolded(r.id), -1, badge, w)
	}
	return withBadge(text, badge, w)
}

// summaryRowLine is a workspace row on the project summary screen: the dim
// branch right after the name, then the marks, and the badge at the right.
func (m model) summaryRowLine(r projectsRow, act map[string]wsActivity, w int) string {
	text, branch, marks, badge := m.rowParts(r, act)
	if branch != "" {
		text += dimStyle.Render("  " + branch)
	}
	return withBadge(text+marks, badge, w)
}

// rowParts is a tree row's name text, its branch and marks (workspace rows
// only) and its activity badge.
func (m model) rowParts(r projectsRow, act map[string]wsActivity) (text, branch, marks, badge string) {
	indent := strings.Repeat("  ", r.indent())
	switch r.kind {
	case rowHome:
		text = Icon.Home.Render() + " Home"
	case rowNode:
		text = indent + StyleDim.Render(strings.ToUpper(r.label))
	case rowProject:
		name := StylePrimaryBold.Render(r.label)
		if r.hidden {
			name = r.label
		}
		text = indent + collapseMark(m.left.tree.isFolded(r.id), r.hasKids) + projectLabel(name, r.hidden, r.pinned)
		if r.gitErr {
			text += StyleErrorBold.Render(" (git error)")
		}
	case rowWorkspace:
		text = indent + wsIcon(r) + " " + r.label
		switch r.setup {
		case "running":
			marks += dimStyle.Render("  " + spinnerFrame(m) + " setting up…")
		case "failed":
			marks += StyleErrorBold.Render("  setup failed")
		}
		switch {
		case r.isGone, r.plain:
		case r.branch != "":
			branch = r.branch
		default:
			branch = "(detached)"
		}
		if m.left.tree.removing[r.id] {
			marks += dimStyle.Render("  removing…")
		}
	}
	if r.isGone {
		text += dimStyle.Render(" (gone)")
	}
	switch {
	case r.kind == rowHome:
		badge = m.homeBadge()
	case r.kind == rowWorkspace || m.left.tree.isFolded(r.id):
		badge = m.activityBadge(act, r.ws)
	}
	return text, branch, marks, badge
}

// workspaceRowLine is the name at the left, then the dim branch, then the
// marks (setup and removing state) and the badge at the right. The marks and
// the badge are never cut. In the room they leave, as in the app's drawer, the
// name gets at most max(60% of the room, room - gap - branch width) and the
// branch the rest, cut with an ellipsis.
func workspaceRowLine(name, branch, marks, badge string, w int) string {
	const gap = 2
	w = max(w, 1)
	badge = fitBadge(badge, w-2)
	badgeTail := ""
	if badge != "" {
		badgeTail = " " + badge
	}
	// As a last resort the marks give way, not the pills, so the name keeps
	// a cell.
	if over := lipgloss.Width(marks) + lipgloss.Width(badgeTail) - (w - 1); over > 0 {
		marks = xansi.Truncate(marks, max(0, lipgloss.Width(marks)-over), "")
	}
	tail := marks + badgeTail
	room := max(1, w-lipgloss.Width(tail))
	if branch == "" {
		left := xansi.Truncate(name, room, "")
		return left + strings.Repeat(" ", max(0, room-lipgloss.Width(left))) + tail
	}
	nameMax := max(room*6/10, room-gap-lipgloss.Width(branch))
	left := xansi.Truncate(name, nameMax, "")
	avail := room - lipgloss.Width(left) - gap
	if avail < 2 {
		left = xansi.Truncate(name, room, "")
		return left + strings.Repeat(" ", max(0, room-lipgloss.Width(left))) + tail
	}
	show := xansi.Truncate(branch, avail, "…")
	pad := room - lipgloss.Width(left) - lipgloss.Width(show)
	return left + strings.Repeat(" ", pad) + dimStyle.Render(show) + tail
}

func wsIcon(r projectsRow) string {
	if r.isMain || r.plain {
		return Icon.Folder.Render()
	}
	return markIcon(Icon.Branch.Glyph, ColorTextDim).Render()
}

func withBadge(line, badge string, w int) string {
	badge = fitBadge(badge, w-2)
	if badge == "" {
		return truncateLine(line, w)
	}
	bw := lipgloss.Width(badge)
	left := truncateLine(line, max(1, w-bw-1))
	return left + strings.Repeat(" ", max(1, w-lipgloss.Width(left)-bw)) + badge
}

func projectLabel(name string, hidden, pinned bool) string {
	if hidden {
		name = StyleMuted.Render(name) + " " + Icon.Hidden.Render()
	}
	if pinned {
		name += " " + Icon.Pin.Render()
	}
	return name
}

func collapseMark(collapsed, hasKids bool) string {
	if !hasKids {
		return "  "
	}
	return StyleDim.Render(collapseGlyph(collapsed)) + " "
}

// foldHeader is the app's FoldHeader, w cells wide: lead, the label uppercased
// and dim, then at the right the badge, the count (none when negative) and
// the fold chevron. The label gives way first; the chevron never does.
func foldHeader(lead, label string, folded bool, count int, badge string, w int) string {
	w = max(w, 1)
	tail := StyleDim.Render(collapseGlyph(folded))
	if count >= 0 {
		tail = StyleDim.Render(strconv.Itoa(count)) + " " + tail
	}
	if b := fitBadge(badge, w-lipgloss.Width(tail)-2); b != "" {
		tail = b + " " + tail
	}
	room := max(w-lipgloss.Width(tail)-1, 0)
	left := cutText(lead+StyleDim.Render(strings.ToUpper(label)), room)
	pad := max(w-lipgloss.Width(left)-lipgloss.Width(tail), 0)
	if left != "" {
		pad = max(pad, 1)
	}
	return truncateLine(left+strings.Repeat(" ", pad)+tail, w)
}

// collapseGlyph is the app's fold chevron: › folded, ⌄ open.
func collapseGlyph(collapsed bool) string {
	if collapsed {
		return "›"
	}
	return "⌄"
}

// selectedRow is the sidebar's selected row: the cursor bar, then text on the
// raised surface padded to exactly w cells. The bar dims without focus
// instead of hiding, so the selection stays visible after focus moves to
// another pane. Styled spans in text (pills) keep their own background. The
// fallback theme has no surfaces, so the fill is reverse video there and an
// idle pill shows in normal video.
// leftRowWidth is the fill width of a selected left sidebar row whose text is
// w cells wide: the margin, the text, and the divider's blank cell, so the
// fill reaches the bar as the right sidebar's does.
func leftRowWidth(w int) int { return screenMargin + w + 1 }

// leftRow draws a left sidebar row of text w cells wide: selected, or after
// the margin.
func leftRow(text string, sel, focused bool, w int) string {
	if sel {
		return selectedRow(text, focused, leftRowWidth(w))
	}
	return strings.Repeat(" ", screenMargin) + text
}

func selectedRow(text string, focused bool, w int) string {
	return selectedRowOn(text, focused, w, ColorSurfaceRaised, raisedBg)
}

// selectedRowOn is selectedRow on the fill c, whose bgPrefix is bg.
func selectedRowOn(text string, focused bool, w int, c color.Color, bg string) string {
	barStyle := StyleDim
	if focused {
		barStyle = lipgloss.NewStyle().Foreground(ColorFocus)
	}
	fallback := fallbackDim(c)
	if !fallback {
		// The bar leaves the rest of its cell in the background color; the
		// fill there joins the bar to the row.
		barStyle = barStyle.Background(c)
	}
	bar := barStyle.Render(GlyphAccentBarFocused)
	inner := max(w-1, 0)
	body := truncateLine(text, inner)
	body += strings.Repeat(" ", max(inner-lipgloss.Width(body), 0))
	if fallback {
		bg = sgrPrefix(lipgloss.NewStyle().Reverse(true))
		// The idle pill is reverse video too, so on the reversed fill it
		// turns reverse off to keep its edge.
		idle := sgrPrefix(pillStyleFor(ColorTextDim))
		body = strings.ReplaceAll(body, idle, idle+"\x1b[27m")
	}
	return xansi.Truncate(bar+onSurface(body, bg), w, "")
}

// Plural returns n and noun, with an s on noun unless n is 1: "1 error",
// "2 errors".
func Plural(n int, noun string) string { return plural(n, noun) }

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}

func (m *model) bodyWidth() int { return m.layout().w }

// bodyHeight includes the main pane's footer rows.
func (m *model) bodyHeight() int { return m.layout().h }

// bodyWidthFor takes a leftW of -dividerWidth when no left panel shows.
func (m *model) bodyWidthFor(leftW int) int {
	return max(1, m.frameWidth()-leftW-dividerWidth-m.rightCols())
}

// rightCols is the right sidebar and its divider, inside the frame margins.
func (m *model) rightCols() int {
	if !m.filesVisible() {
		return 0
	}
	return m.projectsFilesW() + dividerWidth
}

const (
	filesMinWidth = 120
	filesDefaultW = 34
)

func (m *model) filesVisible() bool {
	return !m.right.hidden && m.width >= filesMinWidth && m.topFull() < fullFrame
}

func (m *model) projectsFilesW() int { return clampWidth(m.rawFilesW(), 20, m.filesMaxW()) }

type workspaceView interface {
	workspace(c *ctx) string
}

// currentWorkspace is the workspace the right sidebar shows.
func (m *model) currentWorkspace() string {
	if v, ok := m.contextComp().(workspaceView); ok {
		return v.workspace(&ctx{m: m})
	}
	return ""
}

func commandLine(cmd string) string {
	first, rest, _ := strings.Cut(strings.TrimSpace(cmd), "\n")
	first = strings.ReplaceAll(first, "\t", " ")
	first = strings.TrimSpace(stripControls(xansi.Strip(first)))
	if strings.TrimSpace(rest) != "" {
		first += " …"
	}
	return first
}

func stripControls(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\t' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

func viewLines(s string) []string {
	if s = strings.TrimSuffix(s, "\n"); s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

func fileViewWidth(w int) int { return min(w, maxContentWidth) }

// fileViewHeight is the height an open file lays out in, its title line
// included, in a main pane h high: above the footer.
func fileViewHeight(h int) int { return max(1, h-footerRows) }

func wrapLine(s string, w int) []string {
	return strings.Split(xansi.Hardwrap(s, max(1, w), true), "\n")
}

func fileViewRows(lines []string, scroll, avail, w int, wrap bool) string {
	var out []string
	for i := min(scroll, cursorBottom(len(lines))); i < len(lines) && len(out) < avail; i++ {
		if wrap {
			out = append(out, wrapLine(lines[i], w)...)
		} else {
			out = append(out, xansi.Truncate(lines[i], max(1, w), "…"))
		}
	}
	return strings.Join(out[:min(len(out), avail)], "\n")
}

func (m model) brandMark() string { return m.brandIcon() + " " + m.brandName() + "    " }

// brandIcon and brandName lose their color while the terminal window does not
// have focus.
func (m model) brandIcon() string {
	c := ColorInfo
	if m.blurred {
		c = ColorTextPrimary
	}
	return StyledIcon{Glyph: brandGlyphs[m.brand], Color: c}.Render()
}

func (m model) brandName() string { return headStyle(!m.blurred).Render("Argus") }

func (m *model) cycleBrand() { m.brand = (m.brand + 1) % len(brandGlyphs) }
