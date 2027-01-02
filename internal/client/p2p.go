package client

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"maps"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/backoff"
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
	// Tailnet is the tailscaled that direct dials are checked against and
	// whose network changes are watched; nil is the system's. The watch
	// starts with the first SetP2POptions that enables p2p.
	Tailnet tailnet.Daemon

	// dialable overrides the tailnet reachability check, returning the IP to
	// dial or why host cannot be dialed; nil asks tailscaled.
	dialable func(ctx context.Context, host string) (netip.Addr, error)
}

// NodePath reports the link a node's channel now travels on. Via is
// "gateway", "tcp" or "ssh".
type NodePath struct{ NodeID, Via string }

// p2pRetryInterval is the first wait before a node retries a better link; a
// client takes it at construction (see E2EClient.retryInterval). Each failed
// retry doubles the wait, up to p2pRetryMax.
var (
	p2pRetryInterval = 60 * time.Second
	p2pRetryMax      = 10 * time.Minute
)

// Relay retries after a direct link died: from fallbackRetryMin, doubling to
// fallbackRetryMax, while the node is still online.
var (
	fallbackRetryMin = time.Second
	fallbackRetryMax = 30 * time.Second
)

// Keepalive on direct links, so a half-open link is detected.
var (
	p2pKeepaliveInterval = api.DefaultKeepaliveInterval
	p2pKeepaliveTimeout  = api.DefaultKeepaliveTimeout
	p2pKeepaliveFailures = api.DefaultKeepaliveFailures
)

// errDialTimeout is a direct endpoint that did not connect or handshake in time.
var errDialTimeout = errors.New("timed out")

// SetP2POptions sets the direct-link options and starts upgrading the nodes
// already open on the relay. With p2p enabled, a change on this device's
// tailnet restarts every node's retry backoff (watchNet).
func (m *E2EClient) SetP2POptions(o P2POptions) {
	m.mu.Lock()
	m.p2p = o
	if o.Enabled && !m.netWatch {
		m.netWatch = true
		m.watchNet()
	}
	for id, st := range m.nodes {
		if _, opening := m.opening[id]; st.hasDesc && st.link != nil && !opening {
			m.startUpgradeLocked(st.desc)
		}
	}
	m.mu.Unlock()
}

// Paths reports each node's link as it changes: on every open (gateway),
// every switch, and every loss (an empty Via). Sends never block, so one can
// be dropped; NodeVias is the state.
func (m *E2EClient) Paths() <-chan NodePath { return m.paths }

// NodeVias returns the link each open node uses, by node id. A node whose
// direct link dropped is left out while the relay is retried.
func (m *E2EClient) NodeVias() map[string]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]string, len(m.nodes))
	for id, nc := range m.linksLocked() {
		if !nc.dead {
			out[id] = nc.via
		}
	}
	return out
}

// LinkID returns an identity of the link nodeID uses, which changes whenever
// the link is replaced, and false when the node has no link. An empty nodeID
// names the only node.
func (m *E2EClient) LinkID(nodeID string) (string, bool) {
	if nodeID == "" {
		nodeID = m.soleNode()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	nc := m.linkLocked(nodeID)
	if nc == nil || nc.dead {
		return "", false
	}
	return strconv.FormatUint(nc.seq, 10), true
}

// UpgradeTried reports whether nodeID's first direct-link attempt has
// finished, over every path it tries (ssh, then tcp). It is false while that
// attempt runs and when no upgrade runs for the node.
func (m *E2EClient) UpgradeTried(nodeID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	run := m.runLocked(nodeID)
	return run != nil && run.tried
}

// P2PEnabled reports whether direct links are on (p2p.enabled).
func (m *E2EClient) P2PEnabled() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.p2p.Enabled
}

// sendPath must be called with mu held, so every path is ordered with the
// link change it reports. It never blocks. A node off the relay has no
// link failure.
func (m *E2EClient) sendPath(p NodePath) {
	if p.Via != api.ViaGateway {
		m.setFailureLocked(p.NodeID, nil)
	}
	select {
	case m.paths <- p:
	default:
	}
}

// LinkFailure is why a node on the relay has no direct link: Kind is "tcp"
// or "ssh", Reason what failed.
type LinkFailure struct{ Kind, Reason string }

// LinkFailures returns why each node on the relay has no direct link: its
// last failed upgrade, by node id. A node's entry goes once it moves onto a
// direct link or loses its link.
func (m *E2EClient) LinkFailures() map[string]LinkFailure {
	m.mu.Lock()
	defer m.mu.Unlock()
	return maps.Clone(m.linkFailures)
}

