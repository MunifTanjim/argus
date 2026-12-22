package e2etest

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
)

// halfOpenProxy forwards TCP to the gateway. cut makes every live link
// half-open the way a network switch does: the node's socket dies at once, but
// the gateway's end stays open and silent until its keepalive gives up.
type halfOpenProxy struct {
	ln       net.Listener
	mu       sync.Mutex
	nodeEnds []net.Conn
	accepts  int
}

func newHalfOpenProxy(t *testing.T, upstream string) *halfOpenProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("proxy listen: %v", err)
	}
	p := &halfOpenProxy{ln: ln}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			down, err := ln.Accept()
			if err != nil {
				return
			}
			up, err := net.Dial("tcp", upstream)
			if err != nil {
				down.Close()
				continue
			}
			t.Cleanup(func() { up.Close() })
			p.mu.Lock()
			p.nodeEnds = append(p.nodeEnds, down)
			p.accepts++
			p.mu.Unlock()
			// Neither direction closes the other: a dead node end leaves the
			// gateway end open with nothing reading or writing it.
			go func() { _, _ = io.Copy(up, down) }()
			go func() { _, _ = io.Copy(down, up) }()
		}
	}()
	return p
}

func (p *halfOpenProxy) url() string { return "http://" + p.ln.Addr().String() }

func (p *halfOpenProxy) cut() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.nodeEnds {
		c.Close()
	}
	p.nodeEnds = nil
}

func (p *halfOpenProxy) acceptCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.accepts
}

// callWithin runs a client call but gives up after d, so a call the gateway
// swallows fails the test fast instead of waiting out the 30s client timeout.
func callWithin(d time.Duration, call func() error) error {
	done := make(chan error, 1)
	go func() { done <- call() }()
	select {
	case err := <-done:
		return err
	case <-time.After(d):
		return errors.New("no reply within " + d.String())
	}
}

// A node that redials before the gateway notices its old uplink is dead (a
// laptop switching networks) must stay reachable from a connected client.
// Channels are bound to the uplink they were opened on, so the client has to
// learn that its channel died with the old uplink.
func TestClientReachesNodeAfterUplinkSwap(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ts := startGateway(t)
	proxy := newHalfOpenProxy(t, strings.TrimPrefix(ts.URL, "http://"))

	startNodeWithSession(t, ctx, proxy.url(), "laptop", "%1")
	waitRostered(t, ctx, ts.URL, "laptop")

	c := connectClient(t, ctx, ts.URL)
	ev := awaitSessionEventFrom(t, c.Events(), "laptop")
	sessionID := ev.Session.ID

	subscribe := func() error {
		var d api.TranscriptDelta
		return c.Call(api.MethodTranscriptSubscribe, api.TranscriptSubscribeParams{SubID: "s1", SessionID: sessionID}, &d)
	}
	answered := func(err error) bool {
		var rpc *api.RPCError
		return err == nil || errors.As(err, &rpc) // the node replied, even if with an error
	}
	if err := callWithin(5*time.Second, subscribe); !answered(err) {
		t.Fatalf("subscribe before the swap: %v", err)
	}

	proxy.cut()
	waitFor(t, "node redial", func() bool { return proxy.acceptCount() >= 2 })
	// A fresh client reaching the node proves the gateway holds the new uplink.
	awaitSessionEventFrom(t, connectClient(t, ctx, ts.URL).Events(), "laptop")

	// The client learns of the swap from its own roster events and reopens its
	// channel asynchronously, so it may lag the fresh client: retry until the
	// node answers. A call the gateway swallows still fails every attempt.
	var err error
	defer func() {
		if t.Failed() {
			t.Logf("last subscribe error: %v", err)
		}
	}()
	waitFor(t, "subscribe after the node's uplink was swapped", func() bool {
		err = callWithin(2*time.Second, subscribe)
		return answered(err)
	})
}
