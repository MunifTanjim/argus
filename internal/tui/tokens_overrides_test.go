package tui

import (
	"fmt"
	"image/color"
	"maps"
	"strings"
	"testing"

	lipgloss "charm.land/lipgloss/v2"

	"github.com/MunifTanjim/argus/internal/theme"
)

// curatedFixtureLine is every token of curatedTokens(p) on p's own terminal
// colors, as one line.
func curatedFixtureLine(p theme.Theme) string {
	tk := curatedTokens(p, p.TerminalBg, p.TerminalFg)
	hexes := append(tokenHexes(tk), "workingBadge="+hexOf(tk.workingBadge),
		fmt.Sprintf("mode=%v", tk.mode), fmt.Sprintf("dark=%v", tk.dark))
	return strings.Join(hexes, " ")
}

// curatedFixture is curatedFixtureLine of every built-in palette, printed once
// before the TUI read the scoped overrides.
var curatedFixture = []struct {
	id   string
	dark bool
	want string
}{
	{"gruvbox", true, "canvas=#1d2021 surface=#282828 surfaceRaised=#3c3836 line=#3c3836 text=#ebdbb2 textSecondary=#d5c4a1 textDim=#928374 textMuted=#706c5c quietTitle=#bfaf93 accent=#8ec07c onAccent=#1d2021 link=#83a598 inlineCode=#b8bb26 waiting=#83a598 waitingSurface=#1f2b2c waitingBorder=#45707a blocked=#fabd2f blockedSurface=#32281d blockedBorder=#7c5f1e working=#b8bb26 errorColor=#fb4934 success=#b8bb26 warning=#fabd2f diffAdd=#b8bb26 diffRemove=#fb4934 toolRead=#83a598 toolEdit=#fabd2f toolWrite=#b8bb26 toolShell=#fe8019 toolSearch=#d3869b red=#fb4934 orange=#fe8019 yellow=#fabd2f green=#b8bb26 aqua=#8ec07c blue=#83a598 purple=#d3869b pink=#e76868 teal=#a3be51 indigo=#ab969a syntax.comment=#665c54 syntax.keyword=#d3869b syntax.str=#b8bb26 syntax.number=#fe8019 syntax.function=#83a598 syntax.builtIn=#8ec07c syntax.variable=#fb4934 syntax.tag=#bdae93 syntax.meta=#d65d0e syntax.title=#fabd2f workingBadge=#689d6a mode=full dark=true"},
	{"gruvbox", false, "canvas=#f9f5d7 surface=#fbf1c7 surfaceRaised=#ebdbb2 line=#ebdbb2 text=#3c3836 textSecondary=#504945 textDim=#928374 textMuted=#a7a391 quietTitle=#675e55 accent=#427b58 onAccent=#f9f5d7 link=#076678 inlineCode=#67620c waiting=#076678 waitingSurface=#e1e7ce waitingBorder=#5a9799 blocked=#b57614 blockedSurface=#f2e8c4 blockedBorder=#bb8227 working=#79740e errorColor=#9d0006 success=#79740e warning=#b57614 diffAdd=#79740e diffRemove=#9d0006 toolRead=#076678 toolEdit=#b57614 toolWrite=#79740e toolShell=#af3a03 toolSearch=#8f3f71 red=#9d0006 orange=#af3a03 yellow=#b57614 green=#79740e aqua=#427b58 blue=#076678 purple=#8f3f71 pink=#96203c teal=#5e7833 indigo=#4b5375 syntax.comment=#928374 syntax.keyword=#8f3f71 syntax.str=#79740e syntax.number=#af3a03 syntax.function=#076678 syntax.builtIn=#427b58 syntax.variable=#9d0006 syntax.tag=#504945 syntax.meta=#af3a03 syntax.title=#b57614 workingBadge=#79740e mode=full dark=false"},
	{"catppuccin", true, "canvas=#1e1e2e surface=#313244 surfaceRaised=#45475a line=#45475a text=#cdd6f4 textSecondary=#bac2de textDim=#7f849c textMuted=#65687e quietTitle=#a6adc8 accent=#94e2d5 onAccent=#1e1e2e link=#89b4fa inlineCode=#a6e3a1 waiting=#89b4fa waitingSurface=#292d42 waitingBorder=#546a95 blocked=#f9e2af blockedSurface=#34323b blockedBorder=#817668 working=#a6e3a1 errorColor=#f38ba8 success=#a6e3a1 warning=#f9e2af diffAdd=#a6e3a1 diffRemove=#f38ba8 toolRead=#89b4fa toolEdit=#f9e2af toolWrite=#a6e3a1 toolShell=#fab387 toolSearch=#cba6f7 red=#f38ba8 orange=#fab387 yellow=#f9e2af green=#a6e3a1 aqua=#94e2d5 blue=#89b4fa purple=#cba6f7 pink=#df99d0 teal=#9de3bb indigo=#aaadf9 syntax.comment=#9399b2 syntax.keyword=#cba6f7 syntax.str=#a6e3a1 syntax.number=#fab387 syntax.function=#89b4fa syntax.builtIn=#94e2d5 syntax.variable=#f38ba8 syntax.tag=#bac2de syntax.meta=#fab387 syntax.title=#f9e2af workingBadge=#a6e3a1 mode=full dark=true"},
	{"catppuccin", false, "canvas=#eff1f5 surface=#e6e9ef surfaceRaised=#bcc0cc line=#bcc0cc text=#4c4f69 textSecondary=#5c5f77 textDim=#6c6f85 textMuted=#85879a quietTitle=#52556e accent=#179299 onAccent=#eff1f5 link=#1e66f5 inlineCode=#245a18 waiting=#1e66f5 waitingSurface=#dae3f5 waitingBorder=#5188f5 blocked=#b97618 blockedSurface=#ede7df blockedBorder=#b97618 working=#3d9829 errorColor=#d20f39 success=#40a02b warning=#df8e1d diffAdd=#40a02b diffRemove=#d20f39 toolRead=#1e66f5 toolEdit=#df8e1d toolWrite=#40a02b toolShell=#fe640b toolSearch=#8839ef red=#d20f39 orange=#fe640b yellow=#df8e1d green=#40a02b aqua=#179299 blue=#1e66f5 purple=#8839ef pink=#ad2494 teal=#22774c indigo=#5350f2 syntax.comment=#7c7f93 syntax.keyword=#8839ef syntax.str=#40a02b syntax.number=#fe640b syntax.function=#1e66f5 syntax.builtIn=#179299 syntax.variable=#d20f39 syntax.tag=#5c5f77 syntax.meta=#fe640b syntax.title=#df8e1d workingBadge=#3d9829 mode=full dark=false"},
	{"tokyo-night", true, "canvas=#1a1b26 surface=#292e42 surfaceRaised=#3b4261 line=#3b4261 text=#c0caf5 textSecondary=#a9b1d6 textDim=#737aa2 textMuted=#5f647c quietTitle=#9ba4cd accent=#7dcfff onAccent=#1a1b26 link=#7aa2f7 inlineCode=#9ece6a waiting=#7aa2f7 waitingSurface=#24293b waitingBorder=#4f6699 blocked=#e0af68 blockedSurface=#2e2a2d blockedBorder=#7a6346 working=#9ece6a errorColor=#f7768e success=#9ece6a warning=#e0af68 diffAdd=#9ece6a diffRemove=#f7768e toolRead=#7aa2f7 toolEdit=#e0af68 toolWrite=#9ece6a toolShell=#ff9e64 toolSearch=#bb9af7 red=#f7768e orange=#ff9e64 yellow=#e0af68 green=#9ece6a aqua=#7dcfff blue=#7aa2f7 purple=#bb9af7 pink=#d988c3 teal=#8ecfb5 indigo=#9b9ef7 syntax.comment=#565f89 syntax.keyword=#9d7cd8 syntax.str=#9ece6a syntax.number=#ff9e64 syntax.function=#7aa2f7 syntax.builtIn=#7dcfff syntax.variable=#f7768e syntax.tag=#a9b1d6 syntax.meta=#ff9e64 syntax.title=#e0af68 workingBadge=#9ece6a mode=full dark=true"},
	{"tokyo-night", false, "canvas=#e1e2e7 surface=#d0d5e3 surfaceRaised=#a8aecb line=#a8aecb text=#3760bf textSecondary=#6172b0 textDim=#68709a textMuted=#718ccd quietTitle=#3860be accent=#007197 onAccent=#e1e2e7 link=#2e7de9 inlineCode=#3c4f27 waiting=#2074e8 waitingSurface=#cfd8e7 waitingBorder=#3480e9 blocked=#8c6c3e blockedSurface=#d9d6d6 blockedBorder=#987d57 working=#587539 errorColor=#eb0b4c success=#587539 warning=#8c6c3e diffAdd=#587539 diffRemove=#f52a65 toolRead=#2e7de9 toolEdit=#8c6c3e toolWrite=#587539 toolShell=#b15c00 toolSearch=#9854f1 red=#f52a65 orange=#b15c00 yellow=#8c6c3e green=#587539 aqua=#007197 blue=#2e7de9 purple=#9854f1 pink=#c73fab teal=#27665c indigo=#3a41e8 syntax.comment=#848cb5 syntax.keyword=#7847bd syntax.str=#587539 syntax.number=#b15c00 syntax.function=#2e7de9 syntax.builtIn=#007197 syntax.variable=#f52a65 syntax.tag=#6172b0 syntax.meta=#b15c00 syntax.title=#8c6c3e workingBadge=#587539 mode=full dark=false"},
	{"nord", true, "canvas=#2e3440 surface=#3b4252 surfaceRaised=#434c5e line=#434c5e text=#d8dee9 textSecondary=#d8dee9 textDim=#616e88 textMuted=#515763 quietTitle=#a9b1c2 accent=#88c0d0 onAccent=#2e3440 link=#81a1c1 inlineCode=#abc496 waiting=#81a1c1 waitingSurface=#363f4d waitingBorder=#677f98 blocked=#ebcb8b blockedSurface=#414348 blockedBorder=#887c64 working=#a3be8c errorColor=#bf616a success=#a3be8c warning=#ebcb8b diffAdd=#a3be8c diffRemove=#bf616a toolRead=#81a1c1 toolEdit=#ebcb8b toolWrite=#a3be8c toolShell=#d08770 toolSearch=#b48ead red=#bf616a orange=#d08770 yellow=#ebcb8b green=#a3be8c aqua=#88c0d0 blue=#81a1c1 purple=#b48ead pink=#ba788c teal=#96bfae indigo=#9b98b7 syntax.comment=#616e88 syntax.keyword=#81a1c1 syntax.str=#a3be8c syntax.number=#b48ead syntax.function=#88c0d0 syntax.builtIn=#8fbcbb syntax.variable=#bf616a syntax.tag=#d8dee9 syntax.meta=#5e81ac syntax.title=#ebcb8b workingBadge=#a3be8c mode=full dark=true"},
	{"nord", false, "canvas=#eceff4 surface=#e5e9f0 surfaceRaised=#d8dee9 line=#d8dee9 text=#2e3440 textSecondary=#3b4252 textDim=#4c566a textMuted=#6f747d quietTitle=#3d4555 accent=#418ea4 onAccent=#2e3440 link=#5e81ac inlineCode=#50683b waiting=#5e81ac waitingSurface=#dee4ed waitingBorder=#6d8cb3 blocked=#ad7d1e blockedSurface=#e6e4df blockedBorder=#b08228 working=#6d8e50 errorColor=#bf616a success=#6d8e50 warning=#ad7d1e diffAdd=#6d8e50 diffRemove=#bf616a toolRead=#5e81ac toolEdit=#ad7d1e toolWrite=#6d8e50 toolShell=#c66d51 toolSearch=#a5779c red=#bf616a orange=#c66d51 yellow=#ad7d1e green=#6d8e50 aqua=#418ea4 blue=#5e81ac purple=#a5779c pink=#b26c83 teal=#538875 indigo=#7f79a2 syntax.comment=#4c566a syntax.keyword=#5e81ac syntax.str=#6d8e50 syntax.number=#a5779c syntax.function=#418ea4 syntax.builtIn=#568f8e syntax.variable=#bf616a syntax.tag=#3b4252 syntax.meta=#5e81ac syntax.title=#ad7d1e workingBadge=#6d8e50 mode=full dark=false"},
	{"solarized", true, "canvas=#002b36 surface=#073642 surfaceRaised=#073642 line=#586e75 text=#839496 textSecondary=#839496 textDim=#586e75 textMuted=#436067 quietTitle=#839496 accent=#2aa198 onAccent=#002b36 link=#268bd2 inlineCode=#2ba59c waiting=#268bd2 waitingSurface=#043546 waitingBorder=#1d75ae blocked=#b58900 blockedSurface=#123431 blockedBorder=#826f0f working=#859900 errorColor=#dc322f success=#859900 warning=#b58900 diffAdd=#859900 diffRemove=#dc322f toolRead=#268bd2 toolEdit=#b58900 toolWrite=#859900 toolShell=#cb4b16 toolSearch=#6c71c4 red=#dc322f orange=#cb4b16 yellow=#b58900 green=#859900 aqua=#2aa198 blue=#268bd2 purple=#6c71c4 pink=#a4527a teal=#589d4c indigo=#497ecb syntax.comment=#586e75 syntax.keyword=#859900 syntax.str=#2aa198 syntax.number=#2aa198 syntax.function=#268bd2 syntax.builtIn=#b58900 syntax.variable=#268bd2 syntax.tag=#839496 syntax.meta=#cb4b16 syntax.title=#b58900 workingBadge=#859900 mode=full dark=true"},
	{"solarized", false, "canvas=#fdf6e3 surface=#eee8d5 surfaceRaised=#eee8d5 line=#93a1a1 text=#657b83 textSecondary=#657b83 textDim=#93a1a1 textMuted=#aab3af quietTitle=#657b83 accent=#2aa198 onAccent=#fdf6e3 link=#268bd2 inlineCode=#22837b waiting=#268bd2 waitingSurface=#e8ebe1 waitingBorder=#3b95d4 blocked=#a87f00 blockedSurface=#f6ebcc blockedBorder=#a87f00 working=#7a8c00 errorColor=#dc322f success=#859900 warning=#b58900 diffAdd=#859900 diffRemove=#dc322f toolRead=#268bd2 toolEdit=#b58900 toolWrite=#859900 toolShell=#cb4b16 toolSearch=#6c71c4 red=#dc322f orange=#cb4b16 yellow=#b58900 green=#859900 aqua=#2aa198 blue=#268bd2 purple=#6c71c4 pink=#a4527a teal=#539448 indigo=#497ecb syntax.comment=#93a1a1 syntax.keyword=#859900 syntax.str=#2aa198 syntax.number=#2aa198 syntax.function=#268bd2 syntax.builtIn=#b58900 syntax.variable=#268bd2 syntax.tag=#657b83 syntax.meta=#cb4b16 syntax.title=#b58900 workingBadge=#7a8c00 mode=full dark=false"},
	{"kanagawa", true, "canvas=#1f1f28 surface=#2a2a37 surfaceRaised=#363646 line=#363646 text=#dcd7ba textSecondary=#c8c093 textDim=#717c7c textMuted=#605e5a quietTitle=#a7aa9b accent=#7aa89f onAccent=#1f1f28 link=#7e9cd8 inlineCode=#98bb6c waiting=#7e9cd8 waitingSurface=#292c3a waitingBorder=#586a91 blocked=#e6c384 blockedSurface=#332f31 blockedBorder=#796951 working=#98bb6c errorColor=#e46876 success=#98bb6c warning=#ff9e3b diffAdd=#98bb6c diffRemove=#e46876 toolRead=#7e9cd8 toolEdit=#e6c384 toolWrite=#98bb6c toolShell=#ffa066 toolSearch=#957fb8 red=#e46876 orange=#ffa066 yellow=#e6c384 green=#98bb6c aqua=#7aa89f blue=#7e9cd8 purple=#957fb8 pink=#bd7497 teal=#89b286 indigo=#8a8ec8 syntax.comment=#727169 syntax.keyword=#957fb8 syntax.str=#98bb6c syntax.number=#d27e99 syntax.function=#7e9cd8 syntax.builtIn=#7aa89f syntax.variable=#e6c384 syntax.tag=#c8c093 syntax.meta=#e46876 syntax.title=#e6c384 workingBadge=#98bb6c mode=full dark=true"},
	{"kanagawa", false, "canvas=#f2ecbc surface=#e5ddb0 surfaceRaised=#d5cea3 line=#d5cea3 text=#545464 textSecondary=#716e61 textDim=#8a8980 textMuted=#a29f8f quietTitle=#5f5e6a accent=#597b75 onAccent=#f2ecbc link=#4d699b inlineCode=#4b5d35 waiting=#4d699b waitingSurface=#e2dfb9 waitingBorder=#7588a3 blocked=#77713f blockedSurface=#e6e0b0 blockedBorder=#8e8857 working=#6b844b errorColor=#c84053 success=#6f894e warning=#77713f diffAdd=#6f894e diffRemove=#c84053 toolRead=#4d699b toolEdit=#77713f toolWrite=#6f894e toolShell=#cc6d00 toolSearch=#624c83 red=#c84053 orange=#cc6d00 yellow=#77713f green=#6f894e aqua=#597b75 blue=#4d699b purple=#624c83 pink=#95466b teal=#5d795b indigo=#585b8f syntax.comment=#8a8980 syntax.keyword=#624c83 syntax.str=#6f894e syntax.number=#b35b79 syntax.function=#4d699b syntax.builtIn=#597b75 syntax.variable=#77713f syntax.tag=#716e61 syntax.meta=#c84053 syntax.title=#77713f workingBadge=#6b844b mode=full dark=false"},
}

