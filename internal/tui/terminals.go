package tui

import (
	"os"
	"slices"
	"strings"
	"sync"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/tmux"
)

// loadTerminalsCmd also reads server.info, so the node list that picks where a
// terminal runs stays as fresh as the terminals.
func (m model) loadTerminalsCmd() tea.Cmd {
	client, loads := m.client, m.terminalLoads
	load := func() tea.Msg {
		var info api.ServerInfo
		_ = client.Call(api.MethodServerInfo, nil, &info)
		var res api.TerminalListResult
		err := client.Call(api.MethodTerminalList, nil, &res)
		return terminalsMsg{list: res.Terminals, failed: res.FailedNodes, nodes: info.Nodes, err: err}
	}
	if loads == nil {
		return load
	}
	return func() tea.Msg { return loads.run(load) }
}

// loadCoalescer runs one load at a time. A load requested while one runs is
// folded into a single rerun after it, whose result is the one delivered.
type loadCoalescer struct {
	mu      sync.Mutex
	running bool
	again   bool
}

func (c *loadCoalescer) run(load func() tea.Msg) tea.Msg {
	c.mu.Lock()
	if c.running {
		c.again = true
		c.mu.Unlock()
		return nil
	}
	c.running = true
	c.mu.Unlock()
	for {
		msg := load()
		c.mu.Lock()
		if !c.again {
			c.running = false
			c.mu.Unlock()
			return msg
		}
		c.again = false
		c.mu.Unlock()
	}
}

// mergeTerminals keeps the previous terminals of the nodes that failed to list.
func mergeTerminals(prev, list []api.Terminal, failed []string) []api.Terminal {
	if len(failed) == 0 {
		return list
	}
	merged := slices.Clone(list)
	for _, t := range prev {
		if slices.Contains(failed, t.NodeID) {
			merged = append(merged, t)
		}
	}
	api.SortTerminalsByNode(merged)
	return merged
}

func (m model) createTerminalCmd(nodeID string) tea.Cmd {
	return m.callTerminalCreate(api.TerminalCreateParams{NodeID: nodeID})
}

// ws is a composite workspace id.
func (m model) createWorkspaceTerminalCmd(ws string) tea.Cmd {
	nodeID, localID, _ := session.SplitCompositeID(ws)
	return m.callTerminalCreate(api.TerminalCreateParams{NodeID: nodeID, WorkspaceID: localID})
}

func (m model) callTerminalCreate(p api.TerminalCreateParams) tea.Cmd {
	client := m.client
	return func() tea.Msg {
		var t api.Terminal
		if err := client.Call(api.MethodTerminalCreate, p, &t); err != nil {
			return terminalActionMsg{verb: "new terminal", err: err}
		}
		return terminalActionMsg{verb: "new terminal", created: &t}
	}
}

func (m model) renameTerminalCmd(id, name string) tea.Cmd {
	client := m.client
	return func() tea.Msg {
		return terminalActionMsg{verb: "rename terminal", err: client.Call(api.MethodTerminalRename, api.TerminalRenameParams{TerminalID: id, Name: name}, nil)}
	}
}

func (m model) killTerminalCmd(id string) tea.Cmd {
	client := m.client
	return func() tea.Msg {
		return terminalActionMsg{verb: "kill terminal", err: client.Call(api.MethodTerminalKill, api.TerminalRef{TerminalID: id}, nil)}
	}
}

// askKillTerminal opens a popup that asks before it kills terminal x.
func askKillTerminal(c *ctx, x api.Terminal) {
	id := x.ID
	c.openPopup(confirmPopup{popupID: "kill-terminal", title: "Kill terminal", action: "Kill", detail: "its shell stops", cursor: 1,
		live: func(c *ctx) confirmLive {
			x, ok := c.m.terminalByID(id)
			if !ok {
				return confirmLive{body: []string{"This terminal closed."}, gone: true}
			}
			return confirmLive{body: []string{"Kill " + terminalTitle(x) + "?"}}
		},
		accept: func(c *ctx) tea.Cmd { return c.m.killTerminalCmd(id) }})
}

func terminalTitle(t api.Terminal) string {
	switch {
	case t.Name != "":
		return t.Name
	case t.Command != "":
		return t.Command
	}
	return "terminal"
}

func (m model) terminalByID(id string) (api.Terminal, bool) {
	for _, t := range m.terminals {
		if t.ID == id {
			return t, true
		}
	}
	return api.Terminal{}, false
}