// LinkFailureChanges reports the id of each node whose entry in
// LinkFailures changed. Sends never block, so one can be dropped;
// LinkFailures is the state.
func (m *E2EClient) LinkFailureChanges() <-chan string { return m.failChanges }

// recordFailure records err as why nodeID has no direct link of kind, while
// the node is on the relay.
func (m *E2EClient) recordFailure(nodeID, kind string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if nc := m.linkLocked(nodeID); nc == nil || nc.via != api.ViaGateway {
		return
	}
	m.setFailureLocked(nodeID, &LinkFailure{Kind: kind, Reason: err.Error()})
}

// setFailureLocked sets nodeID's link failure to f, or clears it for nil,
// and reports a change. The caller holds mu.
func (m *E2EClient) setFailureLocked(nodeID string, f *LinkFailure) {
	had, ok := m.linkFailures[nodeID]
	switch {
	case f == nil && !ok, f != nil && ok && had == *f:
		return
	case f == nil:
		delete(m.linkFailures, nodeID)
	default:
		m.linkFailures[nodeID] = *f
	}
	select {
	case m.failChanges <- nodeID:
	default:
	}
}

// upgradeRun identifies one upgradeLoop. Losing the node removes its run, so
// a loop left over from before the loss stops instead of acting on the node's
// next channel: an attempt reads the link to replace only while its run is
// the node's. tried is set, under mu, once its first attempt has finished.
type upgradeRun struct {
	tried bool
	wake  chan struct{} // retries at once instead of after the backoff
	reset chan struct{} // restarts the backoff from retryInterval
}

// refreshDesc records a roster update for an open node, on its link too.
// Its identity key is not taken: the descriptor keeps the key of the node's
// current link, which dials and identify checks use. The update restarts the
// node's retry backoff, and a changed endpoint set retries an upgrade waiting
// on the relay at once.
func (m *E2EClient) refreshDesc(nd api.NodeDescriptor) {
	m.mu.Lock()
	defer m.mu.Unlock()
	nc := m.linkLocked(nd.ID)
	if nc == nil {
		return
	}
	st := m.nodes[nd.ID]
	prev, had := st.desc, st.hasDesc
	if !m.plaintext {
		nd.IdentityPubKey = base64.StdEncoding.EncodeToString(nc.identityPub)
	}
	st.desc, st.hasDesc = nd, true
	nc.desc.Store(&nd)
	run := st.run
	if run != nil {
		select {
		case run.reset <- struct{}{}:
		default:
		}
	}
	if had && slices.Equal(prev.P2PEndpoints, nd.P2PEndpoints) {
		return
	}
	if run != nil && nc.via == api.ViaGateway {
		select {
		case run.wake <- struct{}{}:
		default:
		}
	}
}

// watchNet follows the local tailscaled, or P2POptions.Tailnet when set,
// until the client closes: when its state or this device's tailnet name or
// addresses change, every upgrade restarts its backoff and a node on the
// relay retries at once. The caller holds mu.
func (m *E2EClient) watchNet() {
	watcher := m.hooks.watcher
	if watcher == nil && m.p2p.Tailnet != nil {
		d := m.p2p.Tailnet
		watcher = func() tailnet.Watcher {
			w, _ := d.(tailnet.Watcher)
			return w
		}
	}
	if watcher == nil {
		watcher = systemWatcher
	}
	w := watcher()
	if w != nil {
		go tailnet.Watch(m.trustCtx, w, m.netChanged, slog.Default())
	}
}

// systemWatcher returns the system's tailscaled to watch. Tests replace it so
// that no test client watches the machine's tailscaled.
var systemWatcher = func() tailnet.Watcher {
	w, _ := tailnet.Local().(tailnet.Watcher)
	return w
}

// netChanged restarts every upgrade's backoff and wakes the ones waiting on
// the relay after a finished attempt. One whose first attempt is running is
// not woken: that attempt already sees the change. When tailscaled is not
// up, it also closes every tcp link: tcp runs only over the tailnet, and the
// keepalive takes many seconds to see the link dead. The node falls back to
// the relay as on a remote drop.
func (m *E2EClient) netChanged(up bool) {
	var dead []*api.Peer
	defer func() {
		for _, p := range dead {
			_ = p.Abort()
		}
	}()
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, st := range m.nodes {
		if nc := st.link; !up && nc != nil && nc.via == api.ViaTCP {
			dead = append(dead, nc.out)
		}
		run := st.run
		if run == nil {
			continue
		}
		select {
		case run.reset <- struct{}{}:
		default:
		}
		if nc := st.link; run.tried && nc != nil && nc.via == api.ViaGateway {
			select {
			case run.wake <- struct{}{}:
			default:
			}
		}
	}
}

