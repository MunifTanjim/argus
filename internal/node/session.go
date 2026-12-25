package node

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
)

const (
	// sessionGrace is how long a detached session waits for its client to resume.
	sessionGrace = 60 * time.Second
	// sessionRingBytes bounds the notifications a session keeps for resending;
	// while attached, the ring also drops any older than sessionGrace.
	sessionRingBytes = 4 << 20
	// sessionTotalRingBytes bounds the notifications all of a node's sessions
	// keep together.
	sessionTotalRingBytes = 64 << 20
)

var (
	errResumeUnknown = errors.New("node: no session for resume token")
	errResumeDenied  = errors.New("node: channel may not resume this session")
	errResumeGap     = errors.New("node: session cannot resend from last_seq")
	errSessionEnded  = errors.New("node: session ended")
)

// principal is who a channel speaks for. At most one of key, token and peer is
// set; owner links (local socket, SSH) set only owner.
type principal struct {
	owner bool
	key   string // E2EE client: Noise static key bytes as string
	token string // plaintext client: token hash
	peer  string // peer node id
}

// mayResume reports whether a channel speaking for p may take over a session
// created by created. A peer session goes only to the same peer; an owner
// session only to an owner; a client session to the same client or an owner.
func (created principal) mayResume(p principal) bool {
	switch {
	case created.peer != "":
		return p == created
	case created.owner:
		return p.owner
	default:
		return p.owner || (created != principal{} && p == created)
	}
}

// sessionSink is where a session's notifications go while a channel holds it.
type sessionSink interface {
	// sendNote sends one notification whose params are encoded in enc: CBOR
	// only for a CBOR method while remoteCBOR is true. seq is 0 for a
	// notification that goes unnumbered.
	sendNote(method string, seq uint64, enc api.Encoding, params []byte) error
	remoteCBOR() bool
	// closeLink closes the link for an admission reason, as when the
	// session it holds ended for one. The caller holds no session or
	// store lock.
	closeLink()
}

// sessionHold is a link's hold on the session it carries: a relay or direct
// channel's, or a local socket connection's. A resume replaces sess (resumeMu
// serializes resumes); sink is the link's hold on it.
type sessionHold struct {
	ctx      context.Context // the link's life
	sess     atomic.Pointer[linkSession]
	resumeMu sync.Mutex
	sink     sessionSink
	// admissionClosed is set, before ctx is cancelled, when the link closes
	// for an admission reason.
	admissionClosed atomic.Bool
	// reading holds the input requests read on the link that have not yet
	// reached their session's input order.
	reading readTickets
}

// readTickets numbers the input requests a link reads, in read order, and
// holds the numbers of those that have not yet reached their session's input
// order.
type readTickets struct {
	mu   sync.Mutex
	last uint64              // the last number taken
	open map[uint64]struct{} // numbers not yet dropped
}

// take returns the number of a request just read.
func (t *readTickets) take() uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.last++
	if t.open == nil {
		t.open = map[uint64]struct{}{}
	}
	t.open[t.last] = struct{}{}
	return t.last
}

// drop ends the hold of number n.
func (t *readTickets) drop(n uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.open, n)
}

// before reports whether a request read before the one numbered n is still
// held.
func (t *readTickets) before(n uint64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	for m := range t.open {
		if m < n {
			return true
		}
	}
	return false
}

// ringEntry is one sent notification. params is encoded once, at Notify, for
// the holding sink: CBOR for api.CBORMethods while it accepts CBOR (or while
// detached), JSON otherwise.
type ringEntry struct {
	method string
	seq    uint64
	params []byte
	cbor   bool      // params is CBOR
	at     time.Time // when Notify numbered it
}

func (e ringEntry) size() int { return len(e.method) + len(e.params) }

