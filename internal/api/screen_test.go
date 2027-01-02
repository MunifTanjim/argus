package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestIsScreenMethod(t *testing.T) {
	for _, m := range []string{MethodScreenList, MethodScreenOpen, MethodScreenFrame, MethodScreenInputState, "screen.future"} {
		if !IsScreenMethod(m) {
			t.Errorf("IsScreenMethod(%q) = false", m)
		}
	}
	for _, m := range []string{"screenshot", "sim.list", "terminal.open", ""} {
		if IsScreenMethod(m) {
			t.Errorf("IsScreenMethod(%q) = true", m)
		}
	}
}

func TestScreenMethodNames(t *testing.T) {
	for got, want := range map[string]string{
		MethodScreenList:       "screen.list",
		MethodScreenStart:      "screen.start",
		MethodScreenStop:       "screen.stop",
		MethodScreenScreenshot: "screen.screenshot",
		MethodScreenOpen:       "screen.open",
		MethodScreenInput:      "screen.input",
		MethodScreenClose:      "screen.close",
		MethodScreenFrame:      "screen.frame",
		MethodScreenConfig:     "screen.config",
		MethodScreenClosed:     "screen.closed",
		MethodScreenInputState: "screen.input_state",
	} {
		if got != want {
			t.Errorf("method %q, want %q", got, want)
		}
	}
}

func TestScreenCBORMethods(t *testing.T) {
	for _, m := range []string{MethodScreenFrame, MethodScreenInput, MethodScreenScreenshot} {
		if !CBORMethods[m] {
			t.Errorf("%s not in CBORMethods", m)
		}
	}
	// Notifications without binary travel as JSON.
	for _, m := range []string{MethodScreenConfig, MethodScreenClosed, MethodScreenInputState} {
		if CBORMethods[m] {
			t.Errorf("%s in CBORMethods", m)
		}
	}
}

func TestIsLinkScoped(t *testing.T) {
	for _, m := range []string{MethodScreenFrame, MethodScreenConfig, MethodScreenClosed, MethodScreenInputState} {
		if !IsLinkScoped(m) {
			t.Errorf("IsLinkScoped(%q) = false", m)
		}
	}
	for _, m := range []string{MethodScreenList, MethodScreenOpen, MethodScreenInput, MethodTerminalOutput, ""} {
		if IsLinkScoped(m) {
			t.Errorf("IsLinkScoped(%q) = true", m)
		}
	}
}

func TestScreenInputBlockedJSON(t *testing.T) {
	for _, c := range []struct {
		v    any
		want string
	}{
		{ScreenTarget{Kind: ScreenKindSimulator, ID: "U1", Platform: ScreenPlatformIOS, Connector: "serve-sim", InputBlocked: true, InputBlockedReason: "r"}, `{"kind":"simulator","id":"U1","platform":"ios","connector":"serve-sim","name":"","state":"","streaming":false,"input_blocked":true,"input_blocked_reason":"r"}`},
		{ScreenTarget{Kind: ScreenKindSimulator, ID: "U1", Platform: ScreenPlatformIOS, Runtime: "iOS 18"}, `{"kind":"simulator","id":"U1","platform":"ios","connector":"","name":"","runtime":"iOS 18","state":"","streaming":false}`},
		{ScreenTarget{Kind: "other", ID: "X"}, `{"kind":"other","id":"X","connector":"","name":"","state":"","streaming":false}`},
		{ScreenOpenResult{Screen: ScreenGeometry{Width: 2, Height: 3, Orientation: "portrait"}, InputBlocked: true, InputBlockedReason: "r"}, `{"screen":{"width":2,"height":3,"orientation":"portrait"},"input_blocked":true,"input_blocked_reason":"r"}`},
		{ScreenOpenResult{Screen: ScreenGeometry{Width: 2, Height: 3}}, `{"screen":{"width":2,"height":3}}`},
		{ScreenConfigNote{StreamID: "s1", Screen: ScreenGeometry{Width: 2, Height: 3}}, `{"stream_id":"s1","screen":{"width":2,"height":3}}`},
		{ScreenInputState{StreamID: "s1", Blocked: true, Reason: "m"}, `{"stream_id":"s1","blocked":true,"reason":"m"}`},
		{ScreenInputState{StreamID: "s1"}, `{"stream_id":"s1","blocked":false}`},
		{ScreenTargetParams{Kind: ScreenKindSimulator, ID: "U1"}, `{"kind":"simulator","id":"U1"}`},
		{ScreenOpenParams{StreamID: "s1", Kind: ScreenKindSimulator, ID: "U1"}, `{"stream_id":"s1","kind":"simulator","id":"U1"}`},
		{ScreenListParams{}, `{}`},
		{ScreenListResult{Targets: []ScreenTarget{}}, `{"targets":[]}`},
	} {
		b, err := json.Marshal(c.v)
		if err != nil || string(b) != c.want {
			t.Errorf("%T: %s, %v; want %s", c.v, b, err, c.want)
		}
	}
}

