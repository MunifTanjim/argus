package rexmux

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/rex"
	"github.com/MunifTanjim/argus/internal/vterm"
)

const (
	// attachCols and attachRows are the size of an attached terminal that
	// reports 0×0.
	attachCols = 80
	attachRows = 24
	// maxHeld is the most bytes of an unfinished sequence that the input
	// filter holds until the next read.
	maxHeld = 64
	// maxQueued is the most queued frames that one redraw takes in, so a
	// steady stream of output still redraws.
	maxQueued = 64
	// leaveWait bounds the calls that give the block back when Attach ends.
	// It is below viewWaitDelay, so the node's SIGKILL does not cut them.
	leaveWait = time.Second
	// viewWaitDelay is how long the view command has after SIGTERM before
	// SIGKILL.
	viewWaitDelay = leaveWait + time.Second
	// maxReconnects is how many tries in a row to open a new data connection
	// can fail before Attach stops.
	maxReconnects = 5
)

// reconnectWait is the wait before the first try to open a new data
// connection. It doubles after each failed try. A variable for tests.
var reconnectWait = 100 * time.Millisecond

// maxReconnectWait caps the wait between tries to open a new data connection.
// A data connection that stays up this long is a good one: its drop starts
// the count of failed tries anew. A variable for tests.
var maxReconnectWait = 2 * time.Second

// endWait is how long Attach waits for the end of a block, after a sign that
// it ends, for its exit code. A variable for tests.
var endWait = 2 * time.Second

// AttachOptions configures Attach.
type AttachOptions struct {
	Socket string                  // the server's Unix socket
	Block  string                  // block ID, "block:…"
	In     io.Reader               // the attached terminal's input
	Out    io.Writer               // the attached terminal's output
	Size   func() (cols, rows int) // the attached terminal's size; 0×0 means 80×24
	Resize <-chan struct{}         // a value after each size change of the attached terminal
	// Focus keeps focus reporting on in the attached terminal: Attach turns
	// it on before the first redraw, and redraws in place of output that can
	// turn it off.
	Focus bool
	// AltScreen tells that the attached terminal is on its own alternate
	// screen, as `argus spawn` draws on. Without it, a redraw of a block on
	// the main screen takes the attached terminal back to its main screen.
	AltScreen bool
}

// Attach attaches a terminal to the block until the block ends, In ends, or
// ctx ends. It returns the block's exit code when the block ended. The end of
// In or ctx is no error: the block keeps running, at the size it had before.
// Attach never closes the block.
//
// The exit code comes from the block's child_exited event. It is 0 when the
// event was dropped because the control connection's event queue was full.
//
// A read from In that is still blocked when Attach returns ends with the next
// input; its bytes are dropped.
func Attach(ctx context.Context, opts AttachOptions) (exitCode int, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ctl, err := dial(ctx, opts.Socket)
	if errors.Is(err, errNoListener) {
		return 0, fmt.Errorf("rex: no server on %s", opts.Socket)
	}
	if err != nil {
		return 0, err
	}
	defer ctl.Close()
	sid, err := blockSessionOn(ctx, ctl, opts.Block)
	if err != nil {
		return 0, err
	}
	var att struct {
		ClientID string `json:"client_id"`
	}
	if err := ctl.Call(ctx, "session.attach", map[string]string{"session_id": sid}, &att); err != nil {
		return 0, err
	}
	a := &attacher{
		opts:     opts,
		ctl:      ctl,
		sid:      sid,
		clientID: att.ClientID,
		frames:   make(chan dataEvent),
		focusIn:  make(chan struct{}, 1),
	}
	defer a.closeScreen()
	return a.run(ctx)
}

// afterProcessRead, when set, runs after Attach reads the block's state. Tests
// set it to end the block at that point.
var afterProcessRead func()

// blockSessionOn returns the session that holds block on the server of ctl.
// It attaches ctl to every session, for session.list_blocks.
func blockSessionOn(ctx context.Context, ctl *rex.Control, block string) (string, error) {
	// The session scope leaves out the block events of other sessions.
	if err := ctl.Call(ctx, "session.attach_all", map[string]string{"event_scope": "session"}, nil); err != nil {
		return "", err
	}
	var sid string
	err := eachSession(ctx, ctl, func(s sessionInfo, blocks []blockInfo) (bool, error) {
		if slices.ContainsFunc(blocks, func(b blockInfo) bool { return b.BlockID == block }) {
			sid = s.SessionID
			return true, nil
		}
		return false, nil
	})
	if err != nil || sid != "" {
		return sid, err
	}
	return "", fmt.Errorf("rex: no block %s", block)
}

