package theme

import (
	"strings"
	"testing"
)

func mustUser(t *testing.T, doc string) User {
	t.Helper()
	var u User
	if err := u.add([]byte(doc)); err != nil {
		t.Fatal(err)
	}
	return u
}

func themeOf(t *testing.T, ts []Theme, id string, dark bool) Theme {
	t.Helper()
	for _, th := range ts {
		if th.Is(id, dark) {
			return th
		}
	}
	t.Fatalf("%s not found", idLabel(id, dark))
	return Theme{}
}

// A block for a built-in variant needs no other field: the variant keeps the
// built-in colors and overrides, and the block's fields win.
func TestMergeEntryChangesBuiltInVariant(t *testing.T) {
	u := mustUser(t, `- id: nord
  dark:
    red: "#123456"
    overrides:
      accent: "#654321"
`)
	got := themeOf(t, u.Themes(), "nord", true)
	want, _ := Lookup("nord", true)
	if hex(got.Red) != "#123456" || hex(got.Bg0) != hex(want.Bg0) || got.Name != want.Name || got.DartName != want.DartName {
		t.Errorf("nord dark = red %s bg0 %s name %q, want red #123456 and the built-in rest", hex(got.Red), hex(got.Bg0), got.Name)
	}
	if hex(got.Overrides.Get("accent")) != "#654321" {
		t.Error("the block's override is missing")
	}
	if hex(got.Overrides.Get("syntax.keyword")) != hex(want.Overrides.Get("syntax.keyword")) {
		t.Error("the built-in override is lost")
	}
	if got.Custom {
		t.Error("a changed built-in theme is not Custom")
	}
	if light := themeOf(t, u.Themes(), "nord", false); hex(light.Red) == "#123456" {
		t.Error("the dark block changed the light variant")
	}
}

// A block can change one ANSI color of a built-in variant. The other 15
// keep the built-in colors.
func TestMergeEntryChangesOneANSIColor(t *testing.T) {
	u := mustUser(t, `- id: nord
  dark:
    ansi:
      bright:
        red: "#123456"
`)
	got := themeOf(t, u.Themes(), "nord", true)
	want, _ := Lookup("nord", true)
	for i := range got.ANSI {
		w := hex(want.ANSI[i])
		if i == 9 {
			w = "#123456"
		}
		if hex(got.ANSI[i]) != w {
			t.Errorf("%s = %s, want %s", ansiField(i), hex(got.ANSI[i]), w)
		}
	}
}

