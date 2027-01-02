package tui

import (
	"slices"
	"strings"
)

// helpKind is the help group that a command shows in.
type helpKind int

const (
	helpMove helpKind = iota
	helpAct
	helpPane
	helpGeneral
	// helpDock is the prompt dock's own keys, shown under a transcript.
	helpDock
)

// helpEntry is a command's help text. The order of helpEntries is the order
// of the rows in the help.
type helpEntry struct {
	name string
	kind helpKind
	text string
}

var helpEntries = []helpEntry{
	{"prev", helpMove, "move up"},
	{"next", helpMove, "move down"},
	{"scroll up", helpMove, "scroll up"},
	{"scroll down", helpMove, "scroll down"},
	{"cursor left", helpMove, "cursor left"},
	{"cursor right", helpMove, "cursor right"},
	{"cursor up", helpMove, "cursor up"},
	{"cursor down", helpMove, "cursor down"},
	{"cursor word-next", helpMove, "next word"},
	{"cursor word-prev", helpMove, "previous word"},
	{"cursor word-end", helpMove, "end of word"},
	{"cursor line-start", helpMove, "start of line"},
	{"cursor first-non-blank", helpMove, "first non-blank"},
	{"cursor line-end", helpMove, "end of line"},
	{"goto top", helpMove, "go to top"},
	{"goto bottom", helpMove, "go to bottom"},
	{"scroll half-page-up", helpMove, "half page up"},
	{"scroll half-page-down", helpMove, "half page down"},
	{"scroll page-up", helpMove, "page up"},
	{"scroll page-down", helpMove, "page down"},
	{"prev prompt", helpMove, "previous prompt"},
	{"next prompt", helpMove, "next prompt"},
	{"fold close", helpMove, "fold"},
	{"fold open", helpMove, "unfold"},
	{"prev diff-file", helpMove, "previous diff file"},
	{"next diff-file", helpMove, "next diff file"},
	{"tab prev", helpMove, "previous tab"},
	{"tab next", helpMove, "next tab"},

	{"open", helpAct, "open"},
	{"answer submit", helpAct, "submit answer"},
	{"toggle selection", helpAct, "toggle option"},
	{"answer note", helpAct, "add note to answer"},
	{"attach image", helpAct, "paste text or image"},
	{"focus transcript", helpAct, "go to transcript"},
	{"focus prompt", helpAct, "go to prompt"},
	{"back", helpAct, "back"},
	{"filter-projects", helpAct, "filter projects"},
	{"filter-sessions", helpAct, "filter sessions"},
	{"filter-directories", helpAct, "filter directories"},
	{"filter status-blocked", helpAct, "toggle blocked sessions"},
	{"filter status-waiting", helpAct, "toggle waiting sessions"},
	{"filter status-working", helpAct, "toggle working sessions"},
	{"filter status-clear", helpAct, "show all sessions"},
	{"cycle group-by", helpAct, "change session grouping"},
	{"toggle workspace-only", helpAct, "show this workspace only"},
	{"session spawn", helpAct, "spawn session"},
	{"open tmux-pane", helpAct, "go to tmux pane"},
	{"session rename", helpAct, "rename session"},
	{"session kill", helpAct, "kill session"},
	{"session resume", helpAct, "resume session"},
	{"session info", helpAct, "session info"},
	{"session load-more", helpAct, "load more sessions"},
	{"terminal spawn", helpAct, "new terminal"},
	{"terminal rename", helpAct, "rename terminal"},
	{"terminal kill", helpAct, "kill terminal"},
	{"copy", helpAct, "copy"},
	{"visual char", helpAct, "select text"},
	{"visual line", helpAct, "select lines"},
	{"visual swap", helpAct, "go to other end"},
	{"transcript export", helpAct, "export transcript"},
	{"redaction add", helpAct, "redact row"},
	{"redaction list", helpAct, "list redactions"},
	{"redaction remove", helpAct, "remove redaction"},
	{"redaction save", helpAct, "save redacted copy"},
	{"open live-screen", helpAct, "show live screen"},
	{"open tasks", helpAct, "show tasks"},
	{"open subagent", helpAct, "show subagents"},
	{"open shell", helpAct, "show shells"},
	{"open workspace", helpAct, "show workspace"},
	{"open workflow", helpAct, "show workflows"},
	{"hover", helpAct, "show row details"},
	{"toggle line-wrap", helpAct, "wrap long lines"},
	{"toggle diff-vs-target", helpAct, "toggle diff: uncommitted or vs target"},
	{"open setup-log", helpAct, "show setup log"},
	{"workspace new", helpAct, "new workspace"},
	{"workspace pick-target", helpAct, "pick target branch"},
	{"workspace change-target", helpAct, "change target branch"},
	{"workspace rerun-setup", helpAct, "rerun setup"},
	{"workspace remove", helpAct, "remove workspace"},
	{"workspace force-remove", helpAct, "force remove workspace"},
	{"project add", helpAct, "add project"},
	{"project rename", helpAct, "rename project"},
	{"project forget", helpAct, "forget project"},
	{"toggle pin", helpAct, "toggle pin"},
	{"toggle hidden", helpAct, "toggle hidden"},
	{"toggle show-hidden", helpAct, "show hidden projects"},
	{"toggle show-gone", helpAct, "show gone workspaces"},
	{"node wakelock", helpAct, "keep node awake"},
	{"node screen", helpAct, "open screen in browser"},
	{"settings sign", helpAct, "sign device"},
	{"settings sign-tui", helpAct, "sign this TUI"},
	{"settings pair", helpAct, "pair device"},
	{"settings remove", helpAct, "remove"},
	{"settings pin", helpAct, "pin"},
	{"settings unpin", helpAct, "unpin"},
	{"settings log", helpAct, "show log"},
	{"settings details", helpAct, "show details"},
	{"refresh", helpAct, "refresh"},

	{"focus left", helpPane, "go to left pane"},
	{"focus right", helpPane, "go to right pane"},
	{"focus up", helpPane, "go to pane above"},
	{"focus down", helpPane, "go to pane below"},
	{"focus next", helpPane, "go to next pane"},
	{"focus prev", helpPane, "go to previous pane"},
	{"toggle left-sidebar", helpPane, "toggle left sidebar"},
	{"toggle right-sidebar", helpPane, "toggle right sidebar"},
	{"sidebar wider", helpPane, "widen sidebar"},
	{"sidebar narrower", helpPane, "narrow sidebar"},

	{"open palette", helpGeneral, "open palette"},
	{"open home", helpGeneral, "go to Home"},
	{"settings", helpGeneral, "settings"},
	{"toggle mouse", helpGeneral, "toggle mouse"},
	{"toggle verbose-transcript", helpGeneral, "toggle verbose transcript"},
	{"upgrade node", helpGeneral, "upgrade node"},
	{"upgrade gateway", helpGeneral, "upgrade gateway"},
	{"help", helpGeneral, "show this help"},
	{"quit", helpGeneral, "quit"},
}

