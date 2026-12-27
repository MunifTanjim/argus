package main

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/creack/pty"

	"github.com/MunifTanjim/argus/internal/config"
	"github.com/MunifTanjim/argus/internal/rexmux"
)

func TestSpawnDetachFlag(t *testing.T) {
	f := newSpawnCmd().Flags().Lookup("detach")
	if f == nil {
		t.Fatal("spawn must register a --detach flag")
	}
	if f.Shorthand != "d" {
		t.Errorf("--detach shorthand = %q, want %q", f.Shorthand, "d")
	}
}

func TestSpawnPassesAgentFlagsThrough(t *testing.T) {
	cmd := newSpawnCmd()
	if err := cmd.ParseFlags([]string{"-d", "claude", "--resume"}); err != nil {
		t.Fatalf("ParseFlags: %v", err)
	}
	if detach, _ := cmd.Flags().GetBool("detach"); !detach {
		t.Error("-d before the agent must set detach")
	}
	if got := cmd.Flags().Args(); len(got) != 2 || got[0] != "claude" || got[1] != "--resume" {
		t.Errorf("passthrough args = %v, want [claude --resume]", got)
	}
}

// argusCommand returns the argus CLI as a child process of the test binary,
// with env added to the test's environment.
func argusCommand(env []string, args ...string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(append(os.Environ(), "ARGUS_TEST_RUN_MAIN=1"), env...)
	return cmd
}

