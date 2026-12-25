package node

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
)

// orderRig is a link session with links that hold it, for driving its input
// order directly.
type orderRig struct {
	t      *testing.T
	st     *sessionStore
	sess   *linkSession
	waited chan struct{} // gets a value each time an input starts waiting
}

func newOrderRig(t *testing.T) *orderRig {
	t.Helper()
	st := newSessionStore(time.Minute, 1<<16)
	s := st.create(principal{owner: true}, "", nil)
	t.Cleanup(func() { st.end(s) })
	o := &orderRig{t: t, st: st, sess: s, waited: make(chan struct{}, 64)}
	s.inputs.onWait = func() { o.waited <- struct{}{} }
	return o
}

// link returns a new link holding the session, and its close.
func (o *orderRig) link() (*sessionHold, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	o.t.Cleanup(cancel)
	h := &sessionHold{ctx: ctx}
	o.sess.addLink(h)
	return h, cancel
}

// read reads an input request on h, as a link's read loop does.
func (o *orderRig) read(h *sessionHold) (context.Context, *linkReq) {
	r := newLinkReq(nil, h, o.sess, api.MethodTerminalInput)
	return r.ctx(h.ctx), r
}

type orderResult struct {
	seq uint64
	err error
}

// order runs orderInput for seq on a request read on h, in the background.
func (o *orderRig) order(h *sessionHold, seq uint64) <-chan orderResult {
	ctx, r := o.read(h)
	return o.orderRead(ctx, r, seq)
}

// orderRead runs orderInput for seq on a request already read.
func (o *orderRig) orderRead(ctx context.Context, r *linkReq, seq uint64) <-chan orderResult {
	ch := make(chan orderResult, 1)
	go func() {
		defer r.done()
		err := orderInput(ctx, "t:t1", seq)
		ch <- orderResult{seq: seq, err: err}
	}()
	return ch
}

// waiting returns once n more inputs started waiting in the order.
func (o *orderRig) waiting(n int) {
	o.t.Helper()
	for i := range n {
		select {
		case <-o.waited:
		case <-time.After(5 * time.Second):
			o.t.Fatalf("%d inputs started waiting, want %d", i, n)
		}
	}
}

func mustGo(t *testing.T, ch <-chan orderResult) orderResult {
	t.Helper()
	select {
	case r := <-ch:
		if r.err != nil {
			t.Fatalf("input %d: %v", r.seq, r.err)
		}
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("input did not go")
	}
	return orderResult{}
}

func mustWait(t *testing.T, ch <-chan orderResult) {
	t.Helper()
	select {
	case r := <-ch:
		t.Fatalf("input %d went early (err %v)", r.seq, r.err)
	default:
	}
}

// Input read on a link in order starts in input_seq order, however its
// requests reach the order, and does not wait for the input before it to
// finish.
func TestInputOrderFollowsSeq(t *testing.T) {
	o := newOrderRig(t)
	h, _ := o.link()
	ctx1, r1 := o.read(h)
	ctx2, r2 := o.read(h)
	ctx3, r3 := o.read(h)
	third := o.orderRead(ctx3, r3, 3)
	second := o.orderRead(ctx2, r2, 2)
	o.waiting(2)
	mustWait(t, third)
	mustWait(t, second)
	mustGo(t, o.orderRead(ctx1, r1, 1))
	mustGo(t, second)
	mustGo(t, third)
	in := &o.sess.inputs
	in.mu.Lock()
	next := in.byTarget["t:t1"].next
	in.mu.Unlock()
	if next != 4 {
		t.Fatalf("next = %d, want 4", next)
	}
}

// A gap left by a link that closed is skipped once no other link that held
// the session is open; the closed link's input is refused after.
func TestInputOrderSkipsGapOfClosedLink(t *testing.T) {
	o := newOrderRig(t)
	old, closeOld := o.link()
	ctxOld, rOld := o.read(old)
	cur, _ := o.link()
	second := o.order(cur, 2)
	o.waiting(1)
	mustWait(t, second)
	closeOld()
	mustGo(t, second)
	if r := <-o.orderRead(ctxOld, rOld, 1); r.err == nil {
		t.Fatal("input of the closed link applied after the input after it")
	}
}

// A gap is skipped after inputGapWait while a link that held the session
// stays open.
func TestInputOrderSkipsGapAfterWait(t *testing.T) {
	prev := inputGapWait
	inputGapWait = 20 * time.Millisecond
	t.Cleanup(func() { inputGapWait = prev })
	o := newOrderRig(t)
	o.link()
	cur, _ := o.link()
	mustGo(t, o.order(cur, 2))
	if r := <-o.order(cur, 1); !errors.Is(r.err, errInputSeq) {
		t.Fatalf("skipped input: err %v, want %v", r.err, errInputSeq)
	}
}

