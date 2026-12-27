// Package rexmux implements mux.Mux on a Rex server: the user's own server,
// which argus never starts, or the private server that argus starts.
package rexmux

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/MunifTanjim/argus/internal/mux"
	"github.com/MunifTanjim/argus/internal/procwalk"
	"github.com/MunifTanjim/argus/internal/rex"
)

const (
	terminalCreator = "com.superlogical.terminal"
	shellFlavor     = "com.superlogical.terminal.shell"
	clientName      = "argus"

	// panesTTL keeps a ListPanes result for the adapters of one scan, which
	// each list the panes.
	panesTTL = time.Second
	// changeDelay groups a burst of Rex events into one change.
	changeDelay = 250 * time.Millisecond

	defaultCols = 120
	defaultRows = 40
)

// errNoServer is the error of a call when no server answers and the mux may not
// start one.
var errNoServer = errors.New("rex: server is not running")

// Options configures a Mux.
type Options struct {
	// Socket is the server's Unix socket.
	Socket string
	// Start starts the server when it does not answer. Nil when the mux may
	// not start the server.
	Start func(ctx context.Context) error
	// Env is set in every block that NewSession creates.
	Env map[string]string
	// Private is true for the server that argus owns. ListPanes closes its
	// dead blocks and its empty sessions.
	Private bool
}

// Mux is one Rex server as a mux.Mux.
type Mux struct {
	opts Options

	dialing chan struct{} // holds one token while conn connects
	mu      sync.Mutex
	ctl     *rex.Control
	blocks  map[string]string // block ID → session ID
	panes   []mux.Pane
	panesAt time.Time
	// gen counts the changes. ListPanes keeps its result only when no change
	// came while it listed.
	gen   uint64
	timer *time.Timer
	// hostID is the server's host_id, empty when the server does not tell.
	hostID   string
	onChange func()
}

var (
	_ mux.Mux      = (*Mux)(nil)
	_ mux.Notifier = (*Mux)(nil)
	_ mux.Viewer   = (*Mux)(nil)
)

// executable is the argus binary that ViewCommand runs.
var executable = os.Executable

// SetExecutableForTest makes ViewCommand run path. Test-only.
func SetExecutableForTest(path string) (restore func()) {
	prev := executable
	executable = func() (string, error) { return path, nil }
	return func() { executable = prev }
}

// New returns a Mux for the server in opts. It does not connect until used.
func New(opts Options) *Mux {
	return &Mux{opts: opts, blocks: map[string]string{}, dialing: make(chan struct{}, 1)}
}

// NewUser returns the mux of the user's own Rex server, which argus never
// starts.
func NewUser() *Mux {
	return New(Options{Socket: userSocket()})
}

// NewPrivate returns the mux of the private Rex server. When bin is a rex CLI,
// the mux starts the server with it. When bin is empty, the mux only uses a
// server that runs.
func NewPrivate(bin string) *Mux {
	dir := privateDir()
	opts := Options{Socket: socketIn(dir), Env: map[string]string{"REX_SERVER": PrivateServerURL()}, Private: true}
	if bin != "" {
		opts.Start = func(ctx context.Context) error { return StartPrivate(ctx, bin, dir) }
	}
	return New(opts)
}

// OnChange sets fn, which is called after Rex reports that blocks started,
// changed their process, or ended.
func (m *Mux) OnChange(fn func()) {
	m.mu.Lock()
	m.onChange = fn
	m.mu.Unlock()
}

// Available reports whether the mux can be used: that it can start the server,
// or that the server answers.
func (m *Mux) Available(ctx context.Context) bool {
	if m.opts.Start != nil {
		return true
	}
	_, err := m.conn(ctx, false)
	return err == nil
}

// viewCheckTimeout caps the server check of ViewCommand. A variable for tests.
var viewCheckTimeout = 5 * time.Second

// errNoBlock is the error of ViewCommand for a block that is gone or ended.
var errNoBlock = errors.New("rex: block is not running")

