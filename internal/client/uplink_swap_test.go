package client

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/e2e"
)

// A node that redials while the client is mid-handshake on its old uplink must
// still end up with a channel. The gateway reports the old uplink offline, then
// the new one online. The handshake on the old uplink never finishes, so the
// client must give it up and open on the new uplink, not wait it out.
func TestOpenOnNewUplinkWhenHandshakeOnOldUplinkStalls(t *testing.T) {
	nodeKP := mustKP(t)
	const nodeID = "n1"

	var mu sync.Mutex
	opens := 0
	var closed []string
	stalled := make(chan struct{})

	gwConn, clientConn := net.Pipe()
	gw := api.NewPeer(gwConn, api.PeerOptions{
		Dispatch: func(_ context.Context, method string, params json.RawMessage) (any, error) {
			switch method {
			case api.MethodNodesList:
				return api.NodesListResult{Nodes: []api.NodeDescriptor{}}, nil
			case api.MethodTrustLogSync:
				return api.TrustLogSyncResult{}, nil
			case api.MethodRelayOpen:
				mu.Lock()
				opens++
				id := "c" + strconv.Itoa(opens)
				mu.Unlock()
				return api.RelayOpenResult{ChanID: id}, nil
			case api.MethodRelayClose:
				p, _ := api.Decode[api.RelayCloseParams](params)
				mu.Lock()
				closed = append(closed, p.ChanID)
				mu.Unlock()
				return nil, nil
			}
			return nil, nil
		},
		OnRelayFrame: func(p *api.Peer, f api.RelayFrame) {
			if f.Method != api.MethodE2EHandshake {
				return
			}
			if f.Route.ChanID == "c1" { // bound to the dead uplink: msg1 goes nowhere
				close(stalled)
				return
			}
			msg1, err := api.HandshakeFromFrame(f)
			if err != nil {
				return
			}
			_, _, msg2, err := e2e.Respond(nodeKP, api.ChannelPrologue(nodeID, f.Route.ChanID), msg1)
			if err != nil {
				return
			}
			hf, _ := api.MarshalHandshakeFrame(f.Route.ChanID, msg2)
			_ = p.SendRawFrame(api.EncodingJSON, hf)
		},
	})
	defer gw.Close()

	m, err := NewE2EClientWithIdentity(clientConn, mustKP(t), nil, "")
	if err != nil {
		t.Fatalf("NewE2EClientWithIdentity: %v", err)
	}
	defer m.Close()
	if err := m.Connect(); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	nd := api.NodeDescriptor{
		ID: nodeID, Label: nodeID + "-box", Online: true,
		IdentityPubKey: base64.StdEncoding.EncodeToString(nodeKP.Public),
	}
	_ = gw.Notify(api.MethodNodeEvent, api.NodeEvent{Type: api.NodeEventAdded, Node: nd})
	select {
	case <-stalled:
	case <-time.After(2 * time.Second):
		t.Fatal("the first handshake did not start within 2s")
	}

	offline := nd
	offline.Online = false
	_ = gw.Notify(api.MethodNodeEvent, api.NodeEvent{Type: api.NodeEventOffline, Node: offline})
	_ = gw.Notify(api.MethodNodeEvent, api.NodeEvent{Type: api.NodeEventOnline, Node: nd})

	// waitClient's 5s is under the 10s handshake timeout the stalled open would wait out.
	waitClient(t, "a channel to the node after it came back online", func() bool { return m.byNodeSnapshot()[nodeID] != nil })
	if ch := m.byNodeSnapshot()[nodeID].ch.Load(); ch == nil || ch.ID() != "c2" {
		t.Fatalf("node channel is not the one opened on the new uplink: %v", ch)
	}
	waitClient(t, "the stalled channel c1 released on the gateway", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(closed) == 1 && closed[0] == "c1"
	})
	m.mu.Lock()
	_, stale := m.byChanID["c1"]
	m.mu.Unlock()
	if stale {
		t.Fatal("stalled channel c1 is still in byChanID")
	}
}
