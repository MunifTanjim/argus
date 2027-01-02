package tui

import (
	"fmt"
	"slices"
	"strings"
	"unicode"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
	xansi "github.com/charmbracelet/x/ansi"
	"github.com/sahilm/fuzzy"
)

// cmdMark starts the text of the synthetic key press that runs a command by
// name. Like seqMark, it is a private-use rune that no real key press has.
const cmdMark = "\U000F0001"

func cmdMsg(name string) tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: tea.KeyExtended, Text: cmdMark + name}
}

// commandSet is the commands that act on the focused component now: its own,
// its container's, the focus manager's moves that go somewhere, and the help
// and quit it offers.
func (m *model) commandSet() []binding {
	l := sectionLists[m.screen()]
	if len(l.focus) == 0 {
		return nil
	}
	var out []binding
	seen := map[string]bool{}
	add := func(bs ...binding) {
		for _, b := range bs {
			if b.name == "" || seen[b.name] || textInputOnly(b.name) || !m.applies(b) {
				continue
			}
			seen[b.name] = true
			out = append(out, b)
		}
	}
	add(m.focusedComp().commands(&ctx{m: m})...)
	add(l.container...)
	add(m.focusCommands()...)
	for _, b := range []binding{projectsKeys.Help, listKeys.Quit} {
		if m.offered(b) {
			add(b)
		}
	}
	return out
}

// applies reports whether b acts now. On the tree, a command that acts on one
// kind of row applies on that kind of row only.
func (m *model) applies(b binding) bool {
	r, ok := m.left.tree.cursorRow()
	return m.actsOnRows(b, func(acts func(projectsRow) bool) bool { return ok && acts(r) })
}

// appliesInPane reports whether b acts on the focused pane: on the tree, a
// row command applies when some row is of a kind it acts on.
func (m model) appliesInPane(b binding) bool {
	return m.actsOnRows(b, func(acts func(projectsRow) bool) bool { return slices.ContainsFunc(m.left.tree.rows, acts) })
}

// actsOnRows reports whether b acts, where some reports whether it acts on
// the tree rows that count. A command that acts on no row always acts.
func (m model) actsOnRows(b binding, some func(func(projectsRow) bool) bool) bool {
	switch b.name {
	case nodeKeys.Wakelock.name:
		return some(func(r projectsRow) bool { return r.kind == rowNode })
	case nodeKeys.Screen.name:
		_, ok := m.screenNode()
		return ok
	case projectsKeys.TogglePin.name, projectsKeys.ToggleHidden.name:
		// A workspace row acts on its project.
		return some(func(r projectsRow) bool { return r.kind == rowProject || r.kind == rowWorkspace })
	}
	if m.screen() != "project-tree" || !treeRowCommands[b.name] {
		return true
	}
	return some(func(r projectsRow) bool { return slices.Contains(rowCommands[r.kind], b.name) })
}

// rowCommands are the tree commands that act on each kind of row.
var rowCommands = func() map[projRowKind][]string {
	k := projectsKeys
	names := func(bs ...binding) []string {
		out := make([]string, len(bs))
		for i, b := range bs {
			out[i] = b.name
		}
		return out
	}
	return map[projRowKind][]string{
		rowHome:      names(k.Spawn),
		rowProject:   names(k.Spawn, k.New, k.Rename, k.Forget),
		rowWorkspace: names(k.Spawn, k.New, k.Remove, k.ForceRemove, k.Target, k.RunSetup, k.SetupLog),
	}
}()

// treeRowCommands holds every command in rowCommands.
var treeRowCommands = func() map[string]bool {
	out := map[string]bool{}
	for _, names := range rowCommands {
		for _, n := range names {
			out[n] = true
		}
	}
	return out
}()

var cmdAliases = map[string]string{"q": "quit", "h": "help", "upgrade": "upgrade node"}

const cmdListRows = 10

// cmdMatch is a command that matches the typed text, and the byte positions
// of the matched characters in its name.
type cmdMatch struct {
	binding
	hits []int
}

// matchCommands fuzzy-matches set against typed, best match first. Equal
// scores keep name order.
func matchCommands(set []binding, typed string) []cmdMatch {
	sorted := slices.SortedFunc(slices.Values(set), func(a, b binding) int { return strings.Compare(a.name, b.name) })
	found := fuzzyFind(sorted, func(b binding) string { return b.name }, typed)
	out := make([]cmdMatch, len(found))
	for i, f := range found {
		out[i] = cmdMatch{binding: sorted[f.Index], hits: f.MatchedIndexes}
	}
	return out
}

