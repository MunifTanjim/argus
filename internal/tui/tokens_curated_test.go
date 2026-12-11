package tui

import (
	"fmt"
	"image/color"
	"math"
	"sort"
	"strings"
	"testing"

	lipgloss "charm.land/lipgloss/v2"

	"github.com/MunifTanjim/argus/internal/palette"
)

// tokenHexes lists every color of t as "name=#rrggbb", in field order.
func tokenHexes(t themeTokens) []string {
	s := t.syntax
	fields := []struct {
		name string
		c    color.Color
	}{
		{"canvas", t.canvas}, {"surface", t.surface}, {"surfaceRaised", t.surfaceRaised}, {"line", t.line},
		{"text", t.text}, {"textSecondary", t.textSecondary}, {"textDim", t.textDim}, {"textMuted", t.textMuted},
		{"quietTitle", t.quietTitle}, {"accent", t.accent}, {"onAccent", t.onAccent}, {"link", t.link},
		{"inlineCode", t.inlineCode}, {"waiting", t.waiting}, {"waitingSurface", t.waitingSurface},
		{"waitingBorder", t.waitingBorder}, {"blocked", t.blocked}, {"blockedSurface", t.blockedSurface},
		{"blockedBorder", t.blockedBorder}, {"working", t.working}, {"idle", t.idle}, {"errorColor", t.errorColor},
		{"success", t.success}, {"warning", t.warning}, {"diffAdd", t.diffAdd}, {"diffRemove", t.diffRemove},
		{"thinking", t.thinking}, {"toolRead", t.toolRead}, {"toolEdit", t.toolEdit}, {"toolWrite", t.toolWrite},
		{"toolShell", t.toolShell}, {"toolSearch", t.toolSearch}, {"red", t.red}, {"orange", t.orange},
		{"yellow", t.yellow}, {"green", t.green}, {"aqua", t.aqua}, {"blue", t.blue}, {"purple", t.purple},
		{"pink", t.pink}, {"teal", t.teal}, {"indigo", t.indigo},
		{"syntax.comment", s.comment}, {"syntax.keyword", s.keyword}, {"syntax.str", s.str},
		{"syntax.number", s.number}, {"syntax.function", s.function}, {"syntax.builtIn", s.builtIn},
		{"syntax.variable", s.variable}, {"syntax.tag", s.tag}, {"syntax.meta", s.meta}, {"syntax.title", s.title},
	}
	out := make([]string, len(fields))
	for i, f := range fields {
		v := "<nil>"
		if f.c != nil {
			v = hexOf(f.c)
		}
		out[i] = f.name + "=" + v
	}
	return out
}

func mustLookup(t *testing.T, id string, dark bool) palette.Palette {
	t.Helper()
	p, ok := palette.Lookup(id, dark)
	if !ok {
		t.Fatalf("no palette %s (dark=%v)", id, dark)
	}
	return p
}

// within1 reports whether a and b differ by at most one unit per channel.
func within1(a, b color.Color) bool {
	ar, ag, ab := channels(a)
	br, bg, bb := channels(b)
	d := func(x, y float64) bool { return x-y <= 1 && y-x <= 1 }
	return d(ar, br) && d(ag, bg) && d(ab, bb)
}

// The app's test/ui/theme/tokens_test.dart holds the same values ("gruvbox
// dark tokens the TUI ports"), so a rule change in either client fails a test.
func TestCuratedGruvboxDark(t *testing.T) {
	tk := curatedTokens(mustLookup(t, "gruvbox", true), lipgloss.Color("#1d2021"), lipgloss.Color("#ebdbb2"))
	if tk.mode != themeFull {
		t.Errorf("mode = %v, want full", tk.mode)
	}
	if !tk.dark {
		t.Error("dark = false, want true")
	}
	for _, c := range []struct {
		name string
		got  color.Color
		want string
	}{
		{"surface", tk.surface, "#282828"},
		{"surfaceRaised", tk.surfaceRaised, "#3c3836"},
		{"line", tk.line, "#3c3836"},
		{"text", tk.text, "#ebdbb2"},
		{"textSecondary", tk.textSecondary, "#d5c4a1"},
		{"textDim", tk.textDim, "#928374"},
		{"idle", tk.idle, "#928374"},
		{"accent", tk.accent, "#8ec07c"},
		{"waiting", tk.waiting, "#83a598"},
		{"working", tk.working, "#b8bb26"},
		{"workingBadge", tk.workingBadge, "#689d6a"},
		{"blocked", tk.blocked, "#fabd2f"},
		{"errorColor", tk.errorColor, "#fb4934"},
		{"link", tk.link, "#83a598"},
		{"toolShell", tk.toolShell, "#fe8019"},
		{"syntax.title", tk.syntax.title, "#fabd2f"},
	} {
		if got := hexOf(c.got); got != c.want {
			t.Errorf("%s = %s, want %s", c.name, got, c.want)
		}
	}
}

