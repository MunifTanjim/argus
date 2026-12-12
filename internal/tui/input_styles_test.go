package tui

import (
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

// A palette change restyles the inputs the model already holds. The curated
// gruvbox pair shares its dim color, so the test uses catppuccin.
func TestApplyPaletteRestylesInputs(t *testing.T) {
	defer setTestTheme()
	m := testModel()
	m.profile = colorprofile.TrueColor
	m.applyPalette(fixture("catppuccin-mocha"))
	m.dock.reply = newIdleReplyArea()
	m.dock.reason = newTextInput()
	m, _ = m.openPalette()
	oldDim := ColorTextDim

	m.applyPalette(fixture("catppuccin-latte"))
	if ColorTextDim == oldDim {
		t.Fatal("the light theme has the dark theme's dim color")
	}
	p := m.popups.front().(palettePopup)
	for name, got := range map[string]color.Color{
		"palette input":     p.input.Styles().Focused.Placeholder.GetForeground(),
		"deny reason input": m.dock.reason.Styles().Blurred.Placeholder.GetForeground(),
		"reply area":        m.dock.reply.Styles().Focused.Placeholder.GetForeground(),
	} {
		if got != ColorTextDim {
			t.Errorf("%s placeholder = %v, want the new dim color %v", name, got, ColorTextDim)
		}
	}
}

// A palette change restyles the info popup's rename input.
func TestApplyPaletteRestylesInfoRename(t *testing.T) {
	defer setTestTheme()
	m := infoModel()
	m.profile = colorprofile.TrueColor
	m.applyPalette(fixture("catppuccin-mocha"))
	m, _ = upd(m, cmdMsg(sessionKeys.Info.name))
	m = typeKeys(m, "r")
	oldDim := ColorTextDim

	m.applyPalette(fixture("catppuccin-latte"))
	if ColorTextDim == oldDim {
		t.Fatal("the light theme has the dark theme's dim color")
	}
	p := m.popups.front().(infoPopup)
	if got := p.rename.input.Styles().Focused.Placeholder.GetForeground(); got != ColorTextDim {
		t.Errorf("rename input placeholder = %v, want the new dim color %v", got, ColorTextDim)
	}
}

// Inputs take no 256-color or 16-color index from the bubbles defaults: their
// text is the terminal's foreground, their placeholder the dim color.
func TestInputStylesUseTheTheme(t *testing.T) {
	defer setTestTheme()
	for theme, p := range map[string]termPalette{"full": fixture("gruvbox"), "middle": middlePalette("gruvbox"), "fallback": {}} {
		initTheme(deriveTokens(p, colorprofile.TrueColor))
		ti, ta := newTextInput().Styles(), newSpawnPromptArea().Styles()
		styles := map[string]lipgloss.Style{
			"input text": ti.Focused.Text, "input placeholder": ti.Focused.Placeholder,
			"input suggestion": ti.Focused.Suggestion, "input prompt": ti.Focused.Prompt,
			"blurred input text": ti.Blurred.Text, "blurred input placeholder": ti.Blurred.Placeholder,
			"area text": ta.Focused.Text, "area cursor line": ta.Focused.CursorLine,
			"area placeholder": ta.Focused.Placeholder, "area end of buffer": ta.Focused.EndOfBuffer,
			"blurred area text": ta.Blurred.Text, "blurred area cursor line": ta.Blurred.CursorLine,
			"blurred area line number": ta.Blurred.LineNumber,
		}
		for name, st := range styles {
			for _, c := range []color.Color{st.GetForeground(), st.GetBackground()} {
				switch c.(type) {
				case ansi.IndexedColor, ansi.BasicColor:
					t.Errorf("%s: %s uses the color index %v", theme, name, c)
				}
			}
		}
		for name, c := range map[string]color.Color{"input cursor": ti.Cursor.Color, "area cursor": ta.Cursor.Color} {
			switch c.(type) {
			case ansi.IndexedColor, ansi.BasicColor:
				t.Errorf("%s: %s uses the color index %v", theme, name, c)
			}
		}
		if ti.Focused.Placeholder.GetForeground() != ColorTextDim || ta.Focused.Placeholder.GetForeground() != ColorTextDim {
			t.Errorf("%s: the placeholders are not the dim color", theme)
		}
		if fb := theme == "fallback"; ti.Focused.Placeholder.GetFaint() != fb || ta.Focused.Placeholder.GetFaint() != fb {
			t.Errorf("%s: placeholder faint = %v, want %v", theme, ti.Focused.Placeholder.GetFaint(), fb)
		}
	}
}

// Every text input and text area is made by newTextInput or newTextArea, so
// it takes the theme's styles.
func TestInputsAreMadeWithThemeStyles(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || f == "input_styles.go" {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, call := range []string{"textinput.New()", "textarea.New()"} {
			if strings.Contains(string(src), call) {
				t.Errorf("%s calls %s; use newTextInput or newTextArea", f, call)
			}
		}
	}
}
