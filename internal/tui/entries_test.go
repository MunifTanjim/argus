package tui

import (
	"reflect"
	"strings"
	"testing"
	"unicode"

	tea "charm.land/bubbletea/v2"
	xansi "github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/transcript"
)

// entryBlock renders e on its own, as entryBlockIn draws an entry of a list.
func (m tview) entryBlock(e transcript.Entry, expanded, selected, focused, full bool, width int) string {
	return m.entryBlockIn([]transcript.Entry{e}, displayRow{}, expanded, selected, focused, full, width)
}

func sampleEntries() []transcript.Entry {
	return transcript.MarkGroups([]transcript.Entry{
		{ID: "0", Kind: transcript.EntryUser, Text: "fix the bug", Timestamp: "2026-10-06T14:31:00Z"},
		{ID: "1.0", Kind: transcript.EntryThinking, Text: "reasoning"},
		{ID: "1.1", Kind: transcript.EntryText, Text: "I'll check the handler."},
		{ID: "1.2", Kind: transcript.EntryTool, ToolName: "Bash", ToolID: "tu1", InputPreview: "go test ./..."},
		{ID: "1.end", Kind: transcript.EntryTurnEnd, ModelName: "Opus 4.8", Usage: transcript.Usage{Output: 12300}, DurationMs: 62000},
	}, "")
}

func liveWith(es []transcript.Entry) model {
	m := testModel()
	m.sessions = map[string]session.Session{"s1": {ID: "s1"}}
	m = openLive(m, "s1")
	return withEntries(m, es)
}

// withVerbose shows groups of thinking/tool entries expanded, for tests about
// per-entry behaviour.
func withVerbose(m model) model {
	m.verboseTranscript = true
	return m
}

func TestFlatStreamRendersEachEntry(t *testing.T) {
	m := withVerbose(liveWith(sampleEntries()))
	m.height = 40
	out := xansi.Strip(tvOf(&m).transcriptBody())
	for _, want := range []string{"You", "fix the bug", "Thinking", "I'll check the handler.", "go test ./...", "Opus 4.8", "1m"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "╭") || strings.Contains(out, "╰") {
		t.Errorf("flat stream still draws card borders:\n%s", out)
	}
}

func TestUserBandSpansWidth(t *testing.T) {
	m := liveWith(sampleEntries())
	v := tvOf(&m)
	w := m.transcriptWidth()
	block := v.entryBlock(sampleEntries()[0], false, false, false, false, w)
	for i, l := range strings.Split(block, "\n") {
		if got := xansi.StringWidth(l); got != w {
			t.Errorf("band line %d width = %d, want %d", i, got, w)
		}
	}
}

func TestTurnEndInterrupted(t *testing.T) {
	m := liveWith(nil)
	v := tvOf(&m)
	out := xansi.Strip(v.entryBlock(transcript.Entry{Kind: transcript.EntryTurnEnd, Interrupted: true}, false, false, false, false, 60))
	if !strings.Contains(out, "interrupted") || !strings.Contains(out, GlyphHRule) {
		t.Errorf("footer = %q", out)
	}
}

func TestTurnEndShowsTheSameStatsAsTheApp(t *testing.T) {
	// The same fixture as the app's "turn_end shows the same stats as the TUI".
	m := liveWith(nil)
	v := tvOf(&m)
	e := transcript.Entry{Kind: transcript.EntryTurnEnd, ModelName: "Opus 4.8", Thinking: 2, ToolCount: 5,
		Usage:      transcript.Usage{Input: 900, Output: 12300, CacheRead: 80000},
		HasContext: true, ContextFirstPct: 40, ContextPct: 45, ContextDeltaTokens: 3100,
		DurationMs: 62000, Timestamp: "2026-10-08T14:32:05Z"}
	out := xansi.Strip(v.entryBlock(e, false, false, false, false, 120))
	// As the app: the model, the duration and the context %; the run folds
	// above already count thinking and tools, so no counts or tokens.
	for _, want := range []string{"Opus 4.8", "ctx 45%", "1m 2s", clockTime(e.Timestamp)} {
		if !strings.Contains(out, want) {
			t.Errorf("footer %q lacks %q", out, want)
		}
	}
	for _, bad := range []string{"12.3k", "93.2k", "3.1k", "40%"} {
		if strings.Contains(out, bad) {
			t.Errorf("footer %q shows %q", out, bad)
		}
	}
}

