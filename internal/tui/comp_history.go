package tui

import (
	"path/filepath"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/MunifTanjim/argus/internal/session"
)

// historyComp browses past sessions on disk: the project list, and a project's
// paginated session list. err is shared by both views. The cursors index the
// filtered rows; projCursor indexes projRows, sessCursor sessRows. ws or
// projectID scopes it to that workspace's or project's folders; neither is
// Home's History. all holds every folder, projects the scope's.
type historyComp struct {
	ws            string
	projectID     string
	all           []session.HistoryProject
	projects      []session.HistoryProject
	projCursor    int
	projQuery     string
	projFolded    map[string]bool // node groups folded in the projects view
	err           error
	inProject     bool                   // the sessions view of project, else the projects view
	project       session.HistoryProject // the project being drilled into
	sessions      []session.HistorySession
	sessCursor    int
	sessQuery     string
	sessFolded    map[string]bool // day groups folded in the sessions view
	sessKeep      string          // a refresh's cursor session, for the first page that reloads
	filter        filterPrompt
	hasMore       bool
	loading       bool
	pendingExport bool
	reopen        bool // a refresh left project's sessions: open them again once the folders list
}

func (h historyComp) section() string           { return "history" }
func (h historyComp) raw(*ctx) bool             { return h.pendingExport || h.filter.on }
func (h historyComp) spins(*ctx) bool           { return false }
func (h historyComp) fullScreen(*ctx) fullLevel { return notFull }
func (h historyComp) close(*ctx) tea.Cmd        { return nil }
func (h historyComp) layer() layer              { return baseLayer }
func (h historyComp) pageStep(c *ctx) int {
	return historyRowPageStep(c.m.paneRows() - 2)
}

// openHistory opens h as the History tab: Home's when h is zero, else the
// scope's.
func openHistory(c *ctx, h historyComp) tea.Cmd {
	c.replaceBase(h)
	return c.m.fetchHistProjects()
}

func (h historyComp) handleKey(c *ctx, msg tea.KeyPressMsg) (component, tea.Cmd, bool) {
	if h.filter.on {
		var cmd tea.Cmd
		var q string
		h.filter, cmd, q = h.filter.handleKey(msg)
		h = h.setQuery(strings.TrimSpace(q))
		return h, cmd, true
	}
	if h.inProject {
		return h.sessionsKey(c, msg)
	}
	return h.projectsKey(c, msg)
}

func (h historyComp) click(c *ctx, t hitTarget, focused bool) (component, tea.Cmd) {
	if t.kind == hitTab {
		return h, h.clickTab(c, t.index)
	}
	if t.kind == hitInfo {
		openHistProject(c, h.project)
		return h, nil
	}
	if h.inProject {
		rows := h.sessRows()
		switch {
		case t.index >= len(rows):
		case rows[t.index].kind == histHeader:
			h.sessCursor = t.index
			h = h.toggleSessFold()
		case focused && t.index == h.sessCursor:
			return h, h.openSession(c)
		default:
			h.sessCursor = t.index
		}
		return h, nil
	}
	rows := h.projRows()
	switch {
	case t.index >= len(rows):
	case rows[t.index].kind == histHeader:
		h.projCursor = t.index
		h = h.toggleProjFold()
	case focused && t.index == h.projCursor:
		h, cmd := h.openProject(c)
		return h, cmd
	default:
		h.projCursor = t.index
	}
	return h, nil
}

func (h historyComp) wheel(_ *ctx, d int) (component, tea.Cmd) {
	if h.inProject {
		h.sessCursor = cursorBy(h.sessCursor, d, len(h.sessRows()))
	} else {
		h.projCursor = cursorBy(h.projCursor, d, len(h.projRows()))
	}
	return h, nil
}

func (h historyComp) menu(*ctx) []binding {
	if _, ok := h.sessAt(); !h.inProject || !ok {
		return nil
	}
	return []binding{historySessionsKeys.Resume, transcriptKeys.Export}
}