func TestNoOverridesNoChange(t *testing.T) {
	if n := len(theme.All()); n != len(curatedFixture) {
		t.Fatalf("%d built-in palettes, fixture has %d", n, len(curatedFixture))
	}
	for _, w := range curatedFixture {
		p := mustLookup(t, w.id, w.dark)
		if got := curatedFixtureLine(p); got != w.want {
			t.Errorf("%s:\n got %s\nwant %s", p.Name, got, w.want)
		}
	}
}

// withOverrides returns a copy of p with the overrides set to the hex colors
// in set, on top of p's own.
func withOverrides(t *testing.T, p theme.Theme, set map[string]string) theme.Theme {
	t.Helper()
	o := theme.Overrides{}
	maps.Copy(o, p.Overrides)
	for k, v := range set {
		if _, ok := theme.LookupKey(k); !ok {
			t.Fatalf("unknown key %s", k)
		}
		if v == "none" {
			o[k] = theme.None
			continue
		}
		o[k] = lipgloss.Color(v)
	}
	p.Overrides = o
	return p
}

// tuiKeyColors are the colors each TUI key sets. Every one must equal the
// key's override.
var tuiKeyColors = map[string]func() []color.Color{
	"pink":                               func() []color.Color { return []color.Color{currentTokens.pink, ColorTeamPink} },
	"teal":                               func() []color.Color { return []color.Color{currentTokens.teal, ColorToolWeb, ColorTeamCyan} },
	"indigo":                             func() []color.Color { return []color.Color{currentTokens.indigo, ColorToolTask} },
	"surface":                            func() []color.Color { return []color.Color{ColorSurface, ColorUserBg, ColorCardSurface} },
	"surface_raised":                     func() []color.Color { return []color.Color{ColorSurfaceRaised, ColorCardCursor, ColorTranscriptCursor} },
	"line":                               func() []color.Color { return []color.Color{ColorBorder} },
	"text_secondary":                     func() []color.Color { return []color.Color{ColorTextSecondary} },
	"text_dim":                           func() []color.Color { return []color.Color{ColorTextDim, ColorToolOther} },
	"text_faint":                         func() []color.Color { return []color.Color{ColorTextMuted} },
	"quiet_title":                        func() []color.Color { return []color.Color{ColorQuietTitle} },
	"accent":                             func() []color.Color { return []color.Color{ColorAccent, ColorFocus} },
	"accent_foreground":                  func() []color.Color { return []color.Color{ColorOnAccent} },
	"link":                               func() []color.Color { return []color.Color{ColorInfo} },
	"success":                            func() []color.Color { return []color.Color{currentTokens.success, ColorContextOk} },
	"warning":                            func() []color.Color { return []color.Color{currentTokens.warning, ColorContextWarn} },
	"error":                              func() []color.Color { return []color.Color{ColorError, ColorContextCrit} },
	"status.waiting":                     func() []color.Color { return []color.Color{ColorWaiting} },
	"status.waiting_border":              func() []color.Color { return []color.Color{ColorWaitingBorder} },
	"status.blocked":                     func() []color.Color { return []color.Color{ColorBlocked} },
	"status.blocked_border":              func() []color.Color { return []color.Color{ColorBlockedBorder} },
	"status.working":                     func() []color.Color { return []color.Color{ColorOngoing} },
	"status.working_badge":               func() []color.Color { return []color.Color{ColorWorkingBadge} },
	"tool.read":                          func() []color.Color { return []color.Color{ColorToolRead} },
	"tool.edit":                          func() []color.Color { return []color.Color{ColorToolEdit} },
	"tool.write":                         func() []color.Color { return []color.Color{ColorToolWrite} },
	"tool.shell":                         func() []color.Color { return []color.Color{ColorToolBash} },
	"tool.search":                        func() []color.Color { return []color.Color{ColorToolGrep, ColorToolGlob} },
	"tool.task":                          func() []color.Color { return []color.Color{ColorToolTask} },
	"tool.skill":                         func() []color.Color { return []color.Color{ColorToolSkill} },
	"tool.web":                           func() []color.Color { return []color.Color{ColorToolWeb} },
	"tool.other":                         func() []color.Color { return []color.Color{ColorToolOther} },
	"diff.added":                         func() []color.Color { return []color.Color{ColorDiffAdd} },
	"diff.removed":                       func() []color.Color { return []color.Color{ColorDiffDel} },
	"git.branch":                         func() []color.Color { return []color.Color{ColorGitBranch} },
	"syntax.comment":                     func() []color.Color { return []color.Color{currentTokens.syntax.comment} },
	"syntax.tag":                         func() []color.Color { return []color.Color{currentTokens.syntax.tag} },
	"syntax.keyword":                     func() []color.Color { return []color.Color{currentTokens.syntax.keyword} },
	"syntax.string":                      func() []color.Color { return []color.Color{currentTokens.syntax.str} },
	"syntax.number":                      func() []color.Color { return []color.Color{currentTokens.syntax.number} },
	"syntax.title":                       func() []color.Color { return []color.Color{currentTokens.syntax.title} },
	"syntax.built_in":                    func() []color.Color { return []color.Color{currentTokens.syntax.builtIn} },
	"syntax.function":                    func() []color.Color { return []color.Color{currentTokens.syntax.function} },
	"syntax.variable":                    func() []color.Color { return []color.Color{currentTokens.syntax.variable} },
	"syntax.meta":                        func() []color.Color { return []color.Color{currentTokens.syntax.meta} },
	"syntax.inline_code":                 func() []color.Color { return []color.Color{currentTokens.inlineCode} },
	"context.ok":                         func() []color.Color { return []color.Color{ColorContextOk} },
	"context.warn":                       func() []color.Color { return []color.Color{ColorContextWarn} },
	"context.critical":                   func() []color.Color { return []color.Color{ColorContextCrit} },
	"permission_mode.bypass":             func() []color.Color { return []color.Color{ColorPillBypass} },
	"permission_mode.accept_edits":       func() []color.Color { return []color.Color{ColorPillAcceptEdits} },
	"permission_mode.plan":               func() []color.Color { return []color.Color{ColorPillPlan} },
	"agent.claude":                       func() []color.Color { return []color.Color{ColorAgentClaude} },
	"agent.codex":                        func() []color.Color { return []color.Color{ColorAgentCodex} },
	"agent.antigravity":                  func() []color.Color { return []color.Color{ColorAgentAntigravity} },
	"agent.opencode":                     func() []color.Color { return []color.Color{ColorAgentOpenCode} },
	"agent.pi":                           func() []color.Color { return []color.Color{ColorAgentPi} },
	"team.1":                             func() []color.Color { return []color.Color{ColorTeamBlue} },
	"team.2":                             func() []color.Color { return []color.Color{ColorTeamGreen} },
	"team.3":                             func() []color.Color { return []color.Color{ColorTeamRed} },
	"team.4":                             func() []color.Color { return []color.Color{ColorTeamYellow} },
	"team.5":                             func() []color.Color { return []color.Color{ColorTeamPurple} },
	"team.6":                             func() []color.Color { return []color.Color{ColorTeamCyan} },
	"team.7":                             func() []color.Color { return []color.Color{ColorTeamOrange} },
	"team.8":                             func() []color.Color { return []color.Color{ColorTeamPink} },
	"search.highlight_background":        func() []color.Color { return []color.Color{ColorSearchHighlightBg} },
	"search.highlight_foreground":        func() []color.Color { return []color.Color{ColorSearchHighlightFg} },
	"transcript.assistant_marker":        func() []color.Color { return []color.Color{ColorAssistant} },
	"transcript.user_message_background": func() []color.Color { return []color.Color{ColorUserBg} },
	"focus":                              func() []color.Color { return []color.Color{ColorFocus} },
	"transcript.cursor_background":       func() []color.Color { return []color.Color{ColorTranscriptCursor} },
	"session_card.background":            func() []color.Color { return []color.Color{ColorCardSurface} },
	"session_card.cursor_background":     func() []color.Color { return []color.Color{ColorCardCursor} },
}