func TestCursorGutterOnlyOnSelected(t *testing.T) {
	m := liveWith(sampleEntries())
	v := tvOf(&m)
	e := sampleEntries()[2]
	sel := xansi.Strip(v.entryBlock(e, false, true, true, false, 60))
	unsel := xansi.Strip(v.entryBlock(e, false, false, true, false, 60))
	if !strings.HasPrefix(sel, GlyphAccentBarFocused) {
		t.Errorf("selected block = %q, want gutter bar", sel)
	}
	if strings.Contains(unsel, GlyphAccentBarFocused) {
		t.Errorf("unselected block has a gutter bar: %q", unsel)
	}
}

func TestThinkingExpands(t *testing.T) {
	m := liveWith(sampleEntries())
	v := tvOf(&m)
	e := sampleEntries()[1]
	if !v.entryExpandable(e) {
		t.Fatal("thinking with text should be expandable")
	}
	if got := xansi.Strip(v.entryBlock(e, false, false, false, false, 60)); strings.Contains(got, "reasoning") {
		t.Errorf("collapsed thinking shows its text: %q", got)
	}
	if got := xansi.Strip(v.entryBlock(e, true, false, false, false, 60)); !strings.Contains(got, "reasoning") {
		t.Errorf("expanded thinking hides its text: %q", got)
	}
}

func TestEntryCursorMovesPerEntry(t *testing.T) {
	m := liveWith(sampleEntries())
	m = withTr(m, func(t *transcriptComp) { t.transcript.cursor = 0 })
	m, _ = onTr(m, func(v tview) tea.Cmd { return v.actScrollDown(tea.KeyPressMsg{}) })
	if got := trOf(m).transcript.cursor; got != 1 {
		t.Errorf("cursor after j = %d, want 1 (next entry)", got)
	}
}

func TestDrillToolOpensFocusedLeaf(t *testing.T) {
	m := withVerbose(liveWith(sampleEntries()))
	m = withTr(m, func(t *transcriptComp) { t.transcript.cursor = 6 }) // the tool, inside its group
	m, _ = onTr(m, func(v tview) tea.Cmd { return v.actDrill(tea.KeyPressMsg{}) })
	tr := trOf(m)
	if tr.historyView != histDetail || len(tr.transcript.detailStack) != 1 {
		t.Fatalf("view=%v stack=%d", tr.historyView, len(tr.transcript.detailStack))
	}
	f := tr.transcript.detailStack[0]
	if !f.focused || len(f.items) != 1 || f.items[0].ID != "1.2" {
		t.Errorf("frame = %+v", f)
	}
}

func TestTurnEndNotDetailable(t *testing.T) {
	m := liveWith(sampleEntries())
	if m.detailable(sampleEntries()[4]) {
		t.Error("turn_end should not open a detail")
	}
}

func TestShellRowCollapsedAndExpanded(t *testing.T) {
	m := liveWith(nil)
	v := tvOf(&m)
	e := transcript.Entry{Kind: transcript.EntryShell, Text: "ls", Detail: "Exit code: 1\nboom", IsError: true}
	col := xansi.Strip(v.entryBlock(e, false, false, false, false, 60))
	if !strings.Contains(col, "$ ls") || strings.Contains(col, "Error") {
		t.Errorf("collapsed shell = %q", col)
	}
	exp := xansi.Strip(v.entryBlock(e, true, false, false, false, 60))
	if !strings.Contains(exp, "Error") {
		t.Errorf("expanded shell = %q", exp)
	}
}