type termSize struct {
	Columns int     `json:"columns"`
	Rows    int     `json:"rows"`
	Owner   *string `json:"owner"`
}

type dataEvent struct {
	f   rex.DataFrame
	err error
}

type attacher struct {
	opts     AttachOptions
	ctl      *rex.Control
	sid      string
	clientID string

	// focusIn has a value after a focus-in from the attached terminal.
	focusIn chan struct{}

	// The fields below belong to the goroutine of run, but tracking and
	// focusing, which the input goroutine reads.
	screen               *vterm.Screen
	tracking             atomic.Bool // the program turned on mouse tracking
	focusing             atomic.Bool // the program turned on focus reporting
	cols, rows           int         // the attached terminal's size
	blockCols, blockRows int
	setCols, setRows     int  // the block size that this client last set or found
	framed               bool // Out shows a Frame, not the block's output
	frames               chan dataEvent
	exitCode             int
	exited               bool // child_exited came
	// endsInESC is true when the output passed through to Out ends with an
	// ESC, which the next output can make a full reset (ESC c).
	endsInESC bool
}

func (a *attacher) call(ctx context.Context, method string, args, result any) error {
	return blockCall(ctx, a.ctl, a.sid, a.opts.Block, method, args, result)
}

func (a *attacher) run(ctx context.Context) (int, error) {
	// A block that ended before Attach subscribed sends no exit event, and
	// Rex can keep it. Read its state once, after the subscription.
	var pr processResult
	if err := a.call(ctx, "process", nil, &pr); err != nil {
		return 0, err
	}
	if pr.Child == nil && pr.LastExit != nil {
		return pr.LastExit.ExitCode, nil
	}
	if afterProcessRead != nil {
		afterProcessRead()
	}
	ended := false
	end := func() (int, error) {
		ended = true
		return a.exitCode, nil
	}
	// fail returns the block's end when err came from a block that ended,
	// such as one that ended after the process read, else err.
	fail := func(err error) (int, error) {
		if a.awaitEnd(ctx) {
			return end()
		}
		return 0, err
	}
	var kept termSize
	if err := a.call(ctx, "size", nil, &kept); err != nil {
		return fail(err)
	}
	defer func() {
		if !ended {
			a.leave(ctx, kept)
		}
	}()
	if err := a.own(ctx); err != nil {
		return fail(err)
	}
	a.cols, a.rows = a.termSize()
	if err := a.resize(ctx); err != nil {
		return fail(err)
	}
	if a.opts.Focus {
		a.out([]byte(ansi.SetModeFocusEvent))
	}
	if err := a.connect(ctx); err != nil {
		return fail(err)
	}
	connectedAt := time.Now()

	input := make(chan error, 1)
	go func() {
		modes := func() (bool, bool) { return a.tracking.Load(), a.focusing.Load() }
		input <- readInput(ctx, a.opts.In, modes, a.signalFocusIn, func(b []byte) error {
			return a.call(ctx, "write", map[string]string{"data": string(b)}, nil)
		})
	}()

	// exitWait fires endWait after child_exited. Rex keeps the block of a
	// program that exits soon after it starts, so block_closed may not come.
	// The kept block then gets its size and claim back, as on a detach.
	var exitWait <-chan time.Time
	// retry fires when it is time to open a new data connection.
	var retry <-chan time.Time
	// reconnects counts the failed tries in a row to open a data connection.
	// A connection that drops before maxReconnectWait counts as a failed try.
	reconnects := 0
	for {
		select {
		case <-ctx.Done():
			return 0, nil
		case <-a.ctl.Done():
			return 0, errors.New("rex: the control connection ended")
		case ev := <-a.ctl.Events():
			if a.event(ev) {
				return end()
			}
			if a.exited && exitWait == nil {
				exitWait = time.After(endWait)
			}
		case <-exitWait:
			return a.exitCode, nil
		case <-retry:
			retry = nil
			// A new connection starts with a new snapshot.
			if err := a.connect(ctx); err != nil {
				reconnects++
				if reconnects >= maxReconnects {
					return fail(fmt.Errorf("rex: no data connection after %d tries: %w", reconnects, err))
				}
				retry = time.After(reconnectAfter(reconnects))
				break
			}
			connectedAt = time.Now()
		case err := <-input:
			if errors.Is(err, io.EOF) || ctx.Err() != nil {
				return 0, nil
			}
			return fail(err)
		case <-a.opts.Resize:
			if err := a.takeBack(ctx); err != nil {
				return fail(err)
			}
		case <-a.focusIn:
			if err := a.takeBack(ctx); err != nil {
				return fail(err)
			}
		case de := <-a.frames:
			if de.err == nil {
				if de = a.frameQueued(de.f); de.err == nil {
					break
				}
			}
			switch {
			case errors.Is(de.err, rex.ErrBlockGone):
				if !a.exited {
					// The exit code can still be on the way.
					a.awaitEnd(ctx)
				}
				return end()
			case a.exited:
				return end()
			default:
				// The data connection dropped: open a new one after a wait,
				// so a server that drops each connection gets no tight loop.
				if time.Since(connectedAt) >= maxReconnectWait {
					reconnects = 0
				} else {
					reconnects++
					if reconnects >= maxReconnects {
						return fail(fmt.Errorf("rex: no data connection after %d tries: %w", reconnects, de.err))
					}
				}
				retry = time.After(reconnectAfter(reconnects))
			}
		}
	}
}

