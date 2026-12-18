package gateway

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/push"
	"github.com/MunifTanjim/argus/internal/trustlog"
)

// TestClientServerServesVAPIDKey guards a regression where the unified client
// server stopped registering the push methods (registerPush was only called by
// the deleted plaintext server), so push.vapidKey returned "method not found"
// and mobile devices could never fetch the key to register.
func TestClientServerServesVAPIDKey(t *testing.T) {
	s := NewServer(New(0), nil, nil)
	s.SetVAPIDPublicKey("test-vapid-pub")
	res, err := s.clientSrv.DispatchFunc()(context.Background(), api.MethodPushVAPIDKey, nil)
	if err != nil {
		t.Fatalf("push.vapidKey dispatch: %v", err)
	}
	got, ok := res.(api.PushVAPIDKey)
	if !ok {
		t.Fatalf("result type = %T, want api.PushVAPIDKey", res)
	}
	if got.Key != "test-vapid-pub" {
		t.Fatalf("vapid key = %q, want test-vapid-pub", got.Key)
	}
}

type delivererFunc func(context.Context, string, []byte, string, string) error

func (f delivererFunc) Deliver(ctx context.Context, ep string, b []byte, ttl, u string) error {
	return f(ctx, ep, b, ttl, u)
}

func TestNodeDispatchPushDeliverReportsGone(t *testing.T) {
	s := NewServer(New(0), nil, nil)
	var gotBody []byte
	s.SetPushDeliverer(delivererFunc(func(_ context.Context, _ string, body []byte, _, _ string) error {
		gotBody = body
		return push.ErrGone
	}))

	gwConn, nodeConn := net.Pipe()
	defer gwConn.Close()

	nodePeer := api.NewPeer(nodeConn, api.PeerOptions{
		Dispatch: func(_ context.Context, method string, _ json.RawMessage) (any, error) {
			if method == api.MethodNodeIdentify {
				return api.IdentifyResult{ID: "n1", Label: "n1"}, nil
			}
			return nil, &api.RPCError{Code: api.CodeMethodNotFound, Message: "method not found: " + method}
		},
	})
	defer nodePeer.Close()
	go s.serveNode(gwConn)

	eventually(t, func() bool {
		s.relayMu.Lock()
		defer s.relayMu.Unlock()
		return s.nodePeers["n1"] != nil
	})

	var result api.PushDeliverResult
	err := nodePeer.Call(api.MethodPushDeliver, api.PushDeliverParams{
		Endpoint:   "https://p/ep",
		Ciphertext: base64.StdEncoding.EncodeToString([]byte("opaque")),
	}, &result)
	if err != nil {
		t.Fatalf("push.deliver: %v", err)
	}
	if !result.Gone {
		t.Fatal("want Gone=true")
	}
	if string(gotBody) != "opaque" {
		t.Fatalf("deliverer got %q, want decoded ciphertext", gotBody)
	}
}

func TestRelayOpenCloseAndNodesList(t *testing.T) {
	a := New(0)
	srv := NewServer(a, nil, nil)

	gwNodeConn, nodeConn := net.Pipe()
	defer gwNodeConn.Close()

	nodePeer := api.NewPeer(nodeConn, api.PeerOptions{
		Dispatch: func(_ context.Context, method string, params json.RawMessage) (any, error) {
			if method == api.MethodNodeIdentify {
				return api.IdentifyResult{ID: "n1", Label: "n1-box"}, nil
			}
			return nil, nil
		},
	})
	defer nodePeer.Close()

	go srv.serveNode(gwNodeConn)

	eventually(t, func() bool {
		srv.relayMu.Lock()
		defer srv.relayMu.Unlock()
		return srv.nodePeers["n1"] != nil
	})

	gwClientConn, appConn := net.Pipe()
	defer gwClientConn.Close()
	go srv.clientSrv.ServeConnContext(context.Background(), gwClientConn)
	app := api.NewPeer(appConn, api.PeerOptions{})
	defer app.Close()

	var listResult api.NodesListResult
	if err := app.Call(api.MethodNodesList, nil, &listResult); err != nil {
		t.Fatalf("nodes.list: %v", err)
	}
	if len(listResult.Nodes) != 1 || listResult.Nodes[0].ID != "n1" {
		t.Fatalf("nodes.list: want [{ID:n1}], got %+v", listResult.Nodes)
	}

	var openResult api.RelayOpenResult
	if err := app.Call(api.MethodRelayOpen, api.RelayOpenParams{NodeID: "n1"}, &openResult); err != nil {
		t.Fatalf("relay.open: %v", err)
	}
	chanID := openResult.ChanID
	if chanID == "" {
		t.Fatal("relay.open: expected non-empty chan_id")
	}

	srv.relayMu.Lock()
	_, recorded := srv.channels[chanID]
	srv.relayMu.Unlock()
	if !recorded {
		t.Fatalf("channel %q not recorded after relay.open", chanID)
	}

	if err := app.Call(api.MethodRelayClose, api.RelayCloseParams{ChanID: chanID}, nil); err != nil {
		t.Fatalf("relay.close: %v", err)
	}
	eventually(t, func() bool {
		srv.relayMu.Lock()
		defer srv.relayMu.Unlock()
		_, stillThere := srv.channels[chanID]
		return !stillThere
	})
}