func TestTraceFrameListsAllEntries(t *testing.T) {
	trace := []transcript.Entry{
		{ID: "0", Kind: transcript.EntryUser, Text: "explore"},
		{ID: "1.0", Kind: transcript.EntryText, Text: "found it"},
	}
	m := liveWith([]transcript.Entry{{ID: "1.0", Kind: transcript.EntrySubagent, ToolName: "Task",
		Subagents: []transcript.Subagent{{Type: "Explore", HasTrace: true, Trace: trace}}}})
	m = withTr(m, func(t *transcriptComp) { t.transcript.cursor = 0 })
	m, _ = onTr(m, func(v tview) tea.Cmd { return v.actDrill(tea.KeyPressMsg{}) })
	f := trOf(m).transcript.detailStack[0]
	if len(f.items) != 2 || f.items[0].Kind != transcript.EntryUser {
		t.Errorf("trace frame items = %+v", f.items)
	}
}

// A live subagent drilled from the main stream is the root frame and carries
// the subscription; backing out of it must return to the stream.
func TestLiveSubagentRootBackReturnsToStream(t *testing.T) {
	rc := &recordingClient{}
	m := resumeInto(streamModel(rc), "n1:s1", subagentEntry())
	m = drillSubagent(t, m)
	if tr := trOf(m); tr.historyView != histDetail || len(tr.transcript.detailStack) != 1 || tr.transcript.detailStack[0].subID == "" {
		t.Fatalf("setup: view=%v stack=%+v", tr.historyView, tr.transcript.detailStack)
	}
	m, cmd := upd(m, keyMsg("esc"))
	runCmd(cmd)
	if tr := trOf(m); tr.historyView != histTranscript || len(tr.transcript.detailStack) != 0 {
		t.Errorf("back from the subagent root: view=%v frames=%d, want the stream", tr.historyView, len(tr.transcript.detailStack))
	}
}

// Rows take blank lines by kind (see TestTranscriptSpacing): the folded group
// under the prompt sits after one, the text, the row after it, the turn end and
// the next prompt each sit after one. Spans tile the lines without gaps or
// overlap, the blank lines aside.
func TestSeparatorBetweenEntries(t *testing.T) {
	es := append(sampleEntries(), transcript.Entry{ID: "2", Kind: transcript.EntryUser, Text: "again"})
	m := liveWith(es)
	v := tvOf(&m)
	lines, first, ends := v.layoutEntries()
	if len(first) != 6 {
		t.Fatalf("rows = %d, want 6", len(first))
	}
	var blanks []int
	for i, l := range lines[first[0]:] { // past the session header
		if l == "" {
			blanks = append(blanks, first[0]+i)
		}
	}
	gap := []bool{false, true, true, true, true, true}
	var want []int
	for i := range first {
		if gap[i] {
			want = append(want, first[i]-1)
		}
	}
	if !reflect.DeepEqual(blanks, want) {
		t.Fatalf("blank lines at %v, want %v", blanks, want)
	}
	prevEnd := first[0]
	for i := range first {
		start, end := itemSpan(i, first, ends)
		w := prevEnd
		if gap[i] {
			w++ // the separator
		}
		if start != w || end <= start {
			t.Errorf("span %d = [%d,%d), want start %d and non-empty", i, start, end, w)
		}
		prevEnd = end
	}
	if prevEnd != len(lines) {
		t.Errorf("last span ends at %d, want %d", prevEnd, len(lines))
	}
}

func foldZoneCells(m model) map[int][2]int {
	out := map[int][2]int{}
	for _, a := range m.hits.areas {
		if a.region != regMain {
			continue
		}
		for _, z := range a.zones {
			if z.target.kind == hitFold {
				p := a.rect.Min.Add(z.rect.Min)
				out[z.target.index] = [2]int{p.X, p.Y}
			}
		}
	}
	return out
}

