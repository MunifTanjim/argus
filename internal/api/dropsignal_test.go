package api

import (
	"encoding/json"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func recvEvent(t *testing.T, events <-chan Notification) Notification {
	t.Helper()
	select {
	case n := <-events:
		return n
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
		return Notification{}
	}
}

func waitIdle(t *testing.T, s *DropSignal) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for s.running.Load() {
		if time.Now().After(deadline) {
			t.Fatal("the signal goroutine did not end")
		}
		time.Sleep(time.Millisecond)
	}
}

// Drops while the stream is full put a signal on it once there is room, and a
// drop after the last signal went out puts another.
func TestDropSignalFollowsDrops(t *testing.T) {
	events := make(chan Notification, 1)
	done := make(chan struct{})
	defer close(done)
	var sends atomic.Int32
	s := DropSignal{sending: func(uint64) { sends.Add(1) }}

	events <- Notification{Method: MethodSessionEvent}
	s.Dropped(Notification{Method: MethodSessionEvent}, events, done)
	s.Dropped(Notification{Method: MethodSessionEvent}, events, done)

	if n := recvEvent(t, events); n.Method != MethodSessionEvent {
		t.Fatalf("first event = %q, want the queued one", n.Method)
	}
	if n := recvEvent(t, events); n.Method != MethodEventsDropped {
		t.Fatalf("second event = %q, want %q", n.Method, MethodEventsDropped)
	}
	// The second drop can land after the first signal read the count; it then
	// gets one more signal, never more.
	waitIdle(t, &s)
	got := int32(1)
	select {
	case n := <-events:
		if n.Method != MethodEventsDropped {
			t.Fatalf("extra event = %q, want %q", n.Method, MethodEventsDropped)
		}
		got++
	default:
	}
	if want := sends.Load(); got != want || got > 2 {
		t.Fatalf("got %d signals for %d sends; two drops allow at most two", got, want)
	}

	s.Dropped(Notification{Method: MethodSessionEvent}, events, done)
	if n := recvEvent(t, events); n.Method != MethodEventsDropped {
		t.Fatalf("a later drop sent %q, want %q", n.Method, MethodEventsDropped)
	}
	waitIdle(t, &s)
}

// A drop while a signal waits for room gets a signal of its own after it.
func TestDropSignalCoversDropsDuringASend(t *testing.T) {
	events := make(chan Notification, 1)
	done := make(chan struct{})
	defer close(done)
	counted := make(chan uint64, 2)
	s := DropSignal{sending: func(n uint64) { counted <- n }}

	events <- Notification{Method: MethodSessionEvent}
	s.Dropped(Notification{Method: MethodSessionEvent}, events, done)
	if n := <-counted; n != 1 {
		t.Fatalf("the first signal covers %d drops, want 1", n)
	}
	s.Dropped(Notification{Method: MethodSessionEvent}, events, done) // the first signal waits for room, its count read

	recvEvent(t, events) // the queued event
	for i := range 2 {
		if n := recvEvent(t, events); n.Method != MethodEventsDropped {
			t.Fatalf("signal %d = %q, want %q", i, n.Method, MethodEventsDropped)
		}
	}
	if n := <-counted; n != 2 {
		t.Fatalf("the second signal covers %d drops, want 2", n)
	}
	waitIdle(t, &s)
}

// A closed client stops waiting to signal.
func TestDropSignalStopsWhenDone(t *testing.T) {
	events := make(chan Notification, 1)
	events <- Notification{Method: MethodSessionEvent}
	done := make(chan struct{})
	var s DropSignal

	s.Dropped(Notification{Method: MethodSessionEvent}, events, done)
	close(done)
	waitIdle(t, &s)
}

func signalKinds(t *testing.T, n Notification) EventsDropped {
	t.Helper()
	if n.Method != MethodEventsDropped {
		t.Fatalf("event = %q, want %q", n.Method, MethodEventsDropped)
	}
	var d EventsDropped
	if err := n.Decode(&d); err != nil {
		t.Fatalf("decode %s: %v", n.Params, err)
	}
	return d
}

