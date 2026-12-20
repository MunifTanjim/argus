package tui

import (
	"image/color"
	"math"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/MunifTanjim/argus/internal/theme"
)

// themeMode is how much of the theme comes from the terminal's palette.
type themeMode int

const (
	// themeFull derives every color from the foreground, the background and
	// the 16 ANSI colors.
	themeFull themeMode = iota
	// themeMiddle derives text and surfaces from the foreground and the
	// background. Hues are the terminal's ANSI colors 1 to 6.
	themeMiddle
	// themeFallback sets no text or surface colors. Hues are the terminal's
	// ANSI colors 1 to 6.
	themeFallback
)

func (m themeMode) String() string {
	switch m {
	case themeFull:
		return "full"
	case themeMiddle:
		return "middle"
	default:
		return "fallback"
	}
}

// themeTokens are the TUI's colors, named by what they are for, as the app's
// ArgusTokens (app/lib/ui/theme/tokens.dart).
type themeTokens struct {
	mode themeMode
	dark bool

	canvas, surface, surfaceRaised, line           color.Color
	text, textSecondary, textDim, textMuted        color.Color
	quietTitle                                     color.Color
	accent, onAccent, link                         color.Color
	inlineCode                                     color.Color // markdown code spans, on surfaceRaised
	waiting, waitingSurface, waitingBorder         color.Color
	blocked, blockedSurface, blockedBorder         color.Color
	working, workingBadge, errorColor              color.Color
	success, warning                               color.Color
	diffAdd, diffRemove                            color.Color
	toolRead, toolEdit, toolWrite, toolShell       color.Color
	toolSearch                                     color.Color
	red, orange, yellow, green, aqua, blue, purple color.Color
	// Hues between two palette hues, for content that must not take the
	// accent (teal) or the Read tool's blue (indigo).
	pink, teal, indigo color.Color

	syntax syntaxTokens

	// overrides are the curated palette's own colors, nil for a theme
	// derived from the terminal. The keys without a field above read them in
	// initTheme (see ov).
	overrides theme.Overrides
}

// ov returns the override of the key name, or def when the theme has no such
// override.
func (t themeTokens) ov(name string, def color.Color) color.Color {
	return t.overrides.Or(name, def)
}

// fieldKeys are the TUI keys that resolve to a themeTokens field.
// withOverrides applies them. initTheme reads the other TUI keys with ov.
var fieldKeys = map[string]func(*themeTokens) *color.Color{
	"surface":               func(t *themeTokens) *color.Color { return &t.surface },
	"surface_raised":        func(t *themeTokens) *color.Color { return &t.surfaceRaised },
	"line":                  func(t *themeTokens) *color.Color { return &t.line },
	"text_secondary":        func(t *themeTokens) *color.Color { return &t.textSecondary },
	"text_dim":              func(t *themeTokens) *color.Color { return &t.textDim },
	"text_faint":            func(t *themeTokens) *color.Color { return &t.textMuted },
	"quiet_title":           func(t *themeTokens) *color.Color { return &t.quietTitle },
	"accent":                func(t *themeTokens) *color.Color { return &t.accent },
	"accent_foreground":     func(t *themeTokens) *color.Color { return &t.onAccent },
	"link":                  func(t *themeTokens) *color.Color { return &t.link },
	"success":               func(t *themeTokens) *color.Color { return &t.success },
	"warning":               func(t *themeTokens) *color.Color { return &t.warning },
	"error":                 func(t *themeTokens) *color.Color { return &t.errorColor },
	"pink":                  func(t *themeTokens) *color.Color { return &t.pink },
	"teal":                  func(t *themeTokens) *color.Color { return &t.teal },
	"indigo":                func(t *themeTokens) *color.Color { return &t.indigo },
	"status.waiting":        func(t *themeTokens) *color.Color { return &t.waiting },
	"status.waiting_border": func(t *themeTokens) *color.Color { return &t.waitingBorder },
	"status.blocked":        func(t *themeTokens) *color.Color { return &t.blocked },
	"status.blocked_border": func(t *themeTokens) *color.Color { return &t.blockedBorder },
	"status.working":        func(t *themeTokens) *color.Color { return &t.working },
	"status.working_badge":  func(t *themeTokens) *color.Color { return &t.workingBadge },
	"diff.added":            func(t *themeTokens) *color.Color { return &t.diffAdd },
	"diff.removed":          func(t *themeTokens) *color.Color { return &t.diffRemove },
	"tool.read":             func(t *themeTokens) *color.Color { return &t.toolRead },
	"tool.edit":             func(t *themeTokens) *color.Color { return &t.toolEdit },
	"tool.write":            func(t *themeTokens) *color.Color { return &t.toolWrite },
	"tool.shell":            func(t *themeTokens) *color.Color { return &t.toolShell },
	"tool.search":           func(t *themeTokens) *color.Color { return &t.toolSearch },
	"syntax.comment":        func(t *themeTokens) *color.Color { return &t.syntax.comment },
	"syntax.tag":            func(t *themeTokens) *color.Color { return &t.syntax.tag },
	"syntax.keyword":        func(t *themeTokens) *color.Color { return &t.syntax.keyword },
	"syntax.string":         func(t *themeTokens) *color.Color { return &t.syntax.str },
	"syntax.number":         func(t *themeTokens) *color.Color { return &t.syntax.number },
	"syntax.title":          func(t *themeTokens) *color.Color { return &t.syntax.title },
	"syntax.built_in":       func(t *themeTokens) *color.Color { return &t.syntax.builtIn },
	"syntax.function":       func(t *themeTokens) *color.Color { return &t.syntax.function },
	"syntax.variable":       func(t *themeTokens) *color.Color { return &t.syntax.variable },
	"syntax.meta":           func(t *themeTokens) *color.Color { return &t.syntax.meta },
	"syntax.inline_code":    func(t *themeTokens) *color.Color { return &t.inlineCode },
}

