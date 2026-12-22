package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/MunifTanjim/argus/internal/api"
	"github.com/charmbracelet/x/ansi"
)

func helpDescs(m model) []string {
	var out []string
	for _, g := range m.helpGroups() {
		for _, r := range g.rows {
			out = append(out, r.desc)
		}
	}
	return out
}

func TestEveryHelpCommandHasAHelpText(t *testing.T) {
	for section, l := range sectionLists {
		for _, b := range l.own {
			if b.name == "" || textInputOnly(b.name) && section != "session-dock" {
				continue
			}
			if _, ok := helpIndex[b.name]; !ok {
				t.Errorf("%s: %q has no help entry", section, b.name)
			}
		}
		for _, b := range append(l.container, l.focus...) {
			if _, ok := helpIndex[b.name]; b.name != "" && !ok {
				t.Errorf("%s: %q has no help entry", section, b.name)
			}
		}
	}
	for section := range helpTexts {
		if _, ok := sectionLists[section]; !ok {
			t.Errorf("helpTexts names %q, which is no section", section)
		}
	}
}

func TestHelpFilter(t *testing.T) {
	m := projectsTestModel()
	m.width, m.height = 160, 40
	m = typeKeys(m, "g?/rename")
	if !m.helpInput.on || m.helpFilter != "rename" {
		t.Fatalf("/ should start a filter: filtering=%v filter=%q", m.helpInput.on, m.helpFilter)
	}
	got := helpDescs(m)
	if len(got) == 0 {
		t.Fatal("the filter should keep the rename rows")
	}
	for _, d := range got {
		if !strings.Contains(d, "rename") {
			t.Errorf("the filter kept %q", d)
		}
	}
	if f := ansi.Strip(m.helpScreen()); !strings.Contains(f, "filter: rename") {
		t.Errorf("the footer should show the filter being typed:\n%s", f)
	}
	m, _ = upd(m, keyMsg("enter"))
	if m.helpInput.on || m.helpFilter != "rename" || !m.showHelp {
		t.Errorf("enter should keep the filter: filtering=%v filter=%q", m.helpInput.on, m.helpFilter)
	}
	m, _ = upd(m, keyMsg("esc"))
	if m.helpFilter != "" || !m.showHelp {
		t.Errorf("esc should clear the filter first: filter=%q help=%v", m.helpFilter, m.showHelp)
	}
	m, _ = upd(m, keyMsg("esc"))
	if m.showHelp {
		t.Error("esc with no filter should close the help")
	}
	m = typeKeys(m, "g?/zzzz")
	if h := ansi.Strip(m.helpView()); !strings.Contains(h, `no keys match "zzzz"`) {
		t.Errorf("a filter with no match should say so:\n%s", h)
	}
	m, _ = upd(m, tea.KeyPressMsg{Code: tea.KeyBackspace})
	if m.helpFilter != "zzz" {
		t.Errorf("backspace should drop a character: %q", m.helpFilter)
	}
}

func TestHelpOpensFromATranscript(t *testing.T) {
	m := idleSession()
	m.width, m.height = 160, 50
	m = typeKeys(m, "g?")
	if !m.showHelp {
		t.Fatal("g? in a transcript should open the help")
	}
	h := ansi.Strip(m.helpView())
	for _, want := range []string{"Transcript", "open row detail", "Prompt", "submit answer"} {
		if !strings.Contains(h, want) {
			t.Errorf("transcript help missing %q:\n%s", want, h)
		}
	}
	if strings.Contains(h, "rename project") {
		t.Errorf("transcript help should not list the tree's keys:\n%s", h)
	}
}

func TestFooterKeepsHelpWhenTruncated(t *testing.T) {
	m := projectsTestModel()
	bs := []binding{listKeys.Jump, listKeys.TabNext, listKeys.New, listKeys.Kill, listKeys.Filter, listKeys.Refresh, projectsKeys.Help}
	for _, w := range []int{30, 50, 80} {
		f := ansi.Strip(m.hints(w, bs...))
		if !strings.HasSuffix(f, "g? help") {
			t.Errorf("width %d: the footer should end with g? help: %q", w, f)
		}
		if got := len([]rune(f)); got > w {
			t.Errorf("width %d: the footer is %d wide: %q", w, got, f)
		}
	}
}

func helpGroupTitles(m model) []string {
	var out []string
	for _, g := range m.helpGroups() {
		out = append(out, g.title)
	}
	return out
}

