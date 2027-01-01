package tui

import tea "charm.land/bubbletea/v2"

type container int

const (
	mainPane container = iota
	leftSidebar
	rightSidebar
	sessionDock
)

// lit reports whether container k draws as focused: it has the keys and the
// terminal window has focus. Key handling reads m.focused alone.
func (m model) lit(k container) bool { return m.focused == k && !m.blurred }

// component is one thing a container shows. Components are values: a method
// that changes one returns the new value, and the container stores it.
type component interface {
	section() string
	raw(c *ctx) bool
	handleKey(c *ctx, msg tea.KeyPressMsg) (component, tea.Cmd, bool)
	update(c *ctx, msg tea.Msg) (component, tea.Cmd)
	view(c *ctx, w, h int) string
	footer(c *ctx) []binding
	spins(c *ctx) bool
	fullScreen(c *ctx) fullLevel
	close(c *ctx) tea.Cmd
	// offers is the focus manager's help and quit that the component takes now.
	offers(c *ctx) []binding
	// commands is the component's own bindings that act in its current state.
	commands(c *ctx) []binding
	layer() layer
	// pageStep is how many cards a half-page jump moves.
	pageStep(c *ctx) int
}

// layer is how a component stacks on the main pane.
type layer int

const (
	// baseLayer replaces what the main pane shows.
	baseLayer layer = iota
	// fileLayer is an open file: over the base, which stays in place.
	fileLayer
	// screenLayer is the live screen: a base of its own, over a file that stays
	// open.
	screenLayer
	// overLayer is the spawn flow: over the base and an open file, which stay
	// in place.
	overLayer
)

// flow is an overLayer flow that returns focus to backFocus when it ends.
type flow interface {
	component
	backFocus() container
	withBack(container) flow
}

// openFlow opens f over the main pane and focuses it.
func openFlow(c *ctx, f flow) {
	c.open(f.withBack(c.m.focused))
	c.focusOn(mainPane)
}

// endFlow closes the top flow f and returns focus to where it was.
func endFlow(c *ctx, f flow) {
	c.back()
	c.focusOn(f.backFocus())
}

// replaceFlow puts f in place of the open flow, if any, keeping its back focus.
func replaceFlow(c *ctx, f flow) bool {
	i := c.m.flowAt()
	if i < 0 {
		return false
	}
	c.m.main = c.m.main.replaceAt(i, f.withBack(c.m.main[i].(flow).backFocus()))
	return true
}

// beginFlow opens f in place of any flow already open. The reply that starts
// it can arrive while the live screen shows; f then waits under the screen,
// which keeps every key.
func beginFlow(c *ctx, f flow) {
	if replaceFlow(c, f) {
		return
	}
	m := c.m
	m.disarmRoot()
	if m.topScreen() < 0 {
		openFlow(c, f)
		return
	}
	top := len(m.main) - 1
	f = f.withBack(m.focused)
	m.focused = mainPane
	m.main = append(m.main[:top:top], f, m.main[top])
}

// topFlow is the index of the top component if it is a flow, or -1.
func (m model) topFlow() int {
	if _, ok := m.main.top().(flow); ok {
		return len(m.main) - 1
	}
	return -1
}

// flowAt is the index of the topmost flow, or -1.
func (m *model) flowAt() int {
	for i := len(m.main) - 1; i >= 0; i-- {
		if _, ok := m.main[i].(flow); ok {
			return i
		}
	}
	return -1
}

// updateAt hands msg to the main stack's component i, if any.
func (m model) updateAt(i int, msg tea.Msg) (model, tea.Cmd) {
	if i < 0 {
		return m, nil
	}
	c := &ctx{m: &m}
	comp, cmd := m.main[i].update(c, msg)
	m.main = m.main.replaceAt(i, comp)
	cmd = tea.Batch(cmd, m.apply(c))
	return m, cmd
}

// over reports whether the layer leaves the base under it in place.
func (l layer) over() bool { return l == fileLayer || l == overLayer }

// coversFile reports whether the layer leaves an open file under it open.
func (l layer) coversFile() bool { return l == screenLayer || l == overLayer }

// fullLevel is how much of the screen a component asks the frame for. Each
// level covers more than the one before it.
type fullLevel int

const (
	notFull fullLevel = iota
	// fullWidth spans the frame: no left sidebar and no margin. The title, the
	// footer, and the right sidebar stay.
	fullWidth
	// fullFrame spans the frame like fullWidth and also drops the right
	// sidebar. The title and the footer stay.
	fullFrame
	// fullTerminal takes the whole terminal; the component draws its own title.
	fullTerminal
)

