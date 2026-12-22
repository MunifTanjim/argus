package tui

import (
	"image/color"
	"strings"
	"testing"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/MunifTanjim/argus/internal/session"
)

// painted reports whether s draws glyph in color c.
func painted(s, glyph string, c color.Color) bool {
	return strings.Contains(s, lipgloss.NewStyle().Foreground(c).Render(glyph))
}

// paintedOn reports whether s draws glyph in color c on background bg.
func paintedOn(s, glyph string, c, bg color.Color) bool {
	return strings.Contains(s, lipgloss.NewStyle().Foreground(c).Background(bg).Render(glyph))
}

// cursorBorder reports whether s draws the filled style's card border in the
// cursor color c.
func cursorBorder(s string, c color.Color) bool {
	return paintedOn(s, "┌", c, ColorSurface) || paintedOn(s, "┌", c, ColorSurfaceRaised)
}

func TestTranscriptCursorDimsWithoutFocus(t *testing.T) {
	bar := func(st lipgloss.Style) string { return st.Background(ColorSurfaceRaised).Render(GlyphAccentBarFocused) }
	bright, dim := bar(lipgloss.NewStyle().Foreground(ColorFocus)), bar(StyleDim)
	m := sessionModel(nil)
	if out := paneView(m); !strings.Contains(out, bright) {
		t.Fatal("the focused transcript's cursor should be bright")
	}
	for _, k := range []container{leftSidebar, rightSidebar, sessionDock} {
		out := paneView(withFocus(m, k))
		if strings.Contains(out, bright) || !strings.Contains(out, dim) {
			t.Errorf("focus on %v: the transcript's cursor should be dim", k)
		}
	}
}

// With transcript.cursor_background set to none, the cursor row keeps the bar
// but takes no raised fill. The first render caches the raised rows, so the
// second render also checks that the new theme reaches the cache.
func TestTranscriptCursorBackgroundNone(t *testing.T) {
	defer setTestTheme()
	raisedBar := lipgloss.NewStyle().Foreground(ColorFocus).Background(ColorSurfaceRaised).Render(GlyphAccentBarFocused)
	plainBar := lipgloss.NewStyle().Foreground(ColorFocus).Render(GlyphAccentBarFocused)
	m := sessionModel(nil)
	if out := paneView(m); !strings.Contains(out, raisedBar) || !hasBg(out, ColorSurfaceRaised) {
		t.Fatal("by default, the cursor row should be raised")
	}
	useUserThemes(t, "- id: _all\n  overrides:\n    transcript:\n      cursor_background: none\n")
	m.profile = colorprofile.TrueColor // setTestTheme's profile
	m.applyPalette(fixture("xterm-dark"))
	out := paneView(m)
	if strings.Contains(out, raisedBar) || hasBg(out, ColorSurfaceRaised) {
		t.Error("with none, the cursor row should not be raised")
	}
	if !strings.Contains(out, plainBar) {
		t.Error("with none, the cursor row should keep the bar")
	}
}

func TestSessionCardSelectionKeepsStatusStripe(t *testing.T) {
	m := homeTestModel()
	s := session.Session{ID: "s1", Status: session.StatusIdle}
	card := m.sessionCard(s, true, 40, false, false)
	if !painted(card, "▄", ColorTextDim) || !painted(card, "█", ColorTextDim) || !hasBg(card, ColorSurfaceRaised) {
		t.Fatal("a selected card should be raised, with a full-width status stripe")
	}
	if card := m.sessionCard(s, false, 40, false, false); hasBg(card, ColorSurfaceRaised) {
		t.Fatal("an unselected card is not raised")
	}
}

func TestHomeCardSelectionFollowsFocus(t *testing.T) {
	m := homeTestModel()
	m.width = 160
	// The stripe style marks the cursor with a full-width stripe, not a
	// focus color, so the filled style shows the focus.
	m.appearance = appearance{statusStyle: styleFilled}
	main := func(m model) string { return m.mainColumn(&ctx{m: &m}, m.layout()) }
	for k, border := range map[container]color.Color{mainPane: ColorFocus, leftSidebar: ColorTextDim} {
		out := main(withFocus(m, k))
		if !cursorBorder(out, border) || !hasBg(out, ColorSurfaceRaised) {
			t.Fatalf("focus on %v: the selected card should be raised, with the border in %v", k, border)
		}
		if k != mainPane && cursorBorder(out, ColorFocus) {
			t.Fatalf("focus on %v: the border should not be bright", k)
		}
	}
}

func TestMainFocusIsLostToAPopup(t *testing.T) {
	m := sessionModel(nil)
	if !m.mainFocused() {
		t.Fatal("the main pane should hold focus")
	}
	m.popups = append(m.popups, nil)
	if m.mainFocused() {
		t.Fatal("an open popup takes focus from the main pane")
	}
}
