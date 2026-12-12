package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/transcript"
)

func entryIDs(es []transcript.Entry) []string {
	ids := make([]string, len(es))
	for i, e := range es {
		ids[i] = e.ID
	}
	return ids
}

// assertGroupFrame checks that the top frame lists group key with label, and
// that the breadcrumb shows the label.
func assertGroupFrame(t *testing.T, m tview, key, label string, ids ...string) {
	t.Helper()
	f := m.topFrame()
	if f == nil {
		t.Fatal("no frame pushed")
	}
	if f.groupKey != key || f.label != label {
		t.Errorf("frame groupKey=%q label=%q, want %q %q", f.groupKey, f.label, key, label)
	}
	if got := entryIDs(f.items); !slices.Equal(got, ids) {
		t.Errorf("frame items = %v, want %v", got, ids)
	}
	if crumb := ansi.Strip(m.detailBreadcrumb()); !strings.HasSuffix(crumb, label) {
		t.Errorf("breadcrumb = %q, want it to end in %q", crumb, label)
	}
}

func TestEnterOnFoldedGroupOpensFrame(t *testing.T) {
	m := groupModel(false)
	m = withTr(m, func(t *transcriptComp) { t.transcript.cursor = 1 }) // the summary
	m, _ = upd(m, keyMsg("enter"))
	if trOf(m).historyView != histDetail {
		t.Fatal("<CR> on a folded group should open the detail view")
	}
	assertGroupFrame(t, tvOf(&m), "t1", "Thought, read 2 files", "t1", "x1", "x2")
	if out := viewText(m); !strings.Contains(out, "file-x1") || !strings.Contains(out, "file-x2") {
		t.Errorf("the frame should list the group's rows:\n%s", out)
	}
}

func TestEnterOnExpandedGroupHeadOpensFrame(t *testing.T) {
	m := groupModel(true)
	m = withTr(m, func(t *transcriptComp) { t.transcript.cursor = 1 }) // the head
	m, _ = upd(m, keyMsg("enter"))
	if trOf(m).historyView != histDetail {
		t.Fatal("<CR> on a group head should open the detail view")
	}
	assertGroupFrame(t, tvOf(&m), "t1", "Thought, read 2 files", "t1", "x1", "x2")
}

func TestFoldKeysStillFoldInPlace(t *testing.T) {
	m := groupModel(false)
	m = withTr(m, func(t *transcriptComp) { t.transcript.cursor = 1 })
	m, _ = upd(m, keyMsg("l"))
	if !strings.Contains(layoutText(m), groupOpen) || len(trOf(m).transcript.detailStack) != 0 {
		t.Fatal("l on a folded group should expand it inline, with no frame")
	}
	m, _ = upd(m, keyMsg("h"))
	if !folded(layoutText(m), "Thought, read 2 files") || len(trOf(m).transcript.detailStack) != 0 {
		t.Fatal("h on the head should fold the group back inline, with no frame")
	}
}

func bashTool(id string) transcript.Entry {
	return transcript.Entry{ID: id, Kind: transcript.EntryTool, ToolName: "Bash", InputPreview: "ls " + id}
}

func TestGroupFrameDrillsIntoRow(t *testing.T) {
	m := groupModel(false)
	m = withTr(m, func(t *transcriptComp) {
		t.transcript.entries = []transcript.Entry{
			userEntry("u1", "go"), rtThink("t1"), grouped(bashTool("b1"), 2, "Thought, ran 1 command"),
		}
		t.transcript.cursor = 1
	})
	m, _ = upd(m, keyMsg("enter"))
	assertGroupFrame(t, tvOf(&m), "t1", "Thought, ran 1 command", "t1", "b1")
	m, _ = upd(m, keyMsg("j"))
	m, _ = upd(m, keyMsg("enter"))
	stack := trOf(m).transcript.detailStack
	if len(stack) != 2 || stack[1].items[0].ID != "b1" {
		t.Fatalf("<CR> on the Bash row should open its frame over the group frame: %d frames", len(stack))
	}
	m, _ = upd(m, keyMsg("esc"))
	if stack := trOf(m).transcript.detailStack; len(stack) != 1 || stack[0].groupKey != "t1" {
		t.Fatal("esc should return to the group frame")
	}
	m, _ = upd(m, keyMsg("esc"))
	if tr := trOf(m); len(tr.transcript.detailStack) != 0 || tr.historyView != histTranscript {
		t.Fatal("esc again should return to the transcript")
	}
}

