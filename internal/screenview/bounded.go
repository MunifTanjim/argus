package screenview

import (
	"context"
	"fmt"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/util"
)

// LinkRecheck is how often a bridge's owner should call LinkChanged, in case
// the client dropped a path change.
const LinkRecheck = 5 * time.Second

const (
	// closeTimeout bounds the screen.close calls a bridge makes when it shuts
	// down, so a hung node does not hang the shutdown.
	closeTimeout = 10 * time.Second
	// inputTimeout matches the gateway client's timeout; screen.open and
	// screen.start use api.ScreenStartTimeout, as the client does, since they
	// can take a cold serve-sim start.
	inputTimeout = 30 * time.Second
	// listTimeout bounds the screen.list that picks the device to open.
	listTimeout = 30 * time.Second
	// screenshotTimeout bounds argus screen screenshot.
	screenshotTimeout = 30 * time.Second
)

// CallBounds is how long each bounded screen call may take. The local socket
// client has no timeout of its own, so a node that does not reply would block
// Bridge.Close through an in-flight call.
func CallBounds() map[string]time.Duration {
	return map[string]time.Duration{
		api.MethodScreenClose:      closeTimeout,
		api.MethodScreenOpen:       api.ScreenStartTimeout,
		api.MethodScreenInput:      inputTimeout,
		api.MethodScreenList:       listTimeout,
		api.MethodScreenStart:      api.ScreenStartTimeout,
		api.MethodScreenScreenshot: screenshotTimeout,
	}
}

// BoundedBy returns c, failing a call that takes longer than its bound in
// bounds. Other calls pass through. An abandoned call finishes on its own
// goroutine.
func BoundedBy(c Caller, bounds map[string]time.Duration) Caller {
	return boundedCaller{c: c, bounds: bounds}
}

// BoundedInlineBy is BoundedBy for an InlineCaller, whose CallInline is
// bounded the same way. The inline of an abandoned call can still run.
func BoundedInlineBy(c InlineCaller, bounds map[string]time.Duration) InlineCaller {
	return boundedInline{boundedCaller{c: c, bounds: bounds}, c}
}

type boundedCaller struct {
	c      Caller
	bounds map[string]time.Duration
}

func (b boundedCaller) Call(method string, params, out any) error {
	return b.within(method, func() error { return b.c.Call(method, params, out) })
}

// within runs call, failing it when it takes longer than method's bound.
func (b boundedCaller) within(method string, call func() error) error {
	timeout, ok := b.bounds[method]
	if !ok {
		return call()
	}
	// The call's own error is the result, so that the only error CallWithin
	// returns is the timeout.
	err, timedOut := util.CallWithin(context.Background(), timeout, func(context.Context) (error, error) {
		return call(), nil
	})
	if timedOut != nil {
		return fmt.Errorf("%s: no reply within %s", method, timeout)
	}
	return err
}

type boundedInline struct {
	boundedCaller
	ic InlineCaller
}

func (b boundedInline) CallInline(method string, params, out any, inline func(error)) error {
	return b.within(method, func() error { return b.ic.CallInline(method, params, out, inline) })
}