// linkSession carries a client's notifications across the channels that hold
// it in turn. It numbers each notification, keeps recent ones in a ring for
// resending on resume, and outlives a dropped channel for the store's grace.
type linkSession struct {
	store     *sessionStore
	principal principal
	admitHash string // token hash a client channel was admitted with; "" if none
	// peerUplink is the roster's uplink count for principal.peer when the
	// peer opened the channel; 0 if unknown.
	peerUplink atomic.Uint64
	// resumable is set once the client declared the resume capability. Until
	// then no resume can follow, so notifications skip the ring.
	resumable atomic.Bool

	ctx    context.Context
	cancel context.CancelFunc

	mu       sync.Mutex
	token    string
	seq      uint64      // last assigned sequence number
	dropped  uint64      // highest sequence number trimmed from the ring
	ring     []ringEntry // ascending seq, ending at seq
	ringSize int
	sink     sessionSink // nil while detached
	// sendGen counts changes of sink; a send queued for an earlier sink is
	// skipped. sendTail is closed once the last send queued for the current
	// sink is done; nil if none was.
	sendGen  uint64
	sendTail chan struct{}
	// replaying holds live sends after a resume until replay resends the ring
	// after replayAfter, so the resume reply goes first.
	replaying   bool
	replayAfter uint64
	ended       bool
	detachGen   uint64 // bumped on every detach and resume; stales expiry timers
	expiry      *time.Timer
	detachedAt  time.Time // when the current detach began

	inputs sessionInputs
}

var _ api.Notifier = (*linkSession)(nil)

// Notify numbers the notification, keeps it in the ring and sends it to the
// holding channel. It never fails while the session lives: a detached session
// only rings it, and a failed send is left for a resume to resend. It returns
// once the send is done, or skipped because the session left that channel.
// A ring that takes the store over its total bound makes room first.
func (s *linkSession) Notify(method string, params any) error {
	err := s.notify(method, params)
	if s.store.overTotal() {
		s.store.enforceTotal()
	}
	return err
}

func (s *linkSession) notify(method string, params any) error {
	s.mu.Lock()
	if s.ended {
		s.mu.Unlock()
		return errSessionEnded
	}
	enc, b, err := api.EncodeParams(method, params, s.sink == nil || s.sink.remoteCBOR())
	if err != nil {
		s.mu.Unlock()
		return err
	}
	s.seq++
	e := ringEntry{method: method, seq: s.seq, params: b, cbor: enc == api.EncodingCBOR}
	if s.resumable.Load() {
		e.at = s.store.now()
		s.ring = append(s.ring, e)
		s.addRingSizeLocked(e.size())
		if s.trimLocked(e.at) && s.sink == nil {
			// A detached session cannot resend what it dropped; no client
			// can resume it losslessly.
			s.store.endLocked(s)
			s.mu.Unlock()
			return errSessionEnded
		}
	} else {
		// No resume can follow: e is sent, numbered, but not kept.
		s.dropped = s.seq
	}
	if s.sink == nil || s.replaying {
		s.mu.Unlock()
		return nil
	}
	t := s.takeTurnLocked()
	s.mu.Unlock()
	s.send(t, e)
	return nil
}

// sendTurn is one place in the order of a session's sends to one sink.
type sendTurn struct {
	sink     sessionSink
	gen      uint64
	numbered bool          // the client had declared resume when the turn was taken
	prev     chan struct{} // closed once the send before is done; nil if none
	done     chan struct{}
}

// takeTurnLocked queues a send to the holding sink after those already
// queued. The caller holds mu and a sink, and then runs send or wait with
// the turn without mu.
func (s *linkSession) takeTurnLocked() sendTurn {
	t := sendTurn{sink: s.sink, gen: s.sendGen, numbered: s.resumable.Load(), prev: s.sendTail, done: make(chan struct{})}
	s.sendTail = t.done
	return t
}

// waitPrev waits for the sends queued before t.
func (t sendTurn) waitPrev() {
	if t.prev != nil {
		<-t.prev
	}
}

// wait waits for the sends queued before t, then passes the turn on.
func (t sendTurn) wait() {
	t.waitPrev()
	close(t.done)
}

// send waits for t's turn and sends es to t's sink, stopping once the session
// ends or leaves that sink. Sends are written without mu, so detaching or
// ending the session never waits on a blocked write.
func (s *linkSession) send(t sendTurn, es ...ringEntry) {
	defer close(t.done)
	t.waitPrev()
	for _, e := range es {
		s.mu.Lock()
		stale := s.ended || s.sendGen != t.gen
		s.mu.Unlock()
		if stale {
			return
		}
		_ = sendEntry(t.sink, e, t.numbered)
	}
}