// The app's ArgusTokens.from(p) marks for the light palettes, printed once
// from a flutter test. The app's test/ui/theme/tokens_test.dart holds the
// same values ("light marks the TUI ports").
func TestCuratedLightMarksMatchApp(t *testing.T) {
	want := []struct {
		id                                string
		waiting, working, blocked, errorC string
	}{
		{"gruvbox", "#076678", "#79740e", "#b57614", "#9d0006"},
		{"catppuccin", "#1e66f5", "#3d9829", "#b97618", "#d20f39"},
		{"tokyo-night", "#2074e8", "#587539", "#8c6c3e", "#eb0b4c"},
		{"nord", "#5e81ac", "#6d8e50", "#ad7d1e", "#bf616a"},
		{"solarized", "#268bd2", "#7a8c00", "#a87f00", "#dc322f"},
		{"kanagawa", "#4d699b", "#6b844b", "#77713f", "#c84053"},
	}
	for _, w := range want {
		p := mustLookup(t, w.id, false)
		tk := curatedTokens(p, p.TerminalBg, p.TerminalFg)
		for _, c := range []struct {
			name string
			got  color.Color
			want string
		}{
			{"waiting", tk.waiting, w.waiting},
			{"working", tk.working, w.working},
			{"blocked", tk.blocked, w.blocked},
			{"errorColor", tk.errorColor, w.errorC},
		} {
			if !within1(c.got, lipgloss.Color(c.want)) {
				t.Errorf("%s light %s = %s, want %s (±1)", w.id, c.name, hexOf(c.got), c.want)
			}
		}
	}
}

func TestCuratedOverrides(t *testing.T) {
	nord := mustLookup(t, "nord", true)
	tk := curatedTokens(nord, nord.TerminalBg, nord.TerminalFg)
	for _, c := range []struct {
		name string
		got  color.Color
		want string
	}{
		{"builtIn", tk.syntax.builtIn, "#8fbcbb"},
		{"function", tk.syntax.function, "#88c0d0"},
		{"keyword", tk.syntax.keyword, "#81a1c1"},
		{"meta", tk.syntax.meta, "#5e81ac"},
		{"number", tk.syntax.number, "#b48ead"},
		// Not overridden: the defaults.
		{"comment", tk.syntax.comment, "#616e88"},
		{"str", tk.syntax.str, "#a3be8c"},
		{"tag", tk.syntax.tag, "#d8dee9"},
		{"variable", tk.syntax.variable, "#bf616a"},
		{"title", tk.syntax.title, "#ebcb8b"},
	} {
		if got := hexOf(c.got); got != c.want {
			t.Errorf("nord syntax.%s = %s, want %s", c.name, got, c.want)
		}
	}

	lotus := mustLookup(t, "kanagawa", false)
	if got := hexOf(curatedTokens(lotus, lotus.TerminalBg, lotus.TerminalFg).syntax.meta); got != "#c84053" {
		t.Errorf("kanagawa lotus syntax.meta = %s, want #c84053", got)
	}
}

func TestCuratedCanvasIsTerminal(t *testing.T) {
	canvas := lipgloss.Color("#123456")
	for _, p := range palette.All() {
		if got := curatedTokens(p, canvas, p.TerminalFg).canvas; got != canvas {
			t.Errorf("%s: canvas = %v, want the argument %v", p.Name, got, canvas)
		}
	}
}

