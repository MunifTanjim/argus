package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/transcript"
)

// histPageSize bounds each historySessions fetch (recent-first, "m" loads more).
const histPageSize = 100

// --- commands -----------------------------------------------------------------

func (m model) fetchHistProjects() tea.Cmd {
	client := m.client
	return func() tea.Msg {
		var projects []session.HistoryProject
		err := client.Call(api.MethodSessionsHistoryProjects, nil, &projects)
		return histProjectsMsg{projects: projects, err: err}
	}
}

func (m model) fetchHistSessions(nodeID, projectDir string, offset int) tea.Cmd {
	client := m.client
	return func() tea.Msg {
		var page session.HistorySessionPage
		err := client.Call(api.MethodSessionsHistorySessions, api.HistorySessionsParams{
			NodeID: nodeID, ProjectDir: projectDir, Limit: histPageSize, Offset: offset,
		}, &page)
		return histSessionsMsg{nodeID: nodeID, projectDir: projectDir, offset: offset, page: page, err: err}
	}
}

// fetchHistTranscript fetches the transcript at addr. A refresh keeps the
// shown view.
func (m model) fetchHistTranscript(addr histAddr, refresh bool) tea.Cmd {
	client := m.client
	return func() tea.Msg {
		var view transcript.TranscriptView
		err := client.Call(api.MethodSessionsHistoryTranscript, api.HistoryTranscriptParams{
			NodeID: addr.nodeID, TranscriptPath: addr.path, Agent: addr.agent,
		}, &view)
		return histTranscriptMsg{addr: addr, entries: view.Entries, err: err, refresh: refresh}
	}
}

type histSubagentMsg struct {
	addr    histAddr
	agentID string
	entries []transcript.Entry
	err     error
}

// fetchHistSubagent one-shot fetches a subagent transcript (history has no live
// subscription).
func (m model) fetchHistSubagent(addr histAddr, agentID string) tea.Cmd {
	client := m.client
	return func() tea.Msg {
		var view transcript.TranscriptView
		err := client.Call(api.MethodSessionsHistoryTranscript, api.HistoryTranscriptParams{
			NodeID: addr.nodeID, TranscriptPath: addr.path, Agent: addr.agent, AgentID: agentID,
		}, &view)
		return histSubagentMsg{addr: addr, agentID: agentID, entries: view.Entries, err: err}
	}
}

// fetchHistWorkflowFor reads a run, launched from the trace agentID ("" =
// main), from the transcript at addr for owner.
func (m model) fetchHistWorkflowFor(owner transcriptOwner, addr histAddr, agentID, runID string) tea.Cmd {
	return fetchWorkflow(m.client, owner, api.MethodSessionsHistoryWorkflow, api.HistoryWorkflowParams{
		NodeID: addr.nodeID, TranscriptPath: addr.path, Agent: addr.agent, AgentID: agentID, RunID: runID,
	}, agentID, runID)
}

type histAddr struct{ nodeID, path, agent string }

func (h historyState) addr() histAddr {
	return histAddr{nodeID: h.openNodeID, path: h.openPath, agent: h.openAgent}
}

func reads(addr histAddr) func(transcriptComp) bool {
	return func(t transcriptComp) bool { return !t.live && t.history.addr() == addr }
}

// --- key handling -------------------------------------------------------------

// takePendingExport consumes an armed export confirmation: "y" runs the export,
// any other key cancels. ok reports that the key was handled here.
func (m tview) takePendingExport(msg tea.KeyPressMsg) (tea.Cmd, bool) {
	if !m.pendingExport {
		return nil, false
	}
	m.pendingExport = false
	if msg.String() == "y" {
		return m.actExportSession(msg), true
	}
	return nil, true
}

func exportPrompt(pending bool) string {
	if !pending {
		return ""
	}
	return asstStyle.Render("export this session? y/n")
}

func historyResume(c *ctx, s session.HistorySession, p session.HistoryProject) tea.Cmd {
	if why := historyResumeBlock(s, p); why != "" {
		c.setFlash(why)
		return nil
	}
	return c.m.resumeCmd(p.NodeID, s.Agent, s.SessionID, p.Cwd)
}

