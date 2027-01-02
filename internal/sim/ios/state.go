package ios

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// State is the part of serve-sim's per-device state file,
// server-<udid>.json in its state directory, that the connector reads.
type State struct {
	Port int `json:"port"`
}

// DefaultStateDir returns the directory serve-sim writes state files to.
func DefaultStateDir() string {
	return filepath.Join(os.TempDir(), "serve-sim")
}

// ReadState reads server-<udid>.json from dir. ok is false when the file does
// not exist. A udid that is empty, "." or ".." or contains a path separator is
// rejected before the filesystem is touched.
func ReadState(dir, udid string) (State, bool, error) {
	var s State
	if udid == "" || udid == "." || udid == ".." || strings.ContainsAny(udid, `/\`) || filepath.Base(udid) != udid {
		return s, false, fmt.Errorf("sim: invalid udid %q", udid)
	}
	data, err := os.ReadFile(filepath.Join(dir, "server-"+udid+".json"))
	if errors.Is(err, fs.ErrNotExist) {
		return s, false, nil
	}
	if err != nil {
		return s, false, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return State{}, false, err
	}
	return s, true, nil
}