// fuzzyFind matches the names of items against typed the way crush filters its
// completions, best match first; equal scores keep the order of items. An
// empty typed matches every item.
func fuzzyFind[T any](items []T, name func(T) string, typed string) fuzzy.Matches {
	q := strings.ToLower(strings.TrimSpace(typed))
	if q == "" {
		out := make(fuzzy.Matches, len(items))
		for i := range items {
			out[i] = fuzzy.Match{Index: i}
		}
		return out
	}
	return fuzzy.FindFromIter(q, func(yield func(string) bool) {
		for _, it := range items {
			if !yield(name(it)) {
				return
			}
		}
	})
}

func cmdMatchStyle(base lipgloss.Style) lipgloss.Style { return base.Bold(true).Underline(true) }

// Each run is rendered on its own, so that a reset in one run does not drop
// the base style of the next.
func highlightName(name string, hits []int, base lipgloss.Style) string {
	hit := cmdMatchStyle(base)
	var b strings.Builder
	start := 0
	for i := range name {
		if i > start && slices.Contains(hits, i) != slices.Contains(hits, start) {
			b.WriteString(runStyle(hits, start, base, hit).Render(name[start:i]))
			start = i
		}
	}
	if start < len(name) {
		b.WriteString(runStyle(hits, start, base, hit).Render(name[start:]))
	}
	return b.String()
}

func runStyle(hits []int, start int, base, hit lipgloss.Style) lipgloss.Style {
	if slices.Contains(hits, start) {
		return hit
	}
	return base
}

func (m model) opensCmdLine(msg tea.KeyPressMsg) bool {
	return msg.String() == ":" && len(m.keyBuf) == 0 && !m.keysRaw() && len(m.commandSet()) > 0
}

// cmdLinePopup is the open command line. sel is -1 before the first tab;
// histPos is -1 outside a history walk, and histPrefix is the text typed
// before it. screen is the section it opened on, whose keys the list shows.
type cmdLinePopup struct {
	input      textinput.Model
	screen     string
	set        []binding
	matches    []cmdMatch
	sel        int
	histPos    int
	histPrefix string
}

func (cmdLinePopup) id() string           { return "cmdline" }
func (p cmdLinePopup) keySection() string { return p.screen }
func (cmdLinePopup) spins(*ctx) bool      { return false }
func (p cmdLinePopup) update(c *ctx, msg tea.Msg) (popup, tea.Cmd) {
	if msg, ok := msg.(tea.PasteMsg); ok {
		p.input.SetWidth(cmdInputWidth(c.m.width))
		return p.edit(msg)
	}
	return p, nil
}

func (m model) openCmdLine() (tea.Model, tea.Cmd) {
	in := newTextInput()
	set := m.commandSet()
	m.flash = ""
	p := cmdLinePopup{input: in, screen: m.screen(), set: set, matches: matchCommands(set, ""), sel: -1, histPos: -1}
	cmd := p.input.Focus()
	m.popups = m.popups.open(p)
	return m, cmd
}

func (p cmdLinePopup) handleKey(c *ctx, msg tea.KeyPressMsg) (popup, tea.Cmd) {
	// The input scrolls by the width it holds when it updates.
	p.input.SetWidth(cmdInputWidth(c.m.width))
	switch msg.String() {
	case "esc":
		c.closePopup()
		return p, nil
	case "enter":
		c.closePopup()
		c.runCommand(strings.TrimSpace(p.input.Value()))
		return p, nil
	case "backspace":
		if p.input.Value() == "" {
			c.closePopup()
			return p, nil
		}
	case "tab", "shift+tab", "ctrl+n", "ctrl+p":
		p.cycle(msg.String() == "tab" || msg.String() == "ctrl+n")
		return p, nil
	case "up", "down":
		p.walkHistory(c.m.cmdHistory, msg.String() == "up")
		return p, nil
	}
	return p.edit(msg)
}

func (p cmdLinePopup) edit(msg tea.Msg) (popup, tea.Cmd) {
	before := p.input.Value()
	var cmd tea.Cmd
	p.input, cmd = p.input.Update(msg)
	if p.input.Value() != before {
		p.matches, p.sel, p.histPos = matchCommands(p.set, p.input.Value()), -1, -1
	}
	return p, cmd
}

func (p *cmdLinePopup) cycle(forward bool) {
	n := len(p.matches)
	if n == 0 {
		return
	}
	switch {
	case p.sel < 0 && forward:
		p.sel = 0
	case p.sel < 0:
		p.sel = n - 1
	case forward:
		p.sel = (p.sel + 1) % n
	default:
		p.sel = (p.sel - 1 + n) % n
	}
	p.input.SetValue(p.matches[p.sel].name)
	p.input.CursorEnd()
}

