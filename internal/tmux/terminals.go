package tmux

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/MunifTanjim/argus/internal/mux"
)

var _ mux.Terminals = (*Client)(nil)

// ListTerminals returns the windows of the terminal session in creation order.
func (c *Client) ListTerminals(ctx context.Context) ([]mux.Terminal, error) {
	ws, err := c.ListWindows(ctx, mux.TerminalSession)
	if err != nil {
		return nil, err
	}
	// tmux reuses the lowest free window index, so index order is not creation
	// order. Window IDs only grow within a server.
	slices.SortFunc(ws, func(a, b Window) int { return cmp.Compare(windowSeq(a.ID), windowSeq(b.ID)) })
	ts := make([]mux.Terminal, 0, len(ws))
	for _, w := range ws {
		t := mux.Terminal{ID: w.ID, CurrentPath: w.CurrentPath, CurrentCommand: w.CurrentCommand, WorkspaceID: w.WorkspaceID}
		if !w.AutoRename {
			t.Name = w.Name
		}
		ts = append(ts, t)
	}
	return ts, nil
}

// NewTerminal adds a window to the terminal session and tags it with
// workspaceID. If the tag fails, it kills the window.
func (c *Client) NewTerminal(ctx context.Context, cwd, workspaceID string) (string, error) {
	id, err := c.NewWindow(ctx, mux.TerminalSession, cwd)
	if err != nil {
		return "", err
	}
	if workspaceID != "" {
		if err := c.SetWindowWorkspaceID(ctx, id, workspaceID); err != nil {
			_ = c.KillWindow(ctx, id)
			return "", err
		}
	}
	return id, nil
}

// KillTerminal kills the window of the terminal.
func (c *Client) KillTerminal(ctx context.Context, id string) error {
	return c.KillWindow(ctx, id)
}

// RenameTerminal names the window of the terminal. tmux then stops renaming it
// after its command.
func (c *Client) RenameTerminal(ctx context.Context, id, name string) error {
	return c.RenameWindow(ctx, id, name)
}

// TerminalHolds reports whether the window of clientPane is the terminal. An
// unknown pane or no server gives false and no error.
func (c *Client) TerminalHolds(ctx context.Context, id, clientPane string) (bool, error) {
	w, err := c.PaneWindowID(ctx, clientPane)
	if err != nil {
		if noServer(err) || noPane(err) {
			return false, nil
		}
		return false, err
	}
	return w == id, nil
}

func noPane(err error) bool {
	var te *Error
	return errors.As(err, &te) && strings.Contains(te.Stderr, "can't find pane")
}

func windowSeq(id string) int {
	n, _ := strconv.Atoi(strings.TrimPrefix(id, "@"))
	return n
}