// startUpgradeLocked records nd, unless a roster update already replaced it,
// and runs its upgradeLoop unless one is running. mu must be held.
func (m *E2EClient) startUpgradeLocked(nd api.NodeDescriptor) {
	st := m.stateLocked(nd.ID)
	if !st.hasDesc {
		st.desc, st.hasDesc = nd, true
	}
	if !m.p2p.Enabled || st.run != nil || st.link == nil {
		return
	}
	run := &upgradeRun{wake: make(chan struct{}, 1), reset: make(chan struct{}, 1)}
	st.run = run
	go m.upgradeLoop(nd, run)
}

// upgradeTarget returns the node's current descriptor while run is its
// upgrade and the node is open; otherwise the loop ends.
func (m *E2EClient) upgradeTarget(id string, run *upgradeRun) (api.NodeDescriptor, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.runLocked(id) != run {
		return api.NodeDescriptor{}, false
	}
	if m.linkLocked(id) == nil || m.trustCtx.Err() != nil {
		m.clearRunLocked(id)
		return api.NodeDescriptor{}, false
	}
	nd, _ := m.descLocked(id)
	return nd, true
}

func (m *E2EClient) endUpgrade(id string, run *upgradeRun) {
	m.mu.Lock()
	if m.runLocked(id) == run {
		m.clearRunLocked(id)
	}
	m.mu.Unlock()
}

// clearRunLocked leaves id without a running upgrade. The caller holds mu.
func (m *E2EClient) clearRunLocked(id string) {
	if st := m.nodes[id]; st != nil {
		st.run = nil
		m.pruneLocked(id)
	}
}

// upgradeState is where upgradeLoop is between events.
type upgradeState int

const (
	// upgradeTry attempts a direct link now.
	upgradeTry upgradeState = iota
	// upgradeWait is on the relay, waiting to retry: the relay backoff, cut
	// short by a wake.
	upgradeWait
	// upgradeHold is on a direct link, waiting for it to end. While the link
	// is tcp and p2p.ssh configures the node, ssh is retried on the ssh
	// backoff and replaces the tcp link once it answers.
	upgradeHold
	// upgradeFallback attempts a relay channel now, after the direct link
	// died.
	upgradeFallback
	// upgradeFallbackWait waits on the fallback backoff before the next
	// relay attempt.
	upgradeFallbackWait
)

// upgradeLoop moves a relay node to a direct link, retrying with backoff
// while it stays on the relay, and falls back to the relay when the direct
// link drops. A remote drop of the direct link falls back to the relay; a
// link closed by the client (roster, trust, Close) does not. Once the first
// relay attempt after a drop fails, the node is reported without a link
// until the relay opens. It ends once the node is lost, the client closes or
// the gateway connection ends.
func (m *E2EClient) upgradeLoop(nd api.NodeDescriptor, run *upgradeRun) {
	id := nd.ID
	defer m.endUpgrade(id, run)
	relayWait := backoff.New(m.retryInterval, p2pRetryMax)
	var sshWait, fbWait *backoff.Backoff
	var direct *nodeChan
	timer := time.NewTimer(0)
	timer.Stop()
	defer timer.Stop()
	// leaveDirect returns to the relay wait with a restarted backoff once
	// the direct link has ended.
	leaveDirect := func() upgradeState {
		relayWait.Restart()
		timer.Reset(relayWait.Next())
		return upgradeWait
	}
	state := upgradeTry
	for {
		switch state {
		case upgradeTry:
			var ok bool
			if nd, ok = m.upgradeTarget(id, run); !ok {
				return
			}
			direct = m.tryUpgrade(nd, run)
			m.mu.Lock()
			run.tried = true
			m.mu.Unlock()
			if direct == nil {
				state = upgradeWait
				timer.Reset(relayWait.Next())
			} else {
				state = upgradeHold
				sshWait = backoff.New(m.retryInterval, p2pRetryMax)
				timer.Reset(sshWait.Next())
			}
			continue
		case upgradeFallback:
			err := m.fallBackOnce(nd, direct)
			if err == nil || !m.markDead(id, direct) {
				state = leaveDirect()
				continue
			}
			m.logLink(id, "fallback", fmt.Sprintf("client: node %s direct link dropped and the relay failed: %v", id, err))
			state = upgradeFallbackWait
			timer.Reset(fbWait.Next())
			continue
		}

		// The wait states: each takes only its own events. A wake or reset
		// that a state does not take stays queued for the relay wait.
		var tick <-chan time.Time
		var wake, reset, linkOut, linkDone <-chan struct{}
		switch state {
		case upgradeWait:
			tick, wake, reset = timer.C, run.wake, run.reset
		case upgradeHold:
			reset, linkOut, linkDone = run.reset, direct.out.Done(), direct.done
			if direct.via == api.ViaTCP {
				if _, ok := m.sshTargetFor(nd); ok {
					tick = timer.C
				}
			}
		case upgradeFallbackWait:
			tick = timer.C
		}
		ended := false
		select {
		case <-tick:
			switch state {
			case upgradeWait:
				state = upgradeTry
			case upgradeHold:
				if nc := m.trySSH(nd, run); nc != nil {
					direct = nc
				}
				timer.Reset(sshWait.Next())
			case upgradeFallbackWait:
				state = upgradeFallback
			}
		case <-wake:
			state = upgradeTry
		case <-reset:
			w := relayWait
			if state == upgradeHold {
				w = sshWait
			}
			w.Restart()
			timer.Reset(w.Next())
		case <-linkOut:
			ended = true
		case <-linkDone:
			ended = true
		case <-m.trustCtx.Done():
			return
		case <-m.peer.Done():
			// Gateway loss drops every link: the node has none until a
			// reconnect reopens it.
			if state != upgradeWait {
				m.dropOnGatewayLoss(id, direct)
			}
			return
		}
		if ended {
			if !m.isLink(id, direct) {
				state = leaveDirect() // closed by the client; upgradeTarget decides
				continue
			}
			fbWait = backoff.New(fallbackRetryMin, fallbackRetryMax)
			state = upgradeFallback
		}
	}
}

