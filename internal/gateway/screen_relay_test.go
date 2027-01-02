package gateway

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
)

// screenRelay opens a relay channel between a fake client and the fake node n1,
// and taps both ends.
func screenRelay(t *testing.T, srv *Server) (client, node *api.Peer, chanID string, clientTap, nodeEvents *nodeTap) {
	t.Helper()
	node, nodeEvents = connectNode(t, srv, "n1")
	clientTap = &nodeTap{events: make(chan any, 1024)}
	gwConn, appConn := net.Pipe()
	go srv.clientSrv.ServeConnContext(context.Background(), gwConn)
	client = api.NewPeer(appConn, api.PeerOptions{
		OnNotify:     func(n api.Notification) { clientTap.events <- n },
		OnRelayFrame: func(_ *api.Peer, f api.RelayFrame) { clientTap.events <- f },
	})
	t.Cleanup(func() { client.Close(); gwConn.Close() })
	chanID = openFrom(t, client, "n1")
	return client, node, chanID, clientTap, nodeEvents
}

// wantClosed waits for relay.closed and fails on any relayed frame seen before
// it, then checks that no frame follows it either.
func wantClosed(t *testing.T, tp *nodeTap, who, chanID string) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for closed := false; !closed; {
		select {
		case ev := <-tp.events:
			if isFrame(ev) {
				t.Fatalf("%s received a relayed frame before relay.closed: %+v", who, ev)
			}
			if isNote(api.MethodRelayClosed)(ev) {
				p, _ := api.Decode[api.RelayCloseParams](ev.(api.Notification).Params)
				if p.ChanID != chanID {
					t.Fatalf("%s relay.closed chan = %q, want %q", who, p.ChanID, chanID)
				}
				closed = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for relay.closed on %s", who)
		}
	}
	quiet := time.After(200 * time.Millisecond)
	for {
		select {
		case ev := <-tp.events:
			if isFrame(ev) {
				t.Fatalf("%s received a relayed frame after relay.closed: %+v", who, ev)
			}
		case <-quiet:
			return
		}
	}
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func wantScreenWarn(t *testing.T, buf *syncBuf) {
	t.Helper()
	out := buf.String()
	if !strings.Contains(out, "level=WARN") || !strings.Contains(out, "screen traffic is not allowed on the relay") {
		t.Fatalf("log lacks the warn with the screen reason:\n%s", out)
	}
	if n := strings.Count(out, "screen traffic is not allowed on the relay"); n != 1 {
		t.Fatalf("screen reason logged %d times, want 1:\n%s", n, out)
	}
}

func TestRelayClosesChannelOnScreenFrame(t *testing.T) {
	srv := NewServer(New(0), nil, nil)
	buf := &syncBuf{}
	srv.SetLogger(slog.New(slog.NewTextHandler(buf, nil)))
	client, _, chanID, clientTap, nodeTap := screenRelay(t, srv)

	if err := client.SendRawFrame(api.EncodingCBOR, relayFrom(t, chanID, "screen.list")); err != nil {
		t.Fatalf("send: %v", err)
	}
	wantClosed(t, nodeTap, "node", chanID)
	wantClosed(t, clientTap, "client", chanID)
	wantScreenWarn(t, buf)
	srv.relayMu.Lock()
	_, still := srv.channels[chanID]
	srv.relayMu.Unlock()
	if still {
		t.Fatal("channel still open after screen frame")
	}

	// The channel is gone: later frames are not forwarded either.
	if err := client.SendRawFrame(api.EncodingCBOR, relayFrom(t, chanID, "sessions.list")); err != nil {
		t.Fatalf("send: %v", err)
	}
	wantNoFrame(t, nodeTap, "node")
}

func TestRelayClosesChannelOnScreenNotificationFromNode(t *testing.T) {
	srv := NewServer(New(0), nil, nil)
	buf := &syncBuf{}
	srv.SetLogger(slog.New(slog.NewTextHandler(buf, nil)))
	_, node, chanID, clientTap, nodeTap := screenRelay(t, srv)

	if err := node.SendRawFrame(api.EncodingCBOR, relayFrom(t, chanID, "screen.frame")); err != nil {
		t.Fatalf("send: %v", err)
	}
	wantClosed(t, clientTap, "client", chanID)
	wantClosed(t, nodeTap, "node", chanID)
	wantScreenWarn(t, buf)
}

func TestRelayStillForwardsNonScreenFrames(t *testing.T) {
	srv := NewServer(New(0), nil, nil)
	client, _, chanID, _, nodeTap := screenRelay(t, srv)

	if err := client.SendRawFrame(api.EncodingCBOR, relayFrom(t, chanID, "screenshot.thing")); err != nil {
		t.Fatalf("send: %v", err)
	}
	nodeTap.await(t, "forwarded frame", isFrame)
}

func wantNoFrame(t *testing.T, tp *nodeTap, who string) {
	t.Helper()
	quiet := time.After(200 * time.Millisecond)
	for {
		select {
		case ev := <-tp.events:
			if isFrame(ev) {
				t.Fatalf("%s received a relayed frame: %+v", who, ev)
			}
		case <-quiet:
			return
		}
	}
}

// A screen frame of a dropped channel does not take a newer channel that
// reuses its id.
func TestTakeCurrentChannelKeepsNewerChannel(t *testing.T) {
	srv := NewServer(New(0), nil, nil)
	old, newer := &relayChannel{chanID: "c"}, &relayChannel{chanID: "c"}
	srv.relayMu.Lock()
	srv.channels["c"] = newer
	srv.relayMu.Unlock()
	if srv.takeCurrentChannel(old) {
		t.Fatal("took a channel that is no longer current")
	}
	srv.relayMu.Lock()
	got := srv.channels["c"]
	srv.relayMu.Unlock()
	if got != newer {
		t.Fatal("the newer channel was removed")
	}
	if !srv.takeCurrentChannel(newer) {
		t.Fatal("did not take the current channel")
	}
	srv.relayMu.Lock()
	_, still := srv.channels["c"]
	srv.relayMu.Unlock()
	if still {
		t.Fatal("the current channel is still recorded")
	}
}
