package tui

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/transcript"
)

type streamClient struct {
	recordingClient
	hist map[string][]transcript.Entry
}

func (c *streamClient) Call(method string, params, result any) error {
	_ = c.recordingClient.Call(method, params, result)
	v, ok := result.(*transcript.TranscriptView)
	p, isHist := params.(api.HistoryTranscriptParams)
	if ok && isHist {
		key := p.TranscriptPath
		if p.AgentID != "" {
			key += "#" + p.AgentID
		}
		v.Entries = c.hist[key]
	}
	return nil
}

func (c *recordingClient) subIDs(method string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for i, name := range c.calls {
		if name != method {
			continue
		}
		switch p := c.params[i].(type) {
		case api.TranscriptSubscribeParams:
			out = append(out, p.SubID)
		case api.TranscriptUnsubscribeParams:
			out = append(out, p.SubID)
		}
	}
	return out
}

func userEntry(id, text string) transcript.Entry {
	return transcript.Entry{ID: id, Kind: transcript.EntryUser, Text: text}
}

// liveDeltas fills in each catch-up's stream and entries, as the node answers a
// subscribe.
func liveDeltas(m model, cmd tea.Cmd, entries []transcript.Entry) model {
	for _, msg := range execCmd(cmd) {
		if d, ok := msg.(transcriptDeltaMsg); ok {
			d.delta.SubID, d.delta.Entries = d.ref.subID, autoGroup(entries)
			m, _ = upd(m, d)
		}
	}
	return m
}

func resumeInto(m model, id string, entries ...transcript.Entry) model {
	m, cmd := upd(m, resumeResultMsg{sessionID: id})
	return liveDeltas(m, cmd, entries)
}

func streamModel(c Client) model {
	m := wideWorkspace()
	m.client = c
	m.transcriptCache = map[string]cachedTranscript{}
	m.sessions["n1:s9"] = session.Session{ID: "n1:s9", WorkspaceID: "n1:w1", Repo: "repo"}
	return m
}

func subagentEntry() transcript.Entry {
	return transcript.Entry{ID: "a", Kind: transcript.EntrySubagent,
		Subagents: []transcript.Subagent{{Type: "explorer", HasTrace: true, ID: "agent42"}}}
}

func drillSubagent(t *testing.T, m model) model {
	t.Helper()
	m, cmd := upd(m, keyMsg("enter"))
	runCmd(cmd)
	return m
}

func viewText(m model) string { return ansi.Strip(m.View().Content) }

func assertUnsubscribed(t *testing.T, rc *recordingClient, ids ...string) {
	t.Helper()
	got := rc.subIDs(api.MethodTranscriptUnsubscribe)
	for _, id := range ids {
		if !slices.Contains(got, id) {
			t.Errorf("stream %q should be unsubscribed; unsubscribed %v", id, got)
		}
	}
}

func TestLateHistoryReplyLeavesTheLiveTranscript(t *testing.T) {
	c := &streamClient{hist: map[string][]transcript.Entry{"/p/old.jsonl": {userEntry("h1", "from history")}}}
	m := testModel()
	m.client = c
	m.transcriptCache = map[string]cachedTranscript{}
	m.sessions = map[string]session.Session{"s1": {ID: "s1"}}
	p := session.HistoryProject{NodeID: "n1", ProjectDir: "/p", Label: "proj"}
	s := session.HistorySession{SessionID: "old", TranscriptPath: "/p/old.jsonl", Agent: "claude"}
	m = withHistorySessions(m, p, session.HistorySessionPage{Items: []session.HistorySession{s}})
	m, fetch := upd(m, keyMsg("enter"))
	m = pressKeys(m, keyMsg("esc"))
	m = resumeInto(m, "s1", userEntry("l1", "live text"))
	if !strings.Contains(viewText(m), "live text") {
		t.Fatalf("the live transcript should show its entries:\n%s", viewText(m))
	}
	for _, msg := range execCmd(fetch) {
		m, _ = upd(m, msg)
	}
	out := viewText(m)
	if !strings.Contains(out, "live text") || strings.Contains(out, "from history") {
		t.Errorf("a late history reply must leave the live transcript as it was:\n%s", out)
	}
}

func TestHistoryReplyReachesItsTranscript(t *testing.T) {
	c := &streamClient{hist: map[string][]transcript.Entry{"/p/old.jsonl": {userEntry("h1", "from history")}}}
	m := testModel()
	m.client = c
	m.transcriptCache = map[string]cachedTranscript{}
	p := session.HistoryProject{NodeID: "n1", ProjectDir: "/p", Label: "proj"}
	s := session.HistorySession{SessionID: "old", TranscriptPath: "/p/old.jsonl", Agent: "claude"}
	m = withHistorySessions(m, p, session.HistorySessionPage{Items: []session.HistorySession{s}})
	m, fetch := upd(m, keyMsg("enter"))
	for _, msg := range execCmd(fetch) {
		m, _ = upd(m, msg)
	}
	if !strings.Contains(viewText(m), "from history") {
		t.Errorf("the history transcript should show its reply:\n%s", viewText(m))
	}
}