// Input read on the waiter's own link but not yet in the order is not
// skipped, until its request ends.
func TestInputOrderWaitsForReadInput(t *testing.T) {
	o := newOrderRig(t)
	h, _ := o.link()
	_, r1 := o.read(h)
	second := o.order(h, 2)
	o.waiting(1)
	mustWait(t, second)
	r1.done() // its handler failed before the order
	mustGo(t, second)
}

// Input at or below input already applied, or a second copy of a waiting
// one, is refused.
func TestInputOrderRefusesStaleSeq(t *testing.T) {
	o := newOrderRig(t)
	h, _ := o.link()
	o.link() // keeps gaps open
	mustGo(t, o.order(h, 1))
	if r := <-o.order(h, 1); !errors.Is(r.err, errInputSeq) {
		t.Fatalf("repeated input: err %v, want %v", r.err, errInputSeq)
	}
	third := o.order(h, 3)
	o.waiting(1)
	if r := <-o.order(h, 3); !errors.Is(r.err, errInputSeq) {
		t.Fatalf("second copy of a waiting input: err %v, want %v", r.err, errInputSeq)
	}
	mustGo(t, o.order(h, 2))
	mustGo(t, third)
}

// A waiter whose link closes fails without skipping the input before it.
func TestInputOrderWaiterFailsOnLinkClose(t *testing.T) {
	o := newOrderRig(t)
	h, _ := o.link()
	other, closeOther := o.link()
	second := o.order(other, 2)
	o.waiting(1)
	closeOther()
	if r := <-second; r.err == nil {
		t.Fatal("waiter on a closed link went")
	}
	mustGo(t, o.order(h, 1))
	mustGo(t, o.order(h, 2))
}

// Unnumbered input goes at once, past numbered input that waits.
func TestInputOrderUnnumberedGoesAtOnce(t *testing.T) {
	o := newOrderRig(t)
	h, _ := o.link()
	o.link()
	second := o.order(h, 2)
	o.waiting(1)
	mustGo(t, o.order(h, 0))
	mustWait(t, second)
	mustGo(t, o.order(h, 1))
	mustGo(t, second)
}

// Input read on a link while it held another session counts in the wait of
// the session the link holds now: once the last such request reaches its
// order, that session's waiter goes without waiting out inputGapWait.
func TestInputOrderTicketDropWakesHoldSession(t *testing.T) {
	prev := inputGapWait
	inputGapWait = time.Minute
	t.Cleanup(func() { inputGapWait = prev })
	o := newOrderRig(t)
	h, _ := o.link()
	h.sess.Store(o.sess)
	_, rOld := o.read(h)
	next := o.st.create(principal{owner: true}, "", nil)
	t.Cleanup(func() { o.st.end(next) })
	next.inputs.onWait = func() { o.waited <- struct{}{} }
	h.sess.Store(next)
	next.addLink(h)
	r := newLinkReq(nil, h, next, api.MethodTerminalInput)
	second := o.orderRead(r.ctx(h.ctx), r, 2)
	o.waiting(1)
	mustWait(t, second)
	rOld.done()
	mustGo(t, second)
}

// A target's order is dropped once the target is gone and none of its input
// waits; a waiter keeps it until it leaves.
func TestInputOrderForgetsGoneTarget(t *testing.T) {
	o := newOrderRig(t)
	h, _ := o.link()
	o.link()
	mustGo(t, o.order(h, 1))
	third := o.order(h, 3)
	o.waiting(1)
	in := &o.sess.inputs
	in.forget("t:t1")
	in.mu.Lock()
	_, kept := in.byTarget["t:t1"]
	in.mu.Unlock()
	if !kept {
		t.Fatal("order dropped while input waits in it")
	}
	mustGo(t, o.order(h, 2))
	mustGo(t, third)
	in.mu.Lock()
	_, kept = in.byTarget["t:t1"]
	in.mu.Unlock()
	if kept {
		t.Fatal("order of a gone target kept after its last waiter left")
	}
}

// terminal.input over the local socket goes through the input order.
func TestSocketTerminalInputOrdered(t *testing.T) {
	d := newE2ETestNode(t)
	sc := dialSocket(t, d)
	sc.identify()
	in := api.TerminalInputParams{TermID: "nope", Data: []byte("x"), InputSeq: 1}
	if _, err := sc.call(api.MethodTerminalInput, in, nil); err == nil || errors.Is(err, errInputSeq) {
		t.Fatalf("first input: err %v, want unknown term_id", err)
	}
	_, err := sc.call(api.MethodTerminalInput, in, nil)
	var rpcErr *api.RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Message != errInputSeq.Message {
		t.Fatalf("repeated input: err %v, want %v", err, errInputSeq)
	}
}
