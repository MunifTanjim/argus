package tui

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
)

var threeTasks = []api.Task{
	{ID: "1", Subject: "Write the plan", Status: "completed"},
	{ID: "2", Subject: "Build the chip", ActiveForm: "Building the chip", Status: "in_progress"},
	{ID: "3", Subject: "Ship it", Status: "pending"},
}

// tasksClient records calls and answers sessions.tasks with tasks.
type tasksClient struct {
	recordingClient
	tasks []api.Task
}

func (c *tasksClient) Call(method string, params, result any) error {
	if r, ok := result.(*api.TasksResult); ok && method == api.MethodSessionTasks {
		r.Tasks = c.tasks
	}
	return c.recordingClient.Call(method, params, result)
}

// applyCmd runs cmd and feeds every message it yields back into m.
func applyCmd(m model, cmd tea.Cmd) model {
	if cmd == nil {
		return m
	}
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, c := range batch {
			m = applyCmd(m, c)
		}
		return m
	}
	if _, ok := msg.(tasksMsg); ok {
		m, _ = upd(m, msg)
	}
	return m
}

// tasksStreamModel is a model inside session s1, streamed, with tc as client.
func tasksStreamModel(tc *tasksClient) model {
	m := streamModel(tc)
	m.sessions["s1"] = session.Session{ID: "s1", WorkspaceID: "n1:w1", Repo: "repo"}
	m, cmd := m.enterSession("s1")
	return applyCmd(m, cmd)
}

func tasksChanged(subID string) api.Notification {
	params, _ := json.Marshal(api.TasksChanged{SubID: subID, SessionID: "s1"})
	return api.Notification{Method: api.MethodTasksChanged, Params: params}
}

func tasksModel(tasks []api.Task) model {
	m := sessionModel(nil)
	m.tasks = map[string][]api.Task{"s1": tasks}
	return m
}

func TestTasksChipCountsDone(t *testing.T) {
	m := sessionModel(nil)
	m.tasks = map[string][]api.Task{"s1": {{ID: "1", Status: "completed"}, {ID: "2", Status: "in_progress"}, {ID: "3", Status: "pending"}}}
	got := ansi.Strip(m.chipRow(&ctx{m: &m}, 80, 0))
	if !strings.HasPrefix(got, " \uF45E 1/3 ") {
		t.Fatalf("tasks chip = %q", got)
	}
}

func TestTasksFetchedOnEnter(t *testing.T) {
	tc := &tasksClient{tasks: threeTasks}
	m := tasksStreamModel(tc)
	ps := tc.paramsOf(api.MethodSessionTasks)
	if len(ps) != 1 || ps[0] != (api.SessionRef{SessionID: "s1"}) {
		t.Fatalf("sessions.tasks params = %v, want one SessionRef{s1}", ps)
	}
	if got := m.tasks["s1"]; !reflect.DeepEqual(got, threeTasks) {
		t.Fatalf("tasks = %v, want %v", got, threeTasks)
	}
}

func TestTasksChangedRefetches(t *testing.T) {
	tc := &tasksClient{tasks: threeTasks}
	m := tasksStreamModel(tc)
	sub := m.main[m.transcriptAt(isLive)].(transcriptComp).activeSub.subID
	before := tc.count(api.MethodSessionTasks)
	runCmd(m.applyEvent(tasksChanged(sub)))
	if n := tc.count(api.MethodSessionTasks) - before; n != 1 {
		t.Fatalf("tasks.changed: %d sessions.tasks calls, want 1", n)
	}
}

func TestTasksChangedOtherSessionIgnored(t *testing.T) {
	tc := &tasksClient{tasks: threeTasks}
	m := tasksStreamModel(tc)
	before := tc.count(api.MethodSessionTasks)
	tc.tasks = nil
	m = applyCmd(m, m.applyEvent(tasksChanged("no-such-sub")))
	if n := tc.count(api.MethodSessionTasks) - before; n != 0 {
		t.Fatalf("tasks.changed for no open stream: %d calls, want 0", n)
	}
	if got := m.tasks["s1"]; !reflect.DeepEqual(got, threeTasks) {
		t.Fatalf("tasks = %v, want unchanged", got)
	}
}

func TestTasksPopupRows(t *testing.T) {
	m := tasksModel(threeTasks)
	m.width, m.height = 120, 30
	m, _ = upd(m, cmdMsg(sessionKeys.Tasks.name))
	if _, ok := m.popups.front().(tasksPopup); !ok {
		t.Fatalf("front = %T, want tasksPopup", m.popups.front())
	}
	view := viewText(m)
	for _, want := range []string{
		Icon.Task.Done.Glyph + " Write the plan",
		Icon.Task.Active.Glyph + " Building the chip",
		Icon.Task.Pending.Glyph + " Ship it",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("popup lacks %q:\n%s", want, view)
		}
	}
	m.tasks["s1"] = []api.Task{{ID: "1", Subject: "No form", Status: "in_progress"}}
	if view := viewText(m); !strings.Contains(view, Icon.Task.Active.Glyph+" No form") {
		t.Fatalf("an in-progress task without an active form shows its subject:\n%s", view)
	}
}

