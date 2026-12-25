package tui

import (
	"os"
	"time"

	"github.com/charmbracelet/colorprofile"
)

// themeGen increases by one each time a palette is applied, so cached rows
// drawn with an earlier theme draw again.
var themeGen int

// applyPalette sets the theme from the terminal palette p and the
// appearance.theme setting, and drops what was drawn with the previous
// theme. It runs before Bubble Tea starts, on the Bubble Tea goroutine after a
// palette change, and when argus.set changes appearance.theme.
func (m *model) applyPalette(p termPalette) {
	termProfile = m.profile
	initTheme(themeFor(p, m.profile, m.appearance.theme))
	initIcons()
	initStyles()
	m.render = newRenderCache()
	themeGen++
	m.palette = p
	m.redrawHeld()
	for _, comp := range m.main {
		if s, ok := comp.(screenComp); ok {
			m.sendTermKey(s.termID, s.setColors(p))
		}
	}
	m.restyleInputs()
}

// redrawHeld draws again what components hold already drawn: an open file's
// lines and the detail body frames.
func (m *model) redrawHeld() {
	c := &ctx{m: m}
	for i, comp := range m.main {
		switch comp := comp.(type) {
		case fileComp:
			comp.lines = comp.highlight(m)
			m.main = m.main.replaceAt(i, comp)
		case transcriptComp:
			comp.bind(c).redrawBodies()
			m.main = m.main.replaceAt(i, comp)
		}
	}
}

// startTheme queries the terminal palette and applies it. The query reads the
// terminal's replies from the tty, so it must run before Bubble Tea takes the
// terminal and enters the alt screen.
func (m *model) startTheme() {
	m.profile = detectProfile()
	m.applyPalette(queryTTY(200 * time.Millisecond))
}

// detectProfile is the color profile of stdout, where Bubble Tea draws.
func detectProfile() colorprofile.Profile {
	return colorprofile.Detect(os.Stdout, os.Environ())
}
