package tui

import (
	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
)

// pickerMaxHeight caps a picker's height, as crush's defaultDialogHeight does.
const pickerMaxHeight = 20

func pickerFrame(area uv.Rectangle) popupFrame {
	return popupFrame{width: min(area.Dx(), maxCardWidth), height: min(area.Dy(), pickerMaxHeight)}
}

// choicePicker asks the user to choose one of labels. info, if set, gives
// row i an info column from the model at each draw. Enter closes the picker
// and runs pick with the chosen row's index.
type choicePicker struct {
	popupID string
	itemKey string // the key of the picker's rows, set by newChoicePicker
	title   string
	labels  []string
	info    func(m *model, i int) string
	pick    func(c *ctx, i int) tea.Cmd
	cursor  int
}

// newChoicePicker is a choicePicker, with popup id popupID, of labels.
func newChoicePicker(popupID, title string, labels []string, pick func(c *ctx, i int) tea.Cmd) choicePicker {
	return choicePicker{popupID: popupID, itemKey: popupID + "-picker", title: title, labels: labels, pick: pick}
}

func (p choicePicker) id() string                            { return p.popupID }
func (p choicePicker) keySection() string                    { return "" }
func (p choicePicker) spins(*ctx) bool                       { return false }
func (p choicePicker) update(*ctx, tea.Msg) (popup, tea.Cmd) { return p, nil }

func (p choicePicker) handleKey(c *ctx, msg tea.KeyPressMsg) (popup, tea.Cmd) {
	switch msg.String() {
	case "esc":
		c.closePopup()
	case "up", "k":
		p.cursor = cursorUp(p.cursor)
	case "down", "j":
		p.cursor = cursorDown(p.cursor, len(p.labels))
	case "enter":
		c.closePopup()
		return p, p.pick(c, p.cursor)
	}
	return p, nil
}

func (p choicePicker) click(c *ctx, t hitTarget) (popup, tea.Cmd) {
	p.cursor = t.index
	return p.handleKey(c, enterKey)
}

func (p choicePicker) wheel(_ *ctx, d int) (popup, tea.Cmd) {
	p.cursor = cursorBy(p.cursor, d, len(p.labels))
	return p, nil
}

func (p choicePicker) draw(c *ctx, scr uv.Screen, _ uv.Rectangle) {
	area := c.m.mainRect()
	f := pickerFrame(area)
	f.title = p.title
	f.help = c.m.hints(f.innerWidth(), hint("enter", "select"), hint("esc", "cancel"))
	l := itemLines{key: p.itemKey}
	for i, label := range p.labels {
		info := ""
		if p.info != nil {
			info = p.info(c.m, i)
		}
		l.add(i, spawnChoiceRow(label, info, i == p.cursor, f.innerWidth()))
	}
	f.parts = l.window(f.bodyCtx(c), p.cursor, f.bodyHeight())
	c.hitRect(drawCenter(scr, area, f.render()))
}

func (p createPicker) id() string         { return "create" }
func (p createPicker) keySection() string { return "project-tree" }
func (p createPicker) spins(*ctx) bool    { return p.creating || p.listLoading() }

func (p createPicker) draw(c *ctx, scr uv.Screen, _ uv.Rectangle) {
	area := c.m.mainRect()
	f := pickerFrame(area)
	f.title = "New workspace in " + p.project
	f.titleInfo = p.titleInfo(c)
	f.help = c.m.hints(f.innerWidth(), p.footer(c)...)
	f.parts = []string{p.body(f.bodyCtx(c), f.innerWidth(), f.bodyHeight())}
	c.hitRect(drawCenter(scr, area, f.render()))
}

type retargetPicker struct {
	workspaceID string
	projectID   string
	label       string // the workspace's name, for the picker's title
	pick        branchPicker
}

func (r retargetPicker) id() string         { return "retarget" }
func (r retargetPicker) keySection() string { return "" }
func (r retargetPicker) spins(*ctx) bool    { return false }

func (r retargetPicker) handleKey(c *ctx, msg tea.KeyPressMsg) (popup, tea.Cmd) {
	if msg.String() == "esc" {
		c.closePopup()
		return r, nil
	}
	picked, cmd := r.pick.key(msg)
	if picked == nil {
		return r, cmd
	}
	c.closePopup()
	return r, c.m.setTargetCmd(r.workspaceID, picked.Name)
}

func (r retargetPicker) update(_ *ctx, msg tea.Msg) (popup, tea.Cmd) {
	switch msg := msg.(type) {
	case branchesMsg:
		if msg.projectID == r.projectID {
			r.pick.load(msg.branches, msg.err)
		}
	case tea.PasteMsg:
		return r, r.pick.paste(msg)
	}
	return r, nil
}

func (r retargetPicker) draw(c *ctx, scr uv.Screen, _ uv.Rectangle) {
	area := c.m.mainRect()
	f := pickerFrame(area)
	f.title = "Target for " + r.label
	if r.pick.current != "" {
		f.titleInfo = dimStyle.Render("· now " + r.pick.current)
	}
	f.help = c.m.hints(f.innerWidth(), r.footer()...)
	f.parts = []string{r.pick.view(f.bodyCtx(c), f.innerWidth(), f.bodyHeight(), false)}
	c.hitRect(drawCenter(scr, area, f.render()))
}

func (r retargetPicker) click(c *ctx, t hitTarget) (popup, tea.Cmd) {
	if t.index == r.pick.cursor {
		return r.handleKey(c, enterKey)
	}
	r.pick.cursor = t.index
	return r, nil
}

func (r retargetPicker) wheel(_ *ctx, d int) (popup, tea.Cmd) {
	r.pick.cursor = cursorBy(r.pick.cursor, d, len(r.pick.matches()))
	return r, nil
}

func (r retargetPicker) footer() []binding {
	return []binding{hint("enter", "select"), hint("esc", "cancel")}
}

func (m model) frontCreate() (createPicker, bool) {
	p, ok := m.popups.front().(createPicker)
	return p, ok
}

// createDone reports a create call's result: the tree selects the new
// workspace, and the picker that made the call closes or shows the error.
func (m model) createDone(msg createDoneMsg) (tea.Model, tea.Cmd) {
	c := &ctx{m: &m}
	comp, treeCmd := m.left.tree.update(c, msg)
	m.left.tree = comp.(projectTreeComp)
	pickCmd := m.updatePopupIn(c, msg)
	cmd := tea.Batch(treeCmd, pickCmd, m.apply(c))
	return m, cmd
}
