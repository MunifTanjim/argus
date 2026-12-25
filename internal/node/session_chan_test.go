package node

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/e2e"
	"github.com/MunifTanjim/argus/internal/gateway"
	"github.com/MunifTanjim/argus/internal/mux"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/tmux"
)

func sessionDone(s *linkSession) bool {
	select {
	case <-s.Done():
		return true
	default:
		return false
	}
}

func (d *Node) hasConn(n api.Notifier) bool {
	d.subsMu.Lock()
	defer d.subsMu.Unlock()
	_, ok := d.conns[n]
	return ok
}

func (d *Node) hasTerms(n api.Notifier) bool {
	d.termsMu.Lock()
	defer d.termsMu.Unlock()
	_, ok := d.terms[n]
	return ok
}

func (cs *connSubs) has(subID string) bool {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	_, ok := cs.subs[subID]
	return ok
}

// subscribeOn subscribes sub1 to a fresh transcript over cs's request context
// and returns the transcript path.
func subscribeOn(t *testing.T, d *Node, cs *chanState) string {
	t.Helper()
	tmp := writeTempTranscript(t)
	s, _ := d.reg.ApplyHook(registry.HookUpdate{AgentSessionID: "a1", TranscriptPath: tmp, Status: session.StatusIdle})
	if _, err := d.handleTranscriptSubscribe(cs.reqCtx(), mustJSON(api.TranscriptSubscribeParams{SubID: "sub1", SessionID: s.ID})); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	return tmp
}

func TestChanCloseDetachesSession(t *testing.T) {
	d := newE2ETestNode(t)
	_, _, _, resp, cleanup := e2eUplinkPair(t, d, nil)
	defer cleanup()
	cs := resp.lookup("c1")
	sess := cs.sess.Load()
	if n, _ := api.NotifierFrom(cs.reqCtx()); n != api.Notifier(sess) {
		t.Fatalf("channel notifier = %T, want its session", n)
	}
	sess.SetResumable(true)
	tmp := subscribeOn(t, d, cs)

	resp.closeChan("c1") // relay.closed: a transport close
	if sessionDone(sess) {
		t.Fatal("transport close ended the session")
	}
	subs := d.connSubsFor(sess)
	if subs == nil || !subs.has("sub1") {
		t.Fatal("subscription dropped on detach")
	}
	// The poller outlives the channel: its deltas go to the session's ring.
	before := sess.lastSeq()
	appendTranscriptLine(t, tmp)
	waitFor(t, func() bool { return sess.lastSeq() > before })
}

func TestRevocationEndsSession(t *testing.T) {
	d, gw, url, _ := directNode(t)
	kp := mustKeyPair(t)
	bindClient(t, d, kp)
	c := mustAdmit(t, d, url, kp)
	cs := d.directRespondersForTest()[0].lookup(directChanID)
	sess := cs.sess.Load()
	if got := chanPrincipal(cs); got != (principal{key: string(kp.Public)}) {
		t.Fatalf("principal = %+v, want the client key", got)
	}
	subscribeOn(t, d, cs)

	notifyGW(t, gw, api.MethodTokenListChanged, api.TokenListChangedParams{Hashes: nil})
	c.waitClosed()
	waitFor(t, func() bool { return sessionDone(sess) })
	waitFor(t, func() bool { return !d.hasConn(sess) })
	if d.sessions.lookup(sess.Token()) != nil {
		t.Fatal("revoked session still resumable")
	}
}

func TestDirectTransportCloseDetaches(t *testing.T) {
	d, _, url, _ := directNode(t)
	kp := mustKeyPair(t)
	bindClient(t, d, kp)
	c := mustAdmit(t, d, url, kp)
	sess := d.directRespondersForTest()[0].lookup(directChanID).sess.Load()
	sess.SetResumable(true)
	c.peer.Close()
	waitFor(t, func() bool { return len(d.directRespondersForTest()) == 0 })
	if sessionDone(sess) {
		t.Fatal("direct link drop ended the session")
	}
	if d.sessions.lookup(sess.Token()) != sess {
		t.Fatal("detached session not held for resume")
	}
}

