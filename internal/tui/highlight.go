package tui

import (
	"bytes"
	"encoding/json"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/formatters"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/charmbracelet/colorprofile"
)

// codeHighlighter colorizes source of a fixed language via Chroma.
// Ported from kylesnowschwartz/tail-claude json_highlight.go.
type codeHighlighter struct {
	lexer     chroma.Lexer
	formatter chroma.Formatter
	style     *chroma.Style
}

func newCodeHighlighter(language string) *codeHighlighter {
	return &codeHighlighter{
		lexer:     chroma.Coalesce(lexers.Get(language)),
		formatter: formatters.Get(highlightFormatter()),
		style:     codeStyle,
	}
}

// The lexer falls back to plaintext, never nil, so Tokenise cannot panic.
func newCodeHighlighterForFile(filename string) *codeHighlighter {
	lexer := lexers.Match(filename)
	if lexer == nil {
		lexer = lexers.Fallback
	}
	return &codeHighlighter{
		lexer:     chroma.Coalesce(lexer),
		formatter: formatters.Get(highlightFormatter()),
		style:     codeStyle,
	}
}

// highlight colorizes s as the highlighter's language. ok is false on a tokenise
// or format error (callers fall back to plain rendering).
func (h *codeHighlighter) highlight(s string) (string, bool) {
	it, err := h.lexer.Tokenise(nil, s)
	if err != nil {
		return "", false
	}
	var out bytes.Buffer
	if err := h.formatter.Format(&out, h.style, it); err != nil {
		return "", false
	}
	return out.String(), true
}

// highlightJSON re-indents s before colorizing, or ok=false when s is not valid
// JSON (callers fall back to plain/dim rendering).
func (h *codeHighlighter) highlightJSON(s string) (string, bool) {
	raw := []byte(s)
	if !json.Valid(raw) {
		return "", false
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, raw, "", "  "); err != nil {
		return "", false
	}
	return h.highlight(buf.String())
}

// termProfile is the terminal's color profile, for the code highlighter.
// applyPalette sets it before anything is drawn.
var termProfile colorprofile.Profile

// highlightFormatter is the Chroma formatter for the theme: outside the full
// theme the syntax colors are ANSI colors, so the 16-color formatter emits
// their codes and the terminal's palette applies.
func highlightFormatter() string {
	if currentTokens.mode != themeFull {
		return "terminal16"
	}
	return chromaFormatter(termProfile)
}

// chromaFormatter maps a detected color profile to a Chroma terminal formatter.
func chromaFormatter(p colorprofile.Profile) string {
	switch p {
	case colorprofile.TrueColor:
		return "terminal16m"
	case colorprofile.ANSI256:
		return "terminal256"
	case colorprofile.ANSI:
		return "terminal16"
	default:
		return "terminal"
	}
}