// walkHistory steps to the previous (back) or next entry that starts with the
// text typed before the walk; past the newest entry it shows that text again.
func (p *cmdLinePopup) walkHistory(hist []string, back bool) {
	if p.histPos < 0 {
		if !back {
			return
		}
		p.histPrefix, p.histPos = p.input.Value(), len(hist)
	}
	for i := p.histPos; ; {
		if back {
			i--
		} else {
			i++
		}
		switch {
		case i < 0:
			return
		case i >= len(hist):
			p.histPos = -1
			p.show(p.histPrefix)
			return
		case strings.HasPrefix(hist[i], p.histPrefix):
			p.histPos = i
			p.show(hist[i])
			return
		}
	}
}

func (p *cmdLinePopup) show(s string) {
	p.input.SetValue(s)
	p.input.CursorEnd()
	p.matches, p.sel = matchCommands(p.set, s), -1
}

// Focus can move and a prompt can appear while the line is open, so the set
// and the raw state are read again.
func (m model) runCmdLine(typed string) (tea.Model, tea.Cmd) {
	if typed == "" || m.keysRaw() {
		return m, nil
	}
	name := resolveCommand(typed)
	if !slices.ContainsFunc(m.commandSet(), func(b binding) bool { return b.name == name }) {
		m.flash = "unknown command: " + typed
		return m, nil
	}
	if n := len(m.cmdHistory); n == 0 || m.cmdHistory[n-1] != typed {
		m.cmdHistory = append(m.cmdHistory, typed)
	}
	return m.runSequence([]keyPress{pressOf(cmdMsg(name))}, nil, nil)
}

func cmdInputWidth(w int) int { return max(1, w-2*screenMargin-1) }

func (p cmdLinePopup) draw(c *ctx, scr uv.Screen, area uv.Rectangle) {
	w := area.Dx()
	p.input.SetWidth(cmdInputWidth(w))
	row := strings.Repeat(" ", screenMargin) + ":" + p.input.View()
	row += strings.Repeat(" ", max(0, w-lipgloss.Width(row)))
	uv.NewStyledString(row).Draw(scr, bottomLeftRect(area, w, 1))
	if len(p.matches) == 0 {
		return
	}
	// The box's border and padding put the matches under the typed text; its
	// right side keeps the frame's margin.
	x := screenMargin - 1
	box := p.listBox(c, w-screenMargin-x)
	bw, bh := lipgloss.Size(box)
	above := uv.Rect(area.Min.X+x, area.Min.Y, bw, area.Dy()-1)
	uv.NewStyledString(box).Draw(scr, bottomLeftRect(above, bw, bh))
}

func keyLabels(sk *screenKeys, b binding) string {
	return strings.Join(listedLabels(sk, b), " ")
}

// listedLabels are the labels of b's listed keys, with no shift+x form of a
// key that also shows as X.
func listedLabels(sk *screenKeys, b binding) []string {
	ids := sk.listedKeys(b)
	labels := make([]string, 0, len(ids))
	for _, id := range ids {
		if k, ok := strings.CutPrefix(id, "shift+"); ok && len([]rune(k)) == 1 &&
			slices.Contains(ids, strings.ToUpper(k)) && unicode.IsLower([]rune(k)[0]) {
			continue
		}
		labels = append(labels, keyLabel(id))
	}
	return labels
}

// The width fits every match, not only the shown ones, so it stays while
// scrolling.
func (p cmdLinePopup) listBox(c *ctx, maxW int) string {
	n := max(1, min(cmdListRows, c.m.height-3))
	start := 0
	if p.sel >= n {
		start = p.sel - n + 1
	}
	end := min(len(p.matches), start+n)
	sk := c.m.keymap().screenKeys(p.screen)
	keys := make([]string, len(p.matches))
	nameW, keysW := 0, 0
	for i, b := range p.matches {
		keys[i] = keyLabels(sk, b.binding)
		nameW, keysW = max(nameW, len(b.name)), max(keysW, lipgloss.Width(keys[i]))
	}
	f := popupFrame{width: min(maxW, nameW+2+keysW+popupFrameW)}
	rows := make([]string, 0, end-start)
	for i := start; i < end; i++ {
		base := lipgloss.NewStyle()
		if i == p.sel {
			base = StyleSecondary.Reverse(true)
		}
		m := p.matches[i]
		name := highlightName(m.name, m.hits, base) + base.Render(strings.Repeat(" ", nameW-len(m.name)))
		row := name + "  " + StyleDim.Render(fmt.Sprintf("%-*s", keysW, keys[i]))
		rows = append(rows, xansi.Truncate(row, f.innerWidth(), "…"))
	}
	f.parts = rows
	return f.render()
}
