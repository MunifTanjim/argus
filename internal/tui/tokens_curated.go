package tui

import (
	"image/color"
	"math"

	"github.com/MunifTanjim/argus/internal/palette"
)

// curatedTokens builds the theme from a curated palette with the rules of the
// app's ArgusTokens.from (app/lib/ui/theme/tokens.dart), so the TUI draws the
// app's colors. canvas is the terminal's background and fg its foreground.
// The text is fg, not the palette's foreground, so styled and unstyled text
// draw the same color, also when the palette is forced. The TUI-only fields
// use the rules of fullTokens, applied to the palette's hues.
func curatedTokens(p palette.Palette, canvas, fg color.Color) themeTokens {
	o := p.Overrides
	t := themeTokens{
		mode:          themeFull,
		dark:          p.Dark,
		canvas:        canvas,
		surface:       p.Bg1,
		surfaceRaised: or(o.SurfaceRaised, p.Bg2),
		line:          p.Bg2,
		text:          fg,
		textSecondary: p.Fg1,
		textDim:       or(o.TextDim, p.Dim),
		idle:          p.Dim,
		red:           p.Red,
		orange:        p.Orange,
		yellow:        p.Yellow,
		green:         p.Green,
		aqua:          p.Aqua,
		blue:          p.Blue,
		purple:        p.Purple,
	}
	t.quietTitle, t.textMuted = quietAndMuted(t.text, canvas, t.surface, t.surfaceRaised, t.textDim,
		mixShare(t.text, canvas, t.textDim))

	// On light palettes the hues are too light as status marks, so the marks
	// are darkened until they reach 3:1 on the canvas and the surface.
	mark := func(c color.Color) color.Color {
		if p.Dark {
			return c
		}
		return toMark(false, c, canvas, t.surface, 3)
	}
	// The waiting and blocked borders carry the status in the filled style,
	// so without an override they take fullTokens' border rule.
	markTarget := math.Min(3, 0.9*contrastRatio(t.text, canvas))
	t.accent = or(o.Accent, p.Aqua)
	t.onAccent = moreReadableOn(t.accent, canvas, t.text)
	t.waiting = mark(p.Blue)
	t.waitingSurface = or(o.WaitingSurface, mixColor(p.Bg0, p.Blue, mixTint))
	t.waitingBorder = or(o.WaitingBorder, statusBorder(canvas, p.Blue, t.waiting, markTarget))
	t.blocked = mark(p.Yellow)
	t.blockedSurface = or(o.BlockedSurface, mixColor(p.Bg0, p.Yellow, mixTint))
	t.blockedBorder = or(o.BlockedBorder, statusBorder(canvas, p.Yellow, t.blocked, markTarget))
	t.working = mark(p.Green)
	t.workingBadge = or(o.WorkingBadge, t.working)
	t.errorColor = mark(p.Red)
	t.pink = mixColor(p.Purple, p.Red, 0.5)
	// teal and indigo take fullTokens' mark rule: lightened on a dark palette
	// and darkened on a light one, until they reach the mark target on the
	// canvas and the raised surface.
	fullMark := func(c color.Color) color.Color {
		return toMark(p.Dark, c, canvas, t.surfaceRaised, markTarget)
	}
	t.teal = fullMark(mixColor(p.Aqua, p.Green, 0.5))
	t.indigo = fullMark(mixColor(p.Blue, p.Purple, 0.5))

	setHueRoles(&t)
	t.warning = or(o.Warning, p.Yellow)
	t.thinking = or(o.Thinking, p.Yellow)
	t.syntax = syntaxTokens{
		comment:  or(o.SyntaxComment, p.Dim),
		tag:      or(o.SyntaxTag, p.Fg1),
		keyword:  or(o.SyntaxKeyword, p.Purple),
		str:      or(o.SyntaxString, p.Green),
		number:   or(o.SyntaxNumber, p.Orange),
		title:    p.Yellow,
		builtIn:  or(o.SyntaxBuiltIn, p.Aqua),
		function: or(o.SyntaxFunction, p.Blue),
		variable: or(o.SyntaxVariable, p.Red),
		meta:     or(o.SyntaxMeta, p.Orange),
	}
	t.inlineCode = inlineCodeFor(t)
	return t
}

// or returns c, or def when c is not set.
func or(c, def color.Color) color.Color {
	if c != nil {
		return c
	}
	return def
}

// mixShare is how far x lies on the way from a to b, from 0 to 1: the
// projection of x onto the line from a to b, per sRGB channel.
func mixShare(a, b, x color.Color) float64 {
	ar, ag, ab := channels(a)
	br, bg, bb := channels(b)
	xr, xg, xb := channels(x)
	dr, dg, db := br-ar, bg-ag, bb-ab
	n := dr*dr + dg*dg + db*db
	if n == 0 {
		return 0
	}
	k := ((xr-ar)*dr + (xg-ag)*dg + (xb-ab)*db) / n
	return math.Max(0, math.Min(1, k))
}
