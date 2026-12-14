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
	if s := comp.(sidebarSessionsComp); !ok || s.sel != "n1:b" {
		t.Fatalf("j moves to the second session: ok=%v sel=%q", ok, s.sel)
	}
	comp, _, _ = comp.handleKey(c, keyMsg("G"))
	if s := comp.(sidebarSessionsComp); s.sel != "n1:c" {
		t.Fatalf("G moves to the last live session, got %q", s.sel)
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
	s := sidebarSessionsComp{sel: "n1:c", at: 2}
	// beta finishes and leaves Working; gamma moves up but stays selected.
	b := c.m.sessions["n1:b"]
	b.Status = session.StatusDead
	c.m.sessions["n1:b"] = b
	ids := sidebarSessionIDs(sidebarSessionGroups(c.m.sessions))
	if i := s.index(ids); ids[i] != "n1:c" {
		t.Fatalf("cursor on %q, want gamma", ids[i])
	}
	// gamma dies: the cursor keeps its place, clamped to the list.
	g := c.m.sessions["n1:c"]
	g.Status = session.StatusDead
	c.m.sessions["n1:c"] = g
	ids = sidebarSessionIDs(sidebarSessionGroups(c.m.sessions))
	if i := s.index(ids); i != len(ids)-1 {
		t.Fatalf("index = %d, want the last row %d", i, len(ids)-1)
	}
	if i := s.index(nil); i != 0 {
		t.Fatalf("empty list index = %d, want 0", i)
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
	comp, _ := sidebarSessionsComp{}.click(c, hitTarget{kind: hitRow, index: 1}, false)
	if s := comp.(sidebarSessionsComp); s.sel != "n1:b" || len(c.actions) != 0 {
		t.Fatalf("a click that does not open selects the row: sel=%q actions=%v", s.sel, actionKinds(c))
	}
	c = sidebarSessionsCtx()
	comp, _ = sidebarSessionsComp{}.click(c, hitTarget{kind: hitRow, index: 2}, true)
	if s := comp.(sidebarSessionsComp); s.sel != "n1:c" {
		t.Fatalf("a click that opens selects the row: sel=%q", s.sel)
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

func sidebarListed(m model) []string {
	return m.left.sessions.ids(&ctx{m: &m})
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
	if m.left.sessions.sel != "n1:c" {
		t.Fatalf("G selects gamma, got %q", m.left.sessions.sel)
	}
	m, _ = upd(typeKeys(m, "/be"), keyMsg("enter"))
	ids := sidebarListed(m)
	if i := m.left.sessions.index(ids); ids[i] != "n1:b" {
		t.Fatalf("cursor on %q, want the only match beta", ids[i])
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
	if got := m.left.sessions.sel; got != "n1:a" {
		t.Fatalf("k moved the cursor to %q, want alpha", got)
	}
	m, _ = upd(m, keyMsg("esc"))
	if m.focused != mainPane {
		t.Fatalf("esc focused %v, want the main pane", m.focused)
	}
	if got := sidebarListed(m)[m.left.sessions.index(sidebarListed(m))]; got != "n1:b" {
		t.Errorf("cursor on %q after leaving, want the open session", got)
	}
}

// Entering the sidebar also puts the cursor on the open session.
func TestSidebarSessionsCursorFollowsOpenSessionOnEnter(t *testing.T) {
	m := openLive(sidebarFilterModel(), "n1:b")
	m.left.sessions.sel = "n1:a"
	m.focusTree()
	if got := m.left.sessions.sel; got != "n1:b" {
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
	if got := sidebarListed(m)[m.left.sessions.index(sidebarListed(m))]; got != "n1:c" {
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
