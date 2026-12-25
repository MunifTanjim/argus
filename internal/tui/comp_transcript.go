package tui

import (
	"fmt"
	"path/filepath"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/MunifTanjim/argus/internal/session"
)

// historyKind is a transcript's inner view: the entry stream, or the entry detail.
type historyKind int

const (
	histTranscript historyKind = iota
	histDetail
)

// transcriptComp is live, streamed from an open session, or a past session read
// from history. A live transcript owns its streams and closes them when it
// leaves the main pane.
type transcriptComp struct {
	live        bool
	sessionID   string // live only: the session it streams
	transcript  transcriptState
	historyView historyKind
	activeSub   subRef // the stream on screen: the session's, or a subagent's while drilled in
	sessionSub  subRef // the session's stream while drilled into a subagent
	toolBodies  map[string]toolBodyEntry

	history       historyState // history only
	pendingExport bool
	redact        redactState
	lastClick     rowClick // the last click on a row, to tell a double click
}

// rowClick is a click on a row of the stream (depth 0) or of a detail frame.
type rowClick struct {
	at         time.Time
	depth, row int
}

// doubleClickWindow is the longest gap between the two clicks of a double click.
const doubleClickWindow = 400 * time.Millisecond

var clickNow = time.Now

// doubleClick records a click on row and reports whether it is the second
// click of a double click. A double click is not the first of the next one.
func (t *transcriptComp) doubleClick(row int) bool {
	cur := rowClick{at: clickNow(), depth: len(t.transcript.detailStack), row: row}
	prev := t.lastClick
	t.lastClick = cur
	if prev.at.IsZero() || prev.depth != cur.depth || prev.row != cur.row || cur.at.Sub(prev.at) > doubleClickWindow {
		return false
	}
	t.lastClick = rowClick{}
	return true
}

func newTranscript() transcriptComp {
	return transcriptComp{
		transcript: transcriptState{expanded: map[string]bool{}, rows: map[rowRef]rowEntry{}, groups: map[string]bool{}},
		toolBodies: map[string]toolBodyEntry{},
		redact:     redactState{input: newRedactInput()},
	}
}

func newLiveTranscript(sessionID string) transcriptComp {
	t := newTranscript()
	t.live, t.sessionID = true, sessionID
	return t
}

func newHistoryTranscript(p session.HistoryProject, s session.HistorySession) transcriptComp {
	t := newTranscript()
	t.history = historyState{
		project:     p,
		openSession: s,
		openNodeID:  p.NodeID,
		openPath:    s.TranscriptPath,
		openAgent:   s.Agent,
	}
	return t
}

func (t transcriptComp) section() string {
	if t.visualActive() {
		return "visual"
	}
	return "transcript"
}

func (t transcriptComp) spins(*ctx) bool       { return false }
func (t transcriptComp) offers(*ctx) []binding { return sectionOffers[t.section()].keys }
func (t transcriptComp) pageStep(c *ctx) int   { return c.m.listPageStep() }
func (t transcriptComp) layer() layer          { return baseLayer }
func (t transcriptComp) joinsDivider()         {}

func (t transcriptComp) raw(*ctx) bool {
	return t.pendingExport || t.redact.pendingSave || t.redact.inputActive
}

func (t transcriptComp) fullScreen(c *ctx) fullLevel {
	if !t.live && c.m.viewer {
		return fullTerminal
	}
	return notFull
}

func (t transcriptComp) close(c *ctx) tea.Cmd { return t.bind(c).closeStreams() }

