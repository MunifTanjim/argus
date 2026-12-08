package client

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"tailscale.com/ipn/ipnstate"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/e2e"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/tailnet"
)

// P2POptions configures direct links to nodes. Endpoints and SSH are keyed by
// node id or label, matched case-insensitively.
type P2POptions struct {
	Enabled    bool
	Endpoints  map[string][]string
	SSH        map[string]string
	SSHCommand string
	Token      string
	// NoTCP limits the client to SSH links: a one-shot command does not dial
	// tcp, it uses SSH when configured, else the relay.
	NoTCP bool

	// dialable overrides the tailnet reachability check, returning the IP to
	// dial or why host cannot be dialed; nil asks tailscaled.
	dialable func(ctx context.Context, host string) (netip.Addr, error)
}

// NodePath reports the link a node's channel now travels on. Via is
// "gateway", "tcp" or "ssh".
type NodePath struct{ NodeID, Via string }

const (
	viaGateway = "gateway"
	viaTCP     = "tcp"
)

// p2pRetryInterval is how often a node on the relay retries its upgrade; a
// client takes it at construction (see E2EClient.retryInterval).
var p2pRetryInterval = 60 * time.Second

// Keepalive on direct links, so a half-open link is detected.
var (
	p2pKeepaliveInterval = api.DefaultKeepaliveInterval
	p2pKeepaliveTimeout  = api.DefaultKeepaliveTimeout
	p2pKeepaliveFailures = api.DefaultKeepaliveFailures
)

// switchSettleTimeout bounds how long a replaced link stays open for its
// pending calls.
var switchSettleTimeout = 5 * time.Second

const dialableTimeout = 3 * time.Second

// errNoDirect is dialTCP's error for a node not expected to be dialed over
// tcp: p2p is off, the client is one-shot, or the node is not on the relay.
var errNoDirect = errors.New("no direct endpoint")

// errDialTimeout is a direct endpoint that did not connect or handshake in time.
var errDialTimeout = errors.New("timed out")

// SetP2POptions sets the direct-link options and starts upgrading the nodes
// already open on the relay.
func (m *E2EClient) SetP2POptions(o P2POptions) {
	m.mu.Lock()
	m.p2p = o
	var open []api.NodeDescriptor
	for id, nd := range m.desc {
		if m.byNode[id] != nil {
			open = append(open, nd)
		}
	}
	m.mu.Unlock()
	for _, nd := range open {
		m.startUpgrade(nd)
	}
}

// Paths reports each node's link as it changes: on every open (gateway),
// every switch, and every loss (an empty Via). Sends never block, so one can
// be dropped; NodeVias is the state.
func (m *E2EClient) Paths() <-chan NodePath { return m.paths }

// NodeVias returns the link each open node uses, by node id.
func (m *E2EClient) NodeVias() map[string]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]string, len(m.byNode))
	for id, nc := range m.byNode {
		out[id] = nc.via
	}
	return out
}

// sendPath must be called with mu held, so every path is ordered with the
// byNode change it reports. It never blocks.
func (m *E2EClient) sendPath(p NodePath) {
	select {
	case m.paths <- p:
	default:
	}
}

// upgradeRun identifies one upgradeLoop. Losing the node removes its run, so
// a loop left over from before the loss stops instead of acting on the node's
// next channel. tried is set, under mu, once its first attempt has finished.
type upgradeRun struct {
	tried bool
	wake  chan struct{} // retries at once instead of after retryInterval
}

