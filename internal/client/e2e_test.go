package client

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/e2e"
	"github.com/MunifTanjim/argus/internal/trustlog"
)

// fakeGatewayNode is one peer that plays BOTH the gateway (answers nodes.list /
// relay.open as normal RPCs) and the node (terminates the E2E channel in
// OnRelayFrame: handshake via e2e.Respond, then decrypt→handle→seal). The
// E2EClient talks to a single peer, so collapsing the two roles is faithful.
type fakeGatewayNode struct {
	nodeID  string
	nodeKey e2e.KeyPair
	peer    *api.Peer
	nodeCh  *api.Channel // set after handshake; only touched on the read loop
	// handle is invoked with (method, opened params) and returns (result, rpcErr,
	// preNotify) — preNotify (if non-nil) is sealed as a notification BEFORE the response.
	handle func(method string, params json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote)
	// postHandshake, when set, is sealed and sent immediately after msg2 — the node
	// pushing state the moment the channel exists, before any client request.
	postHandshake *fakeNote
}

type fakeNote struct {
	method string
	params json.RawMessage
	enc    api.Encoding // encoding of params and of the sealed frame
}

func newFakeGatewayNode(t *testing.T, nodeID string) (*fakeGatewayNode, net.Conn) {
	t.Helper()
	kp, _ := e2e.GenerateKeyPair()
	gwConn, clientConn := net.Pipe()
	f := &fakeGatewayNode{nodeID: nodeID, nodeKey: kp}
	f.peer = api.NewPeer(gwConn, api.PeerOptions{
		Dispatch: func(_ context.Context, method string, _ json.RawMessage) (any, error) {
			switch method {
			case api.MethodNodesList:
				return api.NodesListResult{Nodes: []api.NodeDescriptor{{
					ID: nodeID, Label: nodeID + "-box", Online: true,
					IdentityPubKey: base64.StdEncoding.EncodeToString(kp.Public),
				}}}, nil
			case api.MethodRelayOpen:
				return api.RelayOpenResult{ChanID: "c1"}, nil
			}
			return nil, &api.RPCError{Code: api.CodeMethodNotFound, Message: method}
		},
		OnRelayFrame: f.onFrame,
	})
	return f, clientConn
}

func (f *fakeGatewayNode) onFrame(_ *api.Peer, fr api.RelayFrame) {
	if fr.Method == api.MethodE2EHandshake {
		msg1, err := api.HandshakeFromFrame(fr)
		if err != nil {
			return
		}
		sess, _, msg2, err := e2e.Respond(f.nodeKey, api.ChannelPrologue(f.nodeID, fr.Route.ChanID), msg1)
		if err != nil {
			return
		}
		f.nodeCh = api.NewChannel(fr.Route.ChanID, sess)
		hf, _ := api.MarshalHandshakeFrame(fr.Route.ChanID, msg2)
		_ = f.peer.SendRawFrame(api.EncodingJSON, hf)
		if n := f.postHandshake; n != nil {
			nf, _ := f.nodeCh.SealNotificationFrame(api.EncodingJSON, n.method, api.RouteHeader{}, n.params)
			_ = f.peer.SendRawFrame(api.EncodingJSON, nf)
		}
		return
	}
	if f.nodeCh == nil {
		return
	}
	params, err := f.nodeCh.OpenParams(fr)
	if err != nil {
		return
	}
	result, rpcErr, note := f.handle(fr.Method, params)
	if note != nil { // seal the notification BEFORE the response (arrival order)
		nf, _ := f.nodeCh.SealNotificationFrame(api.EncodingJSON, note.method, api.RouteHeader{}, note.params)
		_ = f.peer.SendRawFrame(api.EncodingJSON, nf)
	}
	rf, _ := f.nodeCh.SealResponseFrame(api.EncodingJSON, fr.ID, result, rpcErr)
	_ = f.peer.SendRawFrame(api.EncodingJSON, rf)
}

// fakeNode is one node the fakeMultiGateway terminates a channel for.
type fakeNode struct {
	id     string
	key    e2e.KeyPair
	ch     *api.Channel // per-channel session, set at handshake (single read loop, no lock)
	handle func(method string, params json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote)
	// postHandshake, when set, is sealed right after msg2 — a real node pushes its
	// registry snapshot the moment the channel exists.
	postHandshake *fakeNote
	// beforeMsg2, when set, runs while the client is still blocked waiting for the
	// handshake reply — the window in which its channel is not yet registered.
	beforeMsg2 func()
	// plaintext, when true, skips the Noise handshake: the first sealed (=cleartext)
	// request frame lazily creates an identity channel instead.
	plaintext bool
	// plainChanID is the relay channel n.ch serves in plaintext mode.
	plainChanID string
	// tip is returned by node.identify over the authenticated channel.
	tip []byte
	// lockDisabled is advertised in the roster as LockDisabled.
	lockDisabled bool
	// cbor is reported as capabilities.cbor in the node.identify result.
	cbor bool
	// identifyParams and encs record node.identify params and per-method request
	// encodings; guarded by the gateway's mu.
	identifyParams []json.RawMessage
	encs           map[string][]api.Encoding
	// methods records the relay requests in arrival order; guarded by the
	// gateway's mu.
	methods []string
	// endpoints and p2pCap are advertised in the roster as P2PEndpoints and
	// capabilities.p2p.
	endpoints []string
	p2pCap    bool
	// silent methods get no reply; their request ids are kept in silentIDs
	// (guarded by the gateway's mu) so a test can answer them later.
	silent    map[string]bool
	silentIDs []*json.RawMessage
	// fs, when set, gives the node resumable link sessions (see fakeSessions);
	// sess is its relay channel's.
	fs   *fakeSessions
	sess atomic.Pointer[fakeSess]
}

// fakeMultiGateway is one peer playing the gateway for several nodes: nodes.list
// advertises all of them, relay.open{node_id} allocates a chan_id bound to that
// node, and OnRelayFrame routes handshake/sealed frames to the right node by chan_id.
// Set chain before Connect to serve a trust-log chain from trustlog.sync.
type fakeMultiGateway struct {
	peer   *api.Peer
	mu     sync.Mutex           // guards nodes/order/byChan/nextCh/gotHandshake/syncCallCount: addNode races the peer read loop
	nodes  map[string]*fakeNode // node id -> node
	order  []*fakeNode          // stable nodes.list order
	byChan map[string]*fakeNode // chan_id -> node
	nextCh int
	chain  []byte // served by trustlog.sync; nil = empty result
	// gotHandshake is set when any e2e.handshake frame is received; used to assert
	// that plaintext clients send none.
	gotHandshake  bool
	syncCallCount int         // incremented each time trustlog.sync is dispatched; guarded by mu
	cbor          bool        // reported as capabilities.cbor in server.info
	p2p           bool        // reported as capabilities.p2p in server.info
	relayClosed   chan string // chan_ids received in relay.close
	relayOpens    int         // relay.open calls; guarded by mu
	// relayOpenHook, when set, runs inside relay.open with the call count,
	// before the reply is sent; guarded by mu.
	relayOpenHook func(count int)
	// relayOpenErr, when set, fails relay.open with its error for the call
	// count; guarded by mu.
	relayOpenErr func(count int) error
	// sendMu serializes sealing on the node channels between the read loop and
	// test goroutines that inject frames.
	sendMu sync.Mutex
}