// commands follows liveKey and historyKey: the redaction list takes every key
// it does not use, and the card detail reads its own keys.
func (t transcriptComp) commands(c *ctx) []binding {
	if t.visualActive() {
		return bindingsOf(visualKeys)
	}
	v := t.bind(c)
	var out []any
	switch {
	case v.redactListActive():
		return bindingsOf(transcriptKeys.Back, redactListKeys, transcriptKeys.Redact)
	case v.redactActive():
		out = append(out, transcriptKeys.Redact, transcriptKeys.RedactList, transcriptKeys.RedactSave)
	case t.live && c.m.dockShown():
		out = append(out, sessionKeys.Raw, sessionKeys.FocusPrompt)
	case t.live:
		out = append(out, sessionKeys.Raw)
	}
	if s := c.m.sessions[t.sessionID]; t.live && !v.redactActive() {
		out = append(out, sessionKeys.Info)
		if len(c.m.tasks[t.sessionID]) > 0 {
			out = append(out, sessionKeys.Tasks)
		}
		if len(s.Subagents) > 0 {
			out = append(out, sessionKeys.Subagents)
		}
		if len(s.Shells) > 0 {
			out = append(out, sessionKeys.Shells)
		}
		if _, ok := c.m.sessionWorkspace(t.sessionID); ok {
			out = append(out, sessionKeys.Workspace)
		}
		if len(s.Workflows) > 0 {
			out = append(out, sessionKeys.Workflows)
		}
	}
	if t.historyView == histDetail {
		return bindingsOf(append(out, detailKeys)...)
	}
	out = append(out, transcriptViewKeys...)
	out = append(out, transcriptKeys.Refresh)
	if !t.live {
		out = append(out, historySessionsKeys.Info)
	}
	if !t.live && !c.m.viewer {
		out = append(out, transcriptKeys.Resume, transcriptKeys.Export)
	}
	return bindingsOf(out...)
}

func (t transcriptComp) handleKey(c *ctx, msg tea.KeyPressMsg) (component, tea.Cmd, bool) {
	v := t.bind(c)
	var cmd tea.Cmd
	switch {
	case t.visualActive():
		cmd = v.visualKey(msg)
	case t.live:
		cmd = v.liveKey(msg)
	default:
		cmd = v.historyKey(msg)
	}
	v.dropStaleVisual()
	v.syncFollow()
	return t, cmd, true
}

// click opens a row on a double click: a single click only selects it.
func (t transcriptComp) click(c *ctx, h hitTarget, _ bool) (component, tea.Cmd) {
	v := t.bind(c)
	var cmd tea.Cmd
	switch {
	case h.kind == hitClose:
		cmd = v.detailBack()
	case h.kind == hitInfo && t.live:
		openInfo(c)
	case h.kind == hitInfo:
		openHistSession(c, t.history.openSession, t.history.project)
	case h.kind == hitResume:
		cmd = historyResume(c, t.history.openSession, t.history.project)
	case t.historyView == histDetail && h.kind == hitFold:
		cmd = v.clickFrameFold(h.index)
	case t.historyView == histDetail:
		cmd = v.clickItem(h.index, t.doubleClick(h.index))
	case h.kind == hitFold:
		cmd = v.clickFold(h.index)
	default:
		cmd = v.clickEntry(h.index, t.doubleClick(h.index))
	}
	v.syncFollow()
	return t, cmd
}

func (t transcriptComp) wheel(c *ctx, d int) (component, tea.Cmd) {
	v := t.bind(c)
	if v.redactListActive() {
		return t, nil
	}
	if t.historyView == histDetail {
		v.wheelDetail(d)
	} else {
		v.wheelEntries(d)
	}
	v.syncFollow()
	return t, nil
}

func (t transcriptComp) update(c *ctx, msg tea.Msg) (component, tea.Cmd) {
	cmd := t.bind(c).updateMsg(msg)
	return t, cmd
}

// view ignores h: the cards and the scroll math read the frame's layout, which
// holds the same size.
func (t transcriptComp) view(c *ctx, w, _ int) string {
	if !t.live {
		return t.bind(c).historyTranscriptView()
	}
	if c.m.sessions[t.sessionID].Status == session.StatusStarting {
		return t.bind(c).headerAbove(startingNotice(*c.m))
	}
	return t.bind(c).historyBody()
}

// paneHeader names the session once its header leaves the view (see
// headerScrolledOut): a live session by its mark and name, a past one by its
// title.
func (t transcriptComp) paneHeader(c *ctx, _ int) (string, int) {
	v := t.bind(c)
	if !v.headerScrolledOut() {
		return "", 0
	}
	if !t.live {
		return c.m.paneHeadStyle().Render(historySessionTitle(t.history.openSession)), c.m.transcriptTextX()
	}
	s := c.m.sessions[t.sessionID]
	mark, markColor := c.m.sessionMark(s)
	title, name := cardTitle(s)
	if name == "" {
		name = title
	}
	return fgStyle(markColor).Render(mark) + " " + c.m.paneHeadStyle().Render(name), c.m.transcriptTextX()
}

