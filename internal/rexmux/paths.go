package rexmux

import (
	"context"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/MunifTanjim/argus/internal/config"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/tmux"
)

// macAppBinary is the rex CLI inside the Rex app on macOS.
const macAppBinary = "/Applications/Rex.app/Contents/Helpers/Rex Server.rex/Contents/MacOS/rex"

// privateDir holds the private server's socket, state, config, and log.
func privateDir() string { return config.GetDataPath("rex") }

// privateSocket is the Unix socket of the private server.
func privateSocket() string { return socketIn(privateDir()) }

// socketIn is the socket of the private server that keeps its files in dir.
func socketIn(dir string) string { return filepath.Join(dir, "rex.sock") }

// PrivateSocket is the Unix socket of the private server.
func PrivateSocket() string { return privateSocket() }

// PrivateServerURL is the REX_SERVER value that names the private server.
func PrivateServerURL() string { return "unix://" + privateSocket() }

// isPrivateServer reports whether a REX_SERVER value names the private server.
func isPrivateServer(rexServer string) bool {
	return rexServer != "" && socketPath(rexServer) == privateSocket()
}

// socketPath returns the file path of a unix:// URL or a bare path.
func socketPath(addr string) string {
	if rest, ok := strings.CutPrefix(addr, "unix://"); ok {
		if p, err := url.PathUnescape(rest); err == nil {
			return p
		}
		return rest
	}
	return addr
}

// userSocket returns the socket of the user's own Rex server: REX_SERVER when
// it is a Unix socket, else the first default socket that exists. When none
// exists, it is the first default socket, so a server that starts later is found.
func userSocket() string {
	if v := os.Getenv("REX_SERVER"); v != "" && !isPrivateServer(v) {
		if p := socketPath(v); strings.HasPrefix(p, "/") {
			return p
		}
	}
	candidates := userSocketCandidates()
	for _, p := range candidates {
		if fi, err := os.Stat(p); err == nil && fi.Mode()&os.ModeSocket != 0 {
			return p
		}
	}
	if len(candidates) > 0 {
		return candidates[0]
	}
	return ""
}

func userSocketCandidates() []string {
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "darwin" {
		return []string{filepath.Join(home, "Library", "Application Support", "rex", "server.sock")}
	}
	var out []string
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		out = append(out, filepath.Join(d, "rex", "server.sock"))
	}
	return append(out,
		filepath.Join("/run/user", strconv.Itoa(os.Getuid()), "rex", "server.sock"),
		"/run/rex/server.sock",
		"/var/run/rex/server.sock",
	)
}

// PaneFromEnv returns the block of a process that runs in a Rex block, from
// REX_BLOCK, and its server as a socket name: "rex-argus" when REX_SERVER names
// the private server, and "rex" when not. block is empty outside a Rex block.
func PaneFromEnv(getenv func(string) string) (block, socket string) {
	block = getenv("REX_BLOCK")
	if block == "" {
		return "", ""
	}
	if isPrivateServer(getenv("REX_SERVER")) {
		return block, string(session.TmuxServerRexArgus)
	}
	return block, string(session.TmuxServerRex)
}

// HookPane returns the pane that an agent hook runs in, and its socket, from
// the agent's environment. A tmux pane comes first: tmux can run inside a Rex
// block, and then the tmux pane is the agent's. A Rex block reports its server
// as the socket, as PaneFromEnv does.
func HookPane(getenv func(string) string) (pane, socket string) {
	pane = getenv("TMUX_PANE")
	if pane == "" {
		if b, s := PaneFromEnv(getenv); b != "" {
			return b, s
		}
	}
	return pane, tmux.SocketBaseFromEnv(getenv("TMUX"))
}

// FindBinary returns the rex CLI: configured when set, else the one in the macOS
// app, else a rex on PATH that is the Rex CLI. It is empty when none exists.
func FindBinary(configured string) string {
	if configured != "" {
		if p, err := exec.LookPath(configured); err == nil {
			return p
		}
		return ""
	}
	if runtime.GOOS == "darwin" {
		if fi, err := os.Stat(macAppBinary); err == nil && !fi.IsDir() {
			return macAppBinary
		}
	}
	if p, err := exec.LookPath("rex"); err == nil && isRex(p) {
		return p
	}
	return ""
}

// isRex reports whether bin is the Rex CLI: other tools, such as the Rex
// deployment tool, install a rex command too. It runs bin in the temporary
// directory, so a tool that reads files from its working directory finds none.
func isRex(bin string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "version")
	cmd.Dir = os.TempDir()
	out, err := cmd.Output()
	return err == nil && strings.HasPrefix(string(out), "rex ")
}
