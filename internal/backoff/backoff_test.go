package backoff

import (
	"slices"
	"testing"
	"time"
)

func TestBackoffDoublesToMaxAndRestarts(t *testing.T) {
	b := New(time.Second, 5*time.Second)
	var got []time.Duration
	for range 5 {
		got = append(got, b.Next())
	}
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 5 * time.Second, 5 * time.Second}
	if !slices.Equal(got, want) {
		t.Fatalf("waits = %v, want %v", got, want)
	}
	b.Restart()
	if d := b.Next(); d != time.Second {
		t.Fatalf("after restart = %v, want 1s", d)
	}
}
