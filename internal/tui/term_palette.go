package tui

import "image/color"

// termPalette is the terminal's own colors: the foreground, the background,
// and the 16 ANSI colors. A color the terminal did not report is nil.
type termPalette struct {
	fg, bg color.Color
	ansi   [16]color.Color
}

// set stores color c at a parseColorReply index.
func (p *termPalette) set(index int, c color.Color) {
	switch index {
	case replyFg:
		p.fg = c
	case replyBg:
		p.bg = c
	default:
		p.ansi[index] = c
	}
}

// hasFgBg reports whether the foreground and the background are known.
func (p termPalette) hasFgBg() bool {
	return p.fg != nil && p.bg != nil
}

// complete reports whether all 18 colors are known.
func (p termPalette) complete() bool {
	if !p.hasFgBg() {
		return false
	}
	for _, c := range p.ansi {
		if c == nil {
			return false
		}
	}
	return true
}

// equal reports whether p and q hold the same colors.
func (p termPalette) equal(q termPalette) bool {
	if !sameColor(p.fg, q.fg) || !sameColor(p.bg, q.bg) {
		return false
	}
	for i := range p.ansi {
		if !sameColor(p.ansi[i], q.ansi[i]) {
			return false
		}
	}
	return true
}

func sameColor(a, b color.Color) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	ar, ag, ab, aa := a.RGBA()
	br, bg, bb, ba := b.RGBA()
	return ar == br && ag == bg && ab == bb && aa == ba
}
