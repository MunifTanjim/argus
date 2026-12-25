package sshconn

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
)

// noDeadlineConn makes deadlines no-ops, matching execConn, to assert
// coder/websocket tolerates that.
type noDeadlineConn struct{ net.Conn }

func (noDeadlineConn) SetDeadline(time.Time) error      { return nil }
func (noDeadlineConn) SetReadDeadline(time.Time) error  { return nil }
func (noDeadlineConn) SetWriteDeadline(time.Time) error { return nil }

// TestWebSocketOverCustomDialerNoDeadlines proves api.DialWS works through a
// DialContext returning a conn with no-op deadlines — how the ssh transport plugs in.
func TestWebSocketOverCustomDialerNoDeadlines(t *testing.T) {
	srv := api.NewServer()
	srv.Handle("echo", func(_ context.Context, params json.RawMessage) (any, error) {
		var n int
		if err := json.Unmarshal(params, &n); err != nil {
			return nil, err
		}
		return n, nil
	})

	hs := httptest.NewServer(srv.WSHandler(nil))
	defer hs.Close()

	client := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			return noDeadlineConn{c}, nil // exercise no-op deadlines
		},
	}}

	wsURL := "ws://" + hs.Listener.Addr().String() + "/"
	c, err := api.DialWS(context.Background(), wsURL, "", client)
	if err != nil {
		t.Fatalf("DialWS: %v", err)
	}
	defer c.Close()

	var out int
	if err := c.Call("echo", 42, &out); err != nil {
		t.Fatalf("Call: %v", err)
	}
	if out != 42 {
		t.Errorf("echo = %d, want 42", out)
	}
}

// TestDialRoundTrip drives Dial against a fake "ssh" that just cats stdin to stdout,
// verifying the execConn carries bytes both ways and that Close tears the process down.
func TestDialRoundTrip(t *testing.T) {
	restore := command
	t.Cleanup(func() { command = restore })

	// Ignore ssh args; behave as a bidirectional pipe.
	bin := writeFakeBin(t, "#!/bin/sh\nexec cat\n")
	command = func(_, _, _ string) *exec.Cmd { return exec.Command(bin) }

	conn, err := Dial("user@host", "127.0.0.1:8443", "", nil)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}

	msg := []byte("hello over ssh\n")
	if _, err := conn.Write(msg); err != nil {
		t.Fatalf("Write: %v", err)
	}
	buf := make([]byte, len(msg))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("Read: %v", err)
	}
	if string(buf) != string(msg) {
		t.Errorf("round-trip = %q, want %q", buf, msg)
	}

	// Close kills `cat`; a killed process yields a non-nil wait error, which is fine.
	_ = conn.Close()
	// A second Close must not panic or block.
	_ = conn.Close()
}

// TestDialThreadsSSHPort asserts the SSH port reaches the ssh invocation as -p only
// when set, by capturing the args the command builder is asked to produce.
func TestDialThreadsSSHPort(t *testing.T) {
	restore := command
	t.Cleanup(func() { command = restore })

	bin := writeFakeBin(t, "#!/bin/sh\nexec cat\n")
	var gotPort string
	command = func(_, _, sshPort string) *exec.Cmd {
		gotPort = sshPort
		return exec.Command(bin)
	}

	for _, port := range []string{"", "2222"} {
		gotPort = "<unset>"
		conn, err := Dial("user@host", "127.0.0.1:8443", port, nil)
		if err != nil {
			t.Fatalf("Dial(%q): %v", port, err)
		}
		_ = conn.Close()
		if gotPort != port {
			t.Errorf("ssh port = %q, want %q", gotPort, port)
		}
	}
}

func TestExecConnDeadlinesAreNoops(t *testing.T) {
	c := &execConn{}
	if c.SetDeadline(time.Now()) != nil || c.SetReadDeadline(time.Now()) != nil || c.SetWriteDeadline(time.Now()) != nil {
		t.Error("deadlines should be no-ops returning nil")
	}
	if c.LocalAddr().Network() != "ssh" || c.RemoteAddr().String() != "ssh" {
		t.Error("stub addrs should report ssh")
	}
}

func writeFakeBin(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-ssh")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake bin: %v", err)
	}
	return path
}

