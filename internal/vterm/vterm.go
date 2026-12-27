// Package vterm is a terminal screen built on libghostty-vt. It is the only
// package that imports the libghostty binding.
package vterm

import (
	"image/color"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"go.mitchellh.com/libghostty"
)

// CursorShape is the shape that the program on the screen gives the cursor.
type CursorShape int

const (
	CursorBlock CursorShape = iota
	CursorUnderline
	CursorBar
)

// Cursor is the program's cursor. X and Y count cells from the top left of
// the screen.
type Cursor struct {
	X, Y    int
	Visible bool
	Shape   CursorShape
	Blink   bool
	Color   *color.RGBA // nil unless the program set a color (OSC 12)
}

// Screen is one terminal screen. It is not safe for concurrent use.
//
// Write returns the screen's replies to queries in the output (device
// attributes, cursor position, colors), for the caller to send to the
// program. A Write never blocks.
type Screen struct {
	term   *libghostty.Terminal
	rs     *libghostty.RenderState
	ri     *libghostty.RenderStateRowIterator
	rc     *libghostty.RenderStateRowCells
	layout cellLayout
	onHold func(held bool)
	reply  []byte // the replies of the running Write

	// The user's terminal colors, for the program's color queries.
	scheme      libghostty.ColorScheme
	schemeKnown bool

	// rows is the last read of every row. It and cursor stay valid until the
	// next Write or Resize. A read builds again only the rows that the render
	// state marks dirty.
	rows    []string
	rowsOK  bool
	cursor  *Cursor
	bgColor libghostty.StyleColor // the last background-only color, and
	bgSGR   string                // its SGR parameters

	// Scratch space for row, kept to cut allocations.
	cells []cell
	text  []byte            // the text of every cell in the row
	sgrs  map[uint16]string // SGR parameters by style ID, for one row
}

type cell struct {
	start, end int    // the cell's text in Screen.text
	sgr        string // SGR parameters, empty for the default style
	link       string // hyperlink URI, empty without a link
	blank      bool   // a space or no text, in the default style, without a link
}

// New returns a cols×rows screen. Call Close to free it.
func New(cols, rows int) (*Screen, error) {
	term, err := libghostty.NewTerminal(libghostty.WithSize(uint16(cols), uint16(rows)))
	if err != nil {
		return nil, err
	}
	return setup(term)
}

// setup returns a screen on term and takes ownership of it.
func setup(term *libghostty.Terminal) (_ *Screen, err error) {
	s := &Screen{term: term}
	defer func() {
		if err != nil {
			s.Close()
		}
	}()
	if s.layout, err = cells(); err != nil {
		return nil, err
	}
	term.SetEffectRenderHold(func(_ *libghostty.Terminal, held bool) {
		if s.onHold != nil {
			s.onHold(held)
		}
	})
	term.SetEffectWritePty(func(_ *libghostty.Terminal, b []byte) {
		s.reply = append(s.reply, b...)
	})
	term.SetEffectColorScheme(func(*libghostty.Terminal) (libghostty.ColorScheme, bool) {
		return s.scheme, s.schemeKnown
	})
	// A blinking block, as in xterm, for programs that never set a cursor
	// style or that reset it with DECSCUSR 0.
	blink := true
	if err = s.term.SetDefaultCursorBlink(&blink); err != nil {
		return nil, err
	}
	// argus cannot show images, so the screen must not tell the program
	// that it can. A limit of zero turns the Kitty graphics protocol off.
	noImages := uint64(0)
	if err = s.term.SetKittyImageStorageLimit(&noImages); err != nil {
		return nil, err
	}
	if s.rs, err = libghostty.NewRenderState(); err != nil {
		return nil, err
	}
	if s.ri, err = libghostty.NewRenderStateRowIterator(); err != nil {
		return nil, err
	}
	if s.rc, err = libghostty.NewRenderStateRowCells(); err != nil {
		return nil, err
	}
	return s, nil
}

// Close frees the screen. It is safe to call more than once.
func (s *Screen) Close() {
	if s.rc != nil {
		s.rc.Close()
		s.rc = nil
	}
	if s.ri != nil {
		s.ri.Close()
		s.ri = nil
	}
	if s.rs != nil {
		s.rs.Close()
		s.rs = nil
	}
	if s.term != nil {
		s.term.Close()
		s.term = nil
	}
}

// closed reports whether Close ran. A closed screen ignores writes and reads
// as empty, so a stale copy of its owner cannot crash.
func (s *Screen) closed() bool { return s.rc == nil }

