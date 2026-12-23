package tui

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
)

// ptyBytesFor encodes a key press to the raw bytes a PTY expects.
// Returns nil for keys with no encoding.
func ptyBytesFor(msg tea.KeyPressMsg) []byte {
	// Alt+Enter / Shift+Enter → ESC+CR (meta-Enter): "insert newline" in agent TUIs.
	// Matched on Code+Mod because msg.String() is unreliable here.
	if msg.Code == tea.KeyEnter && msg.Mod&(tea.ModAlt|tea.ModShift) != 0 {
		return []byte("\x1b\r")
	}
	// Modified cursor/nav keys (Ctrl/Shift/Alt+Home/End/arrows/PgUp…). Matched on
	// Code+Mod before the string switch, which only sees the bare keys.
	if b := modifiedNavSeq(msg); b != nil {
		return b
	}
	s := msg.String()
	switch s {
	case "enter":
		return []byte{'\r'}
	case "tab":
		return []byte{'\t'}
	case "shift+tab":
		return []byte("\x1b[Z")
	case "backspace":
		return []byte{0x7f}
	case "esc", "escape":
		return []byte{0x1b}
	case "delete":
		return []byte("\x1b[3~")
	case "insert":
		return []byte("\x1b[2~")
	case "up":
		return []byte("\x1b[A")
	case "down":
		return []byte("\x1b[B")
	case "right":
		return []byte("\x1b[C")
	case "left":
		return []byte("\x1b[D")
	case "home":
		return []byte("\x1b[H")
	case "end":
		return []byte("\x1b[F")
	case "pgup":
		return []byte("\x1b[5~")
	case "pgdown":
		return []byte("\x1b[6~")
	case "space":
		return []byte{' '}
	}
	// Ctrl chords: ctrl+a..z → 0x01..0x1a.
	if rest, ok := strings.CutPrefix(s, "ctrl+"); ok && len(rest) == 1 {
		if c := rest[0]; c >= 'a' && c <= 'z' {
			return []byte{c - 'a' + 1}
		}
	}
	// Alt chords: alt+x → ESC x.
	if rest, ok := strings.CutPrefix(s, "alt+"); ok && len(rest) == 1 {
		return []byte{0x1b, rest[0]}
	}
	// Alt on a named key (alt+backspace → ESC DEL): ESC + the bare key.
	if msg.Mod&tea.ModAlt != 0 {
		bare := msg
		bare.Mod &^= tea.ModAlt
		if b := ptyBytesFor(bare); b != nil {
			return append([]byte{0x1b}, b...)
		}
	}
	// Function keys f1..f12.
	if len(s) >= 2 && s[0] == 'f' {
		if n, err := strconv.Atoi(s[1:]); err == nil {
			if seq, ok := fnKeySeqs[n]; ok {
				return []byte(seq)
			}
		}
	}
	if msg.Text != "" {
		return []byte(msg.Text)
	}
	return nil
}

// The node's mirror passes the wheel report to a program that asked for the
// mouse; tmux drops it otherwise, and also with the mouse off.
func ptyWheelBytes(up bool, x, y, cols, rows int) []byte {
	b := ansi.MouseWheelDown
	if up {
		b = ansi.MouseWheelUp
	}
	x, y = clampWidth(x, 0, cols-1), clampWidth(y, 0, rows-1)
	return []byte(ansi.MouseSgr(ansi.EncodeMouseButton(b, false, false, false, false), x, y, false))
}

// ptyMouseBytes encodes a button event at cell (x, y) as an SGR mouse report.
func ptyMouseBytes(b tea.MouseButton, kind screenMouseKind, x, y int) []byte {
	code := ansi.EncodeMouseButton(b, kind == mouseDrag, false, false, false)
	return []byte(ansi.MouseSgr(code, x, y, kind == mouseRelease))
}

var fnKeySeqs = map[int]string{
	1: "\x1bOP", 2: "\x1bOQ", 3: "\x1bOR", 4: "\x1bOS",
	5: "\x1b[15~", 6: "\x1b[17~", 7: "\x1b[18~", 8: "\x1b[19~",
	9: "\x1b[20~", 10: "\x1b[21~", 11: "\x1b[23~", 12: "\x1b[24~",
}

// Cursor keys encode a held modifier as CSI 1;<param><final>; the ~-style nav
// keys as CSI <num>;<param>~ (xterm). param = 1 + shift(1) + alt(2) + ctrl(4).
var cursorFinals = map[rune]byte{
	tea.KeyUp: 'A', tea.KeyDown: 'B', tea.KeyRight: 'C', tea.KeyLeft: 'D',
	tea.KeyHome: 'H', tea.KeyEnd: 'F',
}

var tildeNums = map[rune]int{
	tea.KeyInsert: 2, tea.KeyDelete: 3, tea.KeyPgUp: 5, tea.KeyPgDown: 6,
}

