package tui

import (
	"context"
	"encoding/json"
	"log"
	"maps"
	"slices"
	"sort"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/glamour/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/client"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/shell"
	"github.com/MunifTanjim/argus/internal/tmux"
)

func (m model) Init() tea.Cmd {
	if t, ok := m.baseComp().(transcriptComp); ok && m.viewer {
		return tea.Batch(m.fetchHistTranscript(t.history.addr(), false), m.kittyCheckCmd(), tea.Raw(ansi.SetModeLightDark))
	}
	// A single session reaches no terminals list. It still loads the projects:
	// the session's workspace and its setup state come from them.
	cmds := []tea.Cmd{m.startCmd, m.refreshCmd(), m.fetchProjects(), m.kittyCheckCmd(), tea.Raw(ansi.SetModeLightDark)}
	if m.single == "" {
		cmds = append(cmds, m.loadTerminalsCmd())
	}
	return tea.Batch(cmds...)
}

// refreshCmd asks the node to rescan; results stream back as registry events.
func (m model) refreshCmd() tea.Cmd {
	client := m.client
	return func() tea.Msg {
		_ = client.Call(api.MethodSessionsRefresh, nil, nil)
		return nil
	}
}

// resyncCmd fetches the authoritative session list after a reconnect (so sessions
// removed while disconnected are dropped).
func (m *model) resyncCmd() tea.Cmd {
	m.resyncGen++
	gen, client := m.resyncGen, m.client
	return func() tea.Msg {
		var sessions []session.Session
		if err := client.Call(api.MethodSessionsList, nil, &sessions); err != nil {
			return nil
		}
		return resyncedMsg{gen: gen, sessions: sessions}
	}
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	res, cmd := m.update(msg)
	next, ok := res.(model)
	if !ok {
		return res, cmd
	}
	next.syncHistoryPopups()
	next, mem := next.syncMemory()
	next = next.repairFocus()
	next = next.leaveTree(m.focused)
	next = next.followFocused(m)
	next = next.syncDock()
	next, sync := next.syncSidebar()
	next.pinFollowing()
	next.holdSelection()
	next = next.syncHover()
	spin := next.maybeSpin()
	return next, tea.Batch(cmd, mem, sync, spin, next.syncScreenSize())
}

func (m model) syncSidebar() (model, tea.Cmd) {
	ws := m.currentWorkspace()
	var drop tea.Cmd
	if f, ok := m.openFile(); ok && ws != m.right.fileTree.ws && f.ws != ws {
		c := &ctx{m: &m}
		c.closeFile()
		drop = m.apply(c)
	}
	c := &ctx{m: &m}
	var cmd tea.Cmd
	m.right, cmd = m.right.show(c, ws)
	cmd = tea.Batch(drop, cmd, m.apply(c))
	return m, cmd
}

// updateBatch applies the messages of a batch in order.
func (m model) updateBatch(msgs eventBatchMsg) (tea.Model, tea.Cmd) {
	var cur tea.Model = m
	cmds := make([]tea.Cmd, 0, len(msgs))
	for _, msg := range msgs {
		mm, ok := cur.(model)
		if !ok {
			break
		}
		var cmd tea.Cmd
		cur, cmd = mm.update(msg)
		cmds = append(cmds, cmd)
	}
	return cur, tea.Batch(cmds...)
}

