// Package client is the end-to-end encrypted client transport: it discovers nodes
// through a blind gateway and talks to each over its own Noise channel, decrypting
// everything client-side. The gateway only relays opaque frames.
package client

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"log"
	"net"
	"os"
	"slices"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/atomicfile"
	"github.com/MunifTanjim/argus/internal/backoff"
	"github.com/MunifTanjim/argus/internal/e2e"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/selfupgrade"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/trustlog"
	"github.com/MunifTanjim/argus/internal/trustpin"
)

var callTimeout = 30 * time.Second

// maxHeldBytes caps the notifications a link holds: past it they are lost,
// and the link's session with them.
const maxHeldBytes = 8 << 20

// heldNoteOverhead is what each held notification counts besides its params.
const heldNoteOverhead = 64

const upgradeCallTimeout = selfupgrade.Timeout + time.Minute

func callTimeoutFor(method string) time.Duration {
	switch method {
	case api.MethodServerUpgrade:
		return upgradeCallTimeout
	case api.MethodScreenOpen, api.MethodScreenStart:
		return api.ScreenStartTimeout
	}
	return callTimeout
}

// defaultOfflineGrace is how long a disconnected node's sessions stay visible
// (marked Offline) before the client drops them.
const defaultOfflineGrace = 30 * time.Second

// handshakeTimeoutNs is how long an initiator waits for the responder's msg2.
// Stored as nanoseconds in an atomic so SetHandshakeTimeoutForTest is race-free
// when background goroutines read it concurrently.
var handshakeTimeoutNs atomic.Int64

// nodeChan is one established E2E channel to a node.
type nodeChan struct {
	nodeID      string
	desc        atomic.Pointer[api.NodeDescriptor] // the node's roster descriptor; refreshed by roster updates, reopens the node
	identityPub []byte                             // copy of the node's Noise identity public key
	init        *e2e.Initiator                     // consumed by the read loop when msg2 arrives
	ch          atomic.Pointer[api.Channel]        // set after the handshake; read on the read loop
	sendMu      sync.Mutex                         // serializes Seal+SendRawFrame (enc-nonce order)
	hs          chan error                         // handshake outcome, sent once ch is established
	decFails    int                                // consecutive decrypt failures; read-loop only, reset on success
	cbor        atomic.Bool                        // gateway and node both declared cbor; set after node.identify
	late        bool                               // registered after Connect finished; guarded by E2EClient.mu

	out   *api.Peer     // the peer this channel's frames travel on; set before the channel is registered
	via   string        // path name: "gateway", "tcp" or "ssh"
	close func()        // releases the link and removes the channel from the maps; idempotent, takes m.mu
	done  chan struct{} // closed by close, so calls waiting on this link fail at once
	// linkCtx, on a direct link, is cancelled by close after done closes.
	linkCtx context.Context

	// standby channels are opened to replace a node's current link: the
	// handshake does not register them as the node's link; switchLink does.
	standby bool
	// sess is the node session whose notifications this link delivers. A
	// resume moves the old link's session onto the new link.
	sess atomic.Pointer[nodeSession]
	// retired stops a replaced link's notifications; set under its
	// session's lock.
	retired atomic.Bool
	// hold holds the link's notifications: a standby link's until its
	// switch settles (a resumed session drops them, a fresh one delivers
	// them), and a seq gap's until its list replies.
	hold noteHold
	// calls counts the calls awaiting a reply on this link; opens and
	// inputs, those of them that are transcript subscribes or terminal
	// opens, and input calls.
	calls, opens, inputs inflight
	// inputTimedOut is set when an input call on this link timed out.
	inputTimedOut atomic.Bool
	// replaces is the link a standby channel was opened to replace; switchLink
	// installs it only while that link is still the node's.
	replaces *nodeChan
	// released is set when the gateway dropped the relay: close does not
	// release it again.
	released atomic.Bool
	// dead is set, under mu, on a dropped direct link still the node's while
	// the relay is retried: the node has no link.
	dead bool
	// seq numbers the link among every link of the process, for LinkID.
	seq uint64
}

// linkSeq numbers the links, so a replaced link never shares a LinkID with
// the link it replaced.
var linkSeq atomic.Uint64

// newNodeChan returns a link to nodeID whose identity key is pub, with init
// for its Noise handshake (nil without one). A standby link holds its
// notifications until switchLink settles it.
func newNodeChan(nd api.NodeDescriptor, standby bool, pub []byte, init *e2e.Initiator) *nodeChan {
	nc := &nodeChan{seq: linkSeq.Add(1), nodeID: nd.ID, standby: standby, hold: noteHold{on: standby}, identityPub: bytes.Clone(pub), init: init, hs: make(chan error, 1)}
	nc.desc.Store(&nd)
	nc.sess.Store(&nodeSession{})
	return nc
}

// nodeSession is the client's side of a node's link session: its resume
// token and the last notification delivered.
type nodeSession struct {
	mu sync.Mutex
	// token is from identify or the last resume; "" when the node does not
	// resume. Once it is set, every notification carries seq.
	token   string
	lastSeq uint64

	// inputMu is held from numbering an input call until its request is
	// written, so each link carries input in input_seq order. inputSeqs is
	// the last input_seq per target; guarded by inputMu.
	inputMu   sync.Mutex
	inputSeqs map[string]uint64
	// prior, set when a refused resume started this session, holds its
	// input until the input in flight on the old session's link has ended.
	prior atomic.Pointer[priorGate]
}

// noteVerdict is what accept makes of a notification.
type noteVerdict int

const (
	noteDeliver   noteVerdict = iota // the session's next notification
	noteDuplicate                    // already delivered
	noteGap                          // notifications were lost before it
)

// accept classifies n against the session, advancing lastSeq past a
// delivered one or a gap. The caller holds s.mu. Before identify returns a
// token the node numbers notifications without sending the number, so each
// one counts.
func (s *nodeSession) accept(n api.Notification) noteVerdict {
	switch {
	case n.Seq == 0 && s.token != "":
		return noteGap
	case n.Seq == 0:
		s.lastSeq++
		return noteDeliver
	case n.Seq <= s.lastSeq:
		return noteDuplicate
	case n.Seq > s.lastSeq+1:
		s.lastSeq = n.Seq
		return noteGap
	}
	s.lastSeq = n.Seq
	return noteDeliver
}

// resumeState returns the session's token and last delivered seq.
func (s *nodeSession) resumeState() (string, uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.token, s.lastSeq
}

// identifyParams declares what the client accepts on a node link.
var identifyParams = api.IdentifyParams{Capabilities: &api.PeerCapabilities{CBOR: true, Resume: true}}

// identify declares the client's capabilities on nc and returns the node's
// reply. sent, when set, runs once the request is written, with nil, or has
// failed to be, with the error.
func (m *E2EClient) identify(nc *nodeChan, sent func(error)) (api.IdentifyResult, error) {
	var res api.IdentifyResult
	nc.calls.begin()
	err := m.callCounted(nc, api.MethodNodeIdentify, identifyParams, &res, identifyInline(nc), sent)
	return res, err
}

// identifyInline records the resume token in nc's identify reply, on the read
// loop, so notifications after the reply are checked for seq.
func identifyInline(nc *nodeChan) func(pendingReply) {
	return func(r pendingReply) {
		if r.rpcErr != nil {
			return
		}
		var res api.IdentifyResult
		if r.enc.Unmarshal(r.result, &res) != nil || res.ResumeToken == "" {
			return
		}
		s := nc.sess.Load()
		s.mu.Lock()
		s.token = res.ResumeToken
		s.mu.Unlock()
	}
}

// label is the node's roster label.
func (nc *nodeChan) label() string {
	if d := nc.desc.Load(); d != nil {
		return d.Label
	}
	return ""
}

// useRelayLink binds nc to the gateway relay channel chanID. Its close tells the
// gateway to drop the relay (best effort, off the caller's goroutine) and removes
// nc from the client's maps.
func (m *E2EClient) useRelayLink(nc *nodeChan, chanID string) {
	nc.out = m.peer
	nc.via = api.ViaGateway
	nc.done = make(chan struct{})
	var once sync.Once
	nc.close = func() {
		once.Do(func() {
			m.unregister(nc, chanID)
			if nc.released.Load() {
				return
			}
			go func() {
				_ = nc.out.Call(api.MethodRelayClose, api.RelayCloseParams{ChanID: chanID}, nil)
			}()
		})
	}
}

// unregister removes nc from the maps and fails the calls waiting on it.
func (m *E2EClient) unregister(nc *nodeChan, chanID string) {
	m.mu.Lock()
	if m.byChanID[chanID] == nc {
		delete(m.byChanID, chanID)
	}
	if m.linkLocked(nc.nodeID) == nc {
		m.clearLinkLocked(nc.nodeID)
	}
	m.mu.Unlock()
	close(nc.done)
}

// pendingCall waits for one reply. inline, when set, runs on the read loop
// before the reply is handed over, ordered with the channel's other frames.
type pendingCall struct {
	ch     chan pendingReply
	inline func(pendingReply)
}

type pendingReply struct {
	result json.RawMessage
	rpcErr *api.RPCError
	enc    api.Encoding
}

// tipMissThreshold is the number of consecutive unreconciled ticks for the
// same tip required before the equivocation flag is set.
const tipMissThreshold = 2

// tipMissState tracks consecutive unreconciled ticks for a single node's tip.
type tipMissState struct {
	tip    []byte
	misses int
}

// E2EClient talks to nodes over end-to-end encrypted channels relayed by a blind
// gateway.
type E2EClient struct {
	hooks testHooks

	peer      *api.Peer
	ready     chan struct{} // closed at end of NewE2EClientWithGate; synchronises m.peer init
	static    e2e.KeyPair
	plaintext bool // when true, openRelay skips Noise and uses an identity cipher

	gatewayCBOR atomic.Bool // gateway declared cbor in server.info
	gatewayP2P  atomic.Bool // gateway declared p2p in server.info
	connected   bool        // set by Connect once its roster opens finished; guarded by mu; see announceNode

	mu sync.Mutex
	// nodes holds each node's link and the work in progress on it (see
	// nodeState).
	nodes    map[string]*nodeState
	byChanID map[string]*nodeChan
	pending  map[uint64]*pendingCall
	nextReq  uint64
	subs     map[string]string // sub_id  -> node id, of transcript.subscribe
	terms    map[string]string // term_id -> node id, of terminal.open
	// subOpens and termOpens are the transcript.subscribe and terminal.open
	// calls awaiting their reply, by sub_id and term_id.
	subOpens  map[string]*handle
	termOpens map[string]*handle

	// Per-node session mirror, kept so the client can synthesize the events a node
	// that went away can no longer send. nodeSessions maps nodeID -> stamped session
	// id -> the last session seen for it; offlineTimers holds the per-node grace timer.
	nodeSessions  map[string]map[string]session.Session
	offlineTimers map[string]*time.Timer
	reopens       map[string]reopenState // node id -> its last reopen after a relay.closed
	offlineGrace  time.Duration
	opening       map[string]*openAttempt  // node id -> its in-flight open
	registering   map[string]chan struct{} // node id -> closed once its in-flight open registers its channel, or fails

	events chan api.Notification
	drops  api.DropSignal // follows a drop on events with api.MethodEventsDropped
	kick   chan struct{}  // buffered(1); nudges trustSyncLoop from the Peer read loop without blocking it

	gate      *trustpin.Gate      // fail-closed state when unpinned on a locked network
	trust     *trustlog.SyncStore // locked-mode trust-log store; nil when off
	genesis   []byte              // this device's pinned trust root; nil when unpinned
	trustPath string              // locked-mode chain persist path; "" = no persistence
	trustCtx  context.Context     // cancelled on Close, stops the sync ticker
	trustStop context.CancelFunc
	// retainedEntries holds raw entries of every received branch, including those
	// that lost fork-choice. Its hashes form the Known offer on every sync.
	retainedEntries    *trustlog.EntryStore // guarded by mu
	lastDisjointLogged bool                 // guarded by mu
	lastUnplacedLogged int                  // last unplaced count that triggered a warning; 0 means no active warning; guarded by mu

	// Tip cross-check state (guarded by mu).
	// tipMiss tracks consecutive unreconciled ticks per node; cleared on reconcile.
	// everConnected records identity pubs for which a channel was successfully opened at
	// any point; used by checkTipConsistency to distinguish "once connected, now
	// offline" (skip: stale tip) from "never connected" (check: legitimate tip).
	// authTip maps string(identityPub) to the tip each node reported over its
	// authenticated channel, refreshed once per sync tick.
	tipMiss       map[string]*tipMissState
	everConnected map[string]bool   // string(identityPub) → true, never deleted
	equivocation  bool              // set permanently once divergence is detected
	authTip       map[string][]byte // string(identityPub) → tip learned over the authenticated channel

	knownSetTip []byte          // caches known-set key; guarded by mu
	knownSet    map[string]bool // resolved chain entry-hash set for tip checks

	// Direct links (guarded by mu).
	p2p       P2POptions
	p2pLogged map[string]string // last p2p message logged, by key, other than a node's link messages (see logChanged)
	paths     chan NodePath
	// linkFailures is why each node on the relay has no direct link, by node
	// id; failChanges reports each node whose entry changed.
	linkFailures map[string]LinkFailure
	failChanges  chan string
	netWatch     bool // the tailnet watch (watchNet) runs
	// retryInterval is p2pRetryInterval, taken at construction; changed only
	// before SetP2POptions.
	retryInterval time.Duration
}

