package tui

import (
	"go/ast"
	"go/parser"
	"go/token"
	"image/color"
	"math"
	"slices"
	"strings"
	"testing"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/palette"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/transcript"
)

// themeColors is every exported Color variable, by name.
func themeColors() map[string]*color.Color {
	return map[string]*color.Color{
		"ColorTextPrimary": &ColorTextPrimary, "ColorTextSecondary": &ColorTextSecondary,
		"ColorTextDim": &ColorTextDim, "ColorTextMuted": &ColorTextMuted,
		"ColorAccent": &ColorAccent, "ColorOnAccent": &ColorOnAccent, "ColorError": &ColorError, "ColorInfo": &ColorInfo,
		"ColorFocus": &ColorFocus, "ColorBlocked": &ColorBlocked, "ColorWaiting": &ColorWaiting,
		"ColorBorder": &ColorBorder, "ColorUserBg": &ColorUserBg,
		"ColorSurface": &ColorSurface, "ColorSurfaceRaised": &ColorSurfaceRaised, "ColorLine": &ColorLine,
		"ColorWaitingBorder": &ColorWaitingBorder, "ColorBlockedBorder": &ColorBlockedBorder,
		"ColorQuietTitle": &ColorQuietTitle, "ColorCardText": &ColorCardText,
		"ColorAssistant": &ColorAssistant, "ColorTokenHigh": &ColorTokenHigh,
		"ColorGroupThinking": &ColorGroupThinking, "ColorGroupTool": &ColorGroupTool,
		"ColorOngoing":      &ColorOngoing,
		"ColorWorkingBadge": &ColorWorkingBadge,
		"ColorContextOk":    &ColorContextOk, "ColorContextWarn": &ColorContextWarn, "ColorContextCrit": &ColorContextCrit,
		"ColorPillBypass": &ColorPillBypass, "ColorPillAcceptEdits": &ColorPillAcceptEdits, "ColorPillPlan": &ColorPillPlan,
		"ColorSearchHighlightFg": &ColorSearchHighlightFg, "ColorSearchHighlightBg": &ColorSearchHighlightBg,
		"ColorDiffAdd": &ColorDiffAdd, "ColorDiffDel": &ColorDiffDel,
		"ColorGitBranch": &ColorGitBranch,
		"ColorToolRead":  &ColorToolRead, "ColorToolEdit": &ColorToolEdit, "ColorToolWrite": &ColorToolWrite,
		"ColorToolBash": &ColorToolBash, "ColorToolGrep": &ColorToolGrep, "ColorToolGlob": &ColorToolGlob,
		"ColorToolTask": &ColorToolTask, "ColorToolSkill": &ColorToolSkill, "ColorToolWeb": &ColorToolWeb,
		"ColorToolOther": &ColorToolOther,
		"ColorTeamBlue":  &ColorTeamBlue, "ColorTeamGreen": &ColorTeamGreen, "ColorTeamRed": &ColorTeamRed,
		"ColorTeamYellow": &ColorTeamYellow, "ColorTeamPurple": &ColorTeamPurple, "ColorTeamCyan": &ColorTeamCyan,
		"ColorTeamOrange": &ColorTeamOrange, "ColorTeamPink": &ColorTeamPink,
		"ColorAgentClaude": &ColorAgentClaude, "ColorAgentCodex": &ColorAgentCodex,
		"ColorAgentAntigravity": &ColorAgentAntigravity, "ColorAgentOpenCode": &ColorAgentOpenCode,
		"ColorAgentPi": &ColorAgentPi,
	}
}

// middlePalette is a fixture with one ANSI reply missing, which gives the
// middle theme.
func middlePalette(name string) termPalette {
	p := fixture(name)
	p.ansi[3] = nil
	return p
}

func TestNoIndexedColors(t *testing.T) {
	defer setTestTheme()
	themes := map[string]themeTokens{
		"fallback": deriveTokens(termPalette{}, colorprofile.TrueColor),
	}
	for _, name := range fixtureNames() {
		themes[name] = deriveTokens(fixture(name), colorprofile.TrueColor)
		themes[name+" middle"] = deriveTokens(middlePalette(name), colorprofile.TrueColor)
	}
	for _, p := range palette.All() {
		themes[p.Name+" curated"] = curatedTokens(p, p.TerminalBg, p.TerminalFg)
	}
	for theme, tk := range themes {
		initTheme(tk)
		for name, c := range themeColors() {
			if *c == nil {
				t.Errorf("%s: %s is nil", theme, name)
			}
			if _, ok := (*c).(ansi.IndexedColor); ok {
				t.Errorf("%s: %s is %#v, an ansi.IndexedColor", theme, name, *c)
			}
		}
	}
}