func (h historyComp) projectsKey(c *ctx, msg tea.KeyPressMsg) (component, tea.Cmd, bool) {
	m, k, n := c.m, historyProjectsKeys, len(h.projRows())
	var cmd tea.Cmd
	switch {
	case m.matches(msg, k.Up):
		h.projCursor = cursorUp(h.projCursor)
	case m.matches(msg, k.Down):
		h.projCursor = cursorDown(h.projCursor, n)
	case m.matches(msg, k.Top):
		h.projCursor = 0
	case m.matches(msg, k.Bottom):
		h.projCursor = cursorBottom(n)
	case m.matches(msg, k.HalfUp):
		h.projCursor = max(0, h.projCursor-m.cardListPageStep())
	case m.matches(msg, k.HalfDown):
		h.projCursor = min(cursorBottom(n), h.projCursor+m.cardListPageStep())
	case m.matches(msg, k.PageUp):
		h.projCursor = cursorBy(h.projCursor, -2*m.cardListPageStep(), n)
	case m.matches(msg, k.PageDown):
		h.projCursor = cursorBy(h.projCursor, 2*m.cardListPageStep(), n)
	case m.matches(msg, k.Open):
		h, cmd = h.openProject(c)
	case m.matches(msg, historySessionsKeys.Info):
		if p, ok := h.projAt(); ok {
			openHistProject(c, p)
		}
	case m.matches(msg, k.Fold):
		h = h.foldProj(true)
	case m.matches(msg, k.Unfold):
		h = h.foldProj(false)
	case m.matches(msg, k.Refresh):
		h.all, h.projects, h.err = nil, nil, nil
		cmd = m.fetchHistProjects()
	case m.matches(msg, projectsKeys.Filter):
		h.filter, cmd = h.filter.start(h.projQuery)
	case m.matches(msg, k.Back) && h.projQuery != "":
		h = h.setQuery("")
	case m.matches(msg, k.Back):
		h.leave(c)
	case m.matches(msg, listKeys.TabPrev):
		cmd = h.stepTab(c, -1)
	case m.matches(msg, listKeys.TabNext):
		cmd = h.stepTab(c, 1)
	default:
		return h, nil, false
	}
	return h, cmd, true
}

// projAt is the project under the cursor; ok is false on a header or past
// the end.
func (h historyComp) projAt() (session.HistoryProject, bool) {
	rows := h.projRows()
	if h.projCursor >= len(rows) || rows[h.projCursor].kind != histItem {
		return session.HistoryProject{}, false
	}
	return h.shownProjects()[rows[h.projCursor].item], true
}

// openProject opens the project under the cursor; on a header it toggles the
// group's fold.
func (h historyComp) openProject(c *ctx) (historyComp, tea.Cmd) {
	p, ok := h.projAt()
	if !ok {
		if h.projCursor < len(h.projRows()) {
			h = h.toggleProjFold()
		}
		return h, nil
	}
	h.project, h.inProject = p, true
	h.sessions, h.sessCursor, h.sessQuery, h.hasMore = nil, 0, "", false
	h.sessFolded, h.sessKeep = nil, ""
	h.err, h.loading = nil, true
	return h, c.m.fetchHistSessions(p.NodeID, p.ProjectDir, 0)
}

