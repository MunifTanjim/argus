package node

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/mux"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/tmux"
)

const termOutputChunk = 32 * 1024

const (
	defaultCols = 80
	defaultRows = 24
	// Upper bounds so a bogus size can't silently wrap when narrowed to uint16
	// for the PTY winsize. Far above any real terminal.
	maxTermCols = 1000
	maxTermRows = 1000
)

// clampSize applies defaults for non-positive dims and caps the upper bound.
func clampSize(cols, rows int) (int, int) {
	switch {
	case cols <= 0:
		cols = defaultCols
	case cols > maxTermCols:
		cols = maxTermCols
	}
	switch {
	case rows <= 0:
		rows = defaultRows
	case rows > maxTermRows:
		rows = maxTermRows
	}
	return cols, rows
}

// term is one live PTY attach.
type term struct {
	pty    *os.File
	mirror *mirrorState
	client *tmux.Client
	cancel context.CancelFunc

	// Identity needed to boot this attach from anywhere (single-viewer eviction).
	sessionID string // viewer key: a session id, or termKeyPrefix + a terminal id
	termID    string
	notifier  api.Notifier // the connection to notify on eviction
	ct        *connTerms   // the per-connection registry this term lives in

	// teardownOnce guards teardownTerm: eviction, client close, pump exit, and
	// connection drop can all reach the same term, but it must be torn down once.
	teardownOnce sync.Once

	endOnce sync.Once
	ended   chan struct{} // closed when teardown starts; see endedCh
}

// endedCh returns a channel closed once tm's teardown starts.
func (tm *term) endedCh() chan struct{} {
	tm.endOnce.Do(func() { tm.ended = make(chan struct{}) })
	return tm.ended
}

// connTerms holds one connection's live terminals, keyed by term_id.
type connTerms struct {
	mu sync.Mutex
	m  map[string]*term
}

func newConnTerms() *connTerms { return &connTerms{m: map[string]*term{}} }

// termsFor returns (creating if needed) the per-connection terminal registry for
// n, wiring first-time creation to drop all terminals when the connection ends.
func (d *Node) termsFor(ctx context.Context, n api.Notifier) *connTerms {
	d.termsMu.Lock()
	ct, ok := d.terms[n]
	if !ok {
		ct = newConnTerms()
		d.terms[n] = ct
	}
	d.termsMu.Unlock()
	if !ok {
		done := connContext(ctx, n).Done()
		go func() { <-done; d.dropConnTerms(n) }()
	}
	return ct
}

// connTermsFor returns the existing terminal registry for the calling
// connection, or ok=false if there is none.
func (d *Node) connTermsFor(ctx context.Context) (*connTerms, bool) {
	n, ok := api.NotifierFrom(ctx)
	if !ok {
		return nil, false
	}
	d.termsMu.Lock()
	ct := d.terms[n]
	d.termsMu.Unlock()
	return ct, ct != nil
}

// dropConnTerms removes n's terminal registry and tears down all live terminals.
func (d *Node) dropConnTerms(n api.Notifier) {
	d.termsMu.Lock()
	ct := d.terms[n]
	delete(d.terms, n)
	d.termsMu.Unlock()
	if ct == nil {
		return
	}
	ct.mu.Lock()
	snapshot := ct.m
	ct.m = map[string]*term{}
	ct.mu.Unlock()
	for _, tm := range snapshot {
		d.teardownTerm(tm)
	}
}

// dropAllTerms tears down the terminals of every connection, so no attach
// process outlives a shutdown or an exec in place.
func (d *Node) dropAllTerms() {
	d.termsMu.Lock()
	conns := make([]api.Notifier, 0, len(d.terms))
	for n := range d.terms {
		conns = append(conns, n)
	}
	d.termsMu.Unlock()
	for _, n := range conns {
		d.dropConnTerms(n)
	}
}

// teardownTerm cancels the attach context, closes the PTY, and restores the
// mirror. Callers must not hold ct.mu: restoreMirror does blocking tmux round-trips.
func (d *Node) teardownTerm(tm *term) {
	tm.teardownOnce.Do(func() {
		close(tm.endedCh())
		d.forgetSessionTerm(tm)
		forgetTermInput(tm)
		tm.cancel()
		_ = tm.pty.Close()
		d.restoreMirrorFn(tm.client, tm.mirror)
		if strings.HasPrefix(tm.sessionID, termKeyPrefix) {
			d.notifyTerminalsChanged()
		}
	})
}

