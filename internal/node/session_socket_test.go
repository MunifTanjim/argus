package node

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
)

// sockMsg is one frame a sockClient read: a notification, or the reply to
// method when reply is set.
type sockMsg struct {
	method string
	seq    uint64
	reply  bool
}

// sockClient is a client on the node's local socket (as argus bridge pipes an
// SSH link to it) whose notifications and replies queue in wire order.
type sockClient struct {
	t    *testing.T
	peer *api.Peer
	in   chan sockMsg
}

func dialSocket(t *testing.T, d *Node) *sockClient {
	t.Helper()
	nodeEnd, clientEnd := net.Pipe()
	served := make(chan struct{})
	go func() { defer close(served); d.server.ServeConn(nodeEnd) }()
	c := &sockClient{t: t, in: make(chan sockMsg, 1<<14)}
	c.peer = api.NewPeer(clientEnd, api.PeerOptions{OnNotify: func(n api.Notification) {
		c.in <- sockMsg{method: n.Method, seq: n.Seq}
	}})
	t.Cleanup(func() { c.peer.Close(); <-served })
	return c
}

// call returns method's result error and the notifications read before its
// reply.
func (c *sockClient) call(method string, params, out any) ([]sockMsg, error) {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := c.peer.CallContextWith(ctx, method, params, out, api.CallHooks{Inline: func(api.Encoding, json.RawMessage, *api.RPCError) {
		c.in <- sockMsg{method: method, reply: true}
	}})
	var notes []sockMsg
	for {
		select {
		case m := <-c.in:
			if m.reply && m.method == method {
				return notes, err
			}
			notes = append(notes, m)
		case <-time.After(5 * time.Second):
			c.t.Fatalf("no reply to %s (err %v)", method, err)
		}
	}
}

// identify declares resume and returns the socket session's token.
func (c *sockClient) identify() string {
	c.t.Helper()
	var res api.IdentifyResult
	if _, err := c.call(api.MethodNodeIdentify, api.IdentifyParams{Capabilities: &api.PeerCapabilities{Resume: true}}, &res); err != nil {
		c.t.Fatalf("identify: %v", err)
	}
	if res.ResumeToken == "" {
		c.t.Fatal("identify over the socket returned no resume token")
	}
	return res.ResumeToken
}

func (c *sockClient) resume(token string, lastSeq uint64) (string, []sockMsg, error) {
	c.t.Helper()
	var res api.ChannelResumeResult
	notes, err := c.call(api.MethodChannelResume, api.ChannelResumeParams{Token: token, LastSeq: lastSeq}, &res)
	return res.Token, notes, err
}

// notesUntil reads notifications until it has n of method, and returns those.
func (c *sockClient) notesUntil(method string, n int) []sockMsg {
	c.t.Helper()
	var out []sockMsg
	deadline := time.After(5 * time.Second)
	for len(out) < n {
		select {
		case m := <-c.in:
			if m.method == method && !m.reply {
				out = append(out, m)
			}
		case <-deadline:
			c.t.Fatalf("got %d %s notes, want %d", len(out), method, n)
		}
	}
	return out
}

// notesBefore pings and returns the notifications of method read before the
// reply: every one the node sent before it served the ping.
func (c *sockClient) notesBefore(method string) []sockMsg {
	c.t.Helper()
	notes, err := c.call(api.MethodPing, nil, nil)
	if err != nil {
		c.t.Fatalf("ping: %v", err)
	}
	var out []sockMsg
	for _, m := range notes {
		if m.method == method {
			out = append(out, m)
		}
	}
	return out
}

// socketSessions returns the live sessions a local socket connection holds.
func (st *sessionStore) socketSessions() []*linkSession {
	st.mu.Lock()
	all := make([]*linkSession, 0, len(st.byToken))
	for _, s := range st.byToken {
		all = append(all, s)
	}
	st.mu.Unlock()
	var out []*linkSession
	for _, s := range all {
		s.mu.Lock()
		if _, ok := s.sink.(*socketSink); ok {
			out = append(out, s)
		}
		s.mu.Unlock()
	}
	return out
}

func (s *linkSession) detached() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.ended && s.sink == nil
}

func isResumeRefused(err error) bool {
	var rpcErr *api.RPCError
	return errors.As(err, &rpcErr) && rpcErr.Code == api.CodeInvalidRequest && rpcErr.Message == "resume refused"
}

// A relay client's session resumes over the socket (owner link), replays after
// the reply with seq on the wire, and resumes back onto the relay channel once
// the socket drops.
func TestSocketSessionResumeFromRelay(t *testing.T) {
	rig := newResumeRig(t, nil, map[string]string{"c1": "h1"})
	a := rig.relay["c1"]
	tok := a.identify(true)
	s := rig.session("c1")
	base := s.lastSeq()
	noteN(t, s, "test.note", 0, 3)

	sc := dialSocket(t, rig.d)
	own := rig.d.sessions.lookup(sc.identify())
	tok, notes, err := sc.resume(tok, base+1)
	if err != nil {
		t.Fatalf("resume over the socket: %v", err)
	}
	for _, n := range notes {
		if n.method == "test.note" {
			t.Fatalf("replay preceded the resume reply: %+v", notes)
		}
	}
	got := sc.notesUntil("test.note", 2)
	if got[0].seq != base+2 || got[1].seq != base+3 {
		t.Fatalf("replayed %+v, want seqs %d,%d", got, base+2, base+3)
	}
	if !sessionDone(own) {
		t.Fatal("socket's own session survived the resume")
	}
	noteN(t, s, "test.live", 0, 1)
	if live := sc.notesBefore("test.live"); len(live) != 1 || live[0].seq != base+4 {
		t.Fatalf("live notes over the socket = %+v, want seq %d", live, base+4)
	}
	if n := a.notes("test.live", 100*time.Millisecond); len(n) != 0 {
		t.Fatalf("relay channel still gets the moved session's notes: %v", seqsOf(n))
	}

	sc.peer.Close()
	waitFor(t, s.detached)
	m, _ := a.resume(tok, s.lastSeq())
	resumed(t, m)
}