// Each TUI key, set alone, takes effect on every color it and the keys that
// default to it set, on a dark and a light palette.
func TestEveryTUIKeyTakesEffect(t *testing.T) {
	defer setTestTheme()
	const want = "#123457"
	for _, k := range theme.Keys {
		if k.Clients&theme.TUI == 0 {
			if _, ok := tuiKeyColors[k.Name]; ok {
				t.Errorf("%s is not a TUI key", k.Name)
			}
			continue
		}
		get, ok := tuiKeyColors[k.Name]
		if !ok {
			t.Errorf("%s: no colors listed", k.Name)
			continue
		}
		for _, dark := range []bool{true, false} {
			p := withOverrides(t, mustLookup(t, "gruvbox", dark), map[string]string{k.Name: want})
			initTheme(curatedTokens(p, p.TerminalBg, p.TerminalFg))
			for i, c := range get() {
				if c == nil || hexOf(c) != want {
					t.Errorf("%s (dark=%v): color %d = %v, want %s", k.Name, dark, i, c, want)
				}
			}
			// status.working_badge defaults to status.working. Gruvbox dark
			// sets its own badge, so only the light pass checks the default.
			if k.Name == "status.working" && !dark {
				if p.Overrides.Get("status.working_badge") != nil {
					t.Fatal("gruvbox light sets status.working_badge: the default is not under test")
				}
				if got := hexOf(ColorWorkingBadge); got != want {
					t.Errorf("status.working (dark=false): ColorWorkingBadge = %s, want %s from the default", got, want)
				}
			}
			// On a derived theme, the user's _all and _derived overrides
			// reach the same colors.
			o := theme.Overrides{k.Name: lipgloss.Color(want)}
			initTheme(deriveTokens(derivedFixture(dark), termProfile).withOverrides(o))
			for i, c := range get() {
				if c == nil || hexOf(c) != want {
					t.Errorf("%s (derived, dark=%v): color %d = %v, want %s", k.Name, dark, i, c, want)
				}
			}
		}
	}
}

