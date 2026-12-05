package procwalk

import (
	"context"
	"strconv"
	"strings"

	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/shell"
	"github.com/MunifTanjim/argus/internal/tmux"
)

// NormalizeTTY returns tty as ps names it: without the "/dev/" that tmux gives,
// and "" for no terminal (ps gives "?" or "??").
func NormalizeTTY(tty string) string {
	tty = strings.TrimPrefix(strings.TrimSpace(tty), "/dev/")
	if tty == "?" || tty == "??" {
		return ""
	}
	return tty
}

// TTY returns the controlling terminal of pid ("ttys002", "pts/3"), or "" when
// it has none.
func TTY(ctx context.Context, pid int) (string, error) {
	cmd := shell.NewCommandContext(ctx, "ps", "-o", "tty=", "-p", strconv.Itoa(pid))
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return NormalizeTTY(cmd.StdOut().String()), nil
}

// PaneOf finds the live tmux pane on pid's controlling terminal. It returns no
// pane when pid has no terminal or no pane has it. It returns an error when ps
// fails, or when a server's panes cannot be read and no other server has it.
func PaneOf(ctx context.Context, clients map[session.TmuxServer]*tmux.Client, pid int) (session.TmuxServer, string, error) {
	tty, err := TTY(ctx, pid)
	if err != nil || tty == "" {
		return "", "", err
	}
	var listErr error
	for server, c := range clients {
		panes, err := c.ListPanes(ctx)
		if err != nil {
			listErr = err
			continue
		}
		if pane, ok := paneOnTTY(panes, tty); ok {
			return server, pane, nil
		}
	}
	return "", "", listErr
}

// paneOnTTY returns the live pane in panes whose terminal is tty, a normalized
// terminal.
func paneOnTTY(panes []tmux.Pane, tty string) (string, bool) {
	for _, p := range panes {
		if !p.Dead && NormalizeTTY(p.TTY) == tty {
			return p.PaneID, true
		}
	}
	return "", false
}
