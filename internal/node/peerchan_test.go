package node

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/e2e"
	"github.com/MunifTanjim/argus/internal/gateway"
	"github.com/MunifTanjim/argus/internal/mux"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/trustlog"
)

// startPeerGateway runs an in-process gateway and returns its node uplink URL.
func startPeerGateway(t *testing.T) string {
	t.Helper()
	ts := httptest.NewServer(gateway.NewServer(gateway.New(time.Second), nil, nil).Handler())
	t.Cleanup(ts.Close)
	return wsURL(ts.URL) + "/node"
}

// startPeerNode uplinks a tmux-less node with the given ID to the gateway. kp is
// used only when e2ee is on. The returned stop ends the uplink and waits for it
// to wind down; it is also registered as cleanup and is safe to call twice.
func startPeerNode(t *testing.T, url, id string, kp e2e.KeyPair, e2ee bool) (*Node, func()) {
	t.Helper()
	return startPeerNodeWith(t, url, id, kp, e2ee, nil)
}

// startPeerNodeWith is startPeerNode with setup run on the node before it uplinks.
func startPeerNodeWith(t *testing.T, url, id string, kp e2e.KeyPair, e2ee bool, setup func(*Node)) (*Node, func()) {
	t.Helper()
	n := newNode(map[session.TmuxServer]mux.Mux{})
	n.SetIdentity(id, id)
	if e2ee {
		n.SetIdentityKey(kp)
		n.SetE2EE(true)
	}
	if setup != nil {
		setup(n)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		n.ConnectGateway(ctx, url, "", nil)
	}()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			<-done
		})
	}
	t.Cleanup(stop)
	return n, stop
}

// waitPeerOnline blocks until n's roster lists id online (with its identity key
// when e2ee) and n's peer pool exists.
func waitPeerOnline(t *testing.T, n *Node, id string, e2ee bool) {
	t.Helper()
	waitFor(t, func() bool {
		if n.peers.Load() == nil {
			return false
		}
		nd, ok := n.roster.get(id)
		return ok && nd.Online && (!e2ee || nd.IdentityPubKey != "")
	})
}

func mustKeyPair(t *testing.T) e2e.KeyPair {
	t.Helper()
	kp, err := e2e.GenerateKeyPair()
	if err != nil {
		t.Fatalf("keypair: %v", err)
	}
	return kp
}

// twoNodes returns nodes "a" and "b" uplinked to one in-process gateway, each
// already rostered online on the other.
func twoNodes(t *testing.T, e2ee bool) (a, b *Node) {
	t.Helper()
	url := startPeerGateway(t)
	a, _ = startPeerNode(t, url, "a", mustKeyPair(t), e2ee)
	b, _ = startPeerNode(t, url, "b", mustKeyPair(t), e2ee)
	waitPeerOnline(t, a, "b", e2ee)
	waitPeerOnline(t, b, "a", e2ee)
	return a, b
}

func (p *peerPool) chanCountForTest() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.byChan)
}

func (p *peerPool) chanIDForTest(nodeID string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if pc := p.byNode[nodeID]; pc != nil {
		return pc.chanID
	}
	return ""
}

func peerCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func forModes(t *testing.T, fn func(t *testing.T, e2ee bool)) {
	t.Run("e2ee", func(t *testing.T) { fn(t, true) })
	t.Run("plaintext", func(t *testing.T) { fn(t, false) })
}

func TestPeerChanCallsPing(t *testing.T) {
	forModes(t, func(t *testing.T, e2ee bool) {
		a, _ := twoNodes(t, e2ee)
		if err := a.peers.Load().call(peerCtx(t), "b", api.MethodPing, nil, nil); err != nil {
			t.Fatalf("ping b: %v", err)
		}
	})
}

func TestPeerChanReusesChannel(t *testing.T) {
	forModes(t, func(t *testing.T, e2ee bool) {
		a, b := twoNodes(t, e2ee)
		ctx := peerCtx(t)
		pool := a.peers.Load()
		// Concurrent first calls must share one open.
		var wg sync.WaitGroup
		errs := make(chan error, 8)
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs <- pool.call(ctx, "b", api.MethodPing, nil, nil)
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("concurrent ping: %v", err)
			}
		}
		if err := pool.call(ctx, "b", api.MethodPing, nil, nil); err != nil {
			t.Fatalf("second ping: %v", err)
		}
		if got := pool.chanCountForTest(); got != 1 {
			t.Fatalf("a holds %d peer channels, want 1", got)
		}
		if got := b.RelayChannelCountForTest(); got != 1 {
			t.Fatalf("b terminates %d channels, want 1", got)
		}
	})
}

func TestPeerChanOfflineNode(t *testing.T) {
	a, _ := twoNodes(t, true)
	err := a.peers.Load().call(peerCtx(t), "zzz", api.MethodPing, nil, nil)
	if !errors.Is(err, errPeerOffline) {
		t.Fatalf("err = %v, want errPeerOffline", err)
	}
	if !strings.Contains(err.Error(), "zzz") {
		t.Fatalf("err %q does not name the node", err)
	}
}

func TestPeerChanReopensAfterPeerReconnect(t *testing.T) {
	forModes(t, func(t *testing.T, e2ee bool) {
		url := startPeerGateway(t)
		a, _ := startPeerNode(t, url, "a", mustKeyPair(t), e2ee)
		bKey := mustKeyPair(t)
		_, stopB := startPeerNode(t, url, "b", bKey, e2ee)
		waitPeerOnline(t, a, "b", e2ee)
		ctx := peerCtx(t)
		pool := a.peers.Load()
		if err := pool.call(ctx, "b", api.MethodPing, nil, nil); err != nil {
			t.Fatalf("first ping: %v", err)
		}

		stopB()
		// relay.closed must drop a's channel to the old b.
		waitFor(t, func() bool { return pool.chanCountForTest() == 0 })

		b2, _ := startPeerNode(t, url, "b", bKey, e2ee)
		waitPeerOnline(t, b2, "a", e2ee)
		waitPeerOnline(t, a, "b", e2ee)
		if err := pool.call(ctx, "b", api.MethodPing, nil, nil); err != nil {
			t.Fatalf("ping after b restart: %v", err)
		}
		if got := b2.RelayChannelCountForTest(); got != 1 {
			t.Fatalf("restarted b terminates %d channels, want 1", got)
		}
	})
}