func TestPushPortSetTokenAdmin(t *testing.T) {
	s := NewServer(New(0), nil, nil)
	var got string
	s.SetPushPortTokenSetter(func(tok string) error { got = tok; return nil })

	dispatch := s.clientSrv.DispatchFunc()

	params, _ := json.Marshal(api.PushPortSetTokenParams{Token: "pit_xyz"})
	adminCtx := api.WithPrincipal(context.Background(), api.Principal{Admin: true})
	if _, err := dispatch(adminCtx, api.MethodPushPortSetToken, params); err != nil {
		t.Fatalf("admin dispatch: %v", err)
	}
	if got != "pit_xyz" {
		t.Fatalf("setter got %q, want pit_xyz", got)
	}

	if _, err := dispatch(context.Background(), api.MethodPushPortSetToken, params); err == nil {
		t.Fatal("non-admin: want error, got nil")
	}

	s2 := NewServer(New(0), nil, nil)
	dispatch2 := s2.clientSrv.DispatchFunc()
	_, err := dispatch2(adminCtx, api.MethodPushPortSetToken, params)
	if err == nil {
		t.Fatal("nil setter: want error, got nil")
	}
	if rpcErr, ok := err.(*api.RPCError); !ok || rpcErr.Message != "pushport not enabled on this gateway" {
		t.Fatalf("nil setter: want 'pushport not enabled on this gateway', got %v", err)
	}
}

func TestServerInfoPushPortConfigured(t *testing.T) {
	dispatch := func(s *Server) func(context.Context, string, json.RawMessage) (any, error) {
		return s.clientSrv.DispatchFunc()
	}

	call := func(t *testing.T, s *Server) api.ServerInfo {
		t.Helper()
		res, err := dispatch(s)(context.Background(), api.MethodServerInfo, nil)
		if err != nil {
			t.Fatalf("server.info: %v", err)
		}
		info, ok := res.(api.ServerInfo)
		if !ok {
			t.Fatalf("result type = %T, want api.ServerInfo", res)
		}
		return info
	}

	// no hook set: PushPortConfigured must be false
	s := NewServer(New(0), nil, nil)
	if info := call(t, s); info.PushPortConfigured {
		t.Fatal("want PushPortConfigured=false when no hook is set")
	}

	// hook returns false
	s2 := NewServer(New(0), nil, nil)
	s2.SetPushPortStatus(func() bool { return false })
	if info := call(t, s2); info.PushPortConfigured {
		t.Fatal("want PushPortConfigured=false when hook returns false")
	}

	// hook returns true
	s3 := NewServer(New(0), nil, nil)
	s3.SetPushPortStatus(func() bool { return true })
	if info := call(t, s3); !info.PushPortConfigured {
		t.Fatal("want PushPortConfigured=true when hook returns true")
	}
}

func makeBlindNodeEntries(t *testing.T) [][]byte {
	t.Helper()
	signer, err := trustlog.GenerateSigner()
	if err != nil {
		t.Fatalf("GenerateSigner: %v", err)
	}
	log, err := trustlog.NewGenesis([][]byte{signer.Public}, signer, nil)
	if err != nil {
		t.Fatalf("NewGenesis: %v", err)
	}
	raw := trustlog.MarshalChain(log.Entries())
	entries, err := trustlog.ChainEntries(raw)
	if err != nil {
		t.Fatalf("ChainEntries: %v", err)
	}
	return entries
}