func TestLateLiveReplyLeavesTheHistoryTranscript(t *testing.T) {
	c := &streamClient{hist: map[string][]transcript.Entry{"/p/old.jsonl": {userEntry("h1", "from history")}}}
	m := testModel()
	m.client = c
	m.transcriptCache = map[string]cachedTranscript{}
	m.sessions = map[string]session.Session{"s1": {ID: "s1"}}
	m = resumeInto(m, "s1", userEntry("l1", "live text"))
	m = pressKeys(m, keyMsg("esc"))
	p := session.HistoryProject{NodeID: "n1", ProjectDir: "/p", Label: "proj"}
	s := session.HistorySession{SessionID: "old", TranscriptPath: "/p/old.jsonl", Agent: "claude"}
	m = withHistorySessions(m, p, session.HistorySessionPage{Items: []session.HistorySession{s}})
	m, fetch := upd(m, keyMsg("enter"))
	for _, msg := range execCmd(fetch) {
		m, _ = upd(m, msg)
	}
	m, _ = upd(m, transcriptMsg{id: "s1", entries: []transcript.Entry{userEntry("l2", "late live")}})
	out := viewText(m)
	if !strings.Contains(out, "from history") || strings.Contains(out, "late live") {
		t.Errorf("a late live reply must leave the history transcript as it was:\n%s", out)
	}
}

func TestBackClosesTheSessionStream(t *testing.T) {
	rc := &recordingClient{}
	m := resumeInto(streamModel(rc), "n1:s1")
	sub := rc.subIDs(api.MethodTranscriptSubscribe)
	m, cmd := upd(m, keyMsg("esc"))
	runCmd(cmd)
	if viewOf(m) == viewSession {
		t.Fatal("back should leave the session")
	}
	assertUnsubscribed(t, rc, sub...)
}

func TestOpeningAnotherRowClosesBothStreams(t *testing.T) {
	rc := &recordingClient{}
	m := resumeInto(streamModel(rc), "n1:s1", subagentEntry())
	m = drillSubagent(t, m)
	subs := rc.subIDs(api.MethodTranscriptSubscribe)
	if len(subs) != 2 {
		t.Fatalf("setup: want the session and the subagent streams, got %v", subs)
	}
	m = pressKeys(m, cw('h')...)
	if viewOf(m) != viewSession || m.focused != leftSidebar {
		t.Fatalf("focus left should keep the session: view=%v focus=%v", viewOf(m), m.focused)
	}
	if got := rc.subIDs(api.MethodTranscriptUnsubscribe); len(got) != 0 {
		t.Fatalf("focus left closed streams %v", got)
	}
	m = typeKeys(m, "j")
	m, cmd := upd(m, keyMsg("enter"))
	runCmd(cmd)
	if viewOf(m) != viewTree {
		t.Fatalf("<CR> on n1:w2 should open its pane: view=%v", viewOf(m))
	}
	assertUnsubscribed(t, rc, subs...)
}

func TestOpeningAnotherRowUnderAFileClosesTheStream(t *testing.T) {
	rc := &recordingClient{}
	m := resumeInto(streamModel(rc), "n1:s1")
	m = withFile(m, fileComp{ws: "n1:w1", path: "go.mod"})
	m = withFocus(m, mainPane)
	sub := rc.subIDs(api.MethodTranscriptSubscribe)
	cmd := m.openRow("n1:w2")
	runCmd(cmd)
	if viewOf(m) != viewTree || !m.hasOpenFile() {
		t.Fatalf("the new stack should keep the file open: view=%v file=%v", viewOf(m), m.hasOpenFile())
	}
	assertUnsubscribed(t, rc, sub...)
}

func TestResumeWhileOpenClosesTheOldStream(t *testing.T) {
	rc := &recordingClient{}
	m := resumeInto(streamModel(rc), "n1:s1")
	old := rc.subIDs(api.MethodTranscriptSubscribe)
	m, cmd := upd(m, resumeResultMsg{sessionID: "n1:s9"})
	runCmd(cmd)
	if viewOf(m) != viewSession || m.liveSessionID() != "n1:s9" {
		t.Fatalf("resume should open n1:s9: view=%v id=%q", viewOf(m), m.liveSessionID())
	}
	assertUnsubscribed(t, rc, old...)
	if got := rc.subIDs(api.MethodTranscriptUnsubscribe); len(got) != len(old) {
		t.Errorf("only the old streams close: unsubscribed %v, old %v", got, old)
	}
	m = pressKeys(m, keyMsg("esc"))
	if viewOf(m) == viewSession {
		t.Error("back from the resumed session returns to where the old one came from, not to it")
	}
}

func TestEnterSessionIntoAnotherClosesTheOldStreams(t *testing.T) {
	rc := &recordingClient{}
	m := resumeInto(streamModel(rc), "n1:s1", subagentEntry())
	m = drillSubagent(t, m)
	old := rc.subIDs(api.MethodTranscriptSubscribe)
	m, cmd := m.enterSession("n1:s9")
	runCmd(cmd)
	assertUnsubscribed(t, rc, old...)
	if m.liveSessionID() != "n1:s9" {
		t.Errorf("liveSessionID = %q, want n1:s9", m.liveSessionID())
	}
}

