package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/MunifTanjim/argus/cmd/argus/completion"
	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/config"
	"github.com/MunifTanjim/argus/internal/logbuf"
	"github.com/MunifTanjim/argus/internal/shell"
	"github.com/MunifTanjim/argus/internal/tui"
)

// newRootCmd builds the argus command tree. The root command with no subcommand
// runs the TUI client; start/hooks/hook attach as subcommands.
func newRootCmd(version string) *cobra.Command {
	cmd := &cobra.Command{
		Use:           "argus",
		Short:         "Watch and control all your AI agents",
		Version:       version,
		Args:          cobra.NoArgs, // no subcommand → run the TUI; reject stray args
		SilenceUsage:  true,
		SilenceErrors: true,
		// Default action (no subcommand): run the TUI client.
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := resolveTUIConfig(cmd)
			if err != nil {
				return fail(cmd, err)
			}

			// Reject an invalid log level before the TUI takes the screen.
			if err := applyLogLevel(cfg); err != nil {
				return fail(cmd, err)
			}

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			running, st, head, err := probeServers(cmd, cfg)
			if err != nil {
				return err
			}

			spec := tuiSpec(cmd, cfg)
			client, gatewayURL, gatewayToken, err := connectExisting(ctx, cmd, cfg, running, st, head)
			if err != nil {
				return err
			}
			if client == nil {
				if cfg.Gateway.URL != "" {
					// The TUI drives the gateway to see the whole fleet. With no local node,
					// start one enrolled on the same gateway so this machine joins too.
					gatewayURL, gatewayToken = cfg.Gateway.URL, cfg.Token
					client, err = connectLocalSpawnWithGateway(ctx, cfg, spec, cfg.Gateway.URL, cfg.Token, head)
				} else {
					choice, lerr := runLauncher(cfg.Token)
					if lerr != nil {
						return fail(cmd, lerr)
					}
					switch choice.kind {
					case launchQuit:
						return nil
					case launchSpawnIsolated:
						client, err = connectLocalSpawn(ctx, cfg, spec)
					case launchSpawnGateway:
						client, gatewayURL, err = connectLocalGateway(ctx, cfg, spec)
						gatewayToken = cfg.Token
					case launchSpawnConnected:
						gatewayURL, gatewayToken = choice.gatewayURL, choice.token
						client, err = connectLocalSpawnWithGateway(ctx, cfg, spec, choice.gatewayURL, choice.token, head)
					case launchGateway:
						gatewayURL, gatewayToken = choice.gatewayURL, choice.token
						client, err = connect(ctx, cfg, choice.gatewayURL, choice.token, cfg.Socket, head)
					}
				}
				if err != nil {
					return errSilent // connectLocalSpawn/connect already printed the diagnostic
				}
			}
			if st == nil {
				// A spawn above saved the state of what it started.
				if st, err = loadLaunchState(cfg.Socket); err != nil {
					client.Close()
					return fail(cmd, err)
				}
			}

			// The Logs tab always shows the client's own log; the servers' log
			// files only when this TUI started them.
			logs := logbuf.New(1000)
			if st != nil {
				go followLog(ctx, serverLogPath(cfg.Socket, roleNode), logs)
				if st.needsGateway() {
					go followLog(ctx, serverLogPath(cfg.Socket, roleGateway), logs)
				}
			}

			if err := tui.Run(client, gatewayURL, logs, cfg.TUI, cfg.LuaPath, newSettingsBackend(ctx, cfg, gatewayURL, gatewayToken, head)); err != nil {
				return fail(cmd, err)
			}
			return nil
		},
	}

	cmd.SetVersionTemplate("argus {{.Version}}\n")

	// --config is persistent so subcommands share it. Other flags default to zero; real
	// defaults come from config (viper), so a flag only overrides when set.
	cmd.PersistentFlags().String("config", "", "config file (default: $XDG_CONFIG_HOME/argus/config.yaml) [$ARGUS_CONFIG]")
	// --no-config skips reading any config file (also ignores $ARGUS_CONFIG); defaults+env+flags still apply.
	cmd.PersistentFlags().Bool("no-config", false, "do not read any config file")

	cmd.MarkFlagsMutuallyExclusive("config", "no-config")

	addClientFlags(cmd.Flags())

	cmd.AddCommand(newStartCmd(version), newSpawnCmd(), newHooksCmd(), newHookCmd(), newPingCmd(), newPairCmd(), newUnpairCmd(), newFocusCmd(), newBridgeCmd(), newPiHostCmd(), newUpgradeCmd(), newStopCmd(), newConfigCmd(), newViewCmd(), newLockCmd(), newProjectCmd(), newWorkspaceCmd(), newSessionCmd(), newPushPortCmd(pushPortAppID, pushPortBaseURL), newRexCmd(), newScreenCmd())

	cmd.InitDefaultCompletionCmd()
	if subcmd, _, _ := cmd.Find([]string{"completion"}); subcmd != nil && subcmd.Name() == "completion" {
		subcmd.AddCommand(completion.InstallCommand())
	}

	return cmd
}

