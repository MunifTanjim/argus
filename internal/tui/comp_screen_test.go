package tui

import (
	"encoding/json"
	"fmt"
	"image/color"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/session"
)

var screenLeaveKey = tea.KeyPressMsg{Code: ']', Mod: tea.ModCtrl}

func liveSession(t *testing.T) (model, *recordingClient) {
	t.Helper()
	c := &recordingClient{}
	m := homeTestModel()
	m.client = c
	s := m.sessions["n1:s1"]
	s.CanOpenTerminal = true
	m.sessions["n1:s1"] = s
	m = pressKeys(m, keyMsg("enter"))
	assertView(t, "<CR> on a session", m, viewSession)
	return m, c
}

func openScreen(t *testing.T, m model) model {
	t.Helper()
	n := len(m.main)
	m, cmd := upd(m, ctrlKey('t'))
	runCmd(cmd)
	if _, ok := m.liveScreen(); !ok || len(m.main) != n+1 {
		t.Fatalf("<C-t>: top = %#v, stack %d, want the live screen pushed on %d", m.main.top(), len(m.main), n)
	}
	return m
}

func called(c *recordingClient, method string) int {
	n := 0
	for _, m := range c.calledMethods() {
		if m == method {
			n++
		}
	}
	return n
}

func TestLiveScreenRoundTrip(t *testing.T) {
	m, c := liveSession(t)
	n := len(m.main)
	m = openScreen(t, m)
	if called(c, api.MethodTerminalOpen) != 1 {
		t.Fatalf("<C-t>: calls = %v, want one terminal.open", c.calledMethods())
	}
	s, _ := m.liveScreen()
	if s.termID == "" || s.term == nil {
		t.Fatalf("<C-t>: screen = %+v, want an attach", s)
	}

	m = pressKeys(m, keyMsg("x"))
	if k := <-m.termKeyCh; k.termID != s.termID || string(k.data) != "x" {
		t.Errorf("a key on the live screen: queued %+v, want x for %q", k, s.termID)
	}

	m, cmd := upd(m, screenLeaveKey)
	runCmd(cmd)
	assertView(t, "^]", m, viewSession)
	if len(m.main) != n {
		t.Errorf("^]: stack %d, want %d", len(m.main), n)
	}
	if called(c, api.MethodTerminalClose) != 1 {
		t.Errorf("^]: calls = %v, want one terminal.close", c.calledMethods())
	}
	if called(c, api.MethodTranscriptUnsubscribe) != 0 {
		t.Errorf("^]: calls = %v, want the transcript stream left open", c.calledMethods())
	}
}

func TestLiveScreenConnectionLostPopsWithoutClose(t *testing.T) {
	m, c := liveSession(t)
	n := len(m.main)
	m = openScreen(t, m)

	m, cmd := upd(m, connStateMsg{connected: false})
	runCmd(cmd)
	assertView(t, "connection lost", m, viewSession)
	if len(m.main) != n || m.flash != "terminal detached" {
		t.Errorf("connection lost: stack %d flash %q, want %d and terminal detached", len(m.main), m.flash, n)
	}
	if called(c, api.MethodTerminalClose) != 0 {
		t.Errorf("connection lost: calls = %v, want no terminal.close", c.calledMethods())
	}
}

func TestLiveScreenTerminalExitedPopsWithoutClose(t *testing.T) {
	for _, tc := range []struct {
		reason string
		flash  string
	}{
		{"", "terminal exited"},
		{api.TermExitedEvicted, "terminal opened elsewhere"},
		{api.TermExitedDetached, "terminal detached"},
	} {
		m, c := liveSession(t)
		n := len(m.main)
		m = openScreen(t, m)
		s, _ := m.liveScreen()

		other, _ := json.Marshal(api.TerminalExited{TermID: "other"})
		m, _ = upd(m, notificationMsg(api.Notification{Method: api.MethodTerminalExited, Params: other}))
		if _, ok := m.liveScreen(); !ok {
			t.Fatalf("%q: another terminal's exit closed the live screen", tc.reason)
		}

		params, _ := json.Marshal(api.TerminalExited{TermID: s.termID, Reason: tc.reason})
		m, cmd := upd(m, notificationMsg(api.Notification{Method: api.MethodTerminalExited, Params: params}))
		runCmd(cmd)
		assertView(t, "terminal exited", m, viewSession)
		if len(m.main) != n || m.flash != tc.flash {
			t.Errorf("%q: stack %d flash %q, want %d and %q", tc.reason, len(m.main), m.flash, n, tc.flash)
		}
		if called(c, api.MethodTerminalClose) != 0 {
			t.Errorf("%q: calls = %v, want no terminal.close", tc.reason, c.calledMethods())
		}
	}
}

func TestLiveScreenTakesEveryKeyButTheLeaveKey(t *testing.T) {
	m, _ := liveSession(t)
	m = openScreen(t, m)
	m, cmd := upd(m, ctrlKey('c'))
	if quits(cmd) {
		t.Fatal("ctrl+c on the live screen quit argus")
	}
	m = pressKeys(m, keyMsg("esc"), keyMsg("q"), keyMsg(" "))
	if got := sentKeys(m); !slices.Equal(got, []string{"\x03", "\x1b", "q", " "}) {
		t.Errorf("keys on the live screen: queued %q, want ^C, esc, q, the leader", got)
	}
	if _, ok := m.liveScreen(); !ok {
		t.Errorf("keys other than ^] left the live screen: top = %#v", m.main.top())
	}
}

