package node

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/backoff"
	"github.com/MunifTanjim/argus/internal/e2e"
	"github.com/MunifTanjim/argus/internal/tailnet"
)

const peerHandshakeTimeout = 10 * time.Second

// peerCallTimeout bounds one call on a peer channel.
const peerCallTimeout = 30 * time.Second

// A relay peer channel retries a direct link after peerUpgradeInterval; each
// failure doubles the wait, up to peerUpgradeMax.
const (
	peerUpgradeInterval = 60 * time.Second
	peerUpgradeMax      = 10 * time.Minute
)

// peerTiming lets a test shorten one node's peer channel timings; a zero
// field keeps the default. A test sets it before the node opens a peer
// channel.
type peerTiming struct {
	call, setup, upgradeInterval, upgradeMax time.Duration
}

func orDefault(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// peerSetupTimeout bounds identify and resume together on a peer channel just
// opened on via: no longer than opening that link may take, so a target that
// stops answering after the open costs no more than one that never answers.
func (t peerTiming) peerSetupTimeout(via string) time.Duration {
	if t.setup > 0 {
		return t.setup
	}
	if via == api.ViaTCP {
		return tailnet.DirectDialTimeout
	}
	return peerHandshakeTimeout
}

// peerSpawnTimeoutFactor scales the call timeout for orch.session.spawn: a spawn
// can create a worktree and start an agent, which takes longer than a call.
const peerSpawnTimeoutFactor = 4

var (
	errPeerOffline     = errors.New("peer node offline")
	errPeerChanClosed  = errors.New("peer channel closed")
	errPeerCallTimeout = errors.New("call timeout")
)

func offline(nodeID string) error {
	return fmt.Errorf("node %s is offline: %w", nodeID, errPeerOffline)
}

// peerPool holds the relay channels this node opened to other nodes over one
// gateway uplink: one channel per peer node, opened on first use. It is the
// initiator side; channels other nodes open to this node belong to the
// relayResponder.
type peerPool struct {
	d      *Node
	peer   atomic.Pointer[api.Peer]
	ctx    context.Context // cancelled by closeAll
	cancel context.CancelFunc
	nextID atomic.Uint64

	mu     sync.Mutex
	byNode map[string]*peerChan // opening or open
	byChan map[string]*peerChan // chan_id assigned
	closed bool

	userspaceLogged sync.Map // node id -> true once the userspace-mode warning was logged

	onFallback    func()              // test hook: runs once a dropped direct channel is replaced, before the relay open
	onCallPicked  func(pc *peerChan)  // test hook: runs once call has picked pc, before it sends
	onUpgradeWait func(time.Duration) // test hook: runs as upgradeLoop starts or restarts a wait
}

// peerChan is one channel to a peer node, on the relay or on its own direct
// link.
type peerChan struct {
	nodeID string
	uplink uint64         // the roster's uplink count for nodeID when pc was created
	chanID string         // set under pool.mu once relay.open returns
	init   *e2e.Initiator // E2EE relay only; set under pool.mu before msg1 is sent
	out    *api.Peer      // the uplink, or pc's own direct link; set under pool.mu with chanID
	via    string         // api.ViaGateway or api.ViaTCP; set under pool.mu with chanID
	hs     chan error     // handshake result, buffered 1
	ready  chan struct{}  // closed when the open finishes; err is then set
	gone   chan struct{}  // closed once pc leaves the pool
	reset  chan struct{}  // restarts upgradeLoop's backoff; buffered 1
	wake   chan struct{}  // ends upgradeLoop's wait at once; buffered 1
	err    error
	ch     atomic.Pointer[api.Channel]

	removed bool // pc left the pool; guarded by pool.mu

	// token resumes the target's session for this channel on another link.
	// It is set before pc is installed and read by the goroutine that
	// replaces pc.
	token string

	seqMu    sync.Mutex
	resuming bool   // a channel.resume on pc awaits its reply; guarded by seqMu
	resumeID uint64 // that channel.resume's request id; guarded by seqMu
	lastSeq  uint64 // last notification seq seen on pc's session; guarded by seqMu

	warnedUnnumbered atomic.Bool // an unnumbered notification on pc was warned about

	sendMu   sync.Mutex                // serializes Seal+SendRawFrame so enc nonce order == wire order
	decFails int                       // read loop only
	pending  map[uint64]chan peerReply // guarded by pool.mu
	drained  chan struct{}             // closed once pending empties while retiring; guarded by pool.mu
}

type peerReply struct {
	result []byte
	rpcErr *api.RPCError
	enc    api.Encoding
	err    error
}

func (d *Node) newPeerPool() *peerPool {
	ctx, cancel := context.WithCancel(context.Background())
	return &peerPool{
		d:      d,
		ctx:    ctx,
		cancel: cancel,
		byNode: map[string]*peerChan{},
		byChan: map[string]*peerChan{},
	}
}

// call sends method to nodeID on this node's channel to it, opening the channel
// first if needed, and decodes the result into out (which may be nil). A nil
// pool (no uplink) reports the node offline.
func (p *peerPool) call(ctx context.Context, nodeID, method string, params, out any) error {
	if p == nil {
		return offline(nodeID)
	}
	peer := p.peer.Load()
	if nd, ok := p.d.roster.get(nodeID); !ok || !nd.Online || peer == nil {
		return offline(nodeID)
	}
	_, raw, err := api.EncodeParams(method, params, false)
	if err != nil {
		return err
	}
	pc, id, replyCh, err := p.pick(ctx, nodeID)
	if err != nil {
		return err
	}
	if p.onCallPicked != nil {
		p.onCallPicked(pc)
	}
	return p.roundTrip(ctx, pc, id, replyCh, method, raw, out)
}

// callOn sends method on pc itself, whether or not pc is the node's channel.
func (p *peerPool) callOn(ctx context.Context, pc *peerChan, method string, params, out any) error {
	p.mu.Lock()
	id, replyCh, err := p.addPendingLocked(pc)
	p.mu.Unlock()
	if err != nil {
		return err
	}
	return p.roundTripParams(ctx, pc, id, replyCh, method, params, out)
}

// roundTripParams is roundTrip for params not yet encoded; a call whose
// params fail to encode is forgotten.
func (p *peerPool) roundTripParams(ctx context.Context, pc *peerChan, id uint64, replyCh chan peerReply, method string, params, out any) error {
	_, raw, err := api.EncodeParams(method, params, false)
	if err != nil {
		p.forget(pc, id)
		return err
	}
	return p.roundTrip(ctx, pc, id, replyCh, method, raw, out)
}

// pick returns nodeID's open channel with a call already counted on it, so a
// retire that runs once the pick is made waits for the call.
func (p *peerPool) pick(ctx context.Context, nodeID string) (*peerChan, uint64, chan peerReply, error) {
	for {
		if _, err := p.channel(ctx, nodeID); err != nil {
			return nil, 0, nil, err
		}
		p.mu.Lock()
		pc := p.byNode[nodeID]
		if pc != nil && isClosed(pc.ready) && pc.err == nil {
			id, replyCh, err := p.addPendingLocked(pc)
			p.mu.Unlock()
			return pc, id, replyCh, err
		}
		p.mu.Unlock()
		// The channel that opened left the pool or was replaced meanwhile:
		// wait for the node's current channel.
	}
}

func isClosed(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

// addPendingLocked counts a call on pc and returns its id and reply channel.
// The caller holds p.mu.
func (p *peerPool) addPendingLocked(pc *peerChan) (uint64, chan peerReply, error) {
	if pc.removed || p.byChan[pc.chanID] != pc {
		return 0, nil, fmt.Errorf("node %s: %w", pc.nodeID, errPeerChanClosed)
	}
	id := p.nextID.Add(1)
	replyCh := make(chan peerReply, 1)
	pc.pending[id] = replyCh
	return id, replyCh, nil
}

// roundTrip sends call id, already counted on pc, and waits for its reply.
func (p *peerPool) roundTrip(ctx context.Context, pc *peerChan, id uint64, replyCh chan peerReply, method string, raw []byte, out any) error {
	nodeID := pc.nodeID
	idRaw := json.RawMessage(strconv.FormatUint(id, 10))
	pc.sendMu.Lock()
	frame, err := pc.ch.Load().SealRequestFrame(api.EncodingJSON, &idRaw, method, nodeID, raw)
	if err == nil {
		err = pc.out.SendRawFrame(api.EncodingJSON, frame)
	}
	pc.sendMu.Unlock()
	if err != nil {
		p.drop(pc)
		return fmt.Errorf("node %s: send %s: %w", nodeID, method, err)
	}

	timeout := orDefault(p.d.peerTiming.call, peerCallTimeout)
	if method == api.MethodOrchSessionSpawn {
		timeout *= peerSpawnTimeoutFactor
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case reply := <-replyCh:
		if reply.err != nil {
			return fmt.Errorf("node %s: %s: %w", nodeID, method, reply.err)
		}
		if reply.rpcErr != nil {
			return reply.rpcErr
		}
		if out == nil || len(reply.result) == 0 {
			return nil
		}
		return reply.enc.Unmarshal(reply.result, out)
	case <-ctx.Done():
		p.forget(pc, id)
		return ctx.Err()
	case <-timer.C:
		// Only this call fails: a slow handler says nothing about the channel,
		// which other calls may be sharing.
		p.forget(pc, id)
		return fmt.Errorf("node %s: %s: %w", nodeID, method, errPeerCallTimeout)
	}
}

// channel returns the open channel to nodeID. Concurrent callers share one
// in-flight open.
func (p *peerPool) channel(ctx context.Context, nodeID string) (*peerChan, error) {
	pc, err := p.start(nodeID, true)
	if err != nil {
		return nil, err
	}
	select {
	case <-pc.ready:
		if pc.err != nil {
			return nil, pc.err
		}
		return pc, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// start returns nodeID's channel, beginning its open when there is none. The
// open tries a direct link first when direct is set, then the relay.
func (p *peerPool) start(nodeID string, direct bool) (*peerChan, error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, offline(nodeID)
	}
	pc := p.byNode[nodeID]
	owner := pc == nil
	if owner {
		pc = p.newChan(nodeID, p.d.roster.uplink(nodeID))
		p.byNode[nodeID] = pc
	}
	p.mu.Unlock()
	if owner {
		go p.run(pc, direct, nil)
	}
	return pc, nil
}

// run opens pc, a channel just added to the pool, resumes from's session on
// it when from is set, and then keeps it on the best link. The open is shared,
// so it runs on the pool's context, not a caller's, and every caller waits for
// it only as long as its own context allows.
func (p *peerPool) run(pc *peerChan, direct bool, from *peerChan) {
	pc.err = p.open(pc, direct)
	if pc.err != nil {
		p.drop(pc)
	} else {
		pc.err = p.setup(pc, from)
	}
	close(pc.ready)
	if pc.err == nil {
		p.watchLink(pc)
	}
}

func (p *peerPool) newChan(nodeID string, uplink uint64) *peerChan {
	return &peerChan{
		nodeID:  nodeID,
		uplink:  uplink,
		hs:      make(chan error, 1),
		ready:   make(chan struct{}),
		reset:   make(chan struct{}, 1),
		wake:    make(chan struct{}, 1),
		gone:    make(chan struct{}),
		pending: map[uint64]chan peerReply{},
	}
}

// target returns nodeID's roster entry and, with E2EE, its identity key, once
// the checks every open runs have passed.
func (p *peerPool) target(nodeID string) (api.NodeDescriptor, []byte, error) {
	nd, ok := p.d.roster.get(nodeID)
	if !ok || !nd.Online || p.peer.Load() == nil {
		return nd, nil, offline(nodeID)
	}
	if !p.d.e2ee {
		return nd, nil, nil
	}
	pub, err := base64.StdEncoding.DecodeString(nd.IdentityPubKey)
	if err != nil || len(pub) == 0 {
		return nd, nil, fmt.Errorf("node %s has no usable identity key", nodeID)
	}
	// The key comes from the gateway's roster. In locked mode the gateway is
	// not trusted, so the key must be one the trust log authorizes.
	if p.d.rejectsChannels() {
		return nd, nil, fmt.Errorf("node %s: this node is quarantined and opens no channels", nodeID)
	}
	if !p.d.keyAuthorized(pub) {
		return nd, nil, fmt.Errorf("node %s: identity key is not authorized by the trust log", nodeID)
	}
	return nd, pub, nil
}

// open opens pc on a direct link to the node when direct is set and one is
// reachable, else on the relay.
func (p *peerPool) open(pc *peerChan, direct bool) error {
	nd, pub, err := p.target(pc.nodeID)
	if err != nil {
		return err
	}
	if direct {
		err := p.dialDirect(pc, nd)
		if err == nil {
			return nil
		}
		if !errors.Is(err, api.ErrNoDirect) {
			p.d.log.Debug("direct peer link unavailable; using the relay", "node", pc.nodeID, "err", err)
		}
	}
	return p.openRelay(pc, pub)
}

// openRelay runs relay.open and, with E2EE, the Noise initiator handshake
// with pub.
func (p *peerPool) openRelay(pc *peerChan, pub []byte) error {
	ctx, cancel := context.WithTimeout(p.ctx, peerHandshakeTimeout)
	defer cancel()
	peer := p.peer.Load()
	if peer == nil {
		return offline(pc.nodeID)
	}
	var res api.RelayOpenResult
	if err := peer.CallContext(ctx, api.MethodRelayOpen, api.RelayOpenParams{NodeID: pc.nodeID}, &res); err != nil {
		var rpcErr *api.RPCError
		if errors.As(err, &rpcErr) && strings.HasPrefix(rpcErr.Message, "unknown node") {
			return offline(pc.nodeID)
		}
		if nd, ok := p.d.roster.get(pc.nodeID); !ok || !nd.Online {
			return offline(pc.nodeID)
		}
		return fmt.Errorf("node %s: relay.open: %w", pc.nodeID, err)
	}
	if !p.d.e2ee {
		pc.ch.Store(api.NewPlainChannel(res.ChanID))
		return p.registerRelay(pc, peer, res.ChanID, nil)
	}
	init, msg1, err := e2e.NewInitiator(p.d.identity, pub, api.ChannelPrologue(pc.nodeID, res.ChanID))
	if err != nil {
		p.releaseChan(res.ChanID)
		return fmt.Errorf("node %s: handshake: %w", pc.nodeID, err)
	}
	if err := p.registerRelay(pc, peer, res.ChanID, init); err != nil {
		return err
	}
	frame, err := api.MarshalHandshakeFrame(res.ChanID, msg1)
	if err == nil {
		err = peer.SendRawFrame(api.EncodingJSON, frame)
	}
	if err != nil {
		return fmt.Errorf("node %s: handshake: %w", pc.nodeID, err)
	}
	select {
	case err := <-pc.hs:
		if err != nil {
			return fmt.Errorf("node %s: handshake: %w", pc.nodeID, err)
		}
		return nil
	case <-pc.gone:
		return fmt.Errorf("node %s: handshake: %w", pc.nodeID, errPeerChanClosed)
	case <-peer.Done():
		return fmt.Errorf("node %s: handshake: uplink closed", pc.nodeID)
	case <-ctx.Done():
		return fmt.Errorf("node %s: handshake timeout", pc.nodeID)
	}
}

// registerRelay registers pc as a relay channel on the uplink. A channel the
// pool dropped meanwhile is released on the gateway.
func (p *peerPool) registerRelay(pc *peerChan, uplink *api.Peer, chanID string, init *e2e.Initiator) error {
	err := p.register(pc, chanID, init, uplink, api.ViaGateway)
	if errors.Is(err, errPeerChanClosed) {
		p.releaseChan(chanID)
	}
	return err
}

// register records pc under its chan_id, with the link it travels on, so
// onFrame can route to it.
func (p *peerPool) register(pc *peerChan, chanID string, init *e2e.Initiator, out *api.Peer, via string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return offline(pc.nodeID)
	}
	if pc.removed {
		return fmt.Errorf("node %s: %w", pc.nodeID, errPeerChanClosed)
	}
	pc.chanID = chanID
	pc.init = init
	pc.out = out
	pc.via = via
	p.byChan[chanID] = pc
	return nil
}

func (p *peerPool) owns(chanID string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, ok := p.byChan[chanID]
	return ok
}

// onFrame handles a relay frame on a channel this node opened. It runs on the
// uplink read loop so decrypt order matches wire order. A direct channel takes
// frames only from its own link.
func (p *peerPool) onFrame(f api.RelayFrame) {
	p.mu.Lock()
	pc := p.byChan[f.Route.ChanID]
	direct := pc != nil && pc.via == api.ViaTCP
	p.mu.Unlock()
	if pc == nil || direct {
		return
	}
	if f.Method == api.MethodE2EHandshake {
		if pc.init == nil || pc.ch.Load() != nil {
			return
		}
		err := p.finishHandshake(pc, f)
		select {
		case pc.hs <- err:
		default:
		}
		return
	}
	p.frame(pc, f)
}

// frame opens a frame on pc's link and hands a response to its waiting call.
// It runs on that link's read loop.
func (p *peerPool) frame(pc *peerChan, f api.RelayFrame) {
	ch := pc.ch.Load()
	if ch == nil {
		return // frame before the handshake completed
	}
	if f.ID == nil || f.Method != "" {
		// Notifications and stray requests are not
		// consumed here, but are still opened to keep the dec nonce in step.
		if _, err := ch.OpenParams(f); err != nil {
			p.decryptFailed(pc)
			return
		}
		pc.decFails = 0
		if f.ID == nil {
			p.noted(pc, f)
		}
		return
	}
	result, rpcErr, err := ch.OpenResponse(f)
	if err != nil {
		p.decryptFailed(pc)
		return
	}
	pc.decFails = 0
	id, err := strconv.ParseUint(string(*f.ID), 10, 64)
	if err != nil {
		return
	}
	// The resume reply, read here in wire order, says which session the
	// notifications after it belong to.
	pc.resumeReplied(id, rpcErr == nil)
	p.mu.Lock()
	waiter := pc.pending[id]
	p.donePendingLocked(pc, id)
	p.mu.Unlock()
	if waiter != nil {
		waiter <- peerReply{result: result, rpcErr: rpcErr, enc: f.Enc}
	}
}

// noted records notification f's sequence number as seen. Notifications on pc
// before its resume reply belong to the session pc is leaving and are skipped.
func (p *peerPool) noted(pc *peerChan, f api.RelayFrame) {
	seq := f.Route.Seq
	if seq == 0 {
		// Warn once per channel; a peer that numbers nothing would warn on
		// every frame.
		log := p.d.log.Debug
		if pc.warnedUnnumbered.CompareAndSwap(false, true) {
			log = p.d.log.Warn
		}
		log("dropping unnumbered notification on a resumable peer channel", "node", pc.nodeID, "chan", pc.chanID, "method", f.Method)
		return
	}
	pc.seqMu.Lock()
	if !pc.resuming && seq > pc.lastSeq {
		pc.lastSeq = seq
	}
	pc.seqMu.Unlock()
}

// startResumeFor skips pc's notifications until the reply to call id, a
// channel.resume, and returns the seq to resume after: from's last.
func (pc *peerChan) startResumeFor(from *peerChan, id uint64) uint64 {
	from.seqMu.Lock()
	last := from.lastSeq
	from.seqMu.Unlock()
	pc.seqMu.Lock()
	pc.resuming = true
	pc.resumeID = id
	pc.lastSeq = last
	pc.seqMu.Unlock()
	return last
}

// resumeReplied ends a resume on pc if id is its call and it still waits. A
// refused resume leaves pc on its own session, whose numbers pc has not
// tracked: resuming it from 0 resends duplicates, which are dropped.
func (pc *peerChan) resumeReplied(id uint64, ok bool) {
	pc.seqMu.Lock()
	defer pc.seqMu.Unlock()
	if !pc.resuming || pc.resumeID != id {
		return
	}
	pc.resuming = false
	if !ok {
		pc.lastSeq = 0
	}
}

func (p *peerPool) finishHandshake(pc *peerChan, f api.RelayFrame) error {
	msg2, err := api.HandshakeFromFrame(f)
	if err != nil {
		return err
	}
	sess, err := pc.init.Finish(msg2)
	if err != nil {
		return err
	}
	pc.ch.Store(api.NewChannel(f.Route.ChanID, sess))
	return nil
}

func (p *peerPool) decryptFailed(pc *peerChan) {
	if wedgeWarn(&pc.decFails) {
		p.d.log.Warn("peer channel decrypt failures, likely wedged (nonce desync)", "node", pc.nodeID, "chan", pc.chanID, "count", pc.decFails)
	}
}

// watchRoster closes the channel to a node as soon as the roster reports it
// offline or removed, until the pool is closed. It also closes a channel
// created before the node came back online, because that channel is bound to
// the node's old uplink. An online or updated event that keeps the channel
// restarts its direct-link retry backoff.
func (p *peerPool) watchRoster() {
	events, cancel := p.d.roster.subscribe()
	go func() {
		defer cancel()
		for {
			select {
			case <-p.ctx.Done():
				return
			case ev := <-events:
				p.rosterEvent(ev)
			}
		}
	}()
}

func (p *peerPool) rosterEvent(ev api.NodeEvent) {
	switch ev.Type {
	case api.NodeEventOffline, api.NodeEventRemoved, api.NodeEventOnline, api.NodeEventUpdated:
	default:
		return
	}
	p.mu.Lock()
	pc := p.byNode[ev.Node.ID]
	p.mu.Unlock()
	if pc == nil {
		return
	}
	switch {
	case ev.Type == api.NodeEventOffline || ev.Type == api.NodeEventRemoved,
		ev.Type == api.NodeEventOnline && pc.uplink != p.d.roster.uplink(ev.Node.ID):
		p.drop(pc)
	default:
		select {
		case pc.reset <- struct{}{}:
		default:
		}
	}
}

// closeChan forgets a relay channel the gateway reported closed. Its pending
// calls fail at once; the next call reopens. The gateway cannot close a direct
// channel.
func (p *peerPool) closeChan(chanID string) {
	p.mu.Lock()
	pc := p.byChan[chanID]
	direct := pc != nil && pc.via == api.ViaTCP
	p.mu.Unlock()
	if pc != nil && !direct {
		p.remove(pc)
	}
}

// drop forgets pc and releases its channel: on the gateway for a relay
// channel; remove closes a direct one.
func (p *peerPool) drop(pc *peerChan) {
	if found, chanID, via := p.remove(pc); found && chanID != "" && via == api.ViaGateway {
		p.releaseChan(chanID)
	}
}

// remove deletes pc from the pool, fails its pending calls and closes its
// direct link. It reports whether pc was still registered, its chan_id and
// its link kind.
func (p *peerPool) remove(pc *peerChan) (bool, string, string) {
	p.mu.Lock()
	found := false
	first := !pc.removed
	pc.removed = true
	chanID, via, out := pc.chanID, pc.via, pc.out
	if p.byNode[pc.nodeID] == pc {
		delete(p.byNode, pc.nodeID)
		found = true
	}
	if chanID != "" && p.byChan[chanID] == pc {
		delete(p.byChan, chanID)
		found = true
	}
	pending := pc.pending
	pc.pending = map[uint64]chan peerReply{}
	p.mu.Unlock()
	if first {
		close(pc.gone)
	}
	for _, w := range pending {
		w <- peerReply{err: errPeerChanClosed}
	}
	if via == api.ViaTCP {
		// A WebSocket close waits for the remote; callers include read loops.
		go out.Close()
	}
	return found, chanID, via
}

// releaseChan sends a best-effort relay.close for chanID.
func (p *peerPool) releaseChan(chanID string) {
	peer := p.peer.Load()
	if peer == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), peerHandshakeTimeout)
		defer cancel()
		_ = peer.CallContext(ctx, api.MethodRelayClose, api.RelayCloseParams{ChanID: chanID}, nil)
	}()
}

