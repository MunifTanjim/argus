package tui

import (
	"image/color"
	"strings"
	"testing"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/session"
)

func cardModel(s statusStyle) model {
	m := homeTestModel()
	m.appearance = appearance{statusStyle: s}
	return m
}

func TestStatusCardEdges(t *testing.T) {
	bar := func(s string, n int) string { return strings.Repeat(s, n) }
	tests := []struct {
		name  string
		style statusStyle
		want  []string
	}{
		{"stripe", styleStripe, []string{"▗" + bar("▄", 11), "▐ a" + bar(" ", 9), "▐ b" + bar(" ", 9), "▝" + bar("▀", 11)}},
		{"dot", styleDot, []string{bar("▄", 12), "  a" + bar(" ", 9), "  b" + bar(" ", 9), bar("▀", 12)}},
		{"filled", styleFilled, []string{"┌" + bar("─", 10) + "┐", "│ a" + bar(" ", 8) + "│", "│ b" + bar(" ", 8) + "│", "└" + bar("─", 10) + "┘"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := cardModel(tc.style)
			f := cardFrame{mark: ColorAccent, border: ColorBorder}
			rows := strings.Split(m.statusCard(f, []string{"a", "b"}, 12), "\n")
			if len(rows) != len(tc.want) {
				t.Fatalf("rows = %d, want %d", len(rows), len(tc.want))
			}
			for i, r := range rows {
				got := ansi.Strip(r)
				if got != tc.want[i] {
					t.Errorf("row %d = %q, want %q", i, got, tc.want[i])
				}
				if w := lipgloss.Width(r); w != 12 {
					t.Errorf("row %d width = %d, want 12", i, w)
				}
			}
		})
	}
}

func bgPainted(s string, c color.Color, n int) bool {
	return strings.Contains(s, lipgloss.NewStyle().Background(c).Render(strings.Repeat(" ", n)))
}

func TestStatusCardSurface(t *testing.T) {
	m := cardModel(styleStripe)
	f := cardFrame{mark: ColorAccent}
	styled := lipgloss.NewStyle().Foreground(ColorError).Render("ab")
	rows := strings.Split(m.statusCard(f, []string{styled}, 12), "\n")
	if !bgPainted(rows[1], ColorSurface, 8) {
		t.Errorf("padding lacks the surface background: %q", rows[1])
	}
	f.selected = true
	rows = strings.Split(m.statusCard(f, []string{"a"}, 12), "\n")
	if !bgPainted(rows[1], ColorSurfaceRaised, 9) {
		t.Errorf("selected padding lacks the raised surface: %q", rows[1])
	}
}

// The selection raises the surface and widens the stripe to the full cell; the
// stripe keeps its color, so the status stays readable on the cursor's card.
func TestStatusCardSelection(t *testing.T) {
	m := cardModel(styleStripe)
	f := cardFrame{mark: ColorAccent, selected: true}
	out := m.statusCard(f, []string{"a"}, 12)
	if !painted(out, "▄", ColorAccent) || !painted(out, "█", ColorAccent) || !painted(out, "▀", ColorAccent) {
		t.Error("selected: the stripe should fill col0 in the mark color")
	}
	if !hasBg(out, ColorSurfaceRaised) {
		t.Error("selected: the surface should be raised")
	}
	m = cardModel(styleFilled)
	f = cardFrame{mark: ColorAccent, border: ColorBorder, selected: true}
	if out := m.statusCard(f, []string{"a"}, 12); !paintedOn(out, "┌", ColorFocus, ColorSurfaceRaised) || !paintedOn(out, "│", ColorFocus, ColorSurfaceRaised) || !paintedOn(out, "┐", ColorFocus, ColorSurfaceRaised) || !paintedOn(out, "┘", ColorFocus, ColorSurfaceRaised) {
		t.Error("filled selected: the whole border should take the cursor color")
	}
}

// While the main pane does not have focus, or a popup takes it, the selected
// card's whole stripe takes the dim cursor color.
func TestStatusCardStripeDimsWithoutFocus(t *testing.T) {
	f := cardFrame{mark: ColorAccent, selected: true}
	dim := ColorTextDim
	focused := cardModel(styleStripe).statusCard(f, []string{"a"}, 12)
	if !painted(focused, "█", ColorAccent) || painted(focused, "█", dim) {
		t.Error("focused: the stripe should take the full mark color")
	}
	popup := cardModel(styleStripe)
	popup.popups = append(popup.popups, nil)
	for name, m := range map[string]model{"sidebar": withFocus(cardModel(styleStripe), leftSidebar), "popup": popup} {
		blurred := m.statusCard(f, []string{"a"}, 12)
		if !painted(blurred, "█", dim) || !painted(blurred, "▄", dim) || !painted(blurred, "▀", dim) || painted(blurred, "█", ColorAccent) {
			t.Errorf("%s: the whole stripe should take the dim color", name)
		}
	}
}

