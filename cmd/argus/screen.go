package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/client"
	"github.com/MunifTanjim/argus/internal/screenview"
	"github.com/MunifTanjim/argus/internal/shell"
	"github.com/MunifTanjim/argus/internal/tui"
)

// screenClient is the part of a client the screen commands use.
type screenClient interface {
	Call(method string, params, out any) error
	CallInline(method string, params, out any, inline func(error)) error
	Events() <-chan api.Notification
	Close() error
}

// screenBridge is the part of screenview.Bridge that screen view uses.
type screenBridge interface {
	Start() (string, error)
	Deliver(api.Notification) bool
	LinkChanged()
	Close() error
}

var (
	// screenDialFn connects the way the TUI does, to the servers that already run.
	screenDialFn = func(cmd *cobra.Command) (screenClient, error) {
		return screenClientOf(humanClientFor(cmd))
	}
	// screenLocalDialFn connects to the node on this machine's socket, as a
	// TUI without a gateway does.
	screenLocalDialFn = func(cmd *cobra.Command) (screenClient, error) {
		cfg, err := resolveConfig(cmd)
		if err != nil {
			return nil, err
		}
		return screenClientOf(dialClient(context.Background(), cfg, "", cfg.Token, cfg.Socket, nil))
	}
	screenBridgeFn = func(c screenview.InlineCaller, nodeID, kind, id string, link screenview.Link) screenBridge {
		return screenview.NewBridge(c, nodeID, kind, id, link)
	}
)

// screenBoundsFn is how long each screen call may take; tests shorten it.
var screenBoundsFn = screenview.CallBounds

// screenDirectWait is how long a screen command waits for a remote node's
// direct link; tests shorten it.
var screenDirectWait = screenview.DirectWait

// screenLinkRecheck is how often the bridge re-reads the link, in case the
// client dropped a path change.
var screenLinkRecheck = screenview.LinkRecheck

func newScreenCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "screen",
		Short: "Watch and control a node's screens",
		Long: `Watch and control the screens of a node from a browser on this machine. A
screen has a kind; the only kind is simulator, such as the iOS Simulator of a
macOS node. It needs a direct link to the node (Tailscale or SSH), or the
local node.`,
		SilenceUsage: true,
	}
	cmd.AddCommand(newScreenListCmd(), newScreenViewCmd(), newScreenScreenshotCmd())
	return cmd
}

func newScreenListCmd() *cobra.Command {
	var (
		node   string
		kind   string
		asJSON bool
	)
	cmd := &cobra.Command{
		Use:           "list",
		Short:         "List the screens of a kind on a node",
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sc, err := screenConnect(cmd, node, kind, true)
			if err != nil {
				return err
			}
			defer sc.close()
			res := sc.res
			if asJSON {
				n := sc.describe()
				out := screenListJSON{Node: screenNodeJSON{ID: n.ID, Label: n.Label}, Targets: res.Targets}
				if out.Targets == nil {
					out.Targets = []api.ScreenTarget{}
				}
				if err := printJSON(out); err != nil {
					return fail(cmd, err)
				}
				return nil
			}
			for _, d := range res.Targets {
				line := strings.Join([]string{d.Kind, d.ID, d.Name, d.Platform, d.Runtime, string(d.State)}, "  ")
				if d.Streaming {
					line += "  streaming"
				}
				if d.InputBlocked {
					line += "  input-blocked"
				}
				shell.StdOutF("%s\n", line)
			}
			return nil
		},
	}
	addScreenTargetFlags(cmd, &node, &kind)
	cmd.Flags().BoolVar(&asJSON, "json", false, "output as JSON")
	return cmd
}