func TestCuratedOverridesApply(t *testing.T) {
	defer setTestTheme()
	set := map[string]string{
		"surface":                        "#101010",
		"line":                           "#202020",
		"text_secondary":                 "#303030",
		"status.waiting":                 "#404040",
		"tool.web":                       "#505050",
		"team.3":                         "#606060",
		"agent.claude":                   "#707070",
		"search.highlight_background":    "#808080",
		"transcript.cursor_background":   "#909090",
		"session_card.background":        "#a0a0a0",
		"session_card.cursor_background": "#b0b0b0",
		"pink":                           "#c0c0c0",
	}
	p := withOverrides(t, mustLookup(t, "gruvbox", true), set)
	initTheme(curatedTokens(p, p.TerminalBg, p.TerminalFg))
	for k, c := range map[string]color.Color{
		"surface":                        ColorSurface,
		"line":                           ColorBorder,
		"text_secondary":                 ColorTextSecondary,
		"status.waiting":                 ColorWaiting,
		"tool.web":                       ColorToolWeb,
		"team.3":                         ColorTeamRed,
		"agent.claude":                   ColorAgentClaude,
		"search.highlight_background":    ColorSearchHighlightBg,
		"transcript.cursor_background":   ColorTranscriptCursor,
		"session_card.background":        ColorCardSurface,
		"session_card.cursor_background": ColorCardCursor,
		"pink":                           ColorTeamPink,
	} {
		if got := hexOf(c); got != set[k] {
			t.Errorf("%s = %s, want %s", k, got, set[k])
		}
	}
	for name, c := range map[string]struct {
		got  string
		want color.Color
	}{
		"cardSurfaceBg":      {cardSurfaceBg, ColorCardSurface},
		"cardCursorBg":       {cardCursorBg, ColorCardCursor},
		"transcriptCursorBg": {transcriptCursorBg, ColorTranscriptCursor},
	} {
		if c.got != bgPrefix(c.want) {
			t.Errorf("%s = %q, want %q", name, c.got, bgPrefix(c.want))
		}
	}
}

