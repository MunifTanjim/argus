package rexmux

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/mux"
	"github.com/MunifTanjim/argus/internal/rex"
	"github.com/MunifTanjim/argus/internal/vterm"
)

// feedText feeds in to f, and returns the bytes to send.
func feedText(f *inputFilter, in string, tracking, focusing bool) string {
	b, _ := f.feed([]byte(in), tracking, focusing)
	return string(b)
}

func TestInputDropsMouseWithoutTracking(t *testing.T) {
	in := "a\x1b[<64;10;5Mb\x1b[M abc"
	if got := feedText(new(inputFilter), in, false, false); got != "abc" {
		t.Errorf("without tracking: got %q, want %q", got, "abc")
	}
	if got := feedText(new(inputFilter), in, true, false); got != in {
		t.Errorf("with tracking: got %q, want the input unchanged", got)
	}
	keys := "\x1b[A\x1bOP\x1b[1;5C\x1bx\x1b]11;rgb:0/0/0\x1b\\"
	if got := feedText(new(inputFilter), keys, false, false); got != keys {
		t.Errorf("keys: got %q, want them unchanged", got)
	}
}

// TestInputJoinsSplitSequences checks the filter alone: it joins the reads
// that readInput feeds it within escapeTime. Alt+[ and a later A stay apart,
// because readInput flushes the held ESC [ first
// (TestInputSendsAltKeysAfterEscapeTime).
func TestInputJoinsSplitSequences(t *testing.T) {
	var f inputFilter
	steps := []struct{ in, want string }{
		{"x\xe6\xbc", "x"},
		{"\xa2", "漢"},
		{"\x1b[<64;1", ""},
		{";1M", ""},
		{"\x1b", "\x1b"},
		{"\x1b[", ""},
		{"A", "\x1b[A"},
		{"\x1b\xe6", ""},
		{"\xbc\xa2", "\x1b漢"},
	}
	for i, s := range steps {
		if got := feedText(&f, s.in, false, false); got != s.want {
			t.Errorf("step %d: feed(%q) = %q, want %q", i, s.in, got, s.want)
		}
	}
}

func TestInputSendsLongUnfinishedSequence(t *testing.T) {
	var f inputFilter
	long := "\x1b]11;" + string(make([]byte, maxHeld))
	if got := feedText(&f, long, false, false); got != long {
		t.Errorf("got %d bytes, want the %d bytes as they are", len(got), len(long))
	}
	if got := feedText(&f, "z", false, false); got != "z" {
		t.Errorf("after: got %q, want %q", got, "z")
	}
}

func TestInputFocusReports(t *testing.T) {
	const in = "a\x1b[Ib\x1b[Oc"
	for _, focusing := range []bool{false, true} {
		var f inputFilter
		want := "abc"
		if focusing {
			want = in
		}
		got, focusIn := f.feed([]byte(in), false, focusing)
		if string(got) != want {
			t.Errorf("focusing %v: got %q, want %q", focusing, got, want)
		}
		if !focusIn {
			t.Errorf("focusing %v: no focus-in", focusing)
		}
		wantOut := ""
		if focusing {
			wantOut = "\x1b[O"
		}
		got, focusIn = f.feed([]byte("\x1b[O"), false, focusing)
		if string(got) != wantOut {
			t.Errorf("focusing %v: focus-out alone: got %q, want %q", focusing, got, wantOut)
		}
		if focusIn {
			t.Errorf("focusing %v: focus-out gave a focus-in", focusing)
		}
	}
}

func TestInputJoinsSplitFocusIn(t *testing.T) {
	for _, focusing := range []bool{false, true} {
		var f inputFilter
		if got, focusIn := f.feed([]byte("x\x1b["), false, focusing); string(got) != "x" || focusIn {
			t.Fatalf("focusing %v: first part gave %q, focus-in %v", focusing, got, focusIn)
		}
		want := "y"
		if focusing {
			want = "\x1b[Iy"
		}
		got, focusIn := f.feed([]byte("Iy"), false, focusing)
		if string(got) != want {
			t.Errorf("focusing %v: got %q, want %q", focusing, got, want)
		}
		if !focusIn {
			t.Errorf("focusing %v: no focus-in", focusing)
		}
	}
}

