package node

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
)

type sentNote struct {
	method string
	seq    uint64
	enc    api.Encoding
	params []byte
}

type fakeSessionSink struct {
	mu    sync.Mutex
	notes []sentNote
	cbor  bool
}

func (f *fakeSessionSink) sendNote(method string, seq uint64, enc api.Encoding, params []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notes = append(f.notes, sentNote{method, seq, enc, params})
	return nil
}

func (f *fakeSessionSink) closeLink() {}

func (f *fakeSessionSink) remoteCBOR() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cbor
}

func (f *fakeSessionSink) SetRemoteCBOR(ok bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cbor = ok
}

func (f *fakeSessionSink) seqs() []uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]uint64, len(f.notes))
	for i, n := range f.notes {
		out[i] = n.seq
	}
	return out
}

func (f *fakeSessionSink) last() sentNote {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.notes[len(f.notes)-1]
}

func equalSeqs(t *testing.T, got []uint64, want ...uint64) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("seqs = %v, want %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("seqs = %v, want %v", got, want)
		}
	}
}

func notifyN(t *testing.T, s *linkSession, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		if err := s.Notify("test.note", map[string]int{"i": i}); err != nil {
			t.Fatalf("Notify: %v", err)
		}
	}
}

// lastSeq is the last sequence number s assigned.
func (s *linkSession) lastSeq() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seq
}

func clientKey(k string) principal { return principal{key: k} }

// createResumable is st.create for a client that declared resume, so sends
// carry seq.
func createResumable(st *sessionStore, p principal, sink sessionSink) *linkSession {
	s := st.create(p, "", sink)
	s.SetResumable(true)
	return s
}

func TestSessionSeqStartsAtOneAndIncrements(t *testing.T) {
	st := newSessionStore(sessionGrace, sessionRingBytes)
	sink := &fakeSessionSink{}
	s := createResumable(st, clientKey("a"), sink)
	defer st.end(s)
	notifyN(t, s, 3)
	equalSeqs(t, sink.seqs(), 1, 2, 3)
}

func TestSessionResumeResendsAfterLastSeq(t *testing.T) {
	st := newSessionStore(sessionGrace, sessionRingBytes)
	s := createResumable(st, clientKey("a"), &fakeSessionSink{})
	defer st.end(s)
	notifyN(t, s, 5)

	next := &fakeSessionSink{}
	got, tok, err := resumeNow(st, s.Token(), 2, clientKey("a"), next)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if got != s || tok == "" || tok != s.Token() {
		t.Fatalf("resume returned (%p, %q), want (%p, %q)", got, tok, s, s.Token())
	}
	notifyN(t, s, 1)
	equalSeqs(t, next.seqs(), 3, 4, 5, 6)
}

func TestSessionResumeStopsOldSink(t *testing.T) {
	st := newSessionStore(sessionGrace, sessionRingBytes)
	old := &fakeSessionSink{}
	s := createResumable(st, clientKey("a"), old)
	defer st.end(s)
	notifyN(t, s, 2)

	next := &fakeSessionSink{}
	if _, _, err := resumeNow(st, s.Token(), 2, clientKey("a"), next); err != nil {
		t.Fatalf("resume: %v", err)
	}
	notifyN(t, s, 2)
	equalSeqs(t, old.seqs(), 1, 2)
	equalSeqs(t, next.seqs(), 3, 4)

	st.detach(s, old) // the old channel closing later must not detach the session
	notifyN(t, s, 1)
	equalSeqs(t, next.seqs(), 3, 4, 5)
}

func TestSessionResumeTokenSingleUse(t *testing.T) {
	st := newSessionStore(sessionGrace, sessionRingBytes)
	s := createResumable(st, clientKey("a"), &fakeSessionSink{})
	defer st.end(s)
	oldTok := s.Token()

	first := &fakeSessionSink{}
	_, newTok, err := resumeNow(st, oldTok, 0, clientKey("a"), first)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if newTok == oldTok {
		t.Fatal("resume kept the old token")
	}
	if _, _, err := resumeNow(st, oldTok, 0, clientKey("a"), &fakeSessionSink{}); !errors.Is(err, errResumeUnknown) {
		t.Fatalf("second resume err = %v, want errResumeUnknown", err)
	}
	notifyN(t, s, 1)
	equalSeqs(t, first.seqs(), 1)
}

