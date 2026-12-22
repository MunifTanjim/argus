package node

import (
	"context"
	"runtime"
	"strings"
	"testing"

	"github.com/MunifTanjim/argus/internal/adapter/claudecode"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/tmux"
)

// discovererPumps counts the running codex and opencode event pumps.
func discovererPumps() int {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	count := 0
	for _, g := range strings.Split(string(buf), "\n\n") {
		if strings.Contains(g, "codex.(*discoverer).runPump") || strings.Contains(g, "opencode.(*discoverer).runEventPump") {
			count++
		}
	}
	return count
}

// A stopped node leaves no discoverer pump running.
func TestRunStopsDiscovererPumps(t *testing.T) {
	restorePS := claudecode.SetRunPSForTest(func() (string, error) { return "", nil })
	t.Cleanup(restorePS)
	before := discovererPumps()

	d := newNode(map[session.TmuxServer]*tmux.Client{
		session.TmuxServerArgus: newTestClient(t),
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx, shortSocket(t)) }()
	// The startup scan starts both pumps.
	waitFor(t, func() bool { return discovererPumps() == before+2 })

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run: %v", err)
	}
	if n := discovererPumps(); n != before {
		t.Fatalf("%d discoverer pumps still running after the node stopped, want %d", n, before)
	}
}
