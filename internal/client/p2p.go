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
	"strings"
	"sync"
	"sync/atomic"
	"time"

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
	// dial; nil asks tailscaled.
	dialable func(ctx context.Context, host string) (netip.Addr, bool)
}

// NodePath reports the link a node's channel now travels on. Via is
// "gateway", "tcp" or "ssh".
type NodePath struct{ NodeID, Via string }

const (
	viaGateway = "gateway"
	viaTCP     = "tcp"
)

// p2pRetryInterval is how often a node on the relay retries its upgrade.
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

// errNoDirect is dialTCP's error for a node that is not eligible for tcp.
var errNoDirect = errors.New("no direct endpoint")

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

// Paths reports each node's link: on every open (gateway) and every change,
// including the return to gateway when the gateway connection drops. An empty
// Via means the node lost its link (roster offline/removed, trust revoked,
// fallback failed); it has no path until it is reported again.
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
// next channel: an attempt reads the link to replace only while its run is
// the node's.
type upgradeRun struct{}

// upgradeTryHook, when set, runs as an upgrade attempt starts; the func it
// returns runs as the attempt ends. Test-only.
var upgradeTryHook atomic.Pointer[func(nodeID string) func()]

// startUpgrade records nd and runs its upgradeLoop unless one is running.
func (m *E2EClient) startUpgrade(nd api.NodeDescriptor) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.desc[nd.ID] = nd
	if !m.p2p.Enabled || m.upgrading[nd.ID] != nil || m.byNode[nd.ID] == nil {
		return
	}
	run := &upgradeRun{}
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
// p2pRetryInterval while it stays on the relay, and falls back to the relay
// when the direct link drops. It ends once the node is lost.
func (m *E2EClient) upgradeLoop(nd api.NodeDescriptor, run *upgradeRun) {
	id := nd.ID
	for {
		var ok bool
		if nd, ok = m.upgradeTarget(id, run); !ok {
			return
		}
		if direct := m.tryUpgrade(nd, run); direct != nil {
			if !m.holdDirect(nd, direct, run) {
				m.endUpgrade(id, run)
				return
			}
		}
		select {
		case <-time.After(p2pRetryInterval):
		case <-m.trustCtx.Done():
			m.endUpgrade(id, run)
			return
		case <-m.peer.Done():
			m.endUpgrade(id, run)
			return
		}
	}
}