// forgetTermInput drops the input order of tm's term_id from its link
// session, unless a new terminal took the term_id over.
func forgetTermInput(tm *term) {
	ls, ok := tm.notifier.(*linkSession)
	if !ok || tm.ct == nil {
		return
	}
	tm.ct.mu.Lock()
	_, reused := tm.ct.m[tm.termID]
	tm.ct.mu.Unlock()
	if !reused {
		ls.inputs.forget("t:" + tm.termID)
	}
}

// forgetSessionTerm drops tm from the per-session index, but only if it is still
// the current entry — so a newer attach that already replaced it is left intact.
func (d *Node) forgetSessionTerm(tm *term) {
	d.sessionTermsMu.Lock()
	if d.sessionTerms[tm.sessionID] == tm {
		delete(d.sessionTerms, tm.sessionID)
	}
	d.sessionTermsMu.Unlock()
}

// bootSessionTerm removes the live attach for sessionID (if any), notifies the
// viewer via terminal.exited{reason}, and tears it down. Reports whether a term
// was booted. Guarded removals let it race safely with a concurrent close/pump.
func (d *Node) bootSessionTerm(sessionID, reason string) bool {
	d.sessionTermsMu.Lock()
	tm := d.sessionTerms[sessionID]
	if tm != nil {
		delete(d.sessionTerms, sessionID)
	}
	d.sessionTermsMu.Unlock()
	if tm == nil {
		return false
	}
	tm.ct.mu.Lock()
	if tm.ct.m[tm.termID] == tm {
		delete(tm.ct.m, tm.termID)
	}
	tm.ct.mu.Unlock()
	// Notify off the critical path: eviction runs under openMu, so a stuck viewer
	// must not block every other terminal.open. Teardown stays serialized.
	go func(n api.Notifier, termID string) {
		_ = n.Notify(api.MethodTerminalExited, api.TerminalExited{TermID: termID, Reason: reason})
	}(tm.notifier, tm.termID)
	d.teardownTerm(tm)
	return true
}

// evictSessionTerm enforces one viewer per session: it boots any existing attach
// for sessionID (from this or another connection) before a new one is created.
func (d *Node) evictSessionTerm(sessionID string) {
	d.bootSessionTerm(sessionID, api.TermExitedEvicted)
}

// watchSessionExits boots any live terminal whose session ends (registry removal),
// so a viewer never lingers on the shell the agent leaves behind. An externally-
// killed agent is out of scope — no removal fires until a later scan.
func (d *Node) watchSessionExits(ctx context.Context) {
	events, cancel := d.reg.Subscribe()
	defer cancel()
	d.watchSessionExitsLoop(ctx, events)
}

// watchSessionExitsLoop is the watch loop split out for testing against a
// caller-supplied event channel.
func (d *Node) watchSessionExitsLoop(ctx context.Context, events <-chan registry.Event) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-events:
			if !ok {
				return
			}
			if ev.Type == registry.EventRemoved {
				// Boot off the loop's critical path: bootSessionTerm does blocking
				// tmux round-trips, and a burst of removals must not stall this
				// consumer. Concurrent boots are safe (per-term teardownOnce).
				go d.bootSessionTerm(ev.Session.ID, api.TermExitedProcess)
			}
		}
	}
}