func (m model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg.(type) {
	case tea.FocusMsg:
		m.blurred = false
	case tea.BlurMsg:
		m.blurred = true
		return m, nil
	}
	if next, cmd, ok := m.themeReply(msg); ok {
		return next, cmd
	}
	switch msg := msg.(type) {
	case eventBatchMsg:
		return m.updateBatch(msg)
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		// Markdown wrap width changed; drop cached renderers/output.
		m.render.mdRenderers = make(map[int]*glamour.TermRenderer)
		m.render.mdCache = make(map[string]string)
		if m.idleComposerActive() {
			m.sizeIdleReply()
		}
		return m, nil
	case tea.KeyPressMsg:
		return m.handleKey(msg)
	case keyTimeoutMsg:
		return m.keyTimeout(msg)
	case tea.KeyboardEnhancementsMsg:
		m.kittyKeys = msg.SupportsKeyDisambiguation()
		return m, nil
	case kittyCheckMsg:
		return m.kittyCheck(), nil
	case wheelMsg:
		return m.mouseWheel(msg)
	case tea.MouseClickMsg:
		if m.liveScreenTakesWheel() {
			if a, ok := m.besideScreen(msg.Mouse()); ok {
				return m.clickBesideScreen(msg.Mouse(), a)
			}
			return m.screenMouse(msg.Mouse(), mousePress)
		}
		return m.mouseClick(msg.Mouse())
	case tea.MouseMotionMsg:
		if m.liveScreenTakesWheel() && m.drag == dragNone {
			return m.screenMouse(msg.Mouse(), mouseDrag)
		}
		return m.mouseMotion(msg.Mouse())
	case tea.MouseReleaseMsg:
		if m.liveScreenTakesWheel() && m.drag == dragNone {
			return m.screenMouse(msg.Mouse(), mouseRelease)
		}
		return m.mouseRelease(msg.Mouse())
	case tea.PasteMsg:
		switch {
		case msg.Content == "" && (len(m.popups) > 0 || m.redactTyping() || m.topScreen() >= 0 || m.topFlow() >= 0):
			// Only the input takes an empty paste: it attaches a clipboard image.
		case len(m.popups) > 0:
			return m.updatePopup(msg)
		case m.redactTyping():
			return m.updateTranscript(msg, isHistory)
		case m.topScreen() >= 0:
			return m.updateScreen(m.topScreen(), msg)
		case m.topFlow() >= 0:
			return m.updateAt(m.topFlow(), msg)
		case m.dockFocused():
			return m.pasteDock(msg)
		}
	case notificationMsg:
		cmd := m.applyEvent(api.Notification(msg))
		return m, cmd
	case connStateMsg:
		m.nodeVias = linkVias(m.client)
		m.linkFailures = nodeLinkFailures(m.client)
		if msg.connected {
			// Reconnected: resync authoritatively; live events resume on their own.
			m.reconnecting = false
			cmd := tea.Batch(m.resyncCmd(), m.loadProjects(), m.loadTerminalsCmd())
			if c := m.resubscribeLive(""); c != nil {
				cmd = tea.Batch(cmd, c, m.fetchTasks(m.liveSessionID()))
			}
			return m, cmd
		}
		m.reconnecting = true // keep the last-known list visible meanwhile
		return m.updateScreens(msg)
	case dropResyncMsg:
		cmd := m.resyncDropped(msg)
		return m, cmd
	case linksChangedMsg:
		m.nodeVias = linkVias(m.client)
		m.linkFailures = nodeLinkFailures(m.client)
		m.screenShares.linksChanged()
		return m, nil
	case sessionsRefreshedMsg:
		m.refreshes--
		return m, nil
	case resyncedMsg:
		if msg.gen != m.resyncGen {
			return m, nil
		}
		return m.update(msg.sessions)
	case sessionsReplacedMsg:
		sel := m.rootSessionID() // before the workspace list re-sorts
		m.sessions = make(map[string]session.Session, len(msg))
		for _, s := range msg {
			m.sessions[s.ID] = s
		}
		follow := m.followSingle()
		m.dock.pruneReplyDrafts(m.sessions)
		maps.DeleteFunc(m.completions, func(id string, _ map[byte][]api.PromptCompletion) bool {
			_, ok := m.sessions[id]
			return !ok
		})
		m.syncRunning()
		m.syncTasks()
		m.syncInfo()
		m.refilter(sel)
		return m, follow
	case transcriptMsg:
		if msg.err != nil {
			delete(m.syncSince, msg.subID)
		}
		return m.updateTranscript(msg, streamsSession(msg.id))
	case histProjectsMsg, histSessionsMsg:
		return m.updateHistory(msg)
	case projectsTreeMsg:
		res, cmd := m.updateTree(msg)
		res, file := res.(model).updateFile(msg)
		res, hist := res.(model).updateHistory(msg)
		mm := res.(model)
		mm.refilter(mm.rootSessionID()) // project and workspace sections read the tree
		return mm, tea.Batch(cmd, file, hist, mm.fetchListedChangesCount())
	case removeConfirmedMsg:
		return m.updateTree(msg)
	case projectsActionMsg:
		if msg.reloadChanges && msg.err == nil {
			m.right.changes.reload()
		}
		return m.updateTree(msg)
	case branchesMsg, prsMsg, issuesMsg:
		return m.updatePopup(msg)
	case createDoneMsg:
		return m.createDone(msg)
	case changedFilesMsg, commitsMsg, commitFilesMsg, listDirMsg:
		if msg, ok := msg.(changedFilesMsg); ok {
			m.countChangedFiles(msg)
		}
		c := &ctx{m: &m}
		var cmd tea.Cmd
		m.right, cmd = m.right.update(c, msg)
		cmd = tea.Batch(cmd, m.apply(c))
		return m, cmd
	case wsDiffMsg, readFileMsg, setupLogMsg, setupLogTickMsg:
		return m.updateFile(msg)
	case histTranscriptMsg:
		return m.updateTranscript(msg, reads(msg.addr))
	case histSubagentMsg:
		return m.updateTranscript(msg, reads(msg.addr))
	case workflowMsg:
		return m.updateTranscript(msg, func(t transcriptComp) bool { return t.owner() == msg.owner })
	case workflowTickMsg:
		return m.updateTranscript(msg, func(t transcriptComp) bool { return t.owner() == msg.owner })
	case toolDetailMsg:
		return m.updateTranscript(msg, func(t transcriptComp) bool {
			return t.owner() == msg.owner && t.toolBodies[msg.toolID].loading
		})
	case transcriptDeltaMsg:
		return m.updateDelta(msg)
	case transcriptPrefetchMsg:
		m.applyPrefetch(msg)
		return m, nil
	case diskSaveDueMsg:
		return m, m.diskSaveCmd(msg)
	case syncDueMsg:
		return m, nil // Update's maybeSpin starts the syncing spinner
	case spawnNodesMsg:
		nodes := msg.nodes
		if msg.err != nil { // no gateway node list (plain local node); nodeID stays empty
			nodes = nil
		}
		return m.beginSpawn(nodes, msg.projects)
	case spawnAgentsMsg, spawnModelsMsg, dirsDueMsg, dirsMsg:
		return m.updateAt(m.flowAt(), msg)
	case addProjectNodesMsg:
		return m.beginAddProject(msg.nodes)
	case projectAddedMsg:
		return m.updateTree(msg)
	case spawnResultMsg:
		if msg.err != nil {
			m.flash = "spawn failed: " + msg.err.Error()
		}
		return m, nil
	case terminalsMsg:
		m.terminalsDone = true
		m.terminalsErr = msg.err
		if msg.err == nil {
			m.terminals = mergeTerminals(m.terminals, msg.list, msg.failed)
		}
		if msg.nodes != nil {
			m.nodeInfo = msg.nodes
		}
		t, ok := m.baseComp().(terminalsComp)
		if !ok {
			return m, nil
		}
		c := &ctx{m: &m}
		var cmd tea.Cmd
		switch {
		case t.ws != "" && !m.wsHasTerminals(t.ws):
			openWorkspaceSessions(c, t.ws)
		case t.nodeID != "" && !m.nodeHasTerminals(t.nodeID):
			cmd = openNodeSummary(c, t.nodeID)
		case t.onHome() && !m.hasTerminalsTab():
			c.replaceBase(m.homePane())
		default:
			return m, nil
		}
		cmd = tea.Batch(cmd, m.apply(c))
		return m, cmd
	case hostInfoMsg, hostTickMsg, hostWakelockMsg:
		return m.updateHost(msg)
	case screenShareOpenedMsg, screenShareTickMsg:
		return m.updateScreenShare(msg)
	case upgradeCheckMsg, upgradeDoneMsg:
		return m.updateUpgrade(msg)
	case settingsMsg:
		return m.updateSettings(msg)
	case pairTickMsg:
		return m.updatePairTick(msg)
	case settingsReconnectedMsg:
		return m.settingsReconnected(msg)
	case terminalActionMsg:
		return m.updateTerminals(msg)
	case promptCompleteMsg:
		return m.updatePromptComplete(msg)
	case inputSentMsg:
		return m.inputSent(msg)
	case clipImageMsg:
		return m.updateClipImage(msg)
	case clipTextMsg:
		return m.updateClipText(msg)
	case uploadDoneMsg:
		return m.updateUploadDone(msg)
	case respondResultMsg:
		if msg.err != nil {
			m.flash = "respond failed: " + msg.err.Error()
		}
		return m, nil
	case killCountMsg:
		if m.killCounts == nil {
			m.killCounts = map[string]killCountMsg{}
		}
		m.killCounts[msg.id] = msg
		return m, nil
	case killResultMsg:
		if msg.err != nil {
			m.flash = "kill failed: " + msg.err.Error()
		}
		return m, nil
	case sessionRenameResultMsg:
		if msg.err != nil {
			m.flash = "rename failed: " + msg.err.Error()
		} else if msg.applied {
			m.flash = "renamed to " + msg.name
		} else {
			m.flash = "rename to " + msg.name + " sent"
		}
		return m, nil
	case changesCountMsg:
		m.setChangesCount(msg)
		return m, nil
	case tasksMsg:
		if msg.err == nil && msg.gen == m.taskGens[msg.sessionID] {
			if m.tasks == nil {
				m.tasks = map[string][]api.Task{}
			}
			m.tasks[msg.sessionID] = msg.tasks
		}
		m.syncTasks()
		return m, nil
	case resumeResultMsg:
		if msg.err != nil {
			m.flash = "resume failed: " + msg.err.Error()
			return m, nil
		}
		return m.enterSession(msg.sessionID)
	case exportDoneMsg:
		if msg.err != nil {
			m.flash = "export failed: " + msg.err.Error()
		} else {
			m.flash = "exported: " + msg.path
		}
		return m, nil
	case redactPreparedMsg, redactDoneMsg:
		return m.updateTranscript(msg, isHistory)
	case termOpenedMsg:
		return m.updateScreen(m.screenAt(msg.termID), msg)
	case screenRepaintMsg:
		return m, nil
	case logTickMsg:
		// Returning re-renders, which re-reads the log buffer.
		return m, nil
	case jumpResultMsg:
		// On success the client has already switched away; only surface failures.
		if msg.err != nil {
			m.flash = "jump failed: " + msg.err.Error()
		}
	case spinTickMsg:
		m.spinning = false
		m.spin++
		return m, nil
	}
	return m, nil
}