func (h historyComp) sessionsKey(c *ctx, msg tea.KeyPressMsg) (component, tea.Cmd, bool) {
	c.setFlash("")
	if h.pendingExport {
		h.pendingExport = false
		if msg.String() == "y" {
			return h, h.export(c), true
		}
		return h, nil, true
	}
	m, k := c.m, historySessionsKeys
	n := len(h.sessRows())
	cur, onItem := h.sessAt()
	var cmd tea.Cmd
	switch {
	case m.matches(msg, k.Up):
		h.sessCursor = cursorUp(h.sessCursor)
	case m.matches(msg, k.Down):
		h.sessCursor = cursorDown(h.sessCursor, n)
	case m.matches(msg, k.Top):
		h.sessCursor = 0
	case m.matches(msg, k.Bottom):
		h.sessCursor = cursorBottom(n)
	case m.matches(msg, k.HalfUp):
		h.sessCursor = max(0, h.sessCursor-m.cardListPageStep())
	case m.matches(msg, k.HalfDown):
		h.sessCursor = min(cursorBottom(n), h.sessCursor+m.cardListPageStep())
	case m.matches(msg, k.PageUp):
		h.sessCursor = cursorBy(h.sessCursor, -2*m.cardListPageStep(), n)
	case m.matches(msg, k.PageDown):
		h.sessCursor = cursorBy(h.sessCursor, 2*m.cardListPageStep(), n)
	case m.matches(msg, k.Open) && !onItem:
		h = h.toggleSessFold()
	case m.matches(msg, k.Open):
		cmd = h.openSession(c)
	case m.matches(msg, historyProjectsKeys.Fold):
		h = h.foldSess(true)
	case m.matches(msg, historyProjectsKeys.Unfold):
		h = h.foldSess(false)
	case m.matches(msg, k.Resume):
		if onItem {
			cmd = historyResume(c, cur, h.project)
		}
	case m.matches(msg, k.Info):
		if onItem {
			openHistSession(c, cur, h.project)
		}
	case m.matches(msg, transcriptKeys.Export):
		if onItem {
			h.pendingExport = true
		}
	case m.matches(msg, k.More):
		if h.hasMore && !h.loading {
			h.loading = true
			cmd = m.fetchHistSessions(h.project.NodeID, h.project.ProjectDir, len(h.sessions))
		}
	case m.matches(msg, listKeys.Filter):
		h.filter, cmd = h.filter.start(h.sessQuery)
	case m.matches(msg, k.Back) && h.sessQuery != "":
		h = h.setQuery("")
	case m.matches(msg, k.Back) && h.ws != "" && len(h.projects) <= 1:
		h.leave(c)
	case h.scoped() && m.matches(msg, historyProjectsKeys.Refresh):
		// Back to the folder fetch: rescope opens the folder again if it
		// still lists.
		if s, ok := h.sessAt(); ok {
			h.sessKeep = s.SessionID
		}
		h.all, h.projects, h.sessions, h.err = nil, nil, nil, nil
		h.inProject, h.loading, h.reopen = false, false, true
		cmd = m.fetchHistProjects()
	case m.matches(msg, k.Back):
		h.inProject = false
	case h.scoped() && m.matches(msg, listKeys.TabPrev):
		cmd = h.stepTab(c, -1)
	case h.scoped() && m.matches(msg, listKeys.TabNext):
		cmd = h.stepTab(c, 1)
	default:
		return h, nil, false
	}
	return h, cmd, true
}

// openSession opens the cursor's transcript over the History tab; back from it
// returns here.
func (h historyComp) openSession(c *ctx) tea.Cmd {
	s, ok := h.sessAt()
	if !ok {
		return nil
	}
	t := newHistoryTranscript(h.project, s)
	c.open(t)
	return c.m.fetchHistTranscript(t.history.addr())
}

func (h historyComp) export(c *ctx) tea.Cmd {
	s, ok := h.sessAt()
	if !ok || s.TranscriptPath == "" {
		c.setFlash("export: no session open")
		return nil
	}
	c.setFlash("exporting…")
	return c.m.exportCmd(s.Agent, s.TranscriptPath, h.project.NodeID, historyExportMetadata(s, h.project))
}