// newSinkLocked starts a new send order for the sink that now holds the
// session (nil while detached or ended); sends queued for the old one are
// skipped.
func (s *linkSession) newSinkLocked(sink sessionSink) {
	s.sink = sink
	s.sendGen++
	s.sendTail = nil
}

func (s *linkSession) clearRingLocked() {
	s.ring = nil
	s.addRingSizeLocked(-s.ringSize)
}

// addRingSizeLocked changes the ring's size, and the store's total, by n.
func (s *linkSession) addRingSizeLocked(n int) {
	s.ringSize += n
	s.store.ringTotal.Add(int64(n))
}

// trimLocked drops the oldest entries past the store's byte bound, keeping at
// least the newest one, and, while a link holds the session, every entry
// older than the grace period. It keeps, while replaying, every entry replay
// still owes. It reports whether the byte bound dropped anything: an entry
// that aged out on a live link was sent at least a grace period ago, so a
// client resuming within the grace has had it.
func (s *linkSession) trimLocked(now time.Time) bool {
	overflow := false
	for s.ringSize > s.store.ringBytes && len(s.ring) > 1 && s.mayDropFirstLocked() {
		s.dropFirstLocked()
		overflow = true
	}
	s.trimAgedLocked(now)
	return overflow
}

// trimAgedLocked drops the entries older than the grace period before now. A
// detached session keeps them: its client may resume until the grace period
// after the detach, and may have lost what the dead link was sent before it.
func (s *linkSession) trimAgedLocked(now time.Time) {
	if s.sink == nil {
		return
	}
	cutoff := now.Add(-s.store.grace)
	for len(s.ring) > 0 && s.ring[0].at.Before(cutoff) && s.mayDropFirstLocked() {
		s.dropFirstLocked()
	}
}

// mayDropFirstLocked reports whether the oldest entry may go: not while
// replay still owes it.
func (s *linkSession) mayDropFirstLocked() bool {
	return !s.replaying || s.ring[0].seq <= s.replayAfter
}

func (s *linkSession) dropFirstLocked() {
	s.addRingSizeLocked(-s.ring[0].size())
	s.dropped = s.ring[0].seq
	s.ring[0] = ringEntry{}
	s.ring = s.ring[1:]
}

// sendEntry sends e to sink, with its seq when numbered. A CBOR entry goes to
// a sink that no longer accepts CBOR as JSON, as when a resume moved the
// session to a JSON link.
func sendEntry(sink sessionSink, e ringEntry, numbered bool) error {
	enc, params := api.EncodingJSON, e.params
	if e.cbor {
		if sink.remoteCBOR() {
			enc = api.EncodingCBOR
		} else {
			j, err := api.CBORToJSON(e.params)
			if err != nil {
				return err
			}
			params = j
		}
	}
	var seq uint64
	if numbered {
		seq = e.seq
	}
	return sink.sendNote(e.method, seq, enc, params)
}

// Done is closed when the session ends.
func (s *linkSession) Done() <-chan struct{} { return s.ctx.Done() }

// Context is cancelled when the session ends. State the session holds
// (pollers, terminals) lives in it, not in the context of the channel that
// created it.
func (s *linkSession) Context() context.Context { return s.ctx }

// Token is the secret that resumes the session; it changes on every resume.
func (s *linkSession) Token() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.token
}

// SetResumable records whether the client declared the resume capability: if
// so, sends carry seq and the session keeps notifications for a resume from
// now on; a resume from before needs what it did not keep and is refused.
// Once declared, resume stays: a later identify without it changes nothing.
// It returns once every send queued without seq is done, so the caller's
// identify reply follows them.
func (s *linkSession) SetResumable(ok bool) {
	s.mu.Lock()
	if !ok || s.resumable.Load() {
		s.mu.Unlock()
		return
	}
	s.resumable.Store(true)
	if s.sink == nil {
		s.mu.Unlock()
		return
	}
	t := s.takeTurnLocked()
	s.mu.Unlock()
	t.wait()
}

// Resumable reports whether the client declared the resume capability.
func (s *linkSession) Resumable() bool { return s.resumable.Load() }

