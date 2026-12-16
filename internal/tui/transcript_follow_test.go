package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/transcript"
)

// userEntries builds n short user entries — enough to overflow a small viewport.
func userEntries(n int) []transcript.Entry {
	out := make([]transcript.Entry, n)
	for i := range out {
		out[i] = transcript.Entry{ID: fmt.Sprintf("c%d", i), Kind: transcript.EntryUser, Text: fmt.Sprintf("message %d", i)}
	}
	return out
}

// Opening a session pins the transcript to the bottom (newest content), not the top.
func TestOpenSessionStartsAtBottom(t *testing.T) {
	m := testModel()
	m.width, m.height = 80, 10
	sid := "s1"
	m.order = []string{sid}
	m.sessions = map[string]session.Session{sid: {ID: sid}}
	m.transcriptCache = map[string]cachedTranscript{sid: {entries: userEntries(20)}}

	res, _ := m.baseKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = res.(model)

	if tvOf(&m).maxScroll() == 0 {
		t.Fatal("setup: cached entries should overflow the viewport")
	}
	if trOf(m).transcript.scroll != tvOf(&m).maxScroll() {
		t.Errorf("open should pin to bottom: scroll=%d, maxScroll=%d", trOf(m).transcript.scroll, tvOf(&m).maxScroll())
	}
}

// deltaModel returns a live transcript holding entries, with an active parent
// subscription matching subID "x".
func deltaModel() model {
	m := testModel()
	m.width, m.height = 80, 10
	m = withLive(m, "s1")
	m = withTr(m, func(t *transcriptComp) { t.activeSub = subRef{subID: "x", sessionID: "s1"} })
	m.transcriptCache = map[string]cachedTranscript{}
	m = withTr(m, func(t *transcriptComp) { t.transcript.entries = userEntries(20) })
	return m
}

func appendDelta() transcriptDeltaMsg {
	return transcriptDeltaMsg{
		ref:   subRef{subID: "x", sessionID: "s1"},
		delta: api.TranscriptDelta{FromIndex: 20, Entries: userEntries(1)},
	}
}

// A delta arriving while pinned to the bottom keeps following the newest content.
func TestDeltaFollowsWhenAtBottom(t *testing.T) {
	m := deltaModel()
	m = withTr(m, func(t *transcriptComp) { t.transcript.scroll = tvOf(&m).maxScroll() }) // at bottom

	res, _ := m.Update(appendDelta())
	m = res.(model)

	if got := len(trOf(m).transcript.entries); got != 21 {
		t.Fatalf("delta should append a chunk, len=%d", got)
	}
	if trOf(m).transcript.scroll != tvOf(&m).maxScroll() {
		t.Errorf("should tail to bottom: scroll=%d, maxScroll=%d", trOf(m).transcript.scroll, tvOf(&m).maxScroll())
	}
}

// A delta with only a new queue, while at the bottom, tails to the queued
// prompts below the last row.
func TestQueueDeltaFollowsWhenAtBottom(t *testing.T) {
	m := deltaModel()
	m = withTr(m, func(t *transcriptComp) { t.transcript.scroll = tvOf(&m).maxScroll() })
	before := tvOf(&m).maxScroll()

	q := []transcript.QueuedPrompt{{Text: "queued next"}}
	res, _ := m.Update(transcriptDeltaMsg{
		ref:   subRef{subID: "x", sessionID: "s1"},
		delta: api.TranscriptDelta{FromIndex: 20, Queue: &q},
	})
	m = res.(model)

	if tvOf(&m).maxScroll() <= before {
		t.Fatalf("the queue added no lines: maxScroll %d, was %d", tvOf(&m).maxScroll(), before)
	}
	if trOf(m).transcript.scroll != tvOf(&m).maxScroll() {
		t.Errorf("should tail to the queue: scroll=%d, maxScroll=%d", trOf(m).transcript.scroll, tvOf(&m).maxScroll())
	}
}

// A delta that delivers a queued prompt shows it once, as a user row.
func TestQueueDeliveryShowsThePromptOnce(t *testing.T) {
	m := deltaModel()
	q := []transcript.QueuedPrompt{{Text: "queued next"}}
	res, _ := m.Update(transcriptDeltaMsg{
		ref:   subRef{subID: "x", sessionID: "s1"},
		delta: api.TranscriptDelta{FromIndex: 20, Queue: &q},
	})
	m = res.(model)

	empty := []transcript.QueuedPrompt{}
	res, _ = m.Update(transcriptDeltaMsg{
		ref: subRef{subID: "x", sessionID: "s1"},
		delta: api.TranscriptDelta{FromIndex: 20, Queue: &empty, Entries: []transcript.Entry{
			{ID: "c20", Kind: transcript.EntryUser, Text: "queued next"},
		}},
	})
	m = res.(model)

	lines, _, _ := tvOf(&m).layoutEntries()
	got := ansi.Strip(strings.Join(lines, "\n"))
	if n := strings.Count(got, "queued next"); n != 1 {
		t.Errorf("the delivered prompt shows %d times, want 1:\n%s", n, got)
	}
	if strings.Contains(got, "Queued") {
		t.Errorf("the delivered prompt still shows as queued:\n%s", got)
	}
}

