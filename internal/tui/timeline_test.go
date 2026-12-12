package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/transcript"
)

// isMemberGap reports whether line l is a member gap (see memberGap): spaces,
// then the guide or the rail or both, and nothing after.
func isMemberGap(l string) bool {
	l = strings.TrimLeft(ansi.Strip(l), " ")
	return l == "│" || l == "│ │"
}

func tlTool(id, name, preview string) transcript.Entry {
	return transcript.Entry{ID: id, Kind: transcript.EntryTool, ToolName: name, InputPreview: preview}
}

// timelineFixture is a prompt, a group of thinking, Read, Bash and Read, and
// the answer.
func timelineFixture() []transcript.Entry {
	return []transcript.Entry{
		userEntry("u1", "fix it"),
		rtThink("t1"),
		tlTool("r1", "Read", "internal/api/handler.go"),
		tlTool("b1", "Bash", "go test ./..."),
		grouped(tlTool("r2", "Read", "internal/api/routes.go"), 4, "Thought, read 2 files, ran 1 command"),
		rtText("o1", "done"),
	}
}

// timelineModel is groupModel over es, every group expanded. Its rows are the
// prompt, the head, the members, the foot, then what follows.
func timelineModel(es []transcript.Entry) model {
	m := groupModel(true)
	return withTr(m, func(t *transcriptComp) { t.transcript.entries = es })
}

// streamRowLines is row i's stripped lines in the stream, without the blank
// line that may follow it, and a group member's icon column (behind the
// group's guide).
func streamRowLines(m model, i int) (lines []string, iconX int) {
	all, first, _ := tvOf(&m).layoutEntries()
	return rowLinesOf(all, first, i), m.transcriptTextX() + groupIndent
}

// secondLine is line 2 of a member row; it fails when there is none.
func secondLine(t *testing.T, ls []string) string {
	t.Helper()
	if len(ls) < 2 {
		t.Fatalf("member row = %d lines, want 2:\n%s", len(ls), strings.Join(ls, "\n"))
	}
	return ls[1]
}

func rowLinesOf(all []string, first []int, i int) []string {
	end := len(all)
	if i+1 < len(first) {
		end = first[i+1]
	}
	var out []string
	for _, l := range all[first[i]:end] {
		out = append(out, ansi.Strip(l))
	}
	for len(out) > 1 && (strings.TrimSpace(out[len(out)-1]) == "" || isMemberGap(out[len(out)-1])) {
		out = out[:len(out)-1]
	}
	return out
}

// assertTimeline checks rows [from, from+len(previews)) of a list: two lines
// each, the label alone on line 1, the preview at the label column on line 2,
// and the rail in the icon column under every icon but the last.
func assertTimeline(t *testing.T, rowLines func(i int) []string, iconX, from int, previews []string) {
	t.Helper()
	for k, preview := range previews {
		i := from + k
		ls := rowLines(i)
		if len(ls) != 2 {
			t.Fatalf("member row %d = %d lines, want 2:\n%s", i, len(ls), strings.Join(ls, "\n"))
		}
		if preview != "" && strings.Contains(ls[0], preview) {
			t.Errorf("row %d line 1 = %q, want no preview", i, ls[0])
		}
		if got := ansi.Cut(ls[1], iconX+2, iconX+2+len(preview)); got != preview {
			t.Errorf("row %d line 2 = %q, want %q at the label column", i, ls[1], preview)
		}
		want := "│"
		if k == len(previews)-1 {
			want = " "
		}
		if got := cellAt(ls[1], iconX); got != want {
			t.Errorf("row %d line 2 icon cell = %q, want %q", i, got, want)
		}
		if got := cellAt(ls[0], iconX); got == "│" || got == " " {
			t.Errorf("row %d line 1 icon cell = %q, want the icon", i, got)
		}
	}
}

var timelinePreviews = []string{"pondering t1", "internal/api/handler.go", "go test ./...", "internal/api/routes.go"}

