package api

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"testing"
	"time"
)

func startServer(t *testing.T, s *Server) string {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "t.sock")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go s.Serve(l)
	t.Cleanup(func() { l.Close() })
	return socket
}

func TestCallReturnsResult(t *testing.T) {
	s := NewServer()
	s.Handle("echo", func(_ context.Context, params json.RawMessage) (any, error) {
		var in struct{ Msg string }
		_ = json.Unmarshal(params, &in)
		return map[string]string{"got": in.Msg}, nil
	})
	socket := startServer(t, s)

	c, err := Dial(socket)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.Close()

	var out struct{ Got string }
	if err := c.Call("echo", map[string]string{"Msg": "hi"}, &out); err != nil {
		t.Fatalf("call: %v", err)
	}
	if out.Got != "hi" {
		t.Fatalf("want got=hi, got %q", out.Got)
	}
}

func TestCallMethodNotFound(t *testing.T) {
	socket := startServer(t, NewServer())
	c, _ := Dial(socket)
	defer c.Close()

	err := c.Call("nope", nil, nil)
	if err == nil {
		t.Fatal("want error for unknown method")
	}
	rpcErr, ok := err.(*RPCError)
	if !ok || rpcErr.Code != CodeMethodNotFound {
		t.Fatalf("want method-not-found RPCError, got %v", err)
	}
}

func TestServerNotifiesClient(t *testing.T) {
	s := NewServer()
	notifiers := make(chan Notifier, 1)
	s.OnConnect(func(n Notifier) func() {
		notifiers <- n
		return nil
	})
	socket := startServer(t, s)

	c, _ := Dial(socket)
	defer c.Close()

	var n Notifier
	select {
	case n = <-notifiers:
	case <-time.After(time.Second):
		t.Fatal("server never saw the connection")
	}

	if err := n.Notify("ping", map[string]int{"n": 7}); err != nil {
		t.Fatalf("notify: %v", err)
	}

	select {
	case ev := <-c.Events():
		if ev.Method != "ping" {
			t.Fatalf("want ping, got %q", ev.Method)
		}
		var p struct{ N int }
		_ = json.Unmarshal(ev.Params, &p)
		if p.N != 7 {
			t.Fatalf("want n=7, got %d", p.N)
		}
	case <-time.After(time.Second):
		t.Fatal("client never received notification")
	}
}

// keyedIn orders "in" requests by their Key param.
func keyedIn(method string, enc Encoding, params []byte) (string, bool) {
	if method != "in" {
		return "", false
	}
	var p struct{ Key string }
	_ = enc.Unmarshal(params, &p)
	return p.Key, true
}

// A connection serves the requests that InOrder picks one at a time per key
// in the order they came, each after the one before it has replied.
func TestServerInOrderServesInArrivalOrder(t *testing.T) {
	s := NewServer()
	s.InOrder(keyedIn)
	started := make(chan struct{})
	release := make(chan struct{})
	got := make(chan string, 2)
	s.Handle("in", func(_ context.Context, params json.RawMessage) (any, error) {
		var in struct{ Data string }
		_ = json.Unmarshal(params, &in)
		if in.Data == "a" {
			close(started)
			<-release
		}
		got <- in.Data
		return nil, nil
	})
	srvConn, cliConn := net.Pipe()
	go s.ServeConn(srvConn)
	c := NewPeer(cliConn, PeerOptions{})
	defer c.Close()

	done := make(chan error, 2)
	go func() { done <- c.Call("in", map[string]string{"Data": "a"}, nil) }()
	<-started
	sent := make(chan struct{})
	go func() {
		done <- c.CallContextWith(context.Background(), "in", map[string]string{"Data": "b"}, nil, CallHooks{Sent: func(error) { close(sent) }})
	}()
	<-sent
	close(release)
	for range 2 {
		if err := <-done; err != nil {
			t.Fatalf("call: %v", err)
		}
	}
	if first, second := <-got, <-got; first != "a" || second != "b" {
		t.Fatalf("served %q then %q, want \"a\" then \"b\"", first, second)
	}
}

