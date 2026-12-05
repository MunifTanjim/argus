package pi

import (
	"context"

	"github.com/MunifTanjim/argus/internal/procwalk"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/tmux"
)

// paneLookup locates the watched tmux pane a pi process runs in.
func paneLookup(clients map[session.TmuxServer]*tmux.Client) func(context.Context, int) (session.TmuxServer, string) {
	return func(ctx context.Context, pid int) (session.TmuxServer, string) {
		if pid <= 0 || len(clients) == 0 {
			return "", ""
		}
		server, pane, _ := procwalk.PaneOf(ctx, clients, pid)
		return server, pane
	}
}