func TestQuitClosesBothStreams(t *testing.T) {
	rc := &recordingClient{}
	m := resumeInto(streamModel(rc), "n1:s1", subagentEntry())
	m = drillSubagent(t, m)
	subs := rc.subIDs(api.MethodTranscriptSubscribe)
	_, cmd := upd(m, ctrlKey('c'))
	var quit bool
	for _, msg := range execCmd(cmd) {
		if _, ok := msg.(tea.QuitMsg); ok {
			quit = true
		}
	}
	if !quit {
		t.Error("ctrl+c should still quit")
	}
	assertUnsubscribed(t, rc, subs...)
}

func TestRebuildingTheStackClosesTheStream(t *testing.T) {
	rc := &recordingClient{}
	m := resumeInto(streamModel(rc), "n1:s1")
	sub := rc.subIDs(api.MethodTranscriptSubscribe)
	cmd := m.showHome()
	runCmd(cmd)
	if viewOf(m) != viewHome {
		t.Fatalf("view = %v, want Home", viewOf(m))
	}
	assertUnsubscribed(t, rc, sub...)
}

func TestDeltaForAClosedStreamIsDropped(t *testing.T) {
	rc := &recordingClient{}
	m, cmd := upd(streamModel(rc), resumeResultMsg{sessionID: "n1:s1"})
	var late []transcriptDeltaMsg
	for _, msg := range execCmd(cmd) {
		if d, ok := msg.(transcriptDeltaMsg); ok {
			d.delta.Entries = []transcript.Entry{userEntry("l1", "first session")}
			late = append(late, d)
		}
	}
	m = resumeInto(m, "n1:s9", userEntry("l9", "second session"))
	for _, d := range late {
		m, _ = upd(m, d)
	}
	out := viewText(m)
	if !strings.Contains(out, "second session") || strings.Contains(out, "first session") {
		t.Errorf("a delta for the closed stream must be dropped:\n%s", out)
	}
}

func TestLiveScreenKeepsTheStreamOpen(t *testing.T) {
	rc := &recordingClient{}
	m := streamModel(rc)
	s := m.sessions["n1:s1"]
	s.CanOpenTerminal = true
	m.sessions["n1:s1"] = s
	m = resumeInto(m, "n1:s1", userEntry("l1", "live text"))
	sub := trOf(m).activeSub
	m, cmd := upd(m, ctrlKey('t'))
	runCmd(cmd)
	if viewOf(m) != viewScreen {
		t.Fatalf("<C-t>: view = %v, want the live screen", viewOf(m))
	}
	m, cmd = upd(m, tea.KeyPressMsg{Code: ']', Mod: tea.ModCtrl})
	runCmd(cmd)
	if viewOf(m) != viewSession || trOf(m).activeSub != sub {
		t.Fatalf("^]: view = %v stream = %+v, want the session on %+v", viewOf(m), trOf(m).activeSub, sub)
	}
	if got := rc.subIDs(api.MethodTranscriptUnsubscribe); len(got) != 0 {
		t.Errorf("the live screen round trip must keep the stream open: unsubscribed %v", got)
	}
	if !strings.Contains(viewText(m), "live text") {
		t.Errorf("the transcript should come back as it was:\n%s", viewText(m))
	}
}

var histProj = session.HistoryProject{NodeID: "n1", ProjectDir: "/p", Label: "proj"}

func histSession(id string) session.HistorySession {
	return session.HistorySession{SessionID: id, TranscriptPath: "/p/" + id + ".jsonl", Agent: "claude"}
}

func historyModel(c Client, ids ...string) model {
	m := testModel()
	m.client = c
	m.transcriptCache = map[string]cachedTranscript{}
	m.sessions = map[string]session.Session{"s1": {ID: "s1"}}
	var page session.HistorySessionPage
	for _, id := range ids {
		page.Items = append(page.Items, histSession(id))
	}
	return withHistorySessions(m, histProj, page)
}

func deliver(m model, cmd tea.Cmd) model {
	for _, msg := range execCmd(cmd) {
		if msg != nil {
			m, _ = upd(m, msg)
		}
	}
	return m
}

func toolEntry() transcript.Entry {
	return transcript.Entry{ID: "a", Kind: transcript.EntryTool, ToolName: "Bash", ToolID: "tool1", InputPreview: "ls"}
}

// expandTool drills into the tool and returns its body's fetch without running
// it. The lone tool is a group, so the groups show expanded to reach its row.
func expandTool(m model) (model, tea.Cmd) {
	m.verboseTranscript = true
	m = withTr(m, func(t *transcriptComp) {
		t.transcript.cursor = rowIndexOf(t.transcript.entries, tvOver(&m, *t).displayRows(), rowRef{id: toolEntry().ID})
	})
	return upd(m, keyMsg("enter"))
}

func TestLateReplyForAnotherHistoryTranscriptIsDropped(t *testing.T) {
	c := &streamClient{hist: map[string][]transcript.Entry{
		"/p/a.jsonl": {userEntry("a1", "from a")},
		"/p/b.jsonl": {userEntry("b1", "from b")},
	}}
	m, fetchA := upd(historyModel(c, "a", "b"), keyMsg("enter"))
	m = pressKeys(m, keyMsg("esc"), keyMsg("j"))
	m, fetchB := upd(m, keyMsg("enter"))
	m = deliver(m, fetchB)
	m = deliver(m, fetchA)
	out := viewText(m)
	if !strings.Contains(out, "from b") || strings.Contains(out, "from a") {
		t.Errorf("a reply for a closed history transcript must leave another one as it was:\n%s", out)
	}
}

