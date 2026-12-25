package node

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/e2e"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/tmux"
)

// rigMsg is one frame a rigChan read: a notification (method set) or a
// response (id set).
type rigMsg struct {
	method string
	seq    uint64
	params json.RawMessage
	id     string
	result json.RawMessage
	err    *api.RPCError
}

// rigChan is a client end of one channel whose frames are queued without
// loss, so the test can read them in wire order.
type rigChan struct {
	t      *testing.T
	ch     *api.Channel
	send   func([]byte) error
	in     chan api.RelayFrame
	nodeID string
	ids    atomic.Int64
	hangup func() // closes a direct channel's connection
}

func newRigChan(t *testing.T, ch *api.Channel, nodeID string, send func([]byte) error) *rigChan {
	return &rigChan{t: t, ch: ch, send: send, in: make(chan api.RelayFrame, 1<<14), nodeID: nodeID}
}

// request sends method and returns its id; the reply is read with next.
func (c *rigChan) request(method string, params any) string {
	c.t.Helper()
	var raw json.RawMessage
	if params != nil {
		raw = mustJSON(params)
	}
	id := json.RawMessage(strconv.FormatInt(c.ids.Add(1), 10))
	frame, err := c.ch.SealRequestFrame(api.EncodingJSON, &id, method, c.nodeID, raw)
	if err != nil {
		c.t.Fatalf("SealRequestFrame: %v", err)
	}
	if err := c.send(frame); err != nil {
		c.t.Fatalf("send %s: %v", method, err)
	}
	return string(id)
}

// next reads and opens the channel's next frame.
func (c *rigChan) next(timeout time.Duration) (rigMsg, bool) {
	select {
	case f := <-c.in:
		if f.Method != "" {
			p, err := c.ch.OpenParams(f)
			if err != nil {
				c.t.Errorf("open %s: %v", f.Method, err)
				return rigMsg{}, false
			}
			return rigMsg{method: f.Method, seq: f.Route.Seq, params: p}, true
		}
		res, rpcErr, err := c.ch.OpenResponse(f)
		if err != nil {
			c.t.Errorf("open response: %v", err)
			return rigMsg{}, false
		}
		var id string
		if f.ID != nil {
			id = string(*f.ID)
		}
		return rigMsg{id: id, result: res, err: rpcErr}, true
	case <-time.After(timeout):
		return rigMsg{}, false
	}
}

// reply reads until id's response and returns it with the notifications read
// before it.
func (c *rigChan) reply(id string) (rigMsg, []rigMsg) {
	c.t.Helper()
	var notes []rigMsg
	for {
		m, ok := c.next(5 * time.Second)
		if !ok {
			c.t.Fatalf("no reply to request %s", id)
		}
		if m.method != "" {
			notes = append(notes, m)
			continue
		}
		if m.id == id {
			return m, notes
		}
	}
}

func (c *rigChan) call(method string, params any) rigMsg {
	c.t.Helper()
	m, _ := c.reply(c.request(method, params))
	return m
}

// identify declares resume (or not) and returns the resume token.
func (c *rigChan) identify(resume bool) string {
	c.t.Helper()
	m := c.call(api.MethodNodeIdentify, api.IdentifyParams{Capabilities: &api.PeerCapabilities{Resume: resume}})
	if m.err != nil {
		c.t.Fatalf("identify: %v", m.err)
	}
	var res api.IdentifyResult
	if err := json.Unmarshal(m.result, &res); err != nil {
		c.t.Fatalf("decode identify: %v", err)
	}
	return res.ResumeToken
}

// resume calls channel.resume and returns the reply plus the notifications
// that preceded it.
func (c *rigChan) resume(token string, lastSeq uint64) (rigMsg, []rigMsg) {
	c.t.Helper()
	return c.reply(c.request(api.MethodChannelResume, api.ChannelResumeParams{Token: token, LastSeq: lastSeq}))
}

// notes reads notifications of method until none arrives for quiet.
func (c *rigChan) notes(method string, quiet time.Duration) []rigMsg {
	var out []rigMsg
	for {
		m, ok := c.next(quiet)
		if !ok {
			return out
		}
		if m.method == method {
			out = append(out, m)
		}
	}
}

// maxSeq is the highest seq among notes.
func maxSeq(notes []rigMsg) uint64 {
	var s uint64
	for _, n := range notes {
		s = max(s, n.seq)
	}
	return s
}

// resumeRig is an E2EE node with relay channels over a fake uplink and a
// direct listener, all for one client key kp admitted with token h1.
type resumeRig struct {
	t     *testing.T
	d     *Node
	r     *relayResponder
	gw    *api.Peer
	url   string
	kp    e2e.KeyPair
	relay map[string]*rigChan
}