func TestGroupFrameFollowsGrowingGroup(t *testing.T) {
	m := groupDeltaModel(false)
	m, _ = upd(m, growGroup("r1", "r2", "r3"))
	m = withTr(m, func(t *transcriptComp) { t.transcript.cursor = 20 }) // the group's summary
	m, _ = upd(m, keyMsg("enter"))
	assertGroupFrame(t, tvOf(&m), "r1", "ran 3", "r1", "r2", "r3")
	m = withTr(m, func(t *transcriptComp) { t.transcript.detailStack[0].cursor = 1 }) // r2
	m, _ = upd(m, growGroup("r1", "r2", "r3", "r4"))
	assertGroupFrame(t, tvOf(&m), "r1", "ran 4", "r1", "r2", "r3", "r4")
	if f := frameOf(m); f.cursor != 1 {
		t.Errorf("cursor = %d, want 1 (still on r2)", f.cursor)
	}
}

func TestGroupFrameKeepsItemsWhenGroupGone(t *testing.T) {
	m := groupDeltaModel(false)
	m, _ = upd(m, growGroup("r1", "r2"))
	m = withTr(m, func(t *transcriptComp) { t.transcript.cursor = 20 })
	m, _ = upd(m, keyMsg("enter"))
	m, _ = upd(m, transcriptDeltaMsg{ref: subRef{subID: "x", sessionID: "s1"},
		delta: api.TranscriptDelta{FromIndex: 20, Entries: []transcript.Entry{userEntry("u-new", "next")}}})
	if got := entryIDs(frameOf(m).items); !slices.Equal(got, []string{"r1", "r2"}) {
		t.Fatalf("frame items = %v, want the last items kept", got)
	}
}

func TestGroupFrameInsideTraceFrame(t *testing.T) {
	m := groupFrameModel()
	k := tea.KeyPressMsg{}
	m.topFrame().cursor = 1 // the group's summary
	r, _ := m.frameCursorRow(m.topFrame())
	label := r.group.group.Summary
	m.actDetailDrill(k)
	if len(m.transcript.detailStack) != 2 {
		t.Fatalf("<CR> on a group in a trace frame should push a frame: %d frames", len(m.transcript.detailStack))
	}
	assertGroupFrame(t, m, "ft", label, "ft", "fx1", "fx2")
	m.detailBack()
	if len(m.transcript.detailStack) != 1 || m.topFrame().groupKey != "" {
		t.Fatal("esc should return to the trace frame")
	}
}

func TestGroupFrameFollowsGrowingGroupInStreamedTrace(t *testing.T) {
	m, deliver := streamedFrame(t)
	deliver(0, rtText("s0", "step 0"), rtTool("r1"), rtTool("r2"), grouped(rtTool("r3"), 3, "ran 3"))
	*m = withTr(*m, func(t *transcriptComp) { t.transcript.detailStack[0].cursor = 1 })
	*m, _ = upd(*m, keyMsg("enter"))
	stack := trOf(*m).transcript.detailStack
	if len(stack) != 2 || stack[1].groupKey != "r1" || stack[1].agentID != "agent42" {
		t.Fatalf("<CR> on the trace's group should push a group frame of the subagent: %+v", stack)
	}
	*m = withTr(*m, func(t *transcriptComp) { t.transcript.detailStack[1].cursor = 1 }) // r2
	deliver(1, rtTool("r1"), rtTool("r2"), rtTool("r3"), grouped(rtTool("r4"), 4, "ran 4"))
	assertGroupFrame(t, tvOf(m), "r1", "ran 4", "r1", "r2", "r3", "r4")
	if f := trOf(*m).transcript.detailStack[1]; f.cursor != 1 {
		t.Errorf("cursor = %d, want 1 (still on r2)", f.cursor)
	}
}

