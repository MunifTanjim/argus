package tui

import (
	"strings"
	"testing"
)

func TestLuaSetAppliesAtLoad(t *testing.T) {
	rt, errs := loadSrc(t, `
argus.set("appearance.status_style", "dot")
argus.set("appearance.radius", "sharp")
argus.set("appearance.hide_session_card_meta", true)
`)
	if len(errs) != 0 {
		t.Fatalf("errs = %v", errs)
	}
	want := appearance{statusStyle: styleDot, theme: choiceAuto, hideSessionCardMeta: true}
	if rt.appearance != want {
		t.Errorf("rt.appearance = %+v, want %+v", rt.appearance, want)
	}
	if got := (model{}).withLua(rt).appearance; got != want {
		t.Errorf("model.appearance = %+v, want %+v", got, want)
	}
}

// The TUI draws square corners, so it accepts and ignores any radius value.
func TestLuaSetRadiusIsIgnored(t *testing.T) {
	for _, v := range []string{`"sharp"`, `"medium"`, `"rounded"`, `"box"`, `2`} {
		rt, errs := loadSrc(t, `argus.set("appearance.radius", `+v+`)`)
		if len(errs) != 0 {
			t.Errorf("%s: errs = %v", v, errs)
			continue
		}
		if rt.appearance != defaultAppearance() {
			t.Errorf("%s: appearance = %+v", v, rt.appearance)
		}
	}
}

func TestLuaSetDefaults(t *testing.T) {
	rt, errs := loadSrc(t, ``)
	if len(errs) != 0 {
		t.Fatalf("errs = %v", errs)
	}
	if rt.appearance != defaultAppearance() {
		t.Errorf("rt.appearance = %+v", rt.appearance)
	}
	if got := (model{}).withLua(nil).appearance; got != defaultAppearance() {
		t.Errorf("model.appearance = %+v", got)
	}
}

func TestLuaSetRejects(t *testing.T) {
	tests := []struct {
		src  string
		want []string
	}{
		{`argus.set("appearance.statusStyle", "dot")`, []string{`unknown key "appearance.statusStyle"`}},
		{`argus.set("appearance.status_style", "box")`, []string{"appearance.status_style", `invalid value "box"`, "want stripe, dot or filled"}},
		{`argus.set("appearance.status_style", 1)`, []string{"appearance.status_style", "invalid value"}},
		{`argus.set("appearance.hide_session_card_meta", "no")`, []string{"appearance.hide_session_card_meta", `invalid value "no"`, "want true or false"}},
	}
	for _, tt := range tests {
		_, errs := loadSrc(t, tt.src)
		if len(errs) != 1 {
			t.Errorf("%s: errs = %v, want 1", tt.src, errs)
			continue
		}
		for _, w := range tt.want {
			if !strings.Contains(errs[0], w) {
				t.Errorf("%s: err = %q, want contains %q", tt.src, errs[0], w)
			}
		}
	}
}

// The node reads the screen keys, so the TUI ignores them, even bad ones.
func TestLuaSetIgnoresScreenKeys(t *testing.T) {
	rt, errs := loadSrc(t, `
argus.set("screen.disabled", true)
argus.set("screen.simulator.ios.connector", "serve-sim")
argus.set("screen.simulator.ios.serve-sim.command", {"bunx", "serve-sim"})
argus.set("screen.browser.x.connector", 3)
`)
	if len(errs) != 0 || len(rt.warnings) != 0 {
		t.Fatalf("errs = %v, warnings = %v", errs, rt.warnings)
	}
	if rt.appearance != defaultAppearance() {
		t.Errorf("appearance = %+v", rt.appearance)
	}
	_, errs = loadSrc(t, `argus.set("screens.disabled", true)`)
	if len(errs) != 1 || !strings.Contains(errs[0], `unknown key "screens.disabled"`) {
		t.Errorf("errs = %v, want the unknown key", errs)
	}
}

func runSetAction(t *testing.T, value string) model {
	t.Helper()
	return runSetOn(t, testModel(), "appearance.status_style", value)
}

// runSetOn runs argus.set(key, value) inside a bound function on m, the path a
// reloaded init.lua uses.
func runSetOn(t *testing.T, m model, key, value string) model {
	t.Helper()
	rt, errs := loadSrc(t, `argus.bind("x", function() argus.set("`+key+`", "`+value+`") end)`)
	if len(errs) != 0 {
		t.Fatalf("errs = %v", errs)
	}
	m = m.withLua(rt)
	m, _, _ = rt.call(m, rt.keys[0])
	return m
}

func TestLuaSetInActionApplies(t *testing.T) {
	if m := runSetAction(t, "filled"); m.appearance.statusStyle != styleFilled {
		t.Errorf("statusStyle = %q", m.appearance.statusStyle)
	}
}