// TestThemeColorsListsEveryColor keeps themeColors in step with the exported
// Color variables theme.go declares.
func TestThemeColorsListsEveryColor(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "theme.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var declared []string
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.VAR {
			continue
		}
		for _, spec := range g.Specs {
			for _, n := range spec.(*ast.ValueSpec).Names {
				if n.IsExported() && strings.HasPrefix(n.Name, "Color") {
					declared = append(declared, n.Name)
				}
			}
		}
	}
	listed := themeColors()
	for _, n := range declared {
		if _, ok := listed[n]; !ok {
			t.Errorf("themeColors lacks %s", n)
		}
	}
	for n := range listed {
		if !slices.Contains(declared, n) {
			t.Errorf("themeColors lists %s, which theme.go does not declare", n)
		}
	}
}

// cardCheck is one card rule: got must reach min.
type cardCheck struct {
	name     string
	got, min float64
}

// cardChecks applies tk and measures the session card colors against their
// targets on the terminal colors fg and bg. With C the foreground-on-background
// contrast, a fixed target T becomes min(T, 0.9*C), and a ΔL* target is scaled
// by min(1, 0.9*C/4.5). Primary text on either surface keeps 0.7*C. A middle
// theme takes its hues from the terminal, so only the colors it derives are
// checked.
func cardChecks(tk themeTokens, fg, bg color.Color) []cardCheck {
	type pair struct {
		name string
		fg   color.Color
		bg   color.Color
		min  float64
	}
	initTheme(tk)
	c := contrastRatio(fg, bg)
	limit := func(target float64) float64 { return math.Min(target, 0.9*c) }
	scale := math.Min(1, 0.9*c/4.5)
	canvas := bg

	// The card must stand off the terminal, and the selected card must stand
	// off the others.
	var out []cardCheck
	for n, s := range map[string]color.Color{"surface": ColorSurface, "raised surface": ColorSurfaceRaised, "line": ColorLine} {
		out = append(out, cardCheck{n + " vs terminal background ΔL*", math.Abs(lstar(s) - lstar(canvas)), 4 * scale})
	}
	out = append(out, cardCheck{"raised surface vs surface ΔL*", math.Abs(lstar(ColorSurfaceRaised) - lstar(ColorSurface)), 6 * scale})

	// Text: primary is body text; dim is the meta line, the time and the
	// idle mark. On the raised surface, dim text gets a lower target: the
	// cursor bar marks the selection, so the surface stays near the base. A
	// quiet title cannot read better than the text.
	pairs := []pair{
		{"primary text on surface", ColorCardText, ColorSurface, math.Min(limit(4.5), 0.7*c)},
		{"primary text on raised surface", ColorCardText, ColorSurfaceRaised, math.Min(limit(4.5), 0.7*c)},
		{"dim text on surface", ColorTextDim, ColorSurface, limit(3)},
		{"dim text on raised surface", ColorTextDim, ColorSurfaceRaised, limit(2.4)},
		{"quiet title on surface", ColorQuietTitle, ColorSurface, math.Min(limit(4.5), contrastRatio(ColorCardText, ColorSurface))},
		{"quiet title on raised surface", ColorQuietTitle, ColorSurfaceRaised, math.Min(limit(4), contrastRatio(ColorCardText, ColorSurfaceRaised))},
	}
	if tk.mode == themeFull {
		// The waiting and blocked borders carry the status in the filled
		// style.
		pairs = append(pairs,
			pair{"waiting border", ColorWaitingBorder, canvas, limit(3)},
			pair{"blocked border", ColorBlockedBorder, canvas, limit(3)},
		)
		for n, s := range map[string]color.Color{
			"working": ColorOngoing, "waiting": ColorWaiting, "blocked": ColorBlocked,
			"idle": ColorTextDim, "cursor bar": ColorFocus,
		} {
			pairs = append(pairs, pair{n + " stripe", s, canvas, limit(3)})
		}
		for n, s := range map[string]color.Color{"working": ColorOngoing, "waiting": ColorWaiting, "blocked": ColorBlocked} {
			pairs = append(pairs,
				pair{n + " mark on surface", s, ColorSurface, limit(3)},
				pair{n + " mark on raised surface", s, ColorSurfaceRaised, limit(3)},
			)
		}
	}
	for _, pr := range pairs {
		out = append(out, cardCheck{pr.name, contrastRatio(pr.fg, pr.bg), pr.min})
	}
	return out
}