// A delta arriving while scrolled up must not yank the viewport to the bottom.
func TestDeltaDoesNotFollowWhenScrolledUp(t *testing.T) {
	m := deltaModel()
	m = withTr(m, func(t *transcriptComp) { t.transcript.scroll = 0 }) // scrolled to top
	if tvOf(&m).maxScroll() == 0 {
		t.Fatal("setup: entries should overflow so 'scrolled up' is meaningful")
	}

	res, _ := m.Update(appendDelta())
	m = res.(model)

	if trOf(m).transcript.scroll != 0 {
		t.Errorf("scrolled-up view should stay put, scroll=%d", trOf(m).transcript.scroll)
	}
}

func newEntryDelta() transcriptDeltaMsg {
	return transcriptDeltaMsg{
		ref: subRef{subID: "x", sessionID: "s1"},
		delta: api.TranscriptDelta{FromIndex: 20, Entries: []transcript.Entry{
			{ID: "new", Kind: transcript.EntryUser, Text: "newest"}}},
	}
}

// Following with the cursor on the last entry keeps the cursor on the newest entry.
func TestDeltaMovesCursorToNewLastWhenFollowing(t *testing.T) {
	m := deltaModel()
	m = withTr(m, func(t *transcriptComp) {
		t.transcript.cursor = 19
		t.transcript.scroll = tvOf(&m).maxScroll()
	})
	res, _ := m.Update(newEntryDelta())
	m = res.(model)
	if got := trOf(m).transcript.cursor; got != 20 {
		t.Errorf("cursor = %d, want 20 (the new last entry)", got)
	}
}

// Following with the cursor on an earlier entry leaves it there.
func TestDeltaKeepsEarlierCursorWhenFollowing(t *testing.T) {
	m := deltaModel()
	m = withTr(m, func(t *transcriptComp) {
		t.transcript.cursor = 18
		t.transcript.scroll = tvOf(&m).maxScroll()
	})
	res, _ := m.Update(newEntryDelta())
	m = res.(model)
	if got := trOf(m).transcript.cursor; got != 18 {
		t.Errorf("cursor = %d, want 18", got)
	}
}

// A cursor on the last entry doesn't follow when the view isn't at the bottom.
func TestDeltaKeepsCursorOnLastWhenScrolledUp(t *testing.T) {
	m := deltaModel()
	m = withTr(m, func(t *transcriptComp) {
		t.transcript.cursor = 19
		t.transcript.scroll = 0
	})
	res, _ := m.Update(newEntryDelta())
	m = res.(model)
	tr := trOf(m)
	if tr.transcript.cursor != 19 || tr.transcript.scroll != 0 {
		t.Errorf("cursor=%d scroll=%d, want 19 and 0 (not following)", tr.transcript.cursor, tr.transcript.scroll)
	}
}

