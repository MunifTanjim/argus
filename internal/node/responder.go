package node

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/e2e"
)

// chanState is one live E2E channel this node terminates (one client <-> this node).
type chanState struct {
	// The held session carries the channel's notifications and per-link
	// state (transcript subscriptions, terminals, registry stream); reqCtx
	// names it as the notifier. ctx is the channel's life; sink is a
	// *channelNotifier.
	sessionHold
	ch           *api.Channel
	sendMu       sync.Mutex // serializes Seal+SendRawFrame so enc nonce order == wire order
	cancel       context.CancelFunc
	clientStatic []byte // Noise static public key of the authenticated client
	decFails     int    // consecutive decrypt failures; read-loop only, reset on success
	clientCBOR   atomic.Bool
	// opener is the node the gateway named as this channel's opener
	// (relay.peer_opened). Empty for client channels. With E2EE, checkPeer
	// serves the channel as a peer channel only while the opening key matches
	// that node's roster key.
	opener  string
	demoted atomic.Bool // a key mismatch for opener was logged

	// input serves the channel's requests that inOrderKey picks.
	input api.Serial

	// tokenHash is the token a client channel was admitted with: by binding on
	// a direct link, from channel.opened on a relay channel. pins is the
	// binding store holding a direct client key's pin.
	tokenHash string
	pins      *bindingStore
}

// inOrderKey picks the requests a link serves one at a time per terminal, in
// the order they came: a client sends terminal input without waiting for each
// reply, and a close must not end the PTY before that input. Each terminal
// has its own order, so a wait on one does not hold back another.
func inOrderKey(method string, enc api.Encoding, params []byte) (string, bool) {
	if method != api.MethodTerminalInput && method != api.MethodTerminalClose {
		return "", false
	}
	var p struct {
		TermID string `json:"term_id"`
	}
	_ = enc.Unmarshal(params, &p) // undecodable params share the "" order
	return p.TermID, true
}

// decryptWedgeWarnAfter is the run of consecutive decrypt failures that signals a
// likely wedged channel (dec-nonce desync). Injected garbage cannot reach it — a
// failed decrypt is dropped without advancing the nonce — only a genuine mid-stream
// frame loss sustains it.
const decryptWedgeWarnAfter = 8

// wedgeWarn reports true only on the tick the counter first hits the threshold, so a sustained wedge logs once.
func wedgeWarn(n *int) bool {
	*n++
	return *n == decryptWedgeWarnAfter
}

// relayResponder terminates E2E channels arriving over the gateway uplink: it runs
// the Noise responder handshake per chan_id, decrypts requests, dispatches them
// through the node's handlers, and seals the responses + notifications back.
type relayResponder struct {
	d            *Node
	static       e2e.KeyPair
	dispatch     api.DispatchFunc // client channels
	peerDispatch api.DispatchFunc // channels a verified peer node opened
	peer         atomic.Pointer[api.Peer]
	peers        *peerPool // channels this node opened on the same uplink

	mu         sync.Mutex
	chans      map[string]*chanState
	peerOpened map[string]peerOpened // relay.peer_opened/channel.opened not yet consumed, by chan_id

	binds *bindingStore // client keys bound to their channel's token; cleared by closeAll; nil on a direct link

	// link is what differs between the uplink (relayLink) and a direct-listener
	// connection (directLink). A direct responder admits by binding or roster
	// key, carries one p… channel, and closes a peer channel instead of
	// demoting it.
	link linkPolicy
}