// nodeState is what the client holds for one node: its link and the work in
// progress on it. Each field is set and cleared at its own points, as noted;
// the entry is removed once every field is empty (pruneLocked). A node's
// session mirror, offline timer, reopen backoff, open in flight and link
// failure are kept apart, in E2EClient: they outlive the node's loss or come
// before its open. Guarded by mu.
type nodeState struct {
	// link is the node's link, nil while it has none. It is set when a link
	// registers or a switch installs one, and cleared when the link closes
	// or the node is lost.
	link *nodeChan
	// desc is the node's last roster descriptor (hasDesc), set once the node
	// has opened and kept until the node is lost, also while it has no link.
	desc    api.NodeDescriptor
	hasDesc bool
	// run is the node's running upgradeLoop.
	run *upgradeRun
	// sw is the node's link switch in progress, which new opens wait for.
	sw *linkSwitch
	// gap is the node's latest seq gap still recovering. loseNodeMatch drops
	// it; a node dropped by the trust log keeps it until it ends.
	gap *nodeGap
	// logged is the last link message logged for the node, by kind (see
	// logLink); cleared when the node is lost or switches links.
	logged map[string]string
}

func (st *nodeState) empty() bool {
	return st.link == nil && !st.hasDesc && st.run == nil && st.sw == nil && st.gap == nil && len(st.logged) == 0
}

// stateLocked returns nodeID's state, adding an empty one when it has none.
// The caller holds mu.
func (m *E2EClient) stateLocked(nodeID string) *nodeState {
	st := m.nodes[nodeID]
	if st == nil {
		st = &nodeState{}
		m.nodes[nodeID] = st
	}
	return st
}

// pruneLocked removes nodeID's state once every field is empty. The caller
// holds mu.
func (m *E2EClient) pruneLocked(nodeID string) {
	if st := m.nodes[nodeID]; st != nil && st.empty() {
		delete(m.nodes, nodeID)
	}
}

// linkLocked returns nodeID's link, nil when it has none. The caller holds
// mu.
func (m *E2EClient) linkLocked(nodeID string) *nodeChan {
	if st := m.nodes[nodeID]; st != nil {
		return st.link
	}
	return nil
}

// clearLinkLocked leaves nodeID without a link. The caller holds mu.
func (m *E2EClient) clearLinkLocked(nodeID string) {
	if st := m.nodes[nodeID]; st != nil {
		st.link = nil
		m.pruneLocked(nodeID)
	}
}

// linksLocked yields each node with a link, and the link. The caller holds
// mu.
func (m *E2EClient) linksLocked() iter.Seq2[string, *nodeChan] {
	return func(yield func(string, *nodeChan) bool) {
		for id, st := range m.nodes {
			if st.link != nil && !yield(id, st.link) {
				return
			}
		}
	}
}

// descLocked returns nodeID's descriptor, if it has opened. The caller holds
// mu.
func (m *E2EClient) descLocked(nodeID string) (api.NodeDescriptor, bool) {
	if st := m.nodes[nodeID]; st != nil && st.hasDesc {
		return st.desc, true
	}
	return api.NodeDescriptor{}, false
}

// runLocked returns nodeID's running upgrade, nil when none. The caller
// holds mu.
func (m *E2EClient) runLocked(nodeID string) *upgradeRun {
	if st := m.nodes[nodeID]; st != nil {
		return st.run
	}
	return nil
}

// switchLocked returns nodeID's link switch in progress, nil when none. The
// caller holds mu.
func (m *E2EClient) switchLocked(nodeID string) *linkSwitch {
	if st := m.nodes[nodeID]; st != nil {
		return st.sw
	}
	return nil
}

// gapLocked returns nodeID's latest seq gap still recovering, nil when none.
// The caller holds mu.
func (m *E2EClient) gapLocked(nodeID string) *nodeGap {
	if st := m.nodes[nodeID]; st != nil {
		return st.gap
	}
	return nil
}

// NewE2EClientWithGate is NewE2EClientWithIdentity plus a caller-owned quarantine
// gate. The reconnecting client shares one gate across reconnects so an unpinned
// client cannot be un-quarantined by a dropped connection.
func NewE2EClientWithGate(conn net.Conn, static e2e.KeyPair, genesisHash []byte, chainPath string, gate *trustpin.Gate) (*E2EClient, error) {
	return newE2EClientWithGate(conn, static, genesisHash, chainPath, gate, false)
}

func newE2EClientWithGate(conn net.Conn, static e2e.KeyPair, genesisHash []byte, chainPath string, gate *trustpin.Gate, plaintext bool) (*E2EClient, error) {
	m := &E2EClient{
		static:        static,
		plaintext:     plaintext,
		gate:          gate,
		ready:         make(chan struct{}),
		nodes:         map[string]*nodeState{},
		byChanID:      map[string]*nodeChan{},
		pending:       map[uint64]*pendingCall{},
		p2pLogged:     map[string]string{},
		paths:         make(chan NodePath, 256),
		linkFailures:  map[string]LinkFailure{},
		failChanges:   make(chan string, 256),
		retryInterval: p2pRetryInterval,
		subs:          map[string]string{},
		subOpens:      map[string]*handle{},
		terms:         map[string]string{},
		termOpens:     map[string]*handle{},
		nodeSessions:  map[string]map[string]session.Session{},
		offlineTimers: map[string]*time.Timer{},
		reopens:       map[string]reopenState{},
		opening:       map[string]*openAttempt{},
		registering:   map[string]chan struct{}{},
		offlineGrace:  defaultOfflineGrace,
		events:        make(chan api.Notification, 256),
		kick:          make(chan struct{}, 1),
		tipMiss:       map[string]*tipMissState{},
		everConnected: map[string]bool{},
		authTip:       map[string][]byte{},
	}
	if genesisHash != nil {
		m.trust = trustlog.NewSyncStore(genesisHash)
		m.genesis = append([]byte(nil), genesisHash...)
		m.trustPath = chainPath
		// Seed from a persisted chain so a reconnect resumes from the last verified
		// tip (genesis-pinned Ingest rejects a rolled-back/tampered file).
		if chainPath != "" {
			if b, err := os.ReadFile(chainPath); err == nil && len(b) > 0 {
				_, _ = m.trust.Ingest(b)
			}
		}
	}
	// Keepalive: without it a half-open gateway link (NAT timeout, a phone changing
	// networks) never fires Done, so the supervisor never reconnects and every
	// gateway-native Call blocks forever.
	//
	// api.NewPeer starts its read loop before returning; a node.event arriving on
	// the connection can call onPeerNotify → adoptNode → openRelay before the
	// assignment below completes. close(m.ready) establishes the happens-before
	// that openRelay waits on, so it always reads a fully-set m.peer.
	m.peer = api.NewPeer(conn, api.PeerOptions{
		OnRelayFrame:              m.onRelayFrame,
		OnNotify:                  m.onPeerNotify,
		KeepaliveInterval:         api.DefaultKeepaliveInterval,
		KeepaliveTimeout:          api.DefaultKeepaliveTimeout,
		KeepaliveFailureThreshold: api.DefaultKeepaliveFailures,
	})
	m.trustCtx, m.trustStop = context.WithCancel(context.Background())
	close(m.ready)
	return m, nil
}

// NewE2EClientWithIdentity wraps a gateway connection with a caller-provided static
// identity (persisted, for locked mode) and optional pinned genesis. chainPath, if
// non-empty, seeds the trust store from disk on construction and persists it on each
// advance (genesis-pinned Ingest rejects a rolled-back or tampered file).
func NewE2EClientWithIdentity(conn net.Conn, static e2e.KeyPair, genesisHash []byte, chainPath string) (*E2EClient, error) {
	return NewE2EClientWithGate(conn, static, genesisHash, chainPath, &trustpin.Gate{})
}

// Quarantined reports whether this client saw a trust log it has no pin to
// verify, in which case it opens no node channels until `argus lock pin` runs.
func (m *E2EClient) Quarantined() bool { return m.gate.Tripped() }

// newEphemeralE2EClient is the shared base for NewE2EClient and NewE2EClientPlain.
// It generates a throwaway static key and sets the plaintext flag before the peer
// read loop starts, so openRelay always sees a consistent plaintext value.
func newEphemeralE2EClient(conn net.Conn, plaintext bool) (*E2EClient, error) {
	static, err := e2e.GenerateKeyPair()
	if err != nil {
		return nil, err
	}
	return newE2EClientWithGate(conn, static, nil, "", &trustpin.Gate{}, plaintext)
}

// NewE2EClient wraps a gateway connection, wiring the relay-frame demux. Generates
// an ephemeral client Noise static key.
func NewE2EClient(conn net.Conn) (*E2EClient, error) {
	return newEphemeralE2EClient(conn, false)
}

// NewE2EClientPlain wraps a gateway connection for plaintext relay (no Noise
// encryption). The ephemeral static key generated internally is unused.
func NewE2EClientPlain(conn net.Conn) (*E2EClient, error) {
	return newEphemeralE2EClient(conn, true)
}

// NewE2EClientWithGenesis is NewE2EClient plus a pinned trust-log genesis hash, so
// the client syncs and verifies the network's trust-log chain. Pass nil hash to
// disable trust-log sync (equivalent to NewE2EClient).
func NewE2EClientWithGenesis(conn net.Conn, genesisHash []byte) (*E2EClient, error) {
	static, err := e2e.GenerateKeyPair()
	if err != nil {
		return nil, err
	}
	return NewE2EClientWithIdentity(conn, static, genesisHash, "")
}

// Done is closed when the underlying gateway connection drops.
func (m *E2EClient) Done() <-chan struct{} { return m.peer.Done() }

// Events is the aggregated node-notification stream.
func (m *E2EClient) Events() <-chan api.Notification { return m.events }

// sessionEndTimeout bounds how long Close waits for nodes to end the
// client's sessions.
var sessionEndTimeout = time.Second

// Close ends the client's sessions on its node links, best effort, and tears
// down the gateway connection.
func (m *E2EClient) Close() error {
	if m.trustStop != nil {
		m.trustStop()
	}
	chans := m.allChans()
	m.endSessions(chans)
	m.mu.Lock()
	for id, t := range m.offlineTimers {
		t.Stop()
		delete(m.offlineTimers, id)
	}
	m.mu.Unlock()
	for _, nc := range chans {
		nc.close()
	}
	return m.peer.Close()
}

// endSessions sends channel.end on every link in chans, so the nodes tear
// down terminals and subscriptions now rather than after the grace period.
// It waits at most sessionEndTimeout in all.
func (m *E2EClient) endSessions(chans []*nodeChan) {
	var wg sync.WaitGroup
	for _, nc := range chans {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = m.callChan(nc, api.MethodChannelEnd, nil, nil, nil)
		}()
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(sessionEndTimeout):
	}
}

// allChans returns every registered node link.
func (m *E2EClient) allChans() []*nodeChan {
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := map[*nodeChan]bool{}
	var chans []*nodeChan
	for _, nc := range m.linksLocked() {
		if !seen[nc] {
			seen[nc] = true
			chans = append(chans, nc)
		}
	}
	for _, nc := range m.byChanID {
		if !seen[nc] {
			seen[nc] = true
			chans = append(chans, nc)
		}
	}
	return chans
}

// Connect discovers nodes and opens an E2E channel to each authorized node. In
// locked mode it pulls the trust log first and silently skips nodes whose identity
// is not authorized (fail-closed: an empty store opens nothing).
func (m *E2EClient) Connect() error {
	var roster api.NodesListResult
	if err := m.peer.Call(api.MethodNodesList, nil, &roster); err != nil {
		return fmt.Errorf("client: nodes.list: %w", err)
	}
	var info api.ServerInfo
	if err := m.peer.Call(api.MethodServerInfo, nil, &info); err == nil {
		m.gatewayCBOR.Store(info.Capabilities != nil && info.Capabilities.CBOR)
		m.gatewayP2P.Store(info.Capabilities != nil && info.Capabilities.P2P)
	}
	// Locked mode: pull the trust log before deciding which nodes to open. The store
	// is already disk-seeded (last verified HEAD), so enforcement is correct even if
	// this pull fails.
	if m.trust != nil {
		m.syncTrustLog()
	} else {
		m.detectUnpinnedChain()
	}
	m.openNodes(roster.Nodes)
	m.mu.Lock()
	m.connected = true
	m.mu.Unlock()
	if m.trust != nil {
		go m.trustSyncLoop()
	} else {
		go m.unpinnedWatchLoop()
	}
	return nil
}