// ViewCommand returns `argus rex attach` for the block paneID. It never starts
// the server, and it fails when paneID is not a running block. ctx bounds that
// check. The end of life stops the command with SIGTERM, so it gives the block
// back its size.
func (m *Mux) ViewCommand(ctx, life context.Context, paneID string) (*exec.Cmd, error) {
	cctx, cancel := context.WithTimeout(ctx, viewCheckTimeout)
	defer cancel()
	if _, err := m.conn(cctx, false); err != nil {
		return nil, err
	}
	panes, err := m.ListPanes(cctx)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(panes, func(p mux.Pane) bool { return p.PaneID == paneID && !p.Dead }) {
		return nil, fmt.Errorf("%w: %s", errNoBlock, paneID)
	}
	exe, err := executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(life, exe, "rex", "attach", "--socket", m.opts.Socket, "--block", paneID)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = viewWaitDelay
	return cmd, nil
}

// Close ends the connection to the server. The server keeps running.
func (m *Mux) Close() {
	m.mu.Lock()
	ctl := m.ctl
	m.ctl = nil
	if m.timer != nil {
		m.timer.Stop()
		m.timer = nil
	}
	m.mu.Unlock()
	// Close waits for the server's close frame, so it runs without the lock.
	if ctl != nil {
		_ = ctl.Close()
	}
}

// conn returns a live control connection. When the server does not answer, it
// starts the server if start is true and the mux may start one.
//
// Only one call connects at a time. A call that waits for it stops when ctx
// ends, so a hook with a short timeout does not wait for a server to start.
func (m *Mux) conn(ctx context.Context, start bool) (*rex.Control, error) {
	if ctl := m.live(); ctl != nil {
		return ctl, nil
	}
	select {
	case m.dialing <- struct{}{}:
		defer func() { <-m.dialing }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if ctl := m.live(); ctl != nil {
		return ctl, nil
	}
	if m.opts.Socket == "" {
		return nil, errNoServer
	}
	ctl, err := dial(ctx, m.opts.Socket)
	if err != nil {
		// A server that answers but refuses argus, such as a Rex that is too
		// old, keeps its socket: never start another one there.
		if !errors.Is(err, errNoListener) {
			return nil, err
		}
		if !start || m.opts.Start == nil {
			return nil, errNoServer
		}
		if err := m.opts.Start(ctx); err != nil {
			return nil, err
		}
		if ctl, err = dial(ctx, m.opts.Socket); err != nil {
			return nil, err
		}
	}
	// Methods on a session need a connection attached to it. attach_all
	// attaches to every session, and its block events tell when to rescan.
	if err := ctl.Call(ctx, "session.attach_all", map[string]string{"event_scope": "all"}, nil); err != nil {
		_ = ctl.Close()
		return nil, err
	}
	// A block on another host has a process ID and a TTY of that host. Its
	// host_id differs from the server's. Without a host_id, no block is skipped.
	var st struct {
		HostID string `json:"host_id"`
	}
	_ = ctl.Call(ctx, "server.status", nil, &st)
	m.mu.Lock()
	m.hostID = st.HostID
	m.ctl = ctl
	m.invalidateLocked()
	m.mu.Unlock()
	go m.watch(ctl)
	return ctl, nil
}

// live returns the connection when it has not ended.
func (m *Mux) live() *rex.Control {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ctl != nil {
		select {
		case <-m.ctl.Done():
			m.ctl = nil
		default:
		}
	}
	return m.ctl
}

// watch turns the events of ctl into changes until ctl ends.
func (m *Mux) watch(ctl *rex.Control) {
	for {
		select {
		case <-ctl.Done():
			m.changed()
			return
		case ev := <-ctl.Events():
			if changes(ev) {
				m.changed()
			}
		}
	}
}

// changes reports whether ev can change the list of panes.
func changes(ev rex.Event) bool {
	switch ev.Type {
	case "session_created", "session_destroyed", "block_created", "block_closed":
		return true
	case "block_event":
		// The payload names the terminal event, such as process_changed.
		return bytes.Contains(ev.Payload, []byte("process_changed")) || bytes.Contains(ev.Payload, []byte("child_exited"))
	}
	return false
}

// changed drops the kept panes and, after a short delay that groups a burst of
// events, calls the OnChange function.
func (m *Mux) changed() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.invalidateLocked()
	if m.onChange == nil || m.timer != nil {
		return
	}
	fn := m.onChange
	m.timer = time.AfterFunc(changeDelay, func() {
		m.mu.Lock()
		m.timer = nil
		m.mu.Unlock()
		fn()
	})
}

