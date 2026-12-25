// Package tmux is a thin wrapper around the tmux CLI for discovering, reading,
// controlling, and managing panes.
//
// Design notes (see docs/superpowers/specs/2026-06-12-argus-design.md):
//   - Always request explicit -F formats; never screen-scrape default output.
//   - Key state on pane_id (%N), stable and never reused — never on
//     session:window.pane indices, which renumber.
package tmux

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/MunifTanjim/argus/internal/shell"
)

// fieldSep (ASCII unit separator) delimits -F format fields so values containing
// spaces/tabs (e.g. paths) parse unambiguously.
const fieldSep = "\x1f"

// Client drives a single tmux server. A zero socket targets the user's default
// server; a non-empty socket targets a private "tmux -L <socket>" server that
// argus owns and starts config-less (see args).
type Client struct {
	bin    string
	socket string

	featuresOnce sync.Once
	features     bool // the binary takes -T (client terminal features)
}

// New returns a Client for the given socket name. Pass "" for the default server.
func New(socket string) *Client {
	return &Client{bin: "tmux", socket: socket}
}

// args prepends tmux's global flags (socket selection) to a subcommand. Private
// (argus-owned) sockets also start config-less ("-f /dev/null") so the user's
// ~/.tmux.conf can't leak in; -f is a no-op once the server is running. The
// default server is never given -f — argus must not alter the user's own tmux.
func (c *Client) args(sub ...string) []string {
	a := []string{"-u"} // force UTF-8: a non-UTF-8 locale makes tmux rewrite fieldSep to "_"
	if c.socket != "" {
		a = append(a, "-L", c.socket, "-f", "/dev/null")
	}
	return append(a, sub...)
}

// run executes a tmux subcommand and returns its stdout. Errors include stderr.
//
// On a private (argus-owned) socket a "server exited unexpectedly" is retried: the
// server died mid-command, taking its state with it, so re-running against a fresh
// server is safe and clears a transient hiccup under load. The user's default
// server is never retried — that would spawn a server argus must not create.
func (c *Client) run(ctx context.Context, sub ...string) (string, error) {
	const maxAttempts = 3
	var lastErr *Error
	for attempt := 0; ; attempt++ {
		cmd := shell.NewCommandContext(ctx, c.bin, c.args(sub...)...)
		if err := cmd.Run(); err != nil {
			lastErr = &Error{Args: sub, Stderr: cmd.StdErr().TrimSpace().String(), Err: err}
			if c.socket != "" && attempt < maxAttempts-1 && serverExited(lastErr) && ctx.Err() == nil {
				// Brief backoff so a transient resource spike passes before we retry
				// against a fresh server, instead of hammering the same bad instant.
				select {
				case <-ctx.Done():
				case <-time.After(time.Duration(attempt+1) * 15 * time.Millisecond):
					continue
				}
			}
			return cmd.StdOut().String(), lastErr
		}
		return cmd.StdOut().String(), nil
	}
}

// serverExited reports whether an error is tmux's "server exited unexpectedly":
// the server vanished while a command was talking to it.
func serverExited(err error) bool {
	var te *Error
	return errors.As(err, &te) && strings.Contains(te.Stderr, "server exited unexpectedly")
}

// Error wraps a failed tmux invocation.
type Error struct {
	Args   []string
	Stderr string
	Err    error
}

func (e *Error) Error() string {
	if e.Stderr != "" {
		return fmt.Sprintf("tmux %s: %s", strings.Join(e.Args, " "), e.Stderr)
	}
	return fmt.Sprintf("tmux %s: %v", strings.Join(e.Args, " "), e.Err)
}

func (e *Error) Unwrap() error { return e.Err }

