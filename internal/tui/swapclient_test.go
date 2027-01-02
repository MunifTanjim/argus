package tui

import (
	"sync"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/client"
	"github.com/MunifTanjim/argus/internal/screenview"
)

type swapFakeClient struct {
	events      chan api.Notification
	states      chan bool
	paths       chan client.NodePath
	vias        map[string]string
	quarantined bool

	mu     sync.Mutex
	calls  []string
	closed bool
}

func newSwapFakeClient(quarantined bool) *swapFakeClient {
	return &swapFakeClient{
		events:      make(chan api.Notification, 4),
		states:      make(chan bool, 4),
		paths:       make(chan client.NodePath, 4),
		quarantined: quarantined,
	}
}

func (c *swapFakeClient) Call(method string, _, _ any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, method)
	return nil
}
func (c *swapFakeClient) Events() <-chan api.Notification { return c.events }
func (c *swapFakeClient) States() <-chan bool             { return c.states }
func (c *swapFakeClient) Reconnect()                      {}
func (c *swapFakeClient) Quarantined() bool               { return c.quarantined }
func (c *swapFakeClient) Paths() <-chan client.NodePath   { return c.paths }
func (c *swapFakeClient) NodeVias() map[string]string     { return c.vias }
func (c *swapFakeClient) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	return nil
}

func (c *swapFakeClient) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

func (c *swapFakeClient) callLog() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.calls...)
}

func TestSwapClientForwardsTheNewClientAfterASwap(t *testing.T) {
	old, next := newSwapFakeClient(false), newSwapFakeClient(false)
	s := newSwapClient(old)
	defer s.Close()

	old.events <- api.Notification{Method: "before"}
	select {
	case ev := <-s.Events():
		if ev.Method != "before" {
			t.Fatalf("got %q, want before", ev.Method)
		}
	case <-time.After(time.Second):
		t.Fatal("old client's event was not forwarded before the swap")
	}

	s.swap(next)
	old.events <- api.Notification{Method: "old"}
	next.events <- api.Notification{Method: "new"}

	select {
	case ev := <-s.Events():
		if ev.Method != "new" {
			t.Fatalf("got %q, want new", ev.Method)
		}
	case <-time.After(time.Second):
		t.Fatal("new client's event was not forwarded")
	}
	select {
	case ev := <-s.Events():
		t.Fatalf("unexpected event %q after the swap", ev.Method)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestSwapClientClosesTheOldClientAndReportsConnected(t *testing.T) {
	old, next := newSwapFakeClient(false), newSwapFakeClient(false)
	s := newSwapClient(old)
	defer s.Close()

	s.swap(next)
	if !old.isClosed() {
		t.Fatal("old client was not closed")
	}
	select {
	case connected := <-s.States():
		if !connected {
			t.Fatal("got connected=false after the swap, want true")
		}
	case <-time.After(time.Second):
		t.Fatal("no state after the swap")
	}
}

func TestSwapClientCallsAndQuarantineUseTheCurrentClient(t *testing.T) {
	old, next := newSwapFakeClient(true), newSwapFakeClient(false)
	s := newSwapClient(old)
	defer s.Close()

	if !s.Quarantined() {
		t.Fatal("Quarantined() = false before the swap, want true")
	}
	s.swap(next)
	if s.Quarantined() {
		t.Fatal("Quarantined() = true after the swap, want false")
	}
	if err := s.Call("ping", nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := next.callLog(); len(got) != 1 || got[0] != "ping" {
		t.Fatalf("new client calls = %v, want [ping]", got)
	}
	if got := old.callLog(); len(got) != 0 {
		t.Fatalf("old client calls = %v, want none", got)
	}
}

func TestSwapClientConcurrentCallsDuringSwap(t *testing.T) {
	s := newSwapClient(newSwapFakeClient(false))
	defer s.Close()

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				_ = s.Call("ping", nil, nil)
				_ = s.Quarantined()
			}
		}()
	}
	go func() {
		for range s.States() {
		}
	}()
	for range 5 {
		s.swap(newSwapFakeClient(false))
	}
	wg.Wait()
}

func TestSwapClientEndsForwardingWhenTheInnerEventsClose(t *testing.T) {
	c := newSwapFakeClient(false)
	s := newSwapClient(c)
	close(c.events)
	select {
	case ev, ok := <-s.Events():
		t.Fatalf("Events() yielded %v (ok=%v) after the inner events closed", ev, ok)
	case <-time.After(50 * time.Millisecond):
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, ok := <-s.Events(); ok {
		t.Fatal("Events() still open after Close")
	}
}

func TestSwapClientLatestInnerStateWinsOverThePendingConnected(t *testing.T) {
	old, next := newSwapFakeClient(false), newSwapFakeClient(false)
	s := newSwapClient(old)
	defer s.Close()

	s.swap(next)
	next.states <- false
	deadline := time.Now().Add(time.Second)
	for len(next.states) > 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if len(next.states) > 0 {
		t.Fatal("the forwarder did not take the inner state")
	}

	select {
	case st := <-s.States():
		if st {
			t.Fatal("got the post-swap true, want the newer inner false")
		}
	case <-time.After(time.Second):
		t.Fatal("no state after the swap")
	}
	select {
	case st := <-s.States():
		t.Fatalf("got a second state %v, want one", st)
	case <-time.After(50 * time.Millisecond):
	}
}

// swapAsyncFakeClient records which of Call and CallAsync ran.
type swapAsyncFakeClient struct {
	*swapFakeClient
	async []string
}

func (c *swapAsyncFakeClient) CallAsync(method string, _ any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.async = append(c.async, method)
	return nil
}

func TestSwapClientCallAsyncUsesCurrentClient(t *testing.T) {
	c := &swapAsyncFakeClient{swapFakeClient: newSwapFakeClient(false)}
	s := newSwapClient(c)
	defer s.Close()
	s.CallAsync(api.MethodTerminalInput, api.TerminalInputParams{TermID: "t1"})
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.async) != 1 || len(c.calls) != 0 {
		t.Fatalf("async = %v, calls = %v, want one CallAsync and no Call", c.async, c.calls)
	}
}

