package tui

import (
	"image/color"
	"math"
	"sort"
	"testing"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

// hueDiff is the distance between two HSL hues in degrees.
func hueDiff(a, b float64) float64 {
	d := math.Abs(a - b)
	return math.Min(d, 360-d)
}

func hueOf(c color.Color) float64 {
	h, _, _ := rgbToHSL(c)
	return h
}

func fixtureNames() []string {
	names := make([]string, 0, len(fixturePalettes))
	for n := range fixturePalettes {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func TestMixColor(t *testing.T) {
	black, white := lipgloss.Color("#000000"), lipgloss.Color("#ffffff")
	r, g, b := channels(mixColor(black, white, 0.5))
	for _, v := range []float64{r, g, b} {
		if v < 0x7f || v > 0x81 {
			t.Errorf("mixColor(black, white, 0.5) = %.0f,%.0f,%.0f, want 128,128,128 (±1)", r, g, b)
			break
		}
	}
	if r, g, b := channels(mixColor(black, white, 0)); r != 0 || g != 0 || b != 0 {
		t.Errorf("k=0: got %.0f,%.0f,%.0f, want 0,0,0", r, g, b)
	}
	if r, g, b := channels(mixColor(black, white, 1)); r != 0xff || g != 0xff || b != 0xff {
		t.Errorf("k=1: got %.0f,%.0f,%.0f, want 255,255,255", r, g, b)
	}
}

func TestDarkenToMark(t *testing.T) {
	c := lipgloss.Color("#fabd2f")
	canvas, surface := lipgloss.Color("#f9f5d7"), lipgloss.Color("#fbf1c7")
	d := toMark(false, c, canvas, surface, 3)
	if r := contrastRatio(d, canvas); r < 3 {
		t.Errorf("on canvas: %.2f, want ≥ 3", r)
	}
	if r := contrastRatio(d, surface); r < 3 {
		t.Errorf("on surface: %.2f, want ≥ 3", r)
	}
	if dh := hueDiff(hueOf(d), hueOf(c)); dh > 1 {
		t.Errorf("hue moved %.1f°, want ≤ 1°", dh)
	}
}

func TestDeriveTokensModes(t *testing.T) {
	full := fixture("gruvbox")
	if m := deriveTokens(full, colorprofile.TrueColor).mode; m != themeFull {
		t.Errorf("complete palette, TrueColor: mode %v, want themeFull", m)
	}
	if m := deriveTokens(full, colorprofile.ANSI256).mode; m != themeFull {
		t.Errorf("complete palette, ANSI256: mode %v, want themeFull", m)
	}
	noYellow := fixture("gruvbox")
	noYellow.ansi[3] = nil
	if m := deriveTokens(noYellow, colorprofile.TrueColor).mode; m != themeMiddle {
		t.Errorf("missing ANSI 3: mode %v, want themeMiddle", m)
	}
	noBg := fixture("gruvbox")
	noBg.bg = nil
	if m := deriveTokens(noBg, colorprofile.TrueColor).mode; m != themeFallback {
		t.Errorf("missing background: mode %v, want themeFallback", m)
	}
	if m := deriveTokens(full, colorprofile.ANSI).mode; m != themeFallback {
		t.Errorf("complete palette, ANSI profile: mode %v, want themeFallback", m)
	}
}

func TestDeriveTokensContrastRule(t *testing.T) {
	for _, name := range fixtureNames() {
		p := fixture(name)
		tk := deriveTokens(p, colorprofile.TrueColor)
		if tk.mode != themeFull {
			t.Fatalf("%s: mode %v, want themeFull", name, tk.mode)
		}
		c := contrastRatio(p.fg, p.bg)
		limit := func(target float64) float64 { return math.Min(target, 0.9*c) }
		scale := math.Min(1, 0.9*c/4.5)

		if tk.text != p.fg {
			t.Errorf("%s: text %v, want the foreground %v", name, tk.text, p.fg)
		}
		type pair struct {
			name   string
			fg, bg color.Color
			min    float64
		}
		pairs := []pair{
			{"text on raised surface", tk.text, tk.surfaceRaised, 0.7 * c},
			{"dim text on surface", tk.textDim, tk.surface, limit(3)},
			// The quiet title is a mix of text and dim text, so it cannot read
			// better than the text itself.
			{"quiet title on surface", tk.quietTitle, tk.surface, math.Min(limit(4.5), contrastRatio(tk.text, tk.surface))},
			{"quiet title on raised surface", tk.quietTitle, tk.surfaceRaised, math.Min(limit(4), contrastRatio(tk.text, tk.surfaceRaised))},
		}
		for _, s := range []struct {
			name string
			c    color.Color
		}{{"working", tk.working}, {"waiting", tk.waiting}, {"blocked", tk.blocked}, {"accent", tk.accent}} {
			pairs = append(pairs,
				pair{s.name + " on canvas", s.c, tk.canvas, limit(3)},
				pair{s.name + " on surface", s.c, tk.surface, limit(3)},
				pair{s.name + " on raised surface", s.c, tk.surfaceRaised, limit(3)},
			)
		}
		// Inline code spans sit on the raised surface.
		pairs = append(pairs, pair{"inline code on raised surface", tk.inlineCode, tk.surfaceRaised,
			math.Min(limit(4.5), contrastRatio(tk.text, tk.surfaceRaised))})
		// The borders carry the status in the filled card style.
		pairs = append(pairs,
			pair{"waiting border on canvas", tk.waitingBorder, tk.canvas, limit(3)},
			pair{"blocked border on canvas", tk.blockedBorder, tk.canvas, limit(3)},
		)
		for _, pr := range pairs {
			if r := contrastRatio(pr.fg, pr.bg); r < pr.min {
				t.Errorf("%s: %s: %.2f, want ≥ %.2f", name, pr.name, r, pr.min)
			}
		}
		if d := math.Abs(lstar(tk.surface) - lstar(p.bg)); d < 4*scale {
			t.Errorf("%s: surface vs background: ΔL* %.1f, want ≥ %.1f", name, d, 4*scale)
		}
		if d := math.Abs(lstar(tk.surfaceRaised) - lstar(tk.surface)); d < 6*scale {
			t.Errorf("%s: raised surface vs surface: ΔL* %.1f, want ≥ %.1f", name, d, 6*scale)
		}
	}
}

// A border that reaches its target before the cap stays a mix of the canvas
// and the hue, at least mixBorder of the way to the hue; one that does not is
// the mark.
func TestDeriveTokensBordersMixTowardHue(t *testing.T) {
	for _, name := range fixtureNames() {
		p := fixture(name)
		tk := deriveTokens(p, colorprofile.TrueColor)
		for _, b := range []struct {
			name              string
			border, hue, mark color.Color
		}{
			{"waiting", tk.waitingBorder, tk.blue, tk.waiting},
			{"blocked", tk.blockedBorder, tk.yellow, tk.blocked},
		} {
			if sameColor(b.border, b.mark) {
				continue
			}
			start := mixColor(tk.canvas, b.hue, mixBorder)
			if contrastRatio(b.border, tk.canvas) < contrastRatio(start, tk.canvas) {
				t.Errorf("%s: %s border %v reads worse on the canvas than the %.0f%% mix %v", name, b.name, b.border, mixBorder*100, start)
			}
		}
	}
}

func TestDeriveTokensSurfacesMoveTowardForeground(t *testing.T) {
	for _, name := range fixtureNames() {
		p := fixture(name)
		tk := deriveTokens(p, colorprofile.TrueColor)
		lo, hi := lstar(p.bg), lstar(p.fg)
		if lo > hi {
			lo, hi = hi, lo
		}
		for field, c := range map[string]color.Color{"surface": tk.surface, "raised surface": tk.surfaceRaised} {
			if l := lstar(c); l <= lo || l >= hi {
				t.Errorf("%s: %s L* %.1f, want between %.1f and %.1f", name, field, l, lo, hi)
			}
		}
	}
}

func TestDeriveTokensAccentAndWaiting(t *testing.T) {
	for _, name := range fixtureNames() {
		p := fixture(name)
		tk := deriveTokens(p, colorprofile.TrueColor)
		matches := func(c color.Color, normal, bright int) bool {
			h := hueOf(c)
			return hueDiff(h, hueOf(p.ansi[normal])) <= 2 || hueDiff(h, hueOf(p.ansi[bright])) <= 2
		}
		if !matches(tk.accent, 6, 14) {
			t.Errorf("%s: accent %v (hue %.0f°) does not come from ANSI 6 or 14", name, tk.accent, hueOf(tk.accent))
		}
		if !matches(tk.waiting, 4, 12) {
			t.Errorf("%s: waiting %v (hue %.0f°) does not come from ANSI 4 or 12", name, tk.waiting, hueOf(tk.waiting))
		}
	}
}

func TestDeriveTokensMiddleUsesANSIHues(t *testing.T) {
	p := fixture("gruvbox")
	p.ansi[3] = nil
	tk := deriveTokens(p, colorprofile.TrueColor)
	if tk.mode != themeMiddle {
		t.Fatalf("mode %v, want themeMiddle", tk.mode)
	}
	for _, c := range []struct {
		name string
		got  color.Color
		want ansi.BasicColor
	}{
		{"red", tk.red, 1}, {"green", tk.green, 2}, {"yellow", tk.yellow, 3},
		{"blue", tk.blue, 4}, {"purple", tk.purple, 5}, {"aqua", tk.aqua, 6},
		{"accent", tk.accent, 6}, {"waiting", tk.waiting, 4},
		{"working", tk.working, 2}, {"blocked", tk.blocked, 3},
	} {
		if c.got != c.want {
			t.Errorf("%s: %#v, want ansi.BasicColor(%d)", c.name, c.got, c.want)
		}
	}
	if _, ok := tk.orange.(ansi.BasicColor); !ok {
		t.Errorf("orange: %#v, want an ansi.BasicColor", tk.orange)
	}
	if tk.inlineCode != tk.syntax.str {
		t.Errorf("inline code %#v, want the string color %#v", tk.inlineCode, tk.syntax.str)
	}
	if want := deriveTokens(fixture("gruvbox"), colorprofile.TrueColor).surface; tk.surface != want {
		t.Errorf("surface %v, want %v, derived from fg and bg as in full mode", tk.surface, want)
	}
}

func TestDeriveTokensFallback(t *testing.T) {
	noBg := fixture("gruvbox")
	noBg.bg = nil
	noFg := fixture("gruvbox")
	noFg.fg = nil
	for _, tk := range []themeTokens{
		deriveTokens(noBg, colorprofile.TrueColor),
		deriveTokens(noFg, colorprofile.TrueColor),
		deriveTokens(fixture("gruvbox"), colorprofile.ANSI),
	} {
		if tk.mode != themeFallback {
			t.Fatalf("mode %v, want themeFallback", tk.mode)
		}
		for name, c := range map[string]color.Color{"text": tk.text, "surface": tk.surface, "surfaceRaised": tk.surfaceRaised} {
			if c != (lipgloss.NoColor{}) {
				t.Errorf("%s: %#v, want lipgloss.NoColor{}", name, c)
			}
		}
		for i, c := range []color.Color{tk.red, tk.green, tk.yellow, tk.blue, tk.purple, tk.aqua} {
			if want := ansi.BasicColor(i + 1); c != want {
				t.Errorf("hue %d: %#v, want ansi.BasicColor(%d)", i+1, c, want)
			}
		}
	}
}

func TestDeriveTokensLowContrast(t *testing.T) {
	same := fixture("gruvbox")
	same.fg = same.bg
	if m := deriveTokens(same, colorprofile.TrueColor).mode; m != themeFallback {
		t.Errorf("fg == bg: mode %v, want themeFallback", m)
	}

	low := fixture("gruvbox")
	low.fg, low.bg = lipgloss.Color("#2e2e2e"), lipgloss.Color("#000000")
	if c := contrastRatio(low.fg, low.bg); c < minThemeContrast || c > 1.6 {
		t.Fatalf("fixture contrast %.2f, want just above %.1f", c, minThemeContrast)
	}
	tk := deriveTokens(low, colorprofile.TrueColor)
	if tk.mode != themeFull {
		t.Fatalf("mode %v, want themeFull", tk.mode)
	}
	lo, hi := lstar(low.bg), lstar(low.fg)
	for field, c := range map[string]color.Color{"surface": tk.surface, "raised surface": tk.surfaceRaised} {
		if l := lstar(c); l <= lo || l >= hi {
			t.Errorf("%s L* %.1f, want between %.1f and %.1f", field, l, lo, hi)
		}
	}
}

// A dark palette whose blue misses 3:1 on the surface in both the normal and
// the bright slot gets a lighter waiting mark of the same hue.
func TestDeriveTokensLightensDarkMarks(t *testing.T) {
	p := fixture("gruvbox")
	p.ansi[4], p.ansi[12] = lipgloss.Color("#202048"), lipgloss.Color("#26264f")
	tk := deriveTokens(p, colorprofile.TrueColor)
	for _, src := range []color.Color{p.ansi[4], p.ansi[12]} {
		if r := contrastRatio(src, tk.surface); r >= 3 {
			t.Fatalf("source blue %v reaches %.2f on the surface, want < 3", src, r)
		}
	}
	target := math.Min(3, 0.9*contrastRatio(p.fg, p.bg))
	for name, bg := range map[string]color.Color{"canvas": tk.canvas, "surface": tk.surface} {
		if r := contrastRatio(tk.waiting, bg); r < target {
			t.Errorf("waiting on %s: %.2f, want ≥ %.2f", name, r, target)
		}
	}
	if dh := hueDiff(hueOf(tk.waiting), hueOf(p.ansi[4])); dh > 2 {
		t.Errorf("waiting hue moved %.1f°, want ≤ 2°", dh)
	}
}

// Each hue takes the ANSI slot with more contrast on the canvas, so Gruvbox
// gets its bright hues, as in the app, and Catppuccin Latte its normal ones.
func TestHueTakesSlotWithMoreContrast(t *testing.T) {
	for _, tc := range []struct {
		name   string
		bright bool
	}{
		{"gruvbox", true},
		{"gruvbox-light", true},
		{"catppuccin-latte", false},
	} {
		p := fixture(tc.name)
		tok := deriveTokens(p, colorprofile.TrueColor)
		hues := []color.Color{tok.red, tok.green, tok.yellow, tok.blue, tok.purple, tok.aqua}
		for i, got := range hues {
			slot := i + 1
			if tc.bright {
				slot += 8
			}
			if want := p.ansi[slot]; !sameColor(got, want) {
				t.Errorf("%s: hue %d = %v, want ANSI %d %v", tc.name, i+1, got, slot, want)
			}
		}
	}
}
