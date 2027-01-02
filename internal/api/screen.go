package api

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Screen methods let a client list, watch and control the screens of a node.
// A screen target has a kind; the simulator kind serves simulator devices
// through connectors, one per platform, and a client needs no knowledge of
// the connector. They run only on direct links: a relay channel or a peer
// channel is refused.
const (
	MethodScreenList       = "screen.list"        // request: ScreenListParams; result: ScreenListResult
	MethodScreenStart      = "screen.start"       // request: ScreenTargetParams; result: ScreenTarget
	MethodScreenStop       = "screen.stop"        // request: ScreenTargetParams; result: nil
	MethodScreenScreenshot = "screen.screenshot"  // request: ScreenTargetParams; result: ScreenScreenshotResult
	MethodScreenOpen       = "screen.open"        // request: ScreenOpenParams; result: ScreenOpenResult
	MethodScreenInput      = "screen.input"       // request: ScreenInputParams; result: nil
	MethodScreenClose      = "screen.close"       // request: ScreenCloseParams; result: nil
	MethodScreenFrame      = "screen.frame"       // notification: ScreenFrame (server→client)
	MethodScreenConfig     = "screen.config"      // notification: ScreenConfigNote (server→client)
	MethodScreenClosed     = "screen.closed"      // notification: ScreenClosed (server→client)
	MethodScreenInputState = "screen.input_state" // notification: ScreenInputState (server→client)
)

// ScreenStartTimeout bounds screen.open and screen.start, which wait for the
// node to start the target's screen server. It is internal/sim's
// ensureTimeout (90 s) plus a margin.
const ScreenStartTimeout = 2 * time.Minute

// IsScreenMethod reports whether method is a screen method.
func IsScreenMethod(method string) bool {
	return strings.HasPrefix(method, "screen.")
}

// Screen kinds reported by ScreenTarget.Kind and named by every request that
// addresses a target.
const ScreenKindSimulator = "simulator"

// ScreenKinds are the screen kinds this protocol version defines.
var ScreenKinds = []string{ScreenKindSimulator}

// CheckScreenKind returns an error naming the valid kinds when kind is empty
// or not one of ScreenKinds.
func CheckScreenKind(kind string) error {
	valid := strings.Join(ScreenKinds, ", ")
	if kind == "" {
		return &RPCError{Code: CodeInvalidRequest, Message: "missing kind; valid kinds: " + valid}
	}
	if !slices.Contains(ScreenKinds, kind) {
		return &RPCError{Code: CodeInvalidRequest, Message: fmt.Sprintf("unknown screen kind %q; valid kinds: %s", kind, valid)}
	}
	return nil
}

// ScreenState is the power state of a screen target, reported by
// ScreenTarget.State. Its values hold for every kind; each connector maps its
// platform's states onto them.
type ScreenState string

// Screen target states. A connector reports ScreenStateOff for a state it does
// not know.
const (
	// ScreenStateOff is a target that is not running.
	ScreenStateOff ScreenState = "off"
	// ScreenStateStarting is a target that is starting up.
	ScreenStateStarting ScreenState = "starting"
	// ScreenStateOn is a running target, ready to watch.
	ScreenStateOn ScreenState = "on"
	// ScreenStateStopping is a target that is shutting down.
	ScreenStateStopping ScreenState = "stopping"
)

// Simulator platforms reported by ScreenTarget.Platform.
const ScreenPlatformIOS = "ios"

// ScreenConnectorServeSim names the serve-sim connector, the default iOS
// connector.
const ScreenConnectorServeSim = "serve-sim"

// ScreenTarget is a screen on a node that a client can watch, such as a
// simulator device.
type ScreenTarget struct {
	// Kind is the target's screen kind, one of ScreenKinds.
	Kind string `json:"kind"`
	// ID addresses the target, with Kind, in the other screen methods. It is
	// opaque to clients.
	ID string `json:"id"`
	// Platform is the simulator's platform, such as "ios".
	Platform string `json:"platform,omitempty"`
	// Connector names the node's connector that serves the target, such as
	// "serve-sim". Each simulator platform has one active connector.
	Connector string      `json:"connector"`
	Name      string      `json:"name"`
	Runtime   string      `json:"runtime,omitempty"`
	State     ScreenState `json:"state"`
	Streaming bool        `json:"streaming"`
	// InputBlocked is set for a ready target whose touch and keyboard input
	// the node cannot deliver. A failed check leaves it false.
	InputBlocked bool `json:"input_blocked,omitempty"`
	// InputBlockedReason is a human-readable reason and remedy for a blocked
	// input, written by the node's connector. It may be empty.
	InputBlockedReason string `json:"input_blocked_reason,omitempty"`
}

