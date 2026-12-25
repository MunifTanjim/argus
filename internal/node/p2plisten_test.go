package node

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/tailnet"
	"tailscale.com/ipn"
)

// A listen address that cannot be bound yet (tailscaled has not assigned it)
// is bound once it can be, without stopping the node.
func TestListenP2PRetriesBind(t *testing.T) {
	base, max := p2pListenRetryBase, p2pListenRetryMax
	p2pListenRetryBase, p2pListenRetryMax = 10*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { p2pListenRetryBase, p2pListenRetryMax = base, max })

	blocker, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := blocker.Addr().String()
	d := newE2ETestNode(t)
	d.SetE2EE(true)
	d.SetTailnet(&fakeTailnet{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d.ListenP2P(ctx, []string{addr})
	if got := d.boundP2P(); len(got) != 0 {
		t.Fatalf("bound = %v before the bind, want none", got)
	}

	blocker.Close()
	waitFor(t, func() bool {
		resp, err := http.Get("http://" + addr + "/p2p")
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode == http.StatusServiceUnavailable // served: no uplink yet
	})
	if got := d.boundP2P(); len(got) != 1 || got[0] != addr {
		t.Fatalf("bound = %v, want [%s]", got, addr)
	}
	cancel()
	waitFor(t, func() bool { return len(d.boundP2P()) == 0 })
}

// The announced endpoints are recomputed before every uplink dial.
func TestUplinkRecomputesEndpoints(t *testing.T) {
	d := newE2ETestNode(t)
	d.p2pBound = []string{"100.64.0.1:7777"}
	var calls atomic.Int32
	d.SetP2PEndpointSource(func(_ context.Context, bound []string) []string {
		if calls.Add(1) == 1 {
			return nil // tailscaled not up yet
		}
		return []string{"ws://" + bound[0] + "/p2p"}
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); d.ConnectGateway(ctx, "ws://127.0.0.1:1/node", "tok", nil) }()
	defer func() { cancel(); <-done }()

	waitFor(t, func() bool { return calls.Load() >= 2 })
	r, _ := d.handleNodeIdentify(context.Background(), nil)
	if got := r.(api.IdentifyResult).P2PEndpoints; len(got) != 1 || got[0] != "ws://100.64.0.1:7777/p2p" {
		t.Fatalf("p2p endpoints = %v, want the recomputed one", got)
	}
}

// A node whose direct listener is not bound announces no endpoints.
func TestUplinkAnnouncesNoEndpointsUnbound(t *testing.T) {
	d := newE2ETestNode(t)
	d.SetTailnet(&fakeTailnet{})
	d.SetP2PEndpoints([]string{"ws://stale/p2p"})
	var calls atomic.Int32
	d.SetP2PEndpointSource(func(context.Context, []string) []string {
		calls.Add(1)
		return []string{"ws://100.64.0.1:7777/p2p"}
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); d.ConnectGateway(ctx, "ws://127.0.0.1:1/node", "tok", nil) }()
	defer func() { cancel(); <-done }()

	waitFor(t, func() bool {
		r, _ := d.handleNodeIdentify(context.Background(), nil)
		return len(r.(api.IdentifyResult).P2PEndpoints) == 0
	})
	if n := calls.Load(); n != 0 {
		t.Fatalf("endpoint source called %d times with no listener bound", n)
	}
}

// updateGateway is a gateway stub for one node uplink. It identifies the node,
// declaring the p2p capability when p2p is set, and records node.update calls.
type updateGateway struct {
	url        string
	identified chan api.IdentifyResult
	updates    chan []string
	fail       atomic.Int32 // node.update calls still to fail
	calls      atomic.Int32
}

func startUpdateGateway(t *testing.T, p2p bool) *updateGateway {
	t.Helper()
	g := &updateGateway{identified: make(chan api.IdentifyResult, 4), updates: make(chan []string, 4)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := api.AcceptWS(w, r)
		if err != nil {
			return
		}
		peer := api.NewPeer(conn, api.PeerOptions{Dispatch: func(_ context.Context, method string, params json.RawMessage) (any, error) {
			if method != api.MethodNodeUpdate {
				return nil, &api.RPCError{Code: api.CodeMethodNotFound, Message: "method not found: " + method}
			}
			g.calls.Add(1)
			if g.fail.Add(-1) >= 0 {
				return nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: "node not identified"}
			}
			p, err := api.Decode[api.NodeUpdateParams](params)
			if err != nil {
				return nil, err
			}
			g.updates <- p.P2PEndpoints
			return nil, nil
		}})
		defer peer.Close()
		var id api.IdentifyResult
		if err := peer.Call(api.MethodNodeIdentify, api.IdentifyParams{Capabilities: &api.PeerCapabilities{CBOR: true, P2P: p2p}}, &id); err != nil {
			return
		}
		g.identified <- id
		<-peer.Done()
	}))
	t.Cleanup(srv.Close)
	g.url = wsURL(srv.URL) + "/node"
	return g
}

