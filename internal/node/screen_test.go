package node

import (
	"bytes"
	"context"
	"log/slog"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/config"
	"github.com/MunifTanjim/argus/internal/sim"
)

// iosSim returns a simulator config whose iOS connector is name with command.
func iosSim(name string, command []string) config.ScreenConfig {
	return config.ScreenConfig{Connectors: map[string]string{api.ScreenPlatformIOS: name}, ServeSim: config.ServeSimConfig{Command: command}}
}

func TestIOSUnsupported(t *testing.T) {
	found := func(string) (string, error) { return "/x", nil }
	missing := func(string) (string, error) { return "", exec.ErrNotFound }
	onlyXcrun := func(n string) (string, error) {
		if n == "xcrun" {
			return "/x", nil
		}
		return "", exec.ErrNotFound
	}
	cmd := []string{"npx"}
	cases := []struct {
		goos, arch string
		look       func(string) (string, error)
		cmd        []string
		want       bool
	}{
		{"darwin", "arm64", found, cmd, true},
		{"darwin", "amd64", found, cmd, false},
		{"linux", "arm64", found, cmd, false},
		{"darwin", "arm64", missing, cmd, false},
		{"darwin", "arm64", onlyXcrun, cmd, false},
		{"darwin", "arm64", found, nil, false},
	}
	for i, c := range cases {
		if got := iosUnsupported(c.goos, c.arch, c.look, c.cmd) == ""; got != c.want {
			t.Errorf("case %d: got %v, want %v", i, got, c.want)
		}
	}
}

func TestEnableScreenDefaults(t *testing.T) {
	d := newTestNode(t)
	found := func(string) (string, error) { return "/x", nil }
	d.enableScreen(config.DefaultScreenConfig(), "darwin", "arm64", found)
	if !slices.Equal(d.caps.Screen, []string{api.ScreenKindSimulator}) || d.screens[api.ScreenKindSimulator] == nil {
		t.Fatal("simulator kind off with the default settings")
	}
	d.closeScreens()
}

func TestEnableScreenDisabled(t *testing.T) {
	d := newTestNode(t)
	cfg := iosSim("serve-sim", []string{"npx"})
	cfg.Disabled = true
	d.EnableScreen(cfg)
	if len(d.caps.Screen) != 0 || d.screens != nil {
		t.Fatal("simulator kind on while disabled")
	}
	d.closeScreens() // nil-safe
}

func TestEnableScreenSupported(t *testing.T) {
	d := newTestNode(t)
	found := func(string) (string, error) { return "/x", nil }
	d.enableScreen(iosSim("serve-sim", []string{"npx"}), "darwin", "arm64", found)
	if !slices.Equal(d.caps.Screen, []string{api.ScreenKindSimulator}) || d.screens[api.ScreenKindSimulator] == nil {
		t.Fatalf("simulator kind not enabled: caps=%v screens=%v", d.caps.Screen, d.screens)
	}
	d.closeScreens() // no servers were started, so nothing to stop
}

func TestEnableScreenUnsupported(t *testing.T) {
	d := newTestNode(t)
	found := func(string) (string, error) { return "/x", nil }
	d.enableScreen(iosSim("serve-sim", []string{"npx"}), "linux", "arm64", found)
	if len(d.caps.Screen) != 0 || d.screens != nil {
		t.Fatal("simulator kind on while unsupported")
	}
}

func TestScreenHostSupported(t *testing.T) {
	for _, c := range []struct {
		goos, goarch string
		want         bool
	}{{"darwin", "arm64", true}, {"darwin", "amd64", false}, {"linux", "arm64", false}} {
		if got := screenHostSupported(c.goos, c.goarch); got != c.want {
			t.Errorf("%s/%s: %v, want %v", c.goos, c.goarch, got, c.want)
		}
	}
}

func TestEnableScreenLogsWhyUnsupported(t *testing.T) {
	found := func(string) (string, error) { return "/x", nil }
	onlyXcrun := func(n string) (string, error) {
		if n == "xcrun" {
			return "/x", nil
		}
		return "", exec.ErrNotFound
	}
	missing := func(string) (string, error) { return "", exec.ErrNotFound }
	cases := []struct {
		goos string
		look func(string) (string, error)
		cmd  []string
		want string
	}{
		{"linux", found, []string{"npx"}, "needs darwin/arm64, not linux/arm64"},
		{"darwin", missing, []string{"npx"}, "xcrun not found"},
		{"darwin", onlyXcrun, []string{"npx"}, "npx not found"},
		{"darwin", found, nil, "the serve-sim command is empty"},
	}
	for _, c := range cases {
		d := newTestNode(t)
		var buf bytes.Buffer
		d.log = slog.New(slog.NewTextHandler(&buf, nil))
		d.enableScreen(iosSim("serve-sim", c.cmd), c.goos, "arm64", c.look)
		if len(d.caps.Screen) != 0 {
			t.Fatalf("%s: simulator kind on", c.want)
		}
		if out := buf.String(); !strings.Contains(out, "level=INFO") || !strings.Contains(out, c.want) {
			t.Errorf("log %q, want %q", out, c.want)
		}
	}
}