func TestStatusCardTruncates(t *testing.T) {
	for _, s := range []statusStyle{styleStripe, styleFilled} {
		m := cardModel(s)
		f := cardFrame{mark: ColorAccent, border: ColorBorder}
		long := lipgloss.NewStyle().Foreground(ColorError).Render(strings.Repeat("x", 40))
		rows := strings.Split(m.statusCard(f, []string{long}, 12), "\n")
		for i, r := range rows {
			if w := lipgloss.Width(r); w != 12 {
				t.Errorf("%s row %d width = %d", s, i, w)
			}
		}
		if got := strings.Count(ansi.Strip(rows[1]), "x"); got != m.cardInnerWidth(12) {
			t.Errorf("%s: kept %d x, want %d", s, got, m.cardInnerWidth(12))
		}
	}
}

func TestStatusCardWideRunesAndEmpty(t *testing.T) {
	for _, s := range []statusStyle{styleStripe, styleDot, styleFilled} {
		m := cardModel(s)
		f := cardFrame{mark: ColorAccent, border: ColorBorder}
		for _, body := range [][]string{{"日本語日本語日本語日本語", "a😀b😀c😀d😀e😀f"}, {}} {
			rows := strings.Split(m.statusCard(f, body, 12), "\n")
			if len(rows) != len(body)+2 {
				t.Errorf("%s: rows = %d for %d body lines", s, len(rows), len(body))
			}
			for i, r := range rows {
				if w := lipgloss.Width(r); w != 12 {
					t.Errorf("%s row %d width = %d", s, i, w)
				}
			}
		}
	}
}

func TestStatusCardNarrow(t *testing.T) {
	for _, s := range []statusStyle{styleStripe, styleDot, styleFilled} {
		m := cardModel(s)
		f := cardFrame{mark: ColorAccent, border: ColorBorder}
		for w := 1; w <= 6; w++ {
			for i, row := range strings.Split(m.statusCard(f, []string{"abc", "d"}, w), "\n") {
				if got := lipgloss.Width(row); got != w {
					t.Errorf("%s cardW %d row %d width = %d", s, w, i, got)
				}
			}
		}
	}
}

func TestStatusCardFilledSurface(t *testing.T) {
	m := cardModel(styleFilled)
	f := cardFrame{mark: ColorAccent, border: ColorBorder}
	rows := strings.Split(m.statusCard(f, []string{"a"}, 12), "\n")
	if !bgPainted(rows[1], ColorSurface, 8) {
		t.Errorf("filled padding lacks the surface: %q", rows[1])
	}
	for i, glyph := range []string{"┌", "│", "└"} {
		if !paintedOn(rows[i], glyph, ColorBorder, ColorSurface) {
			t.Errorf("filled border %s should be on the surface: %q", glyph, rows[i])
		}
	}
	f.selected = true
	rows = strings.Split(m.statusCard(f, []string{"a"}, 12), "\n")
	if !bgPainted(rows[1], ColorSurfaceRaised, 8) {
		t.Errorf("selected filled card should use the raised surface: %q", rows[1])
	}
	f = cardFrame{mark: ColorAccent, border: ColorBorder, selected: true}
	m = withFocus(m, leftSidebar)
	if out := m.statusCard(f, []string{"a"}, 12); paintedOn(out, "┌", ColorFocus, ColorSurfaceRaised) || !paintedOn(out, "┌", ColorTextDim, ColorSurfaceRaised) || !paintedOn(out, "┐", ColorTextDim, ColorSurfaceRaised) {
		t.Error("selected, unfocused filled card should have the dim border")
	}
}

