package theme

import (
	"bytes"
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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
	for _, name := range []string{
		"syntax.built_in", "syntax.function", "syntax.keyword", "syntax.meta", "syntax.number",
	} {
		if o.Get(name) == nil {
			t.Errorf("nord %s override is nil", name)
		}
	}
	if o.Get("accent") != nil {
		t.Error("nord accent override should be nil")
	}

	lotus, ok := Lookup("kanagawa", false)
	if !ok {
		t.Fatal("kanagawa light not found")
	}
	if got := hex(lotus.Overrides.Get("git.change_added")); got != "#6e915f" {
		t.Errorf("git.change_added = %s, want #6e915f", got)
	}
	if got := hex(lotus.Overrides.Get("syntax.meta")); got != "#c84053" {
		t.Errorf("syntax.meta = %s, want #c84053", got)
	}
}

func TestBuildFailures(t *testing.T) {
	ok := func() rawVariant {
		return rawVariant{
			DartName: "x", Name: "X",
			Bg0: "#000000", Bg1: "#000000", Bg2: "#000000",
			Fg0: "#000000", Fg1: "#000000", Dim: "#000000",
			Red: "#000000", Orange: "#000000", Yellow: "#000000", Green: "#000000",
			Aqua: "#000000", Blue: "#000000", Purple: "#000000",
			TerminalFg: "#000000", TerminalBg: "#000000",
		}
	}
	group := func() rawANSIGroup {
		c := "#000000"
		return rawANSIGroup{Black: c, Red: c, Green: c, Yellow: c, Blue: c, Magenta: c, Cyan: c, White: c}
	}
	base := func() rawVariant {
		r := ok()
		r.ANSI = &rawANSI{Normal: group(), Bright: group()}
		return r
	}
	if _, err := base().build("x", true, nil, true); err != nil {
		t.Fatalf("valid palette failed: %v", err)
	}
	tests := map[string]func(*rawVariant){
		"unknown override":    func(r *rawVariant) { r.Overrides = map[string]any{"nope": "#000000"} },
		"upper-case override": func(r *rawVariant) { r.Overrides = map[string]any{"SurfaceRaised": "#000000"} },
		"camelCase override":  func(r *rawVariant) { r.Overrides = map[string]any{"surfaceRaised": "#000000"} },
		"bad hex":             func(r *rawVariant) { r.Red = "red" },
		"bad hex in ansi":     func(r *rawVariant) { r.ANSI.Normal.Yellow = "#12345" },
		"bad override hex":    func(r *rawVariant) { r.Overrides = map[string]any{"accent": "#zzzzzz"} },
		"missing ansi color":  func(r *rawVariant) { r.ANSI.Bright.White = "" },
		"empty name":          func(r *rawVariant) { r.Name = "" },
		"empty dartName":      func(r *rawVariant) { r.DartName = "" },
		"missing bg0":         func(r *rawVariant) { r.Bg0 = "" },
		"no ansi":             func(r *rawVariant) { r.ANSI = nil },
		"none not allowed":    func(r *rawVariant) { r.Overrides = map[string]any{"surface": "none"} },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			r := base()
			mutate(&r)
			if _, err := r.build("x", true, nil, true); err == nil {
				t.Fatal("build succeeded, want error")
			}
		})
	}
	r := base()
	r.Overrides = map[string]any{"surface_raised": "#000000", "syntax": map[string]any{"built_in": "#111111"}}
	p, err := r.build("x", true, nil, true)
	if err != nil {
		t.Fatalf("scoped override rejected: %v", err)
	}
	if hex(p.Overrides.Get("surface_raised")) != "#000000" || hex(p.Overrides.Get("syntax.built_in")) != "#111111" {
		t.Fatalf("overrides = %+v, want surface_raised and syntax.built_in set", p.Overrides)
	}
	r = base()
	r.DartName = ""
	if _, err := r.build("x", true, nil, false); err != nil {
		t.Fatalf("user theme without dart_name rejected: %v", err)
	}
}

