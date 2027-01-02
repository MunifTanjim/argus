package ios

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/sim"
	"github.com/MunifTanjim/argus/internal/util"
)

// Name is the connector's name among the iOS connectors.
const Name = api.ScreenConnectorServeSim

// Servers starts and stops serve-sim servers. *Supervisor satisfies it.
type Servers interface {
	Ensure(ctx context.Context, udid string) (Endpoint, error)
	// Endpoint returns the endpoint of the running server of udid without
	// starting one; ok is false when none runs.
	Endpoint(udid string) (ep Endpoint, ok bool)
	Stop(udid string)
}

// Connector is the iOS Simulator connector: simctl for devices, boot,
// screenshots and the input check, and serve-sim for streams. A device id is
// the simulator's UDID.
type Connector struct {
	servers Servers
	run     Runner
	command []string // the serve-sim command, for the repair command in reasons
	log     *slog.Logger
}

var _ sim.Connector = (*Connector)(nil)

// NewConnector returns the connector that starts command, with serve-sim's
// arguments appended, and reuses servers others started.
func NewConnector(command []string, log *slog.Logger) *Connector {
	return New(NewSupervisor(command, DefaultStateDir(), log), ExecRunner, command, log)
}

// New returns a connector over servers that runs simctl through run. command
// is the configured serve-sim command; the blocked-input reason names the
// repair command built from it. Close
// closes servers when it has a Close method. A *Supervisor without a device
// state check gets one that reads the state through run, so it never restarts
// serve-sim for a device that is not on. Call New before the first Ensure.
func New(servers Servers, run Runner, command []string, log *slog.Logger) *Connector {
	if log == nil {
		log = slog.Default()
	}
	if sup, ok := servers.(*Supervisor); ok && sup.deviceState == nil {
		sup.deviceState = func(ctx context.Context, udid string) (api.ScreenState, error) {
			return DeviceState(ctx, run, udid)
		}
	}
	return &Connector{servers: servers, run: run, command: command, log: log}
}

func (c *Connector) Platform() string { return api.ScreenPlatformIOS }

func (c *Connector) Name() string { return Name }

// List returns the available iOS simulators, newest runtime first.
func (c *Connector) List(ctx context.Context) ([]api.ScreenTarget, error) {
	return ListDevices(ctx, c.run)
}

// Boot boots the device unless it is booting already, and waits until the
// boot finishes.
func (c *Connector) Boot(ctx context.Context, id string) error {
	_, err := c.run(ctx, "xcrun", "simctl", "bootstatus", id, "-b")
	return err
}

func (c *Connector) Ensure(ctx context.Context, id string) error {
	_, err := c.servers.Ensure(ctx, id)
	return err
}

// Open opens a stream from the server Ensure started. It never starts a
// server: when that server is gone, it fails.
func (c *Connector) Open(ctx context.Context, id string, queue int) (sim.Stream, error) {
	ep, ok := c.servers.Endpoint(id)
	if !ok {
		return nil, fmt.Errorf("sim: serve-sim server of %s is not running", id)
	}
	s, err := OpenStream(ctx, ep, id, queue, BlockedReason(c.command, id))
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (c *Connector) Stop(id string) { c.servers.Stop(id) }

func (c *Connector) Screenshot(ctx context.Context, id string) ([]byte, error) {
	b, err := c.run(ctx, "xcrun", "simctl", "io", id, "screenshot", "--type=png", "-")
	if err != nil {
		return nil, fmt.Errorf("sim: screenshot %s: %w", id, err)
	}
	return b, nil
}

// Close stops the serve-sim servers the connector started.
func (c *Connector) Close() {
	if cl, ok := c.servers.(interface{ Close() }); ok {
		cl.Close()
	}
}

// BlockedReason is the reason and remedy for a device whose input Xcode's
// Device Hub blocks. The remedy runs repair-input through command, the
// configured serve-sim command; with no command it names a bare serve-sim.
func BlockedReason(command []string, id string) string {
	if len(command) == 0 {
		command = []string{"serve-sim"}
	}
	parts := make([]string, len(command))
	for i, a := range command {
		parts[i] = shellQuote(a)
	}
	return "Xcode's Device Hub blocks the touch, keyboard and Home input. On the Mac, run: " + strings.Join(parts, " ") + " repair-input -d " + shellQuote(id) + " (closes running apps), then reopen the viewer."
}

// shellQuote returns a as one shell word: unchanged when it has only safe
// characters, else in single quotes.
func shellQuote(a string) string {
	if a != "" && strings.Trim(a, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789@%+=:,./_-") == "" {
		return a
	}
	return "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
}

// inputFlag is the guest notify key that is 1 while Xcode's Device Hub has
// disconnected the simulator's legacy touch and keyboard input.
const inputFlag = "com.apple.coredevice.dtuhidd.active"

// inputProbeTimeout bounds InputBlocked; `simctl spawn` can be slow on a busy
// host.
var inputProbeTimeout = 5 * time.Second

// InputBlocked reports whether Xcode's Device Hub has disconnected the touch
// and keyboard input of a booted device, with BlockedReason when it has. It
// gives up after 5 seconds, even if the command does not stop. An error means
// the state is unknown.
func (c *Connector) InputBlocked(ctx context.Context, id string) (sim.InputState, error) {
	out, err := util.CallWithin(ctx, inputProbeTimeout, func(ctx context.Context) ([]byte, error) {
		return c.run(ctx, "xcrun", "simctl", "spawn", id, "notifyutil", "-g", inputFlag)
	})
	if err != nil {
		return sim.InputState{}, fmt.Errorf("sim: read input flag of %s: %w", id, err)
	}
	blocked, err := parseInputFlag(out)
	if err != nil || !blocked {
		return sim.InputState{}, err
	}
	return sim.InputState{Blocked: true, Reason: BlockedReason(c.command, id)}, nil
}

// parseInputFlag reads `notifyutil -g` output, "<key> <value>". Only 1 means
// blocked, as in serve-sim.
func parseInputFlag(out []byte) (bool, error) {
	f := strings.Fields(string(out))
	if len(f) == 0 {
		return false, errors.New("sim: read input flag: no output")
	}
	n, err := strconv.Atoi(f[len(f)-1])
	if err != nil {
		return false, fmt.Errorf("sim: read input flag: unexpected output %q", strings.TrimSpace(string(out)))
	}
	return n == 1, nil
}