func TestUplinkDropEndsSessionsButSocket(t *testing.T) {
	ts := httptest.NewServer(gateway.NewServer(gateway.New(time.Second),
		func(tok string) bool { return tok == "dtok" }, nil).Handler())
	defer ts.Close()

	d := newNode(map[session.TmuxServer]mux.Mux{})
	d.SetIdentity("home", "home-box")
	d.SetIdentityKey(mustKeyPair(t))
	d.SetE2EE(true)
	d.SetMasterToken("dtok")
	d.SetTailnet(&fakeTailnet{})
	url := serveDirectForTest(t, d)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); d.ConnectGateway(ctx, wsURL(ts.URL)+"/node", "dtok", nil) }()
	defer func() { cancel(); <-done }()
	waitFor(t, func() bool { return d.bindings() != nil })

	// A local socket connection's session survives, held or detached.
	sock := dialSocket(t, d)
	sockSess := d.sessions.lookup(sock.identify())
	gone := dialSocket(t, d)
	goneSess := d.sessions.lookup(gone.identify())
	defer d.sessions.end(goneSess)
	gone.peer.Close()
	waitFor(t, goneSess.detached)

	kp := mustKeyPair(t)
	bindMasterClient(t, d, kp)
	detached := mustAdmit(t, d, url, kp)
	held := d.directRespondersForTest()[0].lookup(directChanID).sess.Load()
	held.SetResumable(true)
	detached.peer.Close()
	waitFor(t, func() bool { return len(d.directRespondersForTest()) == 0 })
	live := mustAdmit(t, d, url, kp)
	liveSess := d.directRespondersForTest()[0].lookup(directChanID).sess.Load()
	if sessionDone(held) || sessionDone(liveSess) {
		t.Fatal("session ended before the uplink dropped")
	}

	cancel()
	<-done
	live.waitClosed()
	for _, s := range []*linkSession{held, liveSess} {
		if !sessionDone(s) {
			t.Fatal("uplink drop left a session running")
		}
	}
	if sessionDone(sockSess) || sessionDone(goneSess) {
		t.Fatal("uplink drop ended a local socket connection's session")
	}
}

// expireNow runs the grace expiry of s's current detach at once.
func (st *sessionStore) expireNow(s *linkSession) {
	s.mu.Lock()
	gen := s.detachGen
	s.mu.Unlock()
	st.expire(s, gen)
}

func TestTerminalSurvivesDetach(t *testing.T) {
	d := newE2ETestNode(t)
	d.sessions = newSessionStore(time.Hour, sessionRingBytes)
	var restores atomic.Int32
	d.restoreMirrorFn = func(*tmux.Client, *mirrorState) { restores.Add(1) }
	_, _, _, resp, cleanup := e2eUplinkPair(t, d, nil)
	defer cleanup()
	cs := resp.lookup("c1")
	sess := cs.sess.Load()
	sess.SetResumable(true)

	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	n, _ := api.NotifierFrom(cs.reqCtx())
	ct := d.termsFor(cs.reqCtx(), n)
	ct.mu.Lock()
	ct.m["t1"] = &term{pty: pw, termID: "t1", cancel: func() {}, ct: ct}
	ct.mu.Unlock()

	resp.closeChan("c1")
	if !sess.detached() {
		t.Fatal("transport close did not detach the session")
	}
	if !d.hasTerms(sess) {
		t.Fatal("terminal dropped on detach")
	}
	if restores.Load() != 0 {
		t.Fatal("terminal torn down on detach")
	}
	d.sessions.expireNow(sess) // the grace runs out
	waitFor(t, func() bool { return !d.hasTerms(sess) })
	waitFor(t, func() bool { return restores.Load() == 1 })
	// Ending it again, or closing its channel again, tears nothing down twice.
	d.sessions.end(sess)
	resp.closeChan("c1")
	d.dropConnTerms(sess)
	if got := restores.Load(); got != 1 {
		t.Fatalf("teardowns = %d, want 1", got)
	}
}

