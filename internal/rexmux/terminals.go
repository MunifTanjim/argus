package rexmux

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"

	"github.com/MunifTanjim/argus/internal/mux"
	"github.com/MunifTanjim/argus/internal/rex"
)

// A terminal is a block that NewTerminal created, in its own window of one
// session. The state file records the session and the blocks, so a rename of
// the session in the Rex app does not lose the terminals, and blocks that the
// user adds are never terminals.
var _ mux.Terminals = (*Mux)(nil)

// errNoTerminalState is the error of each mux.Terminals method when the mux
// has no terminal state file.
var errNoTerminalState = errors.New("rex: no terminal state file")

type viewBlock struct {
	BlockID string `json:"block_id"`
}

type viewLayer struct {
	Blocks []viewBlock `json:"blocks"`
}

type viewWindow struct {
	WindowID string      `json:"window_id"`
	Label    string      `json:"label"`
	Layers   []viewLayer `json:"layers"`
}

type sessionView struct {
	Windows []viewWindow `json:"windows"`
}

// eachBlock calls fn with each block of v and its window, in tab order, then
// the block order in the tab, until fn returns true.
func (v sessionView) eachBlock(fn func(w viewWindow, block string) (stop bool)) {
	for _, w := range v.Windows {
		for _, l := range w.Layers {
			for _, b := range l.Blocks {
				if fn(w, b.BlockID) {
					return
				}
			}
		}
	}
}

// windowOf returns the window that holds block.
func (v sessionView) windowOf(block string) (w viewWindow, ok bool) {
	v.eachBlock(func(vw viewWindow, id string) bool {
		if id == block {
			w, ok = vw, true
		}
		return ok
	})
	return w, ok
}

// windowName returns the label of w, or "" when the label is the default label
// that Rex gives a new window.
func windowName(w viewWindow) string {
	id := w.WindowID
	if len(id) > 8 {
		id = id[len(id)-8:]
	}
	if w.Label == "Window "+id {
		return ""
	}
	return w.Label
}

// orderTerminals returns the terminals of st in tab order, then the block order
// in the tab. Blocks not in a tab come last, with no name.
func orderTerminals(st terminalState, view sessionView, blocks []blockInfo) []mux.Terminal {
	var ts []mux.Terminal
	seen := map[string]bool{}
	add := func(id, name string) {
		ws, ok := st.Terminals[id]
		if !ok || seen[id] {
			return
		}
		seen[id] = true
		ts = append(ts, mux.Terminal{ID: id, Name: name, WorkspaceID: ws})
	}
	view.eachBlock(func(w viewWindow, id string) bool {
		add(id, windowName(w))
		return false
	})
	for _, b := range blocks {
		add(b.BlockID, "")
	}
	return ts
}

// lockTerminals locks termMu for a mux.Terminals method. The caller must call
// unlock.
func (m *Mux) lockTerminals() (unlock func(), err error) {
	if m.opts.TerminalState == "" {
		return nil, errNoTerminalState
	}
	m.termMu.Lock()
	return m.termMu.Unlock, nil
}

// loadTerminals reads the state file. A corrupt file counts as empty, with a
// warning in the log, and the next save replaces it. Any other read error is
// returned, so that a file that argus cannot read is never replaced.
func (m *Mux) loadTerminals() (terminalState, error) {
	s, err := loadTerminalState(m.opts.TerminalState)
	if errors.Is(err, errCorruptTerminalState) {
		slog.Warn("rex: ignoring a corrupt terminal state file", "path", m.opts.TerminalState, "err", err)
		err = nil
	}
	if err != nil {
		return s, err
	}
	m.setTermSession(s.SessionID)
	return s, nil
}

func (m *Mux) saveTerminals(s terminalState) error {
	if err := saveTerminalState(m.opts.TerminalState, s); err != nil {
		return err
	}
	m.setTermSession(s.SessionID)
	return nil
}

// resetTerminals clears the state after the terminal session is gone.
func (m *Mux) resetTerminals() error {
	return m.saveTerminals(emptyTerminalState())
}

func (m *Mux) setTermSession(sid string) {
	m.mu.Lock()
	m.termSession = sid
	m.mu.Unlock()
}

// dropEmptySession destroys the terminal session when it has no blocks left,
// and clears it from the state. ListPanes leaves this session alone, so the
// terminal methods remove it, under termMu. It reports whether it destroyed
// the session.
func (m *Mux) dropEmptySession(ctx context.Context, ctl *rex.Control, st *terminalState, blocks int) (bool, error) {
	if blocks > 0 || st.SessionID == "" {
		return false, nil
	}
	destroySession(ctx, ctl, st.SessionID)
	*st = emptyTerminalState()
	return true, m.saveTerminals(*st)
}

