package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/MunifTanjim/argus/internal/api"
)

type addProjectStep int

const (
	addProjectStepNode addProjectStep = iota
	addProjectStepPath
)

// addProjectComp is the "add project" flow: a node, then a path on it.
type addProjectComp struct {
	step   addProjectStep
	nodes  []api.NodeInfo // node step shown when ≥2
	cursor int            // node step
	nodeID string         // chosen node ("" = local/single)
	path   dirInput
	back   container // the focus to return to when the flow ends
}

func (a addProjectComp) section() string           { return "add-project" }
func (a addProjectComp) raw(*ctx) bool             { return a.step == addProjectStepPath }
func (a addProjectComp) spins(*ctx) bool           { return false }
func (a addProjectComp) fullScreen(*ctx) fullLevel { return notFull }
func (a addProjectComp) footer(*ctx) []binding     { return nil }
func (a addProjectComp) close(*ctx) tea.Cmd        { return nil }
func (a addProjectComp) offers(*ctx) []binding     { return nil }
func (a addProjectComp) commands(*ctx) []binding   { return nil }
func (a addProjectComp) pageStep(c *ctx) int       { return c.m.listPageStep() }
func (a addProjectComp) layer() layer              { return overLayer }
func (a addProjectComp) backFocus() container      { return a.back }

func (a addProjectComp) withBack(b container) flow { a.back = b; return a }

func newAddProject(c *ctx, nodes []api.NodeInfo) (addProjectComp, tea.Cmd) {
	a := addProjectComp{nodes: nodes, path: newDirInput()}
	if len(nodes) >= 2 {
		return a, nil
	}
	if len(nodes) == 1 {
		a.nodeID = nodes[0].ID
	}
	cmd := a.startPath(c) // 0 nodes → empty nodeID (sole node, server-side)
	return a, cmd
}

func (a *addProjectComp) startPath(c *ctx) tea.Cmd {
	a.step = addProjectStepPath
	return a.path.start(c.m, a.nodeID)
}

func (a addProjectComp) update(c *ctx, msg tea.Msg) (component, tea.Cmd) {
	if a.step != addProjectStepPath {
		return a, nil
	}
	switch msg := msg.(type) {
	case dirsDueMsg:
		return a, a.path.due(c.m, msg)
	case dirsMsg:
		a.path.apply(msg)
	case tea.PasteMsg:
		return a, a.path.paste(msg.Content)
	}
	return a, nil
}

func (a addProjectComp) handleKey(c *ctx, msg tea.KeyPressMsg) (component, tea.Cmd, bool) {
	// Typed keys stay literal, so only esc leaves while typing.
	back := msg.String() == "esc"
	if !a.raw(c) {
		back = c.m.matches(msg, listKeys.Back)
	}
	if back {
		endFlow(c, a)
		return a, nil, true
	}
	var cmd tea.Cmd
	switch a.step {
	case addProjectStepNode:
		var pick bool
		if a.cursor, pick = choiceListKey(c, msg, a.cursor, len(a.nodes)); pick && a.cursor < len(a.nodes) {
			a.nodeID = a.nodes[a.cursor].ID
			cmd = a.startPath(c)
		}
	case addProjectStepPath:
		if msg.String() == "enter" {
			p := strings.TrimSpace(a.path.Value())
			if p == "" {
				break
			}
			endFlow(c, a)
			cmd = c.m.addProjectCmd(a.nodeID, p)
			break
		}
		cmd = a.path.key(msg)
	}
	return a, cmd, true
}

func (a addProjectComp) click(c *ctx, t hitTarget, focused bool) (component, tea.Cmd) {
	if a.step != addProjectStepNode {
		return a, nil
	}
	if focused && t.index == a.cursor {
		comp, cmd, _ := a.handleKey(c, enterKey)
		return comp, cmd
	}
	a.cursor = t.index
	return a, nil
}

func (a addProjectComp) wheel(_ *ctx, d int) (component, tea.Cmd) {
	if a.step == addProjectStepNode && len(a.nodes) > 0 {
		a.cursor = cursorBy(a.cursor, d, len(a.nodes))
	}
	return a, nil
}

func (a addProjectComp) view(c *ctx, w, h int) string {
	cardW := historyWidth(w)
	title := headerStyle.Render("add project")
	avail := max(1, h-4)
	var body string
	switch a.step {
	case addProjectStepNode:
		cards := nodeChoiceCards(a.nodes, a.cursor, cardW, func(n api.NodeInfo) string {
			return viaLabel(c.m.nodeVias[n.ID])
		})
		body = StyleSecondaryBold.Render("Add on which node?") + "\n\n" +
			renderCardList(c.below(4), "add-project", cards, a.cursor, max(1, avail-2), true)
	case addProjectStepPath:
		body = StyleSecondaryBold.Render("Project directory") + "\n\n" + a.path.view(cardW, avail-3)
	}
	return centerBlock(title+"\n\n"+body, cardW, w)
}

func (a addProjectComp) footerText(*ctx) string {
	if a.step == addProjectStepPath {
		return dimStyle.Render(dirInputHint)
	}
	return dimStyle.Render("enter select · esc cancel")
}

// beginAddProject opens the flow (see beginFlow).
func (m model) beginAddProject(nodes []api.NodeInfo) (model, tea.Cmd) {
	c := &ctx{m: &m}
	a, cmd := newAddProject(c, nodes)
	beginFlow(c, a)
	return m, tea.Batch(cmd, m.apply(c))
}

// addProjectNodesCmd asks server.info which nodes a project can be added on. A
// call error yields no nodes, leaving node_id empty for the sole node.
func (m model) addProjectNodesCmd() tea.Cmd {
	client := m.client
	return func() tea.Msg {
		var info api.ServerInfo
		_ = client.Call(api.MethodServerInfo, nil, &info)
		return addProjectNodesMsg{nodes: info.Nodes}
	}
}

func (m model) addProjectCmd(nodeID, path string) tea.Cmd {
	client := m.client
	return func() tea.Msg {
		var res api.ProjectAddResult
		err := client.Call(api.MethodProjectAdd, api.ProjectAddParams{NodeID: nodeID, Path: path}, &res)
		return projectAddedMsg{projectID: res.ProjectID, name: res.Name, err: err}
	}
}
