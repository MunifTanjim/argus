package tui

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/session"
)

func sidebarSessionsCtx() *ctx {
	m := projectsTestModel()
	m.width, m.height = 160, 30
	m.sessions = map[string]session.Session{
		"n1:a": {ID: "n1:a", Name: "alpha", WorkspaceID: "n1:w1", Status: session.StatusAwaitingInput},
		"n1:b": {ID: "n1:b", Name: "beta", WorkspaceID: "n1:w2", Status: session.StatusWorking},
		"n1:c": {ID: "n1:c", Name: "gamma", WorkspaceID: "n1:w1", Status: session.StatusIdle},
		"n1:d": {ID: "n1:d", Name: "delta", Status: session.StatusDead},
	}
	m.left.tab = leftSessions
	m = withFocus(m, leftSidebar)
	return &ctx{m: &m}
}

func TestSidebarSessionsKeys(t *testing.T) {
	c := sidebarSessionsCtx()
	var comp component = sidebarSessionsComp{}
	comp, _, ok := comp.handleKey(c, keyMsg("j"))
	if s := comp.(sidebarSessionsComp); !ok || selName(s.sel) != "n1:b" {
		t.Fatalf("j skips the open WORKING header to the second session: ok=%v sel=%q", ok, selName(s.sel))
	}
	comp, _, _ = comp.handleKey(c, keyMsg("k"))
	if s := comp.(sidebarSessionsComp); selName(s.sel) != "n1:a" {
		t.Fatalf("k skips the open WORKING header back to the first session: sel=%q", selName(s.sel))
	}
	comp, _, _ = comp.handleKey(c, keyMsg("G"))
	if s := comp.(sidebarSessionsComp); selName(s.sel) != "n1:c" {
		t.Fatalf("G moves to the last live session, got %q", selName(s.sel))
	}
	comp, _, _ = comp.handleKey(c, keyMsg("enter"))
	if len(c.actions) != 1 || c.actions[0].kind != actOpenSession || c.actions[0].id != "n1:c" {
		t.Fatalf("enter opens the session under the cursor: %v", actionKinds(c))
	}
	c.actions = nil
	if _, _, ok := comp.handleKey(c, keyMsg("esc")); !ok || len(c.actions) != 1 || c.actions[0].focus != mainPane {
		t.Errorf("esc focuses the main pane: %v", actionKinds(c))
	}
	if comp.section() != "sidebar-sessions" {
		t.Errorf("section = %q", comp.section())
	}
}

func TestSidebarSessionsCursorFollowsSession(t *testing.T) {
	c := sidebarSessionsCtx()
	s := sidebarSessionsComp{sel: sideRowKey{id: "n1:c"}, at: 4}
	// beta finishes and leaves Working; gamma moves up but stays selected.
	b := c.m.sessions["n1:b"]
	b.Status = session.StatusDead
	c.m.sessions["n1:b"] = b
	l := s.list(c)
	if i := s.index(l); l.key(i) != (sideRowKey{id: "n1:c"}) {
		t.Fatalf("cursor on %+v, want gamma", l.key(i))
	}
	// gamma dies: the cursor keeps its place, clamped to the list.
	g := c.m.sessions["n1:c"]
	g.Status = session.StatusDead
	c.m.sessions["n1:c"] = g
	l = s.list(c)
	if i := s.index(l); i != len(l.rows)-1 {
		t.Fatalf("index = %d, want the last row %d", i, len(l.rows)-1)
	}
	if i := s.index(sidebarList{}); i != 0 {
		t.Fatalf("empty list index = %d, want 0", i)
	}
}