// paneDetail is what the top bar adds after the session's name when it has
// the room (see withDetail): the repo, unless the name is the repo, then the
// branch. A past session has no branch.
func (t transcriptComp) paneDetail(c *ctx) []string {
	if !t.live {
		if l := t.history.project.Label; l != "" && l != historySessionTitle(t.history.openSession) {
			return []string{l}
		}
		return nil
	}
	s := c.m.sessions[t.sessionID]
	var out []string
	if _, name := cardTitle(s); name != "" && s.Repo != "" {
		out = append(out, s.Repo)
	}
	if s.Branch != "" {
		out = append(out, s.Branch)
	}
	return out
}

// footerPrompt is empty in visual mode, which takes every key a prompt would
// wait for.
func (t transcriptComp) footerPrompt(c *ctx) string {
	if t.live || t.visualActive() {
		return ""
	}
	if s := t.bind(c).redactPrompt(); s != "" {
		return s
	}
	return exportPrompt(t.pendingExport)
}

// helpText names back on a bare transcript, where it quits argus.
func (t transcriptComp) helpText(c *ctx, name string) (string, bool) {
	if name == transcriptKeys.Back.name && c.m.bare() {
		return "quit", true
	}
	return "", false
}

func (t transcriptComp) footerText(c *ctx) string {
	if t.visualActive() {
		return t.bind(c).visualModeLine()
	}
	base := c.m.footer(t.footer(c)...)
	if t.live {
		return base
	}
	return t.bind(c).redactFooter(base)
}

func (t transcriptComp) footer(c *ctx) []binding {
	v := t.bind(c)
	if !t.live {
		return v.historyTranscriptBinds()
	}
	if t.historyView == histDetail {
		return []binding{sessionKeys.Raw}
	}
	binds := []binding{transcriptKeys.PromptPrev}
	if !v.c.m.composing() {
		binds = append(binds, transcriptKeys.Answer)
	}
	return append(binds, sessionKeys.Raw)
}

// tview is a transcript bound to the context of one component call.
type tview struct {
	*transcriptComp
	c *ctx
}

func (t *transcriptComp) bind(c *ctx) tview { return tview{t, c} }

// agent is the agent whose transcript this is, for tool lookups.
func (m tview) agent() string {
	if m.live {
		return m.c.m.sessions[m.sessionID].Agent
	}
	return m.history.openAgent
}

func (m tview) liveKey(msg tea.KeyPressMsg) tea.Cmd {
	m.c.setFlash("")
	switch {
	case m.c.m.matches(msg, sessionKeys.FocusPrompt):
		if m.c.m.dockShown() {
			m.c.focusOn(sessionDock)
		}
		return nil
	}
	if cmd, ok := sessionAction(m.c, msg); ok {
		return cmd
	}
	if m.c.m.matches(msg, transcriptKeys.Back) {
		if m.historyView == histDetail {
			return m.detailBack()
		}
		if m.c.m.single != "" {
			return tea.Quit
		}
		if s, ok := m.c.m.sessions[m.sessionID]; ok {
			m.c.leaveSession(s.WorkspaceID)
		} else {
			m.c.back()
		}
		return nil
	}
	if m.historyView == histDetail {
		return m.handleDetailKey(msg)
	}
	if m.c.m.matches(msg, transcriptKeys.Refresh) {
		m.c.refreshLiveTranscript()
		return nil
	}
	return m.handleTranscriptKey(msg)
}

// detailBack pops one detail frame; popping the root returns to the stream.
func (m tview) detailBack() tea.Cmd {
	// A leaf frame above a subagent frame has no subID and pops normally, so
	// the subagent subscription lives until its own frame pops.
	if f := m.topFrame(); f != nil && f.subID != "" {
		cmd := m.c.m.unsubscribeCmd(f.subID)
		m.activeSub = m.sessionSub
		m.sessionSub = subRef{}
		// Re-subscribe to catch deltas missed while drilled in.
		have := m.c.m.haveEntries(m.activeSub)
		if m.popDetail() {
			m.historyView = histTranscript // a live subagent drilled from the stream is the root frame
		}
		return tea.Batch(cmd, m.c.m.subscribeCmd(m.activeSub, have))
	}
	if m.popDetail() {
		m.historyView = histTranscript
	}
	return nil
}