// Ready reports whether a client can watch the target now. Each kind has its
// own rule, and a new kind adds its rule here. A simulator is ready when it
// is on.
func (t ScreenTarget) Ready() bool {
	return t.State == ScreenStateOn
}

// DisplayName names t for people: its name, or its id without one.
func (t ScreenTarget) DisplayName() string {
	if t.Name != "" {
		return t.Name
	}
	return t.ID
}

// screenReadyNouns name a ready target of each screen kind, as Ready defines
// it. A kind missing here reads "ready <kind>".
var screenReadyNouns = map[string]string{
	ScreenKindSimulator: "booted simulator",
}

// ScreenReadyNoun names a ready target of kind in messages, such as "booted
// simulator".
func ScreenReadyNoun(kind string) string {
	if noun, ok := screenReadyNouns[kind]; ok {
		return noun
	}
	return "ready " + kind
}

// ScreenGeometry describes the screen of a stream. Orientation is one of
// "portrait", "portrait_upside_down", "landscape_left" and "landscape_right",
// or empty when unknown.
type ScreenGeometry struct {
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	Orientation string `json:"orientation,omitempty"`
}

// ScreenListParams addresses screen.list to a node; an empty NodeID targets
// the gateway. An empty Kind lists the targets of every kind the node has.
type ScreenListParams struct {
	NodeID string `json:"node_id,omitempty"`
	Kind   string `json:"kind,omitempty"`
	// ProbeInput asks the node to check the input state of each ready
	// target; without it, InputBlocked and InputBlockedReason stay unset.
	ProbeInput bool `json:"probe_input,omitempty"`
}

// ScreenListResult lists the screen targets on a node.
type ScreenListResult struct {
	Targets []ScreenTarget `json:"targets"`
}

// ScreenTargetParams addresses one target on a node by its kind and its
// ScreenTarget.ID.
type ScreenTargetParams struct {
	NodeID string `json:"node_id,omitempty"`
	Kind   string `json:"kind"`
	ID     string `json:"id"`
}

// ScreenScreenshotResult is a PNG screenshot of a target.
type ScreenScreenshotResult struct {
	PNG []byte `json:"png"`
}

// ScreenOpenParams starts a stream of a target under the client's stream ID.
type ScreenOpenParams struct {
	NodeID   string `json:"node_id,omitempty"`
	StreamID string `json:"stream_id"`
	Kind     string `json:"kind"`
	ID       string `json:"id"`
}

// ScreenOpenResult carries the screen of the opened stream, and whether the
// target's touch and keyboard input was blocked when it opened, with the
// reason as in ScreenTarget.
type ScreenOpenResult struct {
	Screen             ScreenGeometry `json:"screen"`
	InputBlocked       bool           `json:"input_blocked,omitempty"`
	InputBlockedReason string         `json:"input_blocked_reason,omitempty"`
}

// ScreenInputParams sends one input message to a stream, in the input format
// below.
type ScreenInputParams struct {
	NodeID   string `json:"node_id,omitempty"`
	StreamID string `json:"stream_id"`
	Data     []byte `json:"data"`
}

// ScreenCloseParams closes a stream.
type ScreenCloseParams struct {
	NodeID   string `json:"node_id,omitempty"`
	StreamID string `json:"stream_id"`
}

// ScreenFrame is one frame of a stream, in the frame format below.
type ScreenFrame struct {
	StreamID string `json:"stream_id"`
	Data     []byte `json:"data"`
}

// ScreenConfigNote carries a new screen of a stream.
type ScreenConfigNote struct {
	StreamID string         `json:"stream_id"`
	Screen   ScreenGeometry `json:"screen"`
}

// ScreenInputState reports that a stream's touch and keyboard input became
// blocked or unblocked. Reason is set while blocked, with the meaning of
// ScreenTarget.InputBlockedReason.
type ScreenInputState struct {
	StreamID string `json:"stream_id"`
	Blocked  bool   `json:"blocked"`
	Reason   string `json:"reason,omitempty"`
}