// The node in context of the sessions list is the node of its cursor row,
// whether the selected session is listed, folded away, filtered out, or gone.
func TestSidebarSessionsContextNode(t *testing.T) {
	for name, tc := range map[string]struct {
		s    sidebarSessionsComp
		node string
	}{
		"listed":        {sidebarSessionsComp{sel: sideRowKey{id: "n2:e"}}, "n2"},
		"folded":        {sidebarSessionsComp{sel: sideRowKey{id: "n2:e"}, folded: map[string]bool{"IDLE": true}}, ""},
		"folded, find":  {sidebarSessionsComp{sel: sideRowKey{id: "n2:e"}, folded: map[string]bool{"IDLE": true}, query: "eps"}, "n2"},
		"filtered out":  {sidebarSessionsComp{sel: sideRowKey{id: "n2:e"}, at: 1, query: "alpha"}, "n1"},
		"gone":          {sidebarSessionsComp{sel: sideRowKey{id: "n3:x"}, at: 1}, "n1"},
		"folded header": {sidebarSessionsComp{sel: sideRowKey{group: "IDLE"}, folded: map[string]bool{"IDLE": true}}, ""},
	} {
		c := sidebarSessionsCtx()
		c.m.sessions["n2:e"] = session.Session{ID: "n2:e", Name: "epsilon", Status: session.StatusIdle}
		c.m.left.sessions = tc.s
		node, ok := c.m.contextNode()
		if node != tc.node || ok != (tc.node != "") {
			t.Errorf("%s: node %q, %v; want %q", name, node, ok, tc.node)
		}
	}
}

// A selected session that moves into a folded section puts the cursor on that
// section's header, not on the row that takes its old place.
func TestSidebarSessionsCursorFollowsSessionIntoFoldedSection(t *testing.T) {
	c := sidebarSessionsCtx()
	c.m.sessions["n1:e"] = session.Session{ID: "n1:e", Name: "epsilon", Status: session.StatusWorking}
	// Rows: WAITING, alpha, WORKING, beta, epsilon, IDLE; beta's place is row 3.
	s := sidebarSessionsComp{sel: sideRowKey{id: "n1:b"}, at: 3, folded: map[string]bool{"IDLE": true}}
	b := c.m.sessions["n1:b"]
	b.Status = session.StatusIdle
	c.m.sessions["n1:b"] = b
	l := s.list(c)
	if i := s.index(l); l.key(i) != (sideRowKey{group: "IDLE"}) {
		t.Fatalf("cursor on %+v, want the IDLE header", l.key(i))
	}
	s.folded = nil
	l = s.list(c)
	if i := s.index(l); l.key(i) != (sideRowKey{id: "n1:b"}) {
		t.Fatalf("unfolded, cursor on %+v, want beta", l.key(i))
	}
}

func TestSidebarSessionsView(t *testing.T) {
	c := sidebarSessionsCtx()
	out := sidebarSessionsComp{}.view(c, 34, 20)
	for _, want := range []string{"WAITING", "alpha", "WORKING", "beta", "IDLE", "gamma", "argus / repo", "argus / repo-feat"} {
		if !strings.Contains(out, want) {
			t.Errorf("view lacks %q:\n%s", want, out)
		}
	}
	for _, gone := range []string{"delta", "OFFLINE"} {
		if strings.Contains(out, gone) {
			t.Errorf("view shows %q:\n%s", gone, out)
		}
	}
	if strings.Index(out, "alpha") > strings.Index(out, "beta") || strings.Index(out, "beta") > strings.Index(out, "gamma") {
		t.Errorf("sections out of order:\n%s", out)
	}
	c.m.sessions = nil
	if out := (sidebarSessionsComp{}).view(c, 34, 20); !strings.Contains(out, "no live sessions") {
		t.Errorf("empty view = %q", out)
	}
}

func TestSidebarSessionsClick(t *testing.T) {
	c := sidebarSessionsCtx()
	// Rows: WAITING, alpha, WORKING, beta, IDLE, gamma.
	comp, _ := sidebarSessionsComp{}.click(c, hitTarget{kind: hitRow, index: 3}, false)
	if s := comp.(sidebarSessionsComp); selName(s.sel) != "n1:b" || len(c.actions) != 0 {
		t.Fatalf("a click that does not open selects the row: sel=%q actions=%v", selName(s.sel), actionKinds(c))
	}
	c = sidebarSessionsCtx()
	comp, _ = sidebarSessionsComp{}.click(c, hitTarget{kind: hitRow, index: 5}, true)
	if s := comp.(sidebarSessionsComp); selName(s.sel) != "n1:c" {
		t.Fatalf("a click that opens selects the row: sel=%q", selName(s.sel))
	}
	if len(c.actions) != 1 || c.actions[0].kind != actOpenSession || c.actions[0].id != "n1:c" {
		t.Fatalf("a click that opens opens the row: %v", actionKinds(c))
	}
}

