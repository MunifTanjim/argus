package tui

import (
	"strconv"
	"strings"

	"github.com/MunifTanjim/argus/internal/config"
	"github.com/MunifTanjim/argus/internal/transcript"
)

// Display rows sit between entries and layout: a group of thinking/tool
// entries, as the node marked it, folds into a one-line summary, or unfolds
// between a head and a foot control row. Entries without a Group render
// unfolded.

type rowKind int

const (
	entryRow     rowKind = iota
	groupSummary         // a collapsed group
	groupHead            // the top control row of an expanded group
	groupFoot            // the bottom control row of an expanded group
)

// groupInfo describes a group: its key (the first entry's id), its [first,last]
// entry index range, and the node's summary from the last entry.
type groupInfo struct {
	key         string
	first, last int
	group       *transcript.Group
	inFrame     bool // the rows of a group frame, which lists the group alone
}

type displayRow struct {
	kind     rowKind
	entry    int // index into the entries, for entry rows
	group    groupInfo
	liveTail bool // the running tool kept out of its group's fold
}

func (r displayRow) isControl() bool { return r.kind != entryRow }

// rowRef is a row's identity across refreshes: the entry id for an entry row,
// the group key for a control row.
type rowRef struct {
	kind rowKind
	id   string
}

func rowID(es []transcript.Entry, r displayRow) rowRef {
	if r.kind == entryRow {
		return rowRef{id: es[r.entry].ID}
	}
	return rowRef{kind: r.kind, id: r.group.key}
}

// groupEnds maps the start index of each group to its last index. A Group whose
// range leaves the entries, overlaps the group before, or covers an entry that
// transcript.InGroup rejects is ignored.
func groupEnds(es []transcript.Entry) map[int]int {
	var ends map[int]int
	next := 0
	for j, e := range es {
		if e.Group == nil {
			continue
		}
		start := j - e.Group.Count + 1
		if e.Group.Count < 1 || start < 0 || start < next || !allGroupable(es[start:j+1]) {
			continue
		}
		if ends == nil {
			ends = map[int]int{}
		}
		ends[start] = j
		next = j + 1
	}
	return ends
}

func allGroupable(es []transcript.Entry) bool {
	for _, e := range es {
		if !transcript.InGroup(e) {
			return false
		}
	}
	return true
}

// groupKeyAt is the key of the group that starts at es[i]: its first entry's
// id, or its index when the entry has none.
func groupKeyAt(es []transcript.Entry, i int) string {
	if es[i].ID != "" {
		return es[i].ID
	}
	return "#" + strconv.Itoa(i)
}

// groupEntries is the entries of group key in es, by the grouping buildRows
// folds.
func groupEntries(es []transcript.Entry, key string) ([]transcript.Entry, bool) {
	for start, last := range groupEnds(es) {
		if groupKeyAt(es, start) == key {
			return es[start : last+1], true
		}
	}
	return nil, false
}

// buildRows folds each group the node marked. When live (the session is
// working), the newest group's last tool stays out of its fold, so what runs
// now is in view.
func buildRows(es []transcript.Entry, verbose bool, overrides map[string]bool, live bool) []displayRow {
	ends := groupEnds(es)
	rows := make([]displayRow, 0, len(es))
	for i := 0; i < len(es); {
		last, ok := ends[i]
		if !ok {
			rows = append(rows, displayRow{kind: entryRow, entry: i})
			i++
			continue
		}
		g := groupInfo{key: groupKeyAt(es, i), first: i, last: last, group: es[last].Group}
		i = last + 1
		expanded, ok := overrides[g.key]
		if !ok {
			expanded = verbose
		}
		if !expanded && live && g.last == len(es)-1 && es[g.last].IsToolCall() {
			if g.last > g.first {
				older := g
				older.last--
				rows = append(rows, displayRow{kind: groupSummary, group: older})
			}
			rows = append(rows, displayRow{kind: entryRow, entry: g.last, liveTail: true})
			continue
		}
		if !expanded {
			rows = append(rows, displayRow{kind: groupSummary, group: g})
			continue
		}
		rows = append(rows, displayRow{kind: groupHead, group: g})
		for j := g.first; j <= g.last; j++ {
			rows = append(rows, displayRow{kind: entryRow, entry: j, group: g})
		}
		rows = append(rows, displayRow{kind: groupFoot, group: g})
	}
	return rows
}