// newResumeRig opens relay channels chans (chan id -> token hash) for kp
// before routing the uplink's frames to them.
func newResumeRig(t *testing.T, setup func(d *Node), chans map[string]string) *resumeRig {
	t.Helper()
	d := newE2ETestNode(t)
	d.SetE2EE(true)
	d.SetTailnet(&fakeTailnet{})
	if setup != nil {
		setup(d)
	}
	r := d.newRelayResponder(nil)
	gw, fromNode := gatewayUplink(t, r)
	d.activeResponder.Store(r)
	t.Cleanup(func() { d.activeResponder.CompareAndSwap(r, nil) })
	rig := &resumeRig{t: t, d: d, r: r, gw: gw, url: serveDirectForTest(t, d), kp: mustKeyPair(t), relay: map[string]*rigChan{}}
	bindClient(t, d, rig.kp)
	notifyGW(t, gw, api.MethodTokenListChanged, api.TokenListChangedParams{Hashes: []string{"h1", "h2"}})
	for id, hash := range chans {
		notifyGW(t, gw, api.MethodChannelOpened, api.ChannelOpenedParams{ChanID: id, TokenHash: hash})
		ch := handshakeOver(t, r, gw, fromNode, id, rig.kp)
		rig.relay[id] = newRigChan(t, ch, d.id, func(b []byte) error { return gw.SendRawFrame(api.EncodingJSON, b) })
	}
	go func() {
		for f := range fromNode {
			if c := rig.relay[f.Route.ChanID]; c != nil {
				c.in <- f
			}
		}
	}()
	return rig
}

// dial opens the direct channel for kp.
func (rig *resumeRig) dial() *rigChan {
	t := rig.t
	t.Helper()
	var c *rigChan
	peer, err := api.DialWSPeer(context.Background(), rig.url, "", nil, api.PeerOptions{
		OnRelayFrame: func(_ *api.Peer, f api.RelayFrame) { c.in <- f },
	})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { peer.Close() })
	c = newRigChan(t, nil, rig.d.id, func(b []byte) error { return peer.SendRawFrame(api.EncodingJSON, b) })
	c.hangup = func() { peer.Close() }
	init, msg1, err := e2e.NewInitiator(rig.kp, rig.d.identity.Public, api.ChannelPrologue(rig.d.id, directChanID))
	if err != nil {
		t.Fatalf("NewInitiator: %v", err)
	}
	hf, _ := api.MarshalHandshakeFrame(directChanID, msg1)
	if err := c.send(hf); err != nil {
		t.Fatalf("send handshake: %v", err)
	}
	select {
	case f := <-c.in:
		msg2, err := api.HandshakeFromFrame(f)
		if err != nil {
			t.Fatalf("HandshakeFromFrame: %v", err)
		}
		sess, err := init.Finish(msg2)
		if err != nil {
			t.Fatalf("Finish: %v", err)
		}
		c.ch = api.NewChannel(directChanID, sess)
	case <-time.After(5 * time.Second):
		t.Fatal("no direct handshake reply")
	}
	return c
}

func (rig *resumeRig) session(chanID string) *linkSession { return rig.r.lookup(chanID).sess.Load() }

func noteN(t *testing.T, s *linkSession, method string, from, to int) {
	t.Helper()
	for i := from; i < to; i++ {
		if err := s.Notify(method, json.RawMessage(fmt.Sprintf(`{"n":%d}`, i))); err != nil {
			t.Fatalf("Notify: %v", err)
		}
	}
}

func refused(t *testing.T, m rigMsg) {
	t.Helper()
	if m.err == nil || m.err.Code != api.CodeInvalidRequest || m.err.Message != "resume refused" {
		t.Fatalf("resume reply = %+v (err %+v), want resume refused", m, m.err)
	}
}

func resumed(t *testing.T, m rigMsg) string {
	t.Helper()
	if m.err != nil {
		t.Fatalf("resume: %v", m.err)
	}
	var res api.ChannelResumeResult
	if err := json.Unmarshal(m.result, &res); err != nil || res.Token == "" {
		t.Fatalf("resume result %s: %v", m.result, err)
	}
	return res.Token
}

// consecutive fails unless notes' seqs run from first up by one.
func consecutive(t *testing.T, notes []rigMsg, first uint64) {
	t.Helper()
	for i, n := range notes {
		if n.seq != first+uint64(i) {
			t.Fatalf("note %d seq = %d, want %d (all: %v)", i, n.seq, first+uint64(i), seqsOf(notes))
		}
	}
}

func seqsOf(notes []rigMsg) []uint64 {
	out := make([]uint64, len(notes))
	for i, n := range notes {
		out[i] = n.seq
	}
	return out
}

