package client

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/backoff"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
)

// fakeSessions is a fake node's link sessions. Each link gets one when it
// opens; it numbers every notification, sending the number once the client
// declared resume, and keeps them all. channel.resume moves a session to the
// calling link, replying first and then resending what the client lacks; the
// link's own session ends. mu also orders every session send.
type fakeSessions struct {
	mu      sync.Mutex
	byToken map[string]*fakeSess
	n       int
	refuse  bool
	resumes []api.ChannelResumeParams
	ends    int
}

type fakeSess struct {
	token    string
	seq      uint64
	numbered bool
	ended    bool
	ring     []fakeSessNote
	holder   any                                                     // the holding link
	send     func(method string, seq uint64, params json.RawMessage) // sends on holder
}

type fakeSessNote struct {
	seq    uint64
	method string
	params json.RawMessage
}

func newFakeSessions() *fakeSessions {
	return &fakeSessions{byToken: map[string]*fakeSess{}}
}

func (fs *fakeSessions) newTokenLocked() string {
	fs.n++
	return "tok-" + strconv.Itoa(fs.n)
}

// open starts the session of link, which sends on send.
func (fs *fakeSessions) open(link any, send func(string, uint64, json.RawMessage)) *fakeSess {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	s := &fakeSess{token: fs.newTokenLocked(), holder: link, send: send}
	fs.byToken[s.token] = s
	return s
}

// notify sends a notification through s.
func (fs *fakeSessions) notify(s *fakeSess, method string, params json.RawMessage) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if s == nil || s.ended {
		return
	}
	s.seq++
	s.ring = append(s.ring, fakeSessNote{s.seq, method, params})
	var seq uint64
	if s.numbered {
		seq = s.seq
	}
	s.send(method, seq, params)
}

// identify returns s's resume token when params declare resume.
func (fs *fakeSessions) identify(s *fakeSess, params json.RawMessage) string {
	p, err := api.Decode[api.IdentifyParams](params)
	if err != nil || p.Capabilities == nil || !p.Capabilities.Resume || s == nil {
		return ""
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	s.numbered = true
	return s.token
}

// serve answers channel.resume or channel.end on link, which last took own
// and sends on send. take records the session link holds after; a resumed
// one is taken before the reply, so a notification sent once the client
// saw the reply goes through it. Like the node, channel.end ends own only
// while link still holds it.
func (fs *fakeSessions) serve(own *fakeSess, link any, send func(string, uint64, json.RawMessage), method string, params json.RawMessage, reply func(json.RawMessage, *api.RPCError), take func(*fakeSess)) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if method == api.MethodChannelEnd {
		if own != nil && !own.ended && own.holder == link {
			fs.ends++
			own.ended = true
			delete(fs.byToken, own.token)
		}
		reply(json.RawMessage(`null`), nil)
		return
	}
	p, _ := api.Decode[api.ChannelResumeParams](params)
	fs.resumes = append(fs.resumes, p)
	s := fs.byToken[p.Token]
	if fs.refuse || s == nil || s == own || p.LastSeq > s.seq {
		reply(nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: "resume refused"})
		return
	}
	delete(fs.byToken, s.token)
	s.token = fs.newTokenLocked()
	fs.byToken[s.token] = s
	if own != nil {
		own.ended = true
		delete(fs.byToken, own.token)
	}
	s.holder, s.send = link, send
	take(s)
	b, _ := json.Marshal(api.ChannelResumeResult{Token: s.token})
	reply(b, nil)
	for _, e := range s.ring {
		if e.seq > p.LastSeq {
			send(e.method, e.seq, e.params)
		}
	}
}

func (fs *fakeSessions) resumeCalls() []api.ChannelResumeParams {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return slices.Clone(fs.resumes)
}

func (fs *fakeSessions) endCount() int {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return fs.ends
}

// sealNote seals a notification on ch, numbered when seq is set.
func sealNote(ch *api.Channel, method string, seq uint64, params json.RawMessage) []byte {
	var nf []byte
	if seq > 0 {
		nf, _ = ch.SealNotificationFrameSeq(api.EncodingJSON, method, seq, params)
	} else {
		nf, _ = ch.SealNotificationFrame(api.EncodingJSON, method, api.RouteHeader{}, params)
	}
	return nf
}

// deltasFor returns the from_index of each transcript.delta for subID in
// notes, in order.
func deltasFor(t *testing.T, notes []api.Notification, subID string) []int {
	t.Helper()
	var out []int
	for _, n := range notes {
		if n.Method != api.MethodTranscriptDelta {
			continue
		}
		var d api.TranscriptDelta
		if err := json.Unmarshal(n.Params, &d); err != nil {
			t.Fatalf("decode delta: %v", err)
		}
		if d.SubID == subID {
			out = append(out, d.FromIndex)
		}
	}
	return out
}

func upgradeToTCP(t *testing.T, s p2pSetup) {
	t.Helper()
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
}

// A switch moves the relay's session to the direct link: the node resumes
// it from the last notification delivered, the relay closes, and later
// notifications arrive on the direct link without seq gaps.
func TestSwitchResumesSession(t *testing.T) {
	s := connectP2P(t, true, nil)
	s.g.sealRelayNote(s.n, api.MethodTranscriptDelta, api.TranscriptDelta{SubID: "s1", FromIndex: 1})
	if got := deltasFor(t, drainEvents(s.c, 200*time.Millisecond), "s1"); !slices.Equal(got, []int{1}) {
		t.Fatalf("relay deltas = %v", got)
	}
	upgradeToTCP(t, s)
	r := s.n.fs.resumeCalls()
	// The snapshot and the delta.
	if len(r) != 1 || r[0].Token != "tok-1" || r[0].LastSeq != 2 {
		t.Fatalf("resumes = %+v, want tok-1 from 2", r)
	}
	s.d.notify(api.MethodTranscriptDelta, api.TranscriptDelta{SubID: "s1", FromIndex: 2})
	if got := deltasFor(t, drainEvents(s.c, 200*time.Millisecond), "s1"); !slices.Equal(got, []int{2}) {
		t.Fatalf("direct deltas = %v", got)
	}
	select {
	case got := <-s.g.relayClosed:
		if got != "c1" {
			t.Fatalf("relay.close for %q, want c1", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("relay not closed after the switch")
	}
}

// A switch that resumes the node's session announces nothing: the node stayed
// open, and the consumer's view of it carries on.
func TestResumedSwitchDoesNotAnnounce(t *testing.T) {
	s := connectP2P(t, true, nil)
	upgradeToTCP(t, s)
	if r := s.n.fs.resumeCalls(); len(r) != 1 {
		t.Fatalf("resumes = %+v, want 1", r)
	}
	s.d.notify(api.MethodTranscriptDelta, api.TranscriptDelta{SubID: "s1", FromIndex: 2})
	awaitNoAnnouncement(t, s.c, api.MethodTranscriptDelta)
}

// A call that outlasts the old 5 s settle deadline still finishes on the
// old link, which closes only once it has. server.upgrade is the call: its
// timeout is long, unlike the tests' short default.
func TestSwitchKeepsLongCall(t *testing.T) {
	s := connectP2P(t, true, func(n *fakeNode, _ *fakeDirect) {
		n.silent = map[string]bool{api.MethodServerUpgrade: true}
	})
	done := make(chan error, 1)
	go func() { done <- s.c.callNode("n1", api.MethodServerUpgrade, nil, nil) }()
	waitUntil(t, "slow call on the relay", func() bool { return len(s.g.silentIDs(s.n)) == 1 })
	upgradeToTCP(t, s)

	select {
	case got := <-s.g.relayClosed:
		t.Fatalf("relay %s closed with a call in flight", got)
	case <-time.After(6 * time.Second):
	}
	s.g.replyRelay(s.n, s.g.silentIDs(s.n)[0], json.RawMessage(`{}`))
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("slow call: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("slow call never returned")
	}
	select {
	case <-s.g.relayClosed:
	case <-time.After(5 * time.Second):
		t.Fatal("relay not closed once its call finished")
	}
}

// A subscribe issued while a switch waits for its resume reply is held, then
// sent on the new link; every delta the node sends meanwhile arrives once,
// in order.
func TestSwitchDuringSubscribeNoGap(t *testing.T) {
	hold := make(chan struct{})
	s := connectP2P(t, true, func(_ *fakeNode, d *fakeDirect) {
		d.resumeHold = hold
		d.replies = map[string]json.RawMessage{
			api.MethodTranscriptSubscribe: json.RawMessage(`{"sub_id":"s2","from_index":0,"entries":[]}`),
		}
	})
	stop := make(chan struct{})
	sent := make(chan int, 1)
	go func() {
		i := 0
		defer func() { sent <- i }()
		for {
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond):
			}
			i++
			s.g.sealRelayNote(s.n, api.MethodTranscriptDelta, api.TranscriptDelta{SubID: "s1", FromIndex: i})
		}
	}()
	var got []api.Notification
	collect := func(d time.Duration) { got = append(got, drainEvents(s.c, d)...) }

	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	waitUntil(t, "resume sent", func() bool { return s.d.callCount(api.MethodChannelResume) == 1 })
	subscribed := make(chan error, 1)
	sid := session.CompositeID("n1", "argus:%1")
	go func() {
		subscribed <- s.c.Call(api.MethodTranscriptSubscribe, api.TranscriptSubscribeParams{SubID: "s2", SessionID: sid}, nil)
	}()
	collect(200 * time.Millisecond)
	if n := s.d.callCount(api.MethodTranscriptSubscribe) + s.g.relayCalls(s.n, api.MethodTranscriptSubscribe); n != 0 {
		t.Fatalf("subscribe sent during the switch (%d)", n)
	}
	close(hold)
	if err := <-subscribed; err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	if s.d.callCount(api.MethodTranscriptSubscribe) != 1 {
		t.Fatal("held subscribe not sent on the new link")
	}
	if order := s.d.methods(); slices.Index(order, api.MethodChannelResume) > slices.Index(order, api.MethodTranscriptSubscribe) {
		t.Fatalf("direct methods = %v, want resume before subscribe", order)
	}
	collect(100 * time.Millisecond)
	close(stop)
	n := <-sent
	collect(300 * time.Millisecond)
	deltas := deltasFor(t, got, "s1")
	want := make([]int, n)
	for i := range want {
		want[i] = i + 1
	}
	if !slices.Equal(deltas, want) {
		t.Fatalf("deltas = %v, want 1..%d", deltas, n)
	}
}