func (h historyComp) update(c *ctx, msg tea.Msg) (component, tea.Cmd) {
	switch msg := msg.(type) {
	case histProjectsMsg:
		// A first load puts the cursor on the first project, not a header.
		fresh := h.all == nil && h.projCursor == 0
		h.all, h.err = groupProjectsByNode(msg.projects), msg.err
		if fresh {
			h.projects = c.m.scopeFolders(h, h.all)
			h.projCursor = histFirstItem(h.projRows())
		}
		return h.rescope(c)
	case projectsTreeMsg:
		// The tree names the scope's folders.
		if h.scoped() && h.all != nil {
			return h.rescope(c)
		}
	case histSessionsMsg:
		if msg.nodeID != h.project.NodeID || msg.projectDir != h.project.ProjectDir {
			break
		}
		// A later page asked for before a reopen or refresh does not follow
		// the sessions loaded now.
		if msg.offset > 0 && msg.offset != len(h.sessions) {
			break
		}
		h.loading = false
		if msg.err != nil {
			h.err = msg.err
			break
		}
		h.err = nil
		// The cursor stays on its session, or its header, as rows move.
		keepID, keepGroup := h.sessKeep, ""
		if s, ok := h.sessAt(); ok {
			keepID = s.SessionID
		} else if rows := h.sessRows(); h.sessCursor < len(rows) {
			keepGroup = rows[h.sessCursor].group
		}
		h.sessKeep = ""
		if msg.offset == 0 {
			h.sessions = msg.page.Items
		} else {
			h.sessions = append(h.sessions, msg.page.Items...)
		}
		h.hasMore = msg.page.HasMore
		h.sessCursor = h.sessRowOf(keepID, keepGroup)
	}
	return h, nil
}

// rescope picks the scope's folders from all. The open folder closes if it
// left the scope, and the folder a refresh left opens again if it is still in
// it.
func (h historyComp) rescope(c *ctx) (component, tea.Cmd) {
	h.projects = c.m.scopeFolders(h, h.all)
	if h.inProject && folderIndex(h.projects, h.project) < 0 {
		h.inProject, h.sessions, h.loading = false, nil, false
	}
	if n := len(h.projRows()); h.projCursor >= n {
		h.projCursor = max(0, n-1)
	}
	if h.reopen {
		h.reopen = false
		if i := folderIndex(h.shownProjects(), h.project); i >= 0 {
			if h.projFolded[h.project.NodeID] {
				h.projFolded = withFold(h.projFolded, h.project.NodeID, false)
			}
			h.projCursor = max(0, histItemAt(h.projRows(), i))
			// The same folder again: keep its folds and cursor session.
			folded, keep := h.sessFolded, h.sessKeep
			h, cmd := h.openProject(c)
			h.sessFolded, h.sessKeep = folded, keep
			return h, cmd
		}
	}
	// A workspace has one folder at most: its History is that folder's
	// sessions.
	if h.ws != "" && !h.inProject && len(h.projects) == 1 {
		return h.openProject(c)
	}
	return h, nil
}

func (h historyComp) view(c *ctx, w, ht int) string {
	if h.inProject {
		return h.sessionsView(c, w, ht)
	}
	return h.projectsView(c, w, ht)
}

func (h historyComp) footer(c *ctx) []binding {
	if !h.inProject {
		binds := []binding{listKeys.TabNext, historyProjectsKeys.Bottom}
		if h.projQuery == "" && slices.ContainsFunc(h.projRows(), func(r histRow) bool { return r.kind == histHeader }) {
			binds = append(binds, historyProjectsKeys.Fold)
		}
		return append(binds, projectsKeys.Filter,
			clearFilterKey(historyProjectsKeys.Back, h.projQuery != ""), historyProjectsKeys.Refresh, projectsKeys.Help)
	}
	var binds []binding
	if h.scoped() {
		binds = append(binds, listKeys.TabNext)
	}
	binds = append(binds, historySessionsKeys.Bottom)
	if h.sessQuery == "" && slices.ContainsFunc(h.sessRows(), func(r histRow) bool { return r.kind == histHeader }) {
		binds = append(binds, historyProjectsKeys.Fold)
	}
	binds = append(binds, historySessionsKeys.Resume, transcriptKeys.Export, listKeys.Filter,
		clearFilterKey(historySessionsKeys.Back, h.sessQuery != ""))
	if h.hasMore {
		binds = append(binds, historySessionsKeys.More)
	}
	if h.scoped() {
		binds = append(binds, historyProjectsKeys.Refresh)
	}
	return binds
}

func (h historyComp) footerPrompt(*ctx) string {
	if h.filter.on {
		return h.filter.view()
	}
	return exportPrompt(h.pendingExport)
}

func (h historyComp) query() string {
	if h.inProject {
		return h.sessQuery
	}
	return h.projQuery
}