// withOverrides returns t with the overrides o: o replaces the fields of
// fieldKeys, and initTheme reads the other keys. A color that is derived
// from a replaced field does not change.
func (t themeTokens) withOverrides(o theme.Overrides) themeTokens {
	t.overrides = o
	for name, field := range fieldKeys {
		if c := o.Get(name); c != nil {
			*field(&t) = c
		}
	}
	return t
}

// syntaxTokens are the code highlighting colors.
type syntaxTokens struct {
	comment, keyword, str, number, function, builtIn, variable, tag, meta, title color.Color
}

// Mixes of the derived palette fields, as fractions of the way from one color
// to the other. The raised, dim and quiet mixes are where the search
// in baseTokens starts or stops.
const (
	mixRaised    = 0.13 // background toward foreground, at least
	mixSecondary = 0.25 // foreground toward background
	mixDim       = 0.45 // foreground toward background
	mixMuted     = 0.15 // further from textDim toward the background
	mixQuiet     = 0.5  // text toward textDim, at most
	mixTint      = 0.10 // canvas toward blue or yellow
	mixBorder    = 0.45 // canvas toward blue or yellow, at least
	mixStep      = 0.0025
)

// minThemeContrast is the lowest foreground-on-background contrast that
// derives a theme from the palette.
const minThemeContrast = 1.5

// deriveTokens builds the theme from the terminal's palette. A complete
// palette gives the full theme, a palette with only the foreground and the
// background gives the middle theme, and anything less, or a color profile
// below 256 colors, gives the fallback. A foreground below 1.5:1 on the
// background also gives the fallback: there is no room to derive surfaces.
func deriveTokens(p termPalette, profile colorprofile.Profile) themeTokens {
	switch {
	case !p.hasFgBg() || profile < colorprofile.ANSI256 || contrastRatio(p.fg, p.bg) < minThemeContrast:
		return fallbackTokens(p)
	case !p.complete():
		return middleTokens(p)
	default:
		return fullTokens(p)
	}
}