func newScreenViewCmd() *cobra.Command {
	var (
		node string
		kind string
	)
	cmd := &cobra.Command{
		Use:   "view [<id>]",
		Short: "View a screen in the browser",
		Long: `Starts a viewer on 127.0.0.1 and opens it in the browser. Without an ID it uses
the one ready screen of the kind; with several, it asks which on a terminal,
and else fails with their IDs. See "argus screen list". A simulator that is
shut down is booted first. It runs until interrupted.`,
		Args:          cobra.MaximumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			sc, err := screenConnect(cmd, node, kind, true)
			if err != nil {
				return err
			}
			c, nodeID := sc.c, sc.nodeID
			defer sc.close()
			dev, err := screenPickTarget(cmd, sc.res, kind, args)
			if err != nil {
				return err
			}
			device := dev.ID
			// The list warns at start; a screen.open result warns when the
			// input becomes blocked later, or on a device booted here.
			warner := &screenBlockedWarner{device: device}
			if dev.InputBlocked {
				warner.warn(dev.InputBlockedReason)
			}
			if !dev.Ready() {
				// The boot's hold on the device ends when this command's
				// link closes.
				shell.StdOutF("Booting %s...\n", dev.DisplayName())
				if err := sc.call.Call(api.MethodScreenStart, api.ScreenTargetParams{NodeID: nodeID, Kind: kind, ID: device}, nil); err != nil {
					return sc.fail(cmd, err)
				}
			}

			base := cmd.Context()
			if base == nil {
				base = context.Background()
			}
			sigCtx, stop := signal.NotifyContext(base, os.Interrupt, syscall.SIGTERM)
			defer stop()
			ctx, cancel := context.WithCancel(sigCtx)
			defer cancel()
			var connClosed atomic.Bool

			caller := screenWarnCaller{InlineCaller: sc.call, w: warner}
			bridge := screenBridgeFn(caller, nodeID, kind, device, screenview.LinkOf(c, nodeID))
			url, err := bridge.Start()
			if err != nil {
				return fail(cmd, err)
			}
			shell.StdOutF("Screen viewer: %s\n", url)
			if err := openURLFn(url); err != nil {
				shell.StdErrF("Could not open browser automatically. Visit the URL above.\n")
			}

			var wg sync.WaitGroup
			wg.Add(1)
			go func() {
				defer wg.Done()
				events := c.Events()
				for {
					select {
					case n, ok := <-events:
						if !ok {
							connClosed.Store(true)
							cancel()
							return
						}
						bridge.Deliver(n)
					case <-ctx.Done():
						return
					}
				}
			}()
			// The bridge re-reads the link on each path change, and on a
			// ticker in case the client dropped one.
			var paths <-chan client.NodePath
			if p, ok := c.(interface{ Paths() <-chan client.NodePath }); ok {
				paths = p.Paths()
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				t := time.NewTicker(screenLinkRecheck)
				defer t.Stop()
				for {
					select {
					case _, ok := <-paths:
						if !ok {
							paths = nil
							continue
						}
						bridge.LinkChanged()
					case <-t.C:
						bridge.LinkChanged()
					case <-ctx.Done():
						return
					}
				}
			}()

			<-ctx.Done()
			// A second signal ends the process while Close runs.
			stop()
			// Close calls screen.close through the client, so it runs here and
			// not on the goroutines that read the client's channels.
			err = bridge.Close()
			wg.Wait()
			if connClosed.Load() {
				shell.StdErrF("argus: connection to the node closed\n")
				if err != nil {
					shell.StdErrF("argus: %v\n", err)
				}
				return errSilent
			}
			if err != nil {
				return fail(cmd, err)
			}
			return nil
		},
	}
	addScreenTargetFlags(cmd, &node, &kind)
	return cmd
}

func newScreenScreenshotCmd() *cobra.Command {
	var (
		node   string
		kind   string
		output string
	)
	cmd := &cobra.Command{
		Use:   "screenshot [<id>]",
		Short: "Save a PNG screenshot of a screen",
		Long: `Saves a PNG screenshot of a screen. Without an ID it uses the one ready
screen of the kind; with several, it asks which on a terminal, and else fails
with their IDs. The file defaults to <kind>-<id>.png, such as
simulator-<id>.png, in the current directory.`,
		Args:          cobra.MaximumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			sc, err := screenConnect(cmd, node, kind, false)
			if err != nil {
				return err
			}
			defer sc.close()
			dev, err := screenPickTarget(cmd, sc.res, kind, args)
			if err != nil {
				return err
			}
			var shot api.ScreenScreenshotResult
			if err := sc.call.Call(api.MethodScreenScreenshot, api.ScreenTargetParams{NodeID: sc.nodeID, Kind: kind, ID: dev.ID}, &shot); err != nil {
				return sc.fail(cmd, err)
			}
			file := output
			if file == "" {
				file = kind + "-" + dev.ID + ".png"
			}
			if err := os.WriteFile(file, shot.PNG, 0o644); err != nil {
				return fail(cmd, err)
			}
			shell.StdOutF("Saved %s\n", file)
			return nil
		},
	}
	addScreenTargetFlags(cmd, &node, &kind)
	cmd.Flags().StringVarP(&output, "output", "o", "", "file to write (default: <kind>-<id>.png)")
	return cmd
}