// modifiedNavSeq returns the xterm sequence for a cursor/nav key pressed with a
// Ctrl/Shift/Alt modifier, or nil if msg isn't such a key or holds no relevant
// modifier (bare keys fall through to the plain-key encoding). This form is what
// programs expect for Ctrl+Home/End etc.; it applies regardless of DECCKM.
func modifiedNavSeq(msg tea.KeyPressMsg) []byte {
	mod := 0
	if msg.Mod&tea.ModShift != 0 {
		mod |= 1
	}
	if msg.Mod&tea.ModAlt != 0 {
		mod |= 2
	}
	if msg.Mod&tea.ModCtrl != 0 {
		mod |= 4
	}
	if mod == 0 {
		return nil
	}
	param := strconv.Itoa(mod + 1)
	if final, ok := cursorFinals[msg.Code]; ok {
		return []byte("\x1b[1;" + param + string(final))
	}
	if num, ok := tildeNums[msg.Code]; ok {
		return []byte("\x1b[" + strconv.Itoa(num) + ";" + param + "~")
	}
	return nil
}

// termOpenedMsg reports the result of a terminal.open request.
type termOpenedMsg struct {
	termID string
	err    error
}

func (m model) termDims() (cols, rows int) {
	l := m.layout()
	return termDimsFor(l.w, l.h)
}

// termDimsFor sizes the screen for a w×h pane: the footer takes 2 rows. The
// screen draws one column past the pane, into the right divider's blank cell
// or the frame's right margin, as it starts in the left one (see
// screenComp.joinsDivider).
func termDimsFor(w, h int) (cols, rows int) {
	return max(10, w+1), max(1, h-footerRows)
}

func attachScreen(c *ctx, id string) tea.Cmd {
	m := c.m
	cols, rows := m.termDims()
	host, _ := os.Hostname()
	s := screenComp{sessionID: id, clientPane: clientPaneFor(m.sessions[id], host, os.Getenv("TMUX"), os.Getenv("TMUX_PANE"))}
	s = s.attached(cols, rows)
	c.open(s)
	return m.termOpenCmd(s.openParams(cols, rows))
}

// attached is s on a new attach: a new term id and an empty cols×rows
// emulator, with its drain goroutine running.
func (s screenComp) attached(cols, rows int) screenComp {
	s.termID = newTermID()
	s.term, s.cursorState, s.frame = newScreenEmulator(cols, rows)
	s.stop = make(chan struct{})
	s.err, s.gone = nil, false
	go drainEmulator(s.term, s.stop)
	return s
}

// openParams is the terminal.open request for s's attach.
func (s screenComp) openParams(cols, rows int) api.TerminalOpenParams {
	return api.TerminalOpenParams{
		TermID: s.termID, SessionID: s.sessionID, TerminalID: s.terminalID,
		Cols: cols, Rows: rows, ClientPane: s.clientPane,
	}
}

// reattachScreens attaches the open screens of termIDs (every open screen
// when empty) again under a new term id after the client dropped their
// terminal events. A dropped terminal.output leaves the emulator without some
// output, and a new attach draws the whole screen anew. After a dropped
// terminal.exited, the new attach fails and the screen shows why. The node
// ends the old attach when the new one opens, or on its close. An id that a
// reattach already replaced matches no screen.
func (m *model) reattachScreens(termIDs []string) tea.Cmd {
	cols, rows := m.termDims()
	c := &ctx{m: m}
	var cmds []tea.Cmd
	for i, comp := range m.main {
		s, ok := comp.(screenComp)
		if !ok || s.term == nil || s.gone || (len(termIDs) > 0 && !slices.Contains(termIDs, s.termID)) {
			continue
		}
		next := s.attached(cols, rows)
		m.main = m.main.replaceAt(i, next)
		cmds = append(cmds, s.close(c), m.termOpenCmd(next.openParams(cols, rows)))
	}
	return tea.Batch(cmds...)
}

// terminal.open spawns and adopts a pane on demand for a live paneless session
// (OpenCode).
func openLiveScreen(c *ctx) tea.Cmd {
	id := c.m.liveSessionID()
	s := c.m.sessions[id]
	if !s.CanOpenTerminal {
		c.setFlash(string(s.Frontend) + " session: terminal control unavailable")
		return nil
	}
	return attachScreen(c, id)
}

// screenCursor is the cursor that the program on the live screen sets: it can
// hide it and change its shape and blinking.
type screenCursor struct {
	hidden atomic.Bool
	style  atomic.Int32 // a vt.CursorStyle
	steady atomic.Bool
}

// syncFrameTimeout bounds how long a synchronized update holds the last frame
// when the program never ends it.
var syncFrameTimeout = time.Second

// screenFrame is the last whole frame, held while the program draws a
// synchronized update (mode 2026) so a half-drawn redraw never shows. The
// emulator calls into it from Write, on the same goroutine as view.
type screenFrame struct {
	since  time.Time // zero outside a synchronized update
	body   string
	cursor uv.Position
	hidden bool
}