// baseTokens derives the text and surface colors from the foreground and the
// background, under the contrast rule: with C the contrast of the foreground
// on the background, a fixed target T becomes min(T, 0.9*C), a ΔL* target is
// scaled by min(1, 0.9*C/4.5), and the raised surface keeps 0.7*C for the
// foreground.
func baseTokens(fg, bg color.Color) themeTokens {
	c := contrastRatio(fg, bg)
	limit := func(target float64) float64 { return math.Min(target, 0.9*c) }
	scale := math.Min(1, 0.9*c/4.5)
	deltaL := func(a, b color.Color) float64 { return math.Abs(lstar(a) - lstar(b)) }

	// The surfaces move from the background toward the foreground until they
	// stand off the background and each other. The raised surface stops
	// where the foreground would fall below 0.7*C on it.
	kSurface := 0.0
	for kSurface < mixRaised && deltaL(mixColor(bg, fg, kSurface), bg) < 4*scale {
		kSurface += mixStep
	}
	surface := mixColor(bg, fg, kSurface)
	kRaised := math.Max(mixRaised, kSurface)
	for kRaised+mixStep <= 1 && deltaL(mixColor(bg, fg, kRaised), surface) < 6*scale &&
		contrastRatio(fg, mixColor(bg, fg, kRaised+mixStep)) >= 0.7*c {
		kRaised += mixStep
	}
	raised := mixColor(bg, fg, kRaised)

	kDim := mixDim
	for kDim > 0 && contrastRatio(mixColor(fg, bg, kDim), surface) < limit(3) {
		kDim -= mixStep
	}
	dim := mixColor(fg, bg, kDim)
	quiet, muted := quietAndMuted(fg, bg, surface, raised, dim, kDim)

	return themeTokens{
		dark:          relLuminance(bg) < 0.5,
		canvas:        bg,
		surface:       surface,
		surfaceRaised: raised,
		line:          raised,
		text:          fg,
		textSecondary: mixColor(fg, bg, mixSecondary),
		textDim:       dim,
		textMuted:     muted,
		quietTitle:    quiet,
	}
}

// quietAndMuted derives the quiet title and the muted text. dim lies dimAt
// of the way from text to bg. The quiet title is the text mixed toward dim,
// at most mixQuiet, while it still reads on both surfaces. The muted text lies
// mixMuted further than dim from the text toward the background.
func quietAndMuted(text, bg, surface, raised, dim color.Color, dimAt float64) (quiet, muted color.Color) {
	limit := func(target float64) float64 { return math.Min(target, 0.9*contrastRatio(text, bg)) }

	// The quiet title cannot read better than the text, so when the text
	// misses a target, the quiet title may be the text.
	kQuiet := mixQuiet
	reads := func(x color.Color) bool {
		return contrastRatio(x, surface) >= math.Min(limit(4.5), contrastRatio(text, surface)) &&
			contrastRatio(x, raised) >= math.Min(limit(4), contrastRatio(text, raised))
	}
	for kQuiet > 0 && !reads(mixColor(text, dim, kQuiet)) {
		kQuiet -= mixStep
	}
	return mixColor(text, dim, kQuiet), mixColor(text, bg, dimAt+mixMuted)
}

// statusBorder is the border of a waiting or blocked card. It starts at the
// canvas mixed mixBorder toward the hue, and moves toward the hue until it
// reaches target on the canvas. When the hue itself misses it, the border is
// the mark.
func statusBorder(canvas, hue, mark color.Color, target float64) color.Color {
	for k := mixBorder; k <= 1; k += mixStep {
		if b := mixColor(canvas, hue, k); contrastRatio(b, canvas) >= target {
			return b
		}
	}
	return mark
}