// TestInputSignalsFocusIn checks that readInput calls focusIn for a focus-in,
// and that a lone ESC [ still goes after the escape time and is no focus-in.
func TestInputSignalsFocusIn(t *testing.T) {
	setEscapeTime(t, 10*time.Millisecond)
	r := startInput(t, false)
	r.write(t, "\x1b[")
	r.want(t, "\x1b[")
	r.write(t, "I")
	r.want(t, "I")
	select {
	case <-r.focusIns:
		t.Fatal("focus-in for ESC [ and I apart")
	default:
	}
	r.write(t, "\x1b[Ia")
	r.want(t, "a")
	select {
	case <-r.focusIns:
	case <-time.After(5 * time.Second):
		t.Fatal("no focus-in")
	}
}

// inputRun runs readInput on a pipe, and collects the bytes it sends.
type inputRun struct {
	in       *io.PipeWriter
	sent     chan string
	focusIns chan struct{}
}

func startInput(t *testing.T, tracking bool) *inputRun {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	inR, inW := io.Pipe()
	r := &inputRun{in: inW, sent: make(chan string, 16), focusIns: make(chan struct{}, 16)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		modes := func() (bool, bool) { return tracking, false }
		_ = readInput(ctx, inR, modes, func() { r.focusIns <- struct{}{} }, func(b []byte) error {
			r.sent <- string(b)
			return nil
		})
	}()
	t.Cleanup(func() {
		cancel()
		_ = inW.Close()
		<-done
	})
	return r
}

func (r *inputRun) write(t *testing.T, s string) {
	t.Helper()
	if _, err := io.WriteString(r.in, s); err != nil {
		t.Fatal(err)
	}
}

func (r *inputRun) want(t *testing.T, want string) {
	t.Helper()
	select {
	case got := <-r.sent:
		if got != want {
			t.Fatalf("sent %q, want %q", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("nothing sent, want %q", want)
	}
}

func setEscapeTime(t *testing.T, d time.Duration) {
	t.Helper()
	prev := escapeTime
	escapeTime = d
	t.Cleanup(func() { escapeTime = prev })
}

// TestInputSendsAltKeysAfterEscapeTime checks keys that look like the start
// of a longer sequence: Alt+P (ESC P, a DCS start) and Alt+[ (ESC [, a CSI
// start). They go on their own after the escape time, and the next key does
// not join them.
func TestInputSendsAltKeysAfterEscapeTime(t *testing.T) {
	setEscapeTime(t, 10*time.Millisecond)
	for _, key := range []string{"\x1bP", "\x1b[", "\x1bO", "\x1b]", "\x1b_", "\x1b^", "\x1bX"} {
		r := startInput(t, false)
		r.write(t, key)
		r.want(t, key)
		r.write(t, "A")
		r.want(t, "A")
	}
}

// TestInputDropsSplitMouseReport checks that a mouse report that comes in two
// reads within the escape time is dropped as a whole.
func TestInputDropsSplitMouseReport(t *testing.T) {
	setEscapeTime(t, time.Minute)
	r := startInput(t, false)
	r.write(t, "a\x1b[<64;1")
	r.want(t, "a")
	r.write(t, ";1Mb")
	r.want(t, "b")
}

// screenOut is an attached terminal's screen, for Out.
type screenOut struct {
	mu  sync.Mutex
	s   *vterm.Screen
	raw []byte // all the bytes written
}

func newScreenOut(t *testing.T, cols, rows int) *screenOut {
	t.Helper()
	s, err := vterm.New(cols, rows)
	if err != nil {
		t.Fatal(err)
	}
	o := &screenOut{s: s}
	t.Cleanup(func() {
		o.mu.Lock()
		defer o.mu.Unlock()
		s.Close()
	})
	return o
}

func (o *screenOut) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.s.Write(p)
	o.raw = append(o.raw, p...)
	return len(p), nil
}

func (o *screenOut) resize(cols, rows int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.s.Resize(cols, rows)
}

// lines returns the screen's lines as plain text.
func (o *screenOut) lines() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	var out []string
	for _, l := range o.s.Lines() {
		out = append(out, strings.TrimRight(ansi.Strip(l), " "))
	}
	return out
}

func (o *screenOut) bytes() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return string(o.raw)
}

// focusReporting reports whether the screen has focus reporting on.
func (o *screenOut) focusReporting() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.s.FocusReporting()
}

// altScreen reports whether the screen shows the alternate screen.
func (o *screenOut) altScreen() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.s.AltScreen()
}

func (o *screenOut) text() string { return strings.Join(o.lines(), "\n") }

// attachRun is an Attach that runs in the background.
type attachRun struct {
	in     *io.PipeWriter
	out    *screenOut
	resize chan struct{}
	cols   atomic.Int64
	rows   atomic.Int64
	cancel context.CancelFunc
	done   chan struct{}
	code   int
	err    error
}