// setQuery filters the open view and puts its cursor on the first row (the
// first project in the projects view).
func (h historyComp) setQuery(q string) historyComp {
	if h.inProject {
		if q != h.sessQuery {
			h.sessQuery = q
			h.sessCursor = histFirstItem(h.sessRows())
		}
		return h
	}
	if q != h.projQuery {
		h.projQuery = q
		h.projCursor = histFirstItem(h.projRows())
	}
	return h
}

// projGroups groups the shown projects by node, in list order; a lone node
// shows no header.
func (h historyComp) projGroups() []histGroup {
	var groups []histGroup
	for i, p := range h.shownProjects() {
		if n := len(groups); n == 0 || groups[n-1].key != p.NodeID {
			groups = append(groups, histGroup{key: p.NodeID, label: nodeDisplayLabel(p), hideHeader: true})
		}
		g := &groups[len(groups)-1]
		g.items = append(g.items, i)
	}
	return groups
}

func (h historyComp) projRows() []histRow {
	return histRows(h.projGroups(), h.projFolded, h.projQuery != "")
}

// foldProj folds or unfolds the group under the cursor; folding moves the
// cursor to the group's header. A filter keeps every group open.
func (h historyComp) foldProj(fold bool) historyComp {
	if h.projQuery != "" {
		return h
	}
	h.projFolded, h.projCursor = histFold(h.projRows(), h.projCursor, h.projFolded, fold)
	return h
}

func (h historyComp) sessRows() []histRow { return h.sessRowsOf(h.shownSessions()) }

// sessRowsOf is sessRows over shown, the shownSessions result.
func (h historyComp) sessRowsOf(shown []session.HistorySession) []histRow {
	return histRows(sessionGroups(shown, clockNow()), h.sessFolded, h.sessQuery != "")
}

// sessAt is the session under the cursor; ok is false on a header or past
// the end.
func (h historyComp) sessAt() (session.HistorySession, bool) {
	shown := h.shownSessions()
	rows := h.sessRowsOf(shown)
	if h.sessCursor >= len(rows) || rows[h.sessCursor].kind != histItem {
		return session.HistorySession{}, false
	}
	return shown[rows[h.sessCursor].item], true
}

// sessRowOf is the row of the shown session id, else of group's header, else
// the first session's.
func (h historyComp) sessRowOf(id, group string) int {
	shown := h.shownSessions()
	rows := h.sessRowsOf(shown)
	if id != "" {
		if i := slices.IndexFunc(shown, func(s session.HistorySession) bool { return s.SessionID == id }); i >= 0 {
			if r := histItemAt(rows, i); r >= 0 {
				return r
			}
		}
	}
	if group != "" {
		if r := histHeaderAt(rows, group); r >= 0 {
			return r
		}
	}
	return histFirstItem(rows)
}

// foldSess folds or unfolds the day under the cursor; folding moves the
// cursor to the day's header. A filter keeps every day open.
func (h historyComp) foldSess(fold bool) historyComp {
	if h.sessQuery != "" {
		return h
	}
	h.sessFolded, h.sessCursor = histFold(h.sessRows(), h.sessCursor, h.sessFolded, fold)
	return h
}

// toggleSessFold flips the fold of the day under the cursor.
func (h historyComp) toggleSessFold() historyComp {
	rows := h.sessRows()
	if h.sessCursor >= len(rows) {
		return h
	}
	return h.foldSess(!h.sessFolded[rows[h.sessCursor].group])
}

// toggleProjFold flips the fold of the group under the cursor.
func (h historyComp) toggleProjFold() historyComp {
	rows := h.projRows()
	if h.projCursor >= len(rows) {
		return h
	}
	return h.foldProj(!h.projFolded[rows[h.projCursor].group])
}

func (h historyComp) shownProjects() []session.HistoryProject {
	if h.projQuery == "" {
		return h.projects
	}
	var out []session.HistoryProject
	for _, p := range h.projects {
		if historyProjectMatches(p, h.projQuery) {
			out = append(out, p)
		}
	}
	return out
}