// noServer reports whether an error means the tmux server simply isn't running,
// which argus treats as "no sessions" rather than a failure.
func noServer(err error) bool {
	var te *Error
	if !errors.As(err, &te) {
		return false
	}
	s := te.Stderr
	return strings.Contains(s, "no server running") ||
		strings.Contains(s, "error connecting") ||
		strings.Contains(s, "no current session") ||
		// A server with zero sessions (the last one was just killed and the
		// server has not exited yet) answers an untargeted command with this.
		strings.Contains(s, "no current target") ||
		// A command that reaches the server as it exits (e.g. right after the last
		// session is killed) sees this; the server is gone, so treat it as empty.
		serverExited(err)
}

// SocketBaseFromEnv returns the tmux socket basename from a $TMUX value (format
// "<socket-path>,<pid>,<session>"), or "" when not inside tmux. The basename
// identifies the server (e.g. "default", "argus").
func SocketBaseFromEnv(tmuxEnv string) string {
	if tmuxEnv == "" {
		return ""
	}
	sockPath := tmuxEnv
	if i := strings.IndexByte(tmuxEnv, ','); i >= 0 {
		sockPath = tmuxEnv[:i]
	}
	return filepath.Base(sockPath)
}

// Reveal brings the calling tmux client to the given pane in one step. Runs as a
// subprocess inheriting $TMUX, so it targets the caller's own client; use the
// default-server client since switch-client cannot cross tmux servers.
func (c *Client) Reveal(ctx context.Context, paneID string) error {
	_, err := c.run(ctx, "switch-client", "-t", paneID)
	return err
}

// Version returns the tmux version string (e.g. "tmux next-3.7").
func (c *Client) Version(ctx context.Context) (string, error) {
	out, err := c.run(ctx, "-V")
	return strings.TrimSpace(out), err
}

// Available reports whether the tmux binary is present and runnable. `tmux -V` is
// a cheap probe: it prints the version without starting a server.
func (c *Client) Available(ctx context.Context) bool {
	_, err := c.Version(ctx)
	return err == nil
}

// Pane is one tmux pane and the process running in it.
type Pane struct {
	PaneID         string // stable "%N" identifier
	SessionName    string
	WindowIndex    int
	PaneIndex      int
	PanePID        int
	CurrentCommand string // foreground process name (may be disguised, e.g. a version string)
	CurrentPath    string
	TTY            string // pane tty, e.g. "/dev/ttys002"
	Active         bool
	Dead           bool
	InMode         bool // in copy/choose mode; input is intercepted
}

// panePathFormat is a pane's working directory. tmux reads it from the pane's
// process, which may not have started yet; until then, the directory the pane
// was opened in (pane_start_path, tmux 3.3+).
const panePathFormat = "#{?pane_current_path,#{pane_current_path},#{pane_start_path}}"

// paneFormat lists the fields requested, in order, joined by fieldSep.
var paneFormat = strings.Join([]string{
	"#{pane_id}",
	"#{session_name}",
	"#{window_index}",
	"#{pane_index}",
	"#{pane_pid}",
	"#{pane_current_command}",
	panePathFormat,
	"#{pane_tty}",
	"#{pane_active}",
	"#{pane_dead}",
	"#{pane_in_mode}",
}, fieldSep)

// ListPanes returns every pane on the server. If no server is running it returns
// an empty slice and no error.
func (c *Client) ListPanes(ctx context.Context) ([]Pane, error) {
	out, err := c.run(ctx, "list-panes", "-a", "-F", paneFormat)
	if err != nil {
		if noServer(err) {
			return nil, nil
		}
		return nil, err
	}
	var panes []Pane
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if line == "" {
			continue
		}
		p, perr := parsePane(line)
		if perr != nil {
			return nil, perr
		}
		panes = append(panes, p)
	}
	return panes, nil
}

