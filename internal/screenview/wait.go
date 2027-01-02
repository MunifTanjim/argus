package screenview

import (
	"errors"
	"syscall"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/client"
)

// DirectWait is how long a screen open waits for a node's direct link. A
// client opens each node on the gateway and then tries a direct link at once,
// in the background.
const DirectWait = 10 * time.Second

// directPoll is how often WaitDirect reads the client's links.
var directPoll = 50 * time.Millisecond

// failureSource is a client that reports why each node on the relay has no
// direct link.
type failureSource interface {
	LinkFailures() map[string]client.LinkFailure
}

// NeedsDirectError is api.ErrScreenNeedsDirect with the client's reason for
// the node's last failed direct link, when it has one.
type NeedsDirectError struct{ Reason string }

func (e *NeedsDirectError) Error() string {
	if e.Reason == "" {
		return api.ErrScreenNeedsDirect.Error()
	}
	return api.ErrScreenNeedsDirect.Error() + ": " + e.Reason
}

func (e *NeedsDirectError) Unwrap() error { return api.ErrScreenNeedsDirect }

// NeedsDirectReason is the client's reason in err, a NeedsDirectError, or "".
func NeedsDirectReason(err error) string {
	if e, ok := errors.AsType[*NeedsDirectError](err); ok {
		return e.Reason
	}
	return ""
}

// NotConnectedError is why a client has no link to a node at all: it does
// not open the node (offline, or excluded by trust), or its link is down.
type NotConnectedError struct{ Reason string }

func (e *NotConnectedError) Error() string {
	if e.Reason == "" {
		return "the node is not connected"
	}
	return "the node is not connected: " + e.Reason
}

// p2pOffReason is why a client with p2p off has no direct link.
const p2pOffReason = "direct links are off (p2p.enabled)"

// triedSource is a client that reports whether a node's first direct-link
// attempt, over every path, has finished.
type triedSource interface {
	UpgradeTried(nodeID string) bool
}

// p2pSource is a client that reports whether its direct links are on.
type p2pSource interface {
	P2PEnabled() bool
}

// KnownNoDirect returns the NeedsDirectError that waiting for client c's
// direct link to nodeID would end with, when c already knows it: the link is
// not direct, and c has p2p off, or c has a failure for the node and has
// finished the node's first attempt. The next attempt comes only after the
// client's retry backoff, longer than any wait here. Otherwise it returns
// nil. It does not block. An empty nodeID names the only node.
func KnownNoDirect(c any, nodeID string) error {
	if Direct(c, nodeID) {
		return nil
	}
	if ps, ok := c.(p2pSource); ok && !ps.P2PEnabled() {
		return &NeedsDirectError{Reason: p2pOffReason}
	}
	nodeID = soleNode(c, nodeID)
	reason, failed := linkFailure(c, nodeID)
	if !failed {
		return nil
	}
	// An ssh failure is recorded before the same attempt tries tcp.
	if ts, ok := c.(triedSource); ok && !ts.UpgradeTried(nodeID) {
		return nil
	}
	return &NeedsDirectError{Reason: reason}
}

// WaitDirect waits up to timeout for client c's link to nodeID to be direct,
// by the rule of Direct. It returns at once when the link is direct, and
// fails at once with KnownNoDirect's error. After timeout it fails with a
// NotConnectedError when c has no link to the node at all, else with a
// NeedsDirectError. An empty nodeID names the only node. It blocks, so never
// call it on the TUI's event goroutine.
func WaitDirect(c any, nodeID string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if Direct(c, nodeID) {
			return nil
		}
		if err := KnownNoDirect(c, nodeID); err != nil {
			return err
		}
		left := time.Until(deadline)
		if left <= 0 {
			if !Linked(c, nodeID) {
				return &NotConnectedError{}
			}
			return &NeedsDirectError{}
		}
		time.Sleep(min(directPoll, left))
	}
}

// soleNode is nodeID, or for an empty nodeID the only node client c has a
// link to.
func soleNode(c any, nodeID string) string {
	if nodeID != "" {
		return nodeID
	}
	if vs, ok := c.(viaSource); ok {
		if vias := vs.NodeVias(); len(vias) == 1 {
			for id := range vias {
				return id
			}
		}
	}
	return nodeID
}

// Linked reports whether client c has a link to nodeID, direct or not. A
// client that reports no links is on the local socket. An empty nodeID names
// the only node.
func Linked(c any, nodeID string) bool {
	vs, ok := c.(viaSource)
	if !ok {
		return true
	}
	vias := vs.NodeVias()
	if vias == nil {
		return true
	}
	_, ok = vias[soleNode(c, nodeID)]
	return ok
}

// linkFailure is why client c reports nodeID without a direct link.
func linkFailure(c any, nodeID string) (string, bool) {
	fs, ok := c.(failureSource)
	if !ok {
		return "", false
	}
	f, ok := fs.LinkFailures()[nodeID]
	return f.Reason, ok
}

// LocalFailure is err, the error of a dial or node.identify on this
// machine's socket, when it says the local node failed. It is nil when no
// node runs there: no socket file, or nothing listening on it.
func LocalFailure(err error) error {
	if err == nil || errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) {
		return nil
	}
	return err
}
