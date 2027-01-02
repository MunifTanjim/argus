package node

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/screenview"
)

// The whole path: a node streams the serve-sim fake as CBOR screen.frame
// notifications over the local socket, the client decodes them, the bridge
// relays them, and the viewer page's WebSocket gets each frame's bytes. Input
// from the page reaches the fake.
func TestScreenViewerOverLocalSocket(t *testing.T) {
	d := newTestNode(t)
	fake := enableTestSim(t, d)
	socket := shortSocket(t)
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan struct{})
	go func() { defer close(served); _ = d.server.ServeContext(ctx, l) }()
	t.Cleanup(func() { cancel(); l.Close(); <-served })

	c, err := api.NewReconnectingClient(ctx, func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	// The client declares CBOR in the background; screen.open needs it.
	waitFor(t, func() bool {
		err := c.Call(api.MethodScreenOpen, api.ScreenOpenParams{StreamID: "probe", Kind: api.ScreenKindSimulator, ID: "U1"}, nil)
		var rpcErr *api.RPCError
		return !errors.As(err, &rpcErr) || rpcErr.Message != api.ErrScreenNeedsCBOR.Message
	})
	if err := c.Call(api.MethodScreenClose, api.ScreenCloseParams{StreamID: "probe"}, nil); err != nil {
		t.Fatal(err)
	}

	b := screenview.NewBridge(screenview.BoundedInlineBy(c, screenview.CallBounds()), "", api.ScreenKindSimulator, "U1", screenview.LinkOf(c, ""))
	pageURL, err := b.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	go func() {
		for {
			select {
			case n := <-c.Events():
				b.Deliver(n)
			case <-ctx.Done():
				return
			}
		}
	}()

	u, err := url.Parse(pageURL)
	if err != nil {
		t.Fatal(err)
	}
	hc := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := hc.Get(pageURL)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	cks := res.Cookies()
	if len(cks) != 1 {
		t.Fatalf("token exchange: %d, cookies %v", res.StatusCode, cks)
	}
	wctx, wcancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer wcancel()
	ws, _, err := websocket.Dial(wctx, "ws://"+u.Host+"/ws", &websocket.DialOptions{HTTPHeader: http.Header{
		"Origin": {"http://" + u.Host},
		"Cookie": {cks[0].Name + "=" + cks[0].Value},
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()

	want := [][]byte{{4, 0xff, 0xd8}, {1, 0x01, 0x64, 0x00, 0x1f}, {2, 0xAA}}
	var got [][]byte
	for len(got) < len(want) {
		typ, data, err := ws.Read(wctx)
		if err != nil {
			t.Fatalf("read: %v (frames so far %x)", err, got)
		}
		if typ == websocket.MessageBinary {
			got = append(got, data)
		}
	}
	for i := range want {
		if !bytes.Equal(got[i], want[i]) {
			t.Fatalf("frame %d = %x, want %x", i, got[i], want[i])
		}
	}

	touch := append([]byte{0x03}, `{"type":"begin","x":0.5,"y":0.5}`...)
	if err := ws.Write(wctx, websocket.MessageBinary, touch); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		// The node adds an ack id to the touch before it forwards it.
		for _, in := range fake.Inputs() {
			if in[0] == 0x03 && bytes.Contains(in, []byte(`"type":"begin"`)) {
				return true
			}
		}
		return false
	})
}
