package tui

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
)

func tick(i int) api.Notification {
	return api.Notification{Method: api.MethodTerminalOutput, Params: []byte{byte(i)}}
}

// Events that come while the program is busy go to it as one batch, in order,
// and the client's stream is drained meanwhile.
func TestPumpBatchesEventsWhileBusy(t *testing.T) {
	events := make(chan api.Notification, 1)
	states := make(chan bool)
	sent := make(chan tea.Msg)
	release := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		first := true
		pumpEvents(events, states, func(msg tea.Msg) {
			if first {
				first = false
				<-release // the program is busy with the first event
			}
			sent <- msg
		}, nil)
	}()

	events <- tick(0)
	for i := 1; i <= 100; i++ {
		select {
		case events <- tick(i): // the pump keeps the one-slot stream drained
		case <-time.After(5 * time.Second):
			t.Fatalf("event %d: the pump stopped draining the client's stream", i)
		}
	}
	close(release)
	var got []int
	sends := 0
	for len(got) < 101 {
		sends++
		switch msg := (<-sent).(type) {
		case eventBatchMsg:
			for _, m := range msg {
				got = append(got, int(m.(notificationMsg).Params[0]))
			}
		case notificationMsg:
			got = append(got, int(msg.Params[0]))
		}
	}
	for i, v := range got {
		if v != i {
			t.Fatalf("events out of order: %v", got)
		}
	}
	if sends > 3 {
		t.Fatalf("101 events took %d sends; the events that waited must go as one batch", sends)
	}
	close(events)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the pump did not end with the client's stream")
	}
}

// Past its limit the queue drops events and signals once after the rest, but
// keeps every connection state.
func TestEventQueueDropsPastItsLimit(t *testing.T) {
	q := newEventQueue()
	for i := range maxPendingEvents + 3 {
		q.pushEvent(api.Notification{Method: api.MethodSessionEvent, Params: []byte{byte(i)}})
	}
	q.pushState(true)

	msgs, done := q.take()
	if done || len(msgs) != maxPendingEvents+2 {
		t.Fatalf("took %d messages (done %v), want %d", len(msgs), done, maxPendingEvents+2)
	}
	if _, ok := msgs[maxPendingEvents].(connStateMsg); !ok {
		t.Fatalf("message %d = %#v, want the connection state", maxPendingEvents, msgs[maxPendingEvents])
	}
	n, ok := msgs[len(msgs)-1].(notificationMsg)
	var d api.EventsDropped
	if !ok || n.Method != api.MethodEventsDropped || api.Notification(n).Decode(&d) != nil || !d.State || d.Count != 3 {
		t.Fatalf("last message = %#v (%+v), want a drop signal for 3 state events", msgs[len(msgs)-1], d)
	}
	if msgs, _ := q.take(); len(msgs) != 0 {
		t.Fatalf("a second take got %d messages, want none", len(msgs))
	}
}

// A batch applies its messages in order, as if they had come one by one.
func TestUpdateAppliesABatchInOrder(t *testing.T) {
	m := streamModel(&recordingClient{})
	s := session.Session{ID: "n1:s7", WorkspaceID: "n1:w1", Repo: "repo", Status: session.StatusWorking}
	idle := s
	idle.Status = session.StatusIdle

	m, _ = upd(m, eventBatchMsg{
		notificationMsg(sessionEventNote(registry.EventAdded, s)),
		notificationMsg(sessionEventNote(registry.EventUpdated, idle)),
	})

	if got := m.sessions["n1:s7"].Status; got != session.StatusIdle {
		t.Fatalf("status = %q, want the later event's %q", got, session.StatusIdle)
	}
}

func termOutput(t *testing.T, id string, size int) api.Notification {
	t.Helper()
	params, err := json.Marshal(api.TerminalOutput{TermID: id, Data: make([]byte, size)})
	if err != nil {
		t.Fatal(err)
	}
	return api.Notification{Method: api.MethodTerminalOutput, Params: params}
}

// Terminal output past its limit drops the waiting output of that attach, and
// its output until the next take, but keeps other events and other attaches.
func TestEventQueueDropsAFloodedAttach(t *testing.T) {
	q := newEventQueue()
	chunk := maxPendingTermBytes / 4
	q.pushEvent(termOutput(t, "other", 16))
	for range 3 {
		q.pushEvent(termOutput(t, "flood", chunk))
	}
	q.pushEvent(api.Notification{Method: api.MethodSessionEvent})
	q.pushEvent(termOutput(t, "flood", chunk)) // past the limit
	q.pushEvent(termOutput(t, "flood", 16))    // dropped until the next take

	msgs, _ := q.take()
	var kept []string
	var d api.EventsDropped
	for _, m := range msgs {
		n := api.Notification(m.(notificationMsg))
		switch n.Method {
		case api.MethodTerminalOutput:
			kept = append(kept, n.TermID())
		case api.MethodSessionEvent:
			kept = append(kept, "session")
		case api.MethodEventsDropped:
			if err := n.Decode(&d); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !slices.Equal(kept, []string{"other", "session"}) {
		t.Fatalf("kept %v, want the other attach's output and the session event", kept)
	}
	if !d.Terminal || d.State || !slices.Equal(d.TermIDs, []string{"flood"}) || d.Count != 5 {
		t.Fatalf("drop signal = %+v, want 5 terminal events of flood", d)
	}

	q.pushEvent(termOutput(t, "flood", 16))
	if msgs, _ := q.take(); len(msgs) != 1 {
		t.Fatalf("after the take, flood's output goes through again; took %d messages", len(msgs))
	}
}

func TestPumpDivertsSimEvents(t *testing.T) {
	events := make(chan api.Notification, 2)
	events <- api.Notification{Method: api.MethodScreenFrame, Params: []byte(`{}`)}
	events <- api.Notification{Method: api.MethodSessionEvent, Params: []byte(`{}`)}
	close(events)
	var diverted int
	var got []tea.Msg
	pumpEvents(events, make(chan bool), func(m tea.Msg) { got = append(got, m) }, func(n api.Notification) bool {
		if api.IsScreenMethod(n.Method) {
			diverted++
			return true
		}
		return false
	})
	if diverted != 1 || containsSimMsg(got) || len(flattenMsgs(got)) != 1 {
		t.Fatalf("diverted %d, msgs %v", diverted, got)
	}
}

// A nil divert keeps every event.
func TestPumpNilDivertKeepsEvents(t *testing.T) {
	events := make(chan api.Notification, 1)
	events <- api.Notification{Method: api.MethodScreenFrame, Params: []byte(`{}`)}
	close(events)
	var got []tea.Msg
	pumpEvents(events, make(chan bool), func(m tea.Msg) { got = append(got, m) }, nil)
	if !containsSimMsg(got) {
		t.Fatalf("msgs %v", got)
	}
}

func flattenMsgs(msgs []tea.Msg) []tea.Msg {
	var out []tea.Msg
	for _, m := range msgs {
		if b, ok := m.(eventBatchMsg); ok {
			out = append(out, b...)
			continue
		}
		out = append(out, m)
	}
	return out
}

func containsSimMsg(msgs []tea.Msg) bool {
	for _, m := range flattenMsgs(msgs) {
		if n, ok := m.(notificationMsg); ok && api.IsScreenMethod(n.Method) {
			return true
		}
	}
	return false
}