func (f *screenFrame) held() bool {
	return f != nil && !f.since.IsZero() && time.Since(f.since) < syncFrameTimeout
}

func newScreenEmulator(cols, rows int) (*vt.Emulator, *screenCursor, *screenFrame) {
	e := vt.NewEmulator(cols, rows)
	c := &screenCursor{}
	f := &screenFrame{}
	e.SetCallbacks(vt.Callbacks{
		CursorVisibility: func(visible bool) { c.hidden.Store(!visible) },
		// vt passes "steady" despite the parameter's documented name (blink):
		// Screen.setCursorStyle calls the callback with !blink.
		CursorStyle: func(style vt.CursorStyle, steady bool) {
			c.style.Store(int32(style))
			c.steady.Store(steady)
		},
		EnableMode: func(mode ansi.Mode) {
			if mode == ansi.ModeSynchronizedOutput && !f.held() {
				f.since, f.body, f.cursor, f.hidden = time.Now(), e.Render(), e.CursorPosition(), c.hidden.Load()
			}
		},
		DisableMode: func(mode ansi.Mode) {
			if mode == ansi.ModeSynchronizedOutput {
				f.since = time.Time{}
			}
		},
	})
	return e, c, f
}

func (c *screenCursor) shape() tea.CursorShape {
	switch vt.CursorStyle(c.style.Load()) {
	case vt.CursorUnderline:
		return tea.CursorUnderline
	case vt.CursorBar:
		return tea.CursorBar
	}
	return tea.CursorBlock
}

// drainEmulator discards the emulator's auto-generated query replies (DA/DSR/
// in-band resize); undrained, it deadlocks a Write on the first query. Also owns
// Close (vt's closed flag isn't goroutine-safe), so screenComp.close pokes InputPipe.
func drainEmulator(e *vt.Emulator, stop <-chan struct{}) {
	buf := make([]byte, 4096)
	for {
		if _, err := e.Read(buf); err != nil {
			return
		}
		select {
		case <-stop:
			_ = e.Close()
			return
		default:
		}
	}
}

func (m model) termOpenCmd(p api.TerminalOpenParams) tea.Cmd {
	client := m.client
	return func() tea.Msg {
		return termOpenedMsg{termID: p.TermID, err: client.Call(api.MethodTerminalOpen, p, nil)}
	}
}

func (m model) termCloseCmd(termID string) tea.Cmd {
	client := m.client
	return func() tea.Msg {
		_ = client.Call(api.MethodTerminalClose, api.TerminalCloseParams{TermID: termID}, nil)
		return nil
	}
}

// termKey is one chunk of terminal input (a keystroke's bytes or a paste) tagged
// with its attach id, queued for the single ordered sender.
type termKey struct {
	termID string
	data   []byte
}

// termKeyBuf is the ordered-input queue depth: larger than any human burst, so a
// full queue means the node is wedged and an excess key is dropped, not blocked.
const termKeyBuf = 512

// sendTermKey queues a keystroke for the ordered sender. Called from the serial
// Update loop, so enqueue order is arrival order. Non-blocking: never stalls the
// UI thread (drops on a full queue).
func (m model) sendTermKey(termID string, data []byte) {
	if m.termKeyCh == nil || len(data) == 0 {
		return
	}
	select {
	case m.termKeyCh <- termKey{termID: termID, data: data}:
	default: // queue full; drop rather than block the UI
	}
}

// sendTermKeyLoop forwards queued keystrokes to the node in arrival order,
// coalescing consecutive keys for one attach into a single terminal.input. One
// goroutine guarantees ordering; concurrent per-key commands could reorder bytes.
func sendTermKeyLoop(client Client, ch <-chan termKey) {
	for k := range ch {
		termID := k.termID
		data := append([]byte(nil), k.data...)
		for draining := true; draining; {
			select {
			case n, ok := <-ch:
				if !ok {
					flushTermInput(client, termID, data)
					return
				}
				if n.termID != termID {
					flushTermInput(client, termID, data)
					termID, data = n.termID, append([]byte(nil), n.data...)
				} else {
					data = append(data, n.data...)
				}
			default:
				draining = false
			}
		}
		flushTermInput(client, termID, data)
	}
}

func flushTermInput(client Client, termID string, data []byte) {
	if len(data) == 0 {
		return
	}
	_ = client.Call(api.MethodTerminalInput, api.TerminalInputParams{TermID: termID, Data: data}, nil)
}

func (m model) termResizeCmd(termID string, cols, rows int) tea.Cmd {
	client := m.client
	return func() tea.Msg {
		_ = client.Call(api.MethodTerminalResize, api.TerminalResizeParams{TermID: termID, Cols: cols, Rows: rows}, nil)
		return nil
	}
}
