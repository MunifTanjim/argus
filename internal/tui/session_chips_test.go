package tui

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/transcript"
)

// chipModel is the live session s1 in workspace n1:w1 with the given changes
// count, subagents and shells.
func chipModel(changes int, subs []session.RunningSubagent, shells []session.RunningShell) model {
	m := withSession(sessionModel(nil), func(s *session.Session) {
		s.WorkspaceID = "n1:w1"
		s.Subagents, s.Shells = subs, shells
	})
	if changes > 0 {
		m.changeCounts = map[string]int{"n1:w1": changes}
	}
	return m
}

// chipZoneAt is the screen cell where chip k's zone starts in the last frame.
func chipZoneAt(m model, k chipKind) (x, y int, ok bool) {
	m.View()
	for _, a := range m.hits.areas {
		for _, z := range a.zones {
			if z.target.kind == hitChip && z.target.index == int(k) {
				return a.rect.Min.X + z.rect.Min.X, a.rect.Min.Y + z.rect.Min.Y, true
			}
		}
	}
	return 0, 0, false
}

func TestChipsOrderAndLabels(t *testing.T) {
	m := withSession(sessionModel(nil), func(s *session.Session) {
		s.WorkspaceID = "n1:w1"
		s.Subagents, s.Shells = twoRunning, twoShells
	})
	ws, _ := m.sessionWorkspace("s1")
	m.changeCounts = map[string]int{ws: 4}
	got := ansi.Strip(m.chipRow(&ctx{m: &m}, 80, 0))
	want := " " + GlyphDiff + " 4 files " + " " + " " + Icon.Subagent.Glyph + " 2 " + " " + " " + Icon.ShellRunning.Glyph + " 2 "
	if strings.TrimRight(got, " ") != strings.TrimRight(want, " ") {
		t.Fatalf("chips = %q, want %q", got, want)
	}
}

func TestChipsOneFile(t *testing.T) {
	m := chipModel(1, nil, nil)
	if got, want := ansi.Strip(m.chipRow(&ctx{m: &m}, 80, 0)), " "+GlyphDiff+" 1 file "; got != want {
		t.Fatalf("chips = %q, want %q", got, want)
	}
}

func TestNoChipsNoRow(t *testing.T) {
	m := chipModel(0, nil, nil)
	m.width, m.height = 120, 30
	if got := m.chipRow(&ctx{m: &m}, 80, 0); got != "" {
		t.Fatalf("chipRow = %q, want empty", got)
	}
	if n := m.chipRows(); n != 0 {
		t.Fatalf("chipRows = %d, want 0", n)
	}
	if h := m.dock.dockHeight(&ctx{m: &m}, 20); h != dockChrome+1 {
		t.Fatalf("dock height = %d, want %d", h, dockChrome+1)
	}
	m = chipModel(0, nil, twoShells)
	if h := m.dock.dockHeight(&ctx{m: &m}, 20); h != dockChrome+1+1 {
		t.Fatalf("with chips, dock height = %d, want %d", h, dockChrome+2)
	}
}

func TestChipRowSitsAboveDockRule(t *testing.T) {
	m := chipModel(3, nil, twoShells)
	m.width, m.height = 120, 30
	lines := strings.Split(viewText(m), "\n")
	row := -1
	for i, l := range lines {
		if strings.Contains(l, GlyphDiff+" 3 files") {
			row = i
		}
	}
	if row < 1 || row+1 >= len(lines) {
		t.Fatalf("no chip row:\n%s", strings.Join(lines, "\n"))
	}
	if !strings.Contains(lines[row], Icon.ShellRunning.Glyph+" 2") {
		t.Fatalf("the chip row should hold the shells chip: %q", lines[row])
	}
	if got := strings.TrimLeft(lines[row+1], " │"); !strings.HasPrefix(got, "──") {
		t.Fatalf("the line below the chips should be the dock's top rule: %q", lines[row+1])
	}
	if strings.Trim(lines[row-1], " │") != "" {
		t.Fatalf("the line above the chips should be blank: %q", lines[row-1])
	}
}

