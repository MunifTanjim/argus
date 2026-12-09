package tui

import (
	"image/color"
	"math"
	"strings"
	"testing"

	lipgloss "charm.land/lipgloss/v2"

	"github.com/MunifTanjim/argus/internal/session"
)

// luminance is the WCAG relative luminance of c.
func luminance(c color.Color) float64 {
	r, g, b, _ := c.RGBA()
	lin := func(v uint32) float64 {
		s := float64(v>>8) / 255
		if s <= 0.03928 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(r) + 0.7152*lin(g) + 0.0722*lin(b)
}

// contrast is the WCAG contrast ratio of a and b.
func contrast(a, b color.Color) float64 {
	la, lb := luminance(a), luminance(b)
	return (math.Max(la, lb) + 0.05) / (math.Min(la, lb) + 0.05)
}

// lightness is the CIE L* of c, 0 (black) to 100 (white).
func lightness(c color.Color) float64 {
	y := luminance(c)
	if y > 0.008856 {
		return 116*math.Cbrt(y) - 16
	}
	return 903.3 * y
}

// TestCardContrast holds the session card colors to their contrast targets in
// light and dark mode. The terminal background is unknown, so the test
// assumes white in light mode, and black or color 234 in dark mode. Primary
// card text is the terminal's foreground, assumed black or color 252.
//
// The status marks use ANSI colors in light mode, which the terminal palette
// defines, so the test checks them in dark mode only.
func TestCardContrast(t *testing.T) {
	defer initTheme(true)
	type pair struct {
		name   string
		fg, bg color.Color
		min    float64
	}
	for _, dark := range []bool{false, true} {
		initTheme(dark)
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		bgs := []color.Color{lipgloss.Color("#ffffff")}
		termFg := lipgloss.Color("#000000") // primary card text is the terminal's foreground
		if dark {
			bgs = []color.Color{lipgloss.Color("#000000"), lipgloss.Color("234")}
			termFg = lipgloss.Color("252")
		}

		// The card must stand off the terminal, and the selected card must
		// stand off the others.
		for _, bg := range bgs {
			for name, s := range map[string]color.Color{"surface": ColorSurface, "raised surface": ColorSurfaceRaised} {
				if d := math.Abs(lightness(s) - lightness(bg)); d < 4 {
					t.Errorf("%s: %s vs terminal background %v: ΔL* %.1f, want ≥ 4", mode, name, bg, d)
				}
			}
		}
		if d := math.Abs(lightness(ColorSurfaceRaised) - lightness(ColorSurface)); d < 6 {
			t.Errorf("%s: raised surface vs surface: ΔL* %.1f, want ≥ 6", mode, d)
		}

		// Text: primary is body text; dim is the meta line, the time and the
		// idle mark. On the raised surface, dim text gets a lower target: the
		// cursor bar marks the selection, so the surface stays near the base.
		pairs := []pair{
			{"primary text on surface", termFg, ColorSurface, 4.5},
			{"primary text on raised surface", termFg, ColorSurfaceRaised, 4.5},
			{"dim text on surface", ColorTextDim, ColorSurface, 3},
			{"dim text on raised surface", ColorTextDim, ColorSurfaceRaised, 2.4},
			{"quiet title on surface", ColorQuietTitle, ColorSurface, 4.5},
			{"quiet title on raised surface", ColorQuietTitle, ColorSurfaceRaised, 4},
		}
		// The waiting and blocked borders carry the status in the filled style.
		for _, bg := range bgs {
			pairs = append(pairs,
				pair{"waiting border", ColorWaitingBorder, bg, 3},
				pair{"blocked border", ColorBlockedBorder, bg, 3},
			)
		}
		if dark {
			for _, bg := range bgs {
				for name, c := range map[string]color.Color{
					"working": ColorOngoing, "waiting": ColorAccent, "blocked": ColorBlocked,
					"idle": ColorTextDim, "cursor bar": ColorFocus,
				} {
					pairs = append(pairs, pair{name + " stripe", c, bg, 3})
				}
			}
			for name, c := range map[string]color.Color{"working": ColorOngoing, "waiting": ColorAccent, "blocked": ColorBlocked} {
				pairs = append(pairs,
					pair{name + " mark on surface", c, ColorSurface, 3},
					pair{name + " mark on raised surface", c, ColorSurfaceRaised, 3},
				)
			}
		}
		for _, p := range pairs {
			if r := contrast(p.fg, p.bg); r < p.min {
				t.Errorf("%s: %s (%v on %v): %.2f, want ≥ %.1f", mode, p.name, p.fg, p.bg, r, p.min)
			}
		}
	}
}

// inTerminalFg reports whether text appears in s with no foreground color set
// for it: right after a reset or a background-only sequence, or at the start.
func inTerminalFg(s, text string) bool {
	i := strings.Index(s, text)
	if i < 0 {
		return false
	}
	j := strings.LastIndex(s[:i], "\x1b[")
	if j < 0 {
		return true
	}
	seq := s[j+2 : i]
	return !strings.HasPrefix(seq, "3") && !strings.HasPrefix(seq, "9") && !strings.Contains(seq, ";3") && !strings.Contains(seq, ";9")
}

// Primary card text must not use ANSI color 0 in light mode: some light
// themes set color 0 to their background, which hides the text.
func TestCardTextUsesTerminalForeground(t *testing.T) {
	defer initTheme(true)
	initTheme(false)
	for _, st := range []statusStyle{styleStripe, styleDot, styleFilled} {
		m := cardModel(st)
		s := bodySession()
		s.Status = session.StatusAwaitingInput
		for _, sel := range []bool{false, true} {
			card := m.sessionCard(s, sel, 60, false, false)
			if strings.Contains(card, "\x1b[30m") || strings.Contains(card, "\x1b[30;") || strings.Contains(card, ";30m") {
				t.Errorf("%s selected=%v: the card uses ANSI color 0: %q", st, sel, card)
			}
		}
	}
	m := cardModel(styleStripe)
	if card := m.sessionCard(blockedPerm(), false, 60, false, false); strings.Contains(card, "\x1b[30m") || strings.Contains(card, ";30m") {
		t.Errorf("blocked card uses ANSI color 0: %q", card)
	}
}