func (m tview) historyKey(msg tea.KeyPressMsg) tea.Cmd {
	m.c.setFlash("") // any key dismisses a transient flash; the action may re-set it
	if cmd, ok := m.takePendingExport(msg); ok {
		return cmd
	}
	if cmd, ok := m.takePendingRedactSave(msg); ok {
		return cmd
	}
	if cmd, ok := m.handleRedactKey(msg); ok {
		return cmd
	}
	if m.c.m.matches(msg, transcriptKeys.Back) {
		if m.historyView == histDetail {
			return m.detailBack()
		}
		if m.c.m.viewer {
			return tea.Quit
		}
		m.c.back()
		return nil
	}
	if m.historyView == histTranscript && m.c.m.matches(msg, historySessionsKeys.Info) {
		openHistSession(m.c, m.history.openSession, m.history.project)
		return nil
	}
	if m.historyView == histTranscript && !m.c.m.viewer && m.c.m.matches(msg, transcriptKeys.Resume) {
		h := m.history
		return historyResume(m.c, h.openSession, h.project)
	}
	if m.historyView == histDetail {
		return m.handleDetailKey(msg)
	}
	if m.c.m.matches(msg, transcriptKeys.Refresh) && m.historyView == histTranscript {
		return m.c.m.fetchHistTranscript(m.history.addr(), true)
	}
	if m.c.m.matches(msg, transcriptKeys.Export) && m.historyView == histTranscript {
		if !m.c.m.viewer {
			m.pendingExport = true
		}
		return nil
	}
	return m.handleTranscriptKey(msg)
}

func (m tview) closeStreams() tea.Cmd {
	var cmds []tea.Cmd
	for _, s := range []subRef{m.activeSub, m.sessionSub} {
		if s.subID != "" {
			cmds = append(cmds, m.c.m.unsubscribeCmd(s.subID))
		}
	}
	m.activeSub, m.sessionSub = subRef{}, subRef{}
	return tea.Batch(cmds...)
}

func (m tview) updateMsg(msg tea.Msg) tea.Cmd {
	defer m.dropStaleVisual() // new rows can fold a selection's row away
	switch msg := msg.(type) {
	case transcriptMsg:
		if msg.err != nil {
			if msg.subID != "" {
				for i := range m.transcript.detailStack {
					if f := &m.transcript.detailStack[i]; f.subID == msg.subID {
						f.err = msg.err // a subagent's failure never marks the session stream
						return nil
					}
				}
			}
			mainSub := m.activeSub
			if m.sessionSub.subID != "" {
				mainSub = m.sessionSub
			}
			if msg.subID != "" && msg.subID != mainSub.subID {
				break // a subscription that is gone (its frame was popped)
			}
			// A failed (re)subscribe keeps what was shown: the cache still holds
			// it, and the next re-subscribe catches up from the cache's length.
			m.transcript.err = msg.err
			break
		}
		prevID, wasLast := m.currentRowID()
		atBottom := m.streamFollows()
		m.setEntries(msg.entries)
		m.transcript.err = msg.err
		m.restoreEntryCursor(prevID, atBottom, wasLast)
	case transcriptDeltaMsg:
		if msg.initial && msg.ref.agentID == "" {
			m.transcript.err = nil // a re-subscribe recovered from a failed one
		}
		if msg.ref.agentID != "" {
			// Match by subID, not topFrame(): the user may have drilled into a leaf above it.
			for i := range m.transcript.detailStack {
				if f := &m.transcript.detailStack[i]; f.subID == msg.delta.SubID {
					if msg.initial {
						f.err = nil
					}
					m.followFrame(f, m.c.m.transcriptCache[msg.ref.key()].entries)
					m.followGroupFrame(i+1, f.items)
					break
				}
			}
			return m.refetchStaleToolBodies(msg.delta.Entries, msg.ref.agentID)
		}
		prevID, wasLast := m.currentRowID()
		atBottom := m.streamFollows()
		cmd := m.applyEntryDelta(msg.delta)
		m.restoreEntryCursor(prevID, atBottom, wasLast)
		return cmd
	case histTranscriptMsg:
		if msg.refresh {
			if msg.err != nil {
				m.c.setFlash("refresh failed: " + msg.err.Error())
				return nil
			}
			m.setEntries(msg.entries)
			m.transcript.err = nil
			return m.refetchStaleToolBodies(msg.entries, "")
		}
		m.setEntries(msg.entries)
		m.transcript.err = msg.err
		m.transcript.cursor, m.transcript.scroll = 0, 0
		m.transcript.follow = false
	case histSubagentMsg:
		// Match the trace frame by agentID, not topFrame(): the user may have
		// drilled into a leaf or a group above it, which share its agentID.
		if msg.err == nil {
			for i := len(m.transcript.detailStack) - 1; i >= 0; i-- {
				if f := &m.transcript.detailStack[i]; f.listsTrace() && f.agentID == msg.agentID {
					f.items = msg.entries
					m.followGroupFrame(i+1, msg.entries)
					break
				}
			}
		}
	case workflowMsg:
		return m.applyWorkflow(msg)
	case workflowTickMsg:
		return m.pollWorkflow(msg)
	case toolDetailMsg:
		// On error, file a done entry with empty body so the placeholder clears and we don't retry.
		e := toolBodyEntry{done: true}
		if msg.err == nil {
			e.toolInput, e.result, e.resultIsError = msg.detail.ToolInput, msg.detail.Result, msg.detail.ResultIsError
		}
		m.toolBodies[msg.toolID] = e
		for _, en := range m.transcript.entries {
			if en.ToolID == msg.toolID {
				delete(m.transcript.rows, rowRef{id: en.ID})
			}
		}
		m.syncFollow() // a body that grows the view does not follow
	case tea.PasteMsg:
		var cmd tea.Cmd
		m.redact.input, cmd = m.redact.input.Update(msg)
		return cmd
	case redactPreparedMsg:
		if msg.err != nil {
			m.c.setFlash("redact failed: " + msg.err.Error())
			return nil
		}
		r := msg.report
		m.redact.report = &r
		m.redact.tempPath = msg.tempPath
		m.redact.outPath = msg.outPath
		m.redact.pendingSave = true
		m.redact.warnConfirm = len(r.Warnings) > 0 // extra ack when content can't be scrubbed
	case redactDoneMsg:
		switch {
		case msg.err != nil:
			m.c.setFlash("redact failed: " + msg.err.Error())
		case msg.sidecar != "":
			m.c.setFlash(fmt.Sprintf("redacted with %d warning(s) (secrets remain); see %s",
				len(msg.warnings), filepath.Base(msg.sidecar)))
		case len(msg.warnings) > 0:
			m.c.setFlash(fmt.Sprintf("redacted with %d warning(s) (secrets remain): %s", len(msg.warnings), msg.path))
		default:
			m.c.setFlash("redacted: " + msg.path)
		}
		m.redact.report = nil
		m.redact.warnConfirm = false
		m.redact.tempPath = ""
	}
	return nil
}

