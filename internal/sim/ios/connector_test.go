package ios

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/sim"
	"github.com/MunifTanjim/argus/internal/sim/ios/simtest"
)

var ctx = context.Background()

const listJSON = `{"devices":{
 "com.apple.CoreSimulator.SimRuntime.iOS-26-5":[
  {"udid":"U1","name":"iPhone 17","state":"Booted","isAvailable":true},
  {"udid":"U2","name":"iPhone 17 Pro","state":"Shutdown","isAvailable":true},
  {"udid":"U3","name":"iPhone Gone","state":"Shutdown","isAvailable":false}],
 "com.apple.CoreSimulator.SimRuntime.watchOS-12-0":[
  {"udid":"W1","name":"Apple Watch","state":"Shutdown","isAvailable":true}]
}}`

type runnerState struct {
	mu    sync.Mutex
	calls []string
}

func (r *runnerState) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.calls)
}

func fakeRunner(t *testing.T, rs *runnerState) Runner {
	return func(_ context.Context, name string, args ...string) ([]byte, error) {
		call := strings.Join(append([]string{name}, args...), " ")
		if rs != nil {
			rs.mu.Lock()
			rs.calls = append(rs.calls, call)
			rs.mu.Unlock()
		}
		switch {
		case strings.HasPrefix(call, "xcrun simctl list devices -j"):
			return []byte(listJSON), nil
		case strings.HasPrefix(call, "xcrun simctl bootstatus "), strings.HasPrefix(call, "xcrun simctl io "):
			return []byte("PNGDATA"), nil
		}
		t.Errorf("unexpected command %q", call)
		return nil, errors.New("unexpected")
	}
}

// noServers is a Servers that must not be used.
type noServers struct{ t *testing.T }

func (s noServers) Ensure(context.Context, string) (Endpoint, error) {
	s.t.Error("Ensure called")
	return Endpoint{}, errors.New("no servers")
}

func (s noServers) Stop(string) { s.t.Error("Stop called") }

func (s noServers) Endpoint(string) (Endpoint, bool) {
	s.t.Error("Endpoint called")
	return Endpoint{}, false
}

// runningServers is a Servers whose Ensure must not be used; Endpoint
// reports the servers in eps as running.
type runningServers struct {
	t   *testing.T
	eps map[string]Endpoint
}

func (s runningServers) Ensure(context.Context, string) (Endpoint, error) {
	s.t.Error("Ensure called")
	return Endpoint{}, errors.New("no servers")
}

func (s runningServers) Stop(string) { s.t.Error("Stop called") }

func (s runningServers) Endpoint(id string) (Endpoint, bool) {
	ep, ok := s.eps[id]
	return ep, ok
}

// TestOpenUsesRunningServer: Open streams from the server Ensure started and
// never starts one; with no running server it fails.
func TestOpenUsesRunningServer(t *testing.T) {
	f := simtest.NewFake(t, "U1")
	c := New(runningServers{t, map[string]Endpoint{"U1": {Origin: f.URL}}}, fakeRunner(t, nil), nil, nil)
	s, err := c.Open(ctx, "U1", 8)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := c.Open(ctx, "U2", 8); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Fatalf("open with no server: %v", err)
	}
}

func TestListDevices(t *testing.T) {
	got, err := New(noServers{t}, fakeRunner(t, nil), nil, nil).List(ctx)
	want := []api.ScreenTarget{
		{ID: "U1", Name: "iPhone 17", Runtime: "iOS 26.5", State: "on"},
		{ID: "U2", Name: "iPhone 17 Pro", Runtime: "iOS 26.5", State: "off"},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v %v", got, err)
	}
}

// Every simctl device state maps to a screen state; an unknown one reads as
// off.
func TestListDevicesMapsStates(t *testing.T) {
	const states = `{"devices":{
 "com.apple.CoreSimulator.SimRuntime.iOS-26-5":[
  {"udid":"S1","name":"a","state":"Shutdown","isAvailable":true},
  {"udid":"S2","name":"b","state":"Creating","isAvailable":true},
  {"udid":"S3","name":"c","state":"Booting","isAvailable":true},
  {"udid":"S4","name":"d","state":"Booted","isAvailable":true},
  {"udid":"S5","name":"e","state":"Shutting Down","isAvailable":true},
  {"udid":"S6","name":"f","state":"Melting","isAvailable":true}]
}}`
	run := func(context.Context, string, ...string) ([]byte, error) { return []byte(states), nil }
	got, err := ListDevices(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]api.ScreenState{
		"S1": api.ScreenStateOff,
		"S2": api.ScreenStateOff,
		"S3": api.ScreenStateStarting,
		"S4": api.ScreenStateOn,
		"S5": api.ScreenStateStopping,
		"S6": api.ScreenStateOff,
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for _, d := range got {
		if d.State != want[d.ID] {
			t.Errorf("%s: state %q, want %q", d.ID, d.State, want[d.ID])
		}
	}
}

func TestConnectorNames(t *testing.T) {
	c := New(noServers{t}, fakeRunner(t, nil), nil, nil)
	if c.Platform() != api.ScreenPlatformIOS || c.Name() != "serve-sim" {
		t.Fatalf("platform %q name %q", c.Platform(), c.Name())
	}
}

func TestExecRunnerIncludesStderr(t *testing.T) {
	_, err := ExecRunner(ctx, "sh", "-c", "echo boom >&2; exit 3")
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err %v", err)
	}
}