func TestParseRejectsCamelCaseKeys(t *testing.T) {
	if _, err := parseUser(strings.Replace(userEntry("mine", true, "#101010"), "terminal_fg", "terminalFg", 1)); err == nil {
		t.Fatal("parse accepted terminalFg")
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
		t.Fatalf("%v; run go run ./internal/theme/cmd/gen-dart", err)
	}
	if !bytes.Equal(got, Dart()) {
		t.Fatal("palettes.g.dart is stale; run go run ./internal/theme/cmd/gen-dart")
	}
}

func userEntry(id string, dark bool, bg0 string) string {
	ansi := ""
	for _, g := range ansiGroups {
		ansi += "\n      " + g + ":"
		for _, n := range ansiNames {
			ansi += "\n        " + n + ": \"#000000\""
		}
	}
	return fmt.Sprintf(`- id: %s
  %s:
    name: %s
    bg0: %q
    bg1: "#000000"
    bg2: "#000000"
    fg0: "#ffffff"
    fg1: "#ffffff"
    dim: "#808080"
    red: "#ff0000"
    orange: "#ff8000"
    yellow: "#ffff00"
    green: "#00ff00"
    aqua: "#00ffff"
    blue: "#0000ff"
    purple: "#ff00ff"
    terminal_fg: "#ffffff"
    terminal_bg: %q
    ansi:%s
`, id, variant(dark), id, bg0, bg0, ansi)
}

// loaded returns the variants that u's files define, in file order.
func loaded(u User) []Theme {
	var out []Theme
	for _, ut := range u.themes {
		out = append(out, ut.Theme)
	}
	return out
}

// parseUser reads doc as one user theme file.
func parseUser(doc string) ([]Theme, error) {
	var u User
	err := u.add([]byte(doc))
	return loaded(u), err
}

func writeFile(t *testing.T, dir, name, data string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadDirMissing(t *testing.T) {
	u, errs := LoadDir(filepath.Join(t.TempDir(), "nope"))
	ps := loaded(u)
	if ps != nil || errs != nil {
		t.Fatalf("LoadDir(missing) = %v, %v; want nil, nil", ps, errs)
	}
}

func TestLoadDirNotADirectory(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "themes", "not a directory")
	u, errs := LoadDir(filepath.Join(dir, "themes"))
	ps := loaded(u)
	if ps != nil || len(errs) != 1 {
		t.Fatalf("LoadDir(file) = %v, %v; want nil and one error", ps, errs)
	}
}

func TestLoadDirUnreadableFile(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.yaml", userEntry("mine", true, "#101010"))
	writeFile(t, dir, "b.yaml", userEntry("other", true, "#202020"))
	if err := os.Chmod(filepath.Join(dir, "b.yaml"), 0o000); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(filepath.Join(dir, "b.yaml")); err == nil {
		t.Skip("file permissions do not block reads, for example as root")
	}
	u, errs := LoadDir(dir)
	ps := loaded(u)
	if len(ps) != 1 || ps[0].ID != "mine" {
		t.Fatalf("themes = %+v, want one theme mine", ps)
	}
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "b.yaml") {
		t.Fatalf("errs = %v, want one error naming b.yaml", errs)
	}
}

func TestLoadDirLoadsAndSkipsBad(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.yaml", userEntry("mine", true, "#101010"))
	writeFile(t, dir, "b.yml", "- id: [")
	writeFile(t, dir, "c.txt", "not a palette")
	u, errs := LoadDir(dir)
	ps := loaded(u)
	if len(ps) != 1 || ps[0].ID != "mine" || ps[0].DartName != "" {
		t.Fatalf("themes = %+v, want one theme mine", ps)
	}
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "b.yml") {
		t.Fatalf("errs = %v, want one error naming b.yml", errs)
	}
}

