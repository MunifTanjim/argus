package tui

import "github.com/MunifTanjim/argus/internal/config"

// configProblems are the problems found when the user config loads. errors
// broke part of the config. warnings did not stop it, for example a
// deprecated key that still works.
type configProblems struct {
	errors, warnings []string
}

func (p configProblems) empty() bool { return len(p.errors) == 0 && len(p.warnings) == 0 }

// loadUserConfig builds the keymap and loads the theme files and init.lua.
// It returns the errors and the warnings, each in load order.
func loadUserConfig(cfg config.TUIConfig, luaPath string) (*keymap, *luaRuntime, configProblems) {
	km, errs := buildKeymap(cfg.Keymaps, cfg.KeyTimeout, cfg.LeaderKey)
	// init.lua checks appearance.theme, so the user themes load first.
	errs = append(loadUserThemes(luaPath), errs...)
	rt, luaErrs := loadLua(luaPath)
	p := configProblems{errors: append(errs, luaErrs...)}
	if rt != nil {
		p.warnings = rt.warnings
	}
	return km, rt, p
}

// ValidateConfig loads the keymaps, the theme files, and init.lua the way
// the TUI does at start, and returns every error and warning in full.
func ValidateConfig(cfg config.TUIConfig, luaPath string) (errs, warnings []string) {
	_, _, p := loadUserConfig(cfg, luaPath)
	return p.errors, p.warnings
}
