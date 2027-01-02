package tui

import (
	"path/filepath"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
)

// sidebarSessionsComp is the left sidebar's Sessions tab. It reads the
// sessions each time, so it holds only the cursor (sel, and its index at for
// when sel leaves the list), the folded sections by title, and its own text
// filter, apart from the home list's. killID awaits a kill confirmation.
type sidebarSessionsComp struct {
	sel    sideRowKey
	at     int
	folded map[string]bool
	query  string
	filter filterPrompt
	wsOnly bool
	killID string
	rename renamePrompt
}

func (s sidebarSessionsComp) section() string           { return "sidebar-sessions" }
func (s sidebarSessionsComp) raw(*ctx) bool             { return s.filter.on || s.killID != "" || s.rename.on() }
func (s sidebarSessionsComp) fullScreen(*ctx) fullLevel { return notFull }
func (s sidebarSessionsComp) close(*ctx) tea.Cmd        { return nil }
func (s sidebarSessionsComp) offers(*ctx) []binding     { return sectionOffers[s.section()].keys }
func (s sidebarSessionsComp) commands(*ctx) []binding   { return sectionLists[s.section()].own }
func (s sidebarSessionsComp) pageStep(c *ctx) int       { return c.m.basePageStep(c) }
func (s sidebarSessionsComp) layer() layer              { return baseLayer }

func (s sidebarSessionsComp) update(*ctx, tea.Msg) (component, tea.Cmd) { return s, nil }

func (s sidebarSessionsComp) spins(c *ctx) bool {
	for _, ss := range c.m.sessions {
		if ss.Status == session.StatusWorking && !ss.Offline {
			return true
		}
	}
	return false
}

func (s sidebarSessionsComp) footer(*ctx) []binding {
	return []binding{projectsKeys.Spawn, listKeys.Rename, listKeys.Kill, listKeys.Filter,
		clearFilterKey(projectsKeys.Back, s.query != ""), projectsKeys.Refresh}
}

func (s sidebarSessionsComp) footerPrompt(c *ctx) string {
	switch {
	case s.killID != "":
		return asstStyle.Render(killPrompt(c.m.killCounts, c.m.sessions[s.killID]))
	case s.rename.on():
		return s.rename.view()
	case s.filter.on:
		return s.filter.view()
	}
	return ""
}

func (s sidebarSessionsComp) menu(c *ctx) []binding {
	if _, _, _, ok := s.cursor(c); !ok {
		return nil
	}
	return []binding{listKeys.Rename, listKeys.Kill}
}

func (s sidebarSessionsComp) groups(c *ctx) []sidebarSessionGroup {
	ws := s.workspace(c)
	if s.query == "" && ws == "" {
		return sidebarSessionGroups(c.m.sessions)
	}
	shown := map[string]session.Session{}
	for id, ss := range c.m.sessions {
		if s.shows(c, ws, ss) {
			shown[id] = ss
		}
	}
	return sidebarSessionGroups(shown)
}

// shows reports whether the workspace filter ws and the query keep ss.
func (s sidebarSessionsComp) shows(c *ctx, ws string, ss session.Session) bool {
	return (ws == "" || ss.WorkspaceID == ws) && (s.query == "" || c.m.sidebarSessionMatches(ss, s.query))
}

// selectedRow is the selected session when the list shows it as a row, found
// without laying out the list.
func (s sidebarSessionsComp) selectedRow(c *ctx) (string, bool) {
	ss, ok := c.m.sessions[s.sel.id]
	if s.sel.id == "" || !ok || !s.shows(c, s.workspace(c), ss) {
		return "", false
	}
	sec, ok := sidebarSectionOf(ss)
	return s.sel.id, ok && histOpen(sidebarSectionTitles[sec], s.folded, s.query != "")
}

func (s sidebarSessionsComp) workspace(c *ctx) string {
	if !s.wsOnly {
		return ""
	}
	return openWorkspace(c)
}

func openWorkspace(c *ctx) string { return c.m.sessions[c.m.liveSessionID()].WorkspaceID }

// sideRowKey names the cursor's row: a section header by its group, or a
// session by its ID. The zero key is no selection.
type sideRowKey struct{ group, id string }

// sidebarList is the tab's sessions laid out as fold rows. A row's item
// indexes ids. titles holds the section title of each of ids.
type sidebarList struct {
	ids    []string
	titles []string
	rows   []histRow
}

func (l sidebarList) key(i int) sideRowKey {
	r := l.rows[i]
	if r.kind == histItem {
		return sideRowKey{id: l.ids[r.item]}
	}
	return sideRowKey{group: r.group}
}

// members is the sessions of the section titled title.
func (l sidebarList) members(title string) []string {
	var ids []string
	for k, t := range l.titles {
		if t == title {
			ids = append(ids, l.ids[k])
		}
	}
	return ids
}