// --- views --------------------------------------------------------------------

// renderCardList lays out cards, windowed to avail height with the cursor card
// kept fully visible; gap puts a blank line between cards. key names the
// list's saved scroll.
func renderCardList(c *ctx, key string, cards []string, cursor, avail int, gap bool) string {
	l := itemLines{key: key}
	for i, card := range cards {
		if i > 0 && gap {
			l.text("")
		}
		l.add(i, card)
	}
	return strings.Join(l.window(c, cursor, avail), "\n")
}

// historyTranscriptView is a past session's transcript under its session
// header (see streamHeader); the offline viewer, which has no frame, puts its
// own title line above it.
func (m tview) historyTranscriptView() string {
	c, title := m.c, ""
	if m.c.m.viewer {
		title = m.c.m.transcriptText(m.viewerTitle()) + strings.Repeat("\n", viewerTitleRows)
		c = m.c.below(viewerTitleRows)
	}
	if m.redactListActive() {
		// The list (D) replaces the transcript body so the queued secrets are visible.
		return title + m.c.m.transcriptText(m.redactListBody())
	}
	v := m.transcriptComp.bind(c)
	return title + v.resumeBarBelow(v.historyBody())
}

func (m tview) historyTranscriptBinds() []binding {
	binds := []binding{transcriptKeys.PromptPrev}
	if m.c.m.viewer {
		return append(binds, helpAs(transcriptKeys.Back, "quit"))
	}
	return append(binds, transcriptKeys.Resume)
}

// viewerTitleRows is the rows the offline viewer's title takes: the line
// and a blank line under it.
const viewerTitleRows = 2

// viewerTitle is the offline viewer's title line, in place of the frame's
// top bar: the brand, then the session's title once its header scrolls out.
func (m tview) viewerTitle() string {
	title := headerStyle.Render("Argus")
	if m.headerScrolledOut() {
		title += dimStyle.Render("  " + historySessionTitle(m.history.openSession))
	}
	return title
}

// --- row rendering ------------------------------------------------------------

func historyWidth(w int) int {
	return max(30, cardColumnWidth(containerWidthOf(w)))
}

// nodeDisplayLabel is the human name for a project's origin node, falling back to
// the node id then a local placeholder (direct connections carry no node info).
func nodeDisplayLabel(p session.HistoryProject) string {
	if p.NodeLabel != "" {
		return p.NodeLabel
	}
	if p.NodeID != "" {
		return p.NodeID
	}
	return "This machine"
}

// groupProjectsByNode makes each node's projects contiguous, preserving the
// recency order both across groups (by first occurrence) and within each group.
func groupProjectsByNode(ps []session.HistoryProject) []session.HistoryProject {
	var order []string
	buckets := map[string][]session.HistoryProject{}
	for _, p := range ps {
		if _, ok := buckets[p.NodeID]; !ok {
			order = append(order, p.NodeID)
		}
		buckets[p.NodeID] = append(buckets[p.NodeID], p)
	}
	out := make([]session.HistoryProject, 0, len(ps))
	for _, id := range order {
		out = append(out, buckets[id]...)
	}
	return out
}

func historyMultiAgent(ss []session.HistorySession) bool {
	seen := ""
	for _, s := range ss {
		if s.Agent == "" || s.Agent == seen {
			continue
		}
		if seen != "" {
			return true
		}
		seen = s.Agent
	}
	return false
}

// headlineStyle renders a card's title: bold/focused when selected, secondary otherwise.
func headlineStyle(sel bool) lipgloss.Style {
	if sel {
		return StylePrimaryBold
	}
	return StyleSecondary
}

// historySessionTitle picks the best label for a past session, on one line.
func historySessionTitle(s session.HistorySession) string {
	if s.Title != "" {
		return oneLine(s.Title)
	}
	if s.FirstMessage != "" {
		return oneLine(s.FirstMessage)
	}
	return s.SessionID
}