func TestSidebarSessionsRowsTruncateByWidth(t *testing.T) {
	c := sidebarSessionsCtx()
	a := c.m.sessions["n1:a"]
	a.Name = "日本語のセッション名前がとても長い"
	c.m.sessions["n1:a"] = a
	const w = 14
	out := sidebarSessionsComp{}.view(c, w, 20)
	if !utf8.ValidString(out) {
		t.Fatalf("view is not valid UTF-8:\n%q", out)
	}
	for _, ln := range strings.Split(ansi.Strip(out), "\n") {
		if got := lipgloss.Width(ln); got > leftRowWidth(w) {
			t.Errorf("line %q is %d wide, want at most %d", ln, got, leftRowWidth(w))
		}
	}
}

func TestSidebarSessionsAgentSuffixCountsListedSessions(t *testing.T) {
	c := sidebarSessionsCtx()
	for id, s := range c.m.sessions {
		s.Agent = "claude"
		c.m.sessions[id] = s
	}
	d := c.m.sessions["n1:d"]
	d.Agent = "codex"
	c.m.sessions["n1:d"] = d
	if out := (sidebarSessionsComp{}).view(c, 40, 20); strings.Contains(out, "Claude") {
		t.Errorf("a dead session's agent must not trigger the suffix:\n%s", out)
	}
	b := c.m.sessions["n1:b"]
	b.Agent = "codex"
	c.m.sessions["n1:b"] = b
	out := (sidebarSessionsComp{}).view(c, 40, 20)
	if !strings.Contains(out, "Claude") || !strings.Contains(out, "Codex") {
		t.Errorf("listed sessions mix agents, the suffix should show:\n%s", out)
	}
}

func TestSidebarSessionsGolden(t *testing.T) {
	m := projectsTestModel()
	m.width, m.height = 160, 30
	m.sessions = map[string]session.Session{
		"n1:a": {ID: "n1:a", Name: "fix-login", Agent: "claude", WorkspaceID: "n1:w1", Status: session.StatusAwaitingInput},
		"n1:b": {ID: "n1:b", Name: "refactor-api", Agent: "codex", WorkspaceID: "n1:w2", Status: session.StatusWorking},
		"n1:c": {ID: "n1:c", Name: "write-docs", Agent: "claude", Repo: "notes", Status: session.StatusIdle},
		"n1:d": {ID: "n1:d", Name: "old-run", Agent: "claude", WorkspaceID: "n1:w1", Status: session.StatusDead},
		"n1:e": {ID: "n1:e", Name: "remote-job", Agent: "codex", WorkspaceID: "n1:w1", Status: session.StatusIdle, Offline: true},
	}
	m.order = []string{"n1:a", "n1:b", "n1:c", "n1:e"}
	m = openLive(m, "n1:a")
	m = withEntries(m, sampleEntries())
	m.left.tab = leftSessions
	m = withFocus(m, leftSidebar)
	assertGolden(t, "sidebar-sessions", m)
}

func sidebarFilterModel() model {
	m := projectsTestModel()
	m.width, m.height = 160, 30
	m.left.tab = leftSessions
	m.sessions = map[string]session.Session{
		"n1:a": {ID: "n1:a", Name: "alpha", WorkspaceID: "n1:w1", Status: session.StatusAwaitingInput},
		"n1:b": {ID: "n1:b", Name: "beta", WorkspaceID: "n1:w2", Status: session.StatusWorking},
		"n1:c": {ID: "n1:c", Name: "gamma", WorkspaceID: "n1:w1", Status: session.StatusIdle},
	}
	return m
}

// sidebarListed are the sessions the Sessions tab shows, folded ones left out.
func sidebarListed(m model) []string {
	l := m.left.sessions.list(&ctx{m: &m})
	var ids []string
	for _, r := range l.rows {
		if r.kind == histItem {
			ids = append(ids, l.ids[r.item])
		}
	}
	return ids
}

// selName names a cursor key: the session ID, or the header's section title.
func selName(k sideRowKey) string {
	if k.id != "" {
		return k.id
	}
	return k.group
}

// sidebarCursor names the row under the Sessions tab's cursor (see selName).
func sidebarCursor(m model) string {
	l := m.left.sessions.list(&ctx{m: &m})
	return selName(l.key(m.left.sessions.index(l)))
}

