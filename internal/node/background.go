package node

import (
	"context"
	"sync"
)

// background runs a node's fire-and-forget work (discovery rescans) so that
// stopping the node cancels it and waits for it to end. The zero value is ready.
type background struct {
	mu      sync.Mutex
	ctx     context.Context
	cancel  context.CancelFunc
	stopped bool
	wg      sync.WaitGroup
}

// Go runs f in a goroutine with a context that ends when the node stops. After
// Stop it does nothing.
func (b *background) Go(f func(ctx context.Context)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stopped {
		return
	}
	if b.ctx == nil {
		b.ctx, b.cancel = context.WithCancel(context.Background())
	}
	b.wg.Add(1)
	go func() {
		defer b.wg.Done()
		f(b.ctx)
	}()
}

// Stop cancels the running work and waits for it to end.
func (b *background) Stop() {
	b.mu.Lock()
	b.stopped = true
	if b.cancel != nil {
		b.cancel()
	}
	b.mu.Unlock()
	b.wg.Wait()
}

// serial runs work in the background one run at a time. A call while a run is
// in progress asks for one more run after it, so a burst of calls runs the work
// at most twice and never in parallel. The zero value is ready.
type serial struct {
	mu      sync.Mutex
	running bool
	again   bool
}

// Go runs f on b, or, when f already runs, runs it once more after that run.
func (s *serial) Go(b *background, f func(ctx context.Context)) {
	s.mu.Lock()
	if s.running {
		s.again = true
		s.mu.Unlock()
		return
	}
	s.running = true
	s.mu.Unlock()
	b.Go(func(ctx context.Context) {
		for {
			f(ctx)
			s.mu.Lock()
			if !s.again || ctx.Err() != nil {
				s.running, s.again = false, false
				s.mu.Unlock()
				return
			}
			s.again = false
			s.mu.Unlock()
		}
	})
}