func TestResponderIgnoresInitiatorFrames(t *testing.T) {
	forModes(t, func(t *testing.T, e2ee bool) {
		a, _ := twoNodes(t, e2ee)
		if err := a.peers.Load().call(peerCtx(t), "b", api.MethodPing, nil, nil); err != nil {
			t.Fatalf("ping b: %v", err)
		}
		if got := a.RelayChannelCountForTest(); got != 0 {
			t.Fatalf("a's responder holds %d channels, want 0", got)
		}
	})
}

// fakeRosterEntry puts id in n's roster as online with a fresh, unrelated key.
func fakeRosterEntry(t *testing.T, n *Node, id string) {
	t.Helper()
	n.roster.apply(api.NodeEvent{Type: api.NodeEventAdded, Node: api.NodeDescriptor{
		ID: id, Online: true, IdentityPubKey: base64.StdEncoding.EncodeToString(mustKeyPair(t).Public),
		Capabilities: api.NodeCapabilities{CrossNodeOrch: crossNodeOrchVersion},
	}})
}

func TestPeerChanUnknownNodeIsOffline(t *testing.T) {
	forModes(t, func(t *testing.T, e2ee bool) {
		a, _ := twoNodes(t, e2ee)
		// Online in a's roster, unknown to the gateway: relay.open fails.
		fakeRosterEntry(t, a, "ghost")
		err := a.peers.Load().call(peerCtx(t), "ghost", api.MethodPing, nil, nil)
		if !errors.Is(err, errPeerOffline) {
			t.Fatalf("err = %v, want errPeerOffline", err)
		}
		if !strings.Contains(err.Error(), "ghost") {
			t.Fatalf("err %q does not name the node", err)
		}
	})
}

func TestPeerChanTimeoutKeepsChannel(t *testing.T) {
	forModes(t, func(t *testing.T, e2ee bool) {
		a, b := twoNodes(t, e2ee)
		release := make(chan struct{})
		t.Cleanup(func() { close(release) })
		b.server.Handle("test.slow", func(context.Context, json.RawMessage) (any, error) {
			<-release
			return nil, nil
		})

		a.peerTiming.call = 200 * time.Millisecond
		b.peerTiming.call = 200 * time.Millisecond
		ctx := peerCtx(t)
		pool := a.peers.Load()
		if err := pool.call(ctx, "b", api.MethodPing, nil, nil); err != nil {
			t.Fatalf("first ping: %v", err)
		}
		before := pool.chanIDForTest("b")
		if err := pool.call(ctx, "b", "test.slow", nil, nil); err == nil || !strings.Contains(err.Error(), "timeout") {
			t.Fatalf("slow call err = %v, want timeout", err)
		}
		if err := pool.call(ctx, "b", api.MethodPing, nil, nil); err != nil {
			t.Fatalf("ping after timeout: %v", err)
		}
		if after := pool.chanIDForTest("b"); after != before {
			t.Fatalf("channel changed from %q to %q across a call timeout", before, after)
		}
		if got := pool.chanCountForTest(); got != 1 {
			t.Fatalf("a holds %d peer channels, want 1", got)
		}
		if got := b.RelayChannelCountForTest(); got != 1 {
			t.Fatalf("b terminates %d channels, want 1 (channel was reopened)", got)
		}
	})
}

