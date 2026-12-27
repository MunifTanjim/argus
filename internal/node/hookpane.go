package node

import (
	"context"
	"net"
	"time"

	"github.com/MunifTanjim/argus/internal/adapter"
	"github.com/MunifTanjim/argus/internal/peercred"
	"github.com/MunifTanjim/argus/internal/session"
)

// hookPaneTimeout bounds the ps and tmux queries behind a hook's pane: the hook
// waits on them.
const hookPaneTimeout = 2 * time.Second

// hookPeerKey holds the PID of the agent process that opened a mod connection.
type hookPeerKey struct{}

// withHookPeer is the ConnContext of the mod socket, which the agent connects to
// itself.
func withHookPeer(ctx context.Context, c net.Conn) context.Context {
	pid, err := peercred.PID(c)
	if err != nil || pid <= 0 {
		return ctx
	}
	return context.WithValue(ctx, hookPeerKey{}, pid)
}

type paneRef struct {
	server session.TmuxServer
	pane   string
}

// hookPane sets a hook's tmux pane to the pane its agent runs in. The reported
// pane is $TMUX_PANE, which every child of a tmux pane inherits: an agent started
// in a terminal opened from a pane reports that pane. The pane taken is the one
// on the agent's terminal, or none. When the terminal or the panes cannot be
// read, the reported pane stays.
func (d *Node) hookPane(ctx context.Context, ev adapter.HookEvent) adapter.HookEvent {
	if ev.TmuxPane == "" {
		return ev
	}
	pid, ok := ctx.Value(hookPeerKey{}).(int)
	if !ok {
		return ev
	}
	ref, err := d.agentPane(ctx, pid, ev.Event == "SessionEnd")
	if err != nil {
		d.log.Debug("hook pane: keeping the reported pane", "pid", pid, "pane", ev.TmuxPane, "err", err)
		return ev
	}
	if ref.pane != ev.TmuxPane {
		d.log.Info("hook pane: the reported pane is not the agent's", "pid", pid, "reported", ev.TmuxPane, "pane", ref.pane, "server", ref.server)
	}
	ev.TmuxPane, ev.TmuxSocket = ref.pane, string(ref.server)
	return ev
}

// agentPane returns the pane of agent process pid. The answer is kept until the
// agent's session ends (forget), as a process never changes terminal.
func (d *Node) agentPane(ctx context.Context, pid int, forget bool) (paneRef, error) {
	d.agentPanesMu.Lock()
	ref, ok := d.agentPanes[pid]
	if forget {
		delete(d.agentPanes, pid)
	}
	d.agentPanesMu.Unlock()
	if ok {
		return ref, nil
	}

	ref, err := d.livePane(ctx, pid)
	if err != nil {
		return paneRef{}, err
	}
	if !forget {
		d.agentPanesMu.Lock()
		d.agentPanes[pid] = ref
		d.agentPanesMu.Unlock()
	}
	return ref, nil
}

// livePane looks up the pane of agent process pid now, without the cache. A
// new process can reuse the PID of one that crashed before its session ended.
func (d *Node) livePane(ctx context.Context, pid int) (paneRef, error) {
	ctx, cancel := context.WithTimeout(ctx, hookPaneTimeout)
	defer cancel()
	server, pane, err := d.paneOf(ctx, pid)
	if err != nil {
		return paneRef{}, err
	}
	return paneRef{server, pane}, nil
}
