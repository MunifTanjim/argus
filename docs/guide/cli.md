# Command Line

`argus session` lists and controls agent sessions from your own terminal. Agent
sessions use the same commands to work with each other.

argus must already be running on this machine. `spawn`, `send`, `kill` and
`open` reach every node that argus reaches. The other commands need a node on
this machine.

## Session IDs

A session ID has the form `<node>:<agent>:<agent session id>`, for example
`home:claude:5f1c0e2a-...`. `argus session list` prints the IDs. `open`, `send`
and `kill` also take a session name.

## Commands

```sh
argus session list
argus session show <id>
argus session output <id>
argus session transcript <id> --last 10
argus session rename <id> <name>
argus session open <id>
```

`output` prints the session's last reply. `open` opens one session in the TUI,
as described in [Open One Session](/guide/tui#open-one-session).

### Start a Session

```sh
argus session spawn --agent claude --cwd ~/src/argus --prompt "Fix the login flow"
```

The session starts as it does from the TUI, and the command prints its ID once
other commands can use it. `--prompt` is its first prompt. `--cwd` defaults to
the current directory. `--name` and `--model` set its name and model. `--node`
starts it on another node, by ID or label, and `--cwd` then refers to that node.

### Send a Prompt

```sh
argus session send fix-login "Run the tests"
```

The text reaches the session as your prompt, as if you typed it there.

### Kill a Session

```sh
argus session kill fix-login
```

This kills the session and every session it started, and prints their IDs.

## Screens

```sh
argus screen list [--kind <kind>] [--node <node>]
argus screen view [<id>] [--kind <kind>] [--node <node>]
argus screen screenshot [<id>] [--kind <kind>] [--node <node>] [-o <file.png>]
```

`argus screen list` lists the screens of a node, and `argus screen view` shows
one in your browser. A screen has a kind; the only kind is `simulator`, and
`--kind` defaults to it. `view` boots a shut-down simulator that you name.
`argus screen screenshot` saves a PNG of a screen, by default to
`<kind>-<id>.png`, such as `simulator-<id>.png`, in the current directory.
Without an ID, `view` and `screenshot` use the screen of the kind that is
`on`. If several are `on`, they print a numbered list of them (name, ID and
runtime) and ask which one to use, when stdin and stdout are terminals.
Otherwise they fail and list the IDs:

```text
argus screen view: several simulators are on; pass an ID: <id> (<name>), ...
```

All three take `--node`, by ID or label; it defaults to this node. `list` takes
`--json`. A client needs a direct link to the
node, or the node must run on this machine: with a gateway, the commands send
the screen calls for the local node over its socket. For another node, they
wait up to about 10 seconds for the client's direct link, and fail at once
when the client knows that none will come. See [Screens](/guide/screen).

`list` prints one line per screen: the kind, ID, name, platform, runtime and
state (`off`, `starting`, `on` or `stopping`), then `streaming` if a client streams the screen and `input-blocked` if
its touch and keyboard input is blocked:

```text
simulator  6F2B1A3C-...  iPhone 17  ios  iOS 26.5  on  streaming  input-blocked
```

For such a screen, `view` prints a warning to stderr with the node's reason:

```text
argus: touch and keyboard input is blocked on <id>: <reason>
```

Without a direct link, the commands fail with:

```text
argus: screen sharing needs a direct link to <node> (Tailscale or SSH); see "Direct connections" in the multi-machine guide
```

When the client knows why the node has no direct link, the reason follows
`(Tailscale or SSH)`, for example
`(Tailscale or SSH): the node announces no direct endpoints;` or
`(Tailscale or SSH): direct links are off (p2p.enabled);`.

A node that the client has no link to fails with:

```text
argus: node <node> is not connected: the node is offline
```

A node that serves no screens, or none of the kind, fails with
`argus: no screens on <node>` or `argus: no simulator screens on <node>`.

The `session` and `screen` commands print the client's warnings, such as a
direct link to another node that failed, only at log level `debug`. The
command reports the failures that matter in its own errors.

If this machine's socket has a node that fails to answer, a second line
follows: `argus: the local node's socket failed: <error>`.

## Inside an Agent Session

Run from inside an agent session, `spawn`, `send` and `kill` act for that
session: a spawned session becomes its child, `send` delivers a message, and a
session can kill only its children and itself. `argus session --help` describes
these rules.