// A calc takes the overridden roles as its inputs: the blocked mark on a
// light palette reaches 3:1 on the overridden surface.
func TestCalcUsesOverriddenSurface(t *testing.T) {
	const surface = "#c8b48c"
	base := mustLookup(t, "gruvbox", false)
	before := curatedTokens(base, base.TerminalBg, base.TerminalFg)
	if contrastRatio(before.blocked, lipgloss.Color(surface)) >= 3 {
		t.Fatalf("the default blocked mark already reads on %s: pick a darker surface", surface)
	}
	p := withOverrides(t, base, map[string]string{"surface": surface})
	tk := curatedTokens(p, p.TerminalBg, p.TerminalFg)
	if got := hexOf(tk.surface); got != surface {
		t.Fatalf("surface = %s, want %s", got, surface)
	}
	if r := contrastRatio(tk.blocked, tk.surface); r < 3 {
		t.Errorf("blocked %s on the overridden surface = %.2f:1, want at least 3", hexOf(tk.blocked), r)
	}
}

// A calc key's override is used as it is, without the contrast step.
func TestOverrideIsUsedAsIs(t *testing.T) {
	const waiting = "#a8d0ff" // too light for a mark on a light canvas
	p := withOverrides(t, mustLookup(t, "gruvbox", false), map[string]string{"status.waiting": waiting})
	tk := curatedTokens(p, p.TerminalBg, p.TerminalFg)
	if got := hexOf(tk.waiting); got != waiting {
		t.Errorf("waiting = %s, want the override %s as is", got, waiting)
	}
}