func TestStatusCardDotSelected(t *testing.T) {
	m := cardModel(styleDot)
	f := cardFrame{mark: ColorAccent, selected: true}
	rows := strings.Split(m.statusCard(f, []string{"a"}, 12), "\n")
	if !strings.HasPrefix(rows[1], lipgloss.NewStyle().Foreground(ColorFocus).Background(ColorSurfaceRaised).Render("▌")) {
		t.Errorf("dot col0 should be the cursor bar on the raised surface: %q", rows[1])
	}
	f.selected = false
	rows = strings.Split(m.statusCard(f, []string{"a"}, 12), "\n")
	if strings.Contains(rows[1], "▌") {
		t.Errorf("an unselected dot card has no cursor bar: %q", rows[1])
	}
}

func TestStatusCardBackgroundSurvivesSpans(t *testing.T) {
	for _, reset := range []string{"\x1b[m", "\x1b[0m", "\x1b[0;31m"} {
		m := cardModel(styleStripe)
		f := cardFrame{mark: ColorAccent}
		line := "\x1b[31mred" + reset + "tail"
		row := strings.Split(m.statusCard(f, []string{line}, 20), "\n")[1]
		if !strings.Contains(row, reset+bgPrefix(ColorSurface)+"tail") {
			t.Errorf("background not restored after %q: %q", reset, row)
		}
	}
}

func TestCardGap(t *testing.T) {
	for _, s := range []statusStyle{styleStripe, styleDot, styleFilled} {
		if got := cardModel(s).cardGap(); got != (s == styleFilled) {
			t.Errorf("%s: cardGap = %v", s, got)
		}
	}
}

// Waiting and blocked filled cards use the plain surface; their border
// carries the status, and the selection raises the surface as for any card.
func TestFilledWaitingBlockedCards(t *testing.T) {
	m := cardModel(styleFilled)
	waiting := session.Session{
		ID: "s1", Status: session.StatusAwaitingInput,
		Interaction: &session.Interaction{Kind: session.InteractionIdle, Message: "waiting"},
	}
	for name, c := range map[string]struct {
		s      session.Session
		border color.Color
	}{
		"waiting": {waiting, ColorWaitingBorder},
		"blocked": {blockedPerm(), ColorBlockedBorder},
	} {
		card := m.sessionCard(c.s, false, 50, false, false)
		if !hasBg(card, ColorSurface) || !strings.Contains(card, fgParams(c.border)) {
			t.Errorf("%s: want the card surface and the status border: %q", name, card)
		}
		if sel := m.sessionCard(c.s, true, 50, false, false); !hasBg(sel, ColorSurfaceRaised) {
			t.Errorf("%s: the selected card is not raised: %q", name, sel)
		}
	}
}

func TestStatusCardFilledBorderHasNoSurface(t *testing.T) {
	m := cardModel(styleFilled)
	f := cardFrame{mark: ColorAccent, border: ColorBorder}
	row := strings.Split(m.statusCard(f, []string{"a"}, 12), "\n")[1]
	bg := bgPrefix(ColorSurface)
	if strings.HasPrefix(row, bg) || strings.Contains(row, bg+lipgloss.NewStyle().Foreground(ColorBorder).Render("│")) {
		t.Errorf("side border carries the surface background: %q", row)
	}
	if !bgPainted(row, ColorSurface, 8) {
		t.Errorf("inside of the border lacks the surface: %q", row)
	}
}

// The stripe runs through the edge rows, so it spans the card's whole height,
// and one cell of padding keeps the text off the stripe.
func TestStatusCardStripeSpansHeightAndPads(t *testing.T) {
	m := cardModel(styleStripe)
	f := cardFrame{mark: ColorAccent}
	rows := strings.Split(m.statusCard(f, []string{"a"}, 12), "\n")
	if !painted(rows[0], "▗", ColorAccent) || !painted(rows[2], "▝", ColorAccent) {
		t.Errorf("the stripe does not reach the edge rows: %q", rows)
	}
	// col0 holds the terminal background and the stripe only, so no cell
	// needs a third color.
	for i, r := range rows {
		if strings.HasPrefix(r, bgPrefix(ColorSurface)) {
			t.Errorf("row %d: col0 carries the surface: %q", i, r)
		}
	}
	if got := ansi.Strip(rows[1]); !strings.HasPrefix(got, "▐ a") {
		t.Errorf("row 1 = %q, want one cell between the stripe and the text", got)
	}
	f.selected = true
	rows = strings.Split(m.statusCard(f, []string{"a"}, 12), "\n")
	if !painted(rows[0], "▄", ColorAccent) || !painted(rows[2], "▀", ColorAccent) {
		t.Error("the selected card's stripe does not reach the edge rows")
	}
}
