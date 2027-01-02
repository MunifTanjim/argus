# Configuration

The defaults work out of the box. You don't need a config to start.

You can set each option in three ways: a **command-line flag** (e.g.
`--token`), an **`ARGUS_*` environment variable**, or a key in the **YAML config
file**. A flag overrides an environment variable, which overrides the file. If
you set none of them, the built-in default applies.

Run `argus <command> --help` to see the settings each command accepts. That is the
authoritative list.

## Config file

Argus reads `$XDG_CONFIG_HOME/argus/config.yaml` by default (typically
`~/.config/argus/config.yaml`). Use a different file with `--config` or
`$ARGUS_CONFIG`. A missing default file is fine; a missing explicit `--config`
path is an error.

`argus config dir` prints the config directory path:

```sh
argus config dir
```

`argus config validate` loads `config.yaml` (with `tui.keymap`), the theme
files, and `init.lua` the way the TUI does. It prints every error and warning
in full. It exits 1 if there is an error. Warnings alone do not change the exit
code. At start, the TUI shows the same errors and warnings in a popup.

```sh
argus config validate
```

A minimal example:

```yaml
# ~/.config/argus/config.yaml
token: shared-secret    # gateway token, see Multi Machine

push:
  desktop:
    enabled: true       # native desktop notifications on this node (macOS, opt-in)

log:
  level: info           # trace | debug | info | warn | error | fatal
  format: pretty        # pretty | json
```

## Logs

`pretty` logs have color when they go to a terminal. Set `NO_COLOR` to turn the
color off, or `CLICOLOR_FORCE=1` to keep it when you pipe the output.

## Agent hooks

`bin` (default `argus`) is the binary that the Antigravity hooks run. Set it to
a full path when `argus` is not on the `PATH` of Antigravity, for example when
it starts from a desktop launcher. Argus updates the hooks the next time it
starts. The Claude Code plugin does not use this setting.

## Agent tools

