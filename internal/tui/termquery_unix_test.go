//go:build darwin || linux || freebsd || netbsd || openbsd

package tui

import (
	"io"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/charmbracelet/colorprofile"
	"github.com/creack/pty"
)

func newPipe(t *testing.T) (r, w *os.File) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close(); w.Close() })
	return r, w
}

func TestFdReaderQueryReturnsReplies(t *testing.T) {
	r, w := newPipe(t)
	go func() {
		time.Sleep(20 * time.Millisecond)
		io.WriteString(w, allReplies())
	}()
	before := runtime.NumGoroutine()
	p := queryTerminal(fdReader{fd: int(r.Fd())}, io.Discard, 200*time.Millisecond)
	if !p.complete() {
		t.Fatalf("incomplete: %+v", p)
	}
	waitGoroutines(t, before)
}

func TestFdReaderQueryTimeout(t *testing.T) {
	r, _ := newPipe(t)
	start := time.Now()
	p := queryTerminal(fdReader{fd: int(r.Fd())}, io.Discard, 200*time.Millisecond)
	d := time.Since(start)
	if d < 190*time.Millisecond || d > 400*time.Millisecond {
		t.Fatalf("took %v", d)
	}
	if !p.equal(termPalette{}) {
		t.Fatalf("not empty: %+v", p)
	}
}

func TestFdReaderLeavesNoPendingRead(t *testing.T) {
	r, w := newPipe(t)
	before := runtime.NumGoroutine()
	queryTerminal(fdReader{fd: int(r.Fd())}, io.Discard, 50*time.Millisecond)
	waitGoroutines(t, before)

	// Bytes written after the query returns must still be readable here.
	io.WriteString(w, "late")
	buf := make([]byte, 8)
	n, err := r.Read(buf)
	if err != nil || string(buf[:n]) != "late" {
		t.Fatalf("read %q, %v", buf[:n], err)
	}
}

func TestFdReaderReadTimeout(t *testing.T) {
	r, w := newPipe(t)
	fr := fdReader{fd: int(r.Fd())}
	buf := make([]byte, 8)
	if _, err := fr.ReadTimeout(buf, 20*time.Millisecond); err != errReadTimeout {
		t.Fatalf("err = %v", err)
	}
	io.WriteString(w, "ab")
	if n, err := fr.ReadTimeout(buf, time.Second); err != nil || string(buf[:n]) != "ab" {
		t.Fatalf("got %q, %v", buf[:n], err)
	}
}

func waitGoroutines(t *testing.T, before int) {
	t.Helper()
	for i := 0; i < 20; i++ {
		if runtime.NumGoroutine() <= before {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("goroutines: %d > %d", runtime.NumGoroutine(), before)
}

func TestDrainRepliesStopsAfterIdle(t *testing.T) {
	r, w := newPipe(t)
	io.WriteString(w, "late reply")
	start := time.Now()
	drainReplies(fdReader{fd: int(r.Fd())}, 20*time.Millisecond, time.Second)
	if d := time.Since(start); d < 20*time.Millisecond || d > 200*time.Millisecond {
		t.Fatalf("took %v", d)
	}
	io.WriteString(w, "x")
	buf := make([]byte, 4)
	if n, _ := r.Read(buf); string(buf[:n]) != "x" {
		t.Fatalf("drain left or lost bytes: %q", buf[:n])
	}
}

func TestDrainRepliesStopsAtCap(t *testing.T) {
	r, w := newPipe(t)
	stop := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		for {
			select {
			case <-stop:
				return
			default:
				w.Write([]byte("k"))
				time.Sleep(5 * time.Millisecond)
			}
		}
	}()
	start := time.Now()
	drainReplies(fdReader{fd: int(r.Fd())}, 20*time.Millisecond, 100*time.Millisecond)
	d := time.Since(start)
	close(stop)
	<-finished
	if d < 90*time.Millisecond || d > 300*time.Millisecond {
		t.Fatalf("took %v", d)
	}
}

func TestDrainRepliesReturnsOnEOF(t *testing.T) {
	r, w := newPipe(t)
	w.Close()
	start := time.Now()
	drainReplies(fdReader{fd: int(r.Fd())}, time.Second, 5*time.Second)
	if d := time.Since(start); d > 200*time.Millisecond {
		t.Fatalf("took %v", d)
	}
}

// Bubble Tea draws on stdout, so the profile comes from stdout even when
// stderr is redirected to a file.
func TestDetectProfileReadsStdout(t *testing.T) {
	ptm, pts, err := pty.Open()
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	defer ptm.Close()
	defer pts.Close()
	errFile, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	defer errFile.Close()
	t.Setenv("TERM", "xterm-256color")
	stdout, stderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = pts, errFile
	p := detectProfile()
	os.Stdout, os.Stderr = stdout, stderr
	if p == colorprofile.NoTTY {
		t.Errorf("profile = %v with stdout on a tty and stderr in a file", p)
	}
}
