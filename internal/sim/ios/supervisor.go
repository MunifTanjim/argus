package ios

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os/exec"
	"regexp"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/backoff"
)

const (
	readyTimeout   = 60 * time.Second
	killGrace      = 5 * time.Second
	minBackoff     = time.Second
	maxBackoff     = 30 * time.Second
	healthyUptime  = 60 * time.Second
	maxLineLen     = 64 << 10
	probeTimeout   = time.Second
	probeInterval  = 100 * time.Millisecond
	watchInterval  = time.Second
	watchMaxMisses = 2
	stateTimeout   = 10 * time.Second
)

var udidPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

var errSupervisorClosed = errors.New("sim: supervisor closed")

// Supervisor finds or starts one loopback serve-sim server per simulator
// device. It restarts servers it started when they crash while their device
// is on, and never stops a server it did not start.
type Supervisor struct {
	command  []string
	stateDir string
	log      *slog.Logger

	// Timing; tests shorten these.
	grace      time.Duration
	backoffMin time.Duration
	backoffMax time.Duration
	healthy    time.Duration

	// deviceState reads the state of a device. When set, an owned server that
	// exits is restarted only while its device is on: serve-sim boots a
	// device that is off, which would undo a shutdown by the user. Set it
	// before the first Ensure.
	deviceState func(ctx context.Context, udid string) (api.ScreenState, error)

	mu      sync.Mutex
	closed  bool
	entries map[string]*entry
}

// generation is one run of an owned serve-sim process.
type generation struct {
	port   int
	ready  chan struct{} // closed once /config answers 200
	exited chan struct{} // closed once the process is gone
	pid    int
	err    error // why it failed; set before exited closes
}

// origin is the loopback origin of the generation's server.
func (g *generation) origin() string {
	return "http://127.0.0.1:" + strconv.Itoa(g.port)
}

type entry struct {
	udid  string
	owned bool

	stop     chan struct{}
	stopOnce sync.Once
	done     chan struct{} // closed when the goroutine has finished

	// Guarded by Supervisor.mu.
	cur     *generation
	changed chan struct{} // closed and replaced whenever cur changes
	err     error         // final error of an owned entry

	// Reused entries: the origin and a channel closed when it stops answering.
	origin string
	gone   chan struct{}
}

// NewSupervisor returns a supervisor that starts command with serve-sim's
// arguments appended, and looks for servers started by others in stateDir.
func NewSupervisor(command []string, stateDir string, log *slog.Logger) *Supervisor {
	if log == nil {
		log = slog.Default()
	}
	return &Supervisor{
		command: command, stateDir: stateDir, log: log, entries: map[string]*entry{},
		grace: killGrace, backoffMin: minBackoff, backoffMax: maxBackoff, healthy: healthyUptime,
	}
}

// liveEntryLocked returns the entry of udid, dropping a reused one whose
// server stopped answering. s.mu is held.
func (s *Supervisor) liveEntryLocked(udid string) *entry {
	e := s.entries[udid]
	if e != nil && !e.owned && isClosed(e.gone) {
		delete(s.entries, udid)
		return nil
	}
	return e
}