func TestSessionResumePrincipalRules(t *testing.T) {
	owner := principal{owner: true}
	tests := []struct {
		name    string
		created principal
		resume  principal
		ok      bool
	}{
		{"same key", clientKey("a"), clientKey("a"), true},
		{"other key", clientKey("a"), clientKey("b"), false},
		{"same token", principal{token: "h1"}, principal{token: "h1"}, true},
		{"other token", principal{token: "h1"}, principal{token: "h2"}, false},
		{"owner onto client session", clientKey("a"), owner, true},
		{"owner onto owner session", owner, owner, true},
		{"client onto owner session", owner, clientKey("a"), false},
		{"anonymous onto anonymous", principal{}, principal{}, false},
		{"owner onto anonymous", principal{}, owner, true},
		{"same peer", principal{peer: "a"}, principal{peer: "a"}, true},
		{"peer a onto peer b", principal{peer: "b"}, principal{peer: "a"}, false},
		{"owner onto peer session", principal{peer: "a"}, owner, false},
		{"client onto peer session", principal{peer: "a"}, clientKey("a"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := newSessionStore(sessionGrace, sessionRingBytes)
			holder := &fakeSessionSink{}
			s := createResumable(st, tt.created, holder)
			defer st.end(s)
			tok := s.Token()
			next := &fakeSessionSink{}
			_, _, err := resumeNow(st, tok, 0, tt.resume, next)
			if tt.ok {
				if err != nil {
					t.Fatalf("resume: %v", err)
				}
				return
			}
			if !errors.Is(err, errResumeDenied) {
				t.Fatalf("resume err = %v, want errResumeDenied", err)
			}
			if s.Token() != tok {
				t.Fatal("refused resume rotated the token")
			}
			notifyN(t, s, 1)
			equalSeqs(t, holder.seqs(), 1)
			equalSeqs(t, next.seqs())
		})
	}
}

func TestSessionResumeGap(t *testing.T) {
	st := newSessionStore(sessionGrace, sessionRingBytes)
	s := createResumable(st, clientKey("a"), &fakeSessionSink{})
	defer st.end(s)
	notifyN(t, s, 2)
	if _, _, err := resumeNow(st, s.Token(), 3, clientKey("a"), &fakeSessionSink{}); !errors.Is(err, errResumeGap) {
		t.Fatalf("resume past seq err = %v, want errResumeGap", err)
	}
}

func TestSessionRingTrimFailsOldResume(t *testing.T) {
	st := newSessionStore(sessionGrace, 64)
	s := createResumable(st, clientKey("a"), &fakeSessionSink{})
	defer st.end(s)
	notifyN(t, s, 20) // attached: the ring trims without ending the session
	if _, _, err := resumeNow(st, s.Token(), 0, clientKey("a"), &fakeSessionSink{}); !errors.Is(err, errResumeGap) {
		t.Fatalf("resume from 0 err = %v, want errResumeGap", err)
	}
	next := &fakeSessionSink{}
	if _, _, err := resumeNow(st, s.Token(), 19, clientKey("a"), next); err != nil {
		t.Fatalf("resume from 19: %v", err)
	}
	equalSeqs(t, next.seqs(), 20)
}

func TestSessionRingOverflowFailsResume(t *testing.T) {
	st := newSessionStore(sessionGrace, sessionRingBytes)
	sink := &fakeSessionSink{}
	s := createResumable(st, clientKey("a"), sink)
	tok := s.Token()
	st.detach(s, sink)

	chunk := strings.Repeat("x", 1<<20)
	for i := 0; i < 5; i++ {
		_ = s.Notify("test.note", chunk) // the overflowing notify reports the end
	}
	select {
	case <-s.Done():
	default:
		t.Fatal("session survived a ring overflow while detached")
	}
	if _, _, err := resumeNow(st, tok, 0, clientKey("a"), &fakeSessionSink{}); !errors.Is(err, errResumeUnknown) {
		t.Fatalf("resume err = %v, want errResumeUnknown", err)
	}
}

func TestSessionGraceExpiry(t *testing.T) {
	st := newSessionStore(50*time.Millisecond, sessionRingBytes)
	sink := &fakeSessionSink{}
	s := createResumable(st, clientKey("a"), sink)
	tok := s.Token()
	st.detach(s, sink)
	select {
	case <-s.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("detached session did not expire")
	}
	if _, _, err := resumeNow(st, tok, 0, clientKey("a"), &fakeSessionSink{}); !errors.Is(err, errResumeUnknown) {
		t.Fatalf("resume err = %v, want errResumeUnknown", err)
	}
}

func TestSessionResumeCancelsExpiry(t *testing.T) {
	st := newSessionStore(50*time.Millisecond, sessionRingBytes)
	sink := &fakeSessionSink{}
	s := createResumable(st, clientKey("a"), sink)
	defer st.end(s)
	st.detach(s, sink)
	if _, _, err := resumeNow(st, s.Token(), 0, clientKey("a"), &fakeSessionSink{}); err != nil {
		t.Fatalf("resume: %v", err)
	}
	select {
	case <-s.Done():
		t.Fatal("resumed session expired")
	case <-time.After(150 * time.Millisecond):
	}
}

func TestSessionDetachByStaleSinkIgnored(t *testing.T) {
	st := newSessionStore(50*time.Millisecond, sessionRingBytes)
	old := &fakeSessionSink{}
	s := createResumable(st, clientKey("a"), old)
	defer st.end(s)
	next := &fakeSessionSink{}
	if _, _, err := resumeNow(st, s.Token(), 0, clientKey("a"), next); err != nil {
		t.Fatalf("resume: %v", err)
	}
	st.detach(s, old)
	notifyN(t, s, 1)
	equalSeqs(t, next.seqs(), 1)
	select {
	case <-s.Done():
		t.Fatal("stale detach started expiry")
	case <-time.After(150 * time.Millisecond):
	}
}