// The derived tokens, recorded from the code before quietAndMuted was
// extracted from baseTokens.
var baseTokensBefore = map[string]string{
	"catppuccin-latte": "canvas=#eff1f5 surface=#e3e5eb surfaceRaised=#d1d3db line=#d1d3db text=#4c4f69 textSecondary=#75788c textDim=#808295 textMuted=#989baa quietTitle=#5f6279 accent=#158389 onAccent=#eff1f5 link=#1e66f5 inlineCode=#29681c waiting=#1e66f5 waitingSurface=#dae3f5 waitingBorder=#5188f5 blocked=#a46915 blockedSurface=#ede7df blockedBorder=#a46915 working=#368624 idle=#808295 errorColor=#d20f39 success=#40a02b warning=#df8e1d diffAdd=#40a02b diffRemove=#d20f39 thinking=#df8e1d toolRead=#1e66f5 toolEdit=#df8e1d toolWrite=#40a02b toolShell=#d94f2b toolSearch=#ea76cb red=#d20f39 orange=#d94f2b yellow=#df8e1d green=#40a02b aqua=#179299 blue=#1e66f5 purple=#ea76cb pink=#de4382 teal=#268555 indigo=#7b63de syntax.comment=#808295 syntax.keyword=#ea76cb syntax.str=#40a02b syntax.number=#d94f2b syntax.function=#1e66f5 syntax.builtIn=#179299 syntax.variable=#d20f39 syntax.tag=#75788c syntax.meta=#d94f2b syntax.title=#df8e1d",
	"catppuccin-mocha": "canvas=#1e1e2e surface=#262737 surfaceRaised=#353648 line=#353648 text=#cdd6f4 textSecondary=#a1a8c3 textDim=#7e839b textMuted=#64687d quietTitle=#a6adc8 accent=#94e2d5 onAccent=#1e1e2e link=#89b4fa inlineCode=#a6e3a1 waiting=#89b4fa waitingSurface=#292d42 waitingBorder=#546a95 blocked=#f9e2af blockedSurface=#34323b blockedBorder=#817668 working=#a6e3a1 idle=#7e839b errorColor=#f38ba8 success=#a6e3a1 warning=#f9e2af diffAdd=#a6e3a1 diffRemove=#f38ba8 thinking=#f9e2af toolRead=#89b4fa toolEdit=#f9e2af toolWrite=#a6e3a1 toolShell=#f6b7ac toolSearch=#f5c2e7 red=#f38ba8 orange=#f6b7ac yellow=#f9e2af green=#a6e3a1 aqua=#94e2d5 blue=#89b4fa purple=#f5c2e7 pink=#f4a7c8 teal=#9de3bb indigo=#bfbbf1 syntax.comment=#7e839b syntax.keyword=#f5c2e7 syntax.str=#a6e3a1 syntax.number=#f6b7ac syntax.function=#89b4fa syntax.builtIn=#94e2d5 syntax.variable=#f38ba8 syntax.tag=#a1a8c3 syntax.meta=#f6b7ac syntax.title=#f9e2af",
	"gruvbox":          "canvas=#1d2021 surface=#272928 surfaceRaised=#383834 line=#383834 text=#ebdbb2 textSecondary=#b8ac8e textDim=#8e8771 textMuted=#6f6b5b quietTitle=#bdb192 accent=#8ec07c onAccent=#1d2021 link=#83a598 inlineCode=#b8bb26 waiting=#83a598 waitingSurface=#272d2d waitingBorder=#596e67 blocked=#fabd2f blockedSurface=#333022 blockedBorder=#806727 working=#b8bb26 idle=#8e8771 errorColor=#fb4934 success=#b8bb26 warning=#fabd2f diffAdd=#b8bb26 diffRemove=#fb4934 thinking=#fabd2f toolRead=#83a598 toolEdit=#fabd2f toolWrite=#b8bb26 toolShell=#fb8332 toolSearch=#d3869b red=#fb4934 orange=#fb8332 yellow=#fabd2f green=#b8bb26 aqua=#8ec07c blue=#83a598 purple=#d3869b pink=#e76868 teal=#a3be51 indigo=#ab969a syntax.comment=#8e8771 syntax.keyword=#d3869b syntax.str=#b8bb26 syntax.number=#fb8332 syntax.function=#83a598 syntax.builtIn=#8ec07c syntax.variable=#fb4934 syntax.tag=#b8ac8e syntax.meta=#fb8332 syntax.title=#fabd2f",
	"gruvbox-light":    "canvas=#f9f5d7 surface=#ede9cd surfaceRaised=#dbd7be line=#dbd7be text=#3c3836 textSecondary=#6b675e textDim=#898578 textMuted=#a6a290 quietTitle=#635f57 accent=#427b58 onAccent=#f9f5d7 link=#076678 inlineCode=#625e0b waiting=#076678 waitingSurface=#e1e7ce waitingBorder=#5a9799 blocked=#a56c12 blockedSurface=#f2e8c4 blockedBorder=#bb8227 working=#79740e idle=#898578 errorColor=#9d0006 success=#79740e warning=#b57614 diffAdd=#79740e diffRemove=#9d0006 thinking=#b57614 toolRead=#076678 toolEdit=#b57614 toolWrite=#79740e toolShell=#a93b0d toolSearch=#8f3f71 red=#9d0006 orange=#a93b0d yellow=#b57614 green=#79740e aqua=#427b58 blue=#076678 purple=#8f3f71 pink=#96203c teal=#5e7833 indigo=#4b5375 syntax.comment=#898578 syntax.keyword=#8f3f71 syntax.str=#79740e syntax.number=#a93b0d syntax.function=#076678 syntax.builtIn=#427b58 syntax.variable=#9d0006 syntax.tag=#6b675e syntax.meta=#a93b0d syntax.title=#b57614",
	"kanagawa-lotus":   "canvas=#f2ecbc surface=#e6e0b5 surfaceRaised=#d3ceab line=#d3ceab text=#545464 textSecondary=#7c7a7a textDim=#807e7c textMuted=#98958a quietTitle=#5f5e6a accent=#577872 onAccent=#f2ecbc link=#4d699b inlineCode=#4b5d35 waiting=#4d699b waitingSurface=#e2dfb9 waitingBorder=#7588a3 blocked=#77713f blockedSurface=#e6e0b0 blockedBorder=#8e8857 working=#627945 idle=#807e7c errorColor=#c84053 success=#6f894e warning=#77713f diffAdd=#6f894e diffRemove=#c84053 thinking=#77713f toolRead=#4d699b toolEdit=#77713f toolWrite=#6f894e toolShell=#a05949 toolSearch=#624c83 red=#c84053 orange=#a05949 yellow=#77713f green=#6f894e aqua=#597b75 blue=#4d699b purple=#624c83 pink=#95466b teal=#5d795b indigo=#585b8f syntax.comment=#807e7c syntax.keyword=#624c83 syntax.str=#6f894e syntax.number=#a05949 syntax.function=#4d699b syntax.builtIn=#597b75 syntax.variable=#c84053 syntax.tag=#7c7a7a syntax.meta=#a05949 syntax.title=#77713f",
	"kanagawa-wave":    "canvas=#1f1f28 surface=#28282f surfaceRaised=#38373b line=#38373b text=#dcd7ba textSecondary=#ada996 textDim=#878478 textMuted=#6b6962 quietTitle=#b2ae99 accent=#7aa89f onAccent=#1f1f28 link=#7fb4ca inlineCode=#98bb6c waiting=#7fb4ca waitingSurface=#292e38 waitingBorder=#526e7d blocked=#e6c384 blockedSurface=#332f31 blockedBorder=#796951 working=#98bb6c idle=#878478 errorColor=#eb4040 success=#98bb6c warning=#e6c384 diffAdd=#98bb6c diffRemove=#e82424 thinking=#e6c384 toolRead=#7fb4ca toolEdit=#e6c384 toolWrite=#98bb6c toolShell=#e77454 toolSearch=#938aa9 red=#e82424 orange=#e77454 yellow=#e6c384 green=#98bb6c aqua=#7aa89f blue=#7fb4ca purple=#938aa9 pink=#be5767 teal=#89b286 indigo=#899fba syntax.comment=#878478 syntax.keyword=#938aa9 syntax.str=#98bb6c syntax.number=#e77454 syntax.function=#7fb4ca syntax.builtIn=#7aa89f syntax.variable=#e82424 syntax.tag=#ada996 syntax.meta=#e77454 syntax.title=#e6c384",
	"nord":             "canvas=#2e3440 surface=#373d48 surfaceRaised=#454b56 line=#454b56 text=#d8dee9 textSecondary=#aeb4bf textDim=#8c929d textMuted=#727884 quietTitle=#b2b8c3 accent=#88c0d0 onAccent=#2e3440 link=#81a1c1 inlineCode=#a8c293 waiting=#81a1c1 waitingSurface=#363f4d waitingBorder=#677f98 blocked=#ebcb8b blockedSurface=#414348 blockedBorder=#887c64 working=#a3be8c idle=#8c929d errorColor=#cd838b success=#a3be8c warning=#ebcb8b diffAdd=#a3be8c diffRemove=#bf616a thinking=#ebcb8b toolRead=#81a1c1 toolEdit=#ebcb8b toolWrite=#a3be8c toolShell=#d5967b toolSearch=#b48ead red=#bf616a orange=#d5967b yellow=#ebcb8b green=#a3be8c aqua=#88c0d0 blue=#81a1c1 purple=#b48ead pink=#ba788c teal=#96bfae indigo=#9b98b7 syntax.comment=#8c929d syntax.keyword=#b48ead syntax.str=#a3be8c syntax.number=#d5967b syntax.function=#81a1c1 syntax.builtIn=#88c0d0 syntax.variable=#bf616a syntax.tag=#aeb4bf syntax.meta=#d5967b syntax.title=#ebcb8b",
	"nord-light":       "canvas=#eceff4 surface=#e0e3e9 surfaceRaised=#cfd2d9 line=#cfd2d9 text=#2e3440 textSecondary=#5e636d textDim=#7d828b textMuted=#9a9ea6 quietTitle=#565b66 accent=#3a7e92 onAccent=#eceff4 link=#5e81ac inlineCode=#4a6036 waiting=#5478a4 waitingSurface=#dee4ed waitingBorder=#6d8cb3 blocked=#976d1a blockedSurface=#e6e4df blockedBorder=#b08228 working=#607e47 idle=#7d828b errorColor=#bb5660 success=#6d8e50 warning=#ad7d1e diffAdd=#6d8e50 diffRemove=#bf616a thinking=#ad7d1e toolRead=#5e81ac toolEdit=#ad7d1e toolWrite=#6d8e50 toolShell=#b66f44 toolSearch=#a5779c red=#bf616a orange=#b66f44 yellow=#ad7d1e green=#6d8e50 aqua=#418ea4 blue=#5e81ac purple=#a5779c pink=#b26c83 teal=#4d7e6c indigo=#77709c syntax.comment=#7d828b syntax.keyword=#a5779c syntax.str=#6d8e50 syntax.number=#b66f44 syntax.function=#5e81ac syntax.builtIn=#418ea4 syntax.variable=#bf616a syntax.tag=#5e636d syntax.meta=#b66f44 syntax.title=#ad7d1e",
	"solarized-dark":   "canvas=#002b36 surface=#0b343e surfaceRaised=#1b414a line=#1b414a text=#839496 textSecondary=#627a7e textDim=#657c80 textMuted=#516c71 quietTitle=#839496 accent=#93a1a1 onAccent=#002b36 link=#839496 inlineCode=#97ad00 waiting=#839496 waitingSurface=#0d3640 waitingBorder=#5b7478 blocked=#b58900 blockedSurface=#123431 blockedBorder=#826f0f working=#859900 idle=#657c80 errorColor=#e6571c success=#859900 warning=#b58900 diffAdd=#859900 diffRemove=#cb4b16 thinking=#b58900 toolRead=#839496 toolEdit=#b58900 toolWrite=#859900 toolShell=#c06a0b toolSearch=#6c71c4 red=#cb4b16 orange=#c06a0b yellow=#b58900 green=#859900 aqua=#93a1a1 blue=#839496 purple=#6c71c4 pink=#9c5e6d teal=#8c9d51 indigo=#7a84ae syntax.comment=#657c80 syntax.keyword=#6c71c4 syntax.str=#859900 syntax.number=#c06a0b syntax.function=#839496 syntax.builtIn=#93a1a1 syntax.variable=#cb4b16 syntax.tag=#627a7e syntax.meta=#c06a0b syntax.title=#b58900",
	"solarized-light":  "canvas=#fdf6e3 surface=#f1ecdc surfaceRaised=#e0ded1 line=#e0ded1 text=#657b83 textSecondary=#8b9a9b textDim=#798b90 textMuted=#909e9e quietTitle=#657b83 accent=#248b83 onAccent=#fdf6e3 link=#268bd2 inlineCode=#586e75 waiting=#2482c5 waitingSurface=#e8ebe1 waitingBorder=#3b95d4 blocked=#657b83 blockedSurface=#eeead9 blockedBorder=#819295 working=#586e75 idle=#798b90 errorColor=#dc322f success=#586e75 warning=#657b83 diffAdd=#586e75 diffRemove=#dc322f thinking=#657b83 toolRead=#268bd2 toolEdit=#657b83 toolWrite=#586e75 toolShell=#a15759 toolSearch=#d33682 red=#dc322f orange=#a15759 yellow=#657b83 green=#586e75 aqua=#2aa198 blue=#268bd2 purple=#d33682 pink=#d83459 teal=#418887 indigo=#7d61aa syntax.comment=#798b90 syntax.keyword=#d33682 syntax.str=#586e75 syntax.number=#a15759 syntax.function=#268bd2 syntax.builtIn=#2aa198 syntax.variable=#dc322f syntax.tag=#8b9a9b syntax.meta=#a15759 syntax.title=#657b83",
	"tokyo-night":      "canvas=#1a1b26 surface=#222330 surfaceRaised=#303241 line=#303241 text=#c0caf5 textSecondary=#979ec1 textDim=#757b98 textMuted=#5c6179 quietTitle=#9ba3c7 accent=#a4daff onAccent=#1a1b26 link=#8db0ff inlineCode=#9fe044 waiting=#8db0ff waitingSurface=#262a3c waitingBorder=#546693 blocked=#faba4a blockedSurface=#302b2a blockedBorder=#7f6336 working=#9fe044 idle=#757b98 errorColor=#ff899d success=#9fe044 warning=#faba4a diffAdd=#9fe044 diffRemove=#ff899d thinking=#faba4a toolRead=#8db0ff toolEdit=#faba4a toolWrite=#9fe044 toolShell=#fda274 toolSearch=#c7a9ff red=#ff899d orange=#fda274 yellow=#faba4a green=#9fe044 aqua=#a4daff blue=#8db0ff purple=#c7a9ff pink=#e399ce teal=#a2dda2 indigo=#aaadff syntax.comment=#757b98 syntax.keyword=#c7a9ff syntax.str=#9fe044 syntax.number=#fda274 syntax.function=#8db0ff syntax.builtIn=#a4daff syntax.variable=#ff899d syntax.tag=#979ec1 syntax.meta=#fda274 syntax.title=#faba4a",
	"tokyo-night-day":  "canvas=#e1e2e7 surface=#d3d8e4 surfaceRaised=#bfc8df line=#bfc8df text=#3760bf textSecondary=#6281c9 textDim=#5678c6 textMuted=#708ccc quietTitle=#3760bf accent=#007197 onAccent=#e1e2e7 link=#2e7de9 inlineCode=#49602f waiting=#176adc waitingSurface=#cfd8e7 waitingBorder=#3480e9 blocked=#88693c blockedSurface=#d9d6d6 blockedBorder=#987d57 working=#587539 idle=#5678c6 errorColor=#da0a47 success=#587539 warning=#8c6c3e diffAdd=#587539 diffRemove=#f52a65 thinking=#8c6c3e toolRead=#2e7de9 toolEdit=#8c6c3e toolWrite=#587539 toolShell=#c14b52 toolSearch=#9854f1 red=#f52a65 orange=#c14b52 yellow=#8c6c3e green=#587539 aqua=#007197 blue=#2e7de9 purple=#9854f1 pink=#c73fab teal=#2c7368 indigo=#555ceb syntax.comment=#5678c6 syntax.keyword=#9854f1 syntax.str=#587539 syntax.number=#c14b52 syntax.function=#2e7de9 syntax.builtIn=#007197 syntax.variable=#f52a65 syntax.tag=#6281c9 syntax.meta=#c14b52 syntax.title=#8c6c3e",
	"white-light":      "canvas=#ffffff surface=#f3f3f3 surfaceRaised=#dedede line=#dedede text=#000000 textSecondary=#404040 textDim=#737373 textMuted=#999999 quietTitle=#3a3a3a accent=#008d8d onAccent=#000000 link=#0000ee inlineCode=#007100 waiting=#0000ee waitingSurface=#e6e6fd waitingBorder=#8989f7 blocked=#808000 blockedSurface=#fafae6 blockedBorder=#808000 working=#009200 idle=#737373 errorColor=#cd0000 success=#00cd00 warning=#cdcd00 diffAdd=#00cd00 diffRemove=#cd0000 thinking=#cdcd00 toolRead=#0000ee toolEdit=#cdcd00 toolWrite=#00cd00 toolShell=#cd6700 toolSearch=#cd00cd red=#cd0000 orange=#cd6700 yellow=#cdcd00 green=#00cd00 aqua=#00cdcd blue=#0000ee purple=#cd00cd pink=#cd0067 teal=#009048 indigo=#6700de syntax.comment=#737373 syntax.keyword=#cd00cd syntax.str=#00cd00 syntax.number=#cd6700 syntax.function=#0000ee syntax.builtIn=#00cdcd syntax.variable=#cd0000 syntax.tag=#404040 syntax.meta=#cd6700 syntax.title=#cdcd00",
	"xterm-dark":       "canvas=#000000 surface=#0f0f0f surfaceRaised=#1e1e1e line=#1e1e1e text=#e5e5e5 textSecondary=#acacac textDim=#7e7e7e textMuted=#5c5c5c quietTitle=#b2b2b2 accent=#00ffff onAccent=#000000 link=#5c5cff inlineCode=#00ff00 waiting=#5c5cff waitingSurface=#09091a waitingBorder=#4848c6 blocked=#ffff00 blockedSurface=#1a1a00 blockedBorder=#737300 working=#00ff00 idle=#7e7e7e errorColor=#ff0000 success=#00ff00 warning=#ffff00 diffAdd=#00ff00 diffRemove=#ff0000 thinking=#ffff00 toolRead=#5c5cff toolEdit=#ffff00 toolWrite=#00ff00 toolShell=#ff8000 toolSearch=#ff00ff red=#ff0000 orange=#ff8000 yellow=#ffff00 green=#00ff00 aqua=#00ffff blue=#5c5cff purple=#ff00ff pink=#ff0080 teal=#00ff80 indigo=#ae2eff syntax.comment=#7e7e7e syntax.keyword=#ff00ff syntax.str=#00ff00 syntax.number=#ff8000 syntax.function=#5c5cff syntax.builtIn=#00ffff syntax.variable=#ff0000 syntax.tag=#acacac syntax.meta=#ff8000 syntax.title=#ffff00",
}