func TestSidebarSessionsFilter(t *testing.T) {
	m := sidebarFilterModel()
	m = typeKeys(m, "/")
	if !m.focusedComp().raw(&ctx{m: &m}) {
		t.Fatal("/ opens the filter prompt")
	}
	m = typeKeys(m, "ga")
	if got := sidebarListed(m); !slices.Equal(got, []string{"n1:c"}) {
		t.Fatalf("typing ga lists %v, want gamma", got)
	}
	m, _ = upd(m, keyMsg("enter"))
	if m.focusedComp().raw(&ctx{m: &m}) || m.left.sessions.query != "ga" {
		t.Fatalf("enter keeps the filter and closes the prompt: query=%q", m.left.sessions.query)
	}
	if m.sessionFilter != "" {
		t.Errorf("the home list's filter changed to %q", m.sessionFilter)
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "Projects  Sessions  /ga") {
		t.Errorf("the strip does not name the filter")
	}
	// Esc clears the filter before it leaves the sidebar.
	m, _ = upd(m, keyMsg("esc"))
	if m.left.sessions.query != "" || m.focused != leftSidebar {
		t.Fatalf("esc clears the filter first: query=%q focused=%v", m.left.sessions.query, m.focused)
	}
	m, _ = upd(m, keyMsg("esc"))
	if m.focused != mainPane {
		t.Fatalf("esc without a filter focuses the main pane, got %v", m.focused)
	}
}

func TestSidebarSessionsFilterPromptEscClears(t *testing.T) {
	m := typeKeys(sidebarFilterModel(), "/be")
	if got := sidebarListed(m); !slices.Equal(got, []string{"n1:b"}) {
		t.Fatalf("typing be lists %v", got)
	}
	m, _ = upd(m, keyMsg("esc"))
	if m.left.sessions.query != "" || len(sidebarListed(m)) != 3 {
		t.Fatalf("esc in the prompt clears it: query=%q", m.left.sessions.query)
	}
}

func TestSidebarSessionsFilterMatchesPlace(t *testing.T) {
	m, _ := upd(typeKeys(sidebarFilterModel(), "/repo-feat"), keyMsg("enter"))
	if got := sidebarListed(m); !slices.Equal(got, []string{"n1:b"}) {
		t.Fatalf("filtering by workspace lists %v, want beta", got)
	}
}

func TestSidebarSessionsFilterNoMatch(t *testing.T) {
	m, _ := upd(typeKeys(sidebarFilterModel(), "/zzz"), keyMsg("enter"))
	c := &ctx{m: &m}
	out := ansi.Strip(m.left.sessions.view(c, 34, 20))
	if !strings.Contains(out, "no sessions match /zzz") {
		t.Fatalf("no-match view = %q", out)
	}
}

func TestSidebarSessionsFilterClampsCursor(t *testing.T) {
	m := typeKeys(sidebarFilterModel(), "G")
	if selName(m.left.sessions.sel) != "n1:c" {
		t.Fatalf("G selects gamma, got %q", selName(m.left.sessions.sel))
	}
	m, _ = upd(typeKeys(m, "/be"), keyMsg("enter"))
	if got := sidebarCursor(m); got != "n1:b" {
		t.Fatalf("cursor on %q, want the only match beta", got)
	}
}

func TestSidebarSessionsRefresh(t *testing.T) {
	rc := &reconnectClient{}
	m := *sidebarSessionsCtx().m
	m.client = rc
	_, cmd := m.runKey(seqKey("gr"))
	runCmd(cmd)
	if n := rc.count(api.MethodSessionsRefresh); n != 1 {
		t.Errorf("gr: %d sessions.refresh calls, want 1", n)
	}
	m.reconnecting = true
	_, cmd = m.runKey(seqKey("gr"))
	runCmd(cmd)
	if n := rc.count(api.MethodSessionsRefresh); rc.reconnects != 1 || n != 1 {
		t.Errorf("gr while reconnecting: reconnects=%d refreshes=%d, want a reconnect and no call", rc.reconnects, n)
	}
}

func TestSidebarSessionsFooterOffersRefresh(t *testing.T) {
	c := sidebarSessionsCtx()
	if !slices.ContainsFunc(sidebarSessionsComp{}.footer(c), func(b binding) bool { return b.name == projectsKeys.Refresh.name }) {
		t.Error("the footer should offer refresh")
	}
}