func TestIdentifyReturnsResumeToken(t *testing.T) {
	rig := newResumeRig(t, nil, map[string]string{"c1": "h1", "c2": "h1"})
	a := rig.relay["c1"]
	if tok := a.identify(false); tok != "" {
		t.Fatalf("identify without resume returned token %q", tok)
	}
	s := rig.session("c1")
	if s.Resumable() {
		t.Fatal("session resumable without the capability")
	}
	noteN(t, s, "test.note", 0, 3)
	s.mu.Lock()
	ringLen := len(s.ring)
	s.mu.Unlock()
	if ringLen != 0 {
		t.Fatalf("non-resume session rang %d notifications", ringLen)
	}
	for _, n := range a.notes("test.note", 200*time.Millisecond) {
		if n.seq != 0 {
			t.Fatalf("seq %d on the wire without the capability", n.seq)
		}
	}

	b := rig.relay["c2"]
	tok := b.identify(true)
	if tok == "" || tok != rig.session("c2").Token() {
		t.Fatalf("identify token = %q, want the session's", tok)
	}
	if !rig.session("c2").Resumable() {
		t.Fatal("session not resumable after the capability")
	}
}

// appendEntry appends a user line with a unique uuid to a transcript.
func appendEntry(t *testing.T, path, uuid string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fmt.Fprintf(f, `{"type":"user","uuid":%q,"timestamp":"2026-06-12T10:01:00Z","message":{"role":"user","content":[{"type":"text","text":"m %s"}]}}`+"\n", uuid, uuid)
}

func TestResumeMovesSubscriptionAcrossLinks(t *testing.T) {
	release := make(chan struct{})
	rig := newResumeRig(t, func(d *Node) {
		d.server.Handle("test.block", func(context.Context, json.RawMessage) (any, error) {
			<-release
			return "done", nil
		})
	}, map[string]string{"c1": "h1"})
	a := rig.relay["c1"]
	tok := a.identify(true)

	tmp := writeTempTranscript(t)
	s, _ := rig.d.reg.ApplyHook(registry.HookUpdate{AgentSessionID: "a1", TranscriptPath: tmp, Status: session.StatusIdle})
	if m := a.call(api.MethodTranscriptSubscribe, api.TranscriptSubscribeParams{SubID: "sub1", SessionID: s.ID}); m.err != nil {
		t.Fatalf("subscribe: %v", m.err)
	}
	appendEntry(t, tmp, "u2")
	var seen []rigMsg
	for len(seen) == 0 {
		m, ok := a.next(5 * time.Second)
		if !ok {
			t.Fatal("no delta on A")
		}
		if m.method == api.MethodTranscriptDelta {
			seen = append(seen, m)
		}
	}
	last := seen[0].seq

	blocked := a.request("test.block", nil)
	time.Sleep(50 * time.Millisecond) // the call is in flight on A

	b := rig.dial()
	m, before := b.resume(tok, last)
	resumed(t, m)
	for _, n := range before {
		if n.method == api.MethodTranscriptDelta {
			t.Fatal("A's delta reached B before the resume reply")
		}
	}

	appendEntry(t, tmp, "u3")
	var onB []rigMsg
	for delta := false; !delta; {
		m, ok := b.next(5 * time.Second)
		if !ok {
			t.Fatal("no delta on B after resume")
		}
		if m.method != "" {
			onB = append(onB, m)
			delta = m.method == api.MethodTranscriptDelta
		}
	}
	consecutive(t, onB, last+1)

	close(release)
	reply, onA := a.reply(blocked)
	if reply.err != nil || string(reply.result) != `"done"` {
		t.Fatalf("in-flight reply on A = %s, %v", reply.result, reply.err)
	}
	for _, n := range onA {
		if n.method == api.MethodTranscriptDelta {
			t.Fatal("delta reached A after the resume")
		}
	}
}

func TestResumeAfterSilentDeath(t *testing.T) {
	rig := newResumeRig(t, nil, map[string]string{"c1": "h1"})
	a := rig.relay["c1"]
	tok := a.identify(true)
	s := rig.session("c1")
	noteN(t, s, "test.note", 0, 2)
	last := maxSeq(a.notes("test.note", 200*time.Millisecond))
	if last == 0 {
		t.Fatal("no numbered notes on A")
	}

	// The node sees the link go; the client does not, and misses the gap.
	notifyGW(t, rig.gw, api.MethodRelayClosed, api.RelayCloseParams{ChanID: "c1"})
	waitFor(t, func() bool { return rig.r.lookup("c1") == nil })
	noteN(t, s, "test.gap", 0, 3)

	b := rig.dial()
	m, before := b.resume(tok, last)
	resumed(t, m)
	for _, n := range before {
		if n.method == "test.gap" {
			t.Fatal("replay reached the wire before the resume reply")
		}
	}
	gap := b.notes("test.gap", 300*time.Millisecond)
	if len(gap) != 3 {
		t.Fatalf("replayed %d gap notes, want 3", len(gap))
	}
	consecutive(t, gap, last+1)
}