// Ensure returns a ready endpoint for udid, reusing a running server or
// starting one. While an owned server is restarting it waits for the restart.
//
// When Ensure fails, including on context cancellation, a server it started
// may still be running: the caller must call Stop(udid) to release it.
//
// A first start that exits before it is ready is retried once, so Ensure can
// take about twice the 60 s ready timeout before it returns an error. Callers
// should pass a context with a deadline.
func (s *Supervisor) Ensure(ctx context.Context, udid string) (Endpoint, error) {
	if !udidPattern.MatchString(udid) {
		return Endpoint{}, fmt.Errorf("sim: invalid udid %q", udid)
	}
	if len(s.command) == 0 {
		return Endpoint{}, errors.New("sim: no serve-sim command configured")
	}
	for {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return Endpoint{}, errSupervisorClosed
		}
		e := s.liveEntryLocked(udid)
		if e == nil {
			s.mu.Unlock()
			origin, reuse := s.findRunning(udid)
			s.mu.Lock()
			if s.closed {
				s.mu.Unlock()
				return Endpoint{}, errSupervisorClosed
			}
			if e = s.liveEntryLocked(udid); e == nil {
				var err error
				if e, err = s.startLocked(udid, origin, reuse); err != nil {
					s.mu.Unlock()
					return Endpoint{}, err
				}
			}
		}
		if !e.owned {
			origin := e.origin
			s.mu.Unlock()
			return Endpoint{Origin: origin}, nil
		}
		g, changed := e.cur, e.changed
		s.mu.Unlock()

		select {
		case <-g.ready:
			select {
			case <-g.exited:
			default:
				return Endpoint{Origin: g.origin()}, nil
			}
		case <-g.exited:
		case <-ctx.Done():
			return Endpoint{}, ctx.Err()
		}
		// The generation ended: wait for its replacement, or for the entry to
		// give up.
		select {
		case <-changed:
		case <-e.done:
			s.mu.Lock()
			err := e.err
			if s.closed {
				err = errSupervisorClosed
			}
			s.mu.Unlock()
			if err == nil {
				err = errors.New("serve-sim stopped")
			}
			return Endpoint{}, err
		case <-ctx.Done():
			return Endpoint{}, ctx.Err()
		}
	}
}

// Endpoint returns the endpoint of the running, ready server of udid, owned or
// reused. It never starts a server; ok is false when none runs.
func (s *Supervisor) Endpoint(udid string) (ep Endpoint, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return Endpoint{}, false
	}
	e := s.liveEntryLocked(udid)
	switch {
	case e == nil:
		return Endpoint{}, false
	case !e.owned:
		return Endpoint{Origin: e.origin}, true
	case isClosed(e.cur.ready) && !isClosed(e.cur.exited):
		return Endpoint{Origin: e.cur.origin()}, true
	}
	return Endpoint{}, false
}

// findRunning returns the origin of a server started by someone else that
// answers for udid. It does not hold s.mu.
func (s *Supervisor) findRunning(udid string) (string, bool) {
	st, ok, err := ReadState(s.stateDir, udid)
	if err != nil {
		s.log.Warn("read serve-sim state", "udid", udid, "err", err)
		return "", false
	}
	if !ok || st.Port <= 0 {
		return "", false
	}
	origin := "http://127.0.0.1:" + strconv.Itoa(st.Port)
	return origin, probe(origin, udid)
}

// startLocked records a reused server or starts a new owned one. s.mu is held.
func (s *Supervisor) startLocked(udid, origin string, reuse bool) (*entry, error) {
	if reuse {
		e := &entry{udid: udid, origin: origin, stop: make(chan struct{}), done: make(chan struct{}), gone: make(chan struct{})}
		s.entries[udid] = e
		go s.watch(e)
		return e, nil
	}
	e := &entry{udid: udid, owned: true, stop: make(chan struct{}), done: make(chan struct{}), changed: make(chan struct{})}
	if err := s.nextGenLocked(e, 0); err != nil {
		return nil, err
	}
	s.entries[udid] = e
	go s.run(e)
	return e, nil
}

// nextGenLocked installs a new generation. It uses prefer as the port when it
// is free, else a new free port. s.mu is held.
func (s *Supervisor) nextGenLocked(e *entry, prefer int) error {
	port := 0
	if prefer > 0 && portFree(prefer) {
		port = prefer
	} else {
		var err error
		if port, err = freePort(); err != nil {
			return err
		}
	}
	e.cur = &generation{
		port:   port,
		ready:  make(chan struct{}),
		exited: make(chan struct{}),
	}
	close(e.changed)
	e.changed = make(chan struct{})
	return nil
}

func portFree(port int) bool {
	l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return false
	}
	l.Close()
	return true
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

var probeClient = &http.Client{Timeout: probeTimeout}