func (m model) idleComposerActive() bool {
	return m.dockFocused() && m.composing()
}

func spinTickCmd() tea.Cmd {
	return tea.Tick(150*time.Millisecond, func(time.Time) tea.Msg { return spinTickMsg{} })
}

// anyWorking reports whether any session is actively working (so the list spinner
// has something to animate).
func (m model) anyWorking() bool {
	for _, s := range m.sessions {
		if s.Status == session.StatusWorking {
			return true
		}
	}
	return false
}

// maybeSpin re-arms the spinner tick, which stops itself (see spinTickMsg).
func (m *model) maybeSpin() tea.Cmd {
	if m.spinning || !m.spinShown() {
		return nil
	}
	m.spinning = true
	return spinTickCmd()
}

// sendInputCmd sends text with the images it uses. The reply carries text and
// imgs as typed, so a failure restores the draft as it was; the image bytes
// let a lost upload be redone.
func (m model) sendInputCmd(id, text string, imgs []draftImage) tea.Cmd {
	client := m.client
	return func() tea.Msg {
		p := api.InputParams{SessionID: id, Text: text, Submit: true, Prepare: true}
		if len(imgs) == 0 {
			err := client.Call(api.MethodSessionInput, p, nil)
			return inputSentMsg{err: err, id: id, text: text}
		}
		p.Text, p.Attachments = buildInput(text, imgs), uploadIDs(imgs)
		res, imgs, err := sendWithImages(client, p, imgs)
		return inputSentMsg{err: err, id: id, text: text, warning: res.Warning, images: imgs}
	}
}