func TestLateReplyForAnotherLiveSessionIsDropped(t *testing.T) {
	rc := &recordingClient{}
	m := resumeInto(streamModel(rc), "n1:s1", userEntry("l1", "first session"))
	m = resumeInto(m, "n1:s9", userEntry("l9", "second session"))
	m, _ = upd(m, transcriptMsg{id: "n1:s1", entries: []transcript.Entry{userEntry("x", "late first")}})
	out := viewText(m)
	if !strings.Contains(out, "second session") || strings.Contains(out, "late first") {
		t.Errorf("a reply for the closed session must leave the open one as it was:\n%s", out)
	}
}

func TestLateSubagentReplyForAnotherHistoryTranscriptIsDropped(t *testing.T) {
	sub := func(text string) []transcript.Entry {
		return []transcript.Entry{{ID: "x", Kind: transcript.EntryText, Text: text}}
	}
	c := &streamClient{hist: map[string][]transcript.Entry{
		"/p/a.jsonl":         {subagentEntry()},
		"/p/b.jsonl":         {subagentEntry()},
		"/p/a.jsonl#agent42": sub("from a sub"),
		"/p/b.jsonl#agent42": sub("from b sub"),
	}}
	m, fetch := upd(historyModel(c, "a", "b"), keyMsg("enter"))
	m = deliver(m, fetch)
	m, lateA := upd(m, keyMsg("enter"))
	m = pressKeys(m, keyMsg("esc"), keyMsg("esc"), keyMsg("j"))
	m, fetch = upd(m, keyMsg("enter"))
	m = deliver(m, fetch)
	m, subB := upd(m, keyMsg("enter"))
	m = deliver(m, lateA)
	if out := viewText(m); strings.Contains(out, "from a sub") {
		t.Fatalf("a subagent reply for a closed history transcript must not fill another one:\n%s", out)
	}
	m = deliver(m, subB)
	if out := viewText(m); !strings.Contains(out, "from b sub") {
		t.Errorf("the transcript's own subagent reply should fill its frame:\n%s", out)
	}
}

func TestHistoryToolReplyLeavesTheLiveTranscript(t *testing.T) {
	c := &streamClient{hist: map[string][]transcript.Entry{"/p/a.jsonl": {toolEntry()}}}
	m, fetch := upd(historyModel(c, "a"), keyMsg("enter"))
	m = deliver(m, fetch)
	m, histTool := expandTool(m)
	m = resumeInto(m, "s1", toolEntry())
	m, _ = expandTool(m)
	m = deliver(m, histTool)
	if e := trOf(m).toolBodies["tool1"]; !e.loading || e.done {
		t.Fatalf("a history tool reply must leave the live transcript's fetch outstanding: %+v", e)
	}
	m = pressKeys(m, keyMsg("esc"), keyMsg("esc"))
	if viewOf(m) != viewHistoryTranscript || !trOf(m).toolBodies["tool1"].done {
		t.Fatalf("back: view = %v tool = %+v, want the history transcript with its reply", viewOf(m), trOf(m).toolBodies["tool1"])
	}
	if out := viewText(m); strings.Contains(out, "loading…") {
		t.Errorf("the history tool body should not stay loading:\n%s", out)
	}
}

func TestToolReplyForAnotherLiveSessionIsDropped(t *testing.T) {
	rc := &recordingClient{}
	m := resumeInto(streamModel(rc), "n1:s1", toolEntry())
	m, late := expandTool(m)
	m = resumeInto(m, "n1:s9", toolEntry())
	m, _ = expandTool(m)
	m = deliver(m, late)
	if e := trOf(m).toolBodies["tool1"]; !e.loading || e.done {
		t.Errorf("a tool reply for the closed session must leave the open one's fetch outstanding: %+v", e)
	}
}

func TestSubagentDeltaFillsItsFrameAndBackResubscribes(t *testing.T) {
	rc := &recordingClient{}
	m := resumeInto(streamModel(rc), "n1:s1", subagentEntry())
	m, cmd := upd(m, keyMsg("enter"))
	m = liveDeltas(m, cmd, []transcript.Entry{{ID: "x", Kind: transcript.EntryText, Text: "subagent says hi"}})
	if out := viewText(m); !strings.Contains(out, "subagent says hi") {
		t.Fatalf("the subagent delta should fill its frame:\n%s", out)
	}
	subs := rc.subIDs(api.MethodTranscriptSubscribe)
	if len(subs) != 2 {
		t.Fatalf("setup: want the session and the subagent streams, got %v", subs)
	}
	m, cmd = upd(m, keyMsg("esc"))
	runCmd(cmd)
	assertUnsubscribed(t, rc, subs[1])
	if got := rc.subIDs(api.MethodTranscriptSubscribe); len(got) != 3 || got[2] != subs[0] {
		t.Errorf("back from the subagent should resubscribe the session stream %q: subscribed %v", subs[0], got)
	}
	if trOf(m).activeSub.subID != subs[0] || trOf(m).sessionSub.subID != "" {
		t.Errorf("back from the subagent: activeSub = %+v sessionSub = %+v", trOf(m).activeSub, trOf(m).sessionSub)
	}
}