// tailFollows reports whether a pane follows new lines at its tail: it was
// pinned to the bottom and holds no visual selection, which keeps the view.
func tailFollows(pinned bool, sel *selection) bool { return pinned && sel == nil }

func (m tview) streamFollows() bool {
	return tailFollows(m.transcript.scroll >= m.maxScroll(), m.transcript.visual)
}

// syncFollow sets whether the stream and its top frame follow their tails from
// where they are. User input calls it, and so do content changes that do not
// follow (a tool body or a workflow page that grows); new entries set it in
// restoreEntryCursor and followFrame. A layout change keeps it: see
// pinFollowing.
func (m tview) syncFollow() {
	m.transcript.follow = m.streamFollows()
	if f := m.topFrame(); f != nil {
		f.follow = tailFollows(f.scroll >= m.frameMaxScroll(f), f.visual)
	}
}

func isHistory(t transcriptComp) bool { return !t.live }
func isLive(t transcriptComp) bool    { return t.live }

// transcriptOwner names the transcript a reply belongs to: a live session, or
// the address a past session's reads go to.
type transcriptOwner struct {
	live      bool
	sessionID string
	addr      histAddr
}

func (t transcriptComp) owner() transcriptOwner {
	if t.live {
		return transcriptOwner{live: true, sessionID: t.sessionID}
	}
	return transcriptOwner{addr: t.history.addr()}
}

// streamsSession matches a live transcript of sessionID.
func streamsSession(sessionID string) func(transcriptComp) bool {
	return func(t transcriptComp) bool { return t.live && t.sessionID == sessionID }
}

func streams(subID string) func(transcriptComp) bool {
	return func(t transcriptComp) bool { return t.live && t.activeSub.subID == subID }
}

// sessionStream matches the live transcript that owns stream subID as its
// session's stream, also while drilled into a subagent.
func sessionStream(subID string) func(transcriptComp) bool {
	return func(t transcriptComp) bool {
		return t.live && (t.activeSub.subID == subID || t.sessionSub.subID == subID)
	}
}