// refreshDesc records a roster update for an open node and its link's label.
// Its identity key is not taken: the descriptor keeps the key of the node's
// current link, which dials and identify checks use. A changed endpoint set
// retries an upgrade waiting on the relay at once.
func (m *E2EClient) refreshDesc(nd api.NodeDescriptor) {
	m.mu.Lock()
	defer m.mu.Unlock()
	nc := m.byNode[nd.ID]
	if nc == nil {
		return
	}
	nc.label.Store(nd.Label)
	prev, had := m.desc[nd.ID]
	if !m.plaintext {
		nd.IdentityPubKey = base64.StdEncoding.EncodeToString(nc.identityPub)
	}
	m.desc[nd.ID] = nd
	if had && slices.Equal(prev.P2PEndpoints, nd.P2PEndpoints) {
		return
	}
	if run := m.upgrading[nd.ID]; run != nil && nc.via == viaGateway {
		select {
		case run.wake <- struct{}{}:
		default:
		}
	}
}

// UpgradesPending returns the open nodes on the relay whose first direct-link
// attempt has not finished, by node id.
func (m *E2EClient) UpgradesPending() map[string]bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]bool{}
	if !m.p2p.Enabled {
		return out
	}
	for id, nc := range m.byNode {
		if nc.via != viaGateway {
			continue
		}
		// No run yet: the node's open has not started its upgrade.
		if run := m.upgrading[id]; run == nil || !run.tried {
			out[id] = true
		}
	}
	return out
}

// startUpgrade records nd, unless a roster update already replaced it, and
// runs its upgradeLoop unless one is running.
func (m *E2EClient) startUpgrade(nd api.NodeDescriptor) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.desc[nd.ID]; !ok {
		m.desc[nd.ID] = nd
	}
	if !m.p2p.Enabled || m.upgrading[nd.ID] != nil || m.byNode[nd.ID] == nil {
		return
	}
	run := &upgradeRun{wake: make(chan struct{}, 1)}
	m.upgrading[nd.ID] = run
	go m.upgradeLoop(nd, run)
}

// upgradeTarget returns the node's current descriptor while run is its
// upgrade and the node is open; otherwise the loop ends.
func (m *E2EClient) upgradeTarget(id string, run *upgradeRun) (api.NodeDescriptor, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.upgrading[id] != run {
		return api.NodeDescriptor{}, false
	}
	if m.byNode[id] == nil || m.trustCtx.Err() != nil {
		delete(m.upgrading, id)
		return api.NodeDescriptor{}, false
	}
	return m.desc[id], true
}

func (m *E2EClient) endUpgrade(id string, run *upgradeRun) {
	m.mu.Lock()
	if m.upgrading[id] == run {
		delete(m.upgrading, id)
	}
	m.mu.Unlock()
}

// upgradeLoop moves a relay node to a direct link, retrying every
// retryInterval while it stays on the relay, and falls back to the relay
// when the direct link drops. It ends once the node is lost.
func (m *E2EClient) upgradeLoop(nd api.NodeDescriptor, run *upgradeRun) {
	id := nd.ID
	for {
		var ok bool
		if nd, ok = m.upgradeTarget(id, run); !ok {
			return
		}
		direct := m.tryUpgrade(nd)
		m.mu.Lock()
		run.tried = true
		m.mu.Unlock()
		if direct != nil {
			if !m.holdDirect(nd, direct) {
				m.endUpgrade(id, run)
				return
			}
		}
		select {
		case <-time.After(m.retryInterval):
		case <-run.wake:
		case <-m.trustCtx.Done():
			m.endUpgrade(id, run)
			return
		case <-m.peer.Done():
			m.endUpgrade(id, run)
			return
		}
	}
}