// NodeIneligible is why the client opens no channel to nd, the roster entry
// of a node, or "" when it opens one. openIfEligible skips nd for the same
// reasons.
func (m *E2EClient) NodeIneligible(nd api.NodeDescriptor) string {
	if m.gate.Tripped() {
		return "this device is not pinned to the network's trust log: run argus lock pin"
	}
	if !nd.Online {
		return "the node is offline" // within grace: no live relay peer, relay.open would fail
	}
	if nd.IdentityPubKey == "" {
		if !m.plaintext {
			return "the node has no identity key" // cannot open an E2E channel to it
		}
		return ""
	}
	pub, err := base64.StdEncoding.DecodeString(nd.IdentityPubKey)
	if err != nil {
		return "the node's identity key is invalid" // fail-closed
	}
	if m.trust != nil && !m.trust.Disabled() && !m.trust.DeviceAuthorized(pub) {
		return "the node is not authorized in the trust log" // silent exclusion (fail-closed)
	}
	if m.selfUnauthorized() && !nd.LockDisabled {
		return "this device is not authorized in the trust log" // the node would drop our handshake
	}
	return ""
}

// openIfEligible opens a channel to nd unless it is offline, keyless, or (in
// locked mode) unauthorized — the silent-skip cases are not errors. Returns the
// open error otherwise.
func (m *E2EClient) openIfEligible(nd api.NodeDescriptor) error {
	if m.NodeIneligible(nd) != "" {
		return nil
	}
	// plaintext without a key: pub stays nil and is ignored by openRelay.
	var pub []byte
	if nd.IdentityPubKey != "" {
		pub, _ = base64.StdEncoding.DecodeString(nd.IdentityPubKey)
	}
	// A node's link is registered only once its handshake finishes, so the
	// in-flight map is what keeps a roster event landing mid-handshake from opening
	// a second channel — which would replay the node's whole snapshot. A second
	// caller waits for the winner instead of skipping, so Connect never returns
	// before the channel an adopting goroutine is already opening exists. If the
	// winner failed (its uplink was replaced mid-handshake), the waiter opens anew.
	m.mu.Lock()
	for {
		if m.linkLocked(nd.ID) != nil {
			m.mu.Unlock()
			m.refreshDesc(nd)
			return nil
		}
		inflight, ok := m.opening[nd.ID]
		if !ok {
			break
		}
		m.mu.Unlock()
		<-inflight.done
		m.mu.Lock()
	}
	attempt := &openAttempt{done: make(chan struct{}), abort: make(chan struct{})}
	m.opening[nd.ID] = attempt
	registered := make(chan struct{})
	m.registering[nd.ID] = registered
	m.mu.Unlock()
	opened := false
	// The upgrade starts once identify has recorded the relay's resume token,
	// and in the same critical section that ends the open: SetP2POptions skips
	// nodes still opening, so one of the two starts it.
	defer func() {
		m.mu.Lock()
		delete(m.opening, nd.ID)
		if opened {
			m.startUpgradeLocked(nd)
		}
		m.mu.Unlock()
		close(attempt.done)
	}()
	// Calls waiting for the node go out once identify is written, so it is
	// the channel's first frame; they do not wait for its reply.
	release := sync.OnceFunc(func() {
		m.mu.Lock()
		delete(m.registering, nd.ID)
		m.mu.Unlock()
		close(registered)
	})
	defer release()
	relay, err := m.openRelay(nd, pub, false, attempt.abort)
	if err != nil {
		return err
	}
	opened = true
	callHook(m.hooks.afterOpenRelay, nd.ID)
	// Paths are sent under mu, so each is ordered with its link change.
	m.mu.Lock()
	current := m.linkLocked(nd.ID) == relay
	if current {
		m.sendPath(NodePath{NodeID: nd.ID, Via: relay.via})
	}
	announce := current && relay.late
	m.mu.Unlock()
	callHook(m.hooks.beforeOpenIdentify, nd.ID)
	if res, err := m.identify(relay, func(error) { release() }); err != nil {
		log.Printf("client: node %s identify failed: %v", nd.ID, err)
	} else {
		m.noteIdentify(relay, res)
	}
	if announce {
		m.announceNode(nd)
	}
	return nil
}

// noteIdentify records nc's identify reply: whether nc carries CBOR, which on
// a relay needs the gateway's declaration too, and, in an E2EE fleet, the tip
// the node reported over its authenticated channel.
func (m *E2EClient) noteIdentify(nc *nodeChan, res api.IdentifyResult) {
	cbor := res.Capabilities.CBOR
	if nc.via == api.ViaGateway {
		cbor = cbor && m.gatewayCBOR.Load()
	}
	nc.cbor.Store(cbor)
	if m.plaintext {
		return
	}
	m.mu.Lock()
	m.authTip[string(nc.identityPub)] = res.Tip
	m.mu.Unlock()
}

// openAttempt is an in-flight open of a node channel. done closes when it
// finishes. abort closes, under m.mu, when the node goes offline, so a handshake
// bound to a dead uplink fails now instead of at the handshake timeout.
type openAttempt struct {
	done  chan struct{}
	abort chan struct{}
}

// openRelay runs relay.open then either establishes a plaintext identity channel
// (when m.plaintext is set) or performs the Noise IK initiator handshake.
// pub is the decoded identity public key, already checked by Connect. A
// standby channel is left for switchLink to register as the node's link. A
// close of abort (nil for none) fails the handshake.
func (m *E2EClient) openRelay(nd api.NodeDescriptor, pub []byte, standby bool, abort <-chan struct{}) (_ *nodeChan, err error) {
	// Wait for NewE2EClientWithGate to finish: api.NewPeer starts its read loop
	// before returning, so a node.event can spawn this goroutine via onPeerNotify
	// → adoptNode before m.peer is assigned. The channel close is the
	// happens-before guarantee.
	<-m.ready
	var res api.RelayOpenResult
	if err := m.peer.Call(api.MethodRelayOpen, api.RelayOpenParams{NodeID: nd.ID}, &res); err != nil {
		return nil, err
	}
	if m.plaintext {
		nc := newNodeChan(nd, standby, nil, nil)
		m.useRelayLink(nc, res.ChanID)
		nc.ch.Store(api.NewPlainChannel(res.ChanID))
		m.mu.Lock()
		if !standby {
			nc.late = m.connected
			m.stateLocked(nd.ID).link = nc
		}
		m.byChanID[res.ChanID] = nc
		m.mu.Unlock()
		nc.hs <- nil
		return nc, nil
	}
	init, msg1, err := e2e.NewInitiator(m.static, pub, api.ChannelPrologue(nd.ID, res.ChanID))
	if err != nil {
		return nil, err
	}
	nc := newNodeChan(nd, standby, pub, init)
	m.useRelayLink(nc, res.ChanID)
	m.mu.Lock()
	m.byChanID[res.ChanID] = nc
	m.mu.Unlock()
	// The channel is registered; any failure from here releases it and its relay.
	defer func() {
		if err != nil {
			nc.close()
		}
	}()

	if err := m.handshake(nc, res.ChanID, msg1, abort); err != nil {
		return nil, err
	}
	return nc, nil
}

var errHandshakeTimeout = errors.New("handshake timeout")

// errCallTimeout fails a call whose reply did not come in time.
var errCallTimeout = errors.New("client: call timeout")

// handshake sends msg1 on nc's link and waits for the read loop to finish it.
// A close of abort (nil for none) fails it.
func (m *E2EClient) handshake(nc *nodeChan, chanID string, msg1 []byte, abort <-chan struct{}) error {
	frame, err := api.MarshalHandshakeFrame(chanID, msg1)
	if err != nil {
		return err
	}
	if err := nc.out.SendRawFrame(api.EncodingJSON, frame); err != nil {
		return err
	}
	select {
	case err := <-nc.hs:
		return err
	case <-nc.out.Done():
		return fmt.Errorf("connection closed during handshake")
	case <-nc.done:
		return fmt.Errorf("channel closed during handshake")
	case <-abort:
		return m.abandonHandshake(nc, chanID, fmt.Errorf("node went offline during handshake"))
	case <-time.After(time.Duration(handshakeTimeoutNs.Load())):
		return m.abandonHandshake(nc, chanID, errHandshakeTimeout)
	}
}

// abandonHandshake forgets a channel whose handshake did not finish in time, so
// a late msg2 cannot register it over a newer channel. The opener's deferred
// close then releases its link. A handshake that finished first wins.
func (m *E2EClient) abandonHandshake(nc *nodeChan, chanID string, err error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.linkLocked(nc.nodeID) == nc {
		return nil
	}
	delete(m.byChanID, chanID)
	return err
}

// finishHandshake completes the Noise initiator for nc from an inbound msg2 frame
// and establishes its channel. Runs on the Peer read loop.
func (m *E2EClient) finishHandshake(nc *nodeChan, f api.RelayFrame) error {
	msg2, err := api.HandshakeFromFrame(f)
	if err != nil {
		return err
	}
	sess, err := nc.init.Finish(msg2)
	if err != nil {
		return err
	}
	nc.ch.Store(api.NewChannel(f.Route.ChanID, sess))
	return nil
}

// decryptWedgeWarnAfter is the run of consecutive decrypt failures that signals a
// likely wedged channel (dec-nonce desync). Injected garbage cannot reach it — a
// failed decrypt is dropped without advancing the nonce, so real frames still
// decrypt and reset the count; only a genuine mid-stream frame loss sustains it.
const decryptWedgeWarnAfter = 8

// wedgeWarn reports true only on the tick the counter first hits the threshold, so a sustained wedge logs once.
func wedgeWarn(n *int) bool {
	*n++
	return *n == decryptWedgeWarnAfter
}

// onRelayFrame demuxes inbound relay frames on the Peer read loop. It Opens every
// sealed frame inline in arrival order (shared dec-nonce) and never blocks.
func (m *E2EClient) onRelayFrame(src *api.Peer, f api.RelayFrame) {
	m.mu.Lock()
	nc := m.byChanID[f.Route.ChanID]
	m.mu.Unlock()
	if nc == nil || src != nc.out {
		return
	}
	if f.Method == api.MethodE2EHandshake {
		// Finish inline: a node that pushes state the instant its channel is up
		// (registry snapshot) sends the next frame right behind msg2, and a frame
		// arriving before ch is stored would be dropped — losing that state and
		// desyncing the shared dec-nonce for everything after it.
		err := m.finishHandshake(nc, f)
		if err == nil && !nc.standby {
			// Register the node's link here, before signalling nc.hs. The read loop
			// is single-threaded, so the link is set before the next frame (the
			// node's session snapshot) can be processed — ensuring any consumer that
			// reacts to the resulting session.event already sees the node's link.
			m.mu.Lock()
			tripped := m.gate.Tripped()
			if !tripped {
				nc.late = m.connected
				m.stateLocked(nc.nodeID).link = nc
				m.everConnected[string(nc.identityPub)] = true
			}
			m.mu.Unlock()
			if tripped {
				nc.close()
			}
		}
		select {
		case nc.hs <- err:
		default:
		}
		return
	}
	ch := nc.ch.Load()
	if ch == nil {
		return // frame before the handshake completed
	}
	switch {
	case f.ID != nil && f.Method == "":
		result, rpcErr, err := ch.OpenResponse(f)
		if err != nil {
			// decrypt failure (tamper/desync): drop. A sustained run means the
			// channel is likely wedged; it re-handshakes on the next reconnect.
			if wedgeWarn(&nc.decFails) {
				log.Printf("client: warn: node %s channel: %d consecutive decrypt failures, likely wedged (nonce desync)", nc.nodeID, nc.decFails)
			}
			return
		}
		nc.decFails = 0
		var id uint64
		if err := json.Unmarshal(*f.ID, &id); err != nil {
			return
		}
		m.mu.Lock()
		waiter := m.pending[id]
		delete(m.pending, id)
		m.mu.Unlock()
		if waiter != nil {
			reply := pendingReply{result: result, rpcErr: rpcErr, enc: f.Enc}
			if waiter.inline != nil {
				waiter.inline(reply)
			}
			waiter.ch <- reply
		}
	case f.Method != "" && f.ID == nil:
		params, err := ch.OpenParams(f)
		if err != nil {
			if wedgeWarn(&nc.decFails) {
				log.Printf("client: warn: node %s channel: %d consecutive decrypt failures, likely wedged (nonce desync)", nc.nodeID, nc.decFails)
			}
			return
		}
		nc.decFails = 0
		// Decrypted to keep the nonce in step even when not this link's to deliver.
		m.deliverNote(nc, api.Notification{Method: f.Method, Params: params, Enc: f.Enc, Seq: f.Route.Seq})
	}
}

// noteHold holds a link's notifications while a switch or a seq gap decides
// their fate. Each hold a gap begins has a new generation, so a hold ends
// only for its latest gap.
type noteHold struct {
	mu   sync.Mutex
	on   bool
	held []api.Notification
	// bytes counts held's params plus heldNoteOverhead for each note;
	// overflowed is set once it passed the limit, and the hold drops
	// everything after. It stays set, past the hold's end, until
	// takeOverflow takes it or settle cancels it.
	bytes      int
	overflowed bool
	gen        uint64
}

// add holds n if the hold is on, and reports whether it did and whether n
// overflowed it past limit() bytes.
func (h *noteHold) add(n api.Notification, limit func() int) (held, overflowed bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.on {
		return false, false
	}
	if h.overflowed {
		return true, false
	}
	h.held = append(h.held, n)
	h.bytes += len(n.Params) + heldNoteOverhead
	if h.bytes > limit() {
		h.overflowed = true
		h.held, h.bytes = nil, 0
		return true, true
	}
	return true, false
}

// begin starts a hold for a gap, and returns its generation.
func (h *noteHold) begin() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.on = true
	h.gen++
	return h.gen
}