func TestTerminalOutputGoesToItsScreen(t *testing.T) {
	m, _ := liveSession(t)
	m = openScreen(t, m)
	s, _ := m.liveScreen()
	m = writeTerm(m, s.termID, "hello")
	writeTerm(m, "other", "zzz")
	if out := screenText(s.term); !strings.Contains(out, "hello") || strings.Contains(out, "zzz") {
		t.Errorf("render = %q, want its own output only", out)
	}
}

func writeTerm(m model, termID, data string) model {
	params, _ := json.Marshal(api.TerminalOutput{TermID: termID, Data: []byte(data)})
	m, _ = upd(m, notificationMsg(api.Notification{Method: api.MethodTerminalOutput, Params: params}))
	return m
}

type openSessionState struct {
	header string // the name the main pane's header shows
	dock   string // the tool the drawn dock asks about; "" with no dock drawn
	answer string // the session a dock answer goes to; "" with no dock
	attach string // the session the live screen attaches, or is attached, to
	ws     string // the workspace the right sidebar shows
}

func openSessionOf(t *testing.T, m model) openSessionState {
	t.Helper()
	frame := ansi.Strip(m.View().Content)
	var st openSessionState
	for _, name := range []string{"alpha", "bravo"} {
		if strings.Contains(frame, name) {
			if st.header != "" {
				t.Fatalf("the frame shows both sessions:\n%s", frame)
			}
			st.header = name
		}
	}
	for _, tool := range []string{"Read", "Bash"} {
		if m.dockDrawn() && strings.Contains(frame, "Allow "+tool+"?") {
			st.dock = tool
		}
	}
	lastParam := func(c *recordingClient, method string) any {
		for i := len(c.calls) - 1; i >= 0; i-- {
			if c.calls[i] == method {
				return c.params[i]
			}
		}
		return nil
	}
	if s, ok := m.liveScreen(); ok {
		st.attach = s.sessionID
	} else {
		c := &recordingClient{}
		a := m
		a.client = c
		a, cmd := upd(a, ctrlKey('t'))
		runCmd(cmd)
		if p, ok := lastParam(c, api.MethodTerminalOpen).(api.TerminalOpenParams); ok {
			st.attach = p.SessionID
		}
		if s, ok := a.liveScreen(); ok && s.sessionID != st.attach {
			t.Fatalf("the screen reads %q but attached to %q", s.sessionID, st.attach)
		}
	}
	if m.dockDrawn() {
		c := &recordingClient{}
		a := m
		a.client = c
		a = pressKeys(a, keyMsg("tab"))
		_, cmd := upd(a, keyMsg("enter"))
		runCmd(cmd)
		if p, ok := lastParam(c, api.MethodSessionRespond).(api.RespondParams); ok {
			st.answer = p.SessionID
		}
	}
	st.ws = m.right.ws
	return st
}

// A resume that lands while the live screen shows opens its transcript over
// the screen, and the header, the dock, a dock answer, the attach, and the
// right sidebar follow the shown session. Back opens the resumed session's
// workspace.
func TestResumeOverTheLiveScreenFollowsTheShownSession(t *testing.T) {
	m := homeTestModel()
	m.width, m.right.hidden = 160, false
	m.client = &recordingClient{}
	for id, tool := range map[string]string{"n1:s1": "Read", "n1:s2": "Bash"} {
		s := m.sessions[id]
		s.Name = map[string]string{"n1:s1": "alpha", "n1:s2": "bravo"}[id]
		s.Tmux = session.TmuxLocation{SessionName: s.Name, PaneID: "%1"}
		s.Status, s.CanOpenTerminal = session.StatusAwaitingInput, true
		s.Interaction = &session.Interaction{Kind: session.InteractionPermission, ToolName: tool,
			Options: []session.DecisionOption{{Label: "Allow", Value: "allow"}, {Label: "Deny", Value: "deny", Reject: true}}}
		m.sessions[id] = s
	}
	alpha := openSessionState{header: "alpha", dock: "Read", answer: "n1:s1", attach: "n1:s1", ws: "n1:w1"}
	alphaScreen := openSessionState{header: "alpha", attach: "n1:s1", ws: "n1:w1"}
	bravo := openSessionState{header: "bravo", dock: "Bash", answer: "n1:s2", attach: "n1:s2", ws: "n1:w2"}

	m = withHistorySessions(m, histProj, historyPage())
	m = typeKeys(m, "R")
	m = pressKeys(m, keyMsg("esc"), keyMsg("esc"))
	assertView(t, "back to Home", m, viewHome)
	m = pressKeys(m, keyMsg("enter"))
	if got := openSessionOf(t, m); got != alpha {
		t.Fatalf("<CR> on alpha: %+v, want %+v", got, alpha)
	}
	m = openScreen(t, m)
	if got := openSessionOf(t, m); got != alphaScreen {
		t.Fatalf("<C-t>: %+v, want %+v", got, alphaScreen)
	}
	m, _ = upd(m, resumeResultMsg{sessionID: "n1:s2"})
	if got := openSessionOf(t, m); got != bravo {
		t.Fatalf("the resume reply: %+v, want %+v", got, bravo)
	}
	m = pressKeys(m, keyMsg("esc"))
	if viewOf(m) != viewTree || paneOf(m).ws != "n1:w2" || len(m.main) != 1 {
		t.Fatalf("<Esc>: view=%v ws=%q stack=%d, want only bravo's workspace", viewOf(m), paneOf(m).ws, len(m.main))
	}
}