func (d *Node) handleTerminalOpen(ctx context.Context, params json.RawMessage) (any, error) {
	p, err := api.Decode[api.TerminalOpenParams](params)
	if err != nil {
		return nil, err
	}
	if p.TermID == "" {
		return nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: "term_id required"}
	}
	n, ok := api.NotifierFrom(ctx)
	if !ok {
		return nil, &api.RPCError{Code: api.CodeInternalError, Message: "no connection notifier"}
	}
	switch {
	case p.TerminalID != "" && p.SessionID != "":
		return nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: "set session_id or terminal_id, not both"}
	case p.TerminalID != "":
		return nil, d.openTerminalWindow(ctx, n, p)
	case p.SessionID == "":
		return nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: "session_id or terminal_id required"}
	}
	// A live but paneless session (an OpenCode presence card) has no pane to mirror
	// yet: spawn and adopt a viewer pane first, then resolve and mirror as usual.
	if pre, ok := d.reg.Get(p.SessionID); ok && !pre.Controllable() {
		if !d.canOpenTerminal(pre) {
			return nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: "terminal not available for this session"}
		}
		if _, err := d.spawnAndAdopt(ctx, pre.Agent, pre.AgentSessionID, pre.Cwd, pre.ID); err != nil {
			return nil, err
		}
	}
	s, mc, err := d.resolve(p.SessionID)
	if err != nil {
		return nil, err
	}
	if v, ok := mc.(mux.Viewer); ok {
		// No same-window refusal as for tmux below: by design, the view takes
		// ownership of the block (its size) even when the viewer shares its window.
		return nil, d.openView(ctx, n, s, v, p)
	}
	c, err := tmuxOf(mc)
	if err != nil {
		return nil, err
	}
	// A mirror grouped onto the caller's own tmux window fights that client over the
	// window's size and zoom (visible glitching), so refuse that case. ClientPane must
	// name a pane on this session's tmux server (clientPaneFor scopes it); the
	// comparison is meaningless across servers.
	if p.ClientPane != "" {
		if same, err := c.PanesShareWindow(ctx, p.ClientPane, s.Tmux.PaneID); err != nil {
			return nil, err
		} else if same {
			return nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: "session shares your tmux window; use the pane directly"}
		}
	}
	cols, rows := clampSize(p.Cols, p.Rows)
	ct := d.termsFor(ctx, n)
	// Serialize the whole open so evict→setup→register is atomic: two concurrent
	// opens of the same session must not both observe no prior viewer.
	d.openMu.Lock()
	defer d.openMu.Unlock()
	// Single viewer per session: boot any existing attach before creating the new
	// one. Evicting first also lets the new mirror capture a clean origin baseline.
	// Tradeoff: if setupMirror/startPTY below then fail, the old viewer is already
	// gone and the new one never comes up — accepted, as two mirrors can't safely
	// overlap on the shared origin window and setup failure here is rare.
	d.evictSessionTerm(s.ID)

	m, err := d.setupMirror(ctx, c, s, p.TermID)
	if err != nil {
		// The adopted viewer pane may have died out-of-band; respawn it and retry
		// once so the user is not forced to refresh (recoverViewerPane no-ops for a
		// pane that is the session's own process, leaving the original error).
		if s2, c2, ok := d.recoverViewerPane(ctx, s); ok {
			if tc, terr := tmuxOf(c2); terr == nil {
				s, c = s2, tc
				m, err = d.setupMirror(ctx, c, s, p.TermID)
			} else {
				d.log.Debug("terminal: recovered viewer pane is not on tmux", "session", s.ID, "server", s2.Tmux.Server)
			}
		}
		if err != nil {
			return nil, err
		}
	}
	return nil, d.attach(ct, n, s.ID, p.TermID, c, m, cols, rows)
}

// attach starts the PTY on mirror m and registers it as key's single viewer.
func (d *Node) attach(ct *connTerms, n api.Notifier, key, termID string, c *tmux.Client, m *mirrorState, cols, rows int) error {
	// Detach the attach process from the request context; it lives until close.
	attachCtx, cancel := context.WithCancel(context.Background())
	f, err := startReapedPTY(c.AttachCommand(attachCtx, m.name), cols, rows)
	if err != nil {
		cancel()
		d.restoreMirror(c, m)
		return err
	}
	d.addTerm(&term{
		pty: f, mirror: m, client: c, cancel: cancel,
		sessionID: key, termID: termID, notifier: n, ct: ct,
	})
	return nil
}

// openView opens the live terminal of session s on a mux.Viewer: the view
// command runs in the PTY, with no mirror and no ClientPane check.
func (d *Node) openView(ctx context.Context, n api.Notifier, s session.Session, v mux.Viewer, p api.TerminalOpenParams) error {
	return d.startViewTerm(ctx, n, s.ID, p, func(life context.Context, cols, rows int) (*os.File, error) {
		f, err := startView(ctx, life, v, s.Tmux.PaneID, cols, rows)
		if err == nil {
			return f, nil
		}
		// As for the mirror: respawn a dead viewer pane and retry once.
		if s2, c2, ok := d.recoverViewerPane(ctx, s); ok {
			if v2, ok := c2.(mux.Viewer); ok {
				f, err = startView(ctx, life, v2, s2.Tmux.PaneID, cols, rows)
			} else {
				d.log.Debug("terminal: recovered viewer pane has no view command", "session", s.ID, "server", s2.Tmux.Server)
			}
		}
		return f, err
	})
}

