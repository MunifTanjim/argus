package node

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"sync"

	"tailscale.com/net/tsaddr"
)

// Raw connection caps on the direct listener, applied at Accept, before any
// request is read. A connection holds a slot until it is admitted or closes.
// Identified callers are capped at directPreAuthTotal by directSet, so
// directRawTotal leaves at least as many slots again for connections still
// sending headers or awaiting WhoIs. directRawPerIP gives one tailnet device
// room for its directPreAuthPerCaller callers plus as many in flight.
const (
	directRawTotal = 2 * directPreAuthTotal
	directRawPerIP = 2 * directPreAuthPerCaller
)

// connLimiter counts a direct listener's raw connections per remote IP and in
// total. Every loopback address shares one count capped at the total, since in
// userspace-networking mode every tailnet caller arrives from loopback. At a
// cap a loopback connection evicts the oldest loopback connection that has not
// been identified yet, so a local flood of unidentified connections cannot
// keep tailscaled-forwarded callers out; others are closed at once. A source
// that is neither loopback nor in the tailnet's address ranges is closed
// before it takes a slot: no WhoIs could admit it.
type connLimiter struct {
	total, perIP int

	mu    sync.Mutex
	n     int
	byIP  map[netip.Addr]int
	queue []*limitedConn // unidentified loopback connections, oldest first
}

func newConnLimiter(total, perIP int) *connLimiter {
	return &connLimiter{total: total, perIP: perIP, byIP: map[netip.Addr]int{}}
}

// limitedConn is a connection holding a connLimiter slot until it is admitted
// or closed.
type limitedConn struct {
	net.Conn
	l        *connLimiter
	key      netip.Addr // remote IP; the zero Addr for every loopback address
	loopback bool

	// guarded by l.mu
	held   bool
	cancel context.CancelFunc // the connection's context, set by ConnContext
}

func (l *connLimiter) listener(ln net.Listener) net.Listener {
	return &limitListener{Listener: ln, l: l}
}

type limitListener struct {
	net.Listener
	l *connLimiter
}

func (ll *limitListener) Accept() (net.Conn, error) {
	for {
		c, err := ll.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if lc := ll.l.take(c); lc != nil {
			return lc, nil
		}
		c.Close()
	}
}

// take returns c holding a slot, or nil when its source is off the tailnet
// or its caps are full.
func (l *connLimiter) take(c net.Conn) *limitedConn {
	lc := &limitedConn{Conn: c, l: l, held: true}
	if a, ok := c.RemoteAddr().(*net.TCPAddr); ok {
		lc.key = a.AddrPort().Addr().Unmap()
	} else if ap, err := netip.ParseAddrPort(c.RemoteAddr().String()); err == nil {
		lc.key = ap.Addr().Unmap()
	}
	limit := l.perIP
	if lc.loopback = lc.key.IsLoopback(); lc.loopback {
		lc.key, limit = netip.Addr{}, l.total
	} else if !tsaddr.IsTailscaleIP(lc.key) {
		return nil
	}
	var evicted *limitedConn
	l.mu.Lock()
	if l.n >= l.total || l.byIP[lc.key] >= limit {
		if !lc.loopback || len(l.queue) == 0 {
			l.mu.Unlock()
			return nil
		}
		evicted = l.queue[0]
		l.releaseLocked(evicted)
	}
	if l.n >= l.total || l.byIP[lc.key] >= limit {
		// A non-loopback count is full; eviction freed loopback only.
		l.mu.Unlock()
		if evicted != nil {
			evicted.evict()
		}
		return nil
	}
	l.n++
	l.byIP[lc.key]++
	if lc.loopback {
		l.queue = append(l.queue, lc)
	}
	l.mu.Unlock()
	if evicted != nil {
		evicted.evict()
	}
	return lc
}

func (l *connLimiter) releaseLocked(lc *limitedConn) {
	if !lc.held {
		return
	}
	lc.held = false
	l.n--
	if l.byIP[lc.key]--; l.byIP[lc.key] <= 0 {
		delete(l.byIP, lc.key)
	}
	l.unqueueLocked(lc)
}

func (l *connLimiter) unqueueLocked(lc *limitedConn) {
	if i := slices.Index(l.queue, lc); i >= 0 {
		l.queue = slices.Delete(l.queue, i, i+1)
	}
}

// evict ends a connection whose slot was taken: it cancels a pending WhoIs and
// closes the socket.
func (c *limitedConn) evict() {
	c.l.mu.Lock()
	cancel := c.cancel
	c.l.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	c.Conn.Close()
}

// identified marks c as a tailnet caller, so it is no longer evicted.
func (c *limitedConn) identified() {
	if c == nil {
		return
	}
	c.l.mu.Lock()
	c.l.unqueueLocked(c)
	c.l.mu.Unlock()
}

// release frees c's slot while it stays open, once it is admitted.
func (c *limitedConn) release() {
	if c == nil {
		return
	}
	c.l.mu.Lock()
	c.l.releaseLocked(c)
	c.l.mu.Unlock()
}

func (c *limitedConn) Close() error {
	c.release()
	return c.Conn.Close()
}

type limitedConnKey struct{}

// limitedConnContext is the direct server's ConnContext: it makes a
// limitedConn's context cancellable by eviction and findable by the handler.
func limitedConnContext(ctx context.Context, c net.Conn) context.Context {
	lc, ok := c.(*limitedConn)
	if !ok {
		return ctx
	}
	ctx, cancel := context.WithCancel(ctx)
	lc.l.mu.Lock()
	lc.cancel = cancel
	lc.l.mu.Unlock()
	return context.WithValue(ctx, limitedConnKey{}, lc)
}

func limitedConnFrom(ctx context.Context) *limitedConn {
	lc, _ := ctx.Value(limitedConnKey{}).(*limitedConn)
	return lc
}