// reconnectAfter is the wait before the next try to open a data connection:
// reconnectWait, doubled for each of the n failed tries in a row, up to
// maxReconnectWait.
func reconnectAfter(n int) time.Duration {
	return min(reconnectWait<<n, maxReconnectWait)
}

// takeBack takes the block and sets it to the attached terminal's current
// size, after a resize of the attached terminal or a focus-in from it.
func (a *attacher) takeBack(ctx context.Context) error {
	a.cols, a.rows = a.termSize()
	if err := a.takeResize(ctx); err != nil {
		return err
	}
	if a.sameSize() && a.framed {
		a.redraw()
	}
	return nil
}

// signalFocusIn tells the goroutine of run about a focus-in. A focus-in that
// is pending already is enough.
func (a *attacher) signalFocusIn() {
	select {
	case a.focusIn <- struct{}{}:
	default:
	}
}

func (a *attacher) termSize() (int, int) {
	if a.opts.Size == nil {
		return attachCols, attachRows
	}
	cols, rows := a.opts.Size()
	if cols <= 0 || rows <= 0 {
		return attachCols, attachRows
	}
	return cols, rows
}

func (a *attacher) own(ctx context.Context) error {
	return a.ctl.Call(ctx, "session.own_block", map[string]any{
		"session_id": a.sid, "block_ids": []string{a.opts.Block}, "mode": "take",
	}, nil)
}

func (a *attacher) resize(ctx context.Context) error {
	if err := a.call(ctx, "resize", map[string]int{"columns": a.cols, "rows": a.rows}, nil); err != nil {
		return err
	}
	a.setCols, a.setRows = a.cols, a.rows
	return nil
}

// takeResize sets the block to the attached terminal's size. It takes the
// block first when another client owns it, such as the Rex app, on either
// server.
func (a *attacher) takeResize(ctx context.Context) error {
	var sz termSize
	if err := a.call(ctx, "size", nil, &sz); err != nil {
		return err
	}
	owned := sz.Owner != nil && *sz.Owner == a.clientID
	if owned && sz.Columns == a.cols && sz.Rows == a.rows {
		a.setCols, a.setRows = a.cols, a.rows
		return nil
	}
	if sz.Owner != nil && !owned {
		if err := a.own(ctx); err != nil {
			return err
		}
	}
	return a.resize(ctx)
}

// leave takes away this client's claim on the block, then gives the block
// back its kept size. A block that another client resized since
// keeps that size: the kept size is stale then, such as when `argus spawn`
// and a node view attach to the same block.
func (a *attacher) leave(ctx context.Context, kept termSize) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), leaveWait)
	defer cancel()
	_ = a.ctl.Call(ctx, "session.disown_block", map[string]any{
		"session_id": a.sid, "block_ids": []string{a.opts.Block},
	}, nil)
	if kept.Columns <= 0 || kept.Rows <= 0 {
		return
	}
	var sz termSize
	if err := a.call(ctx, "size", nil, &sz); err != nil || sz.Columns != a.setCols || sz.Rows != a.setRows {
		return
	}
	_ = a.call(ctx, "resize", map[string]int{"columns": kept.Columns, "rows": kept.Rows}, nil)
}