// A row's › or ⌄ (a control row's whole line) is its fold zone: clicking it
// selects and toggles the row. Entries that can't expand get no zone. Rows (verbose): 0
// user, 1 head, 2 thinking, 3 foot, 4 text, 5 head, 6 tool, 7 foot, 8 turn end.
func TestFoldMarkerClickTogglesEntry(t *testing.T) {
	m := withFocus(withMouse(withVerbose(liveWith(sampleEntries()))), mainPane)
	m.height = 40
	lines := strings.Split(xansi.Strip(m.View().Content), "\n")
	zones := foldZoneCells(m)
	for _, i := range []int{1, 2, 3, 5, 6, 7} {
		p, ok := zones[i]
		if !ok {
			t.Fatalf("expandable entry %d has no fold zone (zones %v)", i, zones)
		}
		if cell := xansi.Cut(lines[p[1]], p[0], p[0]+1); strings.TrimSpace(cell) == "" {
			t.Errorf("entry %d: fold zone covers %q, want its icon in %q", i, cell, lines[p[1]])
		}
	}
	for _, i := range []int{0, 4, 8} {
		if _, ok := zones[i]; ok {
			t.Errorf("non-expandable entry %d has a fold zone", i)
		}
	}
	p := zones[2]
	id := sampleEntries()[1].ID
	m, _ = click(m, p[0], p[1])
	if tr := trOf(m); !tr.transcript.expanded[id] || tr.transcript.cursor != 2 {
		t.Fatalf("after click: expanded=%v cursor=%d, want expanded and selected", tr.transcript.expanded[id], tr.transcript.cursor)
	}
	m.View()
	p = foldZoneCells(m)[2]
	m, _ = click(m, p[0], p[1])
	if trOf(m).transcript.expanded[id] {
		t.Error("a second click on the fold marker should collapse the entry")
	}
}

func TestUserBandStripsCR(t *testing.T) {
	m := liveWith(nil)
	v := tvOf(&m)
	out := v.entryBlock(transcript.Entry{Kind: transcript.EntryUser, Text: "one\r\ntwo\r\n"}, false, false, false, false, 60)
	if strings.Contains(out, "\r") {
		t.Errorf("user band kept a carriage return: %q", out)
	}
}

func twoTurns() []transcript.Entry {
	return []transcript.Entry{
		{ID: "0", Kind: transcript.EntryUser, Text: "one"},
		{ID: "1.0", Kind: transcript.EntryText, Text: "a"},
		{ID: "1.end", Kind: transcript.EntryTurnEnd},
		{ID: "2", Kind: transcript.EntryUser, Text: "two"},
		{ID: "3.0", Kind: transcript.EntryTool, ToolName: "Bash", ToolID: "tu1"},
	}
}

func TestPromptJumps(t *testing.T) {
	m := liveWith(twoTurns())
	m = withTr(m, func(t *transcriptComp) { t.transcript.cursor = 1 })
	m, _ = onTr(m, func(v tview) tea.Cmd { return v.actPromptNext(tea.KeyPressMsg{}) })
	if got := trOf(m).transcript.cursor; got != 3 {
		t.Fatalf("next prompt cursor = %d, want 3", got)
	}
	m, _ = onTr(m, func(v tview) tea.Cmd { return v.actPromptNext(tea.KeyPressMsg{}) })
	if got := trOf(m).transcript.cursor; got != 3 {
		t.Fatalf("no later prompt: cursor = %d, want 3", got)
	}
	m, _ = onTr(m, func(v tview) tea.Cmd { return v.actPromptPrev(tea.KeyPressMsg{}) })
	if got := trOf(m).transcript.cursor; got != 0 {
		t.Fatalf("prev prompt cursor = %d, want 0", got)
	}
}