func (p *peerPool) forget(pc *peerChan, id uint64) {
	p.mu.Lock()
	p.donePendingLocked(pc, id)
	p.mu.Unlock()
}

// donePendingLocked drops pending call id and signals a retire waiting for
// pc's calls to drain. The caller holds p.mu.
func (p *peerPool) donePendingLocked(pc *peerChan, id uint64) {
	delete(pc.pending, id)
	if len(pc.pending) == 0 && pc.drained != nil {
		close(pc.drained)
		pc.drained = nil
	}
}

// closeAll fails every pending call and empties the pool. Called when the
// uplink ends; the pool is not reused.
func (p *peerPool) closeAll() {
	p.mu.Lock()
	p.closed = true
	chans := make([]*peerChan, 0, len(p.byNode)+len(p.byChan))
	for _, pc := range p.byNode {
		chans = append(chans, pc)
	}
	for _, pc := range p.byChan {
		chans = append(chans, pc)
	}
	p.mu.Unlock()
	p.cancel()
	for _, pc := range chans {
		p.remove(pc)
	}
}

// watchLink keeps an open channel on the best link until it leaves the pool:
// a direct channel falls back to the relay when its link drops, and a relay
// channel retries a direct link with backoff.
func (p *peerPool) watchLink(pc *peerChan) {
	if pc.via == api.ViaTCP {
		p.holdDirect(pc)
	} else {
		p.upgradeLoop(pc)
	}
}