// The resume reply goes out before any notification of the resumed session,
// replayed or live, while the session is busy.
func TestResumeReplyPrecedesReplay(t *testing.T) {
	rig := newResumeRig(t, nil, map[string]string{"c1": "h1"})
	a := rig.relay["c1"]
	tok := a.identify(true)
	s := rig.session("c1")
	noteN(t, s, "test.note", 0, 5)
	stop := make(chan struct{})
	pumped := make(chan struct{})
	go func() {
		defer close(pumped)
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			if s.Notify("test.note", json.RawMessage(`{}`)) != nil {
				return
			}
			time.Sleep(100 * time.Microsecond)
		}
	}()
	stopPump := sync.OnceFunc(func() { close(stop); <-pumped })
	defer stopPump()

	b := rig.dial()
	m, before := b.resume(tok, 1)
	resumed(t, m)
	for _, n := range before {
		if n.method == "test.note" {
			t.Fatalf("note seq %d reached B before the resume reply", n.seq)
		}
	}
	time.Sleep(20 * time.Millisecond)
	stopPump()
	after := b.notes("test.note", 200*time.Millisecond)
	if len(after) < 4 {
		t.Fatalf("%d notes after the reply, want the replay and more", len(after))
	}
	consecutive(t, after, 2)
}

func TestResumeRevokedRefused(t *testing.T) {
	rig := newResumeRig(t, nil, map[string]string{"c1": "h1", "c2": "h2"})
	a, c := rig.relay["c1"], rig.relay["c2"]
	tok := a.identify(true)
	s := rig.session("c1")

	notifyGW(t, rig.gw, api.MethodRelayClosed, api.RelayCloseParams{ChanID: "c1"})
	waitFor(t, func() bool { return rig.r.lookup("c1") == nil })
	notifyGW(t, rig.gw, api.MethodTokenListChanged, api.TokenListChangedParams{Hashes: []string{"h2"}})
	waitFor(t, func() bool { return sessionDone(s) })

	m, _ := c.resume(tok, 0)
	refused(t, m)
}

func TestResumeRefusedLeavesSession(t *testing.T) {
	rig := newResumeRig(t, nil, map[string]string{"c1": "h1", "c2": "h1"})
	a := rig.relay["c1"]
	tok := a.identify(true)
	s := rig.session("c1")
	noteN(t, s, "test.note", 0, 3)
	a.notes("test.note", 100*time.Millisecond)

	c := rig.relay["c2"]
	for _, tc := range []struct {
		name    string
		token   string
		lastSeq uint64
	}{
		{"unknown token", "nope", 0},
		{"future seq", tok, s.lastSeq() + 5},
		{"own token", rig.session("c2").Token(), 0},
	} {
		m, _ := c.resume(tc.token, tc.lastSeq)
		if m.err == nil {
			t.Fatalf("%s: resume succeeded", tc.name)
		}
		refused(t, m)
	}

	// Another client key may not take the session.
	other := newResumeRigKey(t, rig, mustKeyPair(t))
	m, _ := other.resume(tok, 0)
	refused(t, m)

	if sessionDone(s) || s.Token() != tok {
		t.Fatal("refused resume changed the session")
	}
	m, _ = c.resume(tok, 0)
	resumed(t, m)
}

// newResumeRigKey opens a direct channel on rig's node for another client key.
func newResumeRigKey(t *testing.T, rig *resumeRig, kp e2e.KeyPair) *rigChan {
	t.Helper()
	rig.d.bindings().bind(kp.Public, "h1")
	other := *rig
	other.kp = kp
	return other.dial()
}

func TestResumeRaceSingleWinner(t *testing.T) {
	rig := newResumeRig(t, nil, map[string]string{"c1": "h1", "c2": "h1", "c3": "h1"})
	tok := rig.relay["c1"].identify(true)

	var wg sync.WaitGroup
	var wins atomic.Int32
	for _, id := range []string{"c2", "c3"} {
		c := rig.relay[id]
		wg.Add(1)
		go func() {
			defer wg.Done()
			m, _ := c.resume(tok, 0)
			if m.err == nil {
				wins.Add(1)
			} else if m.err.Message != "resume refused" {
				t.Errorf("loser error = %v", m.err)
			}
		}()
	}
	wg.Wait()
	if got := wins.Load(); got != 1 {
		t.Fatalf("%d resumes won, want 1", got)
	}
}

