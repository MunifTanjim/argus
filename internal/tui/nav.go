package tui

import "strings"

// Shared list-navigation helpers: cursor bounds and viewport windowing, used by
// the session and history lists so the math lives in one place.

// cursorUp returns the cursor moved up one, clamped at 0.
func cursorUp(i int) int { return max(0, i-1) }

// cursorDown returns the cursor moved down one, clamped at the last index (n-1).
func cursorDown(i, n int) int { return min(max(0, n-1), i+1) }

// cursorBottom returns the last valid index for n items (0 when empty).
func cursorBottom(n int) int { return max(0, n-1) }

func cursorBy(i, d, n int) int { return max(0, min(i+d, n-1)) }

// windowScroll keeps prev, the first line shown last time, and slides only as
// far as needed to show [curStart, curEnd) in full.
func windowScroll(n, curStart, curEnd, avail, prev int) int {
	if avail <= 0 || n <= avail {
		return 0
	}
	scroll := prev
	if curEnd > scroll+avail {
		scroll = curEnd - avail
	}
	if curStart < scroll {
		scroll = curStart
	}
	return max(0, min(scroll, n-avail))
}

type itemLines struct {
	key   string // names the list in model.listScroll, so its scroll persists
	lines []string
	spans []rowSpan
	paint map[int]func() string // items addLazy reserved blank lines for
}

func (l *itemLines) add(item int, block string) { l.addRow(item, block, false) }

// addRow adds item. A lead item is a row that the cursor skips, such as an open
// section header: scrolling up to the next item shows it, as it shows text.
func (l *itemLines) addRow(item int, block string, lead bool) {
	start := len(l.lines)
	l.lines = append(l.lines, strings.Split(block, "\n")...)
	l.spans = append(l.spans, rowSpan{index: item, top: start, bottom: len(l.lines), lead: lead})
}

// addLazy adds item as n blank lines that window fills with paint's lines
// only when it shows them; with n < 1 it paints the item now. paint must
// return n lines.
func (l *itemLines) addLazy(item, n int, paint func() string) {
	if n < 1 {
		l.add(item, paint())
		return
	}
	if l.paint == nil {
		l.paint = map[int]func() string{}
	}
	l.paint[item] = paint
	l.add(item, strings.Repeat("\n", n-1))
}

func (l *itemLines) text(block string) { l.lines = append(l.lines, strings.Split(block, "\n")...) }

func (l itemLines) span(i int) rowSpan {
	for _, s := range l.spans {
		if s.index == i {
			return s
		}
	}
	return rowSpan{}
}

// leadTop returns the first line of the text and lead rows between item i and
// the item before it, such as a section header. Scrolling up to i shows as much
// of them as fits.
func (l itemLines) leadTop(i int) int {
	top := 0
	for _, s := range l.spans {
		if s.index == i {
			return top
		}
		if !s.lead {
			top = s.bottom
		}
	}
	return top
}

func (l itemLines) scroll(c *ctx, cursor, avail int) int {
	sp := l.span(cursor)
	start, end := sp.top, sp.bottom
	if avail > 0 {
		start = max(l.leadTop(cursor), min(start, end-avail))
	}
	var saved map[string]int
	if c != nil && c.m != nil {
		saved = c.m.listScroll
	}
	scroll := windowScroll(len(l.lines), start, end, avail, saved[l.key])
	if saved != nil {
		saved[l.key] = scroll
	}
	return scroll
}

// window keeps the cursor item in full view and records the rows it shows.
func (l itemLines) window(c *ctx, cursor, avail int) []string {
	scroll := l.scroll(c, cursor, avail)
	end := len(l.lines)
	if avail > 0 {
		end = min(end, scroll+avail)
	}
	for _, s := range l.spans {
		if p := l.paint[s.index]; p != nil && s.top < end && s.bottom > scroll {
			copy(l.lines[s.top:s.bottom], strings.Split(p(), "\n"))
		}
	}
	l.hitVisible(c, scroll, end)
	return l.lines[scroll:end]
}

// hitVisible records the rows of the items shown in lines [scroll, end).
func (l itemLines) hitVisible(c *ctx, scroll, end int) {
	for _, s := range l.spans {
		if top, bottom := max(s.top, scroll), min(s.bottom, end); top < bottom {
			c.hitRows(rowSpan{index: s.index, top: top - scroll, bottom: bottom - scroll})
		}
	}
}
