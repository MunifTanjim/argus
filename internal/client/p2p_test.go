package client

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/clienttoken"
	"github.com/MunifTanjim/argus/internal/e2e"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/tailnet"
)

// noWatcher keeps a test client from watching the machine's tailscaled.
func noWatcher() tailnet.Watcher { return nil }

func init() {
	systemWatcher = noWatcher
	p2pRetryInterval = 300 * time.Millisecond
	// A short interval finds a dead link fast; the timeout stays long enough
	// that a starved -race run does not close a live one.
	p2pKeepaliveInterval = 300 * time.Millisecond
	p2pKeepaliveTimeout = 2 * time.Second
}

func alwaysDialable(_ context.Context, host string) (netip.Addr, error) {
	ip, err := netip.ParseAddr(host)
	return ip, err
}

// freezeConn stops delivering reads once frozen, so the far end's pings go
// unanswered: a half-open link.
type freezeConn struct {
	net.Conn
	frozen *atomic.Bool
	closed chan struct{}
	once   sync.Once
}

func (c *freezeConn) Read(b []byte) (int, error) {
	if c.frozen.Load() {
		<-c.closed
		return 0, net.ErrClosed
	}
	return c.Conn.Read(b)
}

func (c *freezeConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return c.Conn.Close()
}

// directConnState is one connection to the fake direct listener.
type directConnState struct {
	peer   *api.Peer
	mu     sync.Mutex // serializes sealing between the read loop and notify
	ch     *api.Channel
	chanID string
	sess   atomic.Pointer[fakeSess] // with link sessions: the channel's
}

// fakeDirect is a node's direct listener: Noise responder for key, then
// node.identify, sessions.list and echo over the sealed channel.
type fakeDirect struct {
	t      *testing.T
	nodeID string
	key    e2e.KeyPair
	srv    *httptest.Server
	url    string
	frozen atomic.Bool
	refuse atomic.Bool
	mute   atomic.Bool // ignore every frame: the handshake never answers

	mu       sync.Mutex
	hold     chan struct{} // when set, dials wait on it before the upgrade
	listHold chan struct{} // when set, sessions.list replies wait on it, off the read loop
	// listHolds, when set, hold the nth sessions.list reply on
	// listHolds[n-1] instead of listHold.
	listHolds []chan struct{}
	openHold  chan struct{} // when set, terminal.open replies wait on it, off the read loop
	// openHolds, when set, hold the nth terminal.open reply on openHolds[n-1]
	// instead of openHold.
	openHolds []chan struct{}
	sessions  []session.Session
	conns     []*directConnState
	dials     int
	calls     map[string]int
	params    map[string][]json.RawMessage // per method, in arrival order
	order     []string                     // methods, in arrival order
	replies   map[string]json.RawMessage   // per method; default echoes params
	// fs is the node's link sessions, shared with its relay; nil for a node
	// without them.
	fs *fakeSessions
	// onCall, when set, runs as each call arrives, before it is answered.
	onCall func(method string)
	// resumeHold, when set, holds channel.resume on it before answering.
	resumeHold chan struct{}
}

func newFakeDirect(t *testing.T, n *fakeNode, sessions ...session.Session) *fakeDirect {
	t.Helper()
	d := &fakeDirect{t: t, nodeID: n.id, key: n.key, sessions: sessions, calls: map[string]int{}, fs: n.fs}
	d.srv = httptest.NewServer(http.HandlerFunc(d.serve))
	t.Cleanup(d.srv.Close)
	t.Cleanup(d.killAll)
	d.url = "ws" + strings.TrimPrefix(d.srv.URL, "http") + "/p2p"
	return d
}

func (d *fakeDirect) serve(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	d.dials++
	hold := d.hold
	d.mu.Unlock()
	if hold != nil {
		<-hold
	}
	if d.refuse.Load() || r.URL.Path != "/p2p" {
		http.Error(w, "busy", http.StatusServiceUnavailable)
		return
	}
	conn, err := api.AcceptWS(w, r)
	if err != nil {
		return
	}
	fc := &freezeConn{Conn: conn, frozen: &d.frozen, closed: make(chan struct{})}
	st := &directConnState{}
	// The peer reads frames before NewPeer returns; st.mu keeps them
	// waiting until st.peer is set.
	st.mu.Lock()
	st.peer = api.NewPeer(fc, api.PeerOptions{
		OnRelayFrame: func(p *api.Peer, f api.RelayFrame) { d.onFrame(st, p, f) },
	})
	st.mu.Unlock()
	d.mu.Lock()
	d.conns = append(d.conns, st)
	d.mu.Unlock()
}

var directChanIDRe = regexp.MustCompile(`^p[0-9a-f]{16}$`)

func (d *fakeDirect) onFrame(st *directConnState, p *api.Peer, f api.RelayFrame) {
	if d.mute.Load() {
		return
	}
	st.mu.Lock()
	after := d.onFrameLocked(st, p, f)
	st.mu.Unlock()
	if after != nil {
		after()
	}
}

// onFrameLocked handles f with st.mu held. With link sessions, the rest is
// left to the func it returns, run after st.mu is released.
func (d *fakeDirect) onFrameLocked(st *directConnState, p *api.Peer, f api.RelayFrame) func() {
	if f.Method == api.MethodE2EHandshake {
		if !directChanIDRe.MatchString(f.Route.ChanID) {
			d.t.Errorf("direct chan id %q, want p + 16 lowercase hex", f.Route.ChanID)
			go p.Close()
			return nil
		}
		msg1, err := api.HandshakeFromFrame(f)
		if err != nil {
			return nil
		}
		sess, _, msg2, err := e2e.Respond(d.key, api.ChannelPrologue(d.nodeID, f.Route.ChanID), msg1)
		if err != nil {
			go p.Close()
			return nil
		}
		st.ch = api.NewChannel(f.Route.ChanID, sess)
		st.chanID = f.Route.ChanID
		hf, _ := api.MarshalHandshakeFrame(f.Route.ChanID, msg2)
		_ = p.SendRawFrame(api.EncodingJSON, hf)
		// A real node streams its session snapshot right after msg2.
		d.mu.Lock()
		snap := append([]session.Session(nil), d.sessions...)
		d.mu.Unlock()
		var notes []json.RawMessage
		for _, s := range snap {
			b, _ := json.Marshal(registry.Event{Type: registry.EventAdded, Session: s})
			notes = append(notes, b)
		}
		if d.fs != nil {
			return func() {
				s := d.fs.open(st, d.sender(st))
				st.sess.Store(s)
				for _, b := range notes {
					d.fs.notify(s, api.MethodSessionEvent, b)
				}
			}
		}
		for _, b := range notes {
			nf, _ := st.ch.SealNotificationFrame(api.EncodingJSON, api.MethodSessionEvent, api.RouteHeader{}, b)
			_ = p.SendRawFrame(api.EncodingJSON, nf)
		}
		return nil
	}
	if st.ch == nil {
		return nil
	}
	params, err := st.ch.OpenParams(f)
	if err != nil {
		return nil
	}
	d.mu.Lock()
	d.calls[f.Method]++
	d.order = append(d.order, f.Method)
	if d.params == nil {
		d.params = map[string][]json.RawMessage{}
	}
	d.params[f.Method] = append(d.params[f.Method], params)
	reply, canned := d.replies[f.Method]
	openHold := d.openHold
	if n := d.calls[f.Method]; f.Method == api.MethodTerminalOpen && n <= len(d.openHolds) {
		openHold = d.openHolds[n-1]
	}
	resumeHold := d.resumeHold
	onCall := d.onCall
	listHold := d.listHold
	if n := d.calls[f.Method]; f.Method == api.MethodSessionsList && n <= len(d.listHolds) {
		listHold = d.listHolds[n-1]
	}
	d.mu.Unlock()
	if onCall != nil {
		onCall(f.Method)
	}
	respond := func(result json.RawMessage, rpcErr *api.RPCError) {
		st.mu.Lock()
		defer st.mu.Unlock()
		rf, _ := st.ch.SealResponseFrame(api.EncodingJSON, f.ID, result, rpcErr)
		_ = p.SendRawFrame(api.EncodingJSON, rf)
	}
	if f.Method == api.MethodTerminalOpen && openHold != nil {
		go func() {
			<-openHold
			respond(params, nil)
		}()
		return nil
	}
	if f.Method == api.MethodSessionsList && listHold != nil {
		go func() {
			<-listHold
			respond(d.handleDefault(f.Method, params), nil)
		}()
		return nil
	}
	serve := func() {
		var result json.RawMessage
		switch {
		case canned:
			result = reply
		default:
			result = d.handleDefault(f.Method, params)
			if result == nil {
				return
			}
		}
		respond(result, nil)
	}
	if d.fs == nil {
		return serve
	}
	return func() {
		sess := st.sess.Load()
		switch f.Method {
		case api.MethodNodeIdentify:
			base := reply
			if !canned {
				base = d.handleDefault(f.Method, params)
			}
			var res api.IdentifyResult
			_ = json.Unmarshal(base, &res)
			res.ResumeToken = d.fs.identify(sess, params)
			b, _ := json.Marshal(res)
			respond(b, nil)
		case api.MethodChannelResume, api.MethodChannelEnd:
			if f.Method == api.MethodChannelResume && resumeHold != nil {
				<-resumeHold
			}
			d.fs.serve(sess, st, d.sender(st), f.Method, params, respond, st.sess.Store)
		default:
			serve()
		}
	}
}

// sender seals session notifications onto st.
func (d *fakeDirect) sender(st *directConnState) func(string, uint64, json.RawMessage) {
	return func(method string, seq uint64, params json.RawMessage) {
		st.mu.Lock()
		defer st.mu.Unlock()
		_ = st.peer.SendRawFrame(api.EncodingJSON, sealNote(st.ch, method, seq, params))
	}
}

