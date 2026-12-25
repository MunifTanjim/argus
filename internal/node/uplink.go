package node

import (
	"context"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/backoff"
)

const (
	uplinkBaseBackoff = 500 * time.Millisecond
	uplinkMaxBackoff  = 15 * time.Second
)

// ConnectGateway maintains an outbound uplink to the gateway until ctx is
// cancelled, reconnecting with capped exponential backoff. nil httpClient uses
// the default.
func (d *Node) ConnectGateway(ctx context.Context, url, token string, httpClient *http.Client) {
	d.log.Info("connecting to gateway", "url", url)
	backoff := uplinkBaseBackoff
	for {
		if ctx.Err() != nil {
			return
		}
		connected := d.runUplink(ctx, url, token, httpClient)
		if ctx.Err() != nil {
			return
		}
		if connected {
			backoff = uplinkBaseBackoff // reset after a successful session
		}
		d.log.Debug("retrying gateway uplink", "backoff", backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff *= 2; backoff > uplinkMaxBackoff {
			backoff = uplinkMaxBackoff
		}
	}
}

// runUplink returns whether the dial succeeded, to drive backoff reset. The node runs a
// relay responder that terminates channels from clients; the gateway can only
// issue node.identify, all client requests travel through relay frames.
func (d *Node) runUplink(ctx context.Context, url, token string, httpClient *http.Client) (connected bool) {
	link := &uplinkLink{}
	if d.p2pSource != nil {
		// Computed during the dial; the gateway's identify waits for it.
		ready := make(chan struct{})
		link.endpointsReady = ready
		go func() {
			defer close(ready)
			d.SetP2PEndpoints(d.computeEndpoints(ctx))
		}()
	}
	pool := d.newPeerPool()
	resp := d.newRelayResponder(pool)
	peer, err := api.DialWSPeer(ctx, url, token, httpClient, api.PeerOptions{
		Dispatch:     d.uplinkDispatch(link),
		OnNotify:     d.uplinkNotify(resp),
		OnRelayFrame: resp.onFrame,
	})
	if err != nil {
		link.waitEndpoints(ctx)
		pool.closeAll()
		if ctx.Err() == nil {
			d.log.Warn("gateway uplink dial failed", "url", url, "err", err)
		}
		return false
	}
	resp.peer.Store(peer)
	pool.peer.Store(peer)
	d.activeResponder.Store(resp)
	d.activeUplink.Store(peer)
	d.peers.Store(pool)
	pool.watchRoster()
	d.watchPeerSessions(peer.Done())
	defer func() {
		d.activeUplink.CompareAndSwap(peer, nil)
		d.activeResponder.CompareAndSwap(resp, nil)
		d.peers.CompareAndSwap(pool, nil)
		// Direct links need a live uplink. bindings() is nil from here, so no
		// handshake can admit with this uplink's store once these are closed.
		d.closeAllDirect()
		pool.closeAll()
		resp.closeAll(closeShutdown)
		// Roster governs: clients treat the node as lost on its offline
		// event, so no session waits for a resume, detached ones included.
		d.sessions.endAll()
		peer.Close()
		// Reset only once the read loop has exited, so a late node.event cannot
		// repopulate the roster of a closed uplink.
		<-peer.Done()
		d.roster.reset()
	}()
	d.log.Info("gateway uplink established", "url", url)
	// Wire the push egress for this uplink unconditionally. The store gate is
	// enforced at delivery time (handlePushTest / StartPush); the store may be set
	// after this uplink connects, so guarding on it here would leave a stably
	// connected node with a nil deliverer until an unrelated reconnect.
	d.SetPushDeliverer(uplinkDeliverer{peer: peer})

	// Sync the trust-log chain over this uplink (no-op unless locked mode is on).
	go d.runTrustSync(ctx, peer)
	if d.p2pSource != nil {
		go func() {
			link.waitEndpoints(ctx)
			d.syncEndpoints(ctx, peer, link)
		}()
	}

	select {
	case <-ctx.Done():
	case <-peer.Done():
		if ctx.Err() == nil {
			d.log.Info("gateway uplink closed", "url", url)
		}
	}
	return true
}

// p2pUpdateDelayNs is how long the node waits after a listener binds or stops
// before it recomputes its direct URLs, so changes that come together are sent
// as one node.update; a variable so tests can shorten it.
var p2pUpdateDelayNs atomic.Int64

func init() { p2pUpdateDelayNs.Store(int64(200 * time.Millisecond)) }

// p2pUpdateRetryBaseNs is the first wait before a failed node.update is sent
// again; it doubles up to p2pUpdateRetryMax. A variable so tests can shorten it.
var p2pUpdateRetryBaseNs atomic.Int64

func init() { p2pUpdateRetryBaseNs.Store(int64(time.Second)) }

const p2pUpdateRetryMax = time.Minute

// uplinkLink is what one uplink knows about the gateway: whether it accepts
// node.update, and the direct URLs it holds for this node.
type uplinkLink struct {
	// endpointsReady is closed once the direct URLs computed at the dial are
	// set; nil without direct listening.
	endpointsReady chan struct{}

	mu         sync.Mutex
	identified bool
	canUpdate  bool
	sent       []string
}

// waitEndpoints waits for the direct URLs computed at the dial, or ctx.
func (l *uplinkLink) waitEndpoints(ctx context.Context) {
	if l.endpointsReady == nil {
		return
	}
	select {
	case <-l.endpointsReady:
	case <-ctx.Done():
	}
}

// computeEndpoints returns the direct URLs to announce: none while no listen
// address is bound.
func (d *Node) computeEndpoints(ctx context.Context) []string {
	bound := d.boundP2P()
	if len(bound) == 0 {
		return nil
	}
	return d.p2pSource(ctx, bound)
}

// identified records the gateway's node.identify on link: whether it accepts
// node.update and the URLs it now holds. URLs that changed meanwhile are sent.
func (d *Node) identified(link *uplinkLink, canUpdate bool, sent []string) {
	link.mu.Lock()
	link.identified, link.canUpdate, link.sent = true, canUpdate, sent
	link.mu.Unlock()
	if canUpdate && !sameEndpoints(sent, d.advertisedEndpoints()) {
		d.kickP2P()
	}
}

// syncEndpoints recomputes the direct URLs whenever the bound listen addresses
// change, and sends node.update when the gateway holds different ones and
// accepts the method. A failed send is retried with capped backoff while the
// URLs still differ. It runs until the uplink ends.
func (d *Node) syncEndpoints(ctx context.Context, peer *api.Peer, link *uplinkLink) {
	var retry <-chan time.Time
	wait := backoff.New(time.Duration(p2pUpdateRetryBaseNs.Load()), p2pUpdateRetryMax)
	for {
		select {
		case <-d.p2pKick:
			select {
			case <-time.After(time.Duration(p2pUpdateDelayNs.Load())):
			case <-peer.Done():
				return
			case <-ctx.Done():
				return
			}
			select {
			case <-d.p2pKick:
			default:
			}
			d.SetP2PEndpoints(d.computeEndpoints(ctx))
		case <-retry:
		case <-peer.Done():
			return
		case <-ctx.Done():
			return
		}
		retry = nil
		urls := d.advertisedEndpoints()
		link.mu.Lock()
		send := link.identified && link.canUpdate && !sameEndpoints(link.sent, urls)
		link.mu.Unlock()
		if !send {
			wait.Restart()
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := peer.CallContext(cctx, api.MethodNodeUpdate, api.NodeUpdateParams{P2PEndpoints: urls}, nil)
		cancel()
		if err != nil {
			delay := wait.Next()
			d.log.Warn("direct endpoint update failed; retrying", "err", err, "backoff", delay)
			retry = time.After(delay)
			continue
		}
		wait.Restart()
		d.log.Info("direct endpoints updated", "endpoints", urls)
		link.mu.Lock()
		link.sent = urls
		link.mu.Unlock()
	}
}

func sameEndpoints(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}