func TestTasksChipClickOpensPopup(t *testing.T) {
	m := withMouse(tasksModel(threeTasks))
	m.width, m.height = 120, 30
	x, y, ok := chipZoneAt(m, chipTasks)
	if !ok {
		t.Fatal("no tasks chip zone")
	}
	m, _ = click(m, x, y)
	p, ok := m.popups.front().(tasksPopup)
	if !ok || m.focused != mainPane {
		t.Fatalf("a click on the tasks chip should open the popup and keep focus: %T focus=%v", m.popups.front(), m.focused)
	}
	for range 5 {
		m, _ = upd(m, keyMsg("j"))
	}
	if p, _ = m.popups.front().(tasksPopup); p.cursor != 2 {
		t.Fatalf("cursor = %d, want 2 (the last row)", p.cursor)
	}
	m, _ = upd(m, keyMsg("esc"))
	if _, ok := m.popups.front().(tasksPopup); ok {
		t.Fatal("esc should close the popup")
	}
}

func TestTasksCommandOpensPopup(t *testing.T) {
	m, _ := upd(tasksModel(threeTasks), cmdMsg(sessionKeys.Tasks.name))
	if _, ok := m.popups.front().(tasksPopup); !ok {
		t.Fatalf("front = %T, want tasksPopup", m.popups.front())
	}
	m, _ = upd(sessionModel(nil), cmdMsg(sessionKeys.Tasks.name))
	if p := m.popups.front(); p != nil {
		t.Fatalf("with no tasks, front = %T, want none", p)
	}
}

func TestTasksPopupClosesWhenEmpty(t *testing.T) {
	m, _ := upd(tasksModel(threeTasks), cmdMsg(sessionKeys.Tasks.name))
	m, _ = upd(m, tasksMsg{sessionID: "s1", gen: m.taskGens["s1"]})
	if _, ok := m.popups.front().(tasksPopup); ok {
		t.Fatal("the popup should close when the list empties")
	}
}

func TestStaleTasksDropped(t *testing.T) {
	m := sessionModel(nil)
	m.fetchTasks("s1") // gen 1
	m.fetchTasks("s1") // gen 2
	m, _ = upd(m, tasksMsg{sessionID: "s1", gen: 2, tasks: threeTasks})
	m, _ = upd(m, tasksMsg{sessionID: "s1", gen: 1})
	if got := len(m.tasks["s1"]); got != 3 {
		t.Fatalf("tasks = %d, want 3: the older reply should drop", got)
	}
}

func TestTasksChangedWhileDrilledRefetches(t *testing.T) {
	tc := &tasksClient{tasks: threeTasks}
	m := resumeInto(streamModel(tc), "n1:s1", subagentEntry())
	m = drillSubagent(t, m)
	sub := trOf(m).sessionSub.subID
	if sub == "" {
		t.Fatal("drilling in should stash the session's stream")
	}
	before := tc.count(api.MethodSessionTasks)
	runCmd(m.applyEvent(tasksChanged(sub)))
	if n := tc.count(api.MethodSessionTasks) - before; n != 1 {
		t.Fatalf("tasks.changed while drilled in: %d sessions.tasks calls, want 1", n)
	}
}

func TestTasksDroppedWithRemovedSession(t *testing.T) {
	m, _ := upd(tasksModel(threeTasks), cmdMsg(sessionKeys.Tasks.name))
	m.fetchTasks("s1") // in flight when the session goes
	gen := m.taskGens["s1"]
	params, _ := json.Marshal(registry.Event{Type: registry.EventRemoved, Session: session.Session{ID: "s1"}})
	m, _ = upd(m, notificationMsg(api.Notification{Method: api.MethodSessionEvent, Params: params}))
	if _, ok := m.tasks["s1"]; ok {
		t.Fatal("removal should drop the session's tasks")
	}
	if _, ok := m.popups.front().(tasksPopup); ok {
		t.Fatal("the popup should close when the live session's tasks go")
	}
	m, _ = upd(m, tasksMsg{sessionID: "s1", gen: gen, tasks: threeTasks})
	if _, ok := m.tasks["s1"]; ok {
		t.Fatal("a reply after removal should not re-add the tasks")
	}
}

func TestTasksPopupCursorClampsWhenListShrinks(t *testing.T) {
	m, _ := upd(tasksModel(threeTasks), cmdMsg(sessionKeys.Tasks.name))
	m, _ = upd(m, keyMsg("j"))
	m, _ = upd(m, keyMsg("j"))
	m.fetchTasks("s1")
	m, _ = upd(m, tasksMsg{sessionID: "s1", gen: m.taskGens["s1"], tasks: threeTasks[:1]})
	if p, ok := m.popups.front().(tasksPopup); !ok || p.cursor != 0 {
		t.Fatalf("front = %T cursor = %d, want tasksPopup at 0", m.popups.front(), p.cursor)
	}
}

func TestTasksPopupClickClamps(t *testing.T) {
	m := tasksModel(threeTasks)
	c := &ctx{m: &m}
	p, _ := tasksPopup{}.click(c, hitTarget{index: 9})
	if got := p.(tasksPopup).cursor; got != 2 {
		t.Fatalf("cursor = %d, want 2", got)
	}
}
