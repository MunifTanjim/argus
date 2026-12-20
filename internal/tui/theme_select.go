package tui

import (
	"image/color"
	"strings"

	"github.com/charmbracelet/colorprofile"
	"github.com/lucasb-eyer/go-colorful"

	"github.com/MunifTanjim/argus/internal/theme"
)

// themeChoice is the user's theme setting: auto, derived, or a theme id.
type themeChoice string

const (
	choiceAuto    themeChoice = theme.IDAuto
	choiceDerived themeChoice = theme.IDDerived
)

// matchThreshold is the largest CIEDE2000 distance at which a terminal color
// counts as a curated theme's color. It absorbs rounding in the terminal's
// color reply.
const matchThreshold = 2.0

// parseThemeChoice parses auto, derived, a family id (kebab-case), or the
// app's camelCase enum name of a family.
func parseThemeChoice(s string) (themeChoice, bool) {
	switch s {
	case string(choiceAuto):
		return choiceAuto, true
	case string(choiceDerived):
		return choiceDerived, true
	}
	for _, p := range allThemes() {
		if s == p.ID || s == camelCase(p.ID) {
			return themeChoice(p.ID), true
		}
	}
	return "", false
}

// camelCase turns a kebab-case id into the app's lowerCamelCase enum name.
func camelCase(id string) string {
	parts := strings.Split(id, "-")
	for i := 1; i < len(parts); i++ {
		if parts[i] != "" {
			parts[i] = strings.ToUpper(parts[i][:1]) + parts[i][1:]
		}
	}
	return strings.Join(parts, "")
}

// deltaE2000 is the CIEDE2000 distance of a and b in the usual units, where 1
// is a just-noticeable difference. go-colorful reports it scaled by 0.01.
func deltaE2000(a, b color.Color) float64 {
	ca, _ := colorful.MakeColor(a)
	cb, _ := colorful.MakeColor(b)
	return ca.DistanceCIEDE2000(cb) * 100
}

// matchCurated finds the curated theme whose terminal background and
// foreground both lie within matchThreshold of p's. The smallest sum of the
// two distances wins. On a tie, a custom theme beats the built-in theme it
// copies. Only fg and bg are needed.
func matchCurated(p termPalette) (theme.Theme, bool) {
	return nearestTheme(p, allThemes())
}

// nearestTheme is matchCurated over the themes ts.
func nearestTheme(p termPalette, ts []theme.Theme) (theme.Theme, bool) {
	if !p.hasFgBg() {
		return theme.Theme{}, false
	}
	var best theme.Theme
	found := false
	bestSum := 0.0
	for _, c := range ts {
		db := deltaE2000(p.bg, c.TerminalBg)
		df := deltaE2000(p.fg, c.TerminalFg)
		if db > matchThreshold || df > matchThreshold {
			continue
		}
		if sum := db + df; !found || sum < bestSum || (sum == bestSum && c.Custom && !best.Custom) {
			best, bestSum, found = c, sum, true
		}
	}
	return best, found
}

// themeFor picks the theme tokens for the terminal palette p. Profiles below
// 256 colors and the derived choice use deriveTokens. A family id forces that
// family, in the variant that fits the terminal's background, or in its only
// variant. Auto uses a
// curated theme when the terminal matches one. An unknown choice derives;
// callers parse it with parseThemeChoice.
func themeFor(p termPalette, profile colorprofile.Profile, choice themeChoice) themeTokens {
	if profile < colorprofile.ANSI256 || choice == choiceDerived {
		return derivedTheme(p, profile)
	}
	switch choice {
	case choiceAuto:
		if m, ok := matchCurated(p); ok {
			return curatedTokens(m, p.bg, p.fg)
		}
	default:
		if p.hasFgBg() {
			dark := relLuminance(p.bg) < 0.5
			m, ok := lookupTheme(string(choice), dark)
			if !ok {
				// A theme with one variant uses it on any background.
				m, ok = lookupTheme(string(choice), !dark)
			}
			if ok {
				return curatedTokens(m, p.bg, p.fg)
			}
		}
	}
	return derivedTheme(p, profile)
}

// derivedTheme is deriveTokens with the overrides of the user's _all and
// _derived entries.
func derivedTheme(p termPalette, profile colorprofile.Profile) themeTokens {
	t := deriveTokens(p, profile)
	return t.withOverrides(userThemes.Derived(t.dark))
}