// watchPeerSessions ends peer sessions whose opener left the roster, until
// done closes: on every roster event it ends, for an admission reason, each
// session whose peer the roster no longer lists online or now lists on
// another uplink (where its key may differ). Every event rechecks every peer
// session, so one the roster dropped for a full buffer is caught by the next.
func (d *Node) watchPeerSessions(done <-chan struct{}) {
	events, cancel := d.roster.subscribe()
	go func() {
		defer cancel()
		for {
			select {
			case <-done:
				return
			case <-events:
				drainEvents(events)
				d.sessions.endWhere(func(s *linkSession) bool {
					id := s.principal.peer
					if id == "" {
						return false
					}
					if n, ok := d.roster.get(id); !ok || !n.Online {
						return true
					}
					up := s.peerUplink.Load()
					return up != 0 && up != d.roster.uplink(id)
				})
			}
		}
	}()
}

// endLocked stops the session. The caller removes it from the store.
func (s *linkSession) endLocked() {
	if s.ended {
		return
	}
	s.ended = true
	s.newSinkLocked(nil)
	s.replaying = false
	s.clearRingLocked()
	if s.expiry != nil {
		s.expiry.Stop()
	}
	s.cancel()
}

// sessionStore holds the node's link sessions by resume token.
//
// Lock order: a session's mu before the store's mu. The store's mu is held
// only for map access, never while taking a session's mu. Neither is held
// across a sink write: a session's sends queue in order and write without its
// mu, so a blocked send stalls only the senders queued behind it on the same
// sink. Detaching, resuming or ending a session, as the uplink read loop does
// for relay.closed and token.list.changed, never waits on one.
//
// enforceTotal takes totalMu before any session's mu.
type sessionStore struct {
	grace      time.Duration
	ringBytes  int
	totalBytes int // bound on ringTotal
	now        func() time.Time

	ringTotal atomic.Int64 // ring bytes across all sessions
	totalMu   sync.Mutex   // serializes enforceTotal

	mu      sync.Mutex
	byToken map[string]*linkSession
}

func newSessionStore(grace time.Duration, ringBytes int) *sessionStore {
	return &sessionStore{grace: grace, ringBytes: ringBytes, totalBytes: sessionTotalRingBytes, now: time.Now, byToken: map[string]*linkSession{}}
}

// overTotal reports whether the rings hold more than the store's total bound.
func (st *sessionStore) overTotal() bool { return st.ringTotal.Load() > int64(st.totalBytes) }

// trimTarget is what a trim brings the rings down to: an eighth below the
// total bound, so the rings grow for a while before the next trim instead of
// trimming on every notification.
func (st *sessionStore) trimTarget() int64 { return int64(st.totalBytes - st.totalBytes/8) }

// enforceTotal brings the rings back under the total bound. It ends the
// session detached longest first; its client can then only reopen. With no
// detached session holding ring bytes, it drops the oldest entries of the
// largest rings down to trimTarget, keeping each one's newest entry and those
// a replay owes: a client of such a session that later resumes from before
// them is refused.
func (st *sessionStore) enforceTotal() {
	st.totalMu.Lock()
	defer st.totalMu.Unlock()
	for st.overTotal() {
		if st.endOldestDetached() {
			continue
		}
		for st.ringTotal.Load() > st.trimTarget() {
			if !st.trimLargest(st.trimTarget()) {
				return
			}
		}
	}
}

func (st *sessionStore) snapshot() []*linkSession {
	st.mu.Lock()
	defer st.mu.Unlock()
	all := make([]*linkSession, 0, len(st.byToken))
	for _, s := range st.byToken {
		all = append(all, s)
	}
	return all
}

// endOldestDetached ends the detached session with ring bytes that detached
// first, and reports whether it found one.
func (st *sessionStore) endOldestDetached() bool {
	var oldest *linkSession
	var at time.Time
	for _, s := range st.snapshot() {
		s.mu.Lock()
		if !s.ended && s.sink == nil && s.ringSize > 0 && (oldest == nil || s.detachedAt.Before(at)) {
			oldest, at = s, s.detachedAt
		}
		s.mu.Unlock()
	}
	if oldest == nil {
		return false
	}
	oldest.mu.Lock()
	defer oldest.mu.Unlock()
	// One a resume took meanwhile stays; the caller looks again.
	if oldest.sink == nil {
		st.endLocked(oldest)
	}
	return true
}

