package rexmux

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/rex"
)

// serverStartWait bounds how long StartPrivate waits for a new server to answer.
const serverStartWait = 10 * time.Second

// StartPrivate starts the private server with bin, unless it already answers on
// its socket. The server runs in its own process session with an empty config,
// so that it outlives the node, as the private tmux server does.
func StartPrivate(ctx context.Context, bin, dir string) error {
	sock := socketIn(dir)
	switch err := probe(ctx, sock); {
	case err == nil:
		return nil
	case !errors.Is(err, errNoListener):
		// A server that is busy, or too old, can still own the socket and run
		// agents: never replace it.
		return err
	}
	state := filepath.Join(dir, "state")
	if err := os.MkdirAll(state, 0o700); err != nil {
		return fmt.Errorf("rex: %w", err)
	}
	cfg := filepath.Join(dir, "init.lua")
	if err := os.WriteFile(cfg, nil, 0o600); err != nil {
		return fmt.Errorf("rex: %w", err)
	}
	// Each start gets a new log. The log of the run before stays, for a server
	// that crashed.
	logPath := filepath.Join(dir, "server.log")
	_ = os.Rename(logPath, logPath+".1")
	logf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("rex: %w", err)
	}
	defer logf.Close()
	// No server listens: a socket left by a server that died blocks the new
	// listener.
	_ = os.Remove(sock)
	cmd := exec.Command(bin, "server", "run",
		"--listen", "unix://"+sock,
		"--state-dir", state,
		"--config", cfg,
		// A restored block runs its command again, which would start agents that
		// nobody asked for. A tmux server that restarts has no panes either.
		"--restore=false",
	)
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("rex: start server: %w", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	// A server that does not answer is stopped, so a later try does not leave a
	// second one running.
	stop := func() { _ = cmd.Process.Kill() }

	deadline := time.NewTimer(serverStartWait)
	defer deadline.Stop()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case err := <-exited:
			return fmt.Errorf("rex: server exited at start (%v); see %s", err, logf.Name())
		case <-deadline.C:
			stop()
			return fmt.Errorf("rex: server did not answer in %s; see %s", serverStartWait, logf.Name())
		case <-ctx.Done():
			stop()
			return ctx.Err()
		case <-tick.C:
			switch err := probe(ctx, sock); {
			case err == nil:
				return nil
			case !errors.Is(err, errNoListener) && ctx.Err() == nil:
				// The new server answers but refuses the handshake, as a
				// Rex that is too old does.
				stop()
				return err
			}
		}
	}
}

// errNoListener is the error of probe when no server listens on the socket.
var errNoListener = errors.New("rex: no server listens on the socket")

// probe returns nil when a Rex server answers on sock, and errNoListener when no
// server listens on it. Any other error comes from a server that listens.
func probe(ctx context.Context, sock string) error {
	c, err := dial(ctx, sock)
	if err != nil {
		return err
	}
	_ = c.Close()
	return nil
}

// dial connects to the server on sock. It returns errNoListener when no server
// listens there: the socket file is missing, or the connection is refused.
func dial(ctx context.Context, sock string) (*rex.Control, error) {
	if _, err := os.Stat(sock); err != nil {
		return nil, errNoListener
	}
	c, err := rex.Dial(ctx, sock, clientName)
	if api.SocketAbsent(err) {
		return nil, errNoListener
	}
	return c, err
}
