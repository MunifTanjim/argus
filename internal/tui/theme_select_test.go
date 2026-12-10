package tui

import (
	"testing"

	"github.com/charmbracelet/colorprofile"

	"github.com/MunifTanjim/argus/internal/palette"
)

func userGruvbox() termPalette {
	return pal("#ebdbb2", "#1d2021", [16]string{
		"#3c3836", "#cc241d", "#98971a", "#d79921", "#458588", "#b16286", "#689d6a", "#fbf1c7",
		"#7c6f64", "#fb4934", "#b8bb26", "#fabd2f", "#83a598", "#d3869b", "#8ec07c", "#f9f5d7",
	})
}

func TestMatchUserGhosttyGruvbox(t *testing.T) {
	p, ok := matchCurated(userGruvbox())
	if !ok || p.ID != "gruvbox" || !p.Dark {
		t.Fatalf("match = %v %v, want gruvbox dark", p.ID, ok)
	}
	tk := themeFor(userGruvbox(), colorprofile.TrueColor, choiceAuto)
	if got := hexOf(tk.surface); got != "#282828" {
		t.Errorf("surface %s, want #282828", got)
	}
}

func TestMatchToleratesRounding(t *testing.T) {
	q := pal("#ecdbb2", "#1e2021", [16]string{})
	p, ok := matchCurated(q)
	if !ok || p.ID != "gruvbox" || !p.Dark {
		t.Fatalf("match = %v %v, want gruvbox dark", p.ID, ok)
	}
}

func TestNoMatchWhenFgDiffers(t *testing.T) {
	q := userGruvbox()
	q.fg = pal("#ffffff", "#000000", [16]string{}).fg
	if p, ok := matchCurated(q); ok {
		t.Fatalf("matched %s", p.ID)
	}
	tk := themeFor(q, colorprofile.TrueColor, choiceAuto)
	want := deriveTokens(q, colorprofile.TrueColor)
	if hexOf(tk.surface) != hexOf(want.surface) {
		t.Errorf("surface %s, want derived %s", hexOf(tk.surface), hexOf(want.surface))
	}
}

func TestNoMatchForGruvboxMedium(t *testing.T) {
	q := pal("#ebdbb2", "#282828", [16]string{})
	if p, ok := matchCurated(q); ok {
		t.Fatalf("matched %s", p.ID)
	}
}

func TestForcedFamily(t *testing.T) {
	tk := themeFor(userGruvbox(), colorprofile.TrueColor, "nord")
	if !tk.dark || tk.mode != themeFull {
		t.Errorf("dark=%v mode=%v, want nord dark full", tk.dark, tk.mode)
	}
	if got := hexOf(tk.canvas); got != "#1d2021" {
		t.Errorf("canvas %s, want #1d2021", got)
	}
	nordDark := mustLookup(t, "nord", true)
	if hexOf(tk.surface) != hexOf(nordDark.Bg1) {
		t.Errorf("surface %s, want %s", hexOf(tk.surface), hexOf(nordDark.Bg1))
	}
	lt := themeFor(fixture("white-light"), colorprofile.TrueColor, "nord")
	nordLight := mustLookup(t, "nord", false)
	if lt.dark || hexOf(lt.surface) != hexOf(nordLight.Bg1) {
		t.Errorf("light: dark=%v surface %s, want nord light %s", lt.dark, hexOf(lt.surface), hexOf(nordLight.Bg1))
	}
}

// A forced palette draws text in the terminal's foreground, not its own.
func TestForcedPaletteTextIsTerminalForeground(t *testing.T) {
	tk := themeFor(userGruvbox(), colorprofile.TrueColor, "nord")
	if got := hexOf(tk.text); got != "#ebdbb2" {
		t.Errorf("text %s, want the terminal foreground #ebdbb2", got)
	}
}

func TestForcedWithoutBackground(t *testing.T) {
	if m := themeFor(termPalette{}, colorprofile.TrueColor, "gruvbox").mode; m != themeFallback {
		t.Errorf("mode %v, want themeFallback", m)
	}
}

func TestDerivedChoice(t *testing.T) {
	tk := themeFor(userGruvbox(), colorprofile.TrueColor, choiceDerived)
	if hexOf(tk.surface) == "#282828" {
		t.Errorf("surface is the curated #282828")
	}
	want := deriveTokens(userGruvbox(), colorprofile.TrueColor)
	if hexOf(tk.surface) != hexOf(want.surface) {
		t.Errorf("surface %s, want %s", hexOf(tk.surface), hexOf(want.surface))
	}
}

func TestLowProfileIsFallback(t *testing.T) {
	if m := themeFor(userGruvbox(), colorprofile.ANSI, choiceAuto).mode; m != themeFallback {
		t.Errorf("mode %v, want themeFallback", m)
	}
}

func TestParsePaletteChoice(t *testing.T) {
	ok := map[string]paletteChoice{
		"auto": choiceAuto, "derived": choiceDerived, "gruvbox": "gruvbox",
		"tokyo-night": "tokyo-night", "tokyoNight": "tokyo-night",
	}
	for in, want := range ok {
		got, k := parsePaletteChoice(in)
		if !k || got != want {
			t.Errorf("parse(%q) = %q %v, want %q", in, got, k, want)
		}
	}
	for _, in := range []string{"dracula", ""} {
		if _, k := parsePaletteChoice(in); k {
			t.Errorf("parse(%q) ok", in)
		}
	}
}

func TestNearestPaletteWins(t *testing.T) {
	mk := func(id, fg, bg string) palette.Palette {
		q := pal(fg, bg, [16]string{})
		return palette.Palette{ID: id, TerminalFg: q.fg, TerminalBg: q.bg}
	}
	// Both lie within matchThreshold of the terminal; "near" has the smaller sum.
	near := mk("near", "#ebdbb2", "#1d2021")
	far := mk("far", "#ecdbb2", "#1e2021")
	term := pal("#ebdbb2", "#1d2021", [16]string{})
	for _, ps := range [][]palette.Palette{{near, far}, {far, near}} {
		got, ok := nearestPalette(term, ps)
		if !ok || got.ID != "near" {
			t.Errorf("order %s,%s: got %q %v, want near", ps[0].ID, ps[1].ID, got.ID, ok)
		}
	}
	// On equal sums the first in registry order wins.
	a := mk("a", "#ebdbb2", "#1d2021")
	b := mk("b", "#ebdbb2", "#1d2021")
	for _, ps := range [][]palette.Palette{{a, b}, {b, a}} {
		got, ok := nearestPalette(term, ps)
		if !ok || got.ID != ps[0].ID {
			t.Errorf("tie, order %s,%s: got %q %v, want %s", ps[0].ID, ps[1].ID, got.ID, ok, ps[0].ID)
		}
	}
}