func TestDockRuleHasNoRunningCounts(t *testing.T) {
	m := chipModel(0, twoRunning, twoShells)
	m.width = 120
	_, bottom := m.dockRules(80, ColorBorder)
	got := ansi.Strip(bottom)
	if strings.Contains(got, Icon.Subagent.Glyph) || strings.Contains(got, Icon.ShellRunning.Glyph) {
		t.Fatalf("the bottom rule should hold no running counts: %q", got)
	}
}

func TestChipClickOpensView(t *testing.T) {
	m := withMouse(chipModel(2, nil, twoShells))
	m.width, m.height = 120, 30
	x, y, ok := chipZoneAt(m, chipShells)
	if !ok {
		t.Fatal("no shells chip zone")
	}
	if cell := ansi.Cut(strings.Split(viewText(m), "\n")[y], x+1, x+2); cell != Icon.ShellRunning.Glyph {
		t.Fatalf("the zone's pill holds %q after its pad, want the shell glyph", cell)
	}
	m2, _ := click(m, x, y)
	if _, ok := runningFront(m2, runningShells); !ok || m2.focused != mainPane {
		t.Fatalf("a click on the shells chip should open the popup and keep focus: %T focus=%v", m2.popups.front(), m2.focused)
	}
	x, y, ok = chipZoneAt(m, chipChanges)
	if !ok {
		t.Fatal("no changes chip zone")
	}
	m, _ = click(m, x, y)
	if w, ok := m.baseComp().(workspaceComp); !ok || w.ws != "n1:w1" {
		t.Fatalf("a click on the changes chip should open the workspace: %T", m.baseComp())
	}
}

func TestChangesCountFetchedOnEnterAndTurnEnd(t *testing.T) {
	rc := &recordingClient{}
	m := streamModel(rc)
	m, cmd := upd(m, resumeResultMsg{sessionID: "n1:s9"})
	runCmd(cmd)
	if n := rc.count(api.MethodWorkspaceChangedFiles); n != 1 {
		t.Fatalf("enter: %d changed-files calls, want 1", n)
	}
	if p := rc.paramsOf(api.MethodWorkspaceChangedFiles)[0]; p != (api.WorkspaceRef{WorkspaceID: "n1:w1"}) {
		t.Fatalf("params = %#v", p)
	}
	update := func(m model, st session.Status) model {
		s := m.sessions["n1:s9"]
		s.Status = st
		params, _ := json.Marshal(registry.Event{Type: registry.EventUpdated, Session: s})
		m, cmd := upd(m, notificationMsg(api.Notification{Method: api.MethodSessionEvent, Params: params}))
		runCmd(cmd)
		return m
	}
	m = update(m, session.StatusWorking)
	before := rc.count(api.MethodWorkspaceChangedFiles)
	m = update(m, session.StatusAwaitingInput)
	if n := rc.count(api.MethodWorkspaceChangedFiles); n != before+1 {
		t.Fatalf("working -> awaiting_input: %d calls, want %d", n, before+1)
	}
	update(m, session.StatusAwaitingInput)
	if n := rc.count(api.MethodWorkspaceChangedFiles); n != before+1 {
		t.Fatalf("awaiting_input -> awaiting_input: %d calls, want %d", n, before+1)
	}
}

func TestChangesCountMsgKeepsOldOnError(t *testing.T) {
	m := chipModel(0, nil, nil)
	m, _ = upd(m, changesCountMsg{ws: "n1:w1", n: 5})
	if m.changeCounts["n1:w1"] != 5 {
		t.Fatalf("count = %d, want 5", m.changeCounts["n1:w1"])
	}
	m, _ = upd(m, changesCountMsg{ws: "n1:w1", err: errors.New("boom")})
	if m.changeCounts["n1:w1"] != 5 {
		t.Fatalf("an error should keep the count: %d", m.changeCounts["n1:w1"])
	}
}

