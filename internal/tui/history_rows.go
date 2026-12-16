package tui

import (
	"maps"
	"slices"
	"strings"
	"time"

	lipgloss "charm.land/lipgloss/v2"

	"github.com/MunifTanjim/argus/internal/session"
)

// The history lists (projects, sessions) share one row model: fold headers
// over groups of two-line rows.

type histRowKind int

const (
	histHeader histRowKind = iota
	histItem
)

// histRow is one row of a history list. item indexes the shown projects or
// sessions; group is the fold key of the row's group.
type histRow struct {
	kind  histRowKind
	group string
	label string
	count int
	item  int
}

// histGroup is a group of a history list's shown items under one header.
// hideHeader drops the header when the group is the list's only one.
type histGroup struct {
	key, label string
	items      []int
	hideHeader bool
}

// histRows lays out groups: each group's header, then its items unless the
// group is folded. A filter opens every group. A lone group with hideHeader
// set shows its items only.
func histRows(groups []histGroup, folded map[string]bool, filtering bool) []histRow {
	var rows []histRow
	for _, g := range groups {
		if len(g.items) == 0 {
			continue
		}
		header := len(groups) > 1 || !g.hideHeader
		if header {
			rows = append(rows, histRow{kind: histHeader, group: g.key, label: g.label, count: len(g.items)})
		}
		if header && folded[g.key] && !filtering {
			continue
		}
		for _, i := range g.items {
			rows = append(rows, histRow{kind: histItem, group: g.key, item: i})
		}
	}
	return rows
}

// histHeaderAt is the index of group's header in rows, or -1 when it has none.
func histHeaderAt(rows []histRow, group string) int {
	return slices.IndexFunc(rows, func(r histRow) bool { return r.kind == histHeader && r.group == group })
}

// histItemAt is the index of item's row in rows, or -1.
func histItemAt(rows []histRow, item int) int {
	return slices.IndexFunc(rows, func(r histRow) bool { return r.kind == histItem && r.item == item })
}

// histRowOf is the row of item, else of group's header, else -1.
func histRowOf(rows []histRow, item int, group string) int {
	if r := histItemAt(rows, item); r >= 0 {
		return r
	}
	if group == "" {
		return -1
	}
	return histHeaderAt(rows, group)
}

// histOpen reports whether group shows its rows: a filter opens every group.
func histOpen(group string, folded map[string]bool, filtering bool) bool {
	return filtering || !folded[group]
}

// histFirstItem is the index of the first item row, else 0.
func histFirstItem(rows []histRow) int {
	return max(slices.IndexFunc(rows, func(r histRow) bool { return r.kind == histItem }), 0)
}

// histFold folds or unfolds the group of rows[cursor]; folding moves the
// cursor to the group's header. A group with no header does not fold.
func histFold(rows []histRow, cursor int, folded map[string]bool, fold bool) (map[string]bool, int) {
	if cursor < 0 || cursor >= len(rows) {
		return folded, cursor
	}
	g := rows[cursor].group
	head := histHeaderAt(rows, g)
	if head < 0 || folded[g] == fold {
		return folded, cursor
	}
	return withFold(folded, g, fold), head
}

// withFold is folded with group set to fold, as a new map.
func withFold(folded map[string]bool, group string, fold bool) map[string]bool {
	out := maps.Clone(folded)
	if out == nil {
		out = map[string]bool{}
	}
	out[group] = fold
	return out
}

// historyRow draws a two-line list row w cells wide, gutter included: left
// with right right-aligned and dim, then sub dim. A selected row takes the
// transcript's raised fill and cursor bar on both lines.
func historyRow(left, right, sub string, sel, focused bool, w int) string {
	cw := max(w-2*detailGutter, 1)
	rw := lipgloss.Width(right)
	lw := cw
	if rw > 0 {
		lw = max(cw-rw-2, 1)
	}
	left = cutText(left, lw)
	line1 := left
	if rw > 0 {
		line1 = spaceBetween(left, StyleDim.Render(right), cw)
	}
	line2 := StyleDim.Render(cutText(sub, cw))
	return gutterBlock(line1+"\n"+line2, sel, focused, w)
}

// historyHeaderRow draws header row r w cells wide, gutter included.
func historyHeaderRow(r histRow, folded map[string]bool, filtering, sel, focused bool, w int) string {
	return gutterBlock(foldHeader("", r.label, !histOpen(r.group, folded, filtering), r.count, "", max(w-2*detailGutter, 1)), sel, focused, w)
}

// historyProjectRow draws project p as a history row: the label, " missing"
// when the folder is gone, and the age; then the session count and the path.
func historyProjectRow(p session.HistoryProject, sel, focused bool, w int) string {
	left := lipgloss.NewStyle().Foreground(ColorTextPrimary).Render(p.Label)
	if p.Missing {
		left += " " + lipgloss.NewStyle().Foreground(ColorContextWarn).Render("missing")
	}
	sub := plural(p.SessionCount, "session")
	if p.Cwd != "" {
		sub += " · " + shortenPath(p.Cwd)
	}
	return historyRow(left, relTime(p.LastActivity), sub, sel, focused, w)
}

// histNoDate heads the sessions whose time does not parse.
const histNoDate = "No date"

// sessionTime is s's last activity, local; ok is false when it does not parse.
func sessionTime(s session.HistorySession) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339, s.LastActivity)
	if err != nil {
		return time.Time{}, false
	}
	return t.Local(), true
}

// sessionGroups groups ss (newest first) by local day, labelled as of now,
// then the sessions with no readable time under "No date". A day's key is its
// date, so a fold outlives "Today" turning into "Yesterday".
func sessionGroups(ss []session.HistorySession, now time.Time) []histGroup {
	var groups []histGroup
	at := map[string]int{}
	var undated []int
	for i, s := range ss {
		t, ok := sessionTime(s)
		if !ok {
			undated = append(undated, i)
			continue
		}
		key := t.Format("2006-01-02")
		g, seen := at[key]
		if !seen {
			g = len(groups)
			at[key] = g
			groups = append(groups, histGroup{key: key, label: dayLabel(t, now)})
		}
		groups[g].items = append(groups[g].items, i)
	}
	if len(undated) > 0 {
		groups = append(groups, histGroup{key: histNoDate, label: histNoDate, items: undated})
	}
	return groups
}

// historySessionRow draws s as a history row: the title, else a dim “ and
// the first message, and the time; then the turns, the duration and, when the
// list holds more than one agent, the agent.
func historySessionRow(s session.HistorySession, showAgent, sel, focused bool, w int) string {
	text := lipgloss.NewStyle().Foreground(ColorTextPrimary)
	left := text.Render(historySessionTitle(s))
	if s.Title == "" && s.FirstMessage != "" {
		left = StyleDim.Render("“") + left
	}
	right := ""
	if t, ok := sessionTime(s); ok {
		right = hhmm(t)
	}
	var meta []string
	if s.TurnCount > 0 {
		meta = append(meta, plural(s.TurnCount, "turn"))
	}
	if d := compactDuration(s.DurationMs); d != "" {
		meta = append(meta, d)
	}
	if showAgent {
		if label, _ := agentLabel(s.Agent); label != "" {
			meta = append(meta, label)
		}
	}
	return historyRow(left, right, strings.Join(meta, " · "), sel, focused, w)
}

// oneLine is s with its runs of white space, line breaks included, as one
// space.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// historyRowPageStep is the half-page jump of a history row list rows high: a
// row and its gap take three lines.
func historyRowPageStep(rows int) int { return max(1, max(1, rows)/3/2) }
