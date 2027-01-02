# Screens

Argus can show a screen of a node in a browser on your machine and pass your
touch and keys to it. Each screen has a kind. There is one kind now:
`simulator`, the iOS Simulator of a Mac node.

## iOS Simulator

Argus shows the iOS Simulator of a Mac node and passes your touch, keys, and
the Home button to it. The node serves iOS devices through its `serve-sim`
connector: it runs [serve-sim](https://github.com/EvanBacon/serve-sim) for each
device and relays its video to you. Use it to check what an agent built without
sitting at the Mac.

### Requirements

- A Mac with Apple silicon, running the node.
- Xcode, with `xcrun` on the `PATH`, and a booted iOS Simulator.
- Node.js 20 or later. The node runs serve-sim with `npx`.
- A direct link from your client to the node, over Tailscale or SSH. See
  [Direct connections](/guide/multi-machine#direct-connections). The video does
  not go through the gateway, and the gateway closes a relay channel that
  carries screen traffic. On the node's own Mac, no direct link is needed:
  the CLI, the TUI and `argus session open` send the screen calls for that
  node over its local socket, also when they reach the other nodes through a
  gateway. A client that reaches another node only through the gateway is
  refused.

A node that does not meet these requirements does not offer the simulator
kind.

## View a Screen

```sh
argus screen list
argus screen view
```

`argus screen list` prints one line for each screen: the kind (`simulator`),
the ID, the name, the platform (`ios`), the runtime, and the state: `off`,
`starting`, `on` or `stopping`. A booted device is `on`. For an iOS device,
the ID is its UDID. A device that the node streams now ends with
`streaming`. A booted device whose touch and keyboard input is blocked ends
with `input-blocked`, after `streaming` if both apply. See
[Known Issues](#known-issues). `--json` prints the list as JSON: the node (`id`, and
`label` if it has one), then the screens with the kind and the connector of
each one.

`argus screen view` starts a viewer on `127.0.0.1`, prints its address, and
opens it in your browser. Without an ID it uses the booted device, and fails
if no device is booted. If several devices are booted, it prints a numbered
list of them, with the name, ID and runtime, and asks which one to use. When
stdin or stdout is not a terminal, it asks nothing and fails with
`several simulators are on; pass an ID: <id> (<name>), ...`. Pass an ID from
`argus screen list` to pick a device yourself. If that device is shut down, the command prints `Booting <name>...` and
boots it first. The command runs until you interrupt it with `ctrl-c`. If the
browser does not open, open the printed address yourself. If the device's
touch and keyboard input is blocked, the command prints a warning with the
reason and the repair command.

```sh
argus screen view --node studio 6F2B1A3C-...
```

`--node` takes the ID or label of the node. It defaults to this node. `--kind`
picks the screen kind. It defaults to `simulator`.

The viewer address has a one-time token. The first browser that opens it gets
a cookie for the viewer. That browser can open the address again; any other
browser is refused. The viewer listens only on this machine.

A client opens each node through the gateway first, and then tries a direct
link in the background. The command waits up to about 10 seconds for that
link. It fails at once, with the reason at the end of the message, if the
client already knows that no direct link will come: its first attempt failed
(for example `the node announces no direct endpoints`), or direct links are
off (`p2p.enabled`). If no direct link comes, the command fails and says so.
Set up [Direct connections](/guide/multi-machine#direct-connections), then try
again.

A node that the client does not open at all, because it is offline or the
trust log excludes it, fails at once with `argus: node <node> is not
connected: <reason>`. A node that gets no link within the wait fails with
`argus: node <node> is not connected`. If this machine's socket has a node
that fails to answer, the command adds a line with that error.

## Take a Screenshot

```sh
argus screen screenshot
argus screen screenshot 6F2B1A3C-... --node studio -o home.png
```

`argus screen screenshot` saves a PNG of a screen. Without an ID it picks the
device as `argus screen view` does: the booted device, or the one you choose
when several are booted. It writes `<kind>-<id>.png`, such as `simulator-<id>.png`,
in the current directory, or the file that `-o` names. It takes `--node` and
`--kind`, and needs a direct link, like `argus screen view`.

## In the Viewer

The page shows the screen of the device and a **Home** button.

- Click and drag on the screen to touch and swipe.
- Type with your keyboard. The viewer sends letters, digits, Shift, space,
  Enter, Backspace, Tab, Escape, and the arrow keys. Other keys do nothing.
- Click **Home** for the Home button.

The status above the screen shows `Connecting`, `Live`, `Screen stopped`,
`Direct link lost`, or `Stream error`. When the direct link drops or is
replaced by a new one, for example after a reconnect, the viewer shows
`Direct link lost` and tries to connect again every few seconds.

While the device's touch and keyboard input is blocked, a red banner above the
screen says so and gives the repair command. See
[Known Issues](#known-issues).

## From the TUI

Run the command `node screen` from the command line (`:`) or the palette. It
has no default key. The TUI opens the viewer for the booted device of the node
in context, in your browser. It shows the address in the status line, in case
the browser did not open. If several devices are booted, the TUI opens a
picker of the booted devices, and only the device you choose opens. Each row
shows the device name, with the runtime, or else the ID, when two devices have
the same name. The TUI never opens a device you did not choose.

Each device has its own viewer, so you can view two devices at once. Choosing
a device that has a viewer reopens that viewer. When you run the command
again, the TUI closes the viewer of each device that is no longer booted and
says so in the status line. Then it opens the one booted device, or the picker
if several are booted.

The node in context is the node in focus: a node row in the tree, or the node
summary. Otherwise it is the node of the item in focus: a project or workspace
row in the tree, a session in Home's session list or the sessions sidebar, an
open session, an open workspace, a file or the terminals of a workspace, or a
node's terminals. The command is listed only where that node can serve
screens.

A node serves one or more screen kinds. Today every node serves only
`simulator`, and the command opens it. On a node with more than one kind, the
command opens a picker of the node's kinds, and only the kind you choose
opens. The command never tries another kind: if the chosen kind has no ready
screen, or its list fails, the status line says so and the command stops.

The command runs the action `node.screen.view`. To give it a key, bind the
action in `init.lua`:

```lua
argus.bind("ctrl+a>s", "node.screen.view")
```

See [argus.invoke](/getting-started/configuration#argus-invoke) for the result
of the action.

If the device's touch and keyboard input is blocked, the status line reads
`screen: <address> (touch input blocked, see viewer)`.

While the TUI waits for a direct link to a node, up to about 10 seconds, the
status line reads `screen: waiting for a direct link to <node>…`. When the
client already knows that the open will fail (no link to the node, a failed
first direct attempt, or `p2p.enabled` off), the TUI reports it at once, opens
no picker, and `node.screen.view` returns `{ ok = false }`. The node on this
machine is never refused this way.

The TUI reports these problems in the status line:

| Message                                                 | Meaning                                                                 |
| ------------------------------------------------------- | ----------------------------------------------------------------------- |
| `screen sharing needs a direct link (Tailscale or SSH)` | The client reaches the node only through the gateway. A reason after the message says why the client has no direct link; `(local socket: <error>)` says that this machine's node did not answer. |
| `screen failed: <node> is not connected`                | The client has no link to the node, for example because it is offline.  |
| `no booted simulator on <node>`                         | Boot a device (for example `xcrun simctl boot <udid>`), then try again. |
| `no simulator screens on <node>`                        | The node serves no simulators, for example because it is not a Mac. Pick another node with `--node`. |
| `screen failed: <error>`                                | The node could not list or open the screen.                             |

## Agents on the Node

The node starts one serve-sim server for each device, on `127.0.0.1`. If a
serve-sim server for the device already runs, Argus uses it and does not stop
it. An agent on the node can run serve-sim too, for example:

```sh
npx serve-sim gesture ...
npx serve-sim type ...
npx serve-sim button home
```

The agent and your viewer then control the same device. Argus stops a server it
started 2 minutes after the last viewer closes.

If a server that Argus started stops while its device is booted, the node
starts it again. If the device is no longer booted, for example after
`xcrun simctl shutdown <udid>`, the node does not start it again, because
serve-sim boots the device when it starts. The device stays off, and the
viewer shows `Screen stopped`.

## Configuration

### Settings

The node reads these keys from `init.lua`, the same file the TUI reads. Set
them with [`argus.set`](/getting-started/configuration#argus-set). There are no
`config.yaml` keys for screens.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `screen.disabled` | boolean | `false` | If `true`, the node serves no screen kind. |
| `screen.simulator.ios.connector` | string | `"serve-sim"` | The connector for iOS simulators. |
| `screen.simulator.ios.serve-sim.command` | list of strings, not empty | `{"npx", "-y", "serve-sim@0.1.51"}` | The serve-sim launcher. The node appends the device UDID and the flags. |

```lua
argus.set("screen.simulator.ios.serve-sim.command", { "bunx", "serve-sim@0.1.51" })
```

The node reads these settings once, when it starts. Restart the node to apply a
change.

If `init.lua` has an error or takes too long (2 s of Lua, 3 s in total), or a
`screen.*` key is unknown or has a bad value, the node logs an error and uses
the default of every screen setting. The node still starts. `argus config
validate` shows the same errors.

A node that cannot serve screens does not read the `screen.*` keys;
`argus config validate` still checks them.

### serve-sim

Argus starts serve-sim with the `command` setting, the device UDID,
`--host 127.0.0.1`, a free `--port`, and `--no-preview`. It never passes
`--detach` or `--allow-exec`, and it forwards only the video and touch, button,
key, and orientation input.

## Known Issues

On Xcode 27.2 and iOS 27.2, serve-sim shows a black screen
([t3code #55293](https://github.com/pingdotgg/t3code/issues/55293)) or ignores
input ([t3code #31990](https://github.com/pingdotgg/t3code/issues/31990)).
These are serve-sim bugs. Argus cannot work around them.

Xcode's Device Hub can disconnect the simulator's legacy touch and keyboard
input. The video keeps working, but clicks, typing and **Home** do nothing.
serve-sim refuses the input and logs `Device Hub has disconnected legacy
input`. Argus shows this state: `argus screen list` marks the device
`input-blocked`, `argus screen view` prints a warning, the viewer shows a banner,
and the TUI adds `touch input blocked` to its status line. Argus does not repair
it. To repair it, run `repair-input` through the node's serve-sim command on
the Mac, then reopen the viewer. With the default command:

```sh
npx -y serve-sim@0.1.51 repair-input -d <udid>
```

The warning, the banner and `input_blocked_reason` name this command, built
from the node's `screen.simulator.ios.serve-sim.command` setting. The repair
restarts SpringBoard, so it closes the apps that run on the device.

The link is TCP, so a lost packet delays the frames after it. Video shares the
link with session events and terminal output.

If the node process is killed (for example with `SIGKILL`), the serve-sim
servers it started keep running. The restarted node finds them and uses them as
servers it did not start, so it never stops them. To stop one, read its
process ID from the state file and end the process:

```sh
cat "$TMPDIR/serve-sim/server-<udid>.json"   # the "pid" field
kill <pid>
```

See also the [protocol](/protocol#screens) for client authors.
