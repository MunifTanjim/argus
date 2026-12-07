package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/config"
	"github.com/MunifTanjim/argus/internal/transcript"
)

func rtThink(id string) transcript.Entry {
	return transcript.Entry{ID: id, Kind: transcript.EntryThinking, Text: "pondering " + id}
}

func rtTool(id string) transcript.Entry {
	return transcript.Entry{ID: id, Kind: transcript.EntryTool, ToolName: "Read", InputPreview: "file-" + id}
}

func rtText(id, text string) transcript.Entry {
	return transcript.Entry{ID: id, Kind: transcript.EntryText, Text: text}
}

func rtSpawn(id string) transcript.Entry {
	return transcript.Entry{ID: id, Kind: transcript.EntrySubagent, ToolName: "spawn_agent",
		Subagents: []transcript.Subagent{{ID: "agent-" + id, Type: "explorer"}}}
}

func rtWait(id string) transcript.Entry {
	return transcript.Entry{ID: id, Kind: transcript.EntrySubagent, ToolName: "wait_agent",
		Subagents: []transcript.Subagent{{ID: "agent-x", Name: "Volta"}}}
}

func rtTeammate(id string) transcript.Entry {
	return transcript.Entry{ID: id, Kind: transcript.EntrySubagent, Text: "hello",
		Subagents: []transcript.Subagent{{Name: "bob", IsTeammate: true}}}
}

// rowsDesc describes rows compactly: E:<entry id>, S:<key>:<count>,
// H:<key>, F:<key>.
func rowsDesc(es []transcript.Entry, rows []displayRow) []string {
	var out []string
	for _, r := range rows {
		switch r.kind {
		case entryRow:
			out = append(out, "E:"+es[r.entry].ID)
		case groupSummary:
			out = append(out, fmt.Sprintf("S:%s:%d", r.group.key, r.group.group.Count))
		case groupHead:
			out = append(out, "H:"+r.group.key)
		case groupFoot:
			out = append(out, "F:"+r.group.key)
		}
	}
	return out
}

func assertRows(t *testing.T, es []transcript.Entry, rows []displayRow, want ...string) {
	t.Helper()
	if got := rowsDesc(es, rows); !slices.Equal(got, want) {
		t.Errorf("rows = %v, want %v", got, want)
	}
}

func groupFixture() []transcript.Entry {
	return []transcript.Entry{
		userEntry("u1", "fix it"),
		rtThink("t1"), rtTool("x1"), grouped(rtTool("x2"), 3, "Thought, read 2 files",
			transcript.KindCount{Kind: "thinking", Count: 1}, transcript.KindCount{Kind: "read", Count: 2}),
		rtText("o1", "done"),
		userEntry("u2", "thanks"),
	}
}

func TestBuildRowsFoldsGroupsCollapsed(t *testing.T) {
	es := groupFixture()
	assertRows(t, es, buildRows(es, false, nil, false), "E:u1", "S:t1:3", "E:o1", "E:u2")
}

func TestBuildRowsExpanded(t *testing.T) {
	es := groupFixture()
	assertRows(t, es, buildRows(es, true, nil, false),
		"E:u1", "H:t1", "E:t1", "E:x1", "E:x2", "F:t1", "E:o1", "E:u2")
}

func TestBuildRowsOverridesBeatVerbose(t *testing.T) {
	es := groupFixture()
	assertRows(t, es, buildRows(es, true, map[string]bool{"t1": false}, false), "E:u1", "S:t1:3", "E:o1", "E:u2")
	assertRows(t, es, buildRows(es, false, map[string]bool{"t1": true}, false),
		"E:u1", "H:t1", "E:t1", "E:x1", "E:x2", "F:t1", "E:o1", "E:u2")
}

func grouped(e transcript.Entry, count int, summary string, kinds ...transcript.KindCount) transcript.Entry {
	e.Group = &transcript.Group{Summary: summary, Count: count, CountByKind: kinds}
	return e
}