// Overrides exist only for curated palettes: ov falls back without them.
func TestOvWithoutOverrides(t *testing.T) {
	def := lipgloss.Color("#123456")
	if got := (themeTokens{}).ov("surface", def); got != def {
		t.Errorf("ov without overrides = %v, want the default", got)
	}
	for _, name := range []string{"xterm-dark", "gruvbox"} {
		if tk := deriveTokens(fixture(name), termProfile); tk.overrides != nil {
			t.Errorf("%s: derived tokens hold overrides", name)
		}
	}
}

// The session card overrides color the card fill and the filled style's
// border cells; the surfaces elsewhere keep the palette's.
func TestSessionCardOverrides(t *testing.T) {
	defer setTestTheme()
	p := withOverrides(t, mustLookup(t, "gruvbox", true), map[string]string{
		"session_card.background":        "#a0a0a0",
		"session_card.cursor_background": "#b0b0b0",
	})
	initTheme(curatedTokens(p, p.TerminalBg, p.TerminalFg))
	card, cursor := lipgloss.Color("#a0a0a0"), lipgloss.Color("#b0b0b0")
	for _, s := range []statusStyle{styleStripe, styleDot, styleFilled} {
		m := cardModel(s)
		f := cardFrame{mark: ColorAccent, border: ColorBorder}
		out := m.statusCard(f, []string{"a"}, 12)
		if !hasBg(out, card) || hasBg(out, ColorSurface) {
			t.Errorf("%s: the card should fill with the card background: %q", s, out)
		}
		f.selected = true
		out = m.statusCard(f, []string{"a"}, 12)
		if !hasBg(out, cursor) || hasBg(out, ColorSurfaceRaised) {
			t.Errorf("%s: the cursor's card should fill with the card cursor background: %q", s, out)
		}
	}
	m := cardModel(styleFilled)
	out := m.statusCard(cardFrame{mark: ColorAccent, border: ColorBorder}, []string{"a"}, 12)
	if !paintedOn(out, "┌", ColorBorder, card) || !paintedOn(out, "│", ColorBorder, card) {
		t.Errorf("filled: the border cells should carry the card background: %q", out)
	}
	if ColorSurface == card || ColorSurfaceRaised == cursor {
		t.Error("the card overrides must not change the palette's surfaces")
	}
}