// runArgus runs the argus CLI in a child process with env added, and returns
// its stderr.
func runArgus(t *testing.T, env []string, args ...string) (string, error) {
	t.Helper()
	cmd := argusCommand(env, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stderr.String(), err
}

func TestSpawnMuxFlag(t *testing.T) {
	stderr, err := runArgus(t, nil, "spawn", "--no-config", "--mux", "herdr", "claude")
	if err == nil {
		t.Fatal("argus spawn --mux herdr: got no error")
	}
	if !strings.Contains(stderr, "tmux, rex") {
		t.Errorf("stderr = %q, want the list %q", stderr, "tmux, rex")
	}
}

// writeConfig writes a config file with body, and returns its path.
func writeConfig(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestResolveSpawnMux(t *testing.T) {
	const badMouse = "tui:\n  mouse: bogus\n"
	cases := []struct {
		name     string
		flag     config.MuxKind
		body     string
		want     config.MuxKind
		wantPath string
	}{
		{name: "invalid unrelated key", body: badMouse, want: config.MuxTmux},
		{name: "invalid unrelated key with mux.spawn rex", body: badMouse + "mux:\n  spawn: rex\nrex:\n  path: /opt/rex\n", want: config.MuxRex, wantPath: "/opt/rex"},
		{name: "flag wins", flag: config.MuxTmux, body: "mux:\n  spawn: rex\n", want: config.MuxTmux},
		{name: "flag rex", flag: config.MuxRex, body: "rex:\n  path: /opt/rex\n", want: config.MuxRex, wantPath: "/opt/rex"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			kind, rexPath, warn, err := resolveSpawnMux(string(c.flag), writeConfig(t, c.body), false)
			if err != nil || warn != nil {
				t.Fatalf("got warn %v, err %v", warn, err)
			}
			if kind != c.want || rexPath != c.wantPath {
				t.Errorf("got (%q, %q), want (%q, %q)", kind, rexPath, c.want, c.wantPath)
			}
		})
	}
}

func TestResolveSpawnMuxUnknownKind(t *testing.T) {
	_, _, _, err := resolveSpawnMux("", writeConfig(t, "mux:\n  spawn: herdr\n"), false)
	if err == nil || !strings.Contains(err.Error(), "mux.spawn") || !strings.Contains(err.Error(), "tmux, rex") {
		t.Fatalf("err = %v, want an unknown mux.spawn error that lists tmux, rex", err)
	}
}

func TestResolveSpawnMuxUnreadableConfig(t *testing.T) {
	kind, _, warn, err := resolveSpawnMux("", writeConfig(t, "mux: [unclosed\n"), false)
	if err != nil {
		t.Fatal(err)
	}
	if kind != config.MuxTmux || warn == nil {
		t.Fatalf("got (%q, warn %v), want tmux with a warning", kind, warn)
	}
}

// TestResolveSpawnMuxUnreadableConfigEnv checks that ARGUS_MUX_SPAWN still
// counts when the config file cannot be read.
func TestResolveSpawnMuxUnreadableConfigEnv(t *testing.T) {
	t.Setenv("ARGUS_MUX_SPAWN", "rex")
	t.Setenv("ARGUS_REX_PATH", "/opt/rex")
	kind, rexPath, warn, err := resolveSpawnMux("", writeConfig(t, "mux: [unclosed\n"), false)
	if err != nil {
		t.Fatal(err)
	}
	if kind != config.MuxRex || rexPath != "/opt/rex" || warn == nil {
		t.Fatalf("got (%q, %q, warn %v), want (rex, /opt/rex) with a warning", kind, rexPath, warn)
	}
}

func TestSpawnRunScriptRexHasNoTmux(t *testing.T) {
	if strings.Contains(spawnRunScriptRex, "tmux") {
		t.Errorf("spawnRunScriptRex names tmux:\n%s", spawnRunScriptRex)
	}
}

// rexSpawnEnv makes a short XDG data dir, so the private Rex server of a child
// argus is the test's own, and a fake claude that runs script. It returns the
// child's env, the private socket, and a new project dir to spawn in. The
// server stops at the end of the test.
func rexSpawnEnv(t *testing.T, script string) (env []string, sock, project string) {
	t.Helper()
	if testing.Short() {
		t.Skip("starts a Rex server")
	}
	if rexmux.FindBinary("") == "" {
		t.Skip("no rex binary")
	}
	data := shortTempDir(t)
	sock = filepath.Join(data, "argus", "rex", "rex.sock")
	stopRexAt(t, sock)
	project = filepath.Join(data, "proj")
	binDir := filepath.Join(data, "bin")
	for _, d := range []string{project, binDir} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(binDir, "claude"), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	env = []string{
		"XDG_DATA_HOME=" + data,
		"PATH=" + binDir + string(os.PathListSeparator) + os.Getenv("PATH"),
	}
	return env, sock, project
}

// TestSpawnRexDetach runs `argus spawn --mux rex --detach` with a fake claude
// on PATH, and finds its block on the test's private Rex server.
func TestSpawnRexDetach(t *testing.T) {
	env, sock, project := rexSpawnEnv(t, "exec sleep 30")
	cmd := argusCommand(env, "spawn", "--no-config", "--mux", "rex", "--detach", "claude")
	cmd.Dir = project
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("argus spawn --mux rex --detach: %v; stderr: %q", err, stderr.String())
	}

	m := rexmux.New(rexmux.Options{Socket: sock, Private: true})
	t.Cleanup(m.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	panes, err := m.ListPanes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(panes) != 1 {
		t.Fatalf("panes: got %d, want 1: %+v", len(panes), panes)
	}
	if p := panes[0]; p.SessionName != "proj" || p.Dead {
		t.Errorf("pane = %+v, want a live block in session %q", p, "proj")
	}
}

// TestSpawnRexAttach runs `argus spawn --mux rex` on a PTY with a fake claude
// that fails at once: the shim pauses, and Enter ends argus spawn with the
// agent's exit code.
func TestSpawnRexAttach(t *testing.T) {
	env, _, project := rexSpawnEnv(t, "echo fake-agent-ran; exit 3")
	cmd := argusCommand(env, "spawn", "--no-config", "--mux", "rex", "claude")
	cmd.Dir = project
	stderr := &syncBuffer{}
	cmd.Stderr = stderr // pty.StartWithSize keeps a set Stderr
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: 100, Rows: 30})
	if err != nil {
		t.Fatal(err)
	}
	defer ptmx.Close()
	out := &syncBuffer{}
	go func() { _, _ = io.Copy(out, ptmx) }()
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-exited
	})

	const pause = "[claude exited (code 3) · Enter to close]"
	waitFor(t, "the pause message on the PTY", 10*time.Second, func() bool { return strings.Contains(out.String(), pause) }, out.String)
	if _, err := ptmx.Write([]byte("\r")); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-exited:
		exited <- err // for the cleanup
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != 3 {
			t.Fatalf("argus spawn: got %v, want exit status 3; stderr: %q", err, stderr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("argus spawn did not exit after Enter; output: %q", out.String())
	}
	// The attach draws on the alternate screen, and leaves it with the modes
	// reset, so the shell's screen comes back.
	waitFor(t, "the mode reset and the alternate screen end", 2*time.Second, func() bool {
		return strings.HasSuffix(out.String(), attachReset+ansi.ResetModeAltScreenSaveCursor)
	}, out.String)
	if o := out.String(); !strings.HasPrefix(o, ansi.SetModeAltScreenSaveCursor+ansi.SetModeFocusEvent) || strings.Contains(o, "\x1bc") {
		t.Errorf("output %q does not start on the alternate screen with focus reporting, or has a full reset", o)
	}
}