// A live screen that a resumed transcript covers still closes when its
// terminal ends, and back from the transcript opens its workspace.
func TestABuriedLiveScreenClosesWhenItsTerminalEnds(t *testing.T) {
	ends := map[string]func(m model, termID string) model{
		"exited": func(m model, termID string) model {
			params, _ := json.Marshal(api.TerminalExited{TermID: termID})
			m, _ = upd(m, notificationMsg(api.Notification{Method: api.MethodTerminalExited, Params: params}))
			return m
		},
		"detached": func(m model, _ string) model {
			m, _ = upd(m, connStateMsg{})
			return m
		},
	}
	for name, end := range ends {
		m, c := liveSession(t)
		m = openScreen(t, m)
		s, _ := m.liveScreen()
		m, _ = upd(m, resumeResultMsg{sessionID: "n1:s2"})
		if tr, ok := m.main.top().(transcriptComp); !ok || tr.sessionID != "n1:s2" {
			t.Fatalf("%s: the resume reply: top = %#v, want n1:s2's transcript", name, m.main.top())
		}
		m = end(m, s.termID)
		if m.screenAt(s.termID) >= 0 {
			t.Errorf("%s: the buried screen stayed on the stack", name)
		}
		if tr, ok := m.main.top().(transcriptComp); !ok || tr.sessionID != "n1:s2" {
			t.Errorf("%s: top = %#v, want n1:s2's transcript to stay", name, m.main.top())
		}
		if called(c, api.MethodTerminalClose) != 0 {
			t.Errorf("%s: closed an attach the node already ended", name)
		}
		m = pressKeys(m, keyMsg("esc"))
		if w, ok := m.main.top().(workspaceComp); !ok || w.ws != "n1:w2" {
			t.Errorf("%s: <Esc>: top = %T, want n1:s2's workspace", name, m.main.top())
		}
	}
}

func TestLiveScreenShowsTheProgramCursor(t *testing.T) {
	m, _ := liveSession(t)
	m = openScreen(t, m)
	s, _ := m.liveScreen()
	out := func(m model, raw string) model {
		b, _ := json.Marshal(api.TerminalOutput{TermID: s.termID, Data: []byte(raw)})
		m, _ = upd(m, notificationMsg(api.Notification{Method: api.MethodTerminalOutput, Params: b}))
		return m
	}
	m = out(m, "ab")
	c := m.View().Cursor
	r := m.mainRect()
	if c == nil || c.X != r.Min.X+2 || c.Y != r.Min.Y {
		t.Fatalf("cursor = %+v, want after \"ab\" at (%d, %d)", c, r.Min.X+2, r.Min.Y)
	}
	if m = out(m, "\x1b[?25l"); m.View().Cursor != nil {
		t.Errorf("cursor = %+v after the program hid it, want none", m.View().Cursor)
	}
}

func TestLiveScreenHoldsTheFrameDuringASynchronizedUpdate(t *testing.T) {
	m, _ := liveSession(t)
	m = openScreen(t, m)
	s, _ := m.liveScreen()
	out := func(m model, raw string) model {
		b, _ := json.Marshal(api.TerminalOutput{TermID: s.termID, Data: []byte(raw)})
		m, _ = upd(m, notificationMsg(api.Notification{Method: api.MethodTerminalOutput, Params: b}))
		return m
	}
	r := m.mainRect()
	m = out(m, "old")
	// tmux redraws the whole pane for a synchronized update, hiding the cursor
	// first; the redraw can arrive split across outputs.
	m = out(m, "\x1b[?2026h\x1b[?25l\x1b[Hnew")
	if v := m.View(); !strings.Contains(v.Content, "old") || strings.Contains(v.Content, "new") {
		t.Fatalf("mid-update view shows the partial redraw, want the last whole frame:\n%s", v.Content)
	} else if v.Cursor == nil || v.Cursor.X != r.Min.X+3 || v.Cursor.Y != r.Min.Y {
		t.Fatalf("mid-update cursor = %+v, want the last frame's, after \"old\"", v.Cursor)
	}
	m = out(m, "\x1b[2;1H\x1b[?25h\x1b[?2026l")
	if v := m.View(); !strings.Contains(v.Content, "new") {
		t.Fatalf("view after the update ended does not show it:\n%s", v.Content)
	} else if v.Cursor == nil || v.Cursor.Y != r.Min.Y+1 {
		t.Fatalf("cursor after the update = %+v, want on the second row", v.Cursor)
	}

	m = out(m, "\x1b[?2026h\x1b[Hnever ends")
	s, _ = m.liveScreen()
	s.frame.since = time.Now().Add(-syncFrameTimeout)
	if v := m.View(); !strings.Contains(v.Content, "never ends") {
		t.Fatalf("view past the timeout still holds the frame:\n%s", v.Content)
	}
}