// cursor is the list, the cursor's row, and the session on it (ok false on a
// header).
func (s sidebarSessionsComp) cursor(c *ctx) (l sidebarList, i int, id string, ok bool) {
	l = s.list(c)
	i = s.index(l)
	if i < len(l.rows) && l.rows[i].kind == histItem {
		id, ok = l.ids[l.rows[i].item], true
	}
	return l, i, id, ok
}

// list lays out the shown sessions. A filter shows every section unfolded.
func (s sidebarSessionsComp) list(c *ctx) sidebarList {
	groups := s.groups(c)
	var l sidebarList
	hg := make([]histGroup, len(groups))
	for i, g := range groups {
		title := sidebarSectionTitles[g.section]
		hg[i] = histGroup{key: title, label: title, items: make([]int, len(g.ids))}
		for j := range g.ids {
			hg[i].items[j] = len(l.ids) + j
		}
		l.ids = append(l.ids, g.ids...)
		for range g.ids {
			l.titles = append(l.titles, title)
		}
	}
	l.rows = histRows(hg, s.folded, s.query != "")
	return l
}

// sidebarSessionMatches matches what a row shows, besides what the home list's
// filter matches.
func (m model) sidebarSessionMatches(ss session.Session, q string) bool {
	lq := strings.ToLower(q)
	return sessionMatches(ss, q) || strings.Contains(strings.ToLower(sessionLabel(ss)), lq) ||
		strings.Contains(strings.ToLower(m.sidebarSessionPlace(ss, false)), lq)
}

func (s sidebarSessionsComp) titleSuffix(c *ctx) string {
	var t string
	if s.workspace(c) != "" {
		t += "  workspace"
	}
	if s.query != "" {
		t += "  /" + s.query
	}
	return StyleDim.Render(t) + c.m.refreshTitle()
}

// index is the cursor's row: the selected row's, its section's header while
// its section is folded, or its last place, clamped, once it has left. With no
// selection yet, it is the first session's. It is never an open header.
func (s sidebarSessionsComp) index(l sidebarList) int {
	if s.sel == (sideRowKey{}) {
		return histFirstItem(l.rows)
	}
	item, group := -1, s.sel.group
	if s.sel.id != "" {
		item, group = slices.Index(l.ids, s.sel.id), ""
		if item >= 0 {
			group = l.titles[item]
		}
	}
	i := histRowOf(l.rows, item, group)
	if i < 0 {
		i = max(0, min(s.at, len(l.rows)-1))
	}
	return s.land(l, i, false)
}

// land is row i, or the row next to it when i is the header of an unfolded
// section, which the cursor skips. back moves up, unless i is the first row.
func (s sidebarSessionsComp) land(l sidebarList, i int, back bool) int {
	if i >= len(l.rows) || l.rows[i].kind != histHeader || !histOpen(l.rows[i].group, s.folded, s.query != "") {
		return i
	}
	if back && i > 0 {
		return i - 1
	}
	return i + 1
}

// moveTo puts the cursor on row i, as land places it.
func (s sidebarSessionsComp) moveTo(l sidebarList, i int, back bool) sidebarSessionsComp {
	if len(l.rows) == 0 {
		return s
	}
	i = s.land(l, i, back)
	s.sel, s.at = l.key(i), i
	return s
}

// follow puts the cursor on session id and unfolds its section, as the tree
// unfolds a row's parents. A filter or the workspace limit can still hide it.
func (s sidebarSessionsComp) follow(c *ctx, id string) sidebarSessionsComp {
	l := s.list(c)
	i := slices.Index(l.ids, id)
	if i < 0 {
		return s
	}
	if t := l.titles[i]; s.folded[t] {
		s.folded = withFold(s.folded, t, false)
		l = s.list(c)
	}
	return s.moveTo(l, histItemAt(l.rows, i), false)
}

// fold folds or unfolds the section of row i; folding moves the cursor to the
// section's header, and unfolding moves it off the header to the section's
// first session. A filter keeps every section open.
func (s sidebarSessionsComp) fold(c *ctx, l sidebarList, i int, fold bool) sidebarSessionsComp {
	if s.query != "" {
		c.setFlash("a filter shows every section")
		return s
	}
	s.folded, i = histFold(l.rows, i, s.folded, fold)
	return s.moveTo(s.list(c), i, false)
}

func (s sidebarSessionsComp) toggle(c *ctx, l sidebarList, i int) sidebarSessionsComp {
	if i >= len(l.rows) {
		return s
	}
	return s.fold(c, l, i, !s.folded[l.rows[i].group])
}