// helpTexts are the help texts that differ by section, keyed by section and
// then by command.
var helpTexts = map[string]map[string]string{
	"project-tree": {
		"open":          "open row",
		"fold open":     "unfold, or open",
		"back":          "clear filter",
		"tab prev":      "previous sidebar tab",
		"tab next":      "next sidebar tab",
		"session spawn": "spawn session",
	},
	"sidebar-sessions": {
		"open":     "open session",
		"back":     "cancel or go back",
		"tab prev": "previous sidebar tab",
		"tab next": "next sidebar tab",
	},
	"workspace": {"open": "open session", "back": "cancel or go back"},
	"home":      {"open": "open session", "back": "cancel or go back"},
	"file-tree": {
		"open":     "open file, or unfold",
		"back":     "go to main pane",
		"tab prev": "previous sidebar tab",
		"tab next": "next sidebar tab",
	},
	"changes": {
		"open":     "open diff",
		"back":     "cancel or go back",
		"tab prev": "previous sidebar tab",
		"tab next": "next sidebar tab",
	},
	"file":      {"back": "close file"},
	"terminals": {"open": "open terminal"},
	"transcript": {
		"open":       "open row detail",
		"fold close": "fold row",
		"fold open":  "unfold row",
	},
	"visual": {"back": "end selection", "copy": "copy selection"},
	"session-dock": {
		"prev":     "previous option",
		"next":     "next option",
		"tab prev": "previous question",
		"tab next": "next question",
		"back":     "back",
	},
	"history": {
		"filter-projects": "filter",
		"filter-sessions": "filter",
	},
	"spawn":       {"open": "select"},
	"add-project": {"open": "select"},
}

// helpTitles name the sections in the help.
var helpTitles = map[string]string{
	"project-tree":     "Projects",
	"sidebar-sessions": "Sessions",
	"workspace":        "Workspace",
	"project":          "Project",
	"node":             "Node",
	"file":             "File",
	"file-tree":        "Files",
	"changes":          "Changes",
	"home":             "Home",
	"history":          "History",
	"terminals":        "Terminals",
	"logs":             "Logs",
	"settings":         "Settings",
	"transcript":       "Transcript",
	"visual":           "Visual mode",
}

var helpIndex = func() map[string]int {
	out := make(map[string]int, len(helpEntries))
	for i, e := range helpEntries {
		out[e.name] = i
	}
	return out
}()

// helpTexter is a component whose help text for a command follows its state.
// ok is false to keep the usual text. An empty text leaves the command out,
// as it does nothing now.
type helpTexter interface {
	helpText(c *ctx, name string) (text string, ok bool)
}

// helpEntryFor is the help of name on section, and its place in
// helpEntries. A command with no entry shows its name, after all the others.
func helpEntryFor(section, name string) (helpEntry, int) {
	e, i := helpEntry{name: name, kind: helpAct, text: name}, len(helpEntries)
	if j, ok := helpIndex[name]; ok {
		e, i = helpEntries[j], j
	}
	if t, ok := helpTexts[section][name]; ok {
		e.text = t
	}
	return e, i
}