func newFakeMultiGateway(t *testing.T, nodes ...*fakeNode) (*fakeMultiGateway, net.Conn) {
	t.Helper()
	gwConn, clientConn := net.Pipe()
	g := &fakeMultiGateway{
		nodes:  map[string]*fakeNode{},
		byChan: map[string]*fakeNode{},

		relayClosed: make(chan string, 16),
	}
	for _, n := range nodes {
		g.nodes[n.id] = n
		g.order = append(g.order, n)
	}
	g.peer = api.NewPeer(gwConn, api.PeerOptions{
		Dispatch: func(_ context.Context, method string, params json.RawMessage) (any, error) {
			switch method {
			case api.MethodNodesList:
				var descs []api.NodeDescriptor
				for _, n := range g.snapshotNodes() {
					descs = append(descs, g.nodeDescriptor(n))
				}
				return api.NodesListResult{Nodes: descs}, nil
			case api.MethodRelayOpen:
				var p api.RelayOpenParams
				_ = json.Unmarshal(params, &p)
				n := g.node(p.NodeID)
				if n == nil {
					return nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: "unknown node"}
				}
				g.mu.Lock()
				g.relayOpens++
				count, hook, fail := g.relayOpens, g.relayOpenHook, g.relayOpenErr
				g.mu.Unlock()
				if hook != nil {
					hook(count)
				}
				if fail != nil {
					if err := fail(count); err != nil {
						return nil, err
					}
				}
				g.mu.Lock()
				g.nextCh++
				chID := "c" + strconv.Itoa(g.nextCh)
				g.byChan[chID] = n
				g.mu.Unlock()
				return api.RelayOpenResult{ChanID: chID}, nil
			case api.MethodRelayClose:
				var p api.RelayCloseParams
				_ = json.Unmarshal(params, &p)
				select {
				case g.relayClosed <- p.ChanID:
				default:
				}
				return nil, nil
			case api.MethodTrustLogSync:
				g.mu.Lock()
				g.syncCallCount++
				ch := g.chain
				g.mu.Unlock()
				if ch == nil {
					return api.TrustLogSyncResult{}, nil
				}
				entries, err := trustlog.ChainEntries(ch)
				if err != nil {
					return api.TrustLogSyncResult{}, nil
				}
				return api.TrustLogSyncResult{Entries: entries}, nil
			case api.MethodServerInfo:
				info := api.ServerInfo{Version: "test"}
				if g.cbor || g.p2p {
					info.Capabilities = &api.PeerCapabilities{CBOR: g.cbor, P2P: g.p2p}
				}
				return info, nil
			}
			return nil, &api.RPCError{Code: api.CodeMethodNotFound, Message: method}
		},
		OnRelayFrame: g.onFrame,
	})
	return g, clientConn
}

func (g *fakeMultiGateway) snapshotNodes() []*fakeNode {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]*fakeNode(nil), g.order...)
}

func (g *fakeMultiGateway) node(id string) *fakeNode {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.nodes[id]
}

// chanOf returns the id of a channel the gateway opened to n, or "".
func (g *fakeMultiGateway) chanOf(n *fakeNode) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	for id, node := range g.byChan {
		if node == n {
			return id
		}
	}
	return ""
}

func (g *fakeMultiGateway) nodeDescriptor(n *fakeNode) api.NodeDescriptor {
	return api.NodeDescriptor{
		ID: n.id, Label: n.id + "-box", Online: true,
		IdentityPubKey: base64.StdEncoding.EncodeToString(n.key.Public),
		LockDisabled:   n.lockDisabled,
		P2PEndpoints:   n.endpoints,
		Capabilities:   api.NodeCapabilities{P2P: n.p2pCap},
	}
}

// addNode makes n visible to nodes.list and relay.open, as a node joining the
// gateway mid-session does.
func (g *fakeMultiGateway) addNode(n *fakeNode) {
	g.mu.Lock()
	g.nodes[n.id] = n
	g.order = append(g.order, n)
	g.mu.Unlock()
}

// setChain updates the chain served by trustlog.sync. Safe to call from test
// goroutines while the gateway peer loop is running.
func (g *fakeMultiGateway) setChain(chain []byte) {
	g.mu.Lock()
	g.chain = chain
	g.mu.Unlock()
}

// emitNodeEvent pushes a roster notification, the gateway's only signal that a
// node's reachability changed.
func (g *fakeMultiGateway) emitNodeEvent(evType string, n *fakeNode) {
	nd := g.nodeDescriptor(n)
	nd.Online = evType != api.NodeEventOffline && evType != api.NodeEventRemoved
	_ = g.peer.Notify(api.MethodNodeEvent, api.NodeEvent{Type: evType, Node: nd})
}

func (g *fakeMultiGateway) onFrame(_ *api.Peer, f api.RelayFrame) {
	g.sendMu.Lock()
	after := g.onFrameLocked(f)
	g.sendMu.Unlock()
	if after != nil {
		after()
	}
}

