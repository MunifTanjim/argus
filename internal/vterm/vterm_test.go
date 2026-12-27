package vterm

import (
	"image/color"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.mitchellh.com/libghostty"
)

func newScreen(t testing.TB, cols, rows int) *Screen {
	t.Helper()
	s, err := New(cols, rows)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(s.Close)
	return s
}

func write(s *Screen, text string) { s.Write([]byte(text)) }

func spaces(n int) string { return strings.Repeat(" ", n) }

func TestLinesHasOneLineForEachRow(t *testing.T) {
	s := newScreen(t, 20, 4)
	write(s, "hi\r\nthere")
	got := s.Lines()
	want := []string{"hi", "there", "", ""}
	if len(got) != len(want) {
		t.Fatalf("Lines() = %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestLinesWritesSGRForStyles(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"bold green", "hi \x1b[1;32mgreen\x1b[0m", "hi \x1b[1;32mgreen\x1b[0m"},
		{"bright palette", "\x1b[91mx\x1b[0m", "\x1b[91mx\x1b[0m"},
		{"256 palette", "\x1b[38;5;208mx\x1b[0m", "\x1b[38;5;208mx\x1b[0m"},
		{"rgb", "\x1b[38;2;1;2;3mx\x1b[0m", "\x1b[38;2;1;2;3mx\x1b[0m"},
		{"background", "\x1b[44mx\x1b[0m", "\x1b[44mx\x1b[0m"},
		{"bright background", "\x1b[104mx\x1b[0m", "\x1b[104mx\x1b[0m"},
		{"attributes", "\x1b[2;3;5;7;8;9;53mx\x1b[0m", "\x1b[2;3;5;7;8;9;53mx\x1b[0m"},
		{"underline styles", "\x1b[4mx\x1b[4:3my\x1b[0m", "\x1b[4mx\x1b[0;4:3my\x1b[0m"},
		{"underline color", "\x1b[4;58;5;1mx\x1b[0m", "\x1b[4;58;5;1mx\x1b[0m"},
		{"style change", "\x1b[31ma\x1b[32mb\x1b[0mc", "\x1b[31ma\x1b[0;32mb\x1b[0mc"},
		{"styled blanks stay", "\x1b[44m  \x1b[0m", "\x1b[44m  \x1b[0m"},
		{"style to the end", "\x1b[31mred", "\x1b[31mred\x1b[0m"},
		{"erase keeps palette background", "ab\x1b[44m\x1b[K\x1b[0m", "ab\x1b[44m" + spaces(18) + "\x1b[0m"},
		{"erase keeps rgb background", "\x1b[48;2;1;2;3m\x1b[K\x1b[0m", "\x1b[48;2;1;2;3m" + spaces(20) + "\x1b[0m"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newScreen(t, 20, 2)
			write(s, tc.in)
			if got := s.Lines()[0]; got != tc.want {
				t.Errorf("line = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestLinesKeepsWideCharactersOnce(t *testing.T) {
	s := newScreen(t, 10, 1)
	write(s, "a世b")
	if got := s.Lines()[0]; got != "a世b" {
		t.Errorf("line = %q, want %q", got, "a世b")
	}
}

func TestLinesKeepsInnerBlanks(t *testing.T) {
	s := newScreen(t, 10, 1)
	write(s, "a\x1b[5Gb")
	if got := s.Lines()[0]; got != "a   b" {
		t.Errorf("line = %q, want %q", got, "a   b")
	}
}

func TestCursorFollowsTheProgram(t *testing.T) {
	s := newScreen(t, 20, 4)
	write(s, "ab\r\nc")
	c := s.Cursor()
	if c.X != 1 || c.Y != 1 || !c.Visible {
		t.Errorf("cursor = %+v, want X=1 Y=1 visible", c)
	}

	write(s, "\x1b[?25l")
	if s.Cursor().Visible {
		t.Error("cursor visible after DECTCEM reset")
	}
	write(s, "\x1b[?25h")
	if !s.Cursor().Visible {
		t.Error("cursor hidden after DECTCEM set")
	}
}

func TestCursorShapeAndBlink(t *testing.T) {
	cases := []struct {
		seq   string
		shape CursorShape
		blink bool
	}{
		{"", CursorBlock, true},
		{"\x1b[6 q\x1b[0 q", CursorBlock, true},
		{"\x1b[1 q", CursorBlock, true},
		{"\x1b[2 q", CursorBlock, false},
		{"\x1b[3 q", CursorUnderline, true},
		{"\x1b[4 q", CursorUnderline, false},
		{"\x1b[5 q", CursorBar, true},
		{"\x1b[6 q", CursorBar, false},
	}
	for _, tc := range cases {
		s := newScreen(t, 10, 2)
		write(s, tc.seq)
		c := s.Cursor()
		if c.Shape != tc.shape || c.Blink != tc.blink {
			t.Errorf("%q: shape=%v blink=%v, want shape=%v blink=%v", tc.seq, c.Shape, c.Blink, tc.shape, tc.blink)
		}
	}
}

func TestResizeChangesTheSize(t *testing.T) {
	s := newScreen(t, 20, 4)
	s.Resize(30, 6)
	if cols, rows := s.Size(); cols != 30 || rows != 6 {
		t.Errorf("Size() = %d, %d, want 30, 6", cols, rows)
	}
	if got := len(s.Lines()); got != 6 {
		t.Errorf("len(Lines()) = %d, want 6", got)
	}
}

func TestOnHoldFollowsSynchronizedOutput(t *testing.T) {
	s := newScreen(t, 20, 4)
	var got []bool
	s.OnHold(func(held bool) { got = append(got, held) })
	write(s, "\x1b[?2026h")
	write(s, "\x1b[?2026h") // a repeat is not a change
	write(s, "\x1b[?2026l")
	if want := []bool{true, false}; !slices.Equal(got, want) {
		t.Errorf("OnHold calls = %v, want %v", got, want)
	}
}

func TestOnHoldSeesTheFrameBeforeTheUpdate(t *testing.T) {
	s := newScreen(t, 20, 2)
	write(s, "old")
	var calls []bool
	var atStart string
	s.OnHold(func(held bool) {
		calls = append(calls, held)
		if held {
			atStart = s.Lines()[0]
		}
	})
	write(s, "\x1b[?2026h\rnew\x1b[?2026l")
	if len(calls) != 2 || !calls[0] || calls[1] {
		t.Errorf("OnHold calls = %v, want [true false]", calls)
	}
	if atStart != "old" {
		t.Errorf("frame at hold = %q, want %q", atStart, "old")
	}
	if got := s.Lines()[0]; got != "new" {
		t.Errorf("frame after hold = %q, want %q", got, "new")
	}
}

func TestClosedScreenIsInert(t *testing.T) {
	s := newScreen(t, 20, 2)
	s.Close()
	s.Write([]byte("x"))
	s.Resize(10, 1)
	if s.Lines() != nil {
		t.Error("Lines() after Close is not nil")
	}
	if c := s.Cursor(); c.Visible {
		t.Error("Cursor() after Close is visible")
	}
	if cols, rows := s.Size(); cols != 0 || rows != 0 {
		t.Errorf("Size() after Close = %d, %d, want 0, 0", cols, rows)
	}
	s.Close()
}

func TestQueriesDoNotBlock(t *testing.T) {
	s := newScreen(t, 20, 4)
	done := make(chan struct{})
	go func() {
		write(s, "\x1b[c\x1b[6n\x1b[>c\x1b]11;?\x07ok")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Write blocked on a query")
	}
	if got := s.Lines()[0]; got != "ok" {
		t.Errorf("line = %q, want %q", got, "ok")
	}
}

func TestPasteFollowsBracketedPasteMode(t *testing.T) {
	s := newScreen(t, 20, 2)
	if got := string(s.Paste("a\nb")); got != "a\rb" {
		t.Errorf("plain paste = %q, want %q", got, "a\rb")
	}
	write(s, "\x1b[?2004h")
	if got := string(s.Paste("a\nb")); got != "\x1b[200~a\nb\x1b[201~" {
		t.Errorf("bracketed paste = %q, want %q", got, "\x1b[200~a\nb\x1b[201~")
	}
	if got := string(s.Paste("x\x1b[201~y")); strings.Count(got, "\x1b[201~") != 1 {
		t.Errorf("bracketed paste = %q, want the end marker only once", got)
	}
	write(s, "\x1b[?2004l")
	if got := string(s.Paste("a\nb")); got != "a\rb" {
		t.Errorf("paste after mode off = %q, want %q", got, "a\rb")
	}
	s.Close()
	if got := s.Paste("x"); got != nil {
		t.Errorf("Paste after Close = %q, want nil", got)
	}
}

func TestLinesWritesHyperlinks(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"link", "a\x1b]8;;https://x.y\x1b\\LINK\x1b]8;;\x1b\\b", "a\x1b]8;;https://x.y\x1b\\LINK\x1b]8;;\x1b\\b"},
		{"link to the end", "\x1b]8;;https://x.y\x1b\\LINK", "\x1b]8;;https://x.y\x1b\\LINK\x1b]8;;\x1b\\"},
		{"two links", "\x1b]8;;https://a\x1b\\A\x1b]8;;https://b\x1b\\B\x1b]8;;\x1b\\", "\x1b]8;;https://a\x1b\\A\x1b]8;;https://b\x1b\\B\x1b]8;;\x1b\\"},
		{"styled link", "\x1b[31m\x1b]8;;https://x.y\x1b\\R\x1b]8;;\x1b\\\x1b[0m", "\x1b[31m\x1b]8;;https://x.y\x1b\\R\x1b]8;;\x1b\\\x1b[0m"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newScreen(t, 20, 2)
			write(s, "\r\n"+tc.in)
			if got := s.Lines()[1]; got != tc.want {
				t.Errorf("line = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCursorColorFollowsTheProgram(t *testing.T) {
	s := newScreen(t, 10, 2)
	if c := s.Cursor().Color; c != nil {
		t.Errorf("default cursor color = %v, want nil", c)
	}
	write(s, "\x1b]12;rgb:ff/80/00\x1b\\")
	if c := s.Cursor().Color; c == nil || *c != (color.RGBA{R: 0xff, G: 0x80, B: 0x00, A: 0xff}) {
		t.Errorf("cursor color = %v, want #ff8000", c)
	}
	write(s, "\x1b]112\x1b\\")
	if c := s.Cursor().Color; c != nil {
		t.Errorf("cursor color after reset = %v, want nil", c)
	}
}

// benchScreen is a 200×60 screen where every row has styled, plain, and
// linked text, as in a busy agent TUI.
func benchScreen(b *testing.B) *Screen {
	s := newScreen(b, 200, 60)
	for y := range 60 {
		if y > 0 {
			write(s, "\r\n")
		}
		for x := range 10 {
			write(s, "\x1b[1;3"+strconv.Itoa(x%8)+"mstyled \x1b[0mplain text \x1b[48;5;236m")
		}
		write(s, "\x1b]8;;https://x.y\x1b\\link\x1b]8;;\x1b\\\x1b[44m\x1b[K\x1b[0m")
	}
	return s
}

// BenchmarkLinesAfterWrite is the cost of a render after the program wrote
// one row, as when an agent streams output.
func BenchmarkLinesAfterWrite(b *testing.B) {
	s := benchScreen(b)
	b.ReportAllocs()
	for b.Loop() {
		write(s, "\x1b[30;1H\x1b[32mnew text\x1b[0m")
		s.Lines()
		s.Cursor()
	}
}

// BenchmarkLinesScroll is the cost of a render after the program wrote a
// line at the bottom, which scrolls the screen and builds every row again.
// This is the usual case while an agent streams output.
func BenchmarkLinesScroll(b *testing.B) {
	s := benchScreen(b)
	b.ReportAllocs()
	for b.Loop() {
		write(s, "\r\n\x1b[1;32mstyled \x1b[0mplain text \x1b]8;;https://x.y\x1b\\link\x1b]8;;\x1b\\")
		s.Lines()
		s.Cursor()
	}
}

// BenchmarkLinesFull is the cost of a render that builds every row again.
func BenchmarkLinesFull(b *testing.B) {
	s := benchScreen(b)
	b.ReportAllocs()
	for b.Loop() {
		_ = s.rs.SetDirty(libghostty.RenderStateDirtyFull)
		s.invalidate()
		s.Lines()
		s.Cursor()
	}
}

// BenchmarkLinesUnchanged is the cost of a render when the screen did not
// change, as when a tick or a key in another pane redraws the TUI.
func BenchmarkLinesUnchanged(b *testing.B) {
	s := benchScreen(b)
	s.Lines()
	s.Cursor()
	b.ReportAllocs()
	for b.Loop() {
		s.Lines()
		s.Cursor()
	}
}

// A screen read after every write shows the same lines as a screen read once
// at the end, so the row cache never keeps a stale row.
func TestLinesCacheMatchesAFreshRead(t *testing.T) {
	steps := []string{
		"one\r\ntwo\r\nthree",
		"\x1b[2;1H\x1b[31mTWO\x1b[0m",
		"\r\nfour\r\nfive\r\nsix", // scrolls
		"\x1b[1;1H\x1b[44m\x1b[K\x1b[0m",
		"\x1b]8;;https://x.y\x1b\\link\x1b]8;;\x1b\\",
		"\x1b[?1049h\x1b[Halt screen", // alternate screen
		"\x1b[?1049l",
		"\x1b[2J\x1b[Hcleared",
		"\x1b[?2026hheld\x1b[?2026l",
	}
	cached := newScreen(t, 12, 4)
	// Reads in the hold callback run in the middle of a write.
	cached.OnHold(func(bool) { cached.Cursor(); cached.Lines() })
	fresh := newScreen(t, 12, 4)
	for i, step := range steps {
		write(cached, step)
		cached.Cursor() // its render state update must not lose dirty rows
		cached.Lines()
		write(fresh, step)
		if i == 3 {
			cached.Resize(10, 4)
			cached.Lines()
			fresh.Resize(10, 4)
		}
	}
	got, want := cached.Lines(), fresh.Lines()
	if !slices.Equal(got, want) {
		t.Errorf("cached Lines() = %q, want %q", got, want)
	}
}

func TestLinesFollowsEachWrite(t *testing.T) {
	s := newScreen(t, 10, 2)
	write(s, "a")
	if got := s.Lines()[0]; got != "a" {
		t.Fatalf("line = %q, want %q", got, "a")
	}
	write(s, "b")
	if got := s.Lines()[0]; got != "ab" {
		t.Errorf("line after a second write = %q, want %q", got, "ab")
	}
	write(s, "\x1b[?25l")
	if s.Cursor().Visible {
		t.Error("cursor still visible after a write hid it")
	}
}

func TestLinesDropsUnsafeLinks(t *testing.T) {
	cases := map[string]bool{
		"https://x.y/a?b=c#d":  true,
		"https://x.y/ü":        true,
		"https://x.y/\u009b31": false, // C1 CSI
		"https://x.y/\u0085":   false, // C1 NEL
		"https://x.y/\x7f":     false,
		"https://x.y/\xff":     false, // invalid UTF-8
	}
	for uri, safe := range cases {
		if got := safeURI(uri); got != safe {
			t.Errorf("safeURI(%q) = %v, want %v", uri, got, safe)
		}
	}
}

func TestLinesKeepsGraphemeClusters(t *testing.T) {
	for _, in := range []string{"e\u0301x", "👍🏽x", "a\U0001F468\u200d\U0001F469\u200d\U0001F467b"} {
		s := newScreen(t, 20, 1)
		write(s, in)
		if got := s.Lines()[0]; got != in {
			t.Errorf("line = %q, want %q", got, in)
		}
	}
}

func TestCellLayoutFromLibghostty(t *testing.T) {
	l, err := cells()
	if err != nil {
		t.Fatalf("cells() error: %v", err)
	}
	if l.codepoint.width < 21 || l.styleID.width < 16 || l.tag.width == 0 || l.wide.width == 0 || l.hyperlink.width != 1 {
		t.Errorf("layout = %+v, want the documented field widths", l)
	}
	for _, bad := range []string{"", "{}", `{"types":{"GhosttyCell":{"kind":"packed","underlying":"u64","bits":{}}}}`} {
		if _, err := parseCellLayout(bad); err == nil {
			t.Errorf("parseCellLayout(%q) accepted a bad layout", bad)
		}
	}
}

func TestWriteReturnsReplies(t *testing.T) {
	s := newScreen(t, 20, 4)
	if got := s.Write([]byte("plain text")); got != nil {
		t.Errorf("Write(text) = %q, want no reply", got)
	}
	if got := string(s.Write([]byte("\r\nab\x1b[6n"))); got != "\x1b[2;3R" {
		t.Errorf("cursor position reply = %q, want %q", got, "\x1b[2;3R")
	}
	if got := string(s.Write([]byte("\x1b[c"))); !strings.HasPrefix(got, "\x1b[?") || !strings.HasSuffix(got, "c") {
		t.Errorf("DA1 reply = %q, want CSI ? ... c", got)
	}
	// With no colors set, the color queries get no reply.
	if got := s.Write([]byte("\x1b]11;?\x1b\\\x1b[?996n")); got != nil {
		t.Errorf("color replies without colors = %q, want none", got)
	}
}

func TestSetColorsAnswersColorQueries(t *testing.T) {
	s := newScreen(t, 20, 4)
	s.SetColors(color.RGBA{R: 0xdd, G: 0xdd, B: 0xdd, A: 0xff}, color.RGBA{R: 0x1e, G: 0x2a, B: 0x3a, A: 0xff}, true)
	got := string(s.Write([]byte("\x1b]10;?\x1b\\\x1b]11;?\x1b\\\x1b[?996n")))
	for _, want := range []string{"\x1b]10;rgb:dddd/dddd/dddd", "\x1b]11;rgb:1e1e/2a2a/3a3a", "\x1b[?997;1n"} {
		if !strings.Contains(got, want) {
			t.Errorf("replies = %q, want %q in them", got, want)
		}
	}
	// No change, no report. A change with reports off, no report.
	if got := s.SetColors(nil, color.RGBA{A: 0xff}, true); got != nil {
		t.Errorf("SetColors with the same scheme = %q, want nil", got)
	}
	if got := s.SetColors(nil, color.RGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}, false); got != nil {
		t.Errorf("SetColors with reports off = %q, want nil", got)
	}
	// With reports on (mode 2031), a scheme change sends one.
	s.Write([]byte("\x1b[?2031h"))
	if got := string(s.SetColors(nil, color.RGBA{A: 0xff}, true)); got != "\x1b[?997;1n" {
		t.Errorf("scheme report = %q, want %q", got, "\x1b[?997;1n")
	}
	if got := string(s.Write([]byte("\x1b[?996n"))); got != "\x1b[?997;1n" {
		t.Errorf("scheme reply = %q, want %q", got, "\x1b[?997;1n")
	}
	// Unknown colors again: no replies.
	s.SetColors(nil, nil, false)
	if got := s.Write([]byte("\x1b]11;?\x1b\\\x1b[?996n")); got != nil {
		t.Errorf("replies after clearing colors = %q, want none", got)
	}
}

func TestClosedScreenSendsNoReplies(t *testing.T) {
	s := newScreen(t, 20, 4)
	s.Close()
	if got := s.Write([]byte("\x1b[c")); got != nil {
		t.Errorf("Write after Close = %q, want nil", got)
	}
	if got := s.SetColors(nil, color.Black, true); got != nil {
		t.Errorf("SetColors after Close = %q, want nil", got)
	}
}

// argus cannot show images, so the screen must not tell the program that it
// can (through tmux passthrough, a program would then send images for
// nothing).
func TestNoImageProtocolReplies(t *testing.T) {
	s := newScreen(t, 20, 4)
	for _, q := range []string{
		"\x1b_Gi=31,s=1,v=1,a=q,t=d,f=24;AAAA\x1b\\", // Kitty graphics query
	} {
		if got := s.Write([]byte(q)); got != nil {
			t.Errorf("Write(%q) = %q, want no reply", q, got)
		}
	}
}

// A resize can make a size report (mode 2048). The node's PTY resize already
// tells tmux, so the report is dropped and never reaches a later Write.
func TestResizeSendsNoReply(t *testing.T) {
	s := newScreen(t, 20, 4)
	s.Write([]byte("\x1b[?2048h"))
	s.Resize(30, 5)
	if s.reply != nil {
		t.Errorf("reply after Resize = %q, want nil", s.reply)
	}
}

// When the user's colors become known after the program asked for scheme
// reports, the program gets a report.
func TestSetColorsReportsTheFirstKnownScheme(t *testing.T) {
	s := newScreen(t, 20, 4)
	s.Write([]byte("\x1b[?2031h"))
	if got := s.SetColors(nil, nil, false); got != nil {
		t.Errorf("SetColors with unknown colors = %q, want nil", got)
	}
	if got := string(s.SetColors(color.White, color.Black, true)); got != "\x1b[?997;1n" {
		t.Errorf("first known scheme report = %q, want %q", got, "\x1b[?997;1n")
	}
}

// snapshotOf returns a libghostty snapshot of s, as Rex sends it.
func snapshotOf(t *testing.T, s *Screen) []byte {
	t.Helper()
	snap, err := s.term.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	return snap
}

func fromSnapshot(t *testing.T, s *Screen) *Screen {
	t.Helper()
	got, err := FromSnapshot(snapshotOf(t, s))
	if err != nil {
		t.Fatalf("FromSnapshot: %v", err)
	}
	t.Cleanup(got.Close)
	return got
}

// replayed returns a cols×rows screen that got SoftReset and then the replay
// of s.
func replayed(t *testing.T, s *Screen, cols, rows int) *Screen {
	t.Helper()
	dst := newScreen(t, cols, rows)
	dst.Write(append([]byte(SoftReset), s.Replay()...))
	return dst
}

func mode(t *testing.T, s *Screen, m libghostty.Mode) bool {
	t.Helper()
	on, err := s.term.Mode(m)
	if err != nil {
		t.Fatalf("Mode(%v): %v", m, err)
	}
	return on
}

func TestReplayRebuildsScreen(t *testing.T) {
	src := newScreen(t, 20, 5)
	write(src, "\x1b[?1049h\x1b[?2004h\x1b[?1000h\x1b[?1006h\x1b[?1h\x1b[1;31mred\x1b[0m 漢字\x1b[3;7H")
	got := fromSnapshot(t, src)
	if c, r := got.Size(); c != 20 || r != 5 {
		t.Fatalf("FromSnapshot size %dx%d, want 20x5", c, r)
	}
	dst := replayed(t, got, 20, 5)
	if !slices.Equal(dst.Lines(), src.Lines()) {
		t.Fatalf("lines %q, want %q", dst.Lines(), src.Lines())
	}
	if dst.Cursor() != src.Cursor() {
		t.Fatalf("cursor %+v, want %+v", dst.Cursor(), src.Cursor())
	}
	if !dst.MouseTracking() {
		t.Fatal("mouse tracking lost")
	}
	for _, m := range []libghostty.Mode{
		libghostty.ModeAltScreenSaveCursorClearEnter,
		libghostty.ModeBracketedPaste,
		libghostty.ModeMouseEventNormal,
		libghostty.ModeMouseFormatSGR,
		libghostty.ModeCursorKeys,
		libghostty.ModeCursorVisible,
	} {
		if !mode(t, dst, m) {
			t.Errorf("mode %v is off after replay", m)
		}
	}
}

func TestFocusReporting(t *testing.T) {
	s := newScreen(t, 20, 5)
	if s.FocusReporting() {
		t.Fatal("focus reporting is on at the start")
	}
	write(s, "\x1b[?1004h")
	if !s.FocusReporting() {
		t.Fatal("focus reporting is off after CSI ? 1004 h")
	}
	if !fromSnapshot(t, s).FocusReporting() {
		t.Error("focus reporting is off in the snapshot")
	}
	write(s, "\x1b[?1004l")
	if s.FocusReporting() {
		t.Error("focus reporting is on after CSI ? 1004 l")
	}
}

func TestAltScreen(t *testing.T) {
	for _, m := range []string{"1049", "1047", "47"} {
		s := newScreen(t, 20, 5)
		if s.AltScreen() {
			t.Fatalf("%s: alternate screen at the start", m)
		}
		write(s, "\x1b[?"+m+"h")
		if !s.AltScreen() {
			t.Errorf("%s: no alternate screen after CSI ? %s h", m, m)
		}
		if m == "1049" && !fromSnapshot(t, s).AltScreen() {
			t.Errorf("%s: no alternate screen in the snapshot", m)
		}
		write(s, "\x1b[?"+m+"l")
		if s.AltScreen() {
			t.Errorf("%s: alternate screen after CSI ? %s l", m, m)
		}
	}
}

func TestReplayKeepsModesOff(t *testing.T) {
	src := newScreen(t, 20, 5)
	write(src, "hello\x1b[?25l")
	dst := replayed(t, fromSnapshot(t, src), 20, 5)
	if !slices.Equal(dst.Lines(), src.Lines()) {
		t.Fatalf("lines %q, want %q", dst.Lines(), src.Lines())
	}
	if dst.Cursor() != src.Cursor() {
		t.Fatalf("cursor %+v, want %+v", dst.Cursor(), src.Cursor())
	}
	if dst.MouseTracking() {
		t.Error("mouse tracking is on after replay")
	}
	if mode(t, dst, libghostty.ModeAltScreenSaveCursorClearEnter) {
		t.Error("alternate screen is on after replay")
	}
}

func TestReplayKeepsCursorStyleAndMouseModes(t *testing.T) {
	src := newScreen(t, 20, 5)
	write(src, "\x1b[6 q\x1b[?1002h\x1b[?1006h")
	dst := replayed(t, fromSnapshot(t, src), 20, 5)
	if dst.Cursor() != src.Cursor() {
		t.Fatalf("cursor %+v, want %+v", dst.Cursor(), src.Cursor())
	}
	if !mode(t, dst, libghostty.ModeMouseEventButton) {
		t.Error("mode 1002 is off after replay")
	}
	src = newScreen(t, 20, 5)
	write(src, "\x1b[?1003h")
	if dst := replayed(t, fromSnapshot(t, src), 20, 5); !mode(t, dst, libghostty.ModeMouseEventAny) {
		t.Error("mode 1003 is off after replay")
	}
}

func TestReplayShowsOnlyTheScreen(t *testing.T) {
	src := newScreen(t, 10, 3)
	for i := range 8 {
		write(src, "line "+strconv.Itoa(i)+"\r\n")
	}
	write(src, "end")
	dst := replayed(t, fromSnapshot(t, src), 10, 3)
	if !slices.Equal(dst.Lines(), src.Lines()) {
		t.Fatalf("lines %q, want %q", dst.Lines(), src.Lines())
	}
	if dst.Cursor() != src.Cursor() {
		t.Fatalf("cursor %+v, want %+v", dst.Cursor(), src.Cursor())
	}
}

func TestFromSnapshotKeepsScreenSettings(t *testing.T) {
	src := newScreen(t, 20, 5)
	got := fromSnapshot(t, src)
	if c := got.Cursor(); !c.Blink {
		t.Errorf("cursor %+v, want the blinking default", c)
	}
	if reply := got.Write([]byte("\x1b_Gi=1,a=q;\x1b\\")); len(reply) != 0 {
		t.Errorf("image query reply %q, want none", reply)
	}
	if reply := got.Write([]byte("\x1b[6n")); string(reply) != "\x1b[1;1R" {
		t.Errorf("cursor position reply %q", reply)
	}
}

func TestMouseTrackingFollowsTheProgram(t *testing.T) {
	s := newScreen(t, 20, 5)
	if s.MouseTracking() {
		t.Fatal("mouse tracking on at start")
	}
	write(s, "\x1b[?1000h")
	if !s.MouseTracking() {
		t.Fatal("mouse tracking off after 1000h")
	}
	write(s, "\x1b[?1000l")
	if s.MouseTracking() {
		t.Fatal("mouse tracking on after 1000l")
	}
}

func TestFrameCropsAndPads(t *testing.T) {
	s := newScreen(t, 10, 3)
	write(s, "0123456789\r\nab")
	small := newScreen(t, 4, 2)
	small.Write(s.Frame(4, 2))
	if want := []string{"0123", "ab"}; !slices.Equal(small.Lines(), want) {
		t.Fatalf("small lines %q, want %q", small.Lines(), want)
	}
	if c := small.Cursor(); c.X != 2 || c.Y != 1 || !c.Visible {
		t.Errorf("small cursor %+v, want visible at 2,1", c)
	}
	big := newScreen(t, 12, 4)
	write(big, "junk\r\njunk\r\njunk\r\njunk")
	big.Write(s.Frame(12, 4))
	if want := []string{"0123456789", "ab", "", ""}; !slices.Equal(big.Lines(), want) {
		t.Fatalf("big lines %q, want %q", big.Lines(), want)
	}
	if c := big.Cursor(); c.X != 2 || c.Y != 1 || !c.Visible {
		t.Errorf("big cursor %+v, want visible at 2,1", c)
	}
}

func TestFrameHidesCursorOutsideTheRegion(t *testing.T) {
	s := newScreen(t, 10, 3)
	write(s, "\x1b[1;31m0123456789\x1b[0m\r\n漢字漢字\x1b[3;9H")
	small := newScreen(t, 5, 2)
	small.Write(s.Frame(5, 2))
	if want := []string{"\x1b[1;31m01234\x1b[0m", "漢字"}; !slices.Equal(small.Lines(), want) {
		t.Fatalf("lines %q, want %q", small.Lines(), want)
	}
	if small.Cursor().Visible {
		t.Error("cursor outside the region is visible")
	}
}

// TestReplayKeepsPenStyle checks that the style the program set last, after
// the cells, still holds for the output after the replay.
func TestReplayKeepsPenStyle(t *testing.T) {
	src := newScreen(t, 20, 5)
	write(src, "\x1b[1;31mred")
	dst := replayed(t, fromSnapshot(t, src), 20, 5)
	write(src, "more")
	write(dst, "more")
	if !slices.Equal(dst.Lines(), src.Lines()) {
		t.Fatalf("lines %q, want %q", dst.Lines(), src.Lines())
	}
}

// TestReplayKeepsWrappedLinesWithAutowrapOff checks a line that wrapped while
// autowrap was on, in a screen that has it off at the snapshot.
func TestReplayKeepsWrappedLinesWithAutowrapOff(t *testing.T) {
	src := newScreen(t, 5, 3)
	write(src, "abcdefg\x1b[?7l")
	dst := replayed(t, fromSnapshot(t, src), 5, 3)
	if !slices.Equal(dst.Lines(), src.Lines()) {
		t.Fatalf("lines %q, want %q", dst.Lines(), src.Lines())
	}
	if mode(t, dst, libghostty.ModeWraparound) {
		t.Error("autowrap is on after replay")
	}
}

// TestSoftResetClearsModes checks that SoftReset, in a terminal that a
// program left in many modes, makes the replay of a plain screen show the
// same as in a new terminal.
func TestSoftResetClearsModes(t *testing.T) {
	src := newScreen(t, 20, 5)
	write(src, "hello\r\nworld")
	dst := newScreen(t, 20, 5)
	write(dst, "junk\x1b[?1049h\x1b[?1003h\x1b[?1006h\x1b[?1004h\x1b[?2004h\x1b[>1u"+
		"\x1b[?1h\x1b=\x1b[?6h\x1b[?7l\x1b[2;4r\x1b[?25l\x1b[1;31m\x1b[5 qmore")
	dst.Write(append([]byte(SoftReset), fromSnapshot(t, src).Replay()...))
	if !slices.Equal(dst.Lines(), src.Lines()) {
		t.Fatalf("lines %q, want %q", dst.Lines(), src.Lines())
	}
	if dst.Cursor() != src.Cursor() {
		t.Fatalf("cursor %+v, want %+v", dst.Cursor(), src.Cursor())
	}
	if dst.MouseTracking() {
		t.Error("mouse tracking is on")
	}
	for _, m := range []libghostty.Mode{
		libghostty.ModeMouseFormatSGR,
		libghostty.ModeFocusEvent,
		libghostty.ModeBracketedPaste,
		libghostty.ModeCursorKeys,
		libghostty.ModeKeypadKeys,
		libghostty.ModeOrigin,
	} {
		if mode(t, dst, m) {
			t.Errorf("mode %v is on", m)
		}
	}
	if !mode(t, dst, libghostty.ModeWraparound) {
		t.Error("autowrap is off")
	}
	if flags, err := dst.term.KittyKeyboardFlags(); err != nil || flags != libghostty.KittyKeyDisabled {
		t.Errorf("Kitty keyboard flags %v (%v), want none", flags, err)
	}
	// The cells after the reset get the default style.
	write(src, "!")
	write(dst, "!")
	if !slices.Equal(dst.Lines(), src.Lines()) {
		t.Fatalf("lines after more output %q, want %q", dst.Lines(), src.Lines())
	}
}