func TestBaseTokensUnchanged(t *testing.T) {
	names := make([]string, 0, len(baseTokensBefore))
	for n := range baseTokensBefore {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		got := strings.Join(tokenHexes(fullTokens(fixture(n))), " ")
		if got != baseTokensBefore[n] {
			t.Errorf("%s tokens changed:\n got %s\nwant %s", n, got, baseTokensBefore[n])
		}
	}
}

// Contrast minimums, as the app's test/ui/theme/contrast_test.dart: 4.5 for
// body text, 3 for dim text and status marks.
const (
	curatedBodyText = 4.5
	curatedUIMark   = 3.0
)

// curatedAllowed are the app's known failures, as "palette token
// background". The test fails on a stale entry.
var curatedAllowed = map[string]bool{
	// Upstream comment gray and float-border gray.
	"Kanagawa Lotus textDim canvas":        true,
	"Kanagawa Lotus textDim surface":       true,
	"Kanagawa Lotus textSecondary canvas":  true,
	"Kanagawa Lotus textSecondary surface": true,
	// Upstream nord11 and the brightened nord3 comment color.
	"Nord error surface":   true,
	"Nord textDim canvas":  true,
	"Nord textDim surface": true,
	// Solarized is low contrast by design.
	"Solarized Dark error surface":         true,
	"Solarized Dark textDim canvas":        true,
	"Solarized Dark textDim surface":       true,
	"Solarized Dark textSecondary surface": true,
	// The TUI's text is the terminal foreground, Solarized's base0 and
	// base00, not the app's base1 and base01. TUI only.
	"Solarized Dark text surface":           true,
	"Solarized Light text canvas":           true,
	"Solarized Light text surface":          true,
	"Solarized Light textDim canvas":        true,
	"Solarized Light textDim surface":       true,
	"Solarized Light textSecondary canvas":  true,
	"Solarized Light textSecondary surface": true,
	// Upstream fg is 4.52 on bg, and fg_dark is lower.
	"Tokyo Night Day text surface":          true,
	"Tokyo Night Day textSecondary canvas":  true,
	"Tokyo Night Day textSecondary surface": true,
}