// tallPermission is a permission prompt whose message is n lines MK00...
func tallPermission(n int) *session.Interaction {
	var msg []string
	for i := range n {
		msg = append(msg, fmt.Sprintf("MK%02d", i))
	}
	return &session.Interaction{
		Kind: session.InteractionPermission, ToolName: "Bash",
		Message: strings.Join(msg, "\n"),
		Options: []session.DecisionOption{{Label: "Allow", Value: "allow"}, {Label: "Deny", Value: "deny", Reject: true}},
	}
}

func TestFocusedDockScrollsWithChips(t *testing.T) {
	overflows := 0
	for n := 1; n <= 30; n++ {
		m := withSession(promptModel(tallPermission(n)), func(s *session.Session) { s.Shells = twoShells })
		m.width, m.height = 120, 30
		last := fmt.Sprintf("MK%02d", n-1)
		render := func() string { return ansi.Strip(m.dock.view(&ctx{m: &m}, m.width, m.dockRows())) }
		if m.dock.dockChips(&ctx{m: &m}) != 1 {
			t.Fatalf("n=%d: the chips should show", n)
		}
		hidden := !strings.Contains(render(), last)
		if got := m.dock.dockScrolls(&ctx{m: &m}); got != hidden {
			t.Fatalf("n=%d: dockScrolls = %v, but the last line hidden = %v:\n%s", n, got, hidden, render())
		}
		if !hidden {
			continue
		}
		overflows++
		for range 20 {
			res, _ := m.runKey(tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl})
			m = res.(model)
		}
		if out := render(); !strings.Contains(out, last) {
			t.Fatalf("n=%d: the last line should be reachable:\n%s", n, out)
		}
		m.dock.scroll = 0
		res, _ := m.dock.wheel(&ctx{m: &m}, 99)
		m.dock = res.(dockComp)
		if out := render(); !strings.Contains(out, last) {
			t.Fatalf("n=%d: the wheel should reach the last line:\n%s", n, out)
		}
	}
	if overflows == 0 {
		t.Fatal("some prompt should overflow")
	}
}

func TestChipsDropWhenTheBodyWouldVanish(t *testing.T) {
	dropped, shown := false, false
	for h := 6; h <= 30; h++ {
		m := withSession(promptModel(tallPermission(30)), func(s *session.Session) { s.Shells = twoShells })
		m.width, m.height = 120, h
		c := &ctx{m: &m}
		chips := m.dock.dockChips(c)
		withChips := m.dock.heightWith(c, m.sessionRows(), 1) - dockChrome - 1
		if (chips > 0) != (withChips >= 1) {
			t.Fatalf("height %d: chips %d, but a body of %d rows with them", h, chips, withChips)
		}
		if got := m.dock.dockHeight(c, m.sessionRows()); got != m.dock.dockBodyHeight(c)+dockChrome+chips {
			t.Fatalf("height %d: dock height %d disagrees with body and chips", h, got)
		}
		hasChip := strings.Contains(ansi.Strip(m.dock.view(c, m.width, m.dockRows())), Icon.ShellRunning.Glyph+" 2")
		if hasChip != (chips > 0) {
			t.Fatalf("height %d: chip drawn %v, chips %d", h, hasChip, chips)
		}
		dropped, shown = dropped || chips == 0, shown || chips > 0
	}
	if !dropped || !shown {
		t.Fatalf("want both: some height drops the chips (%v), some keeps them (%v)", dropped, shown)
	}
}