// connect opens a data connection, starts the screen from its snapshot, and
// redraws Out from it.
func (a *attacher) connect(ctx context.Context) error {
	var tk struct {
		Ticket string `json:"ticket"`
	}
	if err := a.ctl.Call(ctx, "data.connect", map[string]string{
		"session_id":  a.sid,
		"block_id":    a.opts.Block,
		"data_ref_id": "terminal",
		"subprotocol": rex.DataSubprotocol,
	}, &tk); err != nil {
		return err
	}
	dc, err := rex.DialData(ctx, a.opts.Socket, tk.Ticket)
	if err != nil {
		return err
	}
	f, err := dc.Next(ctx)
	if err == nil && f.Snapshot == nil {
		err = errors.New("rex: data stream does not start with a snapshot")
	}
	var screen *vterm.Screen
	if err == nil {
		screen, err = vterm.FromSnapshot(f.Snapshot)
	}
	if err != nil {
		_ = dc.Close()
		return err
	}
	a.closeScreen()
	a.screen = screen
	a.blockCols, a.blockRows = screen.Size()
	a.storeModes()
	a.redraw()
	go a.pump(ctx, dc)
	return nil
}

// pump sends the frames of dc to a.frames, until dc ends with an error.
func (a *attacher) pump(ctx context.Context, dc *rex.DataConn) {
	defer dc.Close()
	for {
		f, err := dc.Next(ctx)
		select {
		case a.frames <- dataEvent{f, err}:
		case <-ctx.Done():
			return
		}
		if err != nil {
			return
		}
	}
}

func (a *attacher) closeScreen() {
	if a.screen != nil {
		a.screen.Close()
		a.screen = nil
	}
}

func (a *attacher) sameSize() bool {
	return a.blockCols == a.cols && a.blockRows == a.rows
}

// redraw writes the whole screen to Out: as the block shows it when the sizes
// match, else cropped or padded to the attached terminal.
func (a *attacher) redraw() {
	// A redraw starts with ESC, which ends an unfinished sequence.
	a.endsInESC = false
	var b []byte
	if !a.opts.AltScreen && !a.screen.AltScreen() {
		// Replay enters the alternate screen of the block but never leaves it.
		b = []byte(ansi.ResetModeAltScreenSaveCursor)
	}
	if a.sameSize() {
		// Not a full reset (ESC c): it would leave the alternate screen that
		// `argus spawn` draws on.
		b = append(b, vterm.SoftReset...)
		b = append(b, a.screen.Replay()...)
		if a.opts.Focus {
			// SoftReset turns off focus reporting.
			b = append(b, ansi.SetModeFocusEvent...)
		}
		a.out(b)
		a.framed = false
	} else {
		a.out(append(b, a.screen.Frame(a.cols, a.rows)...))
		a.framed = true
	}
}

// storeModes stores the screen's modes that the input goroutine reads.
func (a *attacher) storeModes() {
	a.tracking.Store(a.screen.MouseTracking())
	a.focusing.Store(a.screen.FocusReporting())
}

func (a *attacher) out(b []byte) {
	if len(b) > 0 {
		_, _ = a.opts.Out.Write(b)
	}
}

// frameQueued handles f, and the frames already queued after it when f calls
// for a redraw, then redraws once. It returns the first queued event with an
// error, which it leaves to the caller, or a zero event.
func (a *attacher) frameQueued(f rex.DataFrame) dataEvent {
	var rest dataEvent
	redraw := a.frame(f, false)
queued:
	for n := 0; redraw && n < maxQueued; n++ {
		select {
		case de := <-a.frames:
			if de.err != nil {
				rest = de
				break queued
			}
			a.frame(de.f, true)
		default:
			break queued
		}
	}
	if redraw {
		a.redraw()
	}
	return rest
}