func TestLoadDirDuplicate(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.yaml", userEntry("mine", true, "#101010"))
	writeFile(t, dir, "b.yaml", userEntry("mine", true, "#202020")+userEntry("other", true, "#303030"))
	u, errs := LoadDir(dir)
	ps := loaded(u)
	if len(ps) != 1 || hex(ps[0].Bg0) != "#101010" {
		t.Fatalf("themes = %+v, want only a.yaml's mine", ps)
	}
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "b.yaml") {
		t.Fatalf("errs = %v, want one error naming b.yaml", errs)
	}
}

func TestUserThemesReplaceAndAppend(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.yaml", userEntry("gruvbox", true, "#123456")+userEntry("mine", false, "#eeeeee"))
	user, errs := LoadDir(dir)
	if errs != nil {
		t.Fatal(errs)
	}
	base := All()
	got := user.Themes()
	if len(got) != len(base)+1 {
		t.Fatalf("len = %d, want %d", len(got), len(base)+1)
	}
	for i, p := range base {
		switch {
		case p.ID == "gruvbox" && p.Dark:
			if got[i].ID != "gruvbox" || !got[i].Dark || hex(got[i].Bg0) != "#123456" {
				t.Errorf("got[%d] = %s dark=%v bg0=%s, want user gruvbox dark", i, got[i].ID, got[i].Dark, hex(got[i].Bg0))
			}
		default:
			if got[i].ID != p.ID || got[i].Dark != p.Dark || hex(got[i].Bg0) != hex(p.Bg0) {
				t.Errorf("got[%d] = %s dark=%v, want built-in %s dark=%v", i, got[i].ID, got[i].Dark, p.ID, p.Dark)
			}
		}
	}
	if last := got[len(got)-1]; last.ID != "mine" {
		t.Errorf("last = %s, want mine", last.ID)
	}
	if hex(All()[0].Bg0) == "#123456" {
		t.Error("Themes changed the built-in list")
	}
	if !got[len(got)-1].Custom || got[0].Custom {
		t.Error("want Custom on the new theme only")
	}
}

func TestLoadDirFileNames(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "Mine.YAML", userEntry("mine", true, "#101010"))
	if err := os.Symlink(filepath.Join(dir, "gone"), filepath.Join(dir, ".#Mine.YAML")); err != nil {
		t.Fatal(err)
	}
	u, errs := LoadDir(dir)
	ps := loaded(u)
	if len(ps) != 1 || errs != nil {
		t.Fatalf("LoadDir = %d themes, %v; want Mine.YAML only and no errors", len(ps), errs)
	}
}

func TestLoadDirRejectsBadIDs(t *testing.T) {
	for _, id := range []string{"auto", "derived", "tokyoNight", "my theme", "-x", "x-"} {
		t.Run(id, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, dir, "a.yaml", userEntry(strconv.Quote(id), true, "#101010"))
			u, errs := LoadDir(dir)
			ps := loaded(u)
			if len(ps) != 0 || len(errs) != 1 {
				t.Fatalf("LoadDir = %d themes, %v; want the id rejected", len(ps), errs)
			}
		})
	}
}

func TestLoadDirMultipleDocuments(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.yaml", userEntry("mine", true, "#101010")+"---\n"+userEntry("mine", false, "#eeeeee"))
	u, errs := LoadDir(dir)
	ps := loaded(u)
	if len(ps) != 0 || len(errs) != 1 || !strings.Contains(errs[0].Error(), "a.yaml") {
		t.Fatalf("LoadDir = %d themes, %v; want a.yaml rejected", len(ps), errs)
	}
}

func TestNestedOverridesParse(t *testing.T) {
	doc := userEntry("mine", true, "#101010") + `  overrides:
    accent: "#111111"
    status:
      waiting_border: "#222222"
    syntax:
      comment: "#333333"
`
	ps, err := parseUser(doc)
	if err != nil {
		t.Fatal(err)
	}
	o := ps[0].Overrides
	for name, want := range map[string]string{
		"accent": "#111111", "status.waiting_border": "#222222", "syntax.comment": "#333333",
	} {
		if got := hex(o.Get(name)); got != want {
			t.Errorf("%s = %s, want %s", name, got, want)
		}
	}
	if o.Get("warning") != nil {
		t.Error("warning should be unset")
	}
}

