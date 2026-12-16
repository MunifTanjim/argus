package tui

import (
	"fmt"
	"image/color"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/glamour/v2"
	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	uv "github.com/charmbracelet/ultraviolet"
	xansi "github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/transcript"
)

// renderEntry renders entry i of the main stream (no centering) outside any
// group.
func (m tview) renderEntry(i int, selected bool) string {
	return m.renderEntryRow(displayRow{kind: entryRow, entry: i}, selected)
}

func testModel() model {
	return model{
		render: renderCache{
			mdRenderers: map[int]*glamour.TermRenderer{},
			mdCache:     map[string]string{},
		},
		dock:        newDock(),
		termKeyCh:   make(chan termKey, termKeyBuf),
		listScroll:  map[string]int{},
		completions: map[string]map[byte][]api.PromptCompletion{},
		syncSince:   map[string]time.Time{},
		width:       80,
		height:      24,
		// No sidebars: views get the full width under the frame header, so view
		// tests need not account for the tree or file columns.
		left:       leftSidebarState{hidden: true},
		right:      rightSidebarState{hidden: true},
		main:       backStack{homeComp{}},
		appearance: defaultAppearance(),
	}
}

func loaded() model {
	m := testModel()
	m = withView(m, viewSession)
	return withEntries(m, sampleEntries())
}

func TestUserEntryExpandableByWrappedLines(t *testing.T) {
	m := bareTv()
	m.c.m.width = 80

	short := transcript.Entry{ID: "u1", Kind: transcript.EntryUser, Text: "one line"}
	if m.entryExpandable(short) {
		t.Error("short user entry should not be expandable")
	}

	// One newline, but the line is far longer than the bubble width.
	long := transcript.Entry{ID: "u2", Kind: transcript.EntryUser,
		Text: strings.Repeat("word ", 400)}
	if strings.Count(long.Text, "\n") >= maxCollapsedLines {
		t.Fatal("fixture should have few source newlines")
	}
	if !m.entryExpandable(long) {
		t.Error("long-wrapping user entry should be expandable")
	}
}

func TestExpandDefaultsAndToggle(t *testing.T) {
	mm := loaded()
	m := tvOf(&mm)
	think := m.transcript.entries[1]
	if m.entryExpanded(think) {
		t.Errorf("thinking entry should default collapsed")
	}
	if !m.entryExpandable(think) {
		t.Errorf("thinking entry with text should be expandable")
	}
	m.transcript.cursor = 1
	m.setExpanded(1, true)
	if !m.entryExpanded(m.transcript.entries[1]) {
		t.Errorf("thinking entry should be expanded after toggle")
	}
}

func TestFoldKeysExpandAndCollapse(t *testing.T) {
	mm := withVerbose(loaded())
	m := tvOf(&mm)
	m.transcript.cursor = 2 // the expandable thinking entry, inside its group
	if m.entryExpanded(m.transcript.entries[1]) {
		t.Fatal("thinking entry should start collapsed")
	}

	m.handleTranscriptKey(tea.KeyPressMsg{Code: 'l', Text: "l"})
	if !m.entryExpanded(m.transcript.entries[1]) {
		t.Error("l should expand the selected entry")
	}
	m.handleTranscriptKey(tea.KeyPressMsg{Code: 'h', Text: "h"})
	if m.entryExpanded(m.transcript.entries[1]) {
		t.Error("h should collapse the selected entry")
	}
}

func TestLayoutEntries(t *testing.T) {
	mm := loaded()
	m := tvOf(&mm)
	lines, first, _ := m.layoutEntries()
	if len(lines) == 0 {
		t.Fatal("layout produced no lines")
	}
	if len(first) != len(m.transcript.entries) {
		t.Fatalf("first map mismatch: %d vs %d entries", len(first), len(m.transcript.entries))
	}
	// first offsets must be strictly increasing.
	for i := 1; i < len(first); i++ {
		if first[i] <= first[i-1] {
			t.Errorf("first[%d]=%d not after first[%d]=%d", i, first[i], i-1, first[i-1])
		}
	}
}

func TestCursorClamp(t *testing.T) {
	mm := loaded()
	m := tvOf(&mm)
	m.transcript.cursor = 99
	m.clampCursor()
	if m.transcript.cursor != len(m.transcript.entries)-1 {
		t.Errorf("clampCursor = %d, want %d", m.transcript.cursor, len(m.transcript.entries)-1)
	}
	m.transcript.cursor = -5
	m.clampCursor()
	if m.transcript.cursor != 0 {
		t.Errorf("clampCursor = %d, want 0", m.transcript.cursor)
	}
}

func TestRestoreEntryCursorByID(t *testing.T) {
	mm := loaded()
	m := tvOf(&mm)
	m.transcript.cursor = 1
	id, _ := m.currentRowID()

	// Simulate a refresh that prepends an entry, shifting indices.
	m.transcript.entries = append([]transcript.Entry{{ID: "new", Kind: transcript.EntrySystem, Summary: "new"}}, m.transcript.entries...)
	m.restoreEntryCursor(id, false, false)

	if got, _ := m.currentRowID(); got != id {
		t.Errorf("cursor not preserved by id: want %v, got %v", id, got)
	}
}

func TestRestoreEntryCursorKeepsIndexWhenRowGone(t *testing.T) {
	mm := loaded()
	m := tvOf(&mm)
	m.transcript.cursor = 2
	id, _ := m.currentRowID()

	m.transcript.entries = slices.Delete(slices.Clone(m.transcript.entries), 2, 3)
	m.restoreEntryCursor(id, false, false)

	if m.transcript.cursor != 2 {
		t.Errorf("cursor = %d, want 2 (old index)", m.transcript.cursor)
	}
}