// Rename and kill work on the session under the cursor, as on Home.
func TestSidebarSessionsRename(t *testing.T) {
	rc := &recordingClient{}
	m := *sidebarSessionsCtx().m
	m.client = rc
	m = typeKeys(m, "r")
	if s := m.left.sessions; s.rename.id != "n1:a" || s.rename.input.Value() != "alpha" {
		t.Fatalf("r opens the rename prefilled for alpha: id=%q value=%q", s.rename.id, s.rename.input.Value())
	}
	m = typeKeys(m, "2")
	m, cmd := upd(m, keyMsg("enter"))
	runCmd(cmd)
	ps := rc.paramsOf(api.MethodSessionRename)
	if len(ps) != 1 || ps[0].(api.SessionRenameParams) != (api.SessionRenameParams{SessionID: "n1:a", Name: "alpha2"}) {
		t.Fatalf("session.rename params = %+v", ps)
	}
	if m.left.sessions.rename.on() {
		t.Error("the prompt should close after enter")
	}
}

func TestSidebarSessionsKill(t *testing.T) {
	rc := &recordingClient{}
	m := *sidebarSessionsCtx().m
	m.client = rc
	a := m.sessions["n1:a"]
	a.Tmux.PaneID = "%1"
	m.sessions["n1:a"] = a
	m = countedKills(typeKeys(m, "dd"))
	if m.left.sessions.killID != "n1:a" {
		t.Fatalf("dd asks to kill alpha, killID = %q", m.left.sessions.killID)
	}
	if n := typeKeys(m, "n"); n.left.sessions.killID != "" {
		t.Error("any key but y should cancel")
	}
	m, cmd := typeKeysCmd(m, "y")
	if m.left.sessions.killID != "" || cmd == nil {
		t.Fatal("y should clear the prompt and kill")
	}
	cmd()
	if p := rc.params[len(rc.params)-1].(api.SessionRef); p.SessionID != "n1:a" {
		t.Errorf("kill sent for %q, want n1:a", p.SessionID)
	}
}

func TestSidebarSessionsKillRefusesUncontrollable(t *testing.T) {
	m := *sidebarSessionsCtx().m
	m = typeKeys(m, "dd")
	if m.left.sessions.killID != "" || m.flash == "" {
		t.Errorf("dd on a session without terminal control should refuse: killID=%q flash=%q", m.left.sessions.killID, m.flash)
	}
}

func TestSidebarSessionsWorkspaceOnly(t *testing.T) {
	m := sidebarFilterModel()
	m = withFocus(m, leftSidebar)
	m = typeKeys(m, "zw")
	if m.left.sessions.wsOnly || len(sidebarListed(m)) != 3 {
		t.Fatalf("zw without an open session changed the list: wsOnly=%v listed=%v", m.left.sessions.wsOnly, sidebarListed(m))
	}
	m = openLive(m, "n1:a")
	m = withFocus(m, leftSidebar)
	m = typeKeys(m, "zw")
	if got := sidebarListed(m); !slices.Equal(got, []string{"n1:a", "n1:c"}) {
		t.Fatalf("zw lists %v, want the open session's workspace", got)
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "Projects  Sessions  workspace") {
		t.Errorf("the strip does not name the workspace filter")
	}
	m = typeKeys(m, "/be")
	m, _ = upd(m, keyMsg("enter"))
	if got := sidebarListed(m); len(got) != 0 {
		t.Fatalf("the text filter looks outside the workspace: %v", got)
	}
	m, _ = upd(m, keyMsg("esc"))
	m = typeKeys(m, "zw")
	if m.left.sessions.wsOnly || len(sidebarListed(m)) != 3 {
		t.Fatalf("zw again lists every session: wsOnly=%v listed=%v", m.left.sessions.wsOnly, sidebarListed(m))
	}
}

// Leaving the sidebar puts the cursor back on the open session, as the
// project tree does.
func TestSidebarSessionsCursorReturnsToOpenSession(t *testing.T) {
	m := openLive(sidebarFilterModel(), "n1:b")
	m = withFocus(m, leftSidebar)
	m = typeKeys(m, "k")
	if got := selName(m.left.sessions.sel); got != "n1:a" {
		t.Fatalf("k moved the cursor to %q, want alpha", got)
	}
	m, _ = upd(m, keyMsg("esc"))
	if m.focused != mainPane {
		t.Fatalf("esc focused %v, want the main pane", m.focused)
	}
	if got := sidebarCursor(m); got != "n1:b" {
		t.Errorf("cursor on %q after leaving, want the open session", got)
	}
}