func TestChannelEndTearsDownNow(t *testing.T) {
	var restores atomic.Int32
	rig := newResumeRig(t, func(d *Node) {
		d.restoreMirrorFn = func(*tmux.Client, *mirrorState) { restores.Add(1) }
	}, map[string]string{"c1": "h1"})
	a := rig.relay["c1"]
	tok := a.identify(true)
	cs := rig.r.lookup("c1")
	s := cs.sess.Load()

	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	ct := rig.d.termsFor(cs.reqCtx(), s)
	ct.mu.Lock()
	ct.m["t1"] = &term{pty: pw, termID: "t1", cancel: func() {}, ct: ct}
	ct.mu.Unlock()

	if m := a.call(api.MethodChannelEnd, nil); m.err != nil || string(m.result) != "null" {
		t.Fatalf("channel.end = %s, %v", m.result, m.err)
	}
	if restores.Load() != 1 {
		t.Fatal("channel.end left the terminal mirror for later")
	}
	if !sessionDone(s) || rig.d.hasTerms(s) {
		t.Fatal("channel.end left the session running")
	}
	if rig.d.sessions.lookup(tok) != nil {
		t.Fatal("ended session still resumable")
	}
}

// terminal.close drops the input order of the closed term_id from the link
// session.
func TestTerminalCloseForgetsInputOrder(t *testing.T) {
	rig := newResumeRig(t, func(d *Node) {
		d.restoreMirrorFn = func(*tmux.Client, *mirrorState) {}
	}, map[string]string{"c1": "h1"})
	a := rig.relay["c1"]
	a.identify(true)
	cs := rig.r.lookup("c1")
	s := cs.sess.Load()
	_, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	ct := rig.d.termsFor(cs.reqCtx(), s)
	ct.mu.Lock()
	ct.m["t1"] = &term{pty: pw, termID: "t1", cancel: func() {}, ct: ct, notifier: s}
	ct.mu.Unlock()
	if m := a.call(api.MethodTerminalInput, api.TerminalInputParams{TermID: "t1", Data: []byte("x"), InputSeq: 1}); m.err != nil {
		t.Fatalf("terminal.input: %v", m.err)
	}
	s.inputs.mu.Lock()
	_, ordered := s.inputs.byTarget["t:t1"]
	s.inputs.mu.Unlock()
	if !ordered {
		t.Fatal("numbered input left no order")
	}
	if m := a.call(api.MethodTerminalClose, api.TerminalCloseParams{TermID: "t1"}); m.err != nil {
		t.Fatalf("terminal.close: %v", m.err)
	}
	s.inputs.mu.Lock()
	_, ordered = s.inputs.byTarget["t:t1"]
	s.inputs.mu.Unlock()
	if ordered {
		t.Fatal("closed terminal's input order kept")
	}
}

// After a switch, a terminal.close on the new link stays behind numbered
// input for the terminal that the old link still carries: the new link's
// input waits for it to finish, and the close waits for the new link's input.
func TestSwitchKeepsCloseBehindOldLinkInput(t *testing.T) {
	rig := newResumeRig(t, func(d *Node) {
		d.restoreMirrorFn = func(*tmux.Client, *mirrorState) {}
	}, map[string]string{"c1": "h1"})
	a := rig.relay["c1"]
	tok := a.identify(true)
	s := rig.session("c1")
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	ct := rig.d.termsFor(rig.r.lookup("c1").reqCtx(), s)
	ct.mu.Lock()
	ct.m["t1"] = &term{pty: pw, termID: "t1", cancel: func() {}, ct: ct, notifier: s}
	ct.mu.Unlock()
	waited := make(chan struct{}, 4)
	s.inputs.mu.Lock()
	s.inputs.onWait = func() { waited <- struct{}{} }
	s.inputs.mu.Unlock()

	b := rig.dial()
	m, _ := b.resume(tok, s.lastSeq())
	resumed(t, m)
	in2 := b.request(api.MethodTerminalInput, api.TerminalInputParams{TermID: "t1", Data: []byte("b"), InputSeq: 2})
	closing := b.request(api.MethodTerminalClose, api.TerminalCloseParams{TermID: "t1"})
	select {
	case <-waited:
	case <-time.After(5 * time.Second):
		t.Fatal("input 2 did not wait for input 1")
	}
	// Input 1 is larger than the pipe holds, so it is still being written
	// while input 2 could go.
	first := bytes.Repeat([]byte("a"), 1<<20)
	in1 := a.request(api.MethodTerminalInput, api.TerminalInputParams{TermID: "t1", Data: first, InputSeq: 1})
	read := make(chan []byte, 1)
	go func() {
		got, _ := io.ReadAll(pr)
		read <- got
	}()
	if m, _ := a.reply(in1); m.err != nil {
		t.Fatalf("input 1: %v", m.err)
	}
	if m, _ := b.reply(in2); m.err != nil {
		t.Fatalf("input 2: %v", m.err)
	}
	if m, _ := b.reply(closing); m.err != nil {
		t.Fatalf("terminal.close: %v", m.err)
	}
	if got := <-read; string(got) != string(first)+"b" {
		t.Fatalf("pty got %d bytes, want input 1 then input 2", len(got))
	}
}

