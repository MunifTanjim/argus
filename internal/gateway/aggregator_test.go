package gateway

import (
	"context"
	"encoding/json"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
)

type callRecord struct {
	method string
	params json.RawMessage
}

type fakeSource struct {
	id, label string
	snap      []session.Session
	events    chan registry.Event
	done      chan struct{}
	p2p       []string

	mu       sync.Mutex
	calls    []callRecord
	callResp json.RawMessage
}

func newFakeSource(id, label string, snap ...session.Session) *fakeSource {
	return &fakeSource{
		id: id, label: label, snap: snap,
		events: make(chan registry.Event, 16),
		done:   make(chan struct{}),
	}
}

func (f *fakeSource) ID() string      { return f.id }
func (f *fakeSource) Label() string   { return f.label }
func (f *fakeSource) Version() string { return "" }
func (f *fakeSource) Capabilities() api.NodeCapabilities {
	return api.NodeCapabilities{SpawnSession: true}
}
func (f *fakeSource) Snapshot() []session.Session                { return f.snap }
func (f *fakeSource) Subscribe() (<-chan registry.Event, func()) { return f.events, func() {} }
func (f *fakeSource) Done() <-chan struct{}                      { return f.done }
func (f *fakeSource) IdentityPubKey() string                     { return "" }
func (f *fakeSource) SignerPubKey() string                       { return "" }
func (f *fakeSource) LockDisabled() bool                         { return false }
func (f *fakeSource) P2PEndpoints() []string                     { return f.p2p }

func (f *fakeSource) Call(_ context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, callRecord{method, params})
	return f.callResp, nil
}

func (f *fakeSource) lastCall() (callRecord, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		return callRecord{}, false
	}
	return f.calls[len(f.calls)-1], true
}

func sess(id string) session.Session {
	return session.Session{ID: id, Agent: "claude", Status: session.StatusWorking}
}

func eventually(t *testing.T, want func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if want() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not met within timeout")
}

func recvRosterEvent(t *testing.T, ch <-chan api.NodeEvent) api.NodeEvent {
	t.Helper()
	select {
	case ev := <-ch:
		return ev
	case <-time.After(2 * time.Second):
		t.Fatal("no roster event received")
		return api.NodeEvent{}
	}
}

func TestNodeIDFromParams(t *testing.T) {
	id, err := nodeIDFromParams(json.RawMessage(`{"node_id":"home","name":"x"}`))
	if err != nil || id != "home" {
		t.Fatalf("want home, got %q err %v", id, err)
	}
}

func TestPublishTrustChanged(t *testing.T) {
	a := New(0)
	events, cancel := a.SubscribeRoster()
	defer cancel()

	a.PublishTrustChanged()

	ev := recvRosterEvent(t, events)
	if ev.Type != api.NodeEventTrustChanged {
		t.Fatalf("want %q event, got %q", api.NodeEventTrustChanged, ev.Type)
	}
	if ev.Node.ID != "" {
		t.Fatalf("trust-changed event should have empty Node, got %+v", ev.Node)
	}
}

func TestPublishTrustChangedNotMixedWithRosterEvent(t *testing.T) {
	a := New(0)
	events, cancel := a.SubscribeRoster()
	defer cancel()

	src := newFakeSource("home", "home-box")
	a.AddSource(src)

	ev := recvRosterEvent(t, events)
	if ev.Type == api.NodeEventTrustChanged {
		t.Fatal("AddSource should not emit a trust-changed event")
	}
}

func TestRosterAndSubscribeRoster(t *testing.T) {
	a := New(0)
	events, cancel := a.SubscribeRoster()
	defer cancel()

	src := newFakeSource("home", "home-box")
	a.AddSource(src)

	ev := recvRosterEvent(t, events)
	if ev.Type != api.NodeEventAdded {
		t.Fatalf("want added event, got %q", ev.Type)
	}
	if ev.Node.ID != "home" || ev.Node.Label != "home-box" {
		t.Fatalf("unexpected node in event: %+v", ev.Node)
	}
	if !ev.Node.Online {
		t.Fatal("node should be online in added event")
	}

	roster := a.Roster()
	if len(roster) != 1 || roster[0].ID != "home" {
		t.Fatalf("want 1 roster entry for home, got %v", roster)
	}
	if !roster[0].Online {
		t.Fatal("roster entry should be online")
	}
}