// addScreenTargetFlags adds the client flags, --node and --kind, which pick
// the node and the screen kind.
func addScreenTargetFlags(cmd *cobra.Command, node, kind *string) {
	addClientFlags(cmd.Flags())
	cmd.Flags().StringVar(node, "node", "", "ID or label of the node (default: this node)")
	cmd.Flags().StringVar(kind, "kind", api.ScreenKindSimulator, "screen kind ("+strings.Join(api.ScreenKinds, ", ")+")")
}

// screenPickTarget returns the target of kind that args name. Without args it
// returns the one ready target; with several ready, it asks on a terminal and
// else fails with their IDs; with none, it fails. It reports the failures
// itself.
func screenPickTarget(cmd *cobra.Command, res api.ScreenListResult, kind string, args []string) (api.ScreenTarget, error) {
	if len(args) > 0 {
		i := slices.IndexFunc(res.Targets, func(d api.ScreenTarget) bool { return d.ID == args[0] })
		if i < 0 {
			shell.StdErrF("argus: unknown %s %s; see \"argus screen list\"\n", kind, args[0])
			return api.ScreenTarget{}, errSilent
		}
		return res.Targets[i], nil
	}
	var ready []api.ScreenTarget
	for _, d := range res.Targets {
		if d.Ready() {
			ready = append(ready, d)
		}
	}
	switch {
	case len(ready) == 1:
		return ready[0], nil
	case len(ready) == 0:
		return api.ScreenTarget{}, fail(cmd, fmt.Errorf(`no %s; boot one, or pass an ID from "argus screen list"`, api.ScreenReadyNoun(kind)))
	case !screenTerminalFn():
		ids := make([]string, len(ready))
		for i, d := range ready {
			ids[i] = d.ID + " (" + d.DisplayName() + ")"
		}
		return api.ScreenTarget{}, fail(cmd, fmt.Errorf("several %ss are on; pass an ID: %s", kind, strings.Join(ids, ", ")))
	}
	d, err := screenAskTarget(bufio.NewReader(screenStdin), kind, ready)
	if err != nil {
		return api.ScreenTarget{}, fail(cmd, err)
	}
	return d, nil
}

// screenTerminalFn reports whether the screen commands can ask the user:
// stdin and stdout are terminals. Tests replace it.
var screenTerminalFn = func() bool {
	return isatty.IsTerminal(os.Stdin.Fd()) && isatty.IsTerminal(os.Stdout.Fd())
}

// screenStdin is where screenAskTarget reads the answer; tests replace it.
var screenStdin io.Reader = os.Stdin

// screenAskTarget prints targets by number, with name, id and runtime, and
// reads the number of one from r. It asks again after an answer that is not
// one of the numbers, and fails when r ends.
func screenAskTarget(r *bufio.Reader, kind string, targets []api.ScreenTarget) (api.ScreenTarget, error) {
	for i, d := range targets {
		shell.StdOutF("%d) %s\n", i+1, strings.Join(slices.DeleteFunc([]string{d.DisplayName(), d.ID, d.Runtime}, func(s string) bool { return s == "" }), "  "))
	}
	for {
		shell.StdOutF("Choose a %s [1-%d]: ", kind, len(targets))
		line, err := r.ReadString('\n')
		if n, convErr := strconv.Atoi(strings.TrimSpace(line)); convErr == nil && n >= 1 && n <= len(targets) {
			return targets[n-1], nil
		}
		if err != nil {
			shell.StdOutF("\n")
			return api.ScreenTarget{}, fmt.Errorf("no %s chosen", kind)
		}
	}
}

// screenBlockedWarner prints, once, that the device's touch and keyboard input
// is blocked, with the node's reason.
type screenBlockedWarner struct {
	device string
	once   sync.Once
}

func (w *screenBlockedWarner) warn(reason string) {
	w.once.Do(func() {
		if reason == "" {
			shell.StdErrF("argus: touch and keyboard input is blocked on %s\n", w.device)
			return
		}
		shell.StdErrF("argus: touch and keyboard input is blocked on %s: %s\n", w.device, reason)
	})
}

// screenClientOf is the client c as a screenClient. It closes a client that
// has no inline call, since the viewer needs one.
func screenClientOf(c tui.Client, err error) (screenClient, error) {
	if err != nil {
		return nil, err
	}
	sc, ok := c.(screenClient)
	if !ok {
		c.Close()
		return nil, screenview.ErrNoInlineCall
	}
	return sc, nil
}