func TestSessionNotifyWhileDetachedSucceeds(t *testing.T) {
	st := newSessionStore(sessionGrace, sessionRingBytes)
	sink := &fakeSessionSink{}
	s := createResumable(st, clientKey("a"), sink)
	defer st.end(s)
	st.detach(s, sink)
	notifyN(t, s, 3)
	next := &fakeSessionSink{}
	if _, _, err := resumeNow(st, s.Token(), 0, clientKey("a"), next); err != nil {
		t.Fatalf("resume: %v", err)
	}
	equalSeqs(t, next.seqs(), 1, 2, 3)
}

func TestSessionEndAndEndAll(t *testing.T) {
	st := newSessionStore(sessionGrace, sessionRingBytes)
	a := createResumable(st, clientKey("a"), &fakeSessionSink{})
	b := createResumable(st, clientKey("b"), &fakeSessionSink{})
	c := createResumable(st, clientKey("c"), &fakeSessionSink{})
	st.end(a)
	select {
	case <-a.Done():
	default:
		t.Fatal("end left the session running")
	}
	if err := a.Notify("test.note", nil); !errors.Is(err, errSessionEnded) {
		t.Fatalf("Notify after end err = %v, want errSessionEnded", err)
	}
	st.endAll()
	for _, s := range []*linkSession{b, c} {
		select {
		case <-s.Done():
		default:
			t.Fatal("endAll left a session running")
		}
		if _, _, err := resumeNow(st, s.Token(), 0, principal{owner: true}, &fakeSessionSink{}); !errors.Is(err, errResumeUnknown) {
			t.Fatalf("resume after endAll err = %v, want errResumeUnknown", err)
		}
	}
}

func TestSessionEncodesPerSink(t *testing.T) {
	st := newSessionStore(sessionGrace, sessionRingBytes)
	cborSink := &fakeSessionSink{cbor: true}
	s := createResumable(st, clientKey("a"), cborSink)
	defer st.end(s)

	data := []byte("hello")
	if err := s.Notify(api.MethodTerminalOutput, api.TerminalOutput{TermID: "t1", Data: data}); err != nil {
		t.Fatal(err)
	}
	data[0] = 'J' // later mutation must not reach the ring
	if err := s.Notify("test.note", map[string]string{"k": "v"}); err != nil {
		t.Fatal(err)
	}

	cborSink.mu.Lock()
	raw := cborSink.notes[0].params
	encs := []api.Encoding{cborSink.notes[0].enc, cborSink.notes[1].enc}
	cborSink.mu.Unlock()
	if encs[0] != api.EncodingCBOR || encs[1] != api.EncodingJSON {
		t.Fatalf("cbor sink got encodings %v", encs)
	}
	var out api.TerminalOutput
	if err := api.CBORUnmarshal(raw, &out); err != nil || out.TermID != "t1" || string(out.Data) != "hello" {
		t.Fatalf("cbor params = %+v, %v", out, err)
	}

	jsonSink := &fakeSessionSink{}
	if _, _, err := resumeNow(st, s.Token(), 0, clientKey("a"), jsonSink); err != nil {
		t.Fatalf("resume: %v", err)
	}
	first := jsonSink.seqs()
	equalSeqs(t, first, 1, 2)
	jsonSink.mu.Lock()
	jraw, jenc := jsonSink.notes[0].params, jsonSink.notes[0].enc
	jsonSink.mu.Unlock()
	if jenc != api.EncodingJSON {
		t.Fatalf("json sink got encoding %v", jenc)
	}
	out = api.TerminalOutput{}
	if err := json.Unmarshal(jraw, &out); err != nil || out.TermID != "t1" || string(out.Data) != "hello" {
		t.Fatalf("json params = %+v, %v", out, err)
	}
}

// A send takes its encoding from the holding sink's CBOR choice at send time.
func TestSessionSendFollowsSinkCBOR(t *testing.T) {
	st := newSessionStore(sessionGrace, sessionRingBytes)
	sink := &fakeSessionSink{}
	s := createResumable(st, clientKey("a"), sink)
	defer st.end(s)
	sink.SetRemoteCBOR(true)
	if err := s.Notify(api.MethodTerminalOutput, api.TerminalOutput{TermID: "t"}); err != nil {
		t.Fatal(err)
	}
	if enc := sink.last().enc; enc != api.EncodingCBOR {
		t.Fatalf("encoding = %v, want CBOR", enc)
	}
}