// lateBindNode starts a node on g whose only listen address is taken until
// the returned release runs.
func lateBindNode(t *testing.T, g *updateGateway) (d *Node, addr string, release func()) {
	t.Helper()
	base, max, delay := p2pListenRetryBase, p2pListenRetryMax, p2pUpdateDelayNs.Load()
	p2pListenRetryBase, p2pListenRetryMax = 10*time.Millisecond, 20*time.Millisecond
	p2pUpdateDelayNs.Store(int64(10 * time.Millisecond))
	t.Cleanup(func() {
		p2pListenRetryBase, p2pListenRetryMax = base, max
		p2pUpdateDelayNs.Store(delay)
	})
	blocker, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr = blocker.Addr().String()
	d = newE2ETestNode(t)
	d.SetTailnet(&fakeTailnet{})
	d.SetP2PEndpointSource(func(_ context.Context, bound []string) []string {
		return []string{"ws://" + bound[0] + "/p2p"}
	})
	ctx, cancel := context.WithCancel(context.Background())
	d.ListenP2P(ctx, []string{addr})
	done := make(chan struct{})
	go func() { defer close(done); d.ConnectGateway(ctx, g.url, "tok", nil) }()
	t.Cleanup(func() { cancel(); <-done })
	select {
	case id := <-g.identified:
		if len(id.P2PEndpoints) != 0 {
			t.Fatalf("identify endpoints = %v before the bind, want none", id.P2PEndpoints)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("node never identified")
	}
	return d, addr, func() { blocker.Close() }
}

// A listener that binds after the uplink is up is announced with node.update,
// once.
func TestNodeUpdateAfterLateBind(t *testing.T) {
	g := startUpdateGateway(t, true)
	d, addr, release := lateBindNode(t, g)
	release()
	want := "ws://" + addr + "/p2p"
	select {
	case got := <-g.updates:
		if len(got) != 1 || got[0] != want {
			t.Fatalf("node.update endpoints = %v, want [%s]", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no node.update after the listener bound")
	}
	// The gateway already holds these endpoints.
	d.kickP2P()
	select {
	case got := <-g.updates:
		t.Fatalf("node.update %v sent for unchanged endpoints", got)
	case <-time.After(200 * time.Millisecond):
	}
}

// A gateway that did not declare the p2p capability never gets node.update.
func TestNodeUpdateNeedsGatewayP2P(t *testing.T) {
	g := startUpdateGateway(t, false)
	d, addr, release := lateBindNode(t, g)
	release()
	want := "ws://" + addr + "/p2p"
	waitFor(t, func() bool {
		got := d.advertisedEndpoints()
		return len(got) == 1 && got[0] == want
	})
	select {
	case got := <-g.updates:
		t.Fatalf("node.update %v sent to a gateway without p2p", got)
	case <-time.After(200 * time.Millisecond):
	}
}

// A node.update the gateway fails is sent again until it succeeds.
func TestNodeUpdateRetries(t *testing.T) {
	prev := p2pUpdateRetryBaseNs.Load()
	p2pUpdateRetryBaseNs.Store(int64(20 * time.Millisecond))
	t.Cleanup(func() { p2pUpdateRetryBaseNs.Store(prev) })
	g := startUpdateGateway(t, true)
	g.fail.Store(2)
	_, addr, release := lateBindNode(t, g)
	release()
	want := "ws://" + addr + "/p2p"
	select {
	case got := <-g.updates:
		if len(got) != 1 || got[0] != want {
			t.Fatalf("node.update endpoints = %v, want [%s]", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("node.update never succeeded after failures")
	}
	if n := g.calls.Load(); n != 3 {
		t.Fatalf("node.update calls = %d, want 3", n)
	}
}

// busTailnet is a fakeTailnet whose notification bus is fed by the test.
type busTailnet struct {
	*fakeTailnet
	events chan ipn.Notify
}

type chanBus struct {
	ctx    context.Context
	events chan ipn.Notify
}

func (b chanBus) Next() (ipn.Notify, error) {
	select {
	case n := <-b.events:
		return n, nil
	case <-b.ctx.Done():
		return ipn.Notify{}, b.ctx.Err()
	}
}
func (chanBus) Close() error { return nil }

func (b busTailnet) WatchIPNBus(ctx context.Context, _ ipn.NotifyWatchOpt) (tailnet.Bus, error) {
	return chanBus{ctx, b.events}, nil
}

// Endpoints the node could not compute while tailscale was down are announced
// once tailscaled reports it is running.
func TestEndpointsRecomputedOnTailscaleUp(t *testing.T) {
	delay := p2pUpdateDelayNs.Load()
	p2pUpdateDelayNs.Store(int64(10 * time.Millisecond))
	t.Cleanup(func() { p2pUpdateDelayNs.Store(delay) })
	g := startUpdateGateway(t, true)
	d := newE2ETestNode(t)
	bt := busTailnet{&fakeTailnet{}, make(chan ipn.Notify, 1)}
	d.SetTailnet(bt)
	var up atomic.Bool
	d.SetP2PEndpointSource(func(_ context.Context, bound []string) []string {
		if !up.Load() {
			return nil
		}
		return []string{"ws://" + bound[0] + "/p2p"}
	})
	ctx, cancel := context.WithCancel(context.Background())
	d.ListenP2P(ctx, []string{"127.0.0.1:0"})
	d.WatchTailnet(ctx)
	done := make(chan struct{})
	go func() { defer close(done); d.ConnectGateway(ctx, g.url, "tok", nil) }()
	t.Cleanup(func() { cancel(); <-done })
	select {
	case id := <-g.identified:
		if len(id.P2PEndpoints) != 0 {
			t.Fatalf("identify endpoints = %v while tailscale is down", id.P2PEndpoints)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("node never identified")
	}

	up.Store(true)
	running := ipn.Running
	bt.events <- ipn.Notify{State: &running}
	select {
	case got := <-g.updates:
		if len(got) != 1 {
			t.Fatalf("node.update endpoints = %v, want one", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no node.update after tailscale came up")
	}
}
