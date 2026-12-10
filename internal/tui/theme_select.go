package tui

import (
	"image/color"
	"strings"

	"github.com/charmbracelet/colorprofile"
	"github.com/lucasb-eyer/go-colorful"

	"github.com/MunifTanjim/argus/internal/palette"
)

// paletteChoice is the user's theme setting: auto, derived, or a palette family id.
type paletteChoice string

const (
	choiceAuto    paletteChoice = "auto"
	choiceDerived paletteChoice = "derived"
)

// matchThreshold is the largest CIEDE2000 distance at which a terminal color
// counts as a curated palette's color. It absorbs rounding in the terminal's
// color reply.
const matchThreshold = 2.0

// parsePaletteChoice parses auto, derived, a family id (kebab-case), or the
// app's camelCase enum name of a family.
func parsePaletteChoice(s string) (paletteChoice, bool) {
	switch s {
	case string(choiceAuto):
		return choiceAuto, true
	case string(choiceDerived):
		return choiceDerived, true
	}
	for _, p := range palette.All() {
		if s == p.ID || s == camelCase(p.ID) {
			return paletteChoice(p.ID), true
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

// matchCurated finds the curated palette whose terminal background and
// foreground both lie within matchThreshold of p's. The smallest sum of the
// two distances wins. Only fg and bg are needed.
func matchCurated(p termPalette) (palette.Palette, bool) {
	return nearestPalette(p, palette.All())
}

// nearestPalette is matchCurated over the palettes ps.
func nearestPalette(p termPalette, ps []palette.Palette) (palette.Palette, bool) {
	if !p.hasFgBg() {
		return palette.Palette{}, false
	}
	var best palette.Palette
	found := false
	bestSum := 0.0
	for _, c := range ps {
		db := deltaE2000(p.bg, c.TerminalBg)
		df := deltaE2000(p.fg, c.TerminalFg)
		if db > matchThreshold || df > matchThreshold {
			continue
		}
		if sum := db + df; !found || sum < bestSum {
			best, bestSum, found = c, sum, true
		}
	}
	return best, found
}

// themeFor picks the theme tokens for the terminal palette p. Profiles below
// 256 colors and the derived choice use deriveTokens. A family id forces that
// family, in the variant that fits the terminal's background. Auto uses a
// curated palette when the terminal matches one. An unknown choice derives;
// callers parse it with parsePaletteChoice.
func themeFor(p termPalette, profile colorprofile.Profile, choice paletteChoice) themeTokens {
	if profile < colorprofile.ANSI256 || choice == choiceDerived {
		return deriveTokens(p, profile)
	}
	switch choice {
	case choiceAuto:
		if m, ok := matchCurated(p); ok {
			return curatedTokens(m, p.bg, p.fg)
		}
	default:
		if p.hasFgBg() {
			if m, ok := palette.Lookup(string(choice), relLuminance(p.bg) < 0.5); ok {
				return curatedTokens(m, p.bg, p.fg)
			}
		}
	}
	return deriveTokens(p, profile)
}