func TestBuildRowsLiveKeepsNewestToolOut(t *testing.T) {
	es := []transcript.Entry{userEntry("u", "go"), rtThink("t"), rtTool("x1"), grouped(rtTool("x2"), 3, "Thought, read 2 files")}
	assertRows(t, es, buildRows(es, false, nil, true), "E:u", "S:t:3", "E:x2")
	// The older members alone fold; the summary is still the whole group's.
	if r := buildRows(es, false, nil, true)[1]; r.group.first != 1 || r.group.last != 2 {
		t.Errorf("summary range = %d..%d, want 1..2", r.group.first, r.group.last)
	}
	// A group of the running tool alone shows just the tool.
	one := []transcript.Entry{userEntry("u", "go"), grouped(rtTool("x"), 1, "Read file-x")}
	assertRows(t, one, buildRows(one, false, nil, true), "E:u", "E:x")
	// Expanded, idle, or ending in thinking: the group stays whole.
	assertRows(t, es, buildRows(es, true, nil, true), "E:u", "H:t", "E:t", "E:x1", "E:x2", "F:t")
	assertRows(t, es, buildRows(es, false, nil, false), "E:u", "S:t:3")
	think := []transcript.Entry{userEntry("u", "go"), rtTool("x"), grouped(rtThink("t"), 2, "Read file-x")}
	assertRows(t, think, buildRows(think, false, nil, true), "E:u", "S:x:2")
}

func TestBuildRowsFoldsByGroup(t *testing.T) {
	es := []transcript.Entry{rtText("o", "hi"), rtThink("t"), grouped(rtTool("x"), 2, "Thought, read 1 file"), rtText("p", "bye")}
	rows := buildRows(es, false, nil, false)
	assertRows(t, es, rows, "E:o", "S:t:2", "E:p")
	if g := rows[1].group; g.first != 1 || g.last != 2 || g.group.Summary != "Thought, read 1 file" {
		t.Errorf("group = %+v, want [1,2] with the last entry's Group", g)
	}
}

func TestBuildRowsNoGroupUnfolded(t *testing.T) {
	es := []transcript.Entry{rtText("o", "hi"), rtThink("t"), rtTool("x"), rtText("p", "bye")}
	assertRows(t, es, buildRows(es, false, nil, false), "E:o", "E:t", "E:x", "E:p")
}

func TestBuildRowsIgnoresBadCount(t *testing.T) {
	for _, count := range []int{9, 0, -1} {
		es := []transcript.Entry{rtText("o", "hi"), rtThink("t"), grouped(rtTool("x"), count, "s"), rtText("p", "bye")}
		assertRows(t, es, buildRows(es, false, nil, false), "E:o", "E:t", "E:x", "E:p")
	}
}

func TestBuildRowsIgnoresGroupOverText(t *testing.T) {
	es := []transcript.Entry{rtThink("t"), rtText("o", "hi"), grouped(rtTool("x"), 3, "s"), rtText("p", "bye")}
	assertRows(t, es, buildRows(es, false, nil, false), "E:t", "E:o", "E:x", "E:p")
}

func TestBuildRowsIgnoresOverlappingGroup(t *testing.T) {
	es := []transcript.Entry{grouped(rtTool("a"), 1, "one"), rtTool("b"), grouped(rtTool("c"), 3, "bad"), rtTool("d")}
	assertRows(t, es, buildRows(es, false, nil, false), "S:a:1", "E:b", "E:c", "E:d")
}

func TestBuildRowsAdjacentGroups(t *testing.T) {
	es := []transcript.Entry{grouped(rtTool("a"), 1, "one"), rtTool("b"), grouped(rtTool("c"), 2, "two")}
	assertRows(t, es, buildRows(es, false, nil, false), "S:a:1", "S:b:2")
}

