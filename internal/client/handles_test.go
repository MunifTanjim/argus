package client

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/session"
)

// subscribeNode answers transcript.subscribe on the relay with sub, unless the
// method is silent.
func subscribeNode(silent bool) func(*fakeNode, *fakeDirect) {
	return func(n *fakeNode, _ *fakeDirect) {
		list, _ := json.Marshal([]session.Session{{ID: "argus:%1", Agent: "claude"}})
		n.handle = func(method string, params json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote) {
			switch method {
			case api.MethodSessionsList:
				return list, nil, nil
			case api.MethodTranscriptSubscribe:
				return json.RawMessage(`{"sub_id":"s1","from_index":0,"entries":[{}]}`), nil, nil
			}
			return params, nil, nil
		}
		if silent {
			n.silent = map[string]bool{api.MethodTranscriptSubscribe: true}
		}
	}
}

// Losing the node drops a subscribe in flight: it fails and is not recorded.
func TestLostNodeDropsSubscribeInFlight(t *testing.T) {
	s := connectP2P(t, true, subscribeNode(true))
	sid := session.CompositeID("n1", "argus:%1")
	done := make(chan error, 1)
	go func() {
		done <- s.c.Call(api.MethodTranscriptSubscribe, api.TranscriptSubscribeParams{SubID: "s1", SessionID: sid}, nil)
	}()
	waitUntil(t, "subscribe sent on the relay", func() bool { return len(s.g.silentIDs(s.n)) == 1 })
	s.c.loseNode("n1", false)
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("subscribe succeeded for a lost node")
		}
	case <-time.After(callTimeout / 2):
		t.Fatal("subscribe still waiting after the node was lost")
	}
	s.c.mu.Lock()
	n := len(s.c.subs) + len(s.c.subOpens)
	s.c.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d subscriptions recorded", n)
	}
}
