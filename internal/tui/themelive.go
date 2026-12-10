package tui

import (
	"image/color"
	"io"
	"os"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// themeQueryTimeout is how long a live re-query waits for the terminal's
// replies.
const themeQueryTimeout = 300 * time.Millisecond

// themeQuery is the live re-query of the terminal palette. Only one runs at a
// time; gen tells its timeout from the timeout of an earlier query.
type themeQuery struct {
	active  bool
	pending bool // an event came during the query, so one more query follows it
	gen     int
	p       termPalette // the replies received so far
}

// themeQueryTimeoutMsg ends the re-query with the same gen.
type themeQueryTimeoutMsg struct{ gen int }

// startThemeQuery asks the terminal for its palette again. While a query is
// running it only marks that one more query follows, because the terminal
// may have changed after it answered.
func (m model) startThemeQuery() (model, tea.Cmd) {
	if m.themeQuery.active {
		m.themeQuery.pending = true
		return m, nil
	}
	gen := m.themeQuery.gen + 1
	m.themeQuery = themeQuery{active: true, gen: gen}
	return m, tea.Batch(
		tea.RequestForegroundColor,
		tea.RequestBackgroundColor,
		tea.Raw(ansiQueries),
		tea.Tick(themeQueryTimeout, func(time.Time) tea.Msg { return themeQueryTimeoutMsg{gen: gen} }),
	)
}

// themeReply takes the terminal's color replies and the query timeout. It
// reports whether msg was one of them. A reply with no query running is
// dropped, so it never reaches key handling.
func (m model) themeReply(msg tea.Msg) (model, tea.Cmd, bool) {
	switch msg := msg.(type) {
	case uv.DarkColorSchemeEvent, uv.LightColorSchemeEvent, tea.FocusMsg:
		m, cmd := m.startThemeQuery()
		return m, cmd, true
	case tea.ForegroundColorMsg:
		m, cmd := m.themeColor(replyFg, msg.Color)
		return m, cmd, true
	case tea.BackgroundColorMsg:
		m, cmd := m.themeColor(replyBg, msg.Color)
		return m, cmd, true
	case uv.UnknownOscEvent:
		if idx, c, ok := parseColorReply(oscBody(string(msg))); ok {
			m, cmd := m.themeColor(idx, c)
			return m, cmd, true
		}
		return m, nil, true
	case themeQueryTimeoutMsg:
		if m.themeQuery.active && msg.gen == m.themeQuery.gen {
			m, cmd := m.endThemeQuery()
			return m, cmd, true
		}
		return m, nil, true
	}
	return m, nil, false
}

// themeColor stores one reply in the running query, and ends the query once
// all 18 colors are in.
//
// Replies carry no query ID, so replies that come later than the 300 ms
// timeout of their query can fill slots of the next query, and can even end
// it early with some old colors; its own replies then arrive as strays. This
// is accepted because it needs replies later than the timeout, and the next
// trigger event corrects it.
func (m model) themeColor(index int, c color.Color) (model, tea.Cmd) {
	if !m.themeQuery.active || c == nil {
		return m, nil
	}
	m.themeQuery.p.set(index, c)
	if m.themeQuery.p.complete() {
		return m.endThemeQuery()
	}
	return m, nil
}

// endThemeQuery applies the replies when they differ from the current palette
// and hold at least what it holds: an answer missing ANSI colors keeps a full
// palette, but replaces one that never had them. A pending event starts one
// more query.
func (m model) endThemeQuery() (model, tea.Cmd) {
	p, pending := m.themeQuery.p, m.themeQuery.pending
	m.themeQuery = themeQuery{gen: m.themeQuery.gen}
	if p.hasFgBg() && (p.complete() || !m.palette.complete()) && !p.equal(m.palette) {
		m.applyPalette(p)
	}
	if pending {
		return m.startThemeQuery()
	}
	return m, nil
}

// oscBody strips the introducer and the terminator (BEL or ST) from a whole
// OSC sequence.
func oscBody(s string) string {
	switch {
	case strings.HasPrefix(s, "\x1b]"):
		s = s[2:]
	case strings.HasPrefix(s, "\x9d"):
		s = s[1:]
	}
	for _, end := range []string{"\x07", "\x1b\\", "\x9c"} {
		if t, ok := strings.CutSuffix(s, end); ok {
			return t
		}
	}
	return s
}

// resetLightDark turns off the color scheme reports (mode 2031) that Init
// turned on. It runs after Bubble Tea gives the terminal back.
func resetLightDark() {
	_, _ = io.WriteString(os.Stdout, ansi.ResetModeLightDark)
}