// p2pEligible returns the options, endpoints and relay link to replace for
// dialing nd over tcp. It fails with errNoDirect when no tcp attempt is
// expected, else with the reason nd cannot be dialed.
func (m *E2EClient) p2pEligible(nd api.NodeDescriptor) (P2POptions, []string, *nodeChan, error) {
	m.mu.Lock()
	o := m.p2p
	cur := m.byNode[nd.ID]
	m.mu.Unlock()
	if !o.Enabled || o.NoTCP || cur == nil || cur.via != viaGateway {
		return o, nil, nil, errNoDirect
	}
	switch {
	case !m.gatewayP2P.Load():
		return o, nil, nil, errors.New("the gateway does not support direct links")
	case !nd.Capabilities.P2P:
		return o, nil, nil, errors.New("the node does not support direct links")
	// A plaintext node has no identity key; its direct link is admitted by the
	// token instead.
	case m.plaintext && o.Token == "":
		return o, nil, nil, errors.New("no gateway token to present to the node")
	case !m.plaintext && nd.IdentityPubKey == "":
		return o, nil, nil, errors.New("the node has no identity key")
	}
	eps := endpointsFor(nd, o.Endpoints)
	if len(eps) == 0 {
		return o, nil, nil, errors.New("the node announces no direct endpoints")
	}
	return o, eps, cur, nil
}

// endpointsFor returns the configured override for nd, else the roster's
// endpoints.
func endpointsFor(nd api.NodeDescriptor, overrides map[string][]string) []string {
	if v, _, ok := configFor(overrides, nd); ok {
		return v
	}
	return nd.P2PEndpoints
}

// configFor looks nd up in a per-node config map, by id then by label (config
// keys are lowercased by the loader). byLabel is the matched key when the
// label matched.
func configFor[V any](m map[string]V, nd api.NodeDescriptor) (v V, byLabel string, ok bool) {
	for k, v := range m {
		if strings.EqualFold(k, nd.ID) {
			return v, "", true
		}
	}
	if nd.Label != "" {
		for k, v := range m {
			if strings.EqualFold(k, nd.Label) {
				return v, k, true
			}
		}
	}
	return v, "", false
}

// tryUpgrade switches nd onto SSH when p2p.ssh configures it, else onto TCP
// direct. It returns the new link, or nil when the node stays on the relay.
func (m *E2EClient) tryUpgrade(nd api.NodeDescriptor) *nodeChan {
	if nc := m.trySSH(nd); nc != nil {
		return nc
	}
	direct, err := m.dialTCP(nd)
	if err != nil {
		if err != errNoDirect {
			m.logChanged(nd.ID+"\x00"+viaTCP, fmt.Sprintf("client: node %s direct link unavailable: %v", nd.ID, err))
		}
		return nil
	}
	if err := m.swapLink(nd.ID, direct); err != nil {
		return nil
	}
	return direct
}

// holdDirect waits for the direct link to end. A remote drop falls back to
// the relay; a link closed by the client (roster, trust, Close) does not. While
// the link is tcp and p2p.ssh configures the node, ssh is retried every
// retryInterval and replaces the tcp link once it answers. It reports
// whether the upgrade loop should go on.
func (m *E2EClient) holdDirect(nd api.NodeDescriptor, direct *nodeChan) bool {
	retry := time.NewTimer(m.retryInterval)
	defer retry.Stop()
	for {
		var tick <-chan time.Time
		if direct.via == viaTCP {
			if _, ok := m.sshTargetFor(nd); ok {
				tick = retry.C
			}
		}
		select {
		case <-tick:
			if nc := m.trySSH(nd); nc != nil {
				direct = nc
			}
			retry.Reset(m.retryInterval)
			continue
		case <-direct.out.Done():
		case <-direct.done:
		case <-m.trustCtx.Done():
			return false
		case <-m.peer.Done():
			// Gateway loss drops every link; the node has none until a reconnect
			// reopens it.
			m.mu.Lock()
			if m.byNode[nd.ID] == direct {
				m.sendPath(NodePath{NodeID: nd.ID})
			}
			m.mu.Unlock()
			direct.close()
			return false
		}
		break
	}
	if !m.isLink(nd.ID, direct) {
		return true // closed by the client; upgradeTarget decides
	}
	if err := m.fallBack(nd, direct); err != nil {
		// Only a node still on the dead link is lost here: a roster event that
		// landed meanwhile has already accounted for it.
		log.Printf("client: node %s direct link dropped and the relay failed: %v", nd.ID, err)
		m.loseNodeIf(nd.ID, direct, false)
	}
	return true
}