func TestLiveScreenFillsThePaneFromTheStart(t *testing.T) {
	m, _ := liveSession(t)
	m = openScreen(t, m)
	s, _ := m.liveScreen()
	b, _ := json.Marshal(api.TerminalOutput{TermID: s.termID, Data: []byte("$ ")})
	m, _ = upd(m, notificationMsg(api.Notification{Method: api.MethodTerminalOutput, Params: b}))
	frame := frameLines(m)
	top, bottom := -1, -1
	for i, l := range frame {
		if isFrameRule(l) && top < 0 {
			top = i
		}
		if isFrameRule(l) {
			bottom = i
		}
	}
	l := m.layout()
	_, rows := termDimsFor(l.w, l.h-m.dockRows())
	if top < 0 || bottom-top-1 != rows || !strings.Contains(frame[top+1], "$") {
		t.Fatalf("screen = %d rows between the borders (top %d, bottom %d), want %d from the first:\n%s", bottom-top-1, top, bottom, rows, strings.Join(frame, "\n"))
	}
	if len(frame) > m.height {
		t.Errorf("frame = %d rows, want at most %d", len(frame), m.height)
	}
}

func TestLiveScreenFollowsTheCursorShape(t *testing.T) {
	m, _ := liveSession(t)
	m = openScreen(t, m)
	s, _ := m.liveScreen()
	out := func(m model, raw string) model {
		b, _ := json.Marshal(api.TerminalOutput{TermID: s.termID, Data: []byte(raw)})
		m, _ = upd(m, notificationMsg(api.Notification{Method: api.MethodTerminalOutput, Params: b}))
		return m
	}
	if c := m.View().Cursor; c == nil || c.Shape != tea.CursorBlock || !c.Blink {
		t.Fatalf("default cursor = %+v, want a blinking block", c)
	}
	for _, tc := range []struct {
		seq   string
		shape tea.CursorShape
		blink bool
	}{
		{"\x1b[6 q", tea.CursorBar, false},
		{"\x1b[3 q", tea.CursorUnderline, true},
		{"\x1b[2 q", tea.CursorBlock, false},
	} {
		m = out(m, tc.seq)
		if c := m.View().Cursor; c == nil || c.Shape != tc.shape || c.Blink != tc.blink {
			t.Errorf("after %q: cursor = %+v, want shape %v blink %v", tc.seq, c, tc.shape, tc.blink)
		}
	}
}

func TestLiveScreenFollowsTheCursorColor(t *testing.T) {
	m, _ := liveSession(t)
	m = openScreen(t, m)
	s, _ := m.liveScreen()
	m = writeTerm(m, s.termID, "\x1b]12;rgb:ff/80/00\x1b\\")
	if c := m.View().Cursor; c == nil || c.Color != (color.RGBA{R: 0xff, G: 0x80, B: 0x00, A: 0xff}) {
		t.Fatalf("cursor = %+v, want the color #ff8000", c)
	}
	m = writeTerm(m, s.termID, "\x1b]112\x1b\\")
	if c := m.View().Cursor; c == nil || c.Color != nil {
		t.Errorf("cursor after reset = %+v, want no color", c)
	}
}

func TestLiveScreenForwardsMouseButtons(t *testing.T) {
	m, _ := liveSession(t)
	m = openScreen(t, m)
	m = withMouse(m)
	m.mouse = false // the live screen takes the mouse with the setting off, like the wheel
	r := m.mainRect()
	x, y := r.Min.X+3, r.Min.Y+1
	m.View()
	m, _ = upd(m, tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	m, _ = upd(m, tea.MouseMotionMsg{X: x + 1, Y: y, Button: tea.MouseLeft})
	m, _ = upd(m, tea.MouseReleaseMsg{X: x + 1, Y: y, Button: tea.MouseLeft})
	m, _ = upd(m, tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseRight})
	want := []string{"\x1b[<0;4;2M", "\x1b[<32;5;2M", "\x1b[<0;5;2m", "\x1b[<2;4;2M"}
	if got := sentKeys(m); !slices.Equal(got, want) {
		t.Fatalf("queued %q, want %q", got, want)
	}
	m, _ = upd(m, tea.MouseClickMsg{X: x, Y: r.Min.Y - 1, Button: tea.MouseLeft})
	if got := sentKeys(m); len(got) != 0 {
		t.Errorf("a click on the border over the screen queued %q, want nothing", got)
	}
}

// With no sidebars, the screen reaches both edges of the terminal.
func TestLiveScreenFillsTheWidth(t *testing.T) {
	m := liveScreenModelWith(func(m *model) { m.left.hidden, m.right.hidden = true, true })
	row := fillScreenRow(m)
	for _, l := range frameLines(m) {
		if strings.HasPrefix(l, row) {
			return
		}
	}
	t.Fatalf("no screen row spans all %d columns", m.width)
}

// fillScreenRow writes a row of the screen's full width on its first line.
func fillScreenRow(m model) string {
	s, _ := m.liveScreen()
	row := strings.Repeat("X", termWidth(s.term))
	s.term.Write([]byte("\x1b[H" + row))
	return row
}

