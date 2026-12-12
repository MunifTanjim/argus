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
	text := func(style config.GroupSummaryStyle) string {
		got := ansi.Strip(controlText(r, style, 80))
		if ansi.StringWidth(got) != 80 || !strings.HasSuffix(got, " ›") {
			t.Errorf("summary = %q, want 80 cells ending in ›", got)
		}
		return got
	}
	if got := text(config.GroupSummaryText); !strings.HasPrefix(got, "Read 2 files, ran 1 command, 1 failed ") {
		t.Errorf("text style = %q", got)
	}
	want := strings.Join([]string{
		Icon.Thinking.Glyph + " 1", categoryIcon(transcript.CatRead).Glyph + " 2",
		categoryIcon(transcript.CatBash).Glyph + " 1", Icon.Tool.Err.Glyph + " 1"}, " · ")
	if got := text(config.GroupSummaryIcons); !strings.HasPrefix(got, want+" ") {
		t.Errorf("icons style = %q, want prefix %q", got, want)
	}
	r.group.group.ThinkingDuration = 41_800
	want = Icon.Thinking.Glyph + " 42s · " + categoryIcon(transcript.CatRead).Glyph + " 2"
	if got := text(config.GroupSummaryIcons); !strings.HasPrefix(got, want) {
		t.Errorf("icons style with thinking time = %q, want %q", got, want)
	}
	r.group.group.ThinkingDuration = 0
	r.group.group.Summary = ""
	if got := text(config.GroupSummaryText); !strings.HasPrefix(got, Icon.Thinking.Glyph+" 5 ") {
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
	lines, _, _ := tvOf(&m).layoutEntries()
	return ansi.Strip(strings.Join(lines, "\n"))
}