// A signal names what its drops could have changed: terminal events of which
// attaches, other events, and how many.
func TestDropSignalCarriesKinds(t *testing.T) {
	events := make(chan Notification, 1)
	done := make(chan struct{})
	defer close(done)
	var s DropSignal
	out, _ := json.Marshal(TerminalOutput{TermID: "t1", Data: []byte("x")})

	events <- Notification{Method: MethodSessionEvent}
	s.Dropped(Notification{Method: MethodTerminalOutput, Params: out}, events, done)
	s.Dropped(Notification{Method: MethodTranscriptDelta}, events, done)
	recvEvent(t, events)
	got := signalKinds(t, recvEvent(t, events))
	waitIdle(t, &s)
	select { // the second drop can have landed after the first signal read the drops
	case n := <-events:
		got.Merge(signalKinds(t, n))
	default:
	}
	if !got.Terminal || !got.State || !slices.Equal(got.TermIDs, []string{"t1"}) || got.Count != 2 {
		t.Fatalf("signals carry %+v, want both kinds, attach t1, and 2 drops", got)
	}

	s.Dropped(Notification{Method: MethodTerminalExited}, events, done)
	if got := signalKinds(t, recvEvent(t, events)); !got.Terminal || got.State || got.TermIDs != nil {
		t.Fatalf("a terminal.exited of no known attach signals %+v, want terminal of any attach", got)
	}
	waitIdle(t, &s)
}

// A dropped screen notification records nothing, so it sends no signal and
// costs the consumer no refetch.
func TestDroppedScreenNotificationRecordsNothing(t *testing.T) {
	for _, method := range []string{MethodScreenFrame, MethodScreenConfig, MethodScreenInputState, MethodScreenClosed} {
		var d EventsDropped
		d.Add(Notification{Method: method})
		if !d.Empty() || d.Count != 0 {
			t.Errorf("a dropped %s records %+v", method, d)
		}
	}
	events := make(chan Notification, 1)
	done := make(chan struct{})
	defer close(done)
	var s DropSignal
	events <- Notification{Method: MethodSessionEvent}
	s.Dropped(Notification{Method: MethodScreenFrame}, events, done)
	recvEvent(t, events)
	waitIdle(t, &s)
	select {
	case n := <-events:
		t.Fatalf("a dropped screen.frame sent %s %s", n.Method, n.Params)
	default:
	}
}

// A dropped signal passes what it carried on to the next one.
func TestDropSignalKeepsTheKindsOfADroppedSignal(t *testing.T) {
	events := make(chan Notification, 1)
	done := make(chan struct{})
	defer close(done)
	var s DropSignal
	params, _ := json.Marshal(EventsDropped{Terminal: true, TermIDs: []string{"t1"}, Count: 5})

	s.Dropped(Notification{Method: MethodEventsDropped, Params: params}, events, done)
	got := signalKinds(t, recvEvent(t, events))
	if !got.Terminal || got.State || !slices.Equal(got.TermIDs, []string{"t1"}) || got.Count != 5 {
		t.Fatalf("signal carries %+v, want the dropped signal's", got)
	}
	waitIdle(t, &s)
}

// Terminal drops of any attach absorb the drops of named ones, either way.
func TestEventsDroppedMerge(t *testing.T) {
	named := EventsDropped{Terminal: true, TermIDs: []string{"t1"}, Count: 1}
	anyAttach := EventsDropped{Terminal: true, Count: 1}
	for _, tc := range []struct{ a, b EventsDropped }{{named, anyAttach}, {anyAttach, named}} {
		d := tc.a
		d.Merge(tc.b)
		if !d.Terminal || d.TermIDs != nil || d.Count != 2 {
			t.Errorf("%+v merged with %+v = %+v, want any attach and 2 drops", tc.a, tc.b, d)
		}
	}
	d := named
	d.Merge(EventsDropped{Terminal: true, TermIDs: []string{"t1", "t2"}, Count: 2})
	if !slices.Equal(d.TermIDs, []string{"t1", "t2"}) || d.Count != 3 {
		t.Errorf("merged named drops = %+v, want t1, t2 and 3 drops", d)
	}
}
