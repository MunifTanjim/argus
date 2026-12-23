package client

import (
	"net"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
)

// A session event dropped for a full stream is followed by
// api.MethodEventsDropped, so the consumer resyncs the session list.
func TestDroppedSessionEventSignals(t *testing.T) {
	cli, srv := net.Pipe()
	t.Cleanup(func() { _ = srv.Close() })
	m := &E2EClient{events: make(chan api.Notification, 1), peer: api.NewPeer(cli, api.PeerOptions{})}
	t.Cleanup(func() { _ = m.peer.Close() })
	m.events <- api.Notification{Method: api.MethodSessionEvent}

	m.emitSessionEvents([]registry.Event{{Type: registry.EventUpdated, Session: session.Session{ID: "n1:s1"}}})

	var last api.Notification
	for _, want := range []string{api.MethodSessionEvent, api.MethodEventsDropped} {
		select {
		case last = <-m.events:
			if last.Method != want {
				t.Fatalf("event = %q, want %q", last.Method, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no %q event", want)
		}
	}
	var k api.EventsDropped
	if err := last.Decode(&k); err != nil || k.Terminal || !k.State || k.Count != 1 {
		t.Fatalf("signal kinds = %+v (%v), want state only", k, err)
	}
}
