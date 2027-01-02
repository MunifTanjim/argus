package main

import (
	"fmt"
	"image/color"
	"io"
	"os"
	"path/filepath"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	"github.com/MunifTanjim/argus/internal/config"
	"github.com/MunifTanjim/argus/internal/node"
	"github.com/MunifTanjim/argus/internal/shell"
	"github.com/MunifTanjim/argus/internal/tui"
)

func newConfigCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Inspect argus configuration",
	}
	cmd.AddCommand(newConfigDirCmd(), newConfigValidateCmd())
	return cmd
}

func newConfigValidateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "validate",
		Short: "Check config.yaml, the theme files, and init.lua",
		Long: `Loads config.yaml (with tui.keymap), the theme files, and init.lua the way
the TUI does, reads the screen settings of init.lua the way the node does,
and prints every error and warning in full. Exits 1 if there is
an error. Warnings alone do not change the exit code.`,
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := resolveTUIConfig(cmd)
			if err != nil {
				return fail(cmd, err)
			}
			errs, warnings, luaFailed := tui.ValidateConfig(cfg.TUI, cfg.LuaPath)
			screenCfg, screenErrs := node.LoadScreenConfig(cfg.LuaPath, cfg.Screen)
			// A Lua error most often stops both runs; list the TUI's only.
			if screenErrs.Lua != "" && !luaFailed {
				errs = append(errs, screenErrs.Lua)
			}
			errs = append(errs, screenErrs.Keys...)
			errs = append(errs, node.UnknownConnectors(screenCfg)...)
			stderr := cmd.ErrOrStderr()
			printProblems(stderr, "Errors", lipgloss.Red, errs)
			printProblems(stderr, "Warnings", lipgloss.Yellow, warnings)
			if len(errs) > 0 {
				summary := tui.Plural(len(errs), "error")
				if len(warnings) > 0 {
					summary += ", " + tui.Plural(len(warnings), "warning")
				}
				lipgloss.Fprintln(stderr, lipgloss.NewStyle().Bold(true).Render("config is not valid: "+summary))
				return errSilent
			}
			msg := "config is valid"
			if len(warnings) > 0 {
				msg += ", with " + tui.Plural(len(warnings), "warning")
			}
			fmt.Fprintln(cmd.OutOrStdout(), msg)
			return nil
		},
	}
}

// printProblems prints a section of problems: a colored title with the
// count, then one bullet for each problem, with its later lines indented. It
// prints nothing for no problems, and a blank line after the section.
func printProblems(w io.Writer, title string, c color.Color, problems []string) {
	if len(problems) == 0 {
		return
	}
	lipgloss.Fprintln(w, lipgloss.NewStyle().Bold(true).Foreground(c).Render(fmt.Sprintf("%s (%d)", title, len(problems))))
	bullet := lipgloss.NewStyle().Foreground(c).Render("•")
	for _, p := range problems {
		lipgloss.Fprintf(w, "  %s %s\n", bullet, strings.ReplaceAll(p, "\n", "\n    "))
	}
	fmt.Fprintln(w)
}

func newConfigDirCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "dir",
		Short: "Print the config directory path",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			shell.StdOut(config.ConfigDir)
			shell.StdErrLn()
			return nil
		},
	}
}

// flagKeys maps a cobra flag name to its viper config key, so a set flag overrides
// the corresponding env var and config-file value.
var flagKeys = map[string]string{
	"socket":                 "socket",
	"bin":                    "bin",
	"gateway":                "gateway.url",
	"token":                  "token",
	"listen-addr":            "gateway.listen-addr",
	"mode":                   "mode",
	"id":                     "node.id",
	"label":                  "node.label",
	"log-level":              "log.level",
	"log-format":             "log.format",
	"tunnel":                 "tunnel.provider",
	"cloudflare-token":       "tunnel.cloudflare.token",
	"cloudflare-tunnel-name": "tunnel.cloudflare.tunnel-name",
	"cloudflare-hostname":    "tunnel.cloudflare.hostname",
	"external-url":           "tunnel.external.url",
	"zrok-name":              "tunnel.zrok.name",
	"ngrok-domain":           "tunnel.ngrok.domain",
}

// addSocketFlag is the only connection flag of a command that always talks to
// the local node.
func addSocketFlag(f *pflag.FlagSet) {
	f.String("socket", "", "argusd JSON-RPC socket to connect to (default: XDG runtime path)")
}

// addClientFlags registers the node/gateway-reaching flags shared by the root TUI
// and ping. Defined once so they stay in sync; viper keys live in flagKeys.
func addClientFlags(f *pflag.FlagSet) {
	addSocketFlag(f)
	addGatewayFlags(f)
}

func addGatewayFlags(f *pflag.FlagSet) {
	f.String("gateway", "", "remote gateway (the /client route is implicit): ws(s)://host, or ssh://[user@]host[:ssh-port][?port=N]; overrides --socket [$ARGUS_GATEWAY_URL]")
	f.String("token", "", "bearer token for the gateway [$ARGUS_TOKEN]")
}

// resolveConfig builds cmd's effective config, layering (lowest first) defaults, the
// config file, env vars, and flags. Config path: --config, else $ARGUS_CONFIG, else
// the default under ConfigDir. It does not read tui.keymap.
func resolveConfig(cmd *cobra.Command) (*config.Config, error) {
	c, _, err := loadConfig(cmd)
	return c, err
}

// resolveTUIConfig is resolveConfig plus tui.keymap. Only the commands that start the TUI read keymaps, so a bad keymap section
// stops no other command.
func resolveTUIConfig(cmd *cobra.Command) (*config.Config, error) {
	c, path, err := loadConfig(cmd)
	if err != nil {
		return nil, err
	}
	km, err := config.ReadKeymaps(path)
	if err != nil {
		return nil, err
	}
	c.TUI.Keymaps = km
	return c, nil
}

// loadConfig returns the validated config and the path of the file it read.
func loadConfig(cmd *cobra.Command) (*config.Config, string, error) {
	v := viper.New()

	cfgPath, off := configSource(cmd)
	if err := config.Load(v, cfgPath, off); err != nil {
		return nil, "", err
	}

	cmd.Flags().VisitAll(func(f *pflag.Flag) {
		if key, ok := flagKeys[f.Name]; ok {
			_ = v.BindPFlag(key, f)
		}
	})

	c := config.FromViper(v)
	if err := c.Validate(); err != nil {
		return nil, "", err
	}
	path := v.ConfigFileUsed()
	if path != "" {
		c.LuaPath = filepath.Join(filepath.Dir(path), "init.lua")
	} else if !off {
		c.LuaPath = config.GetConfigPath("init.lua")
	}
	return &c, path, nil
}

// configSource returns the config file that cmd names (--config, else
// $ARGUS_CONFIG; empty for the default file) and whether --no-config is set.
func configSource(cmd *cobra.Command) (path string, off bool) {
	path = os.Getenv("ARGUS_CONFIG")
	if f := cmd.Flags().Lookup("config"); f != nil && f.Changed {
		path = f.Value.String()
	}
	off = noConfig(cmd)
	if off {
		path = "" // also ignore $ARGUS_CONFIG
	}
	return path, off
}

func noConfig(cmd *cobra.Command) bool {
	v, _ := cmd.Flags().GetBool("no-config")
	return v
}
