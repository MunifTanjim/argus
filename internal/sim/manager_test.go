package sim

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
)

var ctx = context.Background()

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

// fakeStream is a Stream with one queued frame. It ends on Close or end.
type fakeStream struct {
	frames chan Frame
	done   chan struct{}
	once   sync.Once
}

func newFakeStream() *fakeStream {
	s := &fakeStream{frames: make(chan Frame, 1), done: make(chan struct{})}
	s.frames <- Frame{api.ScreenTagSeed}
	return s
}

func (s *fakeStream) Frames() <-chan Frame               { return s.frames }
func (s *fakeStream) Screen() api.ScreenGeometry         { return api.ScreenGeometry{Width: 1, Height: 2} }
func (s *fakeStream) Screens() <-chan api.ScreenGeometry { return nil }
func (s *fakeStream) InputStates() <-chan InputState     { return nil }
func (s *fakeStream) SetInputState(InputState)           {}
func (s *fakeStream) Input([]byte) error                 { return nil }
func (s *fakeStream) Err() error                         { return nil }
func (s *fakeStream) Done() <-chan struct{}              { return s.done }
func (s *fakeStream) Close()                             { s.once.Do(func() { close(s.done); close(s.frames) }) }
func (s *fakeStream) closed() bool                       { return isDone(s.done) }
func isDone(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

// fakeConn is a Connector that records its calls as "<op> <id>".
type fakeConn struct {
	platform string
	devs     []api.ScreenTarget

	// onEnsure, when set, runs at the start of Ensure.
	onEnsure func()
	// onBoot, when set, runs at the start of Boot.
	onBoot func()

	mu        sync.Mutex
	calls     []string
	listErr   error
	bootErr   error
	ensureErr error
	openErr   error
	blocked   map[string]string
	streams   []*fakeStream
}

func newFakeConn(platform string, devs ...api.ScreenTarget) *fakeConn {
	return &fakeConn{platform: platform, devs: devs}
}

func (c *fakeConn) record(op, id string) {
	c.mu.Lock()
	c.calls = append(c.calls, op+" "+id)
	c.mu.Unlock()
}

func (c *fakeConn) called(call string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Contains(c.calls, call)
}

func (c *fakeConn) count(op string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, x := range c.calls {
		if len(x) > len(op) && x[:len(op)+1] == op+" " {
			n++
		}
	}
	return n
}

func (c *fakeConn) set(f func(c *fakeConn)) {
	c.mu.Lock()
	f(c)
	c.mu.Unlock()
}

func (c *fakeConn) Platform() string { return c.platform }
func (c *fakeConn) Name() string     { return "fake-" + c.platform }

func (c *fakeConn) List(context.Context) ([]api.ScreenTarget, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.listErr != nil {
		return nil, c.listErr
	}
	return slices.Clone(c.devs), nil
}

// Boot turns the device on, or fails with bootErr.
func (c *fakeConn) Boot(_ context.Context, id string) error {
	if c.onBoot != nil {
		c.onBoot()
	}
	c.record("boot", id)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.bootErr != nil {
		return c.bootErr
	}
	for i := range c.devs {
		if c.devs[i].ID == id {
			c.devs[i].State = api.ScreenStateOn
		}
	}
	return nil
}

func (c *fakeConn) Ensure(_ context.Context, id string) error {
	if c.onEnsure != nil {
		c.onEnsure()
	}
	c.record("ensure", id)
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ensureErr
}

func (c *fakeConn) Open(_ context.Context, id string, _ int) (Stream, error) {
	c.record("open", id)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.openErr != nil {
		return nil, c.openErr
	}
	s := newFakeStream()
	c.streams = append(c.streams, s)
	return s, nil
}

func (c *fakeConn) Stop(id string) { c.record("stop", id) }

func (c *fakeConn) Screenshot(_ context.Context, id string) ([]byte, error) {
	c.record("shot", id)
	return []byte("PNG-" + c.platform), nil
}

func (c *fakeConn) InputBlocked(_ context.Context, id string) (InputState, error) {
	c.record("input", id)
	c.mu.Lock()
	defer c.mu.Unlock()
	r, ok := c.blocked[id]
	return InputState{Blocked: ok, Reason: r}, nil
}

func (c *fakeConn) Close() { c.record("close", "") }

// iosConn lists U1 booted and U2 shut down.
func iosConn() *fakeConn {
	return newFakeConn(api.ScreenPlatformIOS,
		api.ScreenTarget{ID: "U1", Name: "iPhone 17", State: api.ScreenStateOn},
		api.ScreenTarget{ID: "U2", Name: "iPhone 17 Pro", State: api.ScreenStateOff})
}

func newManager(idle time.Duration, conns ...Connector) *Manager {
	return NewManager(conns, idle, slog.Default())
}

func TestStartRejectsUnknownDevice(t *testing.T) {
	c := iosConn()
	m := newManager(time.Minute, c)
	defer m.Close()
	for _, bad := range []string{"iPhone 17", "../x", "U9", ""} {
		if _, err := m.Start(ctx, bad, "o"); !errors.Is(err, ErrUnknownDevice) {
			t.Errorf("%q: %v", bad, err)
		}
		if _, err := m.Open(ctx, bad, "o", 4); !errors.Is(err, ErrUnknownDevice) {
			t.Errorf("open %q: %v", bad, err)
		}
		if _, err := m.Screenshot(ctx, bad); !errors.Is(err, ErrUnknownDevice) {
			t.Errorf("shot %q: %v", bad, err)
		}
		if _, err := m.InputBlocked(ctx, bad); !errors.Is(err, ErrUnknownDevice) {
			t.Errorf("input %q: %v", bad, err)
		}
	}
	if len(c.calls) != 0 {
		t.Errorf("connector calls %v", c.calls)
	}
}

func TestStartBootsShutdownDevice(t *testing.T) {
	c := iosConn()
	m := newManager(time.Minute, c)
	defer m.Close()
	d, err := m.Start(ctx, "U2", "o")
	if err != nil {
		t.Fatal(err)
	}
	if !c.called("boot U2") || d.State != api.ScreenStateOn {
		t.Fatalf("calls %v dev %+v", c.calls, d)
	}
	if _, err := m.Start(ctx, "U1", "o"); err != nil {
		t.Fatal(err)
	}
	if c.called("boot U1") {
		t.Fatal("booted a booted device")
	}
}

// Start on a starting device waits in Boot for the boot to finish, then
// succeeds; Open on it fails until then.
func TestStartWaitsForStartingDevice(t *testing.T) {
	c := newFakeConn(api.ScreenPlatformIOS, api.ScreenTarget{ID: "U3", State: api.ScreenStateStarting})
	booting := make(chan struct{})
	finish := make(chan struct{})
	c.onBoot = func() {
		close(booting)
		<-finish
	}
	m := newManager(time.Minute, c)
	defer m.Close()
	if _, err := m.Open(ctx, "U3", "o", 4); !errors.Is(err, ErrNotBooted) {
		t.Fatalf("open starting: %v", err)
	}
	type result struct {
		d   api.ScreenTarget
		err error
	}
	done := make(chan result, 1)
	go func() {
		d, err := m.Start(ctx, "U3", "o")
		done <- result{d, err}
	}()
	<-booting
	select {
	case r := <-done:
		t.Fatalf("Start returned before the boot finished: %+v %v", r.d, r.err)
	case <-time.After(20 * time.Millisecond):
	}
	close(finish)
	r := <-done
	if r.err != nil || r.d.State != api.ScreenStateOn || !c.called("ensure U3") {
		t.Fatalf("dev %+v err %v calls %v", r.d, r.err, c.calls)
	}
}

// A stopping device whose Boot fails, as simctl refuses to boot a device
// that is shutting down, fails Start without starting a server.
func TestStartFailsWhenBootFails(t *testing.T) {
	c := newFakeConn(api.ScreenPlatformIOS, api.ScreenTarget{ID: "U4", State: api.ScreenStateStopping})
	c.bootErr = errors.New("state: Shutting Down")
	m := newManager(time.Minute, c)
	defer m.Close()
	_, err := m.Start(ctx, "U4", "o")
	if err == nil || err.Error() != "sim: boot U4: state: Shutting Down" || c.count("ensure") != 0 {
		t.Fatalf("err %v calls %v", err, c.calls)
	}
}

func TestOpenRefusesShutdownDevice(t *testing.T) {
	c := iosConn()
	m := newManager(time.Minute, c)
	defer m.Close()
	_, err := m.Open(ctx, "U2", "o", 4)
	if !errors.Is(err, ErrNotBooted) || err.Error() != "simulator not booted: U2" {
		t.Fatalf("err %v", err)
	}
	if c.count("ensure") != 0 || c.called("boot U2") {
		t.Fatalf("calls %v", c.calls)
	}
}

func TestIdleStopAfterLastLease(t *testing.T) {
	c := iosConn()
	m := newManager(150*time.Millisecond, c)
	defer m.Close()
	if _, err := m.Start(ctx, "U1", "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Start(ctx, "U1", "b"); err != nil {
		t.Fatal(err)
	}
	m.Stop("U1", "a")
	time.Sleep(400 * time.Millisecond)
	if c.called("stop U1") {
		t.Fatal("stopped while lease b is open")
	}
	m.Release("b")
	waitFor(t, func() bool { return c.called("stop U1") })
}

func TestStartCancelsIdleTimer(t *testing.T) {
	c := iosConn()
	m := newManager(250*time.Millisecond, c)
	defer m.Close()
	if _, err := m.Start(ctx, "U1", "a"); err != nil {
		t.Fatal(err)
	}
	m.Release("a")
	if _, err := m.Start(ctx, "U1", "b"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	if c.called("stop U1") {
		t.Fatal("stopped despite new lease")
	}
}

func TestEnsureFailureStopsServer(t *testing.T) {
	c := iosConn()
	c.ensureErr = errors.New("boom")
	m := newManager(time.Minute, c)
	defer m.Close()
	if _, err := m.Start(ctx, "U1", "o"); err == nil {
		t.Fatal("want error")
	}
	if c.count("stop") != 1 {
		t.Fatalf("Start did not stop the server: %v", c.calls)
	}
	if _, err := m.Open(ctx, "U1", "o", 4); err == nil {
		t.Fatal("want error")
	}
	if c.count("stop") != 2 {
		t.Fatalf("Open did not stop the server: %v", c.calls)
	}
	devs, _ := m.List(ctx)
	if devs[0].Streaming {
		t.Fatal("leaked lease")
	}
}

func TestListMarksStreaming(t *testing.T) {
	m := newManager(time.Minute, iosConn())
	defer m.Close()
	s, err := m.Open(ctx, "U1", "o", 32)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	devs, _ := m.List(ctx)
	if !devs[0].Streaming || devs[1].Streaming {
		t.Fatalf("%+v", devs)
	}
}

func TestOpenLeaseEndsWithStream(t *testing.T) {
	c := iosConn()
	m := newManager(20*time.Millisecond, c)
	defer m.Close()
	s, err := m.Open(ctx, "U1", "o", 32)
	if err != nil {
		t.Fatal(err)
	}
	// Frames are not read by the manager.
	select {
	case <-s.Frames():
	case <-time.After(2 * time.Second):
		t.Fatal("no frame: manager consumed frames?")
	}
	s.Close()
	waitFor(t, func() bool { return c.called("stop U1") })
	devs, _ := m.List(ctx)
	if devs[0].Streaming {
		t.Fatal("still streaming")
	}
}

func TestScreenshot(t *testing.T) {
	c := iosConn()
	m := newManager(time.Minute, c)
	defer m.Close()
	b, err := m.Screenshot(ctx, "U1")
	if err != nil || string(b) != "PNG-ios" || !c.called("shot U1") {
		t.Fatalf("%q %v, calls %v", b, err, c.calls)
	}
}

func TestStopClosesOwnerStreamsOnly(t *testing.T) {
	m := newManager(time.Minute, iosConn())
	defer m.Close()
	a, err := m.Open(ctx, "U1", "a", 64)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := m.Open(ctx, "U1", "b", 64)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	m.Stop("U1", "a")
	waitFor(t, func() bool { return isDone(a.Done()) })
	if isDone(b.Done()) {
		t.Fatal("other owner's stream closed")
	}
	select {
	case _, ok := <-b.Frames():
		if !ok {
			t.Fatal("b frames closed")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("b not flowing")
	}
	devs, _ := m.List(ctx)
	if !devs[0].Streaming {
		t.Fatal("b should still stream")
	}
	m.Release("b")
	waitFor(t, func() bool { return isDone(b.Done()) })
	devs, _ = m.List(ctx)
	if devs[0].Streaming {
		t.Fatal("still streaming after release")
	}
}

func TestFailedEnsureKeepsServerWithOtherLease(t *testing.T) {
	c := iosConn()
	m := newManager(time.Minute, c)
	defer m.Close()
	if _, err := m.Start(ctx, "U1", "a"); err != nil {
		t.Fatal(err)
	}
	c.set(func(c *fakeConn) { c.ensureErr = errors.New("boom") })
	if _, err := m.Start(ctx, "U1", "b"); err == nil {
		t.Fatal("want error")
	}
	if c.called("stop U1") {
		t.Fatal("stopped server held by another lease")
	}
}

func TestFailedOpenStreamKeepsServer(t *testing.T) {
	c := iosConn()
	c.openErr = errors.New("no stream")
	m := newManager(time.Minute, c)
	defer m.Close()
	if _, err := m.Open(ctx, "U1", "o", 4); err == nil {
		t.Fatal("want error")
	}
	if c.called("stop U1") {
		t.Fatal("stopped a healthy server after a stream error")
	}
}

func TestStopDuringOpenDoesNotLeakStream(t *testing.T) {
	c := iosConn()
	entered, release := make(chan struct{}), make(chan struct{})
	c.onEnsure = func() {
		close(entered)
		<-release
	}
	m := newManager(time.Minute, c)
	defer m.Close()
	res := make(chan error, 1)
	go func() {
		s, err := m.Open(ctx, "U1", "o", 8)
		if s != nil {
			s.Close()
		}
		res <- err
	}()
	<-entered
	m.Stop("U1", "o")
	close(release)
	select {
	case err := <-res:
		if err == nil {
			t.Fatal("Open succeeded after Stop")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Open did not return")
	}
	c.mu.Lock()
	streams := slices.Clone(c.streams)
	c.mu.Unlock()
	if len(streams) == 0 {
		t.Fatal("the stream was never opened, so the test proves nothing")
	}
	for _, s := range streams {
		if !s.closed() {
			t.Fatal("stream leaked")
		}
	}
}

// TestManagerRoutesByPlatform: each device goes to the connector that lists
// it, and leases are kept per device.
func TestManagerRoutesByPlatform(t *testing.T) {
	ios := newFakeConn(api.ScreenPlatformIOS, api.ScreenTarget{ID: "I1", State: api.ScreenStateOn})
	other := newFakeConn("test",
		api.ScreenTarget{ID: "T1", State: api.ScreenStateOn},
		api.ScreenTarget{ID: "T2", State: api.ScreenStateOff})
	other.blocked = map[string]string{"T1": "test reason"}
	m := newManager(100*time.Millisecond, other, ios)

	devs, err := m.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range devs {
		got = append(got, d.ID+"/"+d.Platform+"/"+d.Connector)
	}
	if want := []string{"I1/ios/fake-ios", "T1/test/fake-test", "T2/test/fake-test"}; !slices.Equal(got, want) {
		t.Fatalf("list %v, want %v", got, want)
	}

	if _, err := m.Start(ctx, "I1", "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Start(ctx, "T2", "a"); err != nil {
		t.Fatal(err)
	}
	s, err := m.Open(ctx, "T1", "b", 4)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if !ios.called("ensure I1") || ios.count("ensure") != 1 || ios.count("boot") != 0 || ios.count("open") != 0 {
		t.Fatalf("ios calls %v", ios.calls)
	}
	if !other.called("boot T2") || !other.called("ensure T2") || !other.called("open T1") || other.called("ensure I1") {
		t.Fatalf("test calls %v", other.calls)
	}
	if b, err := m.Screenshot(ctx, "T1"); err != nil || string(b) != "PNG-test" {
		t.Fatalf("shot %q %v", b, err)
	}
	if in, err := m.InputBlocked(ctx, "T1"); !in.Blocked || in.Reason != "test reason" || err != nil {
		t.Fatalf("input %+v %v", in, err)
	}
	if in, err := m.InputBlocked(ctx, "I1"); in.Blocked || err != nil || !ios.called("input I1") {
		t.Fatalf("input I1 %+v %v", in, err)
	}

	// Ending a's lease on I1 stops only I1's server, on its connector.
	m.Stop("I1", "a")
	waitFor(t, func() bool { return ios.called("stop I1") })
	time.Sleep(200 * time.Millisecond)
	if other.count("stop") != 0 {
		t.Fatalf("test calls %v", other.calls)
	}
	devs, _ = m.List(ctx)
	if !devs[1].Streaming || devs[0].Streaming {
		t.Fatalf("%+v", devs)
	}

	m.Close()
	if !ios.called("close ") || !other.called("close ") {
		t.Fatal("Close did not close the connectors")
	}
}

// logBuffer is a slog text log that tests can read.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func newLog() (*slog.Logger, *logBuffer) {
	b := &logBuffer{}
	return slog.New(slog.NewTextHandler(b, nil)), b
}

// TestDuplicateDeviceIDFirstConnectorWins: a device id that two connectors
// list belongs to the first, by platform, for every call including idle Stop
// and InputBlocked; the second is warned about and never used for it.
func TestDuplicateDeviceIDFirstConnectorWins(t *testing.T) {
	first := newFakeConn("a", api.ScreenTarget{ID: "D", Name: "first", State: api.ScreenStateOn})
	second := newFakeConn("b",
		api.ScreenTarget{ID: "D", Name: "second", State: api.ScreenStateOn},
		api.ScreenTarget{ID: "B1", State: api.ScreenStateOn})
	first.blocked = map[string]string{"D": "first reason"}
	second.blocked = map[string]string{"D": "second reason"}
	log, logs := newLog()
	m := NewManager([]Connector{second, first}, 50*time.Millisecond, log)
	defer m.Close()

	devs, err := m.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range devs {
		got = append(got, d.ID+"/"+d.Platform+"/"+d.Name)
	}
	if want := []string{"D/a/first", "B1/b/"}; !slices.Equal(got, want) {
		t.Fatalf("list %v, want %v", got, want)
	}
	if l := logs.String(); !strings.Contains(l, "level=WARN") || !strings.Contains(l, "device=D") ||
		!strings.Contains(l, "platform=b") || !strings.Contains(l, "connector=fake-b") ||
		!strings.Contains(l, "owner_platform=a") || !strings.Contains(l, "owner_connector=fake-a") {
		t.Fatalf("log %q", l)
	}

	if _, err := m.Start(ctx, "D", "o"); err != nil {
		t.Fatal(err)
	}
	s, err := m.Open(ctx, "D", "o", 4)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if b, err := m.Screenshot(ctx, "D"); err != nil || string(b) != "PNG-a" {
		t.Fatalf("shot %q %v", b, err)
	}
	if in, err := m.InputBlocked(ctx, "D"); !in.Blocked || in.Reason != "first reason" || err != nil {
		t.Fatalf("input %+v %v", in, err)
	}
	m.Release("o")
	waitFor(t, func() bool { return first.called("stop D") })
	time.Sleep(150 * time.Millisecond)
	for _, op := range []string{"boot", "ensure", "open", "shot", "input", "stop"} {
		if n := second.count(op); n != 0 {
			t.Errorf("second connector got %d %s calls: %v", n, op, second.calls)
		}
	}
}

// A device that its connector stops listing is forgotten, so Screenshot
// reports it unknown; a device of a connector whose List fails is kept, and so
// is a leased one.
func TestListForgetsDeletedDevices(t *testing.T) {
	a := newFakeConn("a", api.ScreenTarget{ID: "A", State: api.ScreenStateOn}, api.ScreenTarget{ID: "L", State: api.ScreenStateOn})
	b := newFakeConn("b", api.ScreenTarget{ID: "B", State: api.ScreenStateOn})
	m := NewManager([]Connector{a, b}, time.Minute, slog.Default())
	defer m.Close()
	if _, err := m.Start(ctx, "L", "o"); err != nil {
		t.Fatal(err)
	}
	a.set(func(c *fakeConn) { c.devs = nil })
	b.set(func(c *fakeConn) { c.listErr = errors.New("down") })
	if _, err := m.List(ctx); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	_, hasA := m.devices["A"]
	gotB, gotL := m.devices["B"], m.devices["L"]
	m.mu.Unlock()
	if hasA || gotB != b || gotL != a {
		t.Fatalf("devices A %v, B %v, L %v", hasA, gotB, gotL)
	}
	if _, err := m.Screenshot(ctx, "A"); !errors.Is(err, ErrUnknownDevice) || a.called("shot A") {
		t.Fatalf("screenshot of a deleted device: %v, calls %v", err, a.calls)
	}
}

// TestDuplicateDeviceIDKeptWhenFirstConnectorFails: while the first owner of
// an id fails to list, a later connector does not take the id over.
func TestDuplicateDeviceIDKeptWhenFirstConnectorFails(t *testing.T) {
	first := newFakeConn("a", api.ScreenTarget{ID: "D", State: api.ScreenStateOn})
	second := newFakeConn("b", api.ScreenTarget{ID: "D", State: api.ScreenStateOn})
	m := NewManager([]Connector{first, second}, 50*time.Millisecond, slog.Default())
	defer m.Close()
	if _, err := m.Start(ctx, "D", "o"); err != nil {
		t.Fatal(err)
	}
	first.set(func(c *fakeConn) { c.listErr = errors.New("down") })
	if _, err := m.List(ctx); err != nil {
		t.Fatal(err)
	}
	m.Release("o")
	waitFor(t, func() bool { return first.called("stop D") })
	if second.count("stop") != 0 || second.count("ensure") != 0 {
		t.Fatalf("second calls %v", second.calls)
	}
}

// TestDuplicatePlatformKeepsFirstConnector: of two connectors with the same
// platform the first is used; the other is logged and closed.
func TestDuplicatePlatformKeepsFirstConnector(t *testing.T) {
	first := newFakeConn("a", api.ScreenTarget{ID: "A1", State: api.ScreenStateOn})
	dup := newFakeConn("a", api.ScreenTarget{ID: "A2", State: api.ScreenStateOn})
	log, logs := newLog()
	m := NewManager([]Connector{first, dup}, time.Minute, log)
	defer m.Close()
	if !dup.called("close ") {
		t.Fatal("dropped connector not closed")
	}
	if l := logs.String(); !strings.Contains(l, "level=WARN") || !strings.Contains(l, "platform=a") {
		t.Fatalf("log %q", l)
	}
	devs, err := m.List(ctx)
	if err != nil || len(devs) != 1 || devs[0].ID != "A1" {
		t.Fatalf("list %+v %v", devs, err)
	}
	if dup.count("close") != 1 {
		t.Fatalf("dup calls %v", dup.calls)
	}
}

// TestFailingConnectorIsSkipped: one connector's List error leaves the other
// platforms usable; only when every connector fails do calls fail.
func TestFailingConnectorIsSkipped(t *testing.T) {
	bad := newFakeConn("a")
	bad.listErr = errors.New("simctl broke")
	good := newFakeConn("b", api.ScreenTarget{ID: "B1", State: api.ScreenStateOn})
	log, logs := newLog()
	m := NewManager([]Connector{bad, good}, time.Minute, log)
	defer m.Close()

	devs, err := m.List(ctx)
	if err != nil || len(devs) != 1 || devs[0].ID != "B1" {
		t.Fatalf("list %+v %v", devs, err)
	}
	if l := logs.String(); !strings.Contains(l, "platform=a") || !strings.Contains(l, "simctl broke") {
		t.Fatalf("log %q", l)
	}
	if _, err := m.Start(ctx, "B1", "o"); err != nil {
		t.Fatal(err)
	}
	s, err := m.Open(ctx, "B1", "o", 4)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := m.Screenshot(ctx, "B1"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Start(ctx, "X", "o"); !errors.Is(err, ErrUnknownDevice) {
		t.Fatalf("start X: %v", err)
	}

	good.set(func(c *fakeConn) { c.listErr = errors.New("also broke") })
	if _, err := m.List(ctx); err == nil || !strings.Contains(err.Error(), "simctl broke") || !strings.Contains(err.Error(), "also broke") {
		t.Fatalf("list with every connector failing: %v", err)
	}
	// Screenshot routes by the last List, so it does not list again.
	if _, err := m.Screenshot(ctx, "B1"); err != nil {
		t.Fatalf("shot with every connector failing to list: %v", err)
	}
}

// TestUnknownDeviceNamesFailedConnectors: an id no connector lists, while
// another connector failed to list, is still ErrUnknownDevice, and the error
// names the connector that failed; with no failure it names none.
func TestUnknownDeviceNamesFailedConnectors(t *testing.T) {
	log, _ := newLog()
	bad := newFakeConn("a")
	bad.listErr = errors.New("simctl broke")
	good := newFakeConn("b", api.ScreenTarget{ID: "B1", State: api.ScreenStateOn})
	m := NewManager([]Connector{bad, good}, time.Minute, log)
	defer m.Close()
	for name, call := range map[string]func() error{
		"start": func() error { _, err := m.Start(ctx, "X", "o"); return err },
		"open":  func() error { _, err := m.Open(ctx, "X", "o", 4); return err },
		"shot":  func() error { _, err := m.Screenshot(ctx, "X"); return err },
	} {
		err := call()
		if !errors.Is(err, ErrUnknownDevice) {
			t.Fatalf("%s: %v is not ErrUnknownDevice", name, err)
		}
		if msg := err.Error(); !strings.HasPrefix(msg, "unknown simulator: X; failed to list: ") || !strings.Contains(msg, "a/fake-a") || !strings.Contains(msg, "simctl broke") || strings.Contains(msg, "fake-b") {
			t.Errorf("%s: %q does not name only the failed connector", name, msg)
		}
	}

	bad.set(func(c *fakeConn) { c.listErr = nil })
	if _, err := m.Start(ctx, "X", "o"); err != ErrUnknownDevice {
		t.Errorf("start with no failed connector: %v", err)
	}
}

// TestArmWithoutConnectorLogs: an idle timer for an id with no known
// connector is not armed, and that is logged.
func TestArmWithoutConnectorLogs(t *testing.T) {
	log, logs := newLog()
	m := NewManager([]Connector{iosConn()}, time.Minute, log)
	defer m.Close()
	m.mu.Lock()
	m.armLocked("X")
	_, armed := m.timers["X"]
	m.mu.Unlock()
	if armed {
		t.Fatal("armed a timer with no connector")
	}
	if l := logs.String(); !strings.Contains(l, "level=WARN") || !strings.Contains(l, "device=X") {
		t.Fatalf("log %q", l)
	}
}