// closeWait is a session switched from relay a to direct b, with terminal t1
// on a pipe, and a terminal.close for t1 on b that waits for input 1.
type closeWait struct {
	rig     *resumeRig
	a, b    *rigChan
	s       *linkSession
	ct      *connTerms
	tm      *term
	read    <-chan []byte // what t1's pty got, once it is closed
	closing string
}

func newCloseWait(t *testing.T) *closeWait {
	rig := newResumeRig(t, func(d *Node) {
		d.restoreMirrorFn = func(*tmux.Client, *mirrorState) {}
	}, map[string]string{"c1": "h1"})
	w := &closeWait{rig: rig, a: rig.relay["c1"]}
	tok := w.a.identify(true)
	w.s = rig.session("c1")
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pr.Close() })
	read := make(chan []byte, 1)
	go func() {
		got, _ := io.ReadAll(pr)
		read <- got
	}()
	w.read = read
	w.ct = rig.d.termsFor(rig.r.lookup("c1").reqCtx(), w.s)
	w.tm = &term{pty: pw, termID: "t1", cancel: func() {}, ct: w.ct, notifier: w.s}
	w.ct.mu.Lock()
	w.ct.m["t1"] = w.tm
	w.ct.mu.Unlock()
	waited := make(chan struct{}, 4)
	w.s.inputs.mu.Lock()
	w.s.inputs.onWait = func() { waited <- struct{}{} }
	w.s.inputs.mu.Unlock()

	w.b = rig.dial()
	m, _ := w.b.resume(tok, w.s.lastSeq())
	resumed(t, m)
	w.closing = w.b.request(api.MethodTerminalClose, api.TerminalCloseParams{TermID: "t1", LastInputSeq: 1})
	select {
	case <-waited:
	case <-time.After(5 * time.Second):
		t.Fatal("terminal.close did not wait for input 1")
	}
	return w
}

// input sends input 1 for t1 on a and waits for its reply.
func (w *closeWait) input(t *testing.T) {
	t.Helper()
	in1 := w.a.request(api.MethodTerminalInput, api.TerminalInputParams{TermID: "t1", Data: []byte("a"), InputSeq: 1})
	if m, _ := w.a.reply(in1); m.err != nil {
		t.Fatalf("input 1: %v", m.err)
	}
}