func TestExpandToolFetchesOnce(t *testing.T) {
	m := withVerbose(liveWith(twoTurns()))
	m = withTr(m, func(t *transcriptComp) { t.transcript.cursor = 5 }) // the tool, inside its group
	m, cmd := onTr(m, func(v tview) tea.Cmd { return v.actExpand(tea.KeyPressMsg{}) })
	if cmd == nil {
		t.Fatal("expanding a tool should fetch its body")
	}
	if !trOf(m).transcript.expanded["3.0"] {
		t.Fatal("tool not expanded")
	}
	out := xansi.Strip(tvOf(&m).transcriptBody())
	if !strings.Contains(out, "loading…") {
		t.Errorf("expanded tool before body arrives should show loading…:\n%s", out)
	}
	m, cmd = onTr(m, func(v tview) tea.Cmd {
		v.setExpanded(4, false)
		return v.actExpand(tea.KeyPressMsg{})
	})
	if cmd != nil {
		t.Error("a second expand re-fetched the body")
	}
}

func TestClickFoldFetchesToolBody(t *testing.T) {
	m := withVerbose(liveWith(twoTurns()))
	m, cmd := onTr(m, func(v tview) tea.Cmd { return v.clickFold(5) })
	if cmd == nil {
		t.Fatal("clicking a tool's fold marker should fetch its body")
	}
	if !trOf(m).transcript.expanded["3.0"] {
		t.Fatal("tool not expanded")
	}
	_, cmd = onTr(m, func(v tview) tea.Cmd { return v.clickFold(5) })
	if cmd != nil {
		t.Error("collapsing fetched a body")
	}
}

func TestFoldMarkerClickOnYouTogglesLongPrompt(t *testing.T) {
	es := []transcript.Entry{
		{ID: "0", Kind: transcript.EntryUser, Text: strings.Repeat("line\n", 20), Timestamp: "2026-10-06T14:31:00Z"},
		{ID: "1.0", Kind: transcript.EntryText, Text: "ok"},
	}
	m := withFocus(withMouse(liveWith(es)), mainPane)
	m.height = 60
	lines := strings.Split(xansi.Strip(m.View().Content), "\n")
	p, ok := foldZoneCells(m)[0]
	if !ok {
		t.Fatal("long prompt has no fold zone")
	}
	x := strings.Index(lines[p[1]], "You")
	if x < 0 {
		t.Fatalf("no You on the zone's row %q", lines[p[1]])
	}
	x = xansi.StringWidth(lines[p[1]][:x]) // byte offset -> cell
	m, _ = click(m, x, p[1])
	if tr := trOf(m); !tr.transcript.expanded["0"] || tr.historyView != histTranscript {
		t.Fatalf("click on You: expanded=%v view=%v, want expanded in the stream", tr.transcript.expanded["0"], tr.historyView)
	}
	m.View()
	m, _ = click(m, x, p[1])
	if tr := trOf(m); tr.transcript.expanded["0"] || tr.historyView != histTranscript {
		t.Fatalf("second click on You: expanded=%v view=%v, want collapsed in the stream", tr.transcript.expanded["0"], tr.historyView)
	}
}

func TestFoldMarkerClickTogglesArgusBand(t *testing.T) {
	for _, msgs := range [][]transcript.ArgusMessage{{argusReply}, {argusReply, argusNotice}} {
		es := []transcript.Entry{argusEntry(msgs...), {ID: "1.0", Kind: transcript.EntryText, Text: "ok"}}
		m := withFocus(withMouse(liveWith(es)), mainPane)
		m.height = 60
		lines := strings.Split(xansi.Strip(m.View().Content), "\n")
		p, ok := foldZoneCells(m)[0]
		if !ok {
			t.Fatalf("%d messages: argus band has no fold zone", len(msgs))
		}
		if c := xansi.Cut(lines[p[1]], p[0], p[0]+1); c != "›" {
			t.Fatalf("%d messages: the fold zone covers %q, want ›", len(msgs), c)
		}
		m, _ = click(m, p[0], p[1])
		if !trOf(m).transcript.expanded["u1"] {
			t.Fatalf("%d messages: a click on › should expand the band", len(msgs))
		}
		m.View()
		m, _ = click(m, p[0], p[1])
		if trOf(m).transcript.expanded["u1"] {
			t.Fatalf("%d messages: a second click on ⌄ should fold the band", len(msgs))
		}
	}
}

