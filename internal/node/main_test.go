package node

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/MunifTanjim/argus/internal/config"
)

// tmux runs a pane command through $SHELL. A login zsh still starting when its
// test server dies blocks forever opening the dead pty and leaks it.
func TestMain(m *testing.M) {
	os.Setenv("SHELL", "/bin/sh")
	// Keep tests off the real data and runtime dirs (uploads, etc.).
	dir, err := os.MkdirTemp("", "argus-node-test-")
	if err != nil {
		panic(err)
	}
	config.DataDir = dir
	config.RuntimeDir = filepath.Join(dir, "run")
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
