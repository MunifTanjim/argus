package client

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/e2e"
)

// fakeRelayGateway is a gateway that answers the client's relay.open with c1,
// c2, … and has the node respond to every handshake except those on the chan
// ids in stall, which go nowhere as if bound to a dead uplink.
type fakeRelayGateway struct {
	gw      *api.Peer
	m       *E2EClient
	nd      api.NodeDescriptor
	stalled chan struct{} // closed when a stalled handshake starts

	mu     sync.Mutex
	opens  int      // relay.open calls
	closed []string // chan ids passed to relay.close
}

func newFakeRelayGateway(t *testing.T, stall ...string) *fakeRelayGateway {
	t.Helper()
	nodeKP := mustKP(t)
	const nodeID = "n1"
	f := &fakeRelayGateway{
		stalled: make(chan struct{}),
		nd: api.NodeDescriptor{
			ID: nodeID, Label: nodeID + "-box", Online: true,
			IdentityPubKey: base64.StdEncoding.EncodeToString(nodeKP.Public),
		},
	}
	var stallOnce sync.Once
	gwConn, clientConn := net.Pipe()
	f.gw = api.NewPeer(gwConn, api.PeerOptions{
		Dispatch: func(_ context.Context, method string, params json.RawMessage) (any, error) {
			switch method {
			case api.MethodNodesList:
				return api.NodesListResult{Nodes: []api.NodeDescriptor{}}, nil
			case api.MethodTrustLogSync:
				return api.TrustLogSyncResult{}, nil
			case api.MethodRelayOpen:
				f.mu.Lock()
				f.opens++
				id := "c" + strconv.Itoa(f.opens)
				f.mu.Unlock()
				return api.RelayOpenResult{ChanID: id}, nil
			case api.MethodRelayClose:
				p, _ := api.Decode[api.RelayCloseParams](params)
				f.mu.Lock()
				f.closed = append(f.closed, p.ChanID)
				f.mu.Unlock()
				return nil, nil
			}
			return nil, nil
		},
		OnRelayFrame: func(p *api.Peer, fr api.RelayFrame) {
			if fr.Method != api.MethodE2EHandshake {
				return
			}
			if slices.Contains(stall, fr.Route.ChanID) {
				stallOnce.Do(func() { close(f.stalled) })
				return
			}
			msg1, err := api.HandshakeFromFrame(fr)
			if err != nil {
				return
			}
			_, _, msg2, err := e2e.Respond(nodeKP, api.ChannelPrologue(nodeID, fr.Route.ChanID), msg1)
			if err != nil {
				return
			}
			hf, _ := api.MarshalHandshakeFrame(fr.Route.ChanID, msg2)
			_ = p.SendRawFrame(api.EncodingJSON, hf)
		},
	})
	t.Cleanup(func() { _ = f.gw.Close() })

	m, err := NewE2EClientWithIdentity(clientConn, mustKP(t), nil, "")
	if err != nil {
		t.Fatalf("NewE2EClientWithIdentity: %v", err)
	}
	t.Cleanup(func() { _ = m.Close() })
	if err := m.Connect(); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	f.m = m
	return f
}

// underHandshakeTimeout is less than the 3s handshake and call timeouts tests
// run with, so an open that waited out either one misses it.
const underHandshakeTimeout = 2 * time.Second

func (f *fakeRelayGateway) waitStalled(t *testing.T) {
	t.Helper()
	select {
	case <-f.stalled:
	case <-time.After(2 * time.Second):
		t.Fatal("the stalled handshake did not start within 2s")
	}
}

// waitChannel waits up to d for the node's channel to be chanID.
func (f *fakeRelayGateway) waitChannel(t *testing.T, chanID string, d time.Duration) {
	t.Helper()
	waitClientWithin(t, d, "node channel "+chanID, func() bool {
		nc := f.m.byNodeSnapshot()[f.nd.ID]
		if nc == nil {
			return false
		}
		ch := nc.ch.Load()
		return ch != nil && ch.ID() == chanID
	})
}

// clientKnows reports whether the client still maps chanID to a channel.
func (f *fakeRelayGateway) clientKnows(chanID string) bool {
	f.m.mu.Lock()
	defer f.m.mu.Unlock()
	_, ok := f.m.byChanID[chanID]
	return ok
}

// openCount is how many relay.open calls the gateway answered.
func (f *fakeRelayGateway) openCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.opens
}

// closedChans is the chan ids passed to relay.close, in order.
func (f *fakeRelayGateway) closedChans() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.closed)
}

// A node that redials while the client is mid-handshake on its old uplink must
// still end up with a channel. The gateway reports the old uplink offline, then
// the new one online. The handshake on the old uplink never finishes, so the
// client must give it up and open on the new uplink, not wait it out.
func TestOpenOnNewUplinkWhenHandshakeOnOldUplinkStalls(t *testing.T) {
	f := newFakeRelayGateway(t, "c1")
	_ = f.gw.Notify(api.MethodNodeEvent, api.NodeEvent{Type: api.NodeEventAdded, Node: f.nd})
	f.waitStalled(t)

	offline := f.nd
	offline.Online = false
	_ = f.gw.Notify(api.MethodNodeEvent, api.NodeEvent{Type: api.NodeEventOffline, Node: offline})
	_ = f.gw.Notify(api.MethodNodeEvent, api.NodeEvent{Type: api.NodeEventOnline, Node: f.nd})

	f.waitChannel(t, "c2", underHandshakeTimeout)
	waitClient(t, "the stalled channel c1 released on the gateway", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.closed) == 1 && f.closed[0] == "c1"
	})
	if f.clientKnows("c1") {
		t.Fatal("stalled channel c1 is still in byChanID")
	}
}