// handleDefault answers the methods every fake direct node serves; nil leaves
// the request unanswered.
func (d *fakeDirect) handleDefault(method string, params json.RawMessage) json.RawMessage {
	var result json.RawMessage
	switch method {
	case api.MethodNodeIdentify:
		result, _ = json.Marshal(api.IdentifyResult{ID: d.nodeID, Capabilities: api.NodeCapabilities{P2P: true}, IdentityPubKey: base64.StdEncoding.EncodeToString(d.key.Public)})
	case api.MethodSessionsList:
		d.mu.Lock()
		result, _ = json.Marshal(d.sessions)
		d.mu.Unlock()
	case "test.block":
		return nil // never answered
	default:
		result = params
	}
	return result
}

func (d *fakeDirect) methods() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.order...)
}

func (d *fakeDirect) paramsOf(method string) []json.RawMessage {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]json.RawMessage(nil), d.params[method]...)
}

// notify sends a sealed notification on every live direct connection. Like
// the node, it sends link-scoped notifications unnumbered and out of the session.
func (d *fakeDirect) notify(method string, params any) {
	b, _ := json.Marshal(params)
	d.mu.Lock()
	conns := append([]*directConnState(nil), d.conns...)
	d.mu.Unlock()
	for _, st := range conns {
		if d.fs != nil && !api.IsLinkScoped(method) {
			if sess := st.sess.Load(); sess != nil {
				d.fs.notify(sess, method, b)
			}
			continue
		}
		st.mu.Lock()
		if st.ch != nil {
			nf, _ := st.ch.SealNotificationFrame(api.EncodingJSON, method, api.RouteHeader{}, b)
			_ = st.peer.SendRawFrame(api.EncodingJSON, nf)
		}
		st.mu.Unlock()
	}
}

func (d *fakeDirect) killAll() {
	d.mu.Lock()
	conns := append([]*directConnState(nil), d.conns...)
	d.mu.Unlock()
	for _, st := range conns {
		st.peer.Close()
	}
}

func (d *fakeDirect) dialCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.dials
}

func (d *fakeDirect) callCount(method string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.calls[method]
}

func (d *fakeDirect) chanIDs() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []string
	for _, st := range d.conns {
		st.mu.Lock()
		out = append(out, st.chanID)
		st.mu.Unlock()
	}
	return out
}

func (d *fakeDirect) lastConn() *directConnState {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.conns) == 0 {
		return nil
	}
	return d.conns[len(d.conns)-1]
}

// sealRelayNote sends a notification on n's relay channel, as the node would:
// with link sessions, through the relay channel's session, which a resume
// may have moved to another link.
func (g *fakeMultiGateway) sealRelayNote(n *fakeNode, method string, params any) {
	b, _ := json.Marshal(params)
	if n.fs != nil {
		n.fs.notify(n.sess.Load(), method, b)
		return
	}
	g.sendMu.Lock()
	defer g.sendMu.Unlock()
	nf, _ := n.ch.SealNotificationFrame(api.EncodingJSON, method, api.RouteHeader{}, b)
	_ = g.peer.SendRawFrame(api.EncodingJSON, nf)
}

// replyRelay answers a silent request on n's relay channel.
func (g *fakeMultiGateway) replyRelay(n *fakeNode, id *json.RawMessage, result json.RawMessage) {
	g.sendMu.Lock()
	defer g.sendMu.Unlock()
	rf, _ := n.ch.SealResponseFrame(api.EncodingJSON, id, result, nil)
	_ = g.peer.SendRawFrame(api.EncodingJSON, rf)
}

func (g *fakeMultiGateway) silentIDs(n *fakeNode) []*json.RawMessage {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]*json.RawMessage(nil), n.silentIDs...)
}

func (g *fakeMultiGateway) relayOpenCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.relayOpens
}

// p2pNode is a relay node that serves sessions.list from sessions, advertises
// p2p and points its roster endpoint at a fake direct listener.
func p2pNode(t *testing.T, id string, sessions ...session.Session) (*fakeNode, *fakeDirect) {
	t.Helper()
	n := newLifecycleNode(t, id, sessions[0].ID)
	list, _ := json.Marshal(sessions)
	n.handle = func(method string, params json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote) {
		if method == api.MethodSessionsList {
			return list, nil, nil
		}
		return params, nil, nil
	}
	n.p2pCap = true
	n.fs = newFakeSessions()
	d := newFakeDirect(t, n, sessions...)
	n.endpoints = []string{d.url}
	return n, d
}

type p2pSetup struct {
	g *fakeMultiGateway
	n *fakeNode
	d *fakeDirect
	c *E2EClient
}