type helpRow struct {
	key  string
	desc string
}

type helpGroup struct {
	title string
	rows  []helpRow
}

// helpKeyList is the help's key column for b on section.
func (m model) helpKeyList(section string, b binding) string {
	return strings.Join(listedLabels(m.keymap().screenKeys(section), b), ", ")
}

// helpHasDock reports whether the help for section also lists the prompt
// dock's keys: on a transcript with the dock shown.
func (m model) helpHasDock(section string) bool {
	return (section == "transcript" || section == "visual") && m.dockShown()
}

// helpGroups are the keys of the focused section, grouped by what they do,
// then the user's mappings that apply there. A filter keeps the rows whose key
// or text has it.
func (m model) helpGroups() []helpGroup {
	section := m.screen()
	l := sectionLists[section]
	type sorted struct {
		idx int
		row helpRow
	}
	byKind := map[helpKind][]sorted{}
	seen := map[[2]string]bool{}
	comp, c := m.focusedComp(), &ctx{m: &m}
	add := func(sec string, b binding) {
		// A text input's key does nothing on the section's lists.
		if b.name == "" || seen[[2]string{sec, b.name}] || (sec == section && (textInputOnly(b.name) || !m.appliesInPane(b))) {
			return
		}
		seen[[2]string{sec, b.name}] = true
		keys := m.helpKeyList(sec, b)
		if keys == "" {
			return
		}
		e, idx := helpEntryFor(sec, b.name)
		if h, ok := comp.(helpTexter); ok && sec == section {
			if t, ok := h.helpText(c, b.name); ok {
				if t == "" {
					return
				}
				e.text = t
			}
		}
		if sec == "session-dock" {
			e.kind = helpDock
		}
		byKind[e.kind] = append(byKind[e.kind], sorted{idx, helpRow{key: keys, desc: e.text}})
	}
	// The keys that act in this pane now: no redaction keys outside argus
	// view --redact, and no pane moves that go nowhere, for example.
	focus := m.focusCommands()
	for _, b := range []binding{projectsKeys.Help, listKeys.Quit} {
		if m.offered(b) {
			focus = append(focus, b)
		}
	}
	for _, b := range slices.Concat(comp.commands(c), l.container, focus) {
		add(section, b)
	}
	if m.helpHasDock(section) {
		shared := bindingsOf(append(slices.Clone(sharedSessionKeys), paneKeys)...)
		for _, b := range sectionLists["session-dock"].own {
			if !offersKey(shared, b) {
				add("session-dock", b)
			}
		}
	}
	rows := func(ss []sorted) []helpRow {
		slices.SortStableFunc(ss, func(a, b sorted) int { return a.idx - b.idx })
		// A key shows once per group: the first command on it, as two
		// commands on one key (move and scroll) read as the same key.
		var out []helpRow
		for _, s := range ss {
			if !slices.ContainsFunc(out, func(r helpRow) bool { return r.key == s.row.key }) {
				out = append(out, s.row)
			}
		}
		return out
	}
	title := helpTitles[section]
	if title == "" {
		title = section
	}
	general := rows(byKind[helpGeneral])
	if len(l.focus) > 0 {
		general = append(general, helpRow{key: ":", desc: "run command by name"})
	}
	groups := []helpGroup{
		{"Move", rows(byKind[helpMove])},
		{title, rows(byKind[helpAct])},
		{"Prompt", rows(byKind[helpDock])},
		{"Panes", rows(byKind[helpPane])},
		{"General", general},
		{"Your mappings", m.mappingRows(section)},
	}
	return filterHelp(groups, m.helpFilter)
}

// mappingRows are the user's mappings with a desc and the init.lua bindings
// that apply on section: the global ones, then the section's.
func (m model) mappingRows(section string) []helpRow {
	var global, own []helpRow
	dock := m.helpHasDock(section)
	for _, d := range m.keymap().mappings {
		r := helpRow{key: keyLabel(d.seq.id()), desc: d.desc}
		switch {
		case d.section == "global":
			global = append(global, r)
		case d.section == section || (dock && d.section == "session-dock"):
			own = append(own, r)
		}
	}
	return append(global, own...)
}

// filterHelp drops the groups with no rows, and with a filter, the rows
// whose key and text do not have it. A group whose title has it keeps all of
// its rows.
func filterHelp(groups []helpGroup, filter string) []helpGroup {
	q := strings.TrimSpace(filter)
	var out []helpGroup
	for _, g := range groups {
		if q != "" && !containsFold(q, g.title) {
			g.rows = slices.DeleteFunc(slices.Clone(g.rows), func(r helpRow) bool {
				return !containsFold(q, r.desc, r.key)
			})
		}
		if len(g.rows) > 0 {
			out = append(out, g)
		}
	}
	return out
}