func TestHelpHasNoPromptWithoutTheDock(t *testing.T) {
	for _, viewer := range []bool{false, true} {
		m := historyTranscript(viewer)
		if m.dockShown() {
			t.Fatalf("viewer=%v: the history transcript shows no dock", viewer)
		}
		if titles := helpGroupTitles(m); slices.Contains(titles, "Prompt") {
			t.Errorf("viewer=%v: the help lists the prompt keys with no dock: %v", viewer, titles)
		}
	}
}

func TestBareHelpListsOnlyKeysThatWork(t *testing.T) {
	for name, m := range map[string]model{"single": singleModel(), "viewer": historyTranscript(true)} {
		descs := helpDescs(m)
		// No sidebars to move to or toggle, and no settings or upgrades.
		for _, b := range []binding{paneKeys.Left, paneKeys.Right, projectsKeys.ToggleSidebar,
			projectsKeys.ToggleFiles, upgradeKeys.Node, upgradeKeys.Gateway, settingsKeys.Open} {
			if e, _ := helpEntryFor(m.screen(), b.name); slices.Contains(descs, e.text) {
				t.Errorf("%s: the help lists %q, which does nothing in bare mode", name, e.text)
			}
		}
		var esc string
		for _, g := range m.helpGroups() {
			for _, r := range g.rows {
				if r.key == "esc" && esc == "" {
					esc = r.desc
				}
			}
		}
		if esc != "quit" {
			t.Errorf("%s: esc on a bare transcript quits, but the help says %q", name, esc)
		}
	}
	if descs := helpDescs(idleSession()); !slices.Contains(descs, "settings") {
		t.Errorf("the full TUI help must still list settings: %v", descs)
	}
}

func TestHelpShowsAKeyOncePerGroup(t *testing.T) {
	for name, m := range map[string]model{"tree": projectsTestModel(), "transcript": idleSession(), "viewer": historyTranscript(true)} {
		for _, g := range m.helpGroups() {
			seen := map[string]bool{}
			for _, r := range g.rows {
				if seen[r.key] {
					t.Errorf("%s: %s lists %q twice", name, g.title, r.key)
				}
				seen[r.key] = true
			}
		}
	}
}

func TestHelpOpensInVisualMode(t *testing.T) {
	m := visualModel()
	m.width, m.height = 160, 50
	m = typeKeys(m, "v")
	m = typeKeys(m, "g?")
	if !m.showHelp {
		t.Fatal("g? in visual mode should open the help")
	}
	if h := ansi.Strip(m.helpView()); !strings.Contains(h, "copy selection") {
		t.Errorf("visual help missing the copy key:\n%s", h)
	}
}

func TestHelpOpensOverAFileOnATranscript(t *testing.T) {
	m := idleSession()
	m.width, m.height = 160, 50
	m = withFile(m, fileComp{ws: "n1:w1", path: "a.go", lines: []string{"x"}})
	m = withFocus(m, mainPane)
	if m.screen() != "file" {
		t.Fatalf("screen = %q, want file", m.screen())
	}
	m = typeKeys(m, "g?")
	if !m.showHelp {
		t.Fatal("g? over a file on a transcript should open the help")
	}
	if h := ansi.Strip(m.helpView()); !strings.Contains(h, "close file") {
		t.Errorf("file help missing its back key:\n%s", h)
	}
}

func TestHelpFilterFooterFitsTheWidth(t *testing.T) {
	m := projectsTestModel()
	m.width, m.height = 40, 20
	m = typeKeys(m, "g?/"+strings.Repeat("abcdefgh", 8)+"END")
	f := ansi.Strip(m.helpFooter(0))
	if strings.Contains(f, "\n") || ansi.StringWidth(f) > m.frameWidth() {
		t.Errorf("the filter footer must fit in %d columns: %q", m.frameWidth(), f)
	}
	if !strings.Contains(f, "END") {
		t.Errorf("the filter footer must keep the end of the filter in view: %q", f)
	}
}

func TestHelpListsRedactionOnlyWithRedact(t *testing.T) {
	redact := func(m model) bool { return slices.Contains(helpDescs(m), "redact row") }
	if m := idleSession(); m.screen() != "transcript" || redact(m) {
		t.Errorf("a live transcript's help should not list redaction (screen %q)", m.screen())
	}
	if redact(historyTranscript(true)) {
		t.Error("argus view without --redact should not list redaction")
	}
	m := historyTranscript(true)
	m.redactMode = true
	if !redact(m) {
		t.Error("argus view --redact should list redaction")
	}
}