// upgradeLinkLocked returns nodeID's link for run to replace, nil unless run
// is still the node's upgrade. The caller holds mu.
func (m *E2EClient) upgradeLinkLocked(nodeID string, run *upgradeRun) *nodeChan {
	if m.runLocked(nodeID) != run {
		return nil
	}
	return m.linkLocked(nodeID)
}

// p2pEligible returns the options, endpoints and relay link to replace for
// dialing nd over tcp. It fails with api.ErrNoDirect when no tcp attempt is
// expected, else with the reason nd cannot be dialed.
func (m *E2EClient) p2pEligible(nd api.NodeDescriptor, run *upgradeRun) (P2POptions, []string, *nodeChan, error) {
	m.mu.Lock()
	o := m.p2p
	cur := m.upgradeLinkLocked(nd.ID, run)
	m.mu.Unlock()
	if !o.Enabled || cur == nil || cur.via != api.ViaGateway {
		return o, nil, nil, api.ErrNoDirect
	}
	switch {
	case !m.gatewayP2P.Load():
		return o, nil, nil, ineligibleError("the gateway does not support direct links")
	case !nd.Capabilities.P2P:
		return o, nil, nil, ineligibleError("the node does not support direct links")
	// A plaintext node has no identity key; its direct link is admitted by the
	// token instead.
	case m.plaintext && o.Token == "":
		return o, nil, nil, ineligibleError("no gateway token to present to the node")
	case !m.plaintext && nd.IdentityPubKey == "":
		return o, nil, nil, ineligibleError("the node has no identity key")
	}
	eps := endpointsFor(nd, o.Endpoints)
	if len(eps) == 0 {
		return o, nil, nil, ineligibleError("the node announces no direct endpoints")
	}
	return o, eps, cur, nil
}

// ineligibleError is why a node cannot be dialed over tcp at all.
type ineligibleError string

func (e ineligibleError) Error() string { return string(e) }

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
	if h := m.hooks.upgradeTry; h != nil {
		defer h(nd.ID)()
	}
	if nc := m.trySSH(nd, run); nc != nil {
		return nc
	}
	direct, err := m.dialTCP(nd, run)
	if err != nil {
		if err != api.ErrNoDirect {
			m.logLink(nd.ID, api.ViaTCP, fmt.Sprintf("client: node %s direct link unavailable: %v", nd.ID, err))
			// A failed ssh attempt's reason is kept over why tcp cannot be
			// tried.
			var ineligible ineligibleError
			if _, ssh := m.sshTargetFor(nd); !ssh || !errors.As(err, &ineligible) {
				m.recordFailure(nd.ID, api.ViaTCP, err)
			}
		}
		return nil
	}
	if err := m.switchLink(nd.ID, direct); err != nil {
		return nil
	}
	return direct
}