func (m model) transcriptAt(match func(transcriptComp) bool) int {
	for i := len(m.main) - 1; i >= 0; i-- {
		if t, ok := m.main[i].(transcriptComp); ok && match(t) {
			return i
		}
	}
	return -1
}

func (m model) updateTranscript(msg tea.Msg, match func(transcriptComp) bool) (tea.Model, tea.Cmd) {
	i := m.transcriptAt(match)
	if i < 0 {
		return m, nil
	}
	c := &ctx{m: &m}
	comp, cmd := m.main[i].update(c, msg)
	m.main = m.main.replaceAt(i, comp)
	cmd = tea.Batch(cmd, m.apply(c))
	return m, cmd
}

func (m model) updateDelta(msg transcriptDeltaMsg) (tea.Model, tea.Cmd) {
	if msg.initial {
		delete(m.syncSince, msg.ref.subID)
	}
	i := m.transcriptAt(streams(msg.ref.subID))
	if i < 0 {
		return m, nil
	}
	key := msg.ref.key()
	if msg.ref.agentID != "" {
		m.transcriptCache[key] = cachedTranscript{entries: applyDelta(m.transcriptCache[key].entries, msg.delta)}
		m.touchTranscript(key)
		return m.updateTranscript(msg, streams(msg.ref.subID))
	}
	prev := m.transcriptCache[key]
	queue := nextQueue(prev.queue, msg.delta)
	res, cmd := m.updateTranscript(msg, streams(msg.ref.subID))
	m = res.(model)
	m.transcriptCache[key] = cachedTranscript{entries: m.main[i].(transcriptComp).transcript.entries, queue: queue}
	m.touchTranscript(key)
	if len(msg.delta.Entries) == 0 && msg.delta.FromIndex >= len(prev.entries) {
		return m, cmd // the entries on disk are unchanged
	}
	return m, tea.Batch(cmd, m.saveDue(msg.ref))
}

// pinFollowing keeps the live transcript and its top frame at their tails while
// they follow: a resize, a taller dock or a new chip row moves the tail under
// an unchanged scroll. Update calls it once per message.
func (m *model) pinFollowing() {
	i := m.transcriptAt(isLive)
	if i < 0 {
		return
	}
	t := m.main[i].(transcriptComp)
	v := t.bind(&ctx{m: m})
	f := v.topFrame()
	if !v.transcript.follow && (f == nil || !f.follow) {
		return
	}
	if v.transcript.follow {
		v.transcript.scroll = v.maxScroll()
	}
	if f != nil && f.follow {
		f.scroll = v.frameMaxScroll(f)
	}
	m.main = m.main.replaceAt(i, t)
}

func (m *model) editTranscript(i int, f func(v tview) tea.Cmd) tea.Cmd {
	t, ok := m.main[i].(transcriptComp)
	if !ok {
		return nil
	}
	c := &ctx{m: m}
	v := t.bind(c)
	cmd := f(v)
	v.dropStaleVisual() // an edit can fold a selection's row away
	m.main = m.main.replaceAt(i, t)
	return tea.Batch(cmd, m.apply(c))
}

// toggleVerboseTranscript flips the default group expansion, keeping each cursor
// (stream and frames) on the same row.
func (m *model) toggleVerboseTranscript() tea.Cmd {
	type cursors struct {
		stream rowRef
		frames []rowRef
	}
	var saved []cursors
	for i := range m.main {
		if t, ok := m.main[i].(transcriptComp); ok {
			v := t.bind(&ctx{m: m})
			ref, _ := v.currentRowID()
			c := cursors{stream: ref}
			for j := range t.transcript.detailStack {
				c.frames = append(c.frames, v.frameRowID(&t.transcript.detailStack[j]))
			}
			saved = append(saved, c)
		}
	}
	m.verboseTranscript = !m.verboseTranscript
	m.flash = "verbose transcript off"
	if m.verboseTranscript {
		m.flash = "verbose transcript on"
	}
	var cmds []tea.Cmd
	n := 0
	for i := range m.main {
		if _, ok := m.main[i].(transcriptComp); !ok {
			continue
		}
		c := saved[n]
		n++
		cmds = append(cmds, m.editTranscript(i, func(v tview) tea.Cmd {
			clear(v.transcript.rows)
			v.transcript.cursor = restoreRowCursor(v.transcript.entries, v.displayRows(), c.stream, v.transcript.cursor, false)
			for j := range v.transcript.detailStack {
				f := &v.transcript.detailStack[j]
				f.cursor = restoreRowCursor(f.items, v.frameRows(f), c.frames[j], f.cursor, false)
			}
			if v.historyView == histDetail {
				v.ensureDetailVisible()
			} else {
				v.ensureEntryVisible()
			}
			v.syncFollow()
			return nil
		}))
	}
	return tea.Batch(cmds...)
}