// collectUntil gathers c's events until done reports true of them.
func collectUntil(t *testing.T, c *E2EClient, what string, done func([]api.Notification) bool) []api.Notification {
	t.Helper()
	var got []api.Notification
	deadline := time.After(10 * time.Second)
	for !done(got) {
		select {
		case n := <-c.Events():
			got = append(got, n)
		case <-deadline:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
	return got
}

// Notifications the old link delivers while the resume waits for its reply
// come again in the node's replay, which starts from the last_seq the resume
// sent; the client drops the repeats. A frame the retired link delivers late
// is dropped too.
func TestSwitchOldFramesLateDropped(t *testing.T) {
	hold := make(chan struct{})
	s := connectP2P(t, true, func(_ *fakeNode, d *fakeDirect) { d.resumeHold = hold })
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	waitUntil(t, "resume sent", func() bool { return s.d.callCount(api.MethodChannelResume) == 1 })
	for i := 1; i <= 3; i++ {
		s.g.sealRelayNote(s.n, api.MethodTranscriptDelta, api.TranscriptDelta{SubID: "s1", FromIndex: i})
	}
	var got []api.Notification
	got = append(got, collectUntil(t, s.c, "old link deltas", func(n []api.Notification) bool {
		return len(deltasFor(t, n, "s1")) == 3
	})...)
	close(hold)
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	if r := s.n.fs.resumeCalls(); len(r) != 1 || r[0].LastSeq >= s.n.sess.Load().seq {
		t.Fatalf("resumes = %+v: the replay does not overlap the old link's deltas", r)
	}
	s.g.sealRelayNote(s.n, api.MethodTranscriptDelta, api.TranscriptDelta{SubID: "s1", FromIndex: 4})
	got = append(got, collectUntil(t, s.c, "delta after the switch", func(n []api.Notification) bool {
		return slices.Contains(deltasFor(t, n, "s1"), 4)
	})...)
	if d := deltasFor(t, got, "s1"); !slices.Equal(d, []int{1, 2, 3, 4}) {
		t.Fatalf("deltas = %v, want 1..4 once each", d)
	}

	s.n.fs.mu.Lock()
	seq := s.n.sess.Load().seq
	s.n.fs.mu.Unlock()
	s.g.sendMu.Lock()
	ch := s.n.ch
	s.g.sendMu.Unlock()
	b, _ := json.Marshal(api.TranscriptDelta{SubID: "s1", FromIndex: 5})
	s.g.relaySender(ch)(api.MethodTranscriptDelta, seq+1, b)
	if got := deltasFor(t, drainEvents(s.c, 200*time.Millisecond), "s1"); len(got) != 0 {
		t.Fatalf("late relay frame delivered: %v", got)
	}
}

// Notifications on one session are delivered in seq order: a duplicate is
// dropped, and one past a gap or without a number once numbered is a gap.
func TestNodeSessionAccept(t *testing.T) {
	s := &nodeSession{}
	note := func(seq uint64) api.Notification { return api.Notification{Method: "x", Seq: seq} }
	for i, tc := range []struct {
		seq  uint64
		want noteVerdict
	}{{0, noteDeliver}, {0, noteDeliver}, {3, noteDeliver}, {3, noteDuplicate}, {2, noteDuplicate}, {5, noteGap}, {6, noteDeliver}} {
		if got := s.accept(note(tc.seq)); got != tc.want {
			t.Fatalf("#%d seq %d: accept = %v, want %v", i, tc.seq, got, tc.want)
		}
	}
	s.token = "t"
	if got := s.accept(note(0)); got != noteGap {
		t.Fatalf("unnumbered notification once numbered: accept = %v, want gap", got)
	}
	if s.lastSeq != 6 {
		t.Fatalf("lastSeq = %d, want 6", s.lastSeq)
	}
}

// A notification past a gap takes the node-loss path: attaches are reported
// detached, subscriptions dropped, and sessions go offline and come back
// from a fresh list. Later notifications are delivered.
func TestSeqGapTakesNodeLoss(t *testing.T) {
	s := connectP2P(t, true, subscribeNode(false))
	sid := session.CompositeID("n1", "argus:%1")
	if err := s.c.Call(api.MethodTranscriptSubscribe, api.TranscriptSubscribeParams{SubID: "s1", SessionID: sid}, nil); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	if err := s.c.Call(api.MethodTerminalOpen, api.TerminalOpenParams{TermID: "t1", SessionID: sid, Cols: 80, Rows: 24}, nil); err != nil {
		t.Fatalf("terminal.open: %v", err)
	}
	drainEvents(s.c, 100*time.Millisecond)
	s.n.fs.mu.Lock()
	seq := s.n.sess.Load().seq
	s.n.fs.mu.Unlock()
	s.g.sendMu.Lock()
	ch := s.n.ch
	s.g.sendMu.Unlock()
	send := s.g.relaySender(ch)
	b, _ := json.Marshal(api.TranscriptDelta{SubID: "s1", FromIndex: 9})
	send(api.MethodTranscriptDelta, seq+5, b)

	notes := drainEvents(s.c, 300*time.Millisecond)
	if got := deltasFor(t, notes, "s1"); len(got) != 0 {
		t.Fatalf("delta past the gap delivered: %v", got)
	}
	var exited bool
	for _, n := range notes {
		if n.Method == api.MethodTerminalExited {
			var p api.TerminalExited
			_ = json.Unmarshal(n.Params, &p)
			exited = exited || p.TermID == "t1" && p.Reason == api.TermExitedDetached
		}
	}
	if !exited {
		t.Error("no detached terminal.exited after the gap")
	}
	var states []bool
	for _, ev := range sessionEvents(t, notes) {
		if ev.Session.ID == sid {
			states = append(states, ev.Session.Offline)
		}
	}
	if !slices.Equal(states, []bool{true, false}) {
		t.Fatalf("session offline states = %v, want [true false]", states)
	}
	s.c.mu.Lock()
	terms, subs := len(s.c.terms), len(s.c.subs)+len(s.c.subOpens)
	s.c.mu.Unlock()
	if terms != 0 || subs != 0 {
		t.Fatalf("%d attaches and %d subscriptions kept", terms, subs)
	}
	b, _ = json.Marshal(api.TranscriptDelta{SubID: "s9", FromIndex: 1})
	send(api.MethodTranscriptDelta, seq+6, b)
	if got := deltasFor(t, drainEvents(s.c, 200*time.Millisecond), "s9"); !slices.Equal(got, []int{1}) {
		t.Fatalf("deltas after the gap = %v", got)
	}
}

// Keystrokes typed throughout a switch all reach the node, in order and
// numbered in order: those before the resume reply on the old link, the rest
// on the new.
func TestSwitchInputNotLost(t *testing.T) {
	hold := make(chan struct{})
	var mu sync.Mutex
	var relayInputs []string
	var seqs []uint64
	s := connectP2P(t, true, func(n *fakeNode, d *fakeDirect) {
		d.resumeHold = hold
		inner := n.handle
		n.handle = func(method string, params json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote) {
			if method == api.MethodTerminalInput {
				p, _ := api.Decode[api.TerminalInputParams](params)
				mu.Lock()
				relayInputs = append(relayInputs, string(p.Data))
				seqs = append(seqs, p.InputSeq)
				mu.Unlock()
			}
			return inner(method, params)
		}
	})
	sid := session.CompositeID("n1", "argus:%1")
	if err := s.c.Call(api.MethodTerminalOpen, api.TerminalOpenParams{TermID: "t1", SessionID: sid, Cols: 80, Rows: 24}, nil); err != nil {
		t.Fatalf("terminal.open: %v", err)
	}
	stop := make(chan struct{})
	typed := make(chan int, 1)
	go func() {
		i := 0
		defer func() { typed <- i }()
		for {
			select {
			case <-stop:
				return
			default:
			}
			if err := s.c.Call(api.MethodTerminalInput, api.TerminalInputParams{TermID: "t1", Data: []byte(strconv.Itoa(i))}, nil); err != nil {
				t.Errorf("terminal.input %d: %v", i, err)
				return
			}
			i++
			time.Sleep(2 * time.Millisecond)
		}
	}()
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	waitUntil(t, "resume sent", func() bool { return s.d.callCount(api.MethodChannelResume) == 1 })
	time.Sleep(100 * time.Millisecond)
	close(hold)
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	time.Sleep(100 * time.Millisecond)
	close(stop)
	n := <-typed

	mu.Lock()
	all := slices.Clone(relayInputs)
	seqs = slices.Clone(seqs)
	mu.Unlock()
	if len(all) == 0 {
		t.Fatal("no input reached the relay during the switch")
	}
	direct := 0
	for _, raw := range s.d.paramsOf(api.MethodTerminalInput) {
		p, _ := api.Decode[api.TerminalInputParams](raw)
		all = append(all, string(p.Data))
		seqs = append(seqs, p.InputSeq)
		direct++
	}
	if direct == 0 {
		t.Fatal("no input reached the direct link after the switch")
	}
	if len(all) != n {
		t.Fatalf("node got %d inputs, want %d", len(all), n)
	}
	for i, d := range all {
		if d != strconv.Itoa(i) {
			t.Fatalf("inputs out of order at %d: %v", i, all)
		}
		if seqs[i] != uint64(i+1) {
			t.Fatalf("input_seq at %d = %d, want %d: %v", i, seqs[i], i+1, seqs)
		}
	}
}

// A refused resume takes the node-loss path: attaches are reported detached,
// subscriptions dropped, and sessions go offline and come back from the new
// link's list, which reopens the open transcript.
func TestResumeFailTakesNodeLoss(t *testing.T) {
	s := connectP2P(t, true, subscribeNode(false))
	s.n.fs.refuse = true
	sid := session.CompositeID("n1", "argus:%1")
	if err := s.c.Call(api.MethodTranscriptSubscribe, api.TranscriptSubscribeParams{SubID: "s1", SessionID: sid}, nil); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	if err := s.c.Call(api.MethodTerminalOpen, api.TerminalOpenParams{TermID: "t1", SessionID: sid, Cols: 80, Rows: 24}, nil); err != nil {
		t.Fatalf("terminal.open: %v", err)
	}
	drainEvents(s.c, 100*time.Millisecond)
	upgradeToTCP(t, s)

	notes := drainEvents(s.c, 300*time.Millisecond)
	var exited bool
	for _, n := range notes {
		if n.Method == api.MethodTerminalExited {
			var p api.TerminalExited
			_ = json.Unmarshal(n.Params, &p)
			exited = exited || p.TermID == "t1" && p.Reason == api.TermExitedDetached
		}
	}
	if !exited {
		t.Error("no detached terminal.exited after the refused resume")
	}
	var states []bool
	for _, ev := range sessionEvents(t, notes) {
		if ev.Session.ID == sid {
			states = append(states, ev.Session.Offline)
		}
	}
	if !slices.Equal(states, []bool{true, false}) {
		t.Fatalf("session offline states = %v, want [true false]", states)
	}
	s.c.mu.Lock()
	terms, subs := len(s.c.terms), len(s.c.subs)+len(s.c.subOpens)
	s.c.mu.Unlock()
	if terms != 0 || subs != 0 {
		t.Fatalf("%d attaches and %d subscriptions kept", terms, subs)
	}
	waitUntil(t, "old session ended", func() bool { return s.n.fs.endCount() == 1 })
	// The new link's own session carries on.
	s.d.notify(api.MethodTranscriptDelta, api.TranscriptDelta{SubID: "s9", FromIndex: 1})
	if got := deltasFor(t, drainEvents(s.c, 200*time.Millisecond), "s9"); !slices.Equal(got, []int{1}) {
		t.Fatalf("deltas on the new session = %v", got)
	}
}

// A relay open that fails after a direct link died is retried, and the
// session resumes on the relay that opens: the node is not lost.
func TestFallbackRelayRetries(t *testing.T) {
	s := connectP2P(t, true, nil)
	sid := session.CompositeID("n1", "argus:%1")
	if err := s.c.Call(api.MethodTerminalOpen, api.TerminalOpenParams{TermID: "t1", SessionID: sid, Cols: 80, Rows: 24}, nil); err != nil {
		t.Fatalf("terminal.open: %v", err)
	}
	upgradeToTCP(t, s)
	s.g.mu.Lock()
	s.g.relayOpenErr = func(count int) error {
		if count == 2 {
			return fmt.Errorf("relay busy")
		}
		return nil
	}
	s.g.mu.Unlock()
	drainEvents(s.c, 100*time.Millisecond)

	s.d.refuse.Store(true)
	s.d.killAll()
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1"}) // the failed relay
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "gateway"})
	if n := s.g.relayOpenCount(); n != 3 {
		t.Fatalf("relay.open count = %d, want 3", n)
	}
	for _, n := range drainEvents(s.c, 200*time.Millisecond) {
		if n.Method == api.MethodTerminalExited {
			t.Fatalf("attach lost in the fallback: %s", n.Params)
		}
	}
	if len(s.n.fs.resumeCalls()) != 2 {
		t.Fatalf("resumes = %+v, want the upgrade's and the fallback's", s.n.fs.resumeCalls())
	}
	if err := s.c.Call(api.MethodTerminalInput, api.TerminalInputParams{TermID: "t1", Data: []byte("x")}, nil); err != nil {
		t.Fatalf("terminal.input after the fallback: %v", err)
	}
}