func TestLiveScreenFollowsTheLayout(t *testing.T) {
	m := withMouse(liveScreenModelWith(func(m *model) { m.width = 160 }))
	s, _ := m.liveScreen()
	before := termWidth(s.term)
	x, y := titleIconCell(t, m, treeIcon)
	m, cmd := click(m, x, y)
	cols, rows := m.termDims()
	if termWidth(s.term) == before || termWidth(s.term) != cols || termHeight(s.term) != rows || cmd == nil {
		t.Fatalf("screen %dx%d (was %d wide), layout %dx%d, cmd=%v: hiding the tree must resize the screen",
			termWidth(s.term), termHeight(s.term), before, cols, rows, cmd != nil)
	}
	m, _ = upd(m, tea.WindowSizeMsg{Width: 140, Height: 40})
	cols, rows = m.termDims()
	if termWidth(s.term) != cols || termHeight(s.term) != rows {
		t.Fatalf("screen %dx%d, layout %dx%d: a window resize must resize the screen", termWidth(s.term), termHeight(s.term), cols, rows)
	}
}

// Between the sidebars, the screen touches each divider's bar.
func TestLiveScreenTouchesTheDividers(t *testing.T) {
	m := screenWithSides(t)
	row := fillScreenRow(m)
	for _, ln := range frameLines(m) {
		if strings.Contains(ln, "│"+row+"│") {
			return
		}
	}
	t.Fatal("no screen row touches both dividers")
}