func probe(origin, udid string) bool {
	resp, err := probeClient.Get(origin + "/helper/" + udid + "/config")
	if err != nil {
		return false
	}
	// Drain the body so the connection can be reused.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// watch closes e.gone when a reused server stops answering or is forgotten.
func (s *Supervisor) watch(e *entry) {
	defer close(e.done)
	defer close(e.gone)
	tick := time.NewTicker(watchInterval)
	defer tick.Stop()
	misses := 0
	for {
		select {
		case <-e.stop:
			return
		case <-tick.C:
		}
		if probe(e.origin, e.udid) {
			misses = 0
			continue
		}
		if misses++; misses >= watchMaxMisses {
			s.log.Debug("serve-sim server stopped answering", "udid", e.udid)
			return
		}
	}
}

// restartWait returns how long to wait before restarting a process that ran
// for uptime. A process that ran for the healthy uptime restarts the backoff.
func (s *Supervisor) restartWait(b *backoff.Backoff, uptime time.Duration) time.Duration {
	if uptime >= s.healthy {
		b.Restart()
	}
	return b.Next()
}

// setEntryErr records the final error of an owned entry.
func (s *Supervisor) setEntryErr(e *entry, err error) {
	s.mu.Lock()
	e.err = err
	s.mu.Unlock()
}

// run starts the owned process and restarts it when it exits unasked while
// its device is on. When the device is not on, the entry ends as on Stop.
func (s *Supervisor) run(e *entry) {
	wait := backoff.New(s.backoffMin, s.backoffMax)
	first, retried := true, false
	defer func() {
		s.mu.Lock()
		if s.entries[e.udid] == e {
			delete(s.entries, e.udid)
		}
		s.mu.Unlock()
		close(e.done)
	}()
	for {
		s.mu.Lock()
		g := e.cur
		s.mu.Unlock()

		start := time.Now()
		s.runOnce(e, g)
		close(g.exited)
		if isClosed(e.stop) {
			return
		}
		if first && !isClosed(g.ready) {
			if retried {
				s.setEntryErr(e, g.err)
				return
			}
			if why := s.notRestartable(e); why != nil {
				s.setEntryErr(e, fmt.Errorf("%w: %w", why, g.err))
				return
			}
			// The port may have been taken between picking and binding.
			retried = true
			s.log.Debug("serve-sim failed to start; retrying on a new port", "udid", e.udid, "err", g.err)
			s.mu.Lock()
			err := s.nextGenLocked(e, 0)
			s.mu.Unlock()
			if err != nil {
				s.setEntryErr(e, err)
				return
			}
			continue
		}
		first = false
		if why := s.notRestartable(e); why != nil {
			s.setEntryErr(e, fmt.Errorf("%w: %w", why, g.err))
			return
		}
		d := s.restartWait(wait, time.Since(start))
		s.log.Debug("serve-sim exited; restarting", "udid", e.udid, "in", d, "err", g.err)
		t := time.NewTimer(d)
		select {
		case <-e.stop:
			t.Stop()
			return
		case <-t.C:
		}
		// The device may have gone off during the wait.
		if why := s.notRestartable(e); why != nil {
			s.setEntryErr(e, fmt.Errorf("%w: %w", why, g.err))
			return
		}
		s.mu.Lock()
		err := s.nextGenLocked(e, g.port)
		s.mu.Unlock()
		if err != nil {
			s.setEntryErr(e, err)
			return
		}
	}
}

// notRestartable returns why e's server must not start again, or nil: its
// device is not on, or its state is unknown. serve-sim boots a device that is
// off. It is nil when no state check is set. A Stop cancels the check.
func (s *Supervisor) notRestartable(e *entry) error {
	if s.deviceState == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), stateTimeout)
	defer cancel()
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		select {
		case <-e.stop:
			cancel()
		case <-stop:
		}
	}()
	st, err := s.deviceState(ctx, e.udid)
	switch {
	case err != nil:
		s.log.Debug("serve-sim exited; device state unknown, not restarting", "udid", e.udid, "err", err)
		return fmt.Errorf("sim: state of %s unknown (%v); serve-sim not restarted", e.udid, err)
	case st != api.ScreenStateOn:
		s.log.Debug("serve-sim exited; device not on, not restarting", "udid", e.udid, "state", st)
		return fmt.Errorf("sim: %s is %s; serve-sim not restarted", e.udid, st)
	}
	return nil
}

