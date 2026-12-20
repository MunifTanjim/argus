package tui

import (
	"image/color"

	lipgloss "charm.land/lipgloss/v2"

	"github.com/MunifTanjim/argus/internal/theme"
)

// -- Colors ---------------------------------------------------------------
// Colors come from the theme tokens (tokens.go), which derive them from the
// terminal's palette, via initTheme.

var (
	// Text hierarchy
	ColorTextPrimary   color.Color
	ColorTextSecondary color.Color
	ColorTextDim       color.Color
	ColorTextMuted     color.Color

	// Accents
	ColorAccent   color.Color
	ColorOnAccent color.Color // text on an accent background
	ColorError    color.Color
	ColorInfo     color.Color
	ColorFocus    color.Color // aqua: the focus/selection highlight
	ColorBlocked  color.Color // yellow: a session blocked on a permission, question or plan
	ColorWaiting  color.Color // blue: a session waiting for input

	// Surfaces
	ColorBorder color.Color
	ColorUserBg color.Color // user-prompt band background

	// Session card surfaces
	ColorSurface       color.Color
	ColorSurfaceRaised color.Color
	ColorWaitingBorder color.Color
	ColorBlockedBorder color.Color
	ColorQuietTitle    color.Color // an idle or dead session's title: dimmed, but still body text
	ColorCardSurface   color.Color // a session card's fill
	ColorCardCursor    color.Color // the fill of the session card under the cursor

	// ColorTranscriptCursor is the fill of the transcript item under the
	// cursor, or theme.None for no fill (see transcriptCursorFill).
	ColorTranscriptCursor color.Color

	// Assistant accent (brand/selection markers, footers)
	ColorAssistant color.Color // red

	// Ongoing indicator
	ColorOngoing      color.Color
	ColorWorkingBadge color.Color

	// Context usage thresholds
	ColorContextOk   color.Color // green: <50%
	ColorContextWarn color.Color // yellow/orange: 50-80%
	ColorContextCrit color.Color // red: >80%

	// Permission mode pill backgrounds
	ColorPillBypass      color.Color // red: bypassPermissions
	ColorPillAcceptEdits color.Color // purple: acceptEdits
	ColorPillPlan        color.Color // green: plan

	// Search
	ColorSearchHighlightFg color.Color
	ColorSearchHighlightBg color.Color

	// Diff
	ColorDiffAdd color.Color
	ColorDiffDel color.Color

	// Git
	ColorGitBranch color.Color // green

	// Tool category colors (per-category icons in the item rows). Task is
	// indigo, Skill purple, Web teal, and Other the dim text.
	ColorToolRead  color.Color
	ColorToolEdit  color.Color
	ColorToolWrite color.Color
	ColorToolBash  color.Color
	ColorToolGrep  color.Color
	ColorToolGlob  color.Color
	ColorToolTask  color.Color
	ColorToolSkill color.Color
	ColorToolWeb   color.Color
	ColorToolOther color.Color

	// Team member colors (8 named colors assignable to subagents).
	ColorTeamBlue   color.Color
	ColorTeamGreen  color.Color
	ColorTeamRed    color.Color
	ColorTeamYellow color.Color
	ColorTeamPurple color.Color
	ColorTeamCyan   color.Color
	ColorTeamOrange color.Color
	ColorTeamPink   color.Color

	// Per-agent accent colors for the session-list agent label.
	ColorAgentClaude      color.Color
	ColorAgentCodex       color.Color
	ColorAgentAntigravity color.Color
	ColorAgentOpenCode    color.Color
	ColorAgentPi          color.Color
)

// -- Semantic text styles -----------------------------------------------------
// Safe to chain (.Width(), .Padding(), etc.): lipgloss styles are immutable
// value types, each method returns a copy.