// Retries toward a better link back off from the base to a 10 minute cap,
// and a restart begins at the base again.
func TestUpgradeBackoffCapsAt10m(t *testing.T) {
	b := backoff.New(time.Minute, 10*time.Minute)
	var got []time.Duration
	for range 7 {
		got = append(got, b.Next())
	}
	want := []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 10 * time.Minute, 10 * time.Minute, 10 * time.Minute}
	if !slices.Equal(got, want) {
		t.Fatalf("waits = %v, want %v", got, want)
	}
	b.Restart()
	if d := b.Next(); d != time.Minute {
		t.Fatalf("wait after restart = %v, want 1m", d)
	}
}

// Close ends the client's session on each node link, and does not wait long
// for a node that never answers.
func TestShutdownEndsSessions(t *testing.T) {
	s := connectP2P(t, true, nil)
	upgradeToTCP(t, s)
	if err := s.c.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if n := s.d.callCount(api.MethodChannelEnd); n != 1 {
		t.Fatalf("channel.end on the direct link = %d, want 1", n)
	}
	if n := s.n.fs.endCount(); n != 1 {
		t.Fatalf("sessions ended = %d, want 1", n)
	}

	mute := connectP2P(t, true, func(n *fakeNode, _ *fakeDirect) {
		n.silent = map[string]bool{api.MethodChannelEnd: true}
	})
	start := time.Now()
	if err := mute.c.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if d := time.Since(start); d > sessionEndTimeout+500*time.Millisecond {
		t.Fatalf("close took %v with a silent node", d)
	}
	if n := mute.g.relayCalls(mute.n, api.MethodChannelEnd); n != 1 {
		t.Fatalf("channel.end on the relay = %d, want 1", n)
	}
}

// While the relay retries for a dead direct link, the node has no link: the
// loss is reported once the first relay attempt fails, NodeVias leaves the
// node out, and the relay that opens is reported as gateway.
func TestFallbackRetryReportsNoLink(t *testing.T) {
	s := connectP2P(t, true, nil)
	upgradeToTCP(t, s)
	release := make(chan struct{})
	s.g.mu.Lock()
	s.g.relayOpenErr = func(count int) error {
		if count == 2 {
			return fmt.Errorf("relay busy")
		}
		if count == 3 {
			<-release
		}
		return nil
	}
	s.g.mu.Unlock()

	s.d.refuse.Store(true)
	s.d.killAll()
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1"})
	waitUntil(t, "second relay attempt", func() bool { return s.g.relayOpenCount() == 3 })
	if via, ok := s.c.NodeVias()["n1"]; ok {
		t.Fatalf("NodeVias reports %q while the relay retries", via)
	}
	close(release)
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "gateway"})
	if via := s.c.NodeVias()["n1"]; via != "gateway" {
		t.Fatalf("NodeVias = %q after the relay opened, want gateway", via)
	}
}

// Losing a node releases its switch in progress: once the node is back, a
// subscribe does not wait for the old switch's resume.
func TestNodeLossReleasesSwitch(t *testing.T) {
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold) })
	s := connectP2P(t, true, func(n *fakeNode, d *fakeDirect) {
		subscribeNode(false)(n, d)
		d.resumeHold = hold
	})
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	waitUntil(t, "resume sent", func() bool { return s.d.callCount(api.MethodChannelResume) == 1 })
	s.c.SetP2POptions(P2POptions{}) // the reopened node stays on the relay
	s.g.emitNodeEvent(api.NodeEventOffline, s.n)
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1"})
	s.g.emitNodeEvent(api.NodeEventOnline, s.n)
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "gateway"})

	done := make(chan error, 1)
	sid := session.CompositeID("n1", "argus:%1")
	go func() {
		done <- s.c.Call(api.MethodTranscriptSubscribe, api.TranscriptSubscribeParams{SubID: "s1", SessionID: sid}, nil)
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("subscribe: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("subscribe waits for the lost node's switch")
	}
}

// A switch whose node is lost while it waits for an open in flight does not
// resume on the new link: the new link closes without moving the session.
func TestSwitchReleasedByLossDoesNotResume(t *testing.T) {
	s := connectP2P(t, true, func(n *fakeNode, _ *fakeDirect) {
		n.silent = map[string]bool{api.MethodTerminalOpen: true}
	})
	sid := session.CompositeID("n1", "argus:%1")
	opened := make(chan error, 1)
	go func() {
		opened <- s.c.Call(api.MethodTerminalOpen, api.TerminalOpenParams{TermID: "t1", SessionID: sid, Cols: 80, Rows: 24}, nil)
	}()
	waitUntil(t, "open on the relay", func() bool { return len(s.g.silentIDs(s.n)) == 1 })
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	waitUntil(t, "switch waiting for the open", func() bool {
		s.c.mu.Lock()
		defer s.c.mu.Unlock()
		return s.c.switchLocked("n1") != nil
	})
	s.g.emitNodeEvent(api.NodeEventOffline, s.n)
	if err := <-opened; err == nil {
		t.Fatal("open succeeded on a lost node")
	}
	waitUntil(t, "new link closed", func() bool {
		s.c.mu.Lock()
		defer s.c.mu.Unlock()
		return len(s.c.byChanID) == 0
	})
	time.Sleep(100 * time.Millisecond)
	if n := s.d.callCount(api.MethodChannelResume); n != 0 {
		t.Fatalf("channel.resume sent %d times after the node was lost", n)
	}
}

// After a seq gap the node still holds the handles the client dropped: they
// are ended on the link, an open in flight once it replies, so the node
// stops streaming for them.
func TestSeqGapFreesHandles(t *testing.T) {
	s := connectP2P(t, true, func(n *fakeNode, d *fakeDirect) {
		subscribeNode(false)(n, d)
		n.silent = map[string]bool{api.MethodTerminalOpen: true}
	})
	sid := session.CompositeID("n1", "argus:%1")
	if err := s.c.Call(api.MethodTranscriptSubscribe, api.TranscriptSubscribeParams{SubID: "s1", SessionID: sid}, nil); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	opened := make(chan error, 1)
	go func() {
		opened <- s.c.Call(api.MethodTerminalOpen, api.TerminalOpenParams{TermID: "t1", SessionID: sid, Cols: 80, Rows: 24}, nil)
	}()
	waitUntil(t, "open on the relay", func() bool { return len(s.g.silentIDs(s.n)) == 1 })
	drainEvents(s.c, 100*time.Millisecond)
	s.n.fs.mu.Lock()
	seq := s.n.sess.Load().seq
	s.n.fs.mu.Unlock()
	s.g.sendMu.Lock()
	ch := s.n.ch
	s.g.sendMu.Unlock()
	b, _ := json.Marshal(api.TranscriptDelta{SubID: "s1", FromIndex: 9})
	s.g.relaySender(ch)(api.MethodTranscriptDelta, seq+5, b)

	waitUntil(t, "unsubscribe sent", func() bool { return s.g.relayCalls(s.n, api.MethodTranscriptUnsubscribe) == 1 })
	if n := s.g.relayCalls(s.n, api.MethodTerminalClose); n != 0 {
		t.Fatalf("terminal.close sent %d times before the open replied", n)
	}
	s.g.replyRelay(s.n, s.g.silentIDs(s.n)[0], json.RawMessage(`{}`))
	if err := <-opened; err == nil {
		t.Fatal("open dropped by the gap succeeded")
	}
	waitUntil(t, "terminal.close sent", func() bool { return s.g.relayCalls(s.n, api.MethodTerminalClose) == 1 })
}

// After a refused resume the opens a switch held go out once the switch
// settles, not after the new link's sessions.list replies; the notifications
// the new link held still come first.
func TestRefusedResumeReleasesOpensAtSettle(t *testing.T) {
	hold := make(chan struct{})
	s := connectP2P(t, true, func(n *fakeNode, d *fakeDirect) {
		n.fs.refuse = true
		d.listHold = hold
		d.replies = map[string]json.RawMessage{
			api.MethodTranscriptSubscribe: json.RawMessage(`{"sub_id":"s2","from_index":0,"entries":[]}`),
		}
	})
	upgradeToTCP(t, s)
	waitUntil(t, "sessions.list on the new link", func() bool { return s.d.callCount(api.MethodSessionsList) == 1 })
	s.d.notify(api.MethodTranscriptDelta, api.TranscriptDelta{SubID: "s9", FromIndex: 1})
	done := make(chan error, 1)
	sid := session.CompositeID("n1", "argus:%1")
	go func() {
		done <- s.c.Call(api.MethodTranscriptSubscribe, api.TranscriptSubscribeParams{SubID: "s2", SessionID: sid}, nil)
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("subscribe: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("subscribe held until sessions.list replied")
	}
	if got := deltasFor(t, drainEvents(s.c, 100*time.Millisecond), "s9"); len(got) != 0 {
		t.Fatalf("held delta delivered before the reconcile: %v", got)
	}
	close(hold)
	if got := deltasFor(t, drainEvents(s.c, 300*time.Millisecond), "s9"); !slices.Equal(got, []int{1}) {
		t.Fatalf("deltas after the reconcile = %v", got)
	}
}

// A new link that fails before the resume reply leaves the session's place
// unknown: the node may have moved it off the relay. The node is lost and
// opened again on a fresh relay channel, and the old one closes.
func TestResumeLostReopensNode(t *testing.T) {
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold) })
	s := connectP2P(t, true, func(_ *fakeNode, d *fakeDirect) { d.resumeHold = hold })
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	waitUntil(t, "resume sent", func() bool { return s.d.callCount(api.MethodChannelResume) == 1 })
	s.c.SetP2POptions(P2POptions{}) // the reopened node stays on the relay
	s.d.refuse.Store(true)
	s.d.killAll()

	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1"})
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "gateway"})
	select {
	case got := <-s.g.relayClosed:
		if got != "c1" {
			t.Fatalf("relay.close for %q, want c1", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("old relay channel not closed")
	}
	if n := s.g.relayOpenCount(); n != 2 {
		t.Fatalf("relay.open count = %d, want 2", n)
	}
	var list []session.Session
	if err := s.c.Call(api.MethodSessionsList, nil, &list); err != nil || len(list) != 1 {
		t.Fatalf("sessions.list on the reopened relay = %+v, %v", list, err)
	}
}

// Terminal output streaming fast across a switch arrives whole: no byte lost,
// repeated or reordered between the relay, the replay and the new link.
func TestSwitchTerminalOutputWhole(t *testing.T) {
	hold := make(chan struct{})
	s := connectP2P(t, true, func(_ *fakeNode, d *fakeDirect) { d.resumeHold = hold })
	sid := session.CompositeID("n1", "argus:%1")
	if err := s.c.Call(api.MethodTerminalOpen, api.TerminalOpenParams{TermID: "t1", SessionID: sid, Cols: 80, Rows: 24}, nil); err != nil {
		t.Fatalf("terminal.open: %v", err)
	}
	drainEvents(s.c, 100*time.Millisecond)
	var want strings.Builder
	got := make(chan string, 1)
	go func() {
		var all strings.Builder
		defer func() { got <- all.String() }()
		quiet := time.NewTimer(2 * time.Second)
		for {
			select {
			case n := <-s.c.Events():
				var p api.TerminalOutput
				if n.Method == api.MethodTerminalOutput && json.Unmarshal(n.Params, &p) == nil && p.TermID == "t1" {
					all.Write(p.Data)
				}
				quiet.Reset(500 * time.Millisecond)
			case <-quiet.C:
				return
			}
		}
	}()
	stream := func(d time.Duration) {
		for end := time.Now().Add(d); time.Now().Before(end); {
			chunk := strconv.Itoa(want.Len()) + ","
			want.WriteString(chunk)
			s.g.sealRelayNote(s.n, api.MethodTerminalOutput, api.TerminalOutput{TermID: "t1", Data: []byte(chunk)})
			time.Sleep(time.Millisecond)
		}
	}
	streamUntil := func(what string, cond func() bool) {
		for deadline := time.Now().Add(10 * time.Second); !cond(); stream(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
		}
	}
	stream(50 * time.Millisecond)
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	streamUntil("resume sent", func() bool { return s.d.callCount(api.MethodChannelResume) == 1 })
	stream(100 * time.Millisecond)
	close(hold)
	streamUntil("switch to tcp", func() bool { return s.c.NodeVias()["n1"] == "tcp" })
	stream(100 * time.Millisecond)
	if out := <-got; out != want.String() {
		t.Fatalf("output = %q, want %q", out, want.String())
	}
}

// An open held by a switch fails at once when the node is lost before it is
// sent, and is sent on no link.
func TestHeldOpenFailsOnNodeLoss(t *testing.T) {
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold) })
	s := connectP2P(t, true, func(n *fakeNode, d *fakeDirect) {
		subscribeNode(false)(n, d)
		d.resumeHold = hold
	})
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	waitUntil(t, "resume sent", func() bool { return s.d.callCount(api.MethodChannelResume) == 1 })
	s.c.SetP2POptions(P2POptions{})
	done := make(chan error, 1)
	sid := session.CompositeID("n1", "argus:%1")
	go func() {
		done <- s.c.Call(api.MethodTranscriptSubscribe, api.TranscriptSubscribeParams{SubID: "s1", SessionID: sid}, nil)
	}()
	time.Sleep(100 * time.Millisecond)
	select {
	case err := <-done:
		t.Fatalf("subscribe returned during the switch: %v", err)
	default:
	}
	s.g.emitNodeEvent(api.NodeEventOffline, s.n)
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("subscribe succeeded on a lost node")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("held subscribe did not fail when the node was lost")
	}
	if n := s.d.callCount(api.MethodTranscriptSubscribe) + s.g.relayCalls(s.n, api.MethodTranscriptSubscribe); n != 0 {
		t.Fatalf("subscribe sent %d times", n)
	}
	s.c.mu.Lock()
	subs := len(s.c.subs) + len(s.c.subOpens)
	s.c.mu.Unlock()
	if subs != 0 {
		t.Fatalf("%d subscriptions kept", subs)
	}
}

