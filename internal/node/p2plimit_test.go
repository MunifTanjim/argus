package node

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"tailscale.com/client/local"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
)

// pipeListener hands out in-memory connections from chosen remote addresses.
type pipeListener struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

type addrConn struct {
	net.Conn
	remote net.Addr
}

func (c addrConn) RemoteAddr() net.Addr { return c.remote }

func newPipeListener() *pipeListener {
	return &pipeListener{conns: make(chan net.Conn), done: make(chan struct{})}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *pipeListener) Addr() net.Addr { return &net.TCPAddr{} }

// dial returns the client end of a connection arriving from ip.
func (l *pipeListener) dial(t *testing.T, ip string) net.Conn {
	t.Helper()
	server, client := net.Pipe()
	t.Cleanup(func() { client.Close() })
	l.conns <- addrConn{Conn: server, remote: &net.TCPAddr{IP: net.ParseIP(ip), Port: 4000}}
	return client
}

func servePipes(t *testing.T, d *Node) *pipeListener {
	t.Helper()
	ln := newPipeListener()
	srv := newP2PServer(d.p2pHandler())
	go srv.Serve(newConnLimiter(directRawTotal, directRawPerIP).listener(ln))
	t.Cleanup(func() { srv.Close() })
	return ln
}

// closedSoon reports whether the server closed c within a second.
func closedSoon(c net.Conn) bool {
	c.SetReadDeadline(time.Now().Add(time.Second))
	_, err := io.Copy(io.Discard, c)
	if err == nil {
		return true
	}
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrClosedPipe)
}

// answers reports whether the server responds to an HTTP request on c.
func answers(t *testing.T, c net.Conn) bool {
	t.Helper()
	c.SetDeadline(time.Now().Add(2 * time.Second))
	go io.WriteString(c, "GET /nope HTTP/1.1\r\nHost: x\r\n\r\n")
	line, err := bufio.NewReader(c).ReadString('\n')
	return err == nil && strings.HasPrefix(line, "HTTP/1.1 404")
}

func TestDirectRawPerIPCap(t *testing.T) {
	d, _, _, _ := directNode(t)
	ln := servePipes(t, d)
	for i := 0; i < directRawPerIP; i++ {
		ln.dial(t, "100.64.0.1") // slow header: sends nothing
	}
	if !closedSoon(ln.dial(t, "100.64.0.1")) {
		t.Fatal("connection past the per-IP cap was not closed at once")
	}
	c := ln.dial(t, "100.64.0.2")
	if !answers(t, c) {
		t.Fatal("another IP was blocked by one IP's slow connections")
	}
	if !closedSoon(c) {
		t.Fatal("connection kept alive after its request")
	}
}

func TestDirectRawTotalCap(t *testing.T) {
	d, _, _, _ := directNode(t)
	ln := servePipes(t, d)
	for i := 0; i < directRawTotal; i++ {
		ln.dial(t, "100.64.0."+string(rune('1'+i/directRawPerIP)))
	}
	if !closedSoon(ln.dial(t, "100.64.1.1")) {
		t.Fatal("connection past the total cap was not closed at once")
	}
	// Loopback evicts only unidentified loopback connections.
	if !closedSoon(ln.dial(t, "127.0.0.1")) {
		t.Fatal("loopback connection past the total cap evicted a remote one")
	}
}

func TestDirectRawLoopbackEvictsOldest(t *testing.T) {
	d, _, _, _ := directNode(t)
	ln := servePipes(t, d)
	var first net.Conn
	for i := 0; i < directRawTotal; i++ {
		c := ln.dial(t, "127.0.0.1")
		if i == 0 {
			first = c
		}
	}
	c := ln.dial(t, "127.0.0.1")
	if !closedSoon(first) {
		t.Fatal("oldest unidentified loopback connection was not evicted")
	}
	if !answers(t, c) {
		t.Fatal("new loopback connection was not served")
	}
}

