// Package sshconn provides a net.Conn that tunnels through a managed `ssh -W` child
// process. The node uses it to reach a loopback-bound gateway over SSH without
// exposing it publicly: ssh carries the bytes (with its encryption + auth) and its
// stdio is adapted to a net.Conn the WebSocket uplink dials over.
package sshconn

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// command builds the ssh invocation forwarding stdio to remoteHostPort. A package var
// so tests can substitute a fake binary. BatchMode=yes makes a headless node fail
// fast (relying on keys/agent) instead of blocking on a password prompt.
var command = func(sshDest, remoteHostPort, sshPort string) *exec.Cmd {
	args := []string{"-W", remoteHostPort, "-o", "BatchMode=yes"}
	if sshPort != "" {
		args = append(args, "-p", sshPort)
	}
	args = append(args, sshDest)
	return exec.Command("ssh", args...)
}

// Dial spawns `ssh -W <remoteHostPort> <sshDest>` and returns its stdio as a net.Conn.
// Callers wrap this in an http.Transport.DialContext closure (ssh decides where the
// bytes go, so the dialed address is dropped). The process is detached from any request
// context and lives until the conn is closed, so the long-lived uplink outlives the
// handshake request context. ssh's stderr is logged so auth/host-key failures surface.
// A read that fails before any byte arrived carries what ssh reported (see
// Explain), so the error of whatever dials over the conn says why ssh failed.
func Dial(sshDest, remoteHostPort, sshPort string, log *slog.Logger) (net.Conn, error) {
	conn, err := startConn(command(sshDest, remoteHostPort, sshPort), log)
	if err != nil {
		return nil, err
	}
	c := conn.(*execConn)
	c.explainDest = sshDest
	return c, nil
}

// sshCommand builds the ssh invocation for DialCommand from its argument list. A
// package var so tests can capture the argv and substitute a fake process.
var sshCommand = func(args []string) *exec.Cmd { return exec.Command("ssh", args...) }

// DialCommand runs remoteCmd on dest over ssh and returns its stdio as a net.Conn. The
// ssh options are passed explicitly so a user's ssh_config cannot loosen them: no
// prompts, strict host keys, no agent, X11 or other forwarding, no shared control
// connection, a dead link detected within about 30s, no tty. "--" precedes dest so
// it can never be parsed as an option; ParseSSHTarget also rejects dash-led values.
func DialCommand(dest, port string, remoteCmd []string, log *slog.Logger) (net.Conn, error) {
	args := []string{
		"-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=yes",
		"-o", "ForwardAgent=no",
		"-o", "ClearAllForwardings=yes",
		"-o", "ForwardX11=no",
		"-o", "ControlMaster=no",
		"-o", "ControlPath=none",
		"-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=2",
		"-T",
	}
	if port != "" {
		args = append(args, "-p", port)
	}
	args = append(args, "--", dest)
	args = append(args, remoteCmd...)
	return startConn(sshCommand(args), log)
}

// ParseSSHTarget parses ssh://[user@]host[:port] into an ssh destination and port. It
// rejects a path, query, or fragment, and a user or host starting with "-" (which ssh
// would read as an option).
func ParseSSHTarget(raw string) (dest, port string, err error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", fmt.Errorf("parse ssh url: %w", err)
	}
	if u.Scheme != "ssh" {
		return "", "", fmt.Errorf("not an ssh url: %s", raw)
	}
	host := u.Hostname()
	if host == "" {
		return "", "", fmt.Errorf("ssh url needs a host: %s", raw)
	}
	if (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return "", "", fmt.Errorf("ssh url takes no path or query: %s", raw)
	}
	dest = host
	if u.User != nil {
		if name := u.User.Username(); name != "" {
			if strings.HasPrefix(name, "-") {
				return "", "", fmt.Errorf("ssh url user must not start with '-': %s", raw)
			}
			dest = name + "@" + host
		}
	}
	if strings.HasPrefix(host, "-") {
		return "", "", fmt.Errorf("ssh url host must not start with '-': %s", raw)
	}
	return dest, u.Port(), nil
}