// settle cancels an overflow at a switch's settle, drops what was held when
// drop is set, and returns the hold's generation.
func (h *noteHold) settle(drop bool) uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	if drop {
		h.held, h.bytes = nil, 0
	}
	h.overflowed = false
	return h.gen
}

// takeOverflow clears the overflow and reports whether it was set; with,
// when set, runs under the same lock.
func (h *noteHold) takeOverflow(with func()) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	overflowed := h.overflowed
	h.overflowed = false
	if with != nil {
		with()
	}
	return overflowed
}

// end ends the hold of generation gen, if it is still on: emit, when set,
// gets each held notification in order, and later ones go through.
func (h *noteHold) end(gen uint64, emit func(api.Notification)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.on || h.gen != gen {
		return
	}
	if emit != nil {
		for _, n := range h.held {
			emit(n)
		}
	}
	h.on, h.held, h.bytes = false, nil, 0
}

// deliverNote hands a node notification arriving on nc to the event stream
// when it is the next of nc's session; a standby link holds it instead. A
// retired link delivers nothing. It runs on nc's read loop and never blocks.
func (m *E2EClient) deliverNote(nc *nodeChan, n api.Notification) {
	s := nc.sess.Load()
	// Held across the emit: two links of one session deliver in seq order.
	s.mu.Lock()
	defer s.mu.Unlock()
	if nc.retired.Load() {
		return
	}
	if n.Seq == 0 && api.IsLinkScoped(n.Method) {
		// Unnumbered and out of the resume buffer: no part of the session,
		// so never held, and only the node's link delivers them.
		m.mu.Lock()
		current := m.linkLocked(nc.nodeID) == nc
		m.mu.Unlock()
		if current {
			m.emitNote(nc, n)
		}
		return
	}
	switch s.accept(n) {
	case noteDuplicate:
		return
	case noteGap:
		m.sessionGap(nc)
		return
	}
	if held, overflowed := nc.hold.add(n, m.heldLimit); overflowed {
		go m.holdOverflowed(nc)
	} else if !held {
		m.emitNote(nc, n)
	}
}

// holdOverflowed handles a link that held more notifications than it may:
// what it dropped is lost, and the link's session with it. The node's link
// is lost and the node opened again; a standby link is dropped, and its
// switch with it.
func (m *E2EClient) holdOverflowed(nc *nodeChan) {
	if hook := m.hooks.beforeHoldOverflowed; hook != nil {
		hook()
	}
	// Decided under both locks, so a switch settling meanwhile is seen
	// whole: a settle that cancelled the overflow leaves nothing to do, and
	// a resumed session's link is the one it installed. A hold that ended
	// meanwhile leaves the overflow set: what it dropped is lost all the
	// same.
	var sess *nodeSession
	var shared bool
	overflowed := nc.hold.takeOverflow(func() {
		m.mu.Lock()
		sess = nc.sess.Load()
		cur := m.linkLocked(nc.nodeID)
		shared = cur != nil && cur.sess.Load() == sess
		m.mu.Unlock()
	})
	if !overflowed {
		return
	}
	if !shared {
		log.Printf("client: node %s: too many notifications held on a link no longer carrying the node's session; dropping it", nc.nodeID)
		nc.close()
		return
	}
	if hook := m.hooks.beforeOverflowLoss; hook != nil {
		hook()
	}
	log.Printf("client: node %s: too many notifications held; reopening the node", nc.nodeID)
	// Lost by session: a resume since moved it to the node's link then.
	m.reopenNode(nc.nodeID, func(link *nodeChan) bool { return link != nil && link.sess.Load() == sess })
}

// sessionGap handles a notification past a gap in nc's session: the
// notifications lost may have changed anything, so the node's handles are
// lost and its sessions listed again, as when a resume is refused. The node
// still holds the handles, so they are ended on nc. The caller holds s.mu,
// on nc's read loop.
func (m *E2EClient) sessionGap(nc *nodeChan) {
	m.logLink(nc.nodeID, "gap", fmt.Sprintf("client: node %s: notifications lost; dropping the node's handles", nc.nodeID))
	var events []registry.Event
	var subs, terms []string
	var inFlight []*handle
	var g *nodeGap
	m.mu.Lock()
	current := m.linkLocked(nc.nodeID) == nc
	if current {
		subs, terms = m.nodeHandlesLocked(nc.nodeID)
		inFlight = m.inFlightLocked(nc.nodeID)
		m.dropHandlesLocked(nc.nodeID)
		events = m.markOfflineLocked(nc.nodeID)
		g = &nodeGap{prev: m.gapLocked(nc.nodeID), freed: make(chan struct{}), done: make(chan struct{})}
		if g.prev != nil {
			g.holders = slices.Clone(g.prev.holders)
		}
		m.stateLocked(nc.nodeID).gap = g
	}
	m.mu.Unlock()
	if !current {
		return
	}
	// The list brings the sessions back, and a resubscribe under a freed id
	// with them: every free goes first, the ones opens in flight send when
	// they reply too. Until the list replies nc holds its notifications, as
	// a session event would bring a session back as well.
	gen := nc.hold.begin()
	m.mu.Lock()
	g.hold(nc, gen)
	m.mu.Unlock()
	m.emitSessionEvents(events)
	go m.recoverGap(nc, g, subs, terms, inFlight)
}

// nodeGap is a seq gap's recovery: its handles' frees, then a list of the
// node's sessions, with the node's notifications held meanwhile. A later
// gap takes over the holds of one still recovering.
type nodeGap struct {
	// prev is the gap it took over: nil when none was recovering, or once
	// its frees have replied. Only recoverGap reads it.
	prev *nodeGap
	// holders are the links holding for it, in seq order: the link the gap
	// came on, and the one a switch resumed its session on. Guarded by mu.
	holders []gapHolder
	freed   chan struct{} // closed once its frees and prev's have replied
	done    chan struct{} // closed once it is over
}

// gapHolder is a link holding for a gap, and the hold's generation.
type gapHolder struct {
	nc  *nodeChan
	gen uint64
}

// hold adds nc's hold gen to g's holders. The caller holds mu.
func (g *nodeGap) hold(nc *nodeChan, gen uint64) {
	g.holders = slices.DeleteFunc(g.holders, func(h gapHolder) bool { return h.nc == nc })
	g.holders = append(g.holders, gapHolder{nc, gen})
}

// recoverGap ends the handles g dropped on nc, the link the gap came on, and
// once they and every earlier gap's have been freed lists the node's
// sessions, when g is still the node's latest gap. The list goes on the
// node's link by then: nc, or the link a switch resumed nc's session on. A
// node lost or opened afresh meanwhile is not listed.
func (m *E2EClient) recoverGap(nc *nodeChan, g *nodeGap, subs, terms []string, inFlight []*handle) {
	defer close(g.done)
	m.freeHandles(nc, subs, terms)
	for _, h := range inFlight {
		<-h.settled
	}
	if g.prev != nil {
		<-g.prev.freed
		g.prev = nil
	}
	close(g.freed)
	nodeID := nc.nodeID
	m.mu.Lock()
	// A switch in progress may still move the session: the list goes on the
	// link it settles on.
	if m.waitSwitchLocked(nodeID) != nil {
		m.mu.Unlock()
		return
	}
	cur := m.linkLocked(nodeID)
	latest := m.gapLocked(nodeID) == g
	shared := cur != nil && slices.ContainsFunc(g.holders, func(h gapHolder) bool { return h.nc.sess.Load() == cur.sess.Load() })
	m.mu.Unlock()
	if !latest {
		return
	}
	if !shared {
		m.endGap(nodeID, g, false)
		return
	}
	m.listSessions(cur, func(list []session.Session, ok bool) {
		m.mu.Lock()
		latest := m.gapLocked(nodeID) == g
		m.mu.Unlock()
		if !latest {
			return
		}
		m.endGap(nodeID, g, ok && m.reconcileSessions(cur, list))
	})
}

// listSessions calls sessions.list on nc and passes the node's sessions to
// done once, with ok false when the call or its reply failed. A reply runs
// done on nc's read loop; a call that got none runs it on the caller's
// goroutine, after the failure is logged.
func (m *E2EClient) listSessions(nc *nodeChan, done func(list []session.Session, ok bool)) {
	inline := func(r pendingReply) {
		var list []session.Session
		ok := r.rpcErr == nil
		if ok && len(r.result) > 0 {
			ok = r.enc.Unmarshal(r.result, &list) == nil
		}
		done(list, ok)
	}
	// An error reply already ran inline.
	var rpcErr *api.RPCError
	if err := m.callChan(nc, api.MethodSessionsList, nil, nil, inline); err != nil && !errors.As(err, &rpcErr) {
		log.Printf("client: node %s: sessions.list to reconcile failed: %v", nc.nodeID, err)
		done(nil, false)
	}
}

// endGap ends g's holds when g is still nodeID's latest gap. A link carrying
// the session of the node's link delivers what it held, without the session
// events a list covered when listed; any other link drops it.
func (m *E2EClient) endGap(nodeID string, g *nodeGap, listed bool) {
	m.mu.Lock()
	if m.gapLocked(nodeID) != g {
		m.mu.Unlock()
		return
	}
	m.clearGapLocked(nodeID)
	holders := g.holders
	var sess *nodeSession
	if cur := m.linkLocked(nodeID); cur != nil {
		sess = cur.sess.Load()
	}
	m.mu.Unlock()
	for _, h := range holders {
		if h.nc.sess.Load() == sess {
			m.releaseHeld(h.nc, h.gen, listed)
		} else {
			h.nc.hold.end(h.gen, nil)
		}
	}
	m.emitListsStale(nodeID)
}

// emitListsStale tells the consumer that nodeID's notifications were lost:
// the session list is reconciled, but the project, terminal and message
// changes among them are not, so lists are to be loaded again. It goes after
// what the lost notifications' recovery delivered. A node without a link gets
// none: its loss already told the consumer. Mirrors the app's
// _surfaceListsStale.
func (m *E2EClient) emitListsStale(nodeID string) {
	m.mu.Lock()
	linked := m.linkLocked(nodeID) != nil
	m.mu.Unlock()
	if !linked {
		return
	}
	params, _ := json.Marshal(api.EventsDropped{State: true})
	m.emit(api.Notification{Method: api.MethodEventsDropped, Params: params})
}

// waitGapsLocked waits until nodeID has no seq gap recovering, or the
// client closes. It is called and returns with mu held.
func (m *E2EClient) waitGapsLocked(nodeID string) error {
	for {
		g := m.gapLocked(nodeID)
		if g == nil {
			return nil
		}
		m.mu.Unlock()
		select {
		case <-g.done:
		case <-m.trustCtx.Done():
			m.mu.Lock()
			return errors.New("client closed")
		}
		m.mu.Lock()
	}
}

// emitNote stamps a node notification from nc and hands it to the event
// stream. It never blocks.
func (m *E2EClient) emitNote(nc *nodeChan, n api.Notification) {
	params := n.Params
	if n.Enc == api.EncodingCBOR {
		// CBOR methods need no stamping; anything else is transcoded so it
		// gets stamped like JSON.
		if api.CBORMethods[n.Method] {
			m.emit(api.Notification{Method: n.Method, Params: params, Enc: api.EncodingCBOR})
			return
		}
		var err error
		if params, err = api.CBORToJSON(params); err != nil {
			return
		}
	}
	switch n.Method {
	case api.MethodSessionEvent:
		// Tracked and sent under mu, so a node lost meanwhile is not
		// brought back: only a link carrying the node link's session may.
		params = stampEvent(params, nc.nodeID, nc.label())
		var ev registry.Event
		tracked := json.Unmarshal(params, &ev) == nil && ev.Session.ID != ""
		m.mu.Lock()
		defer m.mu.Unlock()
		if cur := m.linkLocked(nc.nodeID); cur == nil || cur.sess.Load() != nc.sess.Load() {
			return
		}
		if tracked {
			m.trackSessionEventLocked(nc.nodeID, ev)
		}
	case api.MethodTasksChanged:
		params = stampTasksChanged(params, nc.nodeID)
	case api.MethodTerminalChanged:
		params, _ = json.Marshal(api.TerminalChanged{NodeID: nc.nodeID})
	case api.MethodTerminalExited:
		if p, err := api.Decode[api.TerminalExited](params); err == nil {
			m.mu.Lock()
			delete(m.terms, p.TermID)
			m.mu.Unlock()
		}
	}
	m.emit(api.Notification{Method: n.Method, Params: params})
}

func (m *E2EClient) forget(id uint64) {
	m.mu.Lock()
	delete(m.pending, id)
	m.mu.Unlock()
}