// A session created on the socket is an owner session: a relay channel may
// not take it, another socket connection may.
func TestSocketSessionNotResumableOnRelay(t *testing.T) {
	rig := newResumeRig(t, nil, map[string]string{"c1": "h1"})
	a := rig.relay["c1"]
	a.identify(true)
	sc := dialSocket(t, rig.d)
	tok := sc.identify()
	s := rig.d.sessions.lookup(tok)

	m, _ := a.resume(tok, s.lastSeq())
	refused(t, m)
	if sessionDone(s) {
		t.Fatal("refused resume ended the socket session")
	}

	other := dialSocket(t, rig.d)
	other.identify()
	if _, _, err := other.resume(tok, s.lastSeq()); err != nil {
		t.Fatalf("resume onto another socket connection: %v", err)
	}
}

// A socket whose client declared resume detaches its session on disconnect;
// one that did not ends it at once.
func TestSocketDisconnectDetaches(t *testing.T) {
	d := newE2ETestNode(t)
	sc := dialSocket(t, d)
	tok := sc.identify()
	s := d.sessions.lookup(tok)
	sc.peer.Close()
	waitFor(t, s.detached)
	if d.sessions.lookup(tok) != s {
		t.Fatal("detached socket session not held for resume")
	}

	plain := dialSocket(t, d)
	if _, err := plain.call(api.MethodPing, nil, nil); err != nil {
		t.Fatalf("ping: %v", err)
	}
	// A ping is answered before the connection's session is created.
	var held []*linkSession
	waitFor(t, func() bool { held = d.sessions.socketSessions(); return len(held) == 1 })
	plain.peer.Close()
	waitFor(t, func() bool { return sessionDone(held[0]) })
}

// channel.end over the socket ends its session now.
func TestSocketChannelEnd(t *testing.T) {
	d := newE2ETestNode(t)
	sc := dialSocket(t, d)
	s := d.sessions.lookup(sc.identify())
	if _, err := sc.call(api.MethodChannelEnd, nil, nil); err != nil {
		t.Fatalf("channel.end: %v", err)
	}
	if !sessionDone(s) {
		t.Fatal("channel.end left the socket session running")
	}
}

// channel.resume and channel.end reach their handlers over a relay client
// channel (remoteDispatch) and a node-opened channel (peerDispatch).
func TestChannelMethodsReachRelayDispatch(t *testing.T) {
	d := newE2ETestNode(t)
	cch, client, fromNode, cleanup := e2eNodePair(t, d)
	defer cleanup()
	_, rpcErr := callOver(t, cch, client, fromNode, d.id, api.MethodChannelResume, mustJSON(api.ChannelResumeParams{Token: "x"}))
	if rpcErr == nil || !isResumeRefused(rpcErr) {
		t.Fatalf("channel.resume over a client channel: %v, want resume refused", rpcErr)
	}
	if _, rpcErr := callOver(t, cch, client, fromNode, d.id, api.MethodChannelEnd, nil); rpcErr != nil {
		t.Fatalf("channel.end over a client channel: %v", rpcErr)
	}

	forModes(t, func(t *testing.T, e2ee bool) {
		a, _ := twoNodes(t, e2ee)
		err := a.peers.Load().call(peerCtx(t), "b", api.MethodChannelResume, api.ChannelResumeParams{Token: "x"}, nil)
		if !isResumeRefused(err) {
			t.Fatalf("channel.resume over a node-opened channel: %v, want resume refused", err)
		}
		if err := a.peers.Load().call(peerCtx(t), "b", api.MethodChannelEnd, nil, nil); err != nil {
			t.Fatalf("channel.end over a node-opened channel: %v", err)
		}
	})
}

// Every notification after the identify reply that declared resume carries a
// seq, with no gaps, however Notify races the identify.
func TestSocketIdentifyResumeNumbersLaterNotes(t *testing.T) {
	for range 20 {
		d := newE2ETestNode(t)
		sc := dialSocket(t, d)
		if _, err := sc.call(api.MethodPing, nil, nil); err != nil {
			t.Fatalf("ping: %v", err)
		}
		var s *linkSession
		waitFor(t, func() bool {
			all := d.sessions.socketSessions()
			if len(all) == 1 {
				s = all[0]
			}
			return s != nil
		})
		stop := make(chan struct{})
		noted := make(chan struct{})
		go func() {
			defer close(noted)
			for {
				select {
				case <-stop:
					return
				default:
					_ = s.Notify("test.race", json.RawMessage(`{}`))
				}
			}
		}()
		sc.identify()
		close(stop)
		<-noted
		// Every Notify has returned, so its send is on the wire before the
		// ping goes out.
		after := sc.notesBefore("test.race")
		var prev uint64
		for i, n := range after {
			if n.seq == 0 || (i > 0 && n.seq != prev+1) {
				t.Fatalf("note %d after the identify reply has seq %d (prev %d)", i, n.seq, prev)
			}
			prev = n.seq
		}
		sc.peer.Close()
	}
}