// startAttach attaches a cols×rows terminal to block.
func startAttach(t *testing.T, sock, block string, cols, rows int) *attachRun {
	t.Helper()
	return startAttachWith(t, sock, block, cols, rows, AttachOptions{})
}

// startAttachWith attaches a cols×rows terminal to block, with Focus and
// AltScreen from opts.
func startAttachWith(t *testing.T, sock, block string, cols, rows int, opts AttachOptions) *attachRun {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	inR, inW := io.Pipe()
	r := &attachRun{in: inW, out: newScreenOut(t, max(cols, 1), max(rows, 1)), resize: make(chan struct{}, 1), cancel: cancel, done: make(chan struct{})}
	r.cols.Store(int64(cols))
	r.rows.Store(int64(rows))
	go func() {
		defer close(r.done)
		r.code, r.err = Attach(ctx, AttachOptions{
			Socket: sock, Block: block, In: inR, Out: r.out, Resize: r.resize, Focus: opts.Focus, AltScreen: opts.AltScreen,
			Size: func() (int, int) { return int(r.cols.Load()), int(r.rows.Load()) },
		})
	}()
	t.Cleanup(func() {
		cancel()
		_ = inW.Close()
		<-r.done
	})
	return r
}

func (r *attachRun) setSize(cols, rows int) {
	r.cols.Store(int64(cols))
	r.rows.Store(int64(rows))
	r.out.resize(cols, rows)
	r.resize <- struct{}{}
}

func (r *attachRun) wait(t *testing.T) (int, error) {
	t.Helper()
	select {
	case <-r.done:
		return r.code, r.err
	case <-time.After(10 * time.Second):
		t.Fatal("Attach did not return")
		return 0, nil
	}
}

func (r *attachRun) waitText(t *testing.T, what string, cond func(string) bool) {
	t.Helper()
	waitFor(t, what, func() bool {
		select {
		case <-r.done:
			t.Fatalf("Attach returned (%d, %v) before %s", r.code, r.err, what)
		default:
		}
		return cond(r.out.text())
	})
}

func blockSize(t *testing.T, m *Mux, block string) (int, int) {
	t.Helper()
	var sz termSize
	if err := m.call(context.Background(), block, "size", nil, &sz); err != nil {
		t.Fatal(err)
	}
	return sz.Columns, sz.Rows
}

func waitBlockSize(t *testing.T, m *Mux, block string, cols, rows int) {
	t.Helper()
	waitFor(t, fmt.Sprintf("the block size %d×%d", cols, rows), func() bool {
		c, r := blockSize(t, m, block)
		return c == cols && r == rows
	})
}

func newBlock(t *testing.T, m *Mux, script string, cols, rows int) string {
	t.Helper()
	block, err := m.NewSession(context.Background(), mux.NewSessionOpts{
		Name: "attach", Command: "sh", Args: []string{"-c", script}, Width: cols, Height: rows,
	})
	if err != nil {
		t.Fatal(err)
	}
	return block
}

func TestAttachShowsScreenAndInput(t *testing.T) {
	m, sock := privateMux(t, nil)
	block := newBlock(t, m, `printf "hello\033[1mBOLD\033[0m\n"; cat`, 80, 24)
	waitFor(t, "the block's output", func() bool {
		s, _ := m.CapturePane(context.Background(), block, mux.CaptureOpts{})
		return strings.Contains(s, "helloBOLD")
	})
	r := startAttach(t, sock, block, 80, 24)
	r.waitText(t, "the snapshot", func(s string) bool { return strings.Contains(s, "helloBOLD") })

	// cat has no mouse tracking: the report must not reach it.
	if _, err := io.WriteString(r.in, "\x1b[<64;10;5Mabc\r"); err != nil {
		t.Fatal(err)
	}
	r.waitText(t, "the input echoed by cat", func(s string) bool { return strings.Count(s, "abc") >= 2 })
	if s := r.out.text(); strings.Contains(s, "64;10;5") {
		t.Fatalf("the mouse report reached the block:\n%s", s)
	}
}

func TestAttachResizesBlock(t *testing.T) {
	m, sock := privateMux(t, nil)
	block := newBlock(t, m, "cat", 80, 24)
	r := startAttach(t, sock, block, 100, 30)
	waitBlockSize(t, m, block, 100, 30)
	r.setSize(90, 20)
	waitBlockSize(t, m, block, 90, 20)
}

