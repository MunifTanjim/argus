package push

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

// fakeSender records the targets it was asked to send to and can simulate a gone
// target by endpoint.
type fakeSender struct {
	mu   sync.Mutex
	sent []Target
	gone map[string]bool // endpoint -> return ErrGone
}

func (f *fakeSender) Send(_ context.Context, t Target, _ Notification) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, t)
	if f.gone[t.Endpoint] {
		return fmt.Errorf("%w", ErrGone)
	}
	return nil
}

func TestDispatcherSendAll(t *testing.T) {
	store := NewStore(t.TempDir())
	mustUpsert(t, store, "dev-1", Target{Endpoint: "https://a.example/1"})
	mustUpsert(t, store, "dev-2", Target{Endpoint: "https://b.example/2"})

	sender := &fakeSender{}
	d := NewDispatcher(store, sender, nil)
	d.Send(context.Background(), Notification{Title: "t"})

	if len(sender.sent) != 2 {
		t.Fatalf("sent to %d targets, want 2", len(sender.sent))
	}
}

func TestDispatcherSendSkipsPaused(t *testing.T) {
	store := NewStore(t.TempDir())
	mustUpsert(t, store, "live", Target{Endpoint: "https://live.example/1"})
	mustUpsert(t, store, "paused", Target{Endpoint: "https://paused.example/2"})
	if err := store.SetPause("paused", pauseIndefinite); err != nil {
		t.Fatal(err)
	}

	sender := &fakeSender{}
	d := NewDispatcher(store, sender, nil)
	d.Send(context.Background(), Notification{})

	if len(sender.sent) != 1 || sender.sent[0].Endpoint != "https://live.example/1" {
		t.Fatalf("sent = %v, want only the live device", sender.sent)
	}
}