// The same rule holds inside a streamed subagent drill-down frame.
func TestSubagentFrameFollowsWhenCursorOnLast(t *testing.T) {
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
	deliver := func(from int, es []transcript.Entry) {
		d := sub
		d.delta.SubID, d.delta.FromIndex, d.delta.Entries = d.ref.subID, from, es
		m, _ = upd(m, d)
	}
	var first []transcript.Entry
	for i := range 30 {
		first = append(first, transcript.Entry{ID: fmt.Sprint(i), Kind: transcript.EntryText, Text: fmt.Sprint("step ", i)})
	}
	deliver(0, first)
	f := trOf(m).transcript.detailStack[0]
	if f.cursor != 29 {
		t.Fatalf("first load: frame cursor = %d, want 29 (tail the trace)", f.cursor)
	}
	deliver(30, []transcript.Entry{{ID: "30", Kind: transcript.EntryText, Text: "step 30"}})
	tv := tvOf(&m)
	f = trOf(m).transcript.detailStack[0]
	if f.cursor != 30 {
		t.Errorf("frame cursor = %d, want 30 (the new last entry)", f.cursor)
	}
	if max := tv.frameMaxScroll(&f); f.scroll != max {
		t.Errorf("frame scroll = %d, want %d (pinned to the bottom)", f.scroll, max)
	}
	if !strings.Contains(viewText(m), "step 30") {
		t.Errorf("newest step not on screen:\n%s", viewText(m))
	}
	// On the last entry but scrolled up: no follow.
	m = withTr(m, func(t *transcriptComp) { t.transcript.detailStack[0].scroll = 0 })
	deliver(31, []transcript.Entry{{ID: "31", Kind: transcript.EntryText, Text: "step 31"}})
	if f := trOf(m).transcript.detailStack[0]; f.cursor != 30 || f.scroll != 0 {
		t.Errorf("scrolled up: cursor=%d scroll=%d, want 30 and 0 (not following)", f.cursor, f.scroll)
	}
	// At the bottom but off the last entry: the view tails, the cursor stays.
	m = withTr(m, func(t *transcriptComp) {
		f := &t.transcript.detailStack[0]
		f.cursor = 5
	})
	m = withTr(m, func(t *transcriptComp) {
		f := &t.transcript.detailStack[0]
		f.scroll = tvOver(&m, *t).frameMaxScroll(f)
	})
	deliver(32, []transcript.Entry{{ID: "32", Kind: transcript.EntryText, Text: "step 32"}})
	f = trOf(m).transcript.detailStack[0]
	if f.cursor != 5 {
		t.Errorf("cursor off the last entry moved to %d, want 5", f.cursor)
	}
	if max := tvOf(&m).frameMaxScroll(&f); f.scroll != max {
		t.Errorf("frame at the bottom: scroll = %d, want %d (still tailing)", f.scroll, max)
	}
}

// A layout change that drops lines (closing the sidebars widens the pane) can
// leave the stored scroll past the end. j/k and the wheel must still move.
func TestScrollPastEndAfterLayoutChangeStillMoves(t *testing.T) {
	m := deltaModel()
	last := len(tvOf(&m).displayRows()) - 1
	m = withTr(m, func(tr *transcriptComp) {
		tr.transcript.cursor = last
		tr.transcript.scroll = tvOf(&m).maxScroll() + 2*tvOf(&m).viewportHeight()
	})

	m, _ = upd(m, tea.KeyPressMsg{Code: 'k', Text: "k"})
	m, _ = upd(m, tea.KeyPressMsg{Code: 'k', Text: "k"})

	if got := trOf(m).transcript.cursor; got >= last {
		t.Errorf("k should move the cursor up from the last row: cursor=%d, last=%d", got, last)
	}
	if got, maxS := trOf(m).transcript.scroll, tvOf(&m).maxScroll(); got > maxS {
		t.Errorf("scroll should be clamped: scroll=%d, maxScroll=%d", got, maxS)
	}
}

// atTail reports whether the live stream is at its tail, its last prompt in view.
func atTail(t *testing.T, m model) {
	t.Helper()
	v := m.liveView()
	if v.transcript.scroll != v.maxScroll() {
		t.Fatalf("scroll %d, max %d: want the stream at its tail", v.transcript.scroll, v.maxScroll())
	}
	if !strings.Contains(ansi.Strip(v.historyBody()), "prompt 39") {
		t.Fatal("the last line should stay in view")
	}
}

// A resize that shrinks the viewport keeps a following stream at its tail.
func TestResizeKeepsTheTranscriptFollowing(t *testing.T) {
	m := longSession()
	m.width, m.height = 120, 30
	m = typeKeys(m, "G")
	before := m.liveView().maxScroll()
	m, _ = upd(m, tea.WindowSizeMsg{Width: 120, Height: 20})
	if after := m.liveView().maxScroll(); after <= before {
		t.Fatalf("max scroll %d -> %d: want the resize to raise it", before, after)
	}
	atTail(t, m)
}

// A palette that arrives through Update keeps a following stream at its tail.
func TestPaletteKeepsTheTranscriptFollowing(t *testing.T) {
	defer setTestTheme()
	m := longSession()
	m.applyPalette(fixture("gruvbox"))
	m.width, m.height = 120, 30
	m = typeKeys(m, "G")
	m, _ = upd(m, tea.FocusMsg{})
	for _, msg := range paletteReplies(fixture("gruvbox-light")) {
		m, _ = upd(m, msg)
	}
	if !m.palette.equal(fixture("gruvbox-light")) {
		t.Fatal("the palette was not applied")
	}
	atTail(t, m)
}