// trimLargest drops the oldest entries of the attached rings, largest first,
// until the rings hold at most target bytes: each ring down to what it must
// keep before the next. The rings are sorted once. It reports whether it
// dropped anything.
func (st *sessionStore) trimLargest(target int64) bool {
	type sized struct {
		s    *linkSession
		size int
	}
	var held []sized
	for _, s := range st.snapshot() {
		s.mu.Lock()
		if !s.ended && s.sink != nil && s.ringSize > 0 {
			held = append(held, sized{s, s.ringSize})
		}
		s.mu.Unlock()
	}
	slices.SortFunc(held, func(a, b sized) int { return b.size - a.size })
	dropped := false
	for _, h := range held {
		if st.ringTotal.Load() <= target {
			break
		}
		s := h.s
		s.mu.Lock()
		// A session that detached meanwhile is left to endOldestDetached: its
		// client may still need every entry.
		for s.sink != nil && st.ringTotal.Load() > target && len(s.ring) > 1 && s.mayDropFirstLocked() {
			s.dropFirstLocked()
			dropped = true
		}
		s.mu.Unlock()
	}
	return dropped
}

func newSessionToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand.Read does not fail on supported platforms
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// create starts a session for a channel speaking for p, held by sink. A
// client channel admitted with admitHash has its session ended when that
// token is revoked (endRevoked); "" for none.
func (st *sessionStore) create(p principal, admitHash string, sink sessionSink) *linkSession {
	ctx, cancel := context.WithCancel(context.Background())
	s := &linkSession{store: st, principal: p, admitHash: admitHash, ctx: ctx, cancel: cancel, token: newSessionToken(), sink: sink}
	st.mu.Lock()
	st.byToken[s.token] = s
	st.mu.Unlock()
	return s
}

func (st *sessionStore) lookup(token string) *linkSession {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.byToken[token]
}

// detach parks s after its channel closed for a transport reason: its
// notifications go only to the ring until a resume or the grace ends it. It is
// a no-op unless sink is the current holder.
func (st *sessionStore) detach(s *linkSession, sink sessionSink) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended || s.sink != sink {
		return
	}
	s.newSinkLocked(nil)
	s.replaying = false
	s.detachGen++
	s.detachedAt = st.now()
	gen := s.detachGen
	s.expiry = time.AfterFunc(st.grace, func() { st.expire(s, gen) })
}

// expire ends s if it is still in the detach that started generation gen.
func (st *sessionStore) expire(s *linkSession, gen uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ended && s.sink == nil && s.detachGen == gen {
		st.endLocked(s)
	}
}

// end stops s at once; its token stops working.
func (st *sessionStore) end(s *linkSession) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st.endLocked(s)
}

// endAdmitted stops s at once for an admission reason. The link holding s is
// closed too: with its session gone it would stay open and silent. Closing a
// link that already closed is a no-op.
func (st *sessionStore) endAdmitted(s *linkSession) {
	s.mu.Lock()
	holder := s.sink
	ended := s.ended
	st.endLocked(s)
	s.mu.Unlock()
	if !ended && holder != nil {
		holder.closeLink()
	}
}

// release lets go of s for sink's link, closed for a transport reason: s
// detaches and waits for a resume if its client declared resume, else ends
// while sink holds it.
func (st *sessionStore) release(s *linkSession, sink sessionSink) {
	if s.Resumable() {
		st.detach(s, sink)
	} else {
		st.endIfHeld(s, sink)
	}
}

// endIfHeld ends s only while sink holds it, so a channel whose session a
// resume moved away cannot end it. It reports whether s ended.
func (st *sessionStore) endIfHeld(s *linkSession, sink sessionSink) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended || s.sink != sink {
		return false
	}
	st.endLocked(s)
	return true
}

// endLocked stops s and removes it from the store. The caller holds s.mu.
func (st *sessionStore) endLocked(s *linkSession) {
	st.mu.Lock()
	if st.byToken[s.token] == s {
		delete(st.byToken, s.token)
	}
	st.mu.Unlock()
	s.endLocked()
}

