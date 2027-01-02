package client

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/backoff"
	"github.com/MunifTanjim/argus/internal/e2e"
	"github.com/MunifTanjim/argus/internal/trustpin"
)

const (
	reconnectBaseBackoff = 500 * time.Millisecond
	reconnectMaxBackoff  = 15 * time.Second
)

// ReconnectingE2EClient maintains an E2E connection to a gateway, re-dialing with
// backoff and re-running discovery + handshakes on each reconnect. It satisfies
// tui.Client with a stable Events()/States() stream across reconnects.
type ReconnectingE2EClient struct {
	dial        api.Dialer
	genesisHash []byte         // pinned trust-log genesis hash; nil = trust-log sync off
	static      e2e.KeyPair    // stable client identity; threaded into every E2EClient
	chainPath   string         // locked-mode chain persist path; "" = no persistence
	plaintext   bool           // when true, connectOnce builds a plaintext (no-Noise) E2EClient
	gate        *trustpin.Gate // shared across reconnects; a dropped connection must not clear quarantine
	ctx         context.Context
	cancel      context.CancelFunc

	events chan api.Notification
	drops  api.DropSignal // follows a drop on events with api.MethodEventsDropped
	states chan bool
	paths  chan NodePath
	fails  chan string
	kick   chan struct{}

	mu  sync.Mutex
	cur *E2EClient // nil while disconnected
	p2p P2POptions // applied to every E2EClient
}

// NewReconnectingE2EClient dials + handshakes once (so startup failure surfaces),
// then maintains the connection until Close.
func NewReconnectingE2EClient(ctx context.Context, dial api.Dialer) (*ReconnectingE2EClient, error) {
	static, err := e2e.GenerateKeyPair()
	if err != nil {
		return nil, err
	}
	return newReconnecting(ctx, dial, nil, static, "", false)
}

// NewReconnectingE2EClientLocked pins a trust-log genesis hash AND a stable persisted
// client identity — the locked-mode client: it presents the same authenticated
// static across reconnects (the key a signer authorizes) and syncs the trust log.
// chainPath, if non-empty, seeds the trust store from the last persisted chain on
// reconnect (so a reconnect cannot be used to serve a stale pre-revocation chain).
func NewReconnectingE2EClientLocked(ctx context.Context, dial api.Dialer, genesisHash []byte, static e2e.KeyPair, chainPath string) (*ReconnectingE2EClient, error) {
	return newReconnecting(ctx, dial, genesisHash, static, chainPath, false)
}

// NewReconnectingPlainClient dials + connects once (so startup failure surfaces),
// then maintains a plaintext (no Noise encryption) connection until Close.
func NewReconnectingPlainClient(ctx context.Context, dial api.Dialer) (*ReconnectingE2EClient, error) {
	return newReconnecting(ctx, dial, nil, e2e.KeyPair{}, "", true)
}

func newReconnecting(ctx context.Context, dial api.Dialer, genesisHash []byte, static e2e.KeyPair, chainPath string, plaintext bool) (*ReconnectingE2EClient, error) {
	cctx, cancel := context.WithCancel(ctx)
	c := &ReconnectingE2EClient{
		dial:        dial,
		genesisHash: genesisHash,
		static:      static,
		chainPath:   chainPath,
		plaintext:   plaintext,
		gate:        &trustpin.Gate{},
		ctx:         cctx,
		cancel:      cancel,
		events:      make(chan api.Notification, 256),
		states:      make(chan bool, 8),
		paths:       make(chan NodePath, 256),
		fails:       make(chan string, 256),
		kick:        make(chan struct{}, 1),
	}
	cur, err := c.connectOnce()
	if err != nil {
		cancel()
		return nil, err
	}
	c.mu.Lock()
	c.cur = cur
	c.mu.Unlock()
	go c.supervise()
	return c, nil
}

