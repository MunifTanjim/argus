package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/transcript"
)

// indentFixture is timelineFixture with a tool outside any group at the end.
// Rows: the prompt, the head, four members, the foot, the answer, the tool.
func indentFixture() []transcript.Entry {
	return append(timelineFixture(), tlTool("z1", "Read", "outside.go"))
}

func TestGroupIndentGuide(t *testing.T) {
	m := timelineModel(indentFixture())
	x := m.transcriptTextX()
	head, _ := streamRowLines(m, 1)
	if got := ansi.Cut(head[0], x, x+len("Thought,")); got != "Thought," {
		t.Errorf("head line = %q, want the summary at the text column", head[0])
	}
	for i := 2; i <= 5; i++ {
		ls, _ := streamRowLines(m, i)
		for _, l := range ls {
			if cellAt(l, x) != "│" || strings.TrimSpace(ansi.Cut(l, x+1, x+groupIndent)) != "" {
				t.Errorf("member row %d line %q: want the guide and a space at the text column", i, l)
			}
		}
		if got := cellAt(ls[0], x+groupIndent); got == " " || got == "│" {
			t.Errorf("member row %d line 1 = %q, want the icon at offset %d", i, ls[0], groupIndent)
		}
	}
	foot, _ := streamRowLines(m, 6)
	if ansi.Cut(foot[0], x, x+len("Thought,")) != "Thought," || !strings.HasSuffix(strings.TrimRight(foot[0], " "), "⌃") {
		t.Errorf("foot = %q, want the summary at the head's column and ⌃ last", foot[0])
	}
}

func TestGroupIndentMarkerColumn(t *testing.T) {
	m := timelineModel(indentFixture())
	member, _ := streamRowLines(m, 3)
	outside, _ := streamRowLines(m, 8)
	col := func(l string) int {
		i := strings.LastIndex(l, "›")
		if i < 0 {
			return -1
		}
		return ansi.StringWidth(l[:i])
	}
	if mx, ox := col(member[0]), col(outside[0]); mx < 0 || mx != ox {
		t.Errorf("member › at column %d, outside › at %d:\n%s\n%s", mx, ox, member[0], outside[0])
	}
}

func TestGroupIndentExpandedBody(t *testing.T) {
	m := timelineModel(indentFixture())
	m = withTr(m, func(t *transcriptComp) {
		t.transcript.entries[1].Text = "pondering t1\nsecond thought"
		t.transcript.cursor = 2
	})
	m, _ = upd(m, keyMsg("l"))
	m = withTr(m, func(t *transcriptComp) { t.transcript.cursor = 0 })
	ls, icon := streamRowLines(m, 2)
	x := m.transcriptTextX()
	if len(ls) != 3 {
		t.Fatalf("expanded thinking = %d lines, want 3:\n%s", len(ls), strings.Join(ls, "\n"))
	}
	for _, l := range ls[1:] {
		if cellAt(l, x) != "│" || cellAt(l, icon) != "│" {
			t.Errorf("body line %q: want the guide and the timeline line", l)
		}
	}
}

func TestGroupIndentNotInFrame(t *testing.T) {
	m := timelineModel(timelineFixture())
	m = withTr(m, func(t *transcriptComp) { t.transcript.cursor = 1 })
	m, _ = upd(m, keyMsg("enter"))
	v := tvOf(&m)
	f := v.topFrame()
	f.cursor = -1
	all, first, _ := v.frameLines(f, m.transcriptWidth())
	for i := range first {
		ls := rowLinesOf(all, first, i)
		if got := cellAt(ls[0], detailGutter); got == "│" || got == " " {
			t.Errorf("group frame row %d = %q, want the icon at the text column", i, ls[0])
		}
	}
}

func TestGroupIndentInTraceFrame(t *testing.T) {
	m := groupFrameModel()
	f := m.topFrame()
	f.groups = map[string]bool{"ft": true}
	f.cursor = -1
	all, first, _ := m.frameLines(f, m.c.m.transcriptWidth())
	// The prompt, the head, three members, the foot.
	markerX := m.c.m.transcriptWidth() - 1 // the text area's last cell
	for i := 2; i <= 4; i++ {
		ls := rowLinesOf(all, first, i)
		for _, l := range ls {
			if cellAt(l, detailGutter) != "│" {
				t.Errorf("trace member row %d line %q: want the guide", i, l)
			}
		}
		if got := cellAt(ls[0], detailGutter+groupIndent); got == " " || got == "│" {
			t.Errorf("trace member row %d line 1 = %q, want the icon at offset %d", i, ls[0], groupIndent)
		}
		if got := cellAt(ls[0], markerX); got != "›" {
			t.Errorf("trace member row %d line 1 = %q, want › at column %d", i, ls[0], markerX)
		}
	}
	head, foot := rowLinesOf(all, first, 1), rowLinesOf(all, first, 5)
	if cellAt(foot[0], detailGutter) == "│" || cellAt(foot[0], detailGutter) != cellAt(head[0], detailGutter) {
		t.Errorf("trace foot = %q, want it to start as the head %q", foot[0], head[0])
	}
}