// holdDirect waits for pc's direct link to end. A link that drops while pc is
// still the node's channel fails its calls and falls back to the relay at
// once; a channel the pool removed (roster, trust, uplink close) does not.
func (p *peerPool) holdDirect(pc *peerChan) {
	select {
	case <-pc.out.Done():
	case <-pc.gone:
		return
	}
	// The relay channel takes pc's place in one step, so a call arriving now
	// waits for it instead of opening its own channel and redialing the link
	// that just dropped.
	p.mu.Lock()
	var next *peerChan
	if p.byNode[pc.nodeID] == pc && !pc.removed && !p.closed {
		next = p.newChan(pc.nodeID, p.d.roster.uplink(pc.nodeID))
		p.byNode[pc.nodeID] = next
	}
	p.mu.Unlock()
	p.remove(pc)
	if next == nil {
		return
	}
	if p.onFallback != nil {
		p.onFallback()
	}
	p.d.log.Info("direct peer link dropped; falling back to the relay", "node", pc.nodeID)
	go p.run(next, false, pc)
}

// upgradeLoop retries a direct link for pc, a relay channel, while it stays
// the node's channel, waiting peerUpgradeInterval before the first try and
// twice as long after each failure, up to peerUpgradeMax. A roster event
// for the node restarts the wait (rosterEvent). On success the direct channel
// resumes pc's session and replaces pc, which closes once its pending calls
// finish. Calls keep going to pc until then.
func (p *peerPool) upgradeLoop(pc *peerChan) {
	t := p.d.peerTiming
	wait := backoff.New(orDefault(t.upgradeInterval, peerUpgradeInterval), orDefault(t.upgradeMax, peerUpgradeMax))
	for {
		if !p.upgradeWait(pc, wait) {
			return
		}
		if !p.isCurrent(pc) {
			return
		}
		nd, _, err := p.target(pc.nodeID)
		if err != nil {
			continue
		}
		next := p.newChan(pc.nodeID, pc.uplink)
		if err := p.dialDirect(next, nd); err != nil {
			if !errors.Is(err, api.ErrNoDirect) {
				p.d.log.Debug("direct peer link unavailable; staying on the relay", "node", pc.nodeID, "err", err)
			}
			continue
		}
		if err := p.setup(next, pc); err != nil {
			next.err = err
			close(next.ready)
			continue
		}
		close(next.ready)
		if !p.replace(pc, next) {
			p.remove(next)
			return
		}
		p.d.log.Info("peer channel moved to a direct link", "node", pc.nodeID)
		go p.retire(pc)
		p.holdDirect(next)
		return
	}
}

