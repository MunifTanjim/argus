package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

const prURL = "https://github.com/acme-corp/widget-service/pull/4821#pullrequestreview-7392018456"

// linkedText returns, per OSC 8 target, the visible text it covers (joined
// across lines) and the number of lines it appears on.
func linkedText(out string) (text map[string]string, lines map[string]int) {
	text, lines = map[string]string{}, map[string]int{}
	for _, line := range strings.Split(out, "\n") {
		seen := map[string]bool{}
		cur := ""
		var state byte
		for s := line; len(s) > 0; {
			seq, _, n, newState := ansi.DecodeSequence(s, state, nil)
			state = newState
			s = s[n:]
			if strings.HasPrefix(seq, "\x1b]8;") {
				body := strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(seq, "\x1b]8;"), "\x07"), "\x1b\\")
				_, uri, _ := strings.Cut(body, ";")
				cur = uri
				continue
			}
			if cur == "" || seq[0] == '\x1b' {
				continue
			}
			text[cur] += seq
			if !seen[cur] {
				seen[cur] = true
				lines[cur]++
			}
		}
		if cur != "" {
			text["<unclosed>"] = cur
		}
	}
	return text, lines
}

func TestRenderMDLinksURLWrappedAtHyphen(t *testing.T) {
	src := "I posted the 3 comments on widget-service#4821 as a pending review: " + prURL +
		". Nobody else can see them until you submit."
	out := testModel().renderMD(src, 120)
	text, lines := linkedText(out)
	if text[prURL] != prURL || lines[prURL] != 2 {
		t.Fatalf("the wrapped URL should link both pieces to the full URL: text=%q lines=%d all=%q\n%s",
			text[prURL], lines[prURL], text, ansi.Strip(out))
	}
	if _, ok := text["<unclosed>"]; ok {
		t.Errorf("every line should close its link: %q", text)
	}
}

func TestRenderMDLinksURLLongerThanWidth(t *testing.T) {
	out := testModel().renderMD("see "+prURL, 30)
	text, lines := linkedText(out)
	if text[prURL] != prURL || lines[prURL] < 3 {
		t.Fatalf("a URL wider than the pane should link every piece: text=%q lines=%d\n%s",
			text[prURL], lines[prURL], ansi.Strip(out))
	}
}

func TestRenderMDLinksURLExcludesTrailingPunctuation(t *testing.T) {
	out := testModel().renderMD("Docs: https://example.com/a-b. Then more text.", 80)
	text, _ := linkedText(out)
	if len(text) != 1 || text["https://example.com/a-b"] != "https://example.com/a-b" {
		t.Errorf("only the URL itself should be linked: %q", text)
	}
}

func TestRenderMDLinksMarkdownLinkTarget(t *testing.T) {
	out := testModel().renderMD("Read [the docs](https://example.com/docs) first.", 80)
	text, _ := linkedText(out)
	if text["https://example.com/docs"] != "the docshttps://example.com/docs" {
		t.Errorf("a markdown link's text and URL should be linked: %q\n%s", text, ansi.Strip(out))
	}
}

func TestRenderMDDoesNotJoinURLAcrossParagraphs(t *testing.T) {
	// "https://example.com/a" ends its paragraph; the next one starting with
	// "nother" must not be glued on as "https://example.com/another".
	out := testModel().renderMD("aaaa https://example.com/a\n\nnother line https://example.com/another", 80)
	text, lines := linkedText(out)
	if text["https://example.com/a"] != "https://example.com/a" || lines["https://example.com/a"] != 1 {
		t.Errorf("the short URL should link only itself: %q", text)
	}
	if text["https://example.com/another"] != "https://example.com/another" {
		t.Errorf("the long URL should link only itself: %q", text)
	}
}

func TestRenderMDLinksWrappedURLInBlocks(t *testing.T) {
	for name, src := range map[string]string{
		"list item":  "- see " + prURL,
		"blockquote": "> see " + prURL,
	} {
		out := testModel().renderMD(src, 40)
		text, lines := linkedText(out)
		if text[prURL] != prURL || lines[prURL] < 2 {
			t.Errorf("%s: every piece of the wrapped URL should link to it: text=%q lines=%d\n%s",
				name, text[prURL], lines[prURL], ansi.Strip(out))
		}
	}
}

func TestRenderMDLinksURLInTable(t *testing.T) {
	out := testModel().renderMD("| PR | state |\n|---|---|\n| https://example.com/pull/1 | open |", 80)
	text, _ := linkedText(out)
	// Glamour shows the cell as "example.com[1]" with the URL in a footnote; both link.
	if text["https://example.com/pull/1"] != "example.com[1]https://example.com/pull/1" {
		t.Errorf("a URL in a table cell and its footnote should be linked: %q\n%s", text, ansi.Strip(out))
	}
	if _, ok := text["<unclosed>"]; ok {
		t.Errorf("every line should close its link: %q", text)
	}
}

func TestRenderMDPadsCodeSpanWithPlainSpace(t *testing.T) {
	out := ansi.Strip(testModel().renderMD("Run `go test` now.", 80))
	if strings.Contains(out, "\u00a0") {
		t.Errorf("a code span should be padded with plain spaces, not U+00A0: %q", out)
	}
}
