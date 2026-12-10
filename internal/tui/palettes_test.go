package tui

import lipgloss "charm.land/lipgloss/v2"

// pal builds a terminal palette from hex strings: the foreground, the
// background, and the 16 ANSI colors.
func pal(fg, bg string, ansi [16]string) termPalette {
	p := termPalette{fg: lipgloss.Color(fg), bg: lipgloss.Color(bg)}
	for i, s := range ansi {
		p.ansi[i] = lipgloss.Color(s)
	}
	return p
}

var (
	nordAnsi = [16]string{
		"#3b4252", "#bf616a", "#a3be8c", "#ebcb8b", "#81a1c1", "#b48ead", "#88c0d0", "#e5e9f0",
		"#4c566a", "#bf616a", "#a3be8c", "#ebcb8b", "#81a1c1", "#b48ead", "#8fbcbb", "#eceff4",
	}
	nordLightAnsi = [16]string{
		"#e5e9f0", "#bf616a", "#6d8e50", "#ad7d1e", "#5e81ac", "#a5779c", "#418ea4", "#4c566a",
		"#d8dee9", "#bf616a", "#6d8e50", "#ad7d1e", "#5e81ac", "#a5779c", "#568f8e", "#2e3440",
	}
	solarizedAnsi = [16]string{
		"#073642", "#dc322f", "#859900", "#b58900", "#268bd2", "#d33682", "#2aa198", "#eee8d5",
		"#002b36", "#cb4b16", "#586e75", "#657b83", "#839496", "#6c71c4", "#93a1a1", "#fdf6e3",
	}
	xtermAnsi = [16]string{
		"#000000", "#cd0000", "#00cd00", "#cdcd00", "#0000ee", "#cd00cd", "#00cdcd", "#e5e5e5",
		"#7f7f7f", "#ff0000", "#00ff00", "#ffff00", "#5c5cff", "#ff00ff", "#00ffff", "#ffffff",
	}
)

// fixturePalettes are terminal palettes for the theme tests: the terminal
// colors of the app's palettes (app/lib/ui/theme/palettes.dart), xterm's
// default dark palette, and a plain white-background palette.
var fixturePalettes = map[string]termPalette{
	"gruvbox": pal("#ebdbb2", "#1d2021", [16]string{
		"#282828", "#cc241d", "#98971a", "#d79921", "#458588", "#b16286", "#689d6a", "#a89984",
		"#928374", "#fb4934", "#b8bb26", "#fabd2f", "#83a598", "#d3869b", "#8ec07c", "#ebdbb2",
	}),
	"gruvbox-light": pal("#3c3836", "#f9f5d7", [16]string{
		"#fbf1c7", "#cc241d", "#98971a", "#d79921", "#458588", "#b16286", "#689d6a", "#7c6f64",
		"#928374", "#9d0006", "#79740e", "#b57614", "#076678", "#8f3f71", "#427b58", "#3c3836",
	}),
	"catppuccin-mocha": pal("#cdd6f4", "#1e1e2e", [16]string{
		"#45475a", "#f38ba8", "#a6e3a1", "#f9e2af", "#89b4fa", "#f5c2e7", "#94e2d5", "#a6adc8",
		"#585b70", "#f37799", "#89d88b", "#ebd391", "#74a8fc", "#f2aede", "#6bd7ca", "#bac2de",
	}),
	"catppuccin-latte": pal("#4c4f69", "#eff1f5", [16]string{
		"#5c5f77", "#d20f39", "#40a02b", "#df8e1d", "#1e66f5", "#ea76cb", "#179299", "#acb0be",
		"#6c6f85", "#de293e", "#49af3d", "#eea02d", "#456eff", "#fe85d8", "#2d9fa8", "#bcc0cc",
	}),
	"tokyo-night": pal("#c0caf5", "#1a1b26", [16]string{
		"#15161e", "#f7768e", "#9ece6a", "#e0af68", "#7aa2f7", "#bb9af7", "#7dcfff", "#a9b1d6",
		"#414868", "#ff899d", "#9fe044", "#faba4a", "#8db0ff", "#c7a9ff", "#a4daff", "#c0caf5",
	}),
	"tokyo-night-day": pal("#3760bf", "#e1e2e7", [16]string{
		"#b4b5b9", "#f52a65", "#587539", "#8c6c3e", "#2e7de9", "#9854f1", "#007197", "#6172b0",
		"#a1a6c5", "#ff4774", "#5c8524", "#a27629", "#358aff", "#a463ff", "#007ea8", "#3760bf",
	}),
	"nord":            pal("#d8dee9", "#2e3440", nordAnsi),
	"nord-light":      pal("#2e3440", "#eceff4", nordLightAnsi),
	"solarized-dark":  pal("#839496", "#002b36", solarizedAnsi),
	"solarized-light": pal("#657b83", "#fdf6e3", solarizedAnsi),
	"kanagawa-wave": pal("#dcd7ba", "#1f1f28", [16]string{
		"#16161d", "#c34043", "#76946a", "#c0a36e", "#7e9cd8", "#957fb8", "#6a9589", "#c8c093",
		"#727169", "#e82424", "#98bb6c", "#e6c384", "#7fb4ca", "#938aa9", "#7aa89f", "#dcd7ba",
	}),
	"kanagawa-lotus": pal("#545464", "#f2ecbc", [16]string{
		"#1f1f28", "#c84053", "#6f894e", "#77713f", "#4d699b", "#b35b79", "#597b75", "#545464",
		"#8a8980", "#d7474b", "#6e915f", "#836f4a", "#6693bf", "#624c83", "#5e857a", "#43436c",
	}),
	"xterm-dark":  pal("#e5e5e5", "#000000", xtermAnsi),
	"white-light": pal("#000000", "#ffffff", xtermAnsi),
}

// fixture returns a copy of the named fixture palette, safe to modify.
func fixture(name string) termPalette {
	p, ok := fixturePalettes[name]
	if !ok {
		panic("unknown fixture palette " + name)
	}
	return p
}
