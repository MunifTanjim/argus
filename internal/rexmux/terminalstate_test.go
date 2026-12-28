package rexmux

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestTerminalStateMissing(t *testing.T) {
	s, err := loadTerminalState(filepath.Join(t.TempDir(), "none.json"))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if s.Terminals == nil || len(s.Terminals) != 0 || s.SessionID != "" {
		t.Fatalf("state = %+v, want empty with non-nil map", s)
	}
}

func TestTerminalStateRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "rex-terminals.json")
	want := terminalState{
		SessionID: "session:1",
		Terminals: map[string]string{"block:a": "ws1", "block:b": ""},
	}
	if err := saveTerminalState(path, want); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := loadTerminalState(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("mode = %o, want 600", mode)
	}
}

func TestTerminalStateCorrupt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rex-terminals.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := loadTerminalState(path)
	if !errors.Is(err, errCorruptTerminalState) {
		t.Fatalf("err = %v, want errCorruptTerminalState", err)
	}
	if s.Terminals == nil || len(s.Terminals) != 0 || s.SessionID != "" {
		t.Fatalf("state = %+v, want empty with non-nil map", s)
	}
}

func TestTerminalStateAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rex-terminals.json")
	s := terminalState{SessionID: "session:1", Terminals: map[string]string{"block:a": ""}}
	if err := saveTerminalState(path, s); err != nil {
		t.Fatal(err)
	}
	if err := saveTerminalState(path, s); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "rex-terminals.json" {
		t.Fatalf("directory entries = %v, want only the state file", entries)
	}
}

func TestNewReadsTerminalSession(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rex-terminals.json")
	if err := saveTerminalState(path, terminalState{SessionID: "session:s", Terminals: map[string]string{}}); err != nil {
		t.Fatal(err)
	}
	if got := New(Options{TerminalState: path}).termSession; got != "session:s" {
		t.Fatalf("termSession = %q, want session:s", got)
	}
}
