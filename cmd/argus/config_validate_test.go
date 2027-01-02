package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MunifTanjim/argus/internal/config"
)

// runValidate runs `argus config validate` with init.lua next to an empty
// config.yaml, and returns its stdout, its stderr, and its error.
func runValidate(t *testing.T, lua string) (string, string, error) {
	t.Helper()
	withConfigFile(t, "")
	if lua != "" {
		if err := os.WriteFile(filepath.Join(config.ConfigDir, "init.lua"), []byte(lua), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var out, errOut bytes.Buffer
	root := newRootCmd("test")
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs([]string{"config", "validate"})
	err := root.Execute()
	return out.String(), errOut.String(), err
}

func TestConfigValidateValid(t *testing.T) {
	out, errOut, err := runValidate(t, "")
	if err != nil || out != "config is valid\n" || errOut != "" {
		t.Errorf("err = %v, stdout = %q, stderr = %q", err, out, errOut)
	}
}

func TestConfigValidateWarningOnlyExitsZero(t *testing.T) {
	out, errOut, err := runValidate(t, `argus.set("appearance.palette", "nord")`)
	if err != nil {
		t.Errorf("err = %v, want nil: a warning alone must not fail", err)
	}
	if out != "config is valid, with 1 warning\n" {
		t.Errorf("stdout = %q", out)
	}
	want := "Warnings (1)\n  • argus.set: appearance.palette is deprecated; use appearance.theme\n\n"
	if errOut != want {
		t.Errorf("stderr = %q, want %q", errOut, want)
	}
}

func TestConfigValidateErrorExitsOne(t *testing.T) {
	out, errOut, err := runValidate(t, `argus.set("appearance.palette", "nord")`+"\n"+`argus.set("no.such.key", 1)`)
	if !errors.Is(err, errSilent) {
		t.Errorf("err = %v, want errSilent (exit 1)", err)
	}
	if out != "" {
		t.Errorf("stdout = %q, want empty", out)
	}
	errSec, rest, ok := strings.Cut(errOut, "\n\nWarnings (1)\n")
	if !ok || !strings.HasPrefix(errSec, "Errors (1)\n  • ") || !strings.Contains(errSec, `unknown key "no.such.key"`) {
		t.Errorf("stderr = %q, want the errors section, then the warnings section", errOut)
	}
	if !strings.HasSuffix(rest, "\n\nconfig is not valid: 1 error, 1 warning\n") {
		t.Errorf("stderr = %q, want the summary last", errOut)
	}
}

func TestPrintProblemsIndentsLaterLines(t *testing.T) {
	var b bytes.Buffer
	printProblems(&b, "Errors", nil, []string{"init.lua:1: boom\nstack traceback:\n\t[G]: ?"})
	want := "Errors (1)\n  • init.lua:1: boom\n    stack traceback:\n    \t[G]: ?\n\n"
	if b.String() != want {
		t.Errorf("got %q, want %q", b.String(), want)
	}
}

func TestConfigValidateScreenSettings(t *testing.T) {
	out, errOut, err := runValidate(t, `argus.set("screen.disabled", true)
argus.set("screen.simulator.ios.serve-sim.command", {"bunx", "serve-sim"})`)
	if err != nil || out != "config is valid\n" || errOut != "" {
		t.Errorf("good values: err = %v, stdout = %q, stderr = %q", err, out, errOut)
	}
	out, errOut, err = runValidate(t, `argus.set("screen.disabled", "yes")`)
	if !errors.Is(err, errSilent) {
		t.Errorf("bad value: err = %v, want errSilent (exit 1)", err)
	}
	if out != "" || !strings.HasPrefix(errOut, "Errors (1)\n") || !strings.Contains(errOut, "screen.disabled must be a boolean") {
		t.Errorf("bad value: stdout = %q, stderr = %q", out, errOut)
	}
}

// TestConfigValidateLuaErrorOnce: the TUI and the node both stop at a Lua
// error; validate lists it once.
func TestConfigValidateLuaErrorOnce(t *testing.T) {
	_, errOut, err := runValidate(t, `error("boom")`)
	if !errors.Is(err, errSilent) || !strings.HasPrefix(errOut, "Errors (1)\n") {
		t.Errorf("err = %v, stderr = %q", err, errOut)
	}
}

// TestConfigValidateTimeoutOnce: both runs time out, and their messages may
// differ; validate lists the TUI's only.
func TestConfigValidateTimeoutOnce(t *testing.T) {
	_, errOut, err := runValidate(t, `while true do local x = 1 end`)
	if !errors.Is(err, errSilent) || !strings.HasPrefix(errOut, "Errors (1)\n") {
		t.Errorf("err = %v, stderr = %q", err, errOut)
	}
}

// TestConfigValidateNodeOnlyLuaError: a Lua error only the node meets is
// listed. In the TUI, argus.exec runs; in the node it fails.
func TestConfigValidateNodeOnlyLuaError(t *testing.T) {
	_, errOut, err := runValidate(t, `assert(argus.exec({"true"}).ok, "exec failed")`)
	if !errors.Is(err, errSilent) || !strings.HasPrefix(errOut, "Errors (1)\n") || !strings.Contains(errOut, "exec failed") {
		t.Errorf("err = %v, stderr = %q", err, errOut)
	}
}

func TestConfigValidateUnknownConnector(t *testing.T) {
	out, errOut, err := runValidate(t, `argus.set("screen.simulator.ios.connector", "serve-simm")`)
	if err == nil || out != "" {
		t.Fatalf("got out %q, err %v; want an error", out, err)
	}
	if !strings.Contains(errOut, `screen.simulator.ios.connector: unknown connector "serve-simm" (valid: serve-sim)`) {
		t.Errorf("stderr %q", errOut)
	}
}
