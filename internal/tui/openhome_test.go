package tui

import (
	"slices"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/MunifTanjim/argus/internal/session"
)

const bindHome = `argus.bind("space>h", "client.home.open")`

func leaderH() []tea.KeyPressMsg { return []tea.KeyPressMsg{keyMsg("space"), keyMsg("h")} }

// onWorkspace shows the workspace n1:w1 with focus on the given pane.
func onWorkspace(focus container) model {
	return withFocus(selectRow(projectsTestModel(), "n1:w1"), focus)
}

// assertHomeList checks that m shows Home's session list with the main pane
// focused and the tree cursor on the Home row.
func assertHomeList(t *testing.T, m model, from string) {
	t.Helper()
	if _, ok := m.baseComp().(homeComp); !ok || len(m.main) != 1 {
		t.Errorf("from %s: view %v with %d main views, want only the Home session list", from, viewOf(m), len(m.main))
	}
	if m.focused != mainPane {
		t.Errorf("from %s: focus = %v, want the main pane", from, m.focused)
	}
	if !m.onHomeRow() {
		t.Errorf("from %s: tree cursor = %d, want the Home row", from, m.left.tree.cursor)
	}
}

func TestOpenHomeKeyFromAWorkspace(t *testing.T) {
	for _, focus := range []container{mainPane, leftSidebar} {
		m := onWorkspace(focus)
		if _, ok := m.baseComp().(workspaceComp); !ok {
			t.Fatalf("setup: view %v, want a workspace", viewOf(m))
		}
		assertHomeList(t, pressKeys(withLua(t, m, bindHome), leaderH()...), "a workspace")
	}
}

func TestOpenHomeKeyFromAHomeSessionShowsTheList(t *testing.T) {
	m := homeTestModel()
	m.sessions["n1:s9"] = session.Session{ID: "n1:s9", Repo: "loose"} // no workspace: under Home
	m = openLive(withLua(t, m, bindHome), "n1:s9")
	if m.liveSessionID() != "n1:s9" {
		t.Fatalf("setup: live session = %q", m.liveSessionID())
	}
	m = pressKeys(m, leaderH()...)
	assertHomeList(t, m, "a Home session")
	if m.liveSessionID() != "" {
		t.Errorf("the session %q stays open", m.liveSessionID())
	}
	if m.memory.home.view != homeSessions {
		t.Errorf("Home remembers view %v, want its session list", m.memory.home.view)
	}
}

func TestOpenHomeKeyFromAnotherHomeTabShowsTheList(t *testing.T) {
	for _, v := range []shownView{viewHistoryProjects, viewLogs, viewTerminals} {
		m := withLua(t, withView(homeTestModel(), v), bindHome)
		assertHomeList(t, pressKeys(m, leaderH()...), "another Home tab")
	}
}

func TestOpenHomeHasNoDefaultKey(t *testing.T) {
	m := onWorkspace(mainPane)
	m = pressKeys(m, leaderH()...)
	if _, ok := m.baseComp().(workspaceComp); !ok {
		t.Errorf("<Space>h without init.lua left the workspace for %v", viewOf(m))
	}
}

func TestOpenHomeCommand(t *testing.T) {
	m := onWorkspace(mainPane)
	if !slices.ContainsFunc(m.commandSet(), func(b binding) bool { return b.name == "open home" }) {
		t.Fatal("the command line does not offer open home")
	}
	m, _ = upd(m, cmdMsg("open home"))
	assertHomeList(t, m, ":open home")
}

func TestOpenHomeKeymapMapping(t *testing.T) {
	m := onWorkspace(mainPane)
	m = withKeymap(m, map[string]map[string]string{"global": {"<C-g>": ":open home<CR>"}})
	assertHomeList(t, pressKeys(m, ctrlKey('g')), "a keymap mapping")
}

func TestInvokeOpenHomeReportsChange(t *testing.T) {
	m := onWorkspace(mainPane)
	m, ok, err := invokeOK(m, "client.home.open")
	if err != nil || !ok {
		t.Fatalf("from a workspace: ok = %v, err = %v; want ok", ok, err)
	}
	assertHomeList(t, m, "argus.invoke")
	if _, ok, err = invokeOK(m, "client.home.open"); err != nil || ok {
		t.Errorf("on the Home list: ok = %v, err = %v; want not ok", ok, err)
	}
}

func TestInvokeOpenHomeFromTheListWithTheTreeFocused(t *testing.T) {
	m := homeTestModel()
	m.focused = leftSidebar
	m, ok, err := invokeOK(m, "client.home.open")
	if err != nil || !ok {
		t.Fatalf("ok = %v, err = %v; want ok", ok, err)
	}
	assertHomeList(t, m, "the list with the tree focused")
}

func TestOpenHomeClosesAnOpenFile(t *testing.T) {
	m := withFile(onWorkspace(mainPane), fileComp{ws: "n1:w1", path: "a.go"})
	if !m.hasOpenFile() {
		t.Fatal("setup: no file open")
	}
	m, ok, err := invokeOK(m, "client.home.open")
	if err != nil || !ok {
		t.Fatalf("ok = %v, err = %v; want ok", ok, err)
	}
	if m.hasOpenFile() {
		t.Error("the file stays open over Home")
	}
	assertHomeList(t, m, "an open file")
}

func TestOpenHomeIsInEverySectionWithTheFocusKeys(t *testing.T) {
	for s, l := range sectionLists {
		if len(l.focus) == 0 {
			continue
		}
		if !screenHas(s, "open home") {
			t.Errorf("section %s lacks open home", s)
		}
	}
}

func TestSingleModeHidesOpenHome(t *testing.T) {
	m := singleModel()
	if slices.ContainsFunc(m.focusCommands(), func(b binding) bool { return b.name == "open home" }) {
		t.Error("single mode offers open home")
	}
	after, ok, err := invokeOK(m, "client.home.open")
	if err != nil || ok || after.inSession() != m.inSession() {
		t.Errorf("single mode: ok = %v, err = %v, in session %v → %v; want nothing done", ok, err, m.inSession(), after.inSession())
	}
}

func TestPaletteGoToListsHomeFirstAndOpensTheList(t *testing.T) {
	m := projectsTestModel()
	items := placesSource{}.items(m)
	if len(items) == 0 || items[0].id != "home" || items[0].label != "Home" || items[0].parent != "" {
		t.Fatalf("places = %+v, want Home first, at the root", items)
	}
	m.sessions["n1:s9"] = session.Session{ID: "n1:s9", Repo: "loose"}
	m = openLive(withView(m, viewHome), "n1:s9")
	m = runAction(m, items[0].actions[0])
	assertHomeList(t, m, "the palette")
}

func TestPaletteHomeComesFirstForTheQueryHome(t *testing.T) {
	m := projectsTestModel() // its node is also labeled "home"
	snap := takeSnapshot(m, paletteMode{sources: []paletteSource{sessionsSource{}, placesSource{}}})
	got := matchIDs(matchPalette(snap.items, "home"))
	if len(got) == 0 || got[0] != "home" {
		t.Fatalf("matches for \"home\" = %v, want Home first", got)
	}
}
