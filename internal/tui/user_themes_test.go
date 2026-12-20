package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/charmbracelet/colorprofile"

	"github.com/MunifTanjim/argus/internal/config"
	"github.com/MunifTanjim/argus/internal/theme"
)

const minePalette = `- id: mine
  dark:
    name: Mine
    bg0: "#101010"
    bg1: "#181818"
    bg2: "#202020"
    fg0: "#eeeeee"
    fg1: "#dddddd"
    dim: "#808080"
    red: "#ff0000"
    orange: "#ff8000"
    yellow: "#ffff00"
    green: "#00ff00"
    aqua: "#00ffff"
    blue: "#0000ff"
    purple: "#ff00ff"
    terminal_fg: %q
    terminal_bg: %q
    ansi:
      normal: %[3]s
      bright: %[3]s
`

// configDir writes init.lua and themes/<name> files into a temp dir and
// returns the init.lua path. It restores the user's themes after the test.
func configDir(t *testing.T, lua string, files map[string]string) string {
	t.Helper()
	t.Cleanup(func() { setUserThemes(theme.User{}); userThemesFailed = false })
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "themes"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, "themes", name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	luaPath := filepath.Join(dir, "init.lua")
	if err := os.WriteFile(luaPath, []byte(lua), 0o644); err != nil {
		t.Fatal(err)
	}
	return luaPath
}

func mineYAML() string {
	return mineYAMLOn("#eeeeee", "#101010")
}

// mineYAMLOn is mineYAML with the terminal colors fg and bg.
func mineYAMLOn(fg, bg string) string {
	group := `{black: "#000000", red: "#000000", green: "#000000", yellow: "#000000", blue: "#000000", magenta: "#000000", cyan: "#000000", white: "#000000"}`
	return fmt.Sprintf(minePalette, fg, bg, group)
}

// useUserThemes loads doc as the user's only theme file, for the test.
func useUserThemes(t *testing.T, doc string) {
	t.Helper()
	t.Cleanup(func() { setUserThemes(theme.User{}) })
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.yaml"), []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	u, errs := theme.LoadDir(dir)
	if errs != nil {
		t.Fatal(errs)
	}
	setUserThemes(u)
}

func TestUserThemeSelectableFromInitLua(t *testing.T) {
	luaPath := configDir(t, `argus.set("appearance.theme", "mine")`, map[string]string{"mine.yaml": mineYAML()})
	m := projectsTestModel().withKeymaps(config.TUIConfig{}, luaPath)
	if m.flash != "" || len(m.popups) != 0 {
		t.Fatalf("flash = %q, popups = %d, want none", m.flash, len(m.popups))
	}
	if m.appearance.theme != "mine" {
		t.Fatalf("theme = %q, want mine", m.appearance.theme)
	}
	if _, ok := lookupTheme("mine", true); !ok {
		t.Fatal("lookupTheme(mine, dark) not found")
	}
	if !strings.Contains(themeChoiceNames(), "mine") {
		t.Fatalf("themeChoiceNames() = %q, want mine listed", themeChoiceNames())
	}
}

func TestUserThemeBadFileShowsInPopup(t *testing.T) {
	luaPath := configDir(t, "", map[string]string{"mine.yaml": mineYAML(), "x.yaml": "- id: ["})
	m := projectsTestModel().withKeymaps(config.TUIConfig{}, luaPath)
	if p := configProblemsOf(t, m); len(p.errors) != 1 || !strings.Contains(p.errors[0], "theme: x.yaml") {
		t.Fatalf("errors = %q, want the x.yaml error", p.errors)
	}
	if _, ok := lookupTheme("mine", true); !ok {
		t.Fatal("mine did not load next to the bad file")
	}
}

func TestNoConfigKeepsBuiltins(t *testing.T) {
	useUserThemes(t, mineYAML())
	if errs := loadUserThemes(""); errs != nil {
		t.Fatalf("errs = %v", errs)
	}
	if len(allThemes()) != len(theme.All()) {
		t.Fatalf("len(allThemes()) = %d, want %d", len(allThemes()), len(theme.All()))
	}
}

func TestUserThemeNoDirectory(t *testing.T) {
	t.Cleanup(func() { setUserThemes(theme.User{}) })
	luaPath := filepath.Join(t.TempDir(), "init.lua")
	if err := os.WriteFile(luaPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	m := projectsTestModel().withKeymaps(config.TUIConfig{}, luaPath)
	if m.flash != "" || len(m.popups) != 0 {
		t.Fatalf("flash = %q, popups = %d, want none", m.flash, len(m.popups))
	}
	if len(allThemes()) != len(theme.All()) {
		t.Fatalf("len(allThemes()) = %d, want %d", len(allThemes()), len(theme.All()))
	}
}

// A custom theme with a built-in theme's terminal colors wins auto, so a
// renamed copy of a built-in theme is the one the user gets.
func TestAutoPrefersCustomThemeOnTie(t *testing.T) {
	gruvbox, _ := theme.Lookup("gruvbox", true)
	useUserThemes(t, mineYAMLOn(hexOf(gruvbox.TerminalFg), hexOf(gruvbox.TerminalBg)))
	got, ok := matchCurated(termPalette{fg: gruvbox.TerminalFg, bg: gruvbox.TerminalBg})
	if !ok || got.ID != "mine" {
		t.Fatalf("matchCurated = %q, %v; want mine", got.ID, ok)
	}
}

// When a theme file fails to load, a theme that init.lua asks for can be in
// that file. The TUI warns and uses auto, and the rest of init.lua runs.
func TestUnknownThemeAfterBadFileFallsBackToAuto(t *testing.T) {
	lua := "argus.set(\"appearance.theme\", \"mine\")\nargus.set(\"appearance.status_style\", \"dot\")\n"
	luaPath := configDir(t, lua, map[string]string{"mine.yaml": "- id: ["})
	m := projectsTestModel().withKeymaps(config.TUIConfig{}, luaPath)
	if m.appearance.theme != choiceAuto {
		t.Errorf("theme = %q, want auto", m.appearance.theme)
	}
	if m.appearance.statusStyle != styleDot {
		t.Errorf("statusStyle = %q, want dot: init.lua stopped at the theme", m.appearance.statusStyle)
	}
	p := configProblemsOf(t, m)
	if len(p.errors) != 1 || !strings.Contains(p.errors[0], "theme: mine.yaml") || len(p.warnings) != 1 {
		t.Errorf("problems = %+v, want the file error and the fallback warning", p)
	}
}

// A forced theme with one variant uses that variant on any terminal.
func TestSingleVariantThemeOnOtherBackground(t *testing.T) {
	useUserThemes(t, mineYAML())
	mine, _ := lookupTheme("mine", true)
	p := termPalette{fg: mine.Bg0, bg: mine.Fg0}
	got := themeFor(p, colorprofile.TrueColor, "mine")
	if want := curatedTokens(mine, p.bg, p.fg); !reflect.DeepEqual(got, want) {
		t.Errorf("themeFor = %+v, want the dark variant of mine", got)
	}
}
