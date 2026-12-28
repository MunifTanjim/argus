package tmux

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTerminalsLifecycle(t *testing.T) {
	c := testClient(t)
	ctx := context.Background()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	if ts, err := c.ListTerminals(ctx); err != nil || len(ts) != 0 {
		t.Fatalf("ListTerminals with no server = %v, %v; want none, nil", ts, err)
	}
	a, err := c.NewTerminal(ctx, dir, "")
	if err != nil {
		t.Fatalf("NewTerminal a: %v", err)
	}
	b, err := c.NewTerminal(ctx, dir, "")
	if err != nil {
		t.Fatalf("NewTerminal b: %v", err)
	}
	ts, err := c.ListTerminals(ctx)
	if err != nil {
		t.Fatalf("ListTerminals: %v", err)
	}
	if len(ts) != 2 || ts[0].ID != a || ts[1].ID != b {
		t.Fatalf("terminals = %+v, want [%s %s] in order", ts, a, b)
	}
	for _, tm := range ts {
		if tm.Name != "" || tm.CurrentPath != dir {
			t.Errorf("terminal = %+v, want no name and path %s", tm, dir)
		}
	}

	if err := c.RenameTerminal(ctx, a, "build"); err != nil {
		t.Fatalf("RenameTerminal: %v", err)
	}
	ts, _ = c.ListTerminals(ctx)
	if len(ts) != 2 || ts[0].Name != "build" {
		t.Fatalf("terminals = %+v, want %s named build", ts, a)
	}

	if err := c.KillTerminal(ctx, a); err != nil {
		t.Fatalf("KillTerminal: %v", err)
	}
	ts, _ = c.ListTerminals(ctx)
	if len(ts) != 1 || ts[0].ID != b {
		t.Fatalf("terminals = %+v, want only %s", ts, b)
	}
}

func TestTerminalsWorkspace(t *testing.T) {
	c := testClient(t)
	ctx := context.Background()
	id, err := c.NewTerminal(ctx, t.TempDir(), "ws1")
	if err != nil {
		t.Fatalf("NewTerminal: %v", err)
	}
	ts, _ := c.ListTerminals(ctx)
	if len(ts) != 1 || ts[0].ID != id || ts[0].WorkspaceID != "ws1" {
		t.Fatalf("terminals = %+v, want %s in ws1", ts, id)
	}
}

func TestNewTerminalKillsOnWorkspaceFailure(t *testing.T) {
	// The fake tmux records each call, fails set-option, and creates window @1.
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	bin := filepath.Join(dir, "faketmux")
	script := "#!/bin/sh\n" +
		"echo \"$*\" >> " + calls + "\n" +
		"case \"$*\" in\n" +
		"*set-option*) echo 'set-option failed' >&2; exit 1 ;;\n" +
		"*new-window*) echo @1 ;;\n" +
		"esac\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	c := &Client{bin: bin, socket: "priv"}

	if _, err := c.NewTerminal(context.Background(), dir, "ws1"); err == nil || !strings.Contains(err.Error(), "set-option failed") {
		t.Fatalf("NewTerminal err = %v, want the set-option error", err)
	}
	b, _ := os.ReadFile(calls)
	if !strings.Contains(string(b), "kill-window -t @1") {
		t.Fatalf("calls = %q, want kill-window -t @1", b)
	}
}

func TestTerminalHolds(t *testing.T) {
	c := testClient(t)
	ctx := context.Background()
	a, err := c.NewTerminal(ctx, t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := c.NewTerminal(ctx, t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	info, err := c.WindowInfo(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	pane := info.ActivePane

	for _, tc := range []struct {
		id, pane string
		want     bool
	}{
		{a, pane, true},
		{b, pane, false},
		{a, "%999", false},
	} {
		got, err := c.TerminalHolds(ctx, tc.id, tc.pane)
		if err != nil || got != tc.want {
			t.Errorf("TerminalHolds(%s, %s) = %v, %v; want %v, nil", tc.id, tc.pane, got, err, tc.want)
		}
	}
}