func (w *closeWait) pty(t *testing.T, want string) {
	t.Helper()
	select {
	case got := <-w.read:
		if string(got) != want {
			t.Fatalf("pty got %q, want %q", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pty not closed")
	}
}

// After a switch, a terminal.close on the new link that names the last
// input waits for that input, which the old link still carries, even when
// the new link carried no input for the terminal.
func TestSwitchCloseWaitsForNamedOldLinkInput(t *testing.T) {
	w := newCloseWait(t)
	w.input(t)
	if m, _ := w.b.reply(w.closing); m.err != nil {
		t.Fatalf("terminal.close: %v", m.err)
	}
	w.pty(t, "a")
}

// A waiting close tears down only the terminal it was sent for, not a newer
// one that took its term_id over meanwhile.
func TestWaitingCloseKeepsReusedTermID(t *testing.T) {
	w := newCloseWait(t)
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	newer := &term{pty: pw, termID: "t1", cancel: func() {}, ct: w.ct, notifier: w.s}
	w.ct.mu.Lock()
	w.ct.m["t1"] = newer
	w.ct.mu.Unlock()
	w.input(t)
	if m, _ := w.b.reply(w.closing); m.err != nil {
		t.Fatalf("terminal.close: %v", m.err)
	}
	w.pty(t, "")
	w.ct.mu.Lock()
	got := w.ct.m["t1"]
	w.ct.mu.Unlock()
	if got != newer {
		t.Fatal("the close removed the newer terminal")
	}
	select {
	case <-newer.endedCh():
		t.Fatal("the close tore down the newer terminal")
	default:
	}
	_ = pw.Close()
}

// A close the node received is carried out when its link closes while it
// waits: the terminal is torn down once the input it names has finished.
func TestWaitingCloseOutlivesItsLink(t *testing.T) {
	w := newCloseWait(t)
	w.b.hangup()
	waitFor(t, func() bool {
		w.s.inputs.mu.Lock()
		defer w.s.inputs.mu.Unlock()
		return len(w.s.inputs.links) == 1
	})
	select {
	case <-w.tm.endedCh():
		t.Fatal("terminal torn down before input 1")
	default:
	}
	w.input(t)
	w.pty(t, "a")
	w.ct.mu.Lock()
	_, open := w.ct.m["t1"]
	w.ct.mu.Unlock()
	if open {
		t.Fatal("terminal still open after the close")
	}
}

// Terminal output pumped across a resume reaches the client whole: what the
// client delivers from A, then from B after the reply, equals what the pty
// produced.
func TestResumeFastTerminalOutput(t *testing.T) {
	rig := newResumeRig(t, nil, map[string]string{"c1": "h1"})
	a := rig.relay["c1"]
	tok := a.identify(true)
	s := rig.session("c1")

	const chunks, size = 800, 512
	produced := make([]byte, chunks*size)
	if _, err := rand.Read(produced); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var got []byte
	var next uint64 // last delivered seq
	deliver := func(m rigMsg) {
		if m.method != api.MethodTerminalOutput {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if m.seq != next+1 {
			if m.seq > next+1 {
				t.Errorf("gap: seq %d after %d", m.seq, next)
			}
			return
		}
		var out api.TerminalOutput
		if err := json.Unmarshal(m.params, &out); err != nil {
			t.Errorf("decode output: %v", err)
			return
		}
		got = append(got, out.Data...)
		next = m.seq
	}
	// Registry notes take seq numbers too; the client delivers them in turn.
	deliverAny := func(m rigMsg) {
		if m.method == "" {
			return
		}
		if m.method != api.MethodTerminalOutput {
			mu.Lock()
			if m.seq == next+1 {
				next = m.seq
			}
			mu.Unlock()
			return
		}
		deliver(m)
	}

	pumpDone := make(chan struct{})
	go func() {
		defer close(pumpDone)
		for i := 0; i < chunks; i++ {
			chunk := produced[i*size : (i+1)*size]
			if err := s.Notify(api.MethodTerminalOutput, api.TerminalOutput{TermID: "t1", Data: chunk}); err != nil {
				t.Errorf("Notify: %v", err)
				return
			}
			if i%50 == 0 {
				time.Sleep(time.Millisecond)
			}
		}
	}()

	stopA := make(chan struct{})
	aDone := make(chan struct{})
	go func() {
		defer close(aDone)
		for {
			select {
			case <-stopA:
				return
			default:
			}
			if m, ok := a.next(20 * time.Millisecond); ok {
				deliverAny(m)
			}
		}
	}()

	// Switch mid-stream.
	waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return len(got) > chunks*size/4 })
	b := rig.dial()
	mu.Lock()
	last := next
	mu.Unlock()
	m, _ := b.resume(tok, last)
	resumed(t, m)

	for {
		m, ok := b.next(500 * time.Millisecond)
		if !ok {
			break
		}
		deliverAny(m)
	}
	<-pumpDone
	for {
		m, ok := b.next(200 * time.Millisecond)
		if !ok {
			break
		}
		deliverAny(m)
	}
	close(stopA)
	<-aDone

	mu.Lock()
	defer mu.Unlock()
	if !bytes.Equal(got, produced) {
		t.Fatalf("client got %d bytes, want the %d the pty produced", len(got), len(produced))
	}
}

// A channel that gave its session away may take it back: the session lives on
// and its notifications return to that channel.
func TestResumeBackOntoOldChannel(t *testing.T) {
	rig := newResumeRig(t, nil, map[string]string{"c1": "h1"})
	a := rig.relay["c1"]
	tok := a.identify(true)
	s := rig.session("c1")

	b := rig.dial()
	m, _ := b.resume(tok, s.lastSeq())
	tok = resumed(t, m)

	m, _ = a.resume(tok, s.lastSeq())
	resumed(t, m)
	if sessionDone(s) {
		t.Fatal("resume back onto the old channel ended the session")
	}
	if rig.session("c1") != s {
		t.Fatal("old channel does not hold the session after resuming it back")
	}
	noteN(t, s, "test.back", 0, 2)
	if got := a.notes("test.back", 200*time.Millisecond); len(got) != 2 {
		t.Fatalf("%d notes on the old channel, want 2", len(got))
	}
}

// channel.end on a channel whose session moved away leaves the moved session.
func TestChannelEndAfterMoveLeavesSession(t *testing.T) {
	rig := newResumeRig(t, nil, map[string]string{"c1": "h1"})
	a := rig.relay["c1"]
	tok := a.identify(true)
	s := rig.session("c1")

	b := rig.dial()
	m, _ := b.resume(tok, s.lastSeq())
	resumed(t, m)

	if m := a.call(api.MethodChannelEnd, nil); m.err != nil || string(m.result) != "null" {
		t.Fatalf("channel.end = %s, %v", m.result, m.err)
	}
	if sessionDone(s) {
		t.Fatal("channel.end on the old channel ended the moved session")
	}
	noteN(t, s, "test.moved", 0, 1)
	if got := b.notes("test.moved", 200*time.Millisecond); len(got) != 1 {
		t.Fatalf("%d notes on B, want 1", len(got))
	}
}

// A resume that lands on a link an admission reason closed meanwhile ends
// the session it took: the closer ended the link's own session, not that one.
func TestResumeOntoAdmissionClosedLinkEndsSession(t *testing.T) {
	d := newE2ETestNode(t)
	r := d.newRelayResponder(nil)
	old := r.insertPlain("c1", "", "h1")
	s := old.sess.Load()
	s.SetResumable(true)
	next := r.insertPlain("c2", "", "h1")
	own := next.sess.Load()
	ctx, _ := withAfterReply(next.reqCtx())

	r.endChan("c2") // admission close, before the resume reaches the hold
	if _, err := d.handleChannelResume(ctx, mustJSON(api.ChannelResumeParams{Token: s.Token(), LastSeq: s.lastSeq()})); err == nil {
		t.Fatal("resume onto a closed link succeeded")
	}
	if !sessionDone(own) {
		t.Fatal("admission close left the link's own session running")
	}
	if !sessionDone(s) {
		t.Fatal("resume onto an admission-closed link parked the session for another resume")
	}
}

// A resume that lands on a link a transport reason closed meanwhile parks the
// session for another resume.
func TestResumeOntoTransportClosedLinkDetaches(t *testing.T) {
	d := newE2ETestNode(t)
	r := d.newRelayResponder(nil)
	old := r.insertPlain("c1", "", "h1")
	s := old.sess.Load()
	s.SetResumable(true)
	next := r.insertPlain("c2", "", "h1")
	ctx, _ := withAfterReply(next.reqCtx())

	r.closeChan("c2")
	if _, err := d.handleChannelResume(ctx, mustJSON(api.ChannelResumeParams{Token: s.Token(), LastSeq: s.lastSeq()})); err == nil {
		t.Fatal("resume onto a closed link succeeded")
	}
	if sessionDone(s) || !s.detached() {
		t.Fatal("resume onto a transport-closed link did not park the session")
	}
	d.sessions.end(s)
}

func identifyOn(t *testing.T, d *Node, cs *chanState, caps api.PeerCapabilities) api.IdentifyResult {
	t.Helper()
	res, err := d.handleNodeIdentify(cs.reqCtx(), mustJSON(api.IdentifyParams{Capabilities: &caps}))
	if err != nil {
		t.Fatalf("identify: %v", err)
	}
	return res.(api.IdentifyResult)
}

// A plaintext relay channel whose gateway never said which token admitted it
// (an older gateway without channel.opened) speaks for no principal, so no
// client could resume its session: identify returns no resume token, and the
// session ends with the channel.
func TestIdentifyNoTokenForZeroPrincipal(t *testing.T) {
	d := newE2ETestNode(t)
	r := d.newRelayResponder(nil)
	cs := r.insertPlain("c1", "", "")
	s := cs.sess.Load()
	if res := identifyOn(t, d, cs, api.PeerCapabilities{Resume: true}); res.ResumeToken != "" {
		t.Fatalf("identify returned resume token %q for a channel with no principal", res.ResumeToken)
	}
	if s.Resumable() {
		t.Fatal("session with no principal became resumable")
	}
	r.closeChan("c1")
	if !sessionDone(s) {
		t.Fatal("session with no principal outlived its channel")
	}

	hashed := r.insertPlain("c2", "", "h1")
	if res := identifyOn(t, d, hashed, api.PeerCapabilities{Resume: true}); res.ResumeToken == "" {
		t.Fatal("identify returned no resume token for a channel with a token hash")
	}
	d.sessions.end(hashed.sess.Load())
}

// identify records the CBOR choice on the link it arrived on, not on the link
// that now holds the session: a session a resume moved away must not switch
// its new link to an encoding that link never negotiated.
func TestIdentifyCBORStaysOnItsLink(t *testing.T) {
	d := newE2ETestNode(t)
	r := d.newRelayResponder(nil)
	old := r.insertPlain("c1", "", "h1")
	s := old.sess.Load()
	s.SetResumable(true)
	next := r.insertPlain("c2", "", "h1")
	ctx, after := withAfterReply(next.reqCtx())
	if _, err := d.handleChannelResume(ctx, mustJSON(api.ChannelResumeParams{Token: s.Token(), LastSeq: s.lastSeq()})); err != nil {
		t.Fatalf("resume: %v", err)
	}
	after.done()

	identifyOn(t, d, old, api.PeerCapabilities{CBOR: true})
	if next.clientCBOR.Load() {
		t.Fatal("identify on the old link switched the session's new link to CBOR")
	}
	if !old.clientCBOR.Load() {
		t.Fatal("identify did not record CBOR on the link it arrived on")
	}
	d.sessions.end(s)
}
