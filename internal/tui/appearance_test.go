package tui

import (
	"strings"
	"testing"
)

func TestLuaSetAppliesAtLoad(t *testing.T) {
	rt, errs := loadSrc(t, `
argus.set("appearance.status_style", "dot")
argus.set("appearance.radius", "sharp")
`)
	if len(errs) != 0 {
		t.Fatalf("errs = %v", errs)
	}
	want := appearance{styleDot}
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

func runSetAction(t *testing.T, value string) model {
	t.Helper()
	rt, errs := loadSrc(t, `argus.bind("x", function() argus.set("appearance.status_style", "`+value+`") end)`)
	if len(errs) != 0 {
		t.Fatalf("errs = %v", errs)
	}
	m := testModel().withLua(rt)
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
	if got := newModel(nil, true, nil).appearance; got != defaultAppearance() {
		t.Errorf("newModel appearance = %+v, want default", got)
	}
	if got := newViewerModel(&fileClient{}, true).appearance; got != defaultAppearance() {
		t.Errorf("newViewerModel appearance = %+v, want default", got)
	}
}
