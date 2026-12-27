package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/MunifTanjim/argus/internal/adapter"
	"github.com/MunifTanjim/argus/internal/adapters"
	"github.com/MunifTanjim/argus/internal/config"
	"github.com/MunifTanjim/argus/internal/mux"
	"github.com/MunifTanjim/argus/internal/rexmux"
	"github.com/MunifTanjim/argus/internal/shell"
	"github.com/MunifTanjim/argus/internal/spawn"
	"github.com/MunifTanjim/argus/internal/tmux"
)

// newSpawnCmd builds `argus spawn <agent> [args…]`: run an agent inside tmux or
// Rex (on argus's private server) and attach to it, the mux hidden. Self-contained
// — a node, if running, discovers the session; if not, it's just a normal agent run.
func newSpawnCmd() *cobra.Command {
	var detach bool
	var muxFlag string
	cmd := &cobra.Command{
		Use:   "spawn <agent> [args…]",
		Short: "Run an agent inside tmux or Rex so argus can watch and control it",
		Long: "Launch an AI coding agent inside tmux or Rex and attach to it. The mux stays " +
			"invisible, so it feels like running the agent directly — but argus can now " +
			"watch and control the session. Everything after <agent> is passed straight " +
			"to the agent (e.g. `argus spawn claude --resume`). With --detach, the session " +
			"runs in the background without attaching, for argus to drive. --mux picks " +
			"tmux or rex; without it, argus spawn uses mux.spawn from the config.",
		Args:              cobra.MinimumNArgs(1),
		SilenceUsage:      true,
		SilenceErrors:     true,
		ValidArgsFunction: completeSpawnAgent,
		RunE: func(cmd *cobra.Command, args []string) error {
			agentID, passthrough := args[0], args[1:]
			cfgPath, off := configSource(cmd)
			kind, rexPath, warn, err := resolveSpawnMux(muxFlag, cfgPath, off)
			if err != nil {
				return fail(cmd, err)
			}

			ad := adapters.ByAgent(agentID)
			if ad == nil {
				return fail(cmd, fmt.Errorf("unknown agent %q (valid: %s)", agentID, knownAgents()))
			}
			command, _ := ad.SpawnCommand(adapter.SpawnOptions{})
			if command == "" {
				return fail(cmd, fmt.Errorf("agent %q cannot be spawned", agentID))
			}

			if warn != nil {
				shell.StdErrF("%s: warning: %v\n", cmd.CommandPath(), warn)
			}
			if kind == config.MuxRex {
				return spawnRex(cmd, rexPath, command, passthrough, detach)
			}

			ctx := context.Background()
			client := tmux.New("argus")
			if !client.Available(ctx) {
				return fail(cmd, fmt.Errorf("argus spawn requires tmux, which was not found on PATH"))
			}
			// Fail loudly rather than opening a pane that dies "command not found".
			if _, err := exec.LookPath(command); err != nil {
				return fail(cmd, fmt.Errorf("cannot spawn: %q is not installed", command))
			}

			cwd, _ := os.Getwd()
			name := spawn.SessionName(ctx, client, cwd)

			// Detached sessions run the raw command with no attach. The exit-pause shim
			// cannot run here: with no terminal, its `read` would hang the pane forever.
			if detach {
				if _, err := client.NewSession(ctx, tmux.NewSessionOpts{
					Name: name, Cwd: cwd, Command: command, Args: passthrough,
				}); err != nil {
					return fail(cmd, err)
				}
				return nil
			}

			// The agent runs under a shell shim (spawnRunScript) but stays the pane's
			// foreground process, so tty-based discovery still finds it.
			runArgs := append([]string{"-c", spawnRunScript, "argus:spawn", command}, passthrough...)
			if _, err := client.NewSession(ctx, tmux.NewSessionOpts{
				Name: name, Cwd: cwd, Command: "sh", Args: runArgs,
			}); err != nil {
				return fail(cmd, err)
			}
			// Best-effort tweaks for a plain, scrollable feel: no status bar, mouse
			// scroll, vi keys for the pause scroll. Newer options (mouse ≥2.1,
			// mode-keys at session scope ~2.9) — ignore failures on older tmux.
			_ = client.SetOption(ctx, name, "status", "off")
			_ = client.SetOption(ctx, name, "mouse", "on")
			_ = client.SetOption(ctx, name, "mode-keys", "vi")
			if err := client.Attach(name); err != nil {
				return fail(cmd, err)
			}
			return nil
		},
	}
	cmd.Flags().BoolVarP(&detach, "detach", "d", false, "run the session in the background without attaching")
	cmd.Flags().StringVar(&muxFlag, "mux", "", "the mux to run the agent in: tmux or rex (default: mux.spawn from the config)")
	// Stop parsing flags at the first positional so everything after <agent> is
	// passed through to the agent instead of being interpreted by argus.
	cmd.Flags().SetInterspersed(false)
	return cmd
}