var (
	StylePrimaryBold     lipgloss.Style
	StyleSecondary       lipgloss.Style
	StyleSecondaryBold   lipgloss.Style
	StyleDim             lipgloss.Style
	StyleMuted           lipgloss.Style
	StyleAccentBold      lipgloss.Style
	StyleBlockedBold     lipgloss.Style
	StyleErrorBold       lipgloss.Style
	StyleSearchHighlight lipgloss.Style
)

// currentTokens are the tokens the theme was last set from.
var currentTokens themeTokens

// initTheme sets every color from the theme tokens and rebuilds the styles.
// Called in Run() before Bubble Tea starts.
func initTheme(t themeTokens) {
	currentTokens = t
	codeStyle = chromaStyle(t)

	// Text hierarchy. Primary text is the terminal's own foreground.
	ColorTextPrimary = t.text
	ColorTextSecondary = t.textSecondary
	ColorTextDim = t.textDim
	ColorTextMuted = t.textMuted

	// Accents
	ColorAccent = t.accent
	ColorOnAccent = t.onAccent
	ColorError = t.errorColor
	ColorInfo = t.link
	ColorFocus = t.ov("focus", t.accent)
	ColorBlocked = t.blocked
	ColorWaiting = t.waiting

	// Surfaces
	ColorBorder = t.line
	ColorUserBg = t.ov("transcript.user_message_background", t.surface)
	ColorSurface = t.surface
	ColorSurfaceRaised = t.surfaceRaised
	surfaceBg, raisedBg = bgPrefix(t.surface), bgPrefix(t.surfaceRaised)
	ColorCardSurface = t.ov("session_card.background", t.surface)
	ColorCardCursor = t.ov("session_card.cursor_background", t.surfaceRaised)
	ColorTranscriptCursor = t.ov("transcript.cursor_background", t.surfaceRaised)
	cardSurfaceBg, cardCursorBg = bgPrefix(ColorCardSurface), bgPrefix(ColorCardCursor)
	transcriptCursorBg = ""
	if transcriptCursorFill() {
		transcriptCursorBg = bgPrefix(ColorTranscriptCursor)
	}
	ColorWaitingBorder = t.waitingBorder
	ColorBlockedBorder = t.blockedBorder
	ColorQuietTitle = t.quietTitle

	ColorAssistant = t.ov("transcript.assistant_marker", t.red)

	ColorOngoing = t.working
	ColorWorkingBadge = t.workingBadge

	ColorContextOk = t.ov("context.ok", t.success)
	ColorContextWarn = t.ov("context.warn", t.warning)
	ColorContextCrit = t.ov("context.critical", t.errorColor)

	ColorPillBypass = t.ov("permission_mode.bypass", t.red)
	ColorPillAcceptEdits = t.ov("permission_mode.accept_edits", t.purple)
	ColorPillPlan = t.ov("permission_mode.plan", t.green)

	// Search highlight: the text on the yellow is whichever of the canvas
	// and the text reads better. The middle theme and the fallback do not
	// know the yellow's RGB, so they use reverse video (see the styles below).
	ColorSearchHighlightBg = t.ov("search.highlight_background", t.yellow)
	ColorSearchHighlightFg = t.ov("search.highlight_foreground", moreReadableOn(ColorSearchHighlightBg, t.canvas, t.text))
	if t.mode != themeFull {
		ColorSearchHighlightBg = lipgloss.NoColor{}
		ColorSearchHighlightFg = lipgloss.NoColor{}
	}

	ColorDiffAdd = t.diffAdd
	ColorDiffDel = t.diffRemove

	ColorGitBranch = t.ov("git.branch", t.green)

	ColorToolRead = t.toolRead
	ColorToolEdit = t.toolEdit
	ColorToolWrite = t.toolWrite
	ColorToolBash = t.toolShell
	ColorToolGrep = t.toolSearch
	ColorToolGlob = t.toolSearch
	ColorToolTask = t.ov("tool.task", t.indigo)
	ColorToolSkill = t.ov("tool.skill", t.purple)
	ColorToolWeb = t.ov("tool.web", t.teal)
	ColorToolOther = t.ov("tool.other", t.textDim)

	ColorTeamBlue = t.ov("team.1", t.blue)
	ColorTeamGreen = t.ov("team.2", t.green)
	ColorTeamRed = t.ov("team.3", t.red)
	ColorTeamYellow = t.ov("team.4", t.yellow)
	ColorTeamPurple = t.ov("team.5", t.purple)
	ColorTeamCyan = t.ov("team.6", t.teal)
	ColorTeamOrange = t.ov("team.7", t.orange)
	ColorTeamPink = t.ov("team.8", t.pink)

	ColorAgentClaude = t.ov("agent.claude", t.orange)
	ColorAgentCodex = t.ov("agent.codex", t.green)
	ColorAgentAntigravity = t.ov("agent.antigravity", t.blue)
	ColorAgentOpenCode = t.ov("agent.opencode", t.text) // monochrome
	ColorAgentPi = t.ov("agent.pi", t.purple)

	StylePrimaryBold = lipgloss.NewStyle().Bold(true).Foreground(ColorTextPrimary)
	StyleSecondary = lipgloss.NewStyle().Foreground(ColorTextSecondary)
	StyleSecondaryBold = lipgloss.NewStyle().Bold(true).Foreground(ColorTextSecondary)
	StyleDim = lipgloss.NewStyle().Foreground(ColorTextDim)
	StyleMuted = lipgloss.NewStyle().Foreground(ColorTextMuted)
	StyleAccentBold = lipgloss.NewStyle().Bold(true).Foreground(ColorAccent)
	StyleBlockedBold = lipgloss.NewStyle().Bold(true).Foreground(ColorBlocked)
	StyleErrorBold = lipgloss.NewStyle().Bold(true).Foreground(ColorError)
	StyleSearchHighlight = lipgloss.NewStyle().Bold(true).
		Foreground(ColorSearchHighlightFg).Background(ColorSearchHighlightBg)
	if t.mode != themeFull {
		StyleSearchHighlight = lipgloss.NewStyle().Bold(true).Reverse(true)
	}
	if t.mode == themeFallback {
		// No dim colors: dim and muted text are faint.
		StyleDim = StyleDim.Faint(true)
		StyleMuted = StyleMuted.Faint(true)
	}
}