func TestClearThroughUpdateMovesTheStream(t *testing.T) {
	rc := &recordingClient{}
	m := streamModel(rc)
	s := m.sessions["n1:s1"]
	s.AgentSessionID = "c0"
	m.sessions["n1:s1"] = s
	m = resumeInto(m, "n1:s1", userEntry("l1", "before clear"))
	m = withTr(m, func(t *transcriptComp) {
		t.transcript.expanded["l1"] = true
		t.transcript.groups = map[string]bool{"l1": true}
	})
	old := trOf(m).activeSub
	s.AgentSessionID = "c1"
	params, _ := json.Marshal(registry.Event{Type: registry.EventUpdated, Session: s})
	m, cmd := upd(m, notificationMsg(api.Notification{Method: api.MethodSessionEvent, Params: params}))
	runCmd(cmd)
	if sub := trOf(m).activeSub; sub.subID == old.subID || sub.cacheKey != "c1" {
		t.Fatalf("/clear should move the transcript to a new stream on c1: %+v", sub)
	}
	assertUnsubscribed(t, rc, old.subID)
	if tr := trOf(m).transcript; len(tr.expanded) != 0 || len(tr.groups) != 0 {
		t.Errorf("/clear should drop expansion state: expanded=%v groups=%v", tr.expanded, tr.groups)
	}
}

func countCalls(rc *recordingClient, method string) int {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	n := 0
	for _, c := range rc.calls {
		if c == method {
			n++
		}
	}
	return n
}

// toolResultDelta resends the tool entry, as the node does when its result lands.
func toolResultDelta(m model) transcriptDeltaMsg {
	ref := trOf(m).activeSub
	return transcriptDeltaMsg{ref: ref, delta: api.TranscriptDelta{SubID: ref.subID, FromIndex: 1,
		Entries: []transcript.Entry{toolEntry()}}}
}

func TestRunningToolBodyRefetchedWhenResent(t *testing.T) {
	rc := &recordingClient{}
	m := withVerbose(resumeInto(streamModel(rc), "n1:s1", userEntry("u", "go"), toolEntry()))
	m = withTr(m, func(t *transcriptComp) { t.transcript.cursor = 2 }) // the tool, inside its group
	m, cmd := onTr(m, func(v tview) tea.Cmd { return v.actExpand(tea.KeyPressMsg{}) })
	m = deliver(m, cmd) // the tool is still running: its body comes back empty
	if e := trOf(m).toolBodies["tool1"]; !e.done || e.result != "" {
		t.Fatalf("setup: want an empty done body, got %+v", e)
	}
	before := countCalls(rc, api.MethodSessionToolDetail)
	m, cmd = upd(m, toolResultDelta(m))
	if e := trOf(m).toolBodies["tool1"]; !e.loading {
		t.Fatalf("a resent expanded tool with an empty body should be re-fetched: %+v", e)
	}
	runCmd(cmd)
	if got := countCalls(rc, api.MethodSessionToolDetail); got != before+1 {
		t.Fatalf("tool detail calls = %d, want %d", got, before+1)
	}
	if out := ansi.Strip(tvOf(&m).transcriptBody()); !strings.Contains(out, "loading…") {
		t.Errorf("the re-fetched row should show loading, not the frozen empty body:\n%s", out)
	}
	// While the re-fetch is in flight, another resend must not fetch again.
	_, cmd = upd(m, toolResultDelta(m))
	runCmd(cmd)
	if got := countCalls(rc, api.MethodSessionToolDetail); got != before+1 {
		t.Errorf("re-fetched while loading: calls = %d, want %d", got, before+1)
	}
}

func TestRunningToolBodyRefetchedInFocusedFrame(t *testing.T) {
	rc := &recordingClient{}
	m := resumeInto(streamModel(rc), "n1:s1", userEntry("u", "go"), toolEntry())
	m = withTr(m, func(t *transcriptComp) { t.transcript.cursor = 1 })
	m, cmd := expandTool(m)
	m = deliver(m, cmd)
	if f := tvOf(&m).topFrame(); f == nil || !f.focused {
		t.Fatalf("setup: want a focused frame")
	}
	before := countCalls(rc, api.MethodSessionToolDetail)
	m, cmd = upd(m, toolResultDelta(m))
	runCmd(cmd)
	if got := countCalls(rc, api.MethodSessionToolDetail); got != before+1 {
		t.Fatalf("tool detail calls = %d, want %d", got, before+1)
	}
}

func TestDoneToolBodyWithResultNotRefetched(t *testing.T) {
	rc := &recordingClient{}
	m := resumeInto(streamModel(rc), "n1:s1", userEntry("u", "go"), toolEntry())
	m = withTr(m, func(t *transcriptComp) {
		t.transcript.cursor = 1
		t.toolBodies["tool1"] = toolBodyEntry{done: true, result: "ok"}
	})
	m, _ = onTr(m, func(v tview) tea.Cmd { return v.actExpand(tea.KeyPressMsg{}) })
	before := countCalls(rc, api.MethodSessionToolDetail)
	_, cmd := upd(m, toolResultDelta(m))
	runCmd(cmd)
	if got := countCalls(rc, api.MethodSessionToolDetail); got != before {
		t.Errorf("a tool with a cached result was re-fetched")
	}
}