func TestAttachExitCode(t *testing.T) {
	m, sock := privateMux(t, nil)
	block := newBlock(t, m, "sleep 1; exit 3", 80, 24)
	r := startAttach(t, sock, block, 80, 24)
	if code, err := r.wait(t); code != 3 || err != nil {
		t.Fatalf("Attach: got (%d, %v), want (3, nil)", code, err)
	}
}

// setEndWait sets endWait to d for the test.
func setEndWait(t *testing.T, d time.Duration) {
	t.Helper()
	prev := endWait
	endWait = d
	t.Cleanup(func() { endWait = prev })
}

// TestAttachExitCodeOfQuickExit checks a program that exits soon after it
// starts: Rex keeps its block, so no block_closed comes.
func TestAttachExitCodeOfQuickExit(t *testing.T) {
	setEndWait(t, 200*time.Millisecond)
	m, sock := privateMux(t, nil)
	block := newBlock(t, m, "printf ready; read -r _; exit 3", 80, 24)
	r := startAttach(t, sock, block, 80, 24)
	r.waitText(t, "ready", func(s string) bool { return strings.Contains(s, "ready") })
	if _, err := io.WriteString(r.in, "\r"); err != nil {
		t.Fatal(err)
	}
	if code, err := r.wait(t); code != 3 || err != nil {
		t.Fatalf("Attach: got (%d, %v), want (3, nil)", code, err)
	}
}

// TestAttachQuickExitLeavesBlock checks that a kept block of a quick exit gets
// back its size and loses this client's claim.
func TestAttachQuickExitLeavesBlock(t *testing.T) {
	setEndWait(t, 200*time.Millisecond)
	m, sock := privateMux(t, nil)
	block := newBlock(t, m, "printf ready; read -r _; exit 3", 80, 24)
	r := startAttach(t, sock, block, 100, 30)
	r.waitText(t, "ready", func(s string) bool { return strings.Contains(s, "ready") })
	waitBlockSize(t, m, block, 100, 30)
	if _, err := io.WriteString(r.in, "\r"); err != nil {
		t.Fatal(err)
	}
	if code, err := r.wait(t); code != 3 || err != nil {
		t.Fatalf("Attach: got (%d, %v), want (3, nil)", code, err)
	}
	var sz termSize
	if err := m.call(context.Background(), block, "size", nil, &sz); err != nil {
		t.Fatal(err)
	}
	if sz.Columns != 80 || sz.Rows != 24 || sz.Owner != nil {
		t.Fatalf("block after Attach: got %d×%d owner %v, want 80×24 and no owner", sz.Columns, sz.Rows, sz.Owner)
	}
}

