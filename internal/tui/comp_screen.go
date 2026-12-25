package tui

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/vterm"
)

// screenHeaderCol is the pane column of the screen's header in the top bar.
// It is one past the text, so the header keeps a blank cell after the dot
// over the tree divider (see titlePaneAt).
const screenHeaderCol = 1

// screenWheelMsg is the wheel at (x, y) in the main pane.
type screenWheelMsg struct{ x, y, delta int }

// screenRepaintMsg only causes a redraw, once a held frame has expired.
type screenRepaintMsg struct{}

type screenMouseKind int

const (
	mousePress screenMouseKind = iota
	mouseDrag
	mouseRelease
)

// screenMouseMsg is a button press, drag, or release at (x, y) in the main
// pane.
type screenMouseMsg struct {
	x, y   int
	button tea.MouseButton
	kind   screenMouseKind
}

// screenComp is the live screen. It takes every key as typed; only the leave
// key pops it.
type screenComp struct {
	sessionID string
	// terminalID, title, and node describe an attach to a node terminal instead
	// of a session; row is the tree row that the attach belongs to.
	terminalID string
	title      string
	node       string
	nodeID     string // the node that holds the terminal
	row        string
	term       *vterm.Screen // nil without an attach; close frees it
	frame      *screenFrame  // nil without an attach
	termID     string        // unique per attach; the gateway and node key on it
	clientPane string        // the tmux pane that holds this TUI, when the node must know it
	err        error         // terminal.open failure, shown in the screen
	// gone marks an attach that already ended on the node, so close does not
	// ask the node to close it.
	gone bool
}

func (s screenComp) section() string           { return "" }
func (s screenComp) raw(*ctx) bool             { return true }
func (s screenComp) spins(*ctx) bool           { return false }
func (s screenComp) fullScreen(*ctx) fullLevel { return notFull }
func (s screenComp) footer(*ctx) []binding     { return []binding{screenLeave} }
func (s screenComp) offers(*ctx) []binding     { return nil }
func (s screenComp) commands(*ctx) []binding   { return nil }
func (s screenComp) pageStep(c *ctx) int       { return c.m.listPageStep() }
func (s screenComp) layer() layer              { return screenLayer }

// joinsDivider: the screen starts in the left divider's blank cell, or at the
// terminal edge, so no blank column sits between it and what is beside it.
func (s screenComp) joinsDivider() {}

func (s screenComp) handleKey(c *ctx, msg tea.KeyPressMsg) (component, tea.Cmd, bool) {
	if isScreenLeave(msg) {
		c.back()
		return s, nil, true
	}
	if b := ptyBytesFor(msg); b != nil {
		c.m.sendTermKey(s.termID, b)
	}
	return s, nil, true
}

func (s screenComp) update(c *ctx, msg tea.Msg) (component, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.PasteMsg:
		if s.term != nil {
			c.m.sendTermKey(s.termID, s.term.Paste(msg.Content))
		}
	case screenMouseMsg:
		if s.term == nil {
			break
		}
		if cols, rows := s.term.Size(); msg.x < 0 || msg.y < 0 || msg.x >= cols || msg.y >= rows {
			break
		}
		c.m.sendTermKey(s.termID, ptyMouseBytes(msg.button, msg.kind, msg.x, msg.y))
	case screenWheelMsg:
		if s.term == nil {
			break
		}
		cols, rows := s.term.Size()
		b := ptyWheelBytes(msg.delta < 0, msg.x, msg.y, cols, rows)
		for range max(msg.delta, -msg.delta) {
			c.m.sendTermKey(s.termID, b)
		}
	case termOpenedMsg:
		if msg.err != nil {
			s.err = msg.err
			// The terminal can be gone with no terminal.changed (its shell exited
			// while no one watched), so the list reloads.
			if s.terminalID != "" {
				return s, c.m.loadTerminalsCmd()
			}
		}
	case api.TerminalOutput:
		if s.term == nil {
			return s, nil
		}
		wasHeld := s.frame.held()
		c.m.sendTermKey(s.termID, s.term.Write(msg.Data))
		if !wasHeld && s.frame.held() {
			return s, tea.Tick(syncFrameTimeout, func(time.Time) tea.Msg { return screenRepaintMsg{} })
		}
	case api.TerminalExited:
		s.gone = true
		c.closeScreen(s.termID)
		if msg.Reason == api.TermExitedEvicted {
			c.setFlash("terminal opened elsewhere")
		} else {
			c.setFlash("terminal exited")
		}
	case connStateMsg:
		s.gone = true
		c.closeScreen(s.termID)
		c.setFlash("terminal detached")
	}
	return s, nil
}

