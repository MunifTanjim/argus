package util

import (
	"context"
	"testing"
	"time"
)

func TestCallWithinReturnsOnTimeout(t *testing.T) {
	start := time.Now()
	_, err := CallWithin(t.Context(), 50*time.Millisecond, func(ctx context.Context) (int, error) {
		select {}
	})
	if err == nil || time.Since(start) > time.Second {
		t.Fatalf("err = %v after %s", err, time.Since(start))
	}
	v, err := CallWithin(t.Context(), time.Second, func(context.Context) (int, error) { return 7, nil })
	if err != nil || v != 7 {
		t.Fatalf("v = %d err = %v", v, err)
	}
}