func connectP2P(t *testing.T, gatewayP2P bool, mutate func(*fakeNode, *fakeDirect)) p2pSetup {
	t.Helper()
	n, d := p2pNode(t, "n1", session.Session{ID: "argus:%1", Agent: "claude"})
	if mutate != nil {
		mutate(n, d)
	}
	g, conn := newFakeMultiGateway(t, n)
	g.p2p = gatewayP2P
	t.Cleanup(func() { g.peer.Close() })
	c, err := NewE2EClient(conn)
	if err != nil {
		t.Fatalf("NewE2EClient: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	if err := c.Connect(); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	awaitSessionEventFor(t, c, "n1")
	awaitPath(t, c.Paths(), NodePath{NodeID: "n1", Via: "gateway"}) // the relay open
	return p2pSetup{g: g, n: n, d: d, c: c}
}

func awaitPath(t *testing.T, paths <-chan NodePath, want NodePath) {
	t.Helper()
	select {
	case p := <-paths:
		if p != want {
			t.Fatalf("path = %+v, want %+v", p, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("no path change to %+v", want)
	}
}

func noPath(t *testing.T, paths <-chan NodePath, wait time.Duration) {
	t.Helper()
	select {
	case p := <-paths:
		t.Fatalf("unexpected path change %+v", p)
	case <-time.After(wait):
	}
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// drainEvents returns every event that arrives within wait.
func drainEvents(c *E2EClient, wait time.Duration) []api.Notification {
	var out []api.Notification
	deadline := time.After(wait)
	for {
		select {
		case n := <-c.Events():
			out = append(out, n)
		case <-deadline:
			return out
		}
	}
}

func sessionEvents(t *testing.T, notes []api.Notification) []registry.Event {
	t.Helper()
	var out []registry.Event
	for _, n := range notes {
		if n.Method != api.MethodSessionEvent {
			continue
		}
		var ev registry.Event
		if err := json.Unmarshal(n.Params, &ev); err != nil {
			t.Fatalf("decode session.event: %v", err)
		}
		out = append(out, ev)
	}
	return out
}

func TestUpgradesToTCP(t *testing.T) {
	s := connectP2P(t, true, nil)
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})

	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	if got := s.c.NodeVias()["n1"]; got != "tcp" {
		t.Fatalf("via = %q, want tcp", got)
	}
	if ids := s.d.chanIDs(); len(ids) != 1 || !directChanIDRe.MatchString(ids[0]) {
		t.Fatalf("direct chan ids = %v", ids)
	}
	if s.d.callCount(api.MethodNodeIdentify) != 1 {
		t.Fatal("node.identify not sent on the direct link")
	}
	before := s.d.callCount(api.MethodSessionsList)
	var list []session.Session
	if err := s.c.Call(api.MethodSessionsList, nil, &list); err != nil {
		t.Fatalf("sessions.list: %v", err)
	}
	if len(list) != 1 || list[0].ID != session.CompositeID("n1", "argus:%1") {
		t.Fatalf("sessions = %+v", list)
	}
	if s.d.callCount(api.MethodSessionsList) != before+1 {
		t.Fatal("sessions.list did not travel over the direct link")
	}
	// The relay is released once the switch settles.
	select {
	case got := <-s.g.relayClosed:
		if got != "c1" {
			t.Fatalf("relay.close for %q, want c1", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("relay not closed after the switch")
	}
}

func TestDirectDropFallsBackToRelay(t *testing.T) {
	s := connectP2P(t, true, nil)
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	drainEvents(s.c, 100*time.Millisecond)

	s.d.refuse.Store(true)
	s.d.killAll()
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "gateway"})
	if got := s.c.NodeVias()["n1"]; got != "gateway" {
		t.Fatalf("via = %q, want gateway", got)
	}
	for _, ev := range sessionEvents(t, drainEvents(s.c, 200*time.Millisecond)) {
		if ev.Session.Offline || ev.Type == registry.EventRemoved {
			t.Fatalf("fallback surfaced %s offline=%v for %s", ev.Type, ev.Session.Offline, ev.Session.ID)
		}
	}
	var list []session.Session
	if err := s.c.Call(api.MethodSessionsList, nil, &list); err != nil || len(list) != 1 {
		t.Fatalf("sessions.list over relay = %+v, %v", list, err)
	}
	if s.g.relayOpenCount() != 2 {
		t.Fatalf("relay.open count = %d, want 2", s.g.relayOpenCount())
	}
}

// A relay.closed for the relay a switch replaced, still held open by a
// pending call, closes only that relay: the call fails now, and the node
// stays on its direct link, neither lost nor reopened.
func TestRelayClosedForReplacedRelayKeepsDirect(t *testing.T) {
	s := connectP2P(t, true, func(n *fakeNode, _ *fakeDirect) {
		n.silent = map[string]bool{"test.hang": true}
	})
	// A call left pending on the relay keeps it open past the switch.
	hung := make(chan error, 1)
	go func() { hung <- s.c.callNode("n1", "test.hang", nil, nil) }()
	waitUntil(t, "pending relay call", func() bool { return len(s.g.silentIDs(s.n)) == 1 })
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	s.c.mu.Lock()
	old := s.c.byChanID["c1"]
	s.c.mu.Unlock()
	if old == nil {
		t.Fatal("replaced relay c1 not held open by its pending call")
	}

	_ = s.g.peer.Notify(api.MethodRelayClosed, api.RelayCloseParams{ChanID: "c1"})
	// The client's read loop handles the notice before this reply.
	if err := s.c.peer.Call(api.MethodNodesList, nil, nil); err != nil {
		t.Fatalf("nodes.list: %v", err)
	}
	select {
	case <-old.done:
	default:
		t.Fatal("dropped relay c1 still open")
	}
	select {
	case p := <-s.c.Paths():
		t.Fatalf("unexpected path change %+v", p)
	default:
	}
	if err := <-hung; err == nil {
		t.Fatal("call on the dropped relay succeeded")
	}
	if got := s.c.NodeVias()["n1"]; got != "tcp" {
		t.Fatalf("via = %q, want tcp", got)
	}
	if n := s.g.relayOpenCount(); n != 1 {
		t.Fatalf("relay.open count = %d, want 1: the node was reopened", n)
	}
	select {
	case got := <-s.g.relayClosed:
		t.Fatalf("relay.close for %q, which the gateway released", got)
	default:
	}
	var list []session.Session
	if err := s.c.Call(api.MethodSessionsList, nil, &list); err != nil || len(list) != 1 {
		t.Fatalf("sessions.list over tcp = %+v, %v", list, err)
	}
}

// A relay.closed for the standby relay a fallback is identifying on closes
// it: the fallback fails now instead of at the call timeout, and the node,
// whose direct link is dead, is left without a link.
func TestRelayClosedForStandbyRelayFailsFallback(t *testing.T) {
	s := connectP2P(t, true, nil)
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})

	s.g.mu.Lock()
	s.n.silent = map[string]bool{api.MethodNodeIdentify: true}
	s.g.mu.Unlock()
	s.d.refuse.Store(true)
	s.d.killAll()
	waitUntil(t, "identify on the standby relay", func() bool { return len(s.g.silentIDs(s.n)) == 1 })
	s.c.mu.Lock()
	standby := s.c.byChanID["c2"]
	s.c.mu.Unlock()
	if standby == nil || !standby.standby {
		t.Fatalf("c2 = %+v, want the standby relay", standby)
	}

	_ = s.g.peer.Notify(api.MethodRelayClosed, api.RelayCloseParams{ChanID: "c2"})
	// The client's read loop handles the notice before this reply.
	if err := s.c.peer.Call(api.MethodNodesList, nil, nil); err != nil {
		t.Fatalf("nodes.list: %v", err)
	}
	select {
	case <-standby.done:
	default:
		t.Fatal("dropped standby relay c2 still open")
	}
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1"})
	if _, ok := s.c.NodeVias()["n1"]; ok {
		t.Fatal("node still has a link after its fallback failed")
	}
}

// A switch that resumes the session surfaces no session events: the mirror
// carries on as it was. A call left pending on the old link still returns
// there, and the old link closes once it has.
func TestSwitchNoFlickerNoDuplicates(t *testing.T) {
	s := connectP2P(t, true, func(n *fakeNode, d *fakeDirect) {
		n.silent = map[string]bool{"test.hang": true}
		d.sessions = []session.Session{{ID: "argus:%2", Agent: "claude"}}
	})
	s.g.sealRelayNote(s.n, api.MethodSessionEvent, registry.Event{Type: registry.EventAdded, Session: session.Session{ID: "argus:%3", Agent: "claude"}})
	awaitSessionEventFor(t, s.c, "n1")

	hung := make(chan error, 1)
	go func() { hung <- s.c.callNode("n1", "test.hang", nil, nil) }()
	waitUntil(t, "pending relay call", func() bool { return len(s.g.silentIDs(s.n)) == 1 })

	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	if evs := sessionEvents(t, drainEvents(s.c, 200*time.Millisecond)); len(evs) != 0 {
		t.Fatalf("switch surfaced session events: %+v", evs)
	}

	s.g.replyRelay(s.n, s.g.silentIDs(s.n)[0], json.RawMessage(`{}`))
	select {
	case err := <-hung:
		if err != nil {
			t.Fatalf("pending relay call: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pending relay call never returned")
	}
	select {
	case got := <-s.g.relayClosed:
		if got != "c1" {
			t.Fatalf("relay.close for %q, want c1", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("old relay not closed after its call settled")
	}
}

func TestUnreachableEndpointStaysOnRelay(t *testing.T) {
	s := connectP2P(t, true, func(n *fakeNode, d *fakeDirect) {
		// A closed port, and a non-WebSocket URL that must never be dialed.
		n.endpoints = []string{"ws://127.0.0.1:1/p2p", "http" + strings.TrimPrefix(d.url, "ws")}
	})
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	noPath(t, s.c.Paths(), time.Second)
	if got := s.c.NodeVias()["n1"]; got != "gateway" {
		t.Fatalf("via = %q, want gateway", got)
	}
	if s.d.dialCount() != 0 {
		t.Fatalf("non-ws endpoint dialed %d times", s.d.dialCount())
	}
}

func TestNoUpgradeWhenTailnetDown(t *testing.T) {
	s := connectP2P(t, true, nil)
	var asked atomic.Int32
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: func(context.Context, string) (netip.Addr, error) {
		asked.Add(1)
		return netip.Addr{}, errors.New("local tailscaled is not running")
	}})
	noPath(t, s.c.Paths(), time.Second)
	if asked.Load() < 2 {
		t.Fatalf("dialable asked %d times, want retries", asked.Load())
	}
	if s.d.dialCount() != 0 {
		t.Fatalf("dialed %d times with tailnet down", s.d.dialCount())
	}
}

func TestNoUpgradeWhenGatewayLacksP2P(t *testing.T) {
	s := connectP2P(t, false, nil)
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	noPath(t, s.c.Paths(), time.Second)
	if s.d.dialCount() != 0 {
		t.Fatalf("dialed %d times without gateway p2p", s.d.dialCount())
	}
}

func TestGatewayLossDropsDirect(t *testing.T) {
	s := connectP2P(t, true, nil)
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	conn := s.d.lastConn()

	s.g.peer.Close()
	select {
	case <-conn.peer.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("direct link survived gateway loss")
	}
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1"})
}

// A roster offline that lands while the fallback relay is opening accounts
// for the node once: no second Offline round, no restarted grace timer.
func TestFallbackRaceWithRosterOfflineLosesNodeOnce(t *testing.T) {
	s := connectP2P(t, true, nil)
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	drainEvents(s.c, 100*time.Millisecond)

	s.g.mu.Lock()
	s.g.relayOpenHook = func(count int) {
		if count == 2 { // the fallback relay
			s.g.emitNodeEvent(api.NodeEventOffline, s.n)
		}
	}
	s.g.mu.Unlock()
	s.d.refuse.Store(true)
	s.d.killAll()

	offline := 0
	for _, ev := range sessionEvents(t, drainEvents(s.c, time.Second)) {
		if ev.Session.Offline {
			offline++
		}
	}
	if offline != 1 {
		t.Fatalf("offline events = %d, want 1", offline)
	}
	if _, ok := s.c.NodeVias()["n1"]; ok {
		t.Fatal("offline node still has a link")
	}
	waitUntil(t, "fallback relay released", func() bool {
		s.c.mu.Lock()
		defer s.c.mu.Unlock()
		return len(s.c.byChanID) == 0
	})
}

// A node on tcp is reported on gateway and tcp again after a reconnect.
func TestReconnectReportsGatewayThenTCP(t *testing.T) {
	n, _ := p2pNode(t, "n1", session.Session{ID: "argus:%1", Agent: "claude"})
	var mu sync.Mutex
	var last *fakeMultiGateway
	dial := func(context.Context) (net.Conn, error) {
		g, conn := newFakeMultiGateway(t, n)
		g.p2p = true
		t.Cleanup(func() { g.peer.Close() })
		mu.Lock()
		last = g
		mu.Unlock()
		return conn, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c, err := NewReconnectingE2EClient(ctx, dial)
	if err != nil {
		t.Fatalf("NewReconnectingE2EClient: %v", err)
	}
	defer c.Close()
	c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	awaitPath(t, c.Paths(), NodePath{NodeID: "n1", Via: "gateway"})
	awaitPath(t, c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})

	mu.Lock()
	g := last
	mu.Unlock()
	g.peer.Close()
	awaitPath(t, c.Paths(), NodePath{NodeID: "n1", Via: "gateway"})
	for {
		select {
		case p := <-c.Paths():
			if p.Via == "tcp" {
				if got := c.NodeVias()["n1"]; got != "tcp" {
					t.Fatalf("via = %q, want tcp", got)
				}
				return
			}
			if p != (NodePath{NodeID: "n1", Via: "gateway"}) {
				t.Fatalf("unexpected path %+v", p)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("node not upgraded again after reconnect")
		}
	}
}

func TestRosterOfflineClosesDirect(t *testing.T) {
	s := connectP2P(t, true, nil)
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	conn := s.d.lastConn()
	opens := s.g.relayOpenCount()

	s.g.emitNodeEvent(api.NodeEventOffline, s.n)
	select {
	case <-conn.peer.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("direct link survived roster offline")
	}
	time.Sleep(500 * time.Millisecond)
	if _, ok := s.c.NodeVias()["n1"]; ok {
		t.Fatal("offline node still has a link")
	}
	if s.g.relayOpenCount() != opens {
		t.Fatal("offline node fell back to the relay")
	}
}

func TestEndpointOverrideFromConfig(t *testing.T) {
	var d *fakeDirect
	s := connectP2P(t, true, func(n *fakeNode, fd *fakeDirect) {
		n.endpoints = []string{"ws://127.0.0.1:1/p2p"}
		d = fd
	})
	// Viper lowercases map keys; the label is "n1-box", so key it upper-case
	// in the node's label to prove the match ignores case both ways.
	s.c.SetP2POptions(P2POptions{
		Enabled:   true,
		Endpoints: map[string][]string{"N1-BOX": {d.url}},
		dialable:  alwaysDialable,
	})
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	if d.dialCount() == 0 {
		t.Fatal("override endpoint not dialed")
	}
}

func TestInflightCallFailsOnDrop(t *testing.T) {
	s := connectP2P(t, true, nil)
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})

	errc := make(chan error, 1)
	go func() { errc <- s.c.callNode("n1", "test.block", nil, nil) }()
	waitUntil(t, "blocked call on the direct link", func() bool { return s.d.callCount("test.block") == 1 })
	s.d.refuse.Store(true)
	s.d.killAll()
	select {
	case err := <-errc:
		if err == nil {
			t.Fatal("in-flight call succeeded on a dropped link")
		}
	case <-time.After(callTimeout / 2):
		t.Fatal("in-flight call did not fail promptly on drop")
	}
	s.c.mu.Lock()
	n := len(s.c.pending)
	s.c.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d pending replies leaked", n)
	}
}

