package node

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
)

// inputGapWait bounds how long numbered input waits for the input numbered
// before it while a link that could still carry that input is open.
var inputGapWait = 5 * time.Second

// errInputSeq refuses input numbered at or below input already applied or
// skipped for its target.
var errInputSeq = &api.RPCError{Code: api.CodeInvalidRequest, Message: "input_seq out of order"}

// inputOrder starts one target's numbered input in input_seq order.
type inputOrder struct {
	next    uint64          // the input_seq that goes next
	waiting map[uint64]bool // input_seqs waiting their turn
	// busy is set while an input that the next one waits to finish runs.
	busy bool
	gone bool // the target is gone: dropped once none waits or runs
}

// idle reports whether no input of o waits or runs.
func (o *inputOrder) idle() bool { return len(o.waiting) == 0 && !o.busy }

// minWaiting returns the lowest waiting input_seq.
func (o *inputOrder) minWaiting() uint64 {
	var lo uint64
	for seq := range o.waiting {
		if lo == 0 || seq < lo {
			lo = seq
		}
	}
	return lo
}

// sessionInputs orders a link session's numbered input per target, across
// the links that hold the session in turn.
type sessionInputs struct {
	mu       sync.Mutex
	byTarget map[string]*inputOrder
	// links are the open links that have held the session: input numbered
	// before a waiting one can still arrive on any of them.
	links map[*sessionHold]struct{}
	// changed is closed and replaced whenever a waiter may go.
	changed chan struct{}
	// onWait, when set, runs under mu when an input starts to wait.
	// Test-only.
	onWait func()
}

// broadcastLocked wakes every waiter. The caller holds mu.
func (in *sessionInputs) broadcastLocked() {
	if in.changed != nil {
		close(in.changed)
	}
	in.changed = make(chan struct{})
}

// addLink notes that h holds s, until h's link closes.
func (s *linkSession) addLink(h *sessionHold) {
	in := &s.inputs
	in.mu.Lock()
	defer in.mu.Unlock()
	if _, ok := in.links[h]; ok || h.ctx.Err() != nil {
		return
	}
	if in.links == nil {
		in.links = map[*sessionHold]struct{}{}
	}
	in.links[h] = struct{}{}
	context.AfterFunc(h.ctx, func() {
		in.mu.Lock()
		delete(in.links, h)
		in.broadcastLocked()
		in.mu.Unlock()
	})
}

// quietLocked reports whether no input can still arrive for the session
// before the input read on own as readNo, other than what waits: every link
// that has held the session, other than own, has closed, and no input read
// on own before it is still on its way to the order. Input read on own after
// it cannot come before it, as a client writes the input of a link in order.
// Input of a closed link is refused once it reaches the order. The caller
// holds mu.
func (in *sessionInputs) quietLocked(own *sessionHold, readNo uint64) bool {
	if own != nil && own.reading.before(readNo) {
		return false
	}
	for h := range in.links {
		if h != own && h.ctx.Err() == nil {
			return false
		}
	}
	return true
}

// orderInput waits until the input numbered seq for target, arriving on the
// request in ctx, may start: once the input numbered before it has started.
// It does not wait for that input to finish, so input to one target runs
// concurrently, as requests on one link do. Input with seq 0 starts at once.
// Input waits while input numbered before it is missing, until that arrives,
// until every other link that has held the session has closed, or for
// inputGapWait; the missing input is then skipped. It fails, skipping
// nothing, if the request's link or the session ends first.
func orderInput(ctx context.Context, target string, seq uint64) error {
	_, err := startInput(ctx, target, seq, false)
	return err
}

// orderInputDone is orderInput for input that also finishes in input_seq
// order: it waits, too, until the input numbered before it has finished, and
// the input after it waits for the done it returns. A link serves its
// terminal input one request at a time, so this keeps a link's terminal.close
// behind input that another link carries for the same terminal.
func orderInputDone(ctx context.Context, target string, seq uint64) (done func(), err error) {
	return startInput(ctx, target, seq, true)
}

func startInput(ctx context.Context, target string, seq uint64, untilDone bool) (func(), error) {
	r := linkReqFrom(ctx)
	if r == nil || r.sess == nil {
		return func() {}, nil
	}
	in := &r.sess.inputs
	if seq == 0 {
		in.mu.Lock()
		r.dropTicketLocked()
		in.mu.Unlock()
		r.wakeHoldSession()
		return func() {}, nil
	}
	o, err := in.wait(ctx, r, target, seq, untilDone)
	if err != nil || !untilDone {
		return func() {}, err
	}
	var once sync.Once
	return func() { once.Do(func() { in.finish(target, o) }) }, nil
}

