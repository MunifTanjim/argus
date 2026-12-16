package tui

import (
	"strings"
	"testing"

	lipgloss "charm.land/lipgloss/v2"
)

func TestPinFooterWrapsLongFooterWithinViewport(t *testing.T) {
	const width, height = 24, 8
	body := "transcript"
	footer := "⚠ 2 item(s) hold secrets that can't be removed — they WILL remain in the export. y save anyway · any cancel"

	out := pinFooter(body, footer, width, height)
	lines := strings.Split(out, "\n")

	// Nothing clips: the whole thing fits the viewport height exactly.
	if len(lines) != height {
		t.Fatalf("pinned output = %d lines, want %d (footer must not overflow the viewport)", len(lines), height)
	}
	// Every line stays within the terminal width (footer wrapped, not truncated).
	for i, l := range lines {
		if w := lipgloss.Width(l); w > width {
			t.Fatalf("line %d width %d exceeds terminal width %d: %q", i, w, width, l)
		}
	}
	// All of the footer's words survive across the wrapped lines.
	joined := lipgloss.NewStyle().Render(strings.Join(lines, " "))
	for _, word := range []string{"secrets", "remain", "cancel"} {
		if !strings.Contains(joined, word) {
			t.Fatalf("wrapped footer dropped %q:\n%s", word, out)
		}
	}
}

// A wrapped footer keeps the border row over it: the row covers the body's
// last rows instead.
func TestPinFooterUnderKeepsTheRowOverAWrappedFooter(t *testing.T) {
	const width, height = 24, 6
	body := strings.Join([]string{"b0", "b1", "b2", "b3"}, "\n")
	footer := "⚠ a footer long enough to wrap onto two lines"
	lines := strings.Split(pinFooterUnder(body, footer, "ROW", width, height), "\n")
	if len(lines) != height {
		t.Fatalf("pinned output = %d lines, want %d:\n%s", len(lines), height, strings.Join(lines, "\n"))
	}
	if lines[2] != "b2" || lines[3] != "ROW" {
		t.Fatalf("rows 2-3 = %q, %q, want the body's third row, then the border row", lines[2], lines[3])
	}
}

// In the frame, a flash that wraps the footer keeps the border row over it.
func TestFramedWrappedFooterKeepsTheBorderRow(t *testing.T) {
	m := logsModel(60, false)
	m.flash = "send failed:" + strings.Repeat(" word", 16) // wraps to 2 lines at 60
	lines := frameLines(m)
	if len(lines) != m.height {
		t.Fatalf("frame = %d lines, want %d", len(lines), m.height)
	}
	if row := strings.TrimSpace(lines[m.height-3]); row == "" || strings.Trim(row, GlyphHRule+"┴") != "" {
		t.Fatalf("row over the wrapped footer = %q, want the border row", row)
	}
}

func TestPinFooterShortFooterUnchanged(t *testing.T) {
	const width, height = 40, 6
	out := pinFooter("body", "esc back", width, height)
	lines := strings.Split(out, "\n")
	if len(lines) != height {
		t.Fatalf("short footer: got %d lines, want %d", len(lines), height)
	}
	if !strings.Contains(lines[height-1], "esc back") {
		t.Fatalf("short footer should sit on the last row, got %q", lines[height-1])
	}
}