// A drilled-in subagent frame holds the only live subscription, so its node's
// restart (session back online) or this client's reconnect re-subscribes it,
// and the catch-up keeps filling the frame.
func TestSubagentFrameResubscribesWhenItsStreamIsLost(t *testing.T) {
	for _, tc := range []struct {
		name string
		lose func(m model) (model, tea.Cmd)
	}{
		{"session back online", func(m model) (model, tea.Cmd) {
			s := m.sessions["n1:s1"]
			s.Offline = true
			m.sessions["n1:s1"] = s
			s.Offline = false
			return upd(m, notificationMsg(sessionEventNote(registry.EventUpdated, s)))
		}},
		{"reconnect", func(m model) (model, tea.Cmd) {
			return upd(m, connStateMsg{connected: true})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rc := &recordingClient{}
			m := resumeInto(streamModel(rc), "n1:s1", subagentEntry())
			m, cmd := upd(m, keyMsg("enter"))
			m = liveDeltas(m, cmd, []transcript.Entry{{ID: "x", Kind: transcript.EntryText, Text: "before restart"}})
			frame := trOf(m).activeSub

			m, cmd = tc.lose(m)
			runCmd(cmd)
			subs := subscribeCalls(rc)
			last := subs[len(subs)-1]
			if last.SubID != frame.subID || last.AgentID != frame.agentID || last.HaveEntries != 1 {
				t.Fatalf("want a re-subscribe of the subagent stream %+v with have_entries 1, got %+v", frame, last)
			}
			m, _ = upd(m, transcriptMsg{id: "n1:s1", subID: frame.subID, err: errors.New("node not back yet")})
			if trOf(m).transcript.err != nil {
				t.Error("a failed subagent re-subscribe must not mark the session stream")
			}
			m, _ = upd(m, transcriptDeltaMsg{ref: frame, initial: true, delta: api.TranscriptDelta{
				SubID: frame.subID, FromIndex: 1,
				Entries: []transcript.Entry{{ID: "y", Kind: transcript.EntryText, Text: "after restart"}},
			}})
			if out := viewText(m); !strings.Contains(out, "before restart") || !strings.Contains(out, "after restart") {
				t.Fatalf("the catch-up should extend the frame:\n%s", out)
			}
			if st := trOf(m).transcript.detailStack; len(st) > 0 && st[len(st)-1].err != nil {
				t.Error("a successful re-subscribe should clear the failed one's error")
			}
		})
	}
}

func diskModel(t *testing.T, rc *recordingClient) model {
	t.Helper()
	m := streamModel(rc)
	m.disk = &transcriptDisk{dir: t.TempDir(), keep: 50}
	m.diskGen = map[string]int{}
	m.diskDirty = map[string]diskDirty{}
	return m
}

func TestSaveDelayCapsAtMaxWait(t *testing.T) {
	now := time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)
	old := clockNow
	clockNow = func() time.Time { return now }
	t.Cleanup(func() { clockNow = old })
	m := diskModel(t, &recordingClient{})
	ref := subRef{subID: "x", sessionID: "n1:s1", cacheKey: "n1:s1"}
	if d := m.markDirty(ref); d != diskSaveDebounce {
		t.Fatalf("first delta: delay %v, want %v", d, diskSaveDebounce)
	}
	now = now.Add(4500 * time.Millisecond) // deltas kept coming under the debounce
	if d := m.markDirty(ref); d != 500*time.Millisecond {
		t.Fatalf("near the max wait: delay %v, want 500ms", d)
	}
	now = now.Add(time.Second)
	if d := m.markDirty(ref); d != 0 {
		t.Fatalf("past the max wait: delay %v, want 0", d)
	}
}

func TestSaveClearsDirtyAndRestartsMaxWait(t *testing.T) {
	m := diskModel(t, &recordingClient{})
	m = resumeInto(m, "n1:s1", userEntry("l1", "synced"))
	ref := trOf(m).activeSub
	if _, ok := m.diskDirty[ref.key()]; !ok {
		t.Fatal("a delta should mark the transcript dirty")
	}
	runCmd(m.diskSaveCmd(diskSaveDueMsg{ref: ref, gen: m.diskGen[ref.key()]}))
	if _, ok := m.diskDirty[ref.key()]; ok {
		t.Fatal("a save should clear the dirty mark")
	}
}

func TestFlushDiskWritesPendingSaves(t *testing.T) {
	m := diskModel(t, &recordingClient{})
	m = resumeInto(m, "n1:s1", userEntry("l1", "synced"))
	m.flushDisk() // quit before the debounced save fired
	got, ok := m.disk.load("n1:s1", "")
	if !ok || len(got) != 1 || got[0].Text != "synced" {
		t.Fatalf("flush should write the pending transcript, got %+v ok=%v", got, ok)
	}
	if len(m.diskDirty) != 0 {
		t.Fatalf("flush should clear dirty marks: %v", m.diskDirty)
	}
}

func TestBindStreamRestoresFromDisk(t *testing.T) {
	rc := &recordingClient{}
	m := diskModel(t, rc)
	if err := m.disk.save("n1:s1", "", []transcript.Entry{userEntry("d1", "from disk")}); err != nil {
		t.Fatal(err)
	}
	m, cmd := upd(m, resumeResultMsg{sessionID: "n1:s1"})
	if out := viewText(m); !strings.Contains(out, "from disk") {
		t.Fatalf("the disk transcript should show before any delta:\n%s", out)
	}
	runCmd(cmd)
	subs := subscribeCalls(rc)
	if len(subs) != 1 || subs[0].HaveEntries != 0 {
		t.Fatalf("a disk-restored transcript must subscribe with have_entries 0, got %+v", subs)
	}
}