func (h historyComp) shownSessions() []session.HistorySession {
	if h.sessQuery == "" {
		return h.sessions
	}
	var out []session.HistorySession
	for _, s := range h.sessions {
		if historySessionMatches(s, h.sessQuery) {
			out = append(out, s)
		}
	}
	return out
}

func historyProjectMatches(p session.HistoryProject, q string) bool {
	return containsFold(q, p.Label, p.Cwd, nodeDisplayLabel(p))
}

func historySessionMatches(s session.HistorySession, q string) bool {
	agent, _ := agentLabel(s.Agent)
	return containsFold(q, s.Title, s.FirstMessage, agent, s.ModelName)
}

func containsFold(q string, fields ...string) bool {
	lq := strings.ToLower(q)
	for _, f := range fields {
		if strings.Contains(strings.ToLower(f), lq) {
			return true
		}
	}
	return false
}

// noMatchHint is the line a filtered view shows when its filter hides every row.
func (h historyComp) noMatchHint(c *ctx, what string, back binding) string {
	return dimStyle.Render("no " + what + " match /" + h.query() + " · " + c.m.keyTextOn(h.section(), back) + " clears")
}

func (h historyComp) filterTitle() string {
	if q := h.query(); q != "" {
		return dimStyle.Render("  /" + q)
	}
	return ""
}

func (h historyComp) projectsView(c *ctx, w, ht int) string {
	m := c.m
	cardW := historyWidth(w)
	title := h.title(c, cardW, w)
	backHint := m.keyTextOn(h.section(), historyProjectsKeys.Back) + " back"
	if h.err != nil {
		return centerBlock(title+"\n\n"+dimStyle.Render("error: "+h.err.Error())+"\n\n"+dimStyle.Render(backHint), cardW, w)
	}
	if h.all == nil {
		return centerBlock(title+"\n\n"+dimStyle.Render("loading projects…"), cardW, w)
	}
	if len(h.projects) == 0 {
		return centerBlock(title+"\n\n"+dimStyle.Render(h.emptyText())+"\n\n"+dimStyle.Render(backHint), cardW, w)
	}
	shown := h.shownProjects()
	if len(shown) == 0 {
		return centerBlock(title+"\n\n"+dimStyle.Render("No projects match."), cardW, w)
	}
	rows := h.projRows()
	filtering, focused := h.projQuery != "", c.m.mainFocused()
	blocks := make([]string, len(rows))
	for i, r := range rows {
		sel := i == h.projCursor
		if r.kind == histHeader {
			blocks[i] = historyHeaderRow(r, h.projFolded, filtering, sel, focused, cardW)
		} else {
			blocks[i] = historyProjectRow(shown[r.item], sel, focused, cardW)
		}
	}
	body := renderCardList(c.below(lipgloss.Height(title)+1), "history-projects", blocks, h.projCursor, historyListHeight(title, ht), true)
	return centerBlock(title+"\n\n"+body, cardW, w)
}

// title is the tabs and scope line, or the folder's name in Home's folder,
// which a click opens the folder's details from.
func (h historyComp) title(c *ctx, cardW, w int) string {
	if h.inProject && !h.scoped() {
		name := headerStyle.Render(h.project.Label) + dimStyle.Render("  "+shortenPath(h.project.Cwd))
		c.hitZone(uv.Rect(centerGutter(cardW, w), 0, lipgloss.Width(name), 1), hitTarget{kind: hitInfo})
		return name + h.filterTitle()
	}
	return h.tabsHeader(c, centerGutter(cardW, w)) + h.filterTitle() + "\n" + h.scopeLine(c)
}

// historyListHeight is the card list's height under title, in a view ht high.
func historyListHeight(title string, ht int) int { return max(1, ht-3-lipgloss.Height(title)) }

