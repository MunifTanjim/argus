package node

import (
	"context"
	"sync"

	"github.com/MunifTanjim/argus/internal/adapter"
	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/procwalk"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/sim"
)

// The hooks below let tests outside this package drive agent orchestration
// without tmux or real agents. Call them before ConnectGateway.

// SetAdapterForTest makes a serve the sessions of agent. Test-only.
func (d *Node) SetAdapterForTest(agent string, a adapter.Adapter) { d.adapters[agent] = a }

// SetSpawnForTest replaces how orch.session.spawn starts a session. Test-only.
func (d *Node) SetSpawnForTest(fn func(ctx context.Context, p api.SpawnParams, presetID string) (api.SpawnResult, error)) {
	d.spawnFn = fn
}

// SetProcTableForTest replaces the process table that caller resolution walks. Test-only.
func (d *Node) SetProcTableForTest(fn func(context.Context) (procwalk.Table, error)) {
	d.procTable = fn
}

// LocalDispatchForTest dispatches a call as the local socket serves it, with
// orch.* and lock.* allowed. Test-only.
func (d *Node) LocalDispatchForTest() api.DispatchFunc { return d.server.DispatchFunc() }

// StartOrchForTest starts the message and outbox loops that Run starts, without
// Run's socket or session scans. It needs an orch store. The returned wait
// blocks until both loops have returned after ctx ends. Test-only.
func (d *Node) StartOrchForTest(ctx context.Context) (wait func()) {
	d.markOrchSettled()
	var wg sync.WaitGroup
	wg.Go(func() { d.orchLoop(ctx) })
	wg.Go(func() { d.outboxLoop(ctx) })
	return wg.Wait
}

// PeerViaForTest reports the link of this node's peer channel to nodeID:
// "gateway", "tcp", or "" when it has none. Test-only.
func (d *Node) PeerViaForTest(nodeID string) string {
	p := d.peers.Load()
	if p == nil {
		return ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if pc := p.byNode[nodeID]; pc != nil {
		return pc.via
	}
	return ""
}

// NoHostForTest detaches the node from the host's multiplexers (tmux and Rex)
// and agent discovery, so Run neither scans nor reaps real sessions and only
// seeded sessions exist. Call it before Run. Test-only.
func (d *Node) NoHostForTest() {
	d.closeDiscoverers()
	d.discs = nil
	d.clients = nil
	d.caps.SpawnSession = false
	d.caps.Terminal = false
	d.paneOf = func(context.Context, int) (session.TmuxServer, string, error) { return "", "", nil }
}

// AddScreenKindForTest has the node serve screens of kind through m, as
// EnableScreen does on a host that runs a connector. Call it before
// ConnectGateway; the caller closes m. Test-only.
func (d *Node) AddScreenKindForTest(kind string, m *sim.Manager) { d.addScreenKind(kind, m) }

// ScreenStreamCountForTest reports the screen streams the node serves. Test-only.
func (d *Node) ScreenStreamCountForTest() int { return d.screenStreamCountForTest() }