// TestCardContrast holds the session card colors to the targets of
// cardChecks on every fixture palette, in the full and the middle theme.
func TestCardContrast(t *testing.T) {
	defer setTestTheme()
	for _, name := range fixtureNames() {
		for _, p := range []termPalette{fixture(name), middlePalette(name)} {
			tk := deriveTokens(p, colorprofile.TrueColor)
			theme := name + " " + tk.mode.String()
			for _, c := range cardChecks(tk, p.fg, p.bg) {
				if c.got < c.min {
					t.Errorf("%s: %s: %.2f, want ≥ %.2f", theme, c.name, c.got, c.min)
				}
			}
		}
	}
}

// curatedCardAllowed are the card rules a curated palette misses, as
// "palette: rule". The test fails on a stale entry.
var curatedCardAllowed = map[string]bool{
	// App parity: the app's surfaces sit this close to the background.
	"Gruvbox Light: surface vs terminal background ΔL*":    true,
	"Catppuccin Latte: surface vs terminal background ΔL*": true,
	"Nord Light: surface vs terminal background ΔL*":       true,
	"Nord: raised surface vs surface ΔL*":                  true,
	"Nord Light: raised surface vs surface ΔL*":            true,
	"Kanagawa Wave: raised surface vs surface ΔL*":         true,
	"Kanagawa Lotus: raised surface vs surface ΔL*":        true,
	// App parity: the raised surface override is bg1, the surface.
	"Solarized Dark: raised surface vs surface ΔL*":  true,
	"Solarized Light: raised surface vs surface ΔL*": true,
	// The palette's waiting and blocked border overrides, kept as the app
	// draws them.
	"Gruvbox: blocked border": true,
	// App parity: the app darkens the light marks to 3:1 on the canvas and
	// the surface, not the raised surface.
	"Gruvbox Light: blocked mark on raised surface":    true,
	"Catppuccin Latte: working mark on raised surface": true,
	"Catppuccin Latte: waiting mark on raised surface": true,
	"Catppuccin Latte: blocked mark on raised surface": true,
	"Tokyo Night Day: working mark on raised surface":  true,
	"Tokyo Night Day: waiting mark on raised surface":  true,
	"Tokyo Night Day: blocked mark on raised surface":  true,
	"Nord Light: working mark on raised surface":       true,
	"Nord Light: waiting mark on raised surface":       true,
	"Nord Light: blocked mark on raised surface":       true,
	"Kanagawa Lotus: working mark on raised surface":   true,
	// The terminal foreground on the palette's raised surface.
	"Catppuccin Latte: primary text on raised surface": true,
	"Tokyo Night Day: primary text on raised surface":  true,
	// The palette's dim color, which is also the idle stripe.
	"Tokyo Night: dim text on raised surface":     true,
	"Tokyo Night Day: dim text on raised surface": true,
	"Nord: dim text on surface":                   true,
	"Nord: dim text on raised surface":            true,
	"Nord: idle stripe":                           true,
	"Solarized Dark: dim text on surface":         true,
	"Solarized Dark: idle stripe":                 true,
	"Solarized Light: dim text on surface":        true,
	"Solarized Light: dim text on raised surface": true,
	"Solarized Light: idle stripe":                true,
	"Kanagawa Lotus: dim text on surface":         true,
	"Kanagawa Lotus: dim text on raised surface":  true,
	"Kanagawa Lotus: idle stripe":                 true,
	// The palette's accent, Solarized's cyan.
	"Solarized Light: cursor bar stripe": true,
}

// TestCuratedCardContrast holds the curated palettes, on their own terminal
// colors, to the card rules of TestCardContrast.
func TestCuratedCardContrast(t *testing.T) {
	defer setTestTheme()
	keys := map[string]bool{}
	for _, p := range palette.All() {
		for _, c := range cardChecks(curatedTokens(p, p.TerminalBg, p.TerminalFg), p.TerminalFg, p.TerminalBg) {
			key := p.Name + ": " + c.name
			keys[key] = true
			ok := c.got >= c.min
			switch {
			case !ok && !curatedCardAllowed[key]:
				t.Errorf("%s: %.2f, want ≥ %.2f", key, c.got, c.min)
			case ok && curatedCardAllowed[key]:
				t.Errorf("%s: %.2f passes now; remove it from curatedCardAllowed", key, c.got)
			}
		}
	}
	for k := range curatedCardAllowed {
		if !keys[k] {
			t.Errorf("curatedCardAllowed entry %q names no checked rule", k)
		}
	}
}

