package client

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/session"
)

// subscribeNode answers transcript.subscribe on the relay with sub, unless the
// method is silent.
func subscribeNode(silent bool) func(*fakeNode, *fakeDirect) {
	return func(n *fakeNode, _ *fakeDirect) {
		list, _ := json.Marshal([]session.Session{{ID: "argus:%1", Agent: "claude"}})
		n.handle = func(method string, params json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote) {
			switch method {
			case api.MethodSessionsList:
				return list, nil, nil
			case api.MethodTranscriptSubscribe:
				return json.RawMessage(`{"sub_id":"s1","from_index":0,"entries":[{}]}`), nil, nil
			}
			return params, nil, nil
		}
		if silent {
			n.silent = map[string]bool{api.MethodTranscriptSubscribe: true}
		}
	}
}

// A transcript.subscribe still awaiting its reply when a switch starts is not
// in the replay, and its subscription is on the retiring link: once the reply
// arrives, it is subscribed again on the new link.
func TestSwitchResubscribesSubscribeInFlight(t *testing.T) {
	s := connectP2P(t, true, subscribeNode(true))
	sid := session.CompositeID("n1", "argus:%1")
	done := make(chan error, 1)
	go func() {
		done <- s.c.Call(api.MethodTranscriptSubscribe, api.TranscriptSubscribeParams{SubID: "s1", SessionID: sid}, nil)
	}()
	waitUntil(t, "subscribe sent on the relay", func() bool { return len(s.g.silentIDs(s.n)) == 1 })

	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	if n := s.d.callCount(api.MethodTranscriptSubscribe); n != 0 {
		t.Fatalf("resubscribes before the reply = %d, want 0", n)
	}
	s.g.replyRelay(s.n, s.g.silentIDs(s.n)[0], json.RawMessage(`{"sub_id":"s1","from_index":0,"entries":[{},{}]}`))
	if err := <-done; err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	waitUntil(t, "resubscribe on the direct link", func() bool { return s.d.callCount(api.MethodTranscriptSubscribe) == 1 })
	sp, _ := api.Decode[api.TranscriptSubscribeParams](s.d.paramsOf(api.MethodTranscriptSubscribe)[0])
	if sp.SubID != "s1" || sp.SessionID != "argus:%1" || sp.HaveEntries != 2 {
		t.Fatalf("resubscribe params = %+v", sp)
	}
	time.Sleep(100 * time.Millisecond)
	if n := s.d.callCount(api.MethodTranscriptSubscribe); n != 1 {
		t.Fatalf("resubscribes = %d, want 1", n)
	}
}

// An unsubscribe sent while the subscribe is in flight across a switch
// follows the subscribe on its link, and the reply subscribes nothing again.
func TestUnsubscribeCancelsSubscribeInFlight(t *testing.T) {
	s := connectP2P(t, true, subscribeNode(true))
	sid := session.CompositeID("n1", "argus:%1")
	done := make(chan error, 1)
	go func() {
		done <- s.c.Call(api.MethodTranscriptSubscribe, api.TranscriptSubscribeParams{SubID: "s1", SessionID: sid}, nil)
	}()
	waitUntil(t, "subscribe sent on the relay", func() bool { return len(s.g.silentIDs(s.n)) == 1 })
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})

	if err := s.c.Call(api.MethodTranscriptUnsubscribe, api.TranscriptUnsubscribeParams{SubID: "s1"}, nil); err != nil {
		t.Fatalf("unsubscribe: %v", err)
	}
	if n := s.g.relayCalls(s.n, api.MethodTranscriptUnsubscribe); n != 1 {
		t.Fatalf("relay unsubscribes = %d, want 1", n)
	}
	s.g.replyRelay(s.n, s.g.silentIDs(s.n)[0], json.RawMessage(`{"sub_id":"s1","from_index":0,"entries":[{}]}`))
	<-done
	time.Sleep(200 * time.Millisecond)
	if n := s.d.callCount(api.MethodTranscriptSubscribe) + s.d.callCount(api.MethodTranscriptUnsubscribe); n != 0 {
		t.Fatalf("direct link got the subscription: methods = %v", s.d.methods())
	}
	s.c.mu.Lock()
	n := len(s.c.subs)
	s.c.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d subscriptions recorded", n)
	}
}

// Losing the node drops a subscribe in flight: it fails and is not recorded.
func TestLostNodeDropsSubscribeInFlight(t *testing.T) {
	s := connectP2P(t, true, subscribeNode(true))
	sid := session.CompositeID("n1", "argus:%1")
	done := make(chan error, 1)
	go func() {
		done <- s.c.Call(api.MethodTranscriptSubscribe, api.TranscriptSubscribeParams{SubID: "s1", SessionID: sid}, nil)
	}()
	waitUntil(t, "subscribe sent on the relay", func() bool { return len(s.g.silentIDs(s.n)) == 1 })
	s.c.loseNode("n1", false)
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("subscribe succeeded for a lost node")
		}
	case <-time.After(callTimeout / 2):
		t.Fatal("subscribe still waiting after the node was lost")
	}
	s.c.mu.Lock()
	n := len(s.c.subs)
	s.c.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d subscriptions recorded", n)
	}
}

// upgradeThenMute switches the node onto a direct link that then answers
// nothing, and stops further direct dials.
func upgradeThenMute(t *testing.T, s p2pSetup) {
	t.Helper()
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	s.d.refuse.Store(true)
	s.d.mute.Store(true)
}