func TestBadANSIShapeIsAClearError(t *testing.T) {
	for name, tc := range map[string]struct{ doc, want string }{
		"color": {
			"- id: nord\n  dark:\n    ansi:\n      bright:\n        orange: \"#123456\"\n",
			"line 5: unknown color ansi.bright.orange (want black, red, green, yellow, blue, magenta, cyan, white)",
		},
		"group": {
			"- id: nord\n  dark:\n    ansi:\n      dim:\n        red: \"#123456\"\n",
			"line 4: unknown group ansi.dim (want normal and bright)",
		},
		"group list": {
			"- id: nord\n  dark:\n    ansi:\n      normal: [\"#123456\"]\n",
			"line 4: ansi.normal must be a map of the colors black, red, green, yellow, blue, magenta, cyan, white",
		},
		"list": {
			"- id: nord\n  dark:\n    ansi:\n      - \"#123456\"\n",
			"line 3: ansi must be a map with the groups normal and bright",
		},
	} {
		_, err := parseUser(tc.doc)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
}

// Top-level overrides of a built-in id change both built-in variants.
func TestMergeEntryTopLevelOverrides(t *testing.T) {
	u := mustUser(t, `- id: gruvbox
  overrides:
    accent: "#111111"
  light:
    overrides:
      accent: "#222222"
`)
	ts := u.Themes()
	if got := hex(themeOf(t, ts, "gruvbox", true).Overrides.Get("accent")); got != "#111111" {
		t.Errorf("dark accent = %s, want the top-level #111111", got)
	}
	if got := hex(themeOf(t, ts, "gruvbox", false).Overrides.Get("accent")); got != "#222222" {
		t.Errorf("light accent = %s, want the variant's #222222", got)
	}
}

// A new theme must give every field.
func TestNewThemeNeedsEveryField(t *testing.T) {
	_, err := parseUser(`- id: mine
  dark:
    name: Mine
    red: "#123456"
`)
	if err == nil || !strings.Contains(err.Error(), "mine (dark)") {
		t.Fatalf("err = %v, want an error naming mine (dark)", err)
	}
}

func TestEntryNeedsAVariant(t *testing.T) {
	if _, err := parseUser("- id: mine\n"); err == nil {
		t.Fatal("an entry without variants was accepted")
	}
}

// _all changes every theme below the theme's own overrides. _derived changes
// only the derived theme, above _all.
func TestSpecialEntries(t *testing.T) {
	u := mustUser(t, userEntry("mine", true, "#101010")+`  overrides:
    accent: "#333333"
- id: _all
  overrides:
    accent: "#111111"
    link: "#111111"
  light:
    overrides:
      link: "#121212"
- id: _derived
  dark:
    overrides:
      link: "#222222"
`)
	ts := u.Themes()
	if got := hex(themeOf(t, ts, "gruvbox", true).Overrides.Get("accent")); got != "#111111" {
		t.Errorf("gruvbox accent = %s, want _all's #111111", got)
	}
	if got := hex(themeOf(t, ts, "gruvbox", false).Overrides.Get("link")); got != "#121212" {
		t.Errorf("gruvbox light link = %s, want _all's light #121212", got)
	}
	if got := hex(themeOf(t, ts, "mine", true).Overrides.Get("accent")); got != "#333333" {
		t.Errorf("mine accent = %s, want its own #333333 over _all", got)
	}
	if got := hex(u.Derived(true).Get("link")); got != "#222222" {
		t.Errorf("derived dark link = %s, want _derived's #222222", got)
	}
	if got := hex(u.Derived(false).Get("link")); got != "#121212" {
		t.Errorf("derived light link = %s, want _all's #121212", got)
	}
	if got := hex(u.Derived(false).Get("accent")); got != "#111111" {
		t.Errorf("derived accent = %s, want _all's #111111", got)
	}
}

func TestSpecialEntryErrors(t *testing.T) {
	for name, doc := range map[string]string{
		"colors in _all": "- id: _all\n  dark:\n    red: \"#000000\"\n",
		"unknown":        "- id: _nope\n  overrides:\n    accent: \"#000000\"\n",
		"repeated":       "- id: _all\n- id: _all\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parseUser(doc); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}

// A file that fails changes nothing, also its entries before the error.
func TestFailedFileChangesNothing(t *testing.T) {
	var u User
	if err := u.add([]byte("- id: _all\n  overrides:\n    accent: \"#111111\"\n- id: _nope\n")); err == nil {
		t.Fatal("accepted")
	}
	if u.all[1] != nil || u.ids != nil {
		t.Errorf("u = %+v, want no change", u)
	}
}

func TestNoneOverride(t *testing.T) {
	u := mustUser(t, "- id: _all\n  overrides:\n    transcript:\n      cursor_background: none\n")
	if c := u.Derived(true).Get("transcript.cursor_background"); !IsNone(c) {
		t.Errorf("cursor_background = %v, want None", c)
	}
	if _, err := parseUser("- id: _all\n  overrides:\n    accent: none\n"); err == nil {
		t.Error("none was accepted for accent")
	}
}

// YAML reads an unquoted #rrggbb as a comment, so the value is null. A null
// color is an error that names the cause, not a silent no-op.
func TestUnquotedColorIsAnError(t *testing.T) {
	for name, doc := range map[string]string{
		"change block": "- id: gruvbox\n  dark:\n    red: #ff5f5f\n",
		"ansi color":   "- id: gruvbox\n  dark:\n    ansi:\n      bright:\n        red: #000000\n",
		"override":     "- id: _all\n  overrides:\n    accent: #111111\n",
		"scoped":       "- id: _all\n  overrides:\n    syntax:\n      comment: #111111\n",
	} {
		_, err := parseUser(doc)
		if err == nil || !strings.Contains(err.Error(), "quote the color") {
			t.Errorf("%s: err = %v, want a quote-the-color error", name, err)
		}
	}
}