// Write feeds program output to the screen. It returns the replies to the
// queries in p, or nil.
func (s *Screen) Write(p []byte) []byte {
	if s.closed() {
		return nil
	}
	// The hold callback reads the screen during VTWrite, so it must not
	// see a cache from before this write.
	s.invalidate()
	s.reply = nil
	s.term.VTWrite(p)
	s.invalidate()
	reply := s.reply
	s.reply = nil
	return reply
}

// SetColors sets the colors that the screen reports to the program's
// queries: the default foreground and background (OSC 10 and 11) and the
// color scheme (CSI ? 996 n). A nil color reports nothing. If the scheme
// changed and the program asked for scheme reports (mode 2031), SetColors
// returns the report to send.
func (s *Screen) SetColors(fg, bg color.Color, dark bool) []byte {
	if s.closed() {
		return nil
	}
	_ = s.term.SetColorForeground(toRGB(fg))
	_ = s.term.SetColorBackground(toRGB(bg))
	scheme := libghostty.ColorSchemeLight
	if dark {
		scheme = libghostty.ColorSchemeDark
	}
	changed := bg != nil && (!s.schemeKnown || scheme != s.scheme)
	s.scheme, s.schemeKnown = scheme, bg != nil
	s.invalidate()
	if on, _ := s.term.Mode(libghostty.ModeReportColorScheme); !changed || !on {
		return nil
	}
	if dark {
		return []byte("\x1b[?997;1n")
	}
	return []byte("\x1b[?997;2n")
}

func toRGB(c color.Color) *libghostty.ColorRGB {
	if c == nil {
		return nil
	}
	r, g, b, _ := c.RGBA()
	return &libghostty.ColorRGB{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8)}
}

func (s *Screen) invalidate() { s.rowsOK, s.cursor = false, nil }

// Resize changes the screen size. A resize ends a synchronized update.
func (s *Screen) Resize(cols, rows int) {
	if !s.closed() {
		s.invalidate()
		_ = s.term.Resize(uint16(cols), uint16(rows), 0, 0)
		s.invalidate()
		// Drop a size report (mode 2048): the node's PTY resize already
		// tells the program.
		s.reply = nil
	}
}

// Size returns the screen size in cells.
func (s *Screen) Size() (cols, rows int) {
	if s.closed() {
		return 0, 0
	}
	c, _ := s.term.Cols()
	r, _ := s.term.Rows()
	return int(c), int(r)
}

// OnHold sets fn to run when a synchronized update starts (held is true) or
// ends. It runs inside Write, before the update changes the screen, so fn can
// save the last whole frame with Lines and Cursor.
func (s *Screen) OnHold(fn func(held bool)) { s.onHold = fn }

// Paste returns text encoded for the program's input. If the program turned
// on bracketed paste mode, the text goes between the paste markers. If not,
// newlines become carriage returns. Unsafe control bytes become spaces.
func (s *Screen) Paste(text string) []byte {
	if s.closed() {
		return nil
	}
	bracketed, _ := s.term.Mode(libghostty.ModeBracketedPaste)
	b, err := libghostty.PasteEncode([]byte(text), bracketed)
	if err != nil {
		return nil
	}
	return b
}

// Cursor returns the program's cursor.
func (s *Screen) Cursor() Cursor {
	if s.closed() {
		return Cursor{}
	}
	if s.cursor == nil {
		c := s.readCursor()
		s.cursor = &c
	}
	return *s.cursor
}

func (s *Screen) readCursor() Cursor {
	if s.rs.Update(s.term) != nil {
		return Cursor{}
	}
	rc, err := s.rs.Cursor()
	if err != nil {
		return Cursor{}
	}
	c := Cursor{
		X:       int(rc.ViewportX),
		Y:       int(rc.ViewportY),
		Visible: rc.Visible && rc.ViewportHasValue,
		Blink:   rc.Blinking,
	}
	if rgb, err := s.rs.ColorCursor(); err == nil && rgb != nil {
		c.Color = &color.RGBA{R: rgb.R, G: rgb.G, B: rgb.B, A: 0xff}
	}
	switch rc.VisualStyle {
	case libghostty.CursorStyleUnderline:
		c.Shape = CursorUnderline
	case libghostty.CursorStyleBar:
		c.Shape = CursorBar
	}
	return c
}