// The screen's last column sits in the files divider's blank cell; a click
// there goes to the program, not to the divider.
func TestLiveScreenTakesClicksOnItsLastColumn(t *testing.T) {
	m := screenWithSides(t)
	s, _ := m.liveScreen()
	r := m.mainRect()
	x, y := r.Min.X+termWidth(s.term)-1, r.Min.Y
	m.View()
	m, _ = upd(m, tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	want := []string{fmt.Sprintf("\x1b[<0;%d;1M", termWidth(s.term))}
	if got := sentKeys(m); !slices.Equal(got, want) || m.drag != dragNone {
		t.Fatalf("queued %q drag=%v, want %q and no drag", got, m.drag, want)
	}
}

func screenCloseCell(t *testing.T, m model) (x, y int) {
	t.Helper()
	return zoneCell(t, m, regTitle, hitTarget{kind: hitTab, index: screenCloseIcon})
}

func TestScreenCloseButtonShowsOnlyWithTheMouse(t *testing.T) {
	if strings.Contains(liveScreenModel().View().Content, glyphClose) {
		t.Error("with the mouse off, the screen must draw no close button")
	}
	m := withMouse(liveScreenModel())
	x, y := screenCloseCell(t, m)
	lines := frameLines(m)
	if cell := ansi.Cut(lines[y], x, x+1); y != 0 || cell != glyphClose {
		t.Errorf("the zone at (%d, %d) covers %q, want the close button in the top bar", x, y, cell)
	}
	// With no right sidebar, the sidebar icons end the row: the button sits
	// before them.
	if rest := strings.TrimSpace(ansi.Cut(lines[0], x+1, m.width)); !strings.HasSuffix(rest, glyphSidebarRightOff) || ansi.Cut(lines[0], x+1, x+2) != " " {
		t.Errorf("the close button should sit before the sidebar icons: %q", lines[0])
	}
}

// With the right sidebar, the close button ends the pane, before the divider.
func TestScreenCloseButtonEndsThePane(t *testing.T) {
	m := screenWithSides(t)
	x, _ := screenCloseCell(t, m)
	lines := frameLines(m)
	if bar := ansi.StringWidth(lines[1][:strings.LastIndex(lines[1], "┬")]); bar != x+1 {
		t.Errorf("the close button at %d, want before the right divider at %d:\n%s\n%s", x, bar, lines[0], lines[1])
	}
}

func TestScreenCloseButtonLeavesTheScreen(t *testing.T) {
	m := withMouse(liveScreenModel())
	x, y := screenCloseCell(t, m)
	m, _ = click(m, x, y)
	if m.topScreen() >= 0 {
		t.Error("the close button should leave the screen")
	}
}

func TestHeldFrameSchedulesARepaint(t *testing.T) {
	// The hold must outlast the update and the first view on a loaded machine,
	// or the frame expires before the held checks run.
	old := syncFrameTimeout
	syncFrameTimeout = 500 * time.Millisecond
	t.Cleanup(func() { syncFrameTimeout = old })

	m, _ := liveSession(t)
	m = openScreen(t, m)
	s, _ := m.liveScreen()
	b, _ := json.Marshal(api.TerminalOutput{TermID: s.termID, Data: []byte("\x1b[?2026hpartial")})
	m, cmd := upd(m, notificationMsg(api.Notification{Method: api.MethodTerminalOutput, Params: b}))
	if cmd == nil {
		t.Fatal("no repaint scheduled for a held frame")
	}
	if strings.Contains(m.View().Content, "partial") {
		t.Fatal("held frame shows the partial redraw")
	}
	msgs := make(chan tea.Msg, 4)
	go func() { msgs <- cmd() }()
	select {
	case msg := <-msgs:
		if _, ok := msg.(tea.BatchMsg); ok {
			t.Fatalf("cmd returned a batch %T; want the repaint tick", msg)
		}
		m, _ = upd(m, msg)
	case <-time.After(10 * time.Second):
		t.Fatal("repaint never fired")
	}
	if !strings.Contains(m.View().Content, "partial") {
		t.Fatalf("view after the timeout still holds the frame:\n%s", m.View().Content)
	}
}

// screenWithSides is the live screen with both sidebars shown and the mouse
// on.
func screenWithSides(t *testing.T) model {
	t.Helper()
	m := withMouse(liveScreenModelWith(func(m *model) { m.width, m.right.hidden = 160, false }))
	if m.currentWorkspace() == "" {
		t.Fatal("the screen's session has no workspace")
	}
	return m
}

// sentKeys drains the keys queued for the terminal.
func sentKeys(m model) []string {
	var got []string
	for len(m.termKeyCh) > 0 {
		got = append(got, string((<-m.termKeyCh).data))
	}
	return got
}

// wantKeysReachScreen fails unless a typed key goes to the terminal.
func wantKeysReachScreen(t *testing.T, m model) {
	t.Helper()
	sentKeys(m)
	m, _ = upd(m, keyMsg("x"))
	if got := sentKeys(m); !slices.Equal(got, []string{"x"}) {
		t.Fatalf("typed x queued %q, want the key sent to the terminal", got)
	}
}

func TestScreenTreeRowClickLeavesAndOpens(t *testing.T) {
	m := screenWithSides(t)
	y, x := findBlock(t, m, "feature")
	m, _ = click(m, x, y)
	if m.topScreen() >= 0 {
		t.Fatal("a tree row click should leave the screen")
	}
	if p, ok := m.baseComp().(workspaceComp); !ok || p.ws != "n1:w2" || m.focused != mainPane {
		t.Errorf("base=%T focused=%v, want workspace n1:w2 with the main pane focused", m.baseComp(), m.focused)
	}
}

// A Sessions row click over the screen of a session closes that screen, so its
// terminal does not stay attached under the new session.
func TestScreenSessionsRowClickLeavesAndOpens(t *testing.T) {
	m, c := liveSession(t)
	m = withMouse(openScreen(t, m))
	m.width, m.right.hidden = 160, false
	m.left.tab = leftSessions
	l := m.left.sessions.list(&ctx{m: &m})
	ids := l.ids
	x, y := itemCell(t, m, regTree, histItemAt(l.rows, 1))
	m, cmd := click(m, x, y)
	runCmd(cmd)
	for _, comp := range m.main {
		if _, ok := comp.(screenComp); ok {
			t.Fatal("a Sessions row click should close the screen")
		}
	}
	if called(c, api.MethodTerminalClose) != 1 {
		t.Errorf("calls %v, want one terminal.close", c.calls)
	}
	if got := m.liveSessionID(); got != ids[1] {
		t.Errorf("live session = %q, want %q", got, ids[1])
	}
}

func TestScreenSideClicksThatOpenNothingKeepTheScreen(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		edit       func(*model)
		press      func(model, int, int) (model, tea.Cmd)
		check      func(*testing.T, model)
	}{
		{"fold", "⌄ argus", nil, click, func(t *testing.T, m model) {
			if !m.left.tree.isFolded("n1:p1") {
				t.Error("the fold click should fold the project")
			}
		}},
		{"section header", "IDLE", func(m *model) { m.left.tab = leftSessions }, click, func(t *testing.T, m model) {
			if !m.left.sessions.folded["IDLE"] {
				t.Errorf("folded = %v: the header click should fold IDLE", m.left.sessions.folded)
			}
		}},
		{"refused fold", "IDLE", func(m *model) {
			m.left.tab = leftSessions
			for _, ss := range m.sessions {
				if sec, _ := sidebarSectionOf(ss); sec == sideIdle {
					m.left.sessions.query = sessionLabel(ss)
				}
			}
		}, click, func(t *testing.T, m model) {
			if m.flash != "a filter shows every section" || len(m.left.sessions.folded) > 0 {
				t.Errorf("flash=%q folded=%v: a filter refuses the fold with a flash", m.flash, m.left.sessions.folded)
			}
		}},
		{"left tab", "Sessions", nil, click, func(t *testing.T, m model) {
			if m.left.tab != leftSessions {
				t.Errorf("tab = %v, want Sessions", m.left.tab)
			}
		}},
		{"right tab", "Changes", nil, click, func(t *testing.T, m model) {
			if m.right.tab != sideChanges {
				t.Errorf("tab = %v, want Changes", m.right.tab)
			}
		}},
		{"right click", "feature", nil, rightClick, func(t *testing.T, m model) {
			if len(m.popups) > 0 {
				t.Errorf("popups=%d: a right click beside the screen must do nothing", len(m.popups))
			}
		}},
		{"mouse setting off", "feature", func(m *model) { m.mouse = false }, click, func(*testing.T, model) {}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := screenWithSides(t)
			if tc.edit != nil {
				tc.edit(&m)
			}
			focused, cursor := m.focused, m.left.tree.cursor
			y, x := findBlock(t, m, tc.text)
			m, _ = tc.press(m, x, y)
			tc.check(t, m)
			if m.topScreen() < 0 || m.focused != focused {
				t.Fatalf("screen=%v focused=%v, want the screen kept with focus %v", m.topScreen() >= 0, m.focused, focused)
			}
			if tc.text == "feature" && m.left.tree.cursor != cursor {
				t.Errorf("cursor = %d, want %d", m.left.tree.cursor, cursor)
			}
			wantKeysReachScreen(t, m)
		})
	}
}