func (s sidebarSessionsComp) handleKey(c *ctx, msg tea.KeyPressMsg) (component, tea.Cmd, bool) {
	k, m := projectsKeys, c.m
	l, i, id, onSession := s.cursor(c)
	n := len(l.rows)
	if id := s.killID; id != "" {
		if msg.String() == "y" && !m.killReady(id) {
			return s, nil, true
		}
		s.killID = ""
		if msg.String() == "y" {
			return s, m.killCmd(id), true
		}
		return s, nil, true
	}
	if s.rename.on() {
		var cmd tea.Cmd
		var id, name string
		s.rename, cmd, id, name = s.rename.handleKey(msg)
		if name != "" {
			cmd = m.renameSessionCmd(id, name)
		}
		return s, cmd, true
	}
	if s.filter.on {
		var cmd tea.Cmd
		s.filter, cmd, s.query = s.filter.handleKey(msg)
		s.query = strings.TrimSpace(s.query)
		return s, cmd, true
	}
	switch {
	case m.matches(msg, k.Back) && s.query != "":
		s.query = ""
	case m.matches(msg, k.Back):
		c.focusOn(mainPane)
	case m.matches(msg, listKeys.Filter):
		var cmd tea.Cmd
		s.filter, cmd = s.filter.start(s.query)
		return s, cmd, true
	case m.matches(msg, k.Spawn):
		return s, m.newSessionCmd(), true
	case m.matches(msg, listKeys.WorkspaceOnly):
		ws := openWorkspace(c)
		switch {
		case s.wsOnly && ws != "":
			s.wsOnly = false
			c.setFlash("showing all sessions")
		case ws == "":
			c.setFlash("no open session in a workspace")
		default:
			s.wsOnly = true
			c.setFlash("showing the open session's workspace")
		}
	case m.matches(msg, k.Up):
		s = s.moveTo(l, cursorUp(i), true)
	case m.matches(msg, k.Down):
		s = s.moveTo(l, cursorDown(i, n), false)
	case m.matches(msg, k.Top):
		s = s.moveTo(l, 0, false)
	case m.matches(msg, k.Bottom):
		s = s.moveTo(l, cursorBottom(n), false)
	case m.matches(msg, k.HalfUp):
		s = s.moveTo(l, cursorBy(i, -s.pageStep(c), n), true)
	case m.matches(msg, k.HalfDown):
		s = s.moveTo(l, cursorBy(i, s.pageStep(c), n), false)
	case m.matches(msg, k.Left):
		s = s.fold(c, l, i, true)
	case m.matches(msg, k.Right):
		s = s.fold(c, l, i, false)
	case m.matches(msg, k.Enter):
		if onSession {
			c.openSession(id)
		} else {
			s = s.toggle(c, l, i)
		}
	case m.matches(msg, listKeys.Kill):
		if onSession {
			if refusal := killRefusal(m.sessions[id]); refusal != "" {
				c.setFlash(refusal)
			} else {
				s.killID = id
				return s, m.armKill(s.killID), true
			}
		}
	case m.matches(msg, listKeys.Rename):
		if onSession {
			ss := m.sessions[id]
			var cmd tea.Cmd
			s.rename, cmd = s.rename.start(ss.ID, ss.Name)
			return s, cmd, true
		}
	case m.matches(msg, k.Refresh):
		c.refreshSessions()
	default:
		return s, nil, false
	}
	return s, nil, true
}

// click selects a session, and also opens it if open is true. A click on a
// header folds or unfolds its section instead.
func (s sidebarSessionsComp) click(c *ctx, h hitTarget, open bool) (component, tea.Cmd) {
	l := s.list(c)
	if h.index >= len(l.rows) {
		return s, nil
	}
	r := l.rows[h.index]
	if r.kind == histHeader {
		return s.toggle(c, l, h.index), nil
	}
	s = s.moveTo(l, h.index, false)
	if open {
		c.openSession(l.ids[r.item])
	}
	return s, nil
}

func (s sidebarSessionsComp) wheel(c *ctx, d int) (component, tea.Cmd) {
	l := s.list(c)
	return s.moveTo(l, cursorBy(s.index(l), d, len(l.rows)), d < 0), nil
}