func TestPromptMenuCoversTheChips(t *testing.T) {
	m := withSession(cachedMenuModel(), func(s *session.Session) { s.Shells = twoShells })
	m.width, m.height = 120, 30
	m = typeKeys(m, "/c")
	if !m.promptMenuShown() {
		t.Fatal("the menu should open")
	}
	lines := strings.Split(viewText(m), "\n")
	input := -1
	for i, l := range lines {
		if strings.Contains(l, Icon.ShellRunning.Glyph+" 2") {
			t.Fatalf("the menu should cover the chip row, chips on row %d:\n%s", i, strings.Join(lines, "\n"))
		}
		if strings.Contains(l, promptMarker+"/c") {
			input = i
		}
	}
	if input < 2 {
		t.Fatalf("input row %d:\n%s", input, strings.Join(lines, "\n"))
	}
	// The top rule sits over the input, and the menu's bottom edge right on it.
	if !strings.HasPrefix(strings.TrimSpace(lines[input-1]), "───") || !strings.Contains(lines[input-2], "╰") {
		t.Fatalf("the menu should sit right on the dock's top rule:\n%s", strings.Join(lines, "\n"))
	}
}

func TestChipUnderTheMenuIgnoresClicks(t *testing.T) {
	m := withMouse(withSession(cachedMenuModel(), func(s *session.Session) { s.Shells = twoShells }))
	m.width, m.height = 120, 30
	m = typeKeys(m, "/c")
	x, y, ok := chipZoneAt(m, chipShells)
	if !ok {
		t.Fatal("no shells chip zone")
	}
	m, _ = click(m, x, y)
	if _, open := runningFront(m, runningShells); open {
		t.Fatal("a chip under the slash menu should not open its view")
	}
}

func TestChangesCountFetchedWhenTheTreeListsTheWorkspace(t *testing.T) {
	rc := &recordingClient{}
	m := streamModel(rc)
	m.left.tree.loaded = true
	m.sessions["n1:s8"] = session.Session{ID: "n1:s8", WorkspaceID: "n1:w9", Repo: "repo"}
	m, cmd := upd(m, resumeResultMsg{sessionID: "n1:s8"})
	runCmd(cmd)
	if n := rc.count(api.MethodWorkspaceChangedFiles); n != 0 {
		t.Fatalf("an unlisted workspace: %d calls, want 0", n)
	}
	tree := append(slices.Clone(m.left.tree.data), api.ProjectNode{ID: "n1:p9", Workspaces: []api.WorkspaceNode{{ID: "n1:w9"}}})
	m, cmd = upd(m, projectsTreeMsg{tree: tree, seq: m.left.tree.fetchSeq})
	runCmd(cmd)
	if n := rc.count(api.MethodWorkspaceChangedFiles); n != 1 {
		t.Fatalf("the tree lists the workspace: %d calls, want 1", n)
	}
	_, cmd = upd(m, projectsTreeMsg{tree: tree, seq: m.left.tree.fetchSeq})
	runCmd(cmd)
	if n := rc.count(api.MethodWorkspaceChangedFiles); n != 1 {
		t.Fatalf("a second tree load: %d calls, want 1", n)
	}
}

func TestStaleChangesCountDropped(t *testing.T) {
	m := chipModel(0, nil, nil)
	m.fetchChangesCount("n1:w1") // gen 1
	m.fetchChangesCount("n1:w1") // gen 2
	m, _ = upd(m, changesCountMsg{ws: "n1:w1", gen: 2, n: 7})
	m, _ = upd(m, changesCountMsg{ws: "n1:w1", gen: 1, n: 3})
	if got := m.changeCounts["n1:w1"]; got != 7 {
		t.Fatalf("count = %d, want 7: the older reply should drop", got)
	}
}