// screenWarnCaller warns when a screen.open result reports the input blocked.
type screenWarnCaller struct {
	screenview.InlineCaller
	w *screenBlockedWarner
}

func (s screenWarnCaller) CallInline(method string, params, out any, inline func(error)) error {
	err := s.InlineCaller.CallInline(method, params, out, inline)
	if res, ok := out.(*api.ScreenOpenResult); ok && err == nil && method == api.MethodScreenOpen && res.InputBlocked {
		s.w.warn(res.InputBlockedReason)
	}
	return err
}

// screenConn is a screen command's connection: the client that carries the
// screen calls, the bounded caller of those calls, the node and the node's
// targets of the kind. The client is the local socket's for the node on this
// machine, else the one that reaches the node.
type screenConn struct {
	c      screenClient
	call   screenview.InlineCaller
	nodeID string
	res    api.ScreenListResult
	// node and name describe the node, when a gateway client looked it up
	// before it closed; name is for messages.
	node *api.NodeDescriptor
	name string
	// localErr is why this machine's socket failed, when the node is not
	// reached over it.
	localErr error
}

func (sc *screenConn) close() { sc.c.Close() }

// describe is the node for screen list --json.
func (sc *screenConn) describe() api.NodeDescriptor {
	if sc.node != nil {
		return *sc.node
	}
	return screenNode(sc.c, sc.nodeID)
}

// screenConnect checks kind, connects, resolves the node ref names and lists
// its targets of kind, with their input state when probeInput is set. A
// client that reaches nodes through a gateway sends the screen calls for the
// node on this machine over its local socket. For any other node it fails at
// once when it opens no channel to the node, and else waits for its direct
// link. The client that is not used closes once that is decided. A failure
// is already reported. On success the caller calls sc.close.
func screenConnect(cmd *cobra.Command, ref, kind string, probeInput bool) (*screenConn, error) {
	if err := api.CheckScreenKind(kind); err != nil {
		return nil, fail(cmd, err)
	}
	c, err := screenDialFn(cmd)
	if err != nil {
		return nil, fail(cmd, err)
	}
	sc := &screenConn{c: c}
	local := func() (string, error) { return localNodeID(cmd, localCallerFor) }
	_, viaGateway := c.(interface{ NodeVias() map[string]string })
	sock := &screenLocal{cmd: cmd}
	if viaGateway {
		local = sock.id
	}
	sc.nodeID, err = userNodeID(c.Call, ref, local)
	if err == nil && viaGateway {
		err = sc.route(c, sock)
	}
	sc.call = screenview.BoundedInlineBy(sc.c, screenBoundsFn())
	if err == nil {
		err = sc.call.Call(api.MethodScreenList, api.ScreenListParams{NodeID: sc.nodeID, Kind: kind, ProbeInput: probeInput}, &sc.res)
	}
	if err != nil {
		err = sc.fail(cmd, err)
		sc.close()
		return nil, err
	}
	return sc, nil
}

// route picks the client for the screen calls of gateway client gw: the
// socket's for the node on this machine, else gw once its link to the node
// is direct. It closes the one it does not pick.
func (sc *screenConn) route(gw screenClient, sock *screenLocal) error {
	nd, found := screenRosterNode(gw, sc.nodeID)
	sc.node, sc.name = &nd, screenNodeName(gw, sc.nodeID)
	if sock.serves(nd.ID) {
		sc.c = sock.c
		gw.Close()
		return nil
	}
	sock.close()
	sc.localErr = screenview.LocalFailure(sock.err)
	if found {
		if reason := screenIneligible(gw, nd); reason != "" {
			return &screenview.NotConnectedError{Reason: reason}
		}
	}
	return screenview.WaitDirect(gw, sc.nodeID, screenDirectWait)
}

// screenRosterNode is the roster entry of nodeID that gateway client c lists,
// or the only one for an empty nodeID.
func screenRosterNode(c screenClient, nodeID string) (api.NodeDescriptor, bool) {
	var res api.NodesListResult
	if c.Call(api.MethodNodesList, nil, &res) != nil {
		return api.NodeDescriptor{ID: nodeID}, false
	}
	if nodeID == "" && len(res.Nodes) == 1 {
		return res.Nodes[0], true
	}
	for _, n := range res.Nodes {
		if nodeID != "" && n.ID == nodeID {
			return n, true
		}
	}
	return api.NodeDescriptor{ID: nodeID}, false
}

