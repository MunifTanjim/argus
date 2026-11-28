package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/MunifTanjim/argus/internal/session"
)

// invokeOK runs a built-in action and reads ok from its result.
func invokeOK(m model, name string) (model, bool, error) {
	after, _, err := m.invokeAction(name)
	if err != nil {
		return after, false, err
	}
	return after, actions[name].changed(m, after), nil
}

func TestInvokeFocusActionReportsMove(t *testing.T) {
	m := pressKeys(wideWorkspace(), cw('l')...)
	m, ok, err := invokeOK(m, "client.pane.focus.left")
	if err != nil || !ok || m.focused != leftSidebar {
		t.Fatalf("left from main: ok=%v err=%v focus=%v", ok, err, m.focused)
	}
	m, ok, err = invokeOK(m, "client.pane.focus.left")
	if err != nil || ok || m.focused != leftSidebar {
		t.Fatalf("left at the edge: ok=%v err=%v focus=%v", ok, err, m.focused)
	}
}

func TestInvokeFocusUpNeverMoves(t *testing.T) {
	m := withFocus(wideWorkspace(), mainPane)
	m, ok, err := invokeOK(m, "client.pane.focus.up")
	if err != nil || ok || m.focused != mainPane {
		t.Fatalf("up: ok=%v err=%v focus=%v", ok, err, m.focused)
	}
}

func TestInvokeFocusDownMovesToDock(t *testing.T) {
	m := withFocus(workspaceSession(&session.Interaction{Kind: session.InteractionPermission}), mainPane)
	m, ok, err := invokeOK(m, "client.pane.focus.down")
	if err != nil || !ok || m.focused != sessionDock {
		t.Fatalf("down: ok=%v err=%v focus=%v", ok, err, m.focused)
	}
}

func TestInvokeUnavailableActionErrors(t *testing.T) {
	m := openedSettings(t, &fakeSettings{lock: signerLock()})
	focused := m.focused
	m, _, err := m.invokeAction("client.pane.focus.left")
	if err == nil || !strings.Contains(err.Error(), "not available") || m.focused != focused {
		t.Fatalf("settings: err=%v focus=%v", err, m.focused)
	}
}

func TestInvokeUnknownActionErrors(t *testing.T) {
	if _, _, err := wideWorkspace().invokeAction("client.pane.focus.nowhere"); err == nil {
		t.Fatal("unknown action: err = nil")
	}
}

func TestInvokeDoesNotFlash(t *testing.T) {
	m := pressKeys(wideWorkspace(), cw('l')...)
	m, _, _ = m.invokeAction("client.pane.focus.left")
	m, _, _ = m.invokeAction("client.pane.focus.left")
	if m.flash != "" {
		t.Fatalf("flash = %q", m.flash)
	}
	s := openedSettings(t, &fakeSettings{lock: signerLock()})
	s.flash = ""
	s, _, _ = s.invokeAction("client.pane.focus.left")
	if s.flash != "" {
		t.Fatalf("settings: flash = %q", s.flash)
	}
}

func TestEveryActionCommandIsABinding(t *testing.T) {
	for name, b := range actions {
		if b.name == "" || actionFor(b.name) != name {
			t.Errorf("action %q: cmd %q maps back to %q", name, b.name, actionFor(b.name))
		}
		found := false
		for screen := range screenBindings {
			found = found || screenHas(screen, b.name)
		}
		if !found {
			t.Errorf("action %q: no screen has %q", name, b.name)
		}
	}
}

func actionFor(cmd string) string {
	for name, b := range actions {
		if b.name == cmd {
			return name
		}
	}
	return ""
}

func TestInvokeTabActionsReportChange(t *testing.T) {
	cases := []struct {
		name string
		m    func() model
	}{
		{"home", homeTestModel},
		{"settings", func() model { return openedSettings(t, &fakeSettings{lock: signerLock()}) }},
		{"left sidebar", func() model { return withFocus(wideWorkspace(), leftSidebar) }},
		{"two questions", func() model {
			return promptModel(&session.Interaction{Kind: session.InteractionQuestion, Questions: []session.QuestionSpec{
				{Question: "One", Options: []string{"A", "B"}}, {Question: "Two", Options: []string{"A", "B"}},
			}})
		}},
	}
	for _, c := range cases {
		for _, action := range []string{"client.pane.tab.next", "client.pane.tab.previous"} {
			m := c.m()
			if action == "client.pane.tab.previous" && c.name == "two questions" {
				m, _, _ = m.invokeAction("client.pane.tab.next")
			}
			before := tabState(m)
			m, ok, err := invokeOK(m, action)
			if err != nil || !ok || tabState(m) == before {
				t.Errorf("%s %s: ok=%v err=%v tab %v → %v", c.name, action, ok, err, before, tabState(m))
			}
		}
	}
}

