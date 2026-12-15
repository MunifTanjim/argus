package tui

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
)

// singleModel is a single-session TUI on s1, wide enough for both sidebars.
func singleModel() model {
	m := sessionModel(nil)
	m.single = "s1"
	m.width, m.height = 160, 30
	m.left.hidden, m.right.hidden = false, false
	return m
}

func TestSingleHidesSidebars(t *testing.T) {
	m := singleModel()
	if m.sidebarVisible() || m.filesVisible() {
		t.Fatal("single mode must hide both sidebars")
	}
	if l := m.layout(); l.left != 0 || l.right != 0 {
		t.Fatalf("layout = %+v, want no sidebars", l)
	}
}

func TestSingleIgnoresSidebarToggles(t *testing.T) {
	m := singleModel()
	for _, tok := range []string{"<Leader>o", "<Leader>e"} {
		m, _ = pressDefault(t, m, tok)
		if m.focused != mainPane || m.sidebarVisible() || m.filesVisible() {
			t.Fatalf("%s: focused=%v, want the main pane and no sidebars", tok, m.focused)
		}
	}
	cmds := m.focusCommands()
	for _, b := range []binding{projectsKeys.ToggleSidebar, projectsKeys.ToggleFiles} {
		if offersKey(cmds, b) {
			t.Errorf("single mode offers %s", b.name)
		}
	}
}

func TestSingleBackQuits(t *testing.T) {
	m := singleModel()
	_, cmd := upd(m, keyMsg("esc"))
	if !quits(cmd) {
		t.Fatal("back on the session should quit")
	}
}

func TestSingleBackInDetailDoesNotQuit(t *testing.T) {
	m := withTr(singleModel(), func(t *transcriptComp) { t.historyView = histDetail })
	m, cmd := upd(m, keyMsg("esc"))
	if quits(cmd) {
		t.Fatal("back in the detail view should close it, not quit")
	}
	if tr, _ := m.baseComp().(transcriptComp); tr.historyView == histDetail {
		t.Fatal("back should leave the detail view")
	}
}

func TestSingleDropsNavigationActions(t *testing.T) {
	cases := map[string]func(c *ctx){
		"home":         func(c *ctx) { c.home() },
		"openRow":      func(c *ctx) { c.openRow("x") },
		"goToRow":      func(c *ctx) { c.goToRow("x") },
		"openSession":  func(c *ctx) { c.openSession("s2") },
		"leaveSession": func(c *ctx) { c.leaveSession("") },
		"focusTree":    func(c *ctx) { c.focusTree() },
	}
	for name, act := range cases {
		m := singleModel()
		m.sessions["s2"] = session.Session{ID: "s2"}
		c := &ctx{m: &m}
		act(c)
		m.apply(c)
		if viewOf(m) != viewSession || m.liveSessionID() != "s1" || m.focused == leftSidebar {
			t.Errorf("%s: view=%v live=%q focused=%v, want s1's session view", name, viewOf(m), m.liveSessionID(), m.focused)
		}
	}
}

func TestSingleAllowsReopeningItsSession(t *testing.T) {
	m := singleModel()
	c := &ctx{m: &m}
	c.openSession("s1")
	m.apply(c)
	if viewOf(m) != viewSession || m.liveSessionID() != "s1" {
		t.Fatalf("view=%v live=%q, want s1's session view", viewOf(m), m.liveSessionID())
	}
}

func TestSingleKeepsViewWhenSessionRemoved(t *testing.T) {
	m := singleModel()
	params, _ := json.Marshal(registry.Event{Type: registry.EventRemoved, Session: session.Session{ID: "s1"}})
	m, _ = upd(m, notificationMsg(api.Notification{Method: api.MethodSessionEvent, Params: params}))
	if viewOf(m) != viewSession || m.liveSessionID() != "s1" {
		t.Fatalf("view=%v live=%q, want s1's session view", viewOf(m), m.liveSessionID())
	}
}

func TestSingleHidesWorkspaceKey(t *testing.T) {
	m := singleModel()
	s := m.sessions["s1"]
	s.WorkspaceID = "w1"
	m.sessions["s1"] = s
	if offersKey(m.focusedComp().commands(&ctx{m: &m}), sessionKeys.Workspace) {
		t.Fatal("single mode offers the workspace key")
	}
	c := &ctx{m: &m}
	openSessionWorkspace(c)
	if len(c.actions) > 0 {
		m.apply(c)
	}
	if viewOf(m) != viewSession {
		t.Fatalf("view=%v, want the session view", viewOf(m))
	}
}

func TestSingleHidesChangesChip(t *testing.T) {
	m := chipModel(2, nil, nil)
	m.single = "s1"
	for _, c := range m.sessionChips() {
		if c.kind == chipChanges {
			t.Fatalf("single mode cannot open the workspace, so it should not show %q", c.label)
		}
	}
}

func TestSinglePaletteOnlyCommands(t *testing.T) {
	modes := paletteModes(true)
	if len(modes) != 1 {
		t.Fatalf("modes = %+v, want one mode", modes)
	}
	for _, typed := range []string{"quit", ">quit"} {
		if i, q := modeFor(modes, typed); i != 0 || q != "quit" {
			t.Errorf("modeFor(%q) = %d %q, want 0 \"quit\"", typed, i, q)
		}
	}
	if _, ok := modes[0].sources[0].(commandsSource); !ok {
		t.Fatal("want commandsSource")
	}
	if len(paletteModes(false)) != 2 {
		t.Fatal("the normal palette keeps both modes")
	}
}

func TestSingleHidesSettingsAndUpgradeKeys(t *testing.T) {
	m := singleModel()
	cmds := m.focusCommands()
	for _, b := range []binding{settingsKeys.Open, upgradeKeys.Node, upgradeKeys.Gateway} {
		if slices.ContainsFunc(cmds, func(o binding) bool { return o.name == b.name }) {
			t.Errorf("single mode offers %s", b.name)
		}
	}
}