// TestScreenTargetJSONHasNoUDID: a target is addressed by its kind and an
// opaque id, and names its platform.
func TestScreenTargetJSONHasNoUDID(t *testing.T) {
	b, err := json.Marshal(ScreenTarget{Kind: ScreenKindSimulator, ID: "X", Platform: "test", Connector: "fake"})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if m["kind"] != "simulator" || m["id"] != "X" || m["platform"] != "test" || m["connector"] != "fake" {
		t.Errorf("target JSON %s", b)
	}
	if _, ok := m["udid"]; ok {
		t.Errorf("target JSON %s has udid", b)
	}
}

func TestCheckScreenKind(t *testing.T) {
	if err := CheckScreenKind(ScreenKindSimulator); err != nil {
		t.Errorf("simulator: %v", err)
	}
	for _, k := range []string{"", "desktop"} {
		err := CheckScreenKind(k)
		if err == nil || !strings.Contains(err.Error(), "simulator") {
			t.Errorf("CheckScreenKind(%q) = %v; want an error naming simulator", k, err)
		}
	}
}

// TestScreenFormatTags pins Argus's stream and input formats.
func TestScreenFormatTags(t *testing.T) {
	if ScreenTagConfig != 1 || ScreenTagKeyframe != 2 || ScreenTagDelta != 3 || ScreenTagSeed != 4 {
		t.Errorf("frame tags %d %d %d %d", ScreenTagConfig, ScreenTagKeyframe, ScreenTagDelta, ScreenTagSeed)
	}
	if ScreenInputTouch != 0x03 || ScreenInputButton != 0x04 || ScreenInputKey != 0x06 || ScreenInputOrientation != 0x07 {
		t.Errorf("input tags %#x %#x %#x %#x", ScreenInputTouch, ScreenInputButton, ScreenInputKey, ScreenInputOrientation)
	}
}

// TestScreenCBORRequestsDecode: a CBOR request of a method without a params
// decoder is refused before dispatch.
func TestScreenCBORRequestsDecode(t *testing.T) {
	raw, _ := CBORMarshal(ScreenInputParams{StreamID: "s1", Data: []byte{3}})
	ctx, err := WithCBORParams(context.Background(), MethodScreenInput, raw)
	if p, ok := CBORParams[ScreenInputParams](ctx); err != nil || !ok || p.StreamID != "s1" {
		t.Fatalf("screen.input: %+v, %v", p, err)
	}
	raw, _ = CBORMarshal(ScreenTargetParams{Kind: ScreenKindSimulator, ID: "U1"})
	ctx, err = WithCBORParams(context.Background(), MethodScreenScreenshot, raw)
	if p, ok := CBORParams[ScreenTargetParams](ctx); err != nil || !ok || p.ID != "U1" || p.Kind != ScreenKindSimulator {
		t.Fatalf("screen.screenshot: %+v, %v", p, err)
	}
}

func TestNodeCapabilitiesScreenRoundTrip(t *testing.T) {
	b, _ := json.Marshal(NodeCapabilities{Screen: []string{ScreenKindSimulator}})
	if !strings.Contains(string(b), `"screen":["simulator"]`) {
		t.Errorf("capabilities %s lack \"screen\":[\"simulator\"]", b)
	}
	var got NodeCapabilities
	if err := json.Unmarshal(b, &got); err != nil || len(got.Screen) != 1 || got.Screen[0] != ScreenKindSimulator {
		t.Fatalf("got %+v, %v from %s", got, err, b)
	}
	b, _ = json.Marshal(NodeCapabilities{})
	if strings.Contains(string(b), `"screen"`) {
		t.Errorf("capabilities without screen kinds have a screen key: %s", b)
	}
}

func TestScreenUnsupported(t *testing.T) {
	for _, c := range []struct{ kind, msg, text string }{
		{"", "screens not supported on this node", "no screens on gamma"},
		{ScreenKindSimulator, "simulator screens not supported on this node", "no simulator screens on gamma"},
	} {
		err := ErrScreenUnsupported(c.kind)
		if err.Code != CodeInvalidRequest || err.Message != c.msg {
			t.Fatalf("ErrScreenUnsupported(%q) = %+v", c.kind, err)
		}
		// A reply decodes to a new *RPCError with the same message.
		kind, ok := ScreenUnsupportedKind(fmt.Errorf("call: %w", &RPCError{Code: err.Code, Message: err.Message}))
		if !ok || kind != c.kind {
			t.Fatalf("ScreenUnsupportedKind(%q) = %q, %v", c.msg, kind, ok)
		}
		if got := ScreenUnsupportedText(kind, "gamma"); got != c.text {
			t.Fatalf("ScreenUnsupportedText(%q) = %q, want %q", kind, got, c.text)
		}
	}
	if _, ok := ScreenUnsupportedKind(ErrScreenNeedsDirect); ok {
		t.Fatal("another screen error read as unsupported")
	}
	if _, ok := ScreenUnsupportedKind(errors.New("screens not supported on this node")); ok {
		t.Fatal("a plain error read as unsupported")
	}
}