// spawnRunScript is the POSIX-sh shim the agent runs under ($1 is the agent name,
// "$@" the full command). A quick or failed exit (`--help`, a bad flag, a startup
// crash) would otherwise vanish when tmux tears the pane down, so it pauses on
// exit-non-zero or under-10s; a normal session returns to the shell immediately.
// The pause enters copy-mode for scrolling and installs a session-scoped hook to
// close the pane on leaving it — set only here, since during the agent's run
// leaving copy-mode must not kill a live session. Errors are swallowed: on tmux
// without the hook, the read still closes the pane on Enter.
const spawnRunScript = `
start=$(date +%s)
"$@"
code=$?
elapsed=$(( $(date +%s) - start ))
if [ "$code" -ne 0 ] || [ "$elapsed" -lt 10 ]; then
	printf '\r\n\033[2m[%s exited (code %s) — scroll: j/k or ↑/↓ · Enter/q to close]\033[0m\r\n' "$1" "$code"
	tmux set-hook -t "$TMUX_PANE" pane-mode-changed 'if -F "#{!=:#{pane_in_mode},1}" kill-pane' 2>/dev/null
	tmux copy-mode -t "$TMUX_PANE" 2>/dev/null
	read -r _
fi
exit "$code"
`

// resolveSpawnMux returns the mux of `argus spawn` and rex.path. It reads only
// mux.spawn and rex.path, without the checks of the full config, so a config
// error elsewhere does not stop a spawn. flag, when set, wins, and tmux reads no
// config, as before. A config file that cannot be read gives the mux of
// ARGUS_MUX_SPAWN, or the default, and the read error as warn. An unknown kind
// is an error.
func resolveSpawnMux(flag, cfgPath string, off bool) (kind config.MuxKind, rexPath string, warn, err error) {
	if config.MuxKind(flag) == config.MuxTmux {
		return config.MuxTmux, "", nil, nil
	}
	v := viper.New()
	// Load binds the environment before it reads the file, so v keeps the
	// ARGUS_* values after a read error.
	warn = config.Load(v, cfgPath, off)
	src, name := "--mux", flag
	if name == "" {
		src, name = "mux.spawn", v.GetString("mux.spawn")
	}
	if kind, err = config.ParseMuxKind(name); err != nil {
		return "", "", warn, fmt.Errorf("%s: %w", src, err)
	}
	return kind, v.GetString("rex.path"), warn, nil
}

// spawnRex runs command on the private Rex server. Without detach, it attaches
// this terminal to the block and exits with the block's exit code.
func spawnRex(cmd *cobra.Command, rexPath, command string, passthrough []string, detach bool) error {
	bin := rexmux.FindBinary(rexPath)
	if bin == "" {
		return fail(cmd, errors.New("argus spawn --mux rex needs the rex CLI; set rex.path"))
	}
	// Fail loudly rather than opening a block that dies "command not found".
	if _, err := exec.LookPath(command); err != nil {
		return fail(cmd, fmt.Errorf("cannot spawn: %q is not installed", command))
	}

	ctx := context.Background()
	m := rexmux.NewPrivate(bin)
	defer m.Close()
	cwd, _ := os.Getwd()
	name := spawn.SessionName(ctx, m, cwd)

	// As for tmux, a detached session runs the raw command: with no terminal,
	// the shim's `read` would hang the block.
	if detach {
		if _, err := m.NewSession(ctx, mux.NewSessionOpts{
			Name: name, Cwd: cwd, Command: command, Args: passthrough,
		}); err != nil {
			return fail(cmd, err)
		}
		return nil
	}

	// The size Attach gives a terminal that reports none, so the attach does
	// not resize the block.
	cols, rows := termSize(os.Stdin, os.Stdout)
	if cols <= 0 || rows <= 0 {
		cols, rows = 80, 24
	}
	runArgs := append([]string{"-c", spawnRunScriptRex, "argus:spawn", command}, passthrough...)
	block, err := m.NewSession(ctx, mux.NewSessionOpts{
		Name: name, Cwd: cwd, Command: "sh", Args: runArgs, Width: cols, Height: rows,
	})
	if err != nil {
		return fail(cmd, err)
	}
	m.Close() // the attach has its own connection, and shell.Exit skips defers
	code, err := runAttach(ctx, rexmux.PrivateSocket(), block, os.Stdin, os.Stdout, true)
	if err != nil {
		return fail(cmd, err)
	}
	shell.Exit(code)
	return nil
}

// spawnRunScriptRex is spawnRunScript for a Rex block. The user's terminal keeps
// its own scrollback, so the pause needs no copy mode.
const spawnRunScriptRex = `
start=$(date +%s)
"$@"
code=$?
elapsed=$(( $(date +%s) - start ))
if [ "$code" -ne 0 ] || [ "$elapsed" -lt 10 ]; then
	printf '\r\n\033[2m[%s exited (code %s) · Enter to close]\033[0m\r\n' "$1" "$code"
	read -r _
fi
exit "$code"
`

// completeSpawnAgent completes the <agent> positional with installed agents; the
// rest are the agent's own args, which argus can't complete.
func completeSpawnAgent(_ *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveDefault
	}
	var comps []string
	for _, a := range adapters.All() {
		if name, _ := a.SpawnCommand(adapter.SpawnOptions{}); name != "" {
			if _, err := exec.LookPath(name); err == nil {
				comps = append(comps, a.Agent()+"\t"+a.AgentName())
			}
		}
	}
	return comps, cobra.ShellCompDirectiveNoFileComp
}

// knownAgents lists agent ids for error messages, e.g. "claude, codex, antigravity".
func knownAgents() string {
	all := adapters.All()
	ids := make([]string, 0, len(all))
	for _, a := range all {
		ids = append(ids, a.Agent())
	}
	return strings.Join(ids, ", ")
}