func TestTimelineRowsTwoLines(t *testing.T) {
	m := timelineModel(timelineFixture())
	rows := func(i int) []string { ls, _ := streamRowLines(m, i); return ls }
	_, x := streamRowLines(m, 0)
	assertTimeline(t, rows, x, 2, timelinePreviews)
	if ls := rows(3); !strings.Contains(ls[0], "Read") || !strings.HasSuffix(strings.TrimRight(ls[0], " "), "›") {
		t.Errorf("line 1 = %q, want the label and the marker", ls[0])
	}
}

func TestTimelineRail(t *testing.T) {
	m := timelineModel(timelineFixture())
	_, x := streamRowLines(m, 0)
	for _, i := range []int{1, 6} { // the head and the foot
		ls, _ := streamRowLines(m, i)
		for _, l := range ls {
			if cellAt(l, x) == "│" {
				t.Errorf("control row %d draws the rail: %q", i, l)
			}
		}
	}
	ls, _ := streamRowLines(m, 5)
	if got := cellAt(secondLine(t, ls), x); got != " " {
		t.Errorf("the last member's line 2 icon cell = %q, want blank", got)
	}
}

func TestTimelineBlankSubtitle(t *testing.T) {
	es := timelineFixture()
	es[3].InputPreview = ""
	m := timelineModel(es)
	ls, x := streamRowLines(m, 4)
	if len(ls) != 2 {
		t.Fatalf("a tool with no preview = %d lines, want 2:\n%s", len(ls), strings.Join(ls, "\n"))
	}
	if strings.TrimSpace(ansi.Cut(ls[1], x+1, len(ls[1]))) != "" || cellAt(ls[1], x) != "│" {
		t.Errorf("line 2 = %q, want the rail alone", ls[1])
	}
}

func TestTimelineInGroupFrame(t *testing.T) {
	m := timelineModel(timelineFixture())
	m = withTr(m, func(t *transcriptComp) { t.transcript.cursor = 1 }) // the head
	m, _ = upd(m, keyMsg("enter"))
	v := tvOf(&m)
	f := v.topFrame()
	if f == nil || f.groupKey == "" {
		t.Fatal("<CR> on the head should open the group frame")
	}
	f.cursor = -1 // no selection fill
	all, first, _ := v.frameLines(f, m.transcriptWidth())
	rows := func(i int) []string { return rowLinesOf(all, first, i) }
	assertTimeline(t, rows, detailGutter, 0, timelinePreviews)
}

func TestTimelineInTraceFrame(t *testing.T) {
	m := groupFrameModel()
	f := m.topFrame()
	f.groups = map[string]bool{"ft": true}
	f.cursor = -1
	all, first, _ := m.frameLines(f, m.c.m.transcriptWidth())
	rows := func(i int) []string { return rowLinesOf(all, first, i) }
	// The prompt, the head, then the members.
	assertTimeline(t, rows, detailGutter+groupIndent, 2, []string{"pondering ft", "file-fx1", "file-fx2"})
}

func TestTimelineGrows(t *testing.T) {
	m := groupDeltaModel(true)
	m, _ = upd(m, growGroup("r1", "r2", "r3"))
	// Rows: 20 prompts, the head, r1..r3.
	ls, x := streamRowLines(m, 23) // draws, and caches, r3 as the last
	if got := cellAt(secondLine(t, ls), x); got != " " {
		t.Fatalf("r3 as the last member: icon cell = %q, want blank", got)
	}
	// A delta drops the cached rows it resends; set the entries directly so
	// only the row key can tell r3 that it is no longer the last.
	grown := growGroup("r1", "r2", "r3", "r4").delta.Entries
	m = withTr(m, func(t *transcriptComp) { t.transcript.entries = append(t.transcript.entries[:20:20], grown...) })
	ls, _ = streamRowLines(m, 23)
	if got := cellAt(secondLine(t, ls), x); got != "│" {
		t.Errorf("r3 after r4 joined: icon cell = %q, want the rail", got)
	}
}