// linkPolicy is the part of channel admission and lifetime that depends on
// the link a responder serves.
type linkPolicy interface {
	// acceptFrame reports whether an inbound frame may be handled at all.
	acceptFrame(f api.RelayFrame) bool
	// openChannel returns a channel for a non-handshake frame on an unknown
	// chan id, or nil to drop the frame.
	openChannel(chanID string) *chanState
	// refuse runs when a handshake is rejected.
	refuse()
	// admit decides a handshake that passed the node-wide checks: it returns
	// the opener record and admitting token hash the channel is created with.
	admit(chanID string, key []byte, opened peerOpened) (peerOpened, string, bool)
	// stillAdmitted re-checks cs once it is visible to revocations.
	stillAdmitted(cs *chanState) bool
	// handshakeDone runs once msg2 is on the wire.
	handshakeDone(cs *chanState, opened peerOpened)
	// checkPeer checks cs, a node-opened channel, on each request. It returns
	// the peer to serve cs as, "" to serve it as a client channel, and ok false
	// when cs was closed and must not be served.
	checkPeer(cs *chanState) (peer string, ok bool)
	// chanClosed runs after closeChan closed a channel.
	chanClosed()
	// recheck re-runs admission for live channels after a trust, roster, or
	// quarantine change.
	recheck()
	// remoteCBOR reports whether the far end of the link accepts CBOR frames,
	// given the client declared cbor on its channel.
	remoteCBOR(peer *api.Peer) bool
}

// peerOpened is the gateway's statement of who opened a channel, held until
// that channel's first frame. from is the opening node, "" for a client;
// tokenHash is the opener's token hash, "" from a gateway that only sends
// relay.peer_opened.
type peerOpened struct {
	from      string
	tokenHash string
	at        time.Time
}

// maxPendingPeerOpened bounds unconsumed relay.peer_opened records of each kind
// (node-opened, client-opened); past it the oldest of that kind is dropped, so
// a client holding many unused channels cannot evict a node's record. pendingPeerOpenedTTL expires a record whose channel never
// sent a frame. Losing a record only makes that channel a client channel.
const (
	maxPendingPeerOpened = 256
	pendingPeerOpenedTTL = time.Minute
)

func (d *Node) newRelayResponder(peers *peerPool) *relayResponder {
	r := &relayResponder{
		d:            d,
		peers:        peers,
		static:       d.identity,
		dispatch:     d.remoteDispatch(),
		peerDispatch: d.peerDispatch(),
		chans:        map[string]*chanState{},
		peerOpened:   map[string]peerOpened{},
		binds:        newBindingStore(d.masterTokenHash()),
	}
	r.link = relayLink{r}
	return r
}

// relayLink is the linkPolicy of the gateway uplink.
type relayLink struct{ r *relayResponder }

// acceptFrame drops p… ids: only direct links carry them.
func (l relayLink) acceptFrame(f api.RelayFrame) bool {
	return !isDirectChanID(f.Route.ChanID)
}

// isDirectChanID reports whether id names a channel of a direct client link;
// those ids start with "p".
func isDirectChanID(id string) bool {
	return strings.HasPrefix(id, "p")
}

func (l relayLink) openChannel(chanID string) *chanState {
	if l.r.d.e2ee {
		return nil
	}
	return l.r.createPlain(chanID)
}

func (l relayLink) refuse() {}

func (l relayLink) admit(_ string, _ []byte, opened peerOpened) (peerOpened, string, bool) {
	return opened, "", true
}

func (l relayLink) stillAdmitted(*chanState) bool { return true }

// handshakeDone binds a gateway-relayed client's key to its token. A
// node-opened channel never binds.
func (l relayLink) handshakeDone(cs *chanState, opened peerOpened) {
	if opened.from == "" && opened.tokenHash != "" {
		l.r.binds.bind(cs.clientStatic, opened.tokenHash)
	}
}

// checkPeer checks an E2EE channel's key against the roster: a roster key
// change for the opener demotes the live channel to client dispatch, and a
// roster entry that arrives after the handshake promotes it.
func (l relayLink) checkPeer(cs *chanState) (string, bool) {
	if cs.clientStatic != nil && !l.r.peerKeyMatches(cs.opener, cs.clientStatic) {
		if !cs.demoted.Swap(true) {
			l.r.d.log.Warn("peer channel key does not match roster; serving as client channel", "chan", cs.ch.ID(), "node", cs.opener)
		}
		return "", true
	}
	cs.demoted.Store(false)
	return cs.opener, true
}

func (l relayLink) chanClosed() {}