// transcript.cursor_background colors the cursor fill of the transcript, and
// only there: the sidebar and history rows keep the raised surface.
func TestTranscriptCursorOverride(t *testing.T) {
	defer setTestTheme()
	p := withOverrides(t, mustLookup(t, "gruvbox", true), map[string]string{"transcript.cursor_background": "#909090"})
	initTheme(curatedTokens(p, p.TerminalBg, p.TerminalFg))
	fill := lipgloss.Color("#909090")
	if out := cursorGutter("abc", true, true, 20); !hasBg(out, fill) || hasBg(out, ColorSurfaceRaised) {
		t.Errorf("the transcript cursor should fill with the override: %q", out)
	}
	if out := selectedRow("abc", true, 20); !hasBg(out, ColorSurfaceRaised) || hasBg(out, fill) {
		t.Errorf("the sidebar's selected row should keep the raised surface: %q", out)
	}
	if out := gutterBlock("abc", true, true, 20); !hasBg(out, ColorSurfaceRaised) || hasBg(out, fill) {
		t.Errorf("a history row should keep the raised surface: %q", out)
	}
	p = withOverrides(t, mustLookup(t, "gruvbox", true), map[string]string{"transcript.cursor_background": "none"})
	initTheme(curatedTokens(p, p.TerminalBg, p.TerminalFg))
	if out := cursorGutter("abc", true, true, 20); hasBg(out, ColorSurfaceRaised) || !strings.Contains(out, GlyphAccentBarFocused) {
		t.Errorf("with none the cursor takes only the bar: %q", out)
	}
	if out := selectedRow("abc", true, 20); !hasBg(out, ColorSurfaceRaised) {
		t.Errorf("with none the sidebar's selected row should keep the raised surface: %q", out)
	}
}

