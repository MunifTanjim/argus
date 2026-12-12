package tui

import (
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/MunifTanjim/argus/internal/api"
)

// chipKind is a chip in the row above the dock, in the row's order.
type chipKind int

const (
	chipTasks chipKind = iota
	chipChanges
	chipSubagents
	chipShells
	chipWorkflows
)

// runningChips maps the running kinds to their chips.
var runningChips = map[runningKind]chipKind{
	runningSubagents: chipSubagents,
	runningShells:    chipShells,
	runningWorkflows: chipWorkflows,
}

type chip struct {
	kind  chipKind
	label string
}

// sessionChips is the live session's chips with a count above zero, in order.
func (m model) sessionChips() []chip {
	var chips []chip
	if tasks := m.liveTasks(); len(tasks) > 0 {
		chips = append(chips, chip{kind: chipTasks, label: tasksLabel(tasks)})
	}
	if ws, ok := m.sessionWorkspace(m.liveSessionID()); ok {
		if n := m.changeCounts[ws]; n > 0 {
			chips = append(chips, chip{kind: chipChanges, label: GlyphDiff + " " + plural(n, "file")})
		}
	}
	for _, k := range runningKinds {
		if n := m.runningCount(k); n > 0 {
			chips = append(chips, chip{kind: runningChips[k], label: k.icon().Glyph + " " + strconv.Itoa(n)})
		}
	}
	return chips
}

// chipRows is the rows the chips add to the dock: the chip row takes the
// dock's margin row, under a blank row of its own.
func (m model) chipRows() int {
	if len(m.sessionChips()) > 0 {
		return 1
	}
	return 0
}

func chipStyle() lipgloss.Style {
	if fallbackDim(ColorSurfaceRaised) {
		return pillStyleFor(ColorTextDim)
	}
	return lipgloss.NewStyle().Background(ColorSurfaceRaised).Foreground(ColorTextSecondary)
}

// chipRow is the chips as one line of pills from column 0 of c, the pills
// that fit in w. Each pill drawn gets a hit zone at row y of c.
func (m model) chipRow(c *ctx, w, y int) string {
	st := chipStyle()
	var pills []string
	x := 0
	for _, ch := range m.sessionChips() {
		p := " " + ch.label + " "
		pw := lipgloss.Width(p)
		if x > 0 {
			x++
		}
		if x+pw > w {
			break
		}
		c.hitZone(uv.Rect(x, y, pw, 1), hitTarget{kind: hitChip, index: int(ch.kind)})
		pills = append(pills, st.Render(p))
		x += pw
	}
	return strings.Join(pills, " ")
}

// openChip opens chip k's view.
func openChip(c *ctx, k chipKind) {
	switch k {
	case chipTasks:
		openTasks(c)
	case chipChanges:
		openSessionWorkspace(c)
	case chipSubagents:
		openRunning(c, runningSubagents)
	case chipShells:
		openRunning(c, runningShells)
	case chipWorkflows:
		openRunning(c, runningWorkflows)
	}
}

// fetchChangesCount counts workspace ws's uncommitted changed files. Only the
// reply to the last fetch for ws is kept.
func (m *model) fetchChangesCount(ws string) tea.Cmd {
	gen, client := m.nextChangeGen(ws), m.client
	return func() tea.Msg {
		var r api.ChangedFilesResult
		err := client.Call(api.MethodWorkspaceChangedFiles, api.WorkspaceRef{WorkspaceID: ws}, &r)
		return changesCountMsg{ws: ws, gen: gen, n: len(r.Files), err: err}
	}
}

// nextChangeGen makes a new changes count generation the last for workspace
// ws, so any older reply drops. Generations never repeat across workspaces, so
// a dropped record (see setChangesCount) cannot match a reply in flight.
func (m *model) nextChangeGen(ws string) int {
	if m.changeGens == nil {
		m.changeGens = map[string]int{}
	}
	m.changeSeq++
	m.changeGens[ws] = m.changeSeq
	return m.changeSeq
}

// setChangesCount files the changes count reply msg if it is the last fetch
// for its workspace. A failed fetch keeps the old count and drops the record,
// so the next tree load fetches again.
func (m *model) setChangesCount(msg changesCountMsg) {
	if msg.gen != m.changeGens[msg.ws] {
		return
	}
	if msg.err != nil {
		delete(m.changeGens, msg.ws)
		return
	}
	if m.changeCounts == nil {
		m.changeCounts = map[string]int{}
	}
	m.changeCounts[msg.ws] = msg.n
}

// countChangedFiles takes the changes count from the Changes tab's list reply
// msg, when the tab accepts it and it lists the uncommitted changes. It
// supersedes any count fetch in flight.
func (m *model) countChangedFiles(msg changedFilesMsg) {
	ch := m.right.changes
	if msg.err != nil || msg.against != "" || msg.ws != ch.ws || msg.against != ch.against || msg.gen != ch.gen {
		return
	}
	m.setChangesCount(changesCountMsg{ws: msg.ws, gen: m.nextChangeGen(msg.ws), n: len(msg.files)})
}

// liveFollow is whether the live transcript's stream, and its top drilled
// frame, follow their tails.
type liveFollow struct{ stream, frame bool }

// liveFollows reports whether the live transcript and its top drilled frame
// follow their tails.
func (m *model) liveFollows() liveFollow {
	i := m.transcriptAt(isLive)
	if i < 0 {
		return liveFollow{}
	}
	t := m.main[i].(transcriptComp)
	v := t.bind(&ctx{m: m})
	lf := liveFollow{stream: v.streamFollows()}
	if f := v.topFrame(); f != nil {
		lf.frame = tailFollows(f.scroll >= v.frameMaxScroll(f), f.visual)
	}
	return lf
}

// keepFollowing pins the live transcript and its top drilled frame back to
// their tails when they followed before a change (follows, from liveFollows)
// that can resize the dock: a taller dock shrinks the viewport under a scroll
// that was at its bottom.
func (m *model) keepFollowing(follows liveFollow) {
	i := m.transcriptAt(isLive)
	if follows == (liveFollow{}) || i < 0 {
		return
	}
	t := m.main[i].(transcriptComp)
	v := t.bind(&ctx{m: m})
	if follows.stream {
		v.transcript.scroll = v.maxScroll()
	}
	if f := v.topFrame(); f != nil && follows.frame {
		f.scroll = v.frameMaxScroll(f)
	}
	m.main = m.main.replaceAt(i, t)
}

// fetchListedChangesCount fetches the live session's changes count when its
// workspace is listed and no fetch for it has been made: the tree listed it
// after the session opened.
func (m *model) fetchListedChangesCount() tea.Cmd {
	if !m.inSession() {
		return nil
	}
	ws, ok := m.sessionWorkspace(m.liveSessionID())
	if !ok || m.changeGens[ws] > 0 {
		return nil
	}
	return m.fetchChangesCount(ws)
}
