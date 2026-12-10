package tui

import (
	"image/color"

	lipgloss "charm.land/lipgloss/v2"
)

// StyledIcon pairs an icon glyph with its default foreground color.
// Requires a Nerd Font patched terminal font (e.g. JetBrains Mono Nerd Font).
// Ported from kylesnowschwartz/tail-claude icons.go.
type StyledIcon struct {
	Glyph string
	Color color.Color
	Faint bool // a dim icon in the fallback theme, which has no dim colors
}

// markIcon is an icon in a dim or status color c, faint when c is a dim
// color of the fallback theme (see fallbackDim).
func markIcon(glyph string, c color.Color) StyledIcon {
	return StyledIcon{Glyph: glyph, Color: c, Faint: fallbackDim(c)}
}

func (s StyledIcon) style() lipgloss.Style {
	st := lipgloss.NewStyle().Foreground(s.Color)
	if s.Faint {
		st = st.Faint(true)
	}
	return st
}

// Render returns the icon styled with its default color.
func (s StyledIcon) Render() string {
	return s.style().Render(s.Glyph)
}

// RenderBold returns the icon styled bold with its default color.
func (s StyledIcon) RenderBold() string {
	return s.style().Bold(true).Render(s.Glyph)
}

// WithColor returns the icon styled with an override color.
func (s StyledIcon) WithColor(c color.Color) string {
	return lipgloss.NewStyle().Foreground(c).Render(s.Glyph)
}

// Shared glyphs, named so reuse is explicit. Unicode escapes guard against silent
// corruption by LLM tools.
const (
	glyphRobot        = "\U000F167A" // nf-md-robot_outline
	glyphRobotSolid   = "\U000F06A9" // nf-md-robot
	glyphWrench       = "\U000F0BE0" // nf-md-wrench_outline
	glyphFolderSearch = "\U000F0968" // nf-md-folder_search
	glyphPenNib       = "\uEE75"     // nf-fa-pen_nib
	glyphTerminal     = "\uF120"     // nf-fa-terminal

	glyphSidebarLeft     = "\uEBF3" // nf-cod-layout_sidebar_left
	glyphSidebarLeftOff  = "\uEC02" // nf-cod-layout_sidebar_left_off
	glyphSidebarRight    = "\uEBF4" // nf-cod-layout_sidebar_right
	glyphSidebarRightOff = "\uEC00" // nf-cod-layout_sidebar_right_off

	glyphClose = "\uEA76" // nf-cod-close

	glyphShield   = "\U000F0498" // nf-md-shield_outline
	glyphHelp     = "\U000F02D7" // nf-md-help_circle_outline
	glyphDocument = "\U000F0219" // nf-md-file_document_outline
	glyphBell     = "\U000F009C" // nf-md-bell_outline
)

// brandGlyphs are the title icons that a click on the icon cycles through.
var brandGlyphs = []string{
	glyphRobotSolid,
	"\U000F169D", // nf-md-robot_angry
	"\U000F169F", // nf-md-robot_confused
	"\U000F16A1", // nf-md-robot_dead
	"\U000F16A3", // nf-md-robot_excited
	"\U000F1719", // nf-md-robot_happy
	"\U000F16A5", // nf-md-robot_love
	"\U000F16A7", // nf-md-robot_off
}

// toolIcons groups per-category icons for the tool item rows.
type toolIcons struct {
	Err   StyledIcon
	Ok    StyledIcon
	Read  StyledIcon
	Edit  StyledIcon
	Write StyledIcon
	Bash  StyledIcon
	Grep  StyledIcon
	Glob  StyledIcon
	Task  StyledIcon
	Todo  StyledIcon
	Skill StyledIcon
	Web   StyledIcon
	Misc  StyledIcon
}

// taskIcons groups status glyphs for task/subagent state.
type taskIcons struct {
	Done    StyledIcon
	Active  StyledIcon
	Pending StyledIcon
}

