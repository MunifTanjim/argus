package ios

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/backoff"
	"github.com/MunifTanjim/argus/internal/sim"
	"github.com/MunifTanjim/argus/internal/sim/ios/simtest"
)

func TestMain(m *testing.M) {
	if mode := os.Getenv("ARGUS_FAKE_SERVESIM"); mode != "" {
		runFakeServeSim(mode, os.Args[1:])
		return
	}
	os.Exit(m.Run())
}

// runFakeServeSim plays serve-sim: <udid> --host H --port P --no-preview.
// Modes: "1" serves normally; "hang" blocks without serving; "ignoreterm"
// serves and ignores SIGTERM; "grandchild" also spawns a child whose pid it
// writes to $ARGUS_FAKE_PIDFILE; "failonce" exits at once the first time, using
// $ARGUS_FAKE_MARKER to remember.
func runFakeServeSim(mode string, args []string) {
	switch mode {
	case "hang":
		time.Sleep(time.Hour)
	case "ignoreterm":
		signal.Ignore(syscall.SIGTERM)
	case "grandchild":
		c := exec.Command("sleep", "300")
		if err := c.Start(); err != nil {
			os.Exit(2)
		}
		_ = os.WriteFile(os.Getenv("ARGUS_FAKE_PIDFILE"), []byte(strconv.Itoa(c.Process.Pid)), 0o600)
	case "failonce":
		m := os.Getenv("ARGUS_FAKE_MARKER")
		if _, err := os.Stat(m); err != nil {
			_ = os.WriteFile(m, nil, 0o600)
			os.Exit(3)
		}
	}
	var udid, port string
	noPreview := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--allow-exec", "--detach":
			fmt.Fprintln(os.Stderr, "forbidden flag", args[i])
			os.Exit(2)
		case "--no-preview":
			noPreview = true
		case "--port":
			i++
			port = args[i]
		case "--host":
			i++
		default:
			if !strings.HasPrefix(args[i], "-") {
				udid = args[i]
			}
		}
	}
	if !noPreview || port == "" || udid == "" {
		fmt.Fprintln(os.Stderr, "bad args", args)
		os.Exit(2)
	}
	p, _ := strconv.Atoi(port)
	fmt.Printf(`{"url":"http://127.0.0.1:%d","port":%d}`+"\n", p, p)
	fmt.Fprintln(os.Stderr, http.ListenAndServe("127.0.0.1:"+port, simtest.Handler(udid)))
	os.Exit(1)
}

func fakeCommand(t *testing.T) []string { return fakeCommandMode(t, "1") }

func fakeCommandMode(t *testing.T, mode string) []string {
	t.Setenv("ARGUS_FAKE_SERVESIM", mode)
	return []string{os.Args[0], "-test.run=^$"}
}