// recheck drops live channels whose client is no longer authorized by the
// current trust store. A nil/Disabled/local-disabled store closes nothing. It
// leaves opener alone: checkPeer re-checks a peer channel's key against the
// roster on every request, which covers a roster key change whenever it happens.
func (l relayLink) recheck() {
	r := l.r
	authorized := r.d.keyAuthorizer()
	if authorized == nil {
		return
	}
	quarantined := r.d.rejectsChannels()
	r.mu.Lock()
	type ent struct {
		id     string
		client []byte
	}
	var live []ent
	for id, cs := range r.chans {
		live = append(live, ent{id, cs.clientStatic})
	}
	r.mu.Unlock()
	for _, e := range live {
		if authorized(e.client) {
			continue
		}
		if quarantined {
			r.d.log.Warn("closing channel: node is unpinned on a locked network", "chan", e.id)
		} else {
			var fp string
			if len(e.client) >= 8 {
				fp = base64.StdEncoding.EncodeToString(e.client[:8])
			}
			r.d.log.Warn("closing channel to now-unauthorized client", "chan", e.id, "client", fp)
		}
		r.endChan(e.id)
	}
}

// remoteCBOR is the gateway's cbor declaration on this uplink.
func (l relayLink) remoteCBOR(peer *api.Peer) bool { return peer.RemoteCBOR() }

// notePeerOpened records who the gateway says opened chanID: node from, or a
// client when from is "", with tokenHash. It runs on the uplink read loop,
// before the channel's first frame.
func (r *relayResponder) notePeerOpened(chanID, from, tokenHash string) {
	if chanID == "" || (from == "" && tokenHash == "") {
		return
	}
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	fromNode := from != ""
	var oldestID string
	var oldest time.Time
	kind := 0
	for id, p := range r.peerOpened {
		if now.Sub(p.at) > pendingPeerOpenedTTL {
			delete(r.peerOpened, id)
			continue
		}
		if (p.from != "") != fromNode {
			continue
		}
		kind++
		if oldestID == "" || p.at.Before(oldest) {
			oldestID, oldest = id, p.at
		}
	}
	if kind >= maxPendingPeerOpened {
		delete(r.peerOpened, oldestID)
	}
	r.peerOpened[chanID] = peerOpened{from: from, tokenHash: tokenHash, at: now}
}

// takePeerOpened removes and returns the gateway's record of chanID's opener,
// or the zero record when there is no live one.
func (r *relayResponder) takePeerOpened(chanID string) peerOpened {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.peerOpened[chanID]
	if !ok {
		return peerOpened{}
	}
	delete(r.peerOpened, chanID)
	if time.Since(p.at) > pendingPeerOpenedTTL {
		return peerOpened{}
	}
	return p
}

// peerKeyMatches reports whether key is nodeID's identity key in the roster.
func (r *relayResponder) peerKeyMatches(nodeID string, key []byte) bool {
	nd, ok := r.d.roster.get(nodeID)
	if !ok || nd.IdentityPubKey == "" {
		return false
	}
	want, err := base64.StdEncoding.DecodeString(nd.IdentityPubKey)
	return err == nil && len(want) > 0 && bytes.Equal(want, key)
}

func (r *relayResponder) lookup(chanID string) *chanState {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.chans[chanID]
}

