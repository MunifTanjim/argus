package claudecode

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/MunifTanjim/argus/internal/adapter"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/tmux"
)

// paneCheckTimeout bounds the tmux query behind a pane check: a hook waits on it.
const paneCheckTimeout = 2 * time.Second

var errNoTmuxClient = errors.New("no tmux client for the server")

// paneCheck tells whether the pane a hook reports is the one its Claude process
// runs in. $TMUX_PANE is inherited by every child of whatever set it, so a
// terminal opened from a tmux pane, and a Claude started there, report a pane
// they are not in: argus would then type into someone else's pane.
type paneCheck struct {
	// list returns a tmux server's panes; nil until discovery wires the clients.
	list func(ctx context.Context, server session.TmuxServer) ([]tmux.Pane, error)

	mu       sync.Mutex
	verdicts map[paneCheckKey]bool // settled checks; a process never changes pane
}

type paneCheckKey struct {
	pid    int
	server session.TmuxServer
	pane   string
}

func listWith(clients map[session.TmuxServer]*tmux.Client) func(context.Context, session.TmuxServer) ([]tmux.Pane, error) {
	return func(ctx context.Context, server session.TmuxServer) ([]tmux.Pane, error) {
		c, ok := clients[server]
		if !ok {
			return nil, errNoTmuxClient
		}
		return c.ListPanes(ctx)
	}
}

// foreign reports that pane, on server, is certainly not where Claude session
// sessionID runs: the process has a terminal, and it is not that pane's. When
// that cannot be told (no session file yet, a process with no terminal such as
// a background job, a failed ps or tmux query), it reports false and the pane
// is taken as reported.
func (c *paneCheck) foreign(ctx context.Context, sessionID string, server session.TmuxServer, pane string) bool {
	if c == nil || c.list == nil || pane == "" {
		return false
	}
	entry, ok := findProcSessionByID(claudeSessionsDir(), sessionID)
	if !ok || entry.PID <= 0 || entry.JobId != "" {
		return false
	}
	key := paneCheckKey{entry.PID, server, pane}
	c.mu.Lock()
	defer c.mu.Unlock()
	if own, ok := c.verdicts[key]; ok {
		return !own
	}
	procs, err := claudeProcs()
	if err != nil {
		return false
	}
	tty := procs[entry.PID]
	if tty == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, paneCheckTimeout)
	defer cancel()
	panes, err := c.list(ctx, server)
	if err != nil {
		return false
	}
	own := false
	for _, p := range panes {
		if p.PaneID == pane {
			own = normalizeTTY(p.TTY) == normalizeTTY(tty)
			break
		}
	}
	if c.verdicts == nil {
		c.verdicts = map[paneCheckKey]bool{}
	}
	c.verdicts[key] = own
	if !own {
		slog.Info("ignoring an inherited tmux pane", "agent_session", sessionID, "pane", pane, "server", server, "claude_tty", tty)
	}
	return !own
}

// VerifyPane drops a hook's tmux pane when it is not the one Claude runs in, so
// the session is treated as having none.
func (a *ccAdapter) VerifyPane(ctx context.Context, ev adapter.HookEvent) (adapter.HookEvent, *adapter.DroppedPane) {
	if ev.TmuxPane == "" {
		return ev, nil
	}
	claim := adapter.DroppedPane{
		AgentSessionID: decodeHook(ev).SessionID,
		Server:         serverFromSocket(ev.TmuxSocket),
		PaneID:         ev.TmuxPane,
	}
	if !a.panes.foreign(ctx, claim.AgentSessionID, claim.Server, claim.PaneID) {
		return ev, nil
	}
	ev.TmuxPane, ev.TmuxSocket = "", ""
	return ev, &claim
}