func TestRegistryStreamPerSession(t *testing.T) {
	d := newE2ETestNode(t)
	d.reg.ReconcileSessions("claude", discovered("%1"))
	cch, client, fromNode, resp, cleanup := e2eUplinkPair(t, d, nil)
	defer cleanup()
	if ev := awaitSessionEvent(t, cch, fromNode); ev.Session.ID != "argus:%1" {
		t.Fatalf("snapshot session = %q, want argus:%%1", ev.Session.ID)
	}
	// One stream, one snapshot: the session numbered one notification, and
	// none follows on the channel before a reply sent after the snapshot.
	cs := resp.lookup("c1")
	sess := cs.sess.Load()
	if seq := sess.lastSeq(); seq != 1 {
		t.Fatalf("session numbered %d notifications for a one-session snapshot, want 1", seq)
	}
	if extra := sessionEventsBeforeReply(t, cch, client, fromNode, d.id); extra != 0 {
		t.Fatalf("%d more session.event frames after the snapshot, want 0", extra)
	}
	sess.SetResumable(true)
	seq := sess.lastSeq()

	// The stream follows the session, not the channel: after the channel
	// closes, registry changes still reach the session.
	resp.closeChan("c1")
	if !d.hasConn(sess) {
		t.Fatal("registry stream stopped on detach")
	}
	d.reg.ReconcileSessions("claude", append(discovered("%1"), discovered("%2")...))
	waitFor(t, func() bool { return sess.lastSeq() > seq })

	d.sessions.end(sess)
	waitFor(t, func() bool { return !d.hasConn(sess) })
}

// sessionEventsBeforeReply pings over ch and counts the session.event frames
// that arrive before the reply.
func sessionEventsBeforeReply(t *testing.T, ch *api.Channel, gw *api.Peer, fromNode chan api.RelayFrame, nodeID string) int {
	t.Helper()
	id := json.RawMessage("78")
	req, err := ch.SealRequestFrame(api.EncodingJSON, &id, api.MethodPing, nodeID, nil)
	if err != nil {
		t.Fatalf("SealRequestFrame: %v", err)
	}
	if err := gw.SendRawFrame(api.EncodingJSON, req); err != nil {
		t.Fatalf("send ping: %v", err)
	}
	n := 0
	deadline := time.After(2 * time.Second)
	for {
		select {
		case f := <-fromNode:
			if f.Method == "" {
				if _, _, err := ch.OpenResponse(f); err != nil {
					t.Fatalf("OpenResponse: %v", err)
				}
				return n
			}
			if _, err := ch.OpenParams(f); err != nil {
				t.Fatalf("open %q: %v", f.Method, err)
			}
			if f.Method == api.MethodSessionEvent {
				n++
			}
		case <-deadline:
			t.Fatal("no reply to ping")
		}
	}
}

func TestPlainRelayChanKeepsTokenHash(t *testing.T) {
	d := newE2ETestNode(t)
	r := d.newRelayResponder(nil)
	gw, _ := gatewayUplink(t, r)
	notifyGW(t, gw, api.MethodChannelOpened, api.ChannelOpenedParams{ChanID: "c1", TokenHash: "h1"})
	waitFor(t, func() bool { return r.pendingPeerCountForTest() == 1 })
	cs := r.createPlain("c1")
	if cs.tokenHash != "h1" {
		t.Fatalf("tokenHash = %q, want h1", cs.tokenHash)
	}
	if got := cs.sess.Load().principal; got != (principal{token: "h1"}) {
		t.Fatalf("principal = %+v, want token h1", got)
	}
	peer := &chanState{opener: "n2", tokenHash: "h1", clientStatic: []byte("k")}
	if got := chanPrincipal(peer); got != (principal{peer: "n2"}) {
		t.Fatalf("peer principal = %+v, want peer n2", got)
	}
}