// reopenHeld takes n1 offline and back online with its relay.open held at
// gate, and returns once the reopen is in flight.
func reopenHeld(t *testing.T, s p2pSetup, gate chan struct{}, fail error) {
	t.Helper()
	s.g.emitNodeEvent(api.NodeEventOffline, s.n)
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1"})
	s.g.mu.Lock()
	s.g.relayOpenHook = func(count int) {
		if count == 2 {
			<-gate
		}
	}
	if fail != nil {
		s.g.relayOpenErr = func(count int) error {
			if count == 2 {
				return fail
			}
			return nil
		}
	}
	s.g.mu.Unlock()
	s.g.emitNodeEvent(api.NodeEventOnline, s.n)
	waitUntil(t, "reopen in flight", func() bool {
		s.c.mu.Lock()
		defer s.c.mu.Unlock()
		_, opening := s.c.opening["n1"]
		return opening
	})
}

// A call to a node still opening, as right after it reconnects to the
// gateway, waits for the open and then goes out.
func TestCallWaitsForOpeningNode(t *testing.T) {
	s := connectP2P(t, true, nil)
	gate := make(chan struct{})
	reopenHeld(t, s, gate, nil)
	done := make(chan error, 1)
	go func() {
		var list []session.Session
		done <- s.c.callNode("n1", api.MethodSessionsList, nil, &list)
	}()
	select {
	case err := <-done:
		t.Fatalf("call returned while the node was opening: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(gate)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("call after the open: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("call did not go out once the node opened")
	}
}

// A call waiting for a node's open fails as soon as the open does.
func TestCallToOpeningNodeFailsWithOpen(t *testing.T) {
	s := connectP2P(t, true, nil)
	gate := make(chan struct{})
	reopenHeld(t, s, gate, fmt.Errorf("relay busy"))
	done := make(chan error, 1)
	go func() { done <- s.c.callNode("n1", api.MethodSessionsList, nil, nil) }()
	time.Sleep(50 * time.Millisecond)
	close(gate)
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("call succeeded though the open failed")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("call did not fail with the open")
	}
}

// A call waiting for a node's open fails when the client closes.
func TestCallToOpeningNodeFailsOnClose(t *testing.T) {
	s := connectP2P(t, true, nil)
	gate := make(chan struct{})
	t.Cleanup(func() { close(gate) })
	reopenHeld(t, s, gate, nil)
	done := make(chan error, 1)
	go func() { done <- s.c.callNode("n1", api.MethodSessionsList, nil, nil) }()
	time.Sleep(50 * time.Millisecond)
	go s.c.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("call succeeded on a closed client")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("call did not fail when the client closed")
	}
}

// gapRelay has n1 send a relay notification past a seq gap: the node's
// session moves on by five, four of which the client never gets.
func gapRelay(t *testing.T, s p2pSetup) {
	t.Helper()
	s.n.fs.mu.Lock()
	defer s.n.fs.mu.Unlock()
	sess := s.n.sess.Load()
	sess.seq += 5
	b, _ := json.Marshal(api.TranscriptDelta{SubID: "s1", FromIndex: 9})
	sess.ring = append(sess.ring, fakeSessNote{sess.seq, api.MethodTranscriptDelta, b})
	sess.send(api.MethodTranscriptDelta, sess.seq, b)
}

// After a seq gap the node's sessions are listed again only once the
// dropped handles are freed: a resubscribe under the same id, prompted by
// the list, must not be ended by a late unsubscribe.
func TestSeqGapListsAfterFrees(t *testing.T) {
	s := connectP2P(t, true, subscribeNode(false))
	sid := session.CompositeID("n1", "argus:%1")
	if err := s.c.Call(api.MethodTranscriptSubscribe, api.TranscriptSubscribeParams{SubID: "s1", SessionID: sid}, nil); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	drainEvents(s.c, 100*time.Millisecond)
	lists := s.g.relayCalls(s.n, api.MethodSessionsList)
	s.g.mu.Lock()
	s.n.silent = map[string]bool{api.MethodTranscriptUnsubscribe: true}
	s.g.mu.Unlock()
	gapRelay(t, s)

	waitUntil(t, "unsubscribe sent", func() bool { return len(s.g.silentIDs(s.n)) == 1 })
	time.Sleep(200 * time.Millisecond)
	if n := s.g.relayCalls(s.n, api.MethodSessionsList); n != lists {
		t.Fatalf("sessions.list sent before the unsubscribe replied (%d)", n-lists)
	}
	s.g.replyRelay(s.n, s.g.silentIDs(s.n)[0], json.RawMessage(`null`))
	waitUntil(t, "sessions listed", func() bool { return s.g.relayCalls(s.n, api.MethodSessionsList) == lists+1 })
}

// A subscribe in flight at a seq gap is freed once, when it replies.
func TestSeqGapFreesInFlightSubscribeOnce(t *testing.T) {
	s := connectP2P(t, true, func(n *fakeNode, d *fakeDirect) {
		subscribeNode(false)(n, d)
		n.silent = map[string]bool{api.MethodTranscriptSubscribe: true}
	})
	sid := session.CompositeID("n1", "argus:%1")
	subscribed := make(chan error, 1)
	go func() {
		subscribed <- s.c.Call(api.MethodTranscriptSubscribe, api.TranscriptSubscribeParams{SubID: "s1", SessionID: sid}, nil)
	}()
	waitUntil(t, "subscribe on the relay", func() bool { return len(s.g.silentIDs(s.n)) == 1 })
	drainEvents(s.c, 100*time.Millisecond)
	gapRelay(t, s)
	time.Sleep(200 * time.Millisecond)
	if n := s.g.relayCalls(s.n, api.MethodTranscriptUnsubscribe); n != 0 {
		t.Fatalf("unsubscribe sent %d times before the subscribe replied", n)
	}
	s.g.replyRelay(s.n, s.g.silentIDs(s.n)[0], json.RawMessage(`{"sub_id":"s1","from_index":0,"entries":[]}`))
	if err := <-subscribed; err == nil {
		t.Fatal("subscribe dropped by the gap succeeded")
	}
	waitUntil(t, "unsubscribe sent", func() bool { return s.g.relayCalls(s.n, api.MethodTranscriptUnsubscribe) == 1 })
	time.Sleep(200 * time.Millisecond)
	if n := s.g.relayCalls(s.n, api.MethodTranscriptUnsubscribe); n != 1 {
		t.Fatalf("unsubscribe sent %d times, want 1", n)
	}
}

// A call to a node still opening goes out once its channel is registered,
// without waiting for the node's identify reply.
func TestCallToOpeningNodeWaitsOnlyForChannel(t *testing.T) {
	s := connectP2P(t, true, nil)
	s.g.mu.Lock()
	s.n.silent = map[string]bool{api.MethodNodeIdentify: true}
	s.g.mu.Unlock()
	gate := make(chan struct{})
	reopenHeld(t, s, gate, nil)
	done := make(chan error, 1)
	go func() {
		var list []session.Session
		done <- s.c.callNode("n1", api.MethodSessionsList, nil, &list)
	}()
	time.Sleep(50 * time.Millisecond)
	close(gate)
	waitUntil(t, "identify on the relay", func() bool { return len(s.g.silentIDs(s.n)) == 1 })
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("call during identify: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("call waited for the identify reply")
	}
}

// A session event the node sends while a seq gap's frees are in flight waits
// for the sessions list: delivered at once, it would bring the session back
// and prompt a resubscribe under a freed id ahead of its unsubscribe.
func TestSeqGapHoldsNotesUntilListed(t *testing.T) {
	s := connectP2P(t, true, subscribeNode(false))
	sid := session.CompositeID("n1", "argus:%1")
	if err := s.c.Call(api.MethodTranscriptSubscribe, api.TranscriptSubscribeParams{SubID: "s1", SessionID: sid}, nil); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	drainEvents(s.c, 100*time.Millisecond)
	s.g.mu.Lock()
	s.n.silent = map[string]bool{api.MethodTranscriptUnsubscribe: true}
	s.g.mu.Unlock()
	s.n.fs.mu.Lock()
	seq := s.n.sess.Load().seq
	s.n.fs.mu.Unlock()
	gapRelay(t, s)
	waitUntil(t, "unsubscribe sent", func() bool { return len(s.g.silentIDs(s.n)) == 1 })
	drainEvents(s.c, 100*time.Millisecond)

	s.g.sendMu.Lock()
	ch := s.n.ch
	s.g.sendMu.Unlock()
	b, _ := json.Marshal(registry.Event{Type: registry.EventUpdated, Session: session.Session{ID: "argus:%1", Agent: "claude"}})
	s.g.relaySender(ch)(api.MethodSessionEvent, seq+6, b)
	for _, ev := range sessionEvents(t, drainEvents(s.c, 200*time.Millisecond)) {
		if !ev.Session.Offline {
			t.Fatalf("session %s back online while its unsubscribe is in flight", ev.Session.ID)
		}
	}
	s.g.replyRelay(s.n, s.g.silentIDs(s.n)[0], json.RawMessage(`null`))
	online := false
	for _, ev := range sessionEvents(t, drainEvents(s.c, 500*time.Millisecond)) {
		online = online || ev.Session.ID == sid && !ev.Session.Offline
	}
	if !online {
		t.Fatal("session not back online after the list")
	}
}

