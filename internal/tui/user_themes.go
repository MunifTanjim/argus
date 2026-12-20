package tui

import (
	"path/filepath"

	"github.com/MunifTanjim/argus/internal/theme"
)

// userThemes is what loadUserThemes read from the themes directory next to
// init.lua. themeList is userThemes.Themes(), built on first use, so a
// command that draws no theme does not parse themes.yaml. Set both with
// setUserThemes.
var (
	userThemes theme.User
	themeList  []theme.Theme
)

func setUserThemes(u theme.User) {
	userThemes = u
	themeList = nil
}

// userThemesFailed reports whether a theme file failed to load, so a theme
// that init.lua asks for can be missing.
var userThemesFailed bool

// allThemes is every theme that appearance.theme can pick: the built-in
// themes with the user's changes, then the user's new themes. Callers must
// not change the list.
func allThemes() []theme.Theme {
	if themeList == nil {
		themeList = userThemes.Themes()
	}
	return themeList
}

// loadUserThemes reads the user's theme files in the themes directory next
// to init.lua. An empty luaPath (config off) loads none. It returns one
// footer line per file that failed to load.
func loadUserThemes(luaPath string) []string {
	var user theme.User
	var errs []error
	if luaPath != "" {
		user, errs = theme.LoadDir(filepath.Join(filepath.Dir(luaPath), "themes"))
	}
	setUserThemes(user)
	userThemesFailed = len(errs) > 0
	var out []string
	for _, err := range errs {
		out = append(out, "theme: "+err.Error())
	}
	return out
}

// lookupTheme returns the variant of family id that is dark or light.
func lookupTheme(id string, dark bool) (theme.Theme, bool) {
	return theme.Find(allThemes(), id, dark)
}