type contrastPair struct {
	key          string
	ratio, floor float64
}

func curatedPairs(p palette.Palette) []contrastPair {
	tk := curatedTokens(p, p.TerminalBg, p.TerminalFg)
	floors := []struct {
		name  string
		c     color.Color
		floor float64
	}{
		{"text", tk.text, curatedBodyText},
		{"textSecondary", tk.textSecondary, curatedBodyText},
		{"textDim", tk.textDim, curatedUIMark},
		{"blocked", tk.blocked, curatedUIMark},
		{"waiting", tk.waiting, curatedUIMark},
		{"working", tk.working, curatedUIMark},
		{"workingBadge", tk.workingBadge, curatedUIMark},
		{"error", tk.errorColor, curatedUIMark},
	}
	backgrounds := []struct {
		name string
		c    color.Color
	}{{"canvas", tk.canvas}, {"surface", tk.surface}}
	var out []contrastPair
	for _, f := range floors {
		for _, b := range backgrounds {
			out = append(out, contrastPair{
				key:   fmt.Sprintf("%s %s %s", p.Name, f.name, b.name),
				ratio: contrastRatio(f.c, b.c),
				floor: f.floor,
			})
		}
	}
	return out
}

func TestCuratedContrast(t *testing.T) {
	ps := palette.All()
	if len(ps) != 12 {
		t.Fatalf("got %d palettes, want 12", len(ps))
	}
	keys := map[string]bool{}
	for _, p := range ps {
		for _, c := range curatedPairs(p) {
			keys[c.key] = true
			ok := c.ratio >= c.floor
			switch {
			case !ok && !curatedAllowed[c.key]:
				t.Errorf("%s: %.2f < %v", c.key, c.ratio, c.floor)
			case ok && curatedAllowed[c.key]:
				t.Errorf("%s: %.2f passes now; remove it from curatedAllowed", c.key, c.ratio)
			}
		}
	}
	for k := range curatedAllowed {
		if !keys[k] {
			t.Errorf("curatedAllowed entry %q names no checked pair", k)
		}
	}
}