// Entering the sidebar also puts the cursor on the open session.
func TestSidebarSessionsCursorFollowsOpenSessionOnEnter(t *testing.T) {
	m := openLive(sidebarFilterModel(), "n1:b")
	m.left.sessions.sel = sideRowKey{id: "n1:a"}
	m.focusTree()
	if got := selName(m.left.sessions.sel); got != "n1:b" {
		t.Errorf("cursor on %q after entering, want the open session", got)
	}
}

// An open session the text filter hides leaves the cursor on the listed one.
func TestSidebarSessionsCursorStaysWhenOpenSessionIsHidden(t *testing.T) {
	m := openLive(sidebarFilterModel(), "n1:b")
	m = withFocus(m, leftSidebar)
	m = typeKeys(m, "/ga")
	m, _ = upd(m, keyMsg("enter"))
	m.focused = mainPane
	m = m.leaveTree(leftSidebar)
	if got := sidebarCursor(m); got != "n1:c" {
		t.Errorf("cursor on %q after leaving, want it kept on gamma", got)
	}
}

// s in the Sessions tab opens an untargeted spawn; esc returns to the tab.
func TestSidebarSessionsSpawn(t *testing.T) {
	m := projectsTestModel()
	m.width, m.height = 160, 30
	m.left.tab = leftSessions
	m.client = &spawnPickClient{projects: []session.HistoryProject{{Label: "p", Cwd: "/p"}}}
	m = withFocus(m, leftSidebar)
	n := len(m.main)
	m, cmd := upd(m, keyMsg("s"))
	m = runSpawnReplies(m, cmd)
	assertSpawnOpen(t, "s in the Sessions tab", m, n)
	m = pressKeys(m, keyMsg("esc"))
	assertSpawnClosed(t, "esc", m, n, leftSidebar)
	if m.left.tab != leftSessions {
		t.Errorf("esc: tab %v, want the Sessions tab", m.left.tab)
	}
}

// h folds the cursor's section and moves the cursor to its header; l, enter
// and a header click unfold it again and move the cursor to its first session.
func TestSidebarSessionsFold(t *testing.T) {
	m := withFocus(sidebarFilterModel(), leftSidebar)
	m = typeKeys(m, "j") // beta, under WORKING
	m = typeKeys(m, "h")
	if got := sidebarListed(m); !slices.Equal(got, []string{"n1:a", "n1:c"}) {
		t.Fatalf("h lists %v, want WORKING folded", got)
	}
	if got := selName(m.left.sessions.sel); got != "WORKING" {
		t.Fatalf("h moved the cursor to %q, want the WORKING header", got)
	}
	lines := strings.Split(ansi.Strip(m.left.sessions.view(&ctx{m: &m}, 34, 20)), "\n")
	head := strings.Fields(strings.TrimPrefix(lines[sidebarLineWith(t, lines, "WORKING")], GlyphAccentBarFocused))
	if !slices.Equal(head, []string{"WORKING", "1", collapseGlyph(true)}) || slices.ContainsFunc(lines, func(l string) bool { return strings.Contains(l, "beta") }) {
		t.Fatalf("a folded section shows its header with its activity:\n%s", strings.Join(lines, "\n"))
	}
	m = typeKeys(m, "l")
	if got := sidebarListed(m); len(got) != 3 {
		t.Fatalf("l lists %v, want every session", got)
	}
	if got := selName(m.left.sessions.sel); got != "n1:b" {
		t.Fatalf("l moved the cursor to %q, want beta", got)
	}
	m = typeKeys(m, "zc")
	m, _ = upd(m, keyMsg("enter"))
	if got := sidebarListed(m); len(got) != 3 || m.liveSessionID() != "" || selName(m.left.sessions.sel) != "n1:b" {
		t.Fatalf("enter on a folded header unfolds it, opens nothing and moves to beta: listed=%v live=%q sel=%q",
			got, m.liveSessionID(), selName(m.left.sessions.sel))
	}
	m = typeKeys(m, "h")
	c := &ctx{m: &m}
	comp, _ := m.left.sessions.click(c, hitTarget{kind: hitRow, index: 2}, true)
	m.left.sessions = comp.(sidebarSessionsComp)
	if got := sidebarListed(m); len(got) != 3 || len(c.actions) != 0 || selName(m.left.sessions.sel) != "n1:b" {
		t.Fatalf("a header click unfolds, opens nothing and moves to beta: listed=%v actions=%v sel=%q",
			got, actionKinds(c), selName(m.left.sessions.sel))
	}
	comp, _ = m.left.sessions.click(c, hitTarget{kind: hitRow, index: 2}, true)
	m.left.sessions = comp.(sidebarSessionsComp)
	if got := sidebarListed(m); len(got) != 2 || selName(m.left.sessions.sel) != "WORKING" {
		t.Fatalf("a click on an open header folds it and selects it: listed=%v sel=%q", got, selName(m.left.sessions.sel))
	}
}