// probeServers finds which argus servers run for the TUI: whether the local
// node runs, the launch state of servers a TUI started (nil when none or
// stale; non-nil means attach from it), and the trust head to connect with.
// A returned error is already reported.
func probeServers(cmd *cobra.Command, cfg *config.Config) (running bool, st *launchState, head []byte, err error) {
	running, perr := localNodeRunning(cfg.Socket)
	if perr != nil {
		shell.StdErrF("argus: cannot reach argusd at %s: %v\n", cfg.Socket, perr)
		return false, nil, nil, errSilent
	}
	if st, err = loadLaunchState(cfg.Socket); err != nil {
		return false, nil, nil, fail(cmd, fmt.Errorf("%w; run 'argus stop' first", err))
	}
	var gatewayRunning bool
	if st != nil && st.needsGateway() {
		gwSocket := gatewaySocketPath(cfg.Socket)
		if gatewayRunning, perr = localNodeRunning(gwSocket); perr != nil {
			shell.StdErrF("argus: cannot reach the gateway at %s: %v\n", gwSocket, perr)
			return false, nil, nil, errSilent
		}
	}
	action := decideAttach(st, running, gatewayRunning)
	if action == attachPartial {
		shell.StdErrF("argus: some servers that the TUI started are not running; run 'argus stop' first\n")
		return false, nil, nil, errSilent
	}
	if st != nil && action == attachNone {
		if err := removeLaunchState(cfg.Socket); err != nil {
			return false, nil, nil, fail(cmd, err)
		}
		st = nil
	}
	if head, perr = clientHead(cfg); perr != nil {
		return false, nil, nil, fail(cmd, fmt.Errorf("refusing to connect open: %w", perr))
	}
	return running, st, head, nil
}

// connectExisting connects to the servers that already run: those of the
// launch state st, else the configured gateway, else the local node. client
// is nil when none runs. gatewayURL is empty for a local socket. A returned
// error is already reported.
func connectExisting(ctx context.Context, cmd *cobra.Command, cfg *config.Config, running bool, st *launchState, head []byte) (client tui.Client, gatewayURL, token string, err error) {
	switch {
	case st != nil:
		var attachHead []byte
		if gatewayURL, token, attachHead, err = attachTarget(cfg, st, head); err != nil {
			return nil, "", "", fail(cmd, err)
		}
		client, err = connect(ctx, cfg, gatewayURL, token, cfg.Socket, attachHead)
	case running && cfg.Gateway.URL != "":
		// The running node enrolls itself on the gateway.
		gatewayURL, token = cfg.Gateway.URL, cfg.Token
		client, err = connect(ctx, cfg, gatewayURL, token, cfg.Socket, head)
	case running:
		client, err = connect(ctx, cfg, "", cfg.Token, cfg.Socket, nil)
	default:
		return nil, "", "", nil
	}
	if err != nil {
		return nil, "", "", errSilent // connect already printed the diagnostic
	}
	return client, gatewayURL, token, nil
}

// errSilent is returned by RunE when a command already printed its diagnostics; main()
// exits non-zero but prints nothing more. Its message must stay empty: main() guards on
// identity and never prints it.
var errSilent = errors.New("")

// fail prints a diagnostic prefixed with the command path (e.g. "argus start") and
// returns errSilent, so callers report once and exit non-zero without cobra re-printing.
// An errSilent error is already reported and comes back as is.
func fail(cmd *cobra.Command, err error) error {
	if errors.Is(err, errSilent) {
		return err
	}
	shell.StdErrF("%s: %v\n", cmd.CommandPath(), err)
	shell.StdErrF("%s", gatewayAuthHint(err))
	return errSilent
}

// gatewayAuthHint names the three places a gateway token comes from, for the one
// failure whose cause the transport error cannot state: the gateway answered, and
// refused this caller. Returns "" for every other error.
func gatewayAuthHint(err error) string {
	var authErr *api.DialAuthError
	if !errors.As(err, &authErr) {
		return ""
	}
	if authErr.TokenSent {
		return "  the gateway expects a different token: check --token, $ARGUS_TOKEN, or token: in the config file\n"
	}
	return "  no token was configured: pass --token, set $ARGUS_TOKEN, or set token: in the config file\n"
}

// tuiSpec gives the managed servers the pretty format with color, because the
// Logs tab shows their lines.
func tuiSpec(cmd *cobra.Command, cfg *config.Config) spawnSpec {
	return spawnSpec{
		socket:     cfg.Socket,
		configArgs: configArgs(cmd),
		extraArgs:  append([]string{"--log-format=pretty"}, setFlags("log-level", cfg.Log.Level)...),
		extraEnv:   []string{"CLICOLOR_FORCE=1"},
	}
}