// onlineEvent is a session.event bringing n1's argus:%1 online.
var onlineEvent = registry.Event{Type: registry.EventUpdated, Session: session.Session{ID: "argus:%1", Agent: "claude"}}

// assertNotOnline fails when notes bring sid online.
func assertNotOnline(t *testing.T, notes []api.Notification, sid, why string) {
	t.Helper()
	for _, ev := range sessionEvents(t, notes) {
		if ev.Session.ID == sid && !ev.Session.Offline {
			t.Fatalf("session %s back online %s", sid, why)
		}
	}
}

// awaitOnline waits for a session.event bringing sid online.
func awaitOnline(t *testing.T, c *E2EClient, sid string) {
	t.Helper()
	collectUntil(t, c, sid+" online", func(notes []api.Notification) bool {
		for _, ev := range sessionEvents(t, notes) {
			if ev.Session.ID == sid && !ev.Session.Offline {
				return true
			}
		}
		return false
	})
}

// gapWithFreeInFlight subscribes s1 on n1, then has the relay skip seqs
// while the unsubscribe that follows goes unanswered.
func gapWithFreeInFlight(t *testing.T, s p2pSetup) string {
	t.Helper()
	sid := session.CompositeID("n1", "argus:%1")
	if err := s.c.Call(api.MethodTranscriptSubscribe, api.TranscriptSubscribeParams{SubID: "s1", SessionID: sid}, nil); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	drainEvents(s.c, 100*time.Millisecond)
	s.g.mu.Lock()
	s.n.silent = map[string]bool{api.MethodTranscriptUnsubscribe: true}
	s.g.mu.Unlock()
	gapRelay(t, s)
	waitUntil(t, "unsubscribe sent", func() bool { return len(s.g.silentIDs(s.n)) == 1 })
	drainEvents(s.c, 100*time.Millisecond)
	return sid
}

// A switch that starts while a seq gap's frees are in flight waits for
// them: the resumed session's events on the new link must not bring the
// sessions back before the frees reply.
func TestSwitchWaitsForSeqGap(t *testing.T) {
	s := connectP2P(t, true, subscribeNode(false))
	sid := gapWithFreeInFlight(t, s)
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	waitUntil(t, "direct dialed", func() bool { return s.d.dialCount() >= 1 })
	time.Sleep(300 * time.Millisecond)
	if n := s.d.callCount(api.MethodChannelResume); n != 0 {
		t.Fatalf("channel.resume sent %d times while the gap's unsubscribe is in flight", n)
	}
	s.d.notify(api.MethodSessionEvent, onlineEvent)
	assertNotOnline(t, drainEvents(s.c, 300*time.Millisecond), sid, "while its unsubscribe is in flight")
	s.g.replyRelay(s.n, s.g.silentIDs(s.n)[0], json.RawMessage(`null`))
	awaitOnline(t, s.c, sid)
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
}

// A seq gap during a switch keeps the new link holding past a resume, and
// the sessions are listed on the new link once the frees reply.
func TestSeqGapDuringSwitchHoldsNewLink(t *testing.T) {
	hold := make(chan struct{})
	s := connectP2P(t, true, func(n *fakeNode, d *fakeDirect) {
		subscribeNode(false)(n, d)
		d.resumeHold = hold
	})
	sid := session.CompositeID("n1", "argus:%1")
	if err := s.c.Call(api.MethodTranscriptSubscribe, api.TranscriptSubscribeParams{SubID: "s1", SessionID: sid}, nil); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	s.g.mu.Lock()
	s.n.silent = map[string]bool{api.MethodTranscriptUnsubscribe: true}
	s.g.mu.Unlock()
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	waitUntil(t, "resume sent", func() bool { return s.d.callCount(api.MethodChannelResume) == 1 })
	gapRelay(t, s)
	waitUntil(t, "unsubscribe sent", func() bool { return len(s.g.silentIDs(s.n)) == 1 })
	drainEvents(s.c, 100*time.Millisecond)
	relayLists, directLists := s.g.relayCalls(s.n, api.MethodSessionsList), s.d.callCount(api.MethodSessionsList)
	close(hold)
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	s.d.notify(api.MethodSessionEvent, onlineEvent)
	assertNotOnline(t, drainEvents(s.c, 300*time.Millisecond), sid, "on the new link while its unsubscribe is in flight")
	s.g.replyRelay(s.n, s.g.silentIDs(s.n)[0], json.RawMessage(`null`))
	waitUntil(t, "sessions listed on the new link", func() bool { return s.d.callCount(api.MethodSessionsList) == directLists+1 })
	awaitOnline(t, s.c, sid)
	if n := s.g.relayCalls(s.n, api.MethodSessionsList); n != relayLists {
		t.Fatalf("sessions listed on the retired relay (%d)", n-relayLists)
	}
}

// A node lost while a seq gap's frees are in flight does not bring back
// the sessions its held notifications reported.
func TestSeqGapLostNodeDropsHeld(t *testing.T) {
	s := connectP2P(t, true, subscribeNode(false))
	sid := gapWithFreeInFlight(t, s)
	s.g.sealRelayNote(s.n, api.MethodSessionEvent, onlineEvent)
	time.Sleep(100 * time.Millisecond)
	s.c.loseNode("n1", false)
	assertNotOnline(t, drainEvents(s.c, 500*time.Millisecond), sid, "after the node was lost")
	s.c.mu.Lock()
	got, ok := s.c.nodeSessions["n1"]["argus:%1"]
	s.c.mu.Unlock()
	if ok && !got.Offline {
		t.Fatal("lost node's session tracked online")
	}
}

// A second seq gap while the first one's list is in flight keeps the
// notifications held until the second gap's frees reply and its list does.
func TestSecondSeqGapKeepsHold(t *testing.T) {
	s := connectP2P(t, true, subscribeNode(false))
	sid := gapWithFreeInFlight(t, s)
	s.g.mu.Lock()
	s.n.silent[api.MethodSessionsList] = true
	s.g.mu.Unlock()
	if err := s.c.Call(api.MethodTranscriptSubscribe, api.TranscriptSubscribeParams{SubID: "s2", SessionID: sid}, nil); err != nil {
		t.Fatalf("subscribe s2: %v", err)
	}
	s.g.replyRelay(s.n, s.g.silentIDs(s.n)[0], json.RawMessage(`null`))
	waitUntil(t, "first list sent", func() bool { return len(s.g.silentIDs(s.n)) == 2 })
	gapRelay(t, s)
	waitUntil(t, "second unsubscribe sent", func() bool { return len(s.g.silentIDs(s.n)) == 3 })
	list, _ := json.Marshal([]session.Session{{ID: "argus:%1", Agent: "claude"}})
	s.g.replyRelay(s.n, s.g.silentIDs(s.n)[1], list)
	time.Sleep(100 * time.Millisecond)
	assertNotOnline(t, drainEvents(s.c, 100*time.Millisecond), sid, "from the first gap's list")
	s.g.sealRelayNote(s.n, api.MethodSessionEvent, onlineEvent)
	assertNotOnline(t, drainEvents(s.c, 300*time.Millisecond), sid, "while the second gap's unsubscribe is in flight")
	s.g.replyRelay(s.n, s.g.silentIDs(s.n)[2], json.RawMessage(`null`))
	waitUntil(t, "second list sent", func() bool { return len(s.g.silentIDs(s.n)) == 4 })
	s.g.replyRelay(s.n, s.g.silentIDs(s.n)[3], list)
	awaitOnline(t, s.c, sid)
}

// A link holding more than it may is a lost session: the node is opened
// again.
func TestSeqGapHoldOverflowReopensNode(t *testing.T) {
	s := connectP2P(t, true, subscribeNode(false))
	s.c.hooks.maxHeldBytes = 1 << 10
	gapWithFreeInFlight(t, s)
	for i := range 20 {
		s.g.sealRelayNote(s.n, api.MethodTranscriptDelta, api.TranscriptDelta{SubID: strings.Repeat("s", 100), FromIndex: i})
	}
	select {
	case got := <-s.g.relayClosed:
		if got != "c1" {
			t.Fatalf("relay.close for %q, want c1", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("relay not closed when its hold overflowed")
	}
	waitUntil(t, "node reopened", func() bool { return s.g.relayOpenCount() == 2 })
}

// A standby link holding more than it may before its switch settles is
// dropped, and the switch with it.
func TestStandbyHoldOverflowDropsLink(t *testing.T) {
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold) })
	s := connectP2P(t, true, func(_ *fakeNode, d *fakeDirect) { d.resumeHold = hold })
	s.c.hooks.maxHeldBytes = 1 << 10
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	waitUntil(t, "resume sent", func() bool { return s.d.callCount(api.MethodChannelResume) == 1 })
	for i := range 20 {
		s.d.notify(api.MethodTranscriptDelta, api.TranscriptDelta{SubID: strings.Repeat("s", 100), FromIndex: i})
	}
	// Well before the resume call would time out.
	deadline := time.Now().Add(callTimeout / 3)
	for s.g.relayOpenCount() < 2 {
		if time.Now().After(deadline) {
			t.Fatal("node not reopened when the standby link's hold overflowed")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A seq gap's list waits for a switch in progress to settle, and goes on
// the link it settles on: a list on the old link would let it drop session
// events next holds that are newer than the list.
func TestSeqGapListsAfterSwitchSettles(t *testing.T) {
	hold := make(chan struct{})
	s := connectP2P(t, true, func(n *fakeNode, d *fakeDirect) {
		subscribeNode(false)(n, d)
		d.resumeHold = hold
	})
	sid := session.CompositeID("n1", "argus:%1")
	if err := s.c.Call(api.MethodTranscriptSubscribe, api.TranscriptSubscribeParams{SubID: "s1", SessionID: sid}, nil); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	s.g.mu.Lock()
	s.n.silent = map[string]bool{api.MethodTranscriptUnsubscribe: true}
	s.g.mu.Unlock()
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	waitUntil(t, "resume sent", func() bool { return s.d.callCount(api.MethodChannelResume) == 1 })
	gapRelay(t, s)
	waitUntil(t, "unsubscribe sent", func() bool { return len(s.g.silentIDs(s.n)) == 1 })
	relayLists, directLists := s.g.relayCalls(s.n, api.MethodSessionsList), s.d.callCount(api.MethodSessionsList)
	s.g.replyRelay(s.n, s.g.silentIDs(s.n)[0], json.RawMessage(`null`))
	time.Sleep(300 * time.Millisecond)
	if n := s.g.relayCalls(s.n, api.MethodSessionsList); n != relayLists {
		t.Fatalf("sessions listed on the old link while the switch was in progress (%d)", n-relayLists)
	}
	close(hold)
	waitUntil(t, "sessions listed on the new link", func() bool { return s.d.callCount(api.MethodSessionsList) == directLists+1 })
	awaitOnline(t, s.c, sid)
}

// A list reply does not bring back the sessions of a node lost meanwhile.
func TestReconcileSkipsLostNode(t *testing.T) {
	s := connectP2P(t, true, nil)
	s.c.mu.Lock()
	nc := s.c.linkLocked("n1")
	s.c.mu.Unlock()
	s.c.loseNode("n1", true)
	drainEvents(s.c, 100*time.Millisecond)
	s.c.reconcileSessions(nc, []session.Session{{ID: "argus:%1", Agent: "claude"}})
	if evs := sessionEvents(t, drainEvents(s.c, 200*time.Millisecond)); len(evs) != 0 {
		t.Fatalf("list on a lost node's link emitted %+v", evs)
	}
	s.c.mu.Lock()
	n := len(s.c.nodeSessions["n1"])
	s.c.mu.Unlock()
	if n != 0 {
		t.Fatalf("lost node's sessions mirrored again (%d)", n)
	}
}

// Losing a node ends its seq gap: a switch on the node's next link does not
// wait for it.
func TestLostNodeEndsGap(t *testing.T) {
	s := connectP2P(t, true, subscribeNode(false))
	gapWithFreeInFlight(t, s)
	s.c.loseNode("n1", false)
	s.c.mu.Lock()
	g := s.c.gapLocked("n1")
	s.c.mu.Unlock()
	if g != nil {
		t.Fatal("lost node's seq gap still recovering")
	}
}

// A live session event on a lost node's link is dropped.
func TestLostLinkSessionEventDropped(t *testing.T) {
	s := connectP2P(t, true, nil)
	s.c.mu.Lock()
	nc := s.c.linkLocked("n1")
	s.c.mu.Unlock()
	s.c.loseNode("n1", true)
	drainEvents(s.c, 100*time.Millisecond)
	_, seq := nc.sess.Load().resumeState()
	b, _ := json.Marshal(onlineEvent)
	s.c.deliverNote(nc, api.Notification{Method: api.MethodSessionEvent, Params: b, Seq: seq + 1})
	if evs := sessionEvents(t, drainEvents(s.c, 200*time.Millisecond)); len(evs) != 0 {
		t.Fatalf("lost link's session event delivered: %+v", evs)
	}
}

// A refused resume's list ends only the new link's hold from the settle: a
// seq gap on the new link before the list starts its own hold, which only
// its own list ends.
func TestRefusedListKeepsLaterGapHold(t *testing.T) {
	s := connectP2P(t, true, func(_ *fakeNode, d *fakeDirect) {
		d.listHolds = []chan struct{}{make(chan struct{}), make(chan struct{})}
	})
	s.n.fs.refuse = true
	gapList, freshList := s.d.listHolds[0], s.d.listHolds[1]
	// The hook runs off the test goroutine: it reports through t.Errorf.
	hook := func(string) {
		st := s.d.lastConn()
		s.d.fs.mu.Lock()
		sess := st.sess.Load()
		sess.seq += 5
		b, _ := json.Marshal(api.TranscriptDelta{SubID: "s8", FromIndex: 1})
		sess.ring = append(sess.ring, fakeSessNote{sess.seq, api.MethodTranscriptDelta, b})
		sess.send(api.MethodTranscriptDelta, sess.seq, b)
		s.d.fs.mu.Unlock()
		for deadline := time.Now().Add(5 * time.Second); s.d.callCount(api.MethodSessionsList) != 1; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Errorf("timed out waiting for the gap's list")
				return
			}
		}
		s.d.notify(api.MethodTranscriptDelta, api.TranscriptDelta{SubID: "s9", FromIndex: 1})
		time.Sleep(100 * time.Millisecond)
	}
	s.c.hooks.beforeListFresh = hook
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	waitUntil(t, "refused resume listed", func() bool { return s.d.callCount(api.MethodSessionsList) == 2 })
	close(freshList)
	if got := deltasFor(t, drainEvents(s.c, 300*time.Millisecond), "s9"); len(got) != 0 {
		t.Fatalf("gap's held delta released by the refused resume's list: %v", got)
	}
	close(gapList)
	collectUntil(t, s.c, "held delta", func(notes []api.Notification) bool { return len(deltasFor(t, notes, "s9")) == 1 })
}

