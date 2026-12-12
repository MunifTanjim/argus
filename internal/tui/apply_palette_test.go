package tui

import (
	"fmt"
	"image/color"
	"strings"
	"testing"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/transcript"
)

// fgParams is the SGR parameters lipgloss writes for foreground c.
func fgParams(c color.Color) string { return sgrParams(lipgloss.NewStyle().Foreground(c)) }

// bgParams is the SGR parameters lipgloss writes for background c.
func bgParams(c color.Color) string { return sgrParams(lipgloss.NewStyle().Background(c)) }

func sgrParams(st lipgloss.Style) string {
	s := st.Render("x")
	return strings.TrimSuffix(strings.TrimPrefix(s[:strings.Index(s, "x")], "\x1b["), "m")
}

// paletteModel is a transcript model on the TrueColor profile, with a user
// prompt, markdown and a code block.
func paletteModel() model {
	m := withView(testModel(), viewSession)
	m.profile = colorprofile.TrueColor
	m = withEntries(m, []transcript.Entry{
		{ID: "u", Kind: transcript.EntryUser, Text: "show me"},
		{ID: "x", Kind: transcript.EntryText, Text: "Some `inline` code:\n\n```go\nfunc main() {}\n```\n"},
	})
	// The cursor off the prompt: a selected band is raised, not on the surface.
	return withTr(m, func(t *transcriptComp) { t.transcript.cursor = 1 })
}

func paletteFrame(m *model) string {
	lines, _, _ := tvOf(m).layoutEntries()
	return strings.Join(lines, "\n")
}

func TestApplyPaletteClearsCaches(t *testing.T) {
	defer setTestTheme()
	m := paletteModel()
	m.applyPalette(fixture("gruvbox"))
	oldSurface := bgParams(ColorSurface)
	if f := paletteFrame(&m); !strings.Contains(f, oldSurface) {
		t.Fatalf("the dark frame does not draw the surface %q:\n%q", oldSurface, f)
	}
	if len(m.render.mdCache) == 0 {
		t.Fatal("rendering markdown filled no cache")
	}

	m.applyPalette(fixture("gruvbox-light"))
	if n := len(m.render.mdCache); n != 0 {
		t.Errorf("mdCache holds %d entries after applyPalette", n)
	}
	f := paletteFrame(&m)
	if text := fgParams(ColorTextPrimary); !strings.Contains(f, text) {
		t.Errorf("the light frame does not draw the new text color %q:\n%q", text, f)
	}
	if strings.Contains(f, oldSurface) {
		t.Errorf("the light frame still draws the old surface %q:\n%q", oldSurface, f)
	}
}

func TestApplyPaletteSetsDark(t *testing.T) {
	defer setTestTheme()
	m := paletteModel()
	m.applyPalette(fixture("gruvbox"))
	if !currentTokens.dark {
		t.Error("gruvbox: tokens are not dark")
	}
	if m.palette != fixture("gruvbox") {
		t.Error("gruvbox: the model does not hold the applied palette")
	}
	m.applyPalette(fixture("gruvbox-light"))
	if currentTokens.dark {
		t.Error("gruvbox-light: tokens are dark")
	}
}

func TestApplyPaletteSetsTermProfile(t *testing.T) {
	prev := termProfile
	defer func() { termProfile = prev }()
	defer setTestTheme()
	m := paletteModel()
	m.profile = colorprofile.ANSI256
	m.applyPalette(fixture("gruvbox"))
	if termProfile != colorprofile.ANSI256 {
		t.Errorf("termProfile = %v, want the model's ANSI256", termProfile)
	}
}

func TestRowKeyIncludesTheme(t *testing.T) {
	defer setTestTheme()
	if (rowKey{width: 10, theme: 1}) == (rowKey{width: 10, theme: 2}) {
		t.Error("rowKeys differing only in theme are equal")
	}
	m := paletteModel()
	paletteFrame(&m)
	tv := tvOf(&m)
	id := rowID(tv.transcript.entries, tv.displayRows()[0])
	stale := []string{"stale"}
	r := tv.transcript.rows[id]
	r.lines = stale
	tv.transcript.rows[id] = r
	themeGen++
	paletteFrame(&m)
	if got := tv.transcript.rows[id].lines; len(got) == 1 && got[0] == "stale" {
		t.Error("a row cached before themeGen++ was not re-rendered")
	}
}

func TestApplyPaletteIncreasesThemeGen(t *testing.T) {
	defer setTestTheme()
	m := paletteModel()
	for _, name := range []string{"gruvbox", "gruvbox-light"} {
		before := themeGen
		m.applyPalette(fixture(name))
		if themeGen != before+1 {
			t.Errorf("%s: themeGen = %d, want %d", name, themeGen, before+1)
		}
	}
}

func TestArgusKindColorsFollowTheTheme(t *testing.T) {
	defer setTestTheme()
	m := paletteModel()
	for _, name := range []string{"gruvbox", "gruvbox-light"} {
		m.applyPalette(fixture(name))
		if got := argusKindOf("text").color; got != ColorContextOk {
			t.Errorf("%s: message color = %v, want ColorContextOk %v", name, got, ColorContextOk)
		}
		if got := argusKindOf("turn_ended").color; got != ColorTextDim {
			t.Errorf("%s: turn ended color = %v, want ColorTextDim %v", name, got, ColorTextDim)
		}
	}
}