func (m model) terminalNodes() []api.NodeInfo {
	var out []api.NodeInfo
	for _, n := range m.nodeInfo {
		if n.Capabilities.Terminal {
			out = append(out, n)
		}
	}
	return out
}

// terminalClientPane is this TUI's own pane on the terminal's node, so the node
// can refuse to open the terminal that holds this TUI. For a Rex terminal it is
// the Rex block of this TUI. For a tmux terminal it is the tmux pane, when the
// TUI runs inside argus's tmux server.
func terminalClientPane(t api.Terminal, hostname, tmuxEnv, tmuxPane, rexBlock string) string {
	if !sameMachine(t.NodeID, t.NodeLabel, hostname) {
		return ""
	}
	// Through the gateway, the ID starts with the node ID. A tmux server that
	// started inside a Rex block gives its panes that $REX_BLOCK, so a TUI there
	// cannot open that block. $TMUX_PANE has a similar limit.
	if strings.HasPrefix(strings.TrimPrefix(t.ID, session.CompositeID(t.NodeID, "")), session.RexBlockPrefix) {
		return rexBlock
	}
	if session.TmuxServer(tmux.SocketBaseFromEnv(tmuxEnv)) != session.TmuxServerArgus {
		return ""
	}
	return tmuxPane
}

// attachTerminal opens the live screen on terminal t; row is the tree row that
// the screen belongs to.
func attachTerminal(c *ctx, t api.Terminal, row string) tea.Cmd {
	m := c.m
	cols, rows := m.termDims()
	host, _ := os.Hostname()
	s := screenComp{
		terminalID: t.ID, title: terminalTitle(t), node: nodeName(t.NodeLabel, t.NodeID), row: row,
		clientPane: terminalClientPane(t, host, os.Getenv("TMUX"), os.Getenv("TMUX_PANE"), os.Getenv("REX_BLOCK")),
	}
	s = s.attached(cols, rows, m.palette)
	c.open(s)
	return m.termOpenCmd(s.openParams(cols, rows))
}

// terminalNodePicker asks which node a new terminal runs on.
type terminalNodePicker struct {
	nodes  []api.NodeInfo
	cursor int
}

func (p terminalNodePicker) id() string                            { return "terminal-node" }
func (p terminalNodePicker) keySection() string                    { return "" }
func (p terminalNodePicker) spins(*ctx) bool                       { return false }
func (p terminalNodePicker) update(*ctx, tea.Msg) (popup, tea.Cmd) { return p, nil }

func (p terminalNodePicker) handleKey(c *ctx, msg tea.KeyPressMsg) (popup, tea.Cmd) {
	switch msg.String() {
	case "esc":
		c.closePopup()
	case "up", "k":
		p.cursor = cursorUp(p.cursor)
	case "down", "j":
		p.cursor = cursorDown(p.cursor, len(p.nodes))
	case "enter":
		c.closePopup()
		return p, c.m.createTerminalCmd(p.nodes[p.cursor].ID)
	}
	return p, nil
}

func (p terminalNodePicker) click(c *ctx, t hitTarget) (popup, tea.Cmd) {
	p.cursor = t.index
	return p.handleKey(c, enterKey)
}

func (p terminalNodePicker) wheel(_ *ctx, d int) (popup, tea.Cmd) {
	p.cursor = cursorBy(p.cursor, d, len(p.nodes))
	return p, nil
}

func (p terminalNodePicker) draw(c *ctx, scr uv.Screen, _ uv.Rectangle) {
	area := c.m.mainRect()
	f := pickerFrame(area)
	f.title = "New terminal on which node?"
	f.help = c.m.hints(f.innerWidth(), hint("enter", "select"), hint("esc", "cancel"))
	l := itemLines{key: "terminal-node-picker"}
	for i, n := range p.nodes {
		l.add(i, spawnChoiceRow(nodeName(n.Label, n.ID), viaLabel(c.m.nodeVias[n.ID]), i == p.cursor, f.innerWidth()))
	}
	f.parts = l.window(f.bodyCtx(c), p.cursor, f.bodyHeight())
	c.hitRect(drawCenter(scr, area, f.render()))
}

type nodeTab int

const (
	nodeTabProjects nodeTab = iota
	nodeTabTerminals
)

var nodeTabLabels = []string{"Projects", "Terminals"}

