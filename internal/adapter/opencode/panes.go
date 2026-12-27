package opencode

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/MunifTanjim/argus/internal/mux"
	"github.com/MunifTanjim/argus/internal/procwalk"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/shell"
)

// runPS snapshots processes with their tty and full args, so a spawned
// `opencode --session <id>` pane can be located by its command line.
var runPS = func() (string, error) {
	cmd := shell.NewCommand("ps", "-ax", "-o", "pid=", "-o", "tty=", "-o", "stat=", "-o", "args=")
	err := cmd.Run()
	return cmd.StdOut().String(), err
}

// normalizeTTY strips a leading "/dev/" so tmux's "/dev/ttys002" matches ps's
// "ttys002".
func normalizeTTY(tty string) string {
	return strings.TrimPrefix(tty, "/dev/")
}

// parseOpencodeProcs maps each `opencode ... --session <id>` process to its tty.
// It requires the command line to name opencode, so an unrelated "--session" is
// ignored.
func parseOpencodeProcs(psOut string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(psOut, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		tty := fields[1]
		if tty == "??" || tty == "?" {
			tty = ""
		}
		args := fields[3:]
		isOpencode := false
		sessionID := ""
		for i, a := range args {
			if strings.Contains(filepath.Base(a), "opencode") {
				isOpencode = true
			}
			switch {
			case (a == "--session" || a == "-s") && i+1 < len(args):
				sessionID = args[i+1]
			case strings.HasPrefix(a, "--session="):
				sessionID = strings.TrimPrefix(a, "--session=")
			}
		}
		if isOpencode && sessionID != "" && tty != "" {
			out[sessionID] = tty
		}
	}
	return out
}

// paneRef is a pane and the private server that holds it.
type paneRef struct {
	server session.TmuxServer
	paneID string
}

// serverClient is a private server and its mux.
type serverClient struct {
	server session.TmuxServer
	client mux.Mux
}

// scanPanes returns the panes on argus's private servers that run
// `opencode --session <id>`, keyed by opencode session id. ok is false when the
// scan could not run (no private server or a ps/mux error), so callers do not
// treat it as "no panes" and detach live sessions.
func (d *discoverer) scanPanes(ctx context.Context) (bound map[string]paneRef, ok bool) {
	if len(d.privates) == 0 {
		return nil, false
	}
	psOut, err := runPS()
	if err != nil {
		return nil, false
	}
	procs := parseOpencodeProcs(psOut)
	paneByTTY := map[string]paneRef{}
	for _, sc := range d.privates {
		panes, err := sc.client.ListPanes(ctx)
		if err != nil {
			return nil, false
		}
		for _, p := range panes {
			if tty, ok := procwalk.PaneTTY(p); ok {
				paneByTTY[tty] = paneRef{server: sc.server, paneID: p.PaneID}
			}
		}
	}
	bound = map[string]paneRef{}
	for id, tty := range procs {
		if ref, ok := paneByTTY[normalizeTTY(tty)]; ok {
			bound[id] = ref
		}
	}
	return bound, true
}

// reconcilePanes adopts each bound pane onto its session (creating a paneless
// entry first for a pane whose session is not yet tracked) and detaches any
// previously-adopted pane that has disappeared, reverting that session to
// paneless. active marks sessions currently running, so a freshly-tracked
// pane-backed session gets the right status.
func (d *discoverer) reconcilePanes(ctx context.Context, bound map[string]paneRef, active map[string]bool) {
	d.reconcileMu.Lock()
	defer d.reconcileMu.Unlock()
	for id, ref := range bound {
		d.mu.Lock()
		prev := d.panes[id]
		d.panes[id] = ref
		_, known := d.presence[id]
		d.mu.Unlock()

		if known {
			if prev != ref {
				d.applyPane(id, ref)
			}
			continue
		}
		st := session.StatusAwaitingInput
		in := &session.Interaction{Kind: session.InteractionIdle}
		if active[id] {
			st, in = session.StatusWorking, nil
		}
		d.upsert(id, st, in)
	}

	d.mu.Lock()
	var gone []string
	for id := range d.panes {
		if _, ok := bound[id]; !ok {
			gone = append(gone, id)
		}
	}
	for _, id := range gone {
		delete(d.panes, id)
		// Reset the idle clock so a session that sat idle-in-pane past the TTL is not
		// swept away the instant its terminal closes; it gets a fresh idle window.
		if e, ok := d.presence[id]; ok {
			e.lastActivity = time.Now()
		}
	}
	d.mu.Unlock()
	for _, id := range gone {
		d.reg.ClearPane(id)
	}
}

// applyPane adopts ref onto an already-tracked session without touching its
// status or interaction (an empty Status is a no-op in ApplyHook).
func (d *discoverer) applyPane(id string, ref paneRef) {
	d.reg.ApplyHook(registry.HookUpdate{
		Agent:          Agent,
		AgentSessionID: id,
		Server:         ref.server,
		PaneID:         ref.paneID,
		Input:          session.InputAPI,
	})
}

// privateServers returns argus's private servers in clients, in server order.
func privateServers(clients map[session.TmuxServer]mux.Mux) []serverClient {
	var out []serverClient
	for s, m := range clients {
		if s.IsPrivate() && m != nil {
			out = append(out, serverClient{server: s, client: m})
		}
	}
	slices.SortFunc(out, func(a, b serverClient) int { return strings.Compare(string(a.server), string(b.server)) })
	return out
}