func TestDialCommandArgs(t *testing.T) {
	var got []string
	orig := sshCommand
	defer func() { sshCommand = orig }()
	sshCommand = func(args []string) *exec.Cmd {
		got = args
		return exec.Command("cat")
	}
	c, err := DialCommand("u@h", "2222", []string{"argus", "bridge"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	want := []string{"-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes", "-o", "ForwardAgent=no",
		"-o", "ClearAllForwardings=yes", "-o", "ForwardX11=no", "-o", "ControlMaster=no", "-o", "ControlPath=none",
		"-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=2", "-T", "-p", "2222", "--", "u@h", "argus", "bridge"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("args = %v\nwant   %v", got, want)
	}

	DialCommand("h", "", []string{"x"}, nil)
	if got[len(got)-3] != "--" || got[len(got)-2] != "h" {
		t.Fatalf("no-port args = %v", got)
	}
	for _, a := range got {
		if a == "-p" {
			t.Fatalf("unexpected -p: %v", got)
		}
	}
}

func TestParseSSHTarget(t *testing.T) {
	ok := []struct{ raw, dest, port string }{
		{"ssh://h", "h", ""},
		{"ssh://u@h", "u@h", ""},
		{"ssh://u@h:2222", "u@h", "2222"},
		{"ssh://h:22/", "h", "22"},
	}
	for _, tc := range ok {
		d, p, err := ParseSSHTarget(tc.raw)
		if err != nil || d != tc.dest || p != tc.port {
			t.Errorf("%s = %q,%q,%v want %q,%q", tc.raw, d, p, err, tc.dest, tc.port)
		}
	}
	for _, raw := range []string{"ssh://-oProxyCommand=x@h", "ssh://u@-h", "ssh://", "ssh://h/p", "ssh://h?port=1", "http://h"} {
		if _, _, err := ParseSSHTarget(raw); err == nil {
			t.Errorf("%s: want error", raw)
		}
	}
}

func TestSSHErrorIncludesStderr(t *testing.T) {
	orig := sshCommand
	t.Cleanup(func() { sshCommand = orig })
	bin := writeFakeBin(t, "#!/bin/sh\necho 'argus: command not found' >&2\nexit 127\n")
	sshCommand = func([]string) *exec.Cmd { return exec.Command(bin) }
	conn, err := DialCommand("user@box", "", []string{"argus", "bridge"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := io.ReadAll(conn); err != nil {
		t.Fatal(err)
	}
	got := Explain(conn, "user@box", io.EOF)
	want := "ssh to user@box: exit status 127: argus: command not found"
	if got == nil || got.Error() != want {
		t.Fatalf("err = %v, want %q", got, want)
	}
	if !errors.Is(got, io.EOF) {
		t.Fatalf("err %v does not wrap the cause", got)
	}
}

// While ssh is still running, the error keeps the cause and adds the tail.
func TestExplainKeepsCauseWhileRunning(t *testing.T) {
	orig, origWait := sshCommand, explainWait
	t.Cleanup(func() { sshCommand, explainWait = orig, origWait })
	explainWait = 50 * time.Millisecond
	bin := writeFakeBin(t, "#!/bin/sh\necho 'banner text' >&2\nexec sleep 10\n")
	sshCommand = func([]string) *exec.Cmd { return exec.Command(bin) }
	conn, err := DialCommand("user@box", "", []string{"argus", "bridge"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	deadline := time.Now().Add(5 * time.Second)
	for conn.(*execConn).tail.String() == "" {
		if time.Now().After(deadline) {
			t.Fatal("no stderr captured")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cause := errors.New("identify: timed out")
	got := Explain(conn, "user@box", cause)
	want := "ssh to user@box: identify: timed out (ssh: banner text)"
	if got == nil || got.Error() != want {
		t.Fatalf("err = %v, want %q", got, want)
	}
	if !errors.Is(got, cause) {
		t.Fatalf("err %v does not wrap the cause", got)
	}
}

// Only the last 4 KiB of stderr is kept.
func TestStderrTailKeepsLast4KiB(t *testing.T) {
	var tail stderrTail
	_, _ = tail.Write(bytes.Repeat([]byte("a"), 3000))
	_, _ = tail.Write(bytes.Repeat([]byte("b"), 3000))
	got := tail.String()
	if len(got) != stderrTailSize || got != strings.Repeat("a", 1096)+strings.Repeat("b", 3000) {
		t.Fatalf("tail = %d bytes", len(got))
	}
}

// Close returns even when a descendant of ssh keeps the pipes open.
func TestCloseWithLingeringChild(t *testing.T) {
	prev := waitDelay
	waitDelay = 200 * time.Millisecond
	t.Cleanup(func() { waitDelay = prev })
	orig := sshCommand
	t.Cleanup(func() { sshCommand = orig })
	bin := writeFakeBin(t, "#!/bin/sh\nsleep 30 &\nexec cat\n")
	sshCommand = func([]string) *exec.Cmd { return exec.Command(bin) }
	conn, err := DialCommand("box", "", []string{"argus"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = conn.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close hung")
	}
}

// A last stderr line without a newline is logged once ssh exits.
func TestStderrFinalLineLogged(t *testing.T) {
	var buf bytes.Buffer
	tail := &stderrTail{log: slog.New(slog.NewTextHandler(&buf, nil))}
	_, _ = tail.Write([]byte("no newline"))
	tail.flush()
	if !strings.Contains(buf.String(), "no newline") {
		t.Fatalf("log = %q", buf.String())
	}
}

// A stderr line the same ssh command wrote on its previous run is not warned
// about again, so a persistent failure warns once across retries.
func TestStderrRepeatedLineWarnsOnce(t *testing.T) {
	lastLines.Clear()
	t.Cleanup(lastLines.Clear)
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	run := func(key string, lines string) {
		tail := newStderrTail(key, log)
		_, _ = tail.Write([]byte(lines))
		tail.flush()
	}
	run("ssh a", "Permission denied (publickey).\n")
	run("ssh a", "Permission denied (publickey).\n")
	run("ssh b", "Permission denied (publickey).\n")
	run("ssh a", "Connection refused\n")
	run("ssh a", "Permission denied (publickey).\n")
	if n := strings.Count(buf.String(), "level=WARN"); n != 4 {
		t.Fatalf("warned %d times, want 4:\n%s", n, buf.String())
	}
	if n := strings.Count(buf.String(), "level=DEBUG"); n != 1 {
		t.Fatalf("logged %d repeats at debug, want 1:\n%s", n, buf.String())
	}
}

// A gateway reached over ssh -W that fails before sending a byte reports what
// ssh said, through whatever reads the conn (here a WebSocket dial).
func TestDialFailureIncludesStderr(t *testing.T) {
	restore := command
	t.Cleanup(func() { command = restore })
	bin := writeFakeBin(t, "#!/bin/sh\necho 'user@gw: Permission denied (publickey).' >&2\nexit 255\n")
	command = func(_, _, _ string) *exec.Cmd { return exec.Command(bin) }
	client := &http.Client{Transport: &http.Transport{
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			return Dial("user@gw", "127.0.0.1:8443", "", nil)
		},
	}}
	_, err := api.DialWS(context.Background(), "ws://gw:8443/node", "", client)
	if err == nil {
		t.Fatal("dial through a failing ssh succeeded")
	}
	if !strings.Contains(err.Error(), "Permission denied (publickey)") || !strings.Contains(err.Error(), "exit status 255") {
		t.Fatalf("err = %v, want ssh's exit status and stderr", err)
	}
}

// Once bytes have flowed, a read error is the conn's own: a gateway that
// closes a working link reads as EOF.
func TestDialEOFAfterDataUnexplained(t *testing.T) {
	restore := command
	t.Cleanup(func() { command = restore })
	bin := writeFakeBin(t, "#!/bin/sh\nprintf hi\necho 'bye' >&2\nexit 1\n")
	command = func(_, _, _ string) *exec.Cmd { return exec.Command(bin) }
	conn, err := Dial("user@gw", "127.0.0.1:8443", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	b, err := io.ReadAll(conn)
	if err != nil || string(b) != "hi" {
		t.Fatalf("ReadAll = %q, %v; want hi, nil", b, err)
	}
}
