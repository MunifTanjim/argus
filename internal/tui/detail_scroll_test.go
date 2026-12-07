package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/MunifTanjim/argus/internal/transcript"
)

// TestDetailLineScrollThroughTallItem verifies Down/Up scroll line-by-line
// through a focused item taller than the viewport (else its lower part is
// unreachable, since a lone item gives the cursor nowhere to move).
func TestDetailLineScrollThroughTallItem(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 40; i++ {
		sb.WriteString("output-line-" + string(rune('A'+i%26)) + "\n")
	}
	m := detailTestModel(transcript.Entry{ID: "a", Kind: transcript.EntryTool, ToolName: "Bash",
		ToolInput: `{"command":"ls -la"}`, Result: sb.String()})
	m.c.m.width, m.c.m.height = 80, 14 // short viewport

	if _, s, e, ok := m.cursorOverflow(m.topFrame()); !ok {
		t.Fatalf("fixture not tall enough to overflow: lines=%d", e-s)
	}

	k := tea.KeyPressMsg{}
	m.actDetailDown(k)
	if got := m.topFrame().scroll; got != 1 {
		t.Fatalf("Down should scroll a tall item one line, scroll=%d", got)
	}
	m.actDetailUp(k)
	if got := m.topFrame().scroll; got != 0 {
		t.Fatalf("Up should scroll back up, scroll=%d", got)
	}
}

// tallFocusedDetailModel drills into a lone item taller than the viewport.
func tallFocusedDetailModel(t *testing.T) tview {
	t.Helper()
	var sb strings.Builder
	for i := 0; i < 40; i++ {
		sb.WriteString("output-line-" + string(rune('A'+i%26)) + "\n")
	}
	m := detailTestModel(transcript.Entry{ID: "a", Kind: transcript.EntryTool, ToolName: "Bash",
		ToolInput: `{"command":"ls -la"}`, Result: sb.String()})
	m.c.m.width, m.c.m.height = 80, 14
	if m.frameMaxScroll(m.topFrame()) == 0 {
		t.Fatal("fixture not tall enough to overflow")
	}
	return m
}

// TestDetailDownAtBottomStaysPut verifies Down on a fully-scrolled last item stays put.
func TestDetailDownAtBottomStaysPut(t *testing.T) {
	m := tallFocusedDetailModel(t)
	maxS := m.frameMaxScroll(m.topFrame())
	m.topFrame().scroll = maxS

	m.actDetailDown(tea.KeyPressMsg{})
	if got := m.topFrame().scroll; got != maxS {
		t.Fatalf("Down at bottom should stay at %d, got %d", maxS, got)
	}
}

// TestDetailBottomReachesTrueBottom verifies G reaches the last line of tall items.
func TestDetailBottomReachesTrueBottom(t *testing.T) {
	k := tea.KeyPressMsg{}

	// Tall focused item.
	m := tallFocusedDetailModel(t)
	m.actDetailBottom(k)
	if want := m.frameMaxScroll(m.topFrame()); m.topFrame().scroll != want || want == 0 {
		t.Fatalf("G on tall item: scroll=%d, want %d (>0)", m.topFrame().scroll, want)
	}

	// Body frame (system entry): no items, scrolls the pre-rendered body.
	m = detailTestModel(transcript.Entry{
		ID: "s", Kind: transcript.EntrySystem, Detail: strings.Repeat("detail-line\n", 60),
	})
	m.c.m.width, m.c.m.height = 80, 14
	if m.topFrame().items != nil {
		t.Fatal("system entry should render as a body frame")
	}
	m.actDetailBottom(k)
	if want := m.frameMaxScroll(m.topFrame()); m.topFrame().scroll != want || want == 0 {
		t.Fatalf("G on body frame: scroll=%d, want %d (>0)", m.topFrame().scroll, want)
	}
}

// manyItemDetailModel builds a detail frame whose collapsed item list is far
// taller than the viewport, so scrolling can push the cursor item off-screen.
func manyItemDetailModel(t *testing.T) tview {
	t.Helper()
	var items []transcript.Entry
	for i := 0; i < 30; i++ {
		items = append(items, transcript.Entry{Kind: transcript.EntryTool, ToolName: "Bash",
			ToolInput: `{"command":"ls"}`, Result: "out"})
	}
	m := detailTestModel(traceFixture("Opus 4.8", items...))
	m.c.m.width, m.c.m.height = 80, 14
	m.c.m.verboseTranscript = true // list each tool, not the group's summary
	if m.frameMaxScroll(m.topFrame()) == 0 {
		t.Fatal("fixture not tall enough to overflow")
	}
	return m
}