// Call routes a client RPC over the E2E channels: fanout+stamp for lists,
// composite-split for session-addressed, node_id routing for node-addressed,
// handle routing for terminal calls, per-node fanout for push.* except push.vapidKey,
// and passthrough for gateway-native methods (server.info/nodes.list/push.vapidKey/clients.*).
func (m *E2EClient) Call(method string, params, out any) error {
	if terminalHandleAddressed[method] {
		return m.callTermHandle(method, params, out, nil)
	}
	if p, ok := params.(api.FileUploadParams); ok && method == api.MethodFileUpload {
		nodeID, localID, ok := session.SplitCompositeID(p.SessionID)
		if !ok {
			return &api.RPCError{Code: api.CodeInvalidRequest, Message: "session id is not gateway-qualified: " + p.SessionID}
		}
		p.SessionID = localID
		return m.callNode(nodeID, method, p, out)
	}
	raw, err := toRaw(params)
	if err != nil {
		return err
	}
	switch {
	case method == api.MethodSessionsList || method == api.MethodSessionsRefresh:
		return m.fanoutSessions(method, raw, out)
	case method == api.MethodSessionsHistoryProjects:
		return m.fanoutHistoryProjects(raw, out)
	case method == api.MethodProjectList:
		return m.fanoutProjects(raw, out)
	case method == api.MethodTerminalList:
		return m.fanoutTerminals(raw, out)
	case terminalAddressed[method], method == api.MethodTerminalOpen && hasTerminalID(raw):
		return m.routeByTerminal(method, raw, out)
	case sessionAddressed[method]:
		return m.routeBySession(method, raw, out)
	case workspaceAddressed[method]:
		return m.routeByWorkspace(method, raw, out)
	case projectAddressed[method]:
		return m.routeByProject(method, raw, out)
	case nodeAddressed[method]:
		return m.routeByNode(method, raw, out)
	case serverAddressed[method]:
		if id, _ := nodeIDFromParams(raw); id != "" {
			return m.routeByNode(method, raw, out)
		}
		return m.peer.Call(method, raw, out)
	case method == api.MethodTranscriptUnsubscribe:
		id, _ := subIDFromParams(raw)
		return m.unsubscribe(id, raw, out)
	case pushFanoutMethods[method]:
		return m.fanoutPush(method, raw, out)
	default: // gateway-native: server.info, nodes.list, ping, push.vapidKey, clients.*
		return m.peer.Call(method, raw, out)
	}
}

// CallAsync sends a terminal handle call (terminal.input, terminal.resize,
// terminal.close) and returns once the request is written, before the reply.
// Calls that one goroutine makes reach the node in the order made. It returns
// an error when the call fails before its request is written, as for an
// unknown handle, a missing link, or a failed write, and nil once it is
// written. The reply is waited for in the background and dropped.
func (m *E2EClient) CallAsync(method string, params any) error {
	if !terminalHandleAddressed[method] {
		return fmt.Errorf("client: %s is not a terminal handle call", method)
	}
	written := make(chan struct{})
	res := make(chan error, 1)
	go func() {
		res <- m.callTermHandle(method, params, nil, func(err error) {
			if err == nil {
				close(written)
			}
		})
	}()
	select {
	case <-written:
		return nil
	case err := <-res:
		// A written request closes written before the call returns.
		select {
		case <-written:
			return nil
		default:
			return err
		}
	}
}

// callTermHandle routes a terminal handle call to the node its term_id was
// opened on. sent, when set, runs once the request is written, with nil, or
// has failed to be, with the error.
func (m *E2EClient) callTermHandle(method string, params, out any, sent func(error)) error {
	id, err := handleTermID(params)
	if err != nil {
		return err
	}
	if method == api.MethodTerminalClose {
		return m.closeTerm(id, params, out, sent)
	}
	nodeID, err := m.termNode(id, method)
	if err != nil {
		return err
	}
	if api.InputMethods[method] {
		return m.callInput(nodeID, method, params, out, sent)
	}
	return m.callNodeSent(nodeID, method, params, out, sent)
}

// handleTermID returns a terminal handle call's term_id. Typed terminal.input
// params are read directly, so a keystroke is not JSON-marshalled only to be
// encoded again as CBOR.
func handleTermID(params any) (string, error) {
	switch p := params.(type) {
	case api.TerminalInputParams:
		return p.TermID, nil
	}
	raw, err := toRaw(params)
	if err != nil {
		return "", err
	}
	id, _ := termIDFromParams(raw)
	return id, nil
}

func toRaw(params any) (json.RawMessage, error) {
	if params == nil {
		return nil, nil
	}
	if r, ok := params.(json.RawMessage); ok {
		return r, nil
	}
	return json.Marshal(params)
}

// channelsSnapshot returns the current node channels under the lock.
func (m *E2EClient) channelsSnapshot() []*nodeChan {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*nodeChan, 0, len(m.nodes))
	for _, nc := range m.linksLocked() {
		out = append(out, nc)
	}
	return out
}

// reevaluateChannels removes channels to nodes no longer authorized by the trust log.
// A nil or Disabled store closes nothing. Does not tear down the gateway peer connection.
// Also prunes tip state for each dropped node so a stale tip cannot accumulate misses
// and false-positive the equivocation flag.
func (m *E2EClient) reevaluateChannels() {
	if m.gate.Tripped() {
		m.mu.Lock()
		var drop []*nodeChan
		for _, nc := range m.linksLocked() {
			drop = append(drop, nc)
		}
		for _, nc := range drop {
			m.dropNodeLocked(nc)
		}
		m.mu.Unlock()
		for _, nc := range drop {
			nc.close()
		}
		return
	}
	if m.trust == nil || m.trust.Disabled() {
		return
	}
	m.mu.Lock()
	var drop []*nodeChan
	for _, nc := range m.linksLocked() {
		if !m.trust.DeviceAuthorized(nc.identityPub) {
			drop = append(drop, nc)
		}
	}
	for _, nc := range drop {
		m.dropNodeLocked(nc)
	}
	m.mu.Unlock()
	for _, nc := range drop {
		nc.close()
	}
}

// dropNodeLocked removes nc, the node's link, from the client's maps and
// reports the loss on Paths. Its tip state is pruned so a stale tip cannot
// accumulate misses. The caller holds m.mu and closes nc after unlocking.
func (m *E2EClient) dropNodeLocked(nc *nodeChan) {
	m.clearLinkLocked(nc.nodeID)
	m.forgetNodeLocked(nc.nodeID)
	if ch := nc.ch.Load(); ch != nil {
		delete(m.byChanID, ch.ID())
	}
	key := string(nc.identityPub)
	delete(m.tipMiss, key)
	delete(m.authTip, key)
	if !nc.dead { // a dead link was reported lost already
		m.sendPath(NodePath{NodeID: nc.nodeID})
	}
}

// forgetNodeLocked drops a lost node's state: its handles, link switch in
// progress, upgrade run, descriptor and logged reasons. The switch is
// released, so the opens it holds go on to find the node gone, or opened
// again. A seq gap still recovering is left to the caller. The caller holds
// m.mu.
func (m *E2EClient) forgetNodeLocked(nodeID string) {
	m.dropHandlesLocked(nodeID)
	st := m.nodes[nodeID]
	if st == nil {
		return
	}
	if sw := st.sw; sw != nil {
		st.sw = nil
		sw.releaseLocked()
	}
	st.run = nil
	st.desc, st.hasDesc = api.NodeDescriptor{}, false
	st.logged = nil
	m.pruneLocked(nodeID)
}

// clearGapLocked leaves nodeID without a seq gap recovering. The caller
// holds m.mu.
func (m *E2EClient) clearGapLocked(nodeID string) {
	if st := m.nodes[nodeID]; st != nil {
		st.gap = nil
		m.pruneLocked(nodeID)
	}
}

// fanoutSessions calls method on every node channel, stamps composite origin, merges.
func (m *E2EClient) fanoutSessions(method string, raw json.RawMessage, out any) error {
	chans := m.channelsSnapshot()
	type res struct {
		sessions []session.Session
		nodeID   string
		label    string
	}
	results := make([]res, len(chans))
	var wg sync.WaitGroup
	for i, nc := range chans {
		i, nc := i, nc
		wg.Add(1)
		go func() {
			defer wg.Done()
			var ss []session.Session
			if err := m.callNode(nc.nodeID, method, raw, &ss); err != nil {
				// One bad node doesn't fail the whole list, but it must not vanish
				// silently either: an all-nodes failure is otherwise indistinguishable
				// from an empty fleet.
				log.Printf("client: warn: %s on node %s failed: %v", method, nc.nodeID, err)
				return
			}
			results[i] = res{sessions: ss, nodeID: nc.nodeID, label: nc.label()}
		}()
	}
	wg.Wait()
	merged := []session.Session{}
	for _, r := range results {
		for _, s := range r.sessions {
			merged = append(merged, withOrigin(s, r.nodeID, r.label))
		}
	}
	return assign(out, merged)
}

// fanoutHistoryProjects fans out, stamps NodeID/NodeLabel, newest-first.
func (m *E2EClient) fanoutHistoryProjects(raw json.RawMessage, out any) error {
	chans := m.channelsSnapshot()
	all := []session.HistoryProject{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, nc := range chans {
		nc := nc
		wg.Add(1)
		go func() {
			defer wg.Done()
			var projects []session.HistoryProject
			if err := m.callNode(nc.nodeID, api.MethodSessionsHistoryProjects, raw, &projects); err != nil {
				log.Printf("client: warn: sessions.historyProjects on node %s failed: %v", nc.nodeID, err)
				return
			}
			for i := range projects {
				projects[i].NodeID = nc.nodeID
				projects[i].NodeLabel = nc.label()
			}
			mu.Lock()
			all = append(all, projects...)
			mu.Unlock()
		}()
	}
	wg.Wait()
	sort.SliceStable(all, func(i, j int) bool { return all[i].LastActivity > all[j].LastActivity })
	return assign(out, all)
}

// fanoutTerminals merges every node's terminals with composite ids, ordered by
// node so a list does not reshuffle between loads. It fails only when every
// node failed.
func (m *E2EClient) fanoutTerminals(raw json.RawMessage, out any) error {
	chans := m.channelsSnapshot()
	results := make([][]api.Terminal, len(chans))
	errs := make([]error, len(chans))
	var wg sync.WaitGroup
	for i, nc := range chans {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var r api.TerminalListResult
			if err := m.callNode(nc.nodeID, api.MethodTerminalList, raw, &r); err != nil {
				// A node older than terminals answers method-not-found: it has none.
				var re *api.RPCError
				if !errors.As(err, &re) || re.Code != api.CodeMethodNotFound {
					log.Printf("client: warn: terminal.list on node %s failed: %v", nc.nodeID, err)
					errs[i] = err
				}
				return
			}
			for _, t := range r.Terminals {
				results[i] = append(results[i], withTerminalOrigin(t, nc.nodeID, nc.label()))
			}
		}()
	}
	wg.Wait()
	merged := []api.Terminal{}
	var failed []string
	for i, r := range results {
		merged = append(merged, r...)
		if errs[i] != nil {
			failed = append(failed, chans[i].nodeID)
		}
	}
	if len(chans) > 0 && len(failed) == len(chans) {
		return errs[0]
	}
	api.SortTerminalsByNode(merged)
	return assign(out, api.TerminalListResult{Terminals: merged, FailedNodes: failed})
}

// fanoutProjects composites each project and workspace id with the node id so
// they match the composited session.workspace_id.
func (m *E2EClient) fanoutProjects(raw json.RawMessage, out any) error {
	chans := m.channelsSnapshot()
	type res struct {
		projects []api.ProjectNode
		nodeID   string
		label    string
	}
	results := make([]res, len(chans))
	var wg sync.WaitGroup
	for i, nc := range chans {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var r api.ProjectListResult
			if err := m.callNode(nc.nodeID, api.MethodProjectList, raw, &r); err != nil {
				log.Printf("client: warn: project.list on node %s failed: %v", nc.nodeID, err)
				return
			}
			results[i] = res{projects: r.Projects, nodeID: nc.nodeID, label: nc.label()}
		}()
	}
	wg.Wait()
	merged := []api.ProjectNode{}
	for _, r := range results {
		for _, p := range r.projects {
			p.NodeID = r.nodeID
			p.NodeLabel = r.label
			p.ID = session.CompositeID(r.nodeID, p.ID)
			for j := range p.Workspaces {
				p.Workspaces[j].ID = session.CompositeID(r.nodeID, p.Workspaces[j].ID)
			}
			merged = append(merged, p)
		}
	}
	return assign(out, api.ProjectListResult{Projects: merged})
}

// fanoutPush fans out a push.register/unregister/test/setPause call to every connected
// node channel (each node holds its own device store). Succeeds if at least one
// node accepted; returns an aggregated error if all fail. For push.test,
// surfaces CodePushGone only when every node reported gone.
func (m *E2EClient) fanoutPush(method string, raw json.RawMessage, out any) error {
	chans := m.channelsSnapshot()
	if len(chans) == 0 {
		return m.peer.Call(method, raw, out)
	}
	type nodeResult struct {
		result json.RawMessage
		err    error
	}
	results := make([]nodeResult, len(chans))
	var wg sync.WaitGroup
	for i, nc := range chans {
		i, nc := i, nc
		wg.Add(1)
		go func() {
			defer wg.Done()
			var res json.RawMessage
			err := m.callNode(nc.nodeID, method, raw, &res)
			results[i] = nodeResult{result: res, err: err}
		}()
	}
	wg.Wait()

	var lastResult json.RawMessage
	successCount := 0
	var errs []error
	goneCount := 0
	for _, r := range results {
		if r.err == nil {
			successCount++
			lastResult = r.result
		} else {
			errs = append(errs, r.err)
			if rpcErr, ok := r.err.(*api.RPCError); ok && rpcErr.Code == api.CodePushGone {
				goneCount++
			}
		}
	}

	if successCount > 0 {
		return assignRaw(out, lastResult)
	}
	if method == api.MethodPushTest && goneCount == len(results) {
		return &api.RPCError{Code: api.CodePushGone, Message: "push target gone"}
	}
	if len(errs) == 1 {
		return errs[0]
	}
	return fmt.Errorf("push fan-out: all %d nodes failed: %w", len(errs), errs[0])
}