// screenIneligible is why gateway client c opens no channel to nd, or "".
func screenIneligible(c screenClient, nd api.NodeDescriptor) string {
	if ie, ok := c.(interface {
		NodeIneligible(api.NodeDescriptor) string
	}); ok {
		return ie.NodeIneligible(nd)
	}
	if !nd.Online {
		return "the node is offline"
	}
	return ""
}

// screenLocal is the connection to the node on this machine's socket,
// dialed once on first use.
type screenLocal struct {
	cmd    *cobra.Command
	once   sync.Once
	c      screenClient
	nodeID string
	err    error
}

// id is the ID of the node on this machine's socket.
func (l *screenLocal) id() (string, error) {
	l.once.Do(func() {
		c, err := screenLocalDialFn(l.cmd)
		if err != nil {
			l.err = err
			return
		}
		var res api.IdentifyResult
		if err := c.Call(api.MethodNodeIdentify, nil, &res); err != nil {
			c.Close()
			l.err = err
			return
		}
		l.c, l.nodeID = c, res.ID
	})
	return l.nodeID, l.err
}

// serves reports whether the node on this machine's socket is nodeID.
func (l *screenLocal) serves(nodeID string) bool {
	id, err := l.id()
	return err == nil && id != "" && id == nodeID
}

// close closes the socket's connection, if one is open.
func (l *screenLocal) close() {
	if l.c != nil {
		l.c.Close()
	}
}

// fail reports err. A refused screen call gets the hint on the direct link,
// with the client's reason for the node's last failed one; a node the client
// has no link to is reported as not connected. Both add why this machine's
// socket failed, when it did.
func (sc *screenConn) fail(cmd *cobra.Command, err error) error {
	name := sc.name
	if name == "" {
		name = screenNodeName(sc.c, sc.nodeID)
	}
	var nc *screenview.NotConnectedError
	if kind, ok := api.ScreenUnsupportedKind(err); ok {
		shell.StdErrF("argus: %s\n", api.ScreenUnsupportedText(kind, name))
		return errSilent
	}
	switch {
	case api.IsScreenNeedsDirect(err):
		var reason string
		if r := screenview.NeedsDirectReason(err); r != "" {
			reason = ": " + r
		}
		shell.StdErrF("argus: screen sharing needs a direct link to %s (Tailscale or SSH)%s; see \"Direct connections\" in the multi-machine guide\n", name, reason)
	case errors.As(err, &nc):
		var reason string
		if nc.Reason != "" {
			reason = ": " + nc.Reason
		}
		shell.StdErrF("argus: node %s is not connected%s\n", name, reason)
	default:
		return fail(cmd, err)
	}
	if sc.localErr != nil {
		shell.StdErrF("argus: the local node's socket failed: %v\n", sc.localErr)
	}
	return errSilent
}

// screenNodeName names the node for a message: the label (or ID) of nodeID,
// or of the only node the client knows when nodeID is empty, else "the node".
func screenNodeName(c screenClient, nodeID string) string {
	if n := screenNode(c, nodeID); n.ID != "" {
		return n.DisplayName()
	}
	return "the node"
}

// screenNode describes the node nodeID, or the only node the client knows when
// nodeID is empty. A local socket lists no nodes, so its node identifies
// itself. A node the client cannot list has only its ID.
func screenNode(c screenClient, nodeID string) api.NodeDescriptor {
	var res api.NodesListResult
	if c.Call(api.MethodNodesList, nil, &res) == nil {
		if nodeID == "" && len(res.Nodes) == 1 {
			return res.Nodes[0]
		}
		for _, n := range res.Nodes {
			if n.ID == nodeID && nodeID != "" {
				return n
			}
		}
	} else if nodeID == "" {
		var id api.IdentifyResult
		if c.Call(api.MethodNodeIdentify, nil, &id) == nil {
			return api.NodeDescriptor{ID: id.ID, Label: id.Label}
		}
	}
	return api.NodeDescriptor{ID: nodeID}
}

// screenListJSON is the output of argus screen list --json: the node, then its
// screens as screen.list returns them.
type screenListJSON struct {
	Node    screenNodeJSON     `json:"node"`
	Targets []api.ScreenTarget `json:"targets"`
}

type screenNodeJSON struct {
	ID    string `json:"id"`
	Label string `json:"label,omitempty"`
}