// A file click beside the screen opens the file above the screen, also when a
// file is open under the screen. Closing the file brings the screen back.
func TestScreenFileClickOpensAboveTheScreen(t *testing.T) {
	for _, fileUnder := range []bool{false, true} {
		t.Run(fmt.Sprintf("file under=%v", fileUnder), func(t *testing.T) {
			m := screenWithSides(t)
			m, _ = upd(m, spinTickMsg{}) // the right sidebar takes the screen's workspace
			ws := m.currentWorkspace()
			if fileUnder {
				top := len(m.main) - 1
				m.main = append(m.main[:top:top], fileComp{ws: ws, path: "a.go"}, m.main[top])
			}
			m = withTreeEntries(m, ws, "a.go", "b.go")
			x, y := itemCell(t, m, regRight, 1)
			m, _ = click(m, x, y)
			if f, ok := m.main.top().(fileComp); !ok || f.path != "b.go" {
				t.Fatalf("top = %T, want b.go open above the screen after one click", m.main.top())
			}
			m, _ = upd(m, keyMsg("esc"))
			if m.topScreen() < 0 {
				t.Fatalf("top = %T, want the screen back after the file closes", m.main.top())
			}
			if m.focused != mainPane {
				t.Errorf("focused = %v, want the main pane under the screen", m.focused)
			}
			if fileUnder {
				if f, ok := m.main[len(m.main)-2].(fileComp); !ok || f.path != "a.go" {
					t.Errorf("under the screen = %T, want a.go kept", m.main[len(m.main)-2])
				}
			}
			wantKeysReachScreen(t, m)
		})
	}
}

func TestScreenTreeDividerDrags(t *testing.T) {
	m := screenWithSides(t)
	w := m.projectsLeftW()
	x := w + screenMargin + 1
	if g := glyphAt(m, x); g != "│" {
		t.Fatalf("glyph at %d = %q, want the divider", x, g)
	}
	m = drag(m, x, x+6)
	if got := m.projectsLeftW(); got != w+6 || m.drag != dragNone {
		t.Fatalf("tree width = %d drag=%v, want %d and the drag ended", got, m.drag, w+6)
	}
	if m.topScreen() < 0 {
		t.Error("a divider drag should keep the screen")
	}
}

// Dropped terminal events attach the open screen again under a new term id,
// and leave the session state alone.
func TestDroppedTerminalEventsReattachTheScreen(t *testing.T) {
	m, c := liveSession(t)
	m = openScreen(t, m)
	old, _ := m.liveScreen()
	lists := called(c, api.MethodSessionsList)

	m = dropKinds(t, m, api.EventsDropped{Terminal: true})

	s, _ := m.liveScreen()
	if s.termID == old.termID || s.term == old.term {
		t.Fatalf("screen = %q, want a new attach with a new emulator", s.termID)
	}
	opens := c.paramsOf(api.MethodTerminalOpen)
	if len(opens) != 2 {
		t.Fatalf("terminal.open calls = %d, want 2", len(opens))
	}
	first, last := opens[0].(api.TerminalOpenParams), opens[1].(api.TerminalOpenParams)
	if last.TermID != s.termID || last.SessionID != first.SessionID || last.ClientPane != first.ClientPane {
		t.Fatalf("re-attach = %+v, want %+v under %q", last, first, s.termID)
	}
	closes := c.paramsOf(api.MethodTerminalClose)
	if len(closes) != 1 || closes[0].(api.TerminalCloseParams).TermID != old.termID {
		t.Fatalf("terminal.close calls = %+v, want the old attach %q", closes, old.termID)
	}
	if called(c, api.MethodSessionsList) != lists {
		t.Error("dropped terminal events must not resync the session list")
	}
}

// Dropped state events leave the open screen attached.
func TestDroppedStateEventsLeaveTheScreen(t *testing.T) {
	m, c := liveSession(t)
	m = openScreen(t, m)
	old, _ := m.liveScreen()

	m = dropEvents(t, m)

	if s, _ := m.liveScreen(); s.termID != old.termID {
		t.Fatalf("screen = %q, want the attach %q kept", s.termID, old.termID)
	}
	if n := called(c, api.MethodTerminalOpen); n != 1 {
		t.Fatalf("terminal.open calls = %d, want 1", n)
	}
}

// A drop that names attaches re-attaches only their screens: a screen whose
// attach a repair already replaced is left alone.
func TestDroppedTerminalEventsOfAReplacedAttach(t *testing.T) {
	m, c := liveSession(t)
	m = openScreen(t, m)
	old, _ := m.liveScreen()
	m = dropKinds(t, m, api.EventsDropped{Terminal: true, TermIDs: []string{old.termID}})
	cur, _ := m.liveScreen()
	if cur.termID == old.termID {
		t.Fatal("a drop naming the screen's attach must re-attach it")
	}

	m = dropKinds(t, m, api.EventsDropped{Terminal: true, TermIDs: []string{old.termID}})

	if s, _ := m.liveScreen(); s.termID != cur.termID {
		t.Fatalf("screen = %q, want the attach %q kept", s.termID, cur.termID)
	}
	if n := called(c, api.MethodTerminalOpen); n != 2 {
		t.Fatalf("terminal.open calls = %d, want 2", n)
	}
}

func TestDroppedText(t *testing.T) {
	for _, tc := range []struct {
		d    api.EventsDropped
		want string
	}{
		{api.EventsDropped{Terminal: true, TermIDs: []string{"a", "b"}, State: true, Count: 214},
			"dropped 214 events (terminal output of 2 screens and session state)"},
		{api.EventsDropped{Terminal: true}, "dropped events (terminal output)"},
		{api.EventsDropped{Terminal: true, TermIDs: []string{"a"}, Count: 1515},
			"dropped 1515 events (terminal output of 1 screen)"},
	} {
		if got := droppedText(tc.d); got != tc.want {
			t.Errorf("droppedText(%+v) = %q, want %q", tc.d, got, tc.want)
		}
	}
}