`mcp.port` (default `7734`) is the local port where the node serves the
[agent tools](/getting-started/installation#agent-tools). Set it to `0` to turn
the tools off. Argus then removes its entries from the agent configs. If the
port is in use, the node runs without the tools and logs an error.

## Terminal multiplexers

Argus finds and controls agents in tmux and in
[Rex](https://www.superlogical.com/rex). Each kind has two servers: your own
server, and a private server for Argus. Argus never starts or stops your own
server. It starts its private server when it creates the first session there.

```yaml
mux:
  discover: [tmux, rex] # kinds to scan for agent sessions
  spawn: tmux           # kind for the sessions that Argus creates
  terminal: tmux        # kind for the terminals that Argus creates
rex:
  path: ""              # the rex CLI; empty looks in Rex.app, then on PATH
```

| Key | Default | Use |
|---|---|---|
| `mux.discover` | `[tmux, rex]` | Argus scans your server and its private server for each kind in the list. An empty list turns discovery off. |
| `mux.spawn` | `tmux` | New sessions start on the private server of this kind. |
| `mux.terminal` | `tmux` | Terminals start on the private server of this kind. With `rex`, the terminal shells are blocks in the session `terminal` on the private Rex server, and they need the `rex` CLI. |
| `rex.path` | empty | The `rex` CLI that starts the private Rex server. |

- Argus always scans the private server of `mux.spawn` and `mux.terminal`, also
  when its kind is not in `mux.discover`.
- If a kind is not installed, or your server does not run, Argus skips it.
- If `mux.spawn` is `rex` and no `rex` CLI is found, new sessions fail with an
  error. Argus does not use tmux in its place.
- If `mux.terminal` is `rex` and no `rex` CLI is found, the node has terminals
  only if the private Rex server runs when the node starts. Argus does not use
  tmux in its place.
- The private Rex server keeps its files in the `rex` folder of the Argus data
  directory. It starts with an empty config, and it does not restore sessions
  after a restart.
- The live terminal, `argus spawn`, and Claude Code bash mode (`!` input) work
  with tmux and with Rex. Bash mode runs in a Rex block when the session is in
  Rex.
- The live terminal of a session in a Rex block runs `argus rex attach` in a
  terminal. When you close the view, the block keeps running and gets back its
  size, unless another client resized it since.
- `argus spawn --mux tmux|rex` picks the kind for one run. Without the flag,
  `argus spawn` uses `mux.spawn`. An unknown value is an error. If Argus cannot
  read the config file, it shows a warning and uses tmux (or
  `ARGUS_MUX_SPAWN`, if you set it). If you pick `rex` and no `rex` CLI is found,
  the command fails and asks you to set `rex.path`. On Rex, `argus spawn` draws
  on the alternate screen; when it ends, your terminal gets back its screen and
  its modes.
- When another client, such as the Rex app, takes the block of `argus spawn`,
  `argus spawn` takes it back when its terminal gets focus. Inside tmux, this
  needs `set -g focus-events on`.
- When you close a pane or a Rex block, the program that runs in it gets a
  hangup signal. If you started an agent from the shell of that pane, the agent
  can keep running after the pane closes. Argus shows its session until the
  agent exits. This is the same in tmux and Rex.

## Projects & Workspaces

For the project and workspace settings, see
[Projects & Workspaces](/guide/projects).

## TUI keymaps

To change the keys of the TUI, see [Keymaps](/guide/tui#keymaps).

## TUI theme

The TUI picks its colors from your terminal theme, a built-in theme, or your
own theme files. See [Themes](/guide/themes).

```lua
argus.set("appearance.theme", "gruvbox")
```

## Lua

To configure argus with Lua, add an `init.lua` file next to the config file in
use. If no config file exists, argus reads `init.lua` from the [config
directory](#config-file). `--no-config` skips it. If the file does not exist,
nothing happens.

The TUI is the only client that loads `init.lua`. `argus` and `argus view` load
it.

The file runs once when the TUI starts. If it fails, a popup shows the error
and the TUI starts without the bindings that the file did not register. The
standard library is available, and `require` finds modules next to `init.lua`.
The
functions `io.popen`, `os.execute`, and `os.exit` raise an error. Use
`argus.exec` to run a program. `io.read`, `io.write`, `io.input`, and
`io.output` also raise an error. Each method of `io.stdin`, `io.stdout`, and
`io.stderr` raises an error. `io.lines` without a file name raises an error.
`io.close` without a file raises an error. `dofile` and `loadfile` without a
file name raise an error. `io.open` and `io.lines` with a file name work.
`print` writes to the [log](#logs). If the TUI started no local servers, it has
no log, and `print` writes nothing.

If a Lua call runs longer than 2 seconds, it stops with an error. The load of
`init.lua` is one call, and each key press is one call. The time inside
`argus.exec` does not count. A file read that waits for input, for example
from a FIFO, is not stopped. A coroutine works only in the call that creates
it.

```lua
argus.bind("ctrl+a>w", "client.pane.focus_next")

argus.bind("ctrl+a>t", function(ctx)
  local r = argus.exec({ "tmux", "split-window", "-h" })
  return r ~= nil and r.ok
end)
```

### argus.action

`argus.action{ name, title, run }`

Defines an action. `argus.action` works only while `init.lua` loads.

- `name` uses only lowercase letters, digits, and underscores. If a name is
  defined again, the later definition wins and the log gets a warning.
- `title` is the label of the keys bound to the action, in the footer and the
  help.
- `run` is a function. It receives `ctx` and `args`. `ctx.section` is the name
  of the focused [section](/guide/tui#sections). `args` is the table given to
  `argus.bind` or `argus.invoke`, or an empty table. The value that `run`
  returns is the result of the action.

```lua
argus.action({
  name = "split",
  title = "split pane",
  run = function(ctx, args)
    return argus.exec({ "tmux", "split-window", args.dir or "-h" })
  end,
})

argus.bind("ctrl+a>v", "split", { dir = "-v" })
```

### argus.bind

`argus.bind(key, target[, args])`

`key` uses the
[Rex key notation](https://www.superlogical.com/rex/docs/customize/keyboard-shortcuts),
not the Vim notation of YAML mappings. `argus.bind` works only while
`init.lua` loads. A Lua binding replaces a mapping or a built-in key with the
same key. The same sequence and `tui.key-timeout` rules apply as for YAML
mappings.

`target` is a function or an action name. The [command
table](/guide/tui#commands) lists the built-in action names. An action must be
defined before a binding names it.

- A function receives `ctx`. `ctx.section` is the name of the focused
  [section](/guide/tui#sections). If the function returns `true`, the key is
  handled. If it returns `nil` or `false`, the key keeps its mapping or built-in
  meaning, and the effects of its `argus.invoke` calls stay. If the function
  raises an error, the footer shows the error and the key is handled.
- A built-in action name runs that action. In a section that does not have the
  action, the key keeps its mapping or built-in meaning. An unknown action name
  raises an error at load.
- An action defined with `argus.action` gets `args`, and the key is always
  handled. If `run` raises an error, the footer shows the error.

`args` is a table, and only an action defined with `argus.action` takes it.

These differences from Rex apply:

- `cmd`, `super`, and `meta` are the same modifier. A terminal sends it only
  with the Kitty keyboard protocol.
- A physical key in brackets, for example `ctrl+[KeyA]`, raises an error.
- A character is the character that the key types, shift included. For
  example, `&` and `D` are keys, and `shift+7` does not match `&`.
- `+` as the last key, as in `alt++`, is the `+` key. `>` at the start of a
  key or after `+`, as in `ctrl+a>>` or `alt+>`, is the `>` key.
- A key with a mode prefix, for example `nav/h`, raises an error.

A key can start with a section name and `:`, for example `workspace:ctrl+h`.
The binding then works only in that section. `global:` and no prefix both mean
every section. A section binding wins over a global binding for the same key.
For the same key and section, the last `argus.bind` wins.

A binding works in every section where keys use the keymap. It does not work
on the live screen, in a text input, or while a popup or the help is open.

### argus.invoke

`argus.invoke(action[, args])`

Runs an action and returns two values: the result and an error message. If
the action runs, the error is `nil`. An action defined with `argus.action`
returns the value that its `run` returns, and gets `args`. The focus
actions return `{ ok = true }` if the focused pane changed and
`{ ok = false }` if not. The tab actions return `{ ok = true }` if the tab
changed and `{ ok = false }` if not, for example if the pane has only one tab.
`client.home.open` closes an open file and shows Home's session list. It
returns `{ ok = true }` if the list was not already the only view, with the
main pane focused and the tree cursor on the Home row.
`node.screen.view` opens the booted simulator of the node in context in
the browser, as the command `node screen` does. On a node with more than one
screen kind, it opens a picker of the kinds instead, and when several
simulators are booted, a picker of them follows the list. It returns
`{ ok = true }` if it started to open the screen or opened the kind picker, and
`{ ok = false }` if not, for example if the node cannot serve screens, or the
client already knows that the node has no direct link. The open finishes
later, and its result shows in the flash. See
[Screens](/guide/screen).

In these cases, the result is `nil` and the error tells why:

- The action name is unknown.
- The focused section does not have the built-in action.
- `args` is given to a built-in action.
- `run` raises an error. The effects of `run` before the error stay.

`argus.invoke` works only inside a bound function or an action. Elsewhere it
raises an error. If `args` is not a table, it also raises an error.

### argus.exec

`argus.exec(argv[, opts])`

Runs a program without a shell. `argv` is a list of strings: the program, then
its arguments. The TUI waits for the program to end.

`argus.exec` runs each program in its own process group, and the TUI owns the
terminal. If a program reads the terminal or changes its modes, for example
`fzf`, the program stops until `SIGKILL` ends it, 2 seconds after the
timeout. If a program writes to `/dev/tty`, the output draws over the TUI.

| Option | Meaning |
|---|---|
| `cwd` | The working directory. The default is the one of the TUI. |
| `env` | A table of variables to set. A value of `false` removes the variable. |
| `clear_env` | If `true`, the program starts with an empty environment. `env` still applies. |
| `stdin` | A string that the program reads from its standard input. |
| `timeout` | Seconds until the program and every process it started get `SIGTERM`. `SIGKILL` follows 2 seconds later. The default is 2. |
| `stdout`, `stderr` | If `false`, the stream is discarded. |

An unknown option raises an error.

The result is a table with these fields:

- `code`: the exit status, or `-1` if a signal ended the program.
- `signal`: the signal name, for example `SIGTERM`, or `nil`.
- `stdout`, `stderr`: the captured output, or `""`. argus keeps the first
  1 MiB of each stream and discards the rest.
- `timed_out`: `true` if `timeout` stopped the program.
- `ok`: `true` if `code` is `0` and the program did not time out.

A non-zero exit is a result, not an error. If the program does not start,
`argus.exec` returns `nil` and an error message. An empty `argv`, an argument
or option of the wrong type, and a `timeout` that is not a positive number
raise an error.

### argus.set

`argus.set(key, value)`

Sets an appearance setting or a screen setting. The keys below are the
appearance keys. The TUI applies them, at load and inside a bound function or
an action. An unknown appearance key or a bad value raises an error, which is a
load error at load, and leaves the setting unchanged. The `screen.*` keys work
differently; see the end of this section.

| Key | Values | Default |
|---|---|---|
| `appearance.status_style` | `stripe`, `dot`, `filled` | `stripe` |
| `appearance.radius` | any | — |
| `appearance.theme` | `auto`, `derived`, `gruvbox`, `catppuccin`, `tokyo-night`, `nord`, `solarized`, `kanagawa`, or a custom theme id | `auto` |
| `appearance.hide_session_card_meta` | `true`, `false` | `false` |

The TUI draws square corners and ignores `appearance.radius`. It accepts the
key so that one `init.lua` can set the app's corner radius too.

`appearance.theme` picks the TUI's colors. See [Themes](/guide/themes). It
also accepts the app's names, such as `tokyoNight`. A change inside a bound
function applies at once. `appearance.palette` is the old name of this key. It
still works, but the TUI shows a deprecation warning.

`appearance.hide_session_card_meta` hides the line with the agent, model,
context, and tokens on session cards. A context of 80% or more moves to the
right edge of the first line. In the `stripe` and `dot` styles, if the list
shows more than one agent, the agent name moves beside the repo.

```lua
argus.set("appearance.status_style", "dot")
```

The node reads the `screen.*` keys, which control the screens it serves. It
reads them once, when it starts, so a change needs a node restart. If one of
them is unknown or has a bad value, or init.lua fails, the node logs an error
and uses the default of every screen setting. The TUI ignores these keys and
raises no error for them. A node that cannot serve screens does not read the
`screen.*` keys; `argus config validate` still checks them. See
[Screens](/guide/screen#settings) for the keys and their values.

| Key | Values | Default |
|---|---|---|
| `screen.disabled` | `true`, `false` | `false` |
| `screen.simulator.ios.connector` | a connector name | `"serve-sim"` |
| `screen.simulator.ios.serve-sim.command` | a list of strings, not empty | `{"npx", "-y", "serve-sim@0.1.51"}` |

## Direct connections

Direct connections let a client reach a node without the gateway on the data
path. See [Direct connections](/guide/multi-machine#direct-connections) for
setup. These keys have no command-line flags. Set them in the config file.

| Key               | Default        | Used by | Meaning                                                              |
| ----------------- | -------------- | ------- | -------------------------------------------------------------------- |
| `p2p.listen`      | none           | node    | Addresses (`host:port`) where the node accepts direct connections over Tailscale. Without it, the node does not listen. |
| `p2p.advertise`   | none           | node    | URLs that the node announces instead of the ones derived from `p2p.listen`, for example `ws://100.64.0.1:7800/p2p`. It needs `p2p.listen`. |
| `p2p.enabled`     | `true`         | client  | Turns all direct paths, TCP and SSH, on or off. It applies to the TUI and the CLI only. The app has no such switch.                      |
| `p2p.endpoints`   | none           | client  | Maps a node id or label to a list of `ws://` or `wss://` URLs. It replaces the URLs that the node announces. |
| `p2p.ssh`         | none           | client  | Maps a node id or label to an `ssh://[user@]host[:port]` destination. |
| `p2p.ssh-command` | `argus bridge` | client  | The command that runs on the node's machine over SSH. One value for all nodes. |

A node id or label in `p2p.endpoints` and `p2p.ssh` is not case-sensitive, so
argus refuses a config with two names that differ only by case. A label that
several nodes share does not match in `p2p.ssh`.

On a node:

```yaml
p2p:
  listen: ["100.64.0.1:7800"]
```

On a client:

```yaml
p2p:
  ssh:
    work: ssh://dev@work.example.com
  ssh-command: /usr/local/bin/argus bridge
```

## End-to-End Encryption

`e2ee.enabled` (default `false`) turns on the blind-relay encrypted transport.
`lock.genesis` pins the install to a trust log for locked mode. See
[End-to-End Encryption](/guide/e2ee) for setup and the two modes.

## Desktop notifications

`push.desktop.enabled` (default `false`) enables native **macOS** desktop
notifications on this node. When a session waits for you (permission prompt,
question, plan, or a finished turn), this machine shows a banner. Clicking the
banner focuses that session's tmux pane. On other platforms this setting does
nothing.

Set it in the config file or with an environment variable. There is no
command-line flag:

```yaml
push:
  desktop:
    enabled: true
```

or `ARGUS_PUSH_DESKTOP_ENABLED=true`.

### Renderers

Argus uses the first of three backends that it finds, in this order. The
backends behave differently, so install the preferred one:

1. **[`alerter`](https://github.com/vjeantet/alerter): preferred.** A
   self-contained binary that needs no configuration. It shows a clickable
   banner with the Argus icon. A new alert for a session replaces the previous
   alert for that session. Install it on `PATH`:

   ```sh
   brew install vjeantet/tap/alerter
   ```

2. **[Hammerspoon](https://www.hammerspoon.org/): clickable, needs extra setup.**
   Argus uses it only if `alerter` is absent. It requires the `hs` CLI on `PATH`
   **and the IPC module enabled**. Add `require("hs.ipc")` to your
   `~/.hammerspoon/init.lua` and reload the config. Without IPC, `hs -c` fails
   (exit 69, "can't access Hammerspoon message port") and Argus falls back to
   the plain banner below.

3. **`osascript`: always available, not clickable.** The built-in fallback when
   neither of the others is usable. You still get a notification, but clicking
   it does nothing.

Install `alerter` to get click-to-focus. If a tool is missing, a render fails,
or the host is not macOS, Argus logs a warning and uses the next backend or shows
nothing. A notification failure never stops Argus.

Enable it on each machine you sit in front of; leave it off on headless boxes.

## Mobile notifications

`push.mobile.delay` (default `0s`) sets how long to wait before sending a mobile
push. With the default, mobile pushes are sent at the same time as in-app and
desktop notifications.

Set a non-zero duration to delay mobile pushes:

```yaml
push:
  mobile:
    delay: 30s
```

After the delay, Argus sends the push only if the session is still awaiting
input or idle. If you answer at your desk within the delay, your phone gets
nothing. Desktop and in-app notifications are never delayed.