func TestNonResumableChanCloseEndsSession(t *testing.T) {
	d := newE2ETestNode(t)
	_, _, _, resp, cleanup := e2eUplinkPair(t, d, nil)
	defer cleanup()
	cs := resp.lookup("c1")
	sess := cs.sess.Load()
	subscribeOn(t, d, cs)

	resp.closeChan("c1") // the client never declared resume
	if !sessionDone(sess) {
		t.Fatal("transport close left a non-resumable session running")
	}
	if d.sessions.lookup(sess.Token()) != nil {
		t.Fatal("non-resumable session held for resume")
	}
	waitFor(t, func() bool { return !d.hasConn(sess) })
}

// relayClient opens c1 over a fake uplink as a client admitted with token h1;
// its session declared resume, so only an end (not a detach) stops it.
func relayClient(t *testing.T, d *Node, kp e2e.KeyPair) (*relayResponder, *api.Peer, *linkSession) {
	t.Helper()
	r := d.newRelayResponder(nil)
	gw, fromNode := gatewayUplink(t, r)
	d.activeResponder.Store(r)
	t.Cleanup(func() { d.activeResponder.CompareAndSwap(r, nil) })
	notifyGW(t, gw, api.MethodTokenListChanged, api.TokenListChangedParams{Hashes: []string{"h1", "h2"}})
	notifyGW(t, gw, api.MethodChannelOpened, api.ChannelOpenedParams{ChanID: "c1", TokenHash: "h1"})
	handshakeOver(t, r, gw, fromNode, "c1", kp)
	cs := r.lookup("c1")
	if cs == nil || cs.tokenHash != "h1" {
		t.Fatal("relay client channel did not record its token hash")
	}
	cs.sess.Load().SetResumable(true)
	return r, gw, cs.sess.Load()
}

func TestRelayTokenRevokeEndsSession(t *testing.T) {
	d := newE2ETestNode(t)
	r, gw, sess := relayClient(t, d, mustKeyPair(t))

	notifyGW(t, gw, api.MethodTokenListChanged, api.TokenListChangedParams{Hashes: []string{"h2"}})
	// The channel leaves the map before its session ends.
	waitFor(t, func() bool { return r.lookup("c1") == nil && (sessionDone(sess) || sess.detached()) })
	if !sessionDone(sess) {
		t.Fatal("token revoke detached the session, want ended")
	}
}

// The gateway may deliver relay.closed for a revoked channel before the new
// token list: the session detaches first, then the list must still end it.
func TestRelayTokenRevokeAfterCloseEndsSession(t *testing.T) {
	d := newE2ETestNode(t)
	r, gw, sess := relayClient(t, d, mustKeyPair(t))

	notifyGW(t, gw, api.MethodRelayClosed, api.RelayCloseParams{ChanID: "c1"})
	waitFor(t, func() bool { return r.lookup("c1") == nil })
	if sessionDone(sess) {
		t.Fatal("relay.closed ended a resumable session, want detached")
	}
	notifyGW(t, gw, api.MethodTokenListChanged, api.TokenListChangedParams{Hashes: []string{"h2"}})
	waitFor(t, func() bool { return sessionDone(sess) })
	if d.sessions.lookup(sess.Token()) != nil {
		t.Fatal("revoked detached session still resumable")
	}
}

func TestRelayRecheckUnauthorizedEndsSession(t *testing.T) {
	d := newE2ETestNode(t)
	kp := mustKeyPair(t)
	lockTrust(t, d, kp.Public)
	r, _, sess := relayClient(t, d, kp)

	lockTrust(t, d) // the device is no longer authorized
	d.reevaluateTrustChannels()
	if r.lookup("c1") != nil || !sessionDone(sess) {
		t.Fatal("unauthorized client's session not ended")
	}
}