// A paste follows the bracketed paste mode that tmux sets on the screen, so
// the program in the pane gets a bracketed paste only when it asked for one.
func TestLiveScreenPasteFollowsBracketedPasteMode(t *testing.T) {
	m, _ := liveSession(t)
	m = openScreen(t, m)
	s, _ := m.liveScreen()
	m, _ = upd(m, tea.PasteMsg{Content: "a\nb"})
	m = writeTerm(m, s.termID, "\x1b[?2004h")
	m, _ = upd(m, tea.PasteMsg{Content: "a\nb"})
	got := sentKeys(m)
	want := []string{"a\rb", "\x1b[200~a\nb\x1b[201~"}
	if !slices.Equal(got, want) {
		t.Errorf("pastes sent = %q, want %q", got, want)
	}
}

// A hyperlink in the program's output stays a hyperlink in the frame.
func TestLiveScreenKeepsHyperlinks(t *testing.T) {
	m, _ := liveSession(t)
	m = openScreen(t, m)
	s, _ := m.liveScreen()
	m = writeTerm(m, s.termID, "\x1b]8;;https://x.y\x1b\\LINK\x1b]8;;\x1b\\")
	if v := m.View().Content; !strings.Contains(v, "\x1b]8;;https://x.y\aLINK") && !strings.Contains(v, "\x1b]8;;https://x.y\x1b\\LINK") {
		t.Errorf("view has no link around LINK:\n%q", v)
	}
}

// A render must not change the screen's lines, so two renders of the same
// screen are the same.
func TestLiveScreenRendersTheSameTwice(t *testing.T) {
	m, _ := liveSession(t)
	m = openScreen(t, m)
	s, _ := m.liveScreen()
	m = writeTerm(m, s.termID, "\x1b[31mred\x1b[0m\r\nplain\r\n\r\n")
	before := slices.Clone(s.term.Lines())
	first := m.View().Content
	if after := s.term.Lines(); !slices.Equal(after, before) {
		t.Errorf("a render changed the screen's lines:\nbefore: %q\nafter:  %q", before, after)
	}
	if second := m.View().Content; second != first {
		t.Errorf("second render differs:\nfirst:  %q\nsecond: %q", first, second)
	}
}

// The screen's replies to the program's queries go back to the node, so tmux
// and the programs in the pane get answers.
func TestLiveScreenRepliesToQueries(t *testing.T) {
	m, _ := liveSession(t)
	m = openScreen(t, m)
	s, _ := m.liveScreen()
	sentKeys(m)
	m = writeTerm(m, s.termID, "\x1b[6n")
	if got := sentKeys(m); !slices.Equal(got, []string{"\x1b[1;1R"}) {
		t.Errorf("replies sent = %q, want the cursor position", got)
	}
}

// The screen reports the user's terminal colors, and follows a change of them.
func TestLiveScreenReportsTheUserColors(t *testing.T) {
	defer setTestTheme()
	m, _ := liveSession(t)
	m.palette = termPalette{fg: color.RGBA{R: 0xdd, G: 0xdd, B: 0xdd, A: 0xff}, bg: color.RGBA{R: 0x1e, G: 0x1e, B: 0x1e, A: 0xff}}
	m = openScreen(t, m)
	s, _ := m.liveScreen()
	sentKeys(m)
	m = writeTerm(m, s.termID, "\x1b]11;?\x1b\\\x1b[?996n\x1b[?2031h")
	got := strings.Join(sentKeys(m), "")
	if !strings.Contains(got, "\x1b]11;rgb:1e1e/1e1e/1e1e") || !strings.Contains(got, "\x1b[?997;1n") {
		t.Fatalf("replies = %q, want the dark background and scheme", got)
	}
	m.applyPalette(termPalette{fg: color.Black, bg: color.White})
	if got := strings.Join(sentKeys(m), ""); got != "\x1b[?997;2n" {
		t.Errorf("after a light palette, sent %q, want a light scheme report", got)
	}
	m = writeTerm(m, s.termID, "\x1b]11;?\x1b\\")
	if got := strings.Join(sentKeys(m), ""); !strings.Contains(got, "\x1b]11;rgb:ffff/ffff/ffff") {
		t.Errorf("background reply = %q, want white", got)
	}
}

// A reattached screen still reports the user's colors.
func TestReattachedScreenReportsTheUserColors(t *testing.T) {
	m, _ := liveSession(t)
	m.palette = termPalette{fg: color.White, bg: color.RGBA{R: 0x1e, G: 0x1e, B: 0x1e, A: 0xff}}
	m = openScreen(t, m)
	old, _ := m.liveScreen()
	runCmd(m.reattachScreens(nil))
	s, _ := m.liveScreen()
	if s.termID == old.termID {
		t.Fatalf("reattach kept term id %q", s.termID)
	}
	sentKeys(m)
	m = writeTerm(m, s.termID, "\x1b]11;?\x1b\\")
	if got := strings.Join(sentKeys(m), ""); !strings.Contains(got, "\x1b]11;rgb:1e1e/1e1e/1e1e") {
		t.Errorf("background reply after reattach = %q, want the user background", got)
	}
}