func TestInvokeTabActionWithOneTabIsNotDone(t *testing.T) {
	m := promptModel(&session.Interaction{Kind: session.InteractionQuestion, Questions: []session.QuestionSpec{
		{Question: "One", Options: []string{"A", "B"}},
	}})
	for _, action := range []string{"client.pane.tab.next", "client.pane.tab.previous"} {
		if _, ok, err := invokeOK(m, action); err != nil || ok {
			t.Errorf("%s: ok=%v err=%v", action, ok, err)
		}
	}
}

func TestInvokeOpenWorkspacePopsToTheWorkspaceUnderTheSession(t *testing.T) {
	m := workspaceSession(nil)
	m, ok, err := invokeOK(m, "session.workspace.open")
	w, isWS := m.baseComp().(workspaceComp)
	if err != nil || !ok || !isWS || w.ws != "n1:w1" || len(m.main) != 1 {
		t.Fatalf("ok=%v err=%v base=%T main=%d", ok, err, m.baseComp(), len(m.main))
	}
}

func TestInvokeOpenWorkspaceFromHomeShowsTheWorkspace(t *testing.T) {
	m := homeTestModel()
	m.sessions["n1:s1"] = session.Session{ID: "n1:s1", WorkspaceID: "n1:w1", Status: session.StatusWorking}
	mm, _ := m.enterSession("n1:s1")
	m, ok, err := invokeOK(mm, "session.workspace.open")
	w, isWS := m.baseComp().(workspaceComp)
	if err != nil || !ok || !isWS || w.ws != "n1:w1" || len(m.main) != 1 {
		t.Fatalf("ok=%v err=%v base=%T main=%d", ok, err, m.baseComp(), len(m.main))
	}
	if got := m.left.tree.cursorRowID(); got != "n1:w1" {
		t.Errorf("tree cursor = %q, want n1:w1", got)
	}
}

func TestInvokeOpenWorkspaceWithNoListedWorkspaceStays(t *testing.T) {
	for _, tc := range []struct {
		name, ws string
		loaded   bool
	}{
		{"no workspace", "", false},
		{"unlisted workspace", "n1:gone", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := homeTestModel()
			m.left.tree.loaded = tc.loaded
			m.sessions["n1:s1"] = session.Session{ID: "n1:s1", WorkspaceID: tc.ws, Status: session.StatusWorking}
			mm, _ := m.enterSession("n1:s1")
			if slices.ContainsFunc(mm.commandSet(), func(b binding) bool { return b.name == sessionKeys.Workspace.name }) {
				t.Error("open workspace is offered")
			}
			m, ok, err := invokeOK(mm, "session.workspace.open")
			if err != nil || ok || !m.inSession() || m.flash == "" {
				t.Fatalf("ok=%v err=%v inSession=%v flash=%q", ok, err, m.inSession(), m.flash)
			}
		})
	}
}

func TestInvokeOpenWorkspaceOutsideASession(t *testing.T) {
	if _, _, err := wideWorkspace().invokeAction("session.workspace.open"); err == nil {
		t.Fatal("workspace view: err = nil")
	}
}

func TestInvokeOpenWorkspaceFromTheDock(t *testing.T) {
	m := withFocus(workspaceSession(&session.Interaction{Kind: session.InteractionPermission}), sessionDock)
	m, ok, err := invokeOK(m, "session.workspace.open")
	if _, isWS := m.baseComp().(workspaceComp); err != nil || !ok || !isWS || m.focused != mainPane {
		t.Fatalf("ok=%v err=%v base=%T focus=%v", ok, err, m.baseComp(), m.focused)
	}
}

func TestCommandLineOpenWorkspace(t *testing.T) {
	m := workspaceSession(nil)
	m = typeKeys(m, ":open workspace")
	m, _ = upd(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if w, ok := m.baseComp().(workspaceComp); !ok || w.ws != "n1:w1" {
		t.Fatalf("base = %T, want the n1:w1 workspace", m.baseComp())
	}
}
