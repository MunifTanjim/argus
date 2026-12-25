package tui

import (
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// Loads requested while one runs fold into one rerun, which delivers the
// result; the others deliver nothing.
func TestLoadCoalescerFoldsConcurrentLoads(t *testing.T) {
	var c loadCoalescer
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	load := func() tea.Msg {
		if calls.Add(1) == 1 {
			close(started)
			<-release
		}
		return calls.Load()
	}
	first := make(chan tea.Msg, 1)
	go func() { first <- c.run(load) }()
	<-started
	for range 5 {
		if msg := c.run(load); msg != nil {
			t.Fatalf("a folded load delivered %v", msg)
		}
	}
	close(release)
	if msg := <-first; msg != int32(2) {
		t.Fatalf("delivered %v, want the rerun's result 2", msg)
	}
	if n := calls.Load(); n != 2 {
		t.Fatalf("loads = %d, want 2", n)
	}
}