func TestSessionResumable(t *testing.T) {
	st := newSessionStore(sessionGrace, sessionRingBytes)
	s := st.create(clientKey("a"), "", &fakeSessionSink{})
	defer st.end(s)
	if s.Resumable() {
		t.Fatal("new session is resumable before the client declares it")
	}
	s.SetResumable(true)
	if !s.Resumable() {
		t.Fatal("SetResumable(true) not recorded")
	}
}

// A later identify without resume does not take back a resume the client
// already declared: its session keeps ringing and numbering.
func TestSessionResumableStaysOnce(t *testing.T) {
	st := newSessionStore(sessionGrace, sessionRingBytes)
	sink := &fakeSessionSink{}
	s := createResumable(st, clientKey("a"), sink)
	defer st.end(s)
	notifyN(t, s, 2)
	s.SetResumable(false)
	if !s.Resumable() {
		t.Fatal("SetResumable(false) undid an earlier SetResumable(true)")
	}
	notifyN(t, s, 1)
	equalSeqs(t, sink.seqs(), 1, 2, 3)
	if _, _, err := st.resume(s.Token(), 1, clientKey("a"), &fakeSessionSink{}); err != nil {
		t.Fatalf("resume after a later identify without resume: %v", err)
	}
}

func TestSessionExpiryNeverEndsResumed(t *testing.T) {
	st := newSessionStore(time.Millisecond, sessionRingBytes)
	cur := &fakeSessionSink{}
	s := createResumable(st, clientKey("a"), cur)
	defer func() { st.end(s) }()
	resumed := 0
	for i := 0; i < 300; i++ {
		st.detach(s, cur)
		time.Sleep(time.Duration(i%3) * 500 * time.Microsecond)
		next := &fakeSessionSink{}
		if _, _, err := resumeNow(st, s.Token(), 0, clientKey("a"), next); err != nil {
			// The grace ran out first; start over.
			cur = &fakeSessionSink{}
			s = createResumable(st, clientKey("a"), cur)
			continue
		}
		resumed++
		cur = next
		time.Sleep(2 * time.Millisecond)
		select {
		case <-s.Done():
			t.Fatalf("iteration %d: expiry ended a resumed session", i)
		default:
		}
	}
	if resumed == 0 {
		t.Fatal("no resume won against the grace timer")
	}
}

// blockingSink blocks every send until release is closed.
type blockingSink struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (b *blockingSink) sendNote(string, uint64, api.Encoding, []byte) error {
	b.once.Do(func() { close(b.entered) })
	<-b.release
	return nil
}

func (b *blockingSink) remoteCBOR() bool { return false }
func (b *blockingSink) closeLink()       {}

func TestSessionBlockedSendStallsOnlyItsSession(t *testing.T) {
	st := newSessionStore(sessionGrace, sessionRingBytes)
	stuck := &blockingSink{entered: make(chan struct{}), release: make(chan struct{})}
	a := createResumable(st, clientKey("a"), stuck)
	tokA := a.Token()
	go func() { _ = a.Notify("test.note", nil) }()
	<-stuck.entered

	resumeDone := make(chan struct{})
	go func() {
		defer close(resumeDone)
		_, _, _ = resumeNow(st, tokA, 0, clientKey("a"), &fakeSessionSink{})
	}()

	done := make(chan struct{})
	go func() {
		defer close(done)
		b := createResumable(st, clientKey("b"), &fakeSessionSink{})
		if _, _, err := resumeNow(st, b.Token(), 0, clientKey("b"), &fakeSessionSink{}); err != nil {
			t.Errorf("resume b: %v", err)
		}
		st.end(b)
		if _, _, err := resumeNow(st, "nope", 0, principal{owner: true}, &fakeSessionSink{}); !errors.Is(err, errResumeUnknown) {
			t.Errorf("resume unknown err = %v", err)
		}
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("a blocked send on one session stalled the store")
	}
	close(stuck.release)
	<-resumeDone
	st.endAll()
}

func TestSessionConcurrentStress(t *testing.T) {
	st := newSessionStore(time.Millisecond, 4096)
	first := &fakeSessionSink{}
	s := createResumable(st, clientKey("a"), first)
	var wg sync.WaitGroup
	stop := make(chan struct{})
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				_ = s.Notify("test.note", map[string]int{"g": g})
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		var cur sessionSink = first
		for i := 0; i < 500; i++ {
			if i%2 == 0 {
				st.detach(s, cur)
			}
			next := &fakeSessionSink{cbor: i%3 == 0}
			if _, _, err := resumeNow(st, s.Token(), s.lastSeq(), principal{owner: true}, next); err == nil {
				cur = next
				next.SetRemoteCBOR(i%2 == 0)
			}
			_ = s.Resumable()
		}
	}()
	time.Sleep(50 * time.Millisecond)
	st.end(s)
	close(stop)
	wg.Wait()
	select {
	case <-s.Done():
	default:
		t.Fatal("end left the session running")
	}
}

