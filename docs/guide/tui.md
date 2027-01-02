# TUI

The TUI is the terminal interface of Argus. Open it with `argus`. It shows a live
list of your agent sessions (Claude Code, Codex, Antigravity, OpenCode, and Pi). You can read
transcripts, watch screens, and control sessions.

<DemoVideo src="/screenshots/demo-tui.mp4" alt="Argus TUI: session list, transcript, and history across many machines" />

```sh
argus
```

See [Single Machine](/guide/single-machine) for the node it connects to,
[Multi Machine](/guide/multi-machine) for reaching a remote gateway, and run
`argus --help` for every flag.

## Views

- **Sessions**: the session list, with live status. You can group it by host,
  project, workspace, agent, or status; status is the default. The BLOCKED,
  WAITING and WORKING counts at the top filter the list with `1`, `2` and `3`,
  and `0` clears the filter. A workspace's session list has its own counts
  and filter.
- **Left sidebar**: your projects and workspaces, or every live session with
  the ones that need you first. Open a session from either. You can limit the
  sessions to the workspace of the session you have open. The sessions are
  grouped by status; `h` and `l` fold and unfold a group, and a folded group
  shows the activity of its live sessions. A filter shows every group unfolded.
  When a session's view or live screen gets focus, its group unfolds and the
  session is selected. When you show the Sessions tab, it selects the
  session open in the main pane.
- **Transcript**: the full conversation, with foldable sections and tool-call details.
- **Live screen**: a session's terminal. You can type into it. With the mouse
  on, a click on a row in the left sidebar leaves the screen and opens the
  row. The session keeps running. A click on a file in the right sidebar opens
  the file above the screen, and closing the file brings the screen back.
- **History**: past projects and sessions, on Home or in a workspace or
  project. Projects from more than one node are grouped by node; `h` and `l`
  fold and unfold a group. You can resume a session if its directory still
  exists. In History, `/` filters only the sessions that are loaded. Press
  `m` to load more.
- **Terminals**: shells on a node or in a workspace.
- **Screens**: run the command `node screen` to open the screen of the node
  in context, such as the booted iOS Simulator of a Mac node, in your browser.
  When several are booted, it asks which one to open. It needs a direct link.
  See [Screens](/guide/screen).

## Sessions