func TestKeepaliveDetectsDeadLink(t *testing.T) {
	s := connectP2P(t, true, nil)
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})

	s.d.refuse.Store(true)
	s.d.frozen.Store(true) // half-open: the node stops reading, nothing errors
	// Two missed pings of up to the keepalive timeout each, then the fallback.
	select {
	case p := <-s.c.Paths():
		if p != (NodePath{NodeID: "n1", Via: "gateway"}) {
			t.Fatalf("path = %+v, want gateway", p)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("dead link not detected")
	}
}

// Paths survives the reconnecting wrapper, next to States.
func TestPathsReportsVia(t *testing.T) {
	n, d := p2pNode(t, "n1", session.Session{ID: "argus:%1", Agent: "claude"})
	dial := func(context.Context) (net.Conn, error) {
		g, conn := newFakeMultiGateway(t, n)
		g.p2p = true
		t.Cleanup(func() { g.peer.Close() })
		return conn, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c, err := NewReconnectingE2EClient(ctx, dial)
	if err != nil {
		t.Fatalf("NewReconnectingE2EClient: %v", err)
	}
	defer c.Close()
	c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})

	awaitPath(t, c.Paths(), NodePath{NodeID: "n1", Via: "gateway"})
	awaitPath(t, c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	if got := c.NodeVias()["n1"]; got != "tcp" {
		t.Fatalf("via = %q, want tcp", got)
	}
	d.refuse.Store(true)
	d.killAll()
	awaitPath(t, c.Paths(), NodePath{NodeID: "n1", Via: "gateway"})
	if got := c.NodeVias()["n1"]; got != "gateway" {
		t.Fatalf("via = %q, want gateway", got)
	}
}

// A node lost while on tcp leaves the path state: a later gateway drop does
// not report it back on gateway.
func TestLostNodeNotReportedOnReconnect(t *testing.T) {
	n, _ := p2pNode(t, "n1", session.Session{ID: "argus:%1", Agent: "claude"})
	var mu sync.Mutex
	var gws []*fakeMultiGateway
	dial := func(context.Context) (net.Conn, error) {
		mu.Lock()
		defer mu.Unlock()
		var g *fakeMultiGateway
		var conn net.Conn
		if len(gws) == 0 {
			g, conn = newFakeMultiGateway(t, n)
		} else {
			g, conn = newFakeMultiGateway(t) // n1 is gone
		}
		g.p2p = true
		t.Cleanup(func() { g.peer.Close() })
		gws = append(gws, g)
		return conn, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c, err := NewReconnectingE2EClient(ctx, dial)
	if err != nil {
		t.Fatalf("NewReconnectingE2EClient: %v", err)
	}
	defer c.Close()
	c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	awaitPath(t, c.Paths(), NodePath{NodeID: "n1", Via: "gateway"})
	awaitPath(t, c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})

	mu.Lock()
	g := gws[0]
	mu.Unlock()
	g.emitNodeEvent(api.NodeEventOffline, n)
	awaitPath(t, c.Paths(), NodePath{NodeID: "n1"})

	g.peer.Close()
	waitUntil(t, "reconnect", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(gws) == 2
	})
	noPath(t, c.Paths(), time.Second)
}

// An upgrade still dialing when the node is lost must not switch the node's
// next relay channel: only the run started for that channel may.
func TestStaleUpgradeDoesNotSwapNewRelay(t *testing.T) {
	s := connectP2P(t, true, nil)
	hold := make(chan struct{})
	s.d.mu.Lock()
	s.d.hold = hold
	s.d.mu.Unlock()
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	waitUntil(t, "first dial", func() bool { return s.d.dialCount() == 1 })

	s.g.emitNodeEvent(api.NodeEventOffline, s.n)
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1"})
	s.g.emitNodeEvent(api.NodeEventOnline, s.n)
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "gateway"})
	waitUntil(t, "second dial", func() bool { return s.d.dialCount() == 2 })
	close(hold)

	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	noPath(t, s.c.Paths(), time.Second)
	if got := s.c.NodeVias()["n1"]; got != "tcp" {
		t.Fatalf("via = %q, want tcp", got)
	}
	live := 0
	s.d.mu.Lock()
	conns := append([]*directConnState(nil), s.d.conns...)
	s.d.mu.Unlock()
	for _, st := range conns {
		select {
		case <-st.peer.Done():
		default:
			live++
		}
	}
	if live != 1 {
		t.Fatalf("live direct links = %d, want 1", live)
	}
}

// An upgrade attempt that began before the node was lost, and reads the
// node's link only once the reopened relay is up, does not switch the node off
// it: the reopen still reports the node on the gateway and announces it.
func TestStaleUpgradeSkipsReopenedRelay(t *testing.T) {
	s := connectP2P(t, true, nil)
	entered, release, ended := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var first atomic.Bool
	try := func(string) func() {
		if !first.CompareAndSwap(false, true) {
			return func() {}
		}
		close(entered)
		<-release
		return func() { close(ended) }
	}
	s.c.hooks.upgradeTry = try
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("no upgrade attempt")
	}

	s.g.emitNodeEvent(api.NodeEventOffline, s.n)
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1"})
	// The stale attempt runs to its end once the reopened relay is up, before
	// the reopen reports it.
	var once sync.Once
	reopened := func(string) {
		once.Do(func() {
			close(release)
			<-ended
		})
	}
	s.c.hooks.afterOpenRelay = reopened
	s.g.emitNodeEvent(api.NodeEventOnline, s.n)
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "gateway"})
	awaitAnnounced(t, s.c, "n1")
}

// awaitNoAnnouncement reads the client's events up to the first one with
// method marker, which the test sends after what it checks, and fails on a
// node.event before it.
func awaitNoAnnouncement(t *testing.T, c *E2EClient, marker string) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case n := <-c.Events():
			switch n.Method {
			case api.MethodNodeEvent:
				t.Fatalf("unexpected node.event: %s", n.Params)
			case marker:
				return
			}
		case <-deadline:
			t.Fatalf("no %s reached the client", marker)
		}
	}
}

// A switch from the relay to tcp announces nothing: the node stayed open.
func TestSwitchToTCPDoesNotAnnounce(t *testing.T) {
	s := connectP2P(t, true, nil)
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	s.d.notify(api.MethodTranscriptDelta, api.TranscriptDelta{SubID: "marker"})
	awaitNoAnnouncement(t, s.c, api.MethodTranscriptDelta)
}

// A fallback that installs a new relay after the direct link drops announces
// nothing: the node stayed open.
func TestFallbackDoesNotAnnounce(t *testing.T) {
	s := connectP2P(t, true, nil)
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	s.d.refuse.Store(true)
	s.d.killAll()
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "gateway"})
	s.g.sealRelayNote(s.n, api.MethodTranscriptDelta, api.TranscriptDelta{SubID: "marker"})
	awaitNoAnnouncement(t, s.c, api.MethodTranscriptDelta)
}

// A node lost while its switch is still listing sessions is not reported on
// tcp after its empty Via, so a later gateway drop does not resurrect it.
func TestLostDuringSwitchNotReportedTCP(t *testing.T) {
	n, d := p2pNode(t, "n1", session.Session{ID: "argus:%1", Agent: "claude"})
	hold := make(chan struct{})
	d.mu.Lock()
	d.resumeHold = hold
	d.mu.Unlock()
	var mu sync.Mutex
	var gws []*fakeMultiGateway
	dial := func(context.Context) (net.Conn, error) {
		mu.Lock()
		defer mu.Unlock()
		var g *fakeMultiGateway
		var conn net.Conn
		if len(gws) == 0 {
			g, conn = newFakeMultiGateway(t, n)
		} else {
			g, conn = newFakeMultiGateway(t) // n1 is gone
		}
		g.p2p = true
		t.Cleanup(func() { g.peer.Close() })
		gws = append(gws, g)
		return conn, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c, err := NewReconnectingE2EClient(ctx, dial)
	if err != nil {
		t.Fatalf("NewReconnectingE2EClient: %v", err)
	}
	defer c.Close()
	c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	awaitPath(t, c.Paths(), NodePath{NodeID: "n1", Via: "gateway"})
	waitUntil(t, "switch resuming", func() bool { return d.callCount(api.MethodChannelResume) == 1 })

	mu.Lock()
	g := gws[0]
	mu.Unlock()
	g.emitNodeEvent(api.NodeEventOffline, n)
	awaitPath(t, c.Paths(), NodePath{NodeID: "n1"})
	close(hold)
	noPath(t, c.Paths(), 500*time.Millisecond)

	g.peer.Close()
	waitUntil(t, "reconnect", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(gws) == 2
	})
	noPath(t, c.Paths(), time.Second)
}

// recordConn keeps every byte read from the client.
type recordConn struct {
	net.Conn
	mu  *sync.Mutex
	buf *[]byte
}

func (c *recordConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	c.mu.Lock()
	*c.buf = append(*c.buf, b[:n]...)
	c.mu.Unlock()
	return n, err
}

// plainDirect is a plaintext node's /p2p listener: token.challenge,
// token.present, then a plain channel serving node.identify, sessions.list and
// echo. mode selects a misbehaving node.
type plainDirect struct {
	t      *testing.T
	nodeID string
	hash   string // the token hash the node holds
	mode   string // "", "wrongmac" or "close"
	refuse atomic.Bool
	srv    *httptest.Server
	url    string

	mu        sync.Mutex
	recv      []byte
	presented []string
	chanID    string
	nonce     string
	ch        *api.Channel
	peer      atomic.Pointer[api.Peer]
	calls     map[string]int
	sessions  []session.Session
	// identifyID is the id node.identify answers with; "" is nodeID.
	identifyID string
	// fs is the node's link sessions; sess is this listener's channel's.
	fs     *fakeSessions
	sess   atomic.Pointer[fakeSess]
	sendMu sync.Mutex // orders replies with session notifications
}

