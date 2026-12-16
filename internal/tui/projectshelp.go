package tui

import (
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// helpView lays out the help groups: all side by side, else three or two per
// row, else stacked, whichever first fits the frame. When none fits, it is the first
// that fits the width, and the help screen scrolls it.
func (m model) helpView() string {
	groups := m.helpGroups()
	if len(groups) == 0 {
		return StyleDim.Render("no keys match " + strconv.Quote(m.helpFilter))
	}
	cols := make([]string, len(groups))
	for i, g := range groups {
		kw := 0
		for _, r := range g.rows {
			kw = max(kw, lipgloss.Width(r.key))
		}
		lines := []string{StyleAccentBold.Render(g.title)}
		for _, r := range g.rows {
			lines = append(lines, StyleSecondary.Render(r.key+strings.Repeat(" ", kw-lipgloss.Width(r.key)))+"  "+StyleDim.Render(r.desc))
		}
		cols[i] = strings.Join(lines, "\n")
	}
	scrolled := ""
	for _, perRow := range []int{len(cols), 3, 2, 1} {
		out := helpGrid(cols, perRow)
		if m.width > 0 && lipgloss.Width(out) > m.frameWidth() {
			continue
		}
		if m.height <= 0 || lipgloss.Height(out) <= m.helpRows() {
			return out
		}
		if scrolled == "" {
			scrolled = out
		}
	}
	if scrolled == "" {
		return helpGrid(cols, 1)
	}
	return scrolled
}

// helpRows is the height the help screen shows the help in: the frame less its
// title, the blank under it, and the footer.
func (m model) helpRows() int { return max(1, m.height-2-footerRows) }

func (m model) helpMaxScroll() int {
	return max(0, lipgloss.Height(m.helpView())-m.helpRows())
}

func (m model) openHelp() model {
	m.showHelp, m.helpScroll, m.helpFilter, m.helpInput = true, 0, "", filterPrompt{}
	return m
}

// helpKey handles a key on the help screen: a scroll key scrolls, / types a
// filter, and esc clears the filter or closes the help. Other keys do nothing,
// so the help stays open while the user reads it. These keys are fixed on
// purpose and do not follow the keymap. The footer shows the arrow keys.
func (m model) helpKey(msg tea.KeyPressMsg) (model, tea.Cmd) {
	k := msg.String()
	if m.helpInput.on {
		var cmd tea.Cmd
		m.helpInput.input.SetWidth(m.helpInputWidth())
		m.helpInput, cmd, m.helpFilter = m.helpInput.handleKey(msg)
		m.helpScroll = 0
		return m, cmd
	}
	switch k {
	case "/":
		var cmd tea.Cmd
		m.helpInput, cmd = m.helpInput.start(m.helpFilter)
		m.helpInput.input.SetWidth(m.helpInputWidth())
		return m, cmd
	case "esc":
		if m.helpFilter != "" {
			m.helpFilter, m.helpScroll = "", 0
			return m, nil
		}
		m.showHelp = false
		return m, nil
	case "q", "?":
		m.showHelp = false
		return m, nil
	}
	if m.matches(msg, projectsKeys.Help) {
		m.showHelp = false
		return m, nil
	}
	most := m.helpMaxScroll()
	top, page := min(m.helpScroll, most), max(1, m.helpRows()/2)
	switch k {
	case "up", "k":
		top--
	case "down", "j":
		top++
	case "pgup", "ctrl+u", "ctrl+b":
		top -= page
	case "pgdown", "ctrl+d", "ctrl+f":
		top += page
	case "g", "home":
		top = 0
	case "G", "end":
		top = most
	}
	m.helpScroll = max(0, min(top, most))
	return m, nil
}

func (m model) helpFilterTail() string {
	return m.plainFooter(hint("enter", "keep"), hint("esc", "clear"))
}

// helpInputWidth fits the help's filter input, with its label and keys, in
// the footer. The input scrolls to keep the end of the filter in view.
func (m model) helpInputWidth() int {
	if m.width <= 0 {
		return 0
	}
	// The input draws its cursor one cell past its width.
	return max(1, m.frameWidth()-lipgloss.Width("filter:   ")-1-lipgloss.Width(m.helpFilterTail()))
}

// helpFooter is the help screen's footer: the filter being typed, else the
// help's keys, with how many rows are below the screen.
func (m model) helpFooter(lines int) string {
	if m.helpInput.on {
		return StyleSecondary.Render("filter: ") + m.helpInput.input.View() + "  " + m.helpFilterTail()
	}
	keys, closeKey := []binding{hint("/", "filter")}, hint("esc", "close")
	if m.helpFilter != "" {
		keys = []binding{hint("/", "filter: "+m.helpFilter), hint("esc", "clear filter")}
		closeKey = hint("q", "close")
	}
	rows := m.helpRows()
	if lines > rows {
		label := "scroll"
		if below := lines - rows - min(m.helpScroll, lines-rows); below > 0 {
			label += " (" + strconv.Itoa(below) + " more)"
		}
		keys = append(keys, hint("↑/↓", label))
	}
	return m.plainFooter(append(keys, closeKey)...)
}

func helpGrid(cols []string, perRow int) string {
	var rows []string
	for start := 0; start < len(cols); start += perRow {
		var parts []string
		for i, c := range cols[start:min(start+perRow, len(cols))] {
			if i > 0 {
				parts = append(parts, "  ")
			}
			parts = append(parts, c)
		}
		rows = append(rows, lipgloss.JoinHorizontal(lipgloss.Top, parts...))
	}
	return strings.Join(rows, "\n\n")
}