func startConn(cmd *exec.Cmd, log *slog.Logger) (net.Conn, error) {
	// ssh writes straight into an OS pipe that reads come from, and reads
	// from one that writes go to: no copy goroutine between them.
	pr, pw, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("ssh stdout: %w", err)
	}
	cmd.Stdout = pw
	tail := newStderrTail(strings.Join(cmd.Args, "\x00"), log)
	cmd.Stderr = tail
	// A descendant of ssh (a ProxyCommand) may keep the pipes open after ssh
	// is killed; WaitDelay makes Wait close them instead of blocking.
	cmd.WaitDelay = waitDelay
	// stdin is this conn's too, so Wait does not close it under a writer.
	sr, stdin, err := os.Pipe()
	if err != nil {
		pr.Close()
		pw.Close()
		return nil, fmt.Errorf("ssh stdin: %w", err)
	}
	cmd.Stdin = sr
	if err := cmd.Start(); err != nil {
		for _, f := range []*os.File{pr, pw, sr, stdin} {
			f.Close()
		}
		return nil, fmt.Errorf("start ssh: %w", err)
	}
	// ssh holds its own copies.
	pw.Close()
	sr.Close()
	c := &execConn{r: pr, w: stdin, cmd: cmd, tail: tail, exited: make(chan struct{}), readEnd: make(chan struct{})}
	go func() {
		c.waitErr = cmd.Wait()
		tail.flush()
		close(c.exited)
		// A descendant may still hold ssh's stdout: reads end, as at EOF,
		// WaitDelay after ssh is reaped.
		select {
		case <-c.readEnd:
		case <-time.After(cmd.WaitDelay):
			c.drained.Store(true)
			_ = pr.Close()
		}
	}()
	return c, nil
}

// waitDelay is how long Wait lets the pipes drain after ssh exits. A var for
// tests.
var waitDelay = 3 * time.Second

// stderrTailSize is how much of ssh's stderr is kept for error messages.
const stderrTailSize = 4 << 10

// lastLines holds, per ssh command line, the stderr lines its last finished
// run wrote, so a retry that fails the same way does not warn again.
var lastLines sync.Map // string -> map[string]bool

// stderrTail logs ssh's stderr by line and keeps its last stderrTailSize
// bytes. A line goes at Warn (ssh writes diagnostics there) unless the same
// command's previous run wrote it too; then at Debug.
type stderrTail struct {
	log  *slog.Logger
	key  string
	prev map[string]bool

	mu   sync.Mutex
	buf  []byte
	line []byte
	cur  map[string]bool
}

func newStderrTail(key string, log *slog.Logger) *stderrTail {
	t := &stderrTail{log: log, key: key, cur: map[string]bool{}}
	if v, ok := lastLines.Load(key); ok {
		t.prev = v.(map[string]bool)
	}
	return t
}

// logLine logs one stderr line. The caller holds mu.
func (t *stderrTail) logLine(line string) {
	if t.cur == nil {
		t.cur = map[string]bool{}
	}
	t.cur[line] = true
	if t.prev[line] {
		t.log.Debug("ssh", "line", line)
		return
	}
	t.log.Warn("ssh", "line", line)
}

func (t *stderrTail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > stderrTailSize {
		t.buf = append([]byte(nil), t.buf[len(t.buf)-stderrTailSize:]...)
	}
	if t.log == nil {
		return len(p), nil
	}
	t.line = append(t.line, p...)
	for {
		i := bytes.IndexByte(t.line, '\n')
		if i < 0 {
			break
		}
		t.logLine(strings.TrimRight(string(t.line[:i]), "\r"))
		t.line = t.line[i+1:]
	}
	if len(t.line) > stderrTailSize {
		t.logLine(string(t.line))
		t.line = nil
	}
	return len(p), nil
}

// flush logs a final line that had no newline and records this run's lines
// for the command's next run.
func (t *stderrTail) flush() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.log == nil {
		return
	}
	if len(t.line) > 0 {
		t.logLine(strings.TrimRight(string(t.line), "\r"))
	}
	t.line = nil
	if t.key != "" {
		lastLines.Store(t.key, t.cur)
	}
}