// Claude ends each thinking block with a blank line; the expanded body drops
// it, as the app does.
func TestExpandedThinkingDropsTrailingBlankLines(t *testing.T) {
	e := transcript.Entry{ID: "th", Kind: transcript.EntryThinking, Text: "first idea\nsecond idea\n\n"}
	m := liveWith([]transcript.Entry{e})
	out := xansi.Strip(tvOf(&m).entryBlock(e, true, false, false, false, m.transcriptWidth()))
	lines := strings.Split(out, "\n")
	if last := strings.TrimSpace(lines[len(lines)-1]); last != "second idea" {
		t.Errorf("the body ends in %q, want the last text line:\n%q", last, out)
	}
}

// Only blank lines go: an indented first line keeps its indent, so it lines up
// with the next.
func TestExpandedThinkingKeepsFirstLineIndent(t *testing.T) {
	e := transcript.Entry{ID: "th", Kind: transcript.EntryThinking, Text: "\n  - step one\n  - step two\n\n"}
	m := liveWith([]transcript.Entry{e})
	out := xansi.Strip(tvOf(&m).entryBlock(e, true, false, false, false, m.transcriptWidth()))
	var one, two string
	for _, l := range strings.Split(out, "\n") {
		if i := strings.Index(l, "- step one"); i >= 0 {
			one = l[:i]
		}
		if i := strings.Index(l, "- step two"); i >= 0 {
			two = l[:i]
		}
	}
	if one == "" || one != two {
		t.Errorf("the step lines do not line up:\n%s", out)
	}
}

func TestAgentMessageFoldsToPreview(t *testing.T) {
	long := transcript.Entry{ID: "1.0", Kind: transcript.EntrySubagent, Text: "Report\n" + strings.Repeat("- finding\n", 20),
		Subagents: []transcript.Subagent{{Name: "Explore", IsTeammate: true}}}
	short := long
	short.Text = "all good"
	idle := long
	idle.Subagents = []transcript.Subagent{{Name: "Explore", IsTeammate: true, Idle: true}}
	m := liveWith([]transcript.Entry{long, short, idle})
	v := tvOf(&m)
	if !v.entryExpandable(long) || !v.entryExpandable(short) || v.entryExpandable(idle) {
		t.Fatalf("expandable: long=%v short=%v idle=%v, want true/true/false",
			v.entryExpandable(long), v.entryExpandable(short), v.entryExpandable(idle))
	}
	if !v.entryHasMarker(long) || v.entryHasMarker(idle) {
		t.Fatalf("marker: long=%v idle=%v, want true/false", v.entryHasMarker(long), v.entryHasMarker(idle))
	}
	w := m.transcriptWidth()
	col := strings.TrimRight(xansi.Strip(v.entryBlock(long, false, false, false, false, w)), "\n")
	if strings.Contains(col, "\n") || !strings.Contains(col, "Explore") || !strings.Contains(col, "Report") ||
		strings.Contains(col, "finding") || !strings.HasSuffix(strings.TrimRight(col, " "), "›") {
		t.Errorf("collapsed agent message, want one line with the name, a preview and ›:\n%s", col)
	}
	exp := xansi.Strip(v.entryBlock(long, true, false, false, false, w))
	if strings.Count(exp, "finding") != 20 || !strings.Contains(strings.Split(exp, "\n")[0], "⌄") {
		t.Errorf("expanded agent message:\n%s", exp)
	}
}