func TestSwapClientCallAsyncFallsBackToCall(t *testing.T) {
	c := newSwapFakeClient(false)
	s := newSwapClient(c)
	defer s.Close()
	if err := s.CallAsync(api.MethodTerminalInput, api.TerminalInputParams{TermID: "t1"}); err != nil {
		t.Fatalf("CallAsync: %v", err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.calls) != 1 || c.calls[0] != api.MethodTerminalInput {
		t.Fatalf("calls = %v, want [%s]", c.calls, api.MethodTerminalInput)
	}
}

// Links signals each path the current client reports, and NodeVias reads
// the current client's state, so a swap drops the old client's links.
func TestSwapClientReportsTheCurrentClientsLinks(t *testing.T) {
	old, next := newSwapFakeClient(false), newSwapFakeClient(false)
	old.vias = map[string]string{"n1": "tcp"}
	next.vias = map[string]string{"n2": "gateway"}
	s := newSwapClient(old)
	defer s.Close()
	recv := func() {
		t.Helper()
		select {
		case <-s.Links():
		case <-time.After(time.Second):
			t.Fatal("no link change")
		}
	}

	old.paths <- client.NodePath{NodeID: "n1", Via: "tcp"}
	recv()
	if v := s.NodeVias(); v["n1"] != "tcp" || len(v) != 1 {
		t.Fatalf("vias = %v", v)
	}
	s.swap(next)
	if v := s.NodeVias(); v["n2"] != "gateway" || len(v) != 1 {
		t.Fatalf("vias after swap = %v", v)
	}
	next.paths <- client.NodePath{NodeID: "n2", Via: "gateway"}
	recv()
}

// swapLinkedClient reports a link identity.
type swapLinkedClient struct {
	*swapFakeClient
	id string
	ok bool
}

func (c swapLinkedClient) LinkID(string) (string, bool) { return c.id, c.ok }

func TestSwapClientLinkIDUsesTheCurrentClient(t *testing.T) {
	plain := newSwapFakeClient(false)
	s := newSwapClient(plain)
	defer s.Close()
	if id, ok := s.LinkID("n1"); id != "" || !ok {
		t.Fatalf("LinkID without an identity = %q, %v; want \"\", true", id, ok)
	}
	s.swap(swapLinkedClient{newSwapFakeClient(false), "7", true})
	if id, ok := s.LinkID("n1"); id != "7" || !ok {
		t.Fatalf("LinkID = %q, %v; want 7, true", id, ok)
	}
	s.swap(swapLinkedClient{newSwapFakeClient(false), "", false})
	if _, ok := s.LinkID("n1"); ok {
		t.Fatal("LinkID without a link = true")
	}
}

// inlineSwapFakeClient is a swapFakeClient that can call inline.
type inlineSwapFakeClient struct{ *swapFakeClient }

func (c inlineSwapFakeClient) CallInline(method string, params, out any, inline func(error)) error {
	err := c.Call(method, params, out)
	inline(err)
	return err
}

// A swapClient can show screens only while its current client can.
func TestSwapClientInlineFollowsTheCurrentClient(t *testing.T) {
	plain := newSwapClient(newSwapFakeClient(false))
	defer plain.Close()
	if _, ok := inlineCallerOf(plain); ok {
		t.Fatal("swapClient over a client without CallInline is an InlineCaller")
	}
	if err := plain.CallInline(api.MethodScreenOpen, nil, nil, func(error) { t.Error("inline ran") }); err != screenview.ErrNoInlineCall {
		t.Fatalf("CallInline err = %v, want ErrNoInlineCall", err)
	}

	fc := inlineSwapFakeClient{newSwapFakeClient(false)}
	s := newSwapClient(fc)
	defer s.Close()
	ic, ok := inlineCallerOf(s)
	if !ok || ic != s {
		t.Fatalf("inlineCallerOf = %v, %v, want the swapClient", ic, ok)
	}
	ran := false
	if err := ic.CallInline(api.MethodScreenOpen, nil, nil, func(error) { ran = true }); err != nil || !ran {
		t.Fatalf("CallInline: err %v, inline ran %v", err, ran)
	}
	if got := fc.callLog(); len(got) != 1 || got[0] != api.MethodScreenOpen {
		t.Fatalf("calls %v, want screen.open on the current client", got)
	}
}
