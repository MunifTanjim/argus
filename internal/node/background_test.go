package node

import (
	"context"
	"sync/atomic"
	"testing"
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
