package tui

import (
	"fmt"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	xansi "github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/client"
	"github.com/MunifTanjim/argus/internal/session"
)

const hostPollEvery = 30 * time.Second

type hostEntry struct {
	info api.HostInfo
	err  error
}

func (m model) hostInfoCmd(nodeID string) tea.Cmd {
	client := m.client
	return func() tea.Msg {
		var info api.HostInfo
		err := client.Call(api.MethodHostInfo, api.HostInfoParams{NodeID: nodeID}, &info)
		return hostInfoMsg{nodeID: nodeID, info: info, err: err}
	}
}

func (m model) setWakelockCmd(nodeID, until string) tea.Cmd {
	client := m.client
	return func() tea.Msg {
		var w api.HostWakelock
		err := client.Call(api.MethodHostSetWakelock, api.HostSetWakelockParams{NodeID: nodeID, Until: until}, &w)
		return hostWakelockMsg{nodeID: nodeID, wakelock: w, err: err}
	}
}

func hostTick(nodeID string, gen int) tea.Cmd {
	return tea.Tick(hostPollEvery, func(time.Time) tea.Msg { return hostTickMsg{nodeID: nodeID, gen: gen} })
}

func openNodeSummary(c *ctx, nodeID string) tea.Cmd {
	c.replaceBase(summaryComp{kind: rowNode, id: nodeID})
	return c.m.hostInfoCmd(nodeID)
}

// An unknown node has none.
func (m model) nodeHasWakelock(nodeID string) bool {
	n, ok := m.node(nodeID)
	return ok && n.Capabilities.HostWakelock
}

// screenShareNode is node nodeID when it serves screens. An unknown node
// serves none.
func (m model) screenShareNode(nodeID string) (api.NodeInfo, bool) {
	n, ok := m.node(nodeID)
	return n, ok && len(n.Capabilities.Screen) > 0
}

func (m model) showsNodeSummary(nodeID string) bool {
	s, ok := m.baseComp().(summaryComp)
	return ok && s.kind == rowNode && s.id == nodeID
}

// Each reply re-arms one tick under a new gen, so older ticks go stale and
// polls never stack.
func (m model) updateHost(msg tea.Msg) (model, tea.Cmd) {
	switch msg := msg.(type) {
	case hostInfoMsg:
		if m.hosts == nil {
			m.hosts = map[string]hostEntry{}
		}
		m.hosts[msg.nodeID] = hostEntry{info: msg.info, err: msg.err}
		if !m.showsNodeSummary(msg.nodeID) {
			return m, nil
		}
		m.hostGen++
		return m, hostTick(msg.nodeID, m.hostGen)
	case hostTickMsg:
		if msg.gen != m.hostGen || !m.showsNodeSummary(msg.nodeID) {
			return m, nil
		}
		return m, m.hostInfoCmd(msg.nodeID)
	case hostWakelockMsg:
		if msg.err != nil {
			m.flash = "wakelock failed: " + msg.err.Error()
		} else if e, ok := m.hosts[msg.nodeID]; ok && e.err == nil {
			e.info.Wakelock = msg.wakelock
			m.hosts[msg.nodeID] = e
		}
		return m, m.hostInfoCmd(msg.nodeID)
	}
	return m, nil
}

// hostLines renders a node's host details; via is the node's link, "" when
// it has none.
func hostLines(e hostEntry, via string, failure *client.LinkFailure, wakelock bool, now time.Time, w int) string {
	if e.err != nil {
		return truncateLine(StyleErrorBold.Render("host info error: "+e.err.Error()), w) + "\n\n"
	}
	var b strings.Builder
	row := func(label, value string) {
		b.WriteString(truncateLine("  "+dimStyle.Render(fmt.Sprintf("%-*s", hostLabelWidth, label))+value, w) + "\n")
	}
	if e.info.OS != "" {
		row("OS", e.info.OS)
	}
	row("Uptime", fmtUptime(e.info.UptimeSeconds))
	if bat := e.info.Battery; bat != nil {
		row("Battery", fmtBattery(*bat))
	}
	if via != "" && failure != nil {
		row("Via", via+" · "+linkFailureTitle(failure.Kind))
		indent := strings.Repeat(" ", 2+hostLabelWidth)
		for _, l := range failureReasonLines(failure.Reason, w-len(indent)) {
			b.WriteString(truncateLine(indent+dimStyle.Render(l), w) + "\n")
		}
	} else if via != "" {
		row("Via", via)
	}
	if wakelock {
		row("Wakelock", fmtWakelock(e.info.Wakelock.Until, now))
	}
	return b.String() + "\n"
}

// failureReasonLines fits a link failure's reason to at most three lines of w
// cells. The reason can carry a remote host's ssh stderr, so escape sequences
// and control characters are dropped first.
func failureReasonLines(reason string, w int) []string {
	plain := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, xansi.Strip(reason))
	return wrapLines(plain, w, 3)
}

// hostLabelWidth is the width of a host line's label column.
const hostLabelWidth = 11

// linkFailureTitle names what a node lacks for a link failure of kind.
func linkFailureTitle(kind string) string {
	if kind == api.ViaSSH {
		return "no SSH link"
	}
	return "no direct link"
}

// nodeLinkFailure is why nodeID has no direct link, while it is on the
// gateway.
func (m model) nodeLinkFailure(nodeID string) *client.LinkFailure {
	f, ok := m.linkFailures[nodeID]
	if !ok || m.nodeVias[nodeID] != api.ViaGateway {
		return nil
	}
	return &f
}

