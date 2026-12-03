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
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn/ipnstate"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/clienttoken"
	"github.com/MunifTanjim/argus/internal/e2e"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
)

func init() {
	p2pRetryInterval = 300 * time.Millisecond
	p2pKeepaliveInterval = 300 * time.Millisecond
	p2pKeepaliveTimeout = 300 * time.Millisecond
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
	listHold chan struct{} // when set, sessions.list replies wait on it
	openHold chan struct{} // when set, terminal.open replies wait on it, off the read loop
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
}

func newFakeDirect(t *testing.T, n *fakeNode, sessions ...session.Session) *fakeDirect {
	t.Helper()
	d := &fakeDirect{t: t, nodeID: n.id, key: n.key, sessions: sessions, calls: map[string]int{}}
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
	st.peer = api.NewPeer(fc, api.PeerOptions{
		OnRelayFrame: func(p *api.Peer, f api.RelayFrame) { d.onFrame(st, p, f) },
	})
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
	defer st.mu.Unlock()
	if f.Method == api.MethodE2EHandshake {
		if !directChanIDRe.MatchString(f.Route.ChanID) {
			d.t.Errorf("direct chan id %q, want p + 16 lowercase hex", f.Route.ChanID)
			go p.Close()
			return
		}
		msg1, err := api.HandshakeFromFrame(f)
		if err != nil {
			return
		}
		sess, _, msg2, err := e2e.Respond(d.key, api.ChannelPrologue(d.nodeID, f.Route.ChanID), msg1)
		if err != nil {
			go p.Close()
			return
		}
		st.ch = api.NewChannel(f.Route.ChanID, sess)
		st.chanID = f.Route.ChanID
		hf, _ := api.MarshalHandshakeFrame(f.Route.ChanID, msg2)
		_ = p.SendRawFrame(api.EncodingJSON, hf)
		// A real node streams its session snapshot right after msg2.
		d.mu.Lock()
		snap := append([]session.Session(nil), d.sessions...)
		d.mu.Unlock()
		for _, s := range snap {
			b, _ := json.Marshal(registry.Event{Type: registry.EventAdded, Session: s})
			nf, _ := st.ch.SealNotificationFrame(api.EncodingJSON, api.MethodSessionEvent, api.RouteHeader{}, b)
			_ = p.SendRawFrame(api.EncodingJSON, nf)
		}
		return
	}
	if st.ch == nil {
		return
	}
	params, err := st.ch.OpenParams(f)
	if err != nil {
		return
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
	d.mu.Unlock()
	if f.Method == api.MethodTerminalOpen && openHold != nil {
		go func() {
			<-openHold
			st.mu.Lock()
			defer st.mu.Unlock()
			rf, _ := st.ch.SealResponseFrame(api.EncodingJSON, f.ID, params, nil)
			_ = p.SendRawFrame(api.EncodingJSON, rf)
		}()
		return
	}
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
	rf, _ := st.ch.SealResponseFrame(api.EncodingJSON, f.ID, result, nil)
	_ = p.SendRawFrame(api.EncodingJSON, rf)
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
		hold := d.listHold
		d.mu.Unlock()
		if hold != nil {
			<-hold
		}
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

// notify sends a sealed notification on every live direct connection.
func (d *fakeDirect) notify(method string, params any) {
	b, _ := json.Marshal(params)
	d.mu.Lock()
	conns := append([]*directConnState(nil), d.conns...)
	d.mu.Unlock()
	for _, st := range conns {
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

// sealRelayNote sends a notification on n's relay channel, as the node would.
func (g *fakeMultiGateway) sealRelayNote(n *fakeNode, method string, params any) {
	b, _ := json.Marshal(params)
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

func TestSwitchNoFlickerNoDuplicates(t *testing.T) {
	relaySessions := []session.Session{{ID: "argus:%1", Agent: "claude"}, {ID: "argus:%3", Agent: "claude"}}
	directSessions := []session.Session{{ID: "argus:%1", Agent: "claude", Name: "renamed"}, {ID: "argus:%2", Agent: "claude"}}
	s := connectP2P(t, true, func(n *fakeNode, d *fakeDirect) {
		n.silent = map[string]bool{"test.hang": true}
		d.sessions = directSessions
	})
	s.g.sealRelayNote(s.n, api.MethodSessionEvent, registry.Event{Type: registry.EventAdded, Session: relaySessions[1]})
	awaitSessionEventFor(t, s.c, "n1")

	// A call left pending on the relay link.
	hung := make(chan error, 1)
	go func() { hung <- s.c.callNode("n1", "test.hang", nil, nil) }()
	waitUntil(t, "pending relay call", func() bool { return len(s.g.silentIDs(s.n)) == 1 })

	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})

	got := map[string]registry.EventType{}
	for _, ev := range sessionEvents(t, drainEvents(s.c, 200*time.Millisecond)) {
		if ev.Session.Offline {
			t.Fatalf("switch surfaced %s as offline", ev.Session.ID)
		}
		if _, dup := got[ev.Session.ID]; dup {
			t.Fatalf("session %s reported twice", ev.Session.ID)
		}
		got[ev.Session.ID] = ev.Type
	}
	want := map[string]registry.EventType{
		session.CompositeID("n1", "argus:%1"): registry.EventUpdated,
		session.CompositeID("n1", "argus:%2"): registry.EventAdded,
		session.CompositeID("n1", "argus:%3"): registry.EventRemoved,
	}
	if len(got) != len(want) {
		t.Fatalf("reconcile events = %v, want %v", got, want)
	}
	for id, typ := range want {
		if got[id] != typ {
			t.Fatalf("reconcile events = %v, want %v", got, want)
		}
	}

	// The old link's notifications stop routing at the swap...
	delta := api.TranscriptDelta{SubID: "s1"}
	s.g.sealRelayNote(s.n, api.MethodTranscriptDelta, delta)
	// ...while the new link's do.
	s.d.notify(api.MethodTranscriptDelta, delta)
	deltas := 0
	for _, n := range drainEvents(s.c, 300*time.Millisecond) {
		if n.Method == api.MethodTranscriptDelta {
			deltas++
		}
	}
	if deltas != 1 {
		t.Fatalf("transcript.delta delivered %d times, want 1", deltas)
	}

	// A response to the old link's pending call still routes.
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

// A one-shot client never dials tcp.
func TestNoTCPStaysOnRelay(t *testing.T) {
	s := connectP2P(t, true, nil)
	s.c.SetP2POptions(P2POptions{Enabled: true, NoTCP: true, dialable: alwaysDialable})
	noPath(t, s.c.Paths(), 3*p2pRetryInterval)
	if s.d.dialCount() != 0 {
		t.Fatalf("tcp dialed %d times with NoTCP", s.d.dialCount())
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
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "gateway"})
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

// A node lost while its switch is still listing sessions is not reported on
// tcp after its empty Via, so a later gateway drop does not resurrect it.
func TestLostDuringSwitchNotReportedTCP(t *testing.T) {
	n, d := p2pNode(t, "n1", session.Session{ID: "argus:%1", Agent: "claude"})
	hold := make(chan struct{})
	d.mu.Lock()
	d.listHold = hold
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
	waitUntil(t, "switch listing sessions", func() bool { return d.callCount(api.MethodSessionsList) == 1 })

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
}

func newPlainDirect(t *testing.T, n *fakeNode, token string, sessions ...session.Session) *plainDirect {
	t.Helper()
	d := &plainDirect{t: t, nodeID: n.id, hash: clienttoken.HashToken(token), calls: map[string]int{}, sessions: sessions}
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
	if d.ch == nil {
		if f.Route.ChanID != d.chanID || len(d.presented) == 0 {
			d.mu.Unlock()
			go p.Close()
			return
		}
		d.ch = api.NewPlainChannel(f.Route.ChanID)
	}
	ch := d.ch
	d.calls[f.Method]++
	sessions := d.sessions
	identifyID := d.identifyID
	d.mu.Unlock()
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
		result, _ = json.Marshal(api.IdentifyResult{ID: id, Capabilities: api.NodeCapabilities{P2P: true}})
	case api.MethodSessionsList:
		result, _ = json.Marshal(sessions)
	case "test.block":
		return // never answered
	default:
		result = params
	}
	rf, _ := ch.SealResponseFrame(api.EncodingJSON, f.ID, result, nil)
	_ = p.SendRawFrame(api.EncodingJSON, rf)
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

// A switch opens the node's subscriptions and terminal attaches again on the
// new link: a subscription resumes from the entries already delivered and its
// catch-up arrives as a delta; an attach keeps its id and latest size.
func TestSwitchReplaysHandles(t *testing.T) {
	s := connectP2P(t, true, func(n *fakeNode, d *fakeDirect) {
		list, _ := json.Marshal([]session.Session{{ID: "argus:%1", Agent: "claude"}})
		n.handle = func(method string, params json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote) {
			switch method {
			case api.MethodSessionsList:
				return list, nil, nil
			case api.MethodTranscriptSubscribe:
				return json.RawMessage(`{"sub_id":"s1","from_index":0,"entries":[{},{}]}`), nil, nil
			}
			return params, nil, nil
		}
		d.replies = map[string]json.RawMessage{
			api.MethodTranscriptSubscribe: json.RawMessage(`{"sub_id":"s1","from_index":3,"entries":[{}]}`),
		}
	})
	sid := session.CompositeID("n1", "argus:%1")
	var d api.TranscriptDelta
	if err := s.c.Call(api.MethodTranscriptSubscribe, api.TranscriptSubscribeParams{SubID: "s1", SessionID: sid}, &d); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	s.g.sealRelayNote(s.n, api.MethodTranscriptDelta, json.RawMessage(`{"sub_id":"s1","from_index":2,"entries":[{}]}`))
	if err := s.c.Call(api.MethodTerminalOpen, api.TerminalOpenParams{TermID: "t1", SessionID: sid, Cols: 80, Rows: 24}, nil); err != nil {
		t.Fatalf("terminal.open: %v", err)
	}
	if err := s.c.Call(api.MethodTerminalResize, api.TerminalResizeParams{TermID: "t1", Cols: 100, Rows: 40}, nil); err != nil {
		t.Fatalf("terminal.resize: %v", err)
	}
	if err := s.c.Call(api.MethodTerminalOpen, api.TerminalOpenParams{TermID: "t2", SessionID: sid, Cols: 80, Rows: 24}, nil); err != nil {
		t.Fatalf("terminal.open: %v", err)
	}
	if err := s.c.Call(api.MethodTerminalClose, api.TerminalCloseParams{TermID: "t2"}, nil); err != nil {
		t.Fatalf("terminal.close: %v", err)
	}
	waitUntil(t, "relay delta tracked", func() bool {
		s.c.mu.Lock()
		defer s.c.mu.Unlock()
		return s.c.subs["s1"] != nil && s.c.subs["s1"].have == 3
	})

	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})

	subs := s.d.paramsOf(api.MethodTranscriptSubscribe)
	if len(subs) != 1 {
		t.Fatalf("resubscribes = %d, want 1", len(subs))
	}
	sp, _ := api.Decode[api.TranscriptSubscribeParams](subs[0])
	if sp.SubID != "s1" || sp.SessionID != "argus:%1" || sp.HaveEntries != 3 {
		t.Fatalf("resubscribe params = %+v", sp)
	}
	opens := s.d.paramsOf(api.MethodTerminalOpen)
	if len(opens) != 1 {
		t.Fatalf("reattaches = %d, want 1 (a closed attach is not replayed)", len(opens))
	}
	op, _ := api.Decode[api.TerminalOpenParams](opens[0])
	if op.TermID != "t1" || op.SessionID != "argus:%1" || op.Cols != 100 || op.Rows != 40 {
		t.Fatalf("reattach params = %+v", op)
	}
	var caughtUp, changed bool
	for _, n := range drainEvents(s.c, 300*time.Millisecond) {
		switch n.Method {
		case api.MethodTranscriptDelta:
			var got api.TranscriptDelta
			_ = json.Unmarshal(n.Params, &got)
			caughtUp = caughtUp || got.SubID == "s1" && got.FromIndex == 3 && len(got.Entries) == 1
		case api.MethodTerminalChanged:
			changed = true
		}
	}
	if !caughtUp {
		t.Error("the catch-up delta was not delivered")
	}
	if !changed {
		t.Error("no terminal.changed after the switch")
	}
	s.c.mu.Lock()
	have := s.c.subs["s1"].have
	s.c.mu.Unlock()
	if have != 4 {
		t.Errorf("have after catch-up = %d, want 4", have)
	}
}

// An unsubscribe or close sent while a switch is listing sessions is not
// undone by the replay: the node is left without the handle.
func TestSwitchSkipsHandlesClosedDuringReplay(t *testing.T) {
	hold := make(chan struct{})
	s := connectP2P(t, true, func(n *fakeNode, d *fakeDirect) {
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
		d.listHold = hold
	})
	sid := session.CompositeID("n1", "argus:%1")
	if err := s.c.Call(api.MethodTranscriptSubscribe, api.TranscriptSubscribeParams{SubID: "s1", SessionID: sid}, nil); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	if err := s.c.Call(api.MethodTerminalOpen, api.TerminalOpenParams{TermID: "t1", SessionID: sid, Cols: 80, Rows: 24}, nil); err != nil {
		t.Fatalf("terminal.open: %v", err)
	}

	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	waitUntil(t, "switch listing sessions", func() bool { return s.d.callCount(api.MethodSessionsList) == 1 })
	done := make(chan error, 2)
	go func() {
		done <- s.c.Call(api.MethodTranscriptUnsubscribe, api.TranscriptUnsubscribeParams{SubID: "s1"}, nil)
	}()
	go func() { done <- s.c.Call(api.MethodTerminalClose, api.TerminalCloseParams{TermID: "t1"}, nil) }()
	waitUntil(t, "handles forgotten", func() bool {
		s.c.mu.Lock()
		defer s.c.mu.Unlock()
		return s.c.subs["s1"] == nil && s.c.terms["t1"] == nil
	})
	close(hold)
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	for range 2 {
		if err := <-done; err != nil {
			t.Fatalf("close call: %v", err)
		}
	}

	// Whatever reached the node last for each handle must close it.
	last := map[string]string{}
	for _, m := range s.d.methods() {
		switch m {
		case api.MethodTranscriptSubscribe, api.MethodTranscriptUnsubscribe:
			last["sub"] = m
		case api.MethodTerminalOpen, api.MethodTerminalClose:
			last["term"] = m
		}
	}
	if last["sub"] != api.MethodTranscriptUnsubscribe || last["term"] != api.MethodTerminalClose {
		t.Fatalf("node left with handles: methods = %v", s.d.methods())
	}
	for _, n := range drainEvents(s.c, 200*time.Millisecond) {
		if n.Method == api.MethodTranscriptDelta {
			t.Fatalf("catch-up delivered for an unsubscribed handle: %s", n.Params)
		}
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

// Input sent while a switch reattaches a terminal waits for the reattach, so
// the node never gets input for an attach it does not have yet. Attaches are
// replayed before the session list.
func TestSwitchHoldsTerminalInputUntilReattached(t *testing.T) {
	hold := make(chan struct{})
	s := connectP2P(t, true, func(_ *fakeNode, d *fakeDirect) { d.openHold = hold })
	sid := session.CompositeID("n1", "argus:%1")
	if err := s.c.Call(api.MethodTerminalOpen, api.TerminalOpenParams{TermID: "t1", SessionID: sid, Cols: 80, Rows: 24}, nil); err != nil {
		t.Fatalf("terminal.open: %v", err)
	}

	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	waitUntil(t, "reattach sent", func() bool { return s.d.callCount(api.MethodTerminalOpen) == 1 })
	done := make(chan error, 2)
	go func() {
		done <- s.c.Call(api.MethodTerminalInput, api.TerminalInputParams{TermID: "t1", Data: []byte("x")}, nil)
	}()
	go func() {
		done <- s.c.Call(api.MethodTerminalResize, api.TerminalResizeParams{TermID: "t1", Cols: 100, Rows: 30}, nil)
	}()
	time.Sleep(200 * time.Millisecond)
	if n := s.d.callCount(api.MethodTerminalInput) + s.d.callCount(api.MethodTerminalResize); n != 0 {
		t.Fatalf("%d terminal calls reached the node before the reattach", n)
	}
	select {
	case err := <-done:
		t.Fatalf("terminal call returned before the reattach: %v", err)
	default:
	}
	close(hold)
	for range 2 {
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("held terminal call: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("held terminal call not sent after the reattach")
		}
	}
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	order := s.d.methods()
	idx := func(method string) int { return slices.Index(order, method) }
	if idx(api.MethodTerminalOpen) < 0 || idx(api.MethodTerminalOpen) > idx(api.MethodTerminalInput) || idx(api.MethodTerminalOpen) > idx(api.MethodSessionsList) {
		t.Fatalf("direct link methods = %v, want terminal.open before input and sessions.list", order)
	}
}

// A node is pending until its first upgrade attempt ends, either way.
func TestUpgradesPending(t *testing.T) {
	hold := make(chan struct{})
	s := connectP2P(t, true, func(_ *fakeNode, d *fakeDirect) { d.hold = hold })
	if got := s.c.UpgradesPending(); len(got) != 0 {
		t.Fatalf("pending with p2p off = %v", got)
	}
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	waitUntil(t, "dial in flight", func() bool { return s.d.dialCount() == 1 })
	if got := s.c.UpgradesPending(); !got["n1"] {
		t.Fatalf("pending during the first attempt = %v", got)
	}
	close(hold)
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	if got := s.c.UpgradesPending(); len(got) != 0 {
		t.Fatalf("pending on tcp = %v", got)
	}

	// Nothing to try: settles on the relay at once.
	r := connectP2P(t, true, nil)
	r.c.SetP2POptions(P2POptions{Enabled: true, NoTCP: true, dialable: alwaysDialable})
	waitUntil(t, "first attempt done", func() bool { return len(r.c.UpgradesPending()) == 0 })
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

func (d fakeTailscaled) WhoIs(context.Context, string) (*apitype.WhoIsResponse, error) {
	if d.whoErr != nil {
		return nil, d.whoErr
	}
	return &apitype.WhoIsResponse{}, nil
}

// The reason a host cannot be dialed tells the local tailscaled apart from
// the host.
func TestDialAddrReasons(t *testing.T) {
	running := &ipnstate.Status{BackendState: "Running"}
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
		_, ok := s.c.desc["n1"]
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
	got := s.c.desc["n1"].IdentityPubKey
	linkKey := base64.StdEncoding.EncodeToString(s.c.byNode["n1"].identityPub)
	s.c.mu.Unlock()
	if got != want || linkKey != want {
		t.Fatalf("desc key = %s, link key = %s, want %s", got, linkKey, want)
	}
}

// A lost node's descriptor is forgotten, so it no longer counts toward a
// shared label.
func TestLostNodeDescPruned(t *testing.T) {
	s := connectP2P(t, true, nil)
	s.c.SetP2POptions(P2POptions{Enabled: true, NoTCP: true, SSH: map[string]string{"n1-box": "ssh://box"}})
	waitUntil(t, "desc recorded", func() bool {
		s.c.mu.Lock()
		defer s.c.mu.Unlock()
		_, ok := s.c.desc["n1"]
		return ok
	})
	nd := s.g.nodeDescriptor(s.n)
	s.c.mu.Lock()
	s.c.desc["ghost"] = api.NodeDescriptor{ID: "ghost", Label: nd.Label}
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
		_, ok := s.c.desc["n1"]
		return !ok
	})
}

// A terminal call picks its link in the same step that confirms no reattach
// is pending: one that finds a reattach waits and then uses the link that
// reattach targets, never the one it read before.
func TestTermLinkPicksLinkAfterReattach(t *testing.T) {
	s := connectP2P(t, true, nil)
	sid := session.CompositeID("n1", "argus:%1")
	if err := s.c.Call(api.MethodTerminalOpen, api.TerminalOpenParams{TermID: "t1", SessionID: sid, Cols: 80, Rows: 24}, nil); err != nil {
		t.Fatalf("terminal.open: %v", err)
	}
	next := &nodeChan{nodeID: "n1"}
	s.c.mu.Lock()
	old := s.c.byNode["n1"]
	s.c.byNode["n1"] = next
	marks := s.c.markTermReplays("n1")
	s.c.mu.Unlock()
	t.Cleanup(func() {
		s.c.mu.Lock()
		s.c.byNode["n1"] = old
		s.c.mu.Unlock()
	})
	got := make(chan *nodeChan, 1)
	go func() {
		nc, err := s.c.termLink("t1", api.MethodTerminalInput)
		if err != nil {
			t.Errorf("termLink: %v", err)
		}
		got <- nc
	}()
	select {
	case <-got:
		t.Fatal("termLink returned while the reattach was pending")
	case <-time.After(100 * time.Millisecond):
	}
	m := marks["t1"]
	s.c.endTermReplay(m.h, m.r, false)
	select {
	case nc := <-got:
		if nc != next {
			t.Fatal("termLink returned the replaced link")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("termLink still waiting after the reattach")
	}
}

// relayCalls counts the requests n received for method on its relay channels.
func (g *fakeMultiGateway) relayCalls(n *fakeNode, method string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(n.encs[method])
}

// A terminal.open still awaiting its reply when a switch starts is not in the
// replay, and its attach is on the retiring link: once the reply arrives, the
// attach is opened again on the new link, ahead of its input.
func TestSwitchReopensTerminalOpenInFlight(t *testing.T) {
	s := connectP2P(t, true, func(n *fakeNode, _ *fakeDirect) {
		n.silent = map[string]bool{api.MethodTerminalOpen: true}
	})
	sid := session.CompositeID("n1", "argus:%1")
	opened := make(chan error, 1)
	go func() {
		opened <- s.c.Call(api.MethodTerminalOpen, api.TerminalOpenParams{TermID: "t1", SessionID: sid, Cols: 80, Rows: 24}, nil)
	}()
	waitUntil(t, "open sent on the relay", func() bool { return len(s.g.silentIDs(s.n)) == 1 })

	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	if n := s.d.callCount(api.MethodTerminalOpen); n != 0 {
		t.Fatalf("reattaches before the open's reply = %d, want 0", n)
	}
	s.g.replyRelay(s.n, s.g.silentIDs(s.n)[0], json.RawMessage(`null`))
	if err := <-opened; err != nil {
		t.Fatalf("terminal.open: %v", err)
	}
	if err := s.c.Call(api.MethodTerminalInput, api.TerminalInputParams{TermID: "t1", Data: []byte("x")}, nil); err != nil {
		t.Fatalf("terminal.input: %v", err)
	}
	opens := s.d.paramsOf(api.MethodTerminalOpen)
	if len(opens) != 1 {
		t.Fatalf("reattaches = %d, want 1", len(opens))
	}
	op, _ := api.Decode[api.TerminalOpenParams](opens[0])
	if op.TermID != "t1" || op.SessionID != "argus:%1" || op.Cols != 80 || op.Rows != 24 {
		t.Fatalf("reattach params = %+v", op)
	}
	order := s.d.methods()
	if i, j := slices.Index(order, api.MethodTerminalOpen), slices.Index(order, api.MethodTerminalInput); i < 0 || j < i {
		t.Fatalf("direct link methods = %v, want terminal.open before input", order)
	}
	if n := s.g.relayCalls(s.n, api.MethodTerminalInput); n != 0 {
		t.Fatalf("input sent on the retired relay %d times", n)
	}
}

// A terminal closed and opened again under the same id while its replay is in
// flight keeps the new attach: the replay's closed-meanwhile check does not
// close it, though the reopen's reply has not arrived.
func TestSwitchReplayKeepsReopenedTerminal(t *testing.T) {
	replayHold, reopenHold := make(chan struct{}), make(chan struct{})
	s := connectP2P(t, true, func(_ *fakeNode, d *fakeDirect) {
		d.openHolds = []chan struct{}{replayHold, reopenHold}
	})
	sid := session.CompositeID("n1", "argus:%1")
	open := api.TerminalOpenParams{TermID: "t1", SessionID: sid, Cols: 80, Rows: 24}
	if err := s.c.Call(api.MethodTerminalOpen, open, nil); err != nil {
		t.Fatalf("terminal.open: %v", err)
	}

	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	waitUntil(t, "reattach sent", func() bool { return s.d.callCount(api.MethodTerminalOpen) == 1 })
	if err := s.c.Call(api.MethodTerminalClose, api.TerminalCloseParams{TermID: "t1"}, nil); err != nil {
		t.Fatalf("terminal.close: %v", err)
	}
	reopened := make(chan error, 1)
	go func() { reopened <- s.c.Call(api.MethodTerminalOpen, open, nil) }()
	waitUntil(t, "reopen sent", func() bool { return s.d.callCount(api.MethodTerminalOpen) == 2 })

	close(replayHold)
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	close(reopenHold)
	if err := <-reopened; err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if n := s.d.callCount(api.MethodTerminalClose); n != 1 {
		t.Fatalf("closes = %d, want 1 (the caller's): methods = %v", n, s.d.methods())
	}
	s.c.mu.Lock()
	h := s.c.terms["t1"]
	s.c.mu.Unlock()
	if h == nil {
		t.Fatal("reopened attach not recorded")
	}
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
	terms, subs := len(s.c.terms), len(s.c.subs)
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

// A call waiting on a replay fails at once when the node is lost.
func TestLostNodeFailsTermReplayWait(t *testing.T) {
	s := connectP2P(t, true, nil)
	sid := session.CompositeID("n1", "argus:%1")
	if err := s.c.Call(api.MethodTerminalOpen, api.TerminalOpenParams{TermID: "t1", SessionID: sid, Cols: 80, Rows: 24}, nil); err != nil {
		t.Fatalf("terminal.open: %v", err)
	}
	s.c.mu.Lock()
	marks := s.c.markTermReplays("n1")
	s.c.mu.Unlock()
	got := make(chan error, 1)
	go func() {
		_, err := s.c.termLink("t1", api.MethodTerminalInput)
		got <- err
	}()
	select {
	case err := <-got:
		t.Fatalf("termLink returned while the reattach was pending: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	s.c.loseNode("n1", false)
	select {
	case err := <-got:
		if err == nil {
			t.Fatal("termLink succeeded for a lost node's attach")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("termLink still waiting after the node was lost")
	}
	// The replay's own end, after the loss, is a no-op.
	m := marks["t1"]
	s.c.endTermReplay(m.h, m.r, false)
	if !m.r.failed {
		t.Fatal("the loss's failure was overwritten")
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

// A direct link dropping while an upgrade replays its handles falls back to
// the relay, which replays them again.
func TestFallbackDuringReplay(t *testing.T) {
	hold := make(chan struct{})
	s := connectP2P(t, true, func(_ *fakeNode, d *fakeDirect) { d.openHold = hold })
	t.Cleanup(func() { close(hold) })
	sid := session.CompositeID("n1", "argus:%1")
	if err := s.c.Call(api.MethodTerminalOpen, api.TerminalOpenParams{TermID: "t1", SessionID: sid, Cols: 80, Rows: 24}, nil); err != nil {
		t.Fatalf("terminal.open: %v", err)
	}

	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	waitUntil(t, "reattach sent", func() bool { return s.d.callCount(api.MethodTerminalOpen) == 1 })
	s.d.killAll()
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "gateway"})
	if n := s.g.relayCalls(s.n, api.MethodTerminalOpen); n != 2 {
		t.Fatalf("relay terminal.open = %d, want 2 (open and reattach)", n)
	}
	if err := s.c.Call(api.MethodTerminalInput, api.TerminalInputParams{TermID: "t1", Data: []byte("x")}, nil); err != nil {
		t.Fatalf("terminal.input after fallback: %v", err)
	}
	if n := s.g.relayCalls(s.n, api.MethodTerminalInput); n != 1 {
		t.Fatalf("relay terminal.input = %d, want 1", n)
	}
}

// retire closes a replaced link once its in-flight calls drain, not before
// and not only at switchSettleTimeout.
func TestRetireWaitsForCallsToDrain(t *testing.T) {
	closed := make(chan struct{})
	var once sync.Once
	nc := &nodeChan{done: make(chan struct{})}
	nc.close = func() { once.Do(func() { close(closed) }) }
	nc.calls.Add(2)
	go retire(nc)
	nc.callDone()
	select {
	case <-closed:
		t.Fatal("retired with a call in flight")
	case <-time.After(100 * time.Millisecond):
	}
	nc.callDone()
	select {
	case <-closed:
	case <-time.After(switchSettleTimeout / 2):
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