func parsePane(line string) (Pane, error) {
	// tmux >=3.4 vis-escapes the 0x1F separator as literal "\037"; older tmux emits
	// the raw byte. Normalize before splitting.
	line = strings.ReplaceAll(line, `\037`, fieldSep)
	f := strings.Split(line, fieldSep)
	if len(f) != 11 {
		return Pane{}, fmt.Errorf("tmux: unexpected pane format (%d fields): %q", len(f), line)
	}
	return Pane{
		PaneID:         f[0],
		SessionName:    f[1],
		WindowIndex:    atoi(f[2]),
		PaneIndex:      atoi(f[3]),
		PanePID:        atoi(f[4]),
		CurrentCommand: f[5],
		CurrentPath:    f[6],
		TTY:            f[7],
		Active:         f[8] == "1",
		Dead:           f[9] == "1",
		InMode:         f[10] == "1",
	}, nil
}

func atoi(s string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return n
}

// focusFormat queries the three facts that together mean a client is showing a pane:
// active pane of the active window of an attached session.
var focusFormat = strings.Join([]string{
	"#{pane_id}",
	"#{pane_active}",
	"#{window_active}",
	"#{session_attached}",
}, fieldSep)

// IsFocused reports whether an attached client is currently displaying paneID.
// Used to suppress desktop notifications for a session the user is already viewing.
// An empty paneID, or no server running, is never focused.
func (c *Client) IsFocused(ctx context.Context, paneID string) (bool, error) {
	if paneID == "" {
		return false, nil
	}
	out, err := c.run(ctx, "list-panes", "-a", "-F", focusFormat)
	if err != nil {
		if noServer(err) {
			return false, nil
		}
		return false, err
	}
	return paneFocused(out, paneID)
}

// paneFocused scans focusFormat output for paneID and reports whether it is the
// active pane of the active window of an attached session.
func paneFocused(out, paneID string) (bool, error) {
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if line == "" {
			continue
		}
		// Normalize tmux's vis-escaped separator before splitting (see parsePane).
		line = strings.ReplaceAll(line, `\037`, fieldSep)
		f := strings.Split(line, fieldSep)
		if len(f) != 4 {
			return false, fmt.Errorf("tmux: unexpected focus format (%d fields): %q", len(f), line)
		}
		if f[0] == paneID {
			return f[1] == "1" && f[2] == "1" && atoi(f[3]) > 0, nil
		}
	}
	return false, nil
}

// paneWindowFormat pairs each pane with its window id (unique per server). Grouped
// sessions share window objects, so panes on a shared window report the same id.
var paneWindowFormat = strings.Join([]string{
	"#{pane_id}",
	"#{window_id}",
}, fieldSep)

// PanesShareWindow reports whether panes a and b are in the same tmux window. A
// missing pane, an empty id, or no server is never a match.
func (c *Client) PanesShareWindow(ctx context.Context, a, b string) (bool, error) {
	if a == "" || b == "" {
		return false, nil
	}
	out, err := c.run(ctx, "list-panes", "-a", "-F", paneWindowFormat)
	if err != nil {
		if noServer(err) {
			return false, nil
		}
		return false, err
	}
	return panesShareWindow(out, a, b)
}

// panesShareWindow scans paneWindowFormat output and reports whether a and b map to
// the same, non-empty window id. Panes absent from the output never match.
func panesShareWindow(out, a, b string) (bool, error) {
	var winA, winB string
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if line == "" {
			continue
		}
		// Normalize tmux's vis-escaped separator before splitting (see parsePane).
		line = strings.ReplaceAll(line, `\037`, fieldSep)
		f := strings.Split(line, fieldSep)
		if len(f) != 2 {
			return false, fmt.Errorf("tmux: unexpected pane-window format (%d fields): %q", len(f), line)
		}
		if f[0] == a {
			winA = f[1]
		}
		if f[0] == b {
			winB = f[1]
		}
	}
	return winA != "" && winA == winB, nil
}

// CaptureOpts controls capture-pane behavior.
type CaptureOpts struct {
	// Escapes includes color/attribute escape sequences (-e).
	Escapes bool
	// FullScrollback captures from the start of history (-S -), not just the
	// visible area.
	FullScrollback bool
	// NoJoin omits -J, so each output line is a physical pane row (wrapped lines
	// stay wrapped) — matches exactly what the pane shows.
	NoJoin bool
}

