package node

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/adapter/claudecode"
	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/transcript"
)

// TestRegisterConnKeepsAnEarlierSubscription pins that registerConn keeps the
// registry a subscribe created first: a replacement would drop the
// subscription while its poller runs on, past any unsubscribe.
func TestRegisterConnKeepsAnEarlierSubscription(t *testing.T) {
	d := newNode(nil)
	tmp := writeTempTranscript(t)
	s, _ := d.reg.ApplyHook(registry.HookUpdate{AgentSessionID: "node1", TranscriptPath: tmp, Status: session.StatusIdle})
	fn := &fakeNotifier{ch: make(chan api.Notification, 8)}
	ctx, cancel := context.WithCancel(api.WithNotifier(context.Background(), fn))
	defer cancel()
	if _, err := d.handleTranscriptSubscribe(ctx, mustJSON(api.TranscriptSubscribeParams{SubID: "sub1", SessionID: s.ID})); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	first := d.connSubsFor(fn)

	if cs := d.registerConn(fn); cs != first || !cs.has("sub1") {
		t.Fatalf("registerConn after a subscribe: registry replaced=%v has sub1=%v, want the same registry with sub1", cs != first, cs.has("sub1"))
	}
}

// TestSubscribeWorksWithoutRegisterConn proves the gateway case: handleTranscriptSubscribe
// must succeed when the connection Notifier was never pre-registered via OnConnect
// (the gateway uplink path). It also confirms that cancelling the ctx tears the
// subscription's poller down.
func TestSubscribeWorksWithoutRegisterConn(t *testing.T) {
	d := newNode(nil)
	tmp := writeTempTranscript(t)

	s, _ := d.reg.ApplyHook(registry.HookUpdate{
		AgentSessionID: "node1",
		TranscriptPath: tmp,
		Status:         session.StatusIdle,
	})

	fn := &fakeNotifier{ch: make(chan api.Notification, 8)}
	// Intentionally do NOT call d.registerConn(fn) — this is the gateway path.

	ctx, cancel := context.WithCancel(context.Background())
	ctx = api.WithNotifier(ctx, fn)

	res, err := d.handleTranscriptSubscribe(ctx, mustJSON(api.TranscriptSubscribeParams{
		SubID:     "gateway-sub",
		SessionID: s.ID,
	}))
	if err != nil {
		t.Fatalf("handleTranscriptSubscribe without registerConn: %v", err)
	}
	delta, ok := res.(api.TranscriptDelta)
	if !ok {
		t.Fatalf("result is %T, want TranscriptDelta", res)
	}
	t.Logf("initial delta: SubID=%q FromIndex=%d Entries=%d", delta.SubID, delta.FromIndex, len(delta.Entries))

	// Verify the conn was lazily registered.
	d.subsMu.Lock()
	_, registered := d.conns[fn]
	d.subsMu.Unlock()
	if !registered {
		t.Fatal("getOrCreateConnSubs should have lazily registered the notifier")
	}

	// Append to trigger a delta push so the poller is proven running.
	appendTranscriptLine(t, tmp)
	select {
	case n := <-fn.ch:
		if n.Method != api.MethodTranscriptDelta {
			t.Fatalf("method = %q, want %q", n.Method, api.MethodTranscriptDelta)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no delta notification after append (waited 10s)")
	}

	// Cancel the ctx; the lazy goroutine should call dropConn and stop the poller.
	cancel()
	deadline := time.Now().Add(10 * time.Second)
	for {
		d.subsMu.Lock()
		_, stillRegistered := d.conns[fn]
		d.subsMu.Unlock()
		if !stillRegistered {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("ctx cancel should have removed the lazily-registered conn via dropConn")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Drain any in-flight notification.
	for {
		select {
		case <-fn.ch:
		default:
			goto drained2
		}
	}
drained2:
	// After cancel the poller must be gone; a new append must not produce a notification.
	appendTranscriptLine(t, tmp)
	select {
	case n := <-fn.ch:
		t.Errorf("received notification after ctx cancel: method=%q", n.Method)
	case <-time.After(2 * time.Second):
		// expected: poller torn down
	}
}

func TestDiffEntries(t *testing.T) {
	e := func(id string) transcript.Entry { return transcript.Entry{ID: id, Kind: transcript.EntryText} }
	a := []transcript.Entry{e("0"), e("1")}
	if from, changed := diffEntries(a, a); changed {
		t.Fatalf("equal slices changed=%v from=%d", changed, from)
	}
	b := []transcript.Entry{e("0"), e("1"), e("2")}
	if from, changed := diffEntries(a, b); !changed || from != 2 {
		t.Fatalf("append: from=%d changed=%v, want 2,true", from, changed)
	}
	g := e("1")
	g.Text = "grown"
	c := []transcript.Entry{e("0"), g}
	if from, changed := diffEntries(a, c); !changed || from != 1 {
		t.Fatalf("mutate: from=%d changed=%v, want 1,true", from, changed)
	}
}

func TestDiffEntriesAppendedFooter(t *testing.T) {
	old := []transcript.Entry{
		{ID: "0", Kind: transcript.EntryUser, Text: "go"},
		{ID: "1.0", Kind: transcript.EntryText, Text: "checking"},
	}
	cur := append(append([]transcript.Entry{}, old...),
		transcript.Entry{ID: "1.end", Kind: transcript.EntryTurnEnd})
	from, changed := diffEntries(old, cur)
	if !changed || from != 2 {
		t.Fatalf("diffEntries = (%d, %v), want (2, true)", from, changed)
	}
}

func TestDiffEntriesGrownTail(t *testing.T) {
	old := []transcript.Entry{{ID: "1.1", Kind: transcript.EntryTool, ToolID: "t"}}
	cur := []transcript.Entry{{ID: "1.1", Kind: transcript.EntryTool, ToolID: "t", Result: "ok"}}
	if from, changed := diffEntries(old, cur); !changed || from != 0 {
		t.Fatalf("diffEntries = (%d, %v), want (0, true)", from, changed)
	}
}

func TestLastTurnInterrupted(t *testing.T) {
	cases := []struct {
		name string
		es   []transcript.Entry
		want bool
	}{
		{"empty", nil, false},
		{"interrupted footer", []transcript.Entry{{Kind: transcript.EntryTurnEnd, Interrupted: true}}, true},
		{"plain footer", []transcript.Entry{{Kind: transcript.EntryTurnEnd}}, false},
		{"prompt after", []transcript.Entry{{Kind: transcript.EntryTurnEnd, Interrupted: true}, {Kind: transcript.EntryUser}}, false},
	}
	for _, c := range cases {
		if got := lastTurnInterrupted(c.es); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

// fakeNotifier is a test double for api.Notifier that records Notify calls.
type fakeNotifier struct{ ch chan api.Notification }

func (f *fakeNotifier) Notify(method string, params any) error {
	b, _ := json.Marshal(params)
	f.ch <- api.Notification{Method: method, Params: b}
	return nil
}

// writeTempTranscript writes a minimal valid JSONL transcript (1 user + 1 AI
// line) to a temp file and returns its path. The format matches what
// claudecode.ReadStreamingView / parser.ReadSession expects.
func writeTempTranscript(t *testing.T) string {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "transcript-*.jsonl")
	if err != nil {
		t.Fatalf("create temp transcript: %v", err)
	}
	content := `{"type":"user","uuid":"u1","timestamp":"2026-06-12T10:00:00Z","message":{"role":"user","content":[{"type":"text","text":"hello"}]}}
{"type":"assistant","uuid":"a1","timestamp":"2026-06-12T10:00:01Z","message":{"role":"assistant","model":"claude-opus-4-5","stop_reason":"end_turn","usage":{"input_tokens":100,"output_tokens":10},"content":[{"type":"text","text":"hi there"}]}}
`
	if _, err := f.WriteString(content); err != nil {
		t.Fatalf("write transcript: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close transcript: %v", err)
	}
	return f.Name()
}

// appendTranscriptLine appends another user message to the transcript file.
func appendTranscriptLine(t *testing.T, path string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatalf("open transcript for append: %v", err)
	}
	defer f.Close()
	line := `{"type":"user","uuid":"u2","timestamp":"2026-06-12T10:01:00Z","message":{"role":"user","content":[{"type":"text","text":"another message"}]}}` + "\n"
	if _, err := f.WriteString(line); err != nil {
		t.Fatalf("append transcript line: %v", err)
	}
}

// mustJSON marshals v to JSON for use as RPC params.
func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// A fresh Claude session is subscribed before its transcript file exists; the
// poller pushes its entries once the file appears.
func TestSubscribeBeforeTranscriptExists(t *testing.T) {
	d := newNode(nil)
	path := filepath.Join(t.TempDir(), "late.jsonl")
	s, _ := d.reg.ApplyHook(registry.HookUpdate{AgentSessionID: "c1", TranscriptPath: path, Status: session.StatusIdle})
	fn := &fakeNotifier{ch: make(chan api.Notification, 8)}
	d.registerConn(fn)
	defer d.dropConn(fn)
	ctx := api.WithNotifier(context.Background(), fn)
	res, err := d.handleTranscriptSubscribe(ctx, mustJSON(api.TranscriptSubscribeParams{SubID: "x", SessionID: s.ID}))
	if err != nil {
		t.Fatalf("handleTranscriptSubscribe: %v", err)
	}
	if got := res.(api.TranscriptDelta); len(got.Entries) != 0 {
		t.Fatalf("catch-up entries = %d, want 0", len(got.Entries))
	}
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	appendTranscriptLine(t, path)
	select {
	case n := <-fn.ch:
		var got api.TranscriptDelta
		if err := json.Unmarshal(n.Params, &got); err != nil {
			t.Fatalf("unmarshal delta: %v", err)
		}
		if n.Method != api.MethodTranscriptDelta || len(got.Entries) != 1 {
			t.Fatalf("got %s with %d entries, want a delta with 1", n.Method, len(got.Entries))
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no delta after the transcript appeared")
	}
}

// A client can open a Claude at its startup prompts, before the session has a
// transcript path. The subscription reads as empty and follows the path once
// discovery finds it, with no subscribe again: the agent session id, preset at
// spawn, does not change.
func TestSubscribeToStartingSessionFollowsItsPath(t *testing.T) {
	d := newNode(nil)
	pane := registry.DiscoveredSession{HasPane: true, Server: session.TmuxServerArgus, PaneID: "%9"}
	d.reg.ReconcileSessions("claude", []registry.DiscoveredSession{pane})
	s, _ := d.reg.Get("argus:%9")
	if s.Status != session.StatusStarting || s.TranscriptPath != "" {
		t.Fatalf("setup: status %q path %q", s.Status, s.TranscriptPath)
	}
	fn := &fakeNotifier{ch: make(chan api.Notification, 8)}
	d.registerConn(fn)
	defer d.dropConn(fn)
	ctx := api.WithNotifier(context.Background(), fn)
	res, err := d.handleTranscriptSubscribe(ctx, mustJSON(api.TranscriptSubscribeParams{SubID: "x", SessionID: s.ID}))
	if err != nil {
		t.Fatalf("handleTranscriptSubscribe: %v", err)
	}
	if got := res.(api.TranscriptDelta); len(got.Entries) != 0 || got.Queue == nil {
		t.Fatalf("catch-up = %+v, want no entries and a queue", got)
	}

	// Past the prompts: discovery finds the session file and its transcript.
	path := writeTempTranscript(t)
	pane.AgentSessionID, pane.TranscriptPath = "c1", path
	d.reg.ReconcileSessions("claude", []registry.DiscoveredSession{pane})
	select {
	case n := <-fn.ch:
		var got api.TranscriptDelta
		if err := json.Unmarshal(n.Params, &got); err != nil {
			t.Fatalf("unmarshal delta: %v", err)
		}
		if n.Method != api.MethodTranscriptDelta || got.FromIndex != 0 || len(got.Entries) == 0 {
			t.Fatalf("got %s from %d with %d entries, want the transcript from 0", n.Method, got.FromIndex, len(got.Entries))
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no delta after the session got its transcript path")
	}
}

// A session that is not starting and has no transcript still fails.
func TestSubscribeWithoutTranscriptFailsWhenNotStarting(t *testing.T) {
	d := newNode(nil)
	d.reg.ReconcileSessions("claude", []registry.DiscoveredSession{{AgentSessionID: "c1", Frontend: session.FrontendVSCode}})
	s, ok := d.reg.FindByAgentSession("claude", "c1")
	if !ok || s.Status == session.StatusStarting || s.TranscriptPath != "" {
		t.Fatalf("setup: %+v %v", s, ok)
	}
	ctx := api.WithNotifier(context.Background(), &fakeNotifier{ch: make(chan api.Notification, 1)})
	if _, err := d.handleTranscriptSubscribe(ctx, mustJSON(api.TranscriptSubscribeParams{SubID: "x", SessionID: s.ID})); err == nil {
		t.Fatal("want an error for a session with no transcript")
	}
}

func TestSubscribePushesDeltaOnAppend(t *testing.T) {
	d := newNode(nil)
	// d.conns is already initialized by newNode (after our node.go change);
	// confirm it was registered in OnConnect by also pre-registering via registerConn.

	tmp := writeTempTranscript(t)

	// Confirm the initial fold yields ≥1 entry so the append produces a detectable delta.
	initial, err := claudecode.ReadStreamingView(tmp)
	if err != nil {
		t.Fatalf("ReadStreamingView on fixture: %v", err)
	}
	if len(initial) == 0 {
		t.Fatal("fixture produced 0 entries — cannot detect a delta; check JSONL format")
	}
	t.Logf("initial fold: %d entries", len(initial))

	// Insert a session pointing at the temp transcript.
	s, _ := d.reg.ApplyHook(registry.HookUpdate{
		AgentSessionID: "c1",
		TranscriptPath: tmp,
		Status:         session.StatusIdle,
	})

	fn := &fakeNotifier{ch: make(chan api.Notification, 8)}
	d.registerConn(fn)
	ctx := api.WithNotifier(context.Background(), fn)

	res, err := d.handleTranscriptSubscribe(ctx, mustJSON(api.TranscriptSubscribeParams{
		SubID:     "x",
		SessionID: s.ID,
	}))
	if err != nil {
		t.Fatalf("handleTranscriptSubscribe: %v", err)
	}
	delta, ok := res.(api.TranscriptDelta)
	if !ok {
		t.Fatalf("result is %T, want TranscriptDelta", res)
	}
	t.Logf("initial delta: SubID=%q FromIndex=%d Entries=%d", delta.SubID, delta.FromIndex, len(delta.Entries))

	// Append a new line to trigger a delta push from the poller.
	appendTranscriptLine(t, tmp)

	select {
	case n := <-fn.ch:
		if n.Method != api.MethodTranscriptDelta {
			t.Fatalf("method = %q, want %q", n.Method, api.MethodTranscriptDelta)
		}
		var got api.TranscriptDelta
		if err := json.Unmarshal(n.Params, &got); err != nil {
			t.Fatalf("unmarshal delta: %v", err)
		}
		t.Logf("delta push: SubID=%q FromIndex=%d Entries=%d", got.SubID, got.FromIndex, len(got.Entries))
		if got.SubID != "x" {
			t.Errorf("sub_id = %q, want x", got.SubID)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no delta notification received after append (waited 10s)")
	}

	// dropConn must stop the poller; drain the channel and confirm no more arrive.
	d.dropConn(fn)
	time.Sleep(100 * time.Millisecond) // let any in-flight tick complete
	// drain
	for {
		select {
		case <-fn.ch:
		default:
			goto drained
		}
	}
drained:
	// Append again; after dropConn the poller must be gone so no notification.
	appendTranscriptLine(t, tmp)
	select {
	case n := <-fn.ch:
		t.Errorf("received notification after dropConn: method=%q", n.Method)
	case <-time.After(2 * time.Second):
		// expected: poller is gone
	}
}

func TestSurfaceIdleAfterInterrupt(t *testing.T) {
	d := newNode(nil)
	reg := d.Registry()
	reg.ApplyHook(registry.HookUpdate{
		Agent: "claude", Server: session.TmuxServerDefault, PaneID: "%0",
		AgentSessionID: "s1", Status: session.StatusAwaitingInput,
		Interaction: &session.Interaction{Kind: session.InteractionQuestion, Questions: []session.QuestionSpec{{Question: "Pick"}}},
	})
	id := reg.Snapshot()[0].ID

	// An interrupted turn surfaces the idle composer.
	d.surfaceIdleAfterInterrupt(id)
	if got, _ := reg.Get(id); got.Interaction == nil || got.Interaction.Kind != session.InteractionIdle {
		t.Fatalf("interrupt should surface the idle composer, got %+v", got.Interaction)
	}

	// Idempotent once idle: a further interrupt signal is a no-op.
	d.surfaceIdleAfterInterrupt(id)
	if got, _ := reg.Get(id); got.Interaction == nil || got.Interaction.Kind != session.InteractionIdle {
		t.Fatalf("idle composer must remain, got %+v", got.Interaction)
	}
}

// A native terminal interrupt clears the parked prompt to working (interaction
// nil). The poll must still surface the idle composer once the transcript shows
// the interrupt.
func TestSurfaceIdleAfterInterruptClearedToWorking(t *testing.T) {
	d := newNode(nil)
	reg := d.Registry()
	reg.ApplyHook(registry.HookUpdate{
		Agent: "claude", Server: session.TmuxServerDefault, PaneID: "%0",
		AgentSessionID: "s1", Status: session.StatusWorking,
	})
	id := reg.Snapshot()[0].ID
	if got, _ := reg.Get(id); got.Interaction != nil {
		t.Fatalf("precondition: want nil interaction, got %+v", got.Interaction)
	}

	d.surfaceIdleAfterInterrupt(id)
	got, _ := reg.Get(id)
	if got.Interaction == nil || got.Interaction.Kind != session.InteractionIdle {
		t.Fatalf("interrupt should surface the idle composer from working, got %+v", got.Interaction)
	}
	if got.Status != session.StatusIdle {
		t.Errorf("status: got %q want idle", got.Status)
	}
}

func TestClampFrom(t *testing.T) {
	k := func(kind transcript.EntryKind) transcript.Entry { return transcript.Entry{Kind: kind} }
	open := []transcript.Entry{
		k(transcript.EntryUser), k(transcript.EntryText), k(transcript.EntryTurnEnd),
		k(transcript.EntryUser), k(transcript.EntryThinking), k(transcript.EntryTool), k(transcript.EntryText),
	}
	finished := append(append([]transcript.Entry{}, open...), k(transcript.EntryTurnEnd))
	// A prompt queued while the agent was busy lands inside the open turn; the
	// spawn before it can still resolve.
	queued := []transcript.Entry{
		k(transcript.EntryUser), k(transcript.EntryText), k(transcript.EntryTurnEnd),
		k(transcript.EntryUser), k(transcript.EntrySubagent), k(transcript.EntryUser),
	}
	cases := []struct {
		name    string
		entries []transcript.Entry
		have    int
		want    int
	}{
		{"mid-turn resends from turn start", open, 7, 3},
		{"mid-turn partial cache", open, 6, 3},
		{"cache ends on user entry", open, 4, 3},
		{"queued prompt inside the turn is not a boundary", queued, 6, 3},
		{"finished resends last entry", finished, 8, 7},
		{"first turn open", open[:2], 2, 0},
		{"no boundary at all", []transcript.Entry{k(transcript.EntryText), k(transcript.EntryTool)}, 2, 0},
		{"have zero", open, 0, 0},
		{"have beyond len", open, 20, 3},
		{"empty", nil, 3, 0},
	}
	for _, c := range cases {
		if got := clampFrom(c.entries, c.have); got != c.want {
			t.Errorf("%s: clampFrom(have=%d) = %d, want %d", c.name, c.have, got, c.want)
		}
	}
}

func writeTranscriptFile(t *testing.T, text string) string {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "transcript-*.jsonl")
	if err != nil {
		t.Fatalf("create transcript: %v", err)
	}
	defer f.Close()
	line := `{"type":"user","uuid":"` + text + `","timestamp":"2026-06-12T10:00:00Z","message":{"role":"user","content":[{"type":"text","text":"` + text + `"}]}}` + "\n"
	if _, err := f.WriteString(line); err != nil {
		t.Fatalf("write transcript: %v", err)
	}
	return f.Name()
}

func TestTranscriptFollowsSessionToNewFile(t *testing.T) {
	d := newNode(nil)
	pathA := writeTranscriptFile(t, "from-a")
	pathB := writeTranscriptFile(t, "from-b")

	hook := func(id, path string) session.Session {
		s, _ := d.reg.ApplyHook(registry.HookUpdate{
			Agent: "claude", Server: session.TmuxServerDefault, PaneID: "%0",
			AgentSessionID: id, TranscriptPath: path, Status: session.StatusIdle,
		})
		return s
	}
	s := hook("old", pathA)

	fn := &fakeNotifier{ch: make(chan api.Notification, 8)}
	d.registerConn(fn)
	defer d.dropConn(fn)
	ctx := api.WithNotifier(context.Background(), fn)
	if _, err := d.handleTranscriptSubscribe(ctx, mustJSON(api.TranscriptSubscribeParams{SubID: "x", SessionID: s.ID})); err != nil {
		t.Fatalf("subscribe: %v", err)
	}

	hook("new", pathB)

	deadline := time.After(10 * time.Second)
	for {
		select {
		case n := <-fn.ch:
			if n.Method != api.MethodTranscriptDelta {
				continue
			}
			var got api.TranscriptDelta
			if err := json.Unmarshal(n.Params, &got); err != nil {
				t.Fatalf("unmarshal delta: %v", err)
			}
			if got.FromIndex != 0 || len(got.Entries) == 0 || got.Entries[0].Text != "from-b" {
				t.Fatalf("delta = from %d entries %+v, want from 0 with from-b", got.FromIndex, got.Entries)
			}
			return
		case <-deadline:
			t.Fatal("no delta for the new transcript file (waited 10s)")
		}
	}
}

const queueLine = `{"type":"queue-operation","operation":"enqueue","timestamp":"2026-06-12T10:00:05Z","sessionId":"s","content":"steer"}` + "\n"

func appendRaw(t *testing.T, path, s string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(s); err != nil {
		t.Fatal(err)
	}
}

func nextDelta(t *testing.T, fn *fakeNotifier) (api.TranscriptDelta, map[string]json.RawMessage) {
	t.Helper()
	select {
	case n := <-fn.ch:
		var d api.TranscriptDelta
		var raw map[string]json.RawMessage
		_ = json.Unmarshal(n.Params, &d)
		_ = json.Unmarshal(n.Params, &raw)
		return d, raw
	case <-time.After(5 * time.Second):
		t.Fatal("no delta")
	}
	return api.TranscriptDelta{}, nil
}

func TestQueueRidesTheTranscriptSubscription(t *testing.T) {
	d := newNode(nil)
	tmp := writeTempTranscript(t)
	s, _ := d.reg.ApplyHook(registry.HookUpdate{Agent: "claude", AgentSessionID: "c1", TranscriptPath: tmp, Status: session.StatusWorking})
	fn := &fakeNotifier{ch: make(chan api.Notification, 8)}
	d.registerConn(fn)
	ctx := api.WithNotifier(context.Background(), fn)
	res, err := d.handleTranscriptSubscribe(ctx, mustJSON(api.TranscriptSubscribeParams{SubID: "x", SessionID: s.ID}))
	if err != nil {
		t.Fatal(err)
	}
	first := res.(api.TranscriptDelta)
	if first.Queue == nil || len(*first.Queue) != 0 {
		t.Fatalf("catch-up queue = %v, want present and empty", first.Queue)
	}
	total := first.FromIndex + len(first.Entries)

	appendRaw(t, tmp, queueLine)
	got, _ := nextDelta(t, fn)
	if got.Queue == nil || len(*got.Queue) != 1 || (*got.Queue)[0].Text != "steer" {
		t.Fatalf("queue = %v", got.Queue)
	}
	if got.FromIndex != total || len(got.Entries) != 0 {
		t.Fatalf("queue-only delta: from %d entries %d, want from %d and none", got.FromIndex, len(got.Entries), total)
	}

	appendTranscriptLine(t, tmp)
	_, raw := nextDelta(t, fn)
	if _, ok := raw["queue"]; ok {
		t.Fatalf("an unchanged queue was sent: %s", raw["queue"])
	}
	d.dropConn(fn)
}

func TestIdleSessionDropsAStaleQueue(t *testing.T) {
	old := queueStaleAfter
	queueStaleAfter = 300 * time.Millisecond
	t.Cleanup(func() { queueStaleAfter = old })
	d := newNode(nil)
	tmp := writeTempTranscript(t)
	appendRaw(t, tmp, queueLine)
	s, _ := d.reg.ApplyHook(registry.HookUpdate{Agent: "claude", AgentSessionID: "c1", TranscriptPath: tmp, Status: session.StatusWorking})
	fn := &fakeNotifier{ch: make(chan api.Notification, 8)}
	d.registerConn(fn)
	ctx := api.WithNotifier(context.Background(), fn)
	res, err := d.handleTranscriptSubscribe(ctx, mustJSON(api.TranscriptSubscribeParams{SubID: "x", SessionID: s.ID}))
	if err != nil {
		t.Fatal(err)
	}
	if q := res.(api.TranscriptDelta).Queue; q == nil || len(*q) != 1 {
		t.Fatalf("catch-up queue = %v", q)
	}
	// Briefly idle (a turn-end batch starting the next turn): kept.
	d.reg.ApplyHook(registry.HookUpdate{Agent: "claude", AgentSessionID: "c1", Status: session.StatusIdle})
	time.Sleep(100 * time.Millisecond)
	d.reg.ApplyHook(registry.HookUpdate{Agent: "claude", AgentSessionID: "c1", Status: session.StatusWorking})
	select {
	case n := <-fn.ch:
		t.Fatalf("queue changed during a brief idle: %s", n.Params)
	case <-time.After(1500 * time.Millisecond):
	}
	d.reg.ApplyHook(registry.HookUpdate{Agent: "claude", AgentSessionID: "c1", Status: session.StatusIdle})
	got, _ := nextDelta(t, fn)
	if got.Queue == nil || len(*got.Queue) != 0 {
		t.Fatalf("stale queue = %v, want present and empty", got.Queue)
	}
	d.dropConn(fn)
}

func claudeToolLine(id, file string) string {
	return `{"type":"assistant","uuid":"` + id + `","timestamp":"2026-06-12T10:00:02Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"` + id + `","name":"Read","input":{"file_path":"` + file + `"}}]}}` + "\n"
}

func TestPollGrowingGroupSendsFromOldLast(t *testing.T) {
	d := newNode(nil)
	tmp := writeTempTranscript(t)
	if err := os.WriteFile(tmp, []byte(`{"type":"user","uuid":"u1","timestamp":"2026-06-12T10:00:00Z","message":{"role":"user","content":[{"type":"text","text":"go"}]}}`+"\n"+
		claudeToolLine("ta", "/x/a.go")+claudeToolLine("tb", "/x/b.go")), 0o644); err != nil {
		t.Fatal(err)
	}
	s, _ := d.reg.ApplyHook(registry.HookUpdate{
		Agent: "claude", Server: session.TmuxServerDefault, PaneID: "%0",
		AgentSessionID: "g1", TranscriptPath: tmp, Status: session.StatusIdle,
	})
	fn := &fakeNotifier{ch: make(chan api.Notification, 8)}
	d.registerConn(fn)
	defer d.dropConn(fn)
	ctx := api.WithNotifier(context.Background(), fn)
	res, err := d.handleTranscriptSubscribe(ctx, mustJSON(api.TranscriptSubscribeParams{SubID: "x", SessionID: s.ID}))
	if err != nil {
		t.Fatal(err)
	}
	first := res.(api.TranscriptDelta)
	if len(first.Entries) != 3 || first.Entries[2].Group == nil || first.Entries[2].Group.Count != 2 || first.Entries[1].Group != nil {
		t.Fatalf("initial entries = %+v", first.Entries)
	}

	appendRaw(t, tmp, claudeToolLine("tc", "/x/c.go"))
	select {
	case n := <-fn.ch:
		var got api.TranscriptDelta
		if err := json.Unmarshal(n.Params, &got); err != nil {
			t.Fatal(err)
		}
		if got.FromIndex != 2 || len(got.Entries) != 2 {
			t.Fatalf("from=%d entries=%d, want 2 and 2", got.FromIndex, len(got.Entries))
		}
		if got.Entries[0].Group != nil {
			t.Errorf("old last entry still has group: %+v", got.Entries[0].Group)
		}
		if g := got.Entries[1].Group; g == nil || g.Count != 3 {
			t.Errorf("new last group = %+v, want count 3", g)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no delta after append")
	}
}

func TestGroupMarkerReusesUnchangedInput(t *testing.T) {
	m := &groupMarker{agent: "claude"}
	in := []transcript.Entry{
		{ID: "0", Kind: transcript.EntryUser},
		{ID: "1", Kind: transcript.EntryTool, ToolName: "Read", InputPreview: "a.go"},
	}
	first := m.mark(in)
	if first[1].Group == nil {
		t.Fatalf("not marked: %+v", first)
	}
	if again := m.mark(in); &again[0] != &first[0] {
		t.Error("unchanged input must return the previous marked slice")
	}
	grown := append(in[:2:2], transcript.Entry{ID: "2", Kind: transcript.EntryTool, ToolName: "Read", InputPreview: "b.go"})
	next := m.mark(grown)
	if &next[0] == &first[0] || len(next) != 3 || next[2].Group == nil || next[1].Group != nil {
		t.Errorf("changed input must be re-marked: %+v", next)
	}
}

// Claude's Refresh folds into a new slice every tick; an unchanged transcript
// must not be marked again.
func TestGroupMarkerReusesEqualFreshInput(t *testing.T) {
	m := &groupMarker{agent: "claude"}
	fold := func(preview string) []transcript.Entry {
		return []transcript.Entry{
			{ID: "0", Kind: transcript.EntryUser},
			{ID: "1", Kind: transcript.EntryTool, ToolName: "Read", InputPreview: preview},
		}
	}
	first := m.mark(fold("a.go"))
	if again := m.mark(fold("a.go")); &again[0] != &first[0] {
		t.Error("an equal fresh fold must return the previous marked slice")
	}
	next := m.mark(fold("b.go"))
	if &next[0] == &first[0] || next[1].Group == nil || next[1].InputPreview != "b.go" {
		t.Errorf("a changed fold must be re-marked: %+v", next)
	}
}

func TestSubscribeCatchUpResendsGrownGroup(t *testing.T) {
	d := newNode(nil)
	tmp := writeTempTranscript(t)
	if err := os.WriteFile(tmp, []byte(`{"type":"user","uuid":"u1","timestamp":"2026-06-12T10:00:00Z","message":{"role":"user","content":[{"type":"text","text":"go"}]}}`+"\n"+
		claudeToolLine("ta", "/x/a.go")+claudeToolLine("tb", "/x/b.go")+claudeToolLine("tc", "/x/c.go")), 0o644); err != nil {
		t.Fatal(err)
	}
	s, _ := d.reg.ApplyHook(registry.HookUpdate{
		Agent: "claude", Server: session.TmuxServerDefault, PaneID: "%0",
		AgentSessionID: "g2", TranscriptPath: tmp, Status: session.StatusIdle,
	})
	fn := &fakeNotifier{ch: make(chan api.Notification, 8)}
	d.registerConn(fn)
	defer d.dropConn(fn)
	ctx := api.WithNotifier(context.Background(), fn)
	res, err := d.handleTranscriptSubscribe(ctx, mustJSON(api.TranscriptSubscribeParams{SubID: "x", SessionID: s.ID, HaveEntries: 3}))
	if err != nil {
		t.Fatal(err)
	}
	delta := res.(api.TranscriptDelta)
	if delta.FromIndex > 2 || len(delta.Entries) < 2 {
		t.Fatalf("from=%d entries=%d", delta.FromIndex, len(delta.Entries))
	}
	es := delta.Entries
	b, c := es[2-delta.FromIndex], es[3-delta.FromIndex]
	if b.Group != nil || c.Group == nil || c.Group.Count != 3 {
		t.Fatalf("b.group=%+v c.group=%+v", b.Group, c.Group)
	}
}

func TestSubscribeSubagentHasGroups(t *testing.T) {
	d := newNode(nil)
	root := writeHistoryGroupFixture(t)
	s, _ := d.reg.ApplyHook(registry.HookUpdate{
		Agent: "claude", Server: session.TmuxServerDefault, PaneID: "%0",
		AgentSessionID: "sess", TranscriptPath: root, Status: session.StatusIdle,
	})
	fn := &fakeNotifier{ch: make(chan api.Notification, 8)}
	d.registerConn(fn)
	defer d.dropConn(fn)
	ctx := api.WithNotifier(context.Background(), fn)
	res, err := d.handleTranscriptSubscribe(ctx, mustJSON(api.TranscriptSubscribeParams{SubID: "x", SessionID: s.ID, AgentID: "A"}))
	if err != nil {
		t.Fatal(err)
	}
	es := res.(api.TranscriptDelta).Entries
	if len(es) < 3 || es[1].Group != nil || es[2].Group == nil || es[2].Group.Count != 2 {
		t.Fatalf("subagent entries = %+v", es)
	}
}

// A client that subscribes again with the same sub_id on the same connection
// keeps a live stream: the replaced poller must not stop its replacement.
func TestResubscribeSameSubIDKeepsStreaming(t *testing.T) {
	d := newNode(nil)
	tmp := writeTempTranscript(t)
	s, _ := d.reg.ApplyHook(registry.HookUpdate{
		AgentSessionID: "c1",
		TranscriptPath: tmp,
		Status:         session.StatusIdle,
	})
	fn := &fakeNotifier{ch: make(chan api.Notification, 8)}
	cs := d.registerConn(fn)
	t.Cleanup(cs.closeAll)
	ctx := api.WithNotifier(context.Background(), fn)
	params := mustJSON(api.TranscriptSubscribeParams{SubID: "x", SessionID: s.ID})
	for range 2 {
		if _, err := d.handleTranscriptSubscribe(ctx, params); err != nil {
			t.Fatalf("handleTranscriptSubscribe: %v", err)
		}
	}

	appendTranscriptLine(t, tmp)

	select {
	case n := <-fn.ch:
		if n.Method != api.MethodTranscriptDelta {
			t.Fatalf("method = %q, want %q", n.Method, api.MethodTranscriptDelta)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no delta after resubscribing with the same sub_id")
	}
}