// TestAttachDeadBlock checks a block that ended before Attach: Rex keeps it,
// and Attach returns its exit code at once.
func TestAttachDeadBlock(t *testing.T) {
	m, sock := privateMux(t, nil)
	block := newBlock(t, m, "exit 3", 80, 24)
	waitFor(t, "the block to be dead and kept", func() bool {
		var pr processResult
		return m.call(context.Background(), block, "process", nil, &pr) == nil && pr.Child == nil && pr.LastExit != nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	start := time.Now()
	code, err := Attach(ctx, AttachOptions{Socket: sock, Block: block, In: strings.NewReader(""), Out: io.Discard})
	if code != 3 || err != nil {
		t.Fatalf("Attach: got (%d, %v), want (3, nil)", code, err)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("Attach took %v, want under 1s", d)
	}
}

func TestAttachLeavesBlockAndSize(t *testing.T) {
	m, sock := privateMux(t, nil)
	block := newBlock(t, m, "cat", 80, 24)
	r := startAttach(t, sock, block, 100, 30)
	waitBlockSize(t, m, block, 100, 30)
	r.cancel()
	if code, err := r.wait(t); code != 0 || err != nil {
		t.Fatalf("Attach: got (%d, %v), want (0, nil)", code, err)
	}
	m.dropPanes()
	panes, err := m.ListPanes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(panes, func(p mux.Pane) bool { return p.PaneID == block && !p.Dead }) {
		t.Fatalf("the block is gone after Attach ended: %+v", panes)
	}
	if c, rows := blockSize(t, m, block); c != 80 || rows != 24 {
		t.Fatalf("block size after Attach: got %d×%d, want 80×24", c, rows)
	}
}

func TestAttachEndsWithInput(t *testing.T) {
	m, sock := privateMux(t, nil)
	block := newBlock(t, m, "cat", 80, 24)
	r := startAttach(t, sock, block, 100, 30)
	waitBlockSize(t, m, block, 100, 30)
	_ = r.in.Close()
	if code, err := r.wait(t); code != 0 || err != nil {
		t.Fatalf("Attach: got (%d, %v), want (0, nil)", code, err)
	}
	if c, rows := blockSize(t, m, block); c != 80 || rows != 24 {
		t.Fatalf("block size after Attach: got %d×%d, want 80×24", c, rows)
	}
}

func TestAttachZeroSize(t *testing.T) {
	m, sock := privateMux(t, nil)
	block := newBlock(t, m, "cat", 100, 30)
	startAttach(t, sock, block, 0, 0)
	waitBlockSize(t, m, block, 80, 24)
}

// TestAttachDrawsOtherSize checks that a size that another client sets
// switches Out to the cropped draw, and back.
func TestAttachDrawsOtherSize(t *testing.T) {
	m, sock := privateMux(t, nil)
	block := newBlock(t, m, "cat", 80, 24)
	r := startAttach(t, sock, block, 100, 30)
	waitBlockSize(t, m, block, 100, 30)

	// Attach owns the block on a server that is not argus's own: the other
	// client takes it, as the Rex app does on a resize.
	other := takeBlock(t, sock, block, 60, 10)
	waitBlockSize(t, m, block, 60, 10)
	// The echo of 70 characters wraps at 60 columns in the block. Passed
	// through to the 100-column terminal, it would be one line.
	long := strings.Repeat("a", 70)
	if _, err := io.WriteString(r.in, long); err != nil {
		t.Fatal(err)
	}
	r.waitText(t, "the echo wrapped at 60 columns", func(string) bool {
		lines := r.out.lines()
		return slices.Contains(lines, strings.Repeat("a", 60)) && slices.Contains(lines, strings.Repeat("a", 10))
	})

	other.resize(t, 100, 30)
	r.waitText(t, "the echo on one line", func(string) bool { return slices.Contains(r.out.lines(), long) })
	if _, err := io.WriteString(r.in, "b"); err != nil {
		t.Fatal(err)
	}
	r.waitText(t, "the pass-through output", func(string) bool { return slices.Contains(r.out.lines(), long+"b") })
}

func TestAttachBlockGone(t *testing.T) {
	m, sock := privateMux(t, nil)
	newBlock(t, m, "cat", 80, 24) // starts the server
	const missing = "block:00000000-0000-0000-0000-000000000000"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := Attach(ctx, AttachOptions{Socket: sock, Block: missing, In: strings.NewReader(""), Out: io.Discard})
	if err == nil || !strings.Contains(err.Error(), missing) {
		t.Fatalf("Attach: got %v, want an error that names the block", err)
	}
}

func TestInputFlushSendsHeldBytes(t *testing.T) {
	var f inputFilter
	if got := feedText(&f, "x\x1b[1;", false, false); got != "x" {
		t.Fatalf("feed: got %q, want %q", got, "x")
	}
	if got := string(f.flush()); got != "\x1b[1;" {
		t.Errorf("flush: got %q, want the held bytes", got)
	}
	if got := f.flush(); len(got) != 0 {
		t.Errorf("second flush: got %q, want nothing", got)
	}
}

// TestAttachTakesBlockFromOtherClient checks that Attach takes a block that
// another client owns, as the Rex app does when it shows the block, and gives
// the block back to that client when it leaves.
func TestAttachTakesBlockFromOtherClient(t *testing.T) {
	m, sock := privateMux(t, nil)
	block := newBlock(t, m, "cat", 80, 24)
	other := takeBlock(t, sock, block, 80, 24)

	r := startAttach(t, sock, block, 100, 30)
	waitBlockSize(t, m, block, 100, 30)
	r.cancel()
	if code, err := r.wait(t); code != 0 || err != nil {
		t.Fatalf("Attach: got (%d, %v), want (0, nil)", code, err)
	}
	var sz termSize
	if err := m.call(context.Background(), block, "size", nil, &sz); err != nil {
		t.Fatal(err)
	}
	if sz.Owner == nil || *sz.Owner != other.id {
		t.Fatalf("owner after Attach: got %v, want the other client %q", sz.Owner, other.id)
	}
}

// otherClient is a control client that owns a block, as the Rex app does when
// it shows the block.
type otherClient struct {
	ctl        *rex.Control
	sid, block string
	id         string // the client's ID
}

// takeBlock makes a new control client take block and resize it to cols×rows,
// as the Rex app does when it shows the block.
func takeBlock(t *testing.T, sock, block string, cols, rows int) *otherClient {
	t.Helper()
	ctx := context.Background()
	ctl, err := dial(ctx, sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ctl.Close() })
	sid, err := blockSessionOn(ctx, ctl, block)
	if err != nil {
		t.Fatal(err)
	}
	var att struct {
		ClientID string `json:"client_id"`
	}
	if err := ctl.Call(ctx, "session.attach", map[string]string{"session_id": sid}, &att); err != nil {
		t.Fatal(err)
	}
	if err := ctl.Call(ctx, "session.own_block", map[string]any{"session_id": sid, "block_ids": []string{block}, "mode": "take"}, nil); err != nil {
		t.Fatal(err)
	}
	c := &otherClient{ctl: ctl, sid: sid, block: block, id: att.ClientID}
	c.resize(t, cols, rows)
	return c
}

// resize resizes the client's block to cols×rows.
func (c *otherClient) resize(t *testing.T, cols, rows int) {
	t.Helper()
	if err := blockCall(context.Background(), c.ctl, c.sid, c.block, "resize", map[string]int{"columns": cols, "rows": rows}, nil); err != nil {
		t.Fatal(err)
	}
}

// TestAttachTakesBlockOnFocusIn checks that a focus-in from the attached
// terminal takes the block back from another client, with the attached
// terminal's size, and does not reach a block that did not ask for focus
// reports.
func TestAttachTakesBlockOnFocusIn(t *testing.T) {
	m, sock := privateMux(t, nil)
	// cat -v shows an ESC that reaches the block as ^[.
	block := newBlock(t, m, "stty -echo; cat -v", 80, 24)
	r := startAttachWith(t, sock, block, 100, 30, AttachOptions{Focus: true})
	waitBlockSize(t, m, block, 100, 30)
	r.waitText(t, "focus reporting on", func(string) bool { return r.out.focusReporting() })

	other := takeBlock(t, sock, block, 60, 10)
	waitBlockSize(t, m, block, 60, 10)

	if _, err := io.WriteString(r.in, "\x1b[Izz\r"); err != nil {
		t.Fatal(err)
	}
	waitBlockSize(t, m, block, 100, 30)
	var sz termSize
	if err := m.call(context.Background(), block, "size", nil, &sz); err != nil {
		t.Fatal(err)
	}
	if sz.Owner == nil || *sz.Owner == other.id {
		t.Fatalf("owner after the focus-in: got %v, want the attach's client", sz.Owner)
	}
	r.waitText(t, "the echo of zz", func(s string) bool { return strings.Contains(s, "zz") })
	if s := r.out.text(); strings.Contains(s, "[I") {
		t.Errorf("the focus-in reached the block: %q", s)
	}
	if !r.out.focusReporting() {
		t.Error("focus reporting is off after the redraw")
	}
}

// TestAttachRefocusAfterReset checks a block that turns off focus reporting:
// with a reset that two frames split, and with a reset of mode 1004 in a list
// while the mode is off, as a blanket reset does. Attach redraws in place of
// the output with the reset, so the attached terminal has focus reporting on,
// and the redraw is the last output: no part of the reset comes after it.
func TestAttachRefocusAfterReset(t *testing.T) {
	for _, c := range []struct {
		name, script string
		passed       string // the output before the reset that passes through
		dropped      string // the output with the reset, which does not
	}{
		{
			name:    "split",
			script:  `printf '\033[?1004h'; sleep 0.2; printf 'a\033[?100'; sleep 0.3; printf '4lb'`,
			passed:  "a\x1b[?100",
			dropped: "4lb",
		},
		{
			name:    "mode off",
			script:  `printf 'a\033[?1000;1004lb'`,
			dropped: "a\x1b[?1000;1004lb",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, sock := privateMux(t, nil)
			block := newBlock(t, m, `stty -echo; printf ready; read l; `+c.script+`; cat`, 80, 24)
			r := startAttachWith(t, sock, block, 80, 24, AttachOptions{Focus: true})
			r.waitText(t, "ready", func(s string) bool { return strings.Contains(s, "ready") })
			if _, err := io.WriteString(r.in, "go\r"); err != nil {
				t.Fatal(err)
			}
			r.waitText(t, "the output after the reset", func(s string) bool { return strings.Contains(s, "readyab") })
			waitFor(t, "focus reporting on again", r.out.focusReporting)
			raw := r.out.bytes()
			if strings.Contains(raw, c.dropped) {
				t.Errorf("the reset passed through: %q", raw)
			}
			if c.passed != "" && !strings.Contains(raw, c.passed) {
				t.Errorf("no passed-through output %q: %q", c.passed, raw)
			}
			i := strings.LastIndex(raw, vterm.SoftReset)
			if i < 0 || !strings.HasSuffix(raw[i:], ansi.SetModeFocusEvent) {
				t.Errorf("the output does not end with a redraw: %q", raw)
			}
		})
	}
}

