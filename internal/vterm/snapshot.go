package vterm

import (
	"bytes"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"go.mitchellh.com/libghostty"
)

// FromSnapshot returns a screen decoded from a libghostty snapshot
// (GHOSTSNP), at the snapshot's size. Call Close to free it.
func FromSnapshot(data []byte) (*Screen, error) {
	d, err := libghostty.NewSnapshotDecoderBytes(data)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	term, err := d.Decode()
	if err != nil {
		return nil, err
	}
	return setup(term)
}

// MouseTracking reports whether the program turned on a mouse tracking mode.
func (s *Screen) MouseTracking() bool {
	if s.closed() {
		return false
	}
	on, err := s.term.MouseTracking()
	return err == nil && on
}

// FocusReporting reports whether the program turned on focus reporting (DEC
// mode 1004).
func (s *Screen) FocusReporting() bool {
	if s.closed() {
		return false
	}
	on, err := s.term.Mode(libghostty.ModeFocusEvent)
	return err == nil && on
}

// AltScreen reports whether the screen shows the alternate screen, which DEC
// modes 1049, 1047, and 47 enter.
func (s *Screen) AltScreen() bool {
	if s.closed() {
		return false
	}
	scr, err := s.term.ActiveScreen()
	return err == nil && scr == libghostty.ScreenAlternate
}

// ModesReset turns off the modes that a program can leave on and that change
// what a terminal sends or how it shows the cursor: mouse tracking in each
// mode and format, focus events, bracketed paste, synchronized output, the
// Kitty keyboard flags, modifyOtherKeys, and application cursor keys and
// keypad. It gives back the default cursor shape, shows the cursor, and
// resets the style. It leaves the screen as it is.
const ModesReset = "\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1005l\x1b[?1006l\x1b[?1015l\x1b[?1016l" +
	"\x1b[?1004l\x1b[?2004l\x1b[?2026l" +
	"\x1b[=0;1u\x1b[>4m" +
	"\x1b[?1l\x1b>" +
	"\x1b[0 q\x1b[?25h\x1b[0m"

// SoftReset prepares a terminal for Replay as a full reset (ESC c) does, but
// it keeps the terminal on the screen it shows, the main or the alternate
// one: a soft reset (DECSTR), ModesReset, autowrap on, and a clear.
const SoftReset = "\x1b[!p" + ModesReset + "\x1b[?7h\x1b[H\x1b[2J"

// Replay returns escape sequences that rebuild the screen in a terminal of
// the same size, after a full reset (ESC c) or SoftReset: the terminal modes,
// the cells with their styles, the cursor position, the pen style, and the
// cursor style. Scrollback is left out.
//
// Replay returns nil on an error: the viewer then starts blank and shows the
// output after it, which is better than ending the view.
func (s *Screen) Replay() []byte {
	if s.closed() {
		return nil
	}
	cols, rows := s.Size()
	if cols == 0 || rows == 0 {
		return nil
	}
	// A selection of the active area keeps the scrollback out. The formatter
	// copies the selection, so the borrowed refs only need to last until
	// NewFormatter returns.
	start, err := s.term.GridRef(libghostty.Point{Tag: libghostty.PointTagActive})
	if err != nil {
		return nil
	}
	end, err := s.term.GridRef(libghostty.Point{Tag: libghostty.PointTagActive, X: uint16(cols - 1), Y: uint32(rows - 1)})
	if err != nil {
		return nil
	}
	// The extras put the modes (the alternate screen among them) before the
	// cells and the cursor position after them. The palette and the working
	// directory belong to the viewer's terminal, not to the screen.
	f, err := libghostty.NewFormatter(s.term,
		libghostty.WithFormatterFormat(libghostty.FormatterFormatVT),
		libghostty.WithFormatterSelection(&libghostty.Selection{Start: *start, End: *end}),
		libghostty.WithFormatterExtras(libghostty.FormatterExtrasAll&^(libghostty.FormatterExtraPalette|libghostty.FormatterExtraPwd)),
	)
	if err != nil {
		return nil
	}
	defer f.Close()
	b, err := f.Format()
	if err != nil {
		return nil
	}
	// The formatter has no extra for the cursor style.
	return append(b, cursorStyle(s.Cursor())...)
}

// cursorStyle returns the DECSCUSR sequence for c's shape, or nothing for
// the default blinking block, so the viewer's own default stays.
func cursorStyle(c Cursor) string {
	n := 1
	switch c.Shape {
	case CursorUnderline:
		n = 3
	case CursorBar:
		n = 5
	}
	if !c.Blink {
		n++
	}
	if n == 1 {
		return ""
	}
	return "\x1b[" + strconv.Itoa(n) + " q"
}

// Frame returns a full redraw of the screen into a terminal of cols×rows:
// a clear, then the top-left region of the screen, cropped or padded with
// blanks, then the cursor, shown only when it is inside the region.
func (s *Screen) Frame(cols, rows int) []byte {
	if s.closed() || cols <= 0 || rows <= 0 {
		return nil
	}
	var b bytes.Buffer
	// Reset the style first, so the clear uses the default background.
	b.WriteString("\x1b[0m\x1b[H\x1b[2J")
	// Lines closes the styles and links of each line, so the rows and the
	// cursor below start from the default style.
	for y, line := range s.Lines() {
		if y >= rows {
			break
		}
		if line == "" {
			continue
		}
		b.WriteString("\x1b[")
		b.WriteString(strconv.Itoa(y + 1))
		b.WriteString("H")
		cut := ansi.Truncate(line, cols, "")
		b.WriteString(cut)
		if cut != line && strings.Contains(cut, "\x1b") {
			// The cut can drop the link end and the reset of the line.
			b.WriteString("\x1b]8;;\x1b\\\x1b[0m")
		}
	}
	c := s.Cursor()
	if c.Visible && c.X < cols && c.Y < rows {
		b.WriteString("\x1b[")
		b.WriteString(strconv.Itoa(c.Y + 1))
		b.WriteString(";")
		b.WriteString(strconv.Itoa(c.X + 1))
		b.WriteString("H\x1b[?25h")
	} else {
		b.WriteString("\x1b[?25l")
	}
	return b.Bytes()
}
