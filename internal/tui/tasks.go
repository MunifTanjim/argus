package tui

import (
	"strconv"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/MunifTanjim/argus/internal/api"
)

// fetchTasks fetches session sessionID's task list. Only the reply to the
// last fetch for the session is kept.
func (m *model) fetchTasks(sessionID string) tea.Cmd {
	if m.taskGens == nil {
		m.taskGens = map[string]int{}
	}
	m.taskGens[sessionID]++
	gen, client := m.taskGens[sessionID], m.client
	return func() tea.Msg {
		var r api.TasksResult
		err := client.Call(api.MethodSessionTasks, api.SessionRef{SessionID: sessionID}, &r)
		return tasksMsg{sessionID: sessionID, gen: gen, tasks: r.Tasks, err: err}
	}
}

func (m model) liveTasks() []api.Task { return m.tasks[m.liveSessionID()] }

// tasksLabel is the tasks chip's label: the done and total counts.
func tasksLabel(tasks []api.Task) string {
	done := 0
	for _, t := range tasks {
		if t.Status == "completed" {
			done++
		}
	}
	return GlyphTasks + " " + strconv.Itoa(done) + "/" + strconv.Itoa(len(tasks))
}

// taskRow is task t's icon and text: the active form while it runs.
func taskRow(t api.Task) (StyledIcon, string) {
	switch t.Status {
	case "completed":
		return Icon.Task.Done, t.Subject
	case "in_progress":
		if t.ActiveForm != "" {
			return Icon.Task.Active, t.ActiveForm
		}
		return Icon.Task.Active, t.Subject
	}
	return Icon.Task.Pending, t.Subject
}

func openTasks(c *ctx) {
	if len(c.m.liveTasks()) > 0 {
		c.openPopup(tasksPopup{})
	}
}

// tasksPopup reads its rows from the live session's tasks, so it follows every
// refetch. It is read only.
type tasksPopup struct {
	cursor int
}

func (p tasksPopup) id() string                            { return "tasks" }
func (p tasksPopup) keySection() string                    { return "" }
func (p tasksPopup) spins(*ctx) bool                       { return false }
func (p tasksPopup) update(*ctx, tea.Msg) (popup, tea.Cmd) { return p, nil }

func (p tasksPopup) handleKey(c *ctx, msg tea.KeyPressMsg) (popup, tea.Cmd) {
	p.cursor = listKey(c, msg.String(), p.cursor, len(c.m.liveTasks()))
	return p, nil
}

func (p tasksPopup) click(c *ctx, t hitTarget) (popup, tea.Cmd) {
	p.cursor = max(0, min(t.index, len(c.m.liveTasks())-1))
	return p, nil
}

func (p tasksPopup) wheel(c *ctx, d int) (popup, tea.Cmd) {
	p.cursor = cursorBy(p.cursor, d, len(c.m.liveTasks()))
	return p, nil
}

func (p tasksPopup) draw(c *ctx, scr uv.Screen, _ uv.Rectangle) {
	area := c.m.mainRect()
	tasks := c.m.liveTasks()
	f := popupFrame{width: min(area.Dx(), maxCardWidth), title: "Tasks"}
	f.help = c.m.hints(f.innerWidth(), hint("↑/↓", "move"), hint("esc", "close"))
	iw := f.innerWidth()
	cursor := min(p.cursor, len(tasks)-1)
	l := itemLines{key: p.id()}
	for i, t := range tasks {
		icon, text := taskRow(t)
		room := max(0, iw-lipgloss.Width(icon.Glyph)-1)
		l.add(i, icon.Render()+" "+listRow(cutText(text, room), room, i == cursor))
	}
	drawList(c, scr, area, f, l, cursor, len(tasks))
}

// syncTasks keeps an open tasks popup on the live session's list: it closes
// when the list empties, and its cursor stays on a row when the list shrinks.
func (m *model) syncTasks() {
	syncList(m, func(tasksPopup) int { return len(m.liveTasks()) }, func(p *tasksPopup) *int { return &p.cursor })
}