// onFrame handles a relay frame from a client (via the gateway) on the uplink read
// loop. It runs synchronously so per-channel decrypt order matches wire order.
func (r *relayResponder) onFrame(_ *api.Peer, f api.RelayFrame) {
	peer := r.peer.Load()
	if peer == nil {
		return // setup race: peer not stored yet; the client re-establishes
	}
	// A channel this node opened carries the peer's msg2 and responses, which
	// must not be taken for a new msg1 or a plaintext request.
	if r.peers != nil && r.peers.owns(f.Route.ChanID) {
		r.peers.onFrame(f)
		return
	}
	// Direct links carry only p… ids; the relay never does.
	if !r.link.acceptFrame(f) {
		return
	}
	if f.Method == api.MethodE2EHandshake {
		r.handshake(peer, f)
		return
	}
	cs := r.lookup(f.Route.ChanID)
	if cs == nil {
		if cs = r.link.openChannel(f.Route.ChanID); cs == nil {
			return
		}
	}
	if f.ID != nil && f.Method != "" {
		params, err := cs.ch.OpenParams(f)
		if err != nil {
			// undecryptable (tamper/desync): drop. A sustained run means the channel
			// is likely wedged; the client re-handshakes a fresh channel.
			if wedgeWarn(&cs.decFails) {
				r.d.log.Warn("channel decrypt failures, likely wedged (nonce desync)", "chan", f.Route.ChanID, "count", cs.decFails)
			}
			return
		}
		cs.decFails = 0
		// The request is taken on the read loop, so input reaches its
		// session's order counted from the moment it is read.
		ctx, req := cs.request(f.Method)
		if key, ok := inOrderKey(f.Method, f.Enc, params); ok {
			enc, id, method := f.Enc, f.ID, f.Method
			cs.input.Go(key, func() { r.serve(cs, ctx, req, enc, id, method, params) })
			return
		}
		go r.serve(cs, ctx, req, f.Enc, f.ID, f.Method, params)
	}
}

// handshake runs the Noise responder for a new channel and replies with msg2.
func (r *relayResponder) handshake(peer *api.Peer, f api.RelayFrame) {
	// Consume the gateway's opener record whatever the outcome, so a failed
	// handshake cannot leave it behind.
	opened := r.takePeerOpened(f.Route.ChanID)
	reject := r.link.refuse
	msg1, err := api.HandshakeFromFrame(f)
	if err != nil {
		reject()
		return
	}
	sess, clientStatic, msg2, err := e2e.Respond(r.static, api.ChannelPrologue(r.d.id, f.Route.ChanID), msg1)
	if err != nil {
		reject()
		return // wrong key/prologue: drop; client retries on a new chan
	}
	if r.d.rejectsChannels() {
		r.d.log.Warn("rejected client channel: node is unpinned on a locked network", "chan", f.Route.ChanID)
		reject()
		return
	}
	// Locked-mode enforcement (fail-closed): a node with a trust store accepts a
	// channel only from an authorized client identity. Open mode (nil store) skips
	// this. An empty/unsynced store authorizes no one, so it rejects all until the
	// chain arrives — the correct fail-closed posture. Enforcement is bypassed when
	// the store is Disabled() or the node's local-disable flag is set.
	if !r.d.keyAuthorized(clientStatic) {
		var fp string
		if len(clientStatic) >= 8 {
			fp = base64.StdEncoding.EncodeToString(clientStatic[:8])
		}
		r.d.log.Warn("rejected unauthorized client channel", "chan", f.Route.ChanID, "client", fp)
		reject()
		return
	}
	opened, tokenHash, ok := r.link.admit(f.Route.ChanID, clientStatic, opened)
	if !ok {
		reject()
		return
	}
	// The gateway names the opener. checkPeer also requires the opener's Noise
	// key to be that node's roster key, and serves the channel as a client
	// channel while it is not.
	// A relay client channel records the token the gateway admitted it with,
	// so a revocation can end its session; only a direct admission pins.
	chanHash := tokenHash
	if chanHash == "" && opened.from == "" {
		chanHash = opened.tokenHash
	}
	cs := r.newChanState(api.NewChannel(f.Route.ChanID, sess), append([]byte(nil), clientStatic...), opened.from, chanHash)
	r.mu.Lock()
	if _, exists := r.chans[f.Route.ChanID]; exists {
		// A channel for this id already exists (onFrame's lookup and this insert are
		// not atomic). Drop the duplicate and free its context rather than overwriting
		// — an overwrite would orphan the live channel's context until the uplink closes.
		r.mu.Unlock()
		cs.cancel()
		r.d.sessions.end(cs.sess.Load())
		return
	}
	if tokenHash != "" {
		if b := r.d.bindings(); b != nil {
			b.pin(cs.clientStatic)
			cs.pins = b
		}
	}
	r.chans[f.Route.ChanID] = cs
	r.mu.Unlock()
	// Re-check now that the channel is visible to revocations: one that ran
	// during the handshake found nothing to close.
	if !r.link.stillAdmitted(cs) {
		r.endChan(f.Route.ChanID)
		return
	}
	frame, err := api.MarshalHandshakeFrame(f.Route.ChanID, msg2)
	if err != nil {
		r.endChan(f.Route.ChanID)
		return
	}
	if err := peer.SendRawFrame(api.EncodingJSON, frame); err != nil {
		r.endChan(f.Route.ChanID)
		return
	}
	// Only now, with msg2 on the wire, may sealed frames follow: the client cannot
	// open one until it has finished the handshake. A gateway-relayed client has no
	// other way to learn the session list — there is no accept hook on this path.
	// The handshake completed and passed the locked-mode checks.
	r.link.handshakeDone(cs, opened)
	r.startStream(cs)
}

