package tui

import (
	"strings"
	"testing"

	"github.com/MunifTanjim/argus/internal/session"
	"github.com/charmbracelet/x/ansi"
)

// viewLineWith is the first stripped View line that has s, "" when none does.
func viewLineWith(m model, s string) string {
	for _, l := range strings.Split(m.View().Content, "\n") {
		if p := ansi.Strip(l); strings.Contains(p, s) {
			return p
		}
	}
	return ""
}

// thoughtCol is the View column where the transcript's "Thought" row text
// starts.
func thoughtCol(t *testing.T, m model) int {
	t.Helper()
	col := colOf(viewLineWith(m, "Thought"), "Thought")
	if col < 0 {
		t.Fatalf("no Thought row in the view:\n%s", ansi.Strip(m.View().Content))
	}
	return col
}

func TestDockPromptTextOnTranscriptColumn(t *testing.T) {
	m := waitingSession()
	want := thoughtCol(t, m)
	line := viewLineWith(m, "Tab to answer")
	if got := colOf(line, Icon.Collapsed.Glyph); got != want {
		t.Errorf("collapsed marker column = %d, want %d (the Thought column): %q", got, want, line)
	}
}

func TestFocusedPromptTextOnTranscriptColumn(t *testing.T) {
	m := withFocus(waitingSession(), sessionDock)
	want := thoughtCol(t, m)
	line := viewLineWith(m, "Allow Bash?")
	if got := colOf(line, "Allow Bash?"); got != want {
		t.Errorf("prompt text column = %d, want %d (the Thought column): %q", got, want, line)
	}
}

func TestIdleInputUnmoved(t *testing.T) {
	m := idleSession()
	s := m.sessions["n1:s1"]
	s.Input = session.InputPane
	m.sessions["n1:s1"] = s
	want := thoughtCol(t, m)
	line := viewLineWith(m, promptGlyph)
	if got := colOf(line, promptGlyph); got != want-1 {
		t.Errorf("idle input column = %d, want %d (one left of the Thought column): %q", got, want-1, line)
	}
}

func TestNarrowDockPromptFits(t *testing.T) {
	m := waitingSession()
	for w := 20; w < 120 && m.containerWidth() != 36; w++ {
		m.width = w
	}
	if cw := m.containerWidth(); cw != 36 {
		t.Fatalf("container width = %d, want 36", cw)
	}
	if s := m.sessions[m.liveSessionID()]; s.Interaction == nil || s.Interaction.Kind != session.InteractionPermission {
		t.Fatal("want a pending permission")
	}
	body := m.dockSummaryLine(m.dockContentWidth())
	line := indentBlock(body, strings.Repeat(" ", m.dockBodyIndent()))
	if got := ansi.StringWidth(line); got > m.dockWidth() {
		t.Errorf("collapsed line is %d cells, want at most %d: %q", got, m.dockWidth(), ansi.Strip(line))
	}
	if p := strings.TrimLeft(ansi.Strip(line), " "); !strings.HasPrefix(p, Icon.Collapsed.Glyph) {
		t.Errorf("collapsed line = %q, want it to start with the marker", p)
	}
	view := ansi.Strip(m.dock.view(&ctx{m: &m}, m.layout().dockW, m.dockRows()))
	for _, l := range strings.Split(view, "\n") {
		if got := ansi.StringWidth(l); got > m.dockWidth() {
			t.Errorf("dock line is %d cells, want at most %d: %q", got, m.dockWidth(), l)
		}
	}
}
