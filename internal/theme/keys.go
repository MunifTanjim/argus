package theme

import "image/color"

// Client is a set of argus clients that read a key.
type Client uint8

const (
	// App is the Flutter app.
	App Client = 1 << iota
	// TUI is the terminal UI.
	TUI
)

// Key is one theme override key.
type Key struct {
	// Name is the dotted key: scope.name, or name for a core role.
	Name string
	// Default is the fallback, as documentation text.
	Default string
	// Meaning is what the key colors, as documentation text.
	Meaning string
	// Group is the heading of the docs table the key belongs to.
	Group string
	// DartField is the PaletteOverrides field of an App key.
	DartField string
	Clients   Client
	// AllowNone is true for a key that takes the value none: the item takes
	// no color of its own.
	AllowNone bool
}

// Keys lists every override key, in documentation order.
var Keys = []Key{
	{Name: "pink", Default: "50% `purple` + `red`", Meaning: "Hue for team 8 and for images in rendered markdown", Group: "Hues mixed from base colors", Clients: TUI},
	{Name: "teal", Default: "50% `aqua` + `green`, calc", Meaning: "Hue for web tool calls and team 6", Group: "Hues mixed from base colors", Clients: TUI},
	{Name: "indigo", Default: "50% `blue` + `purple`, calc", Meaning: "Hue for Task tool calls", Group: "Hues mixed from base colors", Clients: TUI},
	{Name: "canvas", Default: "`bg0`", Meaning: "Window background. The TUI uses the terminal background and cannot apply it.", Group: "Core roles", DartField: "canvas", Clients: App},
	{Name: "surface", Default: "`bg1`", Meaning: "Cards and panels", Group: "Core roles", DartField: "surface", Clients: App | TUI},
	{Name: "surface_raised", Default: "`bg2`", Meaning: "Raised surfaces, such as chips, code blocks, and selected rows", Group: "Core roles", DartField: "surfaceRaised", Clients: App | TUI},
	{Name: "line", Default: "`bg2`", Meaning: "Borders and separators", Group: "Core roles", DartField: "line", Clients: App | TUI},
	{Name: "text", Default: "`fg0`", Meaning: "Primary text. The TUI uses the terminal foreground and cannot apply it.", Group: "Core roles", DartField: "text", Clients: App},
	{Name: "text_secondary", Default: "`fg1`", Meaning: "Secondary text", Group: "Core roles", DartField: "textSecondary", Clients: App | TUI},
	{Name: "text_dim", Default: "`dim`", Meaning: "Dim text and labels", Group: "Core roles", DartField: "textDim", Clients: App | TUI},
	{Name: "text_faint", Default: "calc from `text_dim`", Meaning: "Text fainter than dim: dots and marks of queued and hidden items", Group: "Core roles", Clients: TUI},
	{Name: "quiet_title", Default: "calc", Meaning: "Title of idle, ended and discovered session cards", Group: "Core roles", Clients: TUI},
	{Name: "scrim", Default: "fixed dark overlay at 54% opacity", Meaning: "Overlay behind drawers. An override keeps the 54% opacity.", Group: "Core roles", DartField: "scrim", Clients: App},
	{Name: "accent", Default: "`aqua`", Meaning: "Active tab, focus, and primary actions. In the app, the accent setting of the user wins over the theme.", Group: "Core roles", DartField: "accent", Clients: App | TUI},
	{Name: "accent_foreground", Default: "calc: `canvas` or `text`", Meaning: "Text on an accent fill", Group: "Core roles", DartField: "onAccent", Clients: App | TUI},
	{Name: "link", Default: "`blue`", Meaning: "Links and info marks", Group: "Core roles", DartField: "link", Clients: App | TUI},
	{Name: "notice", Default: "`yellow`", Meaning: "Needs your attention but is not a problem, such as a session that needs input", Group: "Core roles", DartField: "notice", Clients: App},
	{Name: "success", Default: "`green`", Meaning: "Success marks", Group: "Core roles", DartField: "success", Clients: App | TUI},
	{Name: "warning", Default: "`yellow`", Meaning: "A problem to fix, such as a warning, a profile without a key, or high context use", Group: "Core roles", DartField: "warning", Clients: App | TUI},
	{Name: "alert", Default: "`orange`", Meaning: "A stronger warning, such as a changed device identity", Group: "Core roles", DartField: "alert", Clients: App},
	{Name: "error", Default: "`red`, calc", Meaning: "Errors", Group: "Core roles", DartField: "error", Clients: App | TUI},
	{Name: "error_surface", Default: "12% `bg0` + `red`", Meaning: "Background of error blocks", Group: "Core roles", DartField: "errorSurface", Clients: App},
	{Name: "destructive", Default: "`red`", Meaning: "Destructive buttons and actions", Group: "Core roles", DartField: "destructive", Clients: App},
	{Name: "busy", Default: "`yellow`", Meaning: "Work in progress, such as a running workspace setup", Group: "Core roles", DartField: "busy", Clients: App},
	{Name: "status.waiting", Default: "`blue`, calc", Meaning: "Mark of a session that waits for you", Group: "status.*", DartField: "waiting", Clients: App | TUI},
	{Name: "status.waiting_surface", Default: "10% `bg0` + `blue`", Meaning: "Fill of a waiting session card", Group: "status.*", DartField: "waitingSurface", Clients: App},
	{Name: "status.waiting_border", Default: "A: 45% `bg0` + `blue`. T: calc", Meaning: "Border of a waiting session card", Group: "status.*", DartField: "waitingBorder", Clients: App | TUI},
	{Name: "status.blocked", Default: "`yellow`, calc", Meaning: "Mark of a session that is blocked", Group: "status.*", DartField: "blocked", Clients: App | TUI},
	{Name: "status.blocked_surface", Default: "10% `bg0` + `yellow`", Meaning: "Fill of a blocked session card", Group: "status.*", DartField: "blockedSurface", Clients: App},
	{Name: "status.blocked_border", Default: "A: 45% `bg0` + `yellow`. T: calc", Meaning: "Border of a blocked session card", Group: "status.*", DartField: "blockedBorder", Clients: App | TUI},
	{Name: "status.working", Default: "`green`, calc", Meaning: "Mark of a session that is working", Group: "status.*", DartField: "working", Clients: App | TUI},
	{Name: "status.working_badge", Default: "`status.working`", Meaning: "Badge of a working session", Group: "status.*", DartField: "workingBadge", Clients: App | TUI},
	{Name: "status.idle", Default: "`dim`", Meaning: "Mark of an idle session", Group: "status.*", DartField: "idle", Clients: App},
	{Name: "status.dead", Default: "`red`", Meaning: "Mark of an ended or dead session", Group: "status.*", DartField: "dead", Clients: App},
	{Name: "task.completed", Default: "`aqua`", Meaning: "Icon of a completed task on the session tasks screen", Group: "task.*", DartField: "taskCompleted", Clients: App},
	{Name: "task.in_progress", Default: "`orange`", Meaning: "Icon of an in-progress task on the session tasks screen", Group: "task.*", DartField: "taskInProgress", Clients: App},
	{Name: "tool.read", Default: "`blue`", Meaning: "Mark for Read tool calls. The app also uses it for web tool calls.", Group: "tool.*", DartField: "toolRead", Clients: App | TUI},
	{Name: "tool.edit", Default: "`yellow`", Meaning: "Mark for Edit tool calls. The app also uses it for todo tool calls.", Group: "tool.*", DartField: "toolEdit", Clients: App | TUI},
	{Name: "tool.write", Default: "`green`", Meaning: "Mark for Write tool calls", Group: "tool.*", DartField: "toolWrite", Clients: App | TUI},
	{Name: "tool.shell", Default: "`orange`", Meaning: "Mark for shell tool calls. The app also uses it for Skill tool calls.", Group: "tool.*", DartField: "toolShell", Clients: App | TUI},
	{Name: "tool.search", Default: "`purple`", Meaning: "Mark for search tool calls", Group: "tool.*", DartField: "toolSearch", Clients: App | TUI},
	{Name: "tool.task", Default: "`indigo`", Meaning: "Mark for Task tool calls", Group: "tool.*", Clients: TUI},
	{Name: "tool.skill", Default: "`purple`", Meaning: "Mark for Skill tool calls", Group: "tool.*", Clients: TUI},
	{Name: "tool.web", Default: "`teal`", Meaning: "Mark for web tool calls", Group: "tool.*", Clients: TUI},
	{Name: "tool.other", Default: "`text_dim`", Meaning: "Mark for tool calls without their own color", Group: "tool.*", Clients: TUI},
	{Name: "diff.added", Default: "`green`", Meaning: "Added lines in a diff", Group: "diff.* and git.*", DartField: "diffAdd", Clients: App | TUI},
	{Name: "diff.added_surface", Default: "`diff.added` at 10% opacity", Meaning: "Background of added lines in a diff", Group: "diff.* and git.*", DartField: "diffAddSurface", Clients: App},
	{Name: "diff.removed", Default: "`red`", Meaning: "Removed lines in a diff", Group: "diff.* and git.*", DartField: "diffRemove", Clients: App | TUI},
	{Name: "diff.removed_surface", Default: "`diff.removed` at 10% opacity", Meaning: "Background of removed lines in a diff", Group: "diff.* and git.*", DartField: "diffRemoveSurface", Clients: App},
	{Name: "diff.hunk", Default: "`blue`", Meaning: "Hunk headers in a diff", Group: "diff.* and git.*", DartField: "diffHunk", Clients: App},
	{Name: "git.change_added", Default: "`green`", Meaning: "Added files in a change list", Group: "diff.* and git.*", DartField: "changeAdded", Clients: App},
	{Name: "git.change_modified", Default: "`yellow`", Meaning: "Modified files in a change list", Group: "diff.* and git.*", DartField: "changeModified", Clients: App},
	{Name: "git.change_deleted", Default: "`red`", Meaning: "Deleted files in a change list", Group: "diff.* and git.*", DartField: "changeDeleted", Clients: App},
	{Name: "git.change_renamed", Default: "`purple`", Meaning: "Renamed files in a change list", Group: "diff.* and git.*", DartField: "changeRenamed", Clients: App},
	{Name: "git.change_untracked", Default: "`blue`", Meaning: "Untracked files in a change list", Group: "diff.* and git.*", DartField: "changeUntracked", Clients: App},
	{Name: "git.commit_hash", Default: "`yellow`", Meaning: "Commit hashes", Group: "diff.* and git.*", DartField: "commitHash", Clients: App},
	{Name: "git.branch", Default: "`green`", Meaning: "Branch names", Group: "diff.* and git.*", Clients: TUI},
	{Name: "syntax.comment", Default: "`dim`", Meaning: "Code comments", Group: "syntax.*", DartField: "syntaxComment", Clients: App | TUI},
	{Name: "syntax.tag", Default: "`fg1`", Meaning: "Code tags and punctuation", Group: "syntax.*", DartField: "syntaxTag", Clients: App | TUI},
	{Name: "syntax.keyword", Default: "`purple`", Meaning: "Code keywords", Group: "syntax.*", DartField: "syntaxKeyword", Clients: App | TUI},
	{Name: "syntax.string", Default: "`green`", Meaning: "Code strings", Group: "syntax.*", DartField: "syntaxString", Clients: App | TUI},
	{Name: "syntax.number", Default: "`orange`", Meaning: "Code numbers", Group: "syntax.*", DartField: "syntaxNumber", Clients: App | TUI},
	{Name: "syntax.title", Default: "`yellow`", Meaning: "Code titles, such as type and function names", Group: "syntax.*", DartField: "syntaxTitle", Clients: App | TUI},
	{Name: "syntax.built_in", Default: "`aqua`", Meaning: "Code built-ins", Group: "syntax.*", DartField: "syntaxBuiltIn", Clients: App | TUI},
	{Name: "syntax.function", Default: "`blue`", Meaning: "Code function calls", Group: "syntax.*", DartField: "syntaxFunction", Clients: App | TUI},
	{Name: "syntax.variable", Default: "`red`", Meaning: "Code variables", Group: "syntax.*", DartField: "syntaxVariable", Clients: App | TUI},
	{Name: "syntax.meta", Default: "`orange`", Meaning: "Code preprocessor and meta lines", Group: "syntax.*", DartField: "syntaxMeta", Clients: App | TUI},
	{Name: "syntax.inline_code", Default: "calc from `syntax.string`", Meaning: "Inline code in prose", Group: "syntax.*", DartField: "inlineCode", Clients: App | TUI},
	{Name: "context.ok", Default: "`success`", Meaning: "Context meter when use is low", Group: "TUI groups", Clients: TUI},
	{Name: "context.warn", Default: "`warning`", Meaning: "Context meter when use is high", Group: "TUI groups", Clients: TUI},
	{Name: "context.critical", Default: "`error`", Meaning: "Context meter when the context is nearly full", Group: "TUI groups", Clients: TUI},
	{Name: "permission_mode.bypass", Default: "`red`", Meaning: "Mark of bypass permissions mode", Group: "TUI groups", Clients: TUI},
	{Name: "permission_mode.accept_edits", Default: "`purple`", Meaning: "Mark of accept edits mode", Group: "TUI groups", Clients: TUI},
	{Name: "permission_mode.plan", Default: "`green`", Meaning: "Mark of plan mode", Group: "TUI groups", Clients: TUI},
	{Name: "agent.claude", Default: "`orange`", Meaning: "Mark for Claude sessions", Group: "TUI groups", Clients: TUI},
	{Name: "agent.codex", Default: "`green`", Meaning: "Mark for Codex sessions", Group: "TUI groups", Clients: TUI},
	{Name: "agent.antigravity", Default: "`blue`", Meaning: "Mark for Antigravity sessions", Group: "TUI groups", Clients: TUI},
	{Name: "agent.opencode", Default: "`text` (terminal foreground)", Meaning: "Mark for OpenCode sessions", Group: "TUI groups", Clients: TUI},
	{Name: "agent.pi", Default: "`purple`", Meaning: "Mark for Pi sessions", Group: "TUI groups", Clients: TUI},
	{Name: "team.1", Default: "`blue`", Meaning: "Color of agent team number 1", Group: "TUI groups", Clients: TUI},
	{Name: "team.2", Default: "`green`", Meaning: "Color of agent team number 2", Group: "TUI groups", Clients: TUI},
	{Name: "team.3", Default: "`red`", Meaning: "Color of agent team number 3", Group: "TUI groups", Clients: TUI},
	{Name: "team.4", Default: "`yellow`", Meaning: "Color of agent team number 4", Group: "TUI groups", Clients: TUI},
	{Name: "team.5", Default: "`purple`", Meaning: "Color of agent team number 5", Group: "TUI groups", Clients: TUI},
	{Name: "team.6", Default: "`teal`", Meaning: "Color of agent team number 6", Group: "TUI groups", Clients: TUI},
	{Name: "team.7", Default: "`orange`", Meaning: "Color of agent team number 7", Group: "TUI groups", Clients: TUI},
	{Name: "team.8", Default: "`pink`", Meaning: "Color of agent team number 8", Group: "TUI groups", Clients: TUI},
	{Name: "search.highlight_background", Default: "`yellow`", Meaning: "Background of search matches", Group: "TUI groups", Clients: TUI},
	{Name: "search.highlight_foreground", Default: "calc: `canvas` or `text`", Meaning: "Text of search matches", Group: "TUI groups", Clients: TUI},
	{Name: "transcript.assistant_marker", Default: "`red`", Meaning: "Marker before assistant messages", Group: "TUI groups", Clients: TUI},
	{Name: "transcript.user_message_background", Default: "`surface`", Meaning: "Background of user messages", Group: "TUI groups", Clients: TUI},
	{Name: "focus", Default: "`accent`", Meaning: "Border and marks of the focused pane", Group: "TUI groups", Clients: TUI},
	{Name: "keycap.background", Default: "`surface_raised`", Meaning: "Fill of a keycap", Group: "App groups", DartField: "keycapFill", Clients: App},
	{Name: "keycap.border", Default: "`line`", Meaning: "Border of a keycap", Group: "App groups", DartField: "keycapBorder", Clients: App},
	{Name: "keycap.text", Default: "`text_secondary`", Meaning: "Text of a keycap", Group: "App groups", DartField: "keycapText", Clients: App},
	{Name: "keycap.armed_background", Default: "`accent`", Meaning: "Fill of an armed keycap", Group: "App groups", DartField: "keycapArmed", Clients: App},
	{Name: "keycap.armed_text", Default: "`accent_foreground`", Meaning: "Text of an armed keycap", Group: "App groups", DartField: "keycapArmedText", Clients: App},
	{Name: "terminal.cursor", Default: "`terminal_fg` at 50% opacity", Meaning: "Cursor of the terminal view", Group: "App groups", DartField: "terminalCursor", Clients: App},
	{Name: "terminal.selection", Default: "`terminal_fg` at 25% opacity", Meaning: "Selection of the terminal view", Group: "App groups", DartField: "terminalSelection", Clients: App},
	{Name: "transcript.cursor_background", Default: "`surface_raised`", Meaning: "Fill of the transcript item under the cursor. `none` keeps the item's own background and shows only the cursor bar.", Group: "Item keys", Clients: TUI, AllowNone: true},
	{Name: "session_card.background", Default: "`surface`", Meaning: "Session card fill", Group: "Item keys", DartField: "sessionCardBackground", Clients: App | TUI},
	{Name: "session_card.cursor_background", Default: "`surface_raised`", Meaning: "Fill of the session card under the cursor", Group: "Item keys", Clients: TUI},
}