func (m tview) cursorLineStart() int {
	f := m.topFrame()
	lines, first := m.frameLines(f, m.c.m.containerWidth())
	start, _ := f.cursorSpan(first, len(lines))
	return start
}

// TestDetailDownReanchorsToViewport verifies that after scrolling the cursor item
// off the top with ctrl+d, Down re-anchors the cursor to a visible item instead
// of moving from the stale off-screen cursor (which would snap the viewport back).
func TestDetailDownReanchorsToViewport(t *testing.T) {
	m := manyItemDetailModel(t)
	k := tea.KeyPressMsg{}
	for i := 0; i < 3; i++ { // scroll item 0 well off the top
		m.actDetailHalfDown(k)
	}
	s0 := m.topFrame().scroll
	if s0 == 0 || m.cursorLineStart() >= s0 {
		t.Fatalf("setup: cursor should be scrolled off-screen (scroll=%d, cursorStart=%d)", s0, m.cursorLineStart())
	}

	m.actDetailDown(k)

	if got := m.topFrame().scroll; got != s0 {
		t.Fatalf("Down should not move the viewport when re-anchoring: scroll %d -> %d", s0, got)
	}
	if start := m.cursorLineStart(); start < s0 {
		t.Fatalf("Down should select a visible item, cursor start=%d < scroll=%d", start, s0)
	}
}

// TestDetailUpReanchorsToViewport is the mirror: with the cursor scrolled off the
// bottom, Up re-anchors to a visible item rather than jumping to cursor-1.
func TestDetailUpReanchorsToViewport(t *testing.T) {
	m := manyItemDetailModel(t)
	m.topFrame().cursor = 29 // last item, far below the top
	m.topFrame().scroll = 0

	m.actDetailUp(tea.KeyPressMsg{})

	if got := m.topFrame().scroll; got != 0 {
		t.Fatalf("Up should not move the viewport when re-anchoring: scroll 0 -> %d", got)
	}
	if start := m.cursorLineStart(); start >= m.detailWindowHeight(m.topFrame()) {
		t.Fatalf("Up should select a visible item, cursor start=%d below viewport", start)
	}
}

// TestDetailHalfDownClampsScroll verifies ctrl+d clamps the scroll offset to the content bounds.
func TestDetailHalfDownClampsScroll(t *testing.T) {
	m := tallFocusedDetailModel(t)
	k := tea.KeyPressMsg{}
	for prev := -1; m.topFrame().scroll != prev; {
		prev = m.topFrame().scroll
		m.actDetailHalfDown(k)
	}
	maxS := m.frameMaxScroll(m.topFrame())
	if got := m.topFrame().scroll; got != maxS {
		t.Fatalf("half-down should clamp to %d, got %d", maxS, got)
	}
	m.actDetailHalfUp(k)
	if got := m.topFrame().scroll; got >= maxS {
		t.Fatalf("half-up after clamped half-down should move up immediately: %d -> %d", maxS, got)
	}
}

func TestDetailPageDownScrollsAFullPage(t *testing.T) {
	m := tallFocusedDetailModel(t)
	m.actDetailPageDown(tea.KeyPressMsg{})
	want := min(m.frameMaxScroll(m.topFrame()), max(1, m.viewportHeight()))
	if got := m.topFrame().scroll; got != want {
		t.Fatalf("page-down scroll = %d, want %d", got, want)
	}
	m.actDetailPageUp(tea.KeyPressMsg{})
	if got := m.topFrame().scroll; got != 0 {
		t.Fatalf("page-up back to the top: scroll = %d", got)
	}
}

// TestDetailUpFromScrollPastEnd verifies Up moves at once when a layout change
// left the scroll past the frame's end.
func TestDetailUpFromScrollPastEnd(t *testing.T) {
	m := tallFocusedDetailModel(t)
	maxS := m.frameMaxScroll(m.topFrame())
	m.topFrame().scroll = maxS + 50
	m.actDetailUp(tea.KeyPressMsg{})
	if got := m.topFrame().scroll; got != maxS-1 {
		t.Errorf("Up should clamp then scroll one line: scroll=%d, want %d", got, maxS-1)
	}
}
