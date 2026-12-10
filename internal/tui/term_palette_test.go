package tui

import (
	"testing"

	lipgloss "charm.land/lipgloss/v2"
)

func TestTermPaletteComplete(t *testing.T) {
	if !fixture("gruvbox").complete() {
		t.Error("full palette: complete() = false, want true")
	}
	noFg := fixture("gruvbox")
	noFg.fg = nil
	if noFg.complete() {
		t.Error("nil fg: complete() = true, want false")
	}
	noAnsi := fixture("gruvbox")
	noAnsi.ansi[9] = nil
	if noAnsi.complete() {
		t.Error("nil ANSI 9: complete() = true, want false")
	}
	if !noAnsi.hasFgBg() {
		t.Error("nil ANSI 9: hasFgBg() = false, want true")
	}
}

func TestTermPaletteEqual(t *testing.T) {
	a := fixture("gruvbox")
	b := fixture("gruvbox")
	// Another color type with the same value is equal.
	b.fg = lipgloss.Color("#ebdbb2")
	if !a.equal(b) {
		t.Error("same colors: equal() = false, want true")
	}
	if a.equal(fixture("gruvbox-light")) {
		t.Error("different palettes: equal() = true, want false")
	}
	c := fixture("gruvbox")
	c.ansi[3] = lipgloss.Color("#d79922")
	if a.equal(c) {
		t.Error("one ANSI color differs: equal() = true, want false")
	}
	d := fixture("gruvbox")
	d.ansi[3] = nil
	if a.equal(d) || d.equal(a) {
		t.Error("one nil ANSI color: equal() = true, want false")
	}
	e := fixture("gruvbox")
	e.fg = nil
	if a.equal(e) || e.equal(a) {
		t.Error("nil fg: equal() = true, want false")
	}
	if !e.equal(e) {
		t.Error("nil fg on both: equal() = false, want true")
	}
}