func TestResubscribeAfterSyncSendsCount(t *testing.T) {
	rc := &recordingClient{}
	m := diskModel(t, rc)
	if err := m.disk.save("n1:s1", "", []transcript.Entry{userEntry("d1", "from disk")}); err != nil {
		t.Fatal(err)
	}
	m = resumeInto(m, "n1:s1", userEntry("l1", "one"), userEntry("l2", "two"))
	runCmd(m.resubscribeLive(""))
	subs := subscribeCalls(rc)
	if last := subs[len(subs)-1]; last.HaveEntries != 2 {
		t.Fatalf("after a delta, re-subscribe should send the synced count 2, got %+v", last)
	}
}

func TestClearDoesNotRestorePreClearDisk(t *testing.T) {
	rc := &recordingClient{}
	m := diskModel(t, rc)
	s := m.sessions["n1:s1"]
	s.AgentSessionID = "a"
	m.sessions["n1:s1"] = s
	if err := m.disk.save("n1:s1", "a", []transcript.Entry{userEntry("d1", "pre clear")}); err != nil {
		t.Fatal(err)
	}
	m, cmd := upd(m, resumeResultMsg{sessionID: "n1:s1"})
	runCmd(cmd)
	if out := viewText(m); !strings.Contains(out, "pre clear") {
		t.Fatalf("the disk transcript should restore under its agent session:\n%s", out)
	}
	s.AgentSessionID = "b"
	m, cmd = upd(m, notificationMsg(sessionEventNote(registry.EventUpdated, s)))
	runCmd(cmd)
	if sub := trOf(m).activeSub; sub.cacheKey != "b" {
		t.Fatalf("/clear should move the stream to b: %+v", sub)
	}
	if tr := trOf(m).transcript; len(tr.entries) != 0 {
		t.Fatalf("the resubscribed stream should start empty, got %+v", tr.entries)
	}
	if out := viewText(m); strings.Contains(out, "pre clear") {
		t.Errorf("the pre-clear disk transcript must not show:\n%s", out)
	}
}

func TestDeltaSavesAfterDebounce(t *testing.T) {
	rc := &recordingClient{}
	m := diskModel(t, rc)
	s := m.sessions["n1:s1"]
	s.AgentSessionID = "a"
	m.sessions["n1:s1"] = s
	m = resumeInto(m, "n1:s1", userEntry("l1", "synced"))
	ref := trOf(m).activeSub
	gen := m.diskGen[ref.key()]
	if gen == 0 {
		t.Fatal("a delta should bump the save generation")
	}
	m, cmd := upd(m, diskSaveDueMsg{ref: ref, gen: gen - 1})
	runCmd(cmd)
	if _, ok := m.disk.load("n1:s1", "a"); ok {
		t.Fatal("a stale save tick must not write")
	}
	_, cmd = upd(m, diskSaveDueMsg{ref: ref, gen: gen})
	runCmd(cmd)
	got, ok := m.disk.load("n1:s1", "a")
	if !ok || len(got) != 1 || got[0].Text != "synced" {
		t.Fatalf("the current save tick should write the synced entries, got %+v ok=%v", got, ok)
	}
}

func TestTranscriptBodyLoadingWhileSyncing(t *testing.T) {
	m, cmd := upd(streamModel(&recordingClient{}), resumeResultMsg{sessionID: "n1:s1"})
	if out := viewText(m); !strings.Contains(out, "loading transcript…") || strings.Contains(out, "(no transcript yet)") {
		t.Fatalf("an empty pane with a pending catch-up should say it is loading:\n%s", out)
	}
	m = liveDeltas(m, cmd, nil)
	if out := viewText(m); !strings.Contains(out, "(no transcript yet)") || strings.Contains(out, "loading transcript…") {
		t.Fatalf("a loaded empty transcript should say so:\n%s", out)
	}
}

func TestSubscribeErrorClearsOnlyItsSync(t *testing.T) {
	rc := &recordingClient{}
	m := resumeInto(streamModel(rc), "n1:s1", subagentEntry())
	m, cmd := upd(m, keyMsg("enter"))
	execCmd(cmd) // drill in; its catch-up is never applied, so it stays pending
	subs := rc.subIDs(api.MethodTranscriptSubscribe)
	if len(subs) != 2 || trOf(m).activeSub.subID != subs[1] {
		t.Fatalf("setup: want the subagent stream active, subscribed %v", subs)
	}
	m.syncSince[subs[0]] = clockNow() // the session stream re-subscribing
	m, _ = upd(m, transcriptMsg{id: "n1:s1", subID: subs[0], err: errors.New("boom")})
	if _, ok := m.syncSince[subs[0]]; ok {
		t.Error("the failed session stream should stop syncing")
	}
	if _, ok := m.syncSince[subs[1]]; !ok {
		t.Error("the subagent stream's pending catch-up should still be syncing")
	}
}