// CapturePane returns the rendered text of a pane. Wrapped lines are joined and
// trailing spaces preserved (-J) unless NoJoin is set.
func (c *Client) CapturePane(ctx context.Context, paneID string, opts CaptureOpts) (string, error) {
	sub := []string{"capture-pane", "-p", "-t", paneID}
	if !opts.NoJoin {
		sub = append(sub, "-J")
	}
	if opts.Escapes {
		sub = append(sub, "-e")
	}
	if opts.FullScrollback {
		sub = append(sub, "-S", "-")
	}
	return c.run(ctx, sub...)
}

// PaneInMode reports whether a pane is in copy/view/choose mode, where tmux
// intercepts keystrokes instead of passing them to the running program.
func (c *Client) PaneInMode(ctx context.Context, paneID string) (bool, error) {
	out, err := c.run(ctx, "display-message", "-p", "-t", paneID, "-F", "#{pane_in_mode}")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) == "1", nil
}

// CancelMode exits a pane's copy/view mode (-X cancel), returning it to normal
// input. tmux errors if the pane is not in a mode, so gate calls on PaneInMode.
func (c *Client) CancelMode(ctx context.Context, paneID string) error {
	_, err := c.run(ctx, "send-keys", "-t", paneID, "-X", "cancel")
	return err
}

// SendText sends literal text to a pane (-l). Does NOT submit; send "Enter" via SendKeys.
func (c *Client) SendText(ctx context.Context, paneID, text string) error {
	_, err := c.run(ctx, "send-keys", "-t", paneID, "-l", "--", text)
	return err
}

// bracketedPaste wraps text as a terminal bracketed paste and normalizes line
// endings to bare CR. This is the only way injected newlines survive: outside a
// paste a raw LF is dropped and a raw CR submits the line. (Verified vs Claude Code.)
func bracketedPaste(text string) string {
	body := strings.NewReplacer("\r\n", "\r", "\n", "\r").Replace(text)
	return "\x1b[200~" + body + "\x1b[201~"
}

// PasteText injects text as a bracketed paste so embedded newlines survive (see
// bracketedPaste). Does NOT submit. Prefer for multi-line input; use SendText for
// single-line so interactive triggers (slash menus, @-mentions) still fire as typed.
func (c *Client) PasteText(ctx context.Context, paneID, text string) error {
	_, err := c.run(ctx, "send-keys", "-t", paneID, "-l", "--", bracketedPaste(text))
	return err
}

// PasteBuffer pastes text through a named tmux buffer as a bracketed paste when
// the app enabled bracketed paste (-p). Unlike PasteText, LFs are kept as-is,
// and the buffer is deleted after pasting (-d). Does NOT submit.
func (c *Client) PasteBuffer(ctx context.Context, paneID, text string) error {
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return err
	}
	name := "argus-paste-" + hex.EncodeToString(rnd[:])
	if _, err := c.run(ctx, "set-buffer", "-b", name, "--", text); err != nil {
		return err
	}
	_, err := c.run(ctx, "paste-buffer", "-p", "-r", "-d", "-b", name, "-t", paneID)
	return err
}