func (m model) spawnCmd(p api.SpawnParams) tea.Cmd {
	client := m.client
	return func() tea.Msg {
		err := client.Call(api.MethodSessionSpawn, p, nil)
		return spawnResultMsg{err: err} // a successful spawn surfaces via registry events
	}
}

func (m model) resumeCmd(nodeID, agent, agentSessionID, cwd string) tea.Cmd {
	client := m.client
	return func() tea.Msg {
		var res api.ResumeResult
		err := client.Call(api.MethodSessionResume, api.ResumeParams{
			NodeID: nodeID, Agent: agent, AgentSessionID: agentSessionID, Cwd: cwd,
		}, &res)
		return resumeResultMsg{sessionID: res.SessionID, err: err}
	}
}

// fetchSpawnAgents probes the chosen node for launchable agents. Empty nodeID
// (single-node setup) routes to the sole node.
func (m model) fetchSpawnAgents(nodeID string) tea.Cmd {
	client := m.client
	return func() tea.Msg {
		var res api.AgentsListResult
		err := client.Call(api.MethodAgentsList, api.AgentsListParams{NodeID: nodeID}, &res)
		spawnable := make([]api.AgentInfo, 0, len(res.Agents))
		for _, a := range res.Agents {
			if a.Spawnable {
				spawnable = append(spawnable, a)
			}
		}
		return spawnAgentsMsg{nodeID: nodeID, agents: spawnable, err: err}
	}
}

// fetchSpawnModels asks the node which models agent offers. A node too old to
// know agent.model.list reads as an agent without a list.
func (m model) fetchSpawnModels(nodeID, agent string) tea.Cmd {
	client := m.client
	return func() tea.Msg {
		var res api.AgentModelListResult
		err := client.Call(api.MethodAgentModelList, api.AgentModelListParams{NodeID: nodeID, Agent: agent}, &res)
		if api.IsMethodNotFound(err) {
			err = nil
		}
		return spawnModelsMsg{nodeID: nodeID, agent: agent, models: res.Models, err: err}
	}
}

// newSessionCmd asks server.info which nodes can be spawn targets (gateway →
// every node; plain local → just itself). A call error yields no nodes, leaving
// node_id empty for an immediate local spawn.
func (m model) newSessionCmd() tea.Cmd {
	client := m.client
	return func() tea.Msg {
		var info api.ServerInfo
		err := client.Call(api.MethodServerInfo, nil, &info)
		var projects []session.HistoryProject
		_ = client.Call(api.MethodSessionsHistoryProjects, nil, &projects)
		return spawnNodesMsg{nodes: info.Nodes, projects: projects, err: err}
	}
}

func (m model) killCmd(id string) tea.Cmd {
	client := m.client
	return func() tea.Msg {
		// On success, registry events remove the session.
		return killResultMsg{err: client.Call(api.MethodSessionKill, api.SessionRef{SessionID: id}, nil)}
	}
}

func (m model) renameSessionCmd(id, name string) tea.Cmd {
	client := m.client
	return func() tea.Msg {
		var res api.SessionRenameResult
		err := client.Call(api.MethodSessionRename, api.SessionRenameParams{SessionID: id, Name: name}, &res)
		return sessionRenameResultMsg{name: res.Name, applied: res.Applied, err: err}
	}
}

