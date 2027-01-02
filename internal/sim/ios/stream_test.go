package ios

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/sim"
	"github.com/MunifTanjim/argus/internal/sim/ios/simtest"
)

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met")
}

func drain(t *testing.T, s *Stream) {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case _, ok := <-s.Frames():
			if !ok {
				return
			}
		case <-timeout:
			t.Fatal("timeout waiting for frames to close")
		}
	}
}

func next(t *testing.T, s *Stream) sim.Frame {
	t.Helper()
	select {
	case f, ok := <-s.Frames():
		if !ok {
			t.Fatal("frames closed")
		}
		return f
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for frame")
	}
	return nil
}

func TestStreamStartsWithSeedConfigKeyframe(t *testing.T) {
	f := simtest.NewFake(t, "U1")
	s, err := OpenStream(context.Background(), Endpoint{f.URL}, "U1", 32, "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, tag := range []byte{api.ScreenTagSeed, api.ScreenTagConfig, api.ScreenTagKeyframe, api.ScreenTagDelta} {
		if got := next(t, s); got[0] != tag {
			t.Fatalf("tag %d, want %d", got[0], tag)
		}
	}
	if got := s.Screen(); got != (api.ScreenGeometry{Width: 1206, Height: 2622, Orientation: "portrait"}) {
		t.Fatalf("screen %+v", got)
	}
}

func TestStreamResyncsWhenQueueFull(t *testing.T) {
	f := simtest.NewFake(t, "U1")
	f.Interval = time.Millisecond
	s, err := OpenStream(context.Background(), Endpoint{f.URL}, "U1", 4, "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	time.Sleep(100 * time.Millisecond) // nobody reads: the queue fills
	var tags []byte
	for len(tags) < 12 {
		tags = append(tags, next(t, s)[0])
	}
	if !bytes.Equal(tags[:4], []byte{api.ScreenTagSeed, api.ScreenTagConfig, api.ScreenTagKeyframe, api.ScreenTagDelta}) ||
		!bytes.Equal(tags[4:7], []byte{api.ScreenTagSeed, api.ScreenTagConfig, api.ScreenTagKeyframe}) || f.Streams() < 2 {
		t.Fatalf("tags %v, streams %d", tags, f.Streams())
	}
}

func TestStreamInputFilter(t *testing.T) {
	f := simtest.NewFake(t, "U1")
	s, err := OpenStream(context.Background(), Endpoint{f.URL}, "U1", 32, "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Input([]byte{0x10, '{', '}'}); !errors.Is(err, sim.ErrInputRefused) {
		t.Fatalf("err %v", err)
	}
	orient := append([]byte{0x07}, `{"orientation":"portrait"}`...)
	if err := s.Input(orient); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(f.Inputs()) == 1 && bytes.Equal(f.Inputs()[0], orient) })
}

// inputJSON decodes a recorded input frame's JSON object.
func inputJSON(t *testing.T, msg []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(msg[1:], &m); err != nil {
		t.Fatalf("input %q: %v", msg, err)
	}
	return m
}

func TestStreamInputAddsAckIDs(t *testing.T) {
	f := simtest.NewFake(t, "U1")
	s, err := OpenStream(context.Background(), Endpoint{f.URL}, "U1", 32, "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	sent := [][]byte{
		append([]byte{0x03}, `{"type":"begin","x":0.5,"y":0.5}`...),
		append([]byte{0x04}, `{"button":"lock"}`...),
		append([]byte{0x06}, `{"type":"down","usage":4,"ack":99}`...),
		append([]byte{0x07}, `{"orientation":"portrait"}`...),
		append([]byte{0x03}, `[1,2]`...),
		append([]byte{0x06}, `not json`...),
		append([]byte{0x04}, `{"button":"home"}`...),
	}
	for _, m := range sent {
		if err := s.Input(m); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, func() bool { return len(f.Inputs()) == len(sent) })
	got := f.Inputs()
	for i, want := range []float64{1, 2, 3} {
		m := inputJSON(t, got[i])
		if got[i][0] != sent[i][0] || m["ack"] != want {
			t.Errorf("input %d: %q, want tag %#x with ack %v", i, got[i], sent[i][0], want)
		}
	}
	if m := inputJSON(t, got[0]); m["type"] != "begin" || m["x"] != 0.5 {
		t.Errorf("touch fields lost: %q", got[0])
	}
	// Orientation is not acked, a frame that is not a JSON object cannot carry
	// an id, and serve-sim acks Home as delivered even while input is blocked.
	for i := 3; i < len(sent); i++ {
		if !bytes.Equal(got[i], sent[i]) {
			t.Errorf("input %d: %q, want unchanged %q", i, got[i], sent[i])
		}
	}
}

func nextInputState(t *testing.T, s *Stream) sim.InputState {
	t.Helper()
	select {
	case st := <-s.InputStates():
		return st
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for input state")
	}
	return sim.InputState{}
}