func (in *sessionInputs) wait(ctx context.Context, r *linkReq, target string, seq uint64, untilDone bool) (*inputOrder, error) {
	sess, h := r.sess, r.hold
	ended := func() error {
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case h != nil && h.ctx.Err() != nil:
			return context.Canceled
		case sess.ctx.Err() != nil:
			return errors.New("session ended")
		}
		return nil
	}
	var linkDone <-chan struct{}
	if h != nil {
		linkDone = h.ctx.Done()
	}
	defer r.wakeHoldSession()
	in.mu.Lock()
	defer in.mu.Unlock()
	// The request's count in reading ends under mu, once it is in the order
	// or refused, so a waiter never sees it in neither.
	defer r.dropTicketLocked()
	// Checked under mu: once a link is seen closed, none of its input can
	// still be applied, so skipping what it carried cannot reorder.
	if err := ended(); err != nil {
		return nil, err
	}
	if in.byTarget == nil {
		in.byTarget = map[string]*inputOrder{}
	}
	o := in.byTarget[target]
	if o == nil {
		o = &inputOrder{next: 1, waiting: map[uint64]bool{}}
		in.byTarget[target] = o
	}
	if seq < o.next || o.waiting[seq] {
		return nil, errInputSeq
	}
	o.waiting[seq] = true
	r.dropTicketLocked()
	var timeout <-chan time.Time
	expired := false
	for {
		if seq != o.next && seq == o.minWaiting() && (expired || in.quietLocked(h, r.readNo)) {
			o.next = seq
		}
		if seq == o.next && !o.busy {
			break
		}
		if timeout == nil && !expired {
			t := time.NewTimer(inputGapWait)
			defer t.Stop()
			timeout = t.C
			if in.onWait != nil {
				in.onWait()
			}
		}
		if in.changed == nil {
			in.changed = make(chan struct{})
		}
		changed := in.changed
		in.mu.Unlock()
		select {
		case <-changed:
		case <-timeout:
			expired, timeout = true, nil
		case <-ctx.Done():
		case <-linkDone:
		case <-sess.ctx.Done():
		}
		in.mu.Lock()
		if err := ended(); err != nil {
			in.leaveLocked(target, o, seq)
			return nil, err
		}
	}
	o.next = seq + 1
	o.busy = untilDone
	in.leaveLocked(target, o, seq)
	return o, nil
}

// awaitInput waits until the input numbered last for target, and all input
// numbered before it, has finished or been skipped, for a request in ctx that
// must come after that input, as a terminal.close. Missing input is skipped
// by the rules of orderInput. The wait outlives the request's link: a close
// the node received is carried out though its reply is lost. It ends early,
// with nil, once ended is closed, and fails if the session ends. A last of 0
// waits for nothing.
func awaitInput(ctx context.Context, target string, last uint64, ended <-chan struct{}) error {
	r := linkReqFrom(ctx)
	if last == 0 || r == nil || r.sess == nil {
		return nil
	}
	return r.sess.inputs.await(r, target, last, ended)
}

func (in *sessionInputs) await(r *linkReq, target string, last uint64, ended <-chan struct{}) error {
	sess, h := r.sess, r.hold
	in.mu.Lock()
	defer in.mu.Unlock()
	var timeout <-chan time.Time
	expired := false
	for {
		select {
		case <-ended:
			return nil
		default:
		}
		if sess.ctx.Err() != nil {
			return errors.New("session ended")
		}
		// No order yet is one at its start; it is made only to record a
		// skip, so a target that went is not made again.
		o := in.byTarget[target]
		next, lo, busy := uint64(1), uint64(0), false
		if o != nil {
			next, lo, busy = o.next, o.minWaiting(), o.busy
		}
		// Input up to last that waits goes by its own rules; what is
		// missing, with none waiting, is skipped by the same rules.
		if next <= last && (lo == 0 || lo > last) && (expired || in.quietLocked(h, 0)) {
			if o == nil {
				if in.byTarget == nil {
					in.byTarget = map[string]*inputOrder{}
				}
				o = &inputOrder{waiting: map[uint64]bool{}}
				in.byTarget[target] = o
			}
			o.next, next = last+1, last+1
			in.broadcastLocked()
		}
		if next > last && !busy {
			return nil
		}
		if timeout == nil && !expired {
			t := time.NewTimer(inputGapWait)
			defer t.Stop()
			timeout = t.C
			if in.onWait != nil {
				in.onWait()
			}
		}
		if in.changed == nil {
			in.changed = make(chan struct{})
		}
		changed := in.changed
		in.mu.Unlock()
		select {
		case <-changed:
		case <-timeout:
			expired, timeout = true, nil
		case <-ended:
		case <-sess.ctx.Done():
		}
		in.mu.Lock()
	}
}

// finish ends the run of target's input that went as busy, letting the
// input after it go.
func (in *sessionInputs) finish(target string, o *inputOrder) {
	in.mu.Lock()
	defer in.mu.Unlock()
	o.busy = false
	if o.gone && o.idle() && in.byTarget[target] == o {
		delete(in.byTarget, target)
	}
	in.broadcastLocked()
}

// leaveLocked takes seq out of target's waiting input, dropping the target
// once it is gone and none waits. The caller holds mu.
func (in *sessionInputs) leaveLocked(target string, o *inputOrder, seq uint64) {
	delete(o.waiting, seq)
	if o.gone && o.idle() && in.byTarget[target] == o {
		delete(in.byTarget, target)
	}
	in.broadcastLocked()
}

// forget drops target's order, once none of its input waits or runs: the
// target is gone.
func (in *sessionInputs) forget(target string) {
	in.mu.Lock()
	defer in.mu.Unlock()
	o := in.byTarget[target]
	if o == nil {
		return
	}
	o.gone = true
	if o.idle() {
		delete(in.byTarget, target)
	}
}