// onFrameLocked handles f with sendMu held. A node with link sessions leaves
// the rest to the func it returns, run after sendMu is released: session
// sends take the sessions' lock first.
func (g *fakeMultiGateway) onFrameLocked(f api.RelayFrame) func() {
	g.mu.Lock()
	n := g.byChan[f.Route.ChanID]
	g.mu.Unlock()
	if n == nil {
		return nil
	}
	if f.Method == api.MethodE2EHandshake {
		g.mu.Lock()
		g.gotHandshake = true
		g.mu.Unlock()
		msg1, err := api.HandshakeFromFrame(f)
		if err != nil {
			return nil
		}
		sess, _, msg2, err := e2e.Respond(n.key, api.ChannelPrologue(n.id, f.Route.ChanID), msg1)
		if err != nil {
			return nil
		}
		n.ch = api.NewChannel(f.Route.ChanID, sess)
		if hook := n.beforeMsg2; hook != nil {
			hook()
		}
		hf, _ := api.MarshalHandshakeFrame(f.Route.ChanID, msg2)
		_ = g.peer.SendRawFrame(api.EncodingJSON, hf)
		if n.fs != nil {
			return g.openRelaySession(n, n.ch)
		}
		if note := n.postHandshake; note != nil {
			nf, _ := n.ch.SealNotificationFrame(api.EncodingJSON, note.method, api.RouteHeader{}, note.params)
			_ = g.peer.SendRawFrame(api.EncodingJSON, nf)
		}
		return nil
	}
	var opened func()
	if n.ch == nil || n.plaintext && n.plainChanID != f.Route.ChanID {
		if !n.plaintext {
			return nil
		}
		n.ch = api.NewPlainChannel(f.Route.ChanID)
		n.plainChanID = f.Route.ChanID
		if n.fs != nil {
			opened = g.openRelaySession(n, n.ch)
		}
	}
	ch := n.ch
	params, err := ch.OpenParams(f)
	if err != nil {
		return opened
	}
	if f.Enc == api.EncodingCBOR && len(params) > 0 {
		if params, err = api.CBORToJSON(params); err != nil {
			return opened
		}
	}
	g.mu.Lock()
	if n.encs == nil {
		n.encs = map[string][]api.Encoding{}
	}
	n.encs[f.Method] = append(n.encs[f.Method], f.Enc)
	n.methods = append(n.methods, f.Method)
	if f.Method == api.MethodNodeIdentify {
		n.identifyParams = append(n.identifyParams, params)
	}
	nodeCBOR := n.cbor
	silent := n.silent[f.Method]
	if silent {
		n.silentIDs = append(n.silentIDs, f.ID)
	}
	g.mu.Unlock()
	if silent {
		return opened
	}
	if n.fs != nil {
		return func() {
			if opened != nil {
				opened()
			}
			g.serveSessionRequest(n, ch, f, params, nodeCBOR)
		}
	}
	if f.Method == api.MethodNodeIdentify {
		res, _ := json.Marshal(api.IdentifyResult{ID: n.id, Tip: n.tip, Capabilities: api.NodeCapabilities{CBOR: nodeCBOR}})
		rf, _ := ch.SealResponseFrame(api.EncodingJSON, f.ID, res, nil)
		_ = g.peer.SendRawFrame(api.EncodingJSON, rf)
		return nil
	}
	if n.handle == nil {
		g.respondLocked(ch, f, nil, &api.RPCError{Code: api.CodeMethodNotFound, Message: f.Method})
		return nil
	}
	result, rpcErr, note := n.handle(f.Method, params)
	if note != nil {
		nf, _ := ch.SealNotificationFrame(note.enc, note.method, api.RouteHeader{}, note.params)
		_ = g.peer.SendRawFrame(note.enc, nf)
	}
	g.respondLocked(ch, f, result, rpcErr)
	return nil
}

// respondLocked seals and sends the reply to f on ch, in f's encoding. The
// caller holds sendMu.
func (g *fakeMultiGateway) respondLocked(ch *api.Channel, f api.RelayFrame, result json.RawMessage, rpcErr *api.RPCError) {
	if f.Enc == api.EncodingCBOR && result != nil {
		var v any
		_ = json.Unmarshal(result, &v)
		result, _ = api.CBORMarshal(v)
	}
	rf, _ := ch.SealResponseFrame(f.Enc, f.ID, result, rpcErr)
	_ = g.peer.SendRawFrame(f.Enc, rf)
}

// openRelaySession returns the work that gives n's new relay channel ch its
// own session and streams the snapshot through it.
func (g *fakeMultiGateway) openRelaySession(n *fakeNode, ch *api.Channel) func() {
	return func() {
		s := n.fs.open(ch, g.relaySender(ch))
		n.sess.Store(s)
		if note := n.postHandshake; note != nil {
			n.fs.notify(s, note.method, note.params)
		}
	}
}

// relaySender seals session notifications onto the relay channel ch.
func (g *fakeMultiGateway) relaySender(ch *api.Channel) func(string, uint64, json.RawMessage) {
	return func(method string, seq uint64, params json.RawMessage) {
		g.sendMu.Lock()
		defer g.sendMu.Unlock()
		_ = g.peer.SendRawFrame(api.EncodingJSON, sealNote(ch, method, seq, params))
	}
}

// serveSessionRequest answers a request on n's relay channel ch for a node
// with link sessions; notifications go through the channel's session.
func (g *fakeMultiGateway) serveSessionRequest(n *fakeNode, ch *api.Channel, f api.RelayFrame, params json.RawMessage, nodeCBOR bool) {
	reply := func(result json.RawMessage, rpcErr *api.RPCError) {
		g.sendMu.Lock()
		defer g.sendMu.Unlock()
		g.respondLocked(ch, f, result, rpcErr)
	}
	sess := n.sess.Load()
	switch f.Method {
	case api.MethodNodeIdentify:
		res := api.IdentifyResult{ID: n.id, Tip: n.tip, Capabilities: api.NodeCapabilities{CBOR: nodeCBOR}}
		res.ResumeToken = n.fs.identify(sess, params)
		b, _ := json.Marshal(res)
		reply(b, nil)
		return
	case api.MethodChannelResume, api.MethodChannelEnd:
		n.fs.serve(sess, ch, g.relaySender(ch), f.Method, params, reply, n.sess.Store)
		return
	}
	result, rpcErr, note := n.handle(f.Method, params)
	if note != nil {
		n.fs.notify(sess, note.method, note.params)
	}
	reply(result, rpcErr)
}

// requestEncs returns the encodings of the requests n received for method.
func (g *fakeMultiGateway) requestEncs(n *fakeNode, method string) []api.Encoding {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]api.Encoding(nil), n.encs[method]...)
}

func (g *fakeMultiGateway) setNodeCBOR(n *fakeNode, on bool) {
	g.mu.Lock()
	n.cbor = on
	g.mu.Unlock()
}

func (g *fakeMultiGateway) trustSyncCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.syncCallCount
}