// isLink reports whether nc is still nodeID's link.
func (m *E2EClient) isLink(nodeID string, nc *nodeChan) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.byNode[nodeID] == nc
}

// fallBack opens a relay channel to nd and switches the node onto it from
// the dead link direct.
func (m *E2EClient) fallBack(nd api.NodeDescriptor, direct *nodeChan) error {
	pub, err := base64.StdEncoding.DecodeString(nd.IdentityPubKey)
	if err != nil {
		return err
	}
	relay, err := m.openRelay(nd, pub, true)
	if err != nil {
		return err
	}
	relay.replaces = direct
	var res api.IdentifyResult
	if err := m.callChan(relay, api.MethodNodeIdentify, api.IdentifyParams{Capabilities: &api.PeerCapabilities{CBOR: true}}, &res, nil); err != nil {
		relay.close()
		return err
	}
	relay.cbor.Store(m.gatewayCBOR.Load() && res.Capabilities.CBOR)
	if !m.plaintext {
		m.mu.Lock()
		m.authTip[string(pub)] = res.Tip
		m.mu.Unlock()
	}
	return m.swapLink(nd.ID, relay)
}

// dialTCP opens and identifies a direct link to nd on the first reachable
// ws/wss endpoint that is a tailnet peer.
func (m *E2EClient) dialTCP(nd api.NodeDescriptor) (*nodeChan, error) {
	o, eps, cur, err := m.p2pEligible(nd)
	if err != nil {
		return nil, err
	}
	var pub []byte
	if !m.plaintext {
		if pub, err = base64.StdEncoding.DecodeString(nd.IdentityPubKey); err != nil {
			return nil, fmt.Errorf("the node's identity key is invalid: %w", err)
		}
	}
	dialable := o.dialable
	if dialable == nil {
		dialable = tailnetDialAddr
	}
	err = errors.New("no ws or wss endpoint")
	for _, raw := range eps {
		u, perr := url.Parse(raw)
		if perr != nil || (u.Scheme != "ws" && u.Scheme != "wss") || u.Hostname() == "" {
			m.logChanged("endpoint\x00"+raw, fmt.Sprintf("client: node %s: ignoring direct endpoint %q: not a ws or wss URL", nd.ID, raw))
			continue
		}
		ctx, cancel := context.WithTimeout(m.trustCtx, dialableTimeout)
		ip, derr := dialable(ctx, u.Hostname())
		cancel()
		if derr != nil {
			err = derr
			continue
		}
		var nc *nodeChan
		if m.plaintext {
			nc, derr = m.dialPlainEndpoint(nd, cur, o.Token, raw, ip)
		} else {
			nc, derr = m.dialEndpoint(nd, cur, pub, raw, ip)
		}
		if derr == nil {
			nc.replaces = cur
			return nc, nil
		}
		if errors.Is(derr, errDialTimeout) {
			derr = fmt.Errorf("connecting to %s timed out: check that the tailnet ACL lets this device reach the node, and that the node listens on that p2p port", raw)
		}
		err = derr
	}
	return nil, err
}

// tailnetDialAddr is the default dialable.
func tailnetDialAddr(ctx context.Context, host string) (netip.Addr, error) {
	return dialAddrVia(ctx, tailnet.Local(), host)
}

// dialAddrVia returns the tailnet IP to dial for host, or whether the local
// tailscaled or host is the reason there is none.
func dialAddrVia(ctx context.Context, d tailnet.Daemon, host string) (netip.Addr, error) {
	st, err := d.Status(ctx)
	if err != nil || st == nil {
		return netip.Addr{}, fmt.Errorf("the local tailscaled is unreachable: %v", err)
	}
	if st.BackendState != "Running" {
		return netip.Addr{}, fmt.Errorf("the local tailscaled is not running (state %s)", st.BackendState)
	}
	ip, ok := tailnet.DialAddr(ctx, fetchedStatus{d, st}, host)
	if !ok {
		return netip.Addr{}, fmt.Errorf("%s is not a peer in this tailnet", host)
	}
	return ip, nil
}

