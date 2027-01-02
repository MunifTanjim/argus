package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/config"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/tui"
)

// newSessionOpenCmd builds `argus session open <id|name>`: the TUI on one live
// session. Unlike the other session commands it connects the way the TUI
// does, so it reaches every node a gateway serves.
func newSessionOpenCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "open <id|name>",
		Short: "Open one session in the TUI",
		Long: `Opens the TUI on one live session, which it stays on while the session is
resumed under the same agent session id. The argument is a session ID from
"argus session list" or a session name. Needs argus already running.`,
		Example:           "  argus session open feat-space-38",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeSessionArg,
		SilenceUsage:      true,
		SilenceErrors:     true,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := resolveTUIConfig(cmd)
			if err != nil {
				return fail(cmd, err)
			}
			if err := applyLogLevel(cfg); err != nil {
				return fail(cmd, err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			client, gatewayURL, err := connectRunning(ctx, cmd, cfg)
			if err != nil {
				return err
			}
			s, err := pickSession(client.Call, args[0])
			if err != nil {
				client.Close()
				return fail(cmd, err)
			}
			dialLocal := func() (tui.Client, error) { return dialClient(ctx, cfg, "", cfg.Token, cfg.Socket, nil) }
			if err := tui.RunSession(client, gatewayURL, s, cfg.TUI, cfg.LuaPath, dialLocal); err != nil {
				return fail(cmd, err)
			}
			return nil
		},
	}
	addClientFlags(cmd.Flags())
	return cmd
}

// humanCallerFor connects for the user the way the TUI does, reaching every
// node that the running argus reaches. A connection error is already
// reported and comes back as errSilent.
func humanCallerFor(cmd *cobra.Command) (caller, func(), error) {
	client, err := humanClientFor(cmd)
	if err != nil {
		return nil, nil, err
	}
	return client.Call, func() { client.Close() }, nil
}

// humanClientFor is humanCallerFor's client.
func humanClientFor(cmd *cobra.Command) (tui.Client, error) {
	cfg, err := resolveConfig(cmd)
	if err != nil {
		return nil, err
	}
	if err := applyLogLevel(cfg); err != nil {
		return nil, err
	}
	quietClientLogs()
	client, _, err := connectRunning(context.Background(), cmd, cfg)
	return client, err
}

// quietClientLogs keeps the client's warnings, such as a failed direct link to
// a node the command does not use, off a command's output below log level
// debug. A command reports the failures that matter in its own errors.
func quietClientLogs() {
	if config.LogLevel.Level() > slog.LevelDebug {
		log.SetOutput(io.Discard)
	}
}

// pickSession resolves arg against the sessions that call lists.
func pickSession(call caller, arg string) (session.Session, error) {
	var ss []session.Session
	if err := call(api.MethodSessionsList, nil, &ss); err != nil {
		return session.Session{}, err
	}
	return resolveSessionArg(arg, ss)
}

// connectRunning connects to the servers that already run, as the TUI does,
// and never starts any. gatewayURL is empty for a local socket. A returned
// error is already reported.
func connectRunning(ctx context.Context, cmd *cobra.Command, cfg *config.Config) (client tui.Client, gatewayURL string, err error) {
	running, st, head, err := probeServers(cmd, cfg)
	if err != nil {
		return nil, "", err
	}
	if client, gatewayURL, _, err = connectExisting(ctx, cmd, cfg, running, st, head); err != nil {
		return nil, "", err
	}
	if client == nil {
		return nil, "", fail(cmd, errors.New("argus is not running; start it with 'argus' or 'argus start'"))
	}
	return client, gatewayURL, nil
}

// resolveSessionArg finds the session arg names: its exact ID, its ID without
// the node prefix, its agent-facing ID ("<node>:<agent>:<agent session id>",
// as "argus session list" prints, with or without the node), or its name.
// More than one match is an error that lists them. Sessions on an offline
// node never match.
func resolveSessionArg(arg string, ss []session.Session) (session.Session, error) {
	if arg == "" {
		return session.Session{}, errors.New("the session ID or name is empty")
	}
	live := slices.DeleteFunc(slices.Clone(ss), func(s session.Session) bool { return s.Offline })
	s, err := matchSessionArg(arg, live)
	if err == nil || len(live) == len(ss) {
		return s, err
	}
	s, offErr := matchSessionArg(arg, ss)
	switch {
	case offErr == nil:
		return session.Session{}, fmt.Errorf("session %s is offline: its node is not connected", s.ID)
	case errors.Is(offErr, errNoSessionMatch):
		return session.Session{}, err
	}
	return session.Session{}, fmt.Errorf("%w; their nodes are not connected", offErr)
}

// matchSessionArg is resolveSessionArg over ss, offline sessions included.
func matchSessionArg(arg string, ss []session.Session) (session.Session, error) {
	for _, match := range []func(session.Session) bool{
		func(s session.Session) bool { return s.ID == arg },
		func(s session.Session) bool { return strings.HasSuffix(s.ID, ":"+arg) },
		func(s session.Session) bool { return agentIDMatches(arg, s) },
		func(s session.Session) bool { return s.Name == arg },
	} {
		var found []session.Session
		for _, s := range ss {
			if match(s) {
				found = append(found, s)
			}
		}
		switch len(found) {
		case 0:
			continue
		case 1:
			return found[0], nil
		}
		ids := make([]string, len(found))
		for i, s := range found {
			ids[i] = s.ID
		}
		return session.Session{}, fmt.Errorf("%q matches more than one session: %s", arg, strings.Join(ids, ", "))
	}
	return session.Session{}, fmt.Errorf("%w %q", errNoSessionMatch, arg)
}

var errNoSessionMatch = errors.New("no session matches")

// agentIDMatches reports whether arg is s's agent-facing ID. A session from
// the local socket carries no node, so any node prefix matches it.
func agentIDMatches(arg string, s session.Session) bool {
	key := registry.SessionAgentKey(s)
	if key == "" {
		return false
	}
	if arg == key {
		return true
	}
	node, rest, ok := session.SplitCompositeID(arg)
	return ok && rest == key && (s.NodeID == "" || s.NodeID == node)
}

// completeSessionArg offers the local node's live sessions by their
// agent-facing ID (stable across panes), else their ID, with each name as the
// description. It asks only the local socket, so sessions on other nodes of a
// gateway are not offered, though the command accepts them.
func completeSessionArg(cmd *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	call, closeConn, err := localCallerFor(cmd)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	defer closeConn()
	var ss []session.Session
	if err := call(api.MethodSessionsList, nil, &ss); err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	comps := make([]string, 0, len(ss))
	for _, s := range ss {
		comps = append(comps, registry.SessionOutwardKey(s)+"\t"+s.Name)
	}
	return comps, cobra.ShellCompDirectiveNoFileComp
}