// ctx is what a component sees of the model: state to read, and the changes
// it asks for. The model applies the changes after it stores the component's
// new value, so a change never overwrites that value.
type ctx struct {
	m       *model
	actions []action
	// area is the hit map area that a view draws into; nil outside a render.
	area   *hitArea
	dx, dy int
}

type actionKind int

const (
	actOpen actionKind = iota
	actBack
	actReplaceBase
	actReplaceFile
	actCloseFile
	actCloseOverlays
	actCloseScreen
	actFocus
	actFlash
	actRefreshSessions
	actHome
	actHomeList
	actOpenRow
	actFocusTree
	actOpenSession
	actStepDiff
	actTree
	actResizeTree
	actOpenPopup
	actClosePopup
	actClosePopupID
	actRunCommand
	actToggleStatus
	actClearStatus
	actCycleGroupBy
	actSetSessionFilter
	actGoToRow
	actRunNamed
	actLeaveSession
	actOpenWorkspace
	actRefreshLiveTranscript
)

type action struct {
	kind  actionKind
	comp  component
	focus container
	flash string
	id    string
	step  int
	op    treeOp
	pop   popup
}

func (c *ctx) open(comp component) { c.actions = append(c.actions, action{kind: actOpen, comp: comp}) }
func (c *ctx) back()               { c.actions = append(c.actions, action{kind: actBack}) }
func (c *ctx) focusOn(k container) { c.actions = append(c.actions, action{kind: actFocus, focus: k}) }
func (c *ctx) setFlash(s string)   { c.actions = append(c.actions, action{kind: actFlash, flash: s}) }
func (c *ctx) openPopup(p popup)   { c.actions = append(c.actions, action{kind: actOpenPopup, pop: p}) }
func (c *ctx) closePopup()         { c.actions = append(c.actions, action{kind: actClosePopup}) }

// closePopupID closes the popup id, in front or not, for a close
// that does not come from the popup's own keys.
func (c *ctx) closePopupID(id string) {
	c.actions = append(c.actions, action{kind: actClosePopupID, id: id})
}
func (c *ctx) runCommand(typed string) {
	c.actions = append(c.actions, action{kind: actRunCommand, id: typed})
}

// refreshSessions asks for a fresh session list. While disconnected it
// reconnects now instead, as a call over a dead connection does nothing.
func (c *ctx) refreshSessions() { c.actions = append(c.actions, action{kind: actRefreshSessions}) }

// runNamed runs command name the way the command line does, without its
// history.
func (c *ctx) runNamed(name string) {
	c.actions = append(c.actions, action{kind: actRunNamed, id: name})
}

func (c *ctx) replaceBase(comp component) {
	c.actions = append(c.actions, action{kind: actReplaceBase, comp: comp})
}

// replaceFile replaces the open file, which the spawn flow or the live screen
// can cover.
func (c *ctx) replaceFile(f fileComp) {
	c.actions = append(c.actions, action{kind: actReplaceFile, comp: f})
}

// closeScreen takes the live screen of attach termID off the main pane,
// wherever it is in the stack.
func (c *ctx) closeScreen(termID string) {
	c.actions = append(c.actions, action{kind: actCloseScreen, id: termID})
}

// closeFile takes the open file off the main pane, wherever it is under the
// top.
func (c *ctx) closeFile() { c.actions = append(c.actions, action{kind: actCloseFile}) }

// closeOverlays takes the open file and the spawn flow off the main pane, so
// the base under them shows.
func (c *ctx) closeOverlays() { c.actions = append(c.actions, action{kind: actCloseOverlays}) }

// home moves the tree cursor to the Home row and shows the view that Home
// remembers.
func (c *ctx) home() { c.actions = append(c.actions, action{kind: actHome}) }

// homeList shows Home's session list from anywhere, whatever view Home showed
// last.
func (c *ctx) homeList() { c.actions = append(c.actions, action{kind: actHomeList}) }

// openRow shows the view that tree row id remembers and focuses the main pane.
func (c *ctx) openRow(id string) { c.actions = append(c.actions, action{kind: actOpenRow, id: id}) }

// goToRow shows tree row id from anywhere: the tree drops its filter and
// unfolds the rows above id, then the main pane opens the row.
func (c *ctx) goToRow(id string) { c.actions = append(c.actions, action{kind: actGoToRow, id: id}) }

// leaveSession takes the live session off the main pane and shows a view that
// lists it: Home or its workspace ws under it, else ws, else Home. ws is empty
// for a session with no workspace.
func (c *ctx) leaveSession(ws string) {
	c.actions = append(c.actions, action{kind: actLeaveSession, id: ws})
}