func TestTrustLogPushSyncAndChanged(t *testing.T) {
	a := New(0)
	srv := NewServer(a, nil, nil)

	connectNode := func(id string, got chan api.Notification) *api.Peer {
		t.Helper()
		gwConn, nodeConn := net.Pipe()
		t.Cleanup(func() { gwConn.Close() })
		p := api.NewPeer(nodeConn, api.PeerOptions{
			Dispatch: func(_ context.Context, method string, _ json.RawMessage) (any, error) {
				if method == api.MethodNodeIdentify {
					return api.IdentifyResult{ID: id, Label: id + "-box"}, nil
				}
				return nil, &api.RPCError{Code: api.CodeMethodNotFound, Message: "method not found: " + method}
			},
			OnNotify: func(n api.Notification) {
				if got != nil && n.Method != api.MethodNodeEvent {
					got <- n
				}
			},
		})
		t.Cleanup(func() { p.Close() })
		go srv.serveNode(gwConn)
		return p
	}

	node2Got := make(chan api.Notification, 4)
	node1 := connectNode("node1", nil)
	connectNode("node2", node2Got)

	eventually(t, func() bool {
		srv.relayMu.Lock()
		defer srv.relayMu.Unlock()
		return len(srv.nodePeers) >= 2
	})

	entries := makeBlindNodeEntries(t)

	if err := node1.Call(api.MethodTrustLogPush, api.TrustLogPushParams{Entries: entries}, nil); err != nil {
		t.Fatalf("trustlog.push: %v", err)
	}

	select {
	case n := <-node2Got:
		if n.Method != api.MethodTrustLogChanged {
			t.Fatalf("node2 got %q, want %q", n.Method, api.MethodTrustLogChanged)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("node2 did not receive trustlog.changed after push")
	}

	var syncResult api.TrustLogSyncResult
	if err := node1.Call(api.MethodTrustLogSync, api.TrustLogSyncParams{}, &syncResult); err != nil {
		t.Fatalf("trustlog.sync: %v", err)
	}
	if len(syncResult.Entries) != len(entries) {
		t.Fatalf("trustlog.sync: got %d entries, want %d", len(syncResult.Entries), len(entries))
	}
}

func TestNodesListCarriesLockDisabled(t *testing.T) {
	a := New(0)
	srv := NewServer(a, nil, nil)

	gwNodeConn, nodeConn := net.Pipe()
	defer gwNodeConn.Close()
	nodePeer := api.NewPeer(nodeConn, api.PeerOptions{
		Dispatch: func(_ context.Context, method string, _ json.RawMessage) (any, error) {
			if method == api.MethodNodeIdentify {
				return api.IdentifyResult{ID: "n1", Label: "n1-box", LockDisabled: true}, nil
			}
			return nil, nil
		},
	})
	defer nodePeer.Close()
	go srv.serveNode(gwNodeConn)
	eventually(t, func() bool {
		srv.relayMu.Lock()
		defer srv.relayMu.Unlock()
		return srv.nodePeers["n1"] != nil
	})

	gwClientConn, appConn := net.Pipe()
	defer gwClientConn.Close()
	go srv.clientSrv.ServeConnContext(context.Background(), gwClientConn)
	app := api.NewPeer(appConn, api.PeerOptions{})
	defer app.Close()

	var res api.NodesListResult
	if err := app.Call(api.MethodNodesList, nil, &res); err != nil {
		t.Fatalf("nodes.list: %v", err)
	}
	if len(res.Nodes) != 1 || !res.Nodes[0].LockDisabled {
		t.Fatalf("nodes.list must carry the node's lock_disabled, got %+v", res.Nodes)
	}
}

// A node that redials before its old uplink is seen dead replaces it. By the time
// the roster announces the node online again, the new uplink must be the one
// relay.open binds to, and the old uplink and its channels must be gone.
// The client that opened a dropped channel learns of it from the roster, not
// from relay.closed, which would race the roster's offline event.
func TestNodeUplinkReplaceClosesOldUplink(t *testing.T) {
	a := New(0)
	srv := NewServer(a, nil, nil)

	oldNode, _ := connectNode(t, srv, "n1")
	srv.relayMu.Lock()
	oldPeer := srv.nodePeers["n1"]
	srv.relayMu.Unlock()

	chanID, relayClosed := openAppChannel(t, srv, "n1")

	events, cancel := a.SubscribeRoster()
	defer cancel()
	connectNode(t, srv, "n1")
	for ev := recvRosterEvent(t, events); ev.Type != api.NodeEventOnline; ev = recvRosterEvent(t, events) {
	}

	srv.relayMu.Lock()
	cur := srv.nodePeers["n1"]
	_, chanOpen := srv.channels[chanID]
	srv.relayMu.Unlock()
	if cur == nil || cur == oldPeer {
		t.Fatal("online was announced before the new uplink was registered")
	}
	if chanOpen {
		t.Fatal("channel bound to the replaced uplink is still open")
	}
	select {
	case <-oldNode.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("replaced uplink was not closed")
	}
	select {
	case id := <-relayClosed:
		t.Fatalf("client got relay.closed for %q on an uplink replace", id)
	case <-time.After(100 * time.Millisecond):
	}
	// An open that looked up the old uplink before the replace must not bind to it.
	if srv.addChannel("c-stale", oldPeer, oldPeer, "n1", false) {
		t.Fatal("a channel was added to the replaced uplink")
	}
}

// A channel the gateway drops for a reason the roster does not report (a full
// queue, a failed write) is announced to the client that opened it, so the
// client can reopen it.
func TestDroppedChannelNotifiesOpeningClient(t *testing.T) {
	srv := NewServer(New(0), nil, nil)
	connectNode(t, srv, "n1")

	chanID, relayClosed := openAppChannel(t, srv, "n1")

	srv.dropChannel(chanID, "relay queue overflow: peer is not draining")
	select {
	case id := <-relayClosed:
		if id != chanID {
			t.Fatalf("relay.closed for %q, want %q", id, chanID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("client was not told its channel was dropped")
	}
}

// openAppChannel connects a client to srv, opens a channel to nodeID, and
// returns its chan id and the chan ids of the relay.closed notices it gets.
func openAppChannel(t *testing.T, srv *Server, nodeID string) (string, <-chan string) {
	t.Helper()
	app, relayClosed := connectApp(t, srv)
	return openFrom(t, app, nodeID), relayClosed
}

// connectApp connects a client to srv and returns its peer and the chan ids of
// the relay.closed notices it gets.
func connectApp(t *testing.T, srv *Server) (*api.Peer, <-chan string) {
	t.Helper()
	gwClientConn, appConn := net.Pipe()
	t.Cleanup(func() { _ = gwClientConn.Close() })
	go srv.clientSrv.ServeConnContext(context.Background(), gwClientConn)
	relayClosed := make(chan string, 1)
	app := api.NewPeer(appConn, api.PeerOptions{OnNotify: func(n api.Notification) {
		if n.Method == api.MethodRelayClosed {
			p, _ := api.Decode[api.RelayCloseParams](n.Params)
			relayClosed <- p.ChanID
		}
	}})
	t.Cleanup(func() { _ = app.Close() })
	return app, relayClosed
}

// A client open that looked up a node uplink the node then replaced binds to
// the new uplink, not to the dead one, and does not fail.
func TestRelayOpenBindsToReplacingUplink(t *testing.T) {
	srv := NewServer(New(0), nil, nil)
	connectNode(t, srv, "n1")
	app, _ := connectApp(t, srv)

	var open api.RelayOpenResult
	var err error
	newPeer := replaceUplinkMidOpen(t, srv, "n1", func() {
		err = app.Call(api.MethodRelayOpen, api.RelayOpenParams{NodeID: "n1"}, &open)
	})
	if err != nil {
		t.Fatalf("relay.open: %v", err)
	}
	srv.relayMu.Lock()
	ch := srv.channels[open.ChanID]
	srv.relayMu.Unlock()
	if ch == nil || ch.node != newPeer {
		t.Fatal("the channel is not bound to the uplink that replaced the old one")
	}
}

// A node-to-node open whose target redials after it was told of the channel
// fails: the target's new uplink never heard of the chan id.
func TestNodeOpenFailsWhenTargetUplinkReplaced(t *testing.T) {
	srv := NewServer(New(0), nil, nil)
	a, _, _, bID, _, _ := nodePair(t, srv)

	var err error
	replaceUplinkMidOpen(t, srv, bID, func() {
		var open api.RelayOpenResult
		err = a.Call(api.MethodRelayOpen, api.RelayOpenParams{NodeID: bID}, &open)
	})
	wantInvalidRequest(t, err)
	if !strings.Contains(err.Error(), "node uplink replaced") {
		t.Fatalf("err = %v, want node uplink replaced", err)
	}
	srv.relayMu.Lock()
	n := len(srv.channels)
	srv.relayMu.Unlock()
	if n != 0 {
		t.Fatalf("%d channels open, want 0", n)
	}
}

// replaceUplinkMidOpen runs open and connects a new uplink for nodeID while
// open waits at the start of addChannel, as if the node redialed mid-open. It
// returns the new uplink's gateway-side peer once open returns.
func replaceUplinkMidOpen(t *testing.T, srv *Server, nodeID string, open func()) *api.Peer {
	t.Helper()
	paused, resume := make(chan struct{}), make(chan struct{})
	var once sync.Once
	srv.beforeAddChannel = func(string) {
		once.Do(func() { close(paused); <-resume })
	}
	done := make(chan struct{})
	go func() { defer close(done); open() }()
	select {
	case <-paused:
	case <-time.After(2 * time.Second):
		t.Fatal("the open did not reach addChannel")
	}

	srv.relayMu.Lock()
	old := srv.nodePeers[nodeID]
	srv.relayMu.Unlock()
	connectNode(t, srv, nodeID)
	var cur *api.Peer
	eventually(t, func() bool {
		srv.relayMu.Lock()
		defer srv.relayMu.Unlock()
		cur = srv.nodePeers[nodeID]
		return cur != old
	})

	close(resume)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the open did not return")
	}
	return cur
}