func get(t *testing.T, url string) int {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

func killChild(t *testing.T, s *Supervisor, udid string) {
	t.Helper()
	pid := s.pidForTest(udid)
	if pid == 0 {
		t.Fatal("no child pid")
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

// waitRestarted waits until udid runs a new owned process in place of pid,
// and returns the new pid.
func waitRestarted(t *testing.T, s *Supervisor, udid string, pid int) int {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if p := s.pidForTest(udid); p != 0 && p != pid {
			return p
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no restart")
	return 0
}

// waitGenExited waits until the supervisor has seen the current owned process
// of udid exit.
func waitGenExited(t *testing.T, s *Supervisor, udid string) {
	t.Helper()
	s.mu.Lock()
	g := s.entries[udid].cur
	s.mu.Unlock()
	select {
	case <-g.exited:
	case <-time.After(10 * time.Second):
		t.Fatal("exit not seen")
	}
}

func TestEnsureStartsChild(t *testing.T) {
	s := NewSupervisor(fakeCommand(t), t.TempDir(), slog.Default())
	defer s.Close()
	ep, err := s.Ensure(context.Background(), "U1")
	if err != nil || !strings.HasPrefix(ep.Origin, "http://127.0.0.1:") {
		t.Fatalf("%+v %v", ep, err)
	}
	if code := get(t, ep.Origin+"/helper/U1/config"); code != 200 {
		t.Fatalf("config %d", code)
	}
	ep2, err := s.Ensure(context.Background(), "U1")
	if err != nil || ep2 != ep {
		t.Fatalf("second ensure %+v %v", ep2, err)
	}
}

// TestEndpointReportsRunningServerOnly: Endpoint returns the origin of a
// ready server, owned or reused, and never starts one.
func TestEndpointReportsRunningServerOnly(t *testing.T) {
	s := NewSupervisor(fakeCommand(t), t.TempDir(), slog.Default())
	defer s.Close()
	if ep, ok := s.Endpoint("U1"); ok {
		t.Fatalf("endpoint before Ensure: %+v", ep)
	}
	if s.pidForTest("U1") != 0 {
		t.Fatal("Endpoint started a server")
	}
	ep, err := s.Ensure(context.Background(), "U1")
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := s.Endpoint("U1"); !ok || got != ep {
		t.Fatalf("endpoint %+v %v, want %+v", got, ok, ep)
	}
	s.Stop("U1")
	if got, ok := s.Endpoint("U1"); ok {
		t.Fatalf("endpoint after Stop: %+v", got)
	}

	dir := t.TempDir()
	f := simtest.NewFake(t, "U2")
	if err := os.WriteFile(filepath.Join(dir, "server-U2.json"), []byte(fmt.Sprintf(`{"port":%d}`, f.Port())), 0o600); err != nil {
		t.Fatal(err)
	}
	r := NewSupervisor([]string{"/nonexistent"}, dir, slog.Default())
	defer r.Close()
	if _, ok := r.Endpoint("U2"); ok {
		t.Fatal("endpoint of a server not yet found")
	}
	if _, err := r.Ensure(context.Background(), "U2"); err != nil {
		t.Fatal(err)
	}
	if got, ok := r.Endpoint("U2"); !ok || got.Origin != f.URL {
		t.Fatalf("reused endpoint %+v %v, want %s", got, ok, f.URL)
	}
}

func TestEnsureReusesRunningServer(t *testing.T) {
	dir := t.TempDir()
	f := simtest.NewFake(t, "U1")
	port := f.Port()
	if err := os.WriteFile(filepath.Join(dir, "server-U1.json"), []byte(fmt.Sprintf(`{"port":%d,"device":"U1"}`, port)), 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewSupervisor([]string{"/nonexistent"}, dir, slog.Default())
	ep, err := s.Ensure(context.Background(), "U1")
	if err != nil || ep.Origin != fmt.Sprintf("http://127.0.0.1:%d", port) {
		t.Fatalf("%+v %v", ep, err)
	}
	s.Stop("U1")
	s.Close()
	if code := get(t, f.URL+"/helper/U1/config"); code != 200 {
		t.Fatalf("reused server stopped: %d", code)
	}
}

func TestReusedServerForgottenWhenItStopsAnswering(t *testing.T) {
	dir := t.TempDir()
	f := simtest.NewFake(t, "U1")
	if err := os.WriteFile(filepath.Join(dir, "server-U1.json"), []byte(fmt.Sprintf(`{"port":%d}`, f.Port())), 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewSupervisor([]string{"/nonexistent"}, dir, slog.Default())
	defer s.Close()
	if _, err := s.Ensure(context.Background(), "U1"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	// Once the reused server is forgotten, Ensure tries to start the missing
	// command and fails.
	deadline := time.Now().Add(10 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_, err := s.Ensure(ctx, "U1")
		cancel()
		if err != nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("reused server still in use after it stopped answering")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestEnsureIgnoresStaleState(t *testing.T) {
	dir := t.TempDir()
	f := simtest.NewFake(t, "U1")
	port := f.Port()
	f.Close()
	if err := os.WriteFile(filepath.Join(dir, "server-U1.json"), []byte(fmt.Sprintf(`{"port":%d}`, port)), 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewSupervisor(fakeCommand(t), dir, slog.Default())
	defer s.Close()
	ep, err := s.Ensure(context.Background(), "U1")
	if err != nil || ep.Origin == fmt.Sprintf("http://127.0.0.1:%d", port) {
		t.Fatalf("%+v %v", ep, err)
	}
}

func TestEnsureRejectsBadUDID(t *testing.T) {
	s := NewSupervisor(fakeCommand(t), t.TempDir(), slog.Default())
	defer s.Close()
	for _, u := range []string{"", "..", "a/b", "-x"} {
		if _, err := s.Ensure(context.Background(), u); err == nil {
			t.Errorf("udid %q accepted", u)
		}
	}
}

func TestEnsureFailsWhenCommandMissing(t *testing.T) {
	s := NewSupervisor([]string{"/nonexistent"}, t.TempDir(), slog.Default())
	defer s.Close()
	if _, err := s.Ensure(context.Background(), "U1"); err == nil {
		t.Fatal("expected error")
	}
}

func TestSupervisorRestartsCrashedChild(t *testing.T) {
	s := NewSupervisor(fakeCommand(t), t.TempDir(), slog.Default())
	defer s.Close()
	if _, err := s.Ensure(context.Background(), "U1"); err != nil {
		t.Fatal(err)
	}
	pid := s.pidForTest("U1")
	killChild(t, s, "U1")
	pid2 := waitRestarted(t, s, "U1", pid)
	ep2, err := s.Ensure(context.Background(), "U1")
	if err != nil || get(t, ep2.Origin+"/helper/U1/config") != 200 {
		t.Fatalf("%+v %v", ep2, err)
	}
	if !alive(pid2) {
		t.Fatal("new process not running")
	}
}

func TestStopKillsChildAndDoesNotRestart(t *testing.T) {
	s := NewSupervisor(fakeCommand(t), t.TempDir(), slog.Default())
	defer s.Close()
	ep, err := s.Ensure(context.Background(), "U1")
	if err != nil {
		t.Fatal(err)
	}
	pid := s.pidForTest("U1")
	s.Stop("U1")
	if alive(pid) {
		t.Fatal("child alive after Stop")
	}
	if s.pidForTest("U1") != 0 {
		t.Fatal("stopped server still recorded")
	}
	time.Sleep(1500 * time.Millisecond)
	if code := get(t, ep.Origin+"/helper/U1/config"); code != 0 {
		t.Fatalf("server restarted after Stop: %d", code)
	}
}

func TestCloseKillsChildren(t *testing.T) {
	s := NewSupervisor(fakeCommand(t), t.TempDir(), slog.Default())
	if _, err := s.Ensure(context.Background(), "U1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ensure(context.Background(), "U2"); err != nil {
		t.Fatal(err)
	}
	p1, p2 := s.pidForTest("U1"), s.pidForTest("U2")
	s.Close()
	if alive(p1) || alive(p2) {
		t.Fatal("child alive after Close")
	}
	if _, err := s.Ensure(context.Background(), "U1"); err == nil {
		t.Fatal("Ensure after Close succeeded")
	}
}

func TestEnsureHonorsContext(t *testing.T) {
	s := NewSupervisor(fakeCommandMode(t, "hang"), t.TempDir(), slog.Default())
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	_, err := s.Ensure(ctx, "U1")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	pid := s.pidForTest("U1")
	if pid == 0 {
		t.Fatal("child not started")
	}
	s.Stop("U1")
	if alive(pid) {
		t.Fatal("child alive after Stop")
	}
}

func TestEmptyCommand(t *testing.T) {
	s := NewSupervisor(nil, t.TempDir(), slog.Default())
	defer s.Close()
	if _, err := s.Ensure(context.Background(), "U1"); err == nil {
		t.Fatal("expected error")
	}
}

func TestStopKillsAfterGrace(t *testing.T) {
	s := NewSupervisor(fakeCommandMode(t, "ignoreterm"), t.TempDir(), slog.Default())
	s.grace = 100 * time.Millisecond
	defer s.Close()
	if _, err := s.Ensure(context.Background(), "U1"); err != nil {
		t.Fatal(err)
	}
	pid := s.pidForTest("U1")
	start := time.Now()
	s.Stop("U1")
	if d := time.Since(start); d < 100*time.Millisecond || d > 3*time.Second {
		t.Fatalf("Stop took %v", d)
	}
	if alive(pid) {
		t.Fatal("child survived SIGKILL")
	}
}

func TestStopKillsGrandchild(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	t.Setenv("ARGUS_FAKE_PIDFILE", pidFile)
	s := NewSupervisor(fakeCommandMode(t, "grandchild"), t.TempDir(), slog.Default())
	defer s.Close()
	if _, err := s.Ensure(context.Background(), "U1"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	gpid, _ := strconv.Atoi(string(data))
	if !alive(gpid) {
		t.Fatal("grandchild not running")
	}
	s.Stop("U1")
	deadline := time.Now().Add(3 * time.Second)
	for alive(gpid) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if alive(gpid) {
		t.Fatal("grandchild alive after Stop")
	}
}

func TestRestartWait(t *testing.T) {
	s := NewSupervisor([]string{"x"}, "", nil)
	b := backoff.New(s.backoffMin, s.backoffMax)
	var waits []time.Duration
	for i := 0; i < 7; i++ {
		waits = append(waits, s.restartWait(b, time.Second))
	}
	want := []time.Duration{1, 2, 4, 8, 16, 30, 30}
	for i, w := range want {
		if waits[i] != w*time.Second {
			t.Fatalf("waits = %v", waits)
		}
	}
	if w, next := s.restartWait(b, s.healthy), s.restartWait(b, time.Second); w != time.Second || next != 2*time.Second {
		t.Fatalf("after stable uptime: %v %v", w, next)
	}
}

// Covers stop during the backoff wait; TestRunOnceSkipsStart covers the guard
// before the process starts.
func TestCloseDuringBackoffStartsNothing(t *testing.T) {
	s := NewSupervisor(fakeCommand(t), t.TempDir(), slog.Default())
	s.backoffMin = 400 * time.Millisecond
	ep, err := s.Ensure(context.Background(), "U1")
	if err != nil {
		t.Fatal(err)
	}
	killChild(t, s, "U1")
	waitGenExited(t, s, "U1")
	s.Close()
	time.Sleep(800 * time.Millisecond)
	if code := get(t, ep.Origin+"/helper/U1/config"); code != 0 {
		t.Fatalf("server started after Close: %d", code)
	}
}

func TestRestartKeepsPort(t *testing.T) {
	s := NewSupervisor(fakeCommand(t), t.TempDir(), slog.Default())
	s.backoffMin = 50 * time.Millisecond
	defer s.Close()
	ep, err := s.Ensure(context.Background(), "U1")
	if err != nil {
		t.Fatal(err)
	}
	pid := s.pidForTest("U1")
	killChild(t, s, "U1")
	waitRestarted(t, s, "U1", pid)
	ep2, err := s.Ensure(context.Background(), "U1")
	if err != nil || ep2 != ep {
		t.Fatalf("%+v vs %+v: %v", ep2, ep, err)
	}
}

func TestEnsureRetriesFirstStartOnce(t *testing.T) {
	t.Setenv("ARGUS_FAKE_MARKER", filepath.Join(t.TempDir(), "marker"))
	s := NewSupervisor(fakeCommandMode(t, "failonce"), t.TempDir(), slog.Default())
	defer s.Close()
	ep, err := s.Ensure(context.Background(), "U1")
	if err != nil || get(t, ep.Origin+"/helper/U1/config") != 200 {
		t.Fatalf("%+v %v", ep, err)
	}
}

func TestCloseForgetsReusedServer(t *testing.T) {
	dir := t.TempDir()
	f := simtest.NewFake(t, "U1")
	if err := os.WriteFile(filepath.Join(dir, "server-U1.json"), []byte(fmt.Sprintf(`{"port":%d}`, f.Port())), 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewSupervisor([]string{"/nonexistent"}, dir, slog.Default())
	if _, err := s.Ensure(context.Background(), "U1"); err != nil {
		t.Fatal(err)
	}
	// Close waits for the reused server's watcher to end.
	closed := make(chan struct{})
	go func() { s.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not return")
	}
	if code := get(t, f.URL+"/helper/U1/config"); code != 200 {
		t.Fatalf("reused server stopped: %d", code)
	}
}

func TestRunOnceSkipsStartWhenStopped(t *testing.T) {
	s := NewSupervisor(fakeCommand(t), t.TempDir(), slog.Default())
	e := &entry{udid: "U1", owned: true, stop: make(chan struct{})}
	close(e.stop)
	g := &generation{port: 1, ready: make(chan struct{}), exited: make(chan struct{})}
	s.runOnce(e, g)
	if g.pid != 0 {
		t.Fatalf("process started: pid %d", g.pid)
	}
}

// fakeState is a device-state check that reports one state, or an error, for
// every device.
type fakeState struct {
	mu sync.Mutex
	// seq, while not empty, gives the next states before state.
	seq   []api.ScreenState
	state api.ScreenState
	err   error
	calls int
}

func (f *fakeState) check(context.Context, string) (api.ScreenState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if len(f.seq) > 0 {
		st := f.seq[0]
		f.seq = f.seq[1:]
		return st, nil
	}
	return f.state, f.err
}

func (f *fakeState) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *fakeState) set(state api.ScreenState, err error) {
	f.mu.Lock()
	f.state, f.err = state, err
	f.mu.Unlock()
}

// waitEntryGone waits until the supervisor has forgotten udid.
func waitEntryGone(t *testing.T, s *Supervisor, udid string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		e := s.entries[udid]
		s.mu.Unlock()
		if e == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("entry not forgotten")
}

// TestSupervisorRestartsCrashWhileDeviceOn: a server that exits while its
// device is on restarts.
func TestSupervisorRestartsCrashWhileDeviceOn(t *testing.T) {
	st := &fakeState{state: api.ScreenStateOn}
	s := NewSupervisor(fakeCommand(t), t.TempDir(), slog.Default())
	s.deviceState = st.check
	s.backoffMin = 50 * time.Millisecond
	defer s.Close()
	if _, err := s.Ensure(context.Background(), "U1"); err != nil {
		t.Fatal(err)
	}
	pid := s.pidForTest("U1")
	killChild(t, s, "U1")
	waitRestarted(t, s, "U1", pid)
	if ep, err := s.Ensure(context.Background(), "U1"); err != nil || get(t, ep.Origin+"/helper/U1/config") != 200 {
		t.Fatalf("%+v %v", ep, err)
	}
}

// TestSupervisorLeavesDeviceThatIsNotOn: a server whose device is no longer
// on when it exits is not restarted, since serve-sim would boot the device
// again; nor is one whose device state cannot be read. The entry ends as on
// Stop, and its streams end as gone upstream.
func TestSupervisorLeavesDeviceThatIsNotOn(t *testing.T) {
	for _, c := range []struct {
		name  string
		seq   []api.ScreenState
		state api.ScreenState
		err   error
		why   string
	}{
		{name: "off", state: api.ScreenStateOff, why: "U1 is off"},
		{name: "starting", state: api.ScreenStateStarting, why: "U1 is starting"},
		{name: "stopping", state: api.ScreenStateStopping, why: "U1 is stopping"},
		{name: "check fails", state: api.ScreenStateOn, err: errors.New("simctl failed"), why: "state of U1 unknown (simctl failed)"},
		// simctl still reads the device as on when serve-sim exits, and off
		// after the backoff wait.
		{name: "off after the wait", seq: []api.ScreenState{api.ScreenStateOn}, state: api.ScreenStateOff, why: "U1 is off"},
	} {
		t.Run(c.name, func(t *testing.T) {
			st := &fakeState{state: api.ScreenStateOn}
			s := NewSupervisor(fakeCommand(t), t.TempDir(), slog.Default())
			s.deviceState = st.check
			s.backoffMin = 20 * time.Millisecond
			defer s.Close()
			ep, err := s.Ensure(context.Background(), "U1")
			if err != nil {
				t.Fatal(err)
			}
			str, err := OpenStream(context.Background(), ep, "U1", 32, "")
			if err != nil {
				t.Fatal(err)
			}
			defer str.Close()
			st.set(c.state, c.err)
			st.mu.Lock()
			st.seq = c.seq
			st.mu.Unlock()
			s.mu.Lock()
			e := s.entries["U1"]
			s.mu.Unlock()
			killChild(t, s, "U1")
			select {
			case <-str.Done():
			case <-time.After(10 * time.Second):
				t.Fatal("stream did not end")
			}
			if !errors.Is(str.Err(), sim.ErrUpstreamGone) {
				t.Fatalf("stream err %v", str.Err())
			}
			waitEntryGone(t, s, "U1")
			time.Sleep(100 * time.Millisecond)
			if s.pidForTest("U1") != 0 || get(t, ep.Origin+"/helper/U1/config") != 0 {
				t.Fatal("server restarted")
			}
			if _, ok := s.Endpoint("U1"); ok {
				t.Fatal("endpoint of a server that was not restarted")
			}
			if want := len(c.seq) + 1; st.count() != want {
				t.Fatalf("%d state checks, want %d", st.count(), want)
			}
			// Waiting Ensure calls get an error that says why.
			s.mu.Lock()
			err = e.err
			s.mu.Unlock()
			if err == nil || !strings.Contains(err.Error(), c.why+"; serve-sim not restarted") {
				t.Fatalf("entry error %v, want %q", err, c.why)
			}
		})
	}
}

// TestEnsureNoFirstStartRetryWhenDeviceNotOn: a first start that fails is
// not retried when the device is not on.
func TestEnsureNoFirstStartRetryWhenDeviceNotOn(t *testing.T) {
	t.Setenv("ARGUS_FAKE_MARKER", filepath.Join(t.TempDir(), "marker"))
	st := &fakeState{state: api.ScreenStateOff}
	s := NewSupervisor(fakeCommandMode(t, "failonce"), t.TempDir(), slog.Default())
	s.deviceState = st.check
	defer s.Close()
	if ep, err := s.Ensure(context.Background(), "U1"); err == nil {
		t.Fatalf("retried on a device that is off: %+v", ep)
	}
	if st.count() == 0 {
		t.Fatal("device state not checked")
	}
}
