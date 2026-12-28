package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestBlurDrawsPanesUnfocused(t *testing.T) {
	defer setTestTheme()
	m := testModel()
	m.focused = mainPane
	if !m.mainFocused() {
		t.Fatal("main pane does not draw as focused before the blur")
	}
	before := m.frame()

	m, _ = upd(m, tea.BlurMsg{})
	if m.focused != mainPane {
		t.Errorf("focused = %v after the blur, want mainPane: keys must stay with the pane", m.focused)
	}
	if m.lit(mainPane) {
		t.Error("main pane draws as focused while the terminal is blurred")
	}
	if got, want := m.tabLine([]string{"a", "b"}, 0), tabLine([]string{"a", "b"}, 0, false); got != want {
		t.Errorf("active tab = %q, want the unfocused style %q", got, want)
	}
	if got, want := m.brandName(), StylePrimaryBold.Render("Argus"); got != want {
		t.Errorf("brand name = %q, want %q", got, want)
	}
	assertOnlyColorsChanged(t, before, m.frame())

	m, _ = upd(m, tea.FocusMsg{})
	if !m.mainFocused() {
		t.Error("main pane does not draw as focused after the focus comes back")
	}
	if m.frame() != before {
		t.Error("the frame after the focus comes back differs from the frame before the blur")
	}
}

func TestBlurDimsSidebarCursor(t *testing.T) {
	defer setTestTheme()
	m := projectsTestModel()
	if !m.lit(leftSidebar) {
		t.Fatal("left sidebar does not draw as focused before the blur")
	}
	before := m.frame()
	m, _ = upd(m, tea.BlurMsg{})
	if m.focused != leftSidebar {
		t.Errorf("focused = %v after the blur, want leftSidebar: keys must stay with the sidebar", m.focused)
	}
	if m.lit(leftSidebar) {
		t.Error("left sidebar draws as focused while the terminal is blurred")
	}
	assertOnlyColorsChanged(t, before, m.frame())
}

// assertOnlyColorsChanged fails unless after has the text of before in
// different colors.
func assertOnlyColorsChanged(t *testing.T, before, after string) {
	t.Helper()
	if after == before {
		t.Error("the frame did not change on blur")
	}
	if ansi.Strip(after) != ansi.Strip(before) {
		t.Error("the blur changed the frame text, want only colors to change")
	}
}
