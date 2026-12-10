package tui

import (
	"fmt"
	"image/color"
	"reflect"
	"strings"
	"testing"

	"github.com/alecthomas/chroma/v2"
	chromastyles "github.com/alecthomas/chroma/v2/styles"
	"github.com/charmbracelet/colorprofile"
)

func TestGlamourStyleFromTokens(t *testing.T) {
	setTestTheme()
	tk := currentTokens
	cfg := glamourStyleConfig(tk)
	accent := hexOf(tk.accent)
	for i, h := range []*string{cfg.H1.Color, cfg.H2.Color, cfg.H3.Color, cfg.H4.Color, cfg.H5.Color, cfg.H6.Color} {
		if h == nil || *h != accent {
			t.Errorf("H%d color = %v, want %s", i+1, deref(h), accent)
		}
	}
	if got := deref(cfg.Link.Color); got != hexOf(tk.link) {
		t.Errorf("Link color = %s, want %s", got, hexOf(tk.link))
	}
	if got := deref(cfg.BlockQuote.Color); got != hexOf(tk.textDim) {
		t.Errorf("BlockQuote color = %s, want %s", got, hexOf(tk.textDim))
	}
	if cfg.Document.Color != nil {
		t.Errorf("Document color = %s, want nil", *cfg.Document.Color)
	}
	if cfg.Document.Margin == nil || *cfg.Document.Margin != 0 {
		t.Errorf("Document margin = %v, want 0", cfg.Document.Margin)
	}
	if cfg.Code.Prefix != " " || cfg.Code.Suffix != " " {
		t.Errorf("Code prefix/suffix = %q/%q, want plain spaces", cfg.Code.Prefix, cfg.Code.Suffix)
	}
}

// Every color in the markdown style comes from a token: no color of Glamour's
// built-in styles remains.
func TestGlamourStyleHasOnlyTokenColors(t *testing.T) {
	for name, tk := range map[string]themeTokens{
		"full":     deriveTokens(fixture("xterm-dark"), colorprofile.TrueColor),
		"fallback": deriveTokens(termPalette{}, colorprofile.TrueColor),
	} {
		allowed := map[string]bool{}
		sy := tk.syntax
		for _, c := range []color.Color{
			tk.surfaceRaised, tk.inlineCode, tk.text, tk.textSecondary, tk.textDim, tk.textMuted, tk.accent, tk.link, tk.pink,
			sy.comment, sy.keyword, sy.str, sy.number, sy.function, sy.builtIn, sy.variable, sy.tag, sy.meta, sy.title,
		} {
			if s := glamourColor(c); s != nil {
				allowed[*s] = true
			}
		}
		cfg := glamourStyleConfig(tk)
		if cfg.CodeBlock.Chroma != nil {
			t.Errorf("%s: CodeBlock.Chroma is set; code blocks must use the token style", name)
		}
		colors := glamourColors(reflect.ValueOf(cfg), "cfg")
		if len(colors) == 0 {
			t.Fatalf("%s: found no colors in the style", name)
		}
		for path, s := range colors {
			if !allowed[s] {
				t.Errorf("%s: %s = %q is not a token color", name, path, s)
			}
		}
	}
}

// glamourColors returns every Color and BackgroundColor set in v, by field path.
func glamourColors(v reflect.Value, path string) map[string]string {
	out := map[string]string{}
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			for k, s := range glamourColors(v.Elem(), path) {
				out[k] = s
			}
		}
	case reflect.Struct:
		for i := range v.NumField() {
			f := v.Type().Field(i)
			p := path + "." + f.Name
			if (f.Name == "Color" || f.Name == "BackgroundColor") && f.Type == reflect.TypeFor[*string]() {
				if s := v.Field(i).Interface().(*string); s != nil {
					out[p] = *s
				}
				continue
			}
			for k, s := range glamourColors(v.Field(i), p) {
				out[k] = s
			}
		}
	}
	return out
}

func TestFallbackMarkdownUsesANSI(t *testing.T) {
	cfg := glamourStyleConfig(deriveTokens(termPalette{}, colorprofile.TrueColor))
	if got := deref(cfg.H1.Color); got != "6" {
		t.Errorf("fallback H1 color = %q, want the ANSI code \"6\"", got)
	}
	if cfg.BlockQuote.Color != nil {
		t.Errorf("fallback BlockQuote color = %q, want nil (terminal default)", *cfg.BlockQuote.Color)
	}
}