// dropOnGatewayLoss closes direct, nodeID's link, after the gateway
// connection dropped: gateway loss drops every link, and the node has none
// until a reconnect reopens it.
func (m *E2EClient) dropOnGatewayLoss(nodeID string, direct *nodeChan) {
	m.mu.Lock()
	if m.linkLocked(nodeID) == direct && !direct.dead {
		m.sendPath(NodePath{NodeID: nodeID})
	}
	m.mu.Unlock()
	direct.close()
}

// markDead marks direct, a dropped link, dead and reports the node without a
// link the first time. It reports whether direct is still nodeID's link.
func (m *E2EClient) markDead(nodeID string, direct *nodeChan) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.linkLocked(nodeID) != direct {
		return false
	}
	if !direct.dead {
		direct.dead = true
		m.sendPath(NodePath{NodeID: nodeID})
	}
	return true
}

// isLink reports whether nc is still nodeID's link.
func (m *E2EClient) isLink(nodeID string, nc *nodeChan) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.linkLocked(nodeID) == nc
}

// fallBackOnce opens a relay channel to nd and switches the node onto it from
// the dead link direct.
func (m *E2EClient) fallBackOnce(nd api.NodeDescriptor, direct *nodeChan) error {
	pub, err := base64.StdEncoding.DecodeString(nd.IdentityPubKey)
	if err != nil {
		return err
	}
	relay, err := m.openRelay(nd, pub, true, nil)
	if err != nil {
		return err
	}
	relay.replaces = direct
	res, err := m.identify(relay, nil)
	if err != nil {
		relay.close()
		return err
	}
	m.noteIdentify(relay, res)
	return m.switchLink(nd.ID, relay)
}

// dialTCP opens and identifies a direct link to nd on the first reachable
// ws/wss endpoint that is a tailnet peer.
func (m *E2EClient) dialTCP(nd api.NodeDescriptor, run *upgradeRun) (*nodeChan, error) {
	o, eps, cur, err := m.p2pEligible(nd, run)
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
		d := o.Tailnet
		if d == nil {
			d = tailnet.Local()
		}
		dialable = tailnetChecker(d)
	}
	var nc *nodeChan
	err = tailnet.DialEndpoints(m.trustCtx, eps, dialable, func(raw string, ip netip.Addr) error {
		var derr error
		if nc, derr = m.dialEndpoint(nd, cur, pub, o.Token, raw, ip); errors.Is(derr, errDialTimeout) {
			derr = fmt.Errorf("connecting to %s timed out: check that the tailnet ACL lets this device reach the node, and that the node listens on that p2p port", raw)
		}
		return derr
	}, func(raw string) {
		m.logChanged("endpoint\x00"+raw, fmt.Sprintf("client: node %s: ignoring direct endpoint %q: not a ws or wss URL", nd.ID, raw))
	})
	if err != nil {
		return nil, err
	}
	return nc, nil
}

// errUserspace is why no direct dial is made while tailscaled runs without a
// network interface.
var errUserspace = fmt.Errorf("%w; direct dials are not possible", tailnet.ErrUserspace)

// tailnetChecker returns the default dialable for one dial attempt: it
// checks every endpoint against one status of d.
func tailnetChecker(d tailnet.Daemon) func(ctx context.Context, host string) (netip.Addr, error) {
	chk := tailnet.NewDialChecker(d)
	return func(ctx context.Context, host string) (netip.Addr, error) {
		return userspaceErr(chk.DialAddr(ctx, host))
	}
}

// dialAddrVia returns the tailnet IP to dial for host, or whether the local
// tailscaled or host is the reason there is none.
func dialAddrVia(ctx context.Context, d tailnet.Daemon, host string) (netip.Addr, error) {
	return userspaceErr(tailnet.DialAddr(ctx, d, host))
}

// userspaceErr returns ip and err, with errUserspace for a tailscaled
// without a network interface.
func userspaceErr(ip netip.Addr, err error) (netip.Addr, error) {
	if errors.Is(err, tailnet.ErrUserspace) {
		return netip.Addr{}, errUserspace
	}
	return ip, err
}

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

