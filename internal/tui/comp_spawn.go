package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	xansi "github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/session"
)

// spawnComp is the "new session" flow.
type spawnComp struct {
	spawnState
	back container // the focus to return to when the flow ends
}

func (s spawnComp) section() string { return "spawn" }

// raw while typing; the list steps take resolved keys.
func (s spawnComp) raw(*ctx) bool {
	return s.step == spawnStepPrompt || s.step == spawnStepDir && s.custom || s.filter.on
}

func (s spawnComp) spins(*ctx) bool           { return false }
func (s spawnComp) fullScreen(*ctx) fullLevel { return notFull }
func (s spawnComp) footer(*ctx) []binding     { return nil }
func (s spawnComp) close(*ctx) tea.Cmd        { return nil }
func (s spawnComp) offers(*ctx) []binding     { return nil }
func (s spawnComp) commands(*ctx) []binding   { return nil }
func (s spawnComp) pageStep(c *ctx) int       { return c.m.listPageStep() }
func (s spawnComp) layer() layer              { return overLayer }
func (s spawnComp) backFocus() container      { return s.back }

func (s spawnComp) withBack(b container) flow { s.back = b; return s }

// newSpawn starts the full flow. A lone node without tmux stays on the node
// step so its disabled state is visible rather than auto-selected.
func newSpawn(c *ctx, nodes []api.NodeInfo, projects []session.HistoryProject) (spawnComp, tea.Cmd) {
	s := spawnComp{spawnState: spawnState{nodes: nodes, allProjects: projects}}
	s.cwd = newDirInput()
	if len(nodes) >= 2 {
		s.step = spawnStepNode
		return s, nil
	}
	if len(nodes) == 1 {
		if !nodes[0].Capabilities.SpawnSession {
			s.step = spawnStepNode
			return s, nil
		}
		s.nodeID = nodes[0].ID
	}
	cmd := s.startAgentStep(c) // 0 nodes → empty nodeID (sole node, server-side)
	return s, cmd
}

func newPresetSpawn(c *ctx, nodeID, cwd, prompt string) (spawnComp, tea.Cmd) {
	s := spawnComp{spawnState: spawnState{nodeID: nodeID, fixedCwd: true, presetPrompt: prompt}}
	s.cwd = newDirInput()
	s.cwd.SetValue(cwd)
	cmd := s.startAgentStep(c)
	return s, cmd
}

func openPresetSpawn(c *ctx, nodeID, cwd, prompt string) tea.Cmd {
	s, cmd := newPresetSpawn(c, nodeID, cwd, prompt)
	if !replaceFlow(c, s) {
		openFlow(c, s)
	}
	return cmd
}

func (s *spawnComp) startAgentStep(c *ctx) tea.Cmd {
	s.step = spawnStepAgent
	s.agents = nil // loading
	s.cursor = 0
	return c.m.fetchSpawnAgents(s.nodeID)
}

func (s *spawnComp) enterPrompt(c *ctx) tea.Cmd {
	s.step = spawnStepPrompt
	s.query, s.filter = "", filterPrompt{} // a filter opened on the step before stays behind
	s.prompt = newSpawnPromptArea()
	s.prompt.SetWidth(historyWidth(c.m.bodyWidth()))
	s.prompt.SetHeight(max(1, c.m.bodyHeight()-6))
	s.name, s.nameFocus = newTextInput(), false
	s.name.Placeholder = "none"
	return s.prompt.Focus()
}

// toggleNameFocus moves focus between the name field and the prompt.
func (s *spawnComp) toggleNameFocus() tea.Cmd {
	s.nameFocus = !s.nameFocus
	if s.nameFocus {
		s.prompt.Blur()
		return s.name.Focus()
	}
	s.name.Blur()
	return s.prompt.Focus()
}

// An agent-less spawn has no models to ask about.
func (s *spawnComp) afterAgentStep(c *ctx) tea.Cmd {
	if s.agent == "" {
		return s.afterModelStep(c)
	}
	s.step = spawnStepModel
	s.models, s.modelsErr, s.model = nil, "", "" // loading
	s.query, s.filter = "", filterPrompt{}
	s.cursor = 0
	return c.m.fetchSpawnModels(s.nodeID, s.agent)
}

func (s *spawnComp) afterModelStep(c *ctx) tea.Cmd {
	if !s.fixedCwd {
		s.enterDirStep()
		if len(s.dirs) == 0 {
			return s.startCustom(c)
		}
		return nil
	}
	cmd := s.enterPrompt(c)
	s.prompt.SetValue(s.presetPrompt)
	return cmd
}

func (s *spawnComp) startCustom(c *ctx) tea.Cmd {
	s.custom = true
	return s.cwd.start(c.m, s.nodeID)
}

