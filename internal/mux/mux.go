// Package mux defines the terminal multiplexer interface that the node and the
// adapters use to find, drive, and read agent panes. tmux implements it.
package mux

import (
	"context"
	"os/exec"
	"time"
)

// Mux is one terminal multiplexer server.
type Mux interface {
	Available(ctx context.Context) bool

	// ListPanes returns every pane on the server. If no server runs, it
	// returns no panes and no error.
	ListPanes(ctx context.Context) ([]Pane, error)

	// NewSession creates a detached session and returns the ID of its pane.
	NewSession(ctx context.Context, opts NewSessionOpts) (paneID string, err error)

	// SendText types literal text. It does not submit.
	SendText(ctx context.Context, paneID, text string) error
	// PasteText sends text as a paste: bracketed always (tmux) or when the
	// program asked for it (Rex). It does not submit.
	PasteText(ctx context.Context, paneID, text string) error
	// SendKeys sends named keys. The names use the tmux key syntax, such as
	// "Enter", "BSpace", or "C-c", and every mux must accept that syntax.
	SendKeys(ctx context.Context, paneID string, keys ...string) error
	// PaneInMode reports whether the mux intercepts input to the pane, as
	// tmux copy mode does.
	PaneInMode(ctx context.Context, paneID string) (bool, error)
	// CancelMode ends the mode that PaneInMode reports.
	CancelMode(ctx context.Context, paneID string) error

	CapturePane(ctx context.Context, paneID string, opts CaptureOpts) (string, error)
	KillPane(ctx context.Context, paneID string) error
}

// Pane is one pane and the process that runs in it.
type Pane struct {
	PaneID         string // stable identifier, such as tmux "%N"
	SessionName    string
	WindowIndex    int
	PaneIndex      int
	PanePID        int
	CurrentCommand string // foreground process name (may be disguised, e.g. a version string)
	CurrentPath    string
	TTY            string // pane tty, e.g. "/dev/ttys002"; discovery matches processes by it
	Active         bool
	Dead           bool
	InMode         bool // the mux intercepts input, as in tmux copy mode
}

// CaptureOpts controls what CapturePane returns.
type CaptureOpts struct {
	// Escapes includes the color and attribute escape sequences.
	Escapes bool
	// FullScrollback captures from the start of history, not only the visible
	// area.
	FullScrollback bool
	// NoJoin returns each pane row as one line, so wrapped lines stay wrapped,
	// as the pane shows them. Without it, a wrapped line is joined into one.
	NoJoin bool
}

// NewSessionOpts configures a detached session.
type NewSessionOpts struct {
	Name    string   // session name; required
	Command string   // optional command to run (empty = default shell)
	Args    []string // optional arguments passed to Command as separate argv; ignored when Command is empty
	Cwd     string   // optional working directory for the session
	Env     []string // optional environment assignments ("KEY=VALUE") set on the session
	Width   int      // optional geometry; defaults to a TUI-friendly 120x40
	Height  int
}

// The interfaces below are features that only some muxes have. Callers check
// for them with a type assertion.

// Revealer is a mux that can show a pane in the user's own client.
type Revealer interface {
	// Reveal selects the pane in its session and window.
	Reveal(ctx context.Context, paneID string) error
	// IsFocused reports whether an attached client shows the pane.
	IsFocused(ctx context.Context, paneID string) (bool, error)
}

// Notifier is a mux that reports when its panes change, so the node rescans
// without polling.
type Notifier interface {
	// OnChange sets fn, which is called after panes start, change their
	// process, or end. fn must not block.
	OnChange(fn func())
}

// ActivityReader is a mux that knows when a person last typed in the clients
// that show a pane.
type ActivityReader interface {
	// LastClientActivity is the zero time when no client is attached.
	LastClientActivity(ctx context.Context, paneID string) (time.Time, error)
}

// Viewer is a mux that gives a command which attaches a terminal to a pane.
type Viewer interface {
	// ViewCommand never starts the server. ctx bounds the checks it makes
	// before it returns; the end of life stops the command.
	ViewCommand(ctx, life context.Context, paneID string) (*exec.Cmd, error)
}

// TerminalSession is the session that holds the node terminal shells.
const TerminalSession = "terminal"

// Terminal is one node terminal shell.
type Terminal struct {
	ID             string // the terminal ID; opaque to clients
	Name           string // empty when the user did not name it
	CurrentPath    string
	CurrentCommand string
	WorkspaceID    string
}

// Terminals is a mux that holds the node terminal shells. On a mux that is also
// a Viewer, the terminal ID is the pane ID that ViewCommand takes.
type Terminals interface {
	// ListTerminals returns the terminals in creation order or in the order
	// that the mux shows them. It never starts the server. With no server, it
	// returns no terminals and no error.
	ListTerminals(ctx context.Context) ([]Terminal, error)
	// NewTerminal starts a login shell in cwd and returns its ID. It starts the
	// server when needed. If it cannot store a non-empty workspaceID, it
	// kills the terminal and returns the error.
	NewTerminal(ctx context.Context, cwd, workspaceID string) (string, error)
	KillTerminal(ctx context.Context, id string) error
	RenameTerminal(ctx context.Context, id, name string) error
	// TerminalHolds reports whether clientPane is inside terminal id. A
	// clientPane that the mux does not know gives false and no error.
	TerminalHolds(ctx context.Context, id, clientPane string) (bool, error)
}