// dropPanes drops the kept panes.
func (m *Mux) dropPanes() {
	m.mu.Lock()
	m.invalidateLocked()
	m.mu.Unlock()
}

// invalidateLocked drops the kept panes and counts a change. m.mu must be held.
func (m *Mux) invalidateLocked() {
	m.panes = nil
	m.gen++
}

type sessionInfo struct {
	SessionID string `json:"session_id"`
	Label     string `json:"label"`
}

type sessionList struct {
	Sessions []sessionInfo `json:"sessions"`
}

type blockInfo struct {
	BlockID     string `json:"block_id"`
	CreatorName string `json:"creator_name"`
	HostID      string `json:"host_id"`
}

type blockList struct {
	Blocks []blockInfo `json:"blocks"`
}

// eachSession calls fn with each session on the server of ctl and its blocks,
// until fn returns stop or an error. It skips a session destroyed since
// session.list. session.list_blocks needs a connection attached to the
// session.
func eachSession(ctx context.Context, ctl *rex.Control, fn func(s sessionInfo, blocks []blockInfo) (stop bool, err error)) error {
	var sl sessionList
	if err := ctl.Call(ctx, "session.list", nil, &sl); err != nil {
		return err
	}
	for _, s := range sl.Sessions {
		var bl blockList
		if err := ctl.Call(ctx, "session.list_blocks", map[string]string{"session_id": s.SessionID}, &bl); err != nil {
			if rex.IsCode(err, "not_found") || rex.IsCode(err, "session_not_found") {
				continue // destroyed since session.list
			}
			return err
		}
		if stop, err := fn(s, bl.Blocks); stop || err != nil {
			return err
		}
	}
	return nil
}

type procInfo struct {
	PID  int    `json:"pid"`
	Name string `json:"name"`
	Cwd  string `json:"cwd"`
}

type exitInfo struct {
	ExitCode int `json:"exit_code"`
}

type processResult struct {
	LastExit   *exitInfo `json:"last_exit"`
	Child      *procInfo `json:"child"`
	Foreground *procInfo `json:"foreground"`
}

// ListPanes returns every terminal block on the server. It never starts the
// server: with no server, it returns no panes and no error.
func (m *Mux) ListPanes(ctx context.Context) ([]mux.Pane, error) {
	m.mu.Lock()
	if m.panes != nil && time.Since(m.panesAt) < panesTTL {
		panes := m.panes
		m.mu.Unlock()
		return panes, nil
	}
	m.mu.Unlock()

	ctl, err := m.conn(ctx, false)
	if errors.Is(err, errNoServer) {
		return nil, nil
	}
	if err != nil {
		// A server that does not answer can still run agents: callers must
		// not take the error for a list with no panes.
		return nil, err
	}
	// Read after conn: a new connection counts as a change.
	m.mu.Lock()
	gen, hostID := m.gen, m.hostID
	m.mu.Unlock()
	private := m.opts.Private
	blocks := map[string]string{}
	panes := []mux.Pane{}
	var pids []int
	err = eachSession(ctx, ctl, func(s sessionInfo, sessionBlocks []blockInfo) (bool, error) {
		kept := 0 // the blocks left in the session
		for _, b := range sessionBlocks {
			if b.CreatorName != terminalCreator {
				kept++
				continue
			}
			if hostID != "" && b.HostID != "" && b.HostID != hostID {
				kept++
				continue // runs on another host: its process is not here
			}
			blocks[b.BlockID] = s.SessionID
			var pr processResult
			if err := blockCall(ctx, ctl, s.SessionID, b.BlockID, "process", nil, &pr); err != nil {
				var rerr *rex.Error
				if errors.As(err, &rerr) {
					// Closed since list_blocks, or busy. The block counts as
					// kept, so a session with a live block is never destroyed.
					kept++
					continue
				}
				// The connection or ctx ended: the list is not complete.
				return false, err
			}
			p := mux.Pane{PaneID: b.BlockID, SessionName: s.Label}
			if pr.Child != nil {
				p.PanePID = pr.Child.PID
				p.CurrentPath = pr.Child.Cwd
				p.CurrentCommand = pr.Child.Name
				pids = append(pids, pr.Child.PID)
			}
			if pr.Foreground != nil {
				p.CurrentCommand = pr.Foreground.Name
				if pr.Foreground.Cwd != "" {
					p.CurrentPath = pr.Foreground.Cwd
				}
			}
			p.Dead = pr.Child == nil && pr.LastExit != nil
			if p.Dead && private {
				// Rex keeps the block of a program that exits at once, also
				// with exit.on_completion. Argus owns the private server, so
				// it closes the block, as a pane on the private tmux server
				// closes.
				if err := closeBlock(ctx, ctl, s.SessionID, b.BlockID); err == nil {
					continue
				}
			}
			kept++
			panes = append(panes, p)
		}
		if kept == 0 && private {
			// Rex keeps a session after its last block closes. Argus owns the
			// private server, so it removes the session, as tmux does.
			destroySession(ctx, ctl, s.SessionID)
		}
		return false, nil
	})
	if err != nil {
		return nil, err
	}
	ttys := procwalk.TTYs(ctx, pids)
	for i := range panes {
		if tty := ttys[panes[i].PanePID]; tty != "" {
			panes[i].TTY = "/dev/" + tty // as tmux gives it
		}
	}

	m.mu.Lock()
	m.blocks = blocks
	// A change that came while the list was made can be missing from it.
	if m.gen == gen {
		m.panes, m.panesAt = panes, time.Now()
	}
	m.mu.Unlock()
	return panes, nil
}