// SendKeys sends one or more key names (e.g. "Enter", "Escape", "C-c") to a pane.
func (c *Client) SendKeys(ctx context.Context, paneID string, keys ...string) error {
	sub := append([]string{"send-keys", "-t", paneID, "--"}, keys...)
	_, err := c.run(ctx, sub...)
	return err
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

// NewSession creates a detached session and returns the pane id of its first pane.
func (c *Client) NewSession(ctx context.Context, opts NewSessionOpts) (string, error) {
	out, err := c.run(ctx, newSessionArgs(opts)...)
	if err != nil {
		return "", err
	}
	paneID := strings.TrimSpace(out)
	c.waitStarted(ctx, paneID)
	return paneID, nil
}

// paneStartTimeout bounds waitStarted.
var paneStartTimeout = time.Second

// waitStarted waits until the pane at target runs its own process. tmux 3.6
// can reply to new-session and new-window before then, and meanwhile the pane
// reports the forked tmux process and the server's directory.
func (c *Client) waitStarted(ctx context.Context, target string) {
	deadline := time.Now().Add(paneStartTimeout)
	for time.Now().Before(deadline) {
		out, err := c.run(ctx, "display-message", "-p", "-t", target, "#{pane_dead} #{pane_current_command}")
		if err != nil || strings.TrimSpace(out) != "0 tmux" {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// newSessionArgs builds the `tmux new-session` argument list. Command/Args are
// appended as separate trailing args so tmux execs them directly (no shell),
// preserving spaces and newlines.
func newSessionArgs(opts NewSessionOpts) []string {
	w, h := opts.Width, opts.Height
	if w == 0 {
		w = 120
	}
	if h == 0 {
		h = 40
	}
	sub := []string{
		"new-session", "-d",
		"-s", opts.Name,
		"-x", strconv.Itoa(w),
		"-y", strconv.Itoa(h),
		"-P", "-F", "#{pane_id}",
	}
	if opts.Cwd != "" {
		sub = append(sub, "-c", opts.Cwd)
	}
	for _, e := range opts.Env {
		sub = append(sub, "-e", e)
	}
	if opts.Command != "" {
		sub = append(sub, opts.Command)
		sub = append(sub, opts.Args...)
	}
	return sub
}

// SetOption sets a tmux option on target (e.g. a session name):
// `set-option -t <target> <option> <value>`.
func (c *Client) SetOption(ctx context.Context, target, option, value string) error {
	_, err := c.run(ctx, "set-option", "-t", target, option, value)
	return err
}

func (c *Client) BindKey(ctx context.Context, table, key string, command ...string) error {
	_, err := c.run(ctx, append([]string{"bind-key", "-T", table, key}, command...)...)
	return err
}

// attachArgs builds the full argv (argv[0] included) for exec'ing into an
// attached tmux client on this Client's server. Split out for testability.
func (c *Client) attachArgs(bin, name string) []string {
	return append([]string{bin}, c.args("attach-session", "-t", name)...)
}

// Attach hands the current terminal to tmux by replacing this process with
// `tmux [-L socket] attach-session -t <name>` via syscall.Exec. tmux then owns
// the real TTY — correct resize and signal handling — and the process exits with
// tmux when the session ends. Does NOT return on success; use only from a CLI
// foreground command, never from the node.
func (c *Client) Attach(name string) error {
	bin, err := exec.LookPath(c.bin)
	if err != nil {
		return err
	}
	return syscall.Exec(bin, c.attachArgs(bin, name), os.Environ())
}

// KillPane kills a single pane. If it is the last pane in its session, the
// session ends too.
func (c *Client) KillPane(ctx context.Context, paneID string) error {
	_, err := c.run(ctx, "kill-pane", "-t", paneID)
	return err
}

// KillSession kills a session by name.
func (c *Client) KillSession(ctx context.Context, name string) error {
	_, err := c.run(ctx, "kill-session", "-t", name)
	return err
}

// NewGroupedSession creates a detached session sharing target's windows (a session group).
func (c *Client) NewGroupedSession(ctx context.Context, name, target string) error {
	_, err := c.run(ctx, "new-session", "-d", "-s", name, "-t", target)
	return err
}

func (c *Client) SelectWindow(ctx context.Context, target string) error {
	_, err := c.run(ctx, "select-window", "-t", target)
	return err
}

func (c *Client) SelectPane(ctx context.Context, paneID string) error {
	_, err := c.run(ctx, "select-pane", "-t", paneID)
	return err
}

// WindowInfo reports the state we must save/restore for a target window.
type WindowInfo struct {
	Panes      int
	Zoomed     bool
	Width      int
	Height     int
	ActivePane string
}

var windowInfoFormat = strings.Join([]string{
	"#{window_panes}",
	"#{window_zoomed_flag}",
	"#{window_width}",
	"#{window_height}",
	"#{pane_id}", // active pane (display-message defaults to the active pane of target)
}, fieldSep)

var paneLocationFormat = strings.Join([]string{
	"#{pane_id}",
	"#{session_id}",
	"#{window_index}",
	"#{session_name}",
}, fieldSep)

// PaneLocation returns the id ($N) of a session holding paneID and the pane's
// window index in that session. A grouped window is in several sessions; any of
// them names the same group. It prefers a session that skip rejects, and uses a
// skipped one only when no other session holds the pane.
func (c *Client) PaneLocation(ctx context.Context, paneID string, skip func(sessionName string) bool) (sessionID string, windowIndex int, err error) {
	out, err := c.run(ctx, "list-panes", "-a", "-F", paneLocationFormat)
	if err != nil {
		return "", 0, err
	}
	found := false
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		// Normalize tmux's vis-escaped separator before splitting (see parsePane).
		f := strings.SplitN(strings.ReplaceAll(line, `\037`, fieldSep), fieldSep, 4)
		if len(f) != 4 || f[0] != paneID || f[1] == "" {
			continue
		}
		if skip == nil || !skip(f[3]) {
			return f[1], atoi(f[2]), nil
		}
		if !found {
			sessionID, windowIndex, found = f[1], atoi(f[2]), true
		}
	}
	if !found {
		return "", 0, fmt.Errorf("tmux: no session holds pane %s", paneID)
	}
	return sessionID, windowIndex, nil
}

func (c *Client) WindowInfo(ctx context.Context, target string) (WindowInfo, error) {
	out, err := c.run(ctx, "display-message", "-p", "-t", target, windowInfoFormat)
	if err != nil {
		return WindowInfo{}, err
	}
	line := strings.ReplaceAll(strings.TrimRight(out, "\n"), `\037`, fieldSep)
	f := strings.Split(line, fieldSep)
	if len(f) != 5 {
		return WindowInfo{}, fmt.Errorf("tmux: unexpected window info (%d fields): %q", len(f), line)
	}
	info := WindowInfo{
		Panes:      atoi(f[0]),
		Zoomed:     f[1] == "1",
		Width:      atoi(f[2]),
		Height:     atoi(f[3]),
		ActivePane: f[4],
	}
	// A real window always has at least one pane. Panes==0 means tmux returned
	// all-empty fields, which happens when the target session/window no longer
	// exists (display-message exits 0 regardless).
	if info.Panes == 0 {
		return WindowInfo{}, fmt.Errorf("tmux: target not found: %q", target)
	}
	return info, nil
}

// SetPaneZoom makes the pane's window zoomed==zoom, toggling only when it differs
// (resize-pane -Z is a toggle; window_zoomed_flag is window-global).
func (c *Client) SetPaneZoom(ctx context.Context, target, paneID string, zoom bool) error {
	info, err := c.WindowInfo(ctx, target)
	if err != nil {
		return err
	}
	if info.Zoomed == zoom {
		return nil
	}
	_, err = c.run(ctx, "resize-pane", "-Z", "-t", paneID)
	return err
}

const fallbackTerm = "xterm-256color"

// AttachCommand builds the `tmux attach-session` command (with this client's -L
// socket) for running under a PTY. tmux turns each synchronized update (mode
// 2026) in the pane into a full pane redraw; declaring sync makes it bracket
// that redraw, so the reader can show it whole. Declaring hyperlinks makes
// tmux pass the pane's OSC 8 links; a tmux older than 3.4 ignores the name.
func (c *Client) AttachCommand(ctx context.Context, session string) *exec.Cmd {
	args := c.args("attach-session", "-t", session)
	if c.takesFeatures(ctx) {
		args = append([]string{"-T", "sync,hyperlinks"}, args...)
	}
	cmd := exec.CommandContext(ctx, c.bin, args...)
	cmd.Env = attachEnv(os.Environ())
	return cmd
}

func (c *Client) takesFeatures(ctx context.Context) bool {
	c.featuresOnce.Do(func() {
		v, err := c.Version(ctx)
		c.features = err == nil && versionTakesFeatures(v)
	})
	return c.features
}

// versionTakesFeatures reports whether a `tmux -V` version takes -T, added in
// tmux 3.2 (OpenBSD 6.9 for its base tmux). An older tmux refuses to start
// with it.
func versionTakesFeatures(v string) bool {
	v = strings.TrimPrefix(strings.TrimSpace(v), "tmux ")
	if v == "master" {
		return true
	}
	major, minor := 3, 2
	if rest, ok := strings.CutPrefix(v, "openbsd-"); ok {
		v, major, minor = rest, 6, 9
	}
	v = strings.TrimPrefix(v, "next-")
	maj, rest, ok := strings.Cut(v, ".")
	if !ok {
		return false
	}
	end := 0
	for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
		end++
	}
	x, err1 := strconv.Atoi(maj)
	y, err2 := strconv.Atoi(rest[:end])
	if err1 != nil || err2 != nil {
		return false
	}
	return x > major || x == major && y >= minor
}

// attachEnv sets TERM to xterm-256color whatever the node inherited. The PTY's
// reader is always an xterm-like emulator (the TUI's, the app's), and tmux
// sends features such as cursor styles only to xterm* clients. A node started
// as a daemon (systemd, container) inherits no TERM at all, and tmux then
// refuses to attach ("terminal does not support clear").
func attachEnv(env []string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if name, _, _ := strings.Cut(kv, "="); name != "TERM" {
			out = append(out, kv)
		}
	}
	return append(out, "TERM="+fallbackTerm)
}

// ListSessions returns every session name on the server, or nil and no error
// when no server is running.
func (c *Client) ListSessions(ctx context.Context) ([]string, error) {
	out, err := c.run(ctx, "list-sessions", "-F", "#{session_name}")
	if err != nil {
		if noServer(err) {
			return nil, nil
		}
		return nil, err
	}
	var names []string
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if line != "" {
			names = append(names, line)
		}
	}
	return names, nil
}