func scrollTestView(height int, texts ...string) tview {
	mm := withView(testModel(), viewSession)
	m := tvOf(&mm)
	m.c.m.height = height
	for i, text := range texts {
		m.transcript.entries = append(m.transcript.entries,
			transcript.Entry{ID: fmt.Sprintf("u%d", i), Kind: transcript.EntryUser, Text: text})
	}
	return m
}

func pressScrollKey(m tview, code rune) tview {
	m.handleTranscriptKey(tea.KeyPressMsg{Code: code, Text: string(code)})
	return m
}

func lineScrollTestView() tview {
	m := scrollTestView(14, "a", "b", "c", "d", "e", "f", "g")
	m.transcript.entries[3] = transcript.Entry{ID: "a3", Kind: transcript.EntryText, Text: strings.Repeat("line\n\n", 20)}
	return m
}

func TestLineScrollDownNeverSkipsACard(t *testing.T) {
	m := lineScrollTestView()
	_, first, ends := m.layoutEntries()
	last := len(first) - 1
	for range 200 {
		cursor, scroll := m.transcript.cursor, m.transcript.scroll
		_, end := itemSpan(cursor, first, ends)
		bottomHidden := end > scroll+m.viewportHeight()
		m = pressScrollKey(m, 'j')
		switch {
		case bottomHidden:
			if m.transcript.cursor != cursor || m.transcript.scroll <= scroll {
				t.Fatalf("j with card %d cut off at the bottom should scroll: cursor %d->%d scroll %d->%d", cursor, cursor, m.transcript.cursor, scroll, m.transcript.scroll)
			}
		case cursor < last:
			if m.transcript.cursor != cursor+1 {
				t.Fatalf("j with card %d fully visible should select the next card, cursor=%d", cursor, m.transcript.cursor)
			}
		default:
			if m.transcript.cursor != last || m.transcript.scroll != scroll {
				t.Fatalf("j at the fully visible last card should stay put: cursor=%d scroll %d->%d", m.transcript.cursor, scroll, m.transcript.scroll)
			}
			return
		}
		if !m.cursorVisible() {
			t.Fatalf("j left card %d off screen at scroll %d", m.transcript.cursor, m.transcript.scroll)
		}
	}
	t.Fatal("j never reached the last card")
}

func TestLineScrollUpNeverSkipsACard(t *testing.T) {
	m := lineScrollTestView()
	_, first, ends := m.layoutEntries()
	m.transcript.cursor = len(first) - 1
	m.transcript.scroll = m.maxScroll()
	for range 200 {
		cursor, scroll := m.transcript.cursor, m.transcript.scroll
		start, _ := itemSpan(cursor, first, ends)
		topHidden := start < scroll
		m = pressScrollKey(m, 'k')
		switch {
		case topHidden:
			if m.transcript.cursor != cursor || m.transcript.scroll >= scroll {
				t.Fatalf("k with card %d cut off at the top should scroll: cursor %d->%d scroll %d->%d", cursor, cursor, m.transcript.cursor, scroll, m.transcript.scroll)
			}
		case cursor > 0:
			if m.transcript.cursor != cursor-1 {
				t.Fatalf("k with card %d fully visible should select the previous card, cursor=%d", cursor, m.transcript.cursor)
			}
		default:
			if m.transcript.cursor != 0 || m.transcript.scroll != 0 {
				t.Fatalf("k at the first card should stay put: cursor=%d scroll=%d", m.transcript.cursor, m.transcript.scroll)
			}
			return
		}
		if !m.cursorVisible() {
			t.Fatalf("k left card %d off screen at scroll %d", m.transcript.cursor, m.transcript.scroll)
		}
	}
	t.Fatal("k never reached the first card")
}

func TestLineScrollRevealsNextCardBelowViewport(t *testing.T) {
	m := scrollTestView(14, "a", "b", "c", "d", "e", "f", "g", "h")
	_, first, ends := m.layoutEntries()
	h := m.viewportHeight()
	cursor := 3
	_, end := itemSpan(cursor, first, ends)
	m.transcript.cursor, m.transcript.scroll = cursor, end-h
	if m.transcript.scroll <= 0 || first[cursor+1] < end {
		t.Fatalf("setup: card %d should end at the bottom of a scrolled viewport (h=%d, first=%v)", cursor, h, first)
	}

	m = pressScrollKey(m, 'j')
	if m.transcript.cursor != cursor+1 {
		t.Fatalf("j should select the next card, cursor=%d", m.transcript.cursor)
	}
	if first[cursor+1] >= m.transcript.scroll+h {
		t.Errorf("j should scroll the newly selected card into view, scroll=%d first=%d h=%d", m.transcript.scroll, first[cursor+1], h)
	}
}