// sessionOf returns the session that holds block, listing the panes again when
// the block is not known yet.
func (m *Mux) sessionOf(ctx context.Context, block string) (*rex.Control, string, error) {
	ctl, err := m.conn(ctx, false)
	if err != nil {
		return nil, "", err
	}
	if sid, ok := m.blockSession(block); ok {
		return ctl, sid, nil
	}
	m.dropPanes()
	if _, err := m.ListPanes(ctx); err != nil {
		return nil, "", err
	}
	sid, ok := m.blockSession(block)
	if !ok {
		return nil, "", fmt.Errorf("rex: no block %s", block)
	}
	return ctl, sid, nil
}

func (m *Mux) blockSession(block string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sid, ok := m.blocks[block]
	return sid, ok
}

func closeBlock(ctx context.Context, ctl *rex.Control, sid, block string) error {
	return ctl.Call(ctx, "block.close", map[string]string{"session_id": sid, "block_id": block}, nil)
}

func destroySession(ctx context.Context, ctl *rex.Control, sid string) {
	_ = ctl.Call(ctx, "session.destroy", map[string]string{"session_id": sid}, nil)
}

func blockCall(ctx context.Context, ctl *rex.Control, sid, block, method string, args, result any) error {
	req := map[string]any{"session_id": sid, "block_id": block, "method": method}
	if args != nil {
		req["args"] = args
	}
	return ctl.Call(ctx, "block.method", req, result)
}

func (m *Mux) call(ctx context.Context, block, method string, args, result any) error {
	ctl, sid, err := m.sessionOf(ctx, block)
	if err != nil {
		return err
	}
	return blockCall(ctx, ctl, sid, block, method, args, result)
}

