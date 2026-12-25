package client

import (
	"time"

	"github.com/MunifTanjim/argus/internal/tailnet"
)

// testHooks lets a test watch and steer one client. The zero value is the
// production behaviour. A test sets them before the client does the work
// they hook.
type testHooks struct {
	// maxHeldBytes, when > 0, replaces maxHeldBytes.
	maxHeldBytes int
	// beforeHoldOverflowed runs before a hold overflow is handled.
	beforeHoldOverflowed func()
	// beforeOverflowLoss runs once a hold overflow was found to lose the
	// node's session, before the node is lost.
	beforeOverflowLoss func()
	// beforeListFresh runs before a refused resume's list.
	beforeListFresh func(nodeID string)
	// beforeOpenIdentify runs before an opening node's identify is sent.
	beforeOpenIdentify func(nodeID string)
	// openWait, when > 0, replaces callTimeout as how long a call waits for
	// a node still opening.
	openWait time.Duration
	// afterOpenRelay runs once an open's relay is up, before the open
	// reports it.
	afterOpenRelay func(nodeID string)
	// upgradeTry runs as an upgrade attempt starts; the func it returns runs
	// as the attempt ends.
	upgradeTry func(nodeID string) func()
	// afterInputPick runs once an input call has picked its link.
	afterInputPick func(nodeID string)
	// beforePriorInputWait runs before an input call waits for the input of
	// the session a refused resume replaced.
	beforePriorInputWait func(nodeID string)
	// watcher, when set, returns the tailscaled watched for network
	// changes in place of the system's; nil from it watches none.
	watcher func() tailnet.Watcher
}

// heldLimit is the most a link holds before its hold overflows.
func (m *E2EClient) heldLimit() int {
	if m.hooks.maxHeldBytes > 0 {
		return m.hooks.maxHeldBytes
	}
	return maxHeldBytes
}

// callHook runs hook with nodeID when set.
func callHook(hook func(string), nodeID string) {
	if hook != nil {
		hook(nodeID)
	}
}