func TestDispatcherSendDeliversExpiredPause(t *testing.T) {
	store := NewStore(t.TempDir())
	mustUpsert(t, store, "dev-1", Target{Endpoint: "https://a.example/1"})
	if err := store.SetPause("dev-1", "2000-01-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}

	sender := &fakeSender{}
	d := NewDispatcher(store, sender, nil)
	d.Send(context.Background(), Notification{})

	if len(sender.sent) != 1 {
		t.Fatalf("expired pause: sent %d, want 1 (delivered)", len(sender.sent))
	}
}

func TestDispatcherSendToBypassesPause(t *testing.T) {
	store := NewStore(t.TempDir())
	mustUpsert(t, store, "paused", Target{Endpoint: "https://paused.example/2"})
	if err := store.SetPause("paused", pauseIndefinite); err != nil {
		t.Fatal(err)
	}

	sender := &fakeSender{}
	d := NewDispatcher(store, sender, nil)
	if err := d.SendTo(context.Background(), "paused", Notification{}); err != nil {
		t.Fatalf("SendTo: %v", err)
	}
	if len(sender.sent) != 1 {
		t.Fatalf("test send to paused device: sent %d, want 1 (bypass)", len(sender.sent))
	}
}

func TestDispatcherSendMarksGone(t *testing.T) {
	store := NewStore(t.TempDir())
	mustUpsert(t, store, "live", Target{Endpoint: "https://live.example/1"})
	mustUpsert(t, store, "dead", Target{Endpoint: "https://dead.example/2"})

	sender := &fakeSender{gone: map[string]bool{"https://dead.example/2": true}}
	d := NewDispatcher(store, sender, nil)
	d.Send(context.Background(), Notification{})

	rec, ok, _ := store.Get("dead")
	if !ok || !rec.Gone {
		t.Fatalf("dead record = %+v (ok=%v), want kept and marked gone", rec, ok)
	}
	if live, _, _ := store.Get("live"); live.Gone {
		t.Fatal("live record marked gone")
	}

	sender.sent = nil
	d.Send(context.Background(), Notification{})
	if len(sender.sent) != 1 || sender.sent[0].Endpoint != "https://live.example/1" {
		t.Fatalf("second send = %v, want only the live device", sender.sent)
	}
}

func TestDispatcherSendRemovesOldGone(t *testing.T) {
	store := NewStore(t.TempDir())
	store.now = func() time.Time { return time.Now().Add(-goneRetention - time.Hour) }
	mustUpsert(t, store, "old", Target{Endpoint: "https://old.example/1"})
	store.now = time.Now
	mustUpsert(t, store, "recent", Target{Endpoint: "https://recent.example/2"})
	_ = store.MarkGone("old", "https://old.example/1")
	_ = store.MarkGone("recent", "https://recent.example/2")

	sender := &fakeSender{}
	NewDispatcher(store, sender, nil).Send(context.Background(), Notification{})

	if len(sender.sent) != 0 {
		t.Fatalf("sent = %v, want nothing to gone devices", sender.sent)
	}
	if _, ok, _ := store.Get("old"); ok {
		t.Fatal("gone record past retention kept")
	}
	if _, ok, _ := store.Get("recent"); !ok {
		t.Fatal("recent gone record removed")
	}
}

func TestDispatcherSendKeepsReplacedEndpoint(t *testing.T) {
	store := NewStore(t.TempDir())
	mustUpsert(t, store, "dev", Target{Endpoint: "https://old.example/1"})

	// The app registers a fresh endpoint while the send to the old one fails.
	sender := &replaceOnSend{store: store, next: Target{Endpoint: "https://new.example/2"}}
	d := NewDispatcher(store, sender, nil)
	d.Send(context.Background(), Notification{})

	rec, ok, _ := store.Get("dev")
	if !ok || rec.Gone || rec.Endpoint != "https://new.example/2" {
		t.Fatalf("record = %+v (ok=%v), want the fresh endpoint, not marked gone", rec, ok)
	}
}

// replaceOnSend re-registers the device with next during the send, then
// reports the old target gone.
type replaceOnSend struct {
	store *Store
	next  Target
}

func (r *replaceOnSend) Send(_ context.Context, t Target, _ Notification) error {
	if err := r.store.Upsert("dev", r.next, ""); err != nil {
		return err
	}
	return fmt.Errorf("%w", ErrGone)
}

func TestDispatcherSendToDevice(t *testing.T) {
	store := NewStore(t.TempDir())
	mustUpsert(t, store, "dev-1", Target{Endpoint: "https://a.example/1"})
	sender := &fakeSender{}
	d := NewDispatcher(store, sender, nil)

	if err := d.SendTo(context.Background(), "dev-1", Notification{}); err != nil {
		t.Fatalf("SendTo: %v", err)
	}
	if len(sender.sent) != 1 {
		t.Fatalf("sent %d, want 1", len(sender.sent))
	}
}

func TestDispatcherSendToUnknownDevice(t *testing.T) {
	store := NewStore(t.TempDir())
	d := NewDispatcher(store, &fakeSender{}, nil)
	if err := d.SendTo(context.Background(), "nope", Notification{}); !errors.Is(err, ErrNotRegistered) {
		t.Errorf("SendTo unknown device = %v, want ErrNotRegistered", err)
	}
}

func TestDispatcherSendToMarksGone(t *testing.T) {
	store := NewStore(t.TempDir())
	mustUpsert(t, store, "dead", Target{Endpoint: "https://dead.example/2"})
	sender := &fakeSender{gone: map[string]bool{"https://dead.example/2": true}}
	d := NewDispatcher(store, sender, nil)

	if err := d.SendTo(context.Background(), "dead", Notification{}); !errors.Is(err, ErrGone) {
		t.Fatalf("SendTo gone target = %v, want ErrGone", err)
	}
	if rec, ok, _ := store.Get("dead"); !ok || !rec.Gone {
		t.Fatal("gone device not marked")
	}

	// A second test reports gone at once, without a send.
	sender.sent = nil
	if err := d.SendTo(context.Background(), "dead", Notification{}); !errors.Is(err, ErrGone) {
		t.Fatalf("SendTo marked target = %v, want ErrGone", err)
	}
	if len(sender.sent) != 0 {
		t.Fatalf("sent %d to a marked target, want 0", len(sender.sent))
	}
}
