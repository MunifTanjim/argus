package rexmux

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/MunifTanjim/argus/internal/atomicfile"
)

// terminalState is the record of the Rex blocks that argus created as terminals.
type terminalState struct {
	SessionID string `json:"session_id"`
	// Terminals maps a block ID to its workspace ID ("" for none).
	Terminals map[string]string `json:"terminals"`
}

func emptyTerminalState() terminalState {
	return terminalState{Terminals: map[string]string{}}
}

// errCorruptTerminalState wraps the error of a state file that is not valid JSON.
var errCorruptTerminalState = errors.New("rex: corrupt terminal state file")

// loadTerminalState reads the state file. A missing or corrupt file gives an
// empty state. A corrupt file also gives an error that wraps
// errCorruptTerminalState.
func loadTerminalState(path string) (terminalState, error) {
	empty := emptyTerminalState()
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return empty, nil
	}
	if err != nil {
		return empty, err
	}
	var s terminalState
	if err := json.Unmarshal(data, &s); err != nil {
		return empty, fmt.Errorf("%w: %w", errCorruptTerminalState, err)
	}
	if s.Terminals == nil {
		s.Terminals = map[string]string{}
	}
	return s, nil
}

// saveTerminalState writes the state file atomically.
func saveTerminalState(path string, s terminalState) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return atomicfile.Write(path, data)
}
