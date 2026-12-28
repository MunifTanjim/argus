package node

import (
	"context"
	"encoding/json"
	"os"
	"strings"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/mux"
)

// termKeyPrefix keys a terminal in sessionTerms apart from session ids.
const termKeyPrefix = "term:"

func (d *Node) terminalClient() (mux.Terminals, error) {
	if d.caps.Terminal {
		if tc, ok := d.clients[d.terminalServer].(mux.Terminals); ok {
			return tc, nil
		}
	}
	return nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: "terminals not supported on this node"}
}

// terminalByID refuses any ID that is not a terminal: agent panes share the
// private server with the terminals, and the mux accepts any tmux window or Rex
// block ID.
func (d *Node) terminalByID(ctx context.Context, tc mux.Terminals, id string) (mux.Terminal, error) {
	ts, err := tc.ListTerminals(ctx)
	if err != nil {
		return mux.Terminal{}, err
	}
	for _, t := range ts {
		if t.ID == id {
			return t, nil
		}
	}
	return mux.Terminal{}, &api.RPCError{Code: api.CodeInvalidRequest, Message: "unknown terminal: " + id}
}

func (d *Node) terminalAttached(id string) bool {
	d.sessionTermsMu.Lock()
	defer d.sessionTermsMu.Unlock()
	_, ok := d.sessionTerms[termKeyPrefix+id]
	return ok
}

func (d *Node) terminalOf(t mux.Terminal, home string) api.Terminal {
	return api.Terminal{
		ID: t.ID, Name: t.Name, Cwd: tildeHome(t.CurrentPath, home), Command: t.CurrentCommand,
		Attached: d.terminalAttached(t.ID), WorkspaceID: t.WorkspaceID,
	}
}

func tildeHome(p, home string) string {
	switch {
	case home == "":
		return p
	case p == home:
		return "~"
	}
	if rest, ok := strings.CutPrefix(p, home+"/"); ok {
		return "~/" + rest
	}
	return p
}

func (d *Node) handleTerminalList(ctx context.Context, _ json.RawMessage) (any, error) {
	res := api.TerminalListResult{Terminals: []api.Terminal{}}
	c, err := d.terminalClient()
	if err != nil {
		return res, nil
	}
	ts, err := c.ListTerminals(ctx)
	if err != nil {
		return nil, err
	}
	home, _ := os.UserHomeDir()
	for _, t := range ts {
		res.Terminals = append(res.Terminals, d.terminalOf(t, home))
	}
	return res, nil
}

func (d *Node) handleTerminalCreate(ctx context.Context, params json.RawMessage) (any, error) {
	p, err := api.Decode[api.TerminalCreateParams](params)
	if err != nil {
		return nil, err
	}
	c, err := d.terminalClient()
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	dir := home
	if p.WorkspaceID != "" {
		if dir, err = d.workspaceDir(ctx, p.WorkspaceID); err != nil {
			return nil, err
		}
		// tmux silently opens $HOME for a missing directory.
		if !dirExists(dir) {
			return nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: "workspace directory is gone: " + dir}
		}
	}
	id, err := c.NewTerminal(ctx, dir, p.WorkspaceID)
	if err != nil {
		return nil, err
	}
	d.notifyTerminalsChanged()
	t, err := d.terminalByID(ctx, c, id)
	if err != nil {
		return nil, err
	}
	// The mux can give no path for a shell that has not started yet (tmux
	// before 3.3), or for a Rex block whose process call failed. The terminal
	// opened in dir.
	if t.CurrentPath == "" {
		t.CurrentPath = dir
	}
	return d.terminalOf(t, home), nil
}

func (d *Node) handleTerminalKill(ctx context.Context, params json.RawMessage) (any, error) {
	p, err := api.Decode[api.TerminalRef](params)
	if err != nil {
		return nil, err
	}
	c, err := d.terminalClient()
	if err != nil {
		return nil, err
	}
	if _, err := d.terminalByID(ctx, c, p.TerminalID); err != nil {
		return nil, err
	}
	if err := c.KillTerminal(ctx, p.TerminalID); err != nil {
		return nil, err
	}
	d.notifyTerminalsChanged()
	return nil, nil
}

func (d *Node) handleTerminalRename(ctx context.Context, params json.RawMessage) (any, error) {
	p, err := api.Decode[api.TerminalRenameParams](params)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(p.Name)
	if name == "" {
		return nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: "name required"}
	}
	c, err := d.terminalClient()
	if err != nil {
		return nil, err
	}
	if _, err := d.terminalByID(ctx, c, p.TerminalID); err != nil {
		return nil, err
	}
	if err := c.RenameTerminal(ctx, p.TerminalID, name); err != nil {
		return nil, err
	}
	d.notifyTerminalsChanged()
	return nil, nil
}