// syntaxFg is the escape Chroma's true color formatter writes for c.
func syntaxFg(c color.Color) string {
	r, g, b := channels(c)
	return fmt.Sprintf("\x1b[38;2;%.0f;%.0f;%.0fm", r, g, b)
}

func TestApplyPaletteRedrawsOpenFile(t *testing.T) {
	defer setTestTheme()
	m := wideWorkspace()
	m.profile = colorprofile.TrueColor
	m.applyPalette(fixture("gruvbox"))
	m, _ = upd(m, listDirMsg{ws: "n1:w1", dir: "", entries: []api.DirEntry{{Name: "main.go", Path: "main.go"}}})
	m = withFocus(m, rightSidebar)
	m, _ = upd(m, keyMsg("enter"))
	m, _ = upd(m, readFileMsg{ws: "n1:w1", path: "main.go", content: "package main\n\nfunc main() {}\n"})
	oldPunct := syntaxFg(currentTokens.textSecondary)
	if f, _ := m.openFile(); !strings.Contains(strings.Join(f.lines, "\n"), oldPunct) {
		t.Fatalf("the dark file does not draw the punctuation color %q:\n%q", oldPunct, f.lines)
	}

	m.applyPalette(fixture("gruvbox-light"))
	newPunct := syntaxFg(currentTokens.textSecondary)
	got := strings.Join(fileOf(m).lines, "\n")
	if !strings.Contains(got, newPunct) {
		t.Errorf("the light file does not draw the new punctuation color %q:\n%q", newPunct, got)
	}
	if strings.Contains(got, oldPunct) {
		t.Errorf("the light file still draws the old punctuation color %q:\n%q", oldPunct, got)
	}
}

// The curated gruvbox pair shares its dim color, so the test uses catppuccin.
func TestApplyPaletteRedrawsDetailBody(t *testing.T) {
	defer setTestTheme()
	m := paletteModel()
	m.applyPalette(fixture("catppuccin-mocha"))
	tv := tvOf(&m)
	tv.drillEntry(transcript.Entry{ID: "s", Kind: transcript.EntrySystem, Detail: "the details"}, "")
	tv.put()
	oldDim := fgParams(ColorTextDim)
	if body := tvOf(&m).topFrame().body; !strings.Contains(body, oldDim) {
		t.Fatalf("the dark body does not draw the dim color %q:\n%q", oldDim, body)
	}

	m.applyPalette(fixture("catppuccin-latte"))
	newDim := fgParams(ColorTextDim)
	body := tvOf(&m).topFrame().body
	if !strings.Contains(body, newDim) {
		t.Errorf("the light body does not draw the new dim color %q:\n%q", newDim, body)
	}
	if strings.Contains(body, oldDim) {
		t.Errorf("the light body still draws the old dim color %q:\n%q", oldDim, body)
	}
}

// The gruvbox pair shares its green, so the diff test uses catppuccin.
func TestApplyPaletteRedrawsOpenDiff(t *testing.T) {
	defer setTestTheme()
	m := changesFocused(api.ChangedFile{Path: "a.go"})
	m.profile = colorprofile.TrueColor
	m.applyPalette(fixture("catppuccin-mocha"))
	m, _ = upd(m, keyMsg("enter"))
	f, ok := m.openFile()
	if !ok || !f.diff {
		t.Fatalf("enter did not open the diff: %#v", m.main.top())
	}
	m, _ = upd(m, wsDiffMsg{ws: f.ws, path: f.path, against: f.against, rev: f.rev, diff: "@@ -1 +1 @@\n-a\n+bb\n"})
	oldAdd, oldDel := syntaxFg(currentTokens.syntax.str), syntaxFg(currentTokens.syntax.variable)
	got := strings.Join(fileOf(m).lines, "\n")
	for _, c := range []string{oldAdd, oldDel} {
		if !strings.Contains(got, c) {
			t.Fatalf("the dark diff does not draw %q:\n%q", c, got)
		}
	}

	m.applyPalette(fixture("catppuccin-latte"))
	newAdd, newDel := syntaxFg(currentTokens.syntax.str), syntaxFg(currentTokens.syntax.variable)
	got = strings.Join(fileOf(m).lines, "\n")
	for _, c := range []string{newAdd, newDel} {
		if !strings.Contains(got, c) {
			t.Errorf("the light diff does not draw the new color %q:\n%q", c, got)
		}
	}
	for _, c := range []string{oldAdd, oldDel} {
		if strings.Contains(got, c) {
			t.Errorf("the light diff still draws the old color %q:\n%q", c, got)
		}
	}
}

func TestApplyPaletteUsesCurated(t *testing.T) {
	defer setTestTheme()
	m := paletteModel()
	m.applyPalette(userGruvbox())
	if got := hexOf(ColorSurface); got != "#282828" {
		t.Errorf("surface %s, want #282828", got)
	}
	if got := hexOf(ColorSurfaceRaised); got != "#3c3836" {
		t.Errorf("raised surface %s, want #3c3836", got)
	}
}
