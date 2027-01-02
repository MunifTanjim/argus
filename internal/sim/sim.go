// Package sim serves the simulator devices of a node through connectors, one
// per platform. The Manager routes each device to its connector and holds the
// leases that keep a device's screen server running. A connector translates
// its devices into Argus's stream and input formats, defined in package api.
package sim

import (
	"context"
	"errors"

	"github.com/MunifTanjim/argus/internal/api"
)

var (
	// ErrUnknownDevice is returned for a device id that no connector lists.
	ErrUnknownDevice = errors.New("unknown simulator")
	// ErrNotBooted is returned by Open for a device that is not booted. Start
	// boots a device; Open does not.
	ErrNotBooted = errors.New("simulator not booted")
	// ErrInputRefused is returned by Stream.Input for a message AllowedInput
	// refuses.
	ErrInputRefused = errors.New("sim: input refused")
	// ErrUpstreamGone is the Stream.Err value when the device's screen server
	// went away.
	ErrUpstreamGone = errors.New("sim: screen server is gone")
)

// Frame is one stream frame in Argus's format: byte 0 is one of the api.ScreenTag
// constants.
type Frame []byte

// InputState tells whether a device refuses touch and keyboard input. Reason
// is the connector's human-readable reason and remedy while blocked.
type InputState struct {
	Blocked bool
	Reason  string
}

// Connector serves the simulator devices of one platform. A platform can have
// alternative connectors; a node runs one per platform. Every device id the
// Manager passes is one the connector's List returned.
//
// Device ids must be unique across connectors. When two connectors list the
// same id, the Manager keeps it with the first by platform order, logs a
// warning and skips the other's device.
type Connector interface {
	// Platform names the platform, such as api.ScreenPlatformIOS.
	Platform() string
	// Name names the connector among those of its platform, such as
	// "serve-sim".
	Name() string
	// List returns the available devices.
	List(ctx context.Context) ([]api.ScreenTarget, error)
	// Boot boots a device that is off, or waits for a device that is
	// starting, and returns when the device is on.
	Boot(ctx context.Context, id string) error
	// Ensure makes sure the server of the device's screen runs. When it fails,
	// a server it started may still run: the Manager then calls Stop unless
	// another lease holds the device.
	Ensure(ctx context.Context, id string) error
	// Open opens a stream of a device whose Ensure succeeded. queue is the
	// frame channel capacity. ctx bounds only the setup: the stream lives
	// until Close or until its server goes away. A failed Open leaves the
	// server running.
	Open(ctx context.Context, id string, queue int) (Stream, error)
	// Stop stops the server Ensure started for a device. The Manager calls it
	// under its lock, once no lease holds the device.
	Stop(id string)
	// Screenshot returns a PNG of the device screen.
	Screenshot(ctx context.Context, id string) ([]byte, error)
	// InputBlocked reports whether the touch and keyboard input of a booted
	// device is blocked and, if so, why and how to fix it. An error means the
	// state is unknown. It returns within a few seconds.
	InputBlocked(ctx context.Context, id string) (InputState, error)
	// Close stops every server the connector started.
	Close()
}

// Stream is the open stream of one device: its frames in Argus's format, its
// screen, and its input.
type Stream interface {
	// Frames returns the frame queue. It is closed when the stream ends. A
	// consumer too slow to drain it makes the stream resync at a seed, a
	// config and a keyframe.
	Frames() <-chan Frame
	// Screen returns the last screen.
	Screen() api.ScreenGeometry
	// Screens reports screen changes.
	Screens() <-chan api.ScreenGeometry
	// InputStates reports changes of the input state. It holds only the
	// newest change.
	InputStates() <-chan InputState
	// SetInputState sets the known input state, as read when the stream
	// opened, without reporting it. Later changes are reported from it.
	SetInputState(InputState)
	// Input sends one message in Argus's input format. It returns
	// ErrInputRefused, without sending, for a message AllowedInput refuses.
	Input(msg []byte) error
	// Err reports why the stream ended once Frames is closed: nil after
	// Close, ErrUpstreamGone when the server went away.
	Err() error
	// Done is closed when the stream ends. Unlike Frames it can be watched
	// without consuming frames.
	Done() <-chan struct{}
	// Close stops the stream and waits for it. It is safe to call more than
	// once.
	Close()
}