// nodeHasTerminals is false only for a node that reports no terminals; a node not
// in the last server.info gets the tab, and its create reports any error.
func (m model) nodeHasTerminals(nodeID string) bool {
	n, ok := m.node(nodeID)
	return !ok || n.Capabilities.Terminal
}

func (m model) node(id string) (api.NodeInfo, bool) {
	for _, n := range m.nodeInfo {
		if n.ID == id {
			return n, true
		}
	}
	return api.NodeInfo{}, false
}

func (m model) nodeTabs(active nodeTab) string { return m.tabLine(nodeTabLabels, int(active)) }

func (m model) tabLine(labels []string, active int) string {
	return tabLine(labels, active, m.lit(mainPane))
}

// tabGap is the number of blank cells between two tabs.
const tabGap = 2

// tabLine draws a tab row: the active tab in the pane head style, the others
// dim. The main pane and the sidebars share it.
func tabLine(labels []string, active int, focused bool) string {
	parts := make([]string, len(labels))
	for i, l := range labels {
		st := StyleDim
		if i == active {
			st = headStyle(focused)
		}
		parts[i] = st.Render(l)
	}
	return strings.Join(parts, StyleDim.Render(strings.Repeat(" ", tabGap)))
}

func (m model) hitNodeTabs(c *ctx, x int) { c.hitTabs(x, 0, tabGap, nodeTabLabels...) }

type wsTab int

// Home's order; Terminals is last so a node without terminals drops it.
const (
	wsTabSessions wsTab = iota
	wsTabHistory
	wsTabTerminals
)

var wsTabLabels = []string{"Sessions", "History", "Terminals"}

func (m model) wsTabCount(ws string) int {
	if m.wsHasTerminals(ws) {
		return len(wsTabLabels)
	}
	return len(wsTabLabels) - 1
}

// wsTabsHeader drops the Terminals tab for a node without terminals; x is the tabs'
// column, for their click zones.
func (m model) wsTabsHeader(c *ctx, ws string, active wsTab, x int) string {
	labels := wsTabLabels[:m.wsTabCount(ws)]
	c.hitTabs(x, 0, tabGap, labels...)
	return m.tabLine(labels, int(active))
}

func openWsTab(c *ctx, ws string, t wsTab) tea.Cmd {
	switch t {
	case wsTabHistory:
		return openHistory(c, historyComp{ws: ws})
	case wsTabTerminals:
		return openWorkspaceTerminals(c, ws)
	}
	openWorkspaceSessions(c, ws)
	return nil
}

func stepWsTab(c *ctx, ws string, from wsTab, d int) tea.Cmd {
	n := c.m.wsTabCount(ws)
	return openWsTab(c, ws, wsTab((int(from)+d+n)%n))
}

func (m model) wsHasTerminals(ws string) bool {
	nodeID, _, _ := session.SplitCompositeID(ws)
	return m.nodeHasTerminals(nodeID)
}

func openWorkspaceSessions(c *ctx, ws string) { c.replaceBase(workspaceComp{ws: ws}) }

func openWorkspaceTerminals(c *ctx, ws string) tea.Cmd {
	c.replaceBase(terminalsComp{ws: ws})
	return c.m.loadTerminalsCmd()
}

func openNodeTerminals(c *ctx, nodeID string) tea.Cmd {
	c.replaceBase(terminalsComp{nodeID: nodeID})
	return c.m.loadTerminalsCmd()
}

type projTab int

const (
	projTabWorkspaces projTab = iota
	projTabHistory
)

var projTabLabels = []string{"Workspaces", "History"}

// projTabsHeader is the project's tab line; x is the tabs' column, for their
// click zones.
func (m model) projTabsHeader(c *ctx, active projTab, x int) string {
	c.hitTabs(x, 0, tabGap, projTabLabels...)
	return m.tabLine(projTabLabels, int(active))
}

func openProjectSummary(c *ctx, projectID string) {
	c.replaceBase(summaryComp{kind: rowProject, id: projectID})
}

func openProjTab(c *ctx, projectID string, t projTab) tea.Cmd {
	if t == projTabHistory {
		return openHistory(c, historyComp{projectID: projectID})
	}
	openProjectSummary(c, projectID)
	return nil
}

func stepProjTab(c *ctx, projectID string, from projTab, d int) tea.Cmd {
	n := len(projTabLabels)
	return openProjTab(c, projectID, projTab((int(from)+d+n)%n))
}