// teal and indigo take fullTokens' mark rule: lightened on dark palettes and
// darkened on light ones, to min(3, 0.9*C) on the canvas and the raised
// surface.
func TestCuratedTealIndigo(t *testing.T) {
	for _, c := range []struct {
		id           string
		dark         bool
		canvas       string // the terminal background, when not TerminalBg
		teal, indigo string
	}{
		{"gruvbox", true, "", "#a3be51", "#ab969a"},
		// A forced palette on a lighter terminal background: indigo misses
		// the target and is lightened.
		{"solarized", true, "#3b5a66", "#589d4c", "#5b8bd0"},
		{"catppuccin", false, "", "#22774c", "#5350f2"},
		{"solarized", false, "", "#539448", "#497ecb"},
	} {
		p := mustLookup(t, c.id, c.dark)
		canvas := p.TerminalBg
		if c.canvas != "" {
			canvas = lipgloss.Color(c.canvas)
		}
		tk := curatedTokens(p, canvas, p.TerminalFg)
		target := math.Min(3, 0.9*contrastRatio(tk.text, tk.canvas))
		for _, f := range []struct {
			name      string
			got       color.Color
			want, raw string
		}{
			{"teal", tk.teal, c.teal, hexOf(mixColor(p.Aqua, p.Green, 0.5))},
			{"indigo", tk.indigo, c.indigo, hexOf(mixColor(p.Blue, p.Purple, 0.5))},
		} {
			if got := hexOf(f.got); got != f.want {
				t.Errorf("%s dark=%v %s = %s, want %s (raw %s)", c.id, c.dark, f.name, got, f.want, f.raw)
			}
			if contrastRatio(f.got, tk.canvas) < target || contrastRatio(f.got, tk.surfaceRaised) < target {
				t.Errorf("%s dark=%v %s misses %.2f on the canvas or the raised surface", c.id, c.dark, f.name, target)
			}
		}
	}
}