// routeBySession splits the composite session_id, routes to that node with the
// node-local id, and records sub_id/term_id -> node for subscribe/open.
func (m *E2EClient) routeBySession(method string, raw json.RawMessage, out any) error {
	composite, err := sessionIDFromParams(raw)
	if err != nil {
		return err
	}
	nodeID, localID, ok := session.SplitCompositeID(composite)
	if !ok {
		return &api.RPCError{Code: api.CodeInvalidRequest, Message: "session id is not gateway-qualified: " + composite}
	}
	local, err := setField(raw, "session_id", localID)
	if err != nil {
		return err
	}
	// Remember the handle -> node so later handle-addressed calls route correctly.
	// A subscription is recorded before the call so an unsubscribe sent while the
	// subscribe is in flight still reaches the node.
	if method == api.MethodTranscriptSubscribe {
		if subID, _ := subIDFromParams(raw); subID != "" {
			return m.subscribe(nodeID, subID, local, out)
		}
	}
	if method == api.MethodTerminalOpen {
		return m.openTerm(nodeID, raw, local, out)
	}
	if api.InputMethods[method] {
		return m.callInput(nodeID, method, local, out, nil)
	}
	return m.callNode(nodeID, method, local, out)
}

func hasTerminalID(raw json.RawMessage) bool {
	id, _ := terminalIDFromParams(raw)
	return id != ""
}

// routeByTerminal splits the composite terminal_id and routes to its node; an
// open also records term_id -> node for the attach's later calls.
func (m *E2EClient) routeByTerminal(method string, raw json.RawMessage, out any) error {
	composite, err := terminalIDFromParams(raw)
	if err != nil {
		return err
	}
	nodeID, localID, ok := session.SplitCompositeID(composite)
	if !ok {
		return &api.RPCError{Code: api.CodeInvalidRequest, Message: "terminal id is not gateway-qualified: " + composite}
	}
	local, err := setField(raw, "terminal_id", localID)
	if err != nil {
		return err
	}
	if method == api.MethodTerminalOpen {
		return m.openTerm(nodeID, raw, local, out)
	}
	return m.callNode(nodeID, method, local, out)
}

func (m *E2EClient) routeByWorkspace(method string, raw json.RawMessage, out any) error {
	composite, err := workspaceIDFromParams(raw)
	if err != nil {
		return err
	}
	nodeID, localID, ok := session.SplitCompositeID(composite)
	if !ok {
		return &api.RPCError{Code: api.CodeInvalidRequest, Message: "workspace id is not gateway-qualified: " + composite}
	}
	local, err := setField(raw, "workspace_id", localID)
	if err != nil {
		return err
	}
	return m.callNode(nodeID, method, local, out)
}

func (m *E2EClient) routeByProject(method string, raw json.RawMessage, out any) error {
	composite, err := projectIDFromParams(raw)
	if err != nil {
		return err
	}
	nodeID, localID, ok := session.SplitCompositeID(composite)
	if !ok {
		return &api.RPCError{Code: api.CodeInvalidRequest, Message: "project id is not gateway-qualified: " + composite}
	}
	local, err := setField(raw, "project_id", localID)
	if err != nil {
		return err
	}
	return m.callNodeComposite(nodeID, method, local, out)
}

// callNodeComposite calls method on nodeID and composites the node-local id
// that compositeResultFields names in its result.
func (m *E2EClient) callNodeComposite(nodeID, method string, raw json.RawMessage, out any) error {
	field, ok := compositeResultFields[method]
	if !ok {
		return m.callNode(nodeID, method, raw, out)
	}
	var res json.RawMessage
	if err := m.callNode(nodeID, method, raw, &res); err != nil {
		return err
	}
	res, err := compositeField(res, field, nodeID)
	if err != nil {
		return err
	}
	return assignRaw(out, res)
}

// routeByNode routes by an explicit node_id (or the sole node) and composites any
// session_id in the result for spawn/resume; stamps history-session pages.
func (m *E2EClient) routeByNode(method string, raw json.RawMessage, out any) error {
	nodeID, err := m.nodeFor(method, raw)
	if err != nil {
		return err
	}
	if method == api.MethodTerminalCreate {
		var t api.Terminal
		if err := m.callNode(nodeID, method, raw, &t); err != nil {
			return err
		}
		return assign(out, withTerminalOrigin(t, nodeID, m.nodeLabel(nodeID)))
	}
	if method == api.MethodSessionsHistorySessions {
		var page session.HistorySessionPage
		if err := m.callNode(nodeID, method, raw, &page); err != nil {
			return err
		}
		label := m.nodeLabel(nodeID)
		for i := range page.Items {
			page.Items[i].NodeID = nodeID
			page.Items[i].NodeLabel = label
		}
		return assign(out, page)
	}
	return m.callNodeComposite(nodeID, method, raw, out)
}

// nodeVia returns the via of nodeID's live link, or "" when it has none. An
// empty via (the node is opening or gone) refuses screen calls on purpose,
// rather than waiting for a link that may turn out to be the relay.
func (m *E2EClient) nodeVia(nodeID string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if nc := m.linkLocked(nodeID); nc != nil && !nc.dead {
		return nc.via
	}
	return ""
}

func (m *E2EClient) soleNode() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	sole, n := "", 0
	for id := range m.linksLocked() {
		sole, n = id, n+1
	}
	if n != 1 {
		return ""
	}
	return sole
}

func (m *E2EClient) nodeLabel(nodeID string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if nc := m.linkLocked(nodeID); nc != nil {
		return nc.label()
	}
	return ""
}

// assign marshals v and unmarshals into out (out may be nil).
func assign(out any, v any) error {
	if out == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

// assignRaw unmarshals raw JSON into out (out may be nil).
func assignRaw(out any, raw json.RawMessage) error {
	if out == nil || len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, out)
}

// callNode issues a sealed request to a node's channel and waits for the correlated
// response.
func (m *E2EClient) callNode(nodeID, method string, params, out any) error {
	return m.callNodeSent(nodeID, method, params, out, nil)
}

// callNodeSent is callNode with sent, which, when set, runs once the request
// is written, with nil, or has failed to be, with the error.
func (m *E2EClient) callNodeSent(nodeID, method string, params, out any, sent func(error)) error {
	nc, err := m.pickLink(nodeID)
	if err != nil {
		if sent != nil {
			sent(err)
		}
		return err
	}
	return m.callCounted(nc, method, params, out, nil, sent)
}

// pickLink returns nodeID's link with a call counted on it, under the lock
// that picks it, so a switch cannot retire the link before the call is sent.
func (m *E2EClient) pickLink(nodeID string) (*nodeChan, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.pickLinkLocked(nodeID)
}

