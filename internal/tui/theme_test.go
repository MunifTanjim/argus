package tui

import (
	"image/color"
	"testing"

	"github.com/charmbracelet/colorprofile"
)

// In the full theme the accent is reserved for focus, so no content color may
// equal it. The middle theme and the fallback have only the terminal's named
// colors, so they may share it. Regression: Task (and Subagent via it) used
// to be the exact accent.
func TestFocusAccentIsReserved(t *testing.T) {
	defer setTestTheme()
	for _, name := range fixtureNames() {
		initTheme(deriveTokens(fixture(name), colorprofile.TrueColor))
		for n, c := range map[string]color.Color{
			"ColorToolTask": ColorToolTask, "ColorToolWeb": ColorToolWeb,
			"ColorGroupTool": ColorGroupTool, "ColorTeamCyan": ColorTeamCyan,
		} {
			if sameColor(c, ColorAccent) {
				t.Errorf("%s: %s %v equals ColorAccent (reserved for focus)", name, n, c)
			}
		}
	}
}

// In the full theme, Task and Read tool icons differ.
func TestToolTaskDiffersFromToolRead(t *testing.T) {
	defer setTestTheme()
	for _, name := range fixtureNames() {
		initTheme(deriveTokens(fixture(name), colorprofile.TrueColor))
		if sameColor(ColorToolTask, ColorToolRead) {
			t.Errorf("%s: ColorToolTask equals ColorToolRead %v", name, ColorToolRead)
		}
	}
}

// ColorFocus must differ from the card status signals it competes with:
// the waiting blue and the working/ongoing green.
func TestFocusColorIsDistinct(t *testing.T) {
	if ColorFocus == ColorWaiting {
		t.Error("ColorFocus must differ from ColorWaiting (awaiting-input)")
	}
	if ColorFocus == ColorOngoing {
		t.Error("ColorFocus must differ from ColorOngoing (working)")
	}
}