// fetchedStatus answers Status with a status already fetched.
type fetchedStatus struct {
	tailnet.Daemon
	st *ipnstate.Status
}

func (d fetchedStatus) Status(context.Context) (*ipnstate.Status, error) { return d.st, nil }

// checkIdentify verifies a direct endpoint serves the node expected: its id
// and, in an E2EE fleet, the identity key pinned for the node's current link.
func (m *E2EClient) checkIdentify(rawURL, nodeID string, cur *nodeChan, res api.IdentifyResult) error {
	if res.ID != nodeID {
		return fmt.Errorf("endpoint %s served node %q, expected %q", rawURL, res.ID, nodeID)
	}
	if m.plaintext {
		return nil
	}
	got, err := base64.StdEncoding.DecodeString(res.IdentityPubKey)
	if err != nil || len(got) == 0 || !bytes.Equal(got, cur.identityPub) {
		return fmt.Errorf("endpoint %s served node %q under an identity key other than the one pinned for it", rawURL, res.ID)
	}
	return nil
}

// dialEndpoint connects to rawURL at ip, runs the Noise handshake on a fresh direct
// channel and identifies the node. The node is not switched onto it.
func (m *E2EClient) dialEndpoint(nd api.NodeDescriptor, cur *nodeChan, pub []byte, rawURL string, ip netip.Addr) (_ *nodeChan, err error) {
	chanID, err := api.NewDirectChanID()
	if err != nil {
		return nil, err
	}
	init, msg1, err := e2e.NewInitiator(m.static, pub, api.ChannelPrologue(nd.ID, chanID))
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(m.trustCtx, time.Duration(handshakeTimeoutNs.Load()))
	peer, err := m.dialDirectPeer(ctx, rawURL, ip)
	timedOut := errors.Is(ctx.Err(), context.DeadlineExceeded)
	cancel()
	if err != nil {
		if timedOut {
			return nil, errDialTimeout
		}
		return nil, err
	}
	nc := &nodeChan{nodeID: nd.ID, identityPub: append([]byte(nil), pub...), init: init, hs: make(chan error, 1), standby: true}
	nc.label.Store(nd.Label)
	m.useDirectLink(nc, peer, chanID, viaTCP)
	m.mu.Lock()
	m.byChanID[chanID] = nc
	m.mu.Unlock()
	defer func() {
		if err != nil {
			nc.close()
		}
	}()
	if m.trustCtx.Err() != nil {
		return nil, errors.New("client closed")
	}
	if err := m.handshake(nc, chanID, msg1); err != nil {
		if errors.Is(err, errHandshakeTimeout) {
			return nil, errDialTimeout
		}
		return nil, err
	}
	var res api.IdentifyResult
	if err := m.callChan(nc, api.MethodNodeIdentify, api.IdentifyParams{Capabilities: &api.PeerCapabilities{CBOR: true}}, &res, nil); err != nil {
		return nil, fmt.Errorf("identify: %w", err)
	}
	if err := m.checkIdentify(rawURL, nd.ID, cur, res); err != nil {
		return nil, err
	}
	// No gateway on this link: the node's declaration alone decides CBOR.
	nc.cbor.Store(res.Capabilities.CBOR)
	m.mu.Lock()
	m.authTip[string(pub)] = res.Tip
	m.mu.Unlock()
	return nc, nil
}