// Kill, rename and hover act on sessions only, not on a header.
func TestSidebarSessionsHeaderHasNoSessionActions(t *testing.T) {
	c := sidebarSessionsCtx()
	s := sidebarSessionsComp{sel: sideRowKey{group: "WAITING"}, folded: map[string]bool{"WAITING": true}}
	if menu := s.menu(c); menu != nil {
		t.Errorf("menu on a header = %v, want none", menu)
	}
	if _, ok := s.hoverItem(c); ok {
		t.Error("a header has no hover")
	}
	comp, _, _ := s.handleKey(c, keyMsg("r"))
	if comp.(sidebarSessionsComp).rename.on() {
		t.Error("r on a header opens a rename")
	}
}

// A filter shows every section open and does not fold; clearing it brings
// the folds back.
func TestSidebarSessionsFilterShowsFolded(t *testing.T) {
	m := withFocus(sidebarFilterModel(), leftSidebar)
	m = typeKeys(m, "h") // folds WAITING
	if got := sidebarListed(m); slices.Contains(got, "n1:a") {
		t.Fatalf("h did not fold WAITING: %v", got)
	}
	m, _ = upd(typeKeys(m, "/al"), keyMsg("enter"))
	if got := sidebarListed(m); !slices.Equal(got, []string{"n1:a"}) {
		t.Fatalf("the filter lists %v, want alpha from the folded section", got)
	}
	m = typeKeys(m, "h")
	if got := sidebarListed(m); !slices.Equal(got, []string{"n1:a"}) || m.flash == "" {
		t.Fatalf("h under a filter folded: listed=%v flash=%q", got, m.flash)
	}
	m, _ = upd(m, keyMsg("esc"))
	if got := sidebarListed(m); slices.Contains(got, "n1:a") {
		t.Fatalf("clearing the filter lists %v, want WAITING folded again", got)
	}
}

// A session's view that takes focus unfolds the session's section in the
// Sessions tab and puts the cursor on it.
func TestSidebarSessionsRevealFocusedSession(t *testing.T) {
	m := openLive(sidebarFilterModel(), "n1:b")
	m = withFocus(m, leftSidebar)
	m = typeKeys(m, "j") // the WORKING header
	m = typeKeys(m, "h")
	if slices.Contains(sidebarListed(m), "n1:b") {
		t.Fatalf("h did not fold WORKING: %v", sidebarListed(m))
	}
	m, _ = upd(m, keyMsg("esc"))
	if m.focused != mainPane {
		t.Fatalf("esc focused %v, want the main pane", m.focused)
	}
	if !slices.Contains(sidebarListed(m), "n1:b") || selName(m.left.sessions.sel) != "n1:b" {
		t.Fatalf("focusing the transcript: listed=%v sel=%q, want beta shown and selected", sidebarListed(m), selName(m.left.sessions.sel))
	}

	// Opening a session while the main pane has focus reveals it too.
	prev := sidebarFilterModel()
	prev.left.sessions.folded = map[string]bool{"WORKING": true, "IDLE": true}
	next := openLive(prev, "n1:b").followFocused(prev)
	if got := next.left.sessions; selName(got.sel) != "n1:b" || got.folded["WORKING"] || !got.folded["IDLE"] {
		t.Fatalf("opening beta: sel=%q folded=%v, want WORKING open, IDLE still folded", selName(got.sel), got.folded)
	}
	// Focus that stays on the same session changes nothing.
	next.left.sessions.folded = map[string]bool{"WORKING": true}
	if again := next.followFocused(next); !again.left.sessions.folded["WORKING"] {
		t.Error("focus that did not move unfolded WORKING")
	}
	// The Projects tab leaves the Sessions tab's folds alone.
	prev.left.tab = leftProjects
	if next := openLive(prev, "n1:b").followFocused(prev); !next.left.sessions.folded["WORKING"] {
		t.Error("the Projects tab is shown, but WORKING unfolded")
	}
}

