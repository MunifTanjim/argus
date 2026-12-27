package rex

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// fakeServer is a Rex control endpoint on a Unix socket. handle answers one
// request; it returns the payload, or an error code and message.
type fakeServer struct {
	revision int
	handle   func(method string, payload json.RawMessage) (any, string, string)
	conns    chan *websocket.Conn
}

func socketDir(t *testing.T) string {
	t.Helper()
	// macOS limits a socket path to 104 bytes, and t.TempDir is too long there.
	dir, err := os.MkdirTemp("/tmp", "argus-rex-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func (f *fakeServer) start(t *testing.T) string {
	t.Helper()
	sock := filepath.Join(socketDir(t), "rex.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	f.conns = make(chan *websocket.Conn, 4)
	srv := &http.Server{Handler: http.HandlerFunc(f.serve)}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return sock
}

func (f *fakeServer) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != controlPath {
		http.NotFound(w, r)
		return
	}
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{controlProtocol}})
	if err != nil {
		return
	}
	ctx := context.Background()
	if ws.Subprotocol() != controlProtocol {
		_ = ws.Close(websocket.StatusPolicyViolation, "subprotocol")
		return
	}
	_, msg, err := ws.Read(ctx)
	if err != nil {
		return
	}
	var h hello
	if json.Unmarshal(msg, &h) != nil || h.Type != "hello" || h.Client.Name == "" {
		_ = ws.Close(websocket.StatusPolicyViolation, "hello")
		return
	}
	b, _ := json.Marshal(map[string]any{"type": "welcome", "api_revision": f.revision})
	_ = ws.Write(ctx, websocket.MessageText, b)
	f.conns <- ws
	for {
		_, msg, err := ws.Read(ctx)
		if err != nil {
			return
		}
		var req envelope
		if json.Unmarshal(msg, &req) != nil || req.Type != "request" {
			continue
		}
		out, code, message := f.handle(req.Method, req.Payload)
		resp := map[string]any{"type": "response", "id": req.ID}
		if code != "" {
			resp["error"] = map[string]string{"code": code, "message": message}
		} else {
			resp["payload"] = out
		}
		b, _ := json.Marshal(resp)
		_ = ws.Write(ctx, websocket.MessageText, b)
	}
}

func TestControlCall(t *testing.T) {
	f := &fakeServer{revision: minRevision, handle: func(method string, p json.RawMessage) (any, string, string) {
		switch method {
		case "echo":
			return json.RawMessage(p), "", ""
		case "fail":
			return nil, "not_found", "no such block"
		}
		return nil, "method_not_found", method
	}}
	c, err := Dial(context.Background(), f.start(t), "argus-test")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	var got struct{ A int }
	if err := c.Call(context.Background(), "echo", map[string]int{"A": 7}, &got); err != nil || got.A != 7 {
		t.Fatalf("echo: got (%+v, %v)", got, err)
	}
	err = c.Call(context.Background(), "fail", nil, nil)
	if !IsCode(err, "not_found") {
		t.Fatalf("fail: got %v, want a not_found error", err)
	}
}

func TestControlRefusesOldRevision(t *testing.T) {
	f := &fakeServer{revision: minRevision - 1, handle: func(string, json.RawMessage) (any, string, string) { return nil, "", "" }}
	if _, err := Dial(context.Background(), f.start(t), "argus-test"); err == nil {
		t.Fatal("Dial: got no error for an old API revision")
	}
}

func TestControlEvents(t *testing.T) {
	f := &fakeServer{revision: minRevision, handle: func(string, json.RawMessage) (any, string, string) { return nil, "", "" }}
	c, err := Dial(context.Background(), f.start(t), "argus-test")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ws := <-f.conns
	ev := `{"type":"event","seq":5,"payload":{"type":"session_event","payload":{"session_id":"session:1","event":{"type":"block_event","payload":{"block_id":"block:1"}}}}}`
	if err := ws.Write(context.Background(), websocket.MessageText, []byte(ev)); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-c.Events():
		if got.Type != "block_event" || string(got.Payload) != `{"block_id":"block:1"}` {
			t.Fatalf("event: got %+v", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
	}
}

func TestControlCallAfterClose(t *testing.T) {
	f := &fakeServer{revision: minRevision, handle: func(string, json.RawMessage) (any, string, string) { return nil, "", "" }}
	c, err := Dial(context.Background(), f.start(t), "argus-test")
	if err != nil {
		t.Fatal(err)
	}
	ws := <-f.conns
	_ = ws.CloseNow()
	select {
	case <-c.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Done not closed after the server closed")
	}
	if err := c.Call(context.Background(), "echo", nil, nil); !errors.Is(err, errClosed) {
		t.Fatalf("Call: got %v, want errClosed", err)
	}
}