func TestLineScrollInsideLongCardKeepsSelection(t *testing.T) {
	m := scrollTestView(14, "a", "b", "c")
	m.transcript.entries[1] = transcript.Entry{ID: "a1", Kind: transcript.EntryText, Text: strings.Repeat("line\n\n", 40)}
	_, first, ends := m.layoutEntries()
	if start, end := itemSpan(1, first, ends); end-start < m.viewportHeight()+6 {
		t.Fatalf("setup: card 1 should be taller than the viewport plus two scroll steps (span=%d, h=%d)", end-start, m.viewportHeight())
	}
	m.transcript.cursor = 1
	m.transcript.scroll = first[1] + 3

	m = pressScrollKey(m, 'j')
	if m.transcript.cursor != 1 {
		t.Errorf("j inside a long card should keep it selected, cursor=%d", m.transcript.cursor)
	}
	m = pressScrollKey(m, 'k')
	m = pressScrollKey(m, 'k')
	if m.transcript.cursor != 1 {
		t.Errorf("k inside a long card should keep it selected, cursor=%d", m.transcript.cursor)
	}
}

func TestLineScrollAtEdgeMovesCursor(t *testing.T) {
	mm := loaded()
	m := tvOf(&mm)
	m.c.m.height = 200 // every card fits: nothing to scroll
	m.transcript.cursor = 0
	last := len(m.transcript.entries) - 1

	for i := 1; i <= last; i++ {
		m.handleTranscriptKey(tea.KeyPressMsg{Code: 'j', Text: "j"})
		if m.transcript.cursor != i || m.transcript.scroll != 0 {
			t.Fatalf("j #%d: cursor=%d scroll=%d, want cursor=%d scroll=0", i, m.transcript.cursor, m.transcript.scroll, i)
		}
	}
	m.handleTranscriptKey(tea.KeyPressMsg{Code: 'j', Text: "j"})
	if m.transcript.cursor != last {
		t.Fatalf("j at the last card should stay put, cursor=%d", m.transcript.cursor)
	}
	m.handleTranscriptKey(tea.KeyPressMsg{Code: tea.KeyUp})
	if m.transcript.cursor != last-1 {
		t.Fatalf("up should select the previous card, cursor=%d", m.transcript.cursor)
	}
}

func TestTranscriptViewRenders(t *testing.T) {
	mm := loaded()
	m := tvOf(&mm)
	out := m.transcriptBody()
	if !strings.Contains(out, "fix the bug") {
		t.Errorf("expected user text in output, got:\n%s", out)
	}
	if !strings.Contains(out, "Opus 4.8") {
		t.Errorf("expected the turn footer's model in output, got:\n%s", out)
	}
}

func TestRenderDetailShell(t *testing.T) {
	m := testModel()
	c := transcript.Entry{
		ID: "sh1", Kind: transcript.EntryShell,
		Text:   "echo hi",
		Detail: "Exit code: 0\nOutput:\nworld\n",
	}
	out, _ := m.renderDetail(c)
	if !strings.Contains(out, "Shell") {
		t.Fatalf("detail should show the Shell header:\n%s", out)
	}
	if !strings.Contains(out, "echo hi") {
		t.Fatalf("detail should show the command:\n%s", out)
	}
	if !strings.Contains(out, "world") || !strings.Contains(out, "Result") {
		t.Fatalf("detail should show the labeled output:\n%s", out)
	}
}

func TestItemRowSubagentLabelHidesStatusAndDesc(t *testing.T) {
	it := transcript.Entry{
		Kind: transcript.EntrySubagent,
		Subagents: []transcript.Subagent{{
			Type:   "default",
			Name:   "Volta",
			Status: "closed",
			Desc:   "the full task message",
		}},
	}
	out := itemRow("", it)
	if !strings.Contains(out, "Spawn Agent: Volta (default)") {
		t.Errorf("expected new label format, got:\n%s", out)
	}
	if strings.Contains(out, "closed") {
		t.Errorf("collapsed row should not show status (visible only when expanded), got:\n%s", out)
	}
	if strings.Contains(out, "full task message") {
		t.Errorf("collapsed row should not show desc (moved to expanded Input), got:\n%s", out)
	}
}

func TestItemRowAgentToolLabel(t *testing.T) {
	wait := transcript.Entry{
		Kind: transcript.EntrySubagent, ToolName: "wait_agent",
		Subagents: []transcript.Subagent{{ID: "a1", Name: "Volta"}},
	}
	if got := itemRow("", wait); !strings.Contains(got, "Wait Agent: Volta") {
		t.Errorf("wait_agent row = %q, want label 'Wait Agent: Volta'", got)
	}
	closeIt := transcript.Entry{
		Kind: transcript.EntrySubagent, ToolName: "close_agent",
		Subagents: []transcript.Subagent{{ID: "a1", Name: "Volta"}},
	}
	if got := itemRow("", closeIt); !strings.Contains(got, "Close Agent: Volta") {
		t.Errorf("close_agent row = %q, want label 'Close Agent: Volta'", got)
	}
}

func TestEditDiffBody(t *testing.T) {
	body, ok := editDiff("Edit", `{"file_path":"/x.go","old_string":"a\nb\nc","new_string":"a\nB\nc"}`)
	if !ok {
		t.Fatal("expected a diff for Edit")
	}
	for _, want := range []string{"/x.go", "- b", "+ B", "  a", "  c"} {
		if !strings.Contains(body, want) {
			t.Errorf("diff missing %q in:\n%s", want, body)
		}
	}
}

func TestEditDiffReplaceAll(t *testing.T) {
	body, ok := editDiff("Edit", `{"file_path":"/x.go","old_string":"x","new_string":"y","replace_all":true}`)
	if !ok || !strings.Contains(body, "replace all") {
		t.Errorf("expected replace-all marker, got ok=%v body=%q", ok, body)
	}
}