// A layout change does not pull a stream the user scrolled up back to its
// tail.
func TestLayoutChangeKeepsAScrolledUpTranscript(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(model) model
	}{
		{"resize", func(m model) model {
			m, _ = upd(m, tea.WindowSizeMsg{Width: 120, Height: 20})
			return m
		}},
		{"chip", func(m model) model {
			s := m.sessions["s1"]
			s.Shells = twoShells
			m, _ = upd(m, notificationMsg(sessionEventNote(registry.EventUpdated, s)))
			if m.chipRows() == 0 {
				t.Fatal("want a chip row")
			}
			return m
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := longSession()
			m.width, m.height = 120, 30
			m = typeKeys(m, "G")
			m, _ = upd(m, tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
			v := m.liveView()
			scroll := v.transcript.scroll
			if scroll >= v.maxScroll() {
				t.Fatalf("scroll %d, max %d: want the stream scrolled up", scroll, v.maxScroll())
			}
			m = tc.change(m)
			if got := m.liveView().transcript.scroll; got != scroll {
				t.Fatalf("scroll = %d, want %d: a layout change should not move it", got, scroll)
			}
		})
	}
}

// A resize keeps a drilled frame at its tail following.
func TestResizeKeepsTheDrilledFrameFollowing(t *testing.T) {
	rc := &recordingClient{}
	m := resumeInto(streamModel(rc), "n1:s1", subagentEntry())
	m.width, m.height = 120, 30
	m, cmd := upd(m, keyMsg("enter"))
	var es []transcript.Entry
	for i := range 40 {
		es = append(es, transcript.Entry{ID: fmt.Sprintf("x%d", i), Kind: transcript.EntryText, Text: fmt.Sprintf("step %d", i)})
	}
	m = liveDeltas(m, cmd, es)
	v := m.liveView()
	before := v.frameMaxScroll(v.topFrame())
	m, _ = upd(m, tea.WindowSizeMsg{Width: 120, Height: 20})
	v = m.liveView()
	f := v.topFrame()
	if mx := v.frameMaxScroll(f); mx <= before || f.scroll != mx {
		t.Fatalf("scroll %d, max %d (was %d): want the frame at its new tail", f.scroll, mx, before)
	}
	if !strings.Contains(viewText(m), "step 39") {
		t.Fatalf("the frame's last line should stay in view:\n%s", viewText(m))
	}
}

// A resize keeps the selected row of a stream that does not follow in view.
func TestResizeKeepsTheSelectedRowInView(t *testing.T) {
	m := longSession()
	m.width, m.height = 120, 30
	m = typeKeys(m, "gg")
	v := m.liveView()
	for v.firstVisibleEntry() == 0 || !v.cursorVisible() || v.lastVisibleEntry()-v.transcript.cursor > 1 {
		m = typeKeys(m, "j")
		v = m.liveView()
	}
	if v.streamFollows() {
		t.Fatal("want a stream that does not follow")
	}
	cursor := v.transcript.cursor
	m, _ = upd(m, tea.WindowSizeMsg{Width: 120, Height: 16})
	v = m.liveView()
	if v.transcript.cursor != cursor {
		t.Fatalf("cursor %d, want %d", v.transcript.cursor, cursor)
	}
	if !v.cursorVisible() {
		t.Fatalf("the selected row %d should stay in view:\n%s", cursor, viewText(m))
	}
}

// A resize keeps the selected row of a drilled frame that does not follow in
// view.
func TestResizeKeepsTheFrameSelectedRowInView(t *testing.T) {
	rc := &recordingClient{}
	m := resumeInto(streamModel(rc), "n1:s1", subagentEntry())
	m.width, m.height = 120, 30
	m, cmd := upd(m, keyMsg("enter"))
	var es []transcript.Entry
	for i := range 40 {
		es = append(es, transcript.Entry{ID: fmt.Sprintf("x%d", i), Kind: transcript.EntryText, Text: fmt.Sprintf("step %d", i)})
	}
	m = liveDeltas(m, cmd, es)
	m = typeKeys(m, "gg")
	for range 12 {
		m = typeKeys(m, "j")
	}
	v := m.liveView()
	f := v.topFrame()
	if f.follow {
		t.Fatal("want a frame that does not follow")
	}
	cursor := f.cursor
	m, _ = upd(m, tea.WindowSizeMsg{Width: 120, Height: 16})
	v = m.liveView()
	f = v.topFrame()
	_, first, ends := v.frameLines(f, m.transcriptWidth())
	start, end := f.cursorSpan(first, ends)
	if f.cursor != cursor || end <= f.scroll || start >= f.scroll+v.detailWindowHeight(f) {
		t.Fatalf("cursor %d [%d,%d), scroll %d, height %d: want row %d in view", f.cursor, start, end, f.scroll, v.detailWindowHeight(f), cursor)
	}
}