func fullTokens(p termPalette) themeTokens {
	t := baseTokens(p.fg, p.bg)
	t.mode = themeFull

	// Each hue is the normal or the bright slot, whichever has more contrast
	// on the canvas: usually the bright one on a dark background and the
	// darker one on a light background. This matches most of the app's
	// palettes, which take Gruvbox's bright hues and Catppuccin's normal ones.
	hue := func(i int) color.Color {
		c, b := p.ansi[i], p.ansi[i+8]
		if contrastRatio(b, t.canvas) > contrastRatio(c, t.canvas) {
			return b
		}
		return c
	}
	t.red, t.green, t.yellow, t.blue, t.purple, t.aqua = hue(1), hue(2), hue(3), hue(4), hue(5), hue(6)
	t.orange = mixColor(t.red, t.yellow, 0.5)
	t.pink = mixColor(t.purple, t.red, 0.5)

	// On a light background the hues are too light as status marks, so the
	// marks are darkened. On a dark background a mark that still misses its
	// target, in both the normal and the bright slot, is lightened. The
	// surfaces lie between the canvas and the raised surface, so a mark that
	// reads on those two reads on all three.
	markTarget := math.Min(3, 0.9*contrastRatio(t.text, t.canvas))
	mark := func(c color.Color) color.Color {
		return toMark(t.dark, c, t.canvas, t.surfaceRaised, markTarget)
	}
	t.accent = mark(t.aqua)
	t.onAccent = moreReadableOn(t.accent, t.canvas, t.text)
	t.waiting = mark(t.blue)
	t.waitingSurface = mixColor(t.canvas, t.blue, mixTint)
	t.waitingBorder = statusBorder(t.canvas, t.blue, t.waiting, markTarget)
	t.blocked = mark(t.yellow)
	t.blockedSurface = mixColor(t.canvas, t.yellow, mixTint)
	t.blockedBorder = statusBorder(t.canvas, t.yellow, t.blocked, markTarget)
	t.teal = mark(mixColor(t.aqua, t.green, 0.5))
	t.indigo = mark(mixColor(t.blue, t.purple, 0.5))
	t.working = mark(t.green)
	t.workingBadge = t.working
	t.errorColor = mark(t.red)
	setHueRoles(&t)
	t.inlineCode = inlineCodeFor(t)
	return t
}

func middleTokens(p termPalette) themeTokens {
	t := baseTokens(p.fg, p.bg)
	t.mode = themeMiddle
	setANSIHues(&t)
	// The hues are unknown, so the tints fall back to the surface, and the
	// darker of the canvas and the text goes on the accent.
	t.waitingSurface = t.surface
	t.blockedSurface = t.surface
	t.onAccent = t.text
	if relLuminance(t.canvas) < relLuminance(t.text) {
		t.onAccent = t.canvas
	}
	return t
}

func fallbackTokens(p termPalette) themeTokens {
	none := lipgloss.NoColor{}
	t := themeTokens{
		mode:           themeFallback,
		dark:           p.bg == nil || relLuminance(p.bg) < 0.5,
		canvas:         none,
		surface:        none,
		surfaceRaised:  none,
		line:           none,
		text:           none,
		textSecondary:  none,
		textDim:        none,
		textMuted:      none,
		quietTitle:     none,
		onAccent:       none,
		waitingSurface: none,
		blockedSurface: none,
	}
	setANSIHues(&t)
	return t
}

// setANSIHues sets the hues to the terminal's ANSI colors 1 to 6. The middle
// theme and the fallback have no RGB values for these, so they cannot mix
// hues and some hues share a color: orange is yellow, pink is purple, teal is
// aqua (the accent), and indigo is blue.
func setANSIHues(t *themeTokens) {
	t.red, t.green, t.yellow = lipgloss.Color("1"), lipgloss.Color("2"), lipgloss.Color("3")
	t.blue, t.purple, t.aqua = lipgloss.Color("4"), lipgloss.Color("5"), lipgloss.Color("6")
	t.orange = t.yellow
	t.pink, t.teal, t.indigo = t.purple, t.aqua, t.blue
	t.accent = t.aqua
	t.waiting, t.waitingBorder = t.blue, t.blue
	t.blocked, t.blockedBorder = t.yellow, t.yellow
	t.working = t.green
	t.workingBadge = t.working
	t.errorColor = t.red
	setHueRoles(t)
}

// setHueRoles sets the roles that take a palette hue as it is, as
// ArgusTokens.from does.
func setHueRoles(t *themeTokens) {
	t.link = t.blue
	t.success = t.green
	t.warning = t.yellow
	t.diffAdd = t.green
	t.diffRemove = t.red
	t.toolRead = t.blue
	t.toolEdit = t.yellow
	t.toolWrite = t.green
	t.toolShell = t.orange
	t.toolSearch = t.purple
	t.syntax = syntaxTokens{
		comment:  t.textDim,
		keyword:  t.purple,
		str:      t.green,
		number:   t.orange,
		function: t.blue,
		builtIn:  t.aqua,
		variable: t.red,
		tag:      t.textSecondary,
		meta:     t.orange,
		title:    t.yellow,
	}
	t.inlineCode = t.syntax.str
}