// rowIndexOf finds the row with identity ref. A control row of a group that
// changed state, or an entry now folded into a group, resolves to the group's
// summary or head.
func rowIndexOf(es []transcript.Entry, rows []displayRow, ref rowRef) int {
	if ref.id == "" {
		return -1
	}
	for i, r := range rows {
		if rowID(es, r) == ref {
			return i
		}
	}
	if ref.kind != entryRow {
		return groupRowIndex(rows, ref.id)
	}
	for j, e := range es {
		if e.ID != ref.id {
			continue
		}
		for i, r := range rows {
			if (r.kind == groupSummary || r.kind == groupHead) && r.group.first <= j && j <= r.group.last {
				return i
			}
		}
	}
	return -1
}

// restoreRowCursor resolves a cursor after its rows changed: the last row when
// toLast, else the row with identity ref, else cur clamped to the rows.
func restoreRowCursor(es []transcript.Entry, rows []displayRow, ref rowRef, cur int, toLast bool) int {
	if toLast && len(rows) > 0 {
		return len(rows) - 1
	}
	if i := rowIndexOf(es, rows, ref); i >= 0 {
		return i
	}
	return max(0, min(cur, len(rows)-1))
}

// groupRowIndex finds the summary (collapsed) or head (expanded) row of group key.
func groupRowIndex(rows []displayRow, key string) int {
	for i, r := range rows {
		if (r.kind == groupSummary || r.kind == groupHead) && r.group.key == key {
			return i
		}
	}
	return -1
}

// groupKindIcon renders the icon of a Group.CountByKind kind, dim like the
// rest of the summary row, as the app's group toggle draws it.
func groupKindIcon(kind string) string {
	switch kind {
	case transcript.GroupKindThinking:
		return StyleDim.Render(Icon.Thinking.Glyph)
	case transcript.GroupKindFailed:
		return StyleDim.Render(Icon.Tool.Err.Glyph)
	}
	return StyleDim.Render(categoryIcon(transcript.GroupKindCategory(kind)).Glyph)
}

// groupText renders a group's summary: the node's words, or an icon and count
// per kind.
func groupText(g groupInfo, style config.GroupSummaryStyle) string {
	if g.group == nil {
		return ""
	}
	if style == config.GroupSummaryIcons {
		parts := make([]string, 0, len(g.group.CountByKind))
		for _, kc := range g.group.CountByKind {
			n := strconv.Itoa(kc.Count)
			// Thinking shows its time, when known, in place of its count.
			if kc.Kind == transcript.GroupKindThinking && g.group.ThinkingDuration > 0 {
				n = transcript.Seconds(g.group.ThinkingDuration)
			}
			parts = append(parts, groupKindIcon(kc.Kind)+StyleDim.Render(" "+n))
		}
		return strings.Join(parts, StyleDim.Render(" · "))
	}
	if g.group.Summary != "" {
		return StyleDim.Render(g.group.Summary)
	}
	// An older node sends no words for a group of thinking alone.
	return groupKindIcon(transcript.GroupKindThinking) + StyleDim.Render(" "+strconv.Itoa(g.group.Count))
}

// controlText is a control row at w cells: the summary with its marker at the
// right end; the foot repeats the head with ⌃ in place of ⌄.
func controlText(r displayRow, style config.GroupSummaryStyle, w int) string {
	switch r.kind {
	case groupSummary:
		return withMarker(groupText(r.group, style), rowMarker(false), w)
	case groupFoot:
		return withMarker(groupText(r.group, style), StyleDim.Render(collapseMarker), w)
	}
	return withMarker(groupText(r.group, style), rowMarker(true), w)
}

// collapseMarker ends an expanded group's foot row.
const collapseMarker = "⌃"

func controlBlock(r displayRow, style config.GroupSummaryStyle, selected, focused, fill bool, width, fillW int) string {
	return cursorGutter(controlText(r, style, max(width-detailGutter, 10)), selected, focused, fill, fillW)
}