func TestRelayQuarantineEndsSession(t *testing.T) {
	d := newE2ETestNode(t)
	r, _, sess := relayClient(t, d, mustKeyPair(t))

	d.trustGate.Trip([]byte("genesis"))
	d.reevaluateTrustChannels()
	if r.lookup("c1") != nil || !sessionDone(sess) {
		t.Fatal("quarantine did not end the session")
	}
}

// Revoking a relay token ends the session it admitted even after the session
// moved to a socket link, and closes that link: it would otherwise stay open
// with its terminals and streams gone.
func TestRelayTokenRevokeClosesSocketHolder(t *testing.T) {
	rig := newResumeRig(t, nil, map[string]string{"c1": "h1"})
	tok := rig.relay["c1"].identify(true)
	s := rig.session("c1")
	sc := dialSocket(t, rig.d)
	sc.identify()
	if _, _, err := sc.resume(tok, s.lastSeq()); err != nil {
		t.Fatalf("resume over the socket: %v", err)
	}

	notifyGW(t, rig.gw, api.MethodTokenListChanged, api.TokenListChangedParams{Hashes: []string{"h2"}})
	waitFor(t, func() bool { return sessionDone(s) })
	select {
	case <-sc.peer.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("socket holding the revoked session left open")
	}
}

// A gateway drop right after a switch to a socket link, while the old relay
// channel is still registered, leaves the socket link and its session alone:
// losing the uplink is not an admission reason.
func TestUplinkTeardownSparesSocketHolder(t *testing.T) {
	rig := newResumeRig(t, nil, map[string]string{"c1": "h1"})
	tok := rig.relay["c1"].identify(true)
	s := rig.session("c1")
	sc := dialSocket(t, rig.d)
	sc.identify()
	if _, _, err := sc.resume(tok, s.lastSeq()); err != nil {
		t.Fatalf("resume over the socket: %v", err)
	}

	rig.r.closeAll(closeShutdown)
	rig.d.sessions.endAll()
	if sessionDone(s) {
		t.Fatal("uplink teardown ended the session a socket holds")
	}
	select {
	case <-sc.peer.Done():
		t.Fatal("uplink teardown closed the socket holding the session")
	case <-time.After(100 * time.Millisecond):
	}
}

// An old link closed for an admission reason after a switch ends the session
// the new link holds, and closes the new link too.
func TestEndChanAfterSwitchClosesHolder(t *testing.T) {
	rig := newResumeRig(t, nil, map[string]string{"c1": "h1", "c2": "h1"})
	tok := rig.relay["c1"].identify(true)
	s := rig.session("c1")
	rig.relay["c2"].identify(true)
	m, _ := rig.relay["c2"].resume(tok, s.lastSeq())
	resumed(t, m)

	rig.r.endChan("c1")
	if !sessionDone(s) {
		t.Fatal("admission close of the old link left the session")
	}
	if rig.r.lookup("c2") != nil {
		t.Fatal("link holding the ended session left open")
	}
}

// A detached session whose client key stops being authorized ends at once:
// no channel is left for the channel recheck to find.
func TestRecheckUnauthorizedEndsDetachedSession(t *testing.T) {
	d := newE2ETestNode(t)
	kp := mustKeyPair(t)
	lockTrust(t, d, kp.Public)
	r, _, sess := relayClient(t, d, kp)
	r.closeChan("c1")
	if !sess.detached() {
		t.Fatal("transport close did not detach the session")
	}

	lockTrust(t, d) // the device is no longer authorized
	d.reevaluateTrustChannels()
	if !sessionDone(sess) {
		t.Fatal("detached session of an unauthorized client not ended")
	}
	if d.sessions.lookup(sess.Token()) != nil {
		t.Fatal("unauthorized detached session still resumable")
	}
}