// openSessionWorkspace shows the workspace view of the live session. A session
// with no listed workspace stays open.
func openSessionWorkspace(c *ctx) {
	ws, ok := c.m.sessionWorkspace(c.m.liveSessionID())
	if !ok {
		c.setFlash("session workspace is not listed")
		return
	}
	c.actions = append(c.actions, action{kind: actOpenWorkspace, id: ws})
}

// toggleStatusFilter toggles one status tile of scope's filter.
func (c *ctx) toggleStatusFilter(scope string, t tileStatus) {
	c.actions = append(c.actions, action{kind: actToggleStatus, id: scope, step: int(t)})
}

// clearStatusFilter shows every status in scope again.
func (c *ctx) clearStatusFilter(scope string) {
	c.actions = append(c.actions, action{kind: actClearStatus, id: scope})
}

// statusFilterKey runs a status tile key on scope's filter. It reports whether
// msg was one.
func (c *ctx) statusFilterKey(msg tea.KeyPressMsg, scope string) bool {
	switch {
	case c.m.matches(msg, listKeys.StatusBlocked):
		c.toggleStatusFilter(scope, tileBlocked)
	case c.m.matches(msg, listKeys.StatusWaiting):
		c.toggleStatusFilter(scope, tileWaiting)
	case c.m.matches(msg, listKeys.StatusWorking):
		c.toggleStatusFilter(scope, tileWorking)
	case c.m.matches(msg, listKeys.StatusClear):
		c.clearStatusFilter(scope)
	default:
		return false
	}
	return true
}

// statusFooter is the footer's status filter keys for scope.
func (m model) statusFooter(scope string) []binding {
	if m.statusFilterOn(scope) {
		return []binding{listKeys.StatusBlocked, helpAs(listKeys.StatusClear, "clear status")}
	}
	return []binding{listKeys.StatusBlocked}
}

// sharedSessionKeys are the session keys that a live transcript and the
// session dock both take (see sessionAction).
var sharedSessionKeys = []any{sessionKeys.Raw, sessionKeys.Tasks, sessionKeys.Info, sessionKeys.Subagents, sessionKeys.Shells, sessionKeys.Workspace, sessionKeys.Workflows}

// sessionAction runs one of sharedSessionKeys. It reports whether msg was one.
func sessionAction(c *ctx, msg tea.KeyPressMsg) (tea.Cmd, bool) {
	switch {
	case c.m.matches(msg, sessionKeys.Raw):
		return openLiveScreen(c), true
	case c.m.matches(msg, sessionKeys.Tasks):
		openTasks(c)
	case c.m.matches(msg, sessionKeys.Info):
		openInfo(c)
	case c.m.matches(msg, sessionKeys.Subagents):
		openRunning(c, runningSubagents)
	case c.m.matches(msg, sessionKeys.Shells):
		openRunning(c, runningShells)
	case c.m.matches(msg, sessionKeys.Workspace) && c.m.single == "":
		openSessionWorkspace(c)
	case c.m.matches(msg, sessionKeys.Workflows):
		openRunning(c, runningWorkflows)
	default:
		return nil, false
	}
	return nil, true
}

// refreshLiveTranscript fetches the open live transcript again in full.
func (c *ctx) refreshLiveTranscript() {
	c.actions = append(c.actions, action{kind: actRefreshLiveTranscript})
}

// cycleGroupBy steps the home sessions list to its next grouping.
func (c *ctx) cycleGroupBy() { c.actions = append(c.actions, action{kind: actCycleGroupBy}) }

func (c *ctx) setSessionFilter(q string) {
	c.actions = append(c.actions, action{kind: actSetSessionFilter, id: q})
}

// focusTree moves focus into the tree, with the cursor on the main pane's row.
func (c *ctx) focusTree() { c.actions = append(c.actions, action{kind: actFocusTree}) }

func (c *ctx) openSession(id string) {
	c.actions = append(c.actions, action{kind: actOpenSession, id: id})
}

// stepDiff opens the diff d places from the open one in the Changes tab.
func (c *ctx) stepDiff(d int) { c.actions = append(c.actions, action{kind: actStepDiff, step: d}) }

func (c *ctx) onTree(op treeOp) { c.actions = append(c.actions, action{kind: actTree, op: op}) }

func (c *ctx) resizeTree(d int) {
	c.actions = append(c.actions, action{kind: actResizeTree, step: d})
}

// backStack is the main pane's components; the last one shows. The first one
// is the root and is never popped.
type backStack []component