// Argus's stream frame format, carried by ScreenFrame.Data: one tag byte, then
// the payload. every connector translates its video into it.
//
//   - ScreenTagConfig: an H.264 decoder configuration (avcC record).
//   - ScreenTagKeyframe: an H.264 keyframe, AVCC (length-prefixed NAL units).
//   - ScreenTagDelta: an H.264 delta frame, AVCC.
//   - ScreenTagSeed: a JPEG still of the screen, to show before the first
//     keyframe decodes.
//
// A stream starts, and restarts after a resync, with a seed, a config and a
// keyframe.
const (
	ScreenTagConfig   byte = 1
	ScreenTagKeyframe byte = 2
	ScreenTagDelta    byte = 3
	ScreenTagSeed     byte = 4
)

// Argus's input format, carried by ScreenInputParams.Data: one tag byte, then a
// JSON object. A node refuses every other tag.
//
//   - ScreenInputTouch: {"type":"begin"|"move"|"end","x":0..1,"y":0..1}, the
//     point as a fraction of the screen.
//   - ScreenInputButton: {"button":"home"|...}.
//   - ScreenInputKey: {"type":"down"|"up","usage":<USB HID keyboard usage>}.
//   - ScreenInputOrientation: {"orientation":<a ScreenGeometry orientation>}.
const (
	ScreenInputTouch       byte = 0x03
	ScreenInputButton      byte = 0x04
	ScreenInputKey         byte = 0x06
	ScreenInputOrientation byte = 0x07
)

// ScreenStreamID returns the stream_id of a screen notification without
// decoding the rest of it, or "" when it has none.
func ScreenStreamID(n Notification) string {
	var s struct {
		StreamID string `json:"stream_id"`
	}
	if n.Decode(&s) != nil {
		return ""
	}
	return s.StreamID
}

// ScreenClosed notifies the client that a stream ended. Reason is one of the
// ScreenClosed* constants.
type ScreenClosed struct {
	StreamID string `json:"stream_id"`
	Reason   string `json:"reason"`
}

// Reasons carried by ScreenClosed.Reason.
const (
	ScreenClosedClosed = "closed"
	ScreenClosedLink   = "link"
	ScreenClosedExited = "exited"
	ScreenClosedError  = "error"
)

// Errors for screen methods that the link or the connection cannot serve.
var (
	ErrScreenNeedsDirect = &RPCError{Code: CodeInvalidRequest, Message: "screen requires a direct connection"}
	ErrScreenNeedsCBOR   = &RPCError{Code: CodeInvalidRequest, Message: "screen requires CBOR"}
)

// screenUnsupported ends the reply of a node that serves no screens, or no
// screens of a kind.
const screenUnsupported = "screens not supported on this node"

// ErrScreenUnsupported is the reply of a node that serves no screens of kind,
// or no screens at all for an empty kind.
func ErrScreenUnsupported(kind string) *RPCError {
	msg := screenUnsupported
	if kind != "" {
		msg = kind + " " + msg
	}
	return &RPCError{Code: CodeInvalidRequest, Message: msg}
}

// ScreenUnsupportedKind reports whether err is an ErrScreenUnsupported reply,
// and its kind: empty for a node that serves no screens at all.
func ScreenUnsupportedKind(err error) (kind string, ok bool) {
	rpcErr, isRPC := errors.AsType[*RPCError](err)
	if !isRPC || rpcErr.Code != CodeInvalidRequest || !strings.HasSuffix(rpcErr.Message, screenUnsupported) {
		return "", false
	}
	return strings.TrimSpace(strings.TrimSuffix(rpcErr.Message, screenUnsupported)), true
}

// ScreenUnsupportedText says, for people, that node serves no screens of kind,
// or none at all for an empty kind.
func ScreenUnsupportedText(kind, node string) string {
	if kind == "" {
		return "no screens on " + node
	}
	return "no " + kind + " screens on " + node
}

// IsScreenNeedsDirect reports whether err is ErrScreenNeedsDirect, as returned
// locally or decoded from a reply.
func IsScreenNeedsDirect(err error) bool {
	rpcErr, ok := errors.AsType[*RPCError](err)
	return ok && rpcErr.Message == ErrScreenNeedsDirect.Message
}