// holdOverflowedHeld delays hold overflows until the returned func is
// called.
func holdOverflowedHeld(t *testing.T, c *E2EClient) func() {
	release, _ := holdOverflowedEntered(t, c)
	return release
}

// holdOverflowedEntered is holdOverflowedHeld that also reports each
// overflow handler reaching the gate.
func holdOverflowedEntered(t *testing.T, c *E2EClient) (func(), <-chan struct{}) {
	gate := make(chan struct{})
	entered := make(chan struct{}, 8)
	hook := func() {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-gate
	}
	c.hooks.beforeHoldOverflowed = hook
	release := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	return release, entered
}

// awaitEntered waits for an overflow handler to reach the gate.
func awaitEntered(t *testing.T, entered <-chan struct{}) {
	t.Helper()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for the hold to overflow")
	}
}

// awaitHoldEnded waits until s's relay link no longer holds: a session.event
// the relay sends then is delivered, where a hold that overflowed drops it.
func awaitHoldEnded(t *testing.T, s p2pSetup) {
	t.Helper()
	sid := session.CompositeID("n1", "argus:%9")
	ev := registry.Event{Type: registry.EventUpdated, Session: session.Session{ID: "argus:%9", Agent: "claude"}}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		s.g.sealRelayNote(s.n, api.MethodSessionEvent, ev)
		for _, e := range sessionEvents(t, drainEvents(s.c, 50*time.Millisecond)) {
			if e.Session.ID == sid && !e.Session.Offline {
				return
			}
		}
	}
	t.Fatal("timed out waiting for the hold to end")
}

// A standby link's overflow that a resumed settle dropped before it was
// handled does not reopen the node: the switch goes through.
func TestResumedSettleClearsStandbyOverflow(t *testing.T) {
	hold := make(chan struct{})
	s := connectP2P(t, true, func(_ *fakeNode, d *fakeDirect) { d.resumeHold = hold })
	s.c.hooks.maxHeldBytes = 1 << 10
	release, entered := holdOverflowedEntered(t, s.c)
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	waitUntil(t, "resume sent", func() bool { return s.d.callCount(api.MethodChannelResume) == 1 })
	for i := range 20 {
		s.d.notify(api.MethodTranscriptDelta, api.TranscriptDelta{SubID: strings.Repeat("s", 100), FromIndex: i})
	}
	awaitEntered(t, entered)
	close(hold)
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	release()
	time.Sleep(300 * time.Millisecond)
	if n := s.g.relayOpenCount(); n != 1 {
		t.Fatalf("node reopened (%d relay opens)", n)
	}
}

// A standby link's overflow of its own session's notes that a refused
// settle installed before it was handled does not reopen the node: the
// settle's sessions.list covers what was dropped.
func TestRefusedSettleClearsStandbyOverflow(t *testing.T) {
	hold := make(chan struct{})
	s := connectP2P(t, true, func(n *fakeNode, d *fakeDirect) {
		n.fs.refuse = true
		d.resumeHold = hold
	})
	s.c.hooks.maxHeldBytes = 1 << 10
	release, entered := holdOverflowedEntered(t, s.c)
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	waitUntil(t, "resume sent", func() bool { return s.d.callCount(api.MethodChannelResume) == 1 })
	for range 20 {
		s.d.notify(api.MethodSessionEvent, registry.Event{Type: registry.EventUpdated, Session: session.Session{ID: "argus:%1", Agent: strings.Repeat("c", 100)}})
	}
	awaitEntered(t, entered)
	lists := s.d.callCount(api.MethodSessionsList)
	close(hold)
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	waitUntil(t, "sessions listed", func() bool { return s.d.callCount(api.MethodSessionsList) == lists+1 })
	release()
	time.Sleep(300 * time.Millisecond)
	if n, d := s.g.relayOpenCount(), s.d.dialCount(); n != 1 || d != 1 {
		t.Fatalf("node reopened (%d relay opens, %d direct dials)", n, d)
	}
}

// A link holding for a seq gap during a switch that overflows is a lost
// session even once a resume moved the session on: the node is reopened.
func TestGapHoldOverflowAcrossResumeReopensNode(t *testing.T) {
	hold := make(chan struct{})
	s := connectP2P(t, true, func(n *fakeNode, d *fakeDirect) {
		subscribeNode(false)(n, d)
		d.resumeHold = hold
	})
	s.c.hooks.maxHeldBytes = 1 << 10
	release := holdOverflowedHeld(t, s.c)
	sid := session.CompositeID("n1", "argus:%1")
	if err := s.c.Call(api.MethodTranscriptSubscribe, api.TranscriptSubscribeParams{SubID: "s1", SessionID: sid}, nil); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	s.g.mu.Lock()
	s.n.silent = map[string]bool{api.MethodTranscriptUnsubscribe: true}
	s.g.mu.Unlock()
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	waitUntil(t, "resume sent", func() bool { return s.d.callCount(api.MethodChannelResume) == 1 })
	gapRelay(t, s)
	waitUntil(t, "unsubscribe sent", func() bool { return len(s.g.silentIDs(s.n)) == 1 })
	for i := range 20 {
		s.g.sealRelayNote(s.n, api.MethodTranscriptDelta, api.TranscriptDelta{SubID: strings.Repeat("s", 100), FromIndex: i})
	}
	time.Sleep(100 * time.Millisecond)
	close(hold)
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	release()
	waitUntil(t, "node reopened", func() bool { return s.g.relayOpenCount() == 2 })
}

// A hold overflow is handled even when the gap's list released the hold
// before the handler ran: only a settle cancels it.
func TestOverflowAfterListStillReopens(t *testing.T) {
	s := connectP2P(t, true, subscribeNode(false))
	s.c.hooks.maxHeldBytes = 1 << 10
	release, entered := holdOverflowedEntered(t, s.c)
	gapWithFreeInFlight(t, s)
	lists := s.g.relayCalls(s.n, api.MethodSessionsList)
	for i := range 20 {
		s.g.sealRelayNote(s.n, api.MethodTranscriptDelta, api.TranscriptDelta{SubID: strings.Repeat("s", 100), FromIndex: i})
	}
	awaitEntered(t, entered)
	s.g.replyRelay(s.n, s.g.silentIDs(s.n)[0], json.RawMessage(`null`))
	waitUntil(t, "sessions listed", func() bool { return s.g.relayCalls(s.n, api.MethodSessionsList) == lists+1 })
	awaitHoldEnded(t, s)
	release()
	waitUntil(t, "node reopened", func() bool { return s.g.relayOpenCount() == 2 })
}

// A hold overflow decided on the node's link still reopens the node when a
// resume moved the session to a new link before the loss.
func TestOverflowLossFollowsResumedSession(t *testing.T) {
	gate := make(chan struct{})
	decided := make(chan struct{}, 1)
	hook := func() {
		decided <- struct{}{}
		<-gate
	}
	releaseLoss := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(releaseLoss)
	hold := make(chan struct{})
	s := connectP2P(t, true, func(n *fakeNode, d *fakeDirect) {
		subscribeNode(false)(n, d)
		d.resumeHold = hold
	})
	s.c.hooks.beforeOverflowLoss = hook
	s.c.hooks.maxHeldBytes = 1 << 10
	sid := session.CompositeID("n1", "argus:%1")
	if err := s.c.Call(api.MethodTranscriptSubscribe, api.TranscriptSubscribeParams{SubID: "s1", SessionID: sid}, nil); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	s.g.mu.Lock()
	s.n.silent = map[string]bool{api.MethodTranscriptUnsubscribe: true}
	s.g.mu.Unlock()
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	waitUntil(t, "resume sent", func() bool { return s.d.callCount(api.MethodChannelResume) == 1 })
	gapRelay(t, s)
	waitUntil(t, "unsubscribe sent", func() bool { return len(s.g.silentIDs(s.n)) == 1 })
	for i := range 20 {
		s.g.sealRelayNote(s.n, api.MethodTranscriptDelta, api.TranscriptDelta{SubID: strings.Repeat("s", 100), FromIndex: i})
	}
	select {
	case <-decided:
	case <-time.After(5 * time.Second):
		t.Fatal("overflow not handled")
	}
	close(hold)
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	releaseLoss()
	waitUntil(t, "node reopened", func() bool { return s.g.relayOpenCount() == 2 })
}

// The hold cap counts each note, not only its params: many small notes
// overflow it too.
func TestHoldCapCountsNotes(t *testing.T) {
	s := connectP2P(t, true, subscribeNode(false))
	s.c.hooks.maxHeldBytes = 1 << 10
	gapWithFreeInFlight(t, s)
	for range 100 {
		s.g.sealRelayNote(s.n, api.MethodTasksChanged, struct{}{})
	}
	waitUntil(t, "node reopened", func() bool { return s.g.relayOpenCount() == 2 })
}