func isClosed(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

// runOnce runs one process to completion. It sets g.pid and g.err before
// returning and closes g.ready when the server answers.
func (s *Supervisor) runOnce(e *entry, g *generation) {
	if isClosed(e.stop) {
		return
	}
	port := strconv.Itoa(g.port)
	args := append(append([]string(nil), s.command[1:]...), e.udid, "--host", "127.0.0.1", "--port", port, "--no-preview")
	cmd := exec.Command(s.command[0], args...)
	out := &lineLogger{log: s.log, udid: e.udid}
	cmd.Stdout, cmd.Stderr = out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		s.setGenErr(g, fmt.Errorf("start serve-sim: %w", err))
		return
	}
	s.mu.Lock()
	g.pid = cmd.Process.Pid
	s.mu.Unlock()
	pgid := cmd.Process.Pid

	waitCh := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		out.flush()
		waitCh <- err
	}()
	terminate := func() {
		_ = syscall.Kill(-pgid, syscall.SIGTERM)
		select {
		case <-waitCh:
		case <-time.After(s.grace):
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			<-waitCh
		}
	}
	// Reap stragglers (npx leaves node behind when killed by signal).
	defer func() { _ = syscall.Kill(-pgid, syscall.SIGKILL) }()

	deadline := time.NewTimer(readyTimeout)
	defer deadline.Stop()
	tick := time.NewTicker(probeInterval)
	defer tick.Stop()
wait:
	for {
		select {
		case err := <-waitCh:
			s.setGenErr(g, fmt.Errorf("serve-sim exited before ready: %v", err))
			return
		case <-e.stop:
			terminate()
			return
		case <-deadline.C:
			s.setGenErr(g, errors.New("serve-sim not ready in time"))
			terminate()
			return
		case <-tick.C:
			if probe(g.origin(), e.udid) {
				close(g.ready)
				break wait
			}
		}
	}
	select {
	case err := <-waitCh:
		s.setGenErr(g, fmt.Errorf("serve-sim exited: %v", err))
	case <-e.stop:
		terminate()
	}
}

func (s *Supervisor) setGenErr(g *generation, err error) {
	s.mu.Lock()
	g.err = err
	s.mu.Unlock()
}

// Stop stops a process the supervisor started. A reused server is left
// running; the supervisor only forgets it.
func (s *Supervisor) Stop(udid string) {
	s.mu.Lock()
	e := s.entries[udid]
	s.mu.Unlock()
	if e == nil {
		return
	}
	e.stopOnce.Do(func() { close(e.stop) })
	<-e.done
	s.mu.Lock()
	if s.entries[udid] == e {
		delete(s.entries, udid)
	}
	s.mu.Unlock()
}

// Close stops every process the supervisor started and forgets reused
// servers. Ensure fails afterwards.
func (s *Supervisor) Close() {
	s.mu.Lock()
	s.closed = true
	es := make([]*entry, 0, len(s.entries))
	for _, e := range s.entries {
		es = append(es, e)
	}
	s.mu.Unlock()
	for _, e := range es {
		e.stopOnce.Do(func() { close(e.stop) })
	}
	for _, e := range es {
		<-e.done
	}
}

// pidForTest returns the pid of the current owned process of udid, or 0.
func (s *Supervisor) pidForTest(udid string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.entries[udid]; e != nil && e.owned {
		return e.cur.pid
	}
	return 0
}

// lineLogger writes each line of child output to the log at debug level.
type lineLogger struct {
	log  *slog.Logger
	udid string
	mu   sync.Mutex
	buf  []byte
}

func (l *lineLogger) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf = append(l.buf, p...)
	for {
		i := bytes.IndexByte(l.buf, '\n')
		if i < 0 {
			break
		}
		l.log.Debug("serve-sim", "udid", l.udid, "line", string(bytes.TrimRight(l.buf[:i], "\r")))
		l.buf = l.buf[i+1:]
	}
	if len(l.buf) > maxLineLen {
		l.log.Debug("serve-sim", "udid", l.udid, "note", "line too long; truncated", "line", string(l.buf[:256]))
		l.buf = nil
	}
	return len(p), nil
}

// flush logs a final line that has no trailing newline.
func (l *lineLogger) flush() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.buf) > 0 {
		l.log.Debug("serve-sim", "udid", l.udid, "line", string(bytes.TrimRight(l.buf, "\r")))
		l.buf = nil
	}
}
