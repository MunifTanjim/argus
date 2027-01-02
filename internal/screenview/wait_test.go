package screenview

import (
	"errors"
	"fmt"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/client"
)

// upgradingClient is a gateway client whose links and link failures change.
type upgradingClient struct {
	mu       sync.Mutex
	vias     map[string]string
	failures map[string]client.LinkFailure
	tried    map[string]bool
	p2pOff   bool
}

func (c *upgradingClient) UpgradeTried(nodeID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tried[nodeID]
}

func (c *upgradingClient) P2PEnabled() bool { return !c.p2pOff }

func (c *upgradingClient) NodeVias() map[string]string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[string]string{}
	for k, v := range c.vias {
		out[k] = v
	}
	return out
}

func (c *upgradingClient) LinkFailures() map[string]client.LinkFailure {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[string]client.LinkFailure{}
	for k, v := range c.failures {
		out[k] = v
	}
	return out
}

func (c *upgradingClient) set(nodeID, via string) {
	c.mu.Lock()
	c.vias[nodeID] = via
	c.mu.Unlock()
}

func TestWaitDirectReturnsWhenTheLinkTurnsDirect(t *testing.T) {
	c := &upgradingClient{vias: map[string]string{"n1": api.ViaGateway}}
	time.AfterFunc(100*time.Millisecond, func() { c.set("n1", api.ViaTCP) })
	start := time.Now()
	if err := WaitDirect(c, "n1", 5*time.Second); err != nil {
		t.Fatalf("WaitDirect = %v, want nil", err)
	}
	if d := time.Since(start); d < 100*time.Millisecond || d > 2*time.Second {
		t.Fatalf("WaitDirect took %s", d)
	}
}

func TestWaitDirectFailsAfterTheBound(t *testing.T) {
	c := &upgradingClient{vias: map[string]string{"n1": api.ViaGateway}}
	start := time.Now()
	err := WaitDirect(c, "n1", 200*time.Millisecond)
	if !api.IsScreenNeedsDirect(err) {
		t.Fatalf("WaitDirect = %v, want the needs-direct error", err)
	}
	if d := time.Since(start); d < 200*time.Millisecond || d > 2*time.Second {
		t.Fatalf("WaitDirect took %s, want about the bound", d)
	}
	if r := NeedsDirectReason(err); r != "" {
		t.Fatalf("reason %q, want none", r)
	}
}

// A node that never gets a link is not connected, which is not a missing
// direct link.
func TestWaitDirectNodeNotConnected(t *testing.T) {
	c := &upgradingClient{vias: map[string]string{"n2": api.ViaTCP}}
	err := WaitDirect(c, "n1", 100*time.Millisecond)
	if _, ok := errors.AsType[*NotConnectedError](err); !ok || api.IsScreenNeedsDirect(err) {
		t.Fatalf("WaitDirect = %v, want NotConnectedError", err)
	}
}

// An ssh failure recorded while the first attempt goes on to tcp does not end
// the wait; the tcp link that follows does.
func TestWaitDirectSSHFailureThenTCP(t *testing.T) {
	c := &upgradingClient{
		vias:     map[string]string{"n1": api.ViaGateway},
		failures: map[string]client.LinkFailure{"n1": {Kind: api.ViaSSH, Reason: "ssh to box: no key"}},
	}
	time.AfterFunc(150*time.Millisecond, func() {
		c.mu.Lock()
		c.vias["n1"] = api.ViaTCP
		delete(c.failures, "n1")
		c.tried = map[string]bool{"n1": true}
		c.mu.Unlock()
	})
	if err := WaitDirect(c, "n1", 5*time.Second); err != nil {
		t.Fatalf("WaitDirect = %v, want nil", err)
	}
}

// With p2p off, no direct link ever comes: the wait ends at once.
func TestWaitDirectP2POff(t *testing.T) {
	c := &upgradingClient{vias: map[string]string{"n1": api.ViaGateway}, p2pOff: true}
	start := time.Now()
	err := WaitDirect(c, "n1", 10*time.Second)
	if !api.IsScreenNeedsDirect(err) || NeedsDirectReason(err) != "direct links are off (p2p.enabled)" {
		t.Fatalf("WaitDirect = %v", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("took %s, want at once", d)
	}
}

func TestLocalFailure(t *testing.T) {
	absent := []error{nil, fmt.Errorf("dial: %w", syscall.ENOENT), fmt.Errorf("dial: %w", syscall.ECONNREFUSED)}
	for _, err := range absent {
		if LocalFailure(err) != nil {
			t.Errorf("%v: reported as a failure", err)
		}
	}
	if err := errors.New("node.identify: timed out"); LocalFailure(err) != err {
		t.Errorf("%v: not reported", err)
	}
}

// A node with no link yet may still open and upgrade within the bound.
func TestWaitDirectWaitsForANodeWithoutLink(t *testing.T) {
	c := &upgradingClient{vias: map[string]string{}}
	time.AfterFunc(100*time.Millisecond, func() { c.set("n1", api.ViaSSH) })
	if err := WaitDirect(c, "n1", 5*time.Second); err != nil {
		t.Fatalf("WaitDirect = %v, want nil", err)
	}
}

// The client's failed first attempt ends the wait at once, with its reason:
// the next attempt comes only after the client's retry backoff.
func TestWaitDirectFailsAtOnceOnAKnownFailure(t *testing.T) {
	c := &upgradingClient{
		vias:     map[string]string{"n1": api.ViaGateway},
		failures: map[string]client.LinkFailure{"n1": {Kind: api.ViaTCP, Reason: "the node announces no direct endpoints"}},
		tried:    map[string]bool{"n1": true},
	}
	start := time.Now()
	err := WaitDirect(c, "n1", 10*time.Second)
	if !api.IsScreenNeedsDirect(err) {
		t.Fatalf("WaitDirect = %v, want the needs-direct error", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("WaitDirect took %s, want at once", d)
	}
	if r := NeedsDirectReason(err); r != "the node announces no direct endpoints" {
		t.Fatalf("reason %q", r)
	}
	var rpcErr *api.RPCError
	if !errors.As(err, &rpcErr) {
		t.Fatalf("%v does not unwrap to the RPC error", err)
	}
}

func TestWaitDirectSoleNode(t *testing.T) {
	c := &upgradingClient{
		vias:     map[string]string{"n1": api.ViaGateway},
		failures: map[string]client.LinkFailure{"n1": {Kind: api.ViaTCP, Reason: "r"}},
		tried:    map[string]bool{"n1": true},
	}
	if err := WaitDirect(c, "", 10*time.Second); NeedsDirectReason(err) != "r" {
		t.Fatalf("WaitDirect = %v, want reason r", err)
	}
}

func TestWaitDirectAtOnce(t *testing.T) {
	for _, c := range []struct {
		name   string
		client any
	}{
		{"local socket", plainClient{}},
		{"direct", &upgradingClient{vias: map[string]string{"n1": api.ViaTCP}}},
	} {
		start := time.Now()
		if err := WaitDirect(c.client, "n1", 10*time.Second); err != nil {
			t.Errorf("%s: WaitDirect = %v", c.name, err)
		}
		if d := time.Since(start); d > 100*time.Millisecond {
			t.Errorf("%s: WaitDirect took %s", c.name, d)
		}
	}
}