// pickLinkLocked is pickLink for a caller holding mu. A node still opening
// is waited for until its identify is written, not its reply, up to the call
// timeout, with mu released meanwhile; the call fails if the open does, or
// the client or its gateway connection ends.
func (m *E2EClient) pickLinkLocked(nodeID string) (*nodeChan, error) {
	var deadline <-chan time.Time
	for {
		inflight, registering := m.registering[nodeID]
		if !registering {
			if nc := m.linkLocked(nodeID); nc != nil {
				nc.calls.begin()
				return nc, nil
			}
			attempt, opening := m.opening[nodeID]
			if !opening {
				return nil, fmt.Errorf("client: no channel to node %q", nodeID)
			}
			inflight = attempt.done
		}
		if deadline == nil {
			wait := callTimeout
			if m.hooks.openWait > 0 {
				wait = m.hooks.openWait
			}
			t := time.NewTimer(wait)
			defer t.Stop()
			deadline = t.C
		}
		m.mu.Unlock()
		var err error
		timedOut := false
		select {
		case <-inflight:
		case <-deadline:
			timedOut = true
			err = fmt.Errorf("client: node %q is still opening", nodeID)
		case <-m.trustCtx.Done():
			err = errors.New("client closed")
		case <-m.peer.Done():
			err = errors.New("client: gateway connection closed")
		}
		m.mu.Lock()
		// Past the deadline a registered link still takes the call, but not
		// before its identify is written.
		_, registering = m.registering[nodeID]
		if nc := m.linkLocked(nodeID); timedOut && nc != nil && !registering {
			nc.calls.begin()
			return nc, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

// nodeFor is the node a node-addressed call goes to: its node_id, else the
// only node. A screen method needs a direct link to it.
func (m *E2EClient) nodeFor(method string, raw json.RawMessage) (string, error) {
	nodeID, _ := nodeIDFromParams(raw)
	if nodeID == "" {
		if nodeID = m.soleNode(); nodeID == "" {
			return "", &api.RPCError{Code: api.CodeInvalidRequest, Message: method + " requires node_id"}
		}
	}
	if api.IsScreenMethod(method) && !api.ViaDirect(m.nodeVia(nodeID)) {
		return "", api.ErrScreenNeedsDirect
	}
	return nodeID, nil
}

// CallInline is Call for a screen method, with inline run on the node link's
// read loop with the reply decoded into out and the reply's error, before
// the link delivers a later notification. inline does not run when no reply
// comes.
func (m *E2EClient) CallInline(method string, params, out any, inline func(error)) error {
	if !api.IsScreenMethod(method) {
		return fmt.Errorf("client: %s has no inline call", method)
	}
	raw, err := toRaw(params)
	if err != nil {
		return err
	}
	nodeID, err := m.nodeFor(method, raw)
	if err != nil {
		return err
	}
	nc, err := m.pickLink(nodeID)
	if err != nil {
		return err
	}
	var replyErr error
	err = m.callCounted(nc, method, raw, nil, func(r pendingReply) {
		replyErr = api.DecodeReply(r.enc, r.result, r.rpcErr, out)
		inline(replyErr)
	}, nil)
	if err != nil {
		return err
	}
	return replyErr
}

// callChan is callNode on a given channel. inline, when set, sees the reply
// on the read loop (see pendingCall).
func (m *E2EClient) callChan(nc *nodeChan, method string, params, out any, inline func(pendingReply)) error {
	nc.calls.begin()
	return m.callCounted(nc, method, params, out, inline, nil)
}

// callCounted is callChan for a call the caller already counted on nc. sent,
// when set, runs once the request is written, with nil, or has failed to
// be, with the error.
func (m *E2EClient) callCounted(nc *nodeChan, method string, params, out any, inline func(pendingReply), sent func(error)) error {
	defer nc.calls.end()
	if sent == nil {
		sent = func(error) {}
	}
	// routeByNode checked the node's link earlier; the link this call picked
	// may have fallen back to the relay since.
	if api.IsScreenMethod(method) && !api.ViaDirect(nc.via) {
		sent(api.ErrScreenNeedsDirect)
		return api.ErrScreenNeedsDirect
	}
	if nc.via == api.ViaSSH {
		return m.callSSH(nc, method, params, out, inline, sent)
	}
	id, replyCh, err := m.sendRequest(nc, method, params, inline)
	sent(err)
	if err != nil {
		return err
	}
	nodeID := nc.nodeID
	select {
	case reply := <-replyCh:
		return api.DecodeReply(reply.enc, reply.result, reply.rpcErr, out)
	case <-nc.out.Done():
		m.forget(id)
		return fmt.Errorf("client: connection closed")
	case <-nc.done:
		m.forget(id)
		return fmt.Errorf("client: link to node %q closed", nodeID)
	case <-time.After(callTimeoutFor(method)):
		m.forget(id)
		return errCallTimeout
	}
}

// sendRequest writes a request for method on nc, awaiting its reply on the
// returned channel under id.
func (m *E2EClient) sendRequest(nc *nodeChan, method string, params any, inline func(pendingReply)) (uint64, chan pendingReply, error) {
	nodeID := nc.nodeID
	ch := nc.ch.Load()
	if ch == nil {
		return 0, nil, fmt.Errorf("client: channel to node %q not established", nodeID)
	}

	enc, paramsRaw, err := api.EncodeParams(method, params, nc.cbor.Load())
	if err != nil {
		return 0, nil, err
	}

	id := atomic.AddUint64(&m.nextReq, 1)
	idRaw := json.RawMessage(strconv.FormatUint(id, 10))
	replyCh := make(chan pendingReply, 1)
	m.mu.Lock()
	m.pending[id] = &pendingCall{ch: replyCh, inline: inline}
	m.mu.Unlock()

	nc.sendMu.Lock()
	frame, err := ch.SealRequestFrame(enc, &idRaw, method, nodeID, paramsRaw)
	if err == nil {
		err = nc.out.SendRawFrame(enc, frame)
	}
	nc.sendMu.Unlock()
	if err != nil {
		m.forget(id)
		return 0, nil, err
	}
	return id, replyCh, nil
}

// clientTrustSyncInterval is the BACKSTOP for trust-log convergence, not the primary
// path: a change normally arrives via trustlog.changed (node) within milliseconds. It
// also bounds how long an UNPINNED device stays open on a locked network before
// quarantining, so shortening it is safe and lengthening it widens that window. Do not
// tune this without reading detectUnpinnedChain.
// Stored as nanoseconds in an atomic so SetTrustSyncIntervalForTest is race-free
// when background goroutines read it concurrently.
var clientTrustSyncInterval atomic.Int64

func init() {
	clientTrustSyncInterval.Store(int64(5 * time.Minute))
	handshakeTimeoutNs.Store(int64(10 * time.Second))
}

// SetHandshakeTimeoutForTest overrides the Noise handshake timeout. Test-only.
func SetHandshakeTimeoutForTest(d time.Duration) { handshakeTimeoutNs.Store(int64(d)) }

// SetTrustSyncIntervalForTest overrides the client's trust-log sync cadence. Test-only.
func SetTrustSyncIntervalForTest(d time.Duration) { clientTrustSyncInterval.Store(int64(d)) }

// knownHashes lists every entry hash this client retains, for a sync offer. The
// entry store is the only source, so the offer can never claim more than is held.
func (m *E2EClient) knownHashes() (hashes [][]byte, truncated bool) {
	m.mu.Lock()
	re := m.retainedEntries
	m.mu.Unlock()
	if re == nil {
		return nil, false
	}
	return re.Hashes()
}

// syncTrustChains exchanges known entry hashes with the gateway and returns the
// assembled chains it served. The gateway computes the delta by set subtraction,
// so the client never needs to infer ancestry. Want is ignored — the client is a
// supplicant and must not publish trust state.
func (m *E2EClient) syncTrustChains() ([][]byte, bool) {
	// Initialize retainedEntries and seed it from the trust chain so the offer
	// always reflects what is locally held, including on the first call.
	// PutAll is idempotent for already-present entries.
	m.mu.Lock()
	if m.retainedEntries == nil {
		m.retainedEntries = trustlog.NewEntryStore()
	}
	re := m.retainedEntries
	m.mu.Unlock()
	if m.trust != nil {
		if mine := m.trust.Bytes(); mine != nil {
			if raw, err := trustlog.ChainEntries(mine); err == nil {
				re.PutAll(raw)
			}
		}
	}

	known, truncated := m.knownHashes()
	var got api.TrustLogSyncResult
	if err := m.peer.Call(api.MethodTrustLogSync, api.TrustLogSyncParams{Known: known, Truncated: truncated}, &got); err != nil {
		return nil, false
	}

	m.mu.Lock()
	prevDisjoint := m.lastDisjointLogged
	m.lastDisjointLogged = got.Disjoint
	m.mu.Unlock()
	if got.Disjoint && !prevDisjoint {
		log.Printf("client: trust log: this device shares no history with the network's; it is likely pinned to a different trust root")
	}

	merged := append([][]byte{}, got.Entries...)
	if m.trust != nil {
		if mine := m.trust.Bytes(); mine != nil {
			if raw, err := trustlog.ChainEntries(mine); err == nil {
				merged = append(merged, raw...)
			}
		}
	}
	if retained := re.All(); len(retained) > 0 {
		merged = append(merged, retained...)
	}
	chains, unplaced := trustlog.AssembleChainsReport(merged)

	m.mu.Lock()
	prevUnplaced := m.lastUnplacedLogged
	m.lastUnplacedLogged = unplaced
	m.mu.Unlock()
	if unplaced > 0 && unplaced != prevUnplaced {
		log.Printf("client: warn: trust-log sync has %d unplaced entries; gateway may hold an incomplete branch", unplaced)
	}

	refused := 0
	for _, chain := range chains {
		raw, err := trustlog.ChainEntries(chain)
		if err != nil {
			continue
		}
		_, r := re.PutAll(raw)
		refused += r
	}
	if refused > 0 {
		log.Printf("client: warn: trust-log entry store at ceiling; entries refused: %d", refused)
	}

	return chains, true
}

// detectSupersedingChain quarantines this client when its own chain is disabled and
// the network serves a different trust root. Same rule as the node's: a disabled log
// enforces nothing and can never be re-enabled, so the pin holding it is not
// protection, only a refusal to see the live network.
func (m *E2EClient) detectSupersedingChain(chains [][]byte) {
	if m.trust == nil || !m.trust.Disabled() {
		return
	}
	genesis := trustlog.SupersedingGenesis(chains, m.genesis)
	if genesis == nil || bytes.Equal(genesis, m.gate.Genesis()) {
		return
	}
	// Observe, not Trip: a second relock moves the root again, and the fingerprint
	// this device reports is the one the operator pins.
	m.gate.Observe(genesis)
	log.Printf("client: this device's trust log is disabled and the network moved to a different root; refusing all node channels (run: argus lock pin, then restart argus)")
	m.reevaluateChannels()
}

// syncTrustLog pulls all competing trust-log branches from the gateway and ingests
// each in order (genesis-pinned; the fork-choice in the store picks the winner;
// rolled-back or tampered branches are silently skipped). After a successful pull it
// refreshes each connected node's tip over its authenticated channel and cross-checks
// those tips against the resolved chain.
// selfUnauthorized reports whether locked-mode nodes will reject this device's
// channels, as the trust log does not authorize its identity key.
func (m *E2EClient) selfUnauthorized() bool {
	return m.trust != nil && !m.trust.Disabled() && !m.trust.DeviceAuthorized(m.static.Public)
}

// syncTrustLog returns whether this device became authorized, so the caller can
// open the channels Connect skipped.
func (m *E2EClient) syncTrustLog() (selfAuthorized bool) {
	wasUnauthorized := m.selfUnauthorized()
	chains, ok := m.syncTrustChains()
	if !ok {
		return false
	}
	anyChanged := false
	for _, chain := range chains {
		changed, err := m.trust.Ingest(chain)
		if err != nil {
			continue // rollback/fork/tamper/wrong-genesis: skip this branch
		}
		if changed {
			anyChanged = true
		}
	}
	m.detectSupersedingChain(chains)
	if anyChanged {
		if m.trustPath != "" {
			_ = m.persistTrustChain()
		}
		m.reevaluateChannels()
	}
	m.refreshAuthTips()
	m.checkTipConsistency()
	return wasUnauthorized && !m.selfUnauthorized()
}

// openRoster opens a channel to every eligible node in the gateway roster.
func (m *E2EClient) openRoster() {
	var roster api.NodesListResult
	if err := m.peer.Call(api.MethodNodesList, nil, &roster); err != nil {
		log.Printf("client: nodes.list: %v", err)
		return
	}
	m.openNodes(roster.Nodes)
}

func (m *E2EClient) openNodes(nodes []api.NodeDescriptor) {
	for _, nd := range nodes {
		if err := m.openIfEligible(nd); err != nil {
			// One unreachable node must not abort the whole session; skip it and keep
			// aggregating the rest (a later reconnect/refresh retries it).
			log.Printf("client: skipping node %s: open channel failed: %v", nd.ID, err)
		}
	}
}

// announceNode puts a node.event online for nd on the event stream, for a
// channel registered after Connect finished (nodeChan.late). The node replays
// its sessions on the channel, but the consumer's load after Connect did not
// reach it. Connect sets m.connected only after it waited for every roster
// open, also one an adopt started, so a channel registered before that is
// covered by the consumer's load and is not announced.
func (m *E2EClient) announceNode(nd api.NodeDescriptor) {
	if params, err := json.Marshal(api.NodeEvent{Type: api.NodeEventOnline, Node: nd}); err == nil {
		m.emit(api.Notification{Method: api.MethodNodeEvent, Params: params})
	}
}

// emit puts n on the event stream, or drops it for a stalled consumer and
// signals the drop, so a read loop never waits.
func (m *E2EClient) emit(n api.Notification) {
	select {
	case m.events <- n:
	default:
		m.drops.Dropped(api.Notification{Method: n.Method}, m.events, m.peer.Done())
	}
}

// refreshAuthTips re-reads each connected node's trust-log tip over its authenticated
// Noise channel and records it in authTip. The tip is bound to the trust-log-authorized
// identity, unlike the forgeable gateway roster; it is the only source the equivocation
// check trusts. Runs in the trust-sync goroutine, never the read loop, so the RPCs are
// safe. A node that fails to answer is logged and left on its previously-known tip.
func (m *E2EClient) refreshAuthTips() {
	type target struct {
		nodeID      string
		identityPub []byte
	}
	m.mu.Lock()
	targets := make([]target, 0, len(m.nodes))
	for nodeID, nc := range m.linksLocked() {
		targets = append(targets, target{nodeID: nodeID, identityPub: nc.identityPub})
	}
	m.mu.Unlock()
	for _, tg := range targets {
		var res api.IdentifyResult
		if err := m.callNode(tg.nodeID, api.MethodNodeIdentify, nil, &res); err != nil {
			log.Printf("client: node %s identify (tip refresh) failed: %v", tg.nodeID, err)
			continue
		}
		m.mu.Lock()
		m.authTip[string(tg.identityPub)] = res.Tip
		m.mu.Unlock()
	}
}

// persistTrustChain atomically writes the current chain to trustPath.
func (m *E2EClient) persistTrustChain() error {
	return atomicfile.Write(m.trustPath, m.trust.Bytes())
}

func (m *E2EClient) trustSyncLoop() {
	t := time.NewTicker(time.Duration(clientTrustSyncInterval.Load()))
	defer t.Stop()
	for {
		select {
		case <-m.trustCtx.Done():
			return
		case <-m.peer.Done():
			return
		case <-t.C:
		case <-m.kick:
		}
		if m.syncTrustLog() {
			m.openRoster()
		}
	}
}

// detectUnpinnedChain quarantines this client when the network has a trust log
// and the client holds no pin. Decode only — a self-consistent chain proves
// nothing about its author, so verification would add no safety here.
func (m *E2EClient) detectUnpinnedChain() {
	if m.gate.Tripped() {
		return
	}
	// In TOFU the gateway does not serve trustlog.sync: this returns method-not-found and syncTrustChains degrades to "no chains" — not a bug.
	chains, ok := m.syncTrustChains()
	if !ok {
		return
	}
	for _, chain := range chains {
		entries, err := trustlog.UnmarshalChain(chain)
		if err != nil || len(entries) == 0 {
			continue
		}
		m.gate.Trip(trustlog.HashEntry(&entries[0]))
		log.Printf("client: network has a trust log but this device is unpinned; refusing all node channels (run: argus lock pin)")
		m.reevaluateChannels()
		return
	}
}

// unpinnedWatchLoop keeps checking for a trust log so a client that was running
// when the network got locked converges to quarantine within a tick.
func (m *E2EClient) unpinnedWatchLoop() {
	t := time.NewTicker(time.Duration(clientTrustSyncInterval.Load()))
	defer t.Stop()
	for {
		select {
		case <-m.trustCtx.Done():
			return
		case <-t.C:
			if m.gate.Tripped() {
				return
			}
			m.detectUnpinnedChain()
		}
	}
}

// DeviceAuthorized reports whether pub is authorized by the synced trust log.
// Always false when trust-log sync is off.
func (m *E2EClient) DeviceAuthorized(pub []byte) bool {
	return m.trust != nil && m.trust.DeviceAuthorized(pub)
}

// TrustTip returns the current trust-log tip (nil when off / not yet synced).
func (m *E2EClient) TrustTip() []byte {
	if m.trust == nil {
		return nil
	}
	return m.trust.Tip()
}

// onPeerNotify handles gateway-level notifications. node.event is the only signal
// a blind gateway can give about node reachability, so it drives channel lifecycle
// (open on join/return, drop on loss) and the synthesized session events a departed
// node can no longer send.
func (m *E2EClient) onPeerNotify(n api.Notification) {
	if n.Method == api.MethodRelayClosed {
		var p api.RelayCloseParams
		if err := json.Unmarshal(n.Params, &p); err == nil {
			m.onRelayClosed(p.ChanID)
		}
		return
	}
	if n.Method != api.MethodNodeEvent {
		return
	}
	var ev api.NodeEvent
	if err := json.Unmarshal(n.Params, &ev); err != nil {
		return
	}
	switch ev.Type {
	case api.NodeEventAdded, api.NodeEventOnline, api.NodeEventUpdated:
		// Off the read loop: openRelay calls the gateway and waits for msg2, both
		// of which are answered on this very loop.
		go m.adoptNode(ev.Node)
	case api.NodeEventOffline:
		m.loseNode(ev.Node.ID, false)
	case api.NodeEventRemoved:
		m.loseNode(ev.Node.ID, true)
	case api.NodeEventTrustChanged:
		// Runs on the Peer read loop — must not block or make RPCs inline.
		select {
		case m.kick <- struct{}{}:
		default:
		}
	}
}

// onRelayClosed handles the gateway dropping one of this client's relay
// channels: its node uplink was replaced, or the channel overflowed or failed a
// write. A relay that is still the node's link is lost, which greys its
// sessions and frees its subscriptions; an open's handshake on it fails now
// instead of at its timeout. Either way the node is reopened: it did not leave
// the roster, and nothing else reports a dropped channel. Any other relay (a
// standby, or one a switch is retiring) is closed, so its calls fail now; the
// node keeps its link. The gateway released the channel, so it is not released
// again. Runs on the Peer read loop. A chan id this client already forgot
// (released or replaced) is ignored.
func (m *E2EClient) onRelayClosed(chanID string) {
	m.mu.Lock()
	nc := m.byChanID[chanID]
	if nc == nil || nc.via != api.ViaGateway {
		m.mu.Unlock()
		return
	}
	delete(m.byChanID, chanID)
	nc.released.Store(true)
	cur := m.linkLocked(nc.nodeID)
	// An open registers its channel as the node's link when msg2 arrives, on
	// this loop, so one without a session is still handshaking.
	opening := !nc.standby && nc.ch.Load() == nil
	reopen := cur == nc || (opening && cur == nil)
	var delay time.Duration
	if reopen {
		delay = m.reopenDelayLocked(nc.nodeID, time.Now())
	}
	m.mu.Unlock()
	switch {
	case cur == nc:
		m.loseNodeMatch(nc.nodeID, func(c *nodeChan) bool { return c == nc }, false)
		nc.close()
	case opening:
		select {
		case nc.hs <- errors.New("channel closed by the gateway during handshake"):
		default:
		}
	default:
		nc.close()
	}
	if !reopen {
		return
	}
	desc := nc.desc.Load()
	if desc == nil {
		return
	}
	// Off the read loop, like a roster online event. If the failed handshake has
	// not returned yet, this waits for it and opens anew.
	go func() {
		if delay > 0 {
			select {
			case <-time.After(delay):
			case <-m.peer.Done():
				return
			}
		}
		m.adoptNode(*desc)
	}()
}

// Reopen backoff after a relay.closed. A full relay queue means this client is
// not draining the node, and each reopen replays the node's whole snapshot, so
// reopening at once on every drop can feed the next overflow.
const (
	reopenBackoffMin   = time.Second
	reopenBackoffMax   = 30 * time.Second
	reopenBackoffReset = 30 * time.Second // a channel up this long resets the backoff
)

type reopenState struct {
	at    time.Time // when the reopen runs, after its delay
	delay time.Duration
	wait  *backoff.Backoff
}

// reopenDelayLocked is how long to wait before reopening nodeID after a
// relay.closed at now. The first drop reopens at once. A drop within
// reopenBackoffReset of the last reopen (the channel did not stay up) waits
// reopenBackoffMin, then twice as long each time, up to reopenBackoffMax.
// Caller holds m.mu.
func (m *E2EClient) reopenDelayLocked(nodeID string, now time.Time) time.Duration {
	st, ok := m.reopens[nodeID]
	if !ok {
		st.wait = backoff.New(reopenBackoffMin, reopenBackoffMax)
	}
	var delay time.Duration
	if ok && now.Sub(st.at) < reopenBackoffReset {
		delay = st.wait.Next()
	} else {
		st.wait.Restart()
	}
	st.at, st.delay = now.Add(delay), delay
	m.reopens[nodeID] = st
	return delay
}

// adoptNode opens a channel to a node that joined (or came back) after Connect.
// Its sessions arrive on their own: the node streams its registry snapshot as
// soon as the channel is up.
func (m *E2EClient) adoptNode(nd api.NodeDescriptor) {
	if err := m.openIfEligible(nd); err != nil {
		log.Printf("client: node %s came online but the channel failed: %v", nd.ID, err)
	}
}

// loseNode drops the channel to a node that is no longer reachable and accounts
// for its sessions: gone for good (removed from the roster) means remove them now,
// otherwise grey them and sweep once the grace window passes. Nothing else can
// report those sessions — the node that owned them is exactly what went away.
func (m *E2EClient) loseNode(nodeID string, gone bool) {
	m.loseNodeMatch(nodeID, func(*nodeChan) bool { return true }, gone)
}

// loseNodeMatch is loseNode when match accepts the node's link, nil when it
// has none, checked under the same lock as the removal. A lost link is
// reported on Paths with an empty Via.
func (m *E2EClient) loseNodeMatch(nodeID string, match func(*nodeChan) bool, gone bool) {
	m.mu.Lock()
	nc := m.linkLocked(nodeID)
	if !match(nc) {
		m.mu.Unlock()
		return
	}
	if nc != nil {
		m.dropNodeLocked(nc)
	} else {
		m.forgetNodeLocked(nodeID)
	}
	if a := m.opening[nodeID]; a != nil {
		select {
		case <-a.abort:
		default:
			close(a.abort)
		}
	}
	// A seq gap still recovering is over: what its links held is dropped.
	var gapHolders []gapHolder
	if g := m.gapLocked(nodeID); g != nil {
		gapHolders = g.holders
		m.clearGapLocked(nodeID)
	}
	var events []registry.Event
	if gone {
		if t := m.offlineTimers[nodeID]; t != nil {
			t.Stop()
			delete(m.offlineTimers, nodeID)
		}
		sessions := m.nodeSessions[nodeID]
		delete(m.nodeSessions, nodeID)
		delete(m.reopens, nodeID)
		for _, s := range sessions {
			events = append(events, registry.Event{Type: registry.EventRemoved, Session: s})
		}
	} else {
		events = m.markOfflineLocked(nodeID)
	}
	m.mu.Unlock()
	for _, h := range gapHolders {
		h.nc.hold.end(h.gen, nil)
	}
	if nc != nil {
		if g := nc.sess.Load().prior.Load(); g != nil {
			g.abandon()
		}
		nc.close()
	}
	m.emitSessionEvents(events)
}

// markOfflineLocked marks nodeID's sessions offline and returns the events
// that report it; the ones the node does not report again are swept once the
// grace window passes. The caller holds m.mu.
func (m *E2EClient) markOfflineLocked(nodeID string) []registry.Event {
	var events []registry.Event
	sessions := m.nodeSessions[nodeID]
	for id, s := range sessions {
		s.Offline = true
		sessions[id] = s
		events = append(events, registry.Event{Type: registry.EventUpdated, Session: s})
	}
	if t := m.offlineTimers[nodeID]; t != nil {
		t.Stop()
		delete(m.offlineTimers, nodeID)
	}
	if len(sessions) > 0 {
		m.offlineTimers[nodeID] = time.AfterFunc(m.offlineGrace, func() { m.sweepOfflineNode(nodeID) })
	}
	return events
}

// sweepOfflineNode drops the sessions still marked offline when the grace window
// expires. A session the node re-reported after coming back is no longer marked,
// so it survives — no timer cancellation needed.
func (m *E2EClient) sweepOfflineNode(nodeID string) {
	m.mu.Lock()
	delete(m.offlineTimers, nodeID)
	sessions := m.nodeSessions[nodeID]
	var events []registry.Event
	for id, s := range sessions {
		if !s.Offline {
			continue
		}
		delete(sessions, id)
		events = append(events, registry.Event{Type: registry.EventRemoved, Session: s})
	}
	if len(sessions) == 0 {
		delete(m.nodeSessions, nodeID)
	}
	m.mu.Unlock()
	m.emitSessionEvents(events)
}

// trackSessionEventLocked mirrors an already-stamped session.event so the client can
// synthesize the offline/removal events for these sessions later. The caller
// holds mu.
func (m *E2EClient) trackSessionEventLocked(nodeID string, ev registry.Event) {
	if ev.Type == registry.EventRemoved {
		if sessions := m.nodeSessions[nodeID]; sessions != nil {
			delete(sessions, ev.Session.ID)
			if len(sessions) == 0 {
				delete(m.nodeSessions, nodeID)
			}
		}
		return
	}
	sessions := m.nodeSessions[nodeID]
	if sessions == nil {
		sessions = map[string]session.Session{}
		m.nodeSessions[nodeID] = sessions
	}
	sessions[ev.Session.ID] = ev.Session
}

// emitSessionEvents pushes synthesized session.events onto the event stream, with
// the same drop-on-stalled-consumer policy as relayed ones. It runs only for a
// node that had a channel, so m.peer is set (opens wait on m.ready).
func (m *E2EClient) emitSessionEvents(events []registry.Event) {
	for _, ev := range events {
		b, err := json.Marshal(ev)
		if err != nil {
			continue
		}
		m.emit(api.Notification{Method: api.MethodSessionEvent, Params: b})
	}
}

// buildChainHashSet parses chainBytes and returns the set of all entry hashes
// present in the linear chain (every position from genesis through head). Returns
// nil, nil when chainBytes is empty (no chain yet). Returns nil and a non-nil error
// when the bytes cannot be parsed; callers must handle that case explicitly rather
// than treating it as "consistent".
func buildChainHashSet(chainBytes []byte) (map[string]bool, error) {
	if len(chainBytes) == 0 {
		return nil, nil
	}
	entries, err := trustlog.UnmarshalChain(chainBytes)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, nil
	}
	known := make(map[string]bool, len(entries))
	for i := range entries {
		known[string(trustlog.HashEntry(&entries[i]))] = true
	}
	return known, nil
}

// checkTipConsistency cross-checks each connected node's authenticated tip against the
// current resolved trust-log chain. A tip not present in the client's linear chain
// history is tracked per-node: if the same unreconciled tip persists for
// tipMissThreshold consecutive ticks (meaning it cannot be attributed to propagation
// lag, which reconciles on the next pull), equivocation is flagged. A tip that appears
// in the chain on any tick resets that node's miss streak. Tips for nodes not currently
// connected are skipped (belt-and-suspenders: a legitimate fork that orphans an offline
// node's cached tip must not trigger the flag). No-op when the trust store is absent or
// the chain is empty.
func (m *E2EClient) checkTipConsistency() {
	if m.trust == nil {
		return
	}
	chainBytes, tip := m.trust.BytesAndTip()
	if len(chainBytes) == 0 {
		return // not yet synced; nothing to compare
	}
	m.checkTipConsistencyWithChain(chainBytes, tip)
}

// checkTipConsistencyWithChain is the inner implementation of checkTipConsistency,
// exposed for testing with caller-supplied chain bytes and tip (both from a single
// BytesAndTip snapshot, or test-supplied, including corrupt bytes to verify the
// parse-failure skip path).
// The resolved chain is parsed once per tick (cached, keyed on the trust-log tip);
// when the chain bytes cannot be parsed the tick is skipped entirely — miss state and
// the equivocation flag are left untouched, avoiding both a false positive and a
// spurious miss-streak reset.
func (m *E2EClient) checkTipConsistencyWithChain(chainBytes, tip []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.authTip) == 0 {
		return // no tips yet: skip the chain parse/hash entirely
	}
	// Parse the resolved chain once per tick; cache keyed on the trust-log tip so
	// the expensive UnmarshalChain+hash is skipped when the chain has not advanced.
	known := m.knownSet
	if known == nil || !bytes.Equal(tip, m.knownSetTip) {
		var err error
		known, err = buildChainHashSet(chainBytes)
		if err != nil {
			// Unparseable chain: cannot evaluate consistency this tick. Leave miss
			// state and equivocation flag untouched to avoid a false positive or a
			// spurious miss-streak reset.
			log.Printf("client: warn: resolved chain unparseable, skipping tip consistency check: %v", err)
			return
		}
		m.knownSet = known
		m.knownSetTip = tip
	}
	if known == nil {
		return // no chain yet; cannot compare
	}
	// Build the set of currently connected identity pubs so we can skip tips from
	// nodes that have gone offline or been de-rostered.
	connected := make(map[string]bool, len(m.nodes))
	for _, nc := range m.linksLocked() {
		connected[string(nc.identityPub)] = true
	}
	for key, tipBytes := range m.authTip {
		// Belt-and-suspenders: skip tips for nodes that WERE connected (had an open
		// channel) but are no longer connected. A legitimate fork that orphans an
		// offline node's stale cached tip must not accumulate misses and trigger the
		// flag. Nodes that reported a tip but were NEVER connected are still checked.
		if m.everConnected[key] && !connected[key] {
			continue
		}
		if len(tipBytes) == 0 {
			delete(m.tipMiss, key) // no tip yet: clear any prior miss
			continue
		}
		if known[string(tipBytes)] {
			delete(m.tipMiss, key) // tip reconciled: reset miss streak
			continue
		}
		// Tip not in resolved chain: track per-node consecutive misses.
		ms := m.tipMiss[key]
		if ms == nil || !bytes.Equal(ms.tip, tipBytes) {
			// Different tip than the recorded miss (or first miss): start fresh.
			ms = &tipMissState{tip: append([]byte(nil), tipBytes...), misses: 1}
			m.tipMiss[key] = ms
		} else {
			ms.misses++
		}
		if ms.misses >= tipMissThreshold && !m.equivocation {
			log.Printf("client: equivocation detected — node tip diverges from resolved chain: key=%x tip=%x", []byte(key), tipBytes)
			m.equivocation = true
		}
	}
}

// Equivocation reports whether the client has detected a trust-log equivocation:
// one or more nodes reported a tip over its authenticated channel that could not be
// reconciled with the client's resolved chain after a pull. Once set, this flag is
// never cleared — equivocation evidence persists for the lifetime of the client session.
func (m *E2EClient) Equivocation() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.equivocation
}

// authTipEntry returns the tip learned over the authenticated channel for the
// given identity public key and whether an entry exists. Test-only in intent.
func (m *E2EClient) authTipEntry(identityPub []byte) ([]byte, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	tip, ok := m.authTip[string(identityPub)]
	return append([]byte(nil), tip...), ok
}