// iconSet holds every TUI icon, grouped by domain. Codepoints from Font Awesome
// and Material Design.
type iconSet struct {
	Branch       StyledIcon
	Chat         StyledIcon
	Claude       StyledIcon
	Clock        StyledIcon
	Collapsed    StyledIcon
	Dot          StyledIcon
	DrillDown    StyledIcon
	Ellipsis     StyledIcon
	Expanded     StyledIcon
	Collapse     StyledIcon // folds an expanded run back up (its bottom edge)
	Folder       StyledIcon
	Help         StyledIcon
	Memory       StyledIcon
	Node         StyledIcon
	Home         StyledIcon
	Phone        StyledIcon
	Pin          StyledIcon
	Repo         StyledIcon
	Hidden       StyledIcon
	Output       StyledIcon
	Selected     StyledIcon
	Session      StyledIcon
	Shell        StyledIcon
	Signed       StyledIcon
	Skill        StyledIcon
	Subagent     StyledIcon
	ShellRunning StyledIcon
	System       StyledIcon
	SystemErr    StyledIcon
	Teammate     StyledIcon
	Thinking     StyledIcon
	Token        StyledIcon
	Unsigned     StyledIcon
	User         StyledIcon
	Workflow     StyledIcon
	Tool         toolIcons
	Task         taskIcons
}

// Icon is the single source of truth for all TUI icons.
// Initialized by initIcons() after initTheme() resolves colors.
var Icon iconSet

// Plain glyphs -- used as raw strings (never styled via StyledIcon).
const (
	GlyphHRule            = "─"      // box drawing horizontal (compact separators)
	GlyphAccentBarFocused = "▌"      // cursor gutter
	GlyphBeadFull         = "\uEABC" // nf-cod-circle (activity indicator bead)
)