func TestWriteDiffAllAdded(t *testing.T) {
	body, ok := editDiff("Write", `{"file_path":"/n.go","content":"line1\nline2"}`)
	if !ok {
		t.Fatal("expected a diff for Write")
	}
	if !strings.Contains(body, "+ line1") || !strings.Contains(body, "+ line2") {
		t.Errorf("write diff should mark all lines added:\n%s", body)
	}
}

func TestEditDiffSkipsNonEditTools(t *testing.T) {
	if _, ok := editDiff("Bash", `{"command":"ls"}`); ok {
		t.Error("Bash should not produce a diff")
	}
}

// colOf is the display column where s starts in the plain line ln, -1 when
// ln lacks it.
func colOf(ln, s string) int {
	i := strings.Index(ln, s)
	if i < 0 {
		return -1
	}
	return xansi.StringWidth(ln[:i])
}

// frameLineWith is the first frame line (with its styles) whose text has s.
func frameLineWith(t *testing.T, m model, s string) string {
	t.Helper()
	for _, l := range strings.Split(m.View().Content, "\n") {
		if strings.Contains(xansi.Strip(l), s) {
			return l
		}
	}
	t.Fatalf("no frame line has %q", s)
	return ""
}

// The transcript's text sits two blank cells from the divider on the left (the
// bar's cell and the gutter's blank) and two from the frame edge on the right
// (textPadRight and the cell past the column).
func TestTranscriptPaddingSymmetric(t *testing.T) {
	m := withTr(idleSession(), func(t *transcriptComp) { t.transcript.cursor = 0 })
	ln := xansi.Strip(frameLineWith(t, m, "Ran go test"))
	div := dividerColumns(ln)[0]
	left := colOf(ln, "Ran") - div - 1
	right := m.width - 1 - colOf(ln, "›")
	if left != detailGutter || right != textPadRight+1 {
		t.Errorf("blank cells left %d, right %d, want %d each:\n%q", left, right, detailGutter, ln)
	}
}

func TestTranscriptTextColumn(t *testing.T) {
	m := withTr(idleSession(), func(t *transcriptComp) { t.transcript.cursor = 0 })
	you := xansi.Strip(frameLineWith(t, m, " You"))
	div := dividerColumns(you)[0]
	if c := colOf(you, Icon.User.Glyph); c != div+1+detailGutter+userBandPadX {
		t.Errorf("the You head's icon is at %d, want past the divider (%d), the gutter and the band pad:\n%q", c, div, you)
	}
	if c := colOf(you, GlyphAccentBarFocused); c != div+1 {
		t.Errorf("the selected entry's bar is at %d, want the divider (%d) + 1:\n%q", c, div, you)
	}
	text := xansi.Strip(frameLineWith(t, m, "I'll check the handler."))
	if c := colOf(text, "I'll"); c != div+1+detailGutter {
		t.Errorf("the assistant text line starts at %d, want past the divider (%d) and the gutter:\n%q", c, div, text)
	}
}

func TestTranscriptSelectedEntryFill(t *testing.T) {
	m := withTr(idleSession(), func(t *transcriptComp) { t.transcript.cursor = 0 })
	last := m.mainRect().Max.X - 1
	check := func(m model, wantBar color.Color, wantRows int) {
		t.Helper()
		var rows int
		for _, l := range strings.Split(m.View().Content, "\n") {
			plain := xansi.Strip(l)
			if !strings.Contains(plain, "│"+GlyphAccentBarFocused) {
				continue
			}
			rows++
			bar := colOf(plain, "│"+GlyphAccentBarFocused) + 1
			buf := rowCells(l, m.width)
			if c := buf.CellAt(bar, 0); !sameColor(c.Style.Fg, wantBar) {
				t.Errorf("bar color = %v, want %v", c.Style.Fg, wantBar)
			}
			for x := bar; x <= last; x++ {
				if c := buf.CellAt(x, 0); c == nil || !sameColor(c.Style.Bg, ColorSurfaceRaised) {
					t.Fatalf("cell %d of a selected line is not raised (bar %d, last %d):\n%q", x, bar, last, plain)
				}
			}
		}
		if rows != wantRows {
			t.Errorf("the selected entry draws %d raised lines, want %d", rows, wantRows)
		}
	}
	check(m, ColorFocus, 4) // the band's pad rows, head and body
	check(withFocus(m, leftSidebar), ColorTextDim, 4)
	// Markdown resets its styles after bold and inline code; the fill must
	// come back after each reset. Inline code's own background is the raised
	// surface too.
	md := withEntries(m, []transcript.Entry{{ID: "t", Kind: transcript.EntryText, Text: "Use **bold** and `code` here.\n\nThen **more** text."}})
	check(withTr(md, func(t *transcriptComp) { t.transcript.cursor = 0 }), ColorFocus, 3)

	line := frameLineWith(t, m, "I'll check the handler.")
	buf := rowCells(line, m.width)
	for x := dividerColumns(xansi.Strip(line))[0] + 1; x <= last; x++ {
		if c := buf.CellAt(x, 0); c != nil && sameColor(c.Style.Bg, ColorSurfaceRaised) {
			t.Fatalf("cell %d of an unselected entry is raised:\n%q", x, line)
		}
	}
}