// endAll stops every session but the owner's, held or detached, and those a
// local socket connection holds, as when the uplink drops: an owner link (the
// local socket, SSH) does not go through the gateway, so it does not hear the
// node go offline. Each is ended under its own lock, so one a racing resume
// moved to a new token leaves the store by that token.
func (st *sessionStore) endAll() {
	for _, s := range st.snapshot() {
		s.mu.Lock()
		if _, local := s.sink.(*socketSink); !local && !s.principal.owner {
			st.endLocked(s)
		}
		s.mu.Unlock()
	}
}

// endRevoked ends every session, held or detached, whose admitting token
// valid no longer accepts, and closes the link holding it. A detached session
// has no channel left for a channel-level revocation to find, and a session
// may have moved to a link the token never admitted, so the store checks
// them here.
func (st *sessionStore) endRevoked(valid func(tokenHash string) bool) {
	st.endWhere(func(s *linkSession) bool { return s.admitHash != "" && !valid(s.admitHash) })
}

// endUnauthorized is endRevoked for client sessions whose Noise key
// authorized no longer accepts, and for peer sessions whose node's key,
// from peerKey, it no longer accepts. A peer with no key is left to the
// roster watch.
func (st *sessionStore) endUnauthorized(authorized func(key []byte) bool, peerKey func(id string) []byte) {
	st.endWhere(func(s *linkSession) bool {
		switch p := s.principal; {
		case p.key != "":
			return !authorized([]byte(p.key))
		case p.peer != "":
			key := peerKey(p.peer)
			return key != nil && !authorized(key)
		}
		return false
	})
}

// endWhere ends every session that match reports, for an admission reason
// of the session's own, and closes the link holding it.
func (st *sessionStore) endWhere(match func(*linkSession) bool) {
	st.mu.Lock()
	var ended []*linkSession
	for _, s := range st.byToken {
		if match(s) {
			ended = append(ended, s)
		}
	}
	st.mu.Unlock()
	for _, s := range ended {
		st.endAdmitted(s)
	}
}

// resume moves the session for token to sink if p may take it and the ring
// covers lastSeq; it returns the session and its new token. Notifications to
// sink wait until replay resends the ring after lastSeq, so the caller can
// put its reply on the wire first. On error the session is unchanged.
func (st *sessionStore) resume(token string, lastSeq uint64, p principal, sink sessionSink) (*linkSession, string, error) {
	s := st.lookup(token)
	if s == nil {
		return nil, "", errResumeUnknown
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// s.token moves on under s.mu, so a token another resume already used
	// fails here even if the map still holds it.
	if s.ended || s.token != token {
		return nil, "", errResumeUnknown
	}
	// A session whose client never declared resume keeps nothing to replay;
	// sink already holding s is a resume onto itself.
	if !s.principal.mayResume(p) || s.sink == sink || !s.resumable.Load() {
		return nil, "", errResumeDenied
	}
	s.trimAgedLocked(st.now())
	if lastSeq < s.dropped || lastSeq > s.seq {
		return nil, "", errResumeGap
	}
	s.token = newSessionToken()
	st.mu.Lock()
	delete(st.byToken, token)
	st.byToken[s.token] = s
	st.mu.Unlock()
	s.newSinkLocked(sink)
	s.replaying = true
	s.replayAfter = lastSeq
	s.detachGen++
	if s.expiry != nil {
		s.expiry.Stop()
		s.expiry = nil
	}
	return s, s.token, nil
}

// replay resends the ring after the resume's last_seq to sink, then lets live
// notifications through. It is a no-op unless sink still holds s from that
// resume.
func (s *linkSession) replay(sink sessionSink) {
	s.mu.Lock()
	if s.ended || !s.replaying || s.sink != sink {
		s.mu.Unlock()
		return
	}
	// The ring is in seq order. owed is a copy: dropping an entry clears it
	// in the ring's array.
	i := sort.Search(len(s.ring), func(i int) bool { return s.ring[i].seq > s.replayAfter })
	owed := slices.Clone(s.ring[i:])
	s.replaying = false
	s.trimLocked(s.store.now())
	t := s.takeTurnLocked()
	s.mu.Unlock()
	s.send(t, owed...)
}