func TestLuaSetBadValueInActionKeepsValue(t *testing.T) {
	m := runSetAction(t, "box")
	if !strings.Contains(m.flash, `invalid value "box"`) {
		t.Errorf("flash = %q", m.flash)
	}
	if m.appearance.statusStyle != styleStripe {
		t.Errorf("statusStyle = %q", m.appearance.statusStyle)
	}
}

func TestNewModelStartsWithDefaultAppearance(t *testing.T) {
	if got := newModel(nil, nil).appearance; got != defaultAppearance() {
		t.Errorf("newModel appearance = %+v, want default", got)
	}
	if got := newViewerModel(&fileClient{}).appearance; got != defaultAppearance() {
		t.Errorf("newViewerModel appearance = %+v, want default", got)
	}
}

func TestSetAppearanceTheme(t *testing.T) {
	for _, tt := range []struct {
		value string
		want  themeChoice
	}{
		{"nord", "nord"},
		{"tokyoNight", "tokyo-night"},
		{"derived", choiceDerived},
		{"auto", choiceAuto},
	} {
		rt, errs := loadSrc(t, `argus.set("appearance.theme", "`+tt.value+`")`)
		if len(errs) != 0 {
			t.Errorf("%s: errs = %v", tt.value, errs)
			continue
		}
		if rt.appearance.theme != tt.want {
			t.Errorf("%s: theme = %q, want %q", tt.value, rt.appearance.theme, tt.want)
		}
	}

	rt, errs := loadSrc(t, `argus.set("appearance.theme", "nord")
argus.set("appearance.theme", "dracula")`)
	if len(errs) != 1 {
		t.Fatalf("errs = %v, want 1", errs)
	}
	for _, w := range []string{"appearance.theme", `invalid value "dracula"`, "auto", "derived", "gruvbox", "catppuccin", "tokyo-night", "nord", "solarized", "kanagawa"} {
		if !strings.Contains(errs[0], w) {
			t.Errorf("err = %q, want contains %q", errs[0], w)
		}
	}
	if rt.appearance.theme != "nord" {
		t.Errorf("theme = %q after a bad value, want nord", rt.appearance.theme)
	}
}

// appearance.palette is the old name of appearance.theme: it still sets the
// theme, and the footer shows a deprecation warning, once.
func TestDeprecatedPaletteKey(t *testing.T) {
	rt, errs := loadSrc(t, `argus.set("appearance.palette", "nord")
argus.set("appearance.palette", "gruvbox")`)
	if rt.appearance.theme != "gruvbox" {
		t.Errorf("theme = %q, want gruvbox", rt.appearance.theme)
	}
	if len(errs) != 0 {
		t.Fatalf("errs = %v, want none", errs)
	}
	if len(rt.warnings) != 1 || !strings.Contains(rt.warnings[0], "appearance.palette is deprecated; use appearance.theme") {
		t.Fatalf("warnings = %v, want one deprecation warning", rt.warnings)
	}
	rt, errs = loadSrc(t, `argus.set("appearance.palette", "nord")
error("boom")`)
	if len(errs) != 1 || !strings.Contains(errs[0], "boom") {
		t.Fatalf("errs = %v, want the error only", errs)
	}
	if len(rt.warnings) != 1 || !strings.Contains(rt.warnings[0], "deprecated") {
		t.Fatalf("warnings = %v, want the warning only", rt.warnings)
	}
}

func TestThemeSettingReappliesLive(t *testing.T) {
	defer setTestTheme()
	m := paletteModel()
	m.applyPalette(userGruvbox())
	if got := hexOf(ColorSurface); got != "#282828" {
		t.Fatalf("surface %s before the change, want #282828", got)
	}
	before := themeGen
	m = runSetOn(t, m, "appearance.theme", "derived")
	if m.appearance.theme != choiceDerived {
		t.Fatalf("palette = %q, want derived", m.appearance.theme)
	}
	if got := hexOf(ColorSurface); got == "#282828" {
		t.Error("surface is still #282828 after the change to derived")
	}
	if themeGen <= before {
		t.Errorf("themeGen = %d, want above %d", themeGen, before)
	}
}

// A setting other than the palette does not apply the palette again.
func TestOtherSettingKeepsTheme(t *testing.T) {
	defer setTestTheme()
	m := paletteModel()
	m.applyPalette(userGruvbox())
	before := themeGen
	m = runSetOn(t, m, "appearance.status_style", "dot")
	m = runSetOn(t, m, "appearance.theme", "auto")
	if themeGen != before {
		t.Errorf("themeGen = %d, want %d", themeGen, before)
	}
}