// TestAttachKeepsAltScreen checks a block that leaves the screen it shows,
// with a full reset (whole, or split after its ESC) or the end of its
// alternate screen. Attach redraws in place of that output, with focus
// reporting on. An attached terminal on its own alternate screen, as `argus
// spawn` draws on, stays there. Without AltScreen, the attached terminal
// follows the block back to the main screen.
func TestAttachKeepsAltScreen(t *testing.T) {
	const altEnd = `printf '\033[?1049halt'; sleep 0.2; printf '\033[?1049ldone'`
	for _, c := range []struct {
		name, script string
		altScreen    bool
	}{
		{"full reset", `printf '\033cdone'`, true},
		{"split full reset", `printf 'a\033'; sleep 0.3; printf 'cdone'`, true},
		{"alt screen end", altEnd, true},
		{"alt screen end without AltScreen", altEnd, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, sock := privateMux(t, nil)
			block := newBlock(t, m, `stty -echo; printf ready; read l; `+c.script+`; cat`, 80, 24)
			r := startAttachWith(t, sock, block, 80, 24, AttachOptions{Focus: true, AltScreen: c.altScreen})
			r.waitText(t, "ready", func(s string) bool { return strings.Contains(s, "ready") })
			if c.altScreen {
				// The block waits for input: the alternate screen goes after
				// the first redraw, as if `argus spawn` wrote it before Attach.
				_, _ = r.out.Write([]byte(ansi.SetModeAltScreenSaveCursor))
			}
			if _, err := io.WriteString(r.in, "go\r"); err != nil {
				t.Fatal(err)
			}
			r.waitText(t, "the output after the switch", func(s string) bool { return strings.Contains(s, "done") })
			if got := r.out.altScreen(); got != c.altScreen {
				t.Errorf("alternate screen %v, want %v: %q", got, c.altScreen, r.out.bytes())
			}
			if !r.out.focusReporting() {
				t.Errorf("focus reporting is off: %q", r.out.bytes())
			}
		})
	}
}