func newPlainDirect(t *testing.T, n *fakeNode, token string, sessions ...session.Session) *plainDirect {
	t.Helper()
	d := &plainDirect{t: t, nodeID: n.id, hash: clienttoken.HashToken(token), calls: map[string]int{}, sessions: sessions, fs: n.fs}
	d.srv = httptest.NewServer(http.HandlerFunc(d.serve))
	t.Cleanup(d.srv.Close)
	d.url = "ws" + strings.TrimPrefix(d.srv.URL, "http") + "/p2p"
	return d
}

func (d *plainDirect) serve(w http.ResponseWriter, r *http.Request) {
	if d.refuse.Load() {
		http.Error(w, "busy", http.StatusServiceUnavailable)
		return
	}
	conn, err := api.AcceptWS(w, r)
	if err != nil {
		return
	}
	rc := &recordConn{Conn: conn, mu: &d.mu, buf: &d.recv}
	p := api.NewPeer(rc, api.PeerOptions{
		OnRelayFrame: d.onFrame,
		Dispatch: func(_ context.Context, method string, params json.RawMessage) (any, error) {
			switch method {
			case api.MethodTokenChallenge:
				var p api.TokenChallengeParams
				_ = json.Unmarshal(params, &p)
				if d.mode == "close" {
					go d.closePeer()
					return nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: "not admitted"}
				}
				if want, _ := api.P2PTag(d.hash, p.Nonce); want != p.Tag {
					go d.closePeer()
					return nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: "not admitted"}
				}
				mac, _ := api.P2PMAC(d.hash, d.nodeID, p.ChanID, p.Nonce)
				if d.mode == "wrongmac" {
					mac, _ = api.P2PMAC(d.hash, d.nodeID, p.ChanID, p.Nonce+"x")
				}
				d.mu.Lock()
				d.chanID, d.nonce = p.ChanID, p.Nonce
				d.mu.Unlock()
				return api.TokenChallengeResult{MAC: mac}, nil
			case api.MethodTokenPresent:
				var p api.TokenPresentParams
				_ = json.Unmarshal(params, &p)
				d.mu.Lock()
				d.presented = append(d.presented, p.Token)
				d.mu.Unlock()
				return nil, nil
			}
			return nil, &api.RPCError{Code: api.CodeMethodNotFound, Message: "method not found"}
		},
	})
	d.peer.Store(p)
}

func (d *plainDirect) closePeer() {
	for d.peer.Load() == nil {
		time.Sleep(time.Millisecond)
	}
	d.peer.Load().Close()
}

func (d *plainDirect) onFrame(p *api.Peer, f api.RelayFrame) {
	d.mu.Lock()
	opened := false
	if d.ch == nil {
		if f.Route.ChanID != d.chanID || len(d.presented) == 0 {
			d.mu.Unlock()
			go p.Close()
			return
		}
		d.ch = api.NewPlainChannel(f.Route.ChanID)
		opened = true
	}
	ch := d.ch
	d.calls[f.Method]++
	sessions := d.sessions
	identifyID := d.identifyID
	d.mu.Unlock()
	send := func(method string, seq uint64, params json.RawMessage) {
		d.sendMu.Lock()
		defer d.sendMu.Unlock()
		_ = p.SendRawFrame(api.EncodingJSON, sealNote(ch, method, seq, params))
	}
	reply := func(result json.RawMessage, rpcErr *api.RPCError) {
		d.sendMu.Lock()
		defer d.sendMu.Unlock()
		rf, _ := ch.SealResponseFrame(api.EncodingJSON, f.ID, result, rpcErr)
		_ = p.SendRawFrame(api.EncodingJSON, rf)
	}
	if opened && d.fs != nil {
		d.sess.Store(d.fs.open(ch, send))
	}
	params, err := ch.OpenParams(f)
	if err != nil {
		return
	}
	var result json.RawMessage
	switch f.Method {
	case api.MethodNodeIdentify:
		id := identifyID
		if id == "" {
			id = d.nodeID
		}
		res := api.IdentifyResult{ID: id, Capabilities: api.NodeCapabilities{P2P: true}}
		if d.fs != nil {
			res.ResumeToken = d.fs.identify(d.sess.Load(), params)
		}
		result, _ = json.Marshal(res)
	case api.MethodChannelResume, api.MethodChannelEnd:
		if d.fs != nil {
			d.fs.serve(d.sess.Load(), ch, send, f.Method, params, reply, d.sess.Store)
			return
		}
		result = params
	case api.MethodSessionsList:
		result, _ = json.Marshal(sessions)
	case "test.block":
		return // never answered
	default:
		result = params
	}
	reply(result, nil)
}

func (d *plainDirect) received() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return string(d.recv)
}

func (d *plainDirect) callCount(method string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.calls[method]
}

const plainTestToken = "tok-secret-0123456789abcdef"