// NewSession creates a session with one terminal block, and starts the private
// server first if it does not run.
func (m *Mux) NewSession(ctx context.Context, opts mux.NewSessionOpts) (string, error) {
	ctl, err := m.conn(ctx, true)
	if err != nil {
		return "", err
	}
	env := map[string]any{}
	for _, kv := range opts.Env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	for k, v := range m.opts.Env {
		env[k] = v
	}
	cols, rows := opts.Width, opts.Height
	if cols <= 0 || rows <= 0 {
		cols, rows = defaultCols, defaultRows
	}
	options := map[string]any{
		// Without login, the command runs directly, as in a tmux pane. With
		// it, Rex runs the command through login(1).
		"login": false,
		"env":   env,
		"size":  map[string]int{"columns": cols, "rows": rows},
		// The block closes when its program exits, as a pane on the private
		// tmux server does. ListPanes closes the block of a program that exits
		// at once, which Rex keeps, and removes the empty session.
		"exit": map[string]bool{"on_completion": true},
	}
	if opts.Cwd != "" {
		options["cwd"] = opts.Cwd
	}
	if opts.Command != "" {
		options["shell"] = "none"
		options["command"] = append([]string{opts.Command}, opts.Args...)
	}
	req := map[string]any{
		"initial_windows": []any{map[string]any{
			"layout": map[string]any{"block": map[string]any{"flavor": shellFlavor, "options": options}},
		}},
	}
	if opts.Name != "" {
		req["label"] = opts.Name
	}
	var res struct {
		SessionID      string `json:"session_id"`
		InitialWindows []struct {
			BlockIDs []string `json:"block_ids"`
		} `json:"initial_windows"`
	}
	if err := ctl.Call(ctx, "session.create", req, &res); err != nil {
		return "", err
	}
	if len(res.InitialWindows) == 0 || len(res.InitialWindows[0].BlockIDs) == 0 {
		return "", fmt.Errorf("rex: session.create returned no block")
	}
	block := res.InitialWindows[0].BlockIDs[0]
	m.mu.Lock()
	m.blocks[block] = res.SessionID
	m.invalidateLocked()
	m.mu.Unlock()
	return block, nil
}

type inputPart struct {
	Text  *string `json:"text,omitempty"`
	Paste *string `json:"paste,omitempty"`
	Key   *string `json:"key,omitempty"`
}

func (m *Mux) input(ctx context.Context, block string, parts []inputPart) error {
	return m.call(ctx, block, "input", map[string]any{"parts": parts}, nil)
}

// SendText types text. It does not submit.
func (m *Mux) SendText(ctx context.Context, block, text string) error {
	return m.input(ctx, block, []inputPart{{Text: &text}})
}

// PasteText sends text as a paste: bracketed when the program asked for it, and
// with newlines as carriage returns otherwise. It does not submit.
func (m *Mux) PasteText(ctx context.Context, block, text string) error {
	return m.input(ctx, block, []inputPart{{Paste: &text}})
}

// SendKeys presses tmux key names, encoded for the program's keyboard mode.
func (m *Mux) SendKeys(ctx context.Context, block string, keys ...string) error {
	parts := make([]inputPart, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, keyPart(k))
	}
	return m.input(ctx, block, parts)
}

// PaneInMode is always false: Rex has no mode that holds a block's input.
func (m *Mux) PaneInMode(context.Context, string) (bool, error) { return false, nil }

// CancelMode does nothing, because PaneInMode is always false.
func (m *Mux) CancelMode(context.Context, string) error { return nil }

// CapturePane returns the live screen, or the scrollback and the screen.
func (m *Mux) CapturePane(ctx context.Context, block string, opts mux.CaptureOpts) (string, error) {
	args := map[string]any{"format": "text", "unwrap": !opts.NoJoin}
	if opts.Escapes {
		args["format"] = "vt"
	}
	if !opts.FullScrollback {
		args["area"] = map[string]any{"from": map[string]any{"tag": "active", "x": 0, "y": 0}}
	}
	var res struct {
		Content string `json:"content"`
	}
	if err := m.call(ctx, block, "format", args, &res); err != nil {
		return "", err
	}
	return strings.ReplaceAll(res.Content, "\r\n", "\n"), nil
}

// KillPane closes the block, and its session when no block is left in it, as
// tmux ends a session with its last pane.
func (m *Mux) KillPane(ctx context.Context, block string) error {
	ctl, sid, err := m.sessionOf(ctx, block)
	if err != nil {
		return err
	}
	defer m.dropPanes()
	if err := closeBlock(ctx, ctl, sid, block); err != nil {
		return err
	}
	m.mu.Lock()
	delete(m.blocks, block)
	m.mu.Unlock()
	var bl blockList
	if err := ctl.Call(ctx, "session.list_blocks", map[string]string{"session_id": sid}, &bl); err == nil && len(bl.Blocks) == 0 {
		destroySession(ctx, ctl, sid)
	}
	return nil
}