// A gateway that drops a channel mid-handshake fails that handshake now, and the
// client reopens the node, which never left the roster.
func TestRelayClosedMidHandshakeReopens(t *testing.T) {
	f := newFakeRelayGateway(t, "c1")
	_ = f.gw.Notify(api.MethodNodeEvent, api.NodeEvent{Type: api.NodeEventAdded, Node: f.nd})
	f.waitStalled(t)

	_ = f.gw.Notify(api.MethodRelayClosed, api.RelayCloseParams{ChanID: "c1"})
	f.waitChannel(t, "c2", underHandshakeTimeout)
}

// A gateway that drops an established channel (a full queue, a failed write)
// with no roster event still gets the node reopened.
func TestRelayClosedOnEstablishedChannelReopens(t *testing.T) {
	f := newFakeRelayGateway(t)
	_ = f.gw.Notify(api.MethodNodeEvent, api.NodeEvent{Type: api.NodeEventAdded, Node: f.nd})
	f.waitChannel(t, "c1", 5*time.Second)

	// c1's node.identify, which the fake node never answers, fails with the
	// channel. The reopen must not wait out the 3s call timeout for it.
	_ = f.gw.Notify(api.MethodRelayClosed, api.RelayCloseParams{ChanID: "c1"})
	f.waitChannel(t, "c2", underHandshakeTimeout)
	if f.clientKnows("c1") {
		t.Fatal("dropped channel c1 is still in byChanID")
	}
}

// A node whose channel keeps dropping is reopened later each time, so a client
// that cannot drain it does not replay its snapshot in a tight loop. A channel
// that stays up resets the backoff.
func TestReopenDelayBacksOff(t *testing.T) {
	m := &E2EClient{reopens: map[string]reopenState{}}
	now := time.Unix(0, 0)
	steps := []struct {
		after time.Duration // since the previous reopen ran
		want  time.Duration
	}{
		{0, 0},
		{time.Second, reopenBackoffMin},
		{time.Second, 2 * reopenBackoffMin},
		{time.Second, 4 * reopenBackoffMin},
		{reopenBackoffReset, 0},
	}
	for i, st := range steps {
		now = now.Add(st.after)
		got := m.reopenDelayLocked("n1", now)
		if got != st.want {
			t.Fatalf("step %d: delay %v, want %v", i, got, st.want)
		}
		now = now.Add(got)
	}
	for range 10 {
		now = now.Add(time.Second)
		now = now.Add(m.reopenDelayLocked("n1", now))
	}
	if got := m.reopens["n1"].delay; got != reopenBackoffMax {
		t.Fatalf("delay %v after repeated drops, want the cap %v", got, reopenBackoffMax)
	}
	if got := m.reopenDelayLocked("n2", now); got != 0 {
		t.Fatalf("another node's first drop waits %v, want 0", got)
	}
}

// The gateway answers a client's relay.close with relay.closed for that chan
// id. The client released the channel itself, so the notice must not reopen
// the node.
func TestRelayClosedForReleasedChannelIsIgnored(t *testing.T) {
	f := newFakeRelayGateway(t, "c1")
	_ = f.gw.Notify(api.MethodNodeEvent, api.NodeEvent{Type: api.NodeEventAdded, Node: f.nd})
	f.waitStalled(t)

	// The node goes offline: the client gives up the handshake and releases c1.
	offline := f.nd
	offline.Online = false
	_ = f.gw.Notify(api.MethodNodeEvent, api.NodeEvent{Type: api.NodeEventOffline, Node: offline})
	waitClient(t, "c1 released on the gateway", func() bool {
		return slices.Equal(f.closedChans(), []string{"c1"})
	})

	_ = f.gw.Notify(api.MethodRelayClosed, api.RelayCloseParams{ChanID: "c1"})
	time.Sleep(200 * time.Millisecond)
	if n := f.openCount(); n != 1 {
		t.Fatalf("%d relay.open calls, want 1: the client reopened a channel it released", n)
	}
}

// A second drop soon after a reopen waits reopenBackoffMin before it reopens
// the node, so a client that cannot drain the node does not reopen it in a
// tight loop.
func TestRelayClosedReopenWaitsOutBackoff(t *testing.T) {
	f := newFakeRelayGateway(t)
	_ = f.gw.Notify(api.MethodNodeEvent, api.NodeEvent{Type: api.NodeEventAdded, Node: f.nd})
	f.waitChannel(t, "c1", 5*time.Second)

	// The first drop reopens at once.
	_ = f.gw.Notify(api.MethodRelayClosed, api.RelayCloseParams{ChanID: "c1"})
	f.waitChannel(t, "c2", underHandshakeTimeout)

	_ = f.gw.Notify(api.MethodRelayClosed, api.RelayCloseParams{ChanID: "c2"})
	time.Sleep(reopenBackoffMin / 2)
	if n := f.openCount(); n != 2 {
		t.Fatalf("%d relay.open calls before the backoff passed, want 2", n)
	}
	f.waitChannel(t, "c3", reopenBackoffMin+underHandshakeTimeout)
}