// upgradeWait waits out wait's next delay, restarting it from the base on a
// reset of pc. It reports false once pc leaves the pool or the pool closes.
func (p *peerPool) upgradeWait(pc *peerChan, wait *backoff.Backoff) bool {
	d := wait.Next()
	if p.onUpgradeWait != nil {
		p.onUpgradeWait(d)
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	for {
		select {
		case <-timer.C:
			return true
		case <-pc.wake:
			return true
		case <-pc.reset:
			wait.Restart()
			d = wait.Next()
			if p.onUpgradeWait != nil {
				p.onUpgradeWait(d)
			}
			timer.Reset(d)
		case <-pc.gone:
			return false
		case <-p.ctx.Done():
			return false
		}
	}
}

func (p *peerPool) isCurrent(pc *peerChan) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return !p.closed && p.byNode[pc.nodeID] == pc
}

// replace makes next the node's channel in place of old, only while old still
// is.
func (p *peerPool) replace(old, next *peerChan) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || next.removed || p.byNode[old.nodeID] != old {
		return false
	}
	p.byNode[old.nodeID] = next
	return true
}

// retire releases pc, a replaced channel, once its pending calls finish; each
// ends by its own timeout. Their replies still route to it meanwhile.
func (p *peerPool) retire(pc *peerChan) {
	p.mu.Lock()
	var drained chan struct{}
	if len(pc.pending) > 0 {
		drained = make(chan struct{})
		pc.drained = drained
	}
	p.mu.Unlock()
	if drained != nil {
		select {
		case <-drained:
		case <-pc.gone:
			return
		}
	}
	p.drop(pc)
}