// dialEndpoint connects to rawURL at ip, opens a fresh direct channel on it
// and identifies the node. With E2EE the channel runs the Noise handshake
// against pub; in plaintext the client is admitted with token, which is
// written only after the node proved it holds the token's hash, and the hash
// itself is never sent. The node is not switched onto the new link.
func (m *E2EClient) dialEndpoint(nd api.NodeDescriptor, cur *nodeChan, pub []byte, token, rawURL string, ip netip.Addr) (_ *nodeChan, err error) {
	chanID, err := api.NewDirectChanID()
	if err != nil {
		return nil, err
	}
	var init *e2e.Initiator
	var msg1 []byte
	if !m.plaintext {
		if init, msg1, err = e2e.NewInitiator(m.static, pub, api.ChannelPrologue(nd.ID, chanID)); err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithTimeout(m.trustCtx, time.Duration(handshakeTimeoutNs.Load()))
	defer cancel()
	timedOut := func() bool { return errors.Is(ctx.Err(), context.DeadlineExceeded) }
	peer, err := m.dialDirectPeer(ctx, rawURL, ip)
	if err != nil {
		if timedOut() {
			return nil, errDialTimeout
		}
		return nil, err
	}
	if m.plaintext {
		if err := api.PresentToken(ctx, peer, token, nd.ID, chanID); err != nil {
			go peer.Close()
			if timedOut() {
				return nil, errDialTimeout
			}
			return nil, err
		}
	}
	cancel()

	nc := newNodeChan(nd, true, pub, init)
	nc.replaces = cur
	m.useDirectLink(nc, peer, chanID, api.ViaTCP)
	if m.plaintext {
		nc.ch.Store(api.NewPlainChannel(chanID))
	}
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
	if !m.plaintext {
		if err := m.handshake(nc, chanID, msg1, nil); err != nil {
			if errors.Is(err, errHandshakeTimeout) {
				return nil, errDialTimeout
			}
			return nil, err
		}
	}
	// A plaintext node creates its side of the channel on this first frame.
	res, err := m.identify(nc, nil)
	if err != nil {
		return nil, fmt.Errorf("identify: %w", err)
	}
	if err := m.checkIdentify(rawURL, nd.ID, cur, res); err != nil {
		return nil, err
	}
	m.noteIdentify(nc, res)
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

// useDirectLink binds nc to its own direct connection. Its close drops the
// connection and removes nc from the client's maps.
func (m *E2EClient) useDirectLink(nc *nodeChan, peer *api.Peer, chanID, via string) {
	nc.out = peer
	nc.via = via
	nc.done = make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	nc.linkCtx = ctx
	var once sync.Once
	nc.close = func() {
		once.Do(func() {
			m.unregister(nc, chanID)
			cancel()
			go peer.Close()
		})
	}
}

// errResumeLost is a channel.resume whose outcome the client cannot know:
// the new link failed before its reply.
var errResumeLost = errors.New("the link failed before the resume reply")

// switchLink makes next the node's link, only while next.replaces still is:
// a node lost and reopened meanwhile keeps its new channel. New transcript
// subscribes and terminal opens wait from the start of the switch until it
// settles, and those in flight are let finish, so none replies on the old link after its
// updates arrive on next. Other calls keep using the old link until the
// resume reply; the node orders input on either link by input_seq.
//
// On next, channel.resume moves the old link's session over: handles carry on
// and the node resends what the client missed. When the node refuses, next
// keeps its own fresh session and the node's handles take the node-loss path.
// The old link closes once its calls finish.
//
// A switch starts once the node's seq gaps have recovered; a gap during the
// switch holds next's notifications past a resume until it has.
func (m *E2EClient) switchLink(nodeID string, next *nodeChan) error {
	m.mu.Lock()
	if err := m.waitGapsLocked(nodeID); err != nil {
		m.mu.Unlock()
		next.close()
		return err
	}
	select {
	case <-next.done:
		m.mu.Unlock()
		return fmt.Errorf("client: link to node %q closed", nodeID)
	default:
	}
	old := m.linkLocked(nodeID)
	if old == nil || old != next.replaces || m.switchLocked(nodeID) != nil || m.gate.Tripped() || m.trustCtx.Err() != nil {
		m.mu.Unlock()
		next.close()
		return fmt.Errorf("client: node %s is no longer open", nodeID)
	}
	sw := &linkSwitch{released: make(chan struct{})}
	drained := old.opens.drained()
	m.nodes[nodeID].sw = sw
	m.mu.Unlock()
	release := func() {
		m.mu.Lock()
		if st := m.nodes[nodeID]; st != nil && st.sw == sw {
			st.sw = nil
			m.pruneLocked(nodeID)
		}
		sw.releaseLocked()
		m.mu.Unlock()
	}
	defer release()
	select {
	case <-drained:
	case <-sw.released: // the node was lost
	case <-m.trustCtx.Done():
		next.close()
		return errors.New("client closed")
	}
	// A node lost meanwhile released the switch: next must not take the
	// session.
	m.mu.Lock()
	current := m.switchLocked(nodeID) == sw && m.linkLocked(nodeID) == old
	m.mu.Unlock()
	if !current {
		next.close()
		return fmt.Errorf("client: node %s is no longer open", nodeID)
	}

	token, lastSeq := old.sess.Load().resumeState()
	own, _ := next.sess.Load().resumeState()
	var installed, resumed bool
	// gen is next's hold at the settle, which a refused resume's list ends:
	// a seq gap on next after it starts a hold of its own.
	var gen uint64
	if token == "" || own == "" {
		// Nothing to resume: an old node, or one that stopped resuming.
		installed, gen = m.settleSwitch(sw, nodeID, old, next, "")
	} else {
		// The reply settles the switch on next's read loop, before the
		// notifications the node resends after it.
		type outcome struct {
			installed, resumed bool
			gen                uint64
		}
		settled := make(chan outcome, 1)
		inline := func(r pendingReply) {
			var res api.ChannelResumeResult
			if r.rpcErr != nil || r.enc.Unmarshal(r.result, &res) != nil {
				res.Token = ""
			}
			installed, gen := m.settleSwitch(sw, nodeID, old, next, res.Token)
			settled <- outcome{installed, res.Token != "", gen}
		}
		err := m.callChan(next, api.MethodChannelResume, api.ChannelResumeParams{Token: token, LastSeq: lastSeq}, nil, inline)
		var rpcErr *api.RPCError
		if err != nil && !errors.As(err, &rpcErr) && m.claimSwitch(sw) {
			m.resumeLost(nodeID, old, next)
			return errResumeLost
		}
		o := <-settled
		installed, resumed, gen = o.installed, o.resumed, o.gen
	}
	if !installed {
		next.close()
		return fmt.Errorf("client: node %s is no longer open", nodeID)
	}
	if resumed {
		go retire(old)
		return nil
	}
	// The old session cannot follow: end it on the old link, which may still
	// serve calls, and list the node's sessions on next.
	go func() {
		_ = m.callChan(old, api.MethodChannelEnd, nil, nil, nil)
		retire(old)
	}()
	// The held opens go on next now; their notifications wait behind the
	// ones next holds until the list replies.
	release()
	callHook(m.hooks.beforeListFresh, nodeID)
	m.listFresh(nodeID, next, gen)
	return nil
}

// settleSwitch installs next as nodeID's link when the switch still applies,
// and reports whether it did. A non-empty token means the node resumed the
// old link's session on next: next takes it over, and the notifications next
// held, from its own session, are dropped. Otherwise next keeps its own
// session, still holding its notifications for listFresh, and the node's
// handles are lost. Either way the old link's notifications stop. A resumed
// session's seq gap still recovering keeps next holding for it. It runs on
// next's read loop for a resume reply, before any later frame. It also
// returns next's hold generation at the settle.
func (m *E2EClient) settleSwitch(sw *linkSwitch, nodeID string, old, next *nodeChan, token string) (bool, uint64) {
	resumed := token != ""
	if !m.claimSwitch(sw) {
		return false, 0
	}
	// What next held came from its own session. A resume drops it before a
	// gap can take next's hold over, so the gap delivers none of it. An
	// overflow of it is cancelled either way, and only here is one
	// cancelled: a resume moves past what was dropped, and a refusal's
	// sessions.list covers it.
	gen := next.hold.settle(resumed)

	sess := old.sess.Load()
	sess.mu.Lock()
	old.retired.Store(true)
	if resumed {
		sess.token = token
	}
	sess.mu.Unlock()
	if resumed {
		next.sess.Store(sess)
	}

	var events []registry.Event
	m.mu.Lock()
	installed := m.linkLocked(nodeID) == old && !m.gate.Tripped() && m.trustCtx.Err() == nil
	if installed {
		m.stateLocked(nodeID).link = next
		next.replaces = nil // retired links must not stay reachable
		// The descriptor may have changed since next was dialed.
		if nd, ok := m.descLocked(nodeID); ok {
			next.desc.Store(&nd)
		} else {
			next.desc.Store(old.desc.Load())
		}
		// A failure after this switch is news again.
		m.clearLinkLogsLocked(nodeID)
		if !resumed {
			m.dropHandlesLocked(nodeID)
			events = m.markOfflineLocked(nodeID)
			m.holdPriorInput(next.sess.Load(), old)
		}
		m.sendPath(NodePath{NodeID: nodeID, Via: next.via})
	}
	var gap bool
	if g := m.gapLocked(nodeID); installed && resumed && g != nil {
		g.hold(next, gen)
		gap = true
	}
	m.mu.Unlock()
	m.emitSessionEvents(events)
	if resumed && !gap {
		next.hold.end(gen, nil)
	}
	return installed, gen
}

// claimSwitch settles sw for the resume reply or the switch giving up on it,
// and reports whether it did: the other may have come first.
func (m *E2EClient) claimSwitch(sw *linkSwitch) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if sw.settled {
		return false
	}
	sw.settled = true
	return true
}

// resumeLost handles a resume whose reply never came. next is dropped. The
// node may have moved the session off old, so a live old link can no longer
// be trusted to carry the node's notifications: the node is lost and opened
// again. A dead old link is left to its fallback, which retries.
func (m *E2EClient) resumeLost(nodeID string, old, next *nodeChan) {
	next.close()
	select {
	case <-old.done:
		return
	case <-old.out.Done():
		return
	default:
	}
	log.Printf("client: node %s: link switch failed before the resume reply; reopening the node", nodeID)
	m.reopenNode(nodeID, func(nc *nodeChan) bool { return nc == old })
}

// reopenNode loses nodeID's link when match accepts it, as loseNodeMatch
// does, and opens the node again.
func (m *E2EClient) reopenNode(nodeID string, match func(*nodeChan) bool) {
	m.mu.Lock()
	nd, ok := m.descLocked(nodeID)
	m.mu.Unlock()
	m.loseNodeMatch(nodeID, match, false)
	if ok {
		go m.adoptNode(nd)
	}
}

// listFresh brings the session mirror in line with the node's sessions
// listed on next, after a refused resume. The sessions.list reply is handled
// on next's read loop: the session events next held are covered by it and
// dropped, the other held notifications are delivered, and later ones go
// through as they come. The consumer is then told to load its lists again:
// the old session's notifications past last_seq are lost, and so are those
// a seq gap on next lost before the settle. Only next's hold gen ends: a seq gap on next
// meanwhile takes its hold over.
func (m *E2EClient) listFresh(nodeID string, next *nodeChan, gen uint64) {
	m.listSessions(next, func(list []session.Session, ok bool) {
		m.releaseHeld(next, gen, ok && m.reconcileSessions(next, list))
		m.emitListsStale(nodeID)
	})
}

// releaseHeld delivers the notifications nc held, when its hold gen is still
// on, and lets later ones through. skipSessions drops held session events a
// reconcile covered.
func (m *E2EClient) releaseHeld(nc *nodeChan, gen uint64, skipSessions bool) {
	nc.hold.end(gen, func(n api.Notification) {
		if !(skipSessions && n.Method == api.MethodSessionEvent) {
			m.emitNote(nc, n)
		}
	})
}

// retire closes a replaced link once its pending calls settle.
func retire(nc *nodeChan) {
	select {
	case <-nc.calls.drained():
	case <-nc.done:
		return
	}
	nc.close()
}

// reconcileSessions brings the node's session mirror in line with list,
// emitting added/updated for new or changed sessions and removed for those
// missing. Sessions marked offline when the node's handles were lost come
// back online if listed. It does nothing, and reports false, when nc no
// longer carries the session of the node's link: a node lost meanwhile is
// not brought back.
func (m *E2EClient) reconcileSessions(nc *nodeChan, list []session.Session) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cur := m.linkLocked(nc.nodeID); cur == nil || cur.sess.Load() != nc.sess.Load() {
		return false
	}
	mirror := m.nodeSessions[nc.nodeID]
	if mirror == nil {
		mirror = map[string]session.Session{}
		m.nodeSessions[nc.nodeID] = mirror
	}
	var events []registry.Event
	seen := make(map[string]bool, len(list))
	for _, s := range list {
		s = withOrigin(s, nc.nodeID, nc.label())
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
	// Sent under mu, so a node lost meanwhile is not brought back.
	m.emitSessionEvents(events)
	return true
}

func sameSession(a, b session.Session) bool {
	ja, err1 := json.Marshal(a)
	jb, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(ja, jb)
}

// clearLinkLogsLocked forgets the link messages logLink logged for nodeID,
// so the next one is logged. The caller holds mu.
func (m *E2EClient) clearLinkLogsLocked(nodeID string) {
	if st := m.nodes[nodeID]; st != nil {
		st.logged = nil
		m.pruneLocked(nodeID)
	}
}

// logLink is logChanged for a message about nodeID's links, of kind ("tcp",
// "ssh", "fallback" or "gap"), kept in the node's state.
func (m *E2EClient) logLink(nodeID, kind, msg string) {
	m.mu.Lock()
	st := m.stateLocked(nodeID)
	same := st.logged[kind] == msg
	if st.logged == nil {
		st.logged = map[string]string{}
	}
	st.logged[kind] = msg
	m.mu.Unlock()
	if !same {
		log.Print(msg)
	}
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