// nodeCameOnline loads again what the TUI pulls from a node whose channel
// opened after the client connected: the load on connect did not reach it.
// The session list is fetched again too: the connect resync can reply after
// the node replayed its sessions, and drop them. Those replayed sessions
// existed and were online, so their return does not resubscribe a live
// stream on the node; this does.
func (m *model) nodeCameOnline(n api.Notification) tea.Cmd {
	var ev api.NodeEvent
	if n.Decode(&ev) != nil || ev.Type != api.NodeEventOnline {
		return nil
	}
	cmds := []tea.Cmd{m.resyncCmd(), m.loadProjects(), m.loadTerminalsCmd()}
	live := m.liveSessionID()
	if nodeID, _, ok := session.SplitCompositeID(live); ok && nodeID == ev.Node.ID {
		if c := m.resubscribeLive(""); c != nil {
			cmds = append(cmds, c, m.fetchTasks(live))
		}
	}
	return tea.Batch(cmds...)
}

func (m *model) applyEvent(n api.Notification) tea.Cmd {
	if n.Method == api.MethodEventsDropped {
		return m.scheduleDropResync(n)
	}
	if n.Method == api.MethodNodeEvent {
		return m.nodeCameOnline(n)
	}
	if n.Method == api.MethodProjectChanged {
		return m.loadProjects()
	}
	if n.Method == api.MethodTerminalChanged {
		return m.loadTerminalsCmd()
	}
	if n.Method == api.MethodTerminalOutput {
		var o api.TerminalOutput
		if n.Decode(&o) != nil {
			return nil
		}
		var cmd tea.Cmd
		*m, cmd = m.updateScreen(m.screenAt(o.TermID), o)
		return cmd
	}
	if n.Method == api.MethodTerminalExited {
		var o api.TerminalExited
		if json.Unmarshal(n.Params, &o) != nil {
			return nil
		}
		var cmd tea.Cmd
		*m, cmd = m.updateScreen(m.screenAt(o.TermID), o)
		return cmd
	}
	if n.Method == api.MethodTranscriptDelta {
		var d api.TranscriptDelta
		if json.Unmarshal(n.Params, &d) != nil {
			return nil
		}
		i := m.transcriptAt(streams(d.SubID)) // only an open live transcript's stream
		if i < 0 {
			return nil
		}
		ref := m.main[i].(transcriptComp).activeSub
		return func() tea.Msg { return transcriptDeltaMsg{ref: ref, delta: d} }
	}
	if n.Method == api.MethodTasksChanged {
		var d api.TasksChanged
		if json.Unmarshal(n.Params, &d) != nil {
			return nil
		}
		i := m.transcriptAt(sessionStream(d.SubID))
		if i < 0 {
			return nil
		}
		return m.fetchTasks(m.main[i].(transcriptComp).sessionID)
	}
	if n.Method != api.MethodSessionEvent {
		return nil
	}
	var ev registry.Event
	if err := json.Unmarshal(n.Params, &ev); err != nil {
		return nil
	}
	sel := m.rootSessionID() // before the workspace list re-sorts
	var cmd tea.Cmd
	switch ev.Type {
	case registry.EventAdded, registry.EventUpdated:
		// Ring the terminal bell once on the edge into awaiting-input.
		prev, existed := m.sessions[ev.Session.ID]
		// A single-session TUI rings and prefetches for its own session only.
		shown := m.showsSession(ev.Session)
		if shown && ev.Session.Status == session.StatusAwaitingInput &&
			(!existed || prev.Status != session.StatusAwaitingInput) {
			cmd = bellCmd()
		}
		m.sessions[ev.Session.ID] = ev.Session
		cmd = tea.Batch(cmd, m.refetchWorkflows(prev, ev.Session))
		if shown && awaitsNewInput(prev, existed, ev.Session) {
			cmd = tea.Batch(cmd, m.prefetchTranscriptCmd(ev.Session.ID))
		}
		// A session in a workspace the tree lacks means a new repo or worktree.
		if ws := ev.Session.WorkspaceID; ws != "" && shown {
			cmd = tea.Batch(cmd, m.left.tree.loadMissing(m.client, ws))
		}
		// An agent that stops working has likely changed files in its workspace.
		if existed && prev.Status == session.StatusWorking && ev.Session.Status != session.StatusWorking {
			if ws := ev.Session.WorkspaceID; ws != "" && ws == m.right.changes.ws && m.right.changes.files != nil {
				var refresh tea.Cmd
				m.right.changes, refresh = m.right.changes.refresh(&ctx{m: m})
				cmd = tea.Batch(cmd, refresh)
			}
			if ws, ok := m.sessionWorkspace(ev.Session.ID); ok && ev.Session.ID == m.liveSessionID() {
				cmd = tea.Batch(cmd, m.fetchChangesCount(ws))
			}
		}
		// /clear swaps the open session's transcript in place; re-subscribe so the
		// stale (pre-clear) stream is dropped and the new file streams from the start.
		// Each new stream refetches the tasks: the node signals them only as
		// their count rises, so a /clear or a change while the stream was lost
		// goes unsignaled.
		if c := m.resubscribeOnClear(prev, existed, ev.Session); c != nil {
			cmd = tea.Batch(cmd, c, m.fetchTasks(ev.Session.ID))
		} else if (!existed || prev.Offline) && !ev.Session.Offline {
			// A restarted node drops its subscriptions while this client's link
			// stays up; its sessions come back online, or re-listed when a
			// gateway restart outran the node's return.
			if c := m.resubscribeLive(ev.Session.ID); c != nil {
				cmd = tea.Batch(cmd, c, m.fetchTasks(ev.Session.ID))
			}
		}
	case registry.EventRemoved:
		gone, ok := m.sessions[ev.Session.ID]
		if !ok {
			gone = ev.Session
		}
		cmd = m.refetchRemovedWorkflows(gone)
		delete(m.sessions, ev.Session.ID)
		delete(m.dock.drafts, ev.Session.ID)
		delete(m.completions, ev.Session.ID)
		delete(m.tasks, ev.Session.ID)
		delete(m.taskGens, ev.Session.ID) // a late reply's gen no longer matches
	}
	cmd = tea.Batch(cmd, m.followSingle())
	m.syncPromptDraft() // reset a stale draft if the open session's prompt changed
	m.syncRunning()
	m.syncTasks()
	m.syncInfo()
	m.refilter(sel)
	return cmd
}