func TestTranscriptSelectedFallback(t *testing.T) {
	initTheme(deriveTokens(termPalette{}, colorprofile.TrueColor))
	initStyles()
	defer func() { setTestTheme(); initStyles() }()
	v := bareTv()
	for _, e := range []transcript.Entry{
		{Kind: transcript.EntryText, Text: "alpha beta"},
		{Kind: transcript.EntryUser, Text: "fix the bug"},
	} {
		block := v.entryBlock(e, false, true, true, false, 60)
		for _, l := range strings.Split(block, "\n") {
			if !reverseSGR.MatchString(l) || strings.Contains(l, "48;") {
				t.Errorf("fallback selected %v line is not plain reverse video: %q", e.Kind, l)
			}
		}
	}
}

func TestSelectedEditKeepsDiffColor(t *testing.T) {
	v := bareTv()
	e := transcript.Entry{Kind: transcript.EntryTool, ToolName: "Edit", ToolInput: `{"file_path":"a.go","old_string":"old","new_string":"new"}`}
	w := 60
	var seen int
	for _, l := range strings.Split(v.entryBlock(e, true, true, true, false, 60), "\n") {
		plain := xansi.Strip(l)
		var diff color.Color
		switch {
		case strings.Contains(plain, "- old"):
			diff = ColorDiffDel
		case strings.Contains(plain, "+ new"):
			diff = ColorDiffAdd
		default:
			continue
		}
		seen++
		buf := rowCells(l, w)
		at := colOf(plain, "old")
		if diff == ColorDiffAdd {
			at = colOf(plain, "new")
		}
		if c := buf.CellAt(at, 0); !sameColor(c.Style.Fg, diff) {
			t.Errorf("diff text color = %v, want %v: %q", c.Style.Fg, diff, plain)
		}
		for x := 0; x < w; x++ {
			if c := buf.CellAt(x, 0); c == nil || !sameColor(c.Style.Bg, ColorSurfaceRaised) {
				t.Fatalf("cell %d of a selected diff line is not raised: %q", x, plain)
			}
		}
	}
	if seen != 2 {
		t.Fatalf("saw %d diff lines, want 2", seen)
	}
	// Diff lines carry only a color; a span with its own background, as a
	// code block or a pill, keeps it on the raised fill.
	span := lipgloss.NewStyle().Background(ColorDiffAdd).Render("+ new")
	buf := rowCells(selectedBlock("  "+span, true, 20), 20)
	if c := buf.CellAt(detailGutter+2, 0); !sameColor(c.Style.Bg, ColorDiffAdd) {
		t.Errorf("a span's own background = %v, want %v", c.Style.Bg, ColorDiffAdd)
	}
	if c := buf.CellAt(19, 0); !sameColor(c.Style.Bg, ColorSurfaceRaised) {
		t.Errorf("the cell after the span = %v, want the raised fill", c.Style.Bg)
	}
}

// The dock prompt glyph sits at column 1, on the rules' left edge, and the
// dock body starts on the transcript text column: past the divider and the
// gutter.
func TestDockColumns(t *testing.T) {
	m := sessionModel(nil)
	m.height = 30
	m = pressKeys(m, keyMsg("tab"))
	col := -1
	for _, l := range strings.Split(xansi.Strip(paneView(m)), "\n") {
		if c := colOf(l, promptGlyph); c >= 0 {
			col = c
		}
	}
	if col != 1 {
		t.Errorf("the dock's %s is at %d, want 1", promptGlyph, col)
	}
	ask := xansi.Strip(frameLineWith(t, withFocus(waitingSession(), sessionDock), "Allow Bash?"))
	if c, div := colOf(ask, "Allow Bash?"), dividerColumns(ask)[0]; c != div+1+detailGutter {
		t.Errorf("the dock body is at %d, want past the divider (%d) and the gutter:\n%q", c, div, ask)
	}
}

// The bare viewer draws the bar at the terminal's first column, so the fill
// mirrors it out to the last one.
func TestViewerSelectedFillReachesEdge(t *testing.T) {
	m := withTr(historyTranscript(true), func(t *transcriptComp) { t.transcript.cursor = 0 })
	var rows int
	for _, l := range strings.Split(m.View().Content, "\n") {
		if !strings.HasPrefix(xansi.Strip(l), GlyphAccentBarFocused) {
			continue
		}
		rows++
		if c := rowCells(l, m.width).CellAt(m.width-1, 0); c == nil || !sameColor(c.Style.Bg, ColorSurfaceRaised) {
			t.Errorf("the edge cell %d of a selected line is not raised: %q", m.width-1, xansi.Strip(l))
		}
	}
	if rows == 0 {
		t.Fatal("no selected line in the viewer")
	}
}

// With the files sidebar open, the selected fill takes the blank cell before
// the files divider too, as the bar takes the one after the tree divider.
func TestSelectedFillReachesFilesDivider(t *testing.T) {
	m := waitingSession()
	m.width = 160
	m.right.hidden = false
	m, _ = m.syncSidebar()
	m = withTreeLoaded(m, "n1:w1")
	ln := frameLineWith(t, m, " You")
	divs := dividerColumns(xansi.Strip(ln))
	if len(divs) < 2 {
		t.Fatalf("want two dividers: %q", xansi.Strip(ln))
	}
	buf := rowCells(ln, m.width)
	for _, x := range []int{divs[0] + 1, divs[1] - 1} {
		if c := buf.CellAt(x, 0); c == nil || !sameColor(c.Style.Bg, ColorSurfaceRaised) {
			t.Errorf("cell %d (next to a divider) is not raised:\n%q", x, xansi.Strip(ln))
		}
	}
	if c := buf.CellAt(divs[1], 0); c == nil || c.Content != "│" {
		t.Errorf("the files divider is gone at %d:\n%q", divs[1], xansi.Strip(ln))
	}
}