func TestTrustChangedNudgeKicksSync(t *testing.T) {
	SetTrustSyncIntervalForTest(time.Hour)
	t.Cleanup(func() { SetTrustSyncIntervalForTest(5 * time.Minute) })

	signer, _ := trustlog.GenerateSigner()
	lg, _ := trustlog.NewGenesis([][]byte{signer.Public}, signer, nil)
	genesis := lg.Tip()

	node := &fakeNode{id: "n1", key: mustKP(t)}
	node.handle = func(string, json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote) {
		return nil, nil, nil
	}

	chain := trustlog.MarshalChain(lg.Entries())
	gw, clientConn := newFakeMultiGateway(t, node)
	gw.chain = chain
	defer gw.peer.Close()

	c, err := NewE2EClientWithGenesis(clientConn, genesis)
	if err != nil {
		t.Fatalf("NewE2EClientWithGenesis: %v", err)
	}
	defer c.Close()
	if err := c.Connect(); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	// Connect calls syncTrustLog once synchronously; record that baseline.
	baseCount := gw.trustSyncCount()

	// Deliver a NodeEventTrustChanged nudge via the gateway notification channel
	// (the same path onPeerNotify handles). The Node field is irrelevant for this event type.
	if err := gw.peer.Notify(api.MethodNodeEvent, api.NodeEvent{Type: api.NodeEventTrustChanged}); err != nil {
		t.Fatalf("Notify: %v", err)
	}

	// The nudge must trigger a prompt sync well within the 1-hour interval.
	deadline := time.After(3 * time.Second)
	for {
		select {
		case <-time.After(10 * time.Millisecond):
			if gw.trustSyncCount() > baseCount {
				return // sync happened promptly
			}
		case <-deadline:
			t.Fatalf("trust-log sync was not triggered within deadline after NodeEventTrustChanged (baseCount=%d, now=%d)", baseCount, gw.trustSyncCount())
		}
	}
}

func TestE2EClientRequestResponse(t *testing.T) {
	f, clientConn := newFakeGatewayNode(t, "n1")
	defer f.peer.Close()
	f.handle = func(_ string, params json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote) {
		return params, nil, nil // echo
	}

	c, err := NewE2EClient(clientConn)
	if err != nil {
		t.Fatalf("NewE2EClient: %v", err)
	}
	defer c.Close()
	if err := c.Connect(); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	var out map[string]any
	if err := c.callNode("n1", "sessions.input", map[string]any{"text": "hi"}, &out); err != nil {
		t.Fatalf("callNode: %v", err)
	}
	if out["text"] != "hi" {
		t.Errorf("echo = %v, want text=hi", out)
	}
}

func TestE2EClientErrorResponse(t *testing.T) {
	f, clientConn := newFakeGatewayNode(t, "n1")
	defer f.peer.Close()
	f.handle = func(string, json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote) {
		return nil, &api.RPCError{Code: api.CodeInternalError, Message: "boom"}, nil
	}

	c, _ := NewE2EClient(clientConn)
	defer c.Close()
	if err := c.Connect(); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	err := c.callNode("n1", "sessions.kill", nil, nil)
	rpcErr, ok := err.(*api.RPCError)
	if !ok || rpcErr.Message != "boom" {
		t.Fatalf("callNode err = %v (%T), want *api.RPCError boom", err, err)
	}
}

func TestE2EClientUnknownNode(t *testing.T) {
	f, clientConn := newFakeGatewayNode(t, "n1")
	defer f.peer.Close()
	f.handle = func(string, json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote) { return nil, nil, nil }
	c, _ := NewE2EClient(clientConn)
	defer c.Close()
	if err := c.Connect(); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if err := c.callNode("nope", "ping", nil, nil); err == nil {
		t.Fatal("callNode to an unknown node must error")
	}
}