// newChanState builds a channel and the session that carries its state.
func (r *relayResponder) newChanState(ch *api.Channel, clientStatic []byte, opener, tokenHash string) *chanState {
	ctx, cancel := context.WithCancel(context.Background())
	cs := &chanState{sessionHold: sessionHold{ctx: ctx}, ch: ch, cancel: cancel, clientStatic: clientStatic, opener: opener, tokenHash: tokenHash}
	cs.sink = &channelNotifier{r: r, cs: cs}
	var admitHash string
	if opener == "" {
		admitHash = tokenHash
	}
	s := r.d.sessions.create(chanPrincipal(cs), admitHash, cs.sink)
	if opener != "" {
		s.peerUplink.Store(r.d.roster.uplink(opener))
	}
	cs.sess.Store(s)
	s.addLink(&cs.sessionHold)
	return cs
}

// reqCtx is the context of a request on cs. It names cs's session as notifier,
// so calls create state in the session, and carries cs for channel.resume.
func (cs *chanState) reqCtx() context.Context {
	return api.WithNotifier(withLinkReq(cs.ctx, &linkReq{cs: cs, hold: &cs.sessionHold, sess: cs.sess.Load()}), cs.sess.Load())
}

// request returns the linkReq of a request for method read on cs, and its
// context, which lets handlers leave work for after the reply.
func (cs *chanState) request(method string) (context.Context, *linkReq) {
	r := newLinkReq(cs, &cs.sessionHold, cs.sess.Load(), method)
	return r.ctx(cs.ctx), r
}

// chanFrom returns the channel a request arrived on, for requests served by a
// relayResponder.
func chanFrom(ctx context.Context) (*chanState, bool) {
	r := linkReqFrom(ctx)
	if r == nil || r.cs == nil {
		return nil, false
	}
	return r.cs, true
}

// chanPrincipal is who cs speaks for: its opener node, else its client's
// Noise key, else the token hash it was admitted with. A plaintext channel
// without a hash has the zero principal, whose session identify never makes
// resumable.
func chanPrincipal(cs *chanState) principal {
	switch {
	case cs.opener != "":
		return principal{peer: cs.opener}
	case cs.clientStatic != nil:
		return principal{key: string(cs.clientStatic)}
	default:
		return principal{token: cs.tokenHash}
	}
}

// startStream streams the registry and connection broadcasts to a client
// channel's session until the session ends. A channel a node opened gets
// neither, even while checkPeer serves it as a client channel: its opener only
// makes calls.
func (r *relayResponder) startStream(cs *chanState) {
	if cs.opener != "" {
		return
	}
	r.d.streamSession(cs.sess.Load())
}

// createPlain lazily creates a plain (identity-cipher) channel for plaintext mode.
// It mirrors the tail of handshake but skips Noise and locked-mode checks. With
// no key to check, a gateway peer_opened statement alone makes it a peer channel.
func (r *relayResponder) createPlain(chanID string) *chanState {
	opened := r.takePeerOpened(chanID)
	cs := r.insertPlain(chanID, opened.from, opened.tokenHash)
	r.startStream(cs)
	return cs
}

