package tui

import (
	"encoding/json"
	"sync"

	tea "charm.land/bubbletea/v2"

	"github.com/MunifTanjim/argus/internal/api"
)

// eventBatchMsg is the client events and connection states that waited while
// the program ran an Update, in the order they came.
type eventBatchMsg []tea.Msg

// The queue holds at most maxPendingEvents events and maxPendingBytes of
// their params while the program is busy, of which at most
// maxPendingTermBytes is terminal output.
const (
	maxPendingEvents    = 4096
	maxPendingBytes     = 32 << 20
	maxPendingTermBytes = 512 << 10
)

// eventQueue is where client events wait for the program. Taking events into
// it never waits, so the client's own buffer does not fill and drop them while
// an Update runs. It drops events only past its limits, and then puts one
// api.MethodEventsDropped after the rest, so the program repairs. Connection
// states are never dropped.
//
// Terminal output past maxPendingTermBytes drops all the waiting output of its
// attach, and the attach's output until the next take. Writing a flood into
// the screen's emulator takes far longer than attaching the screen again, which
// draws only what the terminal shows now; and the events behind the flood
// would wait for it.
type eventQueue struct {
	mu        sync.Mutex
	msgs      []queued
	bytes     int
	termBytes int
	skipTerms map[string]bool // attaches whose output is dropped until the next take
	dropped   api.EventsDropped
	closed    bool
	wake      chan struct{} // buffered(1): something waits to be taken
}

// queued is a message in the queue, with what its limits count.
type queued struct {
	msg    tea.Msg
	size   int
	termID string // set for terminal output
}

func newEventQueue() *eventQueue { return &eventQueue{wake: make(chan struct{}, 1)} }

func (q *eventQueue) pushEvent(n api.Notification) {
	q.mu.Lock()
	e := queued{msg: notificationMsg(n), size: len(n.Params)}
	if n.Method == api.MethodTerminalOutput {
		e.termID = n.TermID()
	}
	switch {
	case e.termID != "" && (q.skipTerms[e.termID] || q.termBytes+e.size > maxPendingTermBytes):
		q.dropTermOutput(e.termID)
	case len(q.msgs) >= maxPendingEvents || q.bytes+e.size > maxPendingBytes:
		q.dropped.Add(n)
	default:
		q.msgs = append(q.msgs, e)
		q.bytes += e.size
		if e.termID != "" {
			q.termBytes += e.size
		}
	}
	q.mu.Unlock()
	q.notify()
}

// dropTermOutput drops the waiting output of attach id and one more output of
// it, and its output until the next take. Caller holds q.mu.
func (q *eventQueue) dropTermOutput(id string) {
	count := 1
	kept := q.msgs[:0]
	for _, e := range q.msgs {
		if e.termID == id {
			q.bytes -= e.size
			q.termBytes -= e.size
			count++
			continue
		}
		kept = append(kept, e)
	}
	clear(q.msgs[len(kept):])
	q.msgs = kept
	if q.skipTerms == nil {
		q.skipTerms = map[string]bool{}
	}
	q.skipTerms[id] = true
	q.dropped.Merge(api.EventsDropped{Terminal: true, TermIDs: []string{id}, Count: count})
}

func (q *eventQueue) pushState(connected bool) {
	q.mu.Lock()
	q.msgs = append(q.msgs, queued{msg: connStateMsg{connected: connected}})
	q.mu.Unlock()
	q.notify()
}

func (q *eventQueue) close() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	q.notify()
}

func (q *eventQueue) notify() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// take returns what waits, with a drop signal after it when the queue dropped
// events, and whether the queue is closed with nothing left.
func (q *eventQueue) take() (msgs []tea.Msg, done bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, e := range q.msgs {
		msgs = append(msgs, e.msg)
	}
	q.msgs, q.bytes, q.termBytes, q.skipTerms = nil, 0, 0, nil
	if !q.dropped.Empty() {
		params, _ := json.Marshal(q.dropped)
		msgs = append(msgs, notificationMsg(api.Notification{Method: api.MethodEventsDropped, Params: params}))
		q.dropped = api.EventsDropped{}
	}
	return msgs, q.closed && len(msgs) == 0
}

// pumpEvents hands the client's events and connection states to send until
// either stream ends. Whatever waited while send was busy goes as one
// eventBatchMsg, so the program runs one Update for it, not one per event.
// An event for which divert reports true goes to divert only; a nil divert
// takes none. divert runs on the goroutine that drains events, so it must not
// block.
func pumpEvents(events <-chan api.Notification, states <-chan bool, send func(tea.Msg), divert func(api.Notification) bool) {
	q := newEventQueue()
	go func() {
		defer q.close()
		for {
			select {
			case ev, ok := <-events:
				if !ok {
					return // plain (non-reconnecting) client: connection ended
				}
				if divert != nil && divert(ev) {
					continue
				}
				q.pushEvent(ev)
			case connected, ok := <-states:
				if !ok {
					return
				}
				q.pushState(connected)
			}
		}
	}()
	for range q.wake {
		msgs, done := q.take()
		switch {
		case done:
			return
		case len(msgs) == 1:
			send(msgs[0])
		case len(msgs) > 1:
			send(eventBatchMsg(msgs))
		}
	}
}
