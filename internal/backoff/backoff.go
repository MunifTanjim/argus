// Package backoff is the retry wait shared by every reconnect and retry loop.
package backoff

import "time"

// Backoff is a retry wait that doubles from Base up to Max.
type Backoff struct {
	Base, Max time.Duration
	cur       time.Duration
}

// New returns a Backoff from base up to max.
func New(base, max time.Duration) *Backoff { return &Backoff{Base: base, Max: max} }

// Next returns the wait before the next retry and doubles the one after.
func (b *Backoff) Next() time.Duration {
	if b.cur == 0 {
		b.cur = b.Base
	}
	d := b.cur
	b.cur = min(b.cur*2, b.Max)
	return d
}

// Restart makes the next wait Base again.
func (b *Backoff) Restart() { b.cur = 0 }