// A rule or a table border has no words, so the preview skips it.
func TestMarkdownPreviewSkipsLinesWithoutWords(t *testing.T) {
	m := liveWith(nil)
	v := tvOf(&m)
	for name, md := range map[string]string{
		"rule":  "---\n\nFix the bug",
		"table": "| name | state |\n|---|---|\n| a | ok |",
	} {
		got := v.mdPreview(md, 60)
		if strings.IndexFunc(got, func(r rune) bool { return unicode.IsLetter(r) }) < 0 {
			t.Errorf("%s: preview %q has no words", name, got)
		}
	}
}

func TestAgentMessageHeadNamesWhatHappened(t *testing.T) {
	text := "## Findings\n\nThe header drops on retry."
	plain := transcript.Entry{ID: "p", Kind: transcript.EntrySubagent, Text: text,
		Subagents: []transcript.Subagent{{Name: "researcher", Color: "blue", IsTeammate: true}}}
	summed := plain
	summed.ID = "s"
	summed.Subagents = []transcript.Subagent{{Name: "researcher", Color: "blue", IsTeammate: true, Summary: "Found the retry header bug"}}
	m := liveWith([]transcript.Entry{plain, summed})
	v := tvOf(&m)
	w := m.transcriptWidth()
	for _, tc := range []struct {
		name     string
		e        transcript.Entry
		expanded bool
		want     []string
		not      []string
	}{
		{"no summary, folded", plain, false, []string{"researcher sent a message", "·  Findings"}, []string{"##"}},
		{"no summary, expanded", plain, true, []string{"researcher sent a message", "The header drops on retry."}, []string{"·"}},
		{"summary, folded", summed, false, []string{"researcher  Found the retry header bug"}, []string{"sent a message", "Findings"}},
		{"summary, expanded", summed, true, []string{"researcher  Found the retry header bug", "The header drops on retry."}, []string{"sent a message"}},
	} {
		head := strings.Split(xansi.Strip(v.entryBlock(tc.e, tc.expanded, false, false, false, w)), "\n")
		all := strings.Join(head, "\n")
		for _, s := range tc.want {
			if !strings.Contains(all, s) {
				t.Errorf("%s: missing %q:\n%s", tc.name, s, all)
			}
		}
		for _, s := range tc.not {
			if strings.Contains(head[0], s) {
				t.Errorf("%s: head has %q: %s", tc.name, s, head[0])
			}
		}
	}
}

func TestAgentMessageIconTakesTeamColor(t *testing.T) {
	e := transcript.Entry{ID: "p", Kind: transcript.EntrySubagent, Text: "hi",
		Subagents: []transcript.Subagent{{Name: "researcher", Color: "green", IsTeammate: true}}}
	m := liveWith([]transcript.Entry{e})
	out := tvOf(&m).entryBlock(e, false, false, false, false, m.transcriptWidth())
	want := Icon.Teammate.WithColor(ColorTeamGreen)
	if want == Icon.Teammate.Glyph || want == Icon.Teammate.Render() {
		t.Fatalf("setup: the team color draws the same as the plain icon: %q", want)
	}
	if !strings.Contains(out, want) {
		t.Errorf("the icon is not in the team color:\n%q\nwant %q", out, want)
	}
}

func TestExpandedSpawnShowsHeaderOnce(t *testing.T) {
	m := liveWith(nil)
	v := tvOf(&m)
	e := transcript.Entry{ID: "s", Kind: transcript.EntrySubagent, ToolName: "spawn_agent",
		Subagents: []transcript.Subagent{{Type: "explorer", Name: "Volta", Desc: "map the auth flow"}}}
	out := xansi.Strip(v.entryBlock(e, true, false, false, false, 80))
	if n := strings.Count(out, "Spawn Agent"); n != 1 {
		t.Errorf("expanded spawn shows its header %d times, want 1:\n%s", n, out)
	}
	if !strings.Contains(out, "map the auth flow") {
		t.Errorf("expanded spawn lost its input:\n%s", out)
	}
}