func (h historyComp) sessionsView(c *ctx, w, ht int) string {
	m := c.m
	cardW := historyWidth(w)
	title := h.title(c, cardW, w)
	backHint := m.keyTextOn(h.section(), historySessionsKeys.Back) + " back"
	if h.err != nil {
		return centerBlock(title+"\n\n"+dimStyle.Render("error: "+h.err.Error())+"\n\n"+dimStyle.Render(backHint), cardW, w)
	}
	if len(h.sessions) == 0 {
		msg := "loading sessions…"
		if !h.loading {
			msg = "no sessions in this project"
		}
		return centerBlock(title+"\n\n"+dimStyle.Render(msg)+"\n\n"+dimStyle.Render(backHint), cardW, w)
	}
	shown := h.shownSessions()
	if len(shown) == 0 {
		return centerBlock(title+"\n\n"+h.noMatchHint(c, "sessions", historySessionsKeys.Back), cardW, w)
	}
	showAgent := historyMultiAgent(h.sessions)
	rows := h.sessRowsOf(shown)
	filtering, focused := h.sessQuery != "", c.m.mainFocused()
	blocks := make([]string, len(rows))
	for i, r := range rows {
		sel := i == h.sessCursor
		if r.kind == histHeader {
			blocks[i] = historyHeaderRow(r, h.sessFolded, filtering, sel, focused, cardW)
		} else {
			blocks[i] = historySessionRow(shown[r.item], showAgent, sel, focused, cardW)
		}
	}
	body := renderCardList(c.below(lipgloss.Height(title)+1), "history-sessions", blocks, h.sessCursor, historyListHeight(title, ht), true)
	return centerBlock(title+"\n\n"+body, cardW, w)
}

func (m model) historyAt() int {
	for i := len(m.main) - 1; i >= 0; i-- {
		if _, ok := m.main[i].(historyComp); ok {
			return i
		}
	}
	return -1
}

func (m model) updateHistory(msg tea.Msg) (tea.Model, tea.Cmd) {
	i := m.historyAt()
	if i < 0 {
		return m, nil
	}
	c := &ctx{m: &m}
	comp, cmd := m.main[i].update(c, msg)
	m.main = m.main.replaceAt(i, comp)
	cmd = tea.Batch(cmd, m.apply(c))
	return m, cmd
}

func (h historyComp) commands(*ctx) []binding {
	if h.inProject {
		out := bindingsOf(historySessionsKeys, transcriptKeys.Export, listKeys.Filter, historyProjectsKeys.Fold, historyProjectsKeys.Unfold)
		if h.scoped() {
			out = append(out, listKeys.TabPrev, listKeys.TabNext, historyProjectsKeys.Refresh)
		}
		return out
	}
	return bindingsOf(historyProjectsKeys, historySessionsKeys.Info, listKeys.TabPrev, listKeys.TabNext, projectsKeys.Filter)
}

func (h historyComp) offers(*ctx) []binding {
	if h.inProject {
		return nil
	}
	return sectionOffers[h.section()].keys
}

// folderIndex is the index of folder p in ps, or -1.
func folderIndex(ps []session.HistoryProject, p session.HistoryProject) int {
	return slices.IndexFunc(ps, func(q session.HistoryProject) bool {
		return q.NodeID == p.NodeID && q.ProjectDir == p.ProjectDir
	})
}

func (h historyComp) scoped() bool { return h.ws != "" || h.projectID != "" }

// row is the tree row of h's scope, homeRowID for Home.
func (h historyComp) row() string {
	switch {
	case h.ws != "":
		return h.ws
	case h.projectID != "":
		return h.projectID
	}
	return homeRowID
}

// contextComp is the component that owns the pane's row context: the History
// that a past session's transcript was opened from, else the base component.
func (m model) contextComp() component {
	b := m.baseComp()
	if t, ok := b.(transcriptComp); ok && !t.live {
		if i := m.historyAt(); i >= 0 {
			return m.main[i]
		}
	}
	return b
}

// historyScopeDirs is the node and the cleaned workspace dirs of scoped
// History h.
func (m model) historyScopeDirs(h historyComp) (nodeID string, dirs map[string]bool) {
	dirs = map[string]bool{}
	if h.ws != "" {
		p, w, ok := m.workspaceOf(h.ws)
		if !ok {
			return "", dirs
		}
		dirs[filepath.Clean(w.Dir)] = true
		return p.NodeID, dirs
	}
	p, _ := m.findProject(h.projectID)
	for _, w := range p.Workspaces {
		dirs[filepath.Clean(w.Dir)] = true
	}
	return p.NodeID, dirs
}