// setup identifies on pc, a channel just opened, and then resumes from's
// session on it when from is set, all within peerSetupTimeout. A resume
// without a reply leaves unknown which session the target put on pc, so pc
// is dropped and the error returned.
func (p *peerPool) setup(pc, from *peerChan) error {
	ctx, cancel := context.WithTimeout(p.ctx, p.d.peerTiming.peerSetupTimeout(pc.via))
	defer cancel()
	p.identify(ctx, pc)
	if from == nil {
		return nil
	}
	if err := p.resumeFrom(ctx, pc, from); err != nil {
		p.drop(pc)
		return err
	}
	return nil
}

// identify declares resume on pc, a channel just opened, and keeps the resume
// token the target returns. A channel without a token works but cannot be
// resumed.
func (p *peerPool) identify(ctx context.Context, pc *peerChan) {
	var res api.IdentifyResult
	if err := p.callOn(ctx, pc, api.MethodNodeIdentify, api.IdentifyParams{Capabilities: &api.PeerCapabilities{Resume: true}}, &res); err != nil {
		p.d.log.Debug("peer channel identify failed", "node", pc.nodeID, "err", err)
		return
	}
	pc.token = res.ResumeToken
}

// resumeFrom moves the target's session for from onto pc. If the target
// refuses, pc keeps its own session: a peer channel carries requests only, so
// there is nothing to rebuild. It fails when no reply says which happened.
func (p *peerPool) resumeFrom(ctx context.Context, pc, from *peerChan) error {
	if from.token == "" || pc.token == "" {
		return nil
	}
	p.mu.Lock()
	id, replyCh, err := p.addPendingLocked(pc)
	p.mu.Unlock()
	if err != nil {
		return err
	}
	last := pc.startResumeFor(from, id)
	var res api.ChannelResumeResult
	err = p.roundTripParams(ctx, pc, id, replyCh, api.MethodChannelResume, api.ChannelResumeParams{Token: from.token, LastSeq: last}, &res)
	if err != nil {
		pc.resumeReplied(id, false)
		var rpcErr *api.RPCError
		if !errors.As(err, &rpcErr) {
			p.d.log.Debug("peer session resume got no reply; closing the new link", "node", pc.nodeID, "err", err)
			return fmt.Errorf("node %s: resume: %w", pc.nodeID, err)
		}
		p.d.log.Debug("peer session resume refused; keeping the new link's session", "node", pc.nodeID, "err", err)
		return nil
	}
	pc.token = res.Token
	return nil
}