// A source off the tailnet and off loopback is closed at Accept without
// taking a slot, so such sources cannot fill the raw caps.
func TestDirectRawRejectsNonTailnetSource(t *testing.T) {
	d, _, _, _ := directNode(t)
	ln := servePipes(t, d)
	for i := 0; i < directRawTotal; i++ {
		if !closedSoon(ln.dial(t, "192.168.1."+strconv.Itoa(i+1))) {
			t.Fatal("connection from a LAN address was not closed at once")
		}
	}
	if !closedSoon(ln.dial(t, "100.128.0.1")) {
		t.Fatal("connection from outside the tailnet range was not closed at once")
	}
	for _, ip := range []string{"100.64.0.1", "fd7a:115c:a1e0::1", "127.0.0.1"} {
		if !answers(t, ln.dial(t, ip)) {
			t.Fatalf("connection from %s was not served", ip)
		}
	}
}

func TestDirectMaxHeaderBytes(t *testing.T) {
	d, _, _, _ := directNode(t)
	ln := servePipes(t, d)
	c := ln.dial(t, "100.64.0.1")
	c.SetDeadline(time.Now().Add(2 * time.Second))
	go io.WriteString(c, "GET /p2p HTTP/1.1\r\nHost: x\r\nX-Pad: "+strings.Repeat("a", 4*directMaxHeaderBytes)+"\r\n\r\n")
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "HTTP/1.1 431") {
		t.Fatalf("oversized header got %q (%v), want 431", line, err)
	}
}

// portTailnet names only callers whose remote port was allowed; others are
// not found, so loopback callers are retried for the full window.
type portTailnet struct{ allowed sync.Map }

func (p *portTailnet) WhoIs(_ context.Context, remoteAddr string) (*apitype.WhoIsResponse, error) {
	if _, ok := p.allowed.Load(remoteAddr); ok {
		return &apitype.WhoIsResponse{Node: &tailcfg.Node{StableID: "node-a"}}, nil
	}
	return nil, local.ErrPeerNotFound
}

func (p *portTailnet) Status(context.Context) (*ipnstate.Status, error) {
	return &ipnstate.Status{BackendState: "Running", TUN: true}, nil
}

func (p *portTailnet) StatusWithoutPeers(ctx context.Context) (*ipnstate.Status, error) {
	return p.Status(ctx)
}

const wsUpgradeRequest = "GET /p2p HTTP/1.1\r\nHost: x\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n" +
	"Sec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n"

func TestDirectLoopbackFloodAdmitsTailnetCaller(t *testing.T) {
	d, _, _, _ := directNode(t)
	pt := &portTailnet{}
	d.SetTailnet(pt)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := newP2PServer(d.p2pHandler())
	go srv.Serve(newConnLimiter(directRawTotal, directRawPerIP).listener(ln))
	t.Cleanup(func() { srv.Close() })
	addr := ln.Addr().String()

	stop := make(chan struct{})
	var wg sync.WaitGroup
	flood := func(request string) {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			c, err := net.Dial("tcp", addr)
			if err != nil {
				continue
			}
			c.SetDeadline(time.Now().Add(2 * time.Second))
			io.WriteString(c, request)
			io.Copy(io.Discard, c)
			c.Close()
		}
	}
	for i := 0; i < 64; i++ {
		wg.Add(2)
		go flood(wsUpgradeRequest) // rejected after the WhoIs retry window
		go flood("")               // slow header
	}
	defer func() {
		close(stop)
		wg.Wait()
	}()
	time.Sleep(300 * time.Millisecond)

	start := time.Now()
	for time.Since(start) < 3*time.Second {
		c, err := net.Dial("tcp", addr)
		if err != nil {
			continue
		}
		pt.allowed.Store(c.LocalAddr().String(), true)
		c.SetDeadline(time.Now().Add(time.Second))
		io.WriteString(c, wsUpgradeRequest)
		line, _ := bufio.NewReader(c).ReadString('\n')
		c.Close()
		if strings.HasPrefix(line, "HTTP/1.1 101") {
			t.Logf("admitted after %v", time.Since(start))
			return
		}
	}
	t.Fatal("tailnet caller not admitted within 3s of a loopback flood")
}