// connectOnce dials, builds a fresh E2EClient, and completes discovery + handshakes.
func (c *ReconnectingE2EClient) connectOnce() (*E2EClient, error) {
	conn, err := c.dial(c.ctx)
	if err != nil {
		return nil, err
	}
	var cur *E2EClient
	if c.plaintext {
		cur, err = NewE2EClientPlain(conn)
	} else {
		cur, err = NewE2EClientWithGate(conn, c.static, c.genesisHash, c.chainPath, c.gate)
	}
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	c.mu.Lock()
	p2p := c.p2p
	c.mu.Unlock()
	cur.SetP2POptions(p2p)
	if err := cur.Connect(); err != nil {
		cur.Close()
		return nil, err
	}
	return cur, nil
}

func (c *ReconnectingE2EClient) current() *E2EClient {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cur
}

func (c *ReconnectingE2EClient) supervise() {
	for {
		cur := c.current()
		if cur == nil {
			return
		}
		c.forward(cur) // blocks until cur drops or ctx ends
		if c.ctx.Err() != nil {
			return
		}
		cur.Close()
		c.mu.Lock()
		c.cur = nil
		c.mu.Unlock()
		c.emitState(false)

		next := c.reconnect()
		if next == nil {
			return // ctx cancelled while retrying
		}
		c.mu.Lock()
		c.cur = next
		c.mu.Unlock()
		c.emitState(true)
	}
}

func (c *ReconnectingE2EClient) forward(cur *E2EClient) {
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-cur.Done():
			return
		case ev := <-cur.Events():
			select {
			case c.events <- ev:
			default: // drop for a slow consumer
				c.drops.Dropped(ev, c.events, c.ctx.Done())
			}
		case p := <-cur.Paths():
			c.sendPath(p)
		case id := <-cur.LinkFailureChanges():
			// A dropped one is covered by the next LinkFailures read.
			select {
			case c.fails <- id:
			default:
			}
		}
	}
}

// sendPath forwards p; a dropped one is covered by the next NodeVias read.
func (c *ReconnectingE2EClient) sendPath(p NodePath) {
	select {
	case c.paths <- p:
	default:
	}
}

// reconnect re-dials + re-handshakes with capped backoff; a Reconnect() kick short-
// circuits the wait. Returns nil if ctx ended first.
func (c *ReconnectingE2EClient) reconnect() *E2EClient {
	wait := backoff.New(reconnectBaseBackoff, reconnectMaxBackoff)
	for {
		if cur, err := c.connectOnce(); err == nil {
			return cur
		}
		select {
		case <-c.ctx.Done():
			return nil
		case <-c.kick:
			wait.Restart()
		case <-time.After(wait.Next()):
		}
	}
}

func (c *ReconnectingE2EClient) emitState(connected bool) {
	select {
	case c.states <- connected:
	case <-c.ctx.Done():
	}
}

// DeviceAuthorized reports whether pub is authorized by the live client's synced
// trust log (false while disconnected or when trust-log sync is off).
func (c *ReconnectingE2EClient) DeviceAuthorized(pub []byte) bool {
	cur := c.current()
	return cur != nil && cur.DeviceAuthorized(pub)
}

// TrustTip returns the live client's trust-log tip (nil while disconnected/off).
func (c *ReconnectingE2EClient) TrustTip() []byte {
	if cur := c.current(); cur != nil {
		return cur.TrustTip()
	}
	return nil
}

// Quarantined reports whether this device is unpinned on a network that has a
// trust log. Sticky across reconnects.
func (c *ReconnectingE2EClient) Quarantined() bool { return c.gate.Tripped() }

// Call routes to the live E2E client, erroring promptly when disconnected.
func (c *ReconnectingE2EClient) Call(method string, params, out any) error {
	cur := c.current()
	if cur == nil {
		return errors.New("client: disconnected")
	}
	return cur.Call(method, params, out)
}