// p2pEligible reports whether nd may be dialed directly for run, its
// endpoints, and the relay link a direct one would replace. A run the node's
// loss ended gets no link: the node's next one belongs to its next run.
func (m *E2EClient) p2pEligible(nd api.NodeDescriptor, run *upgradeRun) (P2POptions, []string, *nodeChan, bool) {
	m.mu.Lock()
	o := m.p2p
	cur := m.byNode[nd.ID]
	if m.upgrading[nd.ID] != run {
		cur = nil
	}
	m.mu.Unlock()
	if !o.Enabled || o.NoTCP || !m.gatewayP2P.Load() || !nd.Capabilities.P2P {
		return o, nil, nil, false
	}
	// A plaintext node has no identity key; its direct link is admitted by the
	// token instead.
	if m.plaintext && o.Token == "" || !m.plaintext && nd.IdentityPubKey == "" {
		return o, nil, nil, false
	}
	if cur == nil || cur.via != viaGateway {
		return o, nil, nil, false
	}
	eps := endpointsFor(nd, o.Endpoints)
	return o, eps, cur, len(eps) > 0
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
func (m *E2EClient) tryUpgrade(nd api.NodeDescriptor, run *upgradeRun) *nodeChan {
	if h := upgradeTryHook.Load(); h != nil {
		defer (*h)(nd.ID)()
	}
	if nc := m.trySSH(nd, run); nc != nil {
		return nc
	}
	var pub []byte
	if !m.plaintext {
		var err error
		if pub, err = base64.StdEncoding.DecodeString(nd.IdentityPubKey); err != nil {
			return nil
		}
	}
	direct, err := m.dialTCP(nd, pub, run)
	if errors.Is(err, errNoDirect) {
		return nil
	}
	if err != nil {
		m.logOnce(nd.ID+"\x00"+err.Error(), "client: node %s direct link unavailable: %v", nd.ID, err)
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
// p2pRetryInterval and replaces the tcp link once it answers. It reports
// whether the upgrade loop should go on.
func (m *E2EClient) holdDirect(nd api.NodeDescriptor, direct *nodeChan, run *upgradeRun) bool {
	retry := time.NewTimer(p2pRetryInterval)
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
			if nc := m.trySSH(nd, run); nc != nil {
				direct = nc
			}
			retry.Reset(p2pRetryInterval)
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
	relay, err := m.openRelay(nd, pub, true, nil)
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
func (m *E2EClient) dialTCP(nd api.NodeDescriptor, pub []byte, run *upgradeRun) (*nodeChan, error) {
	o, eps, cur, ok := m.p2pEligible(nd, run)
	if !ok {
		return nil, errNoDirect
	}
	dialable := o.dialable
	if dialable == nil {
		dialable = func(ctx context.Context, host string) (netip.Addr, bool) {
			ip, err := tailnet.DialAddr(ctx, tailnet.Local(), host)
			return ip, err == nil
		}
	}
	err := errors.New("no ws or wss endpoint")
	for _, raw := range eps {
		u, perr := url.Parse(raw)
		if perr != nil || (u.Scheme != "ws" && u.Scheme != "wss") || u.Hostname() == "" {
			m.logOnce("endpoint\x00"+raw, "client: node %s: ignoring direct endpoint %q: not a ws or wss URL", nd.ID, raw)
			continue
		}
		ctx, cancel := context.WithTimeout(m.trustCtx, dialableTimeout)
		ip, reachable := dialable(ctx, u.Hostname())
		cancel()
		if !reachable {
			err = fmt.Errorf("%s is not a reachable tailnet peer", u.Hostname())
			continue
		}
		var nc *nodeChan
		var derr error
		if m.plaintext {
			nc, derr = m.dialPlainEndpoint(nd, o.Token, raw, ip)
		} else {
			nc, derr = m.dialEndpoint(nd, pub, raw, ip)
		}
		if derr == nil {
			nc.replaces = cur
			return nc, nil
		}
		err = derr
	}
	return nil, err
}

// dialEndpoint connects to rawURL at ip, runs the Noise handshake on a fresh direct
// channel and identifies the node. The node is not switched onto it.
func (m *E2EClient) dialEndpoint(nd api.NodeDescriptor, pub []byte, rawURL string, ip netip.Addr) (_ *nodeChan, err error) {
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
	cancel()
	if err != nil {
		return nil, err
	}
	nc := &nodeChan{nodeID: nd.ID, desc: nd, identityPub: append([]byte(nil), pub...), init: init, hs: make(chan error, 1), standby: true}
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
	if err := m.handshake(nc, chanID, msg1, nil); err != nil {
		return nil, err
	}
	var res api.IdentifyResult
	if err := m.callChan(nc, api.MethodNodeIdentify, api.IdentifyParams{Capabilities: &api.PeerCapabilities{CBOR: true}}, &res, nil); err != nil {
		return nil, fmt.Errorf("identify: %w", err)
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
func (m *E2EClient) dialPlainEndpoint(nd api.NodeDescriptor, token, rawURL string, ip netip.Addr) (_ *nodeChan, err error) {
	chanID, err := api.NewDirectChanID()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(m.trustCtx, time.Duration(handshakeTimeoutNs.Load()))
	defer cancel()
	peer, err := m.dialDirectPeer(ctx, rawURL, ip)
	if err != nil {
		return nil, err
	}
	if err := api.PresentToken(ctx, peer, token, nd.ID, chanID); err != nil {
		go peer.Close()
		return nil, err
	}
	cancel()

	nc := &nodeChan{nodeID: nd.ID, desc: nd, hs: make(chan error, 1), standby: true}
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
// once those calls settle or switchSettleTimeout passes. The session mirror is
// reconciled from sessions.list on next before the path change is reported.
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
	old.routeNotes.Store(false)
	m.mu.Unlock()
	go retire(old)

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
		s = withOrigin(s, nc.nodeID, nc.desc.Label)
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

// logOnce logs a message the first time key is seen.
func (m *E2EClient) logOnce(key, format string, args ...any) {
	m.mu.Lock()
	seen := m.p2pWarned[key]
	m.p2pWarned[key] = true
	m.mu.Unlock()
	if !seen {
		log.Printf(format, args...)
	}
}