// fallbackDim reports whether c is a color with no value in the fallback
// theme, drawn faint there. The fallback has no dim colors: ColorTextDim,
// ColorTextMuted, ColorQuietTitle and ColorBorder (offline marks) are no
// color, so text in them is faint instead. Only marks, labels, icons and
// quiet titles are asked, never primary text, so every such color with no
// value in the fallback is drawn faint.
func fallbackDim(c color.Color) bool {
	_, none := c.(lipgloss.NoColor)
	return none && currentTokens.mode == themeFallback
}

// fgStyle is the style of a mark, label or quiet title in c: the color, and
// faint when fallbackDim(c).
func fgStyle(c color.Color) lipgloss.Style {
	st := lipgloss.NewStyle().Foreground(c)
	if fallbackDim(c) {
		st = st.Faint(true)
	}
	return st
}

// cardStyles are a card body's style for text in a color and its dim style.
// An offline node's card draws all text muted, as the app's 50% opacity does.
func cardStyles(offline bool) (fg func(color.Color) lipgloss.Style, dim lipgloss.Style) {
	if offline {
		muted := fgStyle(ColorTextMuted)
		return func(color.Color) lipgloss.Style { return muted }, StyleMuted
	}
	return func(c color.Color) lipgloss.Style { return lipgloss.NewStyle().Foreground(c) }, StyleDim
}

// transcriptCursorFill reports whether the transcript item under the cursor
// takes a fill: transcript.cursor_background is not none.
func transcriptCursorFill() bool { return !theme.IsNone(ColorTranscriptCursor) }