// TestAttachPassesFocusToFocusingBlock checks that a block that turned on
// focus reporting gets the focus reports.
func TestAttachPassesFocusToFocusingBlock(t *testing.T) {
	m, sock := privateMux(t, nil)
	block := newBlock(t, m, `stty -echo; printf 'ready\033[?1004h'; cat -v`, 80, 24)
	r := startAttach(t, sock, block, 80, 24)
	r.waitText(t, "ready", func(s string) bool { return strings.Contains(s, "ready") })
	waitFor(t, "focus reporting on", func() bool { return r.out.focusReporting() })
	if _, err := io.WriteString(r.in, "\x1b[Ozz\r"); err != nil {
		t.Fatal(err)
	}
	r.waitText(t, "the echo of the focus-out", func(s string) bool { return strings.Contains(s, "^[[Ozz") })
}

// TestAttachBlockEndsInSetup checks a block that closes after Attach read its
// state, before the data connection: Attach returns its end, not the error of
// the next call.
func TestAttachBlockEndsInSetup(t *testing.T) {
	m, sock := privateMux(t, nil)
	block := newBlock(t, m, "cat", 80, 24)
	afterProcessRead = func() {
		if err := m.KillPane(context.Background(), block); err != nil {
			t.Error(err)
		}
		waitFor(t, "the block to close", func() bool {
			m.dropPanes()
			panes, err := m.ListPanes(context.Background())
			return err == nil && !slices.ContainsFunc(panes, func(p mux.Pane) bool { return p.PaneID == block })
		})
	}
	t.Cleanup(func() { afterProcessRead = nil })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	code, err := Attach(ctx, AttachOptions{Socket: sock, Block: block, In: strings.NewReader(""), Out: io.Discard})
	if err != nil {
		t.Fatalf("Attach: got (%d, %v), want the end of the block", code, err)
	}
}

// TestAttachLeaveKeepsOtherSize checks that Attach does not give the block
// its kept size when another client took the block and resized it since, as
// a node view does to an `argus spawn` of the same block.
func TestAttachLeaveKeepsOtherSize(t *testing.T) {
	m, sock := privateMux(t, nil)
	block := newBlock(t, m, "cat", 80, 24)
	r := startAttach(t, sock, block, 100, 30)
	waitBlockSize(t, m, block, 100, 30)
	takeBlock(t, sock, block, 60, 10)
	waitBlockSize(t, m, block, 60, 10)
	r.cancel()
	if code, err := r.wait(t); code != 0 || err != nil {
		t.Fatalf("Attach: got (%d, %v), want (0, nil)", code, err)
	}
	if c, rows := blockSize(t, m, block); c != 60 || rows != 10 {
		t.Fatalf("block size after Attach: got %d×%d, want the other client's 60×10", c, rows)
	}
}