// bellCmd rings the terminal bell via BEL on stderr (outside the alt-screen frame,
// so it doesn't disturb the UI).
func bellCmd() tea.Cmd {
	return func() tea.Msg {
		shell.StdErr("\a")
		return nil
	}
}

// refilter rebuilds the session order and puts the cursor on sel. Callers
// read sel before they change m.sessions: the workspace list sorts
// m.sessions on read.
func (m *model) refilter(sel string) {
	m.order = m.order[:0]
	for id, s := range m.sessions {
		if m.shows(s) {
			m.order = append(m.order, id)
		}
	}
	secs := make(map[string]sectionInfo, len(m.order))
	for _, id := range m.order {
		secs[id] = m.sessionSection(m.sessions[id])
	}
	sort.Slice(m.order, func(i, j int) bool {
		a, b := m.sessions[m.order[i]], m.sessions[m.order[j]]
		sa, sb := secs[a.ID], secs[b.ID]
		if sa.rank != sb.rank {
			return sa.rank < sb.rank
		}
		if sa.key != sb.key {
			return sa.key < sb.key
		}
		// As in the app: blocked first in Needs you, then the most recently
		// active.
		if sa.needsYou {
			if c := cmpBlocked(a, b); c != 0 {
				return c < 0
			}
		}
		return byActivity(a, b) < 0
	})
	clamp := func(c int) int { return max(0, min(c, len(m.order)-1)) }
	m.memory.home.home.cursor = clamp(m.memory.home.home.cursor)
	switch p := m.rootComp().(type) {
	case homeComp:
		p.cursor = clamp(p.cursor)
		m.main = m.main.replaceAt(0, p)
	case workspaceComp:
		p.cursor = min(p.cursor, cursorBottom(len(m.wsSessions(p.ws))))
		m.main = m.main.replaceAt(0, p)
	}
	// Sections shift as sessions change status or the tree loads; keep the
	// selected session under the cursor.
	m.selectRootID(sel)
}

func (m model) shows(s session.Session) bool {
	return m.passesStatusFilter(homeStatusScope, s) && m.passesListFilters(s)
}

// passesListFilters is shows without the status filter, whose scope differs
// per list. Home and the workspace view apply it as their base filter.
func (m model) passesListFilters(s session.Session) bool {
	return sessionMatches(s, m.sessionFilter)
}

// cycleGroupBy steps the home list to its next grouping, keeps the selected
// session, and saves the choice. The write is synchronous so rapid cycling
// cannot save an older choice last.
func (m *model) cycleGroupBy() {
	sel := m.rootSessionID()
	m.groupBy = m.groupBy.next()
	m.refilter(sel)
	m.flash = "grouped by " + string(m.groupBy)
	if m.statePath == "" {
		return
	}
	if err := saveGroupBy(m.statePath, m.groupBy); err != nil {
		log.Printf("tui state: %v", err)
	}
}

func (m *model) selectRootID(sel string) {
	if i := slices.Index(m.rootIDs(), sel); i >= 0 {
		switch p := m.rootComp().(type) {
		case homeComp:
			p.cursor = i
			m.main = m.main.replaceAt(0, p)
		case workspaceComp:
			p.cursor = i
			m.main = m.main.replaceAt(0, p)
		}
	}
}

