package procwalk

import (
	"context"
	"strconv"
	"strings"

	"github.com/MunifTanjim/argus/internal/mux"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/shell"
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

// PaneTTY returns p's terminal in the form of NormalizeTTY, and false when p has
// none, as a dead Rex block has none. A process with no terminal has an empty
// TTY too, so a pane with no terminal must never be matched.
func PaneTTY(p mux.Pane) (string, bool) {
	tty := NormalizeTTY(p.TTY)
	return tty, tty != ""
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

// TTYs returns the controlling terminal of each pid in pids that has one, in the
// form of NormalizeTTY, with one ps call.
func TTYs(ctx context.Context, pids []int) map[int]string {
	out := map[int]string{}
	if len(pids) == 0 {
		return out
	}
	list := make([]string, len(pids))
	for i, pid := range pids {
		list[i] = strconv.Itoa(pid)
	}
	cmd := shell.NewCommandContext(ctx, "ps", "-o", "pid=,tty=", "-p", strings.Join(list, ","))
	_ = cmd.Run() // ps fails when a pid is gone, and still lists the others
	for _, line := range strings.Split(cmd.StdOut().String(), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		pid, err := strconv.Atoi(f[0])
		if err != nil {
			continue
		}
		if tty := NormalizeTTY(f[1]); tty != "" {
			out[pid] = tty
		}
	}
	return out
}

// PaneOf finds the live mux pane on pid's controlling terminal. It returns no
// pane when pid has no terminal or no pane has it. It returns an error when ps
// fails, or when a server's panes cannot be read and no other server has it.
func PaneOf(ctx context.Context, clients map[session.TmuxServer]mux.Mux, pid int) (session.TmuxServer, string, error) {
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
func paneOnTTY(panes []mux.Pane, tty string) (string, bool) {
	for _, p := range panes {
		if !p.Dead && NormalizeTTY(p.TTY) == tty {
			return p.PaneID, true
		}
	}
	return "", false
}