func (s spawnComp) update(c *ctx, msg tea.Msg) (component, tea.Cmd) {
	switch msg := msg.(type) {
	case spawnAgentsMsg:
		if s.step != spawnStepAgent || msg.nodeID != s.nodeID {
			return s, nil // the flow moved on, or the node changed under a slow probe
		}
		if msg.err != nil || len(msg.agents) <= 1 {
			if len(msg.agents) == 1 {
				s.agent = msg.agents[0].ID
			}
			cmd := s.afterAgentStep(c)
			return s, cmd
		}
		s.agents = msg.agents // cursor stays 0 (set by startAgentStep; frozen while loading)
	case spawnModelsMsg:
		if s.step != spawnStepModel || msg.nodeID != s.nodeID || msg.agent != s.agent {
			return s, nil // the flow moved on, or the reply is for another node or agent
		}
		switch {
		case msg.err != nil:
			s.modelsErr = msg.err.Error()
		case len(msg.models) == 0:
			cmd := s.afterModelStep(c)
			return s, cmd
		default:
			s.models = msg.models
		}
	case dirsDueMsg:
		if s.step == spawnStepDir && s.custom {
			return s, s.cwd.due(c.m, msg)
		}
	case dirsMsg:
		if s.step == spawnStepDir && s.custom {
			s.cwd.apply(msg)
		}
	case tea.PasteMsg:
		switch {
		case s.step == spawnStepPrompt && s.nameFocus:
			var cmd tea.Cmd
			s.name, cmd = s.name.Update(msg)
			return s, cmd
		case s.step == spawnStepPrompt:
			s.prompt.SetValue(s.prompt.Value() + msg.Content)
		case s.step == spawnStepDir && s.custom:
			return s, s.cwd.paste(msg.Content)
		}
	}
	return s, nil
}

// listKey reports whether msg was a list key.
func (s *spawnComp) listKey(c *ctx, msg tea.KeyPressMsg, n int) bool {
	var open bool
	s.cursor, open = choiceListKey(c, msg, s.cursor, n)
	return open
}

// choiceListKey moves cursor over n choices, and reports whether msg picks the
// one under it.
func choiceListKey(c *ctx, msg tea.KeyPressMsg, cursor, n int) (int, bool) {
	m, k, step := c.m, listKeys, c.m.cardListPageStep()
	switch {
	case m.matches(msg, k.Up):
		cursor = cursorUp(cursor)
	case m.matches(msg, k.Down):
		cursor = cursorDown(cursor, n)
	case m.matches(msg, k.Top):
		cursor = 0
	case m.matches(msg, k.Bottom):
		cursor = cursorBottom(n)
	case m.matches(msg, k.HalfUp):
		cursor = max(0, cursor-step)
	case m.matches(msg, k.HalfDown):
		cursor = min(cursorBottom(n), cursor+step)
	case m.matches(msg, k.PageUp):
		cursor = cursorBy(cursor, -2*step, n)
	case m.matches(msg, k.PageDown):
		cursor = cursorBy(cursor, 2*step, n)
	case m.matches(msg, k.Open):
		return cursor, true
	}
	return cursor, false
}