// A chip that appears grows the dock; a transcript at its bottom keeps
// following, its last line in view.
func TestNewChipKeepsTheTranscriptFollowing(t *testing.T) {
	for _, tc := range []struct {
		name string
		add  func(model) model
	}{
		{"shells", func(m model) model {
			s := m.sessions["s1"]
			s.Shells = twoShells
			m, _ = upd(m, notificationMsg(sessionEventNote(registry.EventUpdated, s)))
			return m
		}},
		{"changes count", func(m model) model {
			m.fetchChangesCount("n1:w1")
			m, _ = upd(m, changesCountMsg{ws: "n1:w1", gen: m.changeGens["n1:w1"], n: 3})
			return m
		}},
		{"changed files", func(m model) model {
			m, _ = upd(m, changedFilesMsg{ws: "n1:w1", files: []api.ChangedFile{{Path: "a"}}})
			return m
		}},
		{"tasks", func(m model) model {
			m.fetchTasks("s1")
			m, _ = upd(m, tasksMsg{sessionID: "s1", gen: m.taskGens["s1"], tasks: []api.Task{{Subject: "x"}}})
			return m
		}},
		{"sessions replaced", func(m model) model {
			s := m.sessions["s1"]
			s.Shells = twoShells
			m, _ = upd(m, sessionsReplacedMsg{s})
			return m
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := withSession(longSession(), func(s *session.Session) { s.WorkspaceID = "n1:w1" })
			m.width, m.height = 120, 30
			m = typeKeys(m, "G")
			if !m.liveView().streamFollows() {
				t.Fatal("want following after G")
			}
			m = tc.add(m)
			if m.chipRows() == 0 {
				t.Fatal("want a chip row")
			}
			v := m.liveView()
			if !v.streamFollows() {
				t.Fatalf("scroll %d, max %d: want following", v.transcript.scroll, v.maxScroll())
			}
			if !strings.Contains(ansi.Strip(v.historyBody()), "prompt 39") {
				t.Fatal("the last line should stay in view")
			}
		})
	}
}

// A draft that grows the dock keeps a transcript at its bottom following.
func TestGrowingDraftKeepsTheTranscriptFollowing(t *testing.T) {
	for _, tc := range []struct {
		name string
		grow func(model) model
	}{
		{"paste", func(m model) model {
			m, _ = upd(m, tea.PasteMsg{Content: "a\nb\nc\nd"})
			return m
		}},
		{"shift+enter", func(m model) model {
			for range 4 {
				res, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift})
				m = res.(model)
			}
			return m
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := longSession()
			m.width, m.height = 120, 30
			m = withFocus(typeKeys(m, "G"), sessionDock)
			_, before := m.sessionLayout()
			m = tc.grow(m)
			if _, after := m.sessionLayout(); after <= before {
				t.Fatalf("dock %d -> %d rows: want it to grow", before, after)
			}
			v := m.liveView()
			if !v.streamFollows() {
				t.Fatalf("scroll %d, max %d: want following", v.transcript.scroll, v.maxScroll())
			}
		})
	}
}

// The Changes tab's list of the uncommitted changes sets the count, and a
// count fetch made before it drops.
func TestChangedFilesSetTheChangesCount(t *testing.T) {
	m := chipModel(0, nil, nil)
	m.right.changes.ws = "n1:w1"
	m.fetchChangesCount("n1:w1")
	old := m.changeGens["n1:w1"]
	files := []api.ChangedFile{{Path: "a"}, {Path: "b"}}
	m, _ = upd(m, changedFilesMsg{ws: "n1:w1", gen: m.right.changes.gen, files: files})
	if got := m.changeCounts["n1:w1"]; got != 2 {
		t.Fatalf("count = %d, want 2", got)
	}
	m, _ = upd(m, changesCountMsg{ws: "n1:w1", gen: old, n: 9})
	if got := m.changeCounts["n1:w1"]; got != 2 {
		t.Fatalf("count = %d, want 2: the older fetch should drop", got)
	}
	for _, msg := range []changedFilesMsg{
		{ws: "n1:w1", gen: m.right.changes.gen, against: "main", files: files[:1]},
		{ws: "n1:w1", gen: m.right.changes.gen, err: errors.New("boom")},
		{ws: "n1:w1", gen: m.right.changes.gen + 1, files: files[:1]},
	} {
		m, _ = upd(m, msg)
		if got := m.changeCounts["n1:w1"]; got != 2 {
			t.Fatalf("%+v: count = %d, want 2", msg, got)
		}
	}
}