// A session's live screen counts as its view: when it shows, the session's
// section unfolds and the cursor moves to it.
func TestSidebarSessionsRevealLiveScreen(t *testing.T) {
	var title string
	edit := func(m *model) {
		m.width = 160
		m.left.tab = leftSessions
		sec, _ := sidebarSectionOf(m.sessions["n1:s1"])
		title = sidebarSectionTitles[sec]
		m.left.sessions.folded = map[string]bool{title: true}
	}
	prev := homeTestModel()
	edit(&prev)
	next := liveScreenModelWith(edit).followFocused(prev)
	if got := next.left.sessions; selName(got.sel) != "n1:s1" || got.folded[title] {
		t.Fatalf("the screen shows: sel=%q folded=%v, want n1:s1 selected and unfolded", selName(got.sel), got.folded)
	}
}

// Showing the Sessions tab puts the cursor on the open session and unfolds
// its section, each time.
func TestSidebarSessionsTabFollowsOpenSession(t *testing.T) {
	m := openLive(sidebarFilterModel(), "n1:c")
	m.left.tab = leftProjects
	m.focused = leftSidebar
	m = typeKeys(m, "gt")
	if m.left.tab != leftSessions || selName(m.left.sessions.sel) != "n1:c" {
		t.Fatalf("first gt: tab=%v sel=%q, want Sessions on gamma", m.left.tab, selName(m.left.sessions.sel))
	}
	m = typeKeys(m, "h") // folds IDLE, gamma's section
	m = typeKeys(m, "gT")
	m = typeKeys(m, "gt")
	if got := selName(m.left.sessions.sel); got != "n1:c" || m.left.sessions.folded["IDLE"] {
		t.Errorf("second gt: sel=%q folded=%v, want gamma selected, IDLE unfolded", got, m.left.sessions.folded)
	}

	// The screen over Home names the open session too.
	s := liveScreenModelWith(func(m *model) { m.width = 160 })
	s.focused = leftSidebar
	s.left = s.left.setTab(&ctx{m: &s}, leftSessions)
	if got := selName(s.left.sessions.sel); got != "n1:s1" {
		t.Errorf("first Sessions tab over the screen: sel=%q, want n1:s1", got)
	}
}

// gg and C-u scroll a section's open header back into view, though the
// cursor skips it.
func TestSidebarSessionsTopShowsOpenHeader(t *testing.T) {
	m := withFocus(sidebarFilterModel(), leftSidebar)
	view := func() string { return ansi.Strip(m.left.sessions.view(&ctx{m: &m}, 34, 4)) }
	view()
	m = typeKeys(m, "G")
	if out := view(); strings.Contains(out, "WAITING") {
		t.Fatalf("G leaves the WAITING header in view:\n%s", out)
	}
	m = typeKeys(m, "gg")
	if got := selName(m.left.sessions.sel); got != "n1:a" {
		t.Fatalf("gg moved the cursor to %q, want alpha", got)
	}
	if out := view(); !strings.Contains(out, "WAITING") || !strings.Contains(out, "alpha") {
		t.Fatalf("gg does not show the WAITING header above alpha:\n%s", out)
	}
	m = typeKeys(m, "G")
	view()
	for _, want := range []struct{ id, header, name string }{{"n1:b", "WORKING", "beta"}, {"n1:a", "WAITING", "alpha"}} {
		m, _ = upd(m, ctrlKey('u'))
		if got := selName(m.left.sessions.sel); got != want.id {
			t.Fatalf("C-u moved the cursor to %q, want %s", got, want.name)
		}
		if out := view(); !strings.Contains(out, want.header) || !strings.Contains(out, want.name) {
			t.Fatalf("C-u does not show the %s header above %s:\n%s", want.header, want.name, out)
		}
	}
}
