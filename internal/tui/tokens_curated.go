package tui

import (
	"image/color"
	"math"

	"github.com/MunifTanjim/argus/internal/theme"
)

// curatedTokens builds the theme from a curated palette with the rules of the
// app's ArgusTokens.from (app/lib/ui/theme/tokens.dart), so the TUI draws the
// app's colors. canvas is the terminal's background and fg its foreground.
// The text is fg, not the palette's foreground, so styled and unstyled text
// draw the same color, also when the palette is forced. The TUI-only fields
// use the rules of fullTokens, applied to the palette's hues.
func curatedTokens(p theme.Theme, canvas, fg color.Color) themeTokens {
	o := p.Overrides
	// The roles resolve from the overrides first, so the calcs below take
	// the overridden roles as inputs. A calc key's override is used as it
	// is, without the calc's contrast step.
	t := themeTokens{
		mode:          themeFull,
		dark:          p.Dark,
		canvas:        canvas,
		surface:       o.Or("surface", p.Bg1),
		surfaceRaised: o.Or("surface_raised", p.Bg2),
		line:          o.Or("line", p.Bg2),
		text:          fg,
		textSecondary: o.Or("text_secondary", p.Fg1),
		textDim:       o.Or("text_dim", p.Dim),
		red:           p.Red,
		orange:        p.Orange,
		yellow:        p.Yellow,
		green:         p.Green,
		aqua:          p.Aqua,
		blue:          p.Blue,
		purple:        p.Purple,
		overrides:     o,
	}
	quiet, muted := quietAndMuted(t.text, canvas, t.surface, t.surfaceRaised, t.textDim,
		mixShare(t.text, canvas, t.textDim))
	t.quietTitle = o.Or("quiet_title", quiet)
	t.textMuted = o.Or("text_faint", muted)

	// On light palettes the hues are too light as status marks, so the marks
	// are darkened until they reach 3:1 on the canvas and the surface.
	mark := func(name string, c color.Color) color.Color {
		if v := o.Get(name); v != nil {
			return v
		}
		if p.Dark {
			return c
		}
		return toMark(false, c, canvas, t.surface, 3)
	}
	// The waiting and blocked borders carry the status in the filled style,
	// so without an override they take fullTokens' border rule.
	markTarget := math.Min(3, 0.9*contrastRatio(t.text, canvas))
	t.accent = o.Or("accent", p.Aqua)
	t.onAccent = o.Or("accent_foreground", moreReadableOn(t.accent, canvas, t.text))
	t.waiting = mark("status.waiting", p.Blue)
	// keys.go marks the surface keys App-only. The TUI still reads them, so
	// built-in palettes that set them keep their TUI tokens. No TUI view
	// draws these two tokens.
	t.waitingSurface = o.Or("status.waiting_surface", mixColor(p.Bg0, p.Blue, mixTint))
	t.waitingBorder = o.Or("status.waiting_border", statusBorder(canvas, p.Blue, t.waiting, markTarget))
	t.blocked = mark("status.blocked", p.Yellow)
	t.blockedSurface = o.Or("status.blocked_surface", mixColor(p.Bg0, p.Yellow, mixTint))
	t.blockedBorder = o.Or("status.blocked_border", statusBorder(canvas, p.Yellow, t.blocked, markTarget))
	t.working = mark("status.working", p.Green)
	t.workingBadge = o.Or("status.working_badge", t.working)
	t.errorColor = mark("error", p.Red)
	t.pink = o.Or("pink", mixColor(p.Purple, p.Red, 0.5))
	// teal and indigo take fullTokens' mark rule: lightened on a dark palette
	// and darkened on a light one, until they reach the mark target on the
	// canvas and the raised surface.
	fullMark := func(name string, c color.Color) color.Color {
		return o.Or(name, toMark(p.Dark, c, canvas, t.surfaceRaised, markTarget))
	}
	t.teal = fullMark("teal", mixColor(p.Aqua, p.Green, 0.5))
	t.indigo = fullMark("indigo", mixColor(p.Blue, p.Purple, 0.5))

	setHueRoles(&t)
	// The app takes these two from the palette, not from the overridden
	// roles.
	t.syntax.comment, t.syntax.tag = p.Dim, p.Fg1
	t = t.withOverrides(o)
	t.inlineCode = o.Or("syntax.inline_code", inlineCodeFor(t))
	return t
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