// A failed count fetch is retried on the next tree load; a reply from before
// the retry drops.
func TestFailedChangesCountRetried(t *testing.T) {
	rc := &recordingClient{}
	m := streamModel(rc)
	m.left.tree.loaded = true
	m, cmd := upd(m, resumeResultMsg{sessionID: "n1:s9"})
	runCmd(cmd)
	if n := rc.count(api.MethodWorkspaceChangedFiles); n != 1 {
		t.Fatalf("enter: %d calls, want 1", n)
	}
	first := m.changeGens["n1:w1"]
	m, _ = upd(m, changesCountMsg{ws: "n1:w1", gen: first, err: errors.New("boom")})
	m, cmd = upd(m, projectsTreeMsg{tree: m.left.tree.data, seq: m.left.tree.fetchSeq})
	runCmd(cmd)
	if n := rc.count(api.MethodWorkspaceChangedFiles); n != 2 {
		t.Fatalf("tree load after a failed fetch: %d calls, want 2", n)
	}
	m, _ = upd(m, changesCountMsg{ws: "n1:w1", gen: first, n: 4})
	if _, ok := m.changeCounts["n1:w1"]; ok {
		t.Fatal("the failed fetch's generation should drop")
	}
	m, _ = upd(m, changesCountMsg{ws: "n1:w1", gen: m.changeGens["n1:w1"], n: 6})
	if got := m.changeCounts["n1:w1"]; got != 6 {
		t.Fatalf("count = %d, want 6", got)
	}
}

// The node signals tasks only as their count rises, so every new stream of the
// live session refetches its tasks.
func TestResubscribeRefetchesTasks(t *testing.T) {
	for _, tc := range []struct {
		name string
		lose func(m model) (model, tea.Cmd)
	}{
		{"session back online", func(m model) (model, tea.Cmd) {
			s := m.sessions["n1:s1"]
			s.Offline = true
			m.sessions["n1:s1"] = s
			s.Offline = false
			return upd(m, notificationMsg(sessionEventNote(registry.EventUpdated, s)))
		}},
		{"clear", func(m model) (model, tea.Cmd) {
			s := m.sessions["n1:s1"]
			s.AgentSessionID = "c1"
			return upd(m, notificationMsg(sessionEventNote(registry.EventUpdated, s)))
		}},
		{"reconnect", func(m model) (model, tea.Cmd) {
			return upd(m, connStateMsg{connected: true})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rc := &recordingClient{}
			m := streamModel(rc)
			s := m.sessions["n1:s1"]
			s.AgentSessionID = "c0"
			m.sessions["n1:s1"] = s
			m = resumeInto(m, "n1:s1", userEntry("l1", "hi"))
			before := rc.count(api.MethodSessionTasks)
			m, cmd := tc.lose(m)
			runCmd(cmd)
			if n := rc.count(api.MethodSessionTasks); n != before+1 {
				t.Fatalf("%d tasks calls, want %d", n, before+1)
			}
			params := rc.paramsOf(api.MethodSessionTasks)
			if p := params[len(params)-1]; p != (api.SessionRef{SessionID: "n1:s1"}) {
				t.Fatalf("params = %#v", p)
			}
		})
	}
}

// chipSession is waitingSession with two shells and a changes count of 3.
func chipSession() model {
	m := waitingSession()
	s := m.sessions["n1:s1"]
	s.Shells = twoShells
	m.sessions["n1:s1"] = s
	m.changeCounts = map[string]int{s.WorkspaceID: 3}
	return m
}