// dropDirect closes the link of every direct channel without a close
// handshake. Each channel falls back to the relay as on a remote drop.
func (p *peerPool) dropDirect() {
	p.mu.Lock()
	var links []*api.Peer
	for _, pc := range p.byChan {
		if pc.via == api.ViaTCP && pc.out != nil {
			links = append(links, pc.out)
		}
	}
	p.mu.Unlock()
	for _, l := range links {
		_ = l.Abort()
	}
}

// wakeUpgrades ends the backoff wait of every relay channel, so each retries
// its direct link now.
func (p *peerPool) wakeUpgrades() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, pc := range p.byNode {
		if pc.via != api.ViaGateway {
			continue
		}
		select {
		case pc.wake <- struct{}{}:
		default:
		}
	}
}

// reevaluate closes direct channels whose node no longer passes the checks an
// open runs, after a trust-store or quarantine change.
func (p *peerPool) reevaluate() {
	if p == nil {
		return
	}
	p.mu.Lock()
	var direct []*peerChan
	for _, pc := range p.byChan {
		if pc.via == api.ViaTCP {
			direct = append(direct, pc)
		}
	}
	p.mu.Unlock()
	for _, pc := range direct {
		if _, _, err := p.target(pc.nodeID); err != nil {
			p.d.log.Warn("closing direct peer channel", "node", pc.nodeID, "err", err)
			p.drop(pc)
		}
	}
}