// connectPlainP2P connects a plaintext client to a relay node whose roster
// entry points at a plaintext direct listener.
func connectPlainP2P(t *testing.T, mode string) (*E2EClient, *plainDirect, *fakeMultiGateway) {
	t.Helper()
	n, _ := p2pNode(t, "n1", session.Session{ID: "argus:%1", Agent: "claude"})
	n.plaintext = true
	d := newPlainDirect(t, n, plainTestToken, session.Session{ID: "argus:%1", Agent: "claude"})
	d.mode = mode
	n.endpoints = []string{d.url}
	g, conn := newFakeMultiGateway(t, n)
	g.p2p = true
	t.Cleanup(func() { g.peer.Close() })
	c, err := NewE2EClientPlain(conn)
	if err != nil {
		t.Fatalf("NewE2EClientPlain: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	if err := c.Connect(); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	awaitPath(t, c.Paths(), NodePath{NodeID: "n1", Via: "gateway"})
	return c, d, g
}

func TestPlaintextUpgradesToTCP(t *testing.T) {
	c, d, g := connectPlainP2P(t, "")
	c.SetP2POptions(P2POptions{Enabled: true, Token: plainTestToken, dialable: alwaysDialable})

	awaitPath(t, c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	if got := c.NodeVias()["n1"]; got != "tcp" {
		t.Fatalf("via = %q, want tcp", got)
	}
	d.mu.Lock()
	presented := append([]string(nil), d.presented...)
	chanID := d.chanID
	d.mu.Unlock()
	if len(presented) != 1 || presented[0] != plainTestToken {
		t.Fatalf("presented tokens = %v", presented)
	}
	if !directChanIDRe.MatchString(chanID) {
		t.Fatalf("chan id %q, want p + 16 lowercase hex", chanID)
	}
	if d.callCount(api.MethodNodeIdentify) != 1 {
		t.Fatal("node.identify not sent on the direct link")
	}
	before := d.callCount(api.MethodSessionsList)
	var list []session.Session
	if err := c.Call(api.MethodSessionsList, nil, &list); err != nil {
		t.Fatalf("sessions.list: %v", err)
	}
	if len(list) != 1 || d.callCount(api.MethodSessionsList) != before+1 {
		t.Fatalf("sessions.list did not travel over the direct link: %+v", list)
	}
	select {
	case <-g.relayClosed:
	case <-time.After(10 * time.Second):
		t.Fatal("relay not closed after the switch")
	}
}

func TestPlaintextNeverSendsHash(t *testing.T) {
	c, d, _ := connectPlainP2P(t, "")
	c.SetP2POptions(P2POptions{Enabled: true, Token: plainTestToken, dialable: alwaysDialable})
	awaitPath(t, c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	if got := d.received(); !strings.Contains(got, plainTestToken) {
		t.Fatal("recorder did not see the token-bearing frame")
	}
	if got := d.received(); strings.Contains(got, d.hash) {
		t.Fatalf("token hash reached the wire: %s", got)
	}
}

func TestPlaintextNoTokenWithoutProof(t *testing.T) {
	for _, mode := range []string{"wrongmac", "close"} {
		t.Run(mode, func(t *testing.T) {
			c, d, _ := connectPlainP2P(t, mode)
			c.SetP2POptions(P2POptions{Enabled: true, Token: plainTestToken, dialable: alwaysDialable})
			noPath(t, c.Paths(), time.Second)
			if got := c.NodeVias()["n1"]; got != "gateway" {
				t.Fatalf("via = %q, want gateway", got)
			}
			if got := d.received(); got == "" || strings.Contains(got, plainTestToken) || strings.Contains(got, d.hash) {
				t.Fatalf("token or hash on the wire (or nothing received): %q", got)
			}
			d.mu.Lock()
			defer d.mu.Unlock()
			if len(d.presented) != 0 {
				t.Fatalf("token presented: %v", d.presented)
			}
		})
	}
}

func TestPlaintextNoUpgradeWhenTailnetDown(t *testing.T) {
	c, d, _ := connectPlainP2P(t, "")
	var asked atomic.Int32
	c.SetP2POptions(P2POptions{Enabled: true, Token: plainTestToken, dialable: func(context.Context, string) (netip.Addr, error) {
		asked.Add(1)
		return netip.Addr{}, errors.New("local tailscaled is not running")
	}})
	noPath(t, c.Paths(), time.Second)
	if asked.Load() < 2 {
		t.Fatalf("dialable asked %d times, want retries", asked.Load())
	}
	if got := d.received(); got != "" {
		t.Fatalf("dialed with tailnet down: %q", got)
	}
}

func TestPlaintextDropFallsBackToRelay(t *testing.T) {
	c, d, _ := connectPlainP2P(t, "")
	c.SetP2POptions(P2POptions{Enabled: true, Token: plainTestToken, dialable: alwaysDialable})
	awaitPath(t, c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	drainEvents(c, 100*time.Millisecond)

	errc := make(chan error, 1)
	go func() { errc <- c.callNode("n1", "test.block", nil, nil) }()
	waitUntil(t, "blocked call on the direct link", func() bool { return d.callCount("test.block") == 1 })

	d.refuse.Store(true)
	d.peer.Load().Close()
	select {
	case err := <-errc:
		if err == nil {
			t.Fatal("in-flight call succeeded on a dropped link")
		}
	case <-time.After(callTimeout / 2):
		t.Fatal("in-flight call did not fail promptly on drop")
	}
	awaitPath(t, c.Paths(), NodePath{NodeID: "n1", Via: "gateway"})
	noPath(t, c.Paths(), time.Second)
	if got := c.NodeVias()["n1"]; got != "gateway" {
		t.Fatalf("via = %q, want gateway", got)
	}
	for _, ev := range sessionEvents(t, drainEvents(c, 200*time.Millisecond)) {
		if ev.Session.Offline || ev.Type == registry.EventRemoved {
			t.Fatalf("fallback surfaced %s offline=%v for %s", ev.Type, ev.Session.Offline, ev.Session.ID)
		}
	}
	var list []session.Session
	if err := c.Call(api.MethodSessionsList, nil, &list); err != nil || len(list) != 1 {
		t.Fatalf("sessions.list over relay = %+v, %v", list, err)
	}
	c.mu.Lock()
	n := len(c.pending)
	c.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d pending replies leaked", n)
	}
}

// captureLog sends the standard logger to a buffer for the test.
func captureLog(t *testing.T) *syncBuffer {
	t.Helper()
	var logs syncBuffer
	prev := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(prev) })
	return &logs
}

// A direct endpoint serving another node, or the node under a key other than
// the one pinned for it, is closed: the node stays on the relay and the
// reason is logged once.
func TestTCPIdentifyMismatchStaysOnRelay(t *testing.T) {
	cases := []struct {
		name string
		res  func(d *fakeDirect) api.IdentifyResult
		want string
	}{
		{"node", func(d *fakeDirect) api.IdentifyResult {
			return api.IdentifyResult{ID: "n2", IdentityPubKey: base64.StdEncoding.EncodeToString(d.key.Public)}
		}, `served node "n2", expected "n1"`},
		{"key", func(*fakeDirect) api.IdentifyResult {
			return api.IdentifyResult{ID: "n1", IdentityPubKey: base64.StdEncoding.EncodeToString(mustKP(t).Public)}
		}, `served node "n1" under an identity key other than the one pinned for it`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLog(t)
			s := connectP2P(t, true, func(_ *fakeNode, d *fakeDirect) {
				res, _ := json.Marshal(tc.res(d))
				d.replies = map[string]json.RawMessage{api.MethodNodeIdentify: res}
			})
			s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
			waitUntil(t, "mismatch logged", func() bool { return strings.Contains(logs.String(), tc.want) })
			waitUntil(t, "retried", func() bool { return s.d.dialCount() >= 2 })
			noPath(t, s.c.Paths(), 100*time.Millisecond)
			if got := s.c.NodeVias()["n1"]; got != "gateway" {
				t.Fatalf("via = %q, want gateway", got)
			}
			if n := strings.Count(logs.String(), tc.want); n != 1 {
				t.Fatalf("mismatch logged %d times, want once:\n%s", n, logs.String())
			}
			s.d.mu.Lock()
			conns := append([]*directConnState(nil), s.d.conns...)
			s.d.mu.Unlock()
			for _, st := range conns {
				select {
				case <-st.peer.Done():
				case <-time.After(5 * time.Second):
					t.Fatal("mismatched direct link left open")
				}
			}
			var list []session.Session
			if err := s.c.Call(api.MethodSessionsList, nil, &list); err != nil || len(list) != 1 {
				t.Fatalf("sessions.list over relay = %+v, %v", list, err)
			}
		})
	}
}

func TestPlaintextIdentifyMismatchStaysOnRelay(t *testing.T) {
	logs := captureLog(t)
	c, d, _ := connectPlainP2P(t, "")
	d.mu.Lock()
	d.identifyID = "n2"
	d.mu.Unlock()
	c.SetP2POptions(P2POptions{Enabled: true, Token: plainTestToken, dialable: alwaysDialable})
	want := `served node "n2", expected "n1"`
	waitUntil(t, "mismatch logged", func() bool { return strings.Contains(logs.String(), want) })
	noPath(t, c.Paths(), 3*p2pRetryInterval)
	if got := c.NodeVias()["n1"]; got != "gateway" {
		t.Fatalf("via = %q, want gateway", got)
	}
	if d.callCount(api.MethodSessionsList) != 0 {
		t.Fatal("mismatched direct link used")
	}
}

// A node not eligible for tcp logs why, once while the reason holds.
func TestNoDirectReasonLogged(t *testing.T) {
	cases := []struct {
		name       string
		gatewayP2P bool
		mutate     func(*fakeNode, *fakeDirect)
		want       string
	}{
		{"gateway", false, nil, "the gateway does not support direct links"},
		{"capability", true, func(n *fakeNode, _ *fakeDirect) { n.p2pCap = false }, "the node does not support direct links"},
		{"endpoints", true, func(n *fakeNode, _ *fakeDirect) { n.endpoints = nil }, "the node announces no direct endpoints"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLog(t)
			s := connectP2P(t, tc.gatewayP2P, tc.mutate)
			s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
			waitUntil(t, "reason logged", func() bool { return strings.Contains(logs.String(), tc.want) })
			noPath(t, s.c.Paths(), 3*p2pRetryInterval)
			if n := strings.Count(logs.String(), tc.want); n != 1 {
				t.Fatalf("reason logged %d times, want once:\n%s", n, logs.String())
			}
		})
	}
	t.Run("token", func(t *testing.T) {
		logs := captureLog(t)
		c, _, _ := connectPlainP2P(t, "")
		c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
		want := "no gateway token to present to the node"
		waitUntil(t, "reason logged", func() bool { return strings.Contains(logs.String(), want) })
	})
	t.Run("disabled", func(t *testing.T) {
		logs := captureLog(t)
		s := connectP2P(t, false, nil)
		s.c.SetP2POptions(P2POptions{Enabled: false})
		noPath(t, s.c.Paths(), 3*p2pRetryInterval)
		if strings.Contains(logs.String(), "direct link unavailable") {
			t.Fatalf("p2p off logged a reason:\n%s", logs.String())
		}
	})
}

// A reason is logged again when it changes, not while it repeats.
func TestLogChangedPerKey(t *testing.T) {
	logs := captureLog(t)
	m := &E2EClient{p2pLogged: map[string]string{}}
	for _, msg := range []string{"a", "a", "b", "b", "a"} {
		m.logChanged("n1\x00tcp", "reason "+msg)
	}
	m.logChanged("n2\x00tcp", "reason a")
	if got := strings.Count(logs.String(), "reason a"); got != 3 {
		t.Fatalf("reason a logged %d times, want 3:\n%s", got, logs.String())
	}
	if got := strings.Count(logs.String(), "reason b"); got != 1 {
		t.Fatalf("reason b logged %d times, want 1:\n%s", got, logs.String())
	}
}

// A node is pending until its first upgrade attempt ends, either way.
func TestUpgradesPending(t *testing.T) {
	hold := make(chan struct{})
	s := connectP2P(t, true, func(_ *fakeNode, d *fakeDirect) { d.hold = hold })
	if got := s.c.upgradesPending(); len(got) != 0 {
		t.Fatalf("pending with p2p off = %v", got)
	}
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	waitUntil(t, "dial in flight", func() bool { return s.d.dialCount() == 1 })
	if got := s.c.upgradesPending(); !got["n1"] {
		t.Fatalf("pending during the first attempt = %v", got)
	}
	close(hold)
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	if got := s.c.upgradesPending(); len(got) != 0 {
		t.Fatalf("pending on tcp = %v", got)
	}

	// Nothing to try: settles on the relay at once.
	r := connectP2P(t, true, nil)
	r.c.SetP2POptions(P2POptions{Enabled: true, dialable: func(context.Context, string) (netip.Addr, error) {
		return netip.Addr{}, errors.New("tailnet down")
	}})
	waitUntil(t, "first attempt done", func() bool { return len(r.c.upgradesPending()) == 0 })
	if got := r.c.NodeVias()["n1"]; got != "gateway" {
		t.Fatalf("via = %q, want gateway", got)
	}
}

// fakeTailscaled answers Status and WhoIs for dialAddrVia.
type fakeTailscaled struct {
	st     *ipnstate.Status
	err    error
	whoErr error
}

func (d fakeTailscaled) Status(context.Context) (*ipnstate.Status, error) { return d.st, d.err }

func (d fakeTailscaled) StatusWithoutPeers(ctx context.Context) (*ipnstate.Status, error) {
	return d.Status(ctx)
}

func (d fakeTailscaled) WhoIs(context.Context, string) (*apitype.WhoIsResponse, error) {
	if d.whoErr != nil {
		return nil, d.whoErr
	}
	return &apitype.WhoIsResponse{}, nil
}