A Claude Code session takes a prompt while it works if the
[Argus plugin](/getting-started/installation#connect-your-agents) is installed.
The prompt waits above the input until Claude Code takes it. A `/` command
waits until the turn ends. Other agents take a prompt only when they are idle.
No agent takes a prompt while a permission request, a question, or a plan waits
for you.

To attach an image to a prompt for a Claude Code session, copy the image to
the clipboard of the machine that runs the TUI and run `attach image`
(`<C-v>` by default). An empty paste does the same. The image goes where the
cursor is, as a pill, and uploads while you keep typing. The pill shows a
spinner while the image uploads, and ✗ if it failed. When the clipboard holds
text and no image, `<C-v>` pastes the text instead, as it does in sessions that
cannot take images. An image over 8 MiB is sent as a JPEG, scaled down until it
fits. To remove an image,
press backspace after its pill, or click the pill's close button. Send waits
for uploads in progress. If Claude Code's own draft already holds images, the send fails and
your draft stays. Image attachments need a Claude Code session in a tmux
pane or a Rex block, with the Argus plugin connected; other sessions do not
offer them. They
also need a clipboard tool on the TUI's machine: `wl-clipboard` or `xclip` on
Linux, `osascript` on macOS. On WSL, `wl-clipboard` reads the Windows
clipboard through WSLg.

`r` renames a session in the agent too. For Claude Code, rename needs the Argus
plugin, and the new name applies after the current turn.

## Keys

Press `g?` to see the keys of the focused view. The help lists the keys of
that view first, then the keys that work in every view. Press `/` in the help
to filter it, and `esc` to close it. The keys follow Vim, and you can change
them. See
[Keymaps](#keymaps).

Press `:` to open the command line. Type a command name and press `<CR>` to
run it. The command line offers only the commands that do something in the
current view.

In a transcript, each run of thinking and tool calls is folded. Press `l` or
`<CR>` on a folded run, or click it, to expand it. Press `h` or `<CR>` on
either end of an expanded run to fold it again. To show runs expanded by
default, set `tui.verbose-transcript` to `true`, or run the
`toggle verbose-transcript` command. The command applies until you quit the TUI.
A folded run reads as an icon and count for each kind of call. This is the
default, `tui.group-summary: icons`. To show a summary in words, such as
"Thought for 42s, ran 2 commands", set `tui.group-summary` to `text`.

In a live Claude Code session, run `open subagent` to pick one of the subagents
that the session runs now and open its transcript. Run `open shell` to pick one
of the session's background shells and open the call that started it. Run
`open workflow` to pick one of the workflows that the session runs now and open
its page. On a workflow page, open the Script row to see the script of the
run. Run `open tasks` to see the session's task list. Run `session info`, or
click the session header or the session name in the top bar, to see the
session's details; there `r` renames the session, `dd` kills it, and `y`
copies its ID.

In History and in a past session's transcript, `session info` has the key
`i`. On a project row it shows the project's details, where `y` copies its
folder. On a session row, or in a past transcript, it shows the session's
details: `R` resumes it, `E` exports it, and `y` copies its ID. Click a past
session's header, or its title in the top bar, to see its details. In Home's History, click the project
name above the project's sessions to see the project's details.

### Select and copy

In a transcript or an entry's detail, `y` copies the selected entry as the
agent or you wrote it.

To copy part of the text, press `v` to select by character or `V` to select by
line, move with the Vim motions `h` `j` `k` `l`, `w` `b` `e`, `0` `^` `$`, `gg`
`G`, and the page keys, and press `y` to copy. `o` jumps to the other end of
the selection, and `<Esc>` cancels. A line selection copies the text as it was
written, with its markdown and original lines; a character selection copies the
text as shown.

With the mouse on, drag across text to select it, then press `y` or open the
menu with a right click to copy. Copying sets the system clipboard, and the
terminal's clipboard too, which works over SSH.

To use your terminal's own selection instead, hold `Shift` (in most terminals)
while you drag, or give the mouse back to the terminal: set `tui.mouse` to
`off`, or run the `toggle mouse` command, which applies until you quit the TUI.

### Palette

Press `<C-k>` to open the palette. The palette searches sessions, workspaces,
projects, and nodes. Press `<CR>` to open the selected item. The palette starts
at your current location. For example, in a workspace it lists only the
sessions of that workspace. If the query is empty, press `<BS>` to search one
level wider. Press `<Tab>` on a project, a node, or a workspace to search only
in it.

Type `>` at the start of the query to search commands instead. The palette
lists the same commands as the command line, and `<CR>` runs the selected
command.

## Keymaps

To change a key, add a mapping under `tui.keymap` in the
[config file](/getting-started/configuration#config-file). `argus view` uses the
same keymaps.

```yaml
tui:
  leader-key: "<Space>"
  key-timeout: 1s
  mouse: on
  verbose-transcript: false
  group-summary: icons
  keymap:
    global:
      "<C-q>": ":quit<CR>"
      "<C-n>": j
    transcript:
      "gg": "<Nop>"
```

A mapping has a key on the left and keys on the right, as in Vim:

- `:command name<CR>` runs a command. To find a command name, press `:`. The
  command line lists the command names of the current view, with their keys.
  The [command table](#commands) lists every command.
- A key or a key sequence, for example `j` or `<C-w>l`, does what that key does
  as a built-in key in the section. It never runs another mapping, so
  `"<C-n>": j` moves down even if you map `j` to something else.
- `<Nop>` removes the key.

A mapping can also be an object with an `action` and a `desc`. The `action`
takes any of the forms above. The `desc` names the mapping in the footer and
in the help:

```yaml
tui:
  keymap:
    global:
      "<Leader>g":
        action: ":open palette<CR>"
        desc: go to
```

Some keys are built in: the Vim keys, such as `h`, `j`, `k`, `l`, the arrows,
`gg`, `G`, `<C-u>`, `<C-d>`, `<C-b>`, `<C-f>`, and `<C-w>h`. The other default
keys come from a default keymap, for example `P` runs `:toggle pin<CR>`. The
[command table](#commands) lists both.

- The mappings are grouped by [section](#sections). A mapping in `global`
  applies in every section that has its command or built-in key.
- A mapping adds a key. The other keys of the command stay.
- Your mappings replace a default mapping or a built-in key with the same key.
  If a section and `global` map the same key, the section wins.

### Sections

| Section | Where the keys work |
|---|---|
| `project-tree` | The tree of projects and workspaces |
| `sidebar-sessions` | The sessions in the left sidebar |
| `workspace` | The session list of a workspace |
| `project` | The summary of a project |
| `node` | The summary of a node |
| `home` | The Home sessions |
| `history` | History |
| `logs` | Logs |
| `transcript` | A session transcript, its entry detail, and its redaction list |
| `visual` | Selecting text in a session transcript or its entry detail |
| `session-dock` | The reply, question, or permission prompt of a session |
| `spawn` | The new session flow |
| `add-project` | The add project flow |
| `file` | An open file or diff |
| `file-tree` | The Files tab |
| `changes` | The Changes tab |
| `terminals` | The terminals of Home, a node, or a workspace |
| `global` | Every section |

### Key notation

::: v-pre
| Form | Meaning |
|---|---|
| `g`, `G`, `.`, `?` | A plain character. Case matters. |
| `g.`, `gg`, `g<C-b>` | A sequence: the keys in order. |
| `<C-x>` | ctrl+x |
| `<M-x>`, `<A-x>` | alt+x |
| `<S-x>` | shift+x |
| `<D-x>` | super+x |
| `<C-S-b>`, `<M-C-t>` | More than one modifier, in any order. |
| `<CR>`, `<Enter>`, `<Return>` | enter |
| `<Esc>` | escape |
| `<Space>` | space |
| `<Tab>`, `<S-Tab>` | tab, shift+tab |
| `<BS>` | backspace |
| `<Up>`, `<Down>`, `<Left>`, `<Right>` | arrows |
| `<PageUp>`, `<PageDown>`, `<Home>`, `<End>` | paging keys |
| `<F1>` to `<F12>` | function keys |
| `<lt>` | the `<` character |
| `<Leader>` | the leader key (set by `tui.leader-key`, default `<Space>`) |
| `<Nop>` | no key: removes the mapping |
:::

Key names and modifier letters are not case-sensitive, for example `<cr>` is
`<CR>`, and `<C-B>` is `<C-b>`. A plain character is case-sensitive, and so is
a letter with alt: `<M-a>` and `<M-A>` are different keys.

### Leader key

`<Leader>` stands for the leader key. The default is `<Space>`. To change it, set
`tui.leader-key` to one key. In a text input, the leader key types itself.

### Key sequences

A mapping can be a sequence of keys, for example `gg`. If a key starts a longer
sequence, press `<Esc>` to cancel.

If a key is a complete mapping and also starts a longer one, the TUI waits for
the next key. `tui.key-timeout` sets the wait. The default is `1s`.

If the first key of a sequence has a modifier other than shift, the later keys
can have the same modifier. For example, `<C-w><C-h>` does what `<C-w>h` does,
and `<A-a><A-s>` does what `<A-a>s` does. If a mapping uses the key with the
modifier, that mapping wins.

### Limits

- A mapping cannot start with `:`. The `:` key opens the command line.
- The right side runs one command or one built-in key. `:a<CR>:b<CR>` and
  `ggj` are not supported.
- A removed key (`<Nop>`) takes no `desc`.
- In a text input, only single keys work.
- Yes/no prompts and the live screen do not use keymaps.
- While a popup or the help is open, mappings do not work.
- Some keys need a terminal with the
  [Kitty keyboard protocol](https://sw.kovidgoyal.net/kitty/keyboard-protocol/),
  for example a key with two modifiers. If the terminal does not support it,
  the TUI shows a warning at startup.
- A bad mapping is skipped, and the other mappings still load. At startup, a
  popup shows every error.

### Lua

To run Lua code on a key, see [Lua](/getting-started/configuration#lua).

### Commands

<!-- keymap-commands:start -->
| Command | Action | Sections | Built-in keys | Default mappings |
|---|---|---|---|---|
| `answer note` |  | session-dock | `n` |  |
| `answer submit` |  | session-dock | `<CR>` |  |
| `attach image` |  | session-dock | `<C-v>` |  |
| `back` |  | add-project, changes, file, file-tree, history, home, logs, node, project, project-tree, session-dock, settings, sidebar-sessions, spawn, terminals, transcript, visual, workspace | `<Esc>` |  |
| `copy` |  | transcript, visual | `y` |  |
| `cursor down` |  | visual | `<Down>` `j` |  |
| `cursor first-non-blank` |  | visual | `^` |  |
| `cursor left` |  | visual | `<Left>` `h` |  |
| `cursor line-end` |  | visual | `$` |  |
| `cursor line-start` |  | visual | `0` |  |
| `cursor right` |  | visual | `<Right>` `l` |  |
| `cursor up` |  | visual | `<Up>` `k` |  |
| `cursor word-end` |  | visual | `e` |  |
| `cursor word-next` |  | visual | `w` |  |
| `cursor word-prev` |  | visual | `b` |  |
| `cycle group-by` |  | home |  | `zg` |
| `filter status-blocked` |  | home, workspace |  | `1` |
| `filter status-clear` |  | home, workspace |  | `0` |
| `filter status-waiting` |  | home, workspace |  | `2` |
| `filter status-working` |  | home, workspace |  | `3` |
| `filter-directories` |  | spawn | `/` |  |
| `filter-projects` |  | history, node, project, project-tree | `/` |  |
| `filter-sessions` |  | history, home, sidebar-sessions, workspace | `/` |  |
| `focus down` | `client.pane.focus.down` | changes, file, file-tree, history, home, logs, node, project, project-tree, session-dock, settings, sidebar-sessions, terminals, transcript, visual, workspace | `<C-w><Down>` `<C-w>j` |  |
| `focus left` | `client.pane.focus.left` | changes, file, file-tree, history, home, logs, node, project, project-tree, session-dock, sidebar-sessions, terminals, transcript, visual, workspace | `<C-w><Left>` `<C-w>h` |  |
| `focus next` | `client.pane.focus_next` | changes, file, file-tree, history, home, logs, node, project, project-tree, session-dock, settings, sidebar-sessions, terminals, transcript, visual, workspace | `<C-w>w` |  |
| `focus prev` | `client.pane.focus_previous` | changes, file, file-tree, history, home, logs, node, project, project-tree, session-dock, settings, sidebar-sessions, terminals, transcript, visual, workspace | `<C-w>W` |  |
| `focus prompt` |  | file, transcript |  | `<Tab>` |
| `focus right` | `client.pane.focus.right` | changes, file, file-tree, history, home, logs, node, project, project-tree, session-dock, sidebar-sessions, terminals, transcript, visual, workspace | `<C-w><Right>` `<C-w>l` |  |
| `focus transcript` |  | session-dock | `<Tab>` | `<Tab>` |
| `focus up` | `client.pane.focus.up` | changes, file, file-tree, history, home, logs, node, project, project-tree, session-dock, settings, sidebar-sessions, terminals, transcript, visual, workspace | `<C-w><Up>` `<C-w>k` |  |
| `fold close` |  | changes, file-tree, history, project-tree, sidebar-sessions, transcript | `<Left>` `h` `zc` |  |
| `fold open` |  | changes, file-tree, history, project-tree, sidebar-sessions, transcript | `<Right>` `l` `zo` |  |
| `goto bottom` |  | add-project, changes, file, file-tree, history, home, logs, project-tree, settings, sidebar-sessions, spawn, terminals, transcript, visual, workspace | `<C-End>` `G` |  |
| `goto top` |  | add-project, changes, file, file-tree, history, home, logs, project-tree, settings, sidebar-sessions, spawn, terminals, transcript, visual, workspace | `<C-Home>` `gg` |  |
| `help` |  | changes, file, file-tree, history, home, logs, node, project, project-tree, settings, sidebar-sessions, terminals, transcript, visual, workspace |  | `g?` |
| `hover` |  | changes, file-tree, project-tree, sidebar-sessions |  | `K` |
| `next` |  | add-project, changes, file-tree, history, home, project-tree, session-dock, settings, sidebar-sessions, spawn, terminals, transcript, workspace | `<Down>` `j` (not session-dock) |  |
| `next diff-file` |  | file |  | `]f` |
| `next prompt` |  | transcript | `}` |  |
| `node screen` | `node.screen.view` | changes, file, file-tree, home, node, project, project-tree, session-dock, sidebar-sessions, terminals, transcript, visual, workspace |  |  |
| `node wakelock` |  | node, project-tree |  | `w` |
| `open` |  | add-project, changes, file-tree, history, home, project-tree, sidebar-sessions, spawn, terminals, transcript, workspace | `<CR>` |  |
| `open home` | `client.home.open` | changes, file, file-tree, history, home, logs, node, project, project-tree, settings, sidebar-sessions, terminals, transcript, visual, workspace |  |  |
| `open live-screen` |  | session-dock, transcript |  | `<C-t>` |
| `open palette` |  | changes, file, file-tree, history, home, logs, node, project, project-tree, settings, sidebar-sessions, terminals, transcript, visual, workspace |  | `<C-k>` |
| `open setup-log` |  | project-tree, workspace |  | `L` |
| `open shell` |  | session-dock, transcript |  |  |
| `open subagent` |  | session-dock, transcript |  |  |
| `open tasks` |  | session-dock, transcript |  |  |
| `open tmux-pane` |  | home, workspace |  | `O` |
| `open workflow` |  | session-dock, transcript |  |  |
| `open workspace` | `session.workspace.open` | session-dock, transcript |  |  |
| `prev` |  | add-project, changes, file-tree, history, home, project-tree, session-dock, settings, sidebar-sessions, spawn, terminals, transcript, workspace | `<Up>` `k` (not session-dock) |  |
| `prev diff-file` |  | file |  | `[f` |
| `prev prompt` |  | transcript | `{` |  |
| `project add` |  | project-tree |  | `A` |
| `project forget` |  | project-tree |  | `F` |
| `project rename` |  | project-tree |  | `r` |
| `quit` |  | changes (over the workspace pane), file (over the workspace pane), file-tree (over the workspace pane), home, node, project, project-tree, settings, sidebar-sessions, terminals, workspace |  | `Q` |
| `redaction add` |  | transcript |  | `d` |
| `redaction list` |  | transcript |  | `D` |
| `redaction remove` |  | transcript |  | `u` |
| `redaction save` |  | transcript |  | `W` |
| `refresh` |  | changes, file, file-tree, history, home, node, project, project-tree, settings, sidebar-sessions, terminals, transcript, workspace |  | `gr` |
| `scroll down` |  | file, logs, settings, transcript | `<Down>` `j` |  |
| `scroll half-page-down` |  | add-project, changes, file, file-tree, history, home, logs, project-tree, session-dock, settings, sidebar-sessions, spawn, terminals, transcript, visual, workspace | `<C-d>` |  |
| `scroll half-page-up` |  | add-project, changes, file, file-tree, history, home, logs, project-tree, session-dock, settings, sidebar-sessions, spawn, terminals, transcript, visual, workspace | `<C-u>` |  |
| `scroll page-down` |  | add-project, changes, file, file-tree, history, home, logs, project-tree, session-dock, settings, spawn, terminals, transcript, visual, workspace | `<C-f>` (not session-dock) `<PageDown>` |  |
| `scroll page-up` |  | add-project, changes, file, file-tree, history, home, logs, project-tree, session-dock, settings, spawn, terminals, transcript, visual, workspace | `<C-b>` (not session-dock) `<PageUp>` |  |
| `scroll up` |  | file, logs, settings, transcript | `<Up>` `k` |  |
| `session info` |  | history, session-dock, transcript | `i` (history, past transcript) |  |
| `session kill` |  | home, sidebar-sessions, workspace |  | `dd` |
| `session load-more` |  | history |  | `m` |
| `session rename` |  | home, sidebar-sessions, workspace |  | `r` |
| `session resume` |  | history, transcript |  | `R` |
| `session spawn` |  | home, project-tree, sidebar-sessions, workspace |  | `s` |
| `settings` |  | changes, file, file-tree, history, home, logs, node, project, project-tree, settings, sidebar-sessions, terminals, transcript, visual, workspace |  | `g,` |
| `settings details` |  | settings | `i` |  |
| `settings log` |  | settings | `L` |  |
| `settings pair` |  | settings | `a` |  |
| `settings pin` |  | settings | `p` |  |
| `settings remove` |  | settings |  | `dd` |
| `settings sign` |  | settings | `s` |  |
| `settings sign-tui` |  | settings | `S` |  |
| `settings unpin` |  | settings | `P` |  |
| `sidebar narrower` |  | changes, file-tree, node, project, project-tree, sidebar-sessions, workspace | `<C-w><lt>` |  |
| `sidebar wider` |  | changes, file-tree, node, project, project-tree, sidebar-sessions, workspace | `<C-w>>` |  |
| `tab next` | `client.pane.tab.next` | changes, file-tree, history, home, logs, node, project, project-tree, session-dock, settings, sidebar-sessions, terminals, workspace | `<Right>` (session-dock) `gt` (not session-dock) |  |
| `tab prev` | `client.pane.tab.previous` | changes, file-tree, history, home, logs, node, project, project-tree, session-dock, settings, sidebar-sessions, terminals, workspace | `<Left>` (session-dock) `gT` (not session-dock) |  |
| `terminal kill` |  | terminals |  | `dd` |
| `terminal rename` |  | terminals |  | `r` |
| `terminal spawn` |  | terminals |  | `a` |
| `toggle diff-vs-target` |  | changes |  | `t` |
| `toggle hidden` |  | project-tree |  | `H` |
| `toggle left-sidebar` |  | changes, file, file-tree, history, home, logs, node, project, project-tree, sidebar-sessions, terminals, transcript, visual, workspace |  | `<Leader>o` |
| `toggle line-wrap` |  | file |  | `yow` |
| `toggle mouse` |  | changes, file, file-tree, history, home, logs, node, project, project-tree, settings, sidebar-sessions, terminals, transcript, visual, workspace |  |  |
| `toggle pin` |  | project-tree |  | `P` |
| `toggle right-sidebar` |  | changes, file, file-tree, history, home, logs, node, project, project-tree, sidebar-sessions, terminals, transcript, visual, workspace |  | `<Leader>e` |
| `toggle selection` |  | session-dock | `<Space>` |  |
| `toggle show-gone` |  | node, project, project-tree, workspace |  | `zx` |
| `toggle show-hidden` |  | node, project, project-tree, workspace |  | `z.` |
| `toggle verbose-transcript` |  | changes, file, file-tree, history, home, logs, node, project, project-tree, settings, sidebar-sessions, terminals, transcript, visual, workspace |  |  |
| `toggle workspace-only` |  | sidebar-sessions |  | `zw` |
| `transcript export` |  | history, transcript |  | `E` |
| `upgrade gateway` |  | changes, file, file-tree, history, home, logs, node, project, project-tree, settings, sidebar-sessions, terminals, transcript, visual, workspace |  |  |
| `upgrade node` |  | changes, file, file-tree, history, home, logs, node, project, project-tree, settings, sidebar-sessions, terminals, transcript, visual, workspace |  |  |
| `visual char` |  | transcript, visual | `v` |  |
| `visual line` |  | transcript, visual | `V` |  |
| `visual swap` |  | visual | `o` |  |
| `workspace change-target` |  | project-tree |  | `T` |
| `workspace force-remove` |  | project-tree |  | `D` |
| `workspace new` |  | project-tree |  | `a` |
| `workspace pick-target` |  | project-tree | `<C-t>` |  |
| `workspace remove` |  | project-tree |  | `dd` |
| `workspace rerun-setup` |  | project-tree |  | `S` |
<!-- keymap-commands:end -->

## Open One Session

Open the TUI on a single live session, in any terminal, next to the full TUI or
on its own:

```sh
argus session open feat-space-38
```

The argument is a session ID from `argus session list` or a session name. The
TUI stays on that session while it is resumed under the same agent session ID.
argus must already be running on this machine, as the local node or as servers
that `argus` started. The session's node must be online. Without a local node, the
command does not connect to a gateway, even with `--gateway` or `gateway.url`.

This TUI has no sidebars and cannot open other sessions. `<Esc>` (`back`) on the
session quits it, where the full TUI goes back to the session list.

## Export & View

You can export any past session to a self-contained `.argus` bundle. Open it
later without a running node, gateway, or config.

Export a session from **History**. The `.argus` file goes in the current working
directory.

View an exported session bundle:

```sh
argus view session.argus
```

`.argus` files hold the session's raw transcript, including full tool input and output.
Share them only with people you trust. To strip secrets first, view with `--redact`
and save a scrubbed copy.

```sh
argus view session.argus --redact
```