func TestOverrideErrors(t *testing.T) {
	tests := map[string]struct {
		overrides map[string]any
		want      string
	}{
		"flat old key":    {map[string]any{"syntax_comment": "#000000"}, "syntax_comment"},
		"removed caution": {map[string]any{"caution": "#000000"}, "caution"},
		"unknown scope":   {map[string]any{"nope": map[string]any{"a": "#000000"}}, "nope.a"},
		"scope as value":  {map[string]any{"status": "#000000"}, "override status is a scope, not a key"},
		"empty scope":     {map[string]any{"status": nil}, "override status is a scope, not a key"},
		"number":          {map[string]any{"accent": 123}, "override accent: want a quoted #rrggbb color, not a number"},
		"boolean":         {map[string]any{"accent": true}, "not a boolean"},
		"list":            {map[string]any{"accent": []any{"#000000"}}, "not a list"},
		"key as scope":    {map[string]any{"accent": map[string]any{"a": "#000000"}}, "accent is a key, not a scope"},
		"flat dotted key": {map[string]any{"status.waiting_border": "#000000"}, "status.waiting_border"},
		"depth 2": {map[string]any{"status": map[string]any{
			"waiting": map[string]any{"x": "#000000"},
		}}, "override status.waiting: want a quoted #rrggbb color, not a nested map"},
		"bad hex": {map[string]any{"status": map[string]any{"dead": "red"}}, "status.dead"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := parseOverrides(tc.overrides)
			if err == nil {
				t.Fatal("parseOverrides succeeded, want error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not name %q", err, tc.want)
			}
		})
	}
}

func TestTeamOverridesParse(t *testing.T) {
	doc := userEntry("mine", true, "#101010") + `  overrides:
    team:
      1: "#123456"
      "8": "#654321"
`
	ps, err := parseUser(doc)
	if err != nil {
		t.Fatal(err)
	}
	o := ps[0].Overrides
	if got := hex(o.Get("team.1")); got != "#123456" {
		t.Errorf("team.1 = %s, want #123456", got)
	}
	if got := hex(o.Get("team.8")); got != "#654321" {
		t.Errorf("team.8 = %s, want #654321", got)
	}
}

func TestDartSkipsTUIKeysAndFollowsKeyOrder(t *testing.T) {
	c := func(s string) color.Color { v, _ := parseHex(s); return v }
	p := Theme{
		ID: "x", DartName: "x", Name: "X",
		Overrides: Overrides{
			"transcript.cursor_background": c("#010101"),
			"syntax.comment":               c("#020202"),
			"accent":                       c("#030303"),
		},
	}
	zero := color.RGBA{A: 0xff}
	p.Bg0, p.Bg1, p.Bg2, p.Fg0, p.Fg1, p.Dim = zero, zero, zero, zero, zero, zero
	p.Red, p.Orange, p.Yellow, p.Green, p.Aqua, p.Blue, p.Purple = zero, zero, zero, zero, zero, zero, zero
	p.TerminalFg, p.TerminalBg = zero, zero
	for i := range p.ANSI {
		p.ANSI[i] = zero
	}
	var b strings.Builder
	writeDartPalette(&b, p)
	got := b.String()
	if strings.Contains(got, "Color(0xFF010101)") {
		t.Errorf("TUI-only override emitted:\n%s", got)
	}
	acc, syn := strings.Index(got, "accent: "), strings.Index(got, "syntaxComment: ")
	if acc < 0 || syn < 0 || acc > syn {
		t.Errorf("want accent before syntaxComment (Keys order):\n%s", got)
	}
}
