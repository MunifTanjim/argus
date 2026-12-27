package node

import (
	"os"
	"os/exec"

	"github.com/creack/pty"
)

// startPTY starts cmd attached to a new PTY of the given size and returns the master.
func startPTY(cmd *exec.Cmd, cols, rows int) (*os.File, error) {
	return pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
}

// startReapedPTY is startPTY, and it waits for cmd in the background, so an
// ended attach leaves no zombie.
func startReapedPTY(cmd *exec.Cmd, cols, rows int) (*os.File, error) {
	f, err := startPTY(cmd, cols, rows)
	if err != nil {
		return nil, err
	}
	go func() { _ = cmd.Wait() }()
	return f, nil
}

// resizePTY resizes the PTY master (drives SIGWINCH to the child).
func resizePTY(f *os.File, cols, rows int) error {
	return pty.Setsize(f, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
}