func TestControlTextStyles(t *testing.T) {
	g := groupInfo{group: &transcript.Group{Summary: "Read 2 files, ran 1 command, 1 failed", Count: 5, CountByKind: []transcript.KindCount{
		{Kind: "thinking", Count: 1}, {Kind: "read", Count: 2}, {Kind: "bash", Count: 1}, {Kind: "failed", Count: 1}}}}
	r := displayRow{kind: groupSummary, group: g}
	if got := ansi.Strip(controlText(r, config.GroupSummaryText)); !strings.HasSuffix(got, "  Read 2 files, ran 1 command, 1 failed") {
		t.Errorf("text style = %q", got)
	}
	want := strings.Join([]string{
		Icon.Thinking.Glyph + " 1", categoryIcon(transcript.CatRead).Glyph + " 2",
		categoryIcon(transcript.CatBash).Glyph + " 1", Icon.Tool.Err.Glyph + " 1"}, " · ")
	if got := ansi.Strip(controlText(r, config.GroupSummaryIcons)); !strings.HasSuffix(got, "  "+want) {
		t.Errorf("icons style = %q, want suffix %q", got, want)
	}
	r.group.group.ThinkingDuration = 41_800
	want = Icon.Thinking.Glyph + " 42s · " + categoryIcon(transcript.CatRead).Glyph + " 2"
	if got := ansi.Strip(controlText(r, config.GroupSummaryIcons)); !strings.Contains(got, "  "+want) {
		t.Errorf("icons style with thinking time = %q, want %q", got, want)
	}
	r.group.group.ThinkingDuration = 0
	r.group.group.Summary = ""
	if got := ansi.Strip(controlText(r, config.GroupSummaryText)); !strings.HasSuffix(got, "  "+Icon.Thinking.Glyph+" 5") {
		t.Errorf("empty summary = %q, want thinking icon and count", got)
	}
}

func TestBuildRowsSingleEntryGroup(t *testing.T) {
	es := []transcript.Entry{userEntry("u", "hi"), grouped(rtTool("x"), 1, "Read file-x")}
	assertRows(t, es, buildRows(es, false, nil, false), "E:u", "S:x:1")
}

func TestBuildRowsGroupRange(t *testing.T) {
	es := groupFixture()
	rows := buildRows(es, false, nil, false)
	if r := rows[1].group; r.first != 1 || r.last != 3 {
		t.Errorf("group range = [%d,%d], want [1,3]", r.first, r.last)
	}
}

// groupModel is a live transcript holding groupFixture, focused, the cursor on top.
func groupModel(verbose bool) model {
	m := deltaModel()
	m.height = 40
	m.verboseTranscript = verbose
	m = withTr(m, func(t *transcriptComp) {
		t.transcript.entries = groupFixture()
		t.transcript.cursor, t.transcript.scroll = 0, 0
	})
	return withFocus(m, mainPane)
}

func layoutText(m model) string {
	lines, _ := tvOf(&m).layoutEntries()
	return ansi.Strip(strings.Join(lines, "\n"))
}