// startViewTerm makes a view the single viewer of key: it evicts the prior
// viewer, runs start, and registers the PTY that start returns. start gets the
// context that the view command lives in, and the PTY size.
func (d *Node) startViewTerm(ctx context.Context, n api.Notifier, key string, p api.TerminalOpenParams, start func(life context.Context, cols, rows int) (*os.File, error)) error {
	cols, rows := clampSize(p.Cols, p.Rows)
	ct := d.termsFor(ctx, n)
	d.openMu.Lock()
	defer d.openMu.Unlock()
	d.evictSessionTerm(key)

	// Detach the view process from the request context; it lives until close.
	life, cancel := context.WithCancel(context.Background())
	f, err := start(life, cols, rows)
	if err != nil {
		cancel()
		return err
	}
	d.addTerm(&term{
		pty: f, cancel: cancel,
		sessionID: key, termID: p.TermID, notifier: n, ct: ct,
	})
	return nil
}

// startView starts the view command of paneID in a new PTY. ctx (the request)
// bounds the checks before the start; the command lives until life ends.
func startView(ctx, life context.Context, v mux.Viewer, paneID string, cols, rows int) (*os.File, error) {
	cmd, err := v.ViewCommand(ctx, life, paneID)
	if err != nil {
		return nil, err
	}
	return startReapedPTY(cmd, cols, rows)
}

// addTerm registers tm as the single viewer of its key and starts its pump.
func (d *Node) addTerm(tm *term) {
	ct, termID, key := tm.ct, tm.termID, tm.sessionID
	ct.mu.Lock()
	prior := ct.m[termID]
	ct.m[termID] = tm
	ct.mu.Unlock()
	if prior != nil {
		// A pre-existing entry means a reused term_id; tear it down (outside ct.mu,
		// as teardownTerm requires) so its goroutine + mirror don't leak.
		d.teardownTerm(prior)
	}
	d.sessionTermsMu.Lock()
	d.sessionTerms[key] = tm
	d.sessionTermsMu.Unlock()

	go d.pumpTerm(tm)
}

func (d *Node) openTerminalWindow(ctx context.Context, n api.Notifier, p api.TerminalOpenParams) error {
	tc, err := d.terminalClient()
	if err != nil {
		return err
	}
	if _, err := d.terminalByID(ctx, tc, p.TerminalID); err != nil {
		return err
	}
	// A pane that the mux does not know gives false; only a match refuses.
	if p.ClientPane != "" {
		if holds, err := tc.TerminalHolds(ctx, p.TerminalID, p.ClientPane); err == nil && holds {
			return &api.RPCError{Code: api.CodeInvalidRequest, Message: "this terminal holds your client; use it directly"}
		}
	}
	key := termKeyPrefix + p.TerminalID
	if v, ok := tc.(mux.Viewer); ok {
		err := d.startViewTerm(ctx, n, key, p, func(life context.Context, cols, rows int) (*os.File, error) {
			return startView(ctx, life, v, p.TerminalID, cols, rows)
		})
		if err != nil {
			return d.terminalGoneOr(ctx, tc, p.TerminalID, err)
		}
		d.notifyTerminalsChanged()
		return nil
	}
	c, ok := tc.(*tmux.Client)
	if !ok {
		return errMuxUnsupported
	}
	cols, rows := clampSize(p.Cols, p.Rows)
	ct := d.termsFor(ctx, n)
	d.openMu.Lock()
	defer d.openMu.Unlock()
	d.evictSessionTerm(key)
	m, err := d.setupTerminalMirror(ctx, c, p.TerminalID, p.TermID)
	if err != nil {
		return d.terminalGoneOr(ctx, tc, p.TerminalID, err)
	}
	if err := d.attach(ct, n, key, p.TermID, c, m, cols, rows); err != nil {
		return err
	}
	d.notifyTerminalsChanged()
	return nil
}

// terminalGoneOr reports an unknown terminal when its shell exited after the
// open checked it, else err.
func (d *Node) terminalGoneOr(ctx context.Context, tc mux.Terminals, id string, err error) error {
	var re *api.RPCError
	if _, gone := d.terminalByID(ctx, tc, id); errors.As(gone, &re) {
		return gone
	}
	return err
}