// Window is one tmux window and the process in its active pane.
type Window struct {
	ID             string // stable "@N" identifier
	Index          int
	Name           string
	AutoRename     bool // tmux names the window after its command
	CurrentPath    string
	CurrentCommand string
	WorkspaceID    string // set by SetWindowWorkspaceID
}

const workspaceIDOption = "@argus_workspace_id"

var windowFormat = strings.Join([]string{
	"#{window_id}",
	"#{window_index}",
	"#{window_name}",
	"#{automatic-rename}",
	panePathFormat,
	"#{pane_current_command}",
	"#{" + workspaceIDOption + "}",
}, fieldSep)

func duplicateSession(err error) bool {
	var te *Error
	return errors.As(err, &te) && strings.Contains(te.Stderr, "duplicate session")
}

func noSession(err error) bool {
	var te *Error
	return errors.As(err, &te) && strings.Contains(te.Stderr, "can't find session")
}

// ListWindows returns session's windows in index order, or nil and no error
// when the server or the session does not exist.
func (c *Client) ListWindows(ctx context.Context, session string) ([]Window, error) {
	out, err := c.run(ctx, "list-windows", "-t", "="+session, "-F", windowFormat)
	if err != nil {
		if noServer(err) || noSession(err) {
			return nil, nil
		}
		return nil, err
	}
	var ws []Window
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if line == "" {
			continue
		}
		w, err := parseWindow(line)
		if err != nil {
			return nil, err
		}
		ws = append(ws, w)
	}
	return ws, nil
}