func (s spawnComp) handleKey(c *ctx, msg tea.KeyPressMsg) (component, tea.Cmd, bool) {
	if s.filter.on {
		var cmd tea.Cmd
		s.filter, cmd, s.query = s.filter.handleKey(msg)
		s.query = strings.TrimSpace(s.query)
		s.cursor = min(s.cursor, cursorBottom(s.choices()))
		return s, cmd, true
	}
	// Typed keys stay literal, so only esc leaves while typing.
	back := msg.String() == "esc"
	if !s.raw(c) {
		back = c.m.matches(msg, listKeys.Back)
	}
	switch {
	case back && s.query != "" && (s.step == spawnStepModel || s.step == spawnStepDir && !s.custom):
		// A kept filter clears first, as in every other list.
		s.query, s.cursor = "", 0
		return s, nil, true
	case back:
		endFlow(c, s)
		return s, nil, true
	}
	var cmd tea.Cmd
	switch s.step {
	case spawnStepNode:
		if s.listKey(c, msg, len(s.nodes)) {
			if s.cursor < len(s.nodes) {
				n := s.nodes[s.cursor]
				if !n.Capabilities.SpawnSession {
					break // disabled: no tmux on this node
				}
				s.nodeID = n.ID
				cmd = s.startAgentStep(c)
			}
		}
	case spawnStepAgent:
		if s.agents == nil {
			break // still probing; ignore keys but esc
		}
		if s.listKey(c, msg, len(s.agents)) {
			if s.cursor < len(s.agents) {
				s.agent = s.agents[s.cursor].ID
				cmd = s.afterAgentStep(c)
			}
		}
	case spawnStepModel:
		if c.m.matches(msg, spawnKeys.Filter) {
			s.filter, cmd = s.filter.start(s.query)
			break
		}
		if s.listKey(c, msg, s.modelCursorMax()) {
			s.model = ""
			if models := s.shownModels(); s.cursor > 0 && s.cursor-1 < len(models) {
				s.model = models[s.cursor-1].ID
			}
			cmd = s.afterModelStep(c)
		}
	case spawnStepDir:
		if s.custom {
			if msg.String() == "enter" {
				cmd = s.enterPrompt(c)
				break
			}
			cmd = s.cwd.key(msg)
			break
		}
		if c.m.matches(msg, spawnKeys.Filter) {
			s.filter, cmd = s.filter.start(s.query)
			break
		}
		if s.listKey(c, msg, s.dirCursorMax()) {
			if dirs := s.shownDirs(); s.cursor < len(dirs) {
				s.cwd.SetValue(dirs[s.cursor].Cwd)
				cmd = s.enterPrompt(c)
				break
			}
			// the trailing "Custom path…" row
			cmd = s.startCustom(c)
		}
	case spawnStepPrompt:
		switch msg.String() {
		case "tab", "shift+tab":
			cmd = s.toggleNameFocus()
		case "enter":
			endFlow(c, s)
			prompt := s.prompt.Value()
			if strings.TrimSpace(prompt) == "" {
				prompt = "" // blank: start with no prompt
			}
			cmd = c.m.spawnCmd(api.SpawnParams{
				NodeID: s.nodeID, Cwd: strings.TrimSpace(s.cwd.Value()), Agent: s.agent, Model: s.model,
				Name: strings.TrimSpace(s.name.Value()), Prompt: prompt,
			})
		default:
			if s.nameFocus {
				s.name, cmd = s.name.Update(msg)
			} else {
				s.prompt, cmd = s.prompt.Update(msg)
			}
		}
	}
	return s, cmd, true
}

func (s spawnComp) click(c *ctx, t hitTarget, focused bool) (component, tea.Cmd) {
	if focused && t.index == s.cursor {
		comp, cmd, _ := s.handleKey(c, enterKey)
		return comp, cmd
	}
	s.cursor = t.index
	return s, nil
}

func (s spawnComp) wheel(_ *ctx, d int) (component, tea.Cmd) {
	if n := s.choices(); n > 0 {
		s.cursor = cursorBy(s.cursor, d, n)
	}
	return s, nil
}

func (s spawnComp) choices() int {
	switch {
	case s.step == spawnStepNode:
		return len(s.nodes)
	case s.step == spawnStepAgent:
		return len(s.agents)
	case s.step == spawnStepModel:
		return s.modelCursorMax()
	case s.step == spawnStepDir && !s.custom:
		return s.dirCursorMax()
	}
	return 0
}

