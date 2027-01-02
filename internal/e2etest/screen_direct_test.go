package e2etest

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/client"
	"github.com/MunifTanjim/argus/internal/e2e"
	"github.com/MunifTanjim/argus/internal/node"
	"github.com/MunifTanjim/argus/internal/screenview"
	"github.com/MunifTanjim/argus/internal/sim"
	"github.com/MunifTanjim/argus/internal/sim/ios"
	"github.com/MunifTanjim/argus/internal/sim/ios/simtest"
	"github.com/MunifTanjim/argus/internal/trustlog"
)

// simServers is an ios.Servers whose every device runs at ep.
type simServers struct{ ep ios.Endpoint }

func (s simServers) Ensure(context.Context, string) (ios.Endpoint, error) { return s.ep, nil }
func (s simServers) Endpoint(string) (ios.Endpoint, bool)                 { return s.ep, true }
func (s simServers) Stop(string)                                          {}

// logTail copies the standard logger's output, where the client reports a
// session gap, and keeps it for the test.
type logTail struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logTail) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logTail) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func tailLog(t *testing.T) *logTail {
	t.Helper()
	l := &logTail{}
	prev := log.Writer()
	log.SetOutput(l)
	t.Cleanup(func() { log.SetOutput(prev) })
	return l
}

// screenNet is a real gateway, a node that serves a serve-sim fake's device
// U1 and listens for direct links, and a client of the gateway.
type screenNet struct {
	node *node.Node
	fake *simtest.Fake
	c    *client.ReconnectingE2EClient
}

const screenNodeID = "sim-node"

func newScreenNet(t *testing.T, mode crossMode) *screenNet {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ts := startGateway(t)

	kp := mustCrossKey(t)
	var genesis, chain []byte
	var clientKP e2e.KeyPair
	if mode == modeLocked {
		clientKP = mustCrossKey(t)
		signer, err := trustlog.GenerateSigner()
		if err != nil {
			t.Fatalf("signer: %v", err)
		}
		tlog, err := trustlog.NewGenesis([][]byte{signer.Public}, signer, nil)
		if err != nil {
			t.Fatalf("genesis: %v", err)
		}
		genesis = tlog.Tip()
		for _, dev := range [][]byte{kp.Public, clientKP.Public} {
			if err := tlog.AuthorizeDevice(dev, signer); err != nil {
				t.Fatalf("authorize: %v", err)
			}
		}
		chain = trustlog.MarshalChain(tlog.Entries())
	}

	n := node.New()
	n.SetIdentity(screenNodeID, screenNodeID)
	n.SetVersion("itest")
	if mode != modePlaintext {
		n.SetIdentityKey(kp)
		n.SetE2EE(true)
	}
	dir := t.TempDir()
	if mode == modeLocked {
		path := filepath.Join(dir, "trustlog")
		if err := os.WriteFile(path, chain, 0o600); err != nil {
			t.Fatalf("write chain: %v", err)
		}
		if err := n.EnableTrustLog(genesis, path); err != nil {
			t.Fatalf("EnableTrustLog: %v", err)
		}
	}

	fake := simtest.NewFake(t, "U1")
	quiet := slog.New(slog.DiscardHandler)
	conn := ios.New(simServers{ep: ios.Endpoint{Origin: fake.URL}}, simtest.Runner(simtest.DevicesJSON), nil, quiet)
	mgr := sim.NewManager([]sim.Connector{conn}, time.Minute, quiet)
	t.Cleanup(mgr.Close)
	n.AddScreenKindForTest(api.ScreenKindSimulator, mgr)

	const token = "screen-master"
	n.SetMasterToken(token)
	n.SetTailnet(tailnetStub{})
	p2pAddr := freeAddr(t)
	n.SetP2PEndpoints([]string{"ws://" + p2pAddr + "/p2p"})
	nctx, ncancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		n.ConnectGateway(nctx, wsURL(ts.URL, "/node"), "", nil)
	}()
	n.ListenP2P(nctx, []string{p2pAddr})
	t.Cleanup(func() { ncancel(); <-done })
	if mode != modePlaintext {
		waitRostered(t, ctx, ts.URL, screenNodeID)
	}

	dial := func(ctx context.Context) (net.Conn, error) {
		// The token binds the client's key on the node, which admits a direct
		// E2EE channel by that binding.
		return api.DialWSConn(ctx, wsURL(ts.URL, "/client"), token, nil)
	}
	var c *client.ReconnectingE2EClient
	var err error
	switch mode {
	case modePlaintext:
		c, err = client.NewReconnectingPlainClient(ctx, dial)
	case modeLocked:
		path := filepath.Join(dir, "client-trustlog")
		if err := os.WriteFile(path, chain, 0o600); err != nil {
			t.Fatalf("write client chain: %v", err)
		}
		c, err = client.NewReconnectingE2EClientLocked(ctx, dial, genesis, clientKP, path)
	default:
		c, err = client.NewReconnectingE2EClient(ctx, dial)
	}
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetP2POptions(client.P2POptions{Enabled: true, Token: token, Tailnet: tailnetStub{}})
	return &screenNet{node: n, fake: fake, c: c}
}