// A terminal.open whose direct link drops before its reply is opened on the
// relay the node falls back to, instead of failing.
func TestTerminalOpenSurvivesDirectDrop(t *testing.T) {
	s := connectP2P(t, true, nil)
	upgradeThenMute(t, s)
	sid := session.CompositeID("n1", "argus:%1")
	done := make(chan error, 1)
	go func() {
		done <- s.c.Call(api.MethodTerminalOpen, api.TerminalOpenParams{TermID: "t1", SessionID: sid, Cols: 80, Rows: 24}, nil)
	}()
	waitUntil(t, "open sent on the direct link", func() bool { return linkCalls(s.c, "n1") == 1 })
	s.d.killAll()
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "gateway"})
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("terminal.open: %v", err)
		}
	case <-time.After(callTimeout / 2):
		t.Fatal("terminal.open still pending after the fallback")
	}
	if n := s.g.relayCalls(s.n, api.MethodTerminalOpen); n != 1 {
		t.Fatalf("relay terminal.open = %d, want 1", n)
	}
	if err := s.c.Call(api.MethodTerminalInput, api.TerminalInputParams{TermID: "t1", Data: []byte("x")}, nil); err != nil {
		t.Fatalf("terminal.input: %v", err)
	}
}

// A transcript.subscribe whose direct link drops before its reply is sent
// again on the relay the node falls back to.
func TestSubscribeSurvivesDirectDrop(t *testing.T) {
	s := connectP2P(t, true, subscribeNode(false))
	upgradeThenMute(t, s)
	sid := session.CompositeID("n1", "argus:%1")
	done := make(chan error, 1)
	go func() {
		done <- s.c.Call(api.MethodTranscriptSubscribe, api.TranscriptSubscribeParams{SubID: "s1", SessionID: sid}, nil)
	}()
	waitUntil(t, "subscribe sent on the direct link", func() bool { return linkCalls(s.c, "n1") == 1 })
	s.d.killAll()
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "gateway"})
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("subscribe: %v", err)
		}
	case <-time.After(callTimeout / 2):
		t.Fatal("subscribe still pending after the fallback")
	}
	if n := s.g.relayCalls(s.n, api.MethodTranscriptSubscribe); n != 1 {
		t.Fatalf("relay subscribes = %d, want 1", n)
	}
	s.c.mu.Lock()
	h := s.c.subs["s1"]
	s.c.mu.Unlock()
	if h == nil || h.open == nil || h.have != 1 {
		t.Fatalf("subscription not recorded: %+v", h)
	}
}

// linkCalls returns the calls awaiting a reply on nodeID's link.
func linkCalls(c *E2EClient, nodeID string) int32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if nc := c.byNode[nodeID]; nc != nil {
		return nc.calls.Load()
	}
	return 0
}

// Input typed while a switch's reattach is pending on a direct link that then
// drops waits for the reattach on the relay, and is sent after it.
func TestTermInputWaitsThroughFallback(t *testing.T) {
	hold := make(chan struct{})
	s := connectP2P(t, true, func(_ *fakeNode, d *fakeDirect) { d.openHold = hold })
	t.Cleanup(func() { close(hold) })
	sid := session.CompositeID("n1", "argus:%1")
	if err := s.c.Call(api.MethodTerminalOpen, api.TerminalOpenParams{TermID: "t1", SessionID: sid, Cols: 80, Rows: 24}, nil); err != nil {
		t.Fatalf("terminal.open: %v", err)
	}

	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	waitUntil(t, "reattach sent", func() bool { return s.d.callCount(api.MethodTerminalOpen) == 1 })
	done := make(chan error, 1)
	go func() {
		done <- s.c.Call(api.MethodTerminalInput, api.TerminalInputParams{TermID: "t1", Data: []byte("x")}, nil)
	}()
	select {
	case err := <-done:
		t.Fatalf("terminal.input returned before the reattach: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	s.d.refuse.Store(true)
	s.d.killAll()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("terminal.input through the fallback: %v", err)
		}
	case <-time.After(callTimeout / 2):
		t.Fatal("terminal.input still waiting after the fallback")
	}
	if n := s.g.relayCalls(s.n, api.MethodTerminalOpen); n != 2 {
		t.Fatalf("relay terminal.open = %d, want 2 (open and reattach)", n)
	}
	if n := s.g.relayCalls(s.n, api.MethodTerminalInput); n != 1 {
		t.Fatalf("relay terminal.input = %d, want 1", n)
	}
}

// A subscribe answered without a delta is still recorded: it is replayed on a
// switch, and a later unsubscribe reaches the node on its current link.
func TestSubscribeWithoutDeltaRecorded(t *testing.T) {
	s := connectP2P(t, true, func(n *fakeNode, d *fakeDirect) {
		subscribeNode(false)(n, d)
		inner := n.handle
		n.handle = func(method string, params json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote) {
			if method == api.MethodTranscriptSubscribe {
				return json.RawMessage(`null`), nil, nil
			}
			return inner(method, params)
		}
	})
	sid := session.CompositeID("n1", "argus:%1")
	if err := s.c.Call(api.MethodTranscriptSubscribe, api.TranscriptSubscribeParams{SubID: "s1", SessionID: sid, HaveEntries: 5}, nil); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	subs := s.d.paramsOf(api.MethodTranscriptSubscribe)
	if len(subs) != 1 {
		t.Fatalf("resubscribes = %d, want 1", len(subs))
	}
	if sp, _ := api.Decode[api.TranscriptSubscribeParams](subs[0]); sp.HaveEntries != 5 {
		t.Fatalf("resubscribe have_entries = %d, want 5", sp.HaveEntries)
	}
	if err := s.c.Call(api.MethodTranscriptUnsubscribe, api.TranscriptUnsubscribeParams{SubID: "s1"}, nil); err != nil {
		t.Fatalf("unsubscribe: %v", err)
	}
	if n := s.d.callCount(api.MethodTranscriptUnsubscribe); n != 1 {
		t.Fatalf("direct unsubscribes = %d, want 1", n)
	}
}