func parseWindow(line string) (Window, error) {
	line = strings.ReplaceAll(line, `\037`, fieldSep)
	f := strings.Split(line, fieldSep)
	if len(f) != 7 {
		return Window{}, fmt.Errorf("tmux: unexpected window format (%d fields): %q", len(f), line)
	}
	return Window{
		ID:             f[0],
		Index:          atoi(f[1]),
		Name:           f[2],
		AutoRename:     f[3] == "1",
		CurrentPath:    f[4],
		CurrentCommand: f[5],
		WorkspaceID:    f[6],
	}, nil
}

func (c *Client) SetWindowWorkspaceID(ctx context.Context, window, id string) error {
	_, err := c.run(ctx, "set-option", "-w", "-t", window, workspaceIDOption, id)
	return err
}

// NewWindow adds a window that runs the default shell in cwd to session,
// creating the session when it does not exist, and returns the window id.
func (c *Client) NewWindow(ctx context.Context, session, cwd string) (string, error) {
	newWindow := func() (string, error) {
		return c.run(ctx, "new-window", "-t", "="+session+":", "-c", cwd, "-P", "-F", "#{window_id}")
	}
	out, err := newWindow()
	if err != nil && (noServer(err) || noSession(err)) {
		out, err = c.run(ctx, "new-session", "-d", "-s", session, "-x", "120", "-y", "40", "-c", cwd, "-P", "-F", "#{window_id}")
		// A concurrent caller created the session first; add a window to it.
		if duplicateSession(err) {
			out, err = newWindow()
		}
	}
	if err != nil {
		return "", err
	}
	windowID := strings.TrimSpace(out)
	c.waitStarted(ctx, windowID)
	return windowID, nil
}

