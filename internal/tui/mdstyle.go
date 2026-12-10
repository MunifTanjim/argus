package tui

import (
	"fmt"
	"image/color"
	"strconv"

	"charm.land/bubbles/v2/help"
	"charm.land/glamour/v2/ansi"
	glamourstyles "charm.land/glamour/v2/styles"
	lipgloss "charm.land/lipgloss/v2"
	"github.com/alecthomas/chroma/v2"
	chromastyles "github.com/alecthomas/chroma/v2/styles"
	xansi "github.com/charmbracelet/x/ansi"
)

// chromaStyleName is the name chromaStyle registers its style under, for
// Glamour's code blocks.
const chromaStyleName = "argus"

// glamourStyleConfig returns the markdown style for the tokens. It takes the
// layout of Glamour's dark or light style and sets every color from a token.
// The code blocks use the style registerCodeStyle registers.
func glamourStyleConfig(t themeTokens) ansi.StyleConfig {
	cfg := glamourstyles.LightStyleConfig
	if t.dark {
		cfg = glamourstyles.DarkStyleConfig
	}
	// Body text inherits the terminal foreground, and entries are not
	// indented by a margin.
	cfg.Document.Color = nil
	zero := uint(0)
	cfg.Document.Margin = &zero

	cfg.BlockQuote.Color = glamourColor(t.textDim)
	accent := glamourColor(t.accent)
	cfg.Heading.Color = accent
	for _, h := range []*ansi.StyleBlock{&cfg.H1, &cfg.H2, &cfg.H3, &cfg.H4, &cfg.H5, &cfg.H6} {
		h.Color, h.BackgroundColor = accent, nil
	}
	// The built-in H1 pads its text for a background, which it no longer has.
	cfg.H1.Prefix, cfg.H1.Suffix = "# ", ""
	cfg.HorizontalRule.Color = glamourColor(t.textMuted)
	cfg.Link.Color = glamourColor(t.link)
	cfg.LinkText.Color = glamourColor(t.link)
	cfg.Image.Color = glamourColor(t.pink)
	cfg.ImageText.Color = glamourColor(t.textDim)

	cfg.Code.Color = glamourColor(t.inlineCode)
	cfg.Code.BackgroundColor = glamourColor(t.surfaceRaised)
	// The bundled styles pad code spans with U+00A0, which a copied selection
	// carries into the clipboard; a shell then reads "\u00a0go" as the command.
	cfg.Code.Prefix, cfg.Code.Suffix = " ", " "

	cfg.CodeBlock.Color = glamourColor(t.textSecondary)
	cfg.CodeBlock.Chroma = nil
	cfg.CodeBlock.Theme = chromaStyleName
	return cfg
}

// codeStyle is chromaStyle(currentTokens), built once per theme by initTheme.
var codeStyle *chroma.Style

// registerCodeStyle registers codeStyle for Glamour's code blocks. It writes
// Chroma's unsynchronized global registry, so it must run on the Bubble Tea
// goroutine.
func registerCodeStyle() {
	chromastyles.Register(codeStyle)
}

// glamourColor writes a token as a Glamour color: an ANSI color as its code,
// any other color as "#rrggbb", and no color as nil.
func glamourColor(c color.Color) *string {
	var s string
	switch c := c.(type) {
	case nil, lipgloss.NoColor:
		return nil
	case xansi.BasicColor:
		s = strconv.Itoa(int(c))
	default:
		s = colorHex(c)
	}
	return &s
}

func colorHex(c color.Color) string {
	r, g, b, _ := c.RGBA()
	return fmt.Sprintf("#%02x%02x%02x", r>>8, g>>8, b>>8)
}

// chroma16 are the colors Chroma's 16-color formatter maps to the ANSI codes
// 30-37 and 90-97, by ANSI color. An ANSI color token becomes its entry here,
// so the formatter emits that color's code and not the nearest by RGB.
var chroma16 = [16]string{
	"#000000", "#7f0000", "#007f00", "#7f7fe0", "#00007f", "#7f007f", "#007f7f", "#e5e5e5",
	"#555555", "#ff0000", "#00ff00", "#ffff00", "#0000ff", "#ff00ff", "#00ffff", "#ffffff",
}

// chromaColour converts a token to a Chroma colour. ok is false for no color.
func chromaColour(c color.Color) (chroma.Colour, bool) {
	switch c := c.(type) {
	case nil, lipgloss.NoColor:
		return 0, false
	case xansi.BasicColor:
		return chroma.MustParseColour(chroma16[c&15]), true
	default:
		return chroma.MustParseColour(colorHex(c)), true
	}
}

// chromaStyle builds the code highlighting style from the syntax tokens, as
// the app maps its syntax tokens to highlight.js classes. A token type with no
// color keeps the terminal's foreground.
func chromaStyle(t themeTokens) *chroma.Style {
	s := t.syntax
	b := chroma.NewStyleBuilder(chromaStyleName)
	for _, e := range []struct {
		tt chroma.TokenType
		c  color.Color
	}{
		{chroma.Comment, s.comment},
		{chroma.CommentPreproc, s.meta},
		{chroma.Keyword, s.keyword},
		{chroma.KeywordConstant, s.number},
		{chroma.Operator, t.textSecondary},
		{chroma.Punctuation, t.textSecondary},
		{chroma.NameAttribute, s.number},
		{chroma.NameBuiltin, s.builtIn},
		{chroma.NameClass, s.title},
		{chroma.NameConstant, s.number},
		{chroma.NameDecorator, s.meta},
		{chroma.NameException, s.title},
		{chroma.NameFunction, s.function},
		{chroma.NameTag, s.tag},
		{chroma.NameVariable, s.variable},
		{chroma.LiteralString, s.str},
		{chroma.LiteralStringRegex, s.builtIn},
		{chroma.LiteralNumber, s.number},
		{chroma.GenericDeleted, s.variable},
		{chroma.GenericInserted, s.str},
		{chroma.GenericHeading, s.title},
		{chroma.GenericSubheading, s.meta},
	} {
		if c, ok := chromaColour(e.c); ok {
			b.AddEntry(e.tt, chroma.StyleEntry{Colour: c})
		}
	}
	// Without a comment color, comments are set apart by italics.
	if _, ok := chromaColour(s.comment); !ok {
		b.AddEntry(chroma.Comment, chroma.StyleEntry{Italic: chroma.Yes})
	}
	b.AddEntry(chroma.GenericEmph, chroma.StyleEntry{Italic: chroma.Yes})
	b.AddEntry(chroma.GenericStrong, chroma.StyleEntry{Bold: chroma.Yes})
	style, err := b.Build()
	if err != nil {
		panic(err) // the entries are built above, never parsed
	}
	return style
}

// helpStyles are the footer hint styles.
func helpStyles() help.Styles {
	return help.Styles{
		ShortKey:       StyleSecondary,
		ShortDesc:      StyleDim,
		ShortSeparator: StyleDim,
		Ellipsis:       StyleDim,
		FullKey:        StyleSecondary,
		FullDesc:       StyleDim,
		FullSeparator:  StyleDim,
	}
}