// Lines returns one line for each row of the screen. A line carries SGR
// escapes for its styles and OSC 8 escapes for its hyperlinks. It ends with
// a reset when its last cell is styled or linked. Blank cells in the default
// style at the end of a line are left out. The caller owns the returned slice.
func (s *Screen) Lines() []string {
	if s.closed() {
		return nil
	}
	if !s.rowsOK {
		s.readRows()
		s.rowsOK = true
	}
	return slices.Clone(s.rows)
}

func (s *Screen) readRows() {
	if s.rs.Update(s.term) != nil || s.rs.RowIterator(s.ri) != nil {
		s.rows = nil
		return
	}
	dirty, err := s.rs.Dirty()
	full := err != nil || dirty == libghostty.RenderStateDirtyFull
	lines := make([]string, 0, len(s.rows))
	for y := 0; s.ri.Next(); y++ {
		if d, err := s.ri.Dirty(); full || err != nil || d || y >= len(s.rows) {
			line, ok := s.row(y)
			lines = append(lines, line)
			if !ok {
				continue // stays dirty, so the next read tries again
			}
		} else {
			lines = append(lines, s.rows[y])
		}
		_ = s.ri.SetDirty(false)
	}
	_ = s.rs.SetDirty(libghostty.RenderStateDirtyFalse)
	s.rows = lines
}

// row builds row y of the current render state. ok is false when the row
// could not be read.
func (s *Screen) row(y int) (line string, ok bool) {
	s.cells, s.text = s.cells[:0], s.text[:0]
	if s.sgrs == nil {
		s.sgrs = map[uint16]string{}
	}
	// Style IDs belong to a page, and a row is always on one page.
	clear(s.sgrs)
	// One call reads the packed cells of the row. The row iterator is only
	// for the few cells that need more: grapheme clusters and new styles.
	view, err := s.ri.CellsRaw()
	if err != nil || s.ri.Cells(s.rc) != nil {
		return "", false
	}
	l := s.layout
	for x := range view.Len() {
		v := view.Cell(x).PackedValue()
		if w := libghostty.CellWide(l.wide.get(v)); w == libghostty.CellWideSpacerTail || w == libghostty.CellWideSpacerHead {
			continue
		}
		tag := libghostty.CellContentTag(l.tag.get(v))
		start := len(s.text)
		switch tag {
		case libghostty.CellContentCodepoint:
			if cp := rune(l.codepoint.get(v)); cp != 0 {
				s.text = utf8.AppendRune(s.text, cp)
			}
		case libghostty.CellContentCodepointGrapheme:
			if s.rc.Select(uint16(x)) == nil {
				s.text, _ = s.rc.AppendGraphemes(s.text)
			}
		}
		var sgr, link string
		// Style ID 0 is the default style, but a cell in it can still hold
		// a background color.
		if id := uint16(l.styleID.get(v)); id != 0 {
			sgr = s.styleSGR(id, x)
		} else {
			sgr = s.bgOnlyParams(tag, v)
		}
		if l.hyperlink.get(v) != 0 {
			link = s.linkAt(x, y)
		}
		text := s.text[start:]
		blank := sgr == "" && link == "" && (len(text) == 0 || string(text) == " ")
		if len(text) == 0 {
			s.text = append(s.text, ' ')
		}
		s.cells = append(s.cells, cell{start: start, end: len(s.text), sgr: sgr, link: link, blank: blank})
	}
	end := len(s.cells)
	for end > 0 && s.cells[end-1].blank {
		end--
	}

	var b strings.Builder
	b.Grow(len(s.text) + 16)
	cur, curLink := "", ""
	for _, c := range s.cells[:end] {
		if c.sgr != cur {
			switch {
			case c.sgr == "":
				b.WriteString("\x1b[0m")
			case cur == "":
				b.WriteString("\x1b[")
				b.WriteString(c.sgr)
				b.WriteString("m")
			default:
				b.WriteString("\x1b[0;")
				b.WriteString(c.sgr)
				b.WriteString("m")
			}
			cur = c.sgr
		}
		if c.link != curLink {
			b.WriteString("\x1b]8;;")
			b.WriteString(c.link)
			b.WriteString("\x1b\\")
			curLink = c.link
		}
		b.Write(s.text[c.start:c.end])
	}
	if curLink != "" {
		b.WriteString("\x1b]8;;\x1b\\")
	}
	if cur != "" {
		b.WriteString("\x1b[0m")
	}
	return b.String(), true
}