func fmtUptime(secs int64) string {
	units := []struct {
		n    int64
		unit string
	}{{secs / 86400, "d"}, {secs % 86400 / 3600, "h"}, {secs % 3600 / 60, "m"}}
	var parts []string
	for _, u := range units {
		if u.n > 0 || len(parts) > 0 {
			parts = append(parts, fmt.Sprintf("%d%s", u.n, u.unit))
		}
	}
	if len(parts) == 0 {
		return "<1m"
	}
	return strings.Join(parts, " ")
}

var batteryStates = map[string]string{
	"charging": "charging", "discharging": "discharging", "full": "full", "not_charging": "not charging",
}

func fmtBattery(b api.HostBattery) string {
	s := fmt.Sprintf("%d%%", b.Percent)
	if st, ok := batteryStates[b.State]; ok {
		s += " · " + st
	}
	return s
}

func fmtWakelock(until string, now time.Time) string {
	switch until {
	case "":
		return "off"
	case api.HostWakelockIndefinite:
		return "on until turned off"
	}
	t, err := time.Parse(time.RFC3339, until)
	if err != nil {
		return "on"
	}
	t = t.In(now.Location())
	if y, mo, d := t.Date(); y == now.Year() && mo == now.Month() && d == now.Day() {
		return "on until " + t.Format("15:04")
	}
	return "on until " + t.Format("Jan 2 15:04")
}

type wakelockChoice struct {
	label string
	dur   time.Duration
	fixed string // the until value when dur is 0
}

func (ch wakelockChoice) until(now time.Time) string {
	if ch.dur == 0 {
		return ch.fixed
	}
	return now.UTC().Add(ch.dur).Format(time.RFC3339)
}

func wakelockChoices(on bool) []wakelockChoice {
	cs := []wakelockChoice{
		{label: "30 minutes", dur: 30 * time.Minute},
		{label: "1 hour", dur: time.Hour},
		{label: "4 hours", dur: 4 * time.Hour},
		{label: "8 hours", dur: 8 * time.Hour},
		{label: "Until I turn it off", fixed: api.HostWakelockIndefinite},
	}
	if on {
		cs = append(cs, wakelockChoice{label: "Off"})
	}
	return cs
}

func openWakelockPicker(c *ctx, nodeID, label string) tea.Cmd {
	if !c.m.nodeHasWakelock(nodeID) {
		c.setFlash("wakelock is not supported on this node")
		return nil
	}
	e, ok := c.m.hosts[nodeID]
	if !ok || e.err != nil {
		c.setFlash("host info is not loaded yet")
		return c.m.hostInfoCmd(nodeID)
	}
	c.openPopup(wakelockPicker(nodeID, label, wakelockChoices(e.info.Wakelock.Until != "")))
	return nil
}

// wakelockPicker asks how long node nodeID, named label, stays awake.
func wakelockPicker(nodeID, label string, choices []wakelockChoice) choicePicker {
	labels := make([]string, len(choices))
	for i, ch := range choices {
		labels[i] = ch.label
	}
	return newChoicePicker("wakelock", "Keep "+label+" awake", labels, func(c *ctx, i int) tea.Cmd {
		return c.m.setWakelockCmd(nodeID, choices[i].until(time.Now()))
	})
}

// contextNode is the node of what is in focus: a node row or a node summary;
// else the node of the project, workspace, or session in focus, by its id, or
// of a node's terminals. On a local socket, whose ids name no node, every item
// is the local node's.
// A focused sidebar list answers from its cursor row only.
func (m *model) contextNode() (string, bool) {
	switch f := m.focusedComp().(type) {
	case projectTreeComp:
		if r, ok := f.cursorRow(); ok {
			return m.rowNode(r.kind, r.id)
		}
		return "", false
	case sidebarSessionsComp:
		c := &ctx{m: m}
		if id, ok := f.selectedRow(c); ok {
			return m.idNode(id)
		}
		if _, _, id, ok := f.cursor(c); ok {
			return m.idNode(id)
		}
		return "", false
	}
	switch b := m.contextComp().(type) {
	case summaryComp:
		return m.rowNode(b.kind, b.id)
	case terminalsComp:
		if b.nodeID != "" {
			return b.nodeID, true
		}
	case homeComp:
		if b.cursor < len(m.order) {
			return m.idNode(m.order[b.cursor])
		}
		return "", false
	}
	if m.inSession() {
		return m.idNode(m.liveSessionID())
	}
	return m.idNode(m.currentWorkspace())
}

// rowNodeID is the node of a tree row, or a summary, of kind and id: a node's
// id, else the node of a project or workspace id. plain is set for a project or
// workspace id with no node, one of this machine; its node id is empty. A home
// row has no node.
func rowNodeID(kind projRowKind, id string) (nodeID string, plain, ok bool) {
	switch kind {
	case rowNode:
		return id, false, true
	case rowProject, rowWorkspace:
		nodeID, _, composite := session.SplitCompositeID(id)
		return nodeID, !composite, true
	}
	return "", false, false
}

// rowNode is rowNodeID for contextNode: a plain id is the local node's on a
// local socket, and no node's otherwise.
func (m *model) rowNode(kind projRowKind, id string) (string, bool) {
	nodeID, plain, ok := rowNodeID(kind, id)
	return nodeID, ok && (!plain || m.local())
}

// idNode is the node of a project, workspace, or session id: the node of a
// composite id, or the local node on a local socket.
func (m *model) idNode(id string) (string, bool) {
	if m.local() {
		return "", id != ""
	}
	nodeID, _, ok := session.SplitCompositeID(id)
	return nodeID, ok
}

// local reports whether the TUI is on a local socket: its one node is the
// local node, whose id is empty.
func (m *model) local() bool {
	_, ok := m.node("")
	return ok
}

// screenNode is the node in context when it serves screens.
func (m *model) screenNode() (api.NodeInfo, bool) {
	id, ok := m.contextNode()
	if !ok {
		return api.NodeInfo{}, false
	}
	return m.screenShareNode(id)
}
