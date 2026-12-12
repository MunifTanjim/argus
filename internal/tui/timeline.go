package tui

import (
	"strings"
)

// A group's member rows draw as a timeline, as the app's group sheet does
// (app/lib/ui/timeline_tile.dart): each row is two lines, the icon and label,
// then a dim subtitle under the label. A thin line in the icon column joins
// the icons; it breaks at each icon and stops under the last. A gap line
// between two rows carries the line on (see memberGap).

// timelineSlot is where a row sits in a timeline: the first row draws no line
// above its icon, the last none below.
type timelineSlot struct{ first, last bool }

// rowSlot is the slot of row r in its group, false outside a group. A group
// frame gives each of its rows the group's range (see frameRows); the live
// tail tool kept out of a fold has no group.
func rowSlot(r displayRow) (timelineSlot, bool) {
	if r.isControl() || r.group.key == "" {
		return timelineSlot{}, false
	}
	return timelineSlot{first: r.entry == r.group.first, last: r.entry == r.group.last}, true
}

// groupIndent is how far an expanded group's rows sit right of its head in a
// stream: the guide and a space.
const groupIndent = 2

// groupIndented reports whether row r is a member of an expanded group in a
// stream (the main one or a trace frame's), drawn behind the guide. A group
// frame's rows and the live tail are not.
func groupIndented(r displayRow) bool {
	_, ok := rowSlot(r)
	return ok && !r.group.inFrame
}

// groupGuide leads each line of an indented member row: the guide in the
// head's text column, then a space.
func groupGuide() string { return fgStyle(ColorBorder).Render("│") + " " }

// memberGap is the line between rows prev and r inside an expanded group: a
// blank line that carries the guide, so the group reads as one block. Between
// two members it carries the rail too, so the timeline's line runs on; after
// the head and before the foot it does not, as the line starts at the first
// icon and stops at the last. ok is false for any other pair.
func memberGap(prev, r displayRow) (line string, ok bool) {
	guided, ok := memberGapKind(prev, r)
	if !ok {
		return "", false
	}
	return memberGapLine(guided), true
}

// memberGapKind reports whether rows prev and r take a member gap, and
// whether it carries the group guide.
func memberGapKind(prev, r displayRow) (guided, ok bool) {
	_, prevMember := rowSlot(prev)
	_, member := rowSlot(r)
	if r.group.key == "" || r.group.key != prev.group.key {
		return false, false
	}
	switch {
	case prevMember && member:
		return groupIndented(r), true
	case prev.kind == groupHead && member, prevMember && r.kind == groupFoot:
		return false, true
	}
	return false, false
}

// memberGapLine draws a member gap: the gutter, the guide when guided, then
// the line in the icon column.
func memberGapLine(guided bool) string {
	line := strings.Repeat(" ", detailGutter)
	if guided {
		line += groupGuide()
	}
	return line + fgStyle(ColorBorder).Render("│")
}

// memberGaps draws each kind of member gap once per layout pass. With bodyW
// above 0, the lines are centered as centerBlock(l, containerW, bodyW).
type memberGaps struct {
	containerW, bodyW int
	lines             [2]string // plain, guided; "" until drawn
}

// at is the member gap between rows prev and r, if they take one.
func (g *memberGaps) at(prev, r displayRow) (string, bool) {
	guided, ok := memberGapKind(prev, r)
	if !ok {
		return "", false
	}
	i := 0
	if guided {
		i = 1
	}
	if g.lines[i] == "" {
		l := memberGapLine(guided)
		if g.bodyW > 0 {
			l = centerBlock(l, g.containerW, g.bodyW)
		}
		g.lines[i] = l
	}
	return g.lines[i], true
}

// timelineRail is the icon column on a line under a row's icon: the line, or
// a blank under the last row.
func timelineRail(slot timelineSlot) string {
	if slot.last {
		return " "
	}
	return fgStyle(ColorBorder).Render("│")
}

// timelineTile lays out a member row at iw cells: head (icon, label, marker)
// on line 1; the dim subtitle, cut to the width, on line 2 at the label
// column; then body, unindented, at the same column. The rail runs down the
// icon column of every line after the first.
func timelineTile(head, subtitle, body string, slot timelineSlot, iw int) string {
	lead := timelineRail(slot) + " "
	sub := ""
	if subtitle != "" {
		sub = truncateLine(StyleDim.Render(subtitle), max(iw-2, 1))
	}
	out := head + "\n" + lead + sub
	if body != "" {
		out += "\n" + indentBlock(body, lead)
	}
	return out
}

// timelineBody lays out an expanded member whose body starts with its
// subtitle: head on line 1, then body from line 2, the rail beside it.
func timelineBody(head, body string, slot timelineSlot) string {
	return head + "\n" + indentBlock(body, timelineRail(slot)+" ")
}

// firstTextLine is the first non-blank line of s, trimmed.
func firstTextLine(s string) string {
	l, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(l)
}