// A resume racing endAll must not leave the ended session in the store under
// the token it just installed. The resume looks the session up first, endAll
// snapshots the store next, and the resume takes the session's lock first.
func TestSessionEndAllRacingResume(t *testing.T) {
	st := newSessionStore(sessionGrace, sessionRingBytes)
	s := createResumable(st, clientKey("a"), &fakeSessionSink{})
	tok := s.Token()
	s.mu.Lock()
	resumed := make(chan struct{})
	go func() {
		defer close(resumed)
		_, _, _ = resumeNow(st, tok, 0, clientKey("a"), &fakeSessionSink{})
	}()
	time.Sleep(20 * time.Millisecond) // resume is past lookup, waiting on s.mu
	ended := make(chan struct{})
	go func() { defer close(ended); st.endAll() }()
	time.Sleep(20 * time.Millisecond) // endAll has snapshotted, waiting on s.mu
	s.mu.Unlock()
	<-resumed
	<-ended
	if !sessionDone(s) {
		t.Fatal("endAll left the session running")
	}
	st.mu.Lock()
	left := len(st.byToken)
	st.mu.Unlock()
	if left != 0 {
		t.Fatalf("store holds %d ended sessions", left)
	}
}

func TestSessionEndRevoked(t *testing.T) {
	st := newSessionStore(sessionGrace, sessionRingBytes)
	held := st.create(clientKey("a"), "h1", &fakeSessionSink{})
	sink := &fakeSessionSink{}
	detached := st.create(clientKey("b"), "h1", sink)
	st.detach(detached, sink)
	kept := st.create(clientKey("c"), "h2", &fakeSessionSink{})
	noHash := st.create(principal{peer: "n2"}, "", &fakeSessionSink{})

	st.endRevoked(func(h string) bool { return h == "h2" })
	if !sessionDone(held) || !sessionDone(detached) {
		t.Fatal("revoked session left running")
	}
	if sessionDone(kept) || sessionDone(noHash) {
		t.Fatal("endRevoked ended a session it should keep")
	}
}

// resumeNow is st.resume followed at once by the replay a reply would release.
func resumeNow(st *sessionStore, token string, lastSeq uint64, p principal, sink sessionSink) (*linkSession, string, error) {
	s, tok, err := st.resume(token, lastSeq, p, sink)
	if err == nil {
		s.replay(sink)
	}
	return s, tok, err
}

func TestSessionResumeHoldsLiveUntilReplay(t *testing.T) {
	st := newSessionStore(sessionGrace, 64)
	s := createResumable(st, clientKey("a"), &fakeSessionSink{})
	defer st.end(s)
	notifyN(t, s, 2)

	next := &fakeSessionSink{}
	if _, _, err := st.resume(s.Token(), 1, clientKey("a"), next); err != nil {
		t.Fatalf("resume: %v", err)
	}
	notifyN(t, s, 10) // past the ring bound: nothing replay owes is trimmed
	equalSeqs(t, next.seqs())
	s.replay(next)
	equalSeqs(t, next.seqs(), 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12)
	notifyN(t, s, 1)
	if got := next.last().seq; got != 13 {
		t.Fatalf("live seq after replay = %d, want 13", got)
	}
}

func TestSessionUnresumableSkipsRing(t *testing.T) {
	st := newSessionStore(sessionGrace, sessionRingBytes)
	sink := &fakeSessionSink{}
	s := st.create(clientKey("a"), "", sink)
	defer st.end(s)
	notifyN(t, s, 2)
	s.SetResumable(false)
	if err := s.Notify(api.MethodTerminalOutput, api.TerminalOutput{TermID: "t", Data: []byte("hi")}); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	s.mu.Lock()
	ringLen := len(s.ring)
	s.mu.Unlock()
	if ringLen != 0 {
		t.Fatalf("ring holds %d entries after identify without resume", ringLen)
	}
	if enc := sink.last().enc; enc != api.EncodingJSON {
		t.Fatalf("JSON sink got encoding %v, want JSON", enc)
	}
	if _, _, err := st.resume(s.Token(), s.lastSeq(), clientKey("a"), &fakeSessionSink{}); !errors.Is(err, errResumeDenied) {
		t.Fatalf("resume of an unringed session = %v, want errResumeDenied", err)
	}
}

// SetResumable(true) waits for a send in flight, so no notification the
// session numbered goes out unnumbered after the identify reply.
func TestSetResumableWaitsForSendInFlight(t *testing.T) {
	st := newSessionStore(sessionGrace, sessionRingBytes)
	stuck := &blockingSink{entered: make(chan struct{}), release: make(chan struct{})}
	s := st.create(clientKey("a"), "", stuck)
	go func() { _ = s.Notify("test.note", nil) }()
	<-stuck.entered

	flipped := make(chan struct{})
	go func() { s.SetResumable(true); close(flipped) }()
	select {
	case <-flipped:
		t.Fatal("SetResumable(true) returned while a send was in flight")
	case <-time.After(100 * time.Millisecond):
	}
	close(stuck.release)
	select {
	case <-flipped:
	case <-time.After(2 * time.Second):
		t.Fatal("SetResumable(true) never returned")
	}
	st.end(s)
}

