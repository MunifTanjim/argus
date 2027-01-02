package node

import (
	"fmt"
	"log/slog"
	"maps"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/config"
	"github.com/MunifTanjim/argus/internal/sim"
	"github.com/MunifTanjim/argus/internal/sim/ios"
)

const simIdle = 2 * time.Minute

// simEnv is the machine a connector constructor checks it can run on.
type simEnv struct {
	goos, goarch string
	lookPath     func(string) (string, error)
	log          *slog.Logger
}

// simConnectorKey names a connector by its platform and its name.
type simConnectorKey struct{ platform, name string }

// simConnectorFunc builds a connector from cfg. It returns why the connector
// cannot run on env, or "" with the connector.
type simConnectorFunc func(cfg config.ScreenConfig, env simEnv) (sim.Connector, string)

// simConnectors are the connectors a node can run. A new connector needs only
// an entry here; ScreenConfig.Connectors chooses one per platform.
var simConnectors = map[simConnectorKey]simConnectorFunc{
	{api.ScreenPlatformIOS, ios.Name}: newServeSimConnector,
}

// simConnectorHosts reports, for a connector, whether it can run on a goos and
// goarch at all. A connector without an entry may run anywhere.
var simConnectorHosts = map[simConnectorKey]func(goos, goarch string) bool{
	{api.ScreenPlatformIOS, ios.Name}: iosHost,
}

// ScreenHostSupported reports whether any registered connector can run on
// this machine's GOOS and GOARCH. When none can, the node needs no screen
// settings.
func ScreenHostSupported() bool {
	return screenHostSupported(runtime.GOOS, runtime.GOARCH)
}

func screenHostSupported(goos, goarch string) bool {
	for k := range simConnectors {
		if host := simConnectorHosts[k]; host == nil || host(goos, goarch) {
			return true
		}
	}
	return false
}

// UnknownConnectors returns one error per platform of cfg whose connector is
// not registered, each naming the valid connectors. The node turns such a
// platform off; argus config validate reports it.
func UnknownConnectors(cfg config.ScreenConfig) []string {
	var errs []string
	for _, platform := range slices.Sorted(maps.Keys(cfg.Connectors)) {
		name := cfg.Connectors[platform]
		if simConnectors[simConnectorKey{platform, name}] == nil {
			errs = append(errs, fmt.Sprintf("screen.%s.%s.connector: unknown connector %q (valid: %s)", api.ScreenKindSimulator, platform, name, strings.Join(simConnectorNames(platform), ", ")))
		}
	}
	return errs
}

// simConnectorNames returns the registered connector names of platform.
func simConnectorNames(platform string) []string {
	var names []string
	for k := range simConnectors {
		if k.platform == platform {
			names = append(names, k.name)
		}
	}
	slices.Sort(names)
	return names
}

func newServeSimConnector(cfg config.ScreenConfig, env simEnv) (sim.Connector, string) {
	command := cfg.ServeSim.Command
	if why := iosUnsupported(env.goos, env.goarch, env.lookPath, command); why != "" {
		return nil, why
	}
	return ios.NewConnector(command, env.log), ""
}

// iosUnsupported returns why this machine cannot run serve-sim, an Apple
// silicon Mac with Xcode tools and the launcher command installed, or "" when
// it can.
func iosUnsupported(goos, goarch string, lookPath func(string) (string, error), command []string) string {
	if !iosHost(goos, goarch) {
		return "needs darwin/arm64, not " + goos + "/" + goarch
	}
	if len(command) == 0 {
		return "the serve-sim command is empty"
	}
	for _, bin := range []string{"xcrun", command[0]} {
		if _, err := lookPath(bin); err != nil {
			return bin + " not found"
		}
	}
	return ""
}

// iosHost reports whether goos and goarch are an Apple silicon Mac.
func iosHost(goos, goarch string) bool {
	return goos == "darwin" && goarch == "arm64"
}

// EnableScreen turns on the simulator screen kind when configured and supported. Call it
// before the node identifies to a gateway, so the capability is announced.
func (d *Node) EnableScreen(cfg config.ScreenConfig) {
	d.enableScreen(cfg, runtime.GOOS, runtime.GOARCH, exec.LookPath)
}

// enableScreen starts the configured connector of each platform that can run
// here. A platform whose connector is unknown or cannot run stays off, with a
// log line; the node serves simulators when at least one connector runs.
func (d *Node) enableScreen(cfg config.ScreenConfig, goos, goarch string, look func(string) (string, error)) {
	if cfg.Disabled {
		return
	}
	env := simEnv{goos: goos, goarch: goarch, lookPath: look, log: d.log}
	active := cfg.Connectors
	var conns []sim.Connector
	for _, platform := range slices.Sorted(maps.Keys(active)) {
		name := active[platform]
		mk := simConnectors[simConnectorKey{platform, name}]
		if mk == nil {
			d.log.Error("simulator: unknown connector; the platform is off", "platform", platform, "connector", name, "valid", strings.Join(simConnectorNames(platform), ", "))
			continue
		}
		c, why := mk(cfg, env)
		if why != "" {
			d.log.Info("simulator: connector is off", "platform", platform, "connector", name, "reason", why)
			continue
		}
		conns = append(conns, c)
	}
	if len(conns) == 0 {
		return
	}
	d.addScreenKind(api.ScreenKindSimulator, sim.NewManager(conns, simIdle, d.log))
}

// closeScreens closes the streams, then each kind's backend; the simulator
// kind's stops the connectors' servers.
func (d *Node) closeScreens() {
	if len(d.screens) == 0 {
		return
	}
	d.closeScreenStreams()
	for _, b := range d.screens {
		b.Close()
	}
}
