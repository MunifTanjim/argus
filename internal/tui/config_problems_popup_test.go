package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func problemsTestModel(p configProblems) model {
	m := homeTestModel()
	m.order = nil
	m.popups = m.popups.open(configProblemsPopup{problems: p})
	return m
}

func TestConfigProblemsPopupShowsErrorsFirstAndInFull(t *testing.T) {
	long := "theme: mine.yaml: " + strings.Repeat("word ", 30) + "lastword"
	m := problemsTestModel(configProblems{
		errors:   []string{long},
		warnings: []string{"argus.set: appearance.palette is deprecated; use appearance.theme"},
	})
	f := ansi.Strip(m.View().Content)
	for _, want := range []string{"Config problems", "1 error · 1 warning", "lastword", "appearance.palette is deprecated"} {
		if !strings.Contains(f, want) {
			t.Errorf("popup is missing %q:\n%s", want, f)
		}
	}
	if e, w := strings.Index(f, "Errors"), strings.Index(f, "Warnings"); e < 0 || w < e {
		t.Errorf("errors must show before warnings:\n%s", f)
	}
}

func TestConfigProblemsPopupMovesAndCloses(t *testing.T) {
	for _, key := range []string{"esc", "enter", "q"} {
		m := problemsTestModel(configProblems{errors: []string{"a", "b"}, warnings: []string{"c"}})
		m, _ = upd(m, keyMsg("j"))
		m, _ = upd(m, keyMsg("j"))
		m, _ = upd(m, keyMsg("j"))
		if p := m.popups.front().(configProblemsPopup); p.cursor != 2 {
			t.Errorf("cursor = %d, want 2 (the last problem)", p.cursor)
		}
		m, _ = upd(m, keyMsg(key))
		if len(m.popups) != 0 {
			t.Errorf("%s should close the popup", key)
		}
	}
}