// ListTerminals returns the terminals in tab order. It never starts the server.
func (m *Mux) ListTerminals(ctx context.Context) ([]mux.Terminal, error) {
	unlock, err := m.lockTerminals()
	if err != nil {
		return nil, err
	}
	defer unlock()
	ctl, err := m.conn(ctx, false)
	if errors.Is(err, errNoServer) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	st, err := m.loadTerminals()
	if err != nil || st.SessionID == "" {
		return nil, err
	}
	sid := st.SessionID
	blocks, err := listBlocks(ctx, ctl, sid)
	if err != nil {
		if gone(err) {
			return nil, m.resetTerminals()
		}
		return nil, err
	}
	if dropped, err := m.dropEmptySession(ctx, ctl, &st, len(blocks)); dropped || err != nil {
		return nil, err
	}
	var view sessionView
	if err := ctl.Call(ctx, "session.view", map[string]string{"session_id": sid}, &view); err != nil {
		if gone(err) {
			return nil, m.resetTerminals()
		}
		return nil, err
	}

	// Drop the entries of blocks that are gone.
	alive := map[string]bool{}
	for _, b := range blocks {
		alive[b.BlockID] = true
	}
	n := len(st.Terminals)
	maps.DeleteFunc(st.Terminals, func(id, _ string) bool { return !alive[id] })
	if len(st.Terminals) != n {
		if err := m.saveTerminals(st); err != nil {
			return nil, err
		}
	}

	ts := orderTerminals(st, view, blocks)
	for i := range ts {
		var pr processResult
		if err := blockCall(ctx, ctl, sid, ts[i].ID, "process", nil, &pr); err != nil {
			var rerr *rex.Error
			if errors.As(err, &rerr) {
				continue // closed since list_blocks, or busy
			}
			return nil, err
		}
		ts[i].CurrentPath, ts[i].CurrentCommand = pr.pathAndCommand()
	}
	return ts, nil
}

// NewTerminal starts a login shell in cwd in a new tab of the terminal
// session, and creates the session when it does not exist. It starts the
// server when needed.
func (m *Mux) NewTerminal(ctx context.Context, cwd, workspaceID string) (string, error) {
	unlock, err := m.lockTerminals()
	if err != nil {
		return "", err
	}
	defer unlock()
	ctl, err := m.conn(ctx, true)
	if err != nil {
		return "", err
	}
	st, err := m.loadTerminals()
	if err != nil {
		return "", err
	}
	options := m.terminalOptions(cwd)

	var block string
	if st.SessionID != "" {
		block, err = newTab(ctx, ctl, st.SessionID, options)
		switch {
		case err == nil:
		case rex.IsCode(err, "session_not_found"):
			// Only this code means the session is gone. not_found can come
			// from other parts of the request.
			st = emptyTerminalState()
		default:
			return "", err
		}
	}
	if block == "" {
		sid, b, err := createSession(ctx, ctl, mux.TerminalSession, options)
		if err != nil {
			return "", err
		}
		block = b
		st = terminalState{SessionID: sid, Terminals: map[string]string{}}
	}

	st.Terminals[block] = workspaceID
	if err := m.saveTerminals(st); err != nil {
		// A block that the state file does not hold is not a terminal.
		_ = closeBlock(ctx, ctl, st.SessionID, block)
		return "", err
	}
	m.rememberBlock(block, st.SessionID)
	return block, nil
}

// terminalOptions returns the block options of a terminal: those of
// NewSession, with no command, as a login shell. The login shell keeps the
// block environment (TestRexTerminalKeepsEnv).
func (m *Mux) terminalOptions(cwd string) map[string]any {
	options := m.blockOptions(nil, 0, 0, cwd)
	options["login"] = true
	return options
}

// KillTerminal closes the block of the terminal. Blocks that the user added to
// its tab stay.
func (m *Mux) KillTerminal(ctx context.Context, id string) error {
	unlock, err := m.lockTerminals()
	if err != nil {
		return err
	}
	defer unlock()
	st, err := m.loadTerminals()
	if err != nil {
		return err
	}
	if _, ok := st.Terminals[id]; !ok {
		return fmt.Errorf("rex: no terminal %s", id)
	}
	delete(st.Terminals, id)
	m.mu.Lock()
	delete(m.blocks, id)
	m.mu.Unlock()

	ctl, err := m.conn(ctx, false)
	switch {
	case errors.Is(err, errNoServer):
		// The block cannot exist without the server.
	case err != nil:
		return err
	default:
		defer m.dropPanes()
		if err := closeBlock(ctx, ctl, st.SessionID, id); err != nil && !gone(err) {
			return err
		}
		if blocks, err := listBlocks(ctx, ctl, st.SessionID); err == nil {
			if dropped, err := m.dropEmptySession(ctx, ctl, &st, len(blocks)); dropped || err != nil {
				return err
			}
		}
	}
	return m.saveTerminals(st)
}

// RenameTerminal sets the label of the tab that holds the terminal.
func (m *Mux) RenameTerminal(ctx context.Context, id, name string) error {
	unlock, err := m.lockTerminals()
	if err != nil {
		return err
	}
	defer unlock()
	ctl, err := m.conn(ctx, false)
	if err != nil {
		return err
	}
	st, err := m.loadTerminals()
	if err != nil {
		return err
	}
	if _, ok := st.Terminals[id]; !ok {
		return fmt.Errorf("rex: no terminal %s", id)
	}
	var view sessionView
	if err := ctl.Call(ctx, "session.view", map[string]string{"session_id": st.SessionID}, &view); err != nil {
		return err
	}
	w, ok := view.windowOf(id)
	if !ok {
		return fmt.Errorf("rex: terminal %s is not in a tab", id)
	}
	return ctl.Call(ctx, "session.set_window_label", map[string]string{"session_id": st.SessionID, "window_id": w.WindowID, "label": name}, nil)
}

// TerminalHolds reports whether clientPane is the block of the terminal. Rex
// sets REX_BLOCK to the block ID in each block.
func (m *Mux) TerminalHolds(_ context.Context, id, clientPane string) (bool, error) {
	if m.opts.TerminalState == "" {
		return false, errNoTerminalState
	}
	return clientPane == id, nil
}
