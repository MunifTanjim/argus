package node

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/MunifTanjim/argus/internal/config"
	"github.com/MunifTanjim/argus/internal/tmux/tmuxtest"
)

func TestMain(m *testing.M) {
	cleanupTmux := tmuxtest.Isolate()
	// Keep tests off the real data and runtime dirs (uploads, etc.).
	dir, err := os.MkdirTemp("", "argus-node-test-")
	if err != nil {
		panic(err)
	}
	config.DataDir = dir
	config.RuntimeDir = filepath.Join(dir, "run")
	code := m.Run()
	os.RemoveAll(dir)
	cleanupTmux()
	os.Exit(code)
}