// The footer shows only keys that act on the focused component now.
func TestFooterKeysActNow(t *testing.T) {
	onTree := func(m model) model { return pressKeys(m, cw('h')...) }
	cases := map[string]func() model{
		"session-dock-collapsed": waitingSession,
		"session-chips":          chipSession,
		"session-no-dock":        idleSession,
		"session-file-open": func() model {
			m := waitingSession()
			m.width = 160
			m.right.hidden = false
			m, _ = m.syncSidebar()
			return openedFile(m)
		},
		"file-over-workspace": func() model { return withFocus(openedFile(wideWorkspace()), mainPane) },
		"files-focused":       filesFocused,
		"changes-tab": func() model {
			return changesFocused(api.ChangedFile{Path: "main.go", Change: "modified", Unstaged: true})
		},
		"logs-tree":          func() model { return logsModel(120, false) },
		"history-projects":   func() model { return withHistoryProjects(homeTestModel(), historyProjects()...) },
		"history-sessions":   func() model { return withHistorySessions(homeTestModel(), histProj, historyPage()) },
		"history-transcript": func() model { return historyTranscript(false) },
		"viewer":             func() model { return historyTranscript(true) },
		"home":               homeTestModel,
		"tree":               func() model { return onTree(homeTestModel()) },
		"tree-workspace":     func() model { return typeKeys(onTree(homeTestModel()), "jjj") },
		"workspace":          wideWorkspace,
		"card-detail":        func() model { return pressKeys(typeKeys(idleSession(), "gg"), keyMsg("enter")) },
	}
	for name, build := range cases {
		m := build()
		c := m.focusedComp()
		var names []string
		for _, b := range m.commandSet() {
			names = append(names, b.name)
		}
		for _, b := range c.footer(&ctx{m: &m}) {
			if b.Enabled() && b.name != "" && !slices.Contains(names, b.name) {
				t.Errorf("%s (%s): the footer shows %q, which does not act there", name, m.screen(), b.name)
			}
		}
	}
}

func TestHelpOpensFromTheHistorySessionList(t *testing.T) {
	m := typeKeys(withHistorySessions(homeTestModel(), histProj, historyPage()), "g?")
	if !m.showHelp {
		t.Fatal("g? in the history session list should open the help")
	}
}

func TestHelpListsTheRowCommandsOfThePane(t *testing.T) {
	m := pressKeys(homeTestModel(), cw('h')...)
	if r, _ := m.left.tree.cursorRow(); r.kind == rowWorkspace {
		t.Fatal("the cursor should not start on a workspace")
	}
	if d := helpDescs(m); !slices.Contains(d, "remove workspace") {
		t.Error("the tree has workspaces, so its help should list their keys on any row")
	}
	m.left.tree.rows = slices.DeleteFunc(slices.Clone(m.left.tree.rows), func(r projectsRow) bool { return r.kind == rowWorkspace })
	m.left.tree.cursor = 0
	if d := helpDescs(m); slices.Contains(d, "remove workspace") {
		t.Error("with no workspace in the tree, the help should not list workspace keys")
	}
}

func TestTheRemappedHelpKeyClosesTheHelp(t *testing.T) {
	m := withKeymap(projectsTestModel(), map[string]map[string]string{"global": {"<F1>": ":help<CR>"}})
	m.width, m.height = 160, 40
	m = m.openHelp()
	m, _ = upd(m, tea.KeyPressMsg{Code: tea.KeyF1})
	if m.showHelp {
		t.Error("the help key should close the help")
	}
}

func TestTreeFooterFollowsTheRow(t *testing.T) {
	m := projectsTestModel()
	m.width, m.height = 160, 30
	rows := m.left.tree.rows
	for _, tc := range []struct {
		kind      projRowKind
		want, not string
	}{
		{rowNode, "A add project", "a new workspace"},
		{rowProject, "a new workspace · P pin · F forget", "s spawn"},
		{rowWorkspace, "s spawn session", "a new"},
	} {
		i := slices.IndexFunc(rows, func(r projectsRow) bool { return r.kind == tc.kind })
		if i < 0 {
			t.Fatalf("no row of kind %v", tc.kind)
		}
		f := ansi.Strip(ref(selectRow(m, rows[i].id)).currentFooter())
		if !strings.Contains(f, tc.want) || strings.Contains(f, tc.not) {
			t.Errorf("row %v: footer = %q, want %q and no %q", tc.kind, f, tc.want, tc.not)
		}
	}
}