func TestE2EClientStreamsNotifications(t *testing.T) {
	f, clientConn := newFakeGatewayNode(t, "n1")
	defer f.peer.Close()
	// On this request the node seals a notification BEFORE the response, so the
	// client must Open both (in arrival order) — the response drains via callNode,
	// the notification via Events().
	f.handle = func(_ string, _ json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote) {
		return json.RawMessage(`{"ok":true}`), nil, &fakeNote{
			method: "test.note", params: json.RawMessage(`{"n":9}`),
		}
	}

	c, _ := NewE2EClient(clientConn)
	defer c.Close()
	if err := c.Connect(); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	var out map[string]any
	if err := c.callNode("n1", "sessions.refresh", nil, &out); err != nil {
		t.Fatalf("callNode: %v", err)
	}
	if out["ok"] != true {
		t.Errorf("response = %v, want ok=true", out)
	}

	select {
	case ev := <-c.Events():
		if ev.Method != "test.note" {
			t.Fatalf("notification method = %q", ev.Method)
		}
		var got map[string]int
		if err := json.Unmarshal(ev.Params, &got); err != nil || got["n"] != 9 {
			t.Fatalf("notification params = %s err=%v", ev.Params, err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no notification delivered to Events()")
	}
}

func TestE2EClientForwardsProjectChanged(t *testing.T) {
	f, clientConn := newFakeGatewayNode(t, "n1")
	defer f.peer.Close()
	f.handle = func(_ string, _ json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote) {
		return json.RawMessage(`{}`), nil, &fakeNote{method: api.MethodProjectChanged, params: json.RawMessage(`{}`)}
	}

	c, _ := NewE2EClient(clientConn)
	defer c.Close()
	if err := c.Connect(); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if err := c.callNode("n1", "sessions.refresh", nil, nil); err != nil {
		t.Fatalf("callNode: %v", err)
	}

	select {
	case ev := <-c.Events():
		if ev.Method != api.MethodProjectChanged || string(ev.Params) != `{}` {
			t.Fatalf("notification = %s %s, want project.changed {}", ev.Method, ev.Params)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("project.changed never reached Events()")
	}
}

// A node that pushes as soon as its channel is up (registry snapshot) sends the
// first sealed frame right behind msg2. The client must have the channel usable
// by then: dropping that frame both loses the state and desyncs the dec-nonce,
// killing every later frame on the channel.
func TestE2EClientReceivesNotificationRightAfterHandshake(t *testing.T) {
	f, clientConn := newFakeGatewayNode(t, "n1")
	defer f.peer.Close()
	f.postHandshake = &fakeNote{method: "test.snapshot", params: json.RawMessage(`{"n":1}`)}
	f.handle = func(_ string, _ json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote) {
		return json.RawMessage(`{"ok":true}`), nil, nil
	}

	c, _ := NewE2EClient(clientConn)
	defer c.Close()
	if err := c.Connect(); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	select {
	case ev := <-c.Events():
		if ev.Method != "test.snapshot" {
			t.Fatalf("notification method = %q, want test.snapshot", ev.Method)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("post-handshake notification never reached Events()")
	}

	// The channel must still decrypt: a dropped frame would have desynced it.
	var out map[string]any
	if err := c.callNode("n1", "sessions.refresh", nil, &out); err != nil {
		t.Fatalf("callNode after post-handshake notification: %v", err)
	}
	if out["ok"] != true {
		t.Errorf("response = %v, want ok=true", out)
	}
}

func TestE2EClientConcurrentCallsOrdered(t *testing.T) {
	f, clientConn := newFakeGatewayNode(t, "n1")
	defer f.peer.Close()
	f.handle = func(_ string, params json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote) {
		return params, nil, nil // echo the seq back
	}
	c, _ := NewE2EClient(clientConn)
	defer c.Close()
	if err := c.Connect(); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	const n = 20
	errc := make(chan error, n)
	for i := 0; i < n; i++ {
		go func(seq int) {
			var out map[string]int
			if err := c.callNode("n1", "sessions.input", map[string]int{"seq": seq}, &out); err != nil {
				errc <- err
				return
			}
			if out["seq"] != seq {
				errc <- fmtErr(seq, out["seq"])
				return
			}
			errc <- nil
		}(i)
	}
	for i := 0; i < n; i++ {
		if err := <-errc; err != nil {
			t.Fatalf("concurrent call: %v", err)
		}
	}
}

func fmtErr(want, got int) error { return &mismatch{want, got} }

type mismatch struct{ want, got int }

func (e *mismatch) Error() string {
	return "seq mismatch: got " + strconv.Itoa(e.got) + " want " + strconv.Itoa(e.want)
}

// debugAuthTip returns a copy of the tip learned over the authenticated channel
// for the given identity public key. Test-only.
func (m *E2EClient) debugAuthTip(identityPub []byte) []byte {
	tip, _ := m.authTipEntry(identityPub)
	return tip
}

// byNodeSnapshot returns a snapshot of the current byNode map (test-only accessor).
func (m *E2EClient) byNodeSnapshot() map[string]*nodeChan {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]*nodeChan, len(m.nodes))
	for k, v := range m.linksLocked() {
		out[k] = v
	}
	return out
}

// short timeouts keep the suite fast if something wedges
func init() { callTimeout = 3 * time.Second; handshakeTimeoutNs.Store(int64(3 * time.Second)) }

func mustKP(t *testing.T) e2e.KeyPair {
	t.Helper()
	kp, err := e2e.GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}
	return kp
}

// newE2EClientForTest writes chain (if provided) to chainPath, then constructs an
// E2EClient pinned to head. The server end of the pipe is unused — we only assert
// on the constructed trust state, not on the wire.
func newE2EClientForTest(t *testing.T, head []byte, chainPath string, chain ...[]byte) (*E2EClient, error) {
	t.Helper()
	if len(chain) == 1 {
		if err := os.WriteFile(chainPath, chain[0], 0o600); err != nil {
			t.Fatalf("seed chain: %v", err)
		}
	}
	_, cli := net.Pipe()
	return NewE2EClientWithIdentity(cli, mustKP(t), head, chainPath)
}

func TestClientTrustStorePersists(t *testing.T) {
	signer, _ := trustlog.GenerateSigner()
	log, _ := trustlog.NewGenesis([][]byte{signer.Public}, signer, nil)
	head := log.Tip()
	dev := bytes.Repeat([]byte{0x44}, 32)
	_ = log.AuthorizeDevice(dev, signer)
	chain := trustlog.MarshalChain(log.Entries())

	dir := t.TempDir()
	path := filepath.Join(dir, "client-trustlog-chain")

	// A client seeded with the chain on disk authorizes the device immediately.
	c1, err := newE2EClientForTest(t, head, path, chain)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	if !c1.trust.DeviceAuthorized(dev) {
		t.Fatal("client should load the persisted chain and authorize the device")
	}

	// Rollback resistance: ingesting a shorter (genesis-only) strict-prefix chain
	// is a no-op that keeps the current chain (changed=false), never a rollback.
	genesisOnly := trustlog.MarshalChain(log.Entries()[:1])
	if changed, ierr := c1.trust.Ingest(genesisOnly); ierr != nil || changed {
		t.Fatalf("shorter chain must be a no-op: changed=%v err=%v", changed, ierr)
	}
	if !c1.trust.DeviceAuthorized(dev) {
		t.Fatal("state must remain on the longer chain after a rollback attempt")
	}
}

func TestClientSkipsUnauthorizedNode(t *testing.T) {
	signer, _ := trustlog.GenerateSigner()
	lg, _ := trustlog.NewGenesis([][]byte{signer.Public}, signer, nil)
	head := lg.Tip()

	self := mustKP(t)
	authNode := &fakeNode{id: "nodeAuth", key: mustKP(t)}
	unauthNode := &fakeNode{id: "nodeUnauth", key: mustKP(t)}

	// Only this client and nodeAuth are authorized in the chain.
	_ = lg.AuthorizeDevice(self.Public, signer)
	_ = lg.AuthorizeDevice(authNode.key.Public, signer)
	chain := trustlog.MarshalChain(lg.Entries())

	noop := func(_ string, _ json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote) {
		return nil, nil, nil
	}
	authNode.handle = noop
	unauthNode.handle = noop

	gw, clientConn := newFakeMultiGateway(t, authNode, unauthNode)
	gw.chain = chain
	defer gw.peer.Close()

	c, err := NewE2EClientWithIdentity(clientConn, self, head, "")
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	defer c.Close()

	if err := c.Connect(); err != nil {
		t.Fatalf("connect: %v", err)
	}

	snap := c.byNodeSnapshot()
	if _, ok := snap["nodeAuth"]; !ok {
		t.Fatal("authorized node should have a channel")
	}
	if _, ok := snap["nodeUnauth"]; ok {
		t.Fatal("unauthorized node must be skipped (no channel)")
	}
}

// A rostered node that is offline (within grace, no live relay peer) or otherwise
// unreachable (relay.open → unknown node) must not abort the whole session: Connect
// skips it and keeps the reachable nodes.
func TestClientConnectSkipsOfflineAndUnreachableNodes(t *testing.T) {
	good := &fakeNode{id: "good", key: mustKP(t)}
	good.handle = func(_ string, params json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote) {
		return params, nil, nil // echo
	}
	offlineKey := mustKP(t)
	phantomKey := mustKP(t)

	gwConn, clientConn := net.Pipe()
	g := &fakeMultiGateway{nodes: map[string]*fakeNode{"good": good}, byChan: map[string]*fakeNode{}}
	g.peer = api.NewPeer(gwConn, api.PeerOptions{
		Dispatch: func(_ context.Context, method string, params json.RawMessage) (any, error) {
			switch method {
			case api.MethodNodesList:
				return api.NodesListResult{Nodes: []api.NodeDescriptor{
					{ID: "good", Label: "good", Online: true, IdentityPubKey: base64.StdEncoding.EncodeToString(good.key.Public)},
					{ID: "offline", Label: "offline", Online: false, IdentityPubKey: base64.StdEncoding.EncodeToString(offlineKey.Public)},
					{ID: "phantom", Label: "phantom", Online: true, IdentityPubKey: base64.StdEncoding.EncodeToString(phantomKey.Public)},
				}}, nil
			case api.MethodRelayOpen:
				var p api.RelayOpenParams
				_ = json.Unmarshal(params, &p)
				if p.NodeID != "good" { // offline must never reach here; phantom has no peer
					return nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: "unknown node: " + p.NodeID}
				}
				g.mu.Lock()
				g.nextCh++
				chID := "c" + strconv.Itoa(g.nextCh)
				g.byChan[chID] = good
				g.mu.Unlock()
				return api.RelayOpenResult{ChanID: chID}, nil
			}
			return nil, &api.RPCError{Code: api.CodeMethodNotFound, Message: method}
		},
		OnRelayFrame: g.onFrame,
	})
	defer g.peer.Close()

	c, err := NewE2EClient(clientConn)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	defer c.Close()

	if err := c.Connect(); err != nil {
		t.Fatalf("connect must not fail on one offline/unreachable node: %v", err)
	}

	snap := c.byNodeSnapshot()
	if _, ok := snap["good"]; !ok {
		t.Fatal("reachable node should have a channel")
	}
	if _, ok := snap["offline"]; ok {
		t.Fatal("offline node must be skipped (no relay.open, no channel)")
	}
	if _, ok := snap["phantom"]; ok {
		t.Fatal("unreachable node must be skipped fail-soft (no channel)")
	}

	var out map[string]any
	if err := c.callNode("good", "sessions.input", map[string]any{"text": "hi"}, &out); err != nil {
		t.Fatalf("callNode good: %v", err)
	}
	if out["text"] != "hi" {
		t.Errorf("echo = %v, want text=hi", out)
	}
}