// stuckChannel puts a resumable session admitted with tokenHash on a relay
// channel of r whose sink blocks every send, and starts a send on it.
func stuckChannel(t *testing.T, r *relayResponder, chanID, tokenHash string) (*linkSession, *blockingSink) {
	t.Helper()
	cs := r.insertPlain(chanID, "", tokenHash)
	r.d.sessions.end(cs.sess.Load())
	stuck := &blockingSink{entered: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(func() { close(stuck.release) })
	cs.sink = stuck
	s := r.d.sessions.create(chanPrincipal(cs), tokenHash, stuck)
	s.SetResumable(true)
	cs.sess.Store(s)
	go func() { _ = s.Notify("test.note", nil) }()
	<-stuck.entered
	return s, stuck
}

func returnsPromptly(t *testing.T, what string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); fn() }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("%s did not return promptly", what)
	}
}

// The uplink read loop handles relay.closed and token.list.changed by
// detaching or ending sessions. A send blocked on a channel's link must not
// hold them up.
func TestBlockedSendDoesNotStallTeardown(t *testing.T) {
	d := newE2ETestNode(t)
	r := d.newRelayResponder(nil)

	detached, _ := stuckChannel(t, r, "c1", "h1")
	returnsPromptly(t, "relay.closed", func() { r.closeChan("c1") })
	if sessionDone(detached) || !detached.detached() {
		t.Fatal("relay.closed did not detach the session")
	}

	revoked, _ := stuckChannel(t, r, "c2", "h2")
	r.binds.setValid(nil)
	returnsPromptly(t, "token revocation", func() {
		r.endRevoked()
		d.sessions.endRevoked(r.binds.tokenValid)
	})
	if !sessionDone(revoked) {
		t.Fatal("revocation left the session running")
	}
}

// detachedSession creates a session for p on d and detaches it.
func detachedSession(d *Node, p principal, admitHash string) *linkSession {
	sink := &fakeSessionSink{}
	s := d.sessions.create(p, admitHash, sink)
	s.SetResumable(true)
	d.sessions.detach(s, sink)
	return s
}

// A detached peer session ends once the trust log stops authorizing the
// peer's roster key.
func TestRecheckUnauthorizedEndsDetachedPeerSession(t *testing.T) {
	d := newE2ETestNode(t)
	d.SetE2EE(true)
	kp := mustKeyPair(t)
	d.roster.apply(api.NodeEvent{Type: api.NodeEventAdded, Node: api.NodeDescriptor{
		ID: "x", Online: true, IdentityPubKey: base64.StdEncoding.EncodeToString(kp.Public),
	}})
	lockTrust(t, d, kp.Public)
	sess := detachedSession(d, principal{peer: "x"}, "")
	other := detachedSession(d, principal{peer: "y"}, "")
	defer d.sessions.end(other)

	d.reevaluateTrustChannels()
	if sessionDone(sess) {
		t.Fatal("authorized peer's detached session ended")
	}
	lockTrust(t, d) // the peer's key is no longer authorized
	d.reevaluateTrustChannels()
	if !sessionDone(sess) {
		t.Fatal("detached session of an unauthorized peer not ended")
	}
	if sessionDone(other) {
		t.Fatal("peer session with no roster key ended by the trust recheck")
	}
}

// Quarantine ends every detached channel session, peer or client, and
// leaves owner sessions.
func TestQuarantineEndsDetachedSessions(t *testing.T) {
	d := newE2ETestNode(t)
	peer := detachedSession(d, principal{peer: "x"}, "")
	token := detachedSession(d, principal{token: "h1"}, "h1")
	key := detachedSession(d, clientKey("k"), "")
	owner := detachedSession(d, principal{owner: true}, "")
	defer d.sessions.end(owner)

	d.trustGate.Trip([]byte("genesis"))
	d.reevaluateTrustChannels()
	for _, s := range []*linkSession{peer, token, key} {
		if !sessionDone(s) {
			t.Fatalf("quarantine left the detached %+v session", s.principal)
		}
	}
	if sessionDone(owner) {
		t.Fatal("quarantine ended an owner session")
	}
}