// In the transcript view, the cursor row and a user band under the cursor
// take transcript.cursor_background, not the raised surface. Off the cursor,
// the user band keeps its surface.
func TestTranscriptCursorOverrideInView(t *testing.T) {
	defer setTestTheme()
	p := withOverrides(t, mustLookup(t, "gruvbox", true), map[string]string{"transcript.cursor_background": "#909090"})
	initTheme(curatedTokens(p, p.TerminalBg, p.TerminalFg))
	fill := lipgloss.Color("#909090")
	bar := lipgloss.NewStyle().Foreground(ColorFocus).Background(fill).Render(GlyphAccentBarFocused)
	for _, row := range []int{0, 1} { // the user band, the thinking row
		m := withTr(sessionModel(nil), func(t *transcriptComp) { t.transcript.cursor = row })
		out := paneView(m)
		if !strings.Contains(out, bar) {
			t.Errorf("row %d: the cursor bar should sit on the transcript cursor fill", row)
		}
		if !hasBg(out, fill) {
			t.Errorf("row %d: the cursor row should take the transcript cursor fill", row)
		}
		if hasBg(out, ColorSurfaceRaised) {
			t.Errorf("row %d: the cursor row should not take the raised surface", row)
		}
		if row == 0 && hasBg(out, ColorUserBg) {
			t.Errorf("row 0: the user band under the cursor should not keep its surface")
		}
		if row != 0 && !hasBg(out, ColorUserBg) {
			t.Errorf("row %d: the user band off the cursor should keep its surface", row)
		}
	}
}

// derivedFixture is a terminal palette that matches no curated theme, so its
// theme is derived.
func derivedFixture(dark bool) termPalette {
	if dark {
		return fixture("xterm-dark")
	}
	return fixture("white-light")
}

// Every key of fieldKeys is a TUI key.
func TestFieldKeysAreTUIKeys(t *testing.T) {
	for name := range fieldKeys {
		if k, ok := theme.LookupKey(name); !ok || k.Clients&theme.TUI == 0 {
			t.Errorf("%s is not a TUI key", name)
		}
	}
}