// A selected entry's fill takes the blank cells on each side of the rows; an
// unselected prompt's band leaves them blank, from the text column to the
// text's right edge.
func TestUserBandEdges(t *testing.T) {
	m := withTr(idleSession(), func(t *transcriptComp) { t.transcript.cursor = 0 })
	check := func(m model, wantBg color.Color, left, right int) {
		t.Helper()
		ln := frameLineWith(t, m, " You")
		div := dividerColumns(xansi.Strip(ln))[0]
		buf := rowCells(ln, m.width)
		bgAt := func(x int) bool { c := buf.CellAt(x, 0); return c != nil && sameColor(c.Style.Bg, wantBg) }
		if !bgAt(left) || bgAt(left-1) && left-1 > div {
			t.Errorf("the band starts at %d, want %d:\n%q", left, left, xansi.Strip(ln))
		}
		if !bgAt(right) || right+1 < m.width && bgAt(right+1) {
			t.Errorf("the band ends past or before %d:\n%q", right, xansi.Strip(ln))
		}
	}
	div := dividerColumns(xansi.Strip(frameLineWith(t, m, " You")))[0]
	check(m, ColorSurfaceRaised, div+1, m.width-1)                                                                                 // selected: bar cell to the edge cell
	check(withTr(m, func(t *transcriptComp) { t.transcript.cursor = 1 }), ColorUserBg, div+1+detailGutter, m.width-2-textPadRight) // unselected
}

// fgIs reports whether the cell at x of a rendered line has foreground c.
func fgIs(line string, w, x int, c color.Color) bool {
	cell := rowCells(line, w).CellAt(x, 0)
	return cell != nil && sameColor(cell.Style.Fg, c)
}

// bgIs reports whether the cell at x of a rendered line has background c.
func bgIs(line string, w, x int, c color.Color) bool {
	cell := rowCells(line, w).CellAt(x, 0)
	return cell != nil && sameColor(cell.Style.Bg, c)
}

// lastCell is the last non-blank cell of a plain line and its column.
func lastCell(plain string) (string, int) {
	trimmed := strings.TrimRight(plain, " ")
	w := xansi.StringWidth(trimmed)
	if w == 0 {
		return "", -1
	}
	return xansi.Cut(trimmed, w-1, w), w - 1
}