// A subscribe in flight at a seq gap is freed when it replies, and the
// sessions are listed only once that free has replied too.
func TestSeqGapListsAfterInFlightFree(t *testing.T) {
	s := connectP2P(t, true, func(n *fakeNode, d *fakeDirect) {
		subscribeNode(false)(n, d)
		n.silent = map[string]bool{api.MethodTranscriptSubscribe: true, api.MethodTranscriptUnsubscribe: true}
	})
	sid := session.CompositeID("n1", "argus:%1")
	subscribed := make(chan error, 1)
	go func() {
		subscribed <- s.c.Call(api.MethodTranscriptSubscribe, api.TranscriptSubscribeParams{SubID: "s1", SessionID: sid}, nil)
	}()
	waitUntil(t, "subscribe on the relay", func() bool { return len(s.g.silentIDs(s.n)) == 1 })
	drainEvents(s.c, 100*time.Millisecond)
	lists := s.g.relayCalls(s.n, api.MethodSessionsList)
	gapRelay(t, s)
	time.Sleep(100 * time.Millisecond)
	s.g.replyRelay(s.n, s.g.silentIDs(s.n)[0], json.RawMessage(`{"sub_id":"s1","from_index":0,"entries":[]}`))
	<-subscribed
	waitUntil(t, "unsubscribe sent", func() bool { return len(s.g.silentIDs(s.n)) == 2 })
	time.Sleep(200 * time.Millisecond)
	if n := s.g.relayCalls(s.n, api.MethodSessionsList); n != lists {
		t.Fatalf("sessions.list sent before the in-flight free replied (%d)", n-lists)
	}
	s.g.replyRelay(s.n, s.g.silentIDs(s.n)[1], json.RawMessage(`null`))
	waitUntil(t, "sessions listed", func() bool { return s.g.relayCalls(s.n, api.MethodSessionsList) == lists+1 })
}

// node.identify is the first frame on a node's channel, even for a call
// that waited for the node to open.
func TestIdentifyPrecedesWaitingCall(t *testing.T) {
	s := connectP2P(t, true, nil)
	// A slow step between the channel's registration and its identify.
	hook := func(string) { time.Sleep(100 * time.Millisecond) }
	s.c.hooks.beforeOpenIdentify = hook
	gate := make(chan struct{})
	reopenHeld(t, s, gate, nil)
	s.g.mu.Lock()
	from := len(s.n.methods)
	s.g.mu.Unlock()
	done := make(chan error, 1)
	go func() { done <- s.c.callNode("n1", api.MethodSessionsList, nil, nil) }()
	time.Sleep(50 * time.Millisecond)
	close(gate)
	if err := <-done; err != nil {
		t.Fatalf("call: %v", err)
	}
	s.g.mu.Lock()
	got := slices.Clone(s.n.methods[from:])
	s.g.mu.Unlock()
	if len(got) == 0 || got[0] != api.MethodNodeIdentify {
		t.Fatalf("relay requests after the reopen = %v, want node.identify first", got)
	}
}

// A call waiting for a node's identify past the call timeout fails rather
// than go out before the identify.
func TestIdentifyDeadlineKeepsOrder(t *testing.T) {
	s := connectP2P(t, true, nil)
	s.c.hooks.openWait = 300 * time.Millisecond
	hook := func(string) { time.Sleep(500 * time.Millisecond) }
	s.c.hooks.beforeOpenIdentify = hook
	gate := make(chan struct{})
	reopenHeld(t, s, gate, nil)
	s.g.mu.Lock()
	from := len(s.n.methods)
	s.g.mu.Unlock()
	done := make(chan error, 1)
	go func() { done <- s.c.callNode("n1", api.MethodSessionsList, nil, nil) }()
	time.Sleep(50 * time.Millisecond)
	close(gate)
	err := <-done
	waitUntil(t, "identify sent", func() bool {
		s.g.mu.Lock()
		defer s.g.mu.Unlock()
		return len(s.n.methods) > from
	})
	s.g.mu.Lock()
	got := slices.Clone(s.n.methods[from:])
	s.g.mu.Unlock()
	if got[0] != api.MethodNodeIdentify {
		t.Fatalf("relay requests after the reopen = %v (call err %v), want node.identify first", got, err)
	}
}

// awaitListsStale waits for a drop signal telling the consumer that lists
// may be stale, and returns the events up to it.
func awaitListsStale(t *testing.T, c *E2EClient) []api.Notification {
	t.Helper()
	return collectUntil(t, c, "lists-stale signal", func(notes []api.Notification) bool {
		if len(notes) == 0 {
			return false
		}
		n := notes[len(notes)-1]
		var d api.EventsDropped
		return n.Method == api.MethodEventsDropped && n.Decode(&d) == nil && d.State
	})
}

// A seq gap loses list changes (projects, terminals, messages) that no
// reconcile covers: once the sessions are listed again the consumer is told
// that its lists may be stale.
func TestSeqGapSignalsListsStale(t *testing.T) {
	s := connectP2P(t, true, subscribeNode(false))
	sid := session.CompositeID("n1", "argus:%1")
	gapRelay(t, s)
	notes := awaitListsStale(t, s.c)
	var online bool
	for _, ev := range sessionEvents(t, notes) {
		online = online || ev.Session.ID == sid && !ev.Session.Offline
	}
	if !online {
		t.Fatal("lists-stale signal before the sessions were listed again")
	}
}

// A refused resume loses the old session's list changes past last_seq.
func TestRefusedResumeSignalsListsStale(t *testing.T) {
	s := connectP2P(t, true, subscribeNode(false))
	s.n.fs.refuse = true
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	awaitListsStale(t, s.c)
}

// inputSeqs wraps handle to record the input_seq of every input it gets, by
// target.
func inputSeqs(handle *func(string, json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote)) func() map[string][]uint64 {
	var mu sync.Mutex
	got := map[string][]uint64{}
	inner := *handle
	*handle = func(method string, params json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote) {
		var p struct {
			TermID    string `json:"term_id"`
			SessionID string `json:"session_id"`
			InputSeq  uint64 `json:"input_seq"`
		}
		if api.InputMethods[method] && json.Unmarshal(params, &p) == nil {
			mu.Lock()
			got[p.TermID+p.SessionID] = append(got[p.TermID+p.SessionID], p.InputSeq)
			mu.Unlock()
		}
		return inner(method, params)
	}
	return func() map[string][]uint64 {
		mu.Lock()
		defer mu.Unlock()
		return maps.Clone(got)
	}
}

// Input to a node that resumes carries input_seq, counted per terminal and
// per session, with sessions.input and sessions.key sharing a count.
func TestInputNumberedPerTarget(t *testing.T) {
	var seqs func() map[string][]uint64
	s := connectP2P(t, true, func(n *fakeNode, _ *fakeDirect) { seqs = inputSeqs(&n.handle) })
	sid := session.CompositeID("n1", "argus:%1")
	for _, id := range []string{"t1", "t2"} {
		if err := s.c.Call(api.MethodTerminalOpen, api.TerminalOpenParams{TermID: id, SessionID: sid, Cols: 80, Rows: 24}, nil); err != nil {
			t.Fatalf("terminal.open: %v", err)
		}
	}
	calls := []struct {
		method string
		params any
	}{
		{api.MethodTerminalInput, api.TerminalInputParams{TermID: "t1", Data: []byte("a")}},
		{api.MethodTerminalInput, map[string]any{"term_id": "t2", "data": "Yg=="}},
		{api.MethodSessionInput, map[string]any{"session_id": sid, "text": "x"}},
		{api.MethodTerminalInput, api.TerminalInputParams{TermID: "t1", Data: []byte("c")}},
		{api.MethodSessionKey, map[string]any{"session_id": sid, "keys": []string{"Enter"}}},
	}
	for _, c := range calls {
		if err := s.c.Call(c.method, c.params, nil); err != nil {
			t.Fatalf("%s: %v", c.method, err)
		}
	}
	want := map[string][]uint64{"t1": {1, 2}, "t2": {1}, "argus:%1": {1, 2}}
	if got := seqs(); !maps.EqualFunc(got, want, slices.Equal) {
		t.Fatalf("input_seq by target = %v, want %v", got, want)
	}
}

// Input to a node that does not resume carries no input_seq.
func TestInputUnnumberedWithoutResume(t *testing.T) {
	f, clientConn := newFakeGatewayNode(t, "n1")
	defer f.peer.Close()
	f.handle = func(string, json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote) {
		return json.RawMessage(`null`), nil, nil
	}
	seqs := inputSeqs(&f.handle)
	c, _ := NewE2EClient(clientConn)
	defer c.Close()
	if err := c.Connect(); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if err := c.Call(api.MethodTerminalOpen, map[string]any{"session_id": session.CompositeID("n1", "s"), "term_id": "t1"}, nil); err != nil {
		t.Fatalf("terminal.open: %v", err)
	}
	for range 2 {
		if err := c.Call(api.MethodTerminalInput, api.TerminalInputParams{TermID: "t1", Data: []byte("a")}, nil); err != nil {
			t.Fatalf("terminal.input: %v", err)
		}
	}
	if got := seqs()["t1"]; !slices.Equal(got, []uint64{0, 0}) {
		t.Fatalf("input_seq = %v, want none", got)
	}
}

// A terminal.close to a node that does not resume carries no last_input_seq.
func TestCloseUnnumberedWithoutResume(t *testing.T) {
	f, clientConn := newFakeGatewayNode(t, "n1")
	defer f.peer.Close()
	closes := make(chan json.RawMessage, 1)
	f.handle = func(method string, params json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote) {
		if method == api.MethodTerminalClose {
			closes <- params
		}
		return json.RawMessage(`null`), nil, nil
	}
	c, _ := NewE2EClient(clientConn)
	defer c.Close()
	if err := c.Connect(); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if err := c.Call(api.MethodTerminalOpen, map[string]any{"session_id": session.CompositeID("n1", "s"), "term_id": "t1"}, nil); err != nil {
		t.Fatalf("terminal.open: %v", err)
	}
	if err := c.Call(api.MethodTerminalInput, api.TerminalInputParams{TermID: "t1", Data: []byte("a")}, nil); err != nil {
		t.Fatalf("terminal.input: %v", err)
	}
	if err := c.Call(api.MethodTerminalClose, map[string]any{"term_id": "t1"}, nil); err != nil {
		t.Fatalf("terminal.close: %v", err)
	}
	if raw := <-closes; strings.Contains(string(raw), "last_input_seq") {
		t.Fatalf("close = %s, want no last_input_seq", raw)
	}
}

// After a switch, input goes on the new link at once, numbered after the
// input still in flight on the old link, which the node orders by input_seq.
func TestSwitchInputDoesNotWait(t *testing.T) {
	s := connectP2P(t, true, nil)
	sid := session.CompositeID("n1", "argus:%1")
	if err := s.c.Call(api.MethodTerminalOpen, api.TerminalOpenParams{TermID: "t1", SessionID: sid, Cols: 80, Rows: 24}, nil); err != nil {
		t.Fatalf("terminal.open: %v", err)
	}
	s.g.mu.Lock()
	s.n.silent = map[string]bool{api.MethodTerminalInput: true}
	s.g.mu.Unlock()
	first := make(chan error, 1)
	go func() { first <- termInput(s, "a") }()
	waitUntil(t, "input sent on the relay", func() bool { return len(s.g.silentIDs(s.n)) == 1 })
	upgradeToTCP(t, s)
	if err := termInput(s, "b"); err != nil {
		t.Fatalf("input on the new link: %v", err)
	}
	raw := s.d.paramsOf(api.MethodTerminalInput)
	if len(raw) != 1 {
		t.Fatalf("new link got %d inputs, want 1", len(raw))
	}
	var p api.TerminalInputParams
	if err := json.Unmarshal(raw[0], &p); err != nil || p.InputSeq != 2 {
		t.Fatalf("new link input = %s, want input_seq 2", raw[0])
	}
	s.g.replyRelay(s.n, s.g.silentIDs(s.n)[0], json.RawMessage(`null`))
	if err := <-first; err != nil {
		t.Fatalf("input on the relay: %v", err)
	}
}