// viewerHeaders returns the bridge's /ws URL and the headers a page on it sends:
// the cookie traded for the one-time token, and the Origin.
func viewerHeaders(t *testing.T, rawURL string) (string, http.Header) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	hc := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := hc.Get(rawURL)
	if err != nil {
		t.Fatalf("token exchange: %v", err)
	}
	res.Body.Close()
	cks := res.Cookies()
	if res.StatusCode != http.StatusSeeOther || len(cks) != 1 {
		t.Fatalf("token exchange: %d, cookies %v", res.StatusCode, cks)
	}
	return "ws://" + u.Host + "/ws", http.Header{
		"Origin": {"http://" + u.Host},
		"Cookie": {cks[0].Name + "=" + cks[0].Value},
	}
}

// TestScreenOverDirectLink streams the fake simulator's screen to a browser
// viewer as `argus screen view` does: the client upgrades to a direct tcp
// link to the node, and the real bridge relays the node's screen stream,
// whose notifications the node sends unnumbered, and the viewer's input.
func TestScreenOverDirectLink(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode crossMode
	}{{"e2ee", modeE2EE}, {"plaintext", modePlaintext}, {"locked", modeLocked}} {
		t.Run(tc.name, func(t *testing.T) {
			logs := tailLog(t)
			sn := newScreenNet(t, tc.mode)
			c := sn.c

			bridge := screenview.NewBridge(c, screenNodeID, api.ScreenKindSimulator, "U1", screenview.LinkOf(c, screenNodeID))
			rawURL, err := bridge.Start()
			if err != nil {
				t.Fatalf("bridge start: %v", err)
			}
			// Close calls screen.close through the client, so it runs before
			// the client closes.
			t.Cleanup(func() { bridge.Close() })

			// Pump the client's events into the bridge as screen view does, from
			// the start, so that a drop during the link switch is seen too.
			var mu sync.Mutex
			var dropped []api.Notification
			pumpCtx, stopPump := context.WithCancel(context.Background())
			pumpDone := make(chan struct{})
			go func() {
				defer close(pumpDone)
				events := c.Events()
				for {
					select {
					case n, ok := <-events:
						if !ok {
							return
						}
						if n.Method == api.MethodEventsDropped {
							mu.Lock()
							dropped = append(dropped, n)
							mu.Unlock()
						}
						bridge.Deliver(n)
					case <-pumpCtx.Done():
						return
					}
				}
			}()
			t.Cleanup(func() { stopPump(); <-pumpDone })

			deadline := time.Now().Add(10 * time.Second)
			for c.NodeVias()[screenNodeID] != api.ViaTCP {
				if time.Now().After(deadline) {
					t.Fatalf("client's link to the node is %q, want tcp\nclient log:\n%s", c.NodeVias()[screenNodeID], logs)
				}
				time.Sleep(20 * time.Millisecond)
			}

			var list api.ScreenListResult
			if err := c.Call(api.MethodScreenList, api.ScreenListParams{NodeID: screenNodeID, Kind: api.ScreenKindSimulator}, &list); err != nil {
				t.Fatalf("screen.list: %v", err)
			}
			if len(list.Targets) != 2 || list.Targets[0].ID != "U1" || !list.Targets[0].Ready() {
				t.Fatalf("screen.list = %+v, want U1 ready and U2", list.Targets)
			}

			viewerWS, hdr := viewerHeaders(t, rawURL)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			conn, _, err := websocket.Dial(ctx, viewerWS, &websocket.DialOptions{HTTPHeader: hdr})
			if err != nil {
				t.Fatalf("viewer dial: %v", err)
			}
			t.Cleanup(func() { conn.CloseNow() })

			// The viewer gets the config message and the fake's frames. The
			// page needs no order between them: frames carry their own codec
			// config, and the config message only marks the stream live.
			var sawConfig bool
			var frames int
			for !sawConfig || frames == 0 {
				typ, data, err := conn.Read(ctx)
				if err != nil {
					t.Fatalf("viewer read (config %v, frames %d): %v\nclient log:\n%s", sawConfig, frames, err, logs)
				}
				switch typ {
				case websocket.MessageText:
					var m struct {
						Type   string              `json:"type"`
						Screen *api.ScreenGeometry `json:"screen"`
					}
					if err := json.Unmarshal(data, &m); err != nil {
						t.Fatalf("viewer text %q: %v", data, err)
					}
					switch m.Type {
					case "config":
						if m.Screen == nil || m.Screen.Width != 1206 || m.Screen.Height != 2622 {
							t.Fatalf("config = %s, want the fake's 1206x2622", data)
						}
						sawConfig = true
					case "closed":
						t.Fatalf("stream closed: %s\nclient log:\n%s", data, logs)
					}
				case websocket.MessageBinary:
					if len(data) == 0 {
						t.Fatal("empty binary frame")
					}
					frames++
				}
			}

			// One input reaches serve-sim. Home goes without an ack id, so the
			// fake gets it byte for byte.
			home := append([]byte{api.ScreenInputButton}, `{"button":"home"}`...)
			if err := conn.Write(ctx, websocket.MessageBinary, home); err != nil {
				t.Fatalf("viewer write: %v", err)
			}
			waitFor(t, "serve-sim gets the input", func() bool {
				for _, in := range sn.fake.Inputs() {
					if bytes.Equal(in, home) {
						return true
					}
				}
				return false
			})
			if n := sn.node.ScreenStreamCountForTest(); n != 1 {
				t.Fatalf("node serves %d streams, want 1", n)
			}

			// Closing the viewer sends screen.close: the node ends the stream
			// and serve-sim's stream request ends.
			if err := conn.Close(websocket.StatusNormalClosure, ""); err != nil {
				t.Fatalf("viewer close: %v", err)
			}
			waitFor(t, "node ends the stream", func() bool {
				return sn.node.ScreenStreamCountForTest() == 0
			})
			waitFor(t, "serve-sim stream ends", func() bool {
				return sn.fake.ActiveStreams() == 0
			})

			if via := c.NodeVias()[screenNodeID]; via != api.ViaTCP {
				t.Errorf("link after the stream is %q, want tcp", via)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(dropped) != 0 {
				t.Errorf("client dropped events: %+v\nclient log:\n%s", dropped, logs)
			}
			if out := logs.String(); strings.Contains(out, "notifications lost") || strings.Contains(out, "too many notifications held") {
				t.Errorf("client reported lost notifications:\n%s", out)
			}
		})
	}
}
