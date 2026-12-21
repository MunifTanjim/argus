# Themes

The TUI and the app share a set of themes. In the TUI, you can pick a theme,
add your own themes, and change single colors of any theme.

<div class="shot-row">
<figure><a href="/screenshots/theme-gruvbox.webp" target="_blank"><img src="/screenshots/theme-gruvbox.webp" alt="The TUI in Gruvbox dark" loading="lazy"></a><figcaption>gruvbox</figcaption></figure>
<figure><a href="/screenshots/theme-catppuccin.webp" target="_blank"><img src="/screenshots/theme-catppuccin.webp" alt="The TUI in Catppuccin Mocha" loading="lazy"></a><figcaption>catppuccin</figcaption></figure>
<figure><a href="/screenshots/theme-tokyo-night.webp" target="_blank"><img src="/screenshots/theme-tokyo-night.webp" alt="The TUI in Tokyo Night" loading="lazy"></a><figcaption>tokyo-night</figcaption></figure>
</div>

## Pick a theme

The TUI uses the colors of your terminal theme. At startup it asks the
terminal for its foreground, its background, and its 16 ANSI colors. Text is
always your terminal's foreground color.

First the TUI looks for a theme that matches the terminal's
foreground and background. The built-in themes are the app's: Gruvbox
(`gruvbox`), Catppuccin (`catppuccin`), Tokyo Night (`tokyo-night`), Nord
(`nord`), Solarized (`solarized`), and Kanagawa (`kanagawa`), each in a dark
and a light variant. When one matches, the TUI uses the app's colors for it,
except that text stays your terminal's foreground. Otherwise it builds its
colors from the terminal's colors. A terminal with fewer than 256 colors never
uses a built-in theme.