func TestDiskSaveUsesSubscriptionAgentSession(t *testing.T) {
	rc := &recordingClient{}
	m := diskModel(t, rc)
	s := m.sessions["n1:s1"]
	s.AgentSessionID = "a"
	m.sessions["n1:s1"] = s
	m = resumeInto(m, "n1:s1", userEntry("l1", "synced"))
	ref := trOf(m).activeSub
	s.AgentSessionID = "b" // /clear landed after the subscription opened
	m.sessions["n1:s1"] = s
	runCmd(m.diskSaveCmd(diskSaveDueMsg{ref: ref, gen: m.diskGen[ref.key()]}))
	if _, ok := m.disk.load("n1:s1", "a"); !ok {
		t.Fatal("the save should be tagged with the subscription's agent session a")
	}
	if _, ok := m.disk.load("n1:s1", "b"); ok {
		t.Fatal("the save must not be tagged with the live session list's agent session b")
	}
}

func TestDiskSaveWithoutAgentSessionIsUntagged(t *testing.T) {
	rc := &recordingClient{}
	m := diskModel(t, rc)
	m = resumeInto(m, "n1:s1", userEntry("l1", "synced"))
	ref := trOf(m).activeSub
	runCmd(m.diskSaveCmd(diskSaveDueMsg{ref: ref, gen: m.diskGen[ref.key()]}))
	if _, ok := m.disk.load("n1:s1", "anything"); !ok {
		t.Fatal("an untagged save should load under any agent session")
	}
}

func TestDiskSaveRefusesFromDiskEntry(t *testing.T) {
	rc := &recordingClient{}
	m := diskModel(t, rc)
	ref := subRef{subID: "x", sessionID: "n1:s1", cacheKey: "n1:s1"}
	m.diskGen[ref.key()] = 1
	m.transcriptCache[ref.key()] = cachedTranscript{entries: []transcript.Entry{userEntry("d1", "disk")}, fromDisk: true}
	if cmd := m.diskSaveCmd(diskSaveDueMsg{ref: ref, gen: 1}); cmd != nil {
		t.Fatal("a from-disk entry must not be saved")
	}
	if _, err := os.Stat(m.disk.path("n1:s1")); !os.IsNotExist(err) {
		t.Fatalf("no file should be written, stat err = %v", err)
	}
}

func TestSubagentTraceNeitherSavesNorRestoresDisk(t *testing.T) {
	rc := &recordingClient{}
	m := diskModel(t, rc)
	if err := m.disk.save("n1:s1/agent42", "", []transcript.Entry{userEntry("d1", "stale trace")}); err != nil {
		t.Fatal(err)
	}
	m = resumeInto(m, "n1:s1", subagentEntry())
	m, cmd := upd(m, keyMsg("enter"))
	runCmd(cmd)
	sub := trOf(m).activeSub
	if sub.agentID != "agent42" {
		t.Fatalf("setup: want the subagent stream active, got %+v", sub)
	}
	if out := viewText(m); strings.Contains(out, "stale trace") {
		t.Fatalf("a subagent open must not restore from disk:\n%s", out)
	}
	if subs := subscribeCalls(rc); subs[len(subs)-1].HaveEntries != 0 {
		t.Fatalf("subagent subscribe should have 0 entries: %+v", subs)
	}
	gens := maps.Clone(m.diskGen)
	m, cmd = upd(m, transcriptDeltaMsg{ref: sub, initial: true,
		delta: api.TranscriptDelta{SubID: sub.subID, Entries: []transcript.Entry{userEntry("t1", "trace")}}})
	if !maps.Equal(gens, m.diskGen) {
		t.Fatalf("a subagent delta must not bump save generations: %v -> %v", gens, m.diskGen)
	}
	runCmd(cmd)
	got, _ := m.disk.load("n1:s1/agent42", "")
	if len(got) != 1 || got[0].Text != "stale trace" {
		t.Fatalf("the subagent trace file must be left untouched, got %+v", got)
	}
}

// A subagent's trace hides the input: argus cannot send to a subagent. A
// pending prompt of the session still shows, and back shows the input again.
func TestSubagentTraceHidesComposer(t *testing.T) {
	rc := &recordingClient{}
	m := resumeInto(streamModel(rc), "n1:s1", subagentEntry())
	m = withFocus(m, mainPane)
	if !m.dockShown() {
		t.Fatal("setup: the session stream should show the input")
	}
	m = drillSubagent(t, m)
	if len(trOf(m).transcript.detailStack) != 1 {
		t.Fatal("setup: want the subagent's trace open")
	}
	if m.dockShown() {
		t.Fatal("a subagent's trace should hide the input")
	}
	s := m.sessions[m.liveSessionID()]
	s.Interaction = &session.Interaction{Kind: session.InteractionPermission, ToolName: "Bash"}
	m.sessions[m.liveSessionID()] = s
	if !m.dockShown() {
		t.Fatal("a pending prompt should show over a subagent's trace")
	}
	s.Interaction = nil
	m.sessions[m.liveSessionID()] = s
	m, cmd := upd(m, keyMsg("esc"))
	runCmd(cmd)
	if len(trOf(m).transcript.detailStack) != 0 || !m.dockShown() {
		t.Fatalf("back should show the input again: frames=%d", len(trOf(m).transcript.detailStack))
	}
}