func TestBootAndScreenshot(t *testing.T) {
	rs := &runnerState{}
	c := New(noServers{t}, fakeRunner(t, rs), nil, nil)
	if err := c.Boot(ctx, "U2"); err != nil {
		t.Fatal(err)
	}
	b, err := c.Screenshot(ctx, "U1")
	if err != nil || string(b) != "PNGDATA" {
		t.Fatalf("%q %v", b, err)
	}
	want := []string{"xcrun simctl bootstatus U2 -b", "xcrun simctl io U1 screenshot --type=png -"}
	if got := rs.snapshot(); !slices.Equal(got, want) {
		t.Fatalf("calls %v, want %v", got, want)
	}
}

// TestParseScreen: serve-sim's screen config becomes an api.ScreenGeometry.
func TestParseScreen(t *testing.T) {
	for _, c := range []struct {
		in   string
		want api.ScreenGeometry
	}{
		{`{"width":1206,"height":2622,"orientation":"portrait"}`, api.ScreenGeometry{Width: 1206, Height: 2622, Orientation: "portrait"}},
		{`{"width":2622,"height":1206,"orientation":"landscape_left","hingeDegrees":90,"duoViewOrientation":"portrait"}`, api.ScreenGeometry{Width: 2622, Height: 1206, Orientation: "landscape_left"}},
		{`{"width":1206.4,"height":2622}`, api.ScreenGeometry{Width: 1206, Height: 2622}},
		{`{"width":1,"height":2,"orientation":"sideways"}`, api.ScreenGeometry{Width: 1, Height: 2}},
	} {
		got, err := parseScreen([]byte(c.in))
		if err != nil || got != c.want {
			t.Errorf("%s: %+v, %v; want %+v", c.in, got, err, c.want)
		}
	}
	for _, bad := range []string{``, `not json`, `[1]`, `{"width":"x"}`} {
		if _, err := parseScreen([]byte(bad)); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

func TestManagerWithSupervisor(t *testing.T) {
	dir := t.TempDir()
	f := simtest.NewFake(t, "U1")
	if err := os.WriteFile(filepath.Join(dir, "server-U1.json"), []byte(`{"port":`+strconv.Itoa(f.Port())+`,"device":"U1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	sup := NewSupervisor([]string{"false"}, dir, slog.Default())
	var _ Servers = sup
	m := sim.NewManager([]sim.Connector{New(sup, fakeRunner(t, nil), nil, nil)}, time.Minute, slog.Default())
	defer m.Close()
	s, err := m.Open(ctx, "U1", "o", 8)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Screen(); got.Width != 1206 || got.Height != 2622 {
		t.Fatalf("screen %+v", got)
	}
	s.Close()
}

// TestBlockedReason: the reason names the repair command built from the
// configured serve-sim command, quoting what a shell would split.
func TestBlockedReason(t *testing.T) {
	const tail = " repair-input -d U1 (closes running apps), then reopen the viewer."
	const head = "Xcode's Device Hub blocks the touch, keyboard and Home input. On the Mac, run: "
	for _, c := range []struct {
		command []string
		want    string
	}{
		{[]string{"npx", "-y", "serve-sim@0.1.51"}, "npx -y serve-sim@0.1.51"},
		{[]string{"/opt/my tools/serve-sim"}, "'/opt/my tools/serve-sim'"},
		{[]string{"sh", "-c", "it's"}, `sh -c 'it'\''s'`},
		{nil, "serve-sim"},
	} {
		if got := BlockedReason(c.command, "U1"); got != head+c.want+tail {
			t.Errorf("%q: got %q", c.command, got)
		}
	}
}

// TestConnectorReasonUsesCommand: the connector's blocked reason names its
// configured command.
func TestConnectorReasonUsesCommand(t *testing.T) {
	command := []string{"npx", "-y", "serve-sim@0.1.51"}
	run := func(context.Context, string, ...string) ([]byte, error) {
		return []byte("com.apple.coredevice.dtuhidd.active 1\n"), nil
	}
	in, err := New(noServers{t}, run, command, nil).InputBlocked(ctx, "U1")
	if err != nil || in.Reason != BlockedReason(command, "U1") {
		t.Fatalf("%+v %v", in, err)
	}
}

func TestInputBlocked(t *testing.T) {
	for _, c := range []struct {
		name    string
		out     string
		err     error
		want    bool
		wantErr bool
	}{
		{name: "shadowed", out: "com.apple.coredevice.dtuhidd.active 1\n", want: true},
		{name: "clear", out: "com.apple.coredevice.dtuhidd.active 0\n"},
		{name: "garbage", out: "notifyutil: something odd\n", wantErr: true},
		{name: "empty", out: "", wantErr: true},
		{name: "error", err: errors.New("spawn failed"), wantErr: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			var got []string
			run := func(_ context.Context, name string, args ...string) ([]byte, error) {
				got = append([]string{name}, args...)
				return []byte(c.out), c.err
			}
			in, err := New(noServers{t}, run, nil, nil).InputBlocked(ctx, "U1")
			blocked, reason := in.Blocked, in.Reason
			if blocked != c.want || (err != nil) != c.wantErr {
				t.Fatalf("got %v, %v; want %v, error %v", blocked, err, c.want, c.wantErr)
			}
			if wantReason := map[bool]string{true: BlockedReason(nil, "U1")}[c.want]; reason != wantReason {
				t.Fatalf("reason %q, want %q", reason, wantReason)
			}
			want := "xcrun simctl spawn U1 notifyutil -g com.apple.coredevice.dtuhidd.active"
			if strings.Join(got, " ") != want {
				t.Fatalf("ran %q, want %q", strings.Join(got, " "), want)
			}
		})
	}
}

func TestInputBlockedTimesOut(t *testing.T) {
	old := inputProbeTimeout
	inputProbeTimeout = 20 * time.Millisecond
	t.Cleanup(func() { inputProbeTimeout = old })
	release := make(chan struct{})
	defer close(release)
	// The runner ignores its context, as a wedged simctl might.
	run := func(context.Context, string, ...string) ([]byte, error) {
		<-release
		return []byte("com.apple.coredevice.dtuhidd.active 1"), nil
	}
	start := time.Now()
	in, err := New(noServers{t}, run, nil, nil).InputBlocked(ctx, "U1")
	if in.Blocked || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %+v, %v; want a deadline error", in, err)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("took %v", d)
	}
}

func TestInputProbeTimeoutIsFiveSeconds(t *testing.T) {
	if inputProbeTimeout != 5*time.Second {
		t.Fatalf("inputProbeTimeout = %v", inputProbeTimeout)
	}
}

// TestShutDownDeviceStaysOff: when the user shuts down a device under a
// running owned server, the connector does not restart serve-sim, which would
// boot the device again. The stream ends as gone upstream.
func TestShutDownDeviceStaysOff(t *testing.T) {
	var mu sync.Mutex
	state := "Booted"
	rs := &runnerState{}
	run := func(_ context.Context, name string, args ...string) ([]byte, error) {
		call := strings.Join(append([]string{name}, args...), " ")
		rs.mu.Lock()
		rs.calls = append(rs.calls, call)
		rs.mu.Unlock()
		if call == "xcrun simctl list devices -j" {
			mu.Lock()
			defer mu.Unlock()
			return []byte(`{"devices":{"com.apple.CoreSimulator.SimRuntime.iOS-26-5":[{"udid":"U1","name":"iPhone 17","state":"` + state + `","isAvailable":true}]}}`), nil
		}
		return nil, errors.New("unexpected command " + call)
	}
	sup := NewSupervisor(fakeCommand(t), t.TempDir(), slog.Default())
	sup.backoffMin = 20 * time.Millisecond
	m := sim.NewManager([]sim.Connector{New(sup, run, nil, nil)}, time.Minute, slog.Default())
	defer m.Close()
	s, err := m.Open(ctx, "U1", "o", 8)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	mu.Lock()
	state = "Shutdown"
	mu.Unlock()
	listsBefore := len(rs.snapshot())
	killChild(t, sup, "U1")
	select {
	case <-s.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("stream did not end")
	}
	if !errors.Is(s.Err(), sim.ErrUpstreamGone) {
		t.Fatalf("stream err %v", s.Err())
	}
	waitEntryGone(t, sup, "U1")
	time.Sleep(100 * time.Millisecond)
	if sup.pidForTest("U1") != 0 {
		t.Fatal("serve-sim restarted")
	}
	// The state check listed the devices after the exit.
	if calls := rs.snapshot()[listsBefore:]; !slices.Contains(calls, "xcrun simctl list devices -j") {
		t.Fatalf("no device list after the exit: %q", calls)
	}
}

func TestDeviceState(t *testing.T) {
	run := fakeRunner(t, nil)
	for id, want := range map[string]api.ScreenState{"U1": api.ScreenStateOn, "U2": api.ScreenStateOff, "U3": api.ScreenStateOff, "X": api.ScreenStateOff} {
		if got, err := DeviceState(ctx, run, id); err != nil || got != want {
			t.Errorf("%s: %q %v, want %q", id, got, err, want)
		}
	}
	fail := func(context.Context, string, ...string) ([]byte, error) { return nil, errors.New("simctl failed") }
	if _, err := DeviceState(ctx, fail, "U1"); err == nil {
		t.Fatal("no error from a failed list")
	}
}