// view draws the list under the tab strip.
func (s sidebarSessionsComp) view(c *ctx, w, h int) string {
	m := c.m
	margin := strings.Repeat(" ", screenMargin)
	l := s.list(c)
	switch {
	case len(l.ids) == 0 && s.query != "":
		return margin + StyleDim.Render("no sessions match /"+s.query+" · "+m.keyTextOn(s.section(), projectsKeys.Back)+" clears")
	case len(l.ids) == 0 && s.workspace(c) != "":
		return margin + StyleDim.Render("no live sessions in this workspace · "+m.keyTextOn(s.section(), listKeys.WorkspaceOnly)+" shows all")
	case len(l.ids) == 0:
		return margin + StyleDim.Render("no live sessions")
	}
	focused := m.leftFocused()
	cur, showAgent := s.index(l), m.listedMultiAgent(l.ids)
	lines := itemLines{key: "sidebar-sessions"}
	for i, r := range l.rows {
		if r.kind == histItem {
			lines.add(i, m.sidebarSessionRow(m.sessions[l.ids[r.item]], i == cur, focused, showAgent, w))
			continue
		}
		if i > 0 {
			lines.text("")
		}
		// Folded, a header shows the activity of its section's live sessions.
		folded := !histOpen(r.group, s.folded, s.query != "")
		var badge string
		if folded {
			badge = m.sessionsBadge(l.members(r.group))
		}
		lines.addRow(i, leftRow(foldHeader("", r.group, folded, -1, badge, w), i == cur, focused, w), !folded)
	}
	return strings.Join(lines.window(c, cur, max(1, h)), "\n")
}

// listedMultiAgent reports whether the listed sessions run more than one agent kind.
func (m model) listedMultiAgent(ids []string) bool {
	seen := ""
	for _, id := range ids {
		a := m.sessions[id].Agent
		if a == "" || a == seen {
			continue
		}
		if seen != "" {
			return true
		}
		seen = a
	}
	return false
}

// sidebarSessionRow draws a session in two lines, each at most w cells wide
// after the screen margin: status, title and last activity time, then where
// it runs.
func (m model) sidebarSessionRow(s session.Session, sel, focused, showAgent bool, w int) string {
	glyph, gcolor := m.sessionMark(s)
	titleStyle := lipgloss.NewStyle()
	if s.Offline {
		titleStyle = StyleDim
	}
	if sel {
		titleStyle = titleStyle.Bold(true)
	}
	var when string
	if s.Summary != nil {
		when = relTime(s.Summary.LastActivity)
	}
	titleW := w - 2
	if when != "" && titleW-lipgloss.Width(when)-1 < 1 {
		when = ""
	}
	if when != "" {
		titleW -= lipgloss.Width(when) + 1
	}
	titleW = max(1, titleW)
	title := titleStyle.Render(cutText(sessionLabel(s), titleW))
	if when != "" {
		title = spaceBetween(title, StyleDim.Render(when), w-2)
	}
	top := fgStyle(gcolor).Render(glyph) + " " + title
	bottom := "  " + StyleDim.Render(cutText(m.sidebarSessionPlace(s, showAgent), max(1, w-2)))
	if sel {
		return selectedRow(top, focused, leftRowWidth(w)) + "\n" + selectedRow(bottom, focused, leftRowWidth(w))
	}
	margin := strings.Repeat(" ", screenMargin)
	return margin + top + "\n" + margin + bottom
}

// sidebarSessionPlace is where a session runs: its project and workspace (its
// repo when the tree lacks them), and its agent when several kinds run.
func (m model) sidebarSessionPlace(s session.Session, showAgent bool) string {
	var parts []string
	if p, w, ok := m.workspaceOf(s.WorkspaceID); ok {
		parts = append(parts, p.Name+" / "+filepath.Base(w.Dir))
	} else if s.Repo != "" {
		parts = append(parts, s.Repo)
	}
	if name, _ := agentLabel(s.Agent); showAgent && name != "" {
		parts = append(parts, name)
	}
	return strings.Join(parts, " · ")
}

func (s sidebarSessionsComp) hoverItem(c *ctx) (hoverItem, bool) {
	_, i, id, ok := s.cursor(c)
	if !ok {
		return hoverItem{}, false
	}
	ss := c.m.sessions[id]
	it := hoverItem{key: "session:" + ss.ID, index: i, title: sessionLabel(ss)}
	status := ss.StatusLabel
	if status == "" {
		status = string(ss.Status)
	}
	if ss.Offline {
		status += ", offline"
	}
	it.add("Status", status)
	name, _ := agentLabel(ss.Agent)
	it.add("Agent", name)
	if ss.Summary != nil {
		it.add("Task", ss.Summary.Task)
		it.add("Last activity", relTime(ss.Summary.LastActivity))
	}
	it.add("Dir", ss.Cwd)
	it.add("Branch", ss.Branch)
	it.add("Node", ss.NodeLabel)
	if ss.Tmux.PaneID != "" {
		it.add("Mux", strings.Join(slices.DeleteFunc([]string{ss.Tmux.SessionName, ss.Tmux.PaneID, string(ss.Tmux.Server)},
			func(p string) bool { return p == "" }), " · "))
	}
	it.add("ID", registry.SessionOutwardKey(ss))
	return it, true
}