func TestPeerChanClosedDuringHandshake(t *testing.T) {
	a, _ := twoNodes(t, true)
	// A wrong key for b: b drops msg1, so the handshake never completes.
	fakeRosterEntry(t, a, "b")
	pool := a.peers.Load()
	start := time.Now()
	errc := make(chan error, 1)
	go func() { errc <- pool.call(peerCtx(t), "b", api.MethodPing, nil, nil) }()

	var chanID string
	waitFor(t, func() bool {
		pool.mu.Lock()
		defer pool.mu.Unlock()
		for id := range pool.byChan {
			chanID = id
		}
		return chanID != ""
	})
	pool.closeChan(chanID)
	select {
	case err := <-errc:
		if !errors.Is(err, errPeerChanClosed) {
			t.Fatalf("err = %v, want errPeerChanClosed", err)
		}
		if el := time.Since(start); el > 5*time.Second {
			t.Fatalf("call returned after %v, want well under the handshake timeout", el)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("call still waiting after relay.closed")
	}
}

func TestPeerChanClosesOnRosterOffline(t *testing.T) {
	forModes(t, func(t *testing.T, e2ee bool) {
		a, _ := twoNodes(t, e2ee)
		pool := a.peers.Load()
		if err := pool.call(peerCtx(t), "b", api.MethodPing, nil, nil); err != nil {
			t.Fatalf("ping b: %v", err)
		}
		a.roster.apply(api.NodeEvent{Type: api.NodeEventOffline, Node: api.NodeDescriptor{ID: "b"}})
		waitFor(t, func() bool { return pool.chanCountForTest() == 0 })
	})
}
func TestPeerChanClosesOnRosterOnline(t *testing.T) {
	forModes(t, func(t *testing.T, e2ee bool) {
		a, _ := twoNodes(t, e2ee)
		pool := a.peers.Load()
		if err := pool.call(peerCtx(t), "b", api.MethodPing, nil, nil); err != nil {
			t.Fatalf("ping b: %v", err)
		}
		// b came back on a new uplink within its grace period: the old channel
		// is bound to the old uplink.
		nd, _ := a.roster.get("b")
		a.roster.apply(api.NodeEvent{Type: api.NodeEventOnline, Node: nd})
		waitFor(t, func() bool { return pool.chanCountForTest() == 0 })
		if err := pool.call(peerCtx(t), "b", api.MethodPing, nil, nil); err != nil {
			t.Fatalf("ping b after reconnect: %v", err)
		}
	})
}

// lockTrust puts n in locked mode with a trust log that authorizes pubs.
func lockTrust(t *testing.T, n *Node, pubs ...[]byte) {
	t.Helper()
	signer, err := trustlog.GenerateSigner()
	if err != nil {
		t.Fatal(err)
	}
	lg, err := trustlog.NewGenesis([][]byte{signer.Public}, signer, nil)
	if err != nil {
		t.Fatal(err)
	}
	genesis := lg.Tip()
	for _, pub := range pubs {
		if err := lg.AuthorizeDevice(pub, signer); err != nil {
			t.Fatal(err)
		}
	}
	ss := trustlog.NewSyncStore(genesis)
	if _, err := ss.Ingest(trustlog.MarshalChain(lg.Entries())); err != nil {
		t.Fatal(err)
	}
	n.trust.Store(ss)
}

func TestPeerChanLockedInitiatorRefusesUnauthorizedKey(t *testing.T) {
	a, b := twoNodes(t, true)
	// a's trust log does not hold b's key, so the roster key can be the gateway's.
	lockTrust(t, a, mustKeyPair(t).Public)
	err := a.peers.Load().call(peerCtx(t), "b", api.MethodPing, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "not authorized") {
		t.Fatalf("err = %v, want a refused open", err)
	}
	if n := a.peers.Load().chanCountForTest(); n != 0 {
		t.Fatalf("channels = %d, want 0", n)
	}

	lockTrust(t, a, b.identity.Public)
	lockTrust(t, b, a.identity.Public)
	if err := a.peers.Load().call(peerCtx(t), "b", api.MethodPing, nil, nil); err != nil {
		t.Fatalf("authorized key: %v", err)
	}
}

func TestPeerChanSpawnGetsLongerTimeout(t *testing.T) {
	a, b := twoNodes(t, false)
	b.server.Handle(api.MethodOrchSessionSpawn, func(context.Context, json.RawMessage) (any, error) {
		time.Sleep(400 * time.Millisecond)
		return nil, nil
	})
	a.peerTiming.call = 200 * time.Millisecond
	b.peerTiming.call = 200 * time.Millisecond
	if err := a.peers.Load().call(peerCtx(t), "b", api.MethodOrchSessionSpawn, nil, nil); err != nil {
		t.Fatalf("spawn slower than a call, within the spawn timeout: %v", err)
	}
}

// directPair is nodes a and b on one gateway, sharing a master token. b
// listens for direct links and advertises its listener; a dials out through
// aNet. setupB runs after b's defaults, so it can replace the endpoints.
type directPair struct {
	a, b  *Node
	aNet  *fakeTailnet
	stopA func()
}

func newDirectPair(t *testing.T, e2ee bool, setupB func(*Node)) directPair {
	t.Helper()
	url := startPeerGateway(t)
	dp := directPair{aNet: &fakeTailnet{}}
	dp.a, dp.stopA = startPeerNodeWith(t, url, "a", mustKeyPair(t), e2ee, func(n *Node) {
		n.SetMasterToken(masterTok)
		n.SetTailnet(dp.aNet)
	})
	dp.b, _ = startPeerNodeWith(t, url, "b", mustKeyPair(t), e2ee, func(n *Node) {
		n.SetMasterToken(masterTok)
		n.SetTailnet(&fakeTailnet{})
		n.SetP2PEndpoints([]string{serveDirectForTest(t, n)})
		if setupB != nil {
			setupB(n)
		}
	})
	waitPeerOnline(t, dp.a, "b", e2ee)
	waitPeerOnline(t, dp.b, "a", e2ee)
	return dp
}

// pingDirect pings b from a and requires the channel to be direct.
func (dp directPair) pingDirect(t *testing.T) {
	t.Helper()
	pool := dp.a.peers.Load()
	if err := pool.call(peerCtx(t), "b", api.MethodPing, nil, nil); err != nil {
		t.Fatalf("ping b: %v", err)
	}
	if via := dp.a.PeerViaForTest("b"); via != api.ViaTCP {
		t.Fatalf("via = %q, want %q", via, api.ViaTCP)
	}
}

// slowCall starts a call to test.slow on b, which never returns on its own.
func (dp directPair) slowCall(t *testing.T) <-chan error {
	t.Helper()
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	started := make(chan struct{}, 1)
	dp.b.server.Handle("test.slow", func(context.Context, json.RawMessage) (any, error) {
		started <- struct{}{}
		<-release
		return nil, nil
	})
	errc := make(chan error, 1)
	go func() { errc <- dp.a.peers.Load().call(peerCtx(t), "b", "test.slow", nil, nil) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("test.slow never reached b")
	}
	return errc
}

func wantPromptFailure(t *testing.T, errc <-chan error) {
	t.Helper()
	select {
	case err := <-errc:
		if err == nil {
			t.Fatal("in-flight call succeeded, want it failed")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("in-flight call still waiting after its link dropped")
	}
}

func TestPeerOpensDirect(t *testing.T) {
	dp := newDirectPair(t, true, nil)
	dp.pingDirect(t)
	if id := dp.a.peers.Load().chanIDForTest("b"); !api.ValidDirectChanID(id) {
		t.Fatalf("chan id = %q, want p and 16 hex digits", id)
	}
	// The gateway carried no node-opened channel.
	if n := dp.b.RelayChannelCountForTest(); n != 0 {
		t.Fatalf("b terminates %d relay channels, want 0", n)
	}
	if n := dp.b.activeResponder.Load().pendingPeerCountForTest(); n != 0 {
		t.Fatalf("b holds %d channel.opened records, want 0", n)
	}
	if n := len(dp.b.directRespondersForTest()); n != 1 {
		t.Fatalf("b serves %d direct connections, want 1", n)
	}
}

func TestPlainPeerOpensDirect(t *testing.T) {
	dp := newDirectPair(t, false, nil)
	dp.b.server.Handle("orch.test", func(ctx context.Context, _ json.RawMessage) (any, error) {
		id, _ := peerNodeFrom(ctx)
		return id, nil
	})
	dp.pingDirect(t)
	var from string
	if err := dp.a.peers.Load().call(peerCtx(t), "b", "orch.test", nil, &from); err != nil {
		t.Fatalf("orch.test: %v", err)
	}
	if from != "a" {
		t.Fatalf("b served the call as peer %q, want a", from)
	}
	if n := dp.b.RelayChannelCountForTest(); n != 0 {
		t.Fatalf("b terminates %d relay channels, want 0", n)
	}
	if n := len(dp.b.directRespondersForTest()); n != 1 {
		t.Fatalf("b serves %d direct connections, want 1", n)
	}
}

func TestPeerDirectFallsBackToRelay(t *testing.T) {
	forModes(t, func(t *testing.T, e2ee bool) {
		t.Run("unreachable", func(t *testing.T) {
			dp := newDirectPair(t, e2ee, func(n *Node) {
				n.SetP2PEndpoints([]string{"ws://127.0.0.1:1/p2p"})
			})
			pool := dp.a.peers.Load()
			if err := pool.call(peerCtx(t), "b", api.MethodPing, nil, nil); err != nil {
				t.Fatalf("ping b: %v", err)
			}
			if via := dp.a.PeerViaForTest("b"); via != api.ViaGateway {
				t.Fatalf("via = %q, want %q", via, api.ViaGateway)
			}
		})
		t.Run("not a tailnet peer", func(t *testing.T) {
			dp := newDirectPair(t, e2ee, nil)
			dp.aNet.deny.Store(true)
			pool := dp.a.peers.Load()
			if err := pool.call(peerCtx(t), "b", api.MethodPing, nil, nil); err != nil {
				t.Fatalf("ping b: %v", err)
			}
			if via := dp.a.PeerViaForTest("b"); via != api.ViaGateway {
				t.Fatalf("via = %q, want %q", via, api.ViaGateway)
			}
			if n := len(dp.b.directRespondersForTest()); n != 0 {
				t.Fatalf("b serves %d direct connections, want 0", n)
			}
		})
		t.Run("dropped", func(t *testing.T) {
			dp := newDirectPair(t, e2ee, nil)
			dp.pingDirect(t)
			errc := dp.slowCall(t)
			dp.b.closeAllDirect()
			wantPromptFailure(t, errc)
			pool := dp.a.peers.Load()
			// The relay channel opens at once, before the next call.
			waitFor(t, func() bool { return dp.a.PeerViaForTest("b") == api.ViaGateway && pool.chanCountForTest() == 1 })
			if err := pool.call(peerCtx(t), "b", api.MethodPing, nil, nil); err != nil {
				t.Fatalf("ping b on the relay: %v", err)
			}
			if n := dp.b.RelayChannelCountForTest(); n != 1 {
				t.Fatalf("b terminates %d relay channels, want 1", n)
			}
		})
	})
}

// A call that arrives while a dropped direct channel falls back joins the
// relay open instead of redialing the dropped link.
func TestPeerDirectDropFallsBackRelayFirst(t *testing.T) {
	forModes(t, func(t *testing.T, e2ee bool) {
		dp := newDirectPair(t, e2ee, nil)
		dp.pingDirect(t)
		pool := dp.a.peers.Load()
		raced := make(chan *peerChan, 1)
		pool.onFallback = func() {
			// What channel does for a call that arrives now.
			pc, err := pool.start("b", true)
			if err != nil {
				t.Errorf("start: %v", err)
			}
			raced <- pc
		}
		dp.b.closeAllDirect()
		var pc *peerChan
		select {
		case pc = <-raced:
		case <-time.After(5 * time.Second):
			t.Fatal("no fallback after the direct link dropped")
		}
		select {
		case <-pc.ready:
		case <-time.After(5 * time.Second):
			t.Fatal("fallback open never finished")
		}
		if pc.err != nil {
			t.Fatalf("fallback open: %v", pc.err)
		}
		if pc.via != api.ViaGateway {
			t.Fatalf("racing call got via = %q, want %q", pc.via, api.ViaGateway)
		}
		// The dropped connection winds down; a redial would keep one open.
		waitFor(t, func() bool { return len(dp.b.directRespondersForTest()) == 0 })
		if err := pool.call(peerCtx(t), "b", api.MethodPing, nil, nil); err != nil {
			t.Fatalf("ping b on the relay: %v", err)
		}
	})
}

// A peer's node.update reaches this node as an updated roster event that keeps
// the channel to it open.
func TestPeerUpdateKeepsChannel(t *testing.T) {
	forModes(t, func(t *testing.T, e2ee bool) {
		a, b := twoNodes(t, e2ee)
		pool := a.peers.Load()
		if err := pool.call(peerCtx(t), "b", api.MethodPing, nil, nil); err != nil {
			t.Fatalf("ping b: %v", err)
		}
		chanID := pool.chanIDForTest("b")
		want := "ws://100.64.0.2:7800/p2p"
		if err := b.activeUplink.Load().Call(api.MethodNodeUpdate, api.NodeUpdateParams{P2PEndpoints: []string{want}}, nil); err != nil {
			t.Fatalf("node.update: %v", err)
		}
		waitFor(t, func() bool {
			nd, _ := a.roster.get("b")
			return len(nd.P2PEndpoints) == 1 && nd.P2PEndpoints[0] == want
		})
		if got := pool.chanIDForTest("b"); got != chanID {
			t.Fatalf("channel = %q after the update, want %q kept", got, chanID)
		}
		if err := pool.call(peerCtx(t), "b", api.MethodPing, nil, nil); err != nil {
			t.Fatalf("ping b after the update: %v", err)
		}
	})
}

func TestPeerUpgradesLater(t *testing.T) {
	forModes(t, func(t *testing.T, e2ee bool) {

		dp := newDirectPair(t, e2ee, nil)
		dp.a.peerTiming.upgradeInterval = 100 * time.Millisecond
		dp.b.peerTiming.upgradeInterval = 100 * time.Millisecond
		dp.aNet.deny.Store(true)
		pool := dp.a.peers.Load()
		if err := pool.call(peerCtx(t), "b", api.MethodPing, nil, nil); err != nil {
			t.Fatalf("ping b: %v", err)
		}
		if via := dp.a.PeerViaForTest("b"); via != api.ViaGateway {
			t.Fatalf("via = %q, want %q", via, api.ViaGateway)
		}
		dp.aNet.deny.Store(false)
		waitFor(t, func() bool { return dp.a.PeerViaForTest("b") == api.ViaTCP })
		dp.pingDirect(t)
		// The replaced relay channel is released once it is idle.
		waitFor(t, func() bool { return pool.chanCountForTest() == 1 && dp.b.RelayChannelCountForTest() == 0 })
	})
}

// A plaintext peer that dials before the target's roster lists it stays on the
// relay, and moves to a direct peer channel once the roster catches up.
func TestPlainPeerDirectWaitsForRoster(t *testing.T) {

	dp := newDirectPair(t, false, nil)
	dp.a.peerTiming.upgradeInterval = 50 * time.Millisecond
	dp.b.peerTiming.upgradeInterval = 50 * time.Millisecond
	dp.b.server.Handle("orch.test", func(ctx context.Context, _ json.RawMessage) (any, error) {
		id, _ := peerNodeFrom(ctx)
		return id, nil
	})
	desc, _ := dp.b.roster.get("a")
	dp.b.roster.apply(api.NodeEvent{Type: api.NodeEventRemoved, Node: api.NodeDescriptor{ID: "a"}})
	pool := dp.a.peers.Load()
	_ = pool.call(peerCtx(t), "b", api.MethodPing, nil, nil)
	if via := dp.a.PeerViaForTest("b"); via == api.ViaTCP {
		t.Fatal("direct link to a target whose roster lacks the dialer was admitted")
	}
	dp.b.roster.apply(api.NodeEvent{Type: api.NodeEventAdded, Node: desc})
	waitFor(t, func() bool { return dp.a.PeerViaForTest("b") == api.ViaTCP })
	var from string
	if err := pool.call(peerCtx(t), "b", "orch.test", nil, &from); err != nil {
		t.Fatalf("orch.test: %v", err)
	}
	if from != "a" {
		t.Fatalf("b served the call as peer %q, want a", from)
	}
}

func TestPeerDirectLockedRejectsUnauthorizedTarget(t *testing.T) {
	dp := newDirectPair(t, true, nil)
	// a's trust log does not hold b's key, so the roster key can be the gateway's.
	lockTrust(t, dp.a, mustKeyPair(t).Public)
	err := dp.a.peers.Load().call(peerCtx(t), "b", api.MethodPing, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "not authorized") {
		t.Fatalf("err = %v, want a refused open", err)
	}
	if n := len(dp.b.directRespondersForTest()); n != 0 {
		t.Fatalf("b serves %d direct connections, want 0", n)
	}
	if n := dp.a.peers.Load().chanCountForTest(); n != 0 {
		t.Fatalf("channels = %d, want 0", n)
	}

	lockTrust(t, dp.a, dp.b.identity.Public)
	lockTrust(t, dp.b, dp.a.identity.Public)
	dp.pingDirect(t)
}

func TestPeerDirectClosesOnUplinkClose(t *testing.T) {
	forModes(t, func(t *testing.T, e2ee bool) {
		dp := newDirectPair(t, e2ee, nil)
		dp.pingDirect(t)
		errc := dp.slowCall(t)
		dp.stopA()
		wantPromptFailure(t, errc)
		waitFor(t, func() bool { return len(dp.b.directRespondersForTest()) == 0 })
	})
}

func TestPeerDirectClosesOnRosterOffline(t *testing.T) {
	forModes(t, func(t *testing.T, e2ee bool) {
		dp := newDirectPair(t, e2ee, nil)
		dp.pingDirect(t)
		pool := dp.a.peers.Load()
		dp.a.roster.apply(api.NodeEvent{Type: api.NodeEventOffline, Node: api.NodeDescriptor{ID: "b"}})
		waitFor(t, func() bool { return len(dp.b.directRespondersForTest()) == 0 })
		// The roster governs: no relay fallback for an offline node.
		time.Sleep(100 * time.Millisecond)
		if n := pool.chanCountForTest(); n != 0 {
			t.Fatalf("channels = %d, want 0", n)
		}
	})
}

func TestPeerDirectClosesOnQuarantine(t *testing.T) {
	dp := newDirectPair(t, true, nil)
	dp.pingDirect(t)
	pool := dp.a.peers.Load()
	dp.a.trustGate.Trip([]byte("genesis"))
	dp.a.reevaluateTrustChannels()
	waitFor(t, func() bool { return len(dp.b.directRespondersForTest()) == 0 })
	time.Sleep(100 * time.Millisecond)
	if n := pool.chanCountForTest(); n != 0 {
		t.Fatalf("channels = %d, want 0", n)
	}
}

// TestPeerDirectIgnoresUplinkFrames: a frame the gateway sends on a direct
// channel's id never reaches that channel.
func TestPeerDirectIgnoresUplinkFrames(t *testing.T) {
	dp := newDirectPair(t, false, nil)
	dp.pingDirect(t)
	pool := dp.a.peers.Load()
	chanID := pool.chanIDForTest("b")
	pool.mu.Lock()
	pc := pool.byNode["b"]
	replyCh := make(chan peerReply, 1)
	pc.pending[999] = replyCh
	pool.mu.Unlock()
	id := json.RawMessage("999")
	raw, err := api.NewPlainChannel(chanID).SealResponseFrame(api.EncodingJSON, &id, []byte(`"forged"`), nil)
	if err != nil {
		t.Fatal(err)
	}
	f, err := api.ParseRelayFrame(api.EncodingJSON, raw)
	if err != nil {
		t.Fatal(err)
	}
	pool.onFrame(f)
	select {
	case r := <-replyCh:
		t.Fatalf("uplink frame reached the direct channel: %+v", r)
	case <-time.After(100 * time.Millisecond):
	}
}

func (st *sessionStore) countForTest() int {
	st.mu.Lock()
	defer st.mu.Unlock()
	return len(st.byToken)
}

// relayThenDirect returns a direct pair whose channel from a to b is on the
// relay, with a direct link a moment away once the test allows it.
func relayThenDirect(t *testing.T, e2ee bool) directPair {
	t.Helper()
	dp := newDirectPair(t, e2ee, nil)
	dp.a.peerTiming.upgradeInterval = 100 * time.Millisecond
	dp.b.peerTiming.upgradeInterval = 100 * time.Millisecond
	dp.aNet.deny.Store(true)
	if err := dp.a.peers.Load().call(peerCtx(t), "b", api.MethodPing, nil, nil); err != nil {
		t.Fatalf("ping b: %v", err)
	}
	if via := dp.a.PeerViaForTest("b"); via != api.ViaGateway {
		t.Fatalf("via = %q, want %q", via, api.ViaGateway)
	}
	return dp
}

// A call in flight on the relay when the channel moves to a direct link
// finishes there, however long it takes: the replaced relay channel stays
// until its calls are done, with no deadline. b's session follows the move.
func TestPeerSwitchLongCallSurvives(t *testing.T) {
	forModes(t, func(t *testing.T, e2ee bool) {
		dp := relayThenDirect(t, e2ee)
		started := make(chan struct{}, 1)
		release := make(chan struct{})
		dp.b.server.Handle("test.long", func(context.Context, json.RawMessage) (any, error) {
			started <- struct{}{}
			<-release
			return "done", nil
		})
		errc := make(chan error, 1)
		var got string
		go func() { errc <- dp.a.peers.Load().call(peerCtx(t), "b", "test.long", nil, &got) }()
		<-started
		dp.aNet.deny.Store(false)
		waitFor(t, func() bool { return dp.a.PeerViaForTest("b") == api.ViaTCP })
		pool := dp.a.peers.Load()
		// The relay channel waits for the call instead of closing under it.
		if n := pool.chanCountForTest(); n != 2 {
			t.Fatalf("pool holds %d channels during the call, want the relay and the direct one", n)
		}
		select {
		case err := <-errc:
			t.Fatalf("long call returned before its handler did: %q, %v", got, err)
		default:
		}
		close(release)
		select {
		case err := <-errc:
			if err != nil || got != "done" {
				t.Fatalf("long call = %q, %v; want done", got, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("long call never returned")
		}
		waitFor(t, func() bool { return pool.chanCountForTest() == 1 && dp.b.RelayChannelCountForTest() == 0 })
		// The direct link resumed the relay's session: b holds one session.
		if n := dp.b.sessions.countForTest(); n != 1 {
			t.Fatalf("b holds %d sessions, want 1", n)
		}
	})
}

// A switch that lands between call picking a channel and sending on it does
// not close the channel under the call.
func TestPeerCallCountedUnderLock(t *testing.T) {
	forModes(t, func(t *testing.T, e2ee bool) {
		dp := relayThenDirect(t, e2ee)
		pool := dp.a.peers.Load()
		var once sync.Once
		pool.onCallPicked = func(pc *peerChan) {
			once.Do(func() {
				dp.aNet.deny.Store(false)
				waitFor(t, func() bool { return dp.a.PeerViaForTest("b") == api.ViaTCP })
				select {
				case <-pc.gone:
				case <-time.After(500 * time.Millisecond):
				}
			})
		}
		if err := pool.call(peerCtx(t), "b", api.MethodPing, nil, nil); err != nil {
			t.Fatalf("ping picked before the switch: %v", err)
		}
	})
}

// A peer session resumes only onto a channel from the same peer node.
func TestPeerResumeRefusedFromOtherNode(t *testing.T) {
	forModes(t, func(t *testing.T, e2ee bool) {
		url := startPeerGateway(t)
		a, _ := startPeerNode(t, url, "a", mustKeyPair(t), e2ee)
		b, _ := startPeerNode(t, url, "b", mustKeyPair(t), e2ee)
		c, _ := startPeerNode(t, url, "c", mustKeyPair(t), e2ee)
		waitPeerOnline(t, a, "b", e2ee)
		waitPeerOnline(t, c, "b", e2ee)
		waitPeerOnline(t, b, "a", e2ee)
		waitPeerOnline(t, b, "c", e2ee)
		ctx := peerCtx(t)
		aPC, err := a.peers.Load().channel(ctx, "b")
		if err != nil {
			t.Fatalf("a to b: %v", err)
		}
		if aPC.token == "" {
			t.Fatal("a's channel to b has no resume token")
		}
		cPool := c.peers.Load()
		cPC, err := cPool.channel(ctx, "b")
		if err != nil {
			t.Fatalf("c to b: %v", err)
		}
		err = cPool.callOn(ctx, cPC, api.MethodChannelResume, api.ChannelResumeParams{Token: aPC.token}, nil)
		var rpcErr *api.RPCError
		if !errors.As(err, &rpcErr) {
			t.Fatalf("c resuming a's session: %v, want refused", err)
		}
		if b.sessions.lookup(aPC.token) == nil {
			t.Fatal("a's session gone after c's refused resume")
		}
	})
}

// A direct link that drops without an admission close leaves b's session
// detached; the relay channel that replaces it resumes that session.
func TestPeerDirectDropResumesOnRelay(t *testing.T) {
	forModes(t, func(t *testing.T, e2ee bool) {
		dp := newDirectPair(t, e2ee, nil)
		dp.pingDirect(t)
		pool := dp.a.peers.Load()
		pool.mu.Lock()
		out := pool.byNode["b"].out
		pool.mu.Unlock()
		out.Close()
		waitFor(t, func() bool { return dp.a.PeerViaForTest("b") == api.ViaGateway && pool.chanCountForTest() == 1 })
		if err := pool.call(peerCtx(t), "b", api.MethodPing, nil, nil); err != nil {
			t.Fatalf("ping b on the relay: %v", err)
		}
		waitFor(t, func() bool { return len(dp.b.directRespondersForTest()) == 0 })
		if n := dp.b.sessions.countForTest(); n != 1 {
			t.Fatalf("b holds %d sessions, want 1", n)
		}
	})
}

// A peer that sends unnumbered notifications on a resumable channel is warned
// about once per channel, not once per frame.
func TestPeerUnnumberedNoteWarnsOncePerChannel(t *testing.T) {
	var buf syncBuffer
	p := &peerPool{d: &Node{log: debugLogger(&buf)}}
	a := &peerChan{nodeID: "n", chanID: "a"}
	b := &peerChan{nodeID: "n", chanID: "b"}
	for range 3 {
		p.noted(a, api.RelayFrame{Method: "test.note"})
	}
	p.noted(b, api.RelayFrame{Method: "test.note"})
	if n := strings.Count(buf.String(), "level=WARN"); n != 2 {
		t.Fatalf("warned %d times for 2 channels, want 2:\n%s", n, buf.String())
	}
}

// plainResponse is a relay frame carrying a plaintext channel's reply to id.
func plainResponse(t *testing.T, chanID string, id uint64, rpcErr *api.RPCError) api.RelayFrame {
	t.Helper()
	idRaw := json.RawMessage(strconv.FormatUint(id, 10))
	var result []byte
	if rpcErr == nil {
		result = []byte(`{}`)
	}
	raw, err := api.NewPlainChannel(chanID).SealResponseFrame(api.EncodingJSON, &idRaw, result, rpcErr)
	if err != nil {
		t.Fatal(err)
	}
	f, err := api.ParseRelayFrame(api.EncodingJSON, raw)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// While a channel resumes, only the channel.resume reply ends the resume: a
// reply to another call in flight on the channel says nothing about which
// session the notifications after it belong to.
func TestPeerResumeReplyMatchedByID(t *testing.T) {
	p := &peerPool{d: &Node{log: debugLogger(&syncBuffer{})}, byNode: map[string]*peerChan{}, byChan: map[string]*peerChan{}}
	pc := p.newChan("n", 0)
	pc.ch.Store(api.NewPlainChannel("c1"))
	if err := p.register(pc, "c1", nil, nil, api.ViaGateway); err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	other, _, _ := p.addPendingLocked(pc)
	resumeID, _, _ := p.addPendingLocked(pc)
	p.mu.Unlock()
	from := &peerChan{lastSeq: 5}
	pc.startResumeFor(from, resumeID)

	p.frame(pc, plainResponse(t, "c1", other, &api.RPCError{Code: api.CodeInvalidRequest, Message: "nope"}))
	pc.seqMu.Lock()
	resuming, last := pc.resuming, pc.lastSeq
	pc.seqMu.Unlock()
	if !resuming || last != 5 {
		t.Fatalf("after another call's reply: resuming %v, lastSeq %d; want true, 5", resuming, last)
	}
	p.frame(pc, plainResponse(t, "c1", resumeID, nil))
	pc.seqMu.Lock()
	resuming, last = pc.resuming, pc.lastSeq
	pc.seqMu.Unlock()
	if resuming || last != 5 {
		t.Fatalf("after the resume reply: resuming %v, lastSeq %d; want false, 5", resuming, last)
	}
}

// stallingTarget returns a pool and its direct link to a target that answers
// node.identify with a resume token and never answers anything else.
func stallingTarget(t *testing.T, chanID string) (*peerPool, *api.Peer) {
	t.Helper()
	near, far := net.Pipe()
	ch := api.NewPlainChannel(chanID)
	api.NewPeer(far, api.PeerOptions{OnRelayFrame: func(p *api.Peer, f api.RelayFrame) {
		if f.Method != api.MethodNodeIdentify {
			return
		}
		res, _ := json.Marshal(api.IdentifyResult{ResumeToken: "tok-b"})
		raw, err := ch.SealResponseFrame(api.EncodingJSON, f.ID, res, nil)
		if err == nil {
			_ = p.SendRawFrame(api.EncodingJSON, raw)
		}
	}})
	p := &peerPool{d: &Node{log: debugLogger(&syncBuffer{})}, byNode: map[string]*peerChan{}, byChan: map[string]*peerChan{}}
	out := api.NewPeer(near, api.PeerOptions{OnRelayFrame: func(_ *api.Peer, f api.RelayFrame) {
		if pc := p.byChanForTest(f.Route.ChanID); pc != nil {
			p.frame(pc, f)
		}
	}})
	t.Cleanup(func() { out.Close(); far.Close() })
	return p, out
}

func (p *peerPool) byChanForTest(chanID string) *peerChan {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.byChan[chanID]
}

// identify and resume on a channel just opened share one deadline, the open's
// own bound: a target that answers identify and then stalls costs no more.
// The resume's outcome is then unknown: the target may have moved the
// session onto the channel, so the channel is closed, not kept.
func TestPeerSetupSharesOneBound(t *testing.T) {

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p, out := stallingTarget(t, "pc1")
	p.d.peerTiming.setup = 300 * time.Millisecond
	p.ctx = ctx
	pc := p.newChan("b", 0)
	pc.ch.Store(api.NewPlainChannel("pc1"))
	if err := p.register(pc, "pc1", nil, out, api.ViaTCP); err != nil {
		t.Fatal(err)
	}
	from := &peerChan{token: "tok-a"}
	start := time.Now()
	var err error
	returnsPromptly(t, "peer channel setup", func() { err = p.setup(pc, from) })
	if d := time.Since(start); d > 600*time.Millisecond {
		t.Fatalf("setup took %v, want about one 300ms bound", d)
	}
	if err == nil {
		t.Fatal("setup kept a channel whose resume timed out")
	}
	if p.byChanForTest("pc1") != nil {
		t.Fatal("channel whose resume timed out still registered")
	}
}

// A relay peer channel retries a direct link after peerUpgradeIntervalNs,
// doubling the wait after each failure up to peerUpgradeMaxNs; the peer's
// roster update restarts it from the interval.
func TestPeerUpgradeBacksOffAndRosterResets(t *testing.T) {

	dp := newDirectPair(t, false, nil)
	dp.a.peerTiming.upgradeInterval = 20 * time.Millisecond
	dp.b.peerTiming.upgradeInterval = 20 * time.Millisecond
	dp.a.peerTiming.upgradeMax = 80 * time.Millisecond
	dp.b.peerTiming.upgradeMax = 80 * time.Millisecond
	dp.aNet.deny.Store(true)
	pool := dp.a.peers.Load()
	waits := make(chan time.Duration, 256)
	pool.onUpgradeWait = func(d time.Duration) { waits <- d }
	if err := pool.call(peerCtx(t), "b", api.MethodPing, nil, nil); err != nil {
		t.Fatalf("ping b: %v", err)
	}
	next := func() time.Duration {
		t.Helper()
		select {
		case d := <-waits:
			return d
		case <-time.After(5 * time.Second):
			t.Fatal("no upgrade retry")
			return 0
		}
	}
	ms := time.Millisecond
	for i, want := range []time.Duration{20 * ms, 40 * ms, 80 * ms, 80 * ms} {
		if got := next(); got != want {
			t.Fatalf("wait %d = %v, want %v", i, got, want)
		}
	}
	if err := dp.b.activeUplink.Load().Call(api.MethodNodeUpdate, api.NodeUpdateParams{P2PEndpoints: []string{"ws://100.64.0.2:7800/p2p"}}, nil); err != nil {
		t.Fatalf("node.update: %v", err)
	}
	for {
		if next() == 20*ms {
			break
		}
	}
	if got := next(); got != 40*ms {
		t.Fatalf("wait after the reset's first = %v, want 40ms", got)
	}
}

// A node whose tailscaled runs in userspace-networking mode cannot dial a
// peer directly: it skips the dial without asking tailscaled about the peer,
// opens the relay, and warns once per peer, not once per open.
func TestPeerUserspaceSkipsDirectDial(t *testing.T) {
	var logs syncBuffer
	url := startPeerGateway(t)
	aNet := &fakeTailnet{}
	aNet.userspace.Store(true)
	a, _ := startPeerNodeWith(t, url, "a", mustKeyPair(t), true, func(n *Node) {
		n.log = debugLogger(&logs)
		n.SetMasterToken(masterTok)
		n.SetTailnet(aNet)
	})
	b, _ := startPeerNodeWith(t, url, "b", mustKeyPair(t), true, func(n *Node) {
		n.SetMasterToken(masterTok)
		n.SetTailnet(&fakeTailnet{})
		n.SetP2PEndpoints([]string{serveDirectForTest(t, n)})
	})
	waitPeerOnline(t, a, "b", true)
	waitPeerOnline(t, b, "a", true)
	pool := a.peers.Load()
	for range 2 {
		if err := pool.call(peerCtx(t), "b", api.MethodPing, nil, nil); err != nil {
			t.Fatalf("ping b: %v", err)
		}
		if via := a.PeerViaForTest("b"); via != api.ViaGateway {
			t.Fatalf("via = %q, want %q", via, api.ViaGateway)
		}
		pool.mu.Lock()
		pc := pool.byNode["b"]
		pool.mu.Unlock()
		pool.drop(pc)
	}
	if n := aNet.whoIs.Load(); n != 0 {
		t.Fatalf("asked tailscaled about the peer %d times in userspace mode", n)
	}
	if n := strings.Count(logs.String(), "userspace-networking mode"); n != 1 {
		t.Fatalf("warned %d times, want once:\n%s", n, logs.String())
	}
	if n := len(b.directRespondersForTest()); n != 0 {
		t.Fatalf("b holds %d direct connections", n)
	}
}

// Tailscale leaving Running on this node drops its direct peer channels at
// once, without waiting for the keepalive: calls on them fail and the
// channel falls back to the relay.
func TestPeerDirectDropsWhenTailnetDown(t *testing.T) {
	forModes(t, func(t *testing.T, e2ee bool) {
		dp := newDirectPair(t, e2ee, nil)
		dp.pingDirect(t)
		errc := dp.slowCall(t)
		dp.a.tailnetChanged(false)
		wantPromptFailure(t, errc)
		pool := dp.a.peers.Load()
		waitFor(t, func() bool { return dp.a.PeerViaForTest("b") == api.ViaGateway && pool.chanCountForTest() == 1 })
	})
}

// Tailscale coming back up retries a relay channel's direct link at once,
// not after the upgrade backoff.
func TestPeerUpgradesWhenTailnetUp(t *testing.T) {
	forModes(t, func(t *testing.T, e2ee bool) {
		dp := newDirectPair(t, e2ee, nil)
		dp.a.peerTiming.upgradeInterval = time.Hour
		dp.a.peerTiming.upgradeMax = time.Hour
		dp.aNet.deny.Store(true)
		pool := dp.a.peers.Load()
		if err := pool.call(peerCtx(t), "b", api.MethodPing, nil, nil); err != nil {
			t.Fatalf("ping b: %v", err)
		}
		if via := dp.a.PeerViaForTest("b"); via != api.ViaGateway {
			t.Fatalf("via = %q, want %q", via, api.ViaGateway)
		}
		dp.aNet.deny.Store(false)
		dp.a.tailnetChanged(false)
		dp.a.tailnetChanged(true)
		waitFor(t, func() bool { return dp.a.PeerViaForTest("b") == api.ViaTCP })
	})
}