// A request waiting in one key's order does not hold back another key's.
func TestServerInOrderKeysRunApart(t *testing.T) {
	s := NewServer()
	s.InOrder(keyedIn)
	started := make(chan struct{})
	release := make(chan struct{})
	s.Handle("in", func(_ context.Context, params json.RawMessage) (any, error) {
		var in struct{ Key string }
		_ = json.Unmarshal(params, &in)
		if in.Key == "x" {
			close(started)
			<-release
		}
		return nil, nil
	})
	srvConn, cliConn := net.Pipe()
	go s.ServeConn(srvConn)
	c := NewPeer(cliConn, PeerOptions{})
	defer c.Close()
	defer close(release)

	go func() { _ = c.Call("in", map[string]string{"Key": "x"}, nil) }()
	<-started
	done := make(chan error, 1)
	go func() { done <- c.Call("in", map[string]string{"Key": "y"}, nil) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("call: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("key y waited for key x")
	}
}

type serveKey struct{}

// OnServe's Request hook wraps every request, its after runs once the reply
// is on the wire, and no request is dispatched before the hook returns.
func TestServerOnServeWrapsRequests(t *testing.T) {
	s := NewServer()
	release := make(chan struct{})
	s.OnServe(func(p *Peer) ConnHooks {
		<-release
		return ConnHooks{Request: func(ctx context.Context, _ string) (context.Context, func()) {
			return context.WithValue(ctx, serveKey{}, "wrapped"), func() { _ = p.Notify("after", nil) }
		}}
	})
	s.Handle("echo", func(ctx context.Context, _ json.RawMessage) (any, error) {
		v, _ := ctx.Value(serveKey{}).(string)
		return v, nil
	})
	nodeEnd, clientEnd := net.Pipe()
	go s.ServeConn(nodeEnd)
	order := make(chan string, 4)
	c := NewPeer(clientEnd, PeerOptions{OnNotify: func(n Notification) { order <- n.Method }})
	defer c.Close()

	var got string
	done := make(chan error, 1)
	go func() {
		done <- c.CallContextWith(context.Background(), "echo", nil, &got, CallHooks{Inline: func(Encoding, json.RawMessage, *RPCError) { order <- "reply" }})
	}()
	select {
	case err := <-done:
		t.Fatalf("request served before OnServe returned (err %v)", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("call: %v", err)
	}
	if got != "wrapped" {
		t.Fatalf("handler saw %q, want the hook's context", got)
	}
	for _, want := range []string{"reply", "after"} {
		select {
		case m := <-order:
			if m != want {
				t.Fatalf("got %q, want %q", m, want)
			}
		case <-time.After(time.Second):
			t.Fatalf("no %q", want)
		}
	}
}

// CallInline runs inline with the decoded reply before the client delivers a
// notification sent after the reply, and returns the reply's error.
func TestClientCallInline(t *testing.T) {
	s := NewServer()
	s.OnServe(func(p *Peer) ConnHooks {
		return ConnHooks{Request: func(ctx context.Context, _ string) (context.Context, func()) {
			return ctx, func() { _ = p.Notify("after", nil) }
		}}
	})
	s.Handle("echo", func(context.Context, json.RawMessage) (any, error) { return "v", nil })
	s.Handle("fail", func(context.Context, json.RawMessage) (any, error) {
		return nil, &RPCError{Code: CodeInvalidRequest, Message: "no"}
	})
	nodeEnd, clientEnd := net.Pipe()
	go s.ServeConn(nodeEnd)
	c := NewClient(clientEnd)
	defer c.Close()

	var got, sawInline string
	if err := c.CallInline("echo", nil, &got, func(err error) {
		if err != nil {
			t.Errorf("inline err = %v", err)
		}
		sawInline = got
		select {
		case n := <-c.Events():
			t.Errorf("notification %q before inline", n.Method)
		default:
		}
	}); err != nil {
		t.Fatalf("CallInline: %v", err)
	}
	if got != "v" || sawInline != "v" {
		t.Fatalf("out %q, inline saw %q, want v", got, sawInline)
	}
	select {
	case n := <-c.Events():
		if n.Method != "after" {
			t.Fatalf("notification %q, want after", n.Method)
		}
	case <-time.After(time.Second):
		t.Fatal("no notification after the reply")
	}

	var inlineErr error
	err := c.CallInline("fail", nil, nil, func(err error) { inlineErr = err })
	var rpcErr *RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Message != "no" || inlineErr != err {
		t.Fatalf("err %v, inline err %v, want the reply's error in both", err, inlineErr)
	}
}