func TestClientDisabledStoreConnectsAll(t *testing.T) {
	signer, _ := trustlog.GenerateSigner()
	secret, err := trustlog.GenerateDisablementSecret()
	if err != nil {
		t.Fatalf("GenerateDisablementSecret: %v", err)
	}
	commitment := trustlog.DisablementCommitment(secret)
	lg, _ := trustlog.NewGenesis([][]byte{signer.Public}, signer, [][]byte{commitment})
	head := lg.Tip()

	authNode := &fakeNode{id: "nodeAuth", key: mustKP(t)}
	unauthNode := &fakeNode{id: "nodeUnauth", key: mustKP(t)}

	_ = lg.AuthorizeDevice(authNode.key.Public, signer)
	chain := trustlog.MarshalChain(lg.Entries())

	noop := func(_ string, _ json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote) {
		return nil, nil, nil
	}
	authNode.handle = noop
	unauthNode.handle = noop

	gw, clientConn := newFakeMultiGateway(t, authNode, unauthNode)
	gw.chain = chain
	defer gw.peer.Close()

	c, err := NewE2EClientWithGenesis(clientConn, head)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	defer c.Close()

	// Ingest the chain and disable the trust store before connecting, so
	// enforcement is already off when Connect runs.
	if _, err := c.trust.Ingest(chain); err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	if _, err := c.trust.Disable(secret, signer); err != nil {
		t.Fatalf("Disable: %v", err)
	}

	// The fake gateway serves only the pre-disable chain (gw.chain). During
	// Connect, syncTrustLog's Ingest rejects that shorter chain (rollback
	// resistance), so the disabled state is preserved when channelling nodes.
	if err := c.Connect(); err != nil {
		t.Fatalf("connect: %v", err)
	}

	snap := c.byNodeSnapshot()
	if _, ok := snap["nodeAuth"]; !ok {
		t.Fatal("authorized node should have a channel")
	}
	if _, ok := snap["nodeUnauth"]; !ok {
		t.Fatal("disabled store must open a channel to the otherwise-unauthorized node")
	}
}

// TestClientKnownSetCachedByTip verifies that checkTipConsistencyWithChain caches the
// entry-hash set keyed on the resolved chain tip and reuses it on an unchanged tick,
// then rebuilds it when the tip advances.
func TestClientKnownSetCachedByTip(t *testing.T) {
	signer, _ := trustlog.GenerateSigner()
	lg, _ := trustlog.NewGenesis([][]byte{signer.Public}, signer, nil)
	head := lg.Tip()
	_ = lg.AuthorizeDevice(bytes.Repeat([]byte{0x44}, 32), signer)
	entries := lg.Entries()
	chain := trustlog.MarshalChain(entries)
	chainTip := trustlog.HashEntry(&entries[len(entries)-1])

	_, cli := net.Pipe()
	m, err := NewE2EClientWithIdentity(cli, mustKP(t), head, "")
	if err != nil {
		t.Fatalf("NewE2EClientWithIdentity: %v", err)
	}
	defer m.Close()
	if _, err := m.trust.Ingest(chain); err != nil {
		t.Fatalf("Ingest: %v", err)
	}

	// Add a tip directly so the early-return guard does not skip the body.
	key := string(bytes.Repeat([]byte{0xab}, 32))
	m.mu.Lock()
	m.authTip[key] = chainTip
	m.mu.Unlock()

	// Prime: first pass builds and caches the known-set.
	m.checkTipConsistencyWithChain(chain, chainTip)
	m.mu.Lock()
	tip1 := append([]byte(nil), m.knownSetTip...)
	set1 := m.knownSet
	m.mu.Unlock()
	if set1 == nil || len(tip1) == 0 {
		t.Fatal("expected known-set cached after first pass")
	}

	// Unchanged chain: mark the cached map with a sentinel key and verify the
	// second pass does NOT replace it (same map instance ⇒ sentinel still present).
	const sentinel = "\xff_tip_cache_sentinel"
	m.mu.Lock()
	m.knownSet[sentinel] = true
	m.mu.Unlock()

	m.checkTipConsistencyWithChain(chain, chainTip)

	m.mu.Lock()
	hasSentinel := m.knownSet[sentinel]
	m.mu.Unlock()
	if !hasSentinel {
		t.Fatal("unchanged-chain tick must reuse the cached known-set, not rebuild it")
	}

	// Changed tip: extend the chain by one entry; the cache must rebuild.
	// The sentinel must be gone (new map allocated for new tip).
	_ = lg.AuthorizeDevice(bytes.Repeat([]byte{0x55}, 32), signer)
	newEntries := lg.Entries()
	newChain := trustlog.MarshalChain(newEntries)
	newChainTip := trustlog.HashEntry(&newEntries[len(newEntries)-1])
	if _, err := m.trust.Ingest(newChain); err != nil {
		t.Fatalf("Ingest extended chain: %v", err)
	}

	m.checkTipConsistencyWithChain(newChain, newChainTip)

	m.mu.Lock()
	hasSentinelAfter := m.knownSet[sentinel]
	m.mu.Unlock()
	if hasSentinelAfter {
		t.Fatal("changed chain tip must rebuild the known-set, not reuse the stale cache")
	}
}