// The chips start at the header mark's column, whatever the sidebars.
func TestChipsAlignWithTheHeaderMark(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(m model) model
	}{
		{"tree hidden", func(m model) model {
			m.left.hidden = true
			return m
		}},
		{"files sidebar", func(m model) model {
			m.width = 160
			m.right.hidden = false
			m, _ = m.syncSidebar()
			return withTreeLoaded(m, "n1:w1")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := withMouse(tc.edit(chipSession()))
			lines := strings.Split(viewText(m), "\n")
			mark, _ := m.sessionMark(m.sessions["n1:s1"])
			markX := -1
			for _, l := range lines[1:] { // below the top bar
				if i := strings.LastIndex(l, mark+" repo"); i >= 0 {
					markX = ansi.StringWidth(l[:i])
					break
				}
			}
			if markX < 0 {
				t.Fatalf("no header mark:\n%s", strings.Join(lines, "\n"))
			}
			x, _, ok := chipZoneAt(m, chipChanges)
			if !ok {
				t.Fatal("no changes chip zone")
			}
			if x != markX {
				t.Fatalf("chip at x %d, header mark at x %d:\n%s", x, markX, strings.Join(lines, "\n"))
			}
		})
	}
}

// A chip that appears while drilled into a running subagent at its tail keeps
// the frame following, its last line in view.
func TestNewChipKeepsTheDrilledFrameFollowing(t *testing.T) {
	rc := &recordingClient{}
	m := resumeInto(streamModel(rc), "n1:s1", subagentEntry())
	m.width, m.height = 120, 30
	m, cmd := upd(m, keyMsg("enter"))
	var es []transcript.Entry
	for i := range 40 {
		es = append(es, transcript.Entry{ID: fmt.Sprintf("x%d", i), Kind: transcript.EntryText, Text: fmt.Sprintf("step %d", i)})
	}
	m = liveDeltas(m, cmd, es)
	frameFollows := func(m model) (bool, int, int) {
		v := m.liveView()
		f := v.topFrame()
		if f == nil {
			t.Fatal("not drilled in")
		}
		return tailFollows(f.scroll >= v.frameMaxScroll(f), f.visual), f.scroll, v.frameMaxScroll(f)
	}
	if ok, s, mx := frameFollows(m); !ok || mx == 0 {
		t.Fatalf("scroll %d, max %d: want an overflowing frame at its tail", s, mx)
	}
	s := m.sessions["n1:s1"]
	s.Shells = twoShells
	m, _ = upd(m, notificationMsg(sessionEventNote(registry.EventUpdated, s)))
	if m.chipRows() == 0 {
		t.Fatal("want a chip row")
	}
	if ok, s, mx := frameFollows(m); !ok {
		t.Fatalf("scroll %d, max %d: want the frame following", s, mx)
	}
	if !strings.Contains(viewText(m), "step 39") {
		t.Fatalf("the frame's last line should stay in view:\n%s", viewText(m))
	}
}

// Focus that moves to a pending prompt grows the dock from its summary line
// to the prompt; a transcript at its bottom keeps following.
func TestFocusOnATallDockKeepsTheTranscriptFollowing(t *testing.T) {
	m := withSession(longSession(), func(s *session.Session) {
		s.Status = session.StatusAwaitingInput
		s.Interaction = &session.Interaction{Kind: session.InteractionQuestion, Questions: []session.QuestionSpec{{
			Question: "Which one?",
			Options:  []string{"a", "b", "c", "d"},
		}}}
	})
	m.width, m.height = 120, 30
	m = withFocus(typeKeys(m, "G"), mainPane)
	if !m.liveView().streamFollows() {
		t.Fatal("want following after G")
	}
	_, before := m.sessionLayout()
	m, _ = upd(m, tea.KeyPressMsg{Code: 'w', Mod: tea.ModCtrl})
	m = typeKeys(m, "j")
	if m.focused != sessionDock {
		t.Fatalf("focused = %v, want the dock", m.focused)
	}
	if _, after := m.sessionLayout(); after <= before {
		t.Fatalf("dock %d -> %d rows: want it to grow", before, after)
	}
	v := m.liveView()
	if !v.streamFollows() {
		t.Fatalf("scroll %d, max %d: want following", v.transcript.scroll, v.maxScroll())
	}
	if !strings.Contains(ansi.Strip(v.historyBody()), "prompt 39") {
		t.Fatal("the last line should stay in view")
	}
}