// insertPlain adds a plain channel opened by opener ("" for a client) and
// admitted with tokenHash ("" when unknown).
func (r *relayResponder) insertPlain(chanID, opener, tokenHash string) *chanState {
	cs := r.newChanState(api.NewPlainChannel(chanID), nil, opener, tokenHash)
	r.mu.Lock()
	r.chans[chanID] = cs
	r.mu.Unlock()
	return cs
}

// serve dispatches a decrypted request and seals the response back on the
// channel in the request's encoding.
func (r *relayResponder) serve(cs *chanState, ctx context.Context, req *linkReq, enc api.Encoding, id *json.RawMessage, method string, params []byte) {
	defer req.done() // after sendMu is released: it may send on cs
	dispatch := r.dispatch
	if cs.opener != "" {
		p, ok := r.link.checkPeer(cs)
		if !ok {
			return // closed by checkPeer, never served as a client channel
		}
		if p != "" {
			ctx, dispatch = withPeerNode(ctx, p), r.peerDispatch
		}
	}
	raw, rpcErr := api.Serve(ctx, dispatch, enc, method, params)
	peer := r.peer.Load()
	if peer == nil {
		return
	}
	cs.sendMu.Lock()
	defer cs.sendMu.Unlock()
	frame, err := cs.ch.SealResponseFrame(enc, id, raw, rpcErr)
	if err != nil {
		return
	}
	_ = peer.SendRawFrame(enc, frame)
}

// closeMode says why a responder closes all its channels, which decides what
// happens to their sessions.
type closeMode int

const (
	// closeDetach: the link dropped. Sessions detach and wait for a resume.
	closeDetach closeMode = iota
	// closeShutdown: the uplink or listener stopped. Each channel ends the
	// session it still holds; one a resume moved to another link is left to
	// that link.
	closeShutdown
	// closeAdmission: the link lost its admission. Sessions end at once, and a
	// link a resume moved one to is closed too.
	closeAdmission
)

// closeAll cancels every channel's context (aborting its calls), clears the
// table, and releases the channels' sessions as mode says.
func (r *relayResponder) closeAll(mode closeMode) {
	r.mu.Lock()
	closed := make([]*chanState, 0, len(r.chans))
	for id, cs := range r.chans {
		if mode == closeAdmission {
			cs.admissionClosed.Store(true)
		}
		cs.cancel()
		if cs.pins != nil {
			cs.pins.unpin(cs.clientStatic)
		}
		delete(r.chans, id)
		closed = append(closed, cs)
	}
	clear(r.peerOpened)
	r.mu.Unlock()
	if r.binds != nil {
		r.binds.clear()
	}
	for _, cs := range closed {
		switch mode {
		case closeDetach:
			r.releaseSession(cs, false)
		case closeShutdown:
			r.d.sessions.endIfHeld(cs.sess.Load(), cs.sink)
		case closeAdmission:
			r.releaseSession(cs, true)
		}
	}
}

// closeChan closes a channel for a transport reason: its session detaches and
// waits for a resume, or ends when its client did not declare resume.
func (r *relayResponder) closeChan(chanID string) { r.dropChanIf(chanID, nil, false) }

// endChan closes a channel for an admission reason: its session ends at once.
func (r *relayResponder) endChan(chanID string) { r.dropChanIf(chanID, nil, true) }

// dropChanIf closes the channel chanID names, while it is want when want is
// set, ending its session when end is set (releaseSession).
func (r *relayResponder) dropChanIf(chanID string, want *chanState, end bool) {
	r.mu.Lock()
	cs := r.chans[chanID]
	if want != nil && cs != want {
		r.mu.Unlock()
		return
	}
	delete(r.chans, chanID)
	delete(r.peerOpened, chanID) // relay.closed before the first frame
	if cs != nil && cs.pins != nil {
		cs.pins.unpin(cs.clientStatic)
	}
	r.mu.Unlock()
	if cs == nil {
		return
	}
	if end {
		cs.admissionClosed.Store(true)
	}
	cs.cancel()
	r.releaseSession(cs, end)
	r.link.chanClosed()
}