func (s backStack) top() component {
	if len(s) == 0 {
		return nil
	}
	return s[len(s)-1]
}

// under is the component below the top, which back shows.
func (s backStack) under() component {
	if len(s) < 2 {
		return nil
	}
	return s[len(s)-2]
}

func (s backStack) push(c component) backStack { return append(s[:len(s):len(s)], c) }

func (s backStack) pop() (backStack, component) {
	if len(s) <= 1 {
		return s, nil
	}
	return s[: len(s)-1 : len(s)-1], s[len(s)-1]
}

func (s backStack) replaceTop(c component) backStack {
	if len(s) == 0 {
		return backStack{c}
	}
	return s.replaceAt(len(s)-1, c)
}

func (s backStack) removeAt(i int) backStack { return append(s[:i:i], s[i+1:]...) }

func (s backStack) replaceAt(i int, c component) backStack {
	out := append(backStack(nil), s...)
	out[i] = c
	return out
}

// leavesSingle reports whether a would take a single-session TUI off its
// session. Such actions are dropped, whichever key or click asked for them.
func (m model) leavesSingle(a action) bool {
	if m.single == "" {
		return false
	}
	switch a.kind {
	case actHome, actHomeList, actOpenRow, actGoToRow, actLeaveSession, actFocusTree:
		return true
	case actOpenSession:
		return a.id != m.single
	}
	return false
}

// showHomeList shows Home's session list as the only main view, with
// the tree cursor on the Home row and the main pane focused.
func (m *model) showHomeList() tea.Cmd {
	home := m.homePane()
	m.left.tree.cursor = 0
	cmd := m.resetMain(func() component { return home })
	m.focused = mainPane
	return cmd
}

// atHomeList reports whether Home's session list is the only main view, with
// the main pane focused and the tree cursor on the Home row.
func atHomeList(m model) bool {
	_, home := m.baseComp().(homeComp)
	return home && len(m.main) == 1 && m.focused == mainPane && m.left.tree.cursor == 0
}

func (m *model) apply(c *ctx) tea.Cmd {
	var cmds []tea.Cmd
	for _, a := range c.actions {
		if m.leavesSingle(a) {
			continue
		}
		switch a.kind {
		case actOpen:
			m.main = m.main.push(a.comp)
		case actBack:
			cmds = append(cmds, m.popMain(c))
		case actReplaceBase:
			m.underOverlays(func() {
				if old := m.main.top(); old != nil {
					cmds = append(cmds, old.close(c))
				}
				m.main = m.main.replaceTop(a.comp)
			})
		case actReplaceFile:
			if i := m.fileAt(); i >= 0 {
				cmds = append(cmds, m.main[i].close(c))
				m.main = m.main.replaceAt(i, a.comp)
			}
		case actCloseFile:
			if i := m.fileAt(); i >= 0 {
				cmds = append(cmds, m.main[i].close(c))
				m.main = m.main.removeAt(i)
			}
		case actCloseOverlays:
			cmds = append(cmds, m.closeOverlays(c))
		case actCloseScreen:
			if i := m.screenAt(a.id); i >= 0 {
				cmds = append(cmds, m.main[i].close(c))
				m.main = m.main.removeAt(i)
			}
		case actFocus:
			m.focused = a.focus
			if m.idleComposerActive() {
				m.sizeIdleReply()
			}
		case actFlash:
			m.flash = a.flash
		case actRefreshSessions:
			if m.reconnecting {
				m.client.Reconnect()
			} else {
				m.refreshes++
				refresh := m.refreshCmd()
				cmds = append(cmds, func() tea.Msg { refresh(); return sessionsRefreshedMsg{} })
			}
		case actHome:
			m.left.tree.cursor = 0
			cmds = append(cmds, m.openRow(homeRowID))
		case actHomeList:
			cmds = append(cmds, m.closeOverlays(c), m.showHomeList())
		case actOpenRow:
			cmds = append(cmds, m.openRow(a.id))
		case actGoToRow:
			m.left.tree.revealRow(a.id)
			cmds = append(cmds, m.openRow(a.id))
		case actLeaveSession:
			// Back pops to the view under the session if that view lists it:
			// Home, or the session's workspace, even if the tree no longer lists
			// it. A session with no listed workspace also pops to a view that is
			// not a tree row's pane.
			under := m.main.under()
			listed := m.workspaceListed(a.id)
			var pop bool
			switch u := under.(type) {
			case homeComp:
				pop = true
			case workspaceComp:
				pop = u.ws == a.id
			default:
				pop = !listed && under != nil && !isRowPane(under)
			}
			if pop {
				cmds = append(cmds, m.popMain(c))
				break
			}
			// Else show the session's workspace, or a fresh Home for a session
			// with no listed workspace. openRow(homeRowID) does not fit: it
			// skips a live session that already maps to the Home row, and
			// restores the view Home remembers, which can be this session.
			if listed {
				cmds = append(cmds, m.showWorkspace(c, a.id))
				m.focused = mainPane
			} else {
				cmds = append(cmds, m.showHomeList())
			}
		case actOpenWorkspace:
			cmds = append(cmds, m.showWorkspace(c, a.id))
			m.focused = mainPane
		case actFocusTree:
			m.focusTree()
		case actOpenSession:
			res, cmd := m.enterSession(a.id)
			*m = res
			cmds = append(cmds, cmd)
		case actStepDiff:
			res, cmd := m.stepDiff(a.step)
			*m = res.(model)
			cmds = append(cmds, cmd)
		case actTree:
			tc := &ctx{m: m}
			var cmd tea.Cmd
			m.left.tree, cmd = m.left.tree.run(tc, a.op)
			cmds = append(cmds, cmd, m.apply(tc))
		case actResizeTree:
			m.left = m.left.resize(&ctx{m: m}, a.step)
		case actOpenPopup:
			m.popups = m.popups.open(a.pop)
		case actClosePopup:
			m.popups = m.popups.closeFront()
		case actClosePopupID:
			m.popups = m.popups.close(a.id)
		case actRunCommand:
			res, cmd := m.runCmdLine(a.id)
			*m = res.(model)
			cmds = append(cmds, cmd)
		case actRunNamed:
			res, cmd := m.runSequence([]keyPress{pressOf(cmdMsg(a.id))}, nil, nil)
			*m = res.(model)
			cmds = append(cmds, cmd)
		case actToggleStatus:
			m.toggleStatusFilter(a.id, tileStatus(a.step))
		case actClearStatus:
			m.clearStatusFilter(a.id)
		case actCycleGroupBy:
			m.cycleGroupBy()
		case actSetSessionFilter:
			m.setSessionFilter(a.id)
		case actRefreshLiveTranscript:
			cmds = append(cmds, m.refreshLive())
		}
	}
	c.actions = nil
	return tea.Batch(cmds...)
}

