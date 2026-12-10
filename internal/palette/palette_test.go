package palette

import (
	"bytes"
	"fmt"
	"image/color"
	"os"
	"testing"
)

func hex(c color.Color) string {
	if c == nil {
		return "<nil>"
	}
	r, g, b, _ := c.RGBA()
	return fmt.Sprintf("#%02x%02x%02x", r>>8, g>>8, b>>8)
}

func TestAllHasTwelvePalettes(t *testing.T) {
	all := All()
	if len(all) != 12 {
		t.Fatalf("len(All()) = %d, want 12", len(all))
	}
	type key struct {
		id   string
		dark bool
	}
	seen := map[key]int{}
	families := map[string]bool{}
	for _, p := range all {
		seen[key{p.ID, p.Dark}]++
		families[p.ID] = true
	}
	if len(families) != 6 {
		t.Fatalf("got %d families, want 6", len(families))
	}
	for id := range families {
		for _, dark := range []bool{true, false} {
			if n := seen[key{id, dark}]; n != 1 {
				t.Errorf("family %s dark=%v appears %d times, want 1", id, dark, n)
			}
		}
	}
}

func TestEveryFieldIsSet(t *testing.T) {
	for _, p := range All() {
		fields := map[string]color.Color{
			"Bg0": p.Bg0, "Bg1": p.Bg1, "Bg2": p.Bg2,
			"Fg0": p.Fg0, "Fg1": p.Fg1, "Dim": p.Dim,
			"Red": p.Red, "Orange": p.Orange, "Yellow": p.Yellow, "Green": p.Green,
			"Aqua": p.Aqua, "Blue": p.Blue, "Purple": p.Purple,
			"TerminalFg": p.TerminalFg, "TerminalBg": p.TerminalBg,
		}
		for i, c := range p.ANSI {
			fields[fmt.Sprintf("ANSI[%d]", i)] = c
		}
		for name, c := range fields {
			if c == nil {
				t.Errorf("%s (%s): %s is nil", p.DartName, p.Name, name)
			}
		}
		if p.Name == "" || p.DartName == "" {
			t.Errorf("%s: Name or DartName empty", p.ID)
		}
	}
}

func TestGruvboxDarkValues(t *testing.T) {
	p, ok := Lookup("gruvbox", true)
	if !ok {
		t.Fatal("gruvbox dark not found")
	}
	want := map[string]struct{ got, want string }{
		"Bg0":        {hex(p.Bg0), "#1d2021"},
		"Bg1":        {hex(p.Bg1), "#282828"},
		"Bg2":        {hex(p.Bg2), "#3c3836"},
		"Fg0":        {hex(p.Fg0), "#ebdbb2"},
		"Fg1":        {hex(p.Fg1), "#d5c4a1"},
		"Dim":        {hex(p.Dim), "#928374"},
		"Aqua":       {hex(p.Aqua), "#8ec07c"},
		"TerminalBg": {hex(p.TerminalBg), "#1d2021"},
		"TerminalFg": {hex(p.TerminalFg), "#ebdbb2"},
	}
	for name, v := range want {
		if v.got != v.want {
			t.Errorf("%s = %s, want %s", name, v.got, v.want)
		}
	}
	if p.DartName != "gruvboxDark" || p.Name != "Gruvbox" {
		t.Errorf("DartName/Name = %q/%q", p.DartName, p.Name)
	}
}

func TestLookupMissing(t *testing.T) {
	if _, ok := Lookup("nope", true); ok {
		t.Fatal("Lookup of unknown id succeeded")
	}
}

func TestOverridesParse(t *testing.T) {
	nord, ok := Lookup("nord", true)
	if !ok {
		t.Fatal("nord dark not found")
	}
	o := nord.Overrides
	for name, c := range map[string]color.Color{
		"SyntaxBuiltIn": o.SyntaxBuiltIn, "SyntaxFunction": o.SyntaxFunction,
		"SyntaxKeyword": o.SyntaxKeyword, "SyntaxMeta": o.SyntaxMeta, "SyntaxNumber": o.SyntaxNumber,
	} {
		if c == nil {
			t.Errorf("nord %s override is nil", name)
		}
	}
	if nord.Overrides.Accent != nil {
		t.Error("nord Accent override should be nil")
	}

	lotus, ok := Lookup("kanagawa", false)
	if !ok {
		t.Fatal("kanagawa light not found")
	}
	if got := hex(lotus.Overrides.ChangeAdded); got != "#6e915f" {
		t.Errorf("ChangeAdded = %s, want #6e915f", got)
	}
	if got := hex(lotus.Overrides.SyntaxMeta); got != "#c84053" {
		t.Errorf("SyntaxMeta = %s, want #c84053", got)
	}
}

func TestBuildFailures(t *testing.T) {
	ok := func() rawPalette {
		return rawPalette{
			ID: "x", DartName: "x", Name: "X",
			Bg0: "#000000", Bg1: "#000000", Bg2: "#000000",
			Fg0: "#000000", Fg1: "#000000", Dim: "#000000",
			Red: "#000000", Orange: "#000000", Yellow: "#000000", Green: "#000000",
			Aqua: "#000000", Blue: "#000000", Purple: "#000000",
			TerminalFg: "#000000", TerminalBg: "#000000",
			ANSI: make([]string, 16),
		}
	}
	base := func() rawPalette {
		r := ok()
		for i := range r.ANSI {
			r.ANSI[i] = "#000000"
		}
		return r
	}
	if _, err := base().build(); err != nil {
		t.Fatalf("valid palette failed: %v", err)
	}
	tests := map[string]func(*rawPalette){
		"unknown override":    func(r *rawPalette) { r.Overrides = map[string]string{"nope": "#000000"} },
		"upper-case override": func(r *rawPalette) { r.Overrides = map[string]string{"SurfaceRaised": "#000000"} },
		"bad hex":             func(r *rawPalette) { r.Red = "red" },
		"bad hex in ansi":     func(r *rawPalette) { r.ANSI[3] = "#12345" },
		"bad override hex":    func(r *rawPalette) { r.Overrides = map[string]string{"accent": "#zzzzzz"} },
		"short ansi":          func(r *rawPalette) { r.ANSI = r.ANSI[:15] },
		"empty id":            func(r *rawPalette) { r.ID = "" },
		"empty name":          func(r *rawPalette) { r.Name = "" },
		"empty dartName":      func(r *rawPalette) { r.DartName = "" },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			r := base()
			mutate(&r)
			if _, err := r.build(); err == nil {
				t.Fatal("build succeeded, want error")
			}
		})
	}
	r := base()
	r.Overrides = map[string]string{"surfaceRaised": "#000000"}
	if _, err := r.build(); err != nil {
		t.Fatalf("camelCase override rejected: %v", err)
	}
}

func TestParseError(t *testing.T) {
	if _, err := parse([]byte("- id: [")); err == nil {
		t.Fatal("parse succeeded on bad YAML")
	}
}

func TestDartIsCurrent(t *testing.T) {
	got, err := os.ReadFile("../../app/lib/ui/theme/palettes.g.dart")
	if err != nil {
		t.Fatalf("%v; run go run ./internal/palette/cmd/gen-dart", err)
	}
	if !bytes.Equal(got, Dart()) {
		t.Fatal("palettes.g.dart is stale; run go run ./internal/palette/cmd/gen-dart")
	}
}
