package tui

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/transcript"
)

func TestAwaitsNewInput(t *testing.T) {
	ix := func(kind session.InteractionKind, req string) *session.Interaction {
		return &session.Interaction{Kind: kind, RequestID: req}
	}
	working := session.Session{Status: session.StatusWorking}
	asked := session.Session{Status: session.StatusAwaitingInput, Interaction: ix(session.InteractionQuestion, "r1")}
	for _, tc := range []struct {
		name    string
		prev    session.Session
		existed bool
		cur     session.Session
		want    bool
	}{
		{"turn finished", working, true, session.Session{Status: session.StatusAwaitingInput, Interaction: ix(session.InteractionIdle, "")}, true},
		{"blocked on a decision", working, true, asked, true},
		{"a new decision", asked, true, session.Session{Status: session.StatusAwaitingInput, Interaction: ix(session.InteractionQuestion, "r2")}, true},
		{"a decision behind a terminal card", session.Session{Status: session.StatusAwaitingInput, Interaction: ix(session.InteractionTerminal, "")}, true, asked, true},
		{"the same decision", asked, true, asked, false},
		{"back to work", asked, true, working, false},
		{"first list", session.Session{}, false, asked, false},
	} {
		if got := awaitsNewInput(tc.prev, tc.existed, tc.cur); got != tc.want {
			t.Errorf("%s: awaitsNewInput = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func sessionEvent(s session.Session) notificationMsg {
	params, _ := json.Marshal(registry.Event{Type: registry.EventUpdated, Session: s})
	return notificationMsg(api.Notification{Method: api.MethodSessionEvent, Params: params})
}

// finishPrefetch runs cmd and feeds each prefetch reply back to m, as the
// program loop does.
func finishPrefetch(m model, cmd tea.Cmd) model {
	for _, msg := range execCmd(cmd) {
		if p, ok := msg.(transcriptPrefetchMsg); ok {
			m, _ = upd(m, p)
		}
	}
	return m
}

func awaitingModel(rc Client) (model, session.Session) {
	m := streamModel(rc)
	s := m.sessions["n1:s9"]
	s.Status = session.StatusWorking
	m.sessions["n1:s9"] = s
	s.Status = session.StatusAwaitingInput
	return m, s
}

func TestAwaitingSessionPrefetchesItsTranscript(t *testing.T) {
	rc := &recordingClient{}
	m, s := awaitingModel(rc)

	m, cmd := upd(m, sessionEvent(s))
	m = finishPrefetch(m, cmd)
	if rc.count(api.MethodTranscriptSubscribe) != 1 || rc.count(api.MethodTranscriptUnsubscribe) != 1 {
		t.Fatalf("want one subscribe and one unsubscribe, got calls %v", rc.calls)
	}

	m, cmd = upd(m, sessionEvent(s))
	finishPrefetch(m, cmd)
	if n := rc.count(api.MethodTranscriptSubscribe); n != 1 {
		t.Errorf("an unchanged awaiting session must not prefetch again: %d subscribes", n)
	}
}

func TestPrefetchRunsOnceAtATimePerSession(t *testing.T) {
	rc := &recordingClient{}
	m, s := awaitingModel(rc)
	s.Interaction = &session.Interaction{Kind: session.InteractionPermission, RequestID: "r1"}

	m, first := upd(m, sessionEvent(s))
	s.Interaction = &session.Interaction{Kind: session.InteractionPermission, RequestID: "r2"}
	m, second := upd(m, sessionEvent(s))
	m = finishPrefetch(m, tea.Batch(first, second))
	if n := rc.count(api.MethodTranscriptSubscribe); n != 1 {
		t.Fatalf("a decision while a prefetch is in flight must not prefetch again: %d subscribes", n)
	}

	s.Interaction = &session.Interaction{Kind: session.InteractionPermission, RequestID: "r3"}
	_, cmd := upd(m, sessionEvent(s))
	finishPrefetch(m, cmd)
	if n := rc.count(api.MethodTranscriptSubscribe); n != 2 {
		t.Errorf("a decision after the reply must prefetch again: %d subscribes", n)
	}
}

// failSubscribeClient records every call and fails each transcript subscribe.
type failSubscribeClient struct{ *recordingClient }

func (c failSubscribeClient) Call(method string, params, result any) error {
	_ = c.recordingClient.Call(method, params, result)
	if method == api.MethodTranscriptSubscribe {
		return errors.New("timeout")
	}
	return nil
}

func TestFailedPrefetchUnsubscribes(t *testing.T) {
	rc := &recordingClient{}
	m, s := awaitingModel(failSubscribeClient{rc})
	m.transcriptCache["n1:s9"] = cachedTranscript{entries: userEntries(2)}

	m, cmd := upd(m, sessionEvent(s))
	m = finishPrefetch(m, cmd)
	if rc.count(api.MethodTranscriptUnsubscribe) != 1 {
		t.Errorf("a failed subscribe must still unsubscribe, got calls %v", rc.calls)
	}
	if n := len(m.transcriptCache["n1:s9"].entries); n != 2 {
		t.Errorf("a failed prefetch must not change the cache: %d entries", n)
	}
	if m.prefetching["n1:s9"] {
		t.Error("a failed prefetch must not stay in flight")
	}
}

func TestPrefetchSkipsTheOpenSession(t *testing.T) {
	rc := &recordingClient{}
	m := streamModel(rc)
	m = resumeInto(m, "n1:s1", userEntry("l1", "hi"))
	s := m.sessions["n1:s1"]
	s.Status = session.StatusWorking
	m.sessions["n1:s1"] = s
	before := rc.count(api.MethodTranscriptSubscribe)

	s.Status = session.StatusAwaitingInput
	_, cmd := upd(m, sessionEvent(s))
	runCmd(cmd)
	if n := rc.count(api.MethodTranscriptSubscribe); n != before {
		t.Errorf("the open session streams already; got %d new subscribes", n-before)
	}
}

func TestApplyPrefetchCatchesUpTheCache(t *testing.T) {
	m := streamModel(&recordingClient{})
	m.transcriptCache["n1:s9"] = cachedTranscript{entries: userEntries(3)}
	ref := subRef{sessionID: "n1:s9", cacheKey: "n1:s9"}
	d := api.TranscriptDelta{FromIndex: 2, Entries: []transcript.Entry{userEntry("c2", "grown"), userEntry("c3", "new")}}

	m, _ = upd(m, transcriptPrefetchMsg{ref: ref, have: 3, delta: d})
	got := m.transcriptCache["n1:s9"].entries
	if len(got) != 4 || got[2].Text != "grown" || got[3].ID != "c3" {
		t.Fatalf("cache after prefetch = %+v", got)
	}

	s := m.sessions["n1:s9"]
	s.AgentSessionID = "c1" // a /clear moved the session meanwhile
	m.sessions["n1:s9"] = s
	m, _ = upd(m, transcriptPrefetchMsg{ref: ref, have: 4, delta: api.TranscriptDelta{}})
	if len(m.transcriptCache["n1:s9"].entries) != 4 {
		t.Error("a prefetch for the old transcript must not change the cache")
	}
}

func TestPrefetchDropsACatchUpForAChangedCache(t *testing.T) {
	ref := subRef{sessionID: "n1:s9", cacheKey: "n1:s9"}
	d := api.TranscriptDelta{FromIndex: 2, Entries: []transcript.Entry{userEntry("c2", "grown")}}
	for _, tc := range []struct {
		name   string
		change func(m model) model
		want   int // cached entries after the reply; -1 = not cached
	}{
		{"dropped from the cache", func(m model) model { delete(m.transcriptCache, "n1:s9"); return m }, -1},
		{"grew meanwhile", func(m model) model {
			m.transcriptCache["n1:s9"] = cachedTranscript{entries: userEntries(5)}
			return m
		}, 5},
		{"a view opened meanwhile", func(m model) model { return resumeInto(m, "n1:s9", userEntries(3)...) }, 3},
	} {
		m := streamModel(&recordingClient{})
		m.transcriptCache["n1:s9"] = cachedTranscript{entries: userEntries(3)}
		m = tc.change(m)

		m, _ = upd(m, transcriptPrefetchMsg{ref: ref, have: 3, delta: d})
		got := -1
		if c, ok := m.transcriptCache["n1:s9"]; ok {
			got = len(c.entries)
		}
		if got != tc.want {
			t.Errorf("%s: cache holds %d entries after the reply, want %d", tc.name, got, tc.want)
		}
	}
}

func TestOpeningAPrefetchedSessionShowsItsEntries(t *testing.T) {
	rc := &recordingClient{}
	m := streamModel(rc)
	m.transcriptCache["n1:s9"] = cachedTranscript{entries: userEntries(3)}
	m, _ = upd(m, transcriptPrefetchMsg{
		ref:   subRef{sessionID: "n1:s9", cacheKey: "n1:s9"},
		have:  3,
		delta: api.TranscriptDelta{FromIndex: 3, Entries: []transcript.Entry{userEntry("c3", "new")}},
	})

	m, cmd := upd(m, resumeResultMsg{sessionID: "n1:s9"})
	i := m.transcriptAt(streamsSession("n1:s9"))
	if i < 0 {
		t.Fatal("the session must open a live view")
	}
	if n := len(m.main[i].(transcriptComp).transcript.entries); n != 4 {
		t.Errorf("the view must show the prefetched entries at once: %d entries", n)
	}
	execCmd(cmd)
	var have []int
	for j, name := range rc.calls {
		if name == api.MethodTranscriptSubscribe {
			have = append(have, rc.params[j].(api.TranscriptSubscribeParams).HaveEntries)
		}
	}
	if len(have) != 1 || have[0] != 4 {
		t.Errorf("subscribe have_entries = %v, want [4]", have)
	}
}

func TestTranscriptCacheKeepsTheMostRecent(t *testing.T) {
	m := streamModel(&recordingClient{})
	m = resumeInto(m, "n1:s1", userEntry("l1", "hi")) // open, so never dropped
	m.diskDirty = map[string]diskDirty{}
	fill := func(key string) {
		m.transcriptCache[key] = cachedTranscript{entries: userEntries(1)}
		m.touchTranscript(key)
	}
	for i := range transcriptsKeptInMemory - 1 { // the open session fills the last slot
		fill(fmt.Sprintf("k%d", i))
	}
	m.touchTranscript("k0") // used again: k1 is now the oldest

	fill("new")
	if _, ok := m.transcriptCache["k1"]; ok {
		t.Error("the least recently used transcript must be dropped")
	}
	for _, k := range []string{"k0", "new", "n1:s1"} {
		if _, ok := m.transcriptCache[k]; !ok {
			t.Errorf("%s must stay cached", k)
		}
	}
	if n := len(m.transcriptCache); n != transcriptsKeptInMemory {
		t.Errorf("cache holds %d transcripts, want %d", n, transcriptsKeptInMemory)
	}
}
