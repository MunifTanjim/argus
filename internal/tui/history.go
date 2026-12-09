package tui

import (
	"fmt"
	"image/color"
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

func (m model) fetchHistTranscript(addr histAddr) tea.Cmd {
	client := m.client
	return func() tea.Msg {
		var view transcript.TranscriptView
		err := client.Call(api.MethodSessionsHistoryTranscript, api.HistoryTranscriptParams{
			NodeID: addr.nodeID, TranscriptPath: addr.path, Agent: addr.agent,
		}, &view)
		return histTranscriptMsg{addr: addr, entries: view.Entries, err: err}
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
	if !s.Resumable {
		c.setFlash("resume not supported for this session")
		return nil
	}
	if p.Cwd == "" {
		c.setFlash("resume unavailable: unknown working directory")
		return nil
	}
	if p.Missing {
		c.setFlash("resume unavailable: directory no longer exists")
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

func (m tview) historyTranscriptView() string {
	header := m.c.m.transcriptText(m.historyTranscriptHeader())
	var body string
	if m.redactListActive() {
		// The list (D) replaces the transcript body so the queued secrets are visible.
		body = m.c.m.transcriptText(m.redactListBody())
	} else {
		body = m.transcriptComp.bind(m.c.below(lipgloss.Height(header) + 1)).historyBody()
	}
	return header + "\n\n" + body
}

func (m tview) historyTranscriptBinds() []binding {
	binds := []binding{transcriptKeys.PromptNext, transcriptKeys.Collapse, transcriptKeys.Detail, transcriptKeys.Bottom}
	if m.c.m.viewer {
		return append(binds, helpAs(transcriptKeys.Back, "quit"))
	}
	return append(binds, transcriptKeys.Resume)
}

// historyTranscriptHeader renders the open-transcript header: a manifest-driven
// summary offline (no live node/history breadcrumb), else the history breadcrumb.
func (m tview) historyTranscriptHeader() string {
	if m.c.m.viewer {
		s := m.history.openSession
		title := s.Title
		if title == "" {
			title = s.FirstMessage
		}
		label := m.history.project.Label
		if label == "" {
			label = "session"
		}
		header := headerStyle.Render("Argus · " + label)
		if title != "" {
			header += dimStyle.Render("  " + truncate(title, 50))
		}
		if s.ModelName != "" {
			header += dimStyle.Render("  · " + s.ModelName)
		}
		return header
	}
	parts := []string{"history"}
	if lbl := m.history.project.Label; lbl != "" {
		parts = append(parts, lbl)
	}
	header := headerStyle.Render(strings.Join(parts, " · "))
	if m.history.title != "" {
		header += dimStyle.Render("  " + truncate(m.history.title, 60))
	}
	return header
}

// --- row rendering ------------------------------------------------------------

func historyWidth(w int) int {
	return max(30, min(containerWidthOf(w), 78))
}

// historyCardChrome returns a history card's border color and glyphs, matching
// live session cards: heavy when selected, bright only while focused.
func historyCardChrome(sel, focused bool) (color.Color, cardChrome) {
	switch {
	case sel && focused:
		return ColorFocus, cardHeavy
	case sel:
		return ColorTextDim, cardHeavy
	}
	return ColorBorder, cardRounded
}

func historyProjectRow(p session.HistoryProject, sel, focused bool, w int) string {
	border, chrome := historyCardChrome(sel, focused)
	titleLeft := dimStyle.Render("○") + " " + headlineStyle(sel).Render(p.Label)
	titleRight := dimStyle.Render(relTime(p.LastActivity))

	// Node is shown by the group header above; card carries only counts and path.
	body := []string{
		dimStyle.Render(fmt.Sprintf("%d sessions", p.SessionCount)),
		dimStyle.Render(p.Cwd),
	}
	return cardTitled(titleLeft, titleRight, body, w, border, chrome, "", nil)
}

func historyNodeHeader(p session.HistoryProject) string {
	return Icon.Node.Render() + " " + StyleSecondaryBold.Render(nodeDisplayLabel(p))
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
	return "this machine"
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

// historySessionCard draws a past session in the session card frame: the
// mark, the title and the time; the first message when it is not the title;
// then agent, model, turns, tokens and duration.
func (m model) historySessionCard(s session.HistorySession, sel bool, cardW int, showAgent bool) string {
	filled := m.appearance.statusStyle == styleFilled
	w := m.cardInnerWidth(cardW)
	title := historySessionTitle(s)

	titleStyle := lipgloss.NewStyle().Foreground(ColorCardText)
	var trailing []string
	if filled {
		titleStyle = titleStyle.Bold(true)
		if showAgent {
			if label, accent := agentLabel(s.Agent); label != "" {
				trailing = append(trailing, lipgloss.NewStyle().Foreground(accent).Render(label))
			}
		}
	}
	trailing = append(trailing, dimStyle.Render(relTime(s.LastActivity)))
	lines := []string{cardHeaderLine(w, "○", ColorTextMuted, title, titleStyle, trailing)}

	if s.FirstMessage != "" && s.FirstMessage != title {
		st := dimStyle
		if filled {
			st = StyleSecondary
		}
		for _, l := range wrapLines(s.FirstMessage, w, 2) {
			lines = append(lines, st.Render(l))
		}
	}

	sep := " · "
	var meta []string
	if filled {
		sep = "  ·  "
	} else if showAgent {
		if label, _ := agentLabel(s.Agent); label != "" {
			meta = append(meta, dimStyle.Render(label))
		}
	}
	if s.ModelName != "" {
		meta = append(meta, lipgloss.NewStyle().Foreground(modelColorOf(s.ModelColor)).Render(s.ModelName))
	}
	switch {
	case s.TurnCount == 1:
		meta = append(meta, dimStyle.Render("1 turn"))
	case s.TurnCount > 1:
		meta = append(meta, dimStyle.Render(fmt.Sprintf("%d turns", s.TurnCount)))
	}
	if s.Tokens > 0 {
		meta = append(meta, dimStyle.Render(formatTokens(s.Tokens)+" tok"))
	}
	if s.DurationMs > 0 {
		meta = append(meta, dimStyle.Render(formatDuration(s.DurationMs)))
	}
	if len(meta) > 0 {
		lines = append(lines, cutText(strings.Join(meta, dimStyle.Render(sep)), w))
	}

	f := cardFrame{mark: ColorTextMuted, border: ColorLine, selected: sel}
	return m.statusCard(f, lines, cardW)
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

// historySessionTitle picks the best label for a past session.
func historySessionTitle(s session.HistorySession) string {
	if s.Title != "" {
		return s.Title
	}
	if s.FirstMessage != "" {
		return s.FirstMessage
	}
	return s.SessionID
}