func TestPushRegisterFansOutToAllNodes(t *testing.T) {
	var mu sync.Mutex
	received := map[string]int{}

	makeHandler := func(id string) func(string, json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote) {
		return func(method string, _ json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote) {
			if method == api.MethodPushRegister {
				mu.Lock()
				received[id]++
				mu.Unlock()
			}
			return nil, nil, nil
		}
	}

	n1 := &fakeNode{id: "n1", key: mustKP(t), handle: makeHandler("n1")}
	n2 := &fakeNode{id: "n2", key: mustKP(t), handle: makeHandler("n2")}
	gw, clientConn := newFakeMultiGateway(t, n1, n2)
	defer gw.peer.Close()

	c, err := NewE2EClient(clientConn)
	if err != nil {
		t.Fatalf("NewE2EClient: %v", err)
	}
	defer c.Close()
	if err := c.Connect(); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	if err := c.Call(api.MethodPushRegister, nil, nil); err != nil {
		t.Fatalf("push.register: %v", err)
	}

	mu.Lock()
	r1, r2 := received["n1"], received["n2"]
	mu.Unlock()
	if r1 != 1 || r2 != 1 {
		t.Errorf("push.register reached n1=%d n2=%d times, want 1 each", r1, r2)
	}
}

func TestPushTestReturnsGoneOnlyIfAllNodesGone(t *testing.T) {
	gone := &api.RPCError{Code: api.CodePushGone, Message: "gone"}
	okHandler := func(_ string, _ json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote) {
		return nil, nil, nil
	}
	goneHandler := func(_ string, _ json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote) {
		return nil, gone, nil
	}

	// partial success: n1 succeeds, n2 reports gone -> overall success
	t.Run("partial-success", func(t *testing.T) {
		n1 := &fakeNode{id: "n1", key: mustKP(t), handle: okHandler}
		n2 := &fakeNode{id: "n2", key: mustKP(t), handle: goneHandler}
		gw, clientConn := newFakeMultiGateway(t, n1, n2)
		defer gw.peer.Close()
		c, err := NewE2EClient(clientConn)
		if err != nil {
			t.Fatalf("NewE2EClient: %v", err)
		}
		defer c.Close()
		if err := c.Connect(); err != nil {
			t.Fatalf("Connect: %v", err)
		}
		if err := c.Call(api.MethodPushTest, nil, nil); err != nil {
			t.Errorf("partial-success push.test should return nil, got %v", err)
		}
	})

	// all gone: n1 gone, n2 gone -> CodePushGone
	t.Run("all-gone", func(t *testing.T) {
		n1 := &fakeNode{id: "n1", key: mustKP(t), handle: goneHandler}
		n2 := &fakeNode{id: "n2", key: mustKP(t), handle: goneHandler}
		gw, clientConn := newFakeMultiGateway(t, n1, n2)
		defer gw.peer.Close()
		c, err := NewE2EClient(clientConn)
		if err != nil {
			t.Fatalf("NewE2EClient: %v", err)
		}
		defer c.Close()
		if err := c.Connect(); err != nil {
			t.Fatalf("Connect: %v", err)
		}
		err = c.Call(api.MethodPushTest, nil, nil)
		rpcErr, isRPC := err.(*api.RPCError)
		if !isRPC || rpcErr.Code != api.CodePushGone {
			t.Errorf("all-gone push.test: want CodePushGone, got %v", err)
		}
	})
}

// TestByNodeWrittenBeforeSessionEventDelivered pins the happens-before guarantee:
// byNode must be written before the node's first session.event reaches the consumer.
// A consumer that calls sessions.list or callNode in response to that event must find
// the node. The test is deterministic because the read loop is single-threaded —
// byNode is written before the postHandshake frame is even dispatched, so by the
// time the event exits c.Events() the registration is visible.
func TestByNodeWrittenBeforeSessionEventDelivered(t *testing.T) {
	n := &fakeNode{
		id:  "snap-node",
		key: mustKP(t),
		postHandshake: &fakeNote{
			method: api.MethodSessionEvent,
			params: json.RawMessage(`{"type":"added","session":{"id":"s1"}}`),
		},
		handle: func(_ string, _ json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote) {
			return nil, nil, nil
		},
	}
	gw, clientConn := newFakeMultiGateway(t, n)
	defer gw.peer.Close()

	c, err := NewE2EClient(clientConn)
	if err != nil {
		t.Fatalf("NewE2EClient: %v", err)
	}
	defer c.Close()
	if err := c.Connect(); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev := <-c.Events():
			if ev.Method != api.MethodSessionEvent {
				continue
			}
			if _, ok := c.byNodeSnapshot()[n.id]; !ok {
				t.Fatalf("session.event for %q reached consumer but node not in byNode", n.id)
			}
			return
		case <-deadline:
			t.Fatal("no session.event received within deadline")
		}
	}
}

func TestAuthTipLearnedOverChannel(t *testing.T) {
	tip1 := bytes.Repeat([]byte{0x01}, 32)
	tip2 := bytes.Repeat([]byte{0x02}, 32)

	n1 := &fakeNode{id: "na", key: mustKP(t), tip: tip1}
	n2 := &fakeNode{id: "nb", key: mustKP(t), tip: tip2}

	gw, clientConn := newFakeMultiGateway(t, n1, n2)
	defer gw.peer.Close()

	c, err := NewE2EClient(clientConn)
	if err != nil {
		t.Fatalf("NewE2EClient: %v", err)
	}
	defer c.Close()
	if err := c.Connect(); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	if got := c.debugAuthTip(n1.key.Public); !bytes.Equal(got, tip1) {
		t.Errorf("node na: authTip = %x, want %x", got, tip1)
	}
	if got := c.debugAuthTip(n2.key.Public); !bytes.Equal(got, tip2) {
		t.Errorf("node nb: authTip = %x, want %x", got, tip2)
	}
}