func TestChromaStyleFromTokens(t *testing.T) {
	setTestTheme()
	s := currentTokens.syntax
	style := chromaStyle(currentTokens)
	for _, c := range []struct {
		tt   chroma.TokenType
		want color.Color
	}{
		{chroma.Keyword, s.keyword},
		{chroma.LiteralString, s.str},
		{chroma.Comment, s.comment},
		{chroma.NameFunction, s.function},
		{chroma.LiteralNumber, s.number},
	} {
		if got := style.Get(c.tt).Colour.String(); got != hexOf(c.want) {
			t.Errorf("%s colour = %s, want %s", c.tt, got, hexOf(c.want))
		}
	}
}

func TestHighlightUsesThemeStyle(t *testing.T) {
	setTestTheme()
	out, ok := newCodeHighlighter("go").highlight("func main() {}")
	if !ok {
		t.Fatal("expected go to highlight")
	}
	r, g, b, _ := currentTokens.syntax.keyword.RGBA()
	want := fmt.Sprintf("\x1b[38;2;%d;%d;%dm", r>>8, g>>8, b>>8)
	if !strings.Contains(out, want) {
		t.Errorf("highlight output lacks the keyword color %q:\n%q", want, out)
	}
}

func TestMarkdownCodeBlockUsesThemeStyle(t *testing.T) {
	setTestTheme()
	out := newModel(nil, nil).renderMD("```go\nfunc main() {}\n```", 40)
	r, g, b, _ := currentTokens.syntax.keyword.RGBA()
	want := fmt.Sprintf("38;2;%d;%d;%dm", r>>8, g>>8, b>>8)
	if !strings.Contains(out, want) {
		t.Errorf("code block lacks the keyword color %q:\n%q", want, out)
	}
}

// Outside the full theme the syntax colors are ANSI colors, and the
// highlighter emits their 16-color codes, so the terminal's palette applies.
func TestFallbackHighlightUsesANSI(t *testing.T) {
	defer setTestTheme()
	initTheme(deriveTokens(termPalette{}, colorprofile.TrueColor))
	out := checkANSIHighlight(t)
	// The comment color is the terminal's foreground, so comments are italic.
	if want := "\x1b[3m// c"; !strings.Contains(out, want) {
		t.Errorf("comment: output lacks %q:\n%q", want, out)
	}
}

func TestMiddleHighlightUsesANSI(t *testing.T) {
	defer setTestTheme()
	p := fixture("xterm-dark")
	p.ansi[3] = nil
	initTheme(deriveTokens(p, colorprofile.TrueColor))
	if currentTokens.mode != themeMiddle {
		t.Fatalf("mode %v, want themeMiddle", currentTokens.mode)
	}
	checkANSIHighlight(t)
}

// checkANSIHighlight highlights Go code with the current theme and checks
// that the hues are 16-color codes, with no truecolor or 256-color codes.
func checkANSIHighlight(t *testing.T) string {
	t.Helper()
	out, ok := newCodeHighlighter("go").highlight("func main() { x := \"s\"; return 1 } // c")
	if !ok {
		t.Fatal("expected go to highlight")
	}
	for name, want := range map[string]string{
		"keyword (purple)": "\x1b[35mfunc",
		"function (blue)":  "\x1b[34mmain",
		"string (green)":   "\x1b[32m\"s\"",
		"number (yellow)":  "\x1b[33m1",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("%s: output lacks %q:\n%q", name, want, out)
		}
	}
	if strings.Contains(out, "38;2;") || strings.Contains(out, "38;5;") {
		t.Errorf("output has truecolor or 256-color codes:\n%q", out)
	}
	return out
}

// glamourStyleConfig only builds the config; renderMD registers the code
// style.
func TestGlamourStyleConfigRegistersNothing(t *testing.T) {
	defer registerCodeStyle()
	chromastyles.Register(chroma.MustNewStyle(chromaStyleName, chroma.StyleEntries{}))
	glamourStyleConfig(currentTokens)
	if got := chromastyles.Get(chromaStyleName).Get(chroma.Keyword).Colour; got.IsSet() {
		t.Errorf("glamourStyleConfig registered a code style (keyword %s)", got)
	}
}

func TestHelpStylesFromTokens(t *testing.T) {
	setTestTheme()
	s := helpStyles()
	if !reflect.DeepEqual(s.ShortKey, StyleSecondary) {
		t.Error("ShortKey is not StyleSecondary")
	}
	if !reflect.DeepEqual(s.ShortDesc, StyleDim) {
		t.Error("ShortDesc is not StyleDim")
	}
	if !reflect.DeepEqual(s.ShortSeparator, StyleDim) {
		t.Error("ShortSeparator is not StyleDim")
	}
}

func deref(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}