// frame applies f to the screen, writes output that Out can show as it is,
// and reports whether Out needs a redraw. After pending, a redraw is due, so
// output goes only to the screen.
func (a *attacher) frame(f rex.DataFrame, pending bool) bool {
	switch {
	case f.Output != nil:
		// The block's own terminal answers the program's queries, so the
		// screen's replies are dropped.
		wasFocusing, wasAlt := a.focusing.Load(), a.screen.AltScreen()
		// A full reset that frames split after its ESC.
		splitReset := a.endsInESC && len(f.Output) > 0 && f.Output[0] == 'c'
		a.endsInESC = false
		_ = a.screen.Write(f.Output)
		a.storeModes()
		// Output that can turn off focus reporting in the attached terminal,
		// or switch its screen, does not pass through: the redraw ends with
		// focus reporting on, and keeps the attached terminal on its screen,
		// such as the alternate screen that `argus spawn` draws on. A full
		// reset (ESC c), or a reset of mode 1004 (alone or in a list) that a
		// program sends with the mode off, leaves the screen's mode off, so
		// the bytes count too. A false match costs one redraw. A reset of
		// mode 1004 that frames split while the mode is off is not caught.
		if a.opts.Focus && (wasFocusing && !a.focusing.Load() || wasAlt != a.screen.AltScreen() || splitReset ||
			bytes.Contains(f.Output, []byte("\x1bc")) || bytes.Contains(f.Output, []byte("1004l"))) {
			return true
		}
		if !pending && a.sameSize() && !a.framed {
			a.out(f.Output)
			a.endsInESC = len(f.Output) > 0 && f.Output[len(f.Output)-1] == 0x1b
			return false
		}
		return true
	case f.Message != nil && f.Message.Kind == "resize":
		var m struct {
			Cols int `json:"cols"`
			Rows int `json:"rows"`
		}
		if json.Unmarshal(f.Message.Payload, &m) != nil || m.Cols <= 0 || m.Rows <= 0 {
			return false
		}
		if m.Cols == a.blockCols && m.Rows == a.blockRows {
			return false
		}
		a.blockCols, a.blockRows = m.Cols, m.Rows
		a.screen.Resize(m.Cols, m.Rows)
		return !a.sameSize() || a.framed
	}
	return false
}

// event handles a control event, and reports whether the block ended.
func (a *attacher) event(ev rex.Event) bool {
	var p struct {
		BlockID string `json:"block_id"`
		Name    string `json:"name"`
		Payload struct {
			ExitCode int `json:"exit_code"`
		} `json:"payload"`
	}
	if json.Unmarshal(ev.Payload, &p) != nil || p.BlockID != a.opts.Block {
		return false
	}
	switch {
	case ev.Type == "block_closed":
		return true
	case ev.Type == "block_event" && p.Name == "child_exited":
		a.exitCode, a.exited = p.Payload.ExitCode, true
	}
	return false
}

// awaitEnd waits a short time for the block to end, after a sign that it
// ends, and reports whether it ended. It keeps the exit code that comes.
func (a *attacher) awaitEnd(ctx context.Context) bool {
	t := time.NewTimer(endWait)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-t.C:
			return false
		case <-a.ctl.Done():
			return false
		case ev := <-a.ctl.Events():
			if a.event(ev) {
				return true
			}
		case de := <-a.frames:
			switch {
			case de.err != nil && a.exited:
				return true
			case errors.Is(de.err, rex.ErrBlockGone):
				// The block is gone. Its block_closed, and the exit code
				// before it, can still be on the way.
				a.awaitClosed(t.C)
				return true
			}
		}
	}
}

// awaitClosed waits for block_closed until timeout.
func (a *attacher) awaitClosed(timeout <-chan time.Time) {
	for {
		select {
		case <-timeout:
			return
		case <-a.ctl.Done():
			return
		case ev := <-a.ctl.Events():
			if a.event(ev) {
				return
			}
		}
	}
}

// escapeTime is how long readInput holds an unfinished sequence for the rest
// of it, as tmux's escape-time. A key such as Alt+P (ESC P) or Alt+[ (ESC [)
// looks like the start of a longer sequence: it goes as it is after
// escapeTime, and the next key does not join it. The rest of a sequence that
// a read splits, such as a mouse report, comes well within it. A variable
// for tests.
var escapeTime = 25 * time.Millisecond

// readInput sends the reads from in, after the input filter, until in ends,
// send fails, or ctx ends, and returns the error. modes reports whether the
// program turned on mouse tracking and focus reporting. readInput calls
// focusIn after a read with a focus-in.
func readInput(ctx context.Context, in io.Reader, modes func() (tracking, focusing bool), focusIn func(), send func([]byte) error) error {
	type read struct {
		b   []byte
		err error
	}
	reads := make(chan read)
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := in.Read(buf)
			select {
			case reads <- read{append([]byte(nil), buf[:n]...), err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	var f inputFilter
	timer := time.NewTimer(escapeTime)
	timer.Stop()
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			if b := f.flush(); len(b) > 0 {
				if err := send(b); err != nil {
					return err
				}
			}
		case r := <-reads:
			tracking, focusing := modes()
			b, sawFocusIn := f.feed(r.b, tracking, focusing)
			if len(b) > 0 {
				if err := send(b); err != nil {
					return err
				}
			}
			if sawFocusIn {
				focusIn()
			}
			if r.err != nil {
				// The bytes held for a sequence that never ended go as
				// they are.
				if b := f.flush(); len(b) > 0 {
					_ = send(b)
				}
				return r.err
			}
			timer.Stop()
			if f.holds() {
				timer.Reset(escapeTime)
			}
		}
	}
}

