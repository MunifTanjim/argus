package tui

import (
	"sync"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/client"
	"github.com/MunifTanjim/argus/internal/screenview"
)

// linkSource is a Client with links to nodes to report.
type linkSource interface {
	Paths() <-chan client.NodePath
	NodeVias() map[string]string
}

// failureSource is a Client that reports why nodes have no direct link.
type failureSource interface {
	LinkFailureChanges() <-chan string
	LinkFailures() map[string]client.LinkFailure
}

// swapClient lets the TUI replace its connection while it runs. Events,
// States and Links stay the same channels across swaps; only one forwarder goroutine
// writes to them at a time.
type swapClient struct {
	events chan api.Notification
	states chan bool
	links  chan struct{}

	mu     sync.RWMutex
	cur    Client
	stop   chan struct{}
	done   chan struct{}
	closed bool
}

func newSwapClient(c Client) *swapClient {
	s := &swapClient{
		events: make(chan api.Notification),
		states: make(chan bool),
		links:  make(chan struct{}, 1),
		cur:    c,
	}
	s.forward(c, false)
	return s
}

func (s *swapClient) current() Client {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cur
}

func (s *swapClient) Call(method string, params, out any) error {
	return s.current().Call(method, params, out)
}

// CallInline is CallInline on the current client, which fails when that
// client has none.
func (s *swapClient) CallInline(method string, params, out any, inline func(error)) error {
	ic, ok := inlineCallerOf(s.current())
	if !ok {
		return screenview.ErrNoInlineCall
	}
	return ic.CallInline(method, params, out, inline)
}

// inlineCallerOf is c as an InlineCaller. A swapClient is one only while its
// current client is.
func inlineCallerOf(c Client) (screenview.InlineCaller, bool) {
	if s, ok := c.(*swapClient); ok {
		if _, ok := inlineCallerOf(s.current()); !ok {
			return nil, false
		}
		return s, true
	}
	ic, ok := c.(screenview.InlineCaller)
	return ic, ok
}

// CallAsync sends on the current client without a wait for the reply when it
// can, and else calls it and waits.
func (s *swapClient) CallAsync(method string, params any) error {
	cur := s.current()
	if a, ok := cur.(asyncCaller); ok {
		return a.CallAsync(method, params)
	}
	return cur.Call(method, params, nil)
}

func (s *swapClient) Events() <-chan api.Notification { return s.events }
func (s *swapClient) States() <-chan bool             { return s.states }

// Links signals that a node's link, or why it has no direct link, changed;
// NodeVias and LinkFailures are the state.
func (s *swapClient) Links() <-chan struct{} { return s.links }

// NodeVias returns the link each node uses, or nil when the client has none.
func (s *swapClient) NodeVias() map[string]string {
	if ls, ok := s.current().(linkSource); ok {
		return ls.NodeVias()
	}
	return nil
}

// LinkID returns the current client's identity for its link to nodeID, and
// false when it has no link. A client that reports no identity gives "" and
// true: its links are NodeVias's to judge.
func (s *swapClient) LinkID(nodeID string) (string, bool) {
	if ls, ok := s.current().(interface{ LinkID(string) (string, bool) }); ok {
		return ls.LinkID(nodeID)
	}
	return "", true
}

// LinkFailures returns why each node has no direct link, or nil when the
// client does not report it.
func (s *swapClient) LinkFailures() map[string]client.LinkFailure {
	if fs, ok := s.current().(failureSource); ok {
		return fs.LinkFailures()
	}
	return nil
}

// UpgradeTried reports whether the current client finished nodeID's first
// direct-link attempt; true when it does not report it, so its link failures
// stand alone.
func (s *swapClient) UpgradeTried(nodeID string) bool {
	if ts, ok := s.current().(interface{ UpgradeTried(string) bool }); ok {
		return ts.UpgradeTried(nodeID)
	}
	return true
}

// P2PEnabled reports whether the current client has direct links on; true
// when it does not report it.
func (s *swapClient) P2PEnabled() bool {
	if ps, ok := s.current().(interface{ P2PEnabled() bool }); ok {
		return ps.P2PEnabled()
	}
	return true
}

func (s *swapClient) Reconnect()        { s.current().Reconnect() }
func (s *swapClient) Quarantined() bool { return s.current().Quarantined() }

func (s *swapClient) swap(next Client) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = next.Close()
		return
	}
	old := s.cur
	s.stopForwarding()
	s.cur = next
	s.forward(next, true)
	s.mu.Unlock()
	_ = old.Close()
}

func (s *swapClient) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.stopForwarding()
	cur := s.cur
	s.mu.Unlock()
	close(s.events)
	close(s.states)
	close(s.links)
	return cur.Close()
}

// signalLinks tells the program to read the links again. A signal already
// waiting covers this one: the program reads the state when it takes it.
func (s *swapClient) signalLinks() {
	select {
	case s.links <- struct{}{}:
	default:
	}
}

// stopForwarding must be called with mu held.
func (s *swapClient) stopForwarding() {
	close(s.stop)
	<-s.done
}

// forward must be called with mu held. When connected is set, true is sent on
// States before any later state from c, so the program resyncs after a swap.
func (s *swapClient) forward(c Client, connected bool) {
	stop, done := make(chan struct{}), make(chan struct{})
	s.stop, s.done = stop, done
	go func() {
		defer close(done)
		events, states := c.Events(), c.States()
		var paths <-chan client.NodePath
		if ls, ok := c.(linkSource); ok {
			paths = ls.Paths()
		}
		var fails <-chan string
		if fs, ok := c.(failureSource); ok {
			fails = fs.LinkFailureChanges()
		}
		var out chan bool
		var pending bool
		if connected {
			out, pending = s.states, true
		}
		for {
			select {
			case <-stop:
				return
			case out <- pending:
				out = nil
			case ev, ok := <-events:
				if !ok {
					return
				}
				select {
				case s.events <- ev:
				case <-stop:
					return
				}
			case _, ok := <-paths:
				if !ok {
					paths = nil
					continue
				}
				s.signalLinks()
			case _, ok := <-fails:
				if !ok {
					fails = nil
					continue
				}
				s.signalLinks()
			case st, ok := <-states:
				if !ok {
					return
				}
				if out != nil {
					pending = st
					continue
				}
				select {
				case s.states <- st:
				case <-stop:
					return
				}
			}
		}
	}()
}
