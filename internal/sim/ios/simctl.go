package ios

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/shell"
)

// Runner runs a command and returns its standard output.
type Runner func(ctx context.Context, name string, args ...string) ([]byte, error)

// ExecRunner runs the real command. A failure includes the command's stderr.
func ExecRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := shell.NewCommandContext(ctx, name, args...)
	if err := cmd.Run(); err != nil {
		if msg := cmd.StdErr().TrimSpace().String(); msg != "" {
			return nil, fmt.Errorf("%s: %w: %s", name, err, msg)
		}
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return []byte(cmd.StdOut()), nil
}

const iosRuntimePrefix = "com.apple.CoreSimulator.SimRuntime.iOS-"

type simctlList struct {
	Devices map[string][]struct {
		UDID        string `json:"udid"`
		Name        string `json:"name"`
		State       string `json:"state"`
		IsAvailable bool   `json:"isAvailable"`
	} `json:"devices"`
}

// ListDevices returns the available iOS simulators, newest runtime first. The
// Manager sets their kind, platform and connector.
func ListDevices(ctx context.Context, run Runner) ([]api.ScreenTarget, error) {
	out, err := run(ctx, "xcrun", "simctl", "list", "devices", "-j")
	if err != nil {
		return nil, fmt.Errorf("sim: list devices: %w", err)
	}
	var l simctlList
	if err := json.Unmarshal(out, &l); err != nil {
		return nil, fmt.Errorf("sim: parse device list: %w", err)
	}
	var keys []string
	for k := range l.Devices {
		if strings.HasPrefix(k, iosRuntimePrefix) {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool { return runtimeLess(keys[j], keys[i]) })
	devs := []api.ScreenTarget{}
	for _, k := range keys {
		rt := "iOS " + strings.ReplaceAll(strings.TrimPrefix(k, iosRuntimePrefix), "-", ".")
		for _, d := range l.Devices[k] {
			if !d.IsAvailable {
				continue
			}
			devs = append(devs, api.ScreenTarget{ID: d.UDID, Name: d.Name, Runtime: rt, State: screenState(d.State)})
		}
	}
	return devs, nil
}

// DeviceState returns the state of the iOS simulator udid. A device that is
// not listed reads as off.
func DeviceState(ctx context.Context, run Runner, udid string) (api.ScreenState, error) {
	devs, err := ListDevices(ctx, run)
	if err != nil {
		return "", err
	}
	for _, d := range devs {
		if d.ID == udid {
			return d.State, nil
		}
	}
	return api.ScreenStateOff, nil
}

// screenState maps a simctl device state to a screen state. Shutdown,
// Creating and any state it does not know read as off.
func screenState(s string) api.ScreenState {
	switch s {
	case "Booting":
		return api.ScreenStateStarting
	case "Booted":
		return api.ScreenStateOn
	case "Shutting Down":
		return api.ScreenStateStopping
	}
	return api.ScreenStateOff
}

// runtimeLess orders runtime keys by their numeric version parts.
func runtimeLess(a, b string) bool {
	pa := strings.Split(strings.TrimPrefix(a, iosRuntimePrefix), "-")
	pb := strings.Split(strings.TrimPrefix(b, iosRuntimePrefix), "-")
	for i := 0; i < len(pa) && i < len(pb); i++ {
		// A non-numeric segment counts as 0.
		x, _ := strconv.Atoi(pa[i])
		y, _ := strconv.Atoi(pb[i])
		if x != y {
			return x < y
		}
	}
	return len(pa) < len(pb)
}