// inputFilter drops mouse reports and focus reports for a program that did
// not ask for them, notes a focus-in, and holds a sequence that a read splits
// until the next read, or until readInput flushes it after escapeTime.
type inputFilter struct {
	held []byte
}

// feed returns the bytes of p to send, after the bytes held from the call
// before, and whether they had a focus-in. tracking is true when the program
// turned on mouse tracking, and focusing when it turned on focus reporting.
func (f *inputFilter) feed(p []byte, tracking, focusing bool) (out []byte, focusIn bool) {
	buf := p
	if len(f.held) > 0 {
		buf = append(f.held, p...)
		f.held = nil
	}
	out = make([]byte, 0, len(buf))
	for i := 0; i < len(buf); {
		n, kind := 1, seqOther
		switch c := buf[i]; {
		case c == 0x1b:
			n, kind = escapeLen(buf[i:])
		case c >= 0x80 && !utf8.FullRune(buf[i:]):
			n = -1
		}
		if n < 0 {
			if len(buf)-i <= maxHeld {
				f.held = append([]byte(nil), buf[i:]...)
				return out, focusIn
			}
			return append(out, buf[i:]...), focusIn
		}
		switch kind {
		case seqMouse:
			if tracking {
				out = append(out, buf[i:i+n]...)
			}
		case seqFocusIn, seqFocusOut:
			focusIn = focusIn || kind == seqFocusIn
			if focusing {
				out = append(out, buf[i:i+n]...)
			}
		default:
			out = append(out, buf[i:i+n]...)
		}
		i += n
	}
	return out, focusIn
}

// holds reports whether the filter holds bytes.
func (f *inputFilter) holds() bool { return len(f.held) > 0 }

// flush returns the held bytes, and holds none.
func (f *inputFilter) flush() []byte {
	b := f.held
	f.held = nil
	return b
}

// seqKind is the kind of an input sequence that the input filter handles.
type seqKind int

const (
	seqOther    seqKind = iota
	seqMouse            // a mouse report
	seqFocusIn          // focus-in, ESC [ I
	seqFocusOut         // focus-out, ESC [ O
)

// escapeLen returns the length of the escape sequence at the start of b, and
// its kind. A mouse report is SGR (ESC [ < … M or m) or X10 (ESC [ M and 3
// bytes). The length is -1 when b ends inside the sequence. A lone ESC at the
// end of b is the Esc key: a terminal writes each key in one write, so it goes
// at once, and the next key is not taken for Alt with it.
func escapeLen(b []byte) (int, seqKind) {
	if len(b) < 2 {
		return 1, seqOther
	}
	switch b[1] {
	case '[':
		if len(b) < 3 {
			return -1, seqOther
		}
		switch b[2] {
		case 'M':
			if len(b) < 6 {
				return -1, seqOther
			}
			return 6, seqMouse
		case 'I':
			return 3, seqFocusIn
		case 'O':
			return 3, seqFocusOut
		}
		j := 2
		for j < len(b) && b[j] >= 0x20 && b[j] <= 0x3f {
			j++
		}
		if j == len(b) {
			return -1, seqOther
		}
		if b[2] == '<' && (b[j] == 'M' || b[j] == 'm') {
			return j + 1, seqMouse
		}
		return j + 1, seqOther
	case 'O':
		if len(b) < 3 {
			return -1, seqOther
		}
		return 3, seqOther
	case ']', 'P', '_', '^', 'X':
		// A string, such as a reply to a color query, ends with ST, or BEL
		// for OSC.
		end := bytes.Index(b[2:], []byte("\x1b\\"))
		if b[1] == ']' {
			if k := bytes.IndexByte(b[2:], 0x07); k >= 0 && (end < 0 || k < end) {
				return 2 + k + 1, seqOther
			}
		}
		if end < 0 {
			return -1, seqOther
		}
		return 2 + end + 2, seqOther
	case 0x1b:
		return 1, seqOther
	}
	if b[1] >= 0x80 {
		// Alt with a character that is not ASCII.
		if !utf8.FullRune(b[1:]) {
			return -1, seqOther
		}
		_, size := utf8.DecodeRune(b[1:])
		return 1 + size, seqOther
	}
	return 2, seqOther
}