func TestTimelineExpandedRowBody(t *testing.T) {
	m := timelineModel(timelineFixture())
	m = withTr(m, func(t *transcriptComp) {
		t.transcript.entries[1].Text = "pondering t1\nsecond thought"
		t.transcript.cursor = 2
	})
	m, _ = upd(m, keyMsg("l"))
	m = withTr(m, func(t *transcriptComp) { t.transcript.cursor = 0 })
	ls, x := streamRowLines(m, 2)
	if len(ls) != 3 || !strings.Contains(ls[2], "second thought") {
		t.Fatalf("the expanded thinking row should show its body from line 2:\n%s", strings.Join(ls, "\n"))
	}
	if n := strings.Count(strings.Join(ls, "\n"), "pondering t1"); n != 1 {
		t.Errorf("the first text line shows %d times, want once:\n%s", n, strings.Join(ls, "\n"))
	}
	if got := ansi.Cut(ls[1], x+2, x+2+len("pondering t1")); got != "pondering t1" {
		t.Errorf("line 2 = %q, want the body's first line at the label column", ls[1])
	}
	for _, l := range ls[1:] {
		if cellAt(l, x) != "│" {
			t.Errorf("line %q: want the rail through the body", l)
		}
	}
}

func TestTimelineOutsideGroupUnchanged(t *testing.T) {
	m := timelineModel([]transcript.Entry{userEntry("u1", "go"), tlTool("r1", "Read", "internal/api/handler.go")})
	ls, _ := streamRowLines(m, 1)
	if len(ls) != 1 || !strings.Contains(ls[0], "Read  internal/api/handler.go") {
		t.Errorf("a tool outside a group = %q, want one line, the preview after the label", ls)
	}
}

func TestTimelineLiveTail(t *testing.T) {
	m := timelineModel(autoGroup(timelineFixture()[:5]))
	m.verboseTranscript = false
	m.sessions = map[string]session.Session{"s1": {ID: "s1", Status: session.StatusWorking}}
	// Rows: the prompt, the summary of the older members, the running tool.
	rows := tvOf(&m).displayRows()
	if len(rows) != 3 || rows[2].isControl() {
		t.Fatalf("live rows = %d, want the prompt, the summary and the tail", len(rows))
	}
	ls, _ := streamRowLines(m, 2)
	if len(ls) != 1 || !strings.Contains(ls[0], "Read  internal/api/routes.go") {
		t.Errorf("the live tail = %q, want a plain row", ls)
	}
}

func TestTimelineCursorFillsBothLines(t *testing.T) {
	m := timelineModel(timelineFixture())
	m = withTr(m, func(t *transcriptComp) { t.transcript.cursor = 3 })
	ls, x := streamRowLines(m, 3)
	secondLine(t, ls)
	for _, l := range ls {
		if cellAt(l, x-groupIndent-detailGutter) != GlyphAccentBarFocused {
			t.Errorf("selected member line %q: want the cursor bar", l)
		}
	}
}

func TestTimelineNarrow(t *testing.T) {
	v := bareTv()
	es := autoGroup([]transcript.Entry{
		tlTool("r1", "Read", "internal/api/handlers/very/long/path/to/a/file.go"),
		tlTool("r2", "Read", "b.go"),
	})
	const width = 20
	r := displayRow{kind: entryRow, entry: 0, group: groupInfo{key: "r1", first: 0, last: 1}}
	ls := strings.Split(ansi.Strip(v.entryBlockIn(es, r, false, false, false, false, width)), "\n")
	if len(ls) != 2 {
		t.Fatalf("narrow member = %d lines, want 2:\n%s", len(ls), strings.Join(ls, "\n"))
	}
	if !strings.HasSuffix(strings.TrimRight(ls[0], " "), "›") {
		t.Errorf("line 1 = %q, want it to end in the marker", ls[0])
	}
	for _, l := range ls {
		if w := ansi.StringWidth(l); w > width {
			t.Errorf("line %q is %d cells, want at most %d", l, w, width)
		}
	}
}

