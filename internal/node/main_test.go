package node

import (
	"context"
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

// serveNode runs d until ctx ends and makes the test wait for it to stop, so
// its rescans never overlap a later test's package-level seams.
func serveNode(t *testing.T, ctx context.Context, d *Node, socket string) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = d.Run(ctx, socket)
	}()
	t.Cleanup(func() { <-done })
}