// CallAsync input is numbered like Call input and returns before its reply,
// so after a switch the new link's input is numbered after the input still
// in flight on the old link.
func TestCallAsyncInputNumberedAcrossSwitch(t *testing.T) {
	s := connectP2P(t, true, nil)
	sid := session.CompositeID("n1", "argus:%1")
	if err := s.c.Call(api.MethodTerminalOpen, api.TerminalOpenParams{TermID: "t1", SessionID: sid, Cols: 80, Rows: 24}, nil); err != nil {
		t.Fatalf("terminal.open: %v", err)
	}
	s.g.mu.Lock()
	s.n.silent = map[string]bool{api.MethodTerminalInput: true}
	s.g.mu.Unlock()
	for _, data := range []string{"a", "b"} {
		if err := s.c.CallAsync(api.MethodTerminalInput, api.TerminalInputParams{TermID: "t1", Data: []byte(data)}); err != nil {
			t.Fatalf("CallAsync %s: %v", data, err)
		}
	}
	waitUntil(t, "inputs sent on the relay", func() bool { return len(s.g.silentIDs(s.n)) == 2 })
	upgradeToTCP(t, s)
	if err := s.c.CallAsync(api.MethodTerminalInput, api.TerminalInputParams{TermID: "t1", Data: []byte("c")}); err != nil {
		t.Fatalf("CallAsync c: %v", err)
	}
	waitUntil(t, "input sent on the new link", func() bool { return len(s.d.paramsOf(api.MethodTerminalInput)) == 1 })
	var p api.TerminalInputParams
	if raw := s.d.paramsOf(api.MethodTerminalInput)[0]; json.Unmarshal(raw, &p) != nil || p.InputSeq != 3 {
		t.Fatalf("new link input = %s, want input_seq 3", raw)
	}
	for _, id := range s.g.silentIDs(s.n) {
		s.g.replyRelay(s.n, id, json.RawMessage(`null`))
	}
}

// After a switch, a terminal.close carries the input_seq of the last input
// sent for the terminal, which the old link still carries, so the node
// closes the terminal only once that input has finished.
func TestSwitchCloseCarriesLastInputSeq(t *testing.T) {
	s := connectP2P(t, true, nil)
	sid := session.CompositeID("n1", "argus:%1")
	for _, id := range []string{"t1", "t2"} {
		if err := s.c.Call(api.MethodTerminalOpen, api.TerminalOpenParams{TermID: id, SessionID: sid, Cols: 80, Rows: 24}, nil); err != nil {
			t.Fatalf("terminal.open: %v", err)
		}
	}
	s.g.mu.Lock()
	s.n.silent = map[string]bool{api.MethodTerminalInput: true}
	s.g.mu.Unlock()
	for _, data := range []string{"a", "b"} {
		if err := s.c.CallAsync(api.MethodTerminalInput, api.TerminalInputParams{TermID: "t1", Data: []byte(data)}); err != nil {
			t.Fatalf("CallAsync %s: %v", data, err)
		}
	}
	waitUntil(t, "inputs sent on the relay", func() bool { return len(s.g.silentIDs(s.n)) == 2 })
	upgradeToTCP(t, s)
	for _, id := range []string{"t1", "t2"} {
		if err := s.c.CallAsync(api.MethodTerminalClose, map[string]any{"term_id": id}); err != nil {
			t.Fatalf("CallAsync close %s: %v", id, err)
		}
	}
	waitUntil(t, "closes sent on the new link", func() bool { return len(s.d.paramsOf(api.MethodTerminalClose)) == 2 })
	want := map[string]uint64{"t1": 2, "t2": 0}
	for _, raw := range s.d.paramsOf(api.MethodTerminalClose) {
		var p api.TerminalCloseParams
		if err := json.Unmarshal(raw, &p); err != nil || p.LastInputSeq != want[p.TermID] {
			t.Fatalf("close = %s, want last_input_seq %d", raw, want[p.TermID])
		}
	}
	for _, id := range s.g.silentIDs(s.n) {
		s.g.replyRelay(s.n, id, json.RawMessage(`null`))
	}
}

// refusedWithInputInFlight leaves a sessions.key ("a") unanswered on the
// relay, then switches to tcp with the resume refused. It returns a's
// result and a channel that gets a value each time an input call starts
// waiting for the old session's input.
func refusedWithInputInFlight(t *testing.T, s p2pSetup) (<-chan error, <-chan struct{}) {
	t.Helper()
	s.g.mu.Lock()
	s.n.silent = map[string]bool{api.MethodSessionKey: true}
	s.n.fs.refuse = true
	s.g.mu.Unlock()
	first := make(chan error, 1)
	go func() { first <- sessionKey(s, "a") }()
	waitUntil(t, "input sent on the relay", func() bool { return len(s.g.silentIDs(s.n)) == 1 })
	waiting := make(chan struct{}, 8)
	s.c.hooks.beforePriorInputWait = func(string) { waiting <- struct{}{} }
	upgradeToTCP(t, s)
	awaitListsStale(t, s.c)
	return first, waiting
}

func sessionKey(s p2pSetup, key string) error {
	return s.c.Call(api.MethodSessionKey, map[string]any{"session_id": session.CompositeID("n1", "argus:%1"), "keys": []string{key}}, nil)
}

// After a refused resume, the new session's input waits until the old
// link's input in flight has replied: input_seq cannot order the two
// sessions.
func TestRefusedResumeInputWaitsForOldInput(t *testing.T) {
	s := connectP2P(t, true, nil)
	first, waiting := refusedWithInputInFlight(t, s)
	second := make(chan error, 1)
	go func() { second <- sessionKey(s, "b") }()
	<-waiting
	select {
	case err := <-second:
		t.Fatalf("input went before the old session's input replied (err %v)", err)
	default:
	}
	if n := s.d.callCount(api.MethodSessionKey); n != 0 {
		t.Fatalf("new link got %d inputs before the old input replied", n)
	}
	s.g.replyRelay(s.n, s.g.silentIDs(s.n)[0], json.RawMessage(`null`))
	if err := <-first; err != nil {
		t.Fatalf("input on the old link: %v", err)
	}
	if err := <-second; err != nil {
		t.Fatalf("input on the new link: %v", err)
	}
	// The wait is over for the session: later input goes at once.
	if err := sessionKey(s, "c"); err != nil {
		t.Fatalf("later input: %v", err)
	}
	select {
	case <-waiting:
		t.Fatal("later input waited again")
	default:
	}
}

// An input that picked the old link just before a refused resume settled
// is waited for too: it is counted on the old link at the pick.
func TestRefusedResumeWaitsForInputPickedBeforeSettle(t *testing.T) {
	s := connectP2P(t, true, nil)
	s.g.mu.Lock()
	s.n.fs.refuse = true
	s.g.mu.Unlock()
	picked, resume := make(chan struct{}), make(chan struct{})
	var first0 atomic.Bool
	s.c.hooks.afterInputPick = func(string) {
		if first0.CompareAndSwap(false, true) {
			close(picked)
			<-resume
		}
	}
	first := make(chan error, 1)
	go func() { first <- sessionKey(s, "a") }()
	<-picked
	s.c.mu.Lock()
	old := s.c.linkLocked("n1")
	s.c.mu.Unlock()
	upgradeToTCP(t, s)
	awaitListsStale(t, s.c)
	select {
	case <-old.inputs.drained():
		t.Fatal("input picked on the old link is not counted for the refused resume")
	default:
	}
	second := make(chan error, 1)
	go func() { second <- sessionKey(s, "b") }()
	close(resume)
	if err := <-first; err != nil {
		t.Fatalf("input on the old link: %v", err)
	}
	if err := <-second; err != nil {
		t.Fatalf("input on the new link: %v", err)
	}
}

// When the old link's input times out, the old link is closed before the
// new session's input goes: the input could still land late on it.
func TestRefusedResumeStalledInputClosesOldLink(t *testing.T) {
	s := connectP2P(t, true, nil)
	s.c.mu.Lock()
	old := s.c.linkLocked("n1")
	s.c.mu.Unlock()
	first, waiting := refusedWithInputInFlight(t, s)
	if err := sessionKey(s, "b"); err != nil {
		t.Fatalf("input on the new link: %v", err)
	}
	<-waiting
	select {
	case <-old.done:
	default:
		t.Fatal("input went while the old link was still open")
	}
	if err := <-first; err == nil {
		t.Fatal("stalled input on the old link succeeded")
	}
}

// After a refused resume, input waiting for the old link's input goes in
// the order it came, and input coming once the old input replied goes after
// the input already waiting.
func TestRefusedResumeInputKeepsArrivalOrder(t *testing.T) {
	s := connectP2P(t, true, nil)
	first, waiting := refusedWithInputInFlight(t, s)
	results := make(chan error, 3)
	for _, key := range []string{"b", "c"} {
		go func() { results <- sessionKey(s, key) }()
		<-waiting
	}
	s.g.replyRelay(s.n, s.g.silentIDs(s.n)[0], json.RawMessage(`null`))
	if err := <-first; err != nil {
		t.Fatalf("input on the old link: %v", err)
	}
	go func() { results <- sessionKey(s, "d") }()
	for range 3 {
		if err := <-results; err != nil {
			t.Fatalf("input on the new link: %v", err)
		}
	}
	var got []string
	for _, raw := range s.d.paramsOf(api.MethodSessionKey) {
		var p struct {
			Keys []string `json:"keys"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatalf("params %s: %v", raw, err)
		}
		got = append(got, p.Keys...)
	}
	if want := []string{"b", "c", "d"}; !slices.Equal(got, want) {
		t.Fatalf("new link got keys %v, want %v", got, want)
	}
}

// Losing the node while the new session still waits for the old link's
// input closes the old link: input on the next link must not be overtaken
// by it.
func TestRefusedResumeNodeLossClosesOldLink(t *testing.T) {
	s := connectP2P(t, true, nil)
	s.c.mu.Lock()
	old := s.c.linkLocked("n1")
	s.c.mu.Unlock()
	first, _ := refusedWithInputInFlight(t, s)
	s.c.loseNode("n1", false)
	select {
	case <-old.done:
	default:
		t.Fatal("old link still open after the node was lost")
	}
	if err := <-first; err == nil {
		t.Fatal("input on the closed old link succeeded")
	}
}

func termInput(s p2pSetup, data string) error {
	return s.c.Call(api.MethodTerminalInput, api.TerminalInputParams{TermID: "t1", Data: []byte(data)}, nil)
}

// A node without a link gets no lists-stale signal: its loss already tells
// the consumer. The app does the same.
func TestListsStaleNeedsTheNodeLink(t *testing.T) {
	s := connectP2P(t, true, nil)
	drainEvents(s.c, 100*time.Millisecond)
	s.c.emitListsStale("n9")
	s.c.emitListsStale("n1")
	stale := 0
	for _, n := range awaitListsStale(t, s.c) {
		var d api.EventsDropped
		if n.Method == api.MethodEventsDropped && n.Decode(&d) == nil && d.State {
			stale++
		}
	}
	if stale != 1 {
		t.Fatalf("lists-stale signals = %d, want 1 (none for the node without a link)", stale)
	}
}