func noInputState(t *testing.T, s *Stream) {
	t.Helper()
	select {
	case st := <-s.InputStates():
		t.Fatalf("unexpected input state %+v", st)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestStreamReportsInputStateChanges(t *testing.T) {
	f := simtest.NewFake(t, "U1")
	s, err := OpenStream(context.Background(), Endpoint{f.URL}, "U1", 32, "blocked: repair it")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	touch := append([]byte{0x03}, `{"type":"begin","x":0.5,"y":0.5}`...)
	home := append([]byte{0x04}, `{"button":"home"}`...)
	input := func(m []byte) {
		t.Helper()
		n := len(f.Inputs())
		if err := s.Input(m); err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool { return len(f.Inputs()) == n+1 })
	}

	input(touch)
	noInputState(t, s) // delivered while unblocked: no change

	f.SetShadowed(true)
	input(touch)
	if st := nextInputState(t, s); !st.Blocked || st.Reason != "blocked: repair it" {
		t.Fatalf("state %+v, want blocked with the connector's reason", st)
	}
	input(touch)
	input(home)
	noInputState(t, s) // still blocked; Home's ok ack does not unblock

	f.SetShadowed(false)
	input(touch)
	if st := nextInputState(t, s); st.Blocked || st.Reason != "" {
		t.Fatalf("state %+v, want unblocked", st)
	}
	input(touch)
	noInputState(t, s)
}

func TestStreamAckHandling(t *testing.T) {
	s := &Stream{udid: "U1", blockedReason: "R", inputStates: make(chan sim.InputState, 1)}
	s.ackSeq.Store(3)
	blocked := `,"ok":false,"error":"blocked"}`
	s.handleAck([]byte(`{"ack":7` + blocked)) // never sent
	s.handleAck([]byte(`{"ack":0` + blocked))
	s.handleAck([]byte(`{"ack":-1` + blocked))
	s.handleAck([]byte(`{"ack":"2"` + blocked))
	s.handleAck([]byte(`not json`))
	s.handleAck([]byte(`{"ack":1,"ok":false}`)) // a failure without a reason
	noInputState(t, s)

	s.handleAck([]byte(`{"ack":2` + blocked))
	if st := nextInputState(t, s); !st.Blocked || st.Reason != "R" {
		t.Fatalf("state %+v", st)
	}
	s.handleAck([]byte(`{"ack":1,"ok":true}`)) // older than the last ack
	noInputState(t, s)
	s.handleAck([]byte(`{"ack":3,"ok":true}`))
	if st := nextInputState(t, s); st.Blocked {
		t.Fatalf("state %+v", st)
	}
}

func TestStreamSetInputStateIsNotReported(t *testing.T) {
	s := &Stream{inputStates: make(chan sim.InputState, 1)}
	s.ackSeq.Store(2)
	s.SetInputState(sim.InputState{Blocked: true})
	noInputState(t, s)
	s.handleAck([]byte(`{"ack":1,"ok":false,"error":"blocked"}`))
	noInputState(t, s)
	s.handleAck([]byte(`{"ack":2,"ok":true}`))
	if st := nextInputState(t, s); st.Blocked {
		t.Fatalf("state %+v", st)
	}
}

func TestStreamEndsWhenUpstreamGone(t *testing.T) {
	f := simtest.NewFake(t, "U1")
	s, err := OpenStream(context.Background(), Endpoint{f.URL}, "U1", 32, "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	f.Close()
	drain(t, s)
	if !errors.Is(s.Err(), sim.ErrUpstreamGone) {
		t.Fatalf("err %v", s.Err())
	}
}

// A live stream whose input socket drops ends as if serve-sim went away.
func TestStreamEndsWhenInputSocketDrops(t *testing.T) {
	f := simtest.NewFake(t, "U1")
	s, err := OpenStream(context.Background(), Endpoint{f.URL}, "U1", 32, "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	next(t, s)
	f.DropInputSockets()
	drain(t, s)
	if !errors.Is(s.Err(), sim.ErrUpstreamGone) {
		t.Fatalf("err %v", s.Err())
	}
}

func TestStreamCloseEndsCleanly(t *testing.T) {
	f := simtest.NewFake(t, "U1")
	s, err := OpenStream(context.Background(), Endpoint{f.URL}, "U1", 32, "")
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	drain(t, s)
	if s.Err() != nil {
		t.Fatalf("err %v", s.Err())
	}
	s.Close()
}

func TestOpenStreamWrongDevice(t *testing.T) {
	f := simtest.NewFake(t, "U1")
	if _, err := OpenStream(context.Background(), Endpoint{f.URL}, "U2", 32, ""); err == nil {
		t.Fatal("no error")
	}
}

func TestStreamOutlivesOpenContext(t *testing.T) {
	f := simtest.NewFake(t, "U1")
	ctx, cancel := context.WithCancel(context.Background())
	s, err := OpenStream(ctx, Endpoint{f.URL}, "U1", 32, "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	cancel()
	for i := 0; i < 8; i++ {
		next(t, s)
	}
	if err := s.Input([]byte{0x04, '{', '}'}); err != nil {
		t.Fatal(err)
	}
}

func TestStreamEndsOnRepeatedBadFrames(t *testing.T) {
	f := simtest.NewFake(t, "U1")
	f.BadFrames = true
	s, err := OpenStream(context.Background(), Endpoint{f.URL}, "U1", 32, "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	drain(t, s)
	if !errors.Is(s.Err(), sim.ErrUpstreamGone) {
		t.Fatalf("err %v", s.Err())
	}
}