func TestGroupRowsRender(t *testing.T) {
	m := groupModel(false)
	out := layoutText(m)
	if !strings.Contains(out, Icon.Collapsed.Glyph+"  Thought, read 2 files") {
		t.Errorf("collapsed group should show its summary:\n%s", out)
	}
	if strings.Contains(out, Icon.Thinking.Glyph) {
		t.Errorf("group summary should use words, not icons:\n%s", out)
	}
	if strings.Contains(out, "Thinking") || strings.Contains(out, "file-x1") {
		t.Errorf("collapsed group should hide its entries:\n%s", out)
	}
	m = groupModel(true)
	out = layoutText(m)
	for _, want := range []string{Icon.Expanded.Glyph + "  Thought, read 2 files", "Thinking", "file-x1", "file-x2"} {
		if !strings.Contains(out, want) {
			t.Errorf("expanded group missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, Icon.Collapsed.Glyph) {
		t.Errorf("expanded group should not show the summary:\n%s", out)
	}
	counts := "Thought, read 2 files"
	head, foot := Icon.Expanded.Glyph+"  "+counts, Icon.Collapse.Glyph+"  "+counts
	if strings.Count(out, head) != 1 || strings.Count(out, foot) != 1 || strings.Contains(out, "collapse") {
		t.Errorf("want one head %q (chevron down) and one foot %q (chevron up), no \"collapse\" text:\n%s", head, foot, out)
	}
}

func TestGroupRowsCarryTheCursorGutter(t *testing.T) {
	m := groupModel(false)
	m = withTr(m, func(t *transcriptComp) { t.transcript.cursor = 1 })
	lines, first := tvOf(&m).layoutEntries()
	if got := ansi.Strip(lines[first[1]]); !strings.HasPrefix(got, GlyphAccentBarFocused+" "+Icon.Collapsed.Glyph) {
		t.Errorf("selected summary row = %q, want the accent gutter then ▸", got)
	}
	if sep := lines[first[1]-1]; sep != "" {
		t.Errorf("a blank line should separate rows, got %q", sep)
	}
}

func cursorOf(m model) int { return trOf(m).transcript.cursor }

func TestCursorWalksControlRows(t *testing.T) {
	m := groupModel(false)
	m, _ = upd(m, keyMsg("j"))
	if cursorOf(m) != 1 {
		t.Fatalf("j from the top: cursor = %d, want 1 (the summary row)", cursorOf(m))
	}
	m, _ = upd(m, keyMsg("j"))
	if cursorOf(m) != 2 {
		t.Fatalf("j: cursor = %d, want 2 (the output after the group)", cursorOf(m))
	}
}

func TestExpandAndCollapseGroupByKeys(t *testing.T) {
	m := groupModel(false)
	m = withTr(m, func(t *transcriptComp) { t.transcript.cursor = 1 })
	m, _ = upd(m, keyMsg("l"))
	if !strings.Contains(layoutText(m), Icon.Expanded.Glyph) || cursorOf(m) != 1 {
		t.Fatalf("l on the summary should expand the group, cursor on its head (got %d)", cursorOf(m))
	}
	m, _ = upd(m, keyMsg("h"))
	if strings.Contains(layoutText(m), Icon.Expanded.Glyph) || cursorOf(m) != 1 {
		t.Fatalf("h on the head should collapse the group, cursor on its summary (got %d)", cursorOf(m))
	}
	m, _ = upd(m, keyMsg("enter"))
	if !strings.Contains(layoutText(m), Icon.Expanded.Glyph) {
		t.Fatal("<CR> on the summary should expand the group")
	}
	if trOf(m).historyView != histTranscript {
		t.Fatal("<CR> on a control row must not drill")
	}
	m, _ = upd(m, keyMsg("enter"))
	if strings.Contains(layoutText(m), Icon.Expanded.Glyph) {
		t.Fatal("<CR> on the head should collapse the group")
	}
	// l on the head does nothing: the group stays expanded.
	m, _ = upd(m, keyMsg("l"))
	m, _ = upd(m, keyMsg("l"))
	if !strings.Contains(layoutText(m), Icon.Expanded.Glyph) || cursorOf(m) != 1 {
		t.Fatalf("l on the head should leave the group expanded (cursor %d)", cursorOf(m))
	}
}

func TestCollapseFromFootLandsOnSummary(t *testing.T) {
	m := groupModel(false)
	m.height = 12
	m = withTr(m, func(t *transcriptComp) {
		t.transcript.groups["t1"] = true
		t.transcript.cursor = 5 // the foot row
	})
	tv := tvOf(&m)
	tv.ensureEntryVisible()
	m, _ = upd(m, keyMsg("h"))
	if cursorOf(m) != 1 {
		t.Fatalf("collapse from the foot: cursor = %d, want 1 (the summary)", cursorOf(m))
	}
	if !tvOf(&m).cursorVisible() {
		t.Error("the summary row should be visible after collapsing from the foot")
	}
}

func TestEntryInsideGroupKeepsItsOwnFold(t *testing.T) {
	m := groupModel(true)
	m = withTr(m, func(t *transcriptComp) { t.transcript.cursor = 2 }) // the thinking entry
	m, _ = upd(m, keyMsg("l"))
	if !strings.Contains(layoutText(m), "pondering t1") {
		t.Fatalf("l on an entry inside a group should expand the entry:\n%s", layoutText(m))
	}
	m, _ = upd(m, keyMsg("h"))
	out := layoutText(m)
	if strings.Contains(out, "pondering t1") || !strings.Contains(out, Icon.Expanded.Glyph) {
		t.Fatalf("h on the entry should fold the entry, not the group:\n%s", out)
	}
}

func TestPromptJumpsSkipControlRows(t *testing.T) {
	m := groupModel(false)
	m, _ = upd(m, keyMsg("}"))
	if cursorOf(m) != 3 {
		t.Fatalf("} from the top: cursor = %d, want 3 (u2)", cursorOf(m))
	}
	m, _ = upd(m, keyMsg("{"))
	if cursorOf(m) != 0 {
		t.Fatalf("{: cursor = %d, want 0 (u1)", cursorOf(m))
	}
	m = groupModel(true)
	m, _ = upd(m, keyMsg("}"))
	if cursorOf(m) != 7 {
		t.Fatalf("} over an expanded group: cursor = %d, want 7 (u2)", cursorOf(m))
	}
}

func TestClickExpandsAndCollapsesGroup(t *testing.T) {
	m := withMouse(groupModel(false))
	x, y := itemCell(t, m, regMain, 1)
	m, _ = click(m, x+4, y)
	if !strings.Contains(layoutText(m), Icon.Expanded.Glyph) || cursorOf(m) != 1 {
		t.Fatalf("a click on the summary should expand the group (cursor %d)", cursorOf(m))
	}
	x, y = itemCell(t, m, regMain, 5) // the foot
	m, _ = click(m, x+4, y)
	if strings.Contains(layoutText(m), Icon.Expanded.Glyph) || cursorOf(m) != 1 {
		t.Fatalf("a click on the foot should collapse the group, cursor on the summary (got %d)", cursorOf(m))
	}
}

func TestClickFoldMarkerExpandsGroup(t *testing.T) {
	m := withMouse(groupModel(false))
	m.View()
	x, y, found := 0, 0, false
	for _, a := range m.hits.areas {
		for _, z := range a.zones {
			if z.target.kind == hitFold && z.target.index == 1 {
				x, y, found = a.rect.Min.X+z.rect.Min.X, a.rect.Min.Y+z.rect.Min.Y, true
			}
		}
	}
	if !found {
		t.Fatal("the summary row should carry a fold zone over its ▸")
	}
	m, _ = click(m, x, y)
	if !strings.Contains(layoutText(m), Icon.Expanded.Glyph) {
		t.Fatal("a click on the ▸ should expand the group")
	}
}

func TestDrillOnEntryRowInsideGroup(t *testing.T) {
	m := groupModel(true)
	m = withTr(m, func(t *transcriptComp) { t.transcript.cursor = 3 }) // x1
	m, _ = upd(m, keyMsg("enter"))
	tr := trOf(m)
	if tr.historyView != histDetail || len(tr.transcript.detailStack) != 1 ||
		tr.transcript.detailStack[0].items[0].ID != "x1" {
		t.Fatalf("<CR> on an entry row inside a group should drill into it")
	}
}

// groupDeltaModel is a live transcript ending in a group, which deltas grow.
func groupDeltaModel(verbose bool) model {
	m := deltaModel()
	m.verboseTranscript = verbose
	es := append(userEntries(20), grouped(rtTool("r1"), 1, "ran 1"))
	return withTr(m, func(t *transcriptComp) { t.transcript.entries = es })
}

// growGroup resends the run from its first entry, as the node does when the
// group's last entry changes: the last of ids carries the Group.
func growGroup(ids ...string) transcriptDeltaMsg {
	var es []transcript.Entry
	for _, id := range ids {
		es = append(es, rtTool(id))
	}
	n := len(es)
	es[n-1] = grouped(es[n-1], n, fmt.Sprintf("ran %d", n))
	return transcriptDeltaMsg{ref: subRef{subID: "x", sessionID: "s1"}, delta: api.TranscriptDelta{FromIndex: 20, Entries: es}}
}

func TestFollowStaysOnLastRowAsGroupGrows(t *testing.T) {
	m := groupDeltaModel(false)
	m = withTr(m, func(t *transcriptComp) {
		t.transcript.cursor = 20 // the group's summary, the last row
		t.transcript.scroll = tvOf(&m).maxScroll()
	})
	m, _ = upd(m, growGroup("r1", "r2"))
	if cursorOf(m) != 20 {
		t.Fatalf("cursor = %d, want 20 (still the last row)", cursorOf(m))
	}
	if !strings.Contains(layoutText(m), Icon.Collapsed.Glyph+"  ran 2") {
		t.Fatalf("summary should count the new tool:\n%s", layoutText(m))
	}
	m, _ = upd(m, transcriptDeltaMsg{ref: subRef{subID: "x", sessionID: "s1"},
		delta: api.TranscriptDelta{FromIndex: 22, Entries: []transcript.Entry{userEntry("u-new", "next")}}})
	if cursorOf(m) != 21 {
		t.Fatalf("cursor = %d, want 21 (the new last row)", cursorOf(m))
	}
	if trOf(m).transcript.scroll != tvOf(&m).maxScroll() {
		t.Error("following view should stay at the bottom")
	}
}

func TestRestoreByRowIdentityAcrossGrowingGroup(t *testing.T) {
	m := groupDeltaModel(true)
	// Rows: 20 users, head(20), r1(21), foot(22). Cursor on the foot, scrolled up.
	m = withTr(m, func(t *transcriptComp) { t.transcript.cursor, t.transcript.scroll = 22, 0 })
	m, _ = upd(m, growGroup("r1", "r2"))
	if cursorOf(m) != 23 {
		t.Fatalf("cursor = %d, want 23 (the same foot row, moved down by the new entry)", cursorOf(m))
	}
	if trOf(m).transcript.scroll != 0 {
		t.Error("a scrolled-up view should stay put")
	}
	// The head row keeps its index.
	m = withTr(m, func(t *transcriptComp) { t.transcript.cursor = 20 })
	m, _ = upd(m, growGroup("r1", "r2", "r3"))
	if cursorOf(m) != 20 {
		t.Fatalf("cursor = %d, want 20 (the head row)", cursorOf(m))
	}
}

func TestGroupOverridesSurviveRefresh(t *testing.T) {
	m := groupModel(false)
	m = withTr(m, func(t *transcriptComp) { t.transcript.cursor = 1 })
	m, _ = upd(m, keyMsg("l"))
	m, _ = upd(m, transcriptMsg{id: "s1", entries: groupFixture()})
	if !strings.Contains(layoutText(m), Icon.Expanded.Glyph) {
		t.Fatal("an expanded group should stay expanded across a refresh")
	}
}

func TestToggleVerboseTranscriptCommand(t *testing.T) {
	m := groupModel(false)
	m, _ = upd(m, cmdMsg(projectsKeys.ToggleVerbose.name))
	if !m.verboseTranscript || m.flash != "verbose transcript on" {
		t.Fatalf("verbose=%v flash=%q, want on", m.verboseTranscript, m.flash)
	}
	if out := ansi.Strip(m.View().Content); !strings.Contains(out, Icon.Expanded.Glyph) {
		t.Fatalf("the open transcript should re-render expanded:\n%s", out)
	}
	m, _ = upd(m, cmdMsg(projectsKeys.ToggleVerbose.name))
	if m.verboseTranscript || m.flash != "verbose transcript off" {
		t.Fatalf("verbose=%v flash=%q, want off", m.verboseTranscript, m.flash)
	}
	if out := ansi.Strip(m.View().Content); !strings.Contains(out, Icon.Collapsed.Glyph+"  Thought, read 2 files") {
		t.Fatalf("the open transcript should re-render collapsed:\n%s", out)
	}
}

// groupFrameModel drills into an inline subagent trace holding a group.
func groupFrameModel() tview {
	return detailTestModel(traceFixture("Explore",
		userEntry("fu", "explore"), rtThink("ft"), rtTool("fx1"), rtTool("fx2"), rtText("fo", "found it")))
}

func frameText(m tview) string {
	lines, _ := m.frameLines(m.topFrame(), m.c.m.transcriptWidth())
	return ansi.Strip(strings.Join(lines, "\n"))
}

func TestFrameGroupsCollapsedByDefault(t *testing.T) {
	m := groupFrameModel()
	out := frameText(m)
	if !strings.Contains(out, Icon.Collapsed.Glyph+"  Read 2 files") || strings.Contains(out, "file-fx1") {
		t.Fatalf("a trace frame should fold its group:\n%s", out)
	}
	first, _ := m.frameItemStarts(m.topFrame(), m.c.m.transcriptWidth())
	if len(first) != 3 {
		t.Errorf("frame rows = %d, want 3 (prompt, summary, output)", len(first))
	}
}

func TestFrameGroupExpandCollapseByKeys(t *testing.T) {
	m := groupFrameModel()
	f := m.topFrame()
	k := tea.KeyPressMsg{}
	m.actDetailDown(k)
	if f.cursor != 1 {
		t.Fatalf("down: cursor = %d, want 1 (the summary)", f.cursor)
	}
	m.actDetailExpand(k)
	if !strings.Contains(frameText(m), Icon.Expanded.Glyph+"  Read 2 files") || f.cursor != 1 {
		t.Fatalf("l on the summary should expand the group, cursor on its head (got %d):\n%s", f.cursor, frameText(m))
	}
	m.actDetailCollapse(k)
	if strings.Contains(frameText(m), Icon.Expanded.Glyph) || f.cursor != 1 {
		t.Fatalf("h on the head should collapse the group (cursor %d)", f.cursor)
	}
	m.actDetailDrill(k)
	if len(m.transcript.detailStack) != 1 || !strings.Contains(frameText(m), Icon.Expanded.Glyph) {
		t.Fatal("<CR> on the summary should expand the group, not drill")
	}
	f.cursor = 5 // the foot
	m.actDetailDrill(k)
	if len(m.transcript.detailStack) != 1 || strings.Contains(frameText(m), Icon.Expanded.Glyph) || f.cursor != 1 {
		t.Fatalf("<CR> on the foot should collapse the group onto its summary (cursor %d)", f.cursor)
	}
	m.clickItem(1, false)
	if !strings.Contains(frameText(m), Icon.Expanded.Glyph) {
		t.Fatal("a click on the summary should expand the group")
	}
	f.cursor = 3 // fx1, inside the group
	m.actDetailDrill(k)
	if len(m.transcript.detailStack) != 2 || m.topFrame().items[0].ID != "fx1" {
		t.Fatal("<CR> on an entry row inside a group should drill")
	}
}

// streamedFrame drills into a live subagent and returns a delta deliverer.
func streamedFrame(t *testing.T) (*model, func(from int, es ...transcript.Entry)) {
	t.Helper()
	rc := &recordingClient{}
	m := resumeInto(streamModel(rc), "n1:s1", subagentEntry())
	m, cmd := upd(m, keyMsg("enter"))
	var sub transcriptDeltaMsg
	for _, msg := range execCmd(cmd) {
		if d, ok := msg.(transcriptDeltaMsg); ok {
			sub = d
		}
	}
	if sub.ref.agentID == "" {
		t.Fatal("setup: no subagent subscription")
	}
	mp := &m
	return mp, func(from int, es ...transcript.Entry) {
		d := sub
		d.delta.SubID, d.delta.FromIndex, d.delta.Entries = d.ref.subID, from, es
		*mp, _ = upd(*mp, d)
	}
}

func frameOf(m model) detailFrame { return trOf(m).transcript.detailStack[0] }

func TestFrameFollowsOnLastRow(t *testing.T) {
	m, deliver := streamedFrame(t)
	deliver(0, rtText("s0", "step 0"), grouped(rtTool("r1"), 1, "ran 1"))
	if f := frameOf(*m); f.cursor != 1 {
		t.Fatalf("first load: cursor = %d, want 1 (the group's summary, the last row)", f.cursor)
	}
	deliver(1, rtTool("r1"), grouped(rtTool("r2"), 2, "ran 2"))
	if f := frameOf(*m); f.cursor != 1 {
		t.Fatalf("a growing group: cursor = %d, want 1 (still the last row)", f.cursor)
	}
	if !strings.Contains(viewText(*m), Icon.Collapsed.Glyph+"  ran 2") {
		t.Fatalf("the summary should count the new tool:\n%s", viewText(*m))
	}
	deliver(3, rtText("s3", "step 3"))
	if f := frameOf(*m); f.cursor != 2 {
		t.Errorf("cursor = %d, want 2 (the new last row)", f.cursor)
	}
}

func TestFrameRestoresRowAcrossGrowingGroup(t *testing.T) {
	m, deliver := streamedFrame(t)
	var es []transcript.Entry
	for i := range 30 {
		es = append(es, rtText(fmt.Sprint(i), fmt.Sprint("step ", i)))
	}
	deliver(0, append(es, grouped(rtTool("r1"), 1, "ran 1"))...)
	// Rows: 30 steps, head(30), r1(31), foot(32). Cursor on the foot, scrolled up.
	*m = withTr(*m, func(t *transcriptComp) {
		f := &t.transcript.detailStack[0]
		f.groups = map[string]bool{"r1": true}
		f.cursor, f.scroll = 32, 0
	})
	deliver(30, rtTool("r1"), grouped(rtTool("r2"), 2, "ran 2"))
	if f := frameOf(*m); f.cursor != 33 || f.scroll != 0 {
		t.Fatalf("cursor=%d scroll=%d, want 33 (the same foot row) and 0", f.cursor, f.scroll)
	}
}

func TestToggleVerboseReachesFrames(t *testing.T) {
	m, deliver := streamedFrame(t)
	deliver(0, rtText("s0", "step 0"), grouped(rtTool("r1"), 1, "ran 1"))
	*m, _ = upd(*m, cmdMsg(projectsKeys.ToggleVerbose.name))
	if out := viewText(*m); !strings.Contains(out, Icon.Expanded.Glyph+"  ran 1") {
		t.Fatalf("the open frame should re-render expanded:\n%s", out)
	}
	if f := frameOf(*m); f.cursor != 1 {
		t.Errorf("cursor = %d, want 1 (the head of the group the summary folded)", f.cursor)
	}
}

// Expanding a group near the bottom of the screen scrolls its entries into view.
func TestExpandRevealsGroup(t *testing.T) {
	var es []transcript.Entry
	for i := range 20 {
		es = append(es, transcript.Entry{ID: fmt.Sprint("p", i), Kind: transcript.EntryText, Text: fmt.Sprint("prose ", i)})
	}
	for i := range 4 {
		es = append(es, transcript.Entry{ID: fmt.Sprint("t", i), Kind: transcript.EntryTool, ToolName: "Bash", ToolID: fmt.Sprint("tu", i), InputPreview: fmt.Sprint("cmd-", i)})
	}
	es[len(es)-1] = grouped(es[len(es)-1], 4, "ran 4")
	m := deltaModel()
	m.height = 20
	m = withFocus(m, mainPane)
	m = withTr(m, func(t *transcriptComp) {
		t.transcript.entries = es
		t.transcript.cursor = 20 // the group's summary, the last row
	})
	m = withTr(m, func(t *transcriptComp) { t.transcript.scroll = tvOver(&m, *t).maxScroll() })
	m, _ = upd(m, keyMsg("l"))
	v := tvOf(&m)
	rows := v.displayRows()
	head, foot, ok := groupEdges(rows, "t0")
	if !ok {
		t.Fatal("group did not expand")
	}
	lines, first := v.layoutEntries()
	_, end := itemSpan(foot, first, len(lines))
	start, _ := itemSpan(head, first, len(lines))
	scroll, h := trOf(m).transcript.scroll, v.viewportHeight()
	if end > scroll+h || start < scroll {
		t.Errorf("group lines [%d,%d) not within viewport [%d,%d)", start, end, scroll, scroll+h)
	}
}

// autoGroup marks Group as the node does.
func autoGroup(es []transcript.Entry) []transcript.Entry { return transcript.MarkGroups(es, "") }

func TestGroupRowsRenderIconsStyle(t *testing.T) {
	m := groupModel(false)
	m.groupSummary = config.GroupSummaryIcons
	want := Icon.Collapsed.Glyph + "  " + Icon.Thinking.Glyph + " 1 · " + categoryIcon(transcript.CatRead).Glyph + " 2"
	if out := layoutText(m); !strings.Contains(out, want) {
		t.Errorf("icons style should show %q:\n%s", want, out)
	}
}