// CallInline is Call with inline run in reply order (see
// E2EClient.CallInline).
func (c *ReconnectingE2EClient) CallInline(method string, params, out any, inline func(error)) error {
	cur := c.current()
	if cur == nil {
		return errors.New("client: disconnected")
	}
	return cur.CallInline(method, params, out, inline)
}

// CallAsync sends a terminal handle call on the live E2E client and returns
// before the reply (see E2EClient.CallAsync).
func (c *ReconnectingE2EClient) CallAsync(method string, params any) error {
	cur := c.current()
	if cur == nil {
		return errors.New("client: disconnected")
	}
	return cur.CallAsync(method, params)
}

// Events is the stable notification stream across reconnects.
func (c *ReconnectingE2EClient) Events() <-chan api.Notification { return c.events }

// States reports connection transitions (false on drop, true on reconnect).
func (c *ReconnectingE2EClient) States() <-chan bool { return c.states }

// Paths reports node link changes, stable across reconnects.
func (c *ReconnectingE2EClient) Paths() <-chan NodePath { return c.paths }

// NodeVias returns the link each open node uses (empty while disconnected).
func (c *ReconnectingE2EClient) NodeVias() map[string]string {
	if cur := c.current(); cur != nil {
		return cur.NodeVias()
	}
	return map[string]string{}
}

// LinkID returns an identity of the live client's link to nodeID (see
// E2EClient.LinkID), and false while disconnected.
func (c *ReconnectingE2EClient) LinkID(nodeID string) (string, bool) {
	if cur := c.current(); cur != nil {
		return cur.LinkID(nodeID)
	}
	return "", false
}

// LinkFailureChanges reports node link failure changes, stable across
// reconnects.
func (c *ReconnectingE2EClient) LinkFailureChanges() <-chan string { return c.fails }

// LinkFailures returns why each node on the relay has no direct link (empty
// while disconnected).
func (c *ReconnectingE2EClient) LinkFailures() map[string]LinkFailure {
	if cur := c.current(); cur != nil {
		return cur.LinkFailures()
	}
	return map[string]LinkFailure{}
}

// UpgradeTried reports whether the live client finished nodeID's first
// direct-link attempt (see E2EClient.UpgradeTried); false while disconnected.
func (c *ReconnectingE2EClient) UpgradeTried(nodeID string) bool {
	if cur := c.current(); cur != nil {
		return cur.UpgradeTried(nodeID)
	}
	return false
}

// P2PEnabled reports whether direct links are on (p2p.enabled).
func (c *ReconnectingE2EClient) P2PEnabled() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.p2p.Enabled
}

// NodeIneligible is why the live client opens no channel to nd (see
// E2EClient.NodeIneligible); "" while disconnected.
func (c *ReconnectingE2EClient) NodeIneligible(nd api.NodeDescriptor) string {
	if cur := c.current(); cur != nil {
		return cur.NodeIneligible(nd)
	}
	return ""
}

// SetP2POptions sets the direct-link options for the live client and every
// reconnect.
func (c *ReconnectingE2EClient) SetP2POptions(o P2POptions) {
	c.mu.Lock()
	c.p2p = o
	cur := c.cur
	c.mu.Unlock()
	if cur != nil {
		cur.SetP2POptions(o)
	}
}

// Reconnect forces an immediate reconnect attempt (resets backoff). No-op while connected.
func (c *ReconnectingE2EClient) Reconnect() {
	select {
	case c.kick <- struct{}{}:
	default:
	}
}

// AuthTipKnownForTest exposes the inner client's authTip entry; test-only.
func (c *ReconnectingE2EClient) AuthTipKnownForTest(identityPub []byte) (tip []byte, known bool) {
	cur := c.current()
	if cur == nil {
		return nil, false
	}
	return cur.authTipEntry(identityPub)
}

func (c *ReconnectingE2EClient) Close() error {
	c.cancel()
	if cur := c.current(); cur != nil {
		return cur.Close()
	}
	return nil
}