// The reason a host cannot be dialed tells the local tailscaled apart from
// the host.
func TestDialAddrReasons(t *testing.T) {
	running := &ipnstate.Status{BackendState: "Running", TUN: true}
	cases := []struct {
		name string
		d    fakeTailscaled
		want string
	}{
		{"unreachable", fakeTailscaled{err: errors.New("dial unix: no such file")}, "the local tailscaled is unreachable"},
		{"stopped", fakeTailscaled{st: &ipnstate.Status{BackendState: "Stopped"}}, "the local tailscaled is not running (state Stopped)"},
		{"not peer", fakeTailscaled{st: running, whoErr: errors.New("peer not found")}, "100.64.0.9 is not a peer in this tailnet"},
		{"unknown name", fakeTailscaled{st: running}, "box.tail.ts.net is not a peer in this tailnet"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			host := "100.64.0.9"
			if tc.name == "unknown name" {
				host = "box.tail.ts.net"
			}
			_, err := dialAddrVia(context.Background(), tc.d, host)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
	ip, err := dialAddrVia(context.Background(), fakeTailscaled{st: running}, "100.64.0.9")
	if err != nil || ip.String() != "100.64.0.9" {
		t.Fatalf("peer = %v, %v", ip, err)
	}
}

// A direct endpoint that never answers the handshake reads as a timeout that
// points at the tailnet ACL and the node's p2p port.
func TestTCPHandshakeTimeoutReason(t *testing.T) {
	prev := handshakeTimeoutNs.Load()
	handshakeTimeoutNs.Store(int64(500 * time.Millisecond))
	t.Cleanup(func() { handshakeTimeoutNs.Store(prev) })
	logs := captureLog(t)
	s := connectP2P(t, true, func(_ *fakeNode, d *fakeDirect) { d.mute.Store(true) })
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	want := "connecting to " + s.d.url + " timed out: check that the tailnet ACL"
	waitUntil(t, "timeout logged", func() bool { return strings.Contains(logs.String(), want) })
	if got := s.c.NodeVias()["n1"]; got != "gateway" {
		t.Fatalf("via = %q, want gateway", got)
	}
}

// emitDesc pushes a roster event carrying nd, as the gateway does when a
// node's descriptor changes.
func emitDesc(t *testing.T, g *fakeMultiGateway, nd api.NodeDescriptor) {
	t.Helper()
	if err := g.peer.Notify(api.MethodNodeEvent, api.NodeEvent{Type: api.NodeEventOnline, Node: nd}); err != nil {
		t.Fatalf("node event: %v", err)
	}
}

// A roster update that gives an open relay node endpoints upgrades it to them
// at once, not on the next periodic retry.
func TestEndpointUpdateUpgradesOpenNode(t *testing.T) {
	logs := captureLog(t)
	s := connectP2P(t, true, func(n *fakeNode, _ *fakeDirect) { n.endpoints = nil })
	s.c.retryInterval = time.Hour
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	waitUntil(t, "no endpoints logged", func() bool { return strings.Contains(logs.String(), "announces no direct endpoints") })

	nd := s.g.nodeDescriptor(s.n)
	nd.P2PEndpoints = []string{s.d.url}
	emitDesc(t, s.g, nd)
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	if s.d.dialCount() != 1 {
		t.Fatalf("dials = %d, want 1", s.d.dialCount())
	}
	if s.g.relayOpenCount() != 1 {
		t.Fatalf("relay opens = %d: the update reopened the node", s.g.relayOpenCount())
	}
}

// An updated roster event refreshes an open node like online does: new
// endpoints upgrade it without reopening the relay channel.
func TestUpdatedEventUpgradesOpenNode(t *testing.T) {
	logs := captureLog(t)
	s := connectP2P(t, true, func(n *fakeNode, _ *fakeDirect) { n.endpoints = nil })
	// Only the update's wake can upgrade it in time, not a periodic retry.
	s.c.retryInterval = time.Hour
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	waitUntil(t, "no endpoints logged", func() bool { return strings.Contains(logs.String(), "announces no direct endpoints") })

	nd := s.g.nodeDescriptor(s.n)
	nd.P2PEndpoints = []string{s.d.url}
	if err := s.g.peer.Notify(api.MethodNodeEvent, api.NodeEvent{Type: api.NodeEventUpdated, Node: nd}); err != nil {
		t.Fatalf("node event: %v", err)
	}
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	if s.g.relayOpenCount() != 1 {
		t.Fatalf("relay opens = %d: the update reopened the node", s.g.relayOpenCount())
	}
}

// An updated roster event for a node that is not open opens it, like online.
func TestUpdatedEventOpensClosedNode(t *testing.T) {
	s := connectP2P(t, true, nil)
	s.g.emitNodeEvent(api.NodeEventOffline, s.n)
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1"})
	nd := s.g.nodeDescriptor(s.n)
	nd.Online = true
	if err := s.g.peer.Notify(api.MethodNodeEvent, api.NodeEvent{Type: api.NodeEventUpdated, Node: nd}); err != nil {
		t.Fatalf("node event: %v", err)
	}
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "gateway"})
}

// A roster update for an open node cannot swap its identity key: the
// descriptor keeps the key of the node's link, and the direct link is still
// dialed and checked against it.
func TestRosterUpdateKeepsLinkKey(t *testing.T) {
	s := connectP2P(t, true, func(n *fakeNode, _ *fakeDirect) { n.endpoints = nil })
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	waitUntil(t, "desc recorded", func() bool {
		s.c.mu.Lock()
		defer s.c.mu.Unlock()
		_, ok := s.c.descLocked("n1")
		return ok
	})
	want := base64.StdEncoding.EncodeToString(s.n.key.Public)

	nd := s.g.nodeDescriptor(s.n)
	nd.IdentityPubKey = base64.StdEncoding.EncodeToString(mustKP(t).Public)
	nd.P2PEndpoints = []string{s.d.url}
	emitDesc(t, s.g, nd)
	// The fake listener answers only the original key's handshake.
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	s.c.mu.Lock()
	desc, _ := s.c.descLocked("n1")
	got := desc.IdentityPubKey
	linkKey := base64.StdEncoding.EncodeToString(s.c.linkLocked("n1").identityPub)
	s.c.mu.Unlock()
	if got != want || linkKey != want {
		t.Fatalf("desc key = %s, link key = %s, want %s", got, linkKey, want)
	}
}

// A lost node's descriptor is forgotten, so it no longer counts toward a
// shared label.
func TestLostNodeDescPruned(t *testing.T) {
	s := connectP2P(t, true, nil)
	s.c.SetP2POptions(P2POptions{Enabled: true, SSH: map[string]string{"n1-box": "ssh://box"}})
	waitUntil(t, "desc recorded", func() bool {
		s.c.mu.Lock()
		defer s.c.mu.Unlock()
		_, ok := s.c.descLocked("n1")
		return ok
	})
	nd := s.g.nodeDescriptor(s.n)
	s.c.mu.Lock()
	ghost := s.c.stateLocked("ghost")
	ghost.desc, ghost.hasDesc = api.NodeDescriptor{ID: "ghost", Label: nd.Label}, true
	s.c.mu.Unlock()
	if _, ok := s.c.sshTargetFor(nd); ok {
		t.Fatal("shared label matched")
	}
	s.c.loseNode("ghost", true)
	if v, ok := s.c.sshTargetFor(nd); !ok || v != "ssh://box" {
		t.Fatalf("after loss: target = %q, %v", v, ok)
	}

	s.g.emitNodeEvent(api.NodeEventRemoved, s.n)
	waitUntil(t, "desc pruned", func() bool {
		s.c.mu.Lock()
		defer s.c.mu.Unlock()
		_, ok := s.c.descLocked("n1")
		return !ok
	})
}

// relayCalls counts the requests n received for method on its relay channels.
func (g *fakeMultiGateway) relayCalls(n *fakeNode, method string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(n.encs[method])
}

// A lost node's handles are dropped: its attaches are reported exited, later
// calls on them fail, and none is replayed once the node comes back.
func TestLostNodeDropsHandles(t *testing.T) {
	s := connectP2P(t, true, func(n *fakeNode, _ *fakeDirect) {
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
	})
	sid := session.CompositeID("n1", "argus:%1")
	if err := s.c.Call(api.MethodTranscriptSubscribe, api.TranscriptSubscribeParams{SubID: "s1", SessionID: sid}, nil); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	if err := s.c.Call(api.MethodTerminalOpen, api.TerminalOpenParams{TermID: "t1", SessionID: sid, Cols: 80, Rows: 24}, nil); err != nil {
		t.Fatalf("terminal.open: %v", err)
	}

	s.g.emitNodeEvent(api.NodeEventOffline, s.n)
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1"})
	s.c.mu.Lock()
	terms, subs := len(s.c.terms), len(s.c.subs)+len(s.c.subOpens)
	s.c.mu.Unlock()
	if terms != 0 || subs != 0 {
		t.Fatalf("after loss: %d terminal and %d subscription handles kept", terms, subs)
	}
	var exited bool
	for _, n := range drainEvents(s.c, 200*time.Millisecond) {
		if n.Method == api.MethodTerminalExited {
			var p api.TerminalExited
			_ = json.Unmarshal(n.Params, &p)
			exited = exited || (p.TermID == "t1" && p.Reason == api.TermExitedDetached)
		}
	}
	if !exited {
		t.Error("no terminal.exited for the lost node's attach")
	}
	err := s.c.Call(api.MethodTerminalInput, api.TerminalInputParams{TermID: "t1", Data: []byte("x")}, nil)
	if err == nil || !strings.Contains(err.Error(), "unknown handle") {
		t.Fatalf("input on a lost attach: err = %v, want unknown handle", err)
	}

	nd := s.g.nodeDescriptor(s.n)
	nd.Online = true
	emitDesc(t, s.g, nd)
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "gateway"})
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	if n := s.d.callCount(api.MethodTerminalOpen) + s.d.callCount(api.MethodTranscriptSubscribe); n != 0 {
		t.Fatalf("%d handles of the lost node replayed: methods = %v", n, s.d.methods())
	}
}

// A roster update refreshes the label sessions are tagged with, and a switch
// keeps it.
func TestRosterUpdateRefreshesLabel(t *testing.T) {
	s := connectP2P(t, true, nil)
	nd := s.g.nodeDescriptor(s.n)
	nd.Label = "renamed"
	if err := s.g.peer.Notify(api.MethodNodeEvent, api.NodeEvent{Type: api.NodeEventUpdated, Node: nd}); err != nil {
		t.Fatalf("node event: %v", err)
	}
	waitUntil(t, "label refreshed", func() bool { return s.c.nodeLabel("n1") == "renamed" })
	var list []session.Session
	if err := s.c.Call(api.MethodSessionsList, nil, &list); err != nil {
		t.Fatalf("sessions.list: %v", err)
	}
	if len(list) != 1 || list[0].NodeLabel != "renamed" {
		t.Fatalf("sessions = %+v, want label renamed", list)
	}

	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	if got := s.c.nodeLabel("n1"); got != "renamed" {
		t.Fatalf("label after switch = %q", got)
	}
	for _, ev := range sessionEvents(t, drainEvents(s.c, 200*time.Millisecond)) {
		if ev.Session.NodeLabel != "renamed" {
			t.Fatalf("session tagged %q after switch", ev.Session.NodeLabel)
		}
	}
	s.d.notify(api.MethodSessionEvent, registry.Event{Type: registry.EventUpdated, Session: session.Session{ID: "argus:%1", Agent: "claude", Name: "x"}})
	ev := awaitSessionEventFor(t, s.c, "n1")
	if ev.Session.NodeLabel != "renamed" {
		t.Fatalf("session event tagged %q on the direct link", ev.Session.NodeLabel)
	}
}

