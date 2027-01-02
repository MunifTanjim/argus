package screenview

import (
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
)

type callerFunc func(method string, params, out any) error

func (f callerFunc) Call(m string, p, o any) error { return f(m, p, o) }

func TestBoundedByCutsCalls(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	bounds := map[string]time.Duration{api.MethodScreenClose: 20 * time.Millisecond, api.MethodScreenOpen: 20 * time.Millisecond, api.MethodScreenInput: 20 * time.Millisecond}
	c := BoundedBy(callerFunc(func(string, any, any) error { <-block; return nil }), bounds)
	for _, m := range []string{api.MethodScreenClose, api.MethodScreenOpen, api.MethodScreenInput} {
		start := time.Now()
		if err := c.Call(m, nil, nil); err == nil || time.Since(start) > time.Second {
			t.Fatalf("%s: err %v after %v", m, err, time.Since(start))
		}
	}
}

func TestCallBounds(t *testing.T) {
	b := CallBounds()
	if b[api.MethodScreenClose] != 10*time.Second || b[api.MethodScreenOpen] != 2*time.Minute || b[api.MethodScreenInput] != 30*time.Second || b[api.MethodScreenList] != 30*time.Second ||
		b[api.MethodScreenScreenshot] != 30*time.Second || b[api.MethodScreenStart] != 2*time.Minute {
		t.Fatalf("%v", b)
	}
}

// A slow screen.open within its bound is not cut, and other calls pass through.
func TestBoundedByDoesNotCutSlowOpen(t *testing.T) {
	slow := callerFunc(func(string, any, any) error { time.Sleep(60 * time.Millisecond); return nil })
	c := BoundedBy(slow, map[string]time.Duration{api.MethodScreenClose: 10 * time.Millisecond, api.MethodScreenOpen: time.Second})
	if err := c.Call(api.MethodScreenOpen, nil, nil); err != nil {
		t.Fatalf("screen.open was cut: %v", err)
	}
	if err := c.Call(api.MethodScreenScreenshot, nil, nil); err != nil {
		t.Fatalf("unbounded call was cut: %v", err)
	}
}

// CallBounds leaves an unbounded method to pass straight through.
func TestBoundedPassesUnboundedCalls(t *testing.T) {
	var got string
	c := BoundedBy(callerFunc(func(m string, _, _ any) error { got = m; return nil }), CallBounds())
	if err := c.Call(api.MethodScreenStop, nil, nil); err != nil || got != api.MethodScreenStop {
		t.Fatalf("err %v, method %q", err, got)
	}
}