// NewEmptySession creates a detached session and returns its first window id,
// for a caller that replaces that window.
func (c *Client) NewEmptySession(ctx context.Context, name string) (string, error) {
	out, err := c.run(ctx, "new-session", "-d", "-s", name, "-P", "-F", "#{window_id}")
	return strings.TrimSpace(out), err
}

// LinkWindow links window into session at the session's next free index.
func (c *Client) LinkWindow(ctx context.Context, window, session string) error {
	_, err := c.run(ctx, "link-window", "-s", window, "-t", "="+session+":")
	return err
}

func (c *Client) KillWindow(ctx context.Context, window string) error {
	_, err := c.run(ctx, "kill-window", "-t", window)
	return err
}

// RenameWindow names window; tmux then stops renaming it after its command.
// The name is stored literally: tmux would otherwise expand formats in it.
func (c *Client) RenameWindow(ctx context.Context, window, name string) error {
	_, err := c.run(ctx, "rename-window", "-t", window, "--", strings.ReplaceAll(name, "#", "##"))
	return err
}

func (c *Client) PaneWindowID(ctx context.Context, paneID string) (string, error) {
	out, err := c.run(ctx, "display-message", "-p", "-t", paneID, "#{window_id}")
	return strings.TrimSpace(out), err
}

// KillServer terminates the entire tmux server for this client's socket. Used
// mainly to tear down argus's private socket (and in tests).
func (c *Client) KillServer(ctx context.Context) error {
	_, err := c.run(ctx, "kill-server")
	if err != nil && noServer(err) {
		return nil
	}
	return err
}

// LastClientActivity returns the latest key activity of the clients attached to
// the session that holds paneID. It is the zero time when no client is attached
// or no server runs.
func (c *Client) LastClientActivity(ctx context.Context, paneID string) (time.Time, error) {
	out, err := c.run(ctx, "list-clients", "-t", paneID, "-F", "#{client_activity}")
	if err != nil {
		if noServer(err) {
			return time.Time{}, nil
		}
		return time.Time{}, err
	}
	var last time.Time
	for _, f := range strings.Fields(out) {
		sec, err := strconv.ParseInt(f, 10, 64)
		if err != nil {
			continue
		}
		if t := time.Unix(sec, 0); t.After(last) {
			last = t
		}
	}
	return last, nil
}