func TestGroupFrameFollowsFetchedTrace(t *testing.T) {
	m := groupFrameModel()
	m.topFrame().agentID = "ag"
	m.topFrame().cursor = 1
	m.actDetailDrill(tea.KeyPressMsg{})
	grown := autoGroup([]transcript.Entry{userEntry("fu", "explore"), rtThink("ft"), rtTool("fx1"), rtTool("fx2"), rtTool("fx3")})
	m.updateMsg(histSubagentMsg{agentID: "ag", entries: grown})
	if got := entryIDs(m.transcript.detailStack[0].items); !slices.Contains(got, "fx3") {
		t.Fatalf("trace frame items = %v, want the fetched trace", got)
	}
	if got := entryIDs(m.topFrame().items); !slices.Equal(got, []string{"ft", "fx1", "fx2", "fx3"}) {
		t.Fatalf("group frame items = %v, want the grown group", got)
	}
}

func TestEnterOnGroupFootCollapses(t *testing.T) {
	m := groupModel(true)
	m = withTr(m, func(t *transcriptComp) { t.transcript.cursor = 5 }) // the foot
	m, _ = upd(m, keyMsg("enter"))
	if tr := trOf(m); len(tr.transcript.detailStack) != 0 || tr.historyView != histTranscript {
		t.Fatal("<CR> on the foot must not drill")
	}
	if !folded(layoutText(m), "Thought, read 2 files") || cursorOf(m) != 1 {
		t.Fatalf("<CR> on the foot should collapse the group onto its summary (cursor %d)", cursorOf(m))
	}
}

func TestEnterOnFrameGroupFootCollapses(t *testing.T) {
	m := groupFrameModel()
	k := tea.KeyPressMsg{}
	f := m.topFrame()
	f.cursor = 1
	m.actDetailExpand(k)
	f.cursor = 5 // the foot
	m.actDetailDrill(k)
	if len(m.transcript.detailStack) != 1 || strings.Contains(frameText(m), groupOpen) || f.cursor != 1 {
		t.Fatalf("<CR> on the foot should collapse the group onto its summary, not drill (cursor %d)", f.cursor)
	}
}

// fetchedTraceModel is a trace frame of subagent "ag" and the grown trace a
// fetch returns for it.
func fetchedTraceModel() (tview, []transcript.Entry) {
	m := groupFrameModel()
	m.topFrame().agentID = "ag"
	return m, autoGroup([]transcript.Entry{userEntry("fu", "explore"), rtThink("ft"), rtTool("fx1"), rtTool("fx2"), rtTool("fx3")})
}

func TestFetchedTraceSkipsLeafOverGroupFrame(t *testing.T) {
	m, grown := fetchedTraceModel()
	k := tea.KeyPressMsg{}
	m.topFrame().cursor = 1
	m.actDetailDrill(k) // the group frame
	m.topFrame().cursor = 1
	m.actDetailDrill(k) // fx1's leaf
	if len(m.transcript.detailStack) != 3 || m.topFrame().agentID != "ag" {
		t.Fatalf("setup: want [trace, group, leaf] of ag, got %d frames", len(m.transcript.detailStack))
	}
	m.updateMsg(histSubagentMsg{agentID: "ag", entries: grown})
	stack := m.transcript.detailStack
	if got := entryIDs(stack[0].items); !slices.Contains(got, "fx3") {
		t.Errorf("trace frame items = %v, want the fetched trace", got)
	}
	if got := entryIDs(stack[2].items); !slices.Equal(got, []string{"fx1"}) {
		t.Errorf("leaf items = %v, want [fx1] untouched", got)
	}
}

func TestFetchedTraceSkipsLeafOverTrace(t *testing.T) {
	m, grown := fetchedTraceModel()
	m.topFrame().cursor = 2 // the output
	m.actDetailDrill(tea.KeyPressMsg{})
	if len(m.transcript.detailStack) != 2 || !m.topFrame().focused {
		t.Fatal("setup: want a leaf over the trace")
	}
	m.updateMsg(histSubagentMsg{agentID: "ag", entries: grown})
	stack := m.transcript.detailStack
	if got := entryIDs(stack[0].items); !slices.Contains(got, "fx3") {
		t.Errorf("trace frame items = %v, want the fetched trace", got)
	}
	if got := entryIDs(stack[1].items); !slices.Equal(got, []string{"fo"}) {
		t.Errorf("leaf items = %v, want [fo] untouched", got)
	}
}