// TestTipConsistencyOverChannel drives the authenticated tip cross-check: a node
// answering node.identify with a tip absent from the client's resolved chain trips
// equivocation after the miss threshold, while all-in-chain tips stay quiet.
func TestTipConsistencyOverChannel(t *testing.T) {
	clientTrustSyncInterval.Store(int64(10 * time.Minute)) // no background tick races the manual drives
	t.Cleanup(func() { clientTrustSyncInterval.Store(int64(5 * time.Minute)) })

	self := mustKP(t)
	build := func(t *testing.T) (nodeA, nodeB *fakeNode, chain, genesis, chainHead []byte) {
		t.Helper()
		signer, _ := trustlog.GenerateSigner()
		lg, _ := trustlog.NewGenesis([][]byte{signer.Public}, signer, nil)
		genesis = lg.Tip()
		nodeA = &fakeNode{id: "na", key: mustKP(t)}
		nodeB = &fakeNode{id: "nb", key: mustKP(t)}
		_ = lg.AuthorizeDevice(self.Public, signer)
		_ = lg.AuthorizeDevice(nodeA.key.Public, signer)
		_ = lg.AuthorizeDevice(nodeB.key.Public, signer)
		entries := lg.Entries()
		chain = trustlog.MarshalChain(entries)
		chainHead = trustlog.HashEntry(&entries[len(entries)-1])
		noop := func(string, json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote) {
			return nil, nil, nil
		}
		nodeA.handle = noop
		nodeB.handle = noop
		return nodeA, nodeB, chain, genesis, chainHead
	}

	connect := func(t *testing.T, nodeA, nodeB *fakeNode, chain, genesis []byte) *E2EClient {
		t.Helper()
		gw, clientConn := newFakeMultiGateway(t, nodeA, nodeB)
		gw.chain = chain
		t.Cleanup(func() { gw.peer.Close() })
		c, err := NewE2EClientWithIdentity(clientConn, self, genesis, "")
		if err != nil {
			t.Fatalf("new: %v", err)
		}
		t.Cleanup(func() { c.Close() })
		if err := c.Connect(); err != nil {
			t.Fatalf("connect: %v", err)
		}
		return c
	}

	t.Run("off-chain-tip-trips", func(t *testing.T) {
		nodeA, nodeB, chain, genesis, chainHead := build(t)
		nodeA.tip = chainHead
		nodeB.tip = bytes.Repeat([]byte{0x99}, 32) // never in the resolved chain
		c := connect(t, nodeA, nodeB, chain, genesis)
		for i := 0; i < 3; i++ { // > miss threshold
			c.syncTrustLog()
		}
		if !c.Equivocation() {
			t.Fatal("an off-chain tip read over the channel must trip equivocation")
		}
	})

	t.Run("in-chain-tips-quiet", func(t *testing.T) {
		nodeA, nodeB, chain, genesis, chainHead := build(t)
		nodeA.tip = chainHead
		nodeB.tip = chainHead
		c := connect(t, nodeA, nodeB, chain, genesis)
		for i := 0; i < 4; i++ {
			c.syncTrustLog()
		}
		if c.Equivocation() {
			t.Fatal("all in-chain tips must not trip equivocation")
		}
	})
}

func TestE2EClientPlaintextNoHandshake(t *testing.T) {
	n1 := &fakeNode{
		id:        "n1",
		key:       mustKP(t),
		plaintext: true,
		handle: func(_ string, _ json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote) {
			return json.RawMessage(`[]`), nil, nil
		},
	}
	gw, clientConn := newFakeMultiGateway(t, n1)
	defer gw.peer.Close()

	c, err := NewE2EClientPlain(clientConn)
	if err != nil {
		t.Fatalf("NewE2EClientPlain: %v", err)
	}
	defer c.Close()

	if err := c.Connect(); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	var sessions []any
	if err := c.callNode("n1", api.MethodSessionsList, nil, &sessions); err != nil {
		t.Fatalf("callNode sessions.list: %v", err)
	}

	gw.mu.Lock()
	hadHandshake := gw.gotHandshake
	gw.mu.Unlock()
	if hadHandshake {
		t.Error("plaintext client must not send e2e.handshake frame")
	}
}

// TestPlaintextClientOpensChannelWithNoIdentityKey is the regression guard for
// Risk A: a node running without E2EE never calls SetIdentityKey, so its roster
// entry has IdentityPubKey == "". The plaintext client must not skip such nodes —
// it must open a channel and complete a call through it.
func TestPlaintextClientOpensChannelWithNoIdentityKey(t *testing.T) {
	n1 := &fakeNode{
		id:        "n1",
		key:       e2e.KeyPair{}, // zero Public → nodeDescriptor produces IdentityPubKey: ""
		plaintext: true,
		handle: func(_ string, _ json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote) {
			return json.RawMessage(`[]`), nil, nil
		},
	}
	gw, clientConn := newFakeMultiGateway(t, n1)
	defer gw.peer.Close()

	c, err := NewE2EClientPlain(clientConn)
	if err != nil {
		t.Fatalf("NewE2EClientPlain: %v", err)
	}
	defer c.Close()

	if err := c.Connect(); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	snap := c.byNodeSnapshot()
	if _, ok := snap["n1"]; !ok {
		t.Fatal("plaintext client must open a channel to a node with empty IdentityPubKey")
	}

	var sessions []any
	if err := c.callNode("n1", api.MethodSessionsList, nil, &sessions); err != nil {
		t.Fatalf("callNode sessions.list on keyless node: %v", err)
	}

	gw.mu.Lock()
	hadHandshake := gw.gotHandshake
	gw.mu.Unlock()
	if hadHandshake {
		t.Error("plaintext client must not send e2e.handshake frame")
	}
}

func TestE2EClientProjectAddCompositesProjectID(t *testing.T) {
	f, clientConn := newFakeGatewayNode(t, "n1")
	defer f.peer.Close()
	var got api.ProjectAddParams
	f.handle = func(_ string, params json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote) {
		_ = json.Unmarshal(params, &got)
		return json.RawMessage(`{"project_id":"local1","name":"proj"}`), nil, nil
	}
	c, err := NewE2EClient(clientConn)
	if err != nil {
		t.Fatalf("NewE2EClient: %v", err)
	}
	defer c.Close()
	if err := c.Connect(); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	var res api.ProjectAddResult
	if err := c.Call(api.MethodProjectAdd, api.ProjectAddParams{NodeID: "n1", Path: "/x"}, &res); err != nil {
		t.Fatalf("Call: %v", err)
	}
	if res.ProjectID != "n1:local1" || res.Name != "proj" {
		t.Errorf("result = %+v, want project_id n1:local1 name proj", res)
	}
	if got.Path != "/x" {
		t.Errorf("node got path %q, want /x", got.Path)
	}
}