// pumpTerm streams PTY output to the client until EOF, a read error, or a failed
// Notify, then drops itself (guarded so a concurrent close/replace wins) and tears
// down. terminal.exited{process} is sent only when this pump still owns the term,
// so a read that failed because the term was evicted elsewhere can't race a second,
// wrongly-reasoned exit past the boot's terminal.exited{evicted}.
func (d *Node) pumpTerm(tm *term) {
	ptyEnded := false
	defer func() {
		tm.ct.mu.Lock()
		owned := tm.ct.m[tm.termID] == tm // guard: don't tear down a term replaced/closed elsewhere
		if owned {
			delete(tm.ct.m, tm.termID)
		}
		tm.ct.mu.Unlock()
		if !owned {
			return // evicted/closed/replaced elsewhere: that path owns teardown + notify
		}
		if ptyEnded {
			// The shell exited on its own; tell the viewer so it can leave.
			_ = tm.notifier.Notify(api.MethodTerminalExited, api.TerminalExited{TermID: tm.termID})
		}
		d.teardownTerm(tm)
	}()
	in := make(chan []byte)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		defer close(in)
		buf := make([]byte, termOutputChunk)
		for {
			nr, err := tm.pty.Read(buf)
			if nr > 0 {
				select {
				case in <- append([]byte(nil), buf[:nr]...):
				case <-stop:
					return
				}
			}
			if err != nil {
				if err != io.EOF {
					d.log.Info("terminal.output read", "term_id", tm.termID, "err", err)
				}
				return
			}
		}
	}()
	send := func(data []byte) error {
		return tm.notifier.Notify(api.MethodTerminalOutput, api.TerminalOutput{TermID: tm.termID, Data: data})
	}
	if err := coalesce(in, send, 8*time.Millisecond, termOutputChunk, time.After); err != nil {
		return // connection gone; defer handles teardown
	}
	// coalesce returns nil only once the reader closed in, and the reader can
	// leave through stop only after this function returns: the pty ended.
	ptyEnded = true
}

func (d *Node) handleTerminalInput(ctx context.Context, params json.RawMessage) (any, error) {
	p, ok := api.CBORParams[api.TerminalInputParams](ctx)
	if !ok {
		var err error
		if p, err = api.Decode[api.TerminalInputParams](params); err != nil {
			var corrupt base64.CorruptInputError
			if errors.As(err, &corrupt) {
				return nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: "bad base64"}
			}
			return nil, err
		}
	}
	done, err := orderInputDone(ctx, "t:"+p.TermID, p.InputSeq)
	if err != nil {
		return nil, err
	}
	defer done()
	tm, ok := d.lookupTerm(ctx, p.TermID)
	if !ok {
		return nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: "unknown term_id: " + p.TermID}
	}
	_, err = tm.pty.Write(p.Data)
	return nil, err
}

func (d *Node) handleTerminalResize(ctx context.Context, params json.RawMessage) (any, error) {
	p, err := api.Decode[api.TerminalResizeParams](params)
	if err != nil {
		return nil, err
	}
	tm, ok := d.lookupTerm(ctx, p.TermID)
	if !ok {
		return nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: "unknown term_id: " + p.TermID}
	}
	if p.Cols > 0 && p.Rows > 0 {
		// Resize the PTY client only; the shared window follows via window-size
		// latest, which also resizes the origin — accepted.
		cols, rows := clampSize(p.Cols, p.Rows)
		_ = resizePTY(tm.pty, cols, rows)
	}
	return nil, nil
}

func (d *Node) handleTerminalClose(ctx context.Context, params json.RawMessage) (any, error) {
	p, err := api.Decode[api.TerminalCloseParams](params)
	if err != nil {
		return nil, err
	}
	ct, ok := d.connTermsFor(ctx)
	if !ok {
		return nil, nil
	}
	// The close is for the terminal open now, not one that takes its term_id
	// over while the close waits.
	ct.mu.Lock()
	tm := ct.m[p.TermID]
	ct.mu.Unlock()
	if tm == nil {
		return nil, nil
	}
	// After a link switch, the old link may still carry the terminal's last
	// input: the close waits for it.
	if err := awaitInput(ctx, "t:"+p.TermID, p.LastInputSeq, tm.endedCh()); err != nil {
		return nil, err
	}
	ct.mu.Lock()
	if ct.m[p.TermID] == tm {
		delete(ct.m, p.TermID)
	}
	ct.mu.Unlock()
	d.teardownTerm(tm)
	return nil, nil
}

// lookupTerm returns the live terminal for termID on the calling connection.
func (d *Node) lookupTerm(ctx context.Context, termID string) (*term, bool) {
	ct, ok := d.connTermsFor(ctx)
	if !ok {
		return nil, false
	}
	ct.mu.Lock()
	defer ct.mu.Unlock()
	tm, ok := ct.m[termID]
	return tm, ok
}