func (m *E2EClient) dialDirectPeer(ctx context.Context, rawURL string, ip netip.Addr) (*api.Peer, error) {
	return api.DialWSPeer(ctx, rawURL, "", tailnet.PinnedClient(ip), api.PeerOptions{
		OnRelayFrame:              m.onRelayFrame,
		KeepaliveInterval:         p2pKeepaliveInterval,
		KeepaliveTimeout:          p2pKeepaliveTimeout,
		KeepaliveFailureThreshold: p2pKeepaliveFailures,
	})
}

// dialPlainEndpoint connects to rawURL at ip and admits the client with its token,
// which is written only after the node proved it holds the token's hash. The
// hash itself is never sent. The node is not switched onto the new link.
func (m *E2EClient) dialPlainEndpoint(nd api.NodeDescriptor, cur *nodeChan, token, rawURL string, ip netip.Addr) (_ *nodeChan, err error) {
	chanID, err := api.NewDirectChanID()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(m.trustCtx, time.Duration(handshakeTimeoutNs.Load()))
	defer cancel()
	peer, err := m.dialDirectPeer(ctx, rawURL, ip)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, errDialTimeout
		}
		return nil, err
	}
	if err := api.PresentToken(ctx, peer, token, nd.ID, chanID); err != nil {
		go peer.Close()
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, errDialTimeout
		}
		return nil, err
	}
	cancel()

	nc := &nodeChan{nodeID: nd.ID, hs: make(chan error, 1), standby: true}
	nc.label.Store(nd.Label)
	m.useDirectLink(nc, peer, chanID, viaTCP)
	nc.ch.Store(api.NewPlainChannel(chanID))
	m.mu.Lock()
	m.byChanID[chanID] = nc
	m.mu.Unlock()
	defer func() {
		if err != nil {
			nc.close()
		}
	}()
	if m.trustCtx.Err() != nil {
		return nil, errors.New("client closed")
	}
	// The node creates its side of the channel on the first channel frame.
	var res api.IdentifyResult
	if err := m.callChan(nc, api.MethodNodeIdentify, api.IdentifyParams{Capabilities: &api.PeerCapabilities{CBOR: true}}, &res, nil); err != nil {
		return nil, fmt.Errorf("identify: %w", err)
	}
	if err := m.checkIdentify(rawURL, nd.ID, cur, res); err != nil {
		return nil, err
	}
	nc.cbor.Store(res.Capabilities.CBOR)
	return nc, nil
}

// useDirectLink binds nc to its own direct connection. Its close drops the
// connection and removes nc from the client's maps.
func (m *E2EClient) useDirectLink(nc *nodeChan, peer *api.Peer, chanID, via string) {
	nc.out = peer
	nc.via = via
	nc.done = make(chan struct{})
	var once sync.Once
	nc.close = func() {
		once.Do(func() {
			m.unregister(nc, chanID)
			go peer.Close()
		})
	}
}