func (m *model) popMain(c *ctx) tea.Cmd {
	var popped component
	if m.main, popped = m.main.pop(); popped == nil {
		return nil
	}
	m.forgetBack(popped)
	return popped.close(c)
}

func (m model) baseTop() int {
	i := len(m.main)
	for i > 0 && m.main[i-1].layer().over() {
		i--
	}
	return i
}

func (m *model) baseComp() component {
	if i := m.baseTop(); i > 0 {
		return m.main[i-1]
	}
	return nil
}

// closeOverlays closes the layers over the base view, such as an open file.
func (m *model) closeOverlays(c *ctx) tea.Cmd {
	b := m.baseTop()
	var cmds []tea.Cmd
	for _, comp := range m.main[b:] {
		cmds = append(cmds, comp.close(c))
	}
	m.main = m.main[:b:b]
	return tea.Batch(cmds...)
}

// underOverlays keeps an open file across a switch of the component under it,
// until syncSidebar drops the file for another workspace.
func (m *model) underOverlays(change func()) {
	i := m.baseTop()
	over := m.main[i:]
	m.main = m.main[:i:i]
	change()
	m.main = append(m.main[:len(m.main):len(m.main)], over...)
}

func (m *model) resetMain(root func() component) tea.Cmd {
	c := &ctx{m: m}
	var cmds []tea.Cmd
	m.underOverlays(func() {
		for _, comp := range m.main {
			cmds = append(cmds, comp.close(c))
		}
		m.main = backStack{root()}
	})
	return tea.Batch(append(cmds, m.apply(c))...)
}

// showWorkspace shows workspace ws. If the view under the top is ws, it pops to
// that view, so that the back stack does not keep a second copy of it.
func (m *model) showWorkspace(c *ctx, ws string) tea.Cmd {
	if u, ok := m.main.under().(workspaceComp); ok && u.ws == ws {
		return m.popMain(c)
	}
	m.left.tree.revealRow(ws)
	return m.resetMain(func() component { return workspaceComp{ws: ws} })
}

func (m *model) enterMain(comp component) {
	m.disarmRoot()
	m.underOverlays(func() { m.main = m.main.push(comp) })
}

func (m model) inSession() bool {
	t, ok := m.baseComp().(transcriptComp)
	return ok && t.live
}