func TestPrimaryTextIsTerminalForeground(t *testing.T) {
	defer setTestTheme()
	p := fixture("gruvbox-light")
	initTheme(deriveTokens(p, colorprofile.TrueColor))
	for name, c := range map[string]color.Color{"ColorTextPrimary": ColorTextPrimary, "ColorCardText": ColorCardText} {
		if c != p.fg {
			t.Errorf("%s = %v, want the terminal foreground %v", name, c, p.fg)
		}
		if c == ansi.BasicColor(0) {
			t.Errorf("%s is ANSI color 0, which some light themes set to their background", name)
		}
	}
}

// A curated palette draws primary text in the terminal foreground too.
func TestCuratedPrimaryTextIsTerminalForeground(t *testing.T) {
	defer setTestTheme()
	for _, p := range palette.All() {
		initTheme(curatedTokens(p, p.TerminalBg, p.TerminalFg))
		for name, c := range map[string]color.Color{"ColorTextPrimary": ColorTextPrimary, "ColorCardText": ColorCardText} {
			if hexOf(c) != hexOf(p.TerminalFg) {
				t.Errorf("%s: %s = %s, want the terminal foreground %s", p.Name, name, hexOf(c), hexOf(p.TerminalFg))
			}
		}
	}
}

func TestAccentIsAquaWaitingIsBlue(t *testing.T) {
	defer setTestTheme()
	initTheme(deriveTokens(fixture("gruvbox"), colorprofile.TrueColor))
	if currentTokens.mode != themeFull {
		t.Fatalf("mode %v, want themeFull", currentTokens.mode)
	}
	if ColorAccent != currentTokens.accent || ColorFocus != currentTokens.accent {
		t.Errorf("ColorAccent %v, ColorFocus %v, want the accent %v", ColorAccent, ColorFocus, currentTokens.accent)
	}
	if ColorOnAccent != currentTokens.onAccent {
		t.Errorf("ColorOnAccent %v, want the onAccent token %v", ColorOnAccent, currentTokens.onAccent)
	}
	if ColorWaiting != currentTokens.waiting {
		t.Errorf("ColorWaiting %v, want the waiting token %v", ColorWaiting, currentTokens.waiting)
	}
	if got := statusColor(session.StatusAwaitingInput); got != ColorWaiting {
		t.Errorf("statusColor(awaiting input) = %v, want ColorWaiting %v", got, ColorWaiting)
	}
}

func TestMiddleModeFromFgBgOnly(t *testing.T) {
	defer setTestTheme()
	p := fixture("gruvbox")
	p.ansi = [16]color.Color{}
	initTheme(deriveTokens(p, colorprofile.TrueColor))
	if currentTokens.mode != themeMiddle {
		t.Fatalf("mode %v, want themeMiddle", currentTokens.mode)
	}
	if ColorSurface == (lipgloss.NoColor{}) {
		t.Error("ColorSurface is lipgloss.NoColor{}, want a surface derived from the foreground and background")
	}
}

// faintAt reports whether text appears in s with the faint attribute set by
// the last escape sequence before it. Color parameters (38;2;r;g;b,
// 38;5;n) are skipped, so their numbers are not taken for faint.
func faintAt(s, text string) bool {
	i := strings.Index(s, text)
	if i < 0 {
		return false
	}
	j := strings.LastIndex(s[:i], "\x1b[")
	if j < 0 {
		return false
	}
	end := strings.IndexByte(s[j:], 'm')
	if end < 0 {
		return false
	}
	ps := strings.Split(s[j+2:j+end], ";")
	for k := 0; k < len(ps); k++ {
		switch ps[k] {
		case "38", "48", "58":
			if k+1 < len(ps) && ps[k+1] == "2" {
				k += 4
			} else {
				k += 2
			}
		case "2":
			return true
		}
	}
	return false
}

// The fallback theme has no dim color, so dim and muted text are faint.
// initTheme alone sets that; initStyles keeps it.
func TestFallbackDimIsFaint(t *testing.T) {
	defer setTestTheme()
	initTheme(deriveTokens(termPalette{}, colorprofile.TrueColor))
	if currentTokens.mode != themeFallback {
		t.Fatalf("mode %v, want themeFallback", currentTokens.mode)
	}
	if !StyleDim.GetFaint() || !StyleMuted.GetFaint() {
		t.Errorf("after initTheme: StyleDim faint %v, StyleMuted faint %v, want both faint", StyleDim.GetFaint(), StyleMuted.GetFaint())
	}
	initStyles()
	if !StyleDim.GetFaint() || !dimStyle.GetFaint() {
		t.Errorf("after initStyles: StyleDim faint %v, dimStyle faint %v, want both faint", StyleDim.GetFaint(), dimStyle.GetFaint())
	}
	if ColorTextDim != (lipgloss.NoColor{}) {
		t.Errorf("ColorTextDim = %#v, want lipgloss.NoColor{}", ColorTextDim)
	}
	if s := wrapDim("dim", 10); !faintAt(s, "dim") {
		t.Errorf("wrapDim is not faint: %q", s)
	}
	clock := clockTime("2026-01-02T03:04:05Z")
	if band, _ := userBandOn(transcript.Entry{Text: "hi", Timestamp: "2026-01-02T03:04:05Z"}, false, 60, ColorUserBg); !faintAt(band, clock) {
		t.Errorf("the prompt band clock is not faint: %q", band)
	}
}