func (t *stderrTail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.buf))
}

// Explain returns err with what ssh reported on conn. It waits briefly for
// ssh to exit, since a link that closes has usually just failed. Once ssh has
// exited, its exit status and the tail of its stderr replace err's text,
// which then only says the link closed. While ssh runs, err keeps its text
// and the tail follows it. conn that is not an ssh conn gives err unchanged.
func Explain(conn net.Conn, dest string, err error) error {
	c, ok := conn.(*execConn)
	if !ok || err == nil {
		return err
	}
	select {
	case <-c.exited:
		parts := []string{"exited"}
		if c.waitErr != nil {
			parts[0] = c.waitErr.Error()
		}
		if s := c.tail.String(); s != "" {
			parts = append(parts, s)
		}
		return &explained{msg: fmt.Sprintf("ssh to %s: %s", dest, strings.Join(parts, ": ")), err: err}
	case <-time.After(explainWait):
	}
	if s := c.tail.String(); s != "" {
		return &explained{msg: fmt.Sprintf("ssh to %s: %v (ssh: %s)", dest, err, s), err: err}
	}
	return fmt.Errorf("ssh to %s: %w", dest, err)
}

// explainWait is how long Explain waits for ssh to exit. A var for tests.
var explainWait = 2 * time.Second

type explained struct {
	msg string
	err error
}

func (e *explained) Error() string { return e.msg }
func (e *explained) Unwrap() error { return e.err }

// execConn adapts a child process's stdio (and lifecycle) to net.Conn. Deadlines are
// no-ops: stdio pipes do not support them, and the WebSocket layer takes over the conn
// after the handshake. Close terminates the process.
type execConn struct {
	r         *os.File
	w         io.WriteCloser
	cmd       *exec.Cmd
	tail      *stderrTail
	exited    chan struct{} // closed once the process is reaped
	waitErr   error         // set before exited closes
	closeOnce sync.Once
	// explainDest, when set, is the ssh destination a read or write error
	// before the first byte read is explained with.
	explainDest string
	gotData     atomic.Bool
	// readEnd is closed once a read failed. drained is set when the read
	// pipe was closed after ssh exited, closed when Close closed it.
	readEnd     chan struct{}
	readEndOnce sync.Once
	drained     atomic.Bool
	closed      atomic.Bool
}

func (c *execConn) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	if n > 0 {
		c.gotData.Store(true)
	}
	if err != nil {
		c.readEndOnce.Do(func() { close(c.readEnd) })
		if errors.Is(err, os.ErrClosed) {
			// As the pipe ssh's output used to arrive on reported it.
			err = io.EOF
			if c.closed.Load() && !c.drained.Load() {
				err = io.ErrClosedPipe
			}
		}
	}
	if err != nil && c.explainDest != "" && !c.gotData.Load() {
		err = Explain(c, c.explainDest, err)
	}
	return n, err
}

// Write explains a failure before the first byte read like Read does: ssh
// may have exited before the far end's first byte, as when it refused the
// connection.
func (c *execConn) Write(b []byte) (int, error) {
	n, err := c.w.Write(b)
	if err != nil && c.explainDest != "" && !c.gotData.Load() {
		err = Explain(c, c.explainDest, err)
	}
	return n, err
}

func (c *execConn) Close() error {
	c.closeOnce.Do(func() {
		c.closed.Store(true)
		_ = c.w.Close()
		_ = c.r.Close()
		if c.cmd.Process != nil {
			_ = c.cmd.Process.Kill()
		}
		<-c.exited
	})
	return c.waitErr
}

func (c *execConn) LocalAddr() net.Addr             { return stubAddr{} }
func (c *execConn) RemoteAddr() net.Addr            { return stubAddr{} }
func (c *execConn) SetDeadline(time.Time) error     { return nil }
func (c *execConn) SetReadDeadline(time.Time) error { return nil }
func (c *execConn) SetWriteDeadline(time.Time) error {
	return nil
}

type stubAddr struct{}

func (stubAddr) Network() string { return "ssh" }
func (stubAddr) String() string  { return "ssh" }