func (s spawnComp) view(c *ctx, w, h int) string {
	m := c.m
	cardW := historyWidth(w)
	title := headerStyle.Render("new session")
	avail := max(1, h-4)
	var body string
	switch s.step {
	case spawnStepNode:
		cards := nodeChoiceCards(s.nodes, s.cursor, cardW, func(n api.NodeInfo) string {
			sub := viaLabel(m.nodeVias[n.ID])
			if !n.Capabilities.SpawnSession { // disabled: can't spawn here
				return strings.TrimSuffix("no tmux · "+sub, " · ")
			}
			return sub
		})
		body = StyleSecondaryBold.Render("Spawn on which node?") + "\n\n" +
			renderCardList(c.below(4), "spawn", cards, s.cursor, max(1, avail-2), true)
	case spawnStepAgent:
		if s.agents == nil {
			body = StyleSecondaryBold.Render("Which agent?") + "\n\n" +
				dimStyle.Render("Detecting agents…")
			break
		}
		cards := make([]string, len(s.agents))
		for i, a := range s.agents {
			cards[i] = spawnChoiceRow(a.Name, "", i == s.cursor, cardW)
		}
		body = StyleSecondaryBold.Render("Which agent?") + "\n\n" +
			renderCardList(c.below(4), "spawn", cards, s.cursor, max(1, avail-2), true)
	case spawnStepModel:
		cards := []string{spawnChoiceRow("Default", "", s.cursor == 0, cardW)}
		for i, mi := range s.shownModels() {
			cards = append(cards, spawnChoiceRow(mi.Name, "", i+1 == s.cursor, cardW))
		}
		head, rows := s.filterHead("Which model?")
		var status string
		switch {
		case s.modelsErr != "":
			first, _, _ := strings.Cut(s.modelsErr, "\n")
			status = xansi.Truncate("couldn't load models: "+strings.TrimRight(first, "\r"), cardW, "…")
		case s.models == nil:
			status = "Loading models…"
		}
		listRows := avail - rows
		if status != "" {
			listRows-- // the status line under the list
		}
		body = head + "\n\n" + renderCardList(c.below(2+rows), "spawn", cards, s.cursor, max(1, listRows), true)
		if status != "" {
			body += "\n" + dimStyle.Render(status)
		}
	case spawnStepDir:
		if s.custom {
			body = StyleSecondaryBold.Render("Working directory") + "\n\n" + s.cwd.view(cardW, avail-3)
			break
		}
		dirs := s.shownDirs()
		cards := make([]string, 0, len(dirs)+1)
		for i, p := range dirs {
			cards = append(cards, spawnChoiceRow(p.Label, p.Cwd, i == s.cursor, cardW))
		}
		cards = append(cards, spawnChoiceRow("Custom path…", "", s.cursor == len(dirs), cardW))
		head, rows := s.filterHead("Choose a directory")
		body = head + "\n\n" +
			renderCardList(c.below(2+rows), "spawn", cards, s.cursor, max(1, avail-rows), true)
	case spawnStepPrompt:
		in := s.name
		in.SetWidth(cardW)
		nameHead := StyleSecondaryBold.Render("Name") + " " + dimStyle.Render("(optional)")
		head := nameHead + "\n" + in.View() + "\n\n" +
			StyleSecondaryBold.Render("Initial prompt") + " " + dimStyle.Render("(optional)")
		rows := avail - 5
		if s.fixedCwd { // the dir step was skipped, so say where it runs
			head += "\n" + dimStyle.Render("in "+truncateLeft(s.cwd.Value(), max(1, cardW-3)))
			rows--
		}
		if m.setupRunningAt(s.cwd.Value()) {
			head += "\n" + dimStyle.Render("setup is still running")
			rows--
		}
		ta := s.prompt
		ta.SetWidth(cardW)
		ta.SetHeight(max(1, rows))
		body = head + "\n\n" + ta.View()
	}
	return centerBlock(title+"\n\n"+body, cardW, w)
}

// filterHead is a filterable step's title with its filter prompt or kept query,
// and the rows it takes with the blank line under it.
func (s spawnComp) filterHead(title string) (string, int) {
	head := StyleSecondaryBold.Render(title)
	switch {
	case s.filter.on:
		head += "\n" + s.filter.view()
	case s.query != "":
		head += dimStyle.Render("  /" + s.query)
	}
	return head, strings.Count(head, "\n") + 2
}

func (s spawnComp) footerText(c *ctx) string {
	switch {
	case s.step == spawnStepAgent && s.agents == nil:
		return dimStyle.Render("esc cancel")
	case s.step == spawnStepDir && s.custom:
		return dimStyle.Render(dirInputHint)
	case s.step == spawnStepPrompt && s.nameFocus:
		return dimStyle.Render("enter launch · tab prompt · esc cancel")
	case s.step == spawnStepPrompt:
		return dimStyle.Render("enter launch · tab name · shift+enter/^j newline · esc cancel")
	case s.step == spawnStepDir || s.step == spawnStepModel:
		esc := "esc cancel"
		if s.query != "" {
			esc = "esc clear filter"
		}
		return dimStyle.Render("" + c.m.keyTextOn(s.section(), spawnKeys.Filter) + " filter · enter select · " + esc)
	}
	return dimStyle.Render("enter select · esc cancel")
}

// viaLabel names a node's link, as "via tcp"; "" when it has none.
func viaLabel(via string) string {
	if via == "" {
		return ""
	}
	return "via " + via
}

// nodeChoiceCards renders one card per node. sub, when set, gives a node's
// subtitle.
func nodeChoiceCards(nodes []api.NodeInfo, cursor, cardW int, sub func(api.NodeInfo) string) []string {
	cards := make([]string, len(nodes))
	for i, n := range nodes {
		var s string
		if sub != nil {
			s = sub(n)
		}
		cards[i] = spawnChoiceRow(nodeName(n.Label, n.ID), s, i == cursor, cardW)
	}
	return cards
}

// beginSpawn opens the full flow (see beginFlow).
func (m model) beginSpawn(nodes []api.NodeInfo, projects []session.HistoryProject) (model, tea.Cmd) {
	c := &ctx{m: &m}
	s, cmd := newSpawn(c, nodes, projects)
	beginFlow(c, s)
	return m, tea.Batch(cmd, m.apply(c))
}