// dataDropProxy passes the connections to a Rex server on its own socket. It
// passes the data connections whose number (from 1) is good, and closes them
// after goodFor; it closes the others as soon as it accepts them.
type dataDropProxy struct {
	sock     string
	upstream string
	good     func(n int64) bool
	goodFor  time.Duration
	dials    atomic.Int64
}

func startDataDropProxy(t *testing.T, upstream string, good func(n int64) bool, goodFor time.Duration) *dataDropProxy {
	t.Helper()
	p := &dataDropProxy{sock: filepath.Join(shortDir(t), "proxy.sock"), upstream: upstream, good: good, goodFor: goodFor}
	l, err := net.Listen("unix", p.sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go p.serve(c)
		}
	}()
	return p
}

func (p *dataDropProxy) serve(c net.Conn) {
	defer c.Close()
	br := bufio.NewReader(c)
	line, err := br.ReadString('\n')
	if err != nil {
		return
	}
	data := strings.Contains(line, " /api/data ")
	if data && !p.good(p.dials.Add(1)) {
		return
	}
	up, err := net.Dial("unix", p.upstream)
	if err != nil {
		return
	}
	defer up.Close()
	if data {
		// Both ends, so the server sees the drop too.
		time.AfterFunc(p.goodFor, func() { _ = c.Close(); _ = up.Close() })
	}
	if _, err := io.WriteString(up, line); err != nil {
		return
	}
	go func() { _, _ = io.Copy(up, br) }()
	_, _ = io.Copy(c, up)
}

// setReconnectWaits sets reconnectWait and maxReconnectWait for the test.
func setReconnectWaits(t *testing.T, first, most time.Duration) {
	t.Helper()
	prevFirst, prevMost := reconnectWait, maxReconnectWait
	reconnectWait, maxReconnectWait = first, most
	t.Cleanup(func() { reconnectWait, maxReconnectWait = prevFirst, prevMost })
}

// TestAttachReconnect checks that Attach waits longer before each try to open
// a new data connection and stops after maxReconnects failed tries in a row.
// A data connection that drops before maxReconnectWait counts as a failed
// try; one that stays up longer starts the count anew.
func TestAttachReconnect(t *testing.T) {
	const (
		first   = 10 * time.Millisecond
		most    = 80 * time.Millisecond
		goodFor = 100 * time.Millisecond // over most: a good connection
	)
	tests := []struct {
		name    string
		good    func(n int64) bool
		goodFor time.Duration
		dials   int64
		minTime time.Duration
	}{
		{
			// The good first, then maxReconnects failed. 100ms of the good
			// connection, then 10+20+40+80+80ms of waits.
			name: "stops", good: func(n int64) bool { return n == 1 }, goodFor: goodFor,
			dials: 1 + maxReconnects, minTime: 300 * time.Millisecond,
		},
		{
			// The good first, a failed try, the good third, then
			// maxReconnects failed.
			name: "resets", good: func(n int64) bool { return n == 1 || n == 3 }, goodFor: goodFor,
			dials: 3 + maxReconnects,
		},
		{
			// Each connection gets the snapshot and drops before most, then
			// 20+40+80+80ms of waits.
			name: "drops right after the snapshot", good: func(int64) bool { return true }, goodFor: 20 * time.Millisecond,
			dials: maxReconnects, minTime: 200 * time.Millisecond,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setReconnectWaits(t, first, most)
			setEndWait(t, 50*time.Millisecond)
			m, sock := privateMux(t, nil)
			block := newBlock(t, m, "cat", 80, 24)
			p := startDataDropProxy(t, sock, tt.good, tt.goodFor)
			start := time.Now()
			r := startAttach(t, p.sock, block, 80, 24)
			_, err := r.wait(t)
			if err == nil || !strings.Contains(err.Error(), "no data connection") {
				t.Fatalf("Attach: got %v, want the reconnect error", err)
			}
			if got := p.dials.Load(); got != tt.dials {
				t.Errorf("data connections: got %d, want %d", got, tt.dials)
			}
			if el := time.Since(start); el < tt.minTime {
				t.Errorf("Attach stopped after %v, want the waits between tries", el)
			}
		})
	}
}