// swapLink makes next the node's link, only while next.replaces still is:
// a node lost and reopened meanwhile keeps its new channel. The old link stops delivering
// notifications at once (replies to its pending calls still route) and closes
// once those calls settle or switchSettleTimeout passes. Terminal attaches are
// reopened on next first, holding their input until then; the session mirror
// is then reconciled from sessions.list on next and subscriptions reopened,
// before the path change is reported.
func (m *E2EClient) swapLink(nodeID string, next *nodeChan) error {
	m.mu.Lock()
	old := m.byNode[nodeID]
	if old == nil || old != next.replaces || m.gate.Tripped() || m.trustCtx.Err() != nil {
		m.mu.Unlock()
		next.close()
		return fmt.Errorf("client: node %s is no longer open", nodeID)
	}
	m.byNode[nodeID] = next
	next.replaces = nil // retired links must not stay reachable
	// The label may have changed since next was dialed.
	if nd, ok := m.desc[nodeID]; ok {
		next.label.Store(nd.Label)
	} else {
		next.label.Store(old.label.Load())
	}
	old.routeNotes.Store(false)
	old.termNotes.Store(false)
	// Before any attach is opened on next, here or by an open in flight.
	next.termNotes.Store(true)
	terms := m.markTermReplays(nodeID)
	m.wakeRelinkLocked()
	// A failure after this switch is news again.
	delete(m.p2pLogged, nodeID+"\x00"+viaTCP)
	delete(m.p2pLogged, nodeID+"\x00"+viaSSH)
	m.mu.Unlock()
	go retire(old)

	m.replayTerms(nodeID, next, terms)

	// The reply is reconciled on the read loop: notifications before it are
	// covered by the list and stay dropped, the ones after it are delivered.
	reconcile := func(r pendingReply) {
		defer next.routeNotes.Store(true)
		if r.rpcErr != nil {
			return
		}
		var list []session.Session
		if len(r.result) > 0 {
			if err := r.enc.Unmarshal(r.result, &list); err != nil {
				return
			}
		}
		m.reconcileSessions(next, list)
	}
	if err := m.callChan(next, api.MethodSessionsList, nil, nil, reconcile); err != nil {
		next.routeNotes.Store(true)
		log.Printf("client: node %s: sessions.list after switch failed: %v", nodeID, err)
	}
	m.replaySubs(nodeID, next)
	// Only while next is still the link: a node lost during the list has
	// already been reported with an empty Via.
	m.mu.Lock()
	if m.byNode[nodeID] == next {
		m.sendPath(NodePath{NodeID: nodeID, Via: next.via})
	}
	m.mu.Unlock()
	return nil
}

// retire closes a replaced link once its pending calls settle, or after
// switchSettleTimeout.
func retire(nc *nodeChan) {
	ch := make(chan struct{})
	nc.drained.Store(&ch)
	// Whoever takes ch back first owns it: a call that ended meanwhile closes
	// it, or no call was pending.
	if nc.calls.Load() == 0 && nc.drained.Swap(nil) != nil {
		nc.close()
		return
	}
	deadline := time.NewTimer(switchSettleTimeout)
	defer deadline.Stop()
	select {
	case <-ch:
	case <-deadline.C:
	case <-nc.done:
		return
	}
	nc.close()
}

// reconcileSessions brings the node's session mirror in line with list,
// emitting added/updated for new or changed sessions and removed for those
// missing. A live switch never reports sessions offline.
func (m *E2EClient) reconcileSessions(nc *nodeChan, list []session.Session) {
	m.mu.Lock()
	mirror := m.nodeSessions[nc.nodeID]
	if mirror == nil {
		mirror = map[string]session.Session{}
		m.nodeSessions[nc.nodeID] = mirror
	}
	var events []registry.Event
	seen := make(map[string]bool, len(list))
	for _, s := range list {
		s = withOrigin(s, nc.nodeID, nc.label.Load())
		seen[s.ID] = true
		prev, ok := mirror[s.ID]
		switch {
		case !ok:
			events = append(events, registry.Event{Type: registry.EventAdded, Session: s})
		case !sameSession(prev, s):
			events = append(events, registry.Event{Type: registry.EventUpdated, Session: s})
		}
		mirror[s.ID] = s
	}
	for id, s := range mirror {
		if !seen[id] {
			delete(mirror, id)
			events = append(events, registry.Event{Type: registry.EventRemoved, Session: s})
		}
	}
	if len(mirror) == 0 {
		delete(m.nodeSessions, nc.nodeID)
	}
	m.mu.Unlock()
	m.emitSessionEvents(events)
}

func sameSession(a, b session.Session) bool {
	ja, err1 := json.Marshal(a)
	jb, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(ja, jb)
}

// logChanged logs msg unless it is the last message logged for key, so a
// failure repeating on every retry is logged once and a different one is
// logged when it starts.
func (m *E2EClient) logChanged(key, msg string) {
	m.mu.Lock()
	same := m.p2pLogged[key] == msg
	m.p2pLogged[key] = msg
	m.mu.Unlock()
	if !same {
		log.Print(msg)
	}
}