// releaseSession ends cs's session, or detaches it from cs. A session whose
// client did not declare resume cannot be resumed, so it ends either way.
// An end for an admission reason also closes the link a resume moved the
// session to.
func (r *relayResponder) releaseSession(cs *chanState, end bool) {
	if end {
		r.d.sessions.endAdmitted(cs.sess.Load())
	} else {
		r.d.sessions.release(cs.sess.Load(), cs.sink)
	}
}

// endRevoked ends the relay client channels whose admitting token is no
// longer valid in r.binds. A channel with no recorded token is left alone.
func (r *relayResponder) endRevoked() {
	r.endRevokedBy(func(h string) bool { return h == "" || r.binds.tokenValid(h) }, "closing channel: token revoked")
}

// endRevokedBy ends the client channels whose admitting token valid rejects,
// logging msg for each.
func (r *relayResponder) endRevokedBy(valid func(tokenHash string) bool, msg string) {
	r.mu.Lock()
	var ids []string
	for id, cs := range r.chans {
		if cs.opener == "" && !valid(cs.tokenHash) {
			ids = append(ids, id)
		}
	}
	r.mu.Unlock()
	for _, id := range ids {
		r.d.log.Info(msg, "chan", id)
		r.endChan(id)
	}
}

// reevaluate re-runs admission for live channels (linkPolicy.recheck).
func (r *relayResponder) reevaluate() { r.link.recheck() }

type peerNodeKey struct{}

func withPeerNode(ctx context.Context, nodeID string) context.Context {
	return context.WithValue(ctx, peerNodeKey{}, nodeID)
}

// peerNodeFrom returns the node that opened the channel a request arrived on,
// when that channel is a verified peer channel.
func peerNodeFrom(ctx context.Context) (string, bool) {
	id, ok := ctx.Value(peerNodeKey{}).(string)
	return id, ok && id != ""
}

// channelNotifier is a channel's sink for the session it holds: it seals the
// session's node->client notifications (session.event, transcript.delta,
// terminal.output, ...) onto the channel.
type channelNotifier struct {
	r  *relayResponder
	cs *chanState
}

var (
	_ sessionSink        = (*channelNotifier)(nil)
	_ api.CBORNegotiator = (*channelNotifier)(nil)
)

// SetRemoteCBOR records whether the client declared cbor on this channel.
func (cn *channelNotifier) SetRemoteCBOR(ok bool) { cn.cs.clientCBOR.Store(ok) }

// remoteCBOR reports whether a CBOR method may go as CBOR: only when both the
// client (on this channel) and the gateway (on this uplink) declared cbor. A
// direct link has no gateway: the client's declaration alone decides.
func (cn *channelNotifier) remoteCBOR() bool {
	peer := cn.r.peer.Load()
	return peer != nil && cn.cs.clientCBOR.Load() && cn.r.link.remoteCBOR(peer)
}

// closeLink closes the channel for an admission reason, unless it already
// closed.
func (cn *channelNotifier) closeLink() { cn.r.dropChanIf(cn.cs.ch.ID(), cn.cs, true) }

// sendNote seals one notification.
func (cn *channelNotifier) sendNote(method string, seq uint64, enc api.Encoding, params []byte) error {
	peer := cn.r.peer.Load()
	if peer == nil {
		return nil
	}
	cn.cs.sendMu.Lock()
	defer cn.cs.sendMu.Unlock()
	frame, err := cn.cs.ch.SealNotificationFrameSeq(enc, method, seq, params)
	if err != nil {
		return err
	}
	return peer.SendRawFrame(enc, frame)
}

// RelayChannelCountForTest reports how many client channels the active uplink holds.
func (d *Node) RelayChannelCountForTest() int {
	r := d.activeResponder.Load()
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.chans)
}

func (r *relayResponder) pendingPeerCountForTest() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.peerOpened)
}