To force a theme, set `appearance.theme` to its id, such as
`tokyo-night`, in `init.lua`. The TUI picks the dark or light variant by the
terminal background. If the terminal reports no foreground or background
color, a forced theme is ignored and the plain fallback colors apply. To turn
matching off, set it to `derived`. See [argus.set](/getting-started/configuration#argusset).

```lua
argus.set("appearance.theme", "gruvbox")
```

When no built-in theme matches, the result depends on what the terminal
answers:

| Terminal answers | Result |
|---|---|
| Foreground, background, and all 16 ANSI colors | All colors come from your theme. |
| Foreground and background only | Text and surfaces come from your theme. Other colors use the terminal's ANSI colors. |
| No answer, fewer than 256 colors, or a foreground too close to the background | Only the terminal's ANSI colors. Dim text is faint, and cards have no background. |

When you change the terminal theme while the TUI runs, the TUI changes its
colors too. It asks the terminal again when the terminal reports a light or
dark change (mode 2031) and when the TUI window gets focus again.

Inside tmux, the TUI uses the colors that tmux reports. tmux 3.9 passes the
outer terminal's colors through. An older tmux can report its own default
colors in place of your terminal's colors.

## Theme files

To add or change themes, put YAML files in a `themes` directory next to
`init.lua`, for example `~/.config/argus/themes/`. The TUI reads every
`*.yaml` and `*.yml` file in that directory, in name order, when it starts.
To see a change to a file, restart the TUI. `--no-config` skips the
directory. The TUI ignores file names that start with `.`, such as editor
lock files.

Each file holds one list of entries. Each entry is one theme, with a `dark`
variant, a `light` variant, or both. The built-in themes use the same schema,
in
[`themes.yaml`](https://github.com/MunifTanjim/argus/blob/main/internal/theme/themes.yaml).

Put each color in quotes, for example `red: "#ff5f5f"`. YAML reads an
unquoted `#` as the start of a comment, so `red: #ff5f5f` has no value. The
TUI shows an error for a color with no value.

### Add a theme

To start, copy a built-in entry and change its colors. An `id` is kebab-case
(`a-z`, `0-9`, and `-`). It cannot be `auto` or `derived`. A new variant must
set every field below. `dart_name` is not necessary. `ansi` has two groups,
`normal` and `bright`. Each group sets `black`, `red`, `green`, `yellow`,
`blue`, `magenta`, `cyan`, and `white`.

```yaml
# ~/.config/argus/themes/mine.yaml
- id: mine
  overrides: # optional, for both variants
    syntax:
      comment: "#8b949e"
  dark:
    name: Mine
    bg0: "#101418" # canvas
    bg1: "#161b22" # cards
    bg2: "#21262d" # raised surfaces
    fg0: "#e6edf3"
    fg1: "#c9d1d9"
    dim: "#8b949e"
    red: "#ff7b72"
    orange: "#ffa657"
    yellow: "#e3b341"
    green: "#7ee787"
    aqua: "#76e3ea"
    blue: "#79c0ff"
    purple: "#d2a8ff"
    terminal_fg: "#e6edf3" # used to match the terminal in auto mode
    terminal_bg: "#101418"
    ansi:
      normal:
        black: "#484f58"
        red: "#ff7b72"
        green: "#3fb950"
        yellow: "#d29922"
        blue: "#58a6ff"
        magenta: "#bc8cff"
        cyan: "#39c5cf"
        white: "#b1bac4"
      bright:
        black: "#6e7681"
        red: "#ffa198"
        green: "#56d364"
        yellow: "#e3b341"
        blue: "#79c0ff"
        magenta: "#d2a8ff"
        cyan: "#56d4dd"
        white: "#ffffff"
    overrides: # optional, for this variant only
      surface_raised: "#2a313a"
  light:
    name: Mine Light
    # ... every field, as in the dark variant ...
```

```lua
argus.set("appearance.theme", "mine")
```

A custom theme works the same as a built-in theme. `appearance.theme`
accepts its `id`, and `auto` uses it when its `terminal_fg` and `terminal_bg`
match the terminal. If a custom theme and a built-in theme match equally,
`auto` uses the custom theme.

If you force a theme that has only one variant, the TUI uses that variant on
a dark or a light terminal.

### Change a built-in theme

An entry with the `id` of a built-in theme changes that theme. All of its
fields are optional. A variant block changes that variant. A field that the
block does not set keeps its built-in value. This rule also applies to each
of the 16 `ansi` colors. Top-level `overrides` change both variants.

```yaml
- id: gruvbox
  dark:
    red: "#ff5f5f"
    ansi:
      bright:
        red: "#ff5f5f"
    overrides:
      accent: "#83a598"
```

### Change every theme

Two special entries change other themes and add none. They can set only
`overrides`, at the top level for both variants, or in a `dark` or `light`
block for one variant.

| `id` | Changes |
|---|---|
| `_all` | Every theme: built-in, custom, and derived from the terminal |
| `_derived` | Only the theme that the TUI derives from the terminal |

```yaml
# Show only the cursor bar on the transcript item under the cursor.
- id: _all
  overrides:
    transcript:
      cursor_background: none
```

The overrides apply in this order. A later step wins.

1. The overrides of a built-in theme
2. `_all`
3. `_derived`, for the derived theme only
4. The top-level overrides of the theme's entry
5. The overrides of the variant block

On a derived theme, an override replaces the color that the TUI derives. The
colors that the TUI calculates from that color do not change.

### Errors

If a file is not valid, the TUI skips the full file. At start, a popup shows
every error in full, for example `theme: mine.yaml: ...`. The other files
still load. To check the files without the TUI, run `argus config validate`.
These problems make a file invalid:

- A YAML error or an unknown field
- More than one YAML document
- An `id` that is not kebab-case, or an `id` of `auto` or `derived`
- An `id` that starts with `_` and is not `_all` or `_derived`
- An `id` that an earlier entry already uses, also in an earlier file
- A new variant that does not set every field
- A field other than `overrides` in `_all` or `_derived`
- A color with no value, for example an unquoted `#rrggbb`

If a file did not load and `init.lua` sets `appearance.theme` to an id that
no loaded theme has, the TUI uses `auto`. It shows a warning, and the rest of
`init.lua` runs. If all files loaded, an unknown id is an
error.

## Overrides

A theme sets base colors. An `overrides` map sets single colors on top of
them. The app and the TUI read the same keys. The app reads only the
built-in themes.

Keys have three levels:

| Level | Examples | Fallback |
|---|---|---|
| Base | `bg1`, `blue`, `dim` | None. The theme must set them. |
| Role | `surface_raised`, `notice`, `status.waiting_border` | A base color, another role, or a calculation in the client |
| Item | `transcript.cursor_background` | One role |

An override on a role changes every element that uses the role. An override
on an item changes only that item. The client uses an override value as it is.
It does not apply its contrast rules to the value.

Key names use lower case letters, digits, and `_`. A key has at most one scope.
A scope groups related keys, such as `status` or `tool`. In YAML, write a
scoped key as a nested map. In this page, write it with a dot.

```yaml
overrides:
  surface: "#1e2030"
  accent: "#8aadf4"
  status:
    waiting_border: "#8aadf4"
  transcript:
    cursor_background: "#363a4f"
```

Every value is a `#rrggbb` color. Some keys also accept `none`, which removes
the color of the item. The `Meaning` column names these keys. An unknown key
or a bad value is an error, and the TUI shows the error at start.

Each client applies the overrides first. Then it computes the defaults marked
`calc` from the resolved roles. For example, a `surface` override changes the
surface that status marks use for their contrast.

A key whose default has opacity (`diff.added_surface`, `diff.removed_surface`,
`terminal.cursor`, `terminal.selection`, and `scrim`) applies the same opacity
to your value.

In the tables:

- The `Clients` column shows which client reads the key. A client ignores a
  key that it does not read.
- The TUI cannot apply `canvas` and `text`. It uses the terminal background
  and foreground.
- `calc` in the `Default` column means that the client computes the default.
- `A:` and `T:` give the default of the app and of the TUI when they differ.
- A mix such as 10% `bg0` + `blue` means 10% of the second color on the first
  color.

<!-- overrides:begin -->

### Hues mixed from base colors

| Key | Default | Clients | Meaning |
|---|---|---|---|
| `pink` | 50% `purple` + `red` | TUI | Hue for team 8 and for images in rendered markdown |
| `teal` | 50% `aqua` + `green`, calc | TUI | Hue for web tool calls and team 6 |
| `indigo` | 50% `blue` + `purple`, calc | TUI | Hue for Task tool calls |

### Core roles

| Key | Default | Clients | Meaning |
|---|---|---|---|
| `canvas` | `bg0` | App | Window background. The TUI uses the terminal background and cannot apply it. |
| `surface` | `bg1` | App, TUI | Cards and panels |
| `surface_raised` | `bg2` | App, TUI | Raised surfaces, such as chips, code blocks, and selected rows |
| `line` | `bg2` | App, TUI | Borders and separators |
| `text` | `fg0` | App | Primary text. The TUI uses the terminal foreground and cannot apply it. |
| `text_secondary` | `fg1` | App, TUI | Secondary text |
| `text_dim` | `dim` | App, TUI | Dim text and labels |
| `text_faint` | calc from `text_dim` | TUI | Text fainter than dim: dots and marks of queued and hidden items |
| `quiet_title` | calc | TUI | Title of idle, ended and discovered session cards |
| `scrim` | fixed dark overlay at 54% opacity | App | Overlay behind drawers. An override keeps the 54% opacity. |
| `accent` | `aqua` | App, TUI | Active tab, focus, and primary actions. In the app, the accent setting of the user wins over the theme. |
| `accent_foreground` | calc: `canvas` or `text` | App, TUI | Text on an accent fill |
| `link` | `blue` | App, TUI | Links and info marks |
| `notice` | `yellow` | App | Needs your attention but is not a problem, such as a session that needs input |
| `success` | `green` | App, TUI | Success marks |
| `warning` | `yellow` | App, TUI | A problem to fix, such as a warning, a profile without a key, or high context use |
| `alert` | `orange` | App | A stronger warning, such as a changed device identity |
| `error` | `red`, calc | App, TUI | Errors |
| `error_surface` | 12% `bg0` + `red` | App | Background of error blocks |
| `destructive` | `red` | App | Destructive buttons and actions |
| `busy` | `yellow` | App | Work in progress, such as a running workspace setup |

### status.*

| Key | Default | Clients | Meaning |
|---|---|---|---|
| `status.waiting` | `blue`, calc | App, TUI | Mark of a session that waits for you |
| `status.waiting_surface` | 10% `bg0` + `blue` | App | Fill of a waiting session card |
| `status.waiting_border` | A: 45% `bg0` + `blue`. T: calc | App, TUI | Border of a waiting session card |
| `status.blocked` | `yellow`, calc | App, TUI | Mark of a session that is blocked |
| `status.blocked_surface` | 10% `bg0` + `yellow` | App | Fill of a blocked session card |
| `status.blocked_border` | A: 45% `bg0` + `yellow`. T: calc | App, TUI | Border of a blocked session card |
| `status.working` | `green`, calc | App, TUI | Mark of a session that is working |
| `status.working_badge` | `status.working` | App, TUI | Badge of a working session |
| `status.idle` | `dim` | App | Mark of an idle session |
| `status.dead` | `red` | App | Mark of an ended or dead session |

### task.*

| Key | Default | Clients | Meaning |
|---|---|---|---|
| `task.completed` | `aqua` | App | Icon of a completed task on the session tasks screen |
| `task.in_progress` | `orange` | App | Icon of an in-progress task on the session tasks screen |

### tool.*

| Key | Default | Clients | Meaning |
|---|---|---|---|
| `tool.read` | `blue` | App, TUI | Mark for Read tool calls. The app also uses it for web tool calls. |
| `tool.edit` | `yellow` | App, TUI | Mark for Edit tool calls. The app also uses it for todo tool calls. |
| `tool.write` | `green` | App, TUI | Mark for Write tool calls |
| `tool.shell` | `orange` | App, TUI | Mark for shell tool calls. The app also uses it for Skill tool calls. |
| `tool.search` | `purple` | App, TUI | Mark for search tool calls |
| `tool.task` | `indigo` | TUI | Mark for Task tool calls |
| `tool.skill` | `purple` | TUI | Mark for Skill tool calls |
| `tool.web` | `teal` | TUI | Mark for web tool calls |
| `tool.other` | `text_dim` | TUI | Mark for tool calls without their own color |

### diff.* and git.*

| Key | Default | Clients | Meaning |
|---|---|---|---|
| `diff.added` | `green` | App, TUI | Added lines in a diff |
| `diff.added_surface` | `diff.added` at 10% opacity | App | Background of added lines in a diff |
| `diff.removed` | `red` | App, TUI | Removed lines in a diff |
| `diff.removed_surface` | `diff.removed` at 10% opacity | App | Background of removed lines in a diff |
| `diff.hunk` | `blue` | App | Hunk headers in a diff |
| `git.change_added` | `green` | App | Added files in a change list |
| `git.change_modified` | `yellow` | App | Modified files in a change list |
| `git.change_deleted` | `red` | App | Deleted files in a change list |
| `git.change_renamed` | `purple` | App | Renamed files in a change list |
| `git.change_untracked` | `blue` | App | Untracked files in a change list |
| `git.commit_hash` | `yellow` | App | Commit hashes |
| `git.branch` | `green` | TUI | Branch names |

### syntax.*

| Key | Default | Clients | Meaning |
|---|---|---|---|
| `syntax.comment` | `dim` | App, TUI | Code comments |
| `syntax.tag` | `fg1` | App, TUI | Code tags and punctuation |
| `syntax.keyword` | `purple` | App, TUI | Code keywords |
| `syntax.string` | `green` | App, TUI | Code strings |
| `syntax.number` | `orange` | App, TUI | Code numbers |
| `syntax.title` | `yellow` | App, TUI | Code titles, such as type and function names |
| `syntax.built_in` | `aqua` | App, TUI | Code built-ins |
| `syntax.function` | `blue` | App, TUI | Code function calls |
| `syntax.variable` | `red` | App, TUI | Code variables |
| `syntax.meta` | `orange` | App, TUI | Code preprocessor and meta lines |
| `syntax.inline_code` | calc from `syntax.string` | App, TUI | Inline code in prose |

### TUI groups

| Key | Default | Clients | Meaning |
|---|---|---|---|
| `context.ok` | `success` | TUI | Context meter when use is low |
| `context.warn` | `warning` | TUI | Context meter when use is high |
| `context.critical` | `error` | TUI | Context meter when the context is nearly full |
| `permission_mode.bypass` | `red` | TUI | Mark of bypass permissions mode |
| `permission_mode.accept_edits` | `purple` | TUI | Mark of accept edits mode |
| `permission_mode.plan` | `green` | TUI | Mark of plan mode |
| `agent.claude` | `orange` | TUI | Mark for Claude sessions |
| `agent.codex` | `green` | TUI | Mark for Codex sessions |
| `agent.antigravity` | `blue` | TUI | Mark for Antigravity sessions |
| `agent.opencode` | `text` (terminal foreground) | TUI | Mark for OpenCode sessions |
| `agent.pi` | `purple` | TUI | Mark for Pi sessions |
| `team.1` | `blue` | TUI | Color of agent team number 1 |
| `team.2` | `green` | TUI | Color of agent team number 2 |
| `team.3` | `red` | TUI | Color of agent team number 3 |
| `team.4` | `yellow` | TUI | Color of agent team number 4 |
| `team.5` | `purple` | TUI | Color of agent team number 5 |
| `team.6` | `teal` | TUI | Color of agent team number 6 |
| `team.7` | `orange` | TUI | Color of agent team number 7 |
| `team.8` | `pink` | TUI | Color of agent team number 8 |
| `search.highlight_background` | `yellow` | TUI | Background of search matches |
| `search.highlight_foreground` | calc: `canvas` or `text` | TUI | Text of search matches |
| `transcript.assistant_marker` | `red` | TUI | Marker before assistant messages |
| `transcript.user_message_background` | `surface` | TUI | Background of user messages |
| `focus` | `accent` | TUI | Border and marks of the focused pane |

### App groups

| Key | Default | Clients | Meaning |
|---|---|---|---|
| `keycap.background` | `surface_raised` | App | Fill of a keycap |
| `keycap.border` | `line` | App | Border of a keycap |
| `keycap.text` | `text_secondary` | App | Text of a keycap |
| `keycap.armed_background` | `accent` | App | Fill of an armed keycap |
| `keycap.armed_text` | `accent_foreground` | App | Text of an armed keycap |
| `terminal.cursor` | `terminal_fg` at 50% opacity | App | Cursor of the terminal view |
| `terminal.selection` | `terminal_fg` at 25% opacity | App | Selection of the terminal view |

### Item keys

| Key | Default | Clients | Meaning |
|---|---|---|---|
| `transcript.cursor_background` | `surface_raised` | TUI | Fill of the transcript item under the cursor. `none` keeps the item's own background and shows only the cursor bar. |
| `session_card.background` | `surface` | App, TUI | Session card fill |
| `session_card.cursor_background` | `surface_raised` | TUI | Fill of the session card under the cursor |

<!-- overrides:end -->