func TestUserBandHead(t *testing.T) {
	v := bareTv()
	const w = 60
	e := transcript.Entry{Kind: transcript.EntryUser, Text: "fix the bug", Timestamp: "2026-01-02T03:04:05Z"}
	lines := strings.Split(v.entryBlock(e, false, false, true, false, w), "\n")
	if len(lines) != 4 {
		t.Fatalf("the band has %d lines, want a pad row, the head, the body and a pad row:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	for _, i := range []int{0, 3} {
		if strings.TrimSpace(xansi.Strip(lines[i])) != "" || !bgIs(lines[i], w, detailGutter, ColorUserBg) {
			t.Errorf("line %d is not a blank pad row on the band: %q", i, xansi.Strip(lines[i]))
		}
	}
	text := detailGutter + userBandPadX
	head := xansi.Strip(lines[1])
	if c := colOf(head, Icon.User.Glyph); c != text {
		t.Errorf("the head's icon is at %d, want the text column + the band pad, %d: %q", c, text, head)
	}
	if !fgIs(lines[1], w, text, ColorAccent) {
		t.Errorf("the head's icon is not in the accent color: %q", head)
	}
	you := colOf(head, "You")
	if cell := rowCells(lines[1], w).CellAt(you, 0); cell == nil || cell.Style.Attrs&uv.AttrBold == 0 {
		t.Errorf("You is not bold: %q", head)
	}
	clock := clockTime(e.Timestamp)
	if !strings.HasSuffix(strings.TrimRight(head, " "), clock) {
		t.Errorf("the head does not end with the clock %q: %q", clock, head)
	}
	if c := colOf(xansi.Strip(lines[2]), "fix the bug"); c != text {
		t.Errorf("the body is at %d, want %d: %q", c, text, xansi.Strip(lines[2]))
	}
}

func TestUserFoldTenLines(t *testing.T) {
	v := bareTv()
	text := func(n int) string {
		var ls []string
		for i := range n {
			ls = append(ls, fmt.Sprintf("line %d", i+1))
		}
		return strings.Join(ls, "\n")
	}
	ten := transcript.Entry{ID: "u10", Kind: transcript.EntryUser, Text: text(10)}
	eleven := transcript.Entry{ID: "u11", Kind: transcript.EntryUser, Text: text(11)}
	if v.entryExpandable(ten) {
		t.Error("a 10-line prompt folds, want it whole")
	}
	if !v.entryExpandable(eleven) {
		t.Error("an 11-line prompt does not fold")
	}
	w := v.c.m.transcriptWidth()
	if b := xansi.Strip(v.entryBlock(ten, false, false, true, false, w)); strings.Contains(b, "hidden") {
		t.Errorf("a 10-line prompt shows a fold line:\n%s", b)
	}
	b := xansi.Strip(v.entryBlock(eleven, false, false, true, false, w))
	if !strings.Contains(b, hiddenText(1)) || strings.Contains(b, "line 11") {
		t.Errorf("an 11-line prompt does not fold its last line:\n%s", b)
	}
}

func TestAssistantTextNoIcon(t *testing.T) {
	v := bareTv()
	block := v.entryBlock(transcript.Entry{Kind: transcript.EntryText, Text: "alpha beta"}, false, false, true, false, 60)
	first := xansi.Strip(strings.Split(block, "\n")[0])
	if strings.Contains(block, Icon.Output.Glyph) {
		t.Errorf("assistant text carries the output icon: %q", first)
	}
	if c := colOf(first, "alpha"); c != detailGutter {
		t.Errorf("the text starts at %d, want the text column %d: %q", c, detailGutter, first)
	}
}

func TestThinkingLabel(t *testing.T) {
	v := bareTv()
	const w = 60
	e := transcript.Entry{Kind: transcript.EntryThinking, Text: "pondering"}
	for _, expanded := range []bool{false, true} {
		line := strings.Split(v.entryBlock(e, expanded, false, true, false, w), "\n")[0]
		plain := xansi.Strip(line)
		if strings.Contains(plain, "Thinking…") || strings.Contains(plain, "Thought") {
			t.Errorf("old thinking label: %q", plain)
		}
		at := colOf(plain, "Thinking")
		if at < 0 || !fgIs(line, w, at, ColorTextDim) {
			t.Errorf("Thinking is missing or not dim: %q", plain)
		}
		want := "›"
		if expanded {
			want = "⌄"
		}
		if c, x := lastCell(plain); c != want || x != w-1 {
			t.Errorf("expanded=%v: last cell %q at %d, want %q at %d: %q", expanded, c, x, want, w-1, plain)
		}
	}
	empty := xansi.Strip(v.entryBlock(transcript.Entry{Kind: transcript.EntryThinking}, false, false, true, false, w))
	if strings.Contains(empty, "›") {
		t.Errorf("thinking without text has a marker: %q", empty)
	}
}

func TestToolRowStyle(t *testing.T) {
	v := bareTv()
	const w = 60
	for _, failed := range []bool{false, true} {
		e := transcript.Entry{Kind: transcript.EntryTool, ToolName: "Bash", InputPreview: "ls -la", ResultIsError: failed}
		line := strings.Split(v.entryBlock(e, false, false, true, false, w), "\n")[0]
		plain := xansi.Strip(line)
		if !strings.Contains(plain, "Bash  ls -la") {
			t.Errorf("want the label, two spaces, the preview: %q", plain)
		}
		label, color := colOf(plain, "Bash"), ColorAccent
		if failed {
			color = ColorError
		}
		cell := rowCells(line, w).CellAt(label, 0)
		if cell == nil || !sameColor(cell.Style.Fg, color) || cell.Style.Attrs&uv.AttrBold == 0 {
			t.Errorf("failed=%v: the label is not bold in %v: %q", failed, color, plain)
		}
		if failed && !fgIs(line, w, detailGutter, ColorError) {
			t.Errorf("a failed call's icon is not in the error color: %q", plain)
		}
		if !fgIs(line, w, colOf(plain, "ls -la"), ColorTextDim) {
			t.Errorf("the preview is not dim: %q", plain)
		}
		if c, x := lastCell(plain); c != "›" || x != w-1 {
			t.Errorf("last cell %q at %d, want › at %d: %q", c, x, w-1, plain)
		}
	}
	drill := transcript.Entry{Kind: transcript.EntrySubagent, ToolName: "Task",
		Subagents: []transcript.Subagent{{ID: "a1", Type: "Explore", HasTrace: true}}}
	plain := xansi.Strip(v.entryBlock(drill, false, false, true, false, w))
	if strings.Contains(plain, "↵") {
		t.Errorf("a drillable row keeps ↵: %q", plain)
	}
	if c, _ := lastCell(strings.Split(plain, "\n")[0]); c != "›" {
		t.Errorf("a drillable row ends with %q, want ›: %q", c, plain)
	}
	agent := transcript.Entry{Kind: transcript.EntrySubagent, ToolName: workflowToolName,
		Subagents: []transcript.Subagent{{ID: "a2", Name: "worker", Status: "done"}}}
	for _, expanded := range []bool{false, true} {
		plain := xansi.Strip(v.entryBlock(agent, expanded, false, true, false, w))
		if strings.ContainsAny(plain, "›⌄") {
			t.Errorf("a workflow agent row that never expands has a marker: %q", plain)
		}
	}
}

func TestToolRowNarrow(t *testing.T) {
	v := bareTv()
	w := minPaneWidth - 1 // one cell narrower than the narrowest pane
	e := transcript.Entry{Kind: transcript.EntryTool, ToolName: "mcp__plugin_server__a_very_long_tool_name",
		InputPreview: strings.Repeat("preview ", 20)}
	line := strings.Split(v.entryBlock(e, false, false, true, false, w), "\n")[0]
	plain := xansi.Strip(line)
	if got := xansi.StringWidth(line); got > w {
		t.Errorf("the row is %d cells, want at most %d: %q", got, w, plain)
	}
	if c, x := lastCell(plain); c != "›" || x != w-1 {
		t.Errorf("last cell %q at %d, want › at %d: %q", c, x, w-1, plain)
	}
}

func TestTurnEndStyle(t *testing.T) {
	v := bareTv()
	end := func(id, model string, interrupted bool) transcript.Entry {
		return transcript.Entry{ID: id, Kind: transcript.EntryTurnEnd, ModelName: model, Interrupted: interrupted,
			DurationMs: 65000, Thinking: 7, ToolCount: 9, Usage: transcript.Usage{Output: 12345},
			HasContext: true, ContextPct: 42, Timestamp: "2026-01-02T03:04:05Z"}
	}
	v.transcript.entries = []transcript.Entry{end("e1", "model-a", true), end("e2", "model-a", false), end("e3", "model-b", false)}
	w := v.c.m.transcriptWidth()
	clock := clockTime("2026-01-02T03:04:05Z")
	for i, wantModel := range []string{"model-a", "", "model-b"} {
		line := v.renderEntry(i, false)
		plain := xansi.Strip(line)
		if wantModel != "" && !strings.Contains(plain, wantModel) {
			t.Errorf("turn end %d lacks its model %q: %q", i, wantModel, plain)
		}
		if wantModel == "" && strings.Contains(plain, "model-") {
			t.Errorf("turn end %d shows an unchanged model: %q", i, plain)
		}
		if i == 0 && !strings.Contains(plain, "interrupted") {
			t.Errorf("turn end %d lacks interrupted: %q", i, plain)
		}
		for _, bad := range []string{"7", "9", "12", Icon.Thinking.Glyph, "\uEDE8" /* nf-fa-coins */, "\U000F0BE0" /* nf-md-wrench_outline */} {
			if strings.Contains(strings.ReplaceAll(plain, clock, ""), bad) {
				t.Errorf("turn end %d has a count or icon %q: %q", i, bad, plain)
			}
		}
		if !strings.Contains(plain, "1m 5s") || !strings.Contains(plain, "42%") {
			t.Errorf("turn end %d lacks the duration or context: %q", i, plain)
		}
		if !strings.HasSuffix(strings.TrimRight(plain, " "), clock+" "+strings.Repeat(GlyphHRule, 2)) {
			t.Errorf("turn end %d does not end with the clock and ──: %q", i, plain)
		}
		buf := rowCells(line, w+detailGutter)
		for x := range w + detailGutter {
			if c := buf.CellAt(x, 0); c != nil && !isBlank(c.Content) && !sameColor(c.Style.Fg, ColorTextDim) {
				t.Errorf("turn end %d: cell %d %q is not dim: %q", i, x, c.Content, plain)
				break
			}
		}
	}
}

func TestTraceTurnEndShowsModelByItsOwnList(t *testing.T) {
	v := bareTv()
	end := func(id string) transcript.Entry {
		return transcript.Entry{ID: id, Kind: transcript.EntryTurnEnd, ModelName: "model-a", DurationMs: 1000}
	}
	// The main stream's 2.end follows a same-model turn end, so it hides the
	// model; a trace's first turn end numbered 2.end too must still show it.
	v.transcript.entries = []transcript.Entry{end("1.end"), end("2.end")}
	if got := xansi.Strip(v.renderEntry(1, false)); strings.Contains(got, "model-a") {
		t.Fatalf("the main stream's second turn end shows its unchanged model: %q", got)
	}
	f := &detailFrame{items: []transcript.Entry{end("2.end")}, expanded: map[int]bool{}}
	lines, _, _ := v.frameLines(f, v.c.m.transcriptWidth())
	if got := xansi.Strip(strings.Join(lines, "\n")); !strings.Contains(got, "model-a") {
		t.Errorf("the trace's first turn end hides its model:\n%s", got)
	}
}

// withQueue sets the live session's queued prompts.
func withQueue(m model, texts ...string) model {
	q := make([]transcript.QueuedPrompt, len(texts))
	for i, t := range texts {
		q[i] = transcript.QueuedPrompt{Text: t}
	}
	m.transcriptCache = map[string]cachedTranscript{m.cacheKeyFor("s1"): {queue: q}}
	return m
}

func TestQueuedPromptsShowBelowTheLastRow(t *testing.T) {
	m := withQueue(sessionModel(nil), "first queued", "second queued")
	lines, first, ends := tvOf(&m).layoutEntries()
	if len(first) != len(tvOf(&m).displayRows()) {
		t.Fatalf("queued prompts became rows: %d rows, %d spans", len(tvOf(&m).displayRows()), len(first))
	}
	tail := xansi.Strip(strings.Join(lines[ends[len(ends)-1]:], "\n"))
	for _, want := range []string{"first queued", "second queued", "Queued"} {
		if !strings.Contains(tail, want) {
			t.Fatalf("below the last row, want %q:\n%s", want, tail)
		}
	}
	if strings.Index(tail, "first queued") > strings.Index(tail, "second queued") {
		t.Fatalf("queued prompts out of order:\n%s", tail)
	}
}

func TestQueuedPromptsShowWithAnEmptyTranscript(t *testing.T) {
	m := withQueue(sessionModel(nil), "first queued")
	m = withTr(m, func(t *transcriptComp) { t.transcript.entries = nil })
	got := xansi.Strip(tvOf(&m).transcriptBody())
	for _, want := range []string{"no transcript yet", "first queued", "Queued"} {
		if !strings.Contains(got, want) {
			t.Fatalf("an empty transcript, want %q:\n%s", want, got)
		}
	}
}

func TestQueuedPromptsHideInASubagentStream(t *testing.T) {
	m := withQueue(sessionModel(nil), "first queued")
	m = withTr(m, func(t *transcriptComp) { t.sessionSub = subRef{subID: "sub-1"} })
	lines, _, _ := tvOf(&m).layoutEntries()
	if strings.Contains(xansi.Strip(strings.Join(lines, "\n")), "first queued") {
		t.Fatal("a subagent stream shows the session's queue")
	}
}
