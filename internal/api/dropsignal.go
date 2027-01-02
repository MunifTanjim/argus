package api

import (
	"encoding/json"
	"slices"
	"sync"
	"sync/atomic"
)

// EventsDropped is the params of MethodEventsDropped: what the events dropped
// since the last signal could have changed.
type EventsDropped struct {
	// Terminal is set for a dropped terminal.output or terminal.exited: an open
	// screen misses output, or stays on a terminal that ended.
	Terminal bool `json:"terminal,omitempty"`
	// TermIDs are the attaches that lost terminal events. Empty with Terminal
	// set means any attach can have lost them.
	TermIDs []string `json:"term_ids,omitempty"`
	// State is set for any other dropped event: sessions, transcripts, tasks
	// and lists can be stale.
	State bool `json:"state,omitempty"`
	// Count is how many events were dropped.
	Count int `json:"count,omitempty"`
}

// Empty reports whether d records no drop.
func (d EventsDropped) Empty() bool { return !d.Terminal && !d.State }

// Add records that n was dropped. A dropped MethodEventsDropped adds what it
// carried. A dropped link-scoped notification records nothing: it changes no
// state the consumer lists, so a lost frame costs no refetch.
func (d *EventsDropped) Add(n Notification) {
	if IsLinkScoped(n.Method) {
		return
	}
	switch n.Method {
	case MethodTerminalOutput, MethodTerminalExited:
		d.Merge(EventsDropped{Terminal: true, TermIDs: nonEmpty(n.TermID()), Count: 1})
	case MethodEventsDropped:
		var o EventsDropped
		if n.Decode(&o) != nil {
			o = EventsDropped{Terminal: true, State: true}
		}
		d.Merge(o)
	default:
		d.Merge(EventsDropped{State: true, Count: 1})
	}
}

// TermID is the attach of a terminal.output or terminal.exited, or "" when n
// names none. It decodes only that field.
func (n Notification) TermID() string {
	var t struct {
		TermID string `json:"term_id"`
	}
	if n.Decode(&t) != nil {
		return ""
	}
	return t.TermID
}

func nonEmpty(id string) []string {
	if id == "" {
		return nil
	}
	return []string{id}
}

// Merge adds what o records to d. Terminal drops of any attach stay so.
func (d *EventsDropped) Merge(o EventsDropped) {
	anyAttach := (d.Terminal && len(d.TermIDs) == 0) || (o.Terminal && len(o.TermIDs) == 0)
	if anyAttach {
		d.TermIDs = nil
	} else {
		for _, id := range o.TermIDs {
			if !slices.Contains(d.TermIDs, id) {
				d.TermIDs = append(d.TermIDs, id)
			}
		}
	}
	d.Terminal = d.Terminal || o.Terminal
	d.State = d.State || o.State
	d.Count += o.Count
}

// DropSignal tells a slow consumer that its event stream lost events. A client
// drops an event when the stream is full, so that its read loop never waits.
// Without a signal, the consumer keeps what the dropped event would have
// changed: a transcript delta or a session update stays stale. Every place
// that drops an event for a consumer must call Dropped.
type DropSignal struct {
	mu      sync.Mutex
	pending EventsDropped  // dropped and not yet signaled
	drops   atomic.Uint64  // drops so far
	running atomic.Bool    // a goroutine is sending signals
	sending func(n uint64) // test hook: runs before each send, with the drops it covers
}

// Dropped records that n was dropped from events. A MethodEventsDropped with
// what the drops could have changed follows on the stream once it has room,
// or never if done closes first. events must stay open until done closes. Each
// signal covers the drops counted before it was sent, so a drop during a send
// gets a later signal.
func (s *DropSignal) Dropped(n Notification, events chan<- Notification, done <-chan struct{}) {
	s.mu.Lock()
	s.pending.Add(n)
	s.mu.Unlock()
	s.drops.Add(1)
	if s.running.CompareAndSwap(false, true) {
		go s.signal(events, done)
	}
}

func (s *DropSignal) signal(events chan<- Notification, done <-chan struct{}) {
	var covered uint64
	for {
		n := s.drops.Load()
		if n == covered {
			s.running.Store(false)
			// A drop between the load and the store found running set.
			if s.drops.Load() == n || !s.running.CompareAndSwap(false, true) {
				return
			}
			continue
		}
		// Take the drops after the count: a drop records itself before it
		// counts, so every drop in n is here or in an earlier signal.
		s.mu.Lock()
		d := s.pending
		s.pending = EventsDropped{}
		s.mu.Unlock()
		if d.Empty() {
			covered = n // they went out with the last signal
			continue
		}
		params, _ := json.Marshal(d)
		if s.sending != nil {
			s.sending(n)
		}
		select {
		case events <- Notification{Method: MethodEventsDropped, Params: params}:
			covered = n
		case <-done:
			s.running.Store(false)
			return
		}
	}
}