var keyIndex = func() map[string]Key {
	m := make(map[string]Key, len(Keys))
	for _, k := range Keys {
		m[k.Name] = k
	}
	return m
}()

// LookupKey returns the key with the given dotted name.
func LookupKey(name string) (Key, bool) {
	k, ok := keyIndex[name]
	return k, ok
}

// None is the override value none: the item takes no color of its own. Only
// a key with AllowNone takes it. Check for it with IsNone.
var None color.Color = noneColor{}

type noneColor struct{}

func (noneColor) RGBA() (r, g, b, a uint32) { return 0, 0, 0, 0 }

// IsNone reports whether c is None.
func IsNone(c color.Color) bool { return c == None }

// Overrides holds the colors a theme sets itself, by dotted key name. A key
// that is not set means the theme does not override it.
type Overrides map[string]color.Color

// Get returns the override of the key name, or nil when the theme does not
// set it. It panics when name is not in Keys.
func (o Overrides) Get(name string) color.Color {
	if _, ok := LookupKey(name); !ok {
		panic("theme: unknown override key " + name)
	}
	return o[name]
}

// Or returns the override of the key name, or def when the theme does not
// set it. It panics when name is not in Keys.
func (o Overrides) Or(name string, def color.Color) color.Color {
	if c := o.Get(name); c != nil {
		return c
	}
	return def
}