func (s screenComp) close(c *ctx) tea.Cmd {
	if s.term != nil {
		s.term.Close()
	}
	if s.gone {
		return nil
	}
	return c.m.termCloseCmd(s.termID)
}

func (s screenComp) view(_ *ctx, w, h int) string {
	cols, visible := termDimsFor(w, h)
	var lines []string
	switch {
	case s.err != nil:
		lines = []string{dimStyle.Render("terminal unavailable: " + s.err.Error())}
	case s.frame.held():
		lines = slices.Clone(s.frame.lines)
	case s.term != nil:
		lines = s.term.Lines()
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) > visible {
		lines = lines[len(lines)-visible:]
	}
	// The screen keeps its full height while the program has drawn only a
	// few rows.
	for len(lines) < visible {
		lines = append(lines, "")
	}
	// Lines carry SGR escapes; clip to the screen width and reset so colors
	// don't bleed.
	for i, line := range lines {
		line = truncateLine(line, cols)
		if s.err == nil {
			line += "\x1b[0m"
		}
		lines[i] = line
	}
	return strings.Join(lines, "\n")
}

// paneHeader sits over the screen's text (see screenHeaderCol).
func (s screenComp) paneHeader(c *ctx, _ int) (string, int) {
	// The live screen takes the keys, so its title follows only the window
	// focus, not the pane focus.
	hs := headStyle(!c.m.blurred)
	if s.terminalID != "" {
		return hs.Render(s.title) + dimStyle.Render("  "+s.node), screenHeaderCol
	}
	ss := c.m.sessions[s.sessionID]
	return hs.Render(ss.Tmux.SessionName) +
		dimStyle.Render(fmt.Sprintf("  [%s] %s", paneTag(ss), statusWord(ss))), screenHeaderCol
}

// cursor is the program's cursor on the frame, with the screen at origin and
// rows visible rows, or nil when the program hides it or it is off the screen.
func (s screenComp) cursor(origin uv.Position, rows int) *tea.Cursor {
	if s.term == nil || s.err != nil {
		return nil
	}
	var p vterm.Cursor
	if s.frame.held() {
		p = s.frame.cursor
	} else {
		p = s.term.Cursor()
	}
	if !p.Visible {
		return nil
	}
	cols, height := s.term.Size()
	y := p.Y - max(0, height-rows)
	if y < 0 || y >= rows || p.X >= cols {
		return nil
	}
	c := tea.NewCursor(origin.X+p.X, origin.Y+y)
	c.Shape, c.Blink = cursorShape(p.Shape), p.Blink
	if p.Color != nil {
		c.Color = *p.Color
	}
	return c
}

func (s screenComp) footerPrompt(c *ctx) string {
	target := "session"
	if s.terminalID != "" {
		target = "terminal"
	}
	return dimStyle.Render("keys go to the "+target+" · ") + c.m.footer(s.footer(c)...)
}

func (m *model) liveScreen() (screenComp, bool) {
	s, ok := m.main.top().(screenComp)
	return s, ok
}