// closingSink records closeLink.
type closingSink struct {
	fakeSessionSink
	closed atomic.Bool
}

func (c *closingSink) closeLink() { c.closed.Store(true) }

// A peer's sessions, held or detached, end as soon as the roster reports the
// peer offline, removed, or back on a new uplink; other sessions stay.
func TestPeerSessionsEndWhenPeerLeavesRoster(t *testing.T) {
	d := &Node{roster: newPeerRoster(func() string { return "self" }), sessions: newSessionStore(sessionGrace, sessionRingBytes)}
	stop := make(chan struct{})
	defer close(stop)
	d.watchPeerSessions(stop)
	for _, id := range []string{"x", "y", "z"} {
		d.roster.apply(api.NodeEvent{Type: api.NodeEventAdded, Node: api.NodeDescriptor{ID: id, Online: true}})
	}
	newPeer := func(id string) (*linkSession, *closingSink) {
		sink := &closingSink{}
		s := d.sessions.create(principal{peer: id}, "", sink)
		s.peerUplink.Store(d.roster.uplink(id))
		return s, sink
	}
	x, xSink := newPeer("x")
	y, _ := newPeer("y")
	z, _ := newPeer("z")
	detached, _ := newPeer("x")
	d.sessions.detach(detached, detached.sink)
	client := d.sessions.create(clientKey("x"), "", &fakeSessionSink{})
	defer d.sessions.end(client)

	ended := func(s *linkSession) bool {
		select {
		case <-s.Done():
			return true
		case <-time.After(2 * time.Second):
			return false
		}
	}
	d.roster.apply(api.NodeEvent{Type: api.NodeEventOffline, Node: api.NodeDescriptor{ID: "x"}})
	if !ended(x) || !ended(detached) {
		t.Fatal("peer x's sessions outlived its offline event")
	}
	if !xSink.closed.Load() {
		t.Fatal("link holding peer x's session stayed open")
	}
	d.roster.apply(api.NodeEvent{Type: api.NodeEventRemoved, Node: api.NodeDescriptor{ID: "y"}})
	if !ended(y) {
		t.Fatal("peer y's session outlived its removal")
	}
	d.roster.apply(api.NodeEvent{Type: api.NodeEventOnline, Node: api.NodeDescriptor{ID: "z", Online: true}})
	if !ended(z) {
		t.Fatal("peer z's session outlived z coming back on a new uplink")
	}
	select {
	case <-client.Done():
		t.Fatal("client session ended on a roster change")
	default:
	}
}

// fakeClock is a session store clock a test moves by hand.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func withFakeClock(st *sessionStore) *fakeClock {
	c := &fakeClock{now: time.Unix(1000, 0)}
	st.now = c.Now
	return c
}

// The ring keeps no notification older than the grace period, even while a
// channel holds the session; a resume that needs one is refused.
func TestSessionRingTrimsByAge(t *testing.T) {
	st := newSessionStore(time.Minute, sessionRingBytes)
	clock := withFakeClock(st)
	s := createResumable(st, clientKey("a"), &fakeSessionSink{})
	defer st.end(s)
	notifyN(t, s, 3)
	clock.advance(2 * time.Minute)
	notifyN(t, s, 1)
	s.mu.Lock()
	ringLen := len(s.ring)
	s.mu.Unlock()
	if ringLen != 1 {
		t.Fatalf("ring holds %d entries, want 1 (the others aged out)", ringLen)
	}
	if _, _, err := resumeNow(st, s.Token(), 0, clientKey("a"), &fakeSessionSink{}); !errors.Is(err, errResumeGap) {
		t.Fatalf("resume behind the aged-out entries = %v, want errResumeGap", err)
	}
	next := &fakeSessionSink{}
	if _, _, err := resumeNow(st, s.Token(), 3, clientKey("a"), next); err != nil {
		t.Fatalf("resume from 3: %v", err)
	}
	equalSeqs(t, next.seqs(), 4)
}

// A resume trims by age before checking last_seq, so a quiet session cannot
// resend entries older than the grace period.
func TestSessionResumeTrimsByAge(t *testing.T) {
	st := newSessionStore(time.Minute, sessionRingBytes)
	clock := withFakeClock(st)
	s := createResumable(st, clientKey("a"), &fakeSessionSink{})
	defer st.end(s)
	notifyN(t, s, 2)
	clock.advance(2 * time.Minute)
	if _, _, err := resumeNow(st, s.Token(), 1, clientKey("a"), &fakeSessionSink{}); !errors.Is(err, errResumeGap) {
		t.Fatalf("resume needing an aged-out entry = %v, want errResumeGap", err)
	}
	if _, _, err := resumeNow(st, s.Token(), 2, clientKey("a"), &fakeSessionSink{}); err != nil {
		t.Fatalf("resume needing nothing: %v", err)
	}
}