// retire closes a replaced link once its in-flight calls drain, not before.
func TestRetireWaitsForCallsToDrain(t *testing.T) {
	closed := make(chan struct{})
	var once sync.Once
	nc := &nodeChan{done: make(chan struct{})}
	nc.close = func() { once.Do(func() { close(closed) }) }
	nc.calls.begin()
	nc.calls.begin()
	go retire(nc)
	nc.calls.end()
	select {
	case <-closed:
		t.Fatal("retired with a call in flight")
	case <-time.After(100 * time.Millisecond):
	}
	nc.calls.end()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("not retired once its calls drained")
	}

	idle := &nodeChan{done: make(chan struct{})}
	idleClosed := make(chan struct{})
	idle.close = func() { close(idleClosed) }
	retire(idle)
	select {
	case <-idleClosed:
	default:
		t.Fatal("an idle link was not retired at once")
	}
}

// chanWatcher is a tailscaled whose notification bus the test feeds.
type chanWatcher struct {
	events  chan ipn.Notify
	watches atomic.Int32
	done    chan struct{} // closed when a watch ends
}

func newChanWatcher() *chanWatcher {
	return &chanWatcher{events: make(chan ipn.Notify, 1), done: make(chan struct{}, 4)}
}

func (w *chanWatcher) WatchIPNBus(ctx context.Context, _ ipn.NotifyWatchOpt) (tailnet.Bus, error) {
	w.watches.Add(1)
	return chanBus{ctx, w}, nil
}

type chanBus struct {
	ctx context.Context
	w   *chanWatcher
}

func (b chanBus) Next() (ipn.Notify, error) {
	select {
	case n := <-b.w.events:
		return n, nil
	case <-b.ctx.Done():
		b.w.done <- struct{}{}
		return ipn.Notify{}, b.ctx.Err()
	}
}
func (chanBus) Close() error { return nil }

// A change on this device's tailnet retries a relay node's upgrade at once,
// not after the backoff, and the watch stops when the client closes.
func TestTailnetChangeRetriesUpgrade(t *testing.T) {
	logs := captureLog(t)
	s := connectP2P(t, true, nil)
	s.c.retryInterval = time.Hour
	var up atomic.Bool
	dialable := func(ctx context.Context, host string) (netip.Addr, error) {
		if !up.Load() {
			return netip.Addr{}, errors.New("tailnet down")
		}
		return alwaysDialable(ctx, host)
	}
	w := newChanWatcher()
	s.c.hooks.watcher = func() tailnet.Watcher { return w }
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: dialable})
	waitUntil(t, "first attempt failed", func() bool { return strings.Contains(logs.String(), "tailnet down") })
	waitUntil(t, "first attempt finished", func() bool { return len(s.c.upgradesPending()) == 0 })

	up.Store(true)
	running := ipn.Running
	w.events <- ipn.Notify{State: &running}
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})

	if n := w.watches.Load(); n != 1 {
		t.Fatalf("watches = %d, want 1", n)
	}
	_ = s.c.Close()
	select {
	case <-w.done:
	case <-time.After(2 * time.Second):
		t.Fatal("tailnet watch outlived the client")
	}
}

// Tailscale leaving Running on this device drops a tcp link at once, without
// waiting for the keepalive, and the node falls back to the relay.
func TestTailnetDownDropsTCPLink(t *testing.T) {
	s := connectP2P(t, true, nil)
	s.c.retryInterval = time.Hour
	w := newChanWatcher()
	s.c.hooks.watcher = func() tailnet.Watcher { return w }
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	running := ipn.Running
	w.events <- ipn.Notify{State: &running}
	noPath(t, s.c.Paths(), 200*time.Millisecond)

	stopped := ipn.Stopped
	w.events <- ipn.Notify{State: &stopped}
	select {
	case p := <-s.c.Paths():
		if want := (NodePath{NodeID: "n1", Via: "gateway"}); p != want {
			t.Fatalf("path = %+v, want %+v", p, want)
		}
	case <-time.After(time.Second): // the keepalive takes over 2s here
		t.Fatal("tcp link not dropped when tailscale stopped")
	}
}

// Enabling p2p while a node is still identifying on the relay does not start
// its upgrade before identify replies: the switch would carry no resume
// token. The upgrade starts once identify is done.
func TestUpgradeWaitsForRelayIdentify(t *testing.T) {
	s := connectP2P(t, true, nil)
	s.g.emitNodeEvent(api.NodeEventOffline, s.n)
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1"})
	s.g.mu.Lock()
	s.n.silent = map[string]bool{api.MethodNodeIdentify: true}
	s.g.mu.Unlock()
	s.g.emitNodeEvent(api.NodeEventOnline, s.n)
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "gateway"})
	waitUntil(t, "identify on the relay", func() bool { return len(s.g.silentIDs(s.n)) == 1 })
	// A roster update mid-identify records the node's descriptor.
	nd := s.g.nodeDescriptor(s.n)
	nd.Label = "renamed"
	emitDesc(t, s.g, nd)
	waitUntil(t, "descriptor recorded", func() bool {
		s.c.mu.Lock()
		defer s.c.mu.Unlock()
		desc, _ := s.c.descLocked("n1")
		return desc.Label == "renamed"
	})

	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	time.Sleep(200 * time.Millisecond)
	if n := s.d.dialCount(); n != 0 {
		t.Fatalf("dials = %d while identify was in flight, want 0", n)
	}
	res, _ := json.Marshal(api.IdentifyResult{ID: "n1"})
	s.g.replyRelay(s.n, s.g.silentIDs(s.n)[0], res)
	waitUntil(t, "upgrade after identify", func() bool { return s.d.dialCount() == 1 })
}

// A tailscaled without a network interface rules out every endpoint at
// once: the first check's answer ends the attempt and the node stays on the
// relay.
func TestUserspaceTailnetSkipsEndpoints(t *testing.T) {
	logs := captureLog(t)
	s := connectP2P(t, true, func(n *fakeNode, d *fakeDirect) { n.endpoints = []string{d.url, d.url} })
	s.c.retryInterval = time.Hour
	var checks atomic.Int32
	dialable := func(context.Context, string) (netip.Addr, error) {
		checks.Add(1)
		return netip.Addr{}, errUserspace
	}
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: dialable})
	waitUntil(t, "userspace logged", func() bool { return strings.Contains(logs.String(), "direct dials are not possible") })
	waitUntil(t, "first attempt finished", func() bool { return len(s.c.upgradesPending()) == 0 })
	if n := checks.Load(); n != 1 {
		t.Fatalf("endpoint checks = %d, want 1", n)
	}
	if s.d.dialCount() != 0 {
		t.Fatalf("dials = %d, want 0", s.d.dialCount())
	}
	if got := s.c.NodeVias()["n1"]; got != "gateway" {
		t.Fatalf("via = %q, want gateway", got)
	}
}

// A roster update for a node on the relay restarts its retry backoff from
// the base, even when its endpoints did not change.
func TestRosterUpdateRestartsBackoff(t *testing.T) {
	s := connectP2P(t, true, nil)
	s.c.retryInterval = 20 * time.Millisecond
	var checks atomic.Int32
	var up atomic.Bool
	dialable := func(ctx context.Context, host string) (netip.Addr, error) {
		checks.Add(1)
		if !up.Load() {
			return netip.Addr{}, errors.New("tailnet down")
		}
		return alwaysDialable(ctx, host)
	}
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: dialable})
	// Eight failures: the wait after the last is 20ms<<7, about 2.6s.
	waitUntil(t, "backoff grown", func() bool { return checks.Load() >= 8 })
	up.Store(true)
	emitDesc(t, s.g, s.g.nodeDescriptor(s.n))
	select {
	case p := <-s.c.Paths():
		if p != (NodePath{NodeID: "n1", Via: "tcp"}) {
			t.Fatalf("path = %+v, want tcp", p)
		}
	case <-time.After(time.Second):
		t.Fatal("the update did not restart the backoff")
	}
}

// awaitFailureChange waits for c to report a change of id's link failure.
func awaitFailureChange(t *testing.T, c *E2EClient, id string) {
	t.Helper()
	select {
	case got := <-c.LinkFailureChanges():
		if got != id {
			t.Fatalf("link failure change for %q, want %q", got, id)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("no link failure change for %q", id)
	}
}

// Why a relay node has no direct link is kept for the UI, and goes once the
// node moves onto one.
func TestLinkFailureUntilUpgrade(t *testing.T) {
	s := connectP2P(t, true, func(n *fakeNode, _ *fakeDirect) { n.endpoints = nil })
	s.c.retryInterval = time.Hour
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	awaitFailureChange(t, s.c, "n1")
	want := LinkFailure{Kind: "tcp", Reason: "the node announces no direct endpoints"}
	if got := s.c.LinkFailures()["n1"]; got != want {
		t.Fatalf("link failure = %+v, want %+v", got, want)
	}
	nd := s.g.nodeDescriptor(s.n)
	nd.P2PEndpoints = []string{s.d.url}
	emitDesc(t, s.g, nd)
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	awaitFailureChange(t, s.c, "n1")
	if f, ok := s.c.LinkFailures()["n1"]; ok {
		t.Fatalf("link failure %+v kept on tcp", f)
	}
}

// upgradesPending returns the open nodes on the relay whose first direct-link
// attempt has not finished, by node id.
func (m *E2EClient) upgradesPending() map[string]bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]bool{}
	if !m.p2p.Enabled {
		return out
	}
	for id, nc := range m.linksLocked() {
		if nc.via != api.ViaGateway {
			continue
		}
		// No run yet: the node's open has not started its upgrade.
		if run := m.runLocked(id); run == nil || !run.tried {
			out[id] = true
		}
	}
	return out
}