// syncScreenSize follows every layout change: a resize, a sidebar toggle, or a
// sidebar drag.
func (m model) syncScreenSize() tea.Cmd {
	s, ok := m.liveScreen()
	if !ok || s.term == nil {
		return nil
	}
	cols, rows := m.termDims()
	if c, r := s.term.Size(); c == cols && r == rows {
		return nil
	}
	s.term.Resize(cols, rows)
	return m.termResizeCmd(s.termID, cols, rows)
}

func (m model) screenAt(termID string) int {
	for i := len(m.main) - 1; i >= 0; i-- {
		if s, ok := m.main[i].(screenComp); ok && s.termID == termID {
			return i
		}
	}
	return -1
}

func (m model) updateScreen(i int, msg tea.Msg) (model, tea.Cmd) {
	if i < 0 {
		return m, nil
	}
	c := &ctx{m: &m}
	comp, cmd := m.main[i].update(c, msg)
	m.main = m.main.replaceAt(i, comp)
	cmd = tea.Batch(cmd, m.apply(c))
	return m, cmd
}

// updateScreens goes top first, so a screen that closes does not move the ones
// under it.
func (m model) updateScreens(msg tea.Msg) (model, tea.Cmd) {
	var cmds []tea.Cmd
	for i := len(m.main) - 1; i >= 0; i-- {
		if _, ok := m.main[i].(screenComp); ok {
			var cmd tea.Cmd
			m, cmd = m.updateScreen(i, msg)
			cmds = append(cmds, cmd)
		}
	}
	return m, tea.Batch(cmds...)
}

func (m model) topScreen() int {
	if _, ok := m.liveScreen(); ok {
		return len(m.main) - 1
	}
	return -1
}

func (m model) handleScreenKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	i := m.topScreen()
	if i < 0 {
		return m, nil
	}
	c := &ctx{m: &m}
	comp, cmd, _ := m.main[i].handleKey(c, msg)
	m.main = m.main.replaceAt(i, comp)
	cmd = tea.Batch(cmd, m.apply(c))
	return m, cmd
}

// msg.String() is unreliable for ctrl+] (it prioritizes Text), so match on
// Code+Mod and the raw 0x1d control byte instead.
func isScreenLeave(msg tea.KeyPressMsg) bool {
	if msg.Code == ']' && msg.Mod&tea.ModCtrl != 0 {
		return true
	}
	return msg.Code == 0x1d // GS: ctrl+] as a raw control byte
}

func (s screenComp) workspace(c *ctx) string { return c.m.sessions[s.sessionID].WorkspaceID }

// reopenScreens attaches again every live screen on the node. Each gets a new
// attach id, so the eviction of its pre-switch attach reaches no screen.
func (m model) reopenScreens(nodeID string) (model, tea.Cmd) {
	var cmds []tea.Cmd
	cols, rows := m.termDims()
	host, _ := os.Hostname()
	for i, comp := range m.main {
		s, ok := comp.(screenComp)
		if !ok || s.gone || s.term == nil {
			continue
		}
		p := api.TerminalOpenParams{Cols: cols, Rows: rows}
		switch {
		case s.terminalID != "":
			if s.nodeID != nodeID {
				continue
			}
			t, _ := m.terminalByID(s.terminalID)
			p.TerminalID = s.terminalID
			p.ClientPane = terminalClientPane(t, host, os.Getenv("TMUX"), os.Getenv("TMUX_PANE"), os.Getenv("REX_BLOCK"))
		default:
			if m.sessionNode(s.sessionID) != nodeID {
				continue
			}
			p.SessionID = s.sessionID
			p.ClientPane = clientPaneFor(m.sessions[s.sessionID], host, os.Getenv("TMUX"), os.Getenv("TMUX_PANE"))
		}
		s.termID, s.err = newTermID(), nil
		p.TermID = s.termID
		m.main = m.main.replaceAt(i, s)
		client := m.client
		cmds = append(cmds, func() tea.Msg {
			_ = client.Call(api.MethodTerminalOpen, p, nil) // a failure leaves the next resync to retry
			return nil
		})
	}
	return m, tea.Batch(cmds...)
}
