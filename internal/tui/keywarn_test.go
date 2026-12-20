package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/config"
)

// configProblemsOf returns the problems in m's config problems popup.
func configProblemsOf(t *testing.T, m model) configProblems {
	t.Helper()
	p, ok := m.popups.front().(configProblemsPopup)
	if !ok {
		t.Fatalf("front popup = %T, want the config problems popup", m.popups.front())
	}
	return p.problems
}

func TestWithKeymapsListsEveryErrorInAPopup(t *testing.T) {
	m := projectsTestModel().withKeymaps(config.TUIConfig{Keymaps: strMaps(map[string]map[string]string{
		"project-tree": {"a": ":nope<CR>", "b": ":nope2<CR>", "c": ":nope3<CR>"},
	})}, "")
	if m.flash != "" {
		t.Errorf("flash = %q, want none", m.flash)
	}
	if p := configProblemsOf(t, m); len(p.errors) != 3 || p.errors[0] != `keymap: project-tree "a": unknown command "nope"` {
		t.Errorf("errors = %q", p.errors)
	}
	if m.keys == nil || m.keys.timeout <= 0 {
		t.Error("a zero timeout falls back to 1s")
	}
}

func TestNoKeymapsKeepsTheDefaults(t *testing.T) {
	m := projectsTestModel().withKeymaps(config.TUIConfig{}, "")
	if m.flash != "" || len(m.popups) != 0 {
		t.Errorf("no keymaps must not produce a flash or a popup: %q, %d popups", m.flash, len(m.popups))
	}
	m = typeKeys(m, "z.")
	if !m.left.tree.showHidden {
		t.Error("z. still toggles hidden projects with an empty keymap config")
	}
}

func TestKittyWarningWithoutTheProtocol(t *testing.T) {
	m := projectsTestModel().withKeymaps(config.TUIConfig{Keymaps: strMaps(map[string]map[string]string{"global": {"<C-S-b>": ":toggle left-sidebar<CR>"}})}, "")
	m, _ = upd(m, kittyCheckMsg{})
	if !strings.Contains(m.flash, "keymap: <C-S-b> needs a terminal with the Kitty keyboard protocol") {
		t.Errorf("flash = %q", m.flash)
	}
}

func TestKittyWarningForTheLeader(t *testing.T) {
	m := projectsTestModel().withKeymaps(config.TUIConfig{LeaderKey: "<C-S-x>"}, "")
	m, _ = upd(m, kittyCheckMsg{})
	if !strings.Contains(m.flash, `keymap: tui.leader-key "<C-S-x>" needs a terminal with the Kitty keyboard protocol`) {
		t.Errorf("flash = %q", m.flash)
	}
}

func TestNoKittyWarningWithTheProtocol(t *testing.T) {
	m := projectsTestModel().withKeymaps(config.TUIConfig{Keymaps: strMaps(map[string]map[string]string{"global": {"<C-S-b>": ":toggle left-sidebar<CR>"}})}, "")
	m, _ = upd(m, tea.KeyboardEnhancementsMsg{Flags: 1})
	m, _ = upd(m, kittyCheckMsg{})
	if strings.Contains(m.flash, "Kitty") {
		t.Errorf("flash = %q", m.flash)
	}
}

func TestEmptyHomeShowsTheProblemsPopupAndPendingKeys(t *testing.T) {
	m := homeTestModel()
	m.order = nil
	m = m.withKeymaps(config.TUIConfig{Keymaps: strMaps(map[string]map[string]string{
		"home": {"a": ":nope<CR>"}, "global": {"gr": ":refresh<CR>"},
	})}, "")
	if f := ansi.Strip(m.View().Content); !strings.Contains(f, `keymap: home "a": unknown command "nope"`) || !strings.Contains(f, "Config problems") {
		t.Errorf("the empty home list should show the problems popup:\n%s", f)
	}
	m, _ = upd(m, keyMsg("esc"))
	if len(m.popups) != 0 {
		t.Fatalf("esc should close the problems popup")
	}
	m, _ = upd(m, keyMsg("g"))
	if f := ansi.Strip(m.View().Content); !strings.Contains(f, "g…") {
		t.Errorf("the empty home list should show the pending keys:\n%s", f)
	}
}
