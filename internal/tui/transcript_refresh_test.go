package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/MunifTanjim/argus/internal/api"
)

// gr on a live transcript fetches it again in full under a new sub id, and
// keeps the cached entries on screen until the catch-up.
func TestRefreshLiveTranscript(t *testing.T) {
	rc := &recordingClient{}
	m := resumeInto(streamModel(rc), "n1:s1", userEntry("u", "stale"))
	m.focused = mainPane
	old := trOf(m).activeSub

	res, cmd := m.runKey(seqKey("gr"))
	m = res.(model)
	runCmd(cmd)

	subs := subscribeCalls(rc)
	last := subs[len(subs)-1]
	if last.SubID == old.subID || last.SessionID != old.sessionID || last.HaveEntries != 0 {
		t.Fatalf("want a full re-subscribe of %+v under a new sub id, got %+v", old, last)
	}
	if got := trOf(m).activeSub.subID; got != last.SubID {
		t.Fatalf("active sub = %q, want the new %q", got, last.SubID)
	}
	if countCalls(rc, api.MethodTranscriptUnsubscribe) == 0 {
		t.Error("the replaced subscription must be unsubscribed")
	}
	if out := viewText(m); !strings.Contains(out, "stale") {
		t.Fatalf("the cached entries must stay on screen until the catch-up:\n%s", out)
	}
}

func historyRefreshModel() model {
	m := testModel()
	m.width, m.height = 80, 10
	return withEntries(withView(m, viewHistoryTranscript), userEntries(20))
}

// gr on a past transcript reads it again.
func TestRefreshHistoryTranscriptFetches(t *testing.T) {
	rc := &recordingClient{}
	m := historyRefreshModel()
	m.client = rc
	m.focused = mainPane
	_, cmd := m.runKey(seqKey("gr"))
	runCmd(cmd)
	if n := countCalls(rc, api.MethodSessionsHistoryTranscript); n != 1 {
		t.Fatalf("gr: %d history transcript calls, want 1", n)
	}
}

// A refreshed past transcript keeps the cursor and scroll.
func TestRefreshHistoryTranscriptKeepsView(t *testing.T) {
	m := historyRefreshModel()
	m = withTr(m, func(t *transcriptComp) { t.transcript.cursor, t.transcript.scroll = 7, 3 })
	entries := userEntries(21)
	entries[0].Text = "reloaded"
	res, _ := m.Update(histTranscriptMsg{addr: trOf(m).history.addr(), entries: entries, refresh: true})
	tr := trOf(res.(model)).transcript
	if len(tr.entries) != 21 || tr.entries[0].Text != "reloaded" {
		t.Fatalf("entries not replaced: %d", len(tr.entries))
	}
	if tr.cursor != 7 || tr.scroll != 3 {
		t.Fatalf("cursor/scroll = %d/%d, want 7/3", tr.cursor, tr.scroll)
	}
}

// A failed refresh keeps the shown entries and says why.
func TestRefreshHistoryTranscriptErrorKeepsEntries(t *testing.T) {
	m := historyRefreshModel()
	res, _ := m.Update(histTranscriptMsg{addr: trOf(m).history.addr(), err: errors.New("node offline"), refresh: true})
	m = res.(model)
	tr := trOf(m).transcript
	if len(tr.entries) != 20 || tr.err != nil {
		t.Fatalf("entries=%d err=%v, want the 20 shown entries and no error", len(tr.entries), tr.err)
	}
	if !strings.Contains(m.flash, "node offline") {
		t.Fatalf("flash = %q, want the error", m.flash)
	}
}

// The transcript footer offers refresh.
func TestTranscriptOffersRefresh(t *testing.T) {
	m := historyRefreshModel()
	c := &ctx{m: &m}
	if !slices.ContainsFunc(trOf(m).commands(c), func(b binding) bool { return b.name == transcriptKeys.Refresh.name }) {
		t.Error("the transcript commands should offer refresh")
	}
}
