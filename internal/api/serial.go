package api

import "sync"

// Serial runs functions one at a time per key, in the order Go got them.
// Functions for different keys run concurrently. The zero value is ready to
// use.
type Serial struct {
	mu sync.Mutex
	q  map[string][]func() // per key; the head runs while it stays queued
}

// Go runs fn after the functions that Go got before it for key.
func (s *Serial) Go(key string, fn func()) {
	s.mu.Lock()
	if s.q == nil {
		s.q = map[string][]func(){}
	}
	s.q[key] = append(s.q[key], fn)
	idle := len(s.q[key]) == 1
	s.mu.Unlock()
	if !idle {
		return
	}
	go func() {
		next := fn
		for next != nil {
			next()
			s.mu.Lock()
			q := s.q[key]
			q[0] = nil
			q = q[1:]
			next = nil
			if len(q) == 0 {
				delete(s.q, key)
			} else {
				s.q[key] = q
				next = q[0]
			}
			s.mu.Unlock()
		}
	}()
}

// OrderKey says whether a request for method, with params encoded in enc,
// is served in order, and the key it is ordered under: requests with one key
// are served one at a time in the order they arrive.
type OrderKey func(method string, enc Encoding, params []byte) (key string, ok bool)