// Every token that is a plain palette field or override equals the registry
// value, for all 12 palettes. The text is the terminal foreground.
func TestCuratedParity(t *testing.T) {
	for _, p := range palette.All() {
		o := p.Overrides
		fg := p.TerminalFg
		tk := curatedTokens(p, p.TerminalBg, fg)
		checks := []struct {
			name      string
			got, want color.Color
		}{
			// The terminal foreground passed in.
			{"text", tk.text, fg},
			{"surface", tk.surface, p.Bg1},
			{"surfaceRaised", tk.surfaceRaised, or(o.SurfaceRaised, p.Bg2)},
			{"line", tk.line, p.Bg2},
			{"textSecondary", tk.textSecondary, p.Fg1},
			{"textDim", tk.textDim, or(o.TextDim, p.Dim)},
			{"idle", tk.idle, p.Dim},
			{"accent", tk.accent, or(o.Accent, p.Aqua)},
			{"red", tk.red, p.Red},
			{"orange", tk.orange, p.Orange},
			{"yellow", tk.yellow, p.Yellow},
			{"green", tk.green, p.Green},
			{"aqua", tk.aqua, p.Aqua},
			{"blue", tk.blue, p.Blue},
			{"purple", tk.purple, p.Purple},
			{"link", tk.link, p.Blue},
			{"success", tk.success, p.Green},
			{"warning", tk.warning, or(o.Warning, p.Yellow)},
			{"thinking", tk.thinking, or(o.Thinking, p.Yellow)},
			{"diffAdd", tk.diffAdd, p.Green},
			{"diffRemove", tk.diffRemove, p.Red},
			{"toolRead", tk.toolRead, p.Blue},
			{"toolEdit", tk.toolEdit, p.Yellow},
			{"toolWrite", tk.toolWrite, p.Green},
			{"toolShell", tk.toolShell, p.Orange},
			{"toolSearch", tk.toolSearch, p.Purple},
			{"syntax.comment", tk.syntax.comment, or(o.SyntaxComment, p.Dim)},
			{"syntax.tag", tk.syntax.tag, or(o.SyntaxTag, p.Fg1)},
			{"syntax.keyword", tk.syntax.keyword, or(o.SyntaxKeyword, p.Purple)},
			{"syntax.str", tk.syntax.str, or(o.SyntaxString, p.Green)},
			{"syntax.number", tk.syntax.number, or(o.SyntaxNumber, p.Orange)},
			{"syntax.title", tk.syntax.title, p.Yellow},
			{"syntax.builtIn", tk.syntax.builtIn, or(o.SyntaxBuiltIn, p.Aqua)},
			{"syntax.function", tk.syntax.function, or(o.SyntaxFunction, p.Blue)},
			{"syntax.variable", tk.syntax.variable, or(o.SyntaxVariable, p.Red)},
			{"syntax.meta", tk.syntax.meta, or(o.SyntaxMeta, p.Orange)},
		}
		for _, ov := range []struct {
			name      string
			got, want color.Color
		}{
			{"waitingSurface", tk.waitingSurface, o.WaitingSurface},
			{"waitingBorder", tk.waitingBorder, o.WaitingBorder},
			{"blockedSurface", tk.blockedSurface, o.BlockedSurface},
			{"blockedBorder", tk.blockedBorder, o.BlockedBorder},
		} {
			if ov.want != nil {
				checks = append(checks, ov)
			}
		}
		if p.Dark {
			checks = append(checks,
				struct {
					name      string
					got, want color.Color
				}{"waiting", tk.waiting, p.Blue},
				struct {
					name      string
					got, want color.Color
				}{"working", tk.working, p.Green},
				struct {
					name      string
					got, want color.Color
				}{"blocked", tk.blocked, p.Yellow},
				struct {
					name      string
					got, want color.Color
				}{"errorColor", tk.errorColor, p.Red},
			)
		}
		for _, c := range checks {
			if hexOf(c.got) != hexOf(c.want) {
				t.Errorf("%s %s = %s, want %s", p.Name, c.name, hexOf(c.got), hexOf(c.want))
			}
		}
	}
}