// Entries aging out of a detached session's ring do not end it: only a byte
// overflow drops what an unresumed client may not have seen.
func TestSessionAgeTrimKeepsDetachedSession(t *testing.T) {
	st := newSessionStore(time.Minute, sessionRingBytes)
	clock := withFakeClock(st)
	sink := &fakeSessionSink{}
	s := createResumable(st, clientKey("a"), sink)
	defer st.end(s)
	notifyN(t, s, 2)
	st.detach(s, sink)
	clock.advance(2 * time.Minute)
	if err := s.Notify("test.note", nil); err != nil {
		t.Fatalf("Notify while detached: %v", err)
	}
	if sessionDone(s) {
		t.Fatal("age trim ended a detached session")
	}
	next := &fakeSessionSink{}
	if _, _, err := resumeNow(st, s.Token(), 2, clientKey("a"), next); err != nil {
		t.Fatalf("resume from 2: %v", err)
	}
	equalSeqs(t, next.seqs(), 3)
}

func (s *linkSession) ringLenForTest() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.ring)
}

// A session keeps nothing for resume until its client declares resume, so a
// caller that never identifies (a local tool, an old peer) holds no ring.
// Numbering still starts at 1, and a resume from before the declaration is
// refused.
func TestSessionRingsOnlyAfterResumeDeclared(t *testing.T) {
	st := newSessionStore(sessionGrace, sessionRingBytes)
	sink := &fakeSessionSink{}
	s := st.create(clientKey("a"), "", sink)
	defer st.end(s)
	notifyN(t, s, 3)
	if n := s.ringLenForTest(); n != 0 {
		t.Fatalf("ring holds %d entries before resume was declared", n)
	}
	if _, _, err := st.resume(s.Token(), 3, clientKey("a"), &fakeSessionSink{}); !errors.Is(err, errResumeDenied) {
		t.Fatalf("resume before resume was declared = %v, want errResumeDenied", err)
	}
	s.SetResumable(true)
	notifyN(t, s, 2)
	equalSeqs(t, sink.seqs(), 0, 0, 0, 4, 5)
	if _, _, err := resumeNow(st, s.Token(), 2, clientKey("a"), &fakeSessionSink{}); !errors.Is(err, errResumeGap) {
		t.Fatalf("resume from before the declaration = %v, want errResumeGap", err)
	}
	next := &fakeSessionSink{}
	if _, _, err := resumeNow(st, s.Token(), 3, clientKey("a"), next); err != nil {
		t.Fatalf("resume from 3: %v", err)
	}
	equalSeqs(t, next.seqs(), 4, 5)
}

// Sends leave a session's lock before writing, but still reach the sink in
// seq order however many goroutines notify.
func TestSessionSendsInSeqOrderUnderConcurrency(t *testing.T) {
	st := newSessionStore(sessionGrace, sessionRingBytes)
	sink := &fakeSessionSink{}
	s := createResumable(st, clientKey("a"), sink)
	defer st.end(s)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				_ = s.Notify("test.note", nil)
			}
		}()
	}
	wg.Wait()
	got := sink.seqs()
	if len(got) != 1600 {
		t.Fatalf("sink got %d notes, want 1600", len(got))
	}
	for i, seq := range got {
		if seq != uint64(i+1) {
			t.Fatalf("note %d has seq %d, want %d", i, seq, i+1)
		}
	}
}

// The resume window runs from the detach: notifications sent before the
// detach, which the dying link may have lost, stay resendable for the whole
// grace period after it, however long ago they were sent.
func TestSessionResumeWindowCountsFromDetach(t *testing.T) {
	st := newSessionStore(time.Minute, sessionRingBytes)
	clock := withFakeClock(st)
	sink := &fakeSessionSink{}
	s := createResumable(st, clientKey("a"), sink)
	defer st.end(s)
	notifyN(t, s, 2) // lost on a link that has died but is not yet detected
	clock.advance(30 * time.Second)
	st.detach(s, sink)
	clock.advance(50 * time.Second) // 80 s after the sends, 50 s after the detach
	notifyN(t, s, 1)
	next := &fakeSessionSink{}
	if _, _, err := resumeNow(st, s.Token(), 0, clientKey("a"), next); err != nil {
		t.Fatalf("resume within the grace of the detach: %v", err)
	}
	equalSeqs(t, next.seqs(), 1, 2, 3)
}

// An owner session survives an uplink drop whether a link holds it or it is
// detached, as when its SSH link is reconnecting.
func TestSessionEndAllKeepsOwnerSessions(t *testing.T) {
	st := newSessionStore(sessionGrace, sessionRingBytes)
	held := createResumable(st, principal{owner: true}, &fakeSessionSink{})
	defer st.end(held)
	sink := &fakeSessionSink{}
	detached := createResumable(st, principal{owner: true}, sink)
	defer st.end(detached)
	st.detach(detached, sink)
	client := createResumable(st, clientKey("a"), &fakeSessionSink{})

	st.endAll()
	if sessionDone(held) || sessionDone(detached) {
		t.Fatal("endAll ended an owner session")
	}
	if !sessionDone(client) {
		t.Fatal("endAll left a client session running")
	}
}