func (m model) rootIDs() []string {
	switch p := m.rootComp().(type) {
	case homeComp:
		return m.order
	case workspaceComp:
		ss := m.wsSessions(p.ws)
		ids := make([]string, len(ss))
		for i, s := range ss {
			ids[i] = s.ID
		}
		return ids
	}
	return nil
}

func (m model) rootSessionID() string {
	ids := m.rootIDs()
	var cursor int
	switch p := m.rootComp().(type) {
	case homeComp:
		cursor = p.cursor
	case workspaceComp:
		cursor = p.cursor
	}
	if cursor < len(ids) {
		return ids[cursor]
	}
	return ""
}

// agentSessionKey identifies s's agent session across the panes it runs in:
// a resume starts it in a new pane, under a new session id. "" until the
// agent reports its session id.
func agentSessionKey(s session.Session) string {
	key := registry.SessionAgentKey(s)
	if key == "" {
		return ""
	}
	return session.CompositeID(s.NodeID, key)
}

// showsSession reports whether m can show s: always, unless m is a
// single-session TUI, which shows only its session and the panes it resumes in.
func (m model) showsSession(s session.Session) bool {
	if m.single == "" || s.ID == m.single {
		return true
	}
	return m.singleKey != "" && agentSessionKey(s) == m.singleKey
}

// followSingle keeps a single-session TUI on its agent session. While its
// session runs it stays, and learns the session's agent session key. Once the
// session is gone or offline, a live session with the same key under another
// id (a resume starts one in a new pane) replaces it, with the draft.
func (m *model) followSingle() tea.Cmd {
	if m.single == "" {
		return nil
	}
	if cur, ok := m.sessions[m.single]; ok {
		if k := agentSessionKey(cur); k != "" {
			m.singleKey = k
		}
		if !cur.Offline {
			return nil
		}
	}
	if m.singleKey == "" {
		return nil
	}
	var next string
	for id, s := range m.sessions {
		if id != m.single && !s.Offline && agentSessionKey(s) == m.singleKey && (next == "" || id < next) {
			next = id
		}
	}
	if next == "" {
		return nil
	}
	old := m.dock.session
	m.dock.saveReplyDraft(old)
	if d, ok := m.dock.drafts[old]; ok {
		m.dock.drafts[next] = d
	}
	m.single = next
	res, cmd := m.enterSession(next)
	*m = res
	return cmd
}

// enterSession opens a session's transcript view. It subscribes by session id, so
// a just-resumed session works before discovery adds it to the local list.
// A session already open is replaced, and its streams close.
func (m model) enterSession(id string) (model, tea.Cmd) {
	t := newLiveTranscript(id)
	var cmd tea.Cmd
	if m.inSession() {
		c := &ctx{m: &m}
		c.replaceBase(t)
		cmd = m.apply(c)
	} else {
		m.enterMain(t)
	}
	m.focused = mainPane
	m.dock = m.dock.follow(&ctx{m: &m}, id)
	ref := subRef{subID: newSubID(), sessionID: id, cacheKey: m.cacheKeyFor(id)}
	bind := m.editTranscript(m.baseTop()-1, func(v tview) tea.Cmd { return v.bindStream(ref) })
	if ws, ok := m.sessionWorkspace(id); ok {
		cmd = tea.Batch(cmd, m.fetchChangesCount(ws))
	}
	return m, tea.Batch(cmd, bind, m.fetchTasks(id))
}

// planJump is the pure decision behind jump.
func planJump(s session.Session, hostname, tmuxEnv string) (paneID, reason string) {
	switch {
	// A jump to Rex fails from anywhere, so say that first: a TUI in a Rex
	// block has no $TMUX.
	case s.Tmux.Server.IsRex():
		return "", "can't jump: session is in Rex"
	case tmuxEnv == "":
		return "", "run argus inside tmux to jump"
	case session.TmuxServer(tmux.SocketBaseFromEnv(tmuxEnv)) != session.TmuxServerDefault:
		return "", "jump only works from the default tmux server"
	case s.Tmux.Server != session.TmuxServerDefault:
		return "", "can't jump: session is on argus's private socket"
	case !sameMachine(s.NodeID, s.NodeLabel, hostname):
		return "", "can't jump: session is on " + machineLabel(s)
	case !s.Controllable():
		return "", "can't jump: " + string(s.Frontend) + " session has no tmux pane"
	default:
		return s.Tmux.PaneID, ""
	}
}

// sameMachine reports whether a node runs on this machine. Empty nodeID means a
// local node (always this machine).
func sameMachine(nodeID, nodeLabel, hostname string) bool {
	return nodeID == "" || nodeLabel == hostname || nodeID == hostname
}

// clientPaneFor returns this TUI's own tmux pane ($TMUX_PANE) when co-located with
// the session (same tmux server, same machine), else "" — a pane id is meaningless
// on another server, so the guard must not apply.
func clientPaneFor(s session.Session, hostname, tmuxEnv, tmuxPane string) string {
	coLocated := !s.Tmux.Server.IsRex() &&
		session.TmuxServer(tmux.SocketBaseFromEnv(tmuxEnv)) == s.Tmux.Server && sameMachine(s.NodeID, s.NodeLabel, hostname)
	if !coLocated {
		return ""
	}
	return tmuxPane
}

