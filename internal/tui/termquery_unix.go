//go:build darwin || linux || freebsd || netbsd || openbsd

package tui

import (
	"io"
	"os"
	"time"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// fdReader reads a file descriptor with select(2) so each read happens only
// when bytes are ready. The Go poller cannot register /dev/tty on macOS, so
// read deadlines are not available.
type fdReader struct{ fd int }

func (r fdReader) ReadTimeout(p []byte, d time.Duration) (int, error) {
	deadline := time.Now().Add(d)
	for {
		var set unix.FdSet
		set.Set(r.fd)
		tv := unix.NsecToTimeval(max(time.Until(deadline), 0).Nanoseconds())
		n, err := unix.Select(r.fd+1, &set, nil, nil, &tv)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return 0, err
		}
		if n == 0 {
			return 0, errReadTimeout
		}
		for {
			m, err := unix.Read(r.fd, p)
			if err == unix.EINTR {
				continue
			}
			if err == nil && m == 0 {
				return 0, io.EOF
			}
			return max(m, 0), err
		}
	}
}

// fdWriter writes a file descriptor with select(2), giving up at the
// deadline so a stalled terminal cannot block startup.
type fdWriter struct {
	fd       int
	deadline time.Time
	err      error // first write error
}

func (w *fdWriter) Write(p []byte) (n int, err error) {
	defer func() {
		if err != nil && w.err == nil {
			w.err = err
		}
	}()
	written := 0
	for written < len(p) {
		var set unix.FdSet
		set.Set(w.fd)
		tv := unix.NsecToTimeval(max(time.Until(w.deadline), 0).Nanoseconds())
		n, err := unix.Select(w.fd+1, nil, &set, nil, &tv)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return written, err
		}
		if n == 0 {
			return written, errWriteTimeout
		}
		m, err := unix.Write(w.fd, p[written:])
		if err == unix.EINTR || err == unix.EAGAIN {
			continue
		}
		if err != nil {
			return written, err
		}
		written += m
	}
	return written, nil
}

// drainReplies discards bytes from r until it has been quiet for idle, the
// reader ends, or limit has passed in total.
func drainReplies(r timedReader, idle, limit time.Duration) {
	deadline := time.Now().Add(limit)
	buf := make([]byte, 1024)
	for {
		wait := min(idle, time.Until(deadline))
		if wait <= 0 {
			return
		}
		if _, err := r.ReadTimeout(buf, wait); err != nil {
			return
		}
	}
}

// queryTTY queries the controlling terminal. It must run before Bubble Tea
// starts. It returns an empty palette on any error. No goroutine reads the
// terminal, and bytes that arrive just after the DA1 reply are discarded, so
// Bubble Tea never sees them as keys.
func queryTTY(timeout time.Duration) termPalette {
	f, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return termPalette{}
	}
	defer f.Close()
	fd := int(f.Fd())
	if fd >= unix.FD_SETSIZE {
		return termPalette{}
	}

	state, err := term.MakeRaw(fd)
	if err != nil {
		return termPalette{}
	}
	defer term.Restore(fd, state)

	r := fdReader{fd: fd}
	w := &fdWriter{fd: fd, deadline: time.Now().Add(timeout)}
	p := queryTerminal(r, w, timeout)
	if w.err != nil {
		return termPalette{}
	}
	drainReplies(r, ttyDrainWindow, ttyDrainMax)
	return p
}