// noteKB is a notification of 1011 ring bytes: a 9-byte method and a
// 1002-byte JSON string.
func noteKB(t *testing.T, s *linkSession, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		_ = s.Notify("test.note", strings.Repeat("x", 1000))
	}
}

// Over the node-wide bound, the store ends the session detached longest
// first; that session can only be reopened, and the others are untouched.
func TestSessionStoreTotalEndsOldestDetached(t *testing.T) {
	st := newSessionStore(sessionGrace, sessionRingBytes)
	st.totalBytes = 5000
	clock := withFakeClock(st)
	detach := func() (*linkSession, *fakeSessionSink) {
		sink := &fakeSessionSink{}
		s := createResumable(st, clientKey("a"), sink)
		noteKB(t, s, 2)
		st.detach(s, sink)
		clock.advance(time.Second)
		return s, sink
	}
	older, _ := detach()
	olderTok := older.Token()
	newer, _ := detach()
	defer st.end(newer)
	held := createResumable(st, clientKey("a"), &fakeSessionSink{})
	defer st.end(held)
	noteKB(t, held, 2)

	if !sessionDone(older) {
		t.Fatal("the session detached longest survived the node-wide bound")
	}
	if sessionDone(newer) || sessionDone(held) {
		t.Fatal("the node-wide bound ended more than the oldest detached session")
	}
	if got := st.ringTotal.Load(); got > int64(st.totalBytes) {
		t.Fatalf("rings hold %d bytes, want at most %d", got, st.totalBytes)
	}
	if _, _, err := resumeNow(st, olderTok, 0, clientKey("a"), &fakeSessionSink{}); !errors.Is(err, errResumeUnknown) {
		t.Fatalf("resume of the ended session = %v, want errResumeUnknown", err)
	}
	next := &fakeSessionSink{}
	if _, _, err := resumeNow(st, newer.Token(), 0, clientKey("a"), next); err != nil {
		t.Fatalf("resume of the newer detached session: %v", err)
	}
	equalSeqs(t, next.seqs(), 1, 2)
}

// With no session detached, the store drops the oldest notifications of the
// largest rings, keeping each ring's newest; a resume that needs a dropped one
// is refused.
func TestSessionStoreTotalTrimsLargestWhenNoneDetached(t *testing.T) {
	st := newSessionStore(sessionGrace, sessionRingBytes)
	st.totalBytes = 3000
	x := createResumable(st, clientKey("a"), &fakeSessionSink{})
	defer st.end(x)
	y := createResumable(st, clientKey("a"), &fakeSessionSink{})
	defer st.end(y)
	noteKB(t, x, 3)
	noteKB(t, y, 1)

	if sessionDone(x) || sessionDone(y) {
		t.Fatal("the node-wide bound ended an attached session")
	}
	if got := st.ringTotal.Load(); got != 2022 {
		t.Fatalf("rings hold %d bytes, want 2022", got)
	}
	if n := x.ringLenForTest(); n != 1 {
		t.Fatalf("largest ring holds %d entries, want 1", n)
	}
	if n := y.ringLenForTest(); n != 1 {
		t.Fatalf("smaller ring holds %d entries, want 1", n)
	}
	if _, _, err := resumeNow(st, x.Token(), 1, clientKey("a"), &fakeSessionSink{}); !errors.Is(err, errResumeGap) {
		t.Fatalf("resume needing a trimmed entry = %v, want errResumeGap", err)
	}
}

// Ending a session releases its ring from the node-wide total.
func TestSessionStoreTotalReleasedOnEnd(t *testing.T) {
	st := newSessionStore(sessionGrace, sessionRingBytes)
	s := createResumable(st, clientKey("a"), &fakeSessionSink{})
	noteKB(t, s, 2)
	if got := st.ringTotal.Load(); got != 2022 {
		t.Fatalf("rings hold %d bytes, want 2022", got)
	}
	st.end(s)
	if got := st.ringTotal.Load(); got != 0 {
		t.Fatalf("rings hold %d bytes after the end, want 0", got)
	}
}

// A trim goes well below the node-wide bound, so the notifications after it
// do not each trim again.
func TestSessionStoreTotalTrimLeavesHeadroom(t *testing.T) {
	st := newSessionStore(sessionGrace, sessionRingBytes)
	st.totalBytes = 8090 // eight notes fit
	x := createResumable(st, clientKey("a"), &fakeSessionSink{})
	defer st.end(x)
	noteKB(t, x, 9)
	if n := x.ringLenForTest(); n != 7 {
		t.Fatalf("ring holds %d entries after the trim, want 7 (at most %d bytes)", n, st.trimTarget())
	}
	noteKB(t, x, 1)
	if n := x.ringLenForTest(); n != 8 {
		t.Fatalf("ring holds %d entries, want 8: a note under the bound trimmed", n)
	}
}