func TestAddSourceReplaceEvents(t *testing.T) {
	t.Run("first add sends only added", func(t *testing.T) {
		a := New(0)
		events, cancel := a.SubscribeRoster()
		defer cancel()
		a.AddSource(newFakeSource("home", "home-box"))
		if ev := recvRosterEvent(t, events); ev.Type != api.NodeEventAdded {
			t.Fatalf("want added, got %q", ev.Type)
		}
		assertNoRosterEvent(t, events)
	})

	t.Run("replace while online sends offline then online", func(t *testing.T) {
		a := New(0)
		a.AddSource(newFakeSource("home", "home-box"))
		events, cancel := a.SubscribeRoster()
		defer cancel()
		a.AddSource(newFakeSource("home", "home-box"))
		if ev := recvRosterEvent(t, events); ev.Type != api.NodeEventOffline || ev.Node.Online {
			t.Fatalf("want offline with Online=false, got %q Online=%v", ev.Type, ev.Node.Online)
		}
		if ev := recvRosterEvent(t, events); ev.Type != api.NodeEventOnline || !ev.Node.Online {
			t.Fatalf("want online with Online=true, got %q Online=%v", ev.Type, ev.Node.Online)
		}
		assertNoRosterEvent(t, events)
	})

	t.Run("replace after the old source went offline sends only online", func(t *testing.T) {
		a := New(time.Hour)
		old := newFakeSource("home", "home-box")
		a.AddSource(old)
		events, cancel := a.SubscribeRoster()
		defer cancel()
		close(old.done)
		if ev := recvRosterEvent(t, events); ev.Type != api.NodeEventOffline {
			t.Fatalf("want offline, got %q", ev.Type)
		}
		a.AddSource(newFakeSource("home", "home-box"))
		if ev := recvRosterEvent(t, events); ev.Type != api.NodeEventOnline {
			t.Fatalf("want online, got %q", ev.Type)
		}
		assertNoRosterEvent(t, events)
	})
}

// A subscriber without room for both events of a replace gets neither: an offline
// without its online would leave the node shown offline until the next event.
func TestAddSourceReplacePairIsAtomic(t *testing.T) {
	a := New(0)
	a.AddSource(newFakeSource("home", "home-box"))
	events, cancel := a.SubscribeRoster()
	defer cancel()
	for len(events) < cap(events)-1 {
		a.PublishTrustChanged()
	}
	a.AddSource(newFakeSource("home", "home-box"))
	for len(events) > 0 {
		if ev := <-events; ev.Type != api.NodeEventTrustChanged {
			t.Fatalf("want only trust-changed events, got %q", ev.Type)
		}
	}
}

func assertNoRosterEvent(t *testing.T, ch <-chan api.NodeEvent) {
	t.Helper()
	select {
	case ev := <-ch:
		t.Fatalf("unexpected roster event %q", ev.Type)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestRosterCopiesP2PEndpoints(t *testing.T) {
	a := New(0)
	src := newFakeSource("home", "home-box")
	src.p2p = []string{"wss://home.example:7443"}
	a.AddSource(src)

	roster := a.Roster()
	if len(roster) != 1 || !reflect.DeepEqual(roster[0].P2PEndpoints, src.p2p) {
		t.Fatalf("roster p2p endpoints = %+v, want %v", roster, src.p2p)
	}
}

func (f *fakeSource) setP2PEndpoints(urls []string) { f.p2p = urls }

// A source that a reconnect replaced cannot change the node's endpoints.
func TestUpdateP2PEndpointsIgnoresReplacedSource(t *testing.T) {
	a := New(0)
	old := newFakeSource("home", "home-box")
	a.AddSource(old)
	cur := newFakeSource("home", "home-box")
	a.AddSource(cur)

	if a.UpdateP2PEndpoints(old, []string{"ws://100.64.0.9:7800/p2p"}) {
		t.Fatal("the replaced source updated the endpoints")
	}
	want := []string{"ws://100.64.0.1:7800/p2p"}
	if !a.UpdateP2PEndpoints(cur, want) {
		t.Fatal("the current source could not update the endpoints")
	}
	if roster := a.Roster(); len(roster) != 1 || !reflect.DeepEqual(roster[0].P2PEndpoints, want) {
		t.Fatalf("roster = %+v, want home with %v", roster, want)
	}
}