func TestTimelineExpandedToolBody(t *testing.T) {
	got := captureClipboard(t)
	var result []string
	for i := 1; i <= 20; i++ {
		result = append(result, fmt.Sprintf("result line %d", i))
	}
	m := visualModel(
		transcript.Entry{ID: "x1", Kind: transcript.EntryTool, ToolName: "Read", ToolInput: `{"file_path":"a.go"}`, InputPreview: "a.go", Result: strings.Join(result, "\n")},
		transcript.Entry{ID: "x2", Kind: transcript.EntryTool, ToolName: "Read", ToolInput: `{"file_path":"b.go"}`, InputPreview: "b.go", Result: "b"},
	)
	// Unfold the group, step onto the first Read, and expand it.
	m = typeKeys(m, "ljl")
	v := tvIn(m)
	all, first, _ := v.layoutEntries()
	c := trOf(m).transcript.cursor
	if r, ok := v.cursorRow(); !ok || r.isControl() || r.entry != 0 {
		t.Fatal("the cursor must be on the first Read")
	}
	ls := rowLinesOf(all, first, c)
	x := m.transcriptTextX() + groupIndent
	if len(ls) < 4 || !strings.Contains(strings.Join(ls, "\n"), "result line 1") {
		t.Fatalf("the expanded Read should show its body:\n%s", strings.Join(ls, "\n"))
	}
	if !strings.Contains(ls[len(ls)-1], "lines hidden") {
		t.Errorf("last line = %q, want the hidden-lines hint", ls[len(ls)-1])
	}
	for _, l := range ls[1:] {
		if cellAt(l, x) != "│" {
			t.Errorf("line %q: want the rail", l)
		}
	}
	for _, l := range ls[2:] {
		if strings.Contains(l, "result line 1") && ansi.Cut(l, x+2, x+3) == " " {
			t.Errorf("body line %q: want the text from the label column", l)
		}
	}
	m = typeKeys(m, "V"+strings.Repeat("j", len(ls)-1))
	m, cmd := typeKeysCmd(m, "y")
	runAll(m, cmd)
	if len(*got) != 1 || !strings.Contains((*got)[0], "result line 1") || strings.Contains((*got)[0], "│") {
		t.Errorf("clipboard = %q, want the body text without the rail", *got)
	}
}

// assertMemberGaps checks that one gap line, the rail at iconX and nothing
// after it, sits between consecutive members (rows from to to).
func assertMemberGaps(t *testing.T, all []string, first, ends []int, from, to, iconX int) {
	t.Helper()
	for i := from; i < to; i++ {
		_, end := itemSpan(i, first, ends)
		if first[i+1]-end != 1 {
			t.Fatalf("rows %d and %d: %d lines between them, want 1", i, i+1, first[i+1]-end)
		}
		gap := ansi.Strip(all[end])
		if !isMemberGap(gap) || cellAt(gap, iconX) != "│" {
			t.Errorf("gap after member row %d = %q, want the rail at column %d", i, gap, iconX)
		}
	}
}

func TestTimelineMemberGap(t *testing.T) {
	m := timelineModel(timelineFixture())
	all, first, ends := tvOf(&m).layoutEntries()
	_, iconX := streamRowLines(m, 2)
	assertMemberGaps(t, all, first, ends, 2, 5, iconX)
	if testing.Verbose() {
		for _, l := range all {
			t.Log(ansi.Strip(l))
		}
	}
	x := m.transcriptTextX()
	for _, i := range []int{1, 5} { // after the head, before the foot
		_, end := itemSpan(i, first, ends)
		if first[i+1]-end != 1 {
			t.Fatalf("after row %d: %d lines before the next row, want 1", i, first[i+1]-end)
		}
		gap := ansi.Strip(all[end])
		if !isMemberGap(gap) || cellAt(gap, x) != "│" || cellAt(gap, iconX) == "│" {
			t.Errorf("gap after row %d = %q, want the guide at column %d and no rail", i, gap, x)
		}
	}
}

func TestTimelineMemberGapInGroupFrame(t *testing.T) {
	m := timelineModel(timelineFixture())
	m = withTr(m, func(t *transcriptComp) { t.transcript.cursor = 1 })
	m, _ = upd(m, keyMsg("enter"))
	v := tvOf(&m)
	f := v.topFrame()
	f.cursor = -1
	all, first, ends := v.frameLines(f, m.transcriptWidth())
	assertMemberGaps(t, all, first, ends, 0, len(first)-1, detailGutter)
}