// stubConnector is an iOS connector that lists one device.
type stubConnector struct{ name string }

func (c stubConnector) Platform() string { return api.ScreenPlatformIOS }
func (c stubConnector) Name() string     { return c.name }
func (c stubConnector) List(context.Context) ([]api.ScreenTarget, error) {
	return []api.ScreenTarget{{ID: "S1", State: api.ScreenStateOff}}, nil
}
func (stubConnector) Boot(context.Context, string) error   { return nil }
func (stubConnector) Ensure(context.Context, string) error { return nil }
func (stubConnector) Open(context.Context, string, int) (sim.Stream, error) {
	return nil, context.Canceled
}
func (stubConnector) Stop(string)                                        {}
func (stubConnector) Screenshot(context.Context, string) ([]byte, error) { return nil, nil }
func (stubConnector) InputBlocked(context.Context, string) (sim.InputState, error) {
	return sim.InputState{}, nil
}
func (stubConnector) Close() {}

// TestEnableScreenSelectsConfiguredConnector: ScreenConfig.Connectors picks the iOS
// connector from the registry.
func TestEnableScreenSelectsConfiguredConnector(t *testing.T) {
	key := simConnectorKey{api.ScreenPlatformIOS, "stub"}
	simConnectors[key] = func(config.ScreenConfig, simEnv) (sim.Connector, string) { return stubConnector{name: "stub"}, "" }
	t.Cleanup(func() { delete(simConnectors, key) })
	if got := strings.Join(simConnectorNames(api.ScreenPlatformIOS), ","); got != "serve-sim,stub" {
		t.Fatalf("names %s", got)
	}

	d := newTestNode(t)
	missing := func(string) (string, error) { return "", exec.ErrNotFound }
	// serve-sim could not run here; the stub runs anywhere.
	d.enableScreen(iosSim("stub", nil), "linux", "arm64", missing)
	if !slices.Equal(d.caps.Screen, []string{api.ScreenKindSimulator}) || d.screens[api.ScreenKindSimulator] == nil {
		t.Fatal("simulator kind off")
	}
	t.Cleanup(d.closeScreens)
	devs, err := d.screens[api.ScreenKindSimulator].List(context.Background())
	if err != nil || len(devs) != 1 || devs[0].ID != "S1" || devs[0].Platform != "ios" || devs[0].Connector != "stub" {
		t.Fatalf("list %+v, %v", devs, err)
	}
}

// TestEnableScreenUnknownConnector: an unknown connector name leaves the
// platform off with an error naming the valid ones; the node still serves.
func TestEnableScreenUnknownConnector(t *testing.T) {
	d := newTestNode(t)
	var buf bytes.Buffer
	d.log = slog.New(slog.NewTextHandler(&buf, nil))
	found := func(string) (string, error) { return "/x", nil }
	d.enableScreen(iosSim("nope", []string{"npx"}), "darwin", "arm64", found)
	if len(d.caps.Screen) != 0 || d.screens != nil {
		t.Fatal("simulator kind on with an unknown connector")
	}
	out := buf.String()
	for _, want := range []string{"level=ERROR", "platform=ios", "connector=nope", "valid=serve-sim"} {
		if !strings.Contains(out, want) {
			t.Errorf("log %q, want %q", out, want)
		}
	}
	// The node still starts and serves; only the simulator kind is off.
	rig := newResumeRig(t, func(n *Node) { n.enableScreen(iosSim("nope", nil), "darwin", "arm64", found) }, nil)
	c := dialScreen(t, rig)
	if _, err := c.call(api.MethodScreenList, nil); err == nil || err.Message != "screens not supported on this node" {
		t.Fatalf("screen.list: %v", err)
	}
}

func TestUnknownConnectors(t *testing.T) {
	if got := UnknownConnectors(config.DefaultScreenConfig()); len(got) != 0 {
		t.Errorf("default config: got %v", got)
	}
	got := UnknownConnectors(iosSim("serve-simm", nil))
	want := []string{`screen.simulator.ios.connector: unknown connector "serve-simm" (valid: serve-sim)`}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