// styleSGR returns the SGR parameters of style id, used by the cell at
// column x of the current row.
func (s *Screen) styleSGR(id uint16, x int) string {
	sgr, ok := s.sgrs[id]
	if !ok {
		if s.rc.Select(uint16(x)) == nil {
			if st, err := s.rc.Style(); err == nil {
				sgr = sgrParams(st)
			}
		}
		s.sgrs[id] = sgr
	}
	return sgr
}

// linkAt returns the hyperlink URI of the cell at viewport column x and row
// y, or "" when the URI is not safe to write.
func (s *Screen) linkAt(x, y int) string {
	ref, err := s.term.GridRef(libghostty.Point{Tag: libghostty.PointTagViewport, X: uint16(x), Y: uint32(y)})
	if err != nil {
		return ""
	}
	uri, err := ref.HyperlinkURI()
	if err != nil || !safeURI(uri) {
		return ""
	}
	return uri
}

// safeURI reports whether uri can go inside an OSC 8 escape. Control
// characters (C0, DEL, C1) and invalid UTF-8 can end the escape early, and the
// rest of the URI then shows as text or reaches the user's terminal as a
// sequence.
func safeURI(uri string) bool {
	return utf8.ValidString(uri) && !strings.ContainsFunc(uri, unicode.IsControl)
}

// bgOnlyParams returns the SGR parameters of a cell that holds only a
// background color, or "" for any other cell. An erase with a background
// color set (for example, EL in neovim's cursor line) makes such cells.
func (s *Screen) bgOnlyParams(tag libghostty.CellContentTag, v uint64) string {
	l := s.layout
	var c libghostty.StyleColor
	switch tag {
	case libghostty.CellContentBgColorPalette:
		c = libghostty.StyleColor{Tag: libghostty.StyleColorPalette, Palette: uint8(l.palette.get(v))}
	case libghostty.CellContentBgColorRGB:
		rgb := libghostty.ColorRGB{R: uint8(l.r.get(v)), G: uint8(l.g.get(v)), B: uint8(l.b.get(v))}
		c = libghostty.StyleColor{Tag: libghostty.StyleColorRGB, RGB: rgb}
	default:
		return ""
	}
	// Erased cells come in runs of one color, so one entry saves most work.
	if c != s.bgColor || s.bgSGR == "" {
		s.bgColor, s.bgSGR = c, strings.Join(colorParams(c, 40, 100, "48"), ";")
	}
	return s.bgSGR
}

// sgrParams writes st as SGR parameters. Palette colors stay palette
// indexes, so the user's terminal theme applies to them.
func sgrParams(st *libghostty.Style) string {
	var p []string
	add := func(v ...string) { p = append(p, v...) }
	if st.Bold() {
		add("1")
	}
	if st.Faint() {
		add("2")
	}
	if st.Italic() {
		add("3")
	}
	switch st.Underline() {
	case libghostty.UnderlineSingle:
		add("4")
	case libghostty.UnderlineDouble:
		add("4:2")
	case libghostty.UnderlineCurly:
		add("4:3")
	case libghostty.UnderlineDotted:
		add("4:4")
	case libghostty.UnderlineDashed:
		add("4:5")
	}
	if st.Blink() {
		add("5")
	}
	if st.Inverse() {
		add("7")
	}
	if st.Invisible() {
		add("8")
	}
	if st.Strikethrough() {
		add("9")
	}
	if st.Overline() {
		add("53")
	}
	add(colorParams(st.FgColor(), 30, 90, "38")...)
	add(colorParams(st.BgColor(), 40, 100, "48")...)
	add(colorParams(st.UnderlineColor(), -1, -1, "58")...)
	return strings.Join(p, ";")
}

// colorParams writes c as SGR parameters. base and bright are the first codes
// of the 8 basic and 8 bright colors, or -1 when only the extended form exists.
func colorParams(c libghostty.StyleColor, base, bright int, extended string) []string {
	switch c.Tag {
	case libghostty.StyleColorPalette:
		n := int(c.Palette)
		switch {
		case base >= 0 && n < 8:
			return []string{strconv.Itoa(base + n)}
		case bright >= 0 && n < 16:
			return []string{strconv.Itoa(bright + n - 8)}
		}
		return []string{extended, "5", strconv.Itoa(n)}
	case libghostty.StyleColorRGB:
		return []string{extended, "2", strconv.Itoa(int(c.RGB.R)), strconv.Itoa(int(c.RGB.G)), strconv.Itoa(int(c.RGB.B))}
	}
	return nil
}