// scopeFolders keeps the folders of all that are exactly a dir of h's scope,
// on its node. Home keeps all.
func (m model) scopeFolders(h historyComp, all []session.HistoryProject) []session.HistoryProject {
	if !h.scoped() {
		return all
	}
	nodeID, dirs := m.historyScopeDirs(h)
	var out []session.HistoryProject
	for _, p := range all {
		if p.NodeID == nodeID && dirs[filepath.Clean(p.Cwd)] {
			out = append(out, p)
		}
	}
	return out
}

// scopeLine names what the History on screen covers.
func (h historyComp) scopeLine(c *ctx) string {
	switch {
	case h.ws != "":
		p, w, ok := c.m.workspaceOf(h.ws)
		if !ok {
			return dimStyle.Render("workspace")
		}
		return dimStyle.Render("workspace · " + p.Name + " › " + filepath.Base(w.Dir) + "  " + w.Dir)
	case h.projectID != "":
		p, _ := c.m.findProject(h.projectID)
		if h.inProject {
			return dimStyle.Render("project · " + p.Name + " › " + filepath.Base(h.project.Cwd) + "  " + h.project.Cwd)
		}
		return dimStyle.Render("project · " + p.Name + "  " + projectDir(p))
	}
	if h.all == nil || h.err != nil {
		return dimStyle.Render("all projects")
	}
	return dimStyle.Render("all projects · " + plural(len(h.projects), "folder"))
}

func (h historyComp) workspace(*ctx) string { return h.ws }

func (h historyComp) paneHeader(c *ctx, w int) (string, int) {
	col := centerGutter(historyWidth(w), w)
	switch {
	case h.ws != "":
		if r, ok := c.m.wsRow(h.ws); ok {
			return c.m.wsHeader(r), col
		}
	case h.projectID != "":
		if r, ok := (summaryComp{kind: rowProject, id: h.projectID}).row(c); ok {
			return c.m.rowHeader(r), col
		}
	}
	return "", 0
}

func (h historyComp) tabsHeader(c *ctx, x int) string {
	if h.ws != "" {
		return c.m.wsTabsHeader(c, h.ws, wsTabHistory, x)
	}
	if h.projectID != "" {
		return c.m.projTabsHeader(c, projTabHistory, x)
	}
	c.m.hitHomeTabs(c, x)
	return c.m.homeTabs(tabHistory)
}

func (h historyComp) stepTab(c *ctx, d int) tea.Cmd {
	switch {
	case h.ws != "":
		return stepWsTab(c, h.ws, wsTabHistory, d)
	case h.projectID != "":
		return stepProjTab(c, h.projectID, projTabHistory, d)
	}
	return stepHomeTab(c, tabHistory, d)
}

func (h historyComp) clickTab(c *ctx, i int) tea.Cmd {
	switch {
	case h.ws != "":
		if wsTab(i) != wsTabHistory {
			return openWsTab(c, h.ws, wsTab(i))
		}
	case h.projectID != "":
		if projTab(i) != projTabHistory {
			return openProjTab(c, h.projectID, projTab(i))
		}
	case c.m.homeTabAt(i) != tabHistory:
		return switchHomeTab(c, c.m.homeTabAt(i))
	}
	return nil
}

// leave is back from the top of the History tab: to the scope's first tab.
func (h historyComp) leave(c *ctx) {
	switch {
	case h.ws != "":
		openWorkspaceSessions(c, h.ws)
	case h.projectID != "":
		openProjectSummary(c, h.projectID)
	default:
		c.replaceBase(c.m.homePane())
	}
}

func (h historyComp) emptyText() string {
	switch {
	case h.ws != "":
		return "no past sessions in this workspace"
	case h.projectID != "":
		return "no past sessions in this project"
	}
	return "No past sessions found."
}