func TestGroupIndentCopy(t *testing.T) {
	got := captureClipboard(t)
	m := visualModel(
		transcript.Entry{ID: "x1", Kind: transcript.EntryTool, ToolName: "Read", ToolInput: `{"file_path":"a.go"}`, InputPreview: "a.go", Result: "a"},
		transcript.Entry{ID: "x2", Kind: transcript.EntryTool, ToolName: "Read", ToolInput: `{"file_path":"b.go"}`, InputPreview: "b.go", Result: "b"},
	)
	m = typeKeys(m, "lj") // unfold the group, onto the first Read
	if r, ok := tvIn(m).cursorRow(); !ok || r.isControl() || r.entry != 0 {
		t.Fatal("the cursor must be on the first Read")
	}
	m = typeKeys(m, "Vj")
	m, cmd := typeKeysCmd(m, "y")
	runAll(m, cmd)
	if len(*got) != 1 {
		t.Fatalf("clipboard = %q, want one copy", *got)
	}
	if text := (*got)[0]; text != "Read\na.go" {
		t.Errorf("clipboard = %q, want %q", text, "Read\na.go")
	}
}

func TestGroupIndentLiveTail(t *testing.T) {
	m := timelineModel(autoGroup(timelineFixture()[:5]))
	m.verboseTranscript = false
	m.sessions = map[string]session.Session{"s1": {ID: "s1", Status: session.StatusWorking}}
	ls, _ := streamRowLines(m, 2) // the running tool
	if got := cellAt(ls[0], m.transcriptTextX()); got == "│" || got == " " {
		t.Errorf("the live tail = %q, want the icon at the text column", ls[0])
	}
}

func TestLiveTailGap(t *testing.T) {
	m := timelineModel(autoGroup(timelineFixture()[:5]))
	m.verboseTranscript = false
	m.sessions = map[string]session.Session{"s1": {ID: "s1", Status: session.StatusWorking}}
	rows := tvOf(&m).displayRows()
	if rows[1].kind != groupSummary || rows[2].group.key != "" {
		t.Fatalf("setup: rows 1 and 2 = %v, %v, want the summary and the live tail", rows[1].kind, rows[2].kind)
	}
	all, first, ends := tvOf(&m).layoutEntries()
	if _, end := itemSpan(1, first, ends); first[2]-end != 1 || all[end] != "" {
		t.Errorf("summary to live tail: %d lines between them, want one blank line", first[2]-end)
	}
}

func TestGroupIndentCursorBar(t *testing.T) {
	m := timelineModel(indentFixture())
	bar := m.transcriptTextX() - detailGutter
	for _, i := range []int{3, 8} { // a member, and the tool outside the group
		m = withTr(m, func(t *transcriptComp) { t.transcript.cursor = i })
		ls, _ := streamRowLines(m, i)
		for _, l := range ls {
			if cellAt(l, bar) != GlyphAccentBarFocused {
				t.Errorf("row %d line %q: want the bar at column %d", i, l, bar)
			}
		}
	}
}

func TestGroupIndentCopyExpandedBody(t *testing.T) {
	m := visualModel(
		transcript.Entry{ID: "x1", Kind: transcript.EntryTool, ToolName: "Read", ToolInput: `{"file_path":"a.go"}`, InputPreview: "a.go", Result: "alpha line\nbeta line"},
		transcript.Entry{ID: "x2", Kind: transcript.EntryTool, ToolName: "Read", ToolInput: `{"file_path":"b.go"}`, InputPreview: "b.go", Result: "b"},
	)
	m = typeKeys(m, "ljl") // unfold the group, onto the first Read, expand it
	if r, ok := tvIn(m).cursorRow(); !ok || r.isControl() || r.entry != 0 || !groupIndented(r) {
		t.Fatal("the cursor must be on the first Read, inside the indented group")
	}
	// A body line sits past the guide and the timeline line.
	if got := charCopy(t, m, "beta line", 0, len("beta line")-1); got != "beta line" {
		t.Errorf("body line copy = %q, want %q", got, "beta line")
	}
}