// nodeName picks the human-friendly name for a node: its label, else its id.
func nodeName(label, id string) string {
	if label != "" {
		return label
	}
	return id
}

// machineLabel is a human name for the session's origin node, for flash messages.
func machineLabel(s session.Session) string {
	if n := nodeName(s.NodeLabel, s.NodeID); n != "" {
		return n
	}
	return "another machine"
}

type jumpResultMsg struct{ err error }

// jumpCmd reveals the pane on the local default tmux server. switch-client runs
// against the caller's own client, so the user's terminal follows; the TUI keeps
// running in its now-background pane.
func jumpCmd(paneID string) tea.Cmd {
	return func() tea.Msg {
		return jumpResultMsg{err: tmux.New("").Reveal(context.Background(), paneID)}
	}
}

// killRefusal is "" when kill can remove s: kill its pane, or dismiss a
// paneless presence card.
func killRefusal(s session.Session) string {
	if !s.Controllable() && !dismissable(s) {
		return string(s.Frontend) + " session: terminal control unavailable"
	}
	return ""
}

// askKill opens a popup that asks before it kills s and its child sessions,
// and asks the node for the count of child sessions. The popup accepts only
// once the count is in.
func askKill(c *ctx, s session.Session) tea.Cmd {
	if refusal := killRefusal(s); refusal != "" {
		c.setFlash(refusal)
		return nil
	}
	id := s.ID
	c.openPopup(confirmPopup{popupID: "kill-session", title: "Kill session", action: "Kill", cursor: 1,
		live:   func(c *ctx) confirmLive { return killQuestion(c.m.killCounts, c.m.sessions, id) },
		accept: func(c *ctx) tea.Cmd { return c.m.killCmd(id) }})
	return c.m.armKill(id)
}

func killQuestion(counts map[string]killCountMsg, sessions map[string]session.Session, id string) confirmLive {
	s, ok := sessions[id]
	if !ok {
		return confirmLive{body: []string{"This session ended."}, gone: true}
	}
	ref := sessionRef(s)
	c, counted := counts[id]
	switch {
	case !counted:
		return confirmLive{body: []string{"Kill " + ref + "?", "Counting child sessions..."}, wait: true}
	case c.err != nil:
		return confirmLive{body: []string{"Kill " + ref + "?", "The number of child sessions is unknown."}}
	case c.n == 0:
		return confirmLive{body: []string{"Kill " + ref + "?"}}
	default:
		return confirmLive{body: []string{"Kill " + ref + " and its " + plural(c.n, "child session") + "?"}}
	}
}

type killCountMsg struct {
	id  string
	n   int
	err error
}

// armKill asks the node how many sessions a kill of id also kills.
func (m *model) armKill(id string) tea.Cmd {
	if m.killCounts == nil {
		m.killCounts = map[string]killCountMsg{}
	}
	delete(m.killCounts, id)
	client := m.client
	return func() tea.Msg {
		var res api.DescendantCountResult
		err := client.Call(api.MethodSessionDescendantCount, api.SessionRef{SessionID: id}, &res)
		return killCountMsg{id: id, n: res.Count, err: err}
	}
}

func sessionRef(s session.Session) string {
	name := s.Name
	if name == "" {
		name = s.Tmux.SessionName
	}
	if name == "" {
		name = paneTag(s)
	}
	if s.Repo == "" {
		return name
	}
	return s.Repo + " · " + name
}

// dismissable reports whether a paneless API session (opencode, Claude with its
// mod) can be removed. Kill is unconditional, so status and interaction do not
// gate it.
func dismissable(s session.Session) bool {
	return s.Input == session.InputAPI && !s.Controllable()
}

// quit's batch gives no order, so the program may exit before a close command
// finishes.
func (m model) quit() (tea.Model, tea.Cmd) {
	c := &ctx{m: &m}
	cmds := make([]tea.Cmd, 0, len(m.main)+2)
	for _, comp := range m.main {
		cmds = append(cmds, comp.close(c))
	}
	cmds = append(cmds, m.apply(c), tea.Quit)
	return m, tea.Batch(cmds...)
}

// nodeLinkFailures is why each node has no direct link, from c when it
// reports that.
func nodeLinkFailures(c Client) map[string]client.LinkFailure {
	if fs, ok := c.(interface {
		LinkFailures() map[string]client.LinkFailure
	}); ok {
		return fs.LinkFailures()
	}
	return nil
}

// linkVias is the link each node uses, from c when it reports links.
func linkVias(c Client) map[string]string {
	if ls, ok := c.(interface{ NodeVias() map[string]string }); ok {
		if v := ls.NodeVias(); v != nil {
			return v
		}
	}
	return map[string]string{}
}