func TestFullDimIsNotFaint(t *testing.T) {
	if StyleDim.GetFaint() || StyleMuted.GetFaint() || dimStyle.GetFaint() {
		t.Error("dim styles are faint in the full theme, want the dim color")
	}
}

// The fallback and the middle theme do not know the RGB of the terminal's
// yellow, so the search highlight is reverse video. The full theme paints it.
func TestSearchHighlightIsReverseWithoutRGB(t *testing.T) {
	defer setTestTheme()
	for theme, p := range map[string]termPalette{"fallback": {}, "middle": middlePalette("gruvbox")} {
		initTheme(deriveTokens(p, colorprofile.TrueColor))
		st := StyleSearchHighlight
		if !st.GetReverse() {
			t.Errorf("%s: the search highlight is not reverse video", theme)
		}
		if _, ok := st.GetForeground().(lipgloss.NoColor); !ok {
			t.Errorf("%s: the search highlight foreground is %#v, want none", theme, st.GetForeground())
		}
		if _, ok := st.GetBackground().(lipgloss.NoColor); !ok {
			t.Errorf("%s: the search highlight background is %#v, want none", theme, st.GetBackground())
		}
	}
	initTheme(deriveTokens(fixture("gruvbox"), colorprofile.TrueColor))
	if StyleSearchHighlight.GetReverse() {
		t.Error("full: the search highlight is reverse video")
	}
	if _, ok := StyleSearchHighlight.GetBackground().(lipgloss.NoColor); ok {
		t.Error("full: the search highlight has no background")
	}
}

// inCardText reports whether text appears in s in the card text color: the
// last escape sequence before it sets that foreground, or, when the card text
// is the terminal's own foreground with no color code, sets no foreground.
func inCardText(s, text string) bool {
	i := strings.Index(s, text)
	if i < 0 {
		return false
	}
	j := strings.LastIndex(s[:i], "\x1b[")
	if _, none := ColorCardText.(lipgloss.NoColor); none {
		if j < 0 {
			return true
		}
		seq := s[j+2 : i]
		return !strings.HasPrefix(seq, "3") && !strings.HasPrefix(seq, "9") && !strings.Contains(seq, ";3") && !strings.Contains(seq, ";9")
	}
	if j < 0 {
		return false
	}
	// The foreground parameters, as Lip Gloss writes them: "38;2;r;g;b".
	sgr := strings.TrimSuffix(lipgloss.NewStyle().Foreground(ColorCardText).Render("x"), "x\x1b[m")
	want := strings.TrimSuffix(strings.TrimPrefix(sgr, "\x1b["), "m")
	return strings.Contains(s[j+2:i], want)
}

// Primary card text must not use ANSI color 0 on a light theme: some light
// themes set color 0 to their background, which hides the text.
func TestCardTextUsesTerminalForeground(t *testing.T) {
	defer setTestTheme()
	initTheme(deriveTokens(fixture("gruvbox-light"), colorprofile.TrueColor))
	for _, st := range []statusStyle{styleStripe, styleDot, styleFilled} {
		m := cardModel(st)
		s := bodySession()
		s.Status = session.StatusAwaitingInput
		for _, sel := range []bool{false, true} {
			card := m.sessionCard(s, sel, 60, false, false)
			if strings.Contains(card, "\x1b[30m") || strings.Contains(card, "\x1b[30;") || strings.Contains(card, ";30m") {
				t.Errorf("%s selected=%v: the card uses ANSI color 0: %q", st, sel, card)
			}
		}
	}
	m := cardModel(styleStripe)
	if card := m.sessionCard(blockedPerm(), false, 60, false, false); strings.Contains(card, "\x1b[30m") || strings.Contains(card, ";30m") {
		t.Errorf("blocked card uses ANSI color 0: %q", card)
	}
}