// redactTyping reports whether the main pane's transcript takes a secret as
// typed.
func (m model) redactTyping() bool {
	t, ok := m.baseComp().(transcriptComp)
	return ok && t.redact.inputActive
}

func (t transcriptComp) workspace(c *ctx) string {
	if !t.live {
		return ""
	}
	return c.m.sessions[t.sessionID].WorkspaceID
}

// menu offers copy for the card under the cursor when it has source to copy.
func (t transcriptComp) menu(c *ctx) []binding {
	if t.visualActive() {
		return []binding{visualKeys.Copy, visualKeys.Back}
	}
	v := t.bind(c)
	if e, _, ok := v.copyTarget(); !ok || !v.hasSource(e) {
		return nil
	}
	if t.historyView == histDetail {
		return []binding{detailKeys.Copy}
	}
	return []binding{transcriptKeys.Copy}
}

// viewAnchor is where a view's selected row was on screen at the last Update:
// its line offset from the top of the viewport, in a layout of width w and
// height h.
type viewAnchor struct {
	set       bool
	w, h, row int
	off       int
}

// anchoredScroll is the scroll that keeps row [start,end) where a recorded
// at the same offset from the top, when the width or the height changed since
// a was recorded. If the row then falls outside the viewport of n lines and
// height h, the scroll slides only as far as needed to bring it back.
func anchoredScroll(a viewAnchor, w, h, row, start, end, n, scroll int) int {
	if !a.set || a.row != row || (a.w == w && a.h == h) {
		return scroll
	}
	if a.off < -(end-start) || a.off >= a.h {
		return scroll // the row was out of view
	}
	scroll = start - a.off
	if end <= scroll {
		scroll = start
	} else if start >= scroll+h {
		scroll = min(start, end-h)
	}
	return max(0, min(scroll, n-h))
}

// holdSelection keeps the selected row of each open transcript, and of its top
// frame, in view across a resize or a change in the viewport's height, while
// the view does not follow its tail. Update calls it once per message, after
// pinFollowing.
func (m *model) holdSelection() {
	for _, match := range []func(transcriptComp) bool{isLive, isHistory} {
		i := m.transcriptAt(match)
		if i < 0 {
			continue
		}
		t := m.main[i].(transcriptComp)
		v := t.bind(&ctx{m: m})
		w := m.transcriptWidth()
		if f := v.topFrame(); f != nil {
			v.holdFrameSelection(f, w)
		} else {
			v.holdStreamSelection(w)
		}
		m.main = m.main.replaceAt(i, t)
	}
}

func (m tview) holdStreamSelection(w int) {
	s := &m.transcript
	lines, first, ends := m.layoutEntries()
	if s.cursor < 0 || s.cursor >= len(first) {
		s.anchor = viewAnchor{}
		return
	}
	h := m.viewportHeight()
	start, end := itemSpan(s.cursor, first, ends)
	if !s.follow {
		s.scroll = anchoredScroll(s.anchor, w, h, s.cursor, start, end, len(lines), s.scroll)
	}
	s.anchor = viewAnchor{set: true, w: w, h: h, row: s.cursor, off: start - s.scroll}
}

func (m tview) holdFrameSelection(f *detailFrame, w int) {
	if f.items == nil {
		f.anchor = viewAnchor{}
		return
	}
	lines, first, ends := m.frameLines(f, w)
	if f.cursor < 0 || f.cursor >= len(first) {
		f.anchor = viewAnchor{}
		return
	}
	h := m.detailWindowHeight(f)
	start, end := f.cursorSpan(first, ends)
	if !f.follow {
		f.scroll = anchoredScroll(f.anchor, w, h, f.cursor, start, end, len(lines), f.scroll)
	}
	f.anchor = viewAnchor{set: true, w: w, h: h, row: f.cursor, off: start - f.scroll}
}