// SpinnerFrames is a 10-frame braille spinner used for ongoing indicators.
var SpinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// initIcons builds all icon values from resolved theme colors; call after initTheme.
// Glyphs use explicit Unicode escapes: Nerd Font PUA codepoints are easily dropped
// when LLM tools round-trip the file.
func initIcons() {
	Icon = iconSet{
		Branch:       StyledIcon{Glyph: "\uF418", Color: ColorGitBranch}, // nf-oct-git_branch
		Chat:         markIcon("\uF086", ColorTextDim),                   // nf-fa-comments
		Claude:       StyledIcon{Glyph: glyphRobotSolid, Color: ColorInfo},
		Clock:        markIcon("\uF017", ColorTextDim),                       // nf-fa-clock
		Collapsed:    markIcon("\uF054", ColorTextDim),                       // nf-fa-chevron_right
		Dot:          markIcon("·", ColorTextMuted),                          // middle dot
		DrillDown:    StyledIcon{Glyph: "\uF061", Color: ColorAccent},        // nf-fa-arrow_right
		Ellipsis:     markIcon("…", ColorTextDim),                            // horizontal ellipsis
		Expanded:     StyledIcon{Glyph: "\uF078", Color: ColorTextPrimary},   // nf-fa-chevron_down
		Collapse:     StyledIcon{Glyph: "\uF077", Color: ColorTextPrimary},   // nf-fa-chevron_up
		Folder:       markIcon("\U000F024B", ColorTextDim),                   // nf-md-folder
		Output:       StyledIcon{Glyph: "\U000F0182", Color: ColorAccent},    // nf-md-comment_outline
		Selected:     StyledIcon{Glyph: "│", Color: ColorAccent},             // box drawing vertical
		Help:         StyledIcon{Glyph: "\U000F02D7", Color: ColorAccent},    // nf-md-help_circle_outline
		Memory:       markIcon("\U000F01C0", ColorTextDim),                   // nf-md-book_open_variant
		Node:         StyledIcon{Glyph: "\uF233", Color: ColorTextSecondary}, // nf-fa-server
		Home:         StyledIcon{Glyph: "\U000F02DC", Color: ColorAccent},    // nf-md-home
		Phone:        StyledIcon{Glyph: "\U000F011C", Color: ColorAccent},    // nf-md-cellphone
		Pin:          StyledIcon{Glyph: "\U000F0403", Color: ColorAccent},    // nf-md-pin
		Repo:         StyledIcon{Glyph: "\uF401", Color: ColorTextSecondary}, // nf-oct-repo
		Hidden:       markIcon("\U000F0209", ColorTextMuted),                 // nf-md-eye_off
		Session:      markIcon("\U000F0237", ColorTextDim),                   // nf-md-fingerprint
		Shell:        StyledIcon{Glyph: glyphTerminal, Color: ColorToolBash},
		Signed:       StyledIcon{Glyph: "✓", Color: ColorContextOk},
		Skill:        StyledIcon{Glyph: "\uF19D", Color: ColorToolSkill}, // nf-fa-graduation_cap
		Subagent:     StyledIcon{Glyph: glyphRobot, Color: ColorAccent},
		ShellRunning: StyledIcon{Glyph: glyphTerminal, Color: ColorAccent},
		System:       markIcon(glyphTerminal, ColorTextMuted),
		SystemErr:    StyledIcon{Glyph: "\uF06A", Color: ColorError}, // nf-fa-circle_exclamation
		Teammate:     StyledIcon{Glyph: glyphRobot, Color: ColorAccent},
		Thinking:     markIcon("\uF0EB", ColorTextDim), // nf-fa-lightbulb
		Token:        markIcon("\uEDE8", ColorTextDim), // nf-fa-coins
		Unsigned:     StyledIcon{Glyph: "!", Color: ColorContextWarn},
		User:         StyledIcon{Glyph: "\uF007", Color: ColorTextSecondary}, // nf-fa-user
		Workflow:     StyledIcon{Glyph: "\U000F01FF", Color: ColorAccent},    // nf-md-sitemap
		Tool: toolIcons{
			Err:   StyledIcon{Glyph: glyphWrench, Color: ColorError},
			Ok:    markIcon(glyphWrench, ColorTextDim),
			Read:  StyledIcon{Glyph: "\uE28B", Color: ColorToolRead}, // nf-fae-book_open_o
			Edit:  StyledIcon{Glyph: glyphPenNib, Color: ColorToolEdit},
			Write: StyledIcon{Glyph: glyphPenNib, Color: ColorToolWrite},
			Bash:  StyledIcon{Glyph: glyphWrench, Color: ColorToolBash},
			Grep:  StyledIcon{Glyph: glyphFolderSearch, Color: ColorToolGrep},
			Glob:  StyledIcon{Glyph: glyphFolderSearch, Color: ColorToolGlob},
			Task:  StyledIcon{Glyph: glyphRobot, Color: ColorToolTask},
			Todo:  StyledIcon{Glyph: "\U000F0755", Color: ColorToolEdit}, // nf-md-format_list_checks
			Skill: StyledIcon{Glyph: "", Color: ColorToolSkill},         // nf-fa-graduation_cap
			Web:   StyledIcon{Glyph: "\U000F059F", Color: ColorToolWeb},  // nf-md-web
			Misc:  markIcon(glyphWrench, ColorToolOther),
		},
		Task: taskIcons{
			Done:    StyledIcon{Glyph: "\U000F0133", Color: ColorOngoing}, // nf-md-checkbox_marked_circle
			Active:  StyledIcon{Glyph: "\U000F0996", Color: ColorAccent},  // nf-md-progress_clock
			Pending: markIcon("\U000F0130", ColorTextMuted),               // nf-md-checkbox_blank_circle_outline
		},
	}
}

func toolDisplayName(agent, name string) string {
	if meta, ok := lookupTool(agent, name); ok && meta.display != "" {
		return meta.display
	}
	return name
}

func toolIcon(agent, name string, isError bool) StyledIcon {
	if isError {
		return Icon.Tool.Err
	}
	if meta, ok := lookupTool(agent, name); ok {
		return categoryIcon(meta.category)
	}
	return Icon.Tool.Misc
}
