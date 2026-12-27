package node

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// Stop cancels running work, waits for it, and refuses work after it.
func TestBackgroundStopWaitsAndCancels(t *testing.T) {
	var b background
	started := make(chan struct{})
	var ended atomic.Bool
	b.Go(func(ctx context.Context) {
		close(started)
		<-ctx.Done()
		ended.Store(true)
	})
	<-started
	b.Stop()
	if !ended.Load() {
		t.Fatal("Stop returned before the work ended")
	}
	ran := false
	b.Go(func(context.Context) { ran = true })
	b.Stop()
	if ran {
		t.Fatal("work started after Stop")
	}
}

// TestSerialCoalesces checks that calls during a run add one run, not one each,
// and that runs never overlap.
func TestSerialCoalesces(t *testing.T) {
	var b background
	var s serial
	release := make(chan struct{})
	started := make(chan struct{}, 10)
	var runs, active, maxActive atomic.Int32
	f := func(context.Context) {
		if n := active.Add(1); n > maxActive.Load() {
			maxActive.Store(n)
		}
		runs.Add(1)
		started <- struct{}{}
		<-release
		active.Add(-1)
	}
	s.Go(&b, f)
	<-started
	for range 5 {
		s.Go(&b, f)
	}
	close(release)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("no second run for the calls during the first")
	}
	time.Sleep(50 * time.Millisecond) // a third run would start here
	b.Stop()
	if got := runs.Load(); got != 2 {
		t.Fatalf("runs = %d, want 2: one run, and one more for the calls during it", got)
	}
	if maxActive.Load() != 1 {
		t.Fatalf("runs overlapped: %d at once", maxActive.Load())
	}
}