func TestGroupRowsRender(t *testing.T) {
	m := groupModel(false)
	out := layoutText(m)
	if !folded(out, "Thought, read 2 files") {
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
	for _, want := range []string{"Thought, read 2 files", "Thinking", "file-x1", "file-x2"} {
		if !strings.Contains(out, want) {
			t.Errorf("expanded group missing %q:\n%s", want, out)
		}
	}
	if strings.Count(out, "Thought, read 2 files") != 2 || strings.Count(out, groupOpen) != 1 {
		t.Errorf("want the summary on the head and on the one foot:\n%s", out)
	}
}

// groupOpen is the foot row's marker, shown while a group is expanded.
const groupOpen = collapseMarker

// folded reports whether out shows summary on a collapsed group, with no
// group expanded.
func folded(out, summary string) bool {
	return strings.Contains(out, summary) && !strings.Contains(out, groupOpen)
}

func TestGroupRowsCarryTheCursorGutter(t *testing.T) {
	m := groupModel(false)
	m = withTr(m, func(t *transcriptComp) { t.transcript.cursor = 1 })
	lines, first, _ := tvOf(&m).layoutEntries()
	if got := ansi.Strip(lines[first[1]]); !strings.HasPrefix(got, GlyphAccentBarFocused+" Thought, read 2 files") {
		t.Errorf("selected summary row = %q, want the accent gutter then the summary", got)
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
	if !strings.Contains(layoutText(m), groupOpen) || cursorOf(m) != 1 {
		t.Fatalf("l on the summary should expand the group, cursor on its head (got %d)", cursorOf(m))
	}
	m, _ = upd(m, keyMsg("h"))
	if strings.Contains(layoutText(m), groupOpen) || cursorOf(m) != 1 {
		t.Fatalf("h on the head should collapse the group, cursor on its summary (got %d)", cursorOf(m))
	}
	// l on the head does nothing: the group stays expanded.
	m, _ = upd(m, keyMsg("l"))
	m, _ = upd(m, keyMsg("l"))
	if !strings.Contains(layoutText(m), groupOpen) || cursorOf(m) != 1 {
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
	// The timeline row shows the first line folded or not; ask the state.
	expanded := func(m model) bool { v := tvIn(m); return v.entryExpanded(v.transcript.entries[1]) }
	if !expanded(m) {
		t.Fatalf("l on an entry inside a group should expand the entry:\n%s", layoutText(m))
	}
	m, _ = upd(m, keyMsg("h"))
	out := layoutText(m)
	if expanded(m) || !strings.Contains(out, groupOpen) {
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
	if !strings.Contains(layoutText(m), groupOpen) || cursorOf(m) != 1 {
		t.Fatalf("a click on the summary should expand the group (cursor %d)", cursorOf(m))
	}
	x, y = itemCell(t, m, regMain, 5) // the foot
	m, _ = click(m, x+4, y)
	if strings.Contains(layoutText(m), groupOpen) || cursorOf(m) != 1 {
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
		t.Fatal("the summary row should carry a fold zone")
	}
	m, _ = click(m, x, y)
	if !strings.Contains(layoutText(m), groupOpen) {
		t.Fatal("a click on the fold zone should expand the group")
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
	if !folded(layoutText(m), "ran 2") {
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
	if !strings.Contains(layoutText(m), groupOpen) {
		t.Fatal("an expanded group should stay expanded across a refresh")
	}
}

func TestToggleVerboseTranscriptCommand(t *testing.T) {
	m := groupModel(false)
	m, _ = upd(m, cmdMsg(projectsKeys.ToggleVerbose.name))
	if !m.verboseTranscript || m.flash != "verbose transcript on" {
		t.Fatalf("verbose=%v flash=%q, want on", m.verboseTranscript, m.flash)
	}
	if out := ansi.Strip(m.View().Content); !strings.Contains(out, groupOpen) {
		t.Fatalf("the open transcript should re-render expanded:\n%s", out)
	}
	m, _ = upd(m, cmdMsg(projectsKeys.ToggleVerbose.name))
	if m.verboseTranscript || m.flash != "verbose transcript off" {
		t.Fatalf("verbose=%v flash=%q, want off", m.verboseTranscript, m.flash)
	}
	if out := ansi.Strip(m.View().Content); !folded(out, "Thought, read 2 files") {
		t.Fatalf("the open transcript should re-render collapsed:\n%s", out)
	}
}

// groupFrameModel drills into an inline subagent trace holding a group.
func groupFrameModel() tview {
	return detailTestModel(traceFixture("Explore",
		userEntry("fu", "explore"), rtThink("ft"), rtTool("fx1"), rtTool("fx2"), rtText("fo", "found it")))
}

func frameText(m tview) string {
	lines, _, _ := m.frameLines(m.topFrame(), m.c.m.transcriptWidth())
	return ansi.Strip(strings.Join(lines, "\n"))
}

func TestFrameGroupsCollapsedByDefault(t *testing.T) {
	m := groupFrameModel()
	out := frameText(m)
	if !folded(out, "Read 2 files") || strings.Contains(out, "file-fx1") {
		t.Fatalf("a trace frame should fold its group:\n%s", out)
	}
	_, first, _ := m.frameLayout(m.topFrame(), m.c.m.transcriptWidth())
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
	if out := frameText(m); !strings.Contains(out, groupOpen) || !strings.Contains(out, "Read 2 files") || f.cursor != 1 {
		t.Fatalf("l on the summary should expand the group, cursor on its head (got %d):\n%s", f.cursor, frameText(m))
	}
	m.actDetailCollapse(k)
	if strings.Contains(frameText(m), groupOpen) || f.cursor != 1 {
		t.Fatalf("h on the head should collapse the group (cursor %d)", f.cursor)
	}
	m.actDetailExpand(k)
	f.cursor = 5 // the foot
	m.actDetailCollapse(k)
	if len(m.transcript.detailStack) != 1 || strings.Contains(frameText(m), groupOpen) || f.cursor != 1 {
		t.Fatalf("h on the foot should collapse the group onto its summary (cursor %d)", f.cursor)
	}
	m.clickItem(1, false)
	if !strings.Contains(frameText(m), groupOpen) {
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
	if !folded(viewText(*m), "ran 2") {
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
	if out := viewText(*m); !strings.Contains(out, groupOpen) || !strings.Contains(out, "ran 1") {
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
	_, first, ends := v.layoutEntries()
	_, end := itemSpan(foot, first, ends)
	start, _ := itemSpan(head, first, ends)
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
	want := Icon.Thinking.Glyph + " 1 · " + categoryIcon(transcript.CatRead).Glyph + " 2"
	if out := layoutText(m); !strings.Contains(out, want) {
		t.Errorf("icons style should show %q:\n%s", want, out)
	}
}

func TestGroupSummaryIconsMuted(t *testing.T) {
	m := groupModel(false)
	m.groupSummary = config.GroupSummaryIcons
	raw, _ := controlLine(t, m, 1)
	for _, icon := range []string{StyleDim.Render(Icon.Thinking.Glyph), StyleDim.Render(categoryIcon(transcript.CatRead).Glyph)} {
		if !strings.Contains(raw, icon) {
			t.Errorf("summary row = %q, want the dim icon %q", raw, icon)
		}
	}
	g := groupInfo{group: &transcript.Group{Count: 2}} // an older node's thinking alone
	if got, want := groupText(g, config.GroupSummaryText), StyleDim.Render(Icon.Thinking.Glyph); !strings.HasPrefix(got, want) {
		t.Errorf("thinking-only summary = %q, want the dim icon first", got)
	}
}

// controlLine is row i's head line in the stream, and the cell its marker
// takes: the last cell of the text area.
func controlLine(t *testing.T, m model, i int) (raw string, markerX int) {
	t.Helper()
	lines, first, _ := tvOf(&m).layoutEntries()
	return lines[first[i]], m.transcriptTextX() + m.transcriptWidth() - detailGutter - 1
}

// stripCell is the stripped cell at column x of line.
func stripCell(line string, x int) string { return ansi.Cut(ansi.Strip(line), x, x+1) }

func TestFoldedGroupRow(t *testing.T) {
	m := groupModel(false)
	raw, mx := controlLine(t, m, 1)
	got := ansi.Strip(raw)
	if text := ansi.Cut(got, m.transcriptTextX(), m.transcriptTextX()+len("Thought, read 2 files")); text != "Thought, read 2 files" {
		t.Errorf("summary row = %q, want the summary at the text column", got)
	}
	if strings.Contains(got, Icon.Collapsed.Glyph) {
		t.Errorf("summary row = %q, want no leading chevron", got)
	}
	if c := stripCell(raw, mx); c != "›" {
		t.Errorf("marker cell = %q in %q, want ›", c, got)
	}
	if strings.TrimRight(got, " ") != ansi.Cut(got, 0, mx+1) {
		t.Errorf("summary row = %q, want › as the last cell", got)
	}
	if !strings.Contains(raw, StyleDim.Render("Thought, read 2 files")) || !strings.Contains(raw, rowMarker(false)) {
		t.Errorf("summary row = %q, want the dim summary and a dim ›", raw)
	}
	m.groupSummary = config.GroupSummaryIcons
	raw, mx = controlLine(t, m, 1)
	want := Icon.Thinking.Glyph + " 1 · " + categoryIcon(transcript.CatRead).Glyph + " 2"
	if got := ansi.Strip(raw); !strings.HasPrefix(got[len(ansi.Cut(got, 0, m.transcriptTextX())):], want) || stripCell(raw, mx) != "›" {
		t.Errorf("icons summary row = %q, want %q at the text column and › last", got, want)
	}
}

func TestExpandedGroupRows(t *testing.T) {
	m := groupModel(true)
	x0 := m.transcriptTextX()
	raw, mx := controlLine(t, m, 1)
	got := ansi.Strip(raw)
	if ansi.Cut(got, x0, x0+len("Thought, read 2 files")) != "Thought, read 2 files" || stripCell(raw, mx) != "⌄" {
		t.Errorf("head row = %q, want the summary at the text column and ⌄ last", got)
	}
	if !strings.Contains(raw, StyleDim.Render("Thought, read 2 files")) || !strings.Contains(raw, rowMarker(true)) {
		t.Errorf("head row = %q, want the dim summary and a dim ⌄", raw)
	}
	raw, mx = controlLine(t, m, 5)
	got = ansi.Strip(raw)
	if ansi.Cut(got, x0, x0+len("Thought, read 2 files")) != "Thought, read 2 files" || stripCell(raw, mx) != "⌃" {
		t.Errorf("foot row = %q, want the summary at the text column, as on the head, and ⌃ last", got)
	}
	if !strings.Contains(raw, StyleDim.Render("Thought, read 2 files")) || !strings.Contains(raw, StyleDim.Render("⌃")) {
		t.Errorf("foot row = %q, want the dim summary and a dim ⌃", raw)
	}
	out := layoutText(m)
	for _, g := range []string{"\uF078", "\uF077", Icon.Collapsed.Glyph} { // nf-fa chevrons
		if strings.Contains(out, g) {
			t.Errorf("expanded group shows the chevron %q:\n%s", g, out)
		}
	}
}

// A spawn between two groups would read as one more member: it takes a blank
// line from the control rows on both sides, folded or not.
func TestSpawnBetweenGroupsSpacing(t *testing.T) {
	es := []transcript.Entry{
		userEntry("u1", "go"),
		grouped(rtThink("t1"), 1, "Thought"),
		rtSpawn("sp"),
		grouped(rtThink("t2"), 1, "Thought"),
	}
	for _, expand := range []bool{false, true} {
		m := deltaModel()
		m.height = 80
		m = withTr(m, func(t *transcriptComp) {
			t.transcript.entries = es
			t.transcript.groups = map[string]bool{"t1": expand, "t2": expand}
		})
		v := tvOf(&m)
		rows := v.displayRows()
		lines, first, _ := v.layoutEntries()
		sp := slices.IndexFunc(rows, func(r displayRow) bool { return !r.isControl() && es[r.entry].ID == "sp" })
		if sp < 1 || sp+1 >= len(rows) || !rows[sp-1].isControl() || !rows[sp+1].isControl() {
			t.Fatalf("expand %v: want the spawn between control rows, rows %v", expand, rows)
		}
		for _, i := range []int{sp, sp + 1} {
			if lines[first[i]-1] != "" {
				t.Errorf("expand %v: row %d takes no blank line above it", expand, i)
			}
		}
	}
}

func TestTranscriptSpacing(t *testing.T) {
	bash := func(id string) transcript.Entry {
		return transcript.Entry{ID: id, Kind: transcript.EntryTool, ToolName: "Bash", ToolInput: `{"command":"ls"}`, InputPreview: "ls", Result: "a"}
	}
	es := []transcript.Entry{
		userEntry("u1", "fix it"),
		bash("x0"),
		rtText("o1", "looking"),
		bash("x1"),
		rtThink("t1"),
		grouped(rtTool("g1"), 1, "Read file-g1"),
		bash("x2"), // expanded
		bash("x3"),
		{ID: "s1", Kind: transcript.EntrySystem, Text: "note", Detail: "more"},
		bash("x4"),
		{ID: "sh1", Kind: transcript.EntryShell, Text: "ls", Detail: "a"},
		{ID: "c1", Kind: transcript.EntryCompact, Summary: "compacted"},
		argusEntry(argusReply),
		rtTeammate("tm1"),
		rtThink("t2"), // expanded
		rtThink("t3"),
		rtSpawn("sp1"),
		rtSpawn("sp2"),
		bash("x5"),
		{ID: "e1", Kind: transcript.EntryTurnEnd, DurationMs: 1000},
		userEntry("u2", "thanks"),
	}
	es[12].ID = "a1"
	m := deltaModel()
	m.height = 80
	m = withTr(m, func(t *transcriptComp) {
		t.transcript.entries = es
		t.transcript.expanded = map[string]bool{"x2": true, "t2": true}
	})
	lines, first, _ := tvOf(&m).layoutEntries()
	// gap[i] is whether a blank line comes before row i.
	want := []bool{
		false, // u1: the top of the stream
		true,  // x0: after a user band
		true,  // o1: before text
		true,  // x1: after text
		false, // t1: collapsed rows stack
		false, // g1 summary
		false, // x2
		true,  // x3: after an expanded body
		true,  // s1: before system
		true,  // x4: after system
		true,  // sh1: before shell
		true,  // c1: after shell, before compact
		true,  // a1: before an Argus card
		true,  // tm1: after an Argus card, before a teammate
		true,  // t2: after a teammate
		true,  // t3: after an expanded thinking body
		true,  // sp1: before a subagent spawn
		true,  // sp2: between two subagent spawns
		true,  // x5: after a subagent spawn
		true,  // e1: before a turn end
		true,  // u2: before a user band
	}
	if len(first) != len(want) {
		t.Fatalf("rows = %d, want %d", len(first), len(want))
	}
	for i := range first {
		gap := i > 0 && first[i] > 0 && lines[first[i]-1] == ""
		if gap != want[i] {
			t.Errorf("row %d (%s): blank before = %v, want %v", i, es[min(i, len(es)-1)].ID, gap, want[i])
		}
	}
	if len(lines) > 0 && lines[0] == "" {
		t.Error("the stream starts with a blank line")
	}
	for i := 1; i < len(lines); i++ {
		if lines[i] == "" && lines[i-1] == "" {
			t.Errorf("two blank lines at %d", i-1)
		}
	}
}

func TestFoldClicks(t *testing.T) {
	// Rows: 0 user, 1 head, 2 thinking, 3 tool x1, 4 tool x2, 5 foot, 6 text, 7 user.
	m := withMouse(groupModel(true))
	screen := func(m model) []string { return strings.Split(ansi.Strip(m.View().Content), "\n") }
	lines := screen(m)
	zones := foldZoneCells(m)
	for _, i := range []int{2, 3, 4} {
		p, ok := zones[i]
		if !ok {
			t.Fatalf("row %d has no fold zone (zones %v)", i, zones)
		}
		if c := ansi.Cut(lines[p[1]], p[0], p[0]+1); c != "›" {
			t.Errorf("row %d: fold zone covers %q, want its › in %q", i, c, lines[p[1]])
		}
	}
	// A click on the tool label moves the cursor and does not toggle.
	_, y := itemCell(t, m, regMain, 3)
	x := ansi.StringWidth(lines[y][:strings.Index(lines[y], "Read")]) + 1
	m, _ = click(m, x, y)
	if tr := trOf(m); tr.transcript.expanded["x1"] || tr.transcript.cursor != 3 {
		t.Fatalf("label click: expanded=%v cursor=%d, want the cursor on row 3 and no toggle", tr.transcript.expanded["x1"], tr.transcript.cursor)
	}
	// A click on a tool row's › toggles it.
	m.View()
	p := foldZoneCells(m)[4]
	m, _ = click(m, p[0], p[1])
	if tr := trOf(m); !tr.transcript.expanded["x2"] || tr.transcript.cursor != 4 {
		t.Fatalf("marker click: expanded=%v cursor=%d, want row 4 expanded and selected", tr.transcript.expanded["x2"], tr.transcript.cursor)
	}
	// A click on any cell of a group control row toggles the group.
	m.View()
	p = foldZoneCells(m)[1]
	m, _ = click(m, p[0]+len("Thought, read"), p[1])
	if out := layoutText(m); strings.Contains(out, "file-x1") {
		t.Fatalf("a click inside the head row should fold the group:\n%s", out)
	}
	// The folded summary's › is the last cell of the same zone.
	lines = screen(m)
	p = foldZoneCells(m)[1]
	mx := p[0] + m.transcriptWidth() - detailGutter - 1
	if c := ansi.Cut(lines[p[1]], mx, mx+1); c != "›" {
		t.Fatalf("summary row's last cell = %q in %q, want ›", c, lines[p[1]])
	}
	m, _ = click(m, mx, p[1])
	if out := layoutText(m); !strings.Contains(out, "file-x1") {
		t.Fatalf("a click on the summary's › should unfold the group:\n%s", out)
	}
}

func TestClickGroupFootCollapses(t *testing.T) {
	m := withMouse(groupModel(true))
	lines := strings.Split(ansi.Strip(m.View().Content), "\n")
	p, ok := foldZoneCells(m)[5] // the foot
	if !ok {
		t.Fatal("the foot row has no fold zone")
	}
	mx := p[0] + m.transcriptWidth() - detailGutter - 1
	if got := ansi.Cut(lines[p[1]], p[0], p[0]+len("Thought, read 2 files")); got != "Thought, read 2 files" || ansi.Cut(lines[p[1]], mx, mx+1) != "⌃" {
		t.Fatalf("foot row = %q, want the summary at its zone and ⌃ last", lines[p[1]])
	}
	m, _ = click(m, mx, p[1])
	if out := layoutText(m); !folded(out, "Thought, read 2 files") || cursorOf(m) != 1 {
		t.Fatalf("a click on the foot's ⌃ should collapse the group onto its summary (cursor %d):\n%s", cursorOf(m), out)
	}
}

// frameClickModel is a live session drilled into a trace whose rows are 0
// prompt, 1 the group summary, 2 the output.
func frameClickModel() model {
	m := withFocus(waitingSession(), mainPane)
	m.mouse, m.hits = true, &hitMap{}
	v := tvOf(&m)
	v.transcript.entries = append(v.transcript.entries, traceFixture("Explore",
		userEntry("fu", "explore"), rtThink("ft"), rtTool("fx1"), rtTool("fx2"), rtText("fo", "found it")))
	v.transcript.cursor = len(v.displayRows()) - 1
	v.actDrill(tea.KeyPressMsg{})
	v.put()
	return m
}

func TestFrameFoldClicks(t *testing.T) {
	m := frameClickModel()
	frame := func(m model) (*detailFrame, []displayRow) {
		v := tvOf(&m)
		f := v.topFrame()
		return f, v.frameRows(f)
	}
	if f, rows := frame(m); f == nil || len(rows) != 3 {
		t.Fatalf("setup: frame rows = %d, want 3", len(rows))
	}
	iw := m.transcriptWidth() - detailGutter
	// Any cell of the summary row unfolds the group.
	m.View()
	p, ok := foldZoneCells(m)[1]
	if !ok {
		t.Fatal("the frame's summary row has no fold zone")
	}
	m, _ = click(m, p[0]+3, p[1])
	f, rows := frame(m)
	if len(rows) != 7 {
		t.Fatalf("a click on the summary should unfold the group: rows = %d, want 7", len(rows))
	}
	// Rows: 0 prompt, 1 head, 2 thinking, 3 fx1, 4 fx2, 5 foot, 6 output.
	lines := strings.Split(ansi.Strip(m.View().Content), "\n")
	zones := foldZoneCells(m)
	for _, i := range []int{2, 3, 4} {
		p, ok := zones[i]
		if !ok {
			t.Fatalf("frame row %d has no fold zone (zones %v)", i, zones)
		}
		if c := ansi.Cut(lines[p[1]], p[0], p[0]+1); c != "›" || p[0] != zones[1][0]+iw-1 {
			t.Errorf("frame row %d: fold zone covers %q at %d, want its › in the last cell", i, c, p[0])
		}
	}
	// A click on the tool label moves the cursor only.
	y := zones[3][1]
	x := ansi.StringWidth(lines[y][:strings.Index(lines[y], "Read")]) + 1
	m, _ = click(m, x, y)
	if f, rows = frame(m); f.cursor != 3 || f.isExpanded(rows[3].entry) {
		t.Fatalf("label click: cursor=%d expanded=%v, want the cursor on row 3 and no toggle", f.cursor, f.isExpanded(rows[3].entry))
	}
	// A click on fx2's › toggles it.
	m.View()
	p = foldZoneCells(m)[4]
	m, _ = click(m, p[0], p[1])
	if f, rows = frame(m); f.cursor != 4 || !f.isExpanded(rows[4].entry) || len(trOf(m).transcript.detailStack) != 1 {
		t.Fatalf("marker click: cursor=%d expanded=%v, want row 4 expanded and selected, no drill", f.cursor, f.isExpanded(rows[4].entry))
	}
	// A click on the foot folds the group. The cursor moves to the foot first,
	// to scroll it into the short frame.
	m, _ = upd(m, keyMsg("j"))
	m.View()
	p, ok = foldZoneCells(m)[5]
	if !ok {
		t.Fatal("the foot has no fold zone")
	}
	m, _ = click(m, p[0]+1, p[1])
	if f, rows = frame(m); len(rows) != 3 || f.cursor != 1 {
		t.Fatalf("a click on the foot should fold the group onto its summary: rows=%d cursor=%d", len(rows), f.cursor)
	}
}

// workflowClickModel is a live session on a workflow page whose rows are 0
// the script, 1 the phase header, 2 agent a1 (with a trace).
func workflowClickModel() model {
	m := withFocus(waitingSession(), mainPane)
	m.mouse, m.hits = true, &hitMap{}
	m.client = &recordingClient{}
	v := tvOf(&m)
	v.c.m.verboseTranscript = false
	v.historyView = histDetail
	v.drillWorkflow("wf1", "")
	v.updateMsg(workflowMsg{owner: v.owner(), runID: "wf1", view: transcript.WorkflowView{
		WorkflowRef: transcript.WorkflowRef{RunID: "wf1", ToolID: "toolu_w", Name: "review", Status: "completed"},
		Phases: []transcript.WorkflowPhase{{Title: "Scan", Agents: []transcript.WorkflowAgent{
			{ID: "a1", Label: "scan api", State: "done", HasTrace: true},
		}}},
	}})
	v.put()
	return m
}

func TestWorkflowFrameMarkerClicks(t *testing.T) {
	m := workflowClickModel()
	v := tvOf(&m)
	f := v.topFrame()
	rows := v.frameRows(f)
	if len(rows) != 3 || !isWorkflowAgent(f.items[rows[2].entry]) || !drillable(f.items[rows[2].entry]) {
		t.Fatalf("setup: want script, phase, drillable agent rows: %+v", rows)
	}
	// The script row's › toggles it in place.
	m.View()
	p, ok := foldZoneCells(m)[0]
	if !ok {
		t.Fatal("the script row has no fold zone")
	}
	m, _ = click(m, p[0], p[1])
	if f := tvOf(&m).topFrame(); len(trOf(m).transcript.detailStack) != 1 || !f.isExpanded(rows[0].entry) {
		t.Fatalf("a click on a tool row's › should toggle it, not drill: stack=%d", len(trOf(m).transcript.detailStack))
	}
	// The agent's › drills into its trace.
	m.View()
	p, ok = foldZoneCells(m)[2]
	if !ok {
		t.Fatal("the drillable agent row has no fold zone")
	}
	m, _ = click(m, p[0], p[1])
	if st := trOf(m).transcript.detailStack; len(st) != 2 {
		t.Fatalf("a click on a workflow agent's › should drill into its trace: stack=%d", len(st))
	}
}

// A long teammate message in a trace folds on its icon, as in the stream.
func TestFrameTeammateFoldsOnItsIcon(t *testing.T) {
	m := withFocus(waitingSession(), mainPane)
	m.mouse, m.hits = true, &hitMap{}
	long := transcript.Entry{ID: "ftm", Kind: transcript.EntrySubagent, Text: strings.Repeat("- finding\n", 20),
		Subagents: []transcript.Subagent{{Name: "bob", IsTeammate: true}}}
	v := tvOf(&m)
	v.transcript.entries = append(v.transcript.entries, traceFixture("Explore", userEntry("fu", "explore"), long))
	v.transcript.cursor = len(v.displayRows()) - 1
	v.actDrill(tea.KeyPressMsg{})
	v.put()
	v = tvOf(&m)
	f := v.topFrame()
	if rows := v.frameRows(f); len(rows) != 2 || f.isExpanded(rows[1].entry) {
		t.Fatalf("setup: frame rows = %+v, want prompt and a folded teammate message", rows)
	}
	m.View()
	p, ok := foldZoneCells(m)[1]
	if !ok {
		t.Fatal("the frame's teammate message has no fold zone")
	}
	lines := strings.Split(ansi.Strip(m.View().Content), "\n")
	if c := ansi.Cut(lines[p[1]], p[0], p[0]+1); c != Icon.Teammate.Glyph {
		t.Fatalf("the fold zone covers %q, want the teammate icon %q", c, Icon.Teammate.Glyph)
	}
	m, _ = click(m, p[0], p[1])
	if f := tvOf(&m).topFrame(); f.cursor != 1 || !f.isExpanded(1) {
		t.Fatalf("a click on the icon should unfold the message: cursor=%d", f.cursor)
	}
}
