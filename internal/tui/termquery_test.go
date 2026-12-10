package tui

import (
	"bytes"
	"fmt"
	"image/color"
	"io"
	"math/rand"
	"strings"
	"testing"
	"time"
)

func hexOf(c color.Color) string {
	r, g, b, _ := c.RGBA()
	return fmt.Sprintf("#%02x%02x%02x", r>>8, g>>8, b>>8)
}

func TestParseColorReply(t *testing.T) {
	ok := []struct {
		in   string
		idx  int
		want string
	}{
		{"10;rgb:e5e5/e5e5/e5e5", -1, "#e5e5e5"},
		{"11;rgb:00/00/00", -2, "#000000"},
		{"4;3;rgb:cdcd/cdcd/0000", 3, "#cdcd00"},
		{"4;3;#cdcd00", 3, "#cdcd00"},
	}
	for _, tc := range ok {
		idx, c, good := parseColorReply(tc.in)
		if !good || idx != tc.idx || hexOf(c) != tc.want {
			t.Errorf("%q: got %d %v %v", tc.in, idx, c, good)
		}
	}
	for _, in := range []string{"4;16;rgb:cdcd/cdcd/0000", "12;rgb:00/00/00", "4;x;rgb:00/00/00", "4;-1;rgb:00/00/00", "10;nonsense", ""} {
		if _, _, good := parseColorReply(in); good {
			t.Errorf("%q: want ok=false", in)
		}
	}
}

func TestScanRepliesTerminators(t *testing.T) {
	var p termPalette
	b := []byte("\x1b]10;rgb:1111/1111/1111\x07\x1b]11;rgb:2222/2222/2222\x1b\\\x1b]4;0;rgb:3333/3333/3333\x07\x1b]4;1;rgb:4444/4444/4444\x1b\\\x1b]4;2;rgb:5555/5555/5555\x07")
	if scanReplies(b, &p) {
		t.Fatal("sawDA1 before DA1")
	}
	if !p.hasFgBg() || p.ansi[0] == nil || p.ansi[1] == nil || p.ansi[2] == nil || p.ansi[3] != nil {
		t.Fatalf("bad fill: %+v", p)
	}
	if hexOf(p.bg) != "#222222" || hexOf(p.ansi[1]) != "#444444" {
		t.Fatalf("wrong colors: %+v", p)
	}
	if !scanReplies(append(b, "\x1b[?62;22c"...), &p) {
		t.Fatal("DA1 not seen")
	}
}

func TestScanRepliesGarbage(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < 200; i++ {
		buf := make([]byte, rng.Intn(200))
		rng.Read(buf)
		var p termPalette
		scanReplies(buf, &p)
	}
	var p termPalette
	b := []byte("jk\x1b]4;1;rgb:ffff/0000/0000\x07q\x1b[Aq\x1b]10;rgb:0000/ffff/0000\x07\x1b]11;rgb:00")
	if scanReplies(b, &p) {
		t.Fatal("false DA1")
	}
	if p.bg != nil {
		t.Fatal("cut-off reply filled bg")
	}
	if p.fg == nil || p.ansi[1] == nil || hexOf(p.ansi[1]) != "#ff0000" {
		t.Fatalf("lost valid replies: %+v", p)
	}
}

func allReplies() string {
	var sb strings.Builder
	sb.WriteString("\x1b]10;rgb:cccc/cccc/cccc\x07\x1b]11;rgb:1111/1111/1111\x07")
	for i := 0; i < 16; i++ {
		fmt.Fprintf(&sb, "\x1b]4;%d;rgb:%04x/%04x/%04x\x07", i, i*0x1111, i*0x1111, i*0x1111)
	}
	sb.WriteString("\x1b[?62;22;52c")
	return sb.String()
}

type blockReader struct{ done chan struct{} }

func (r blockReader) Read([]byte) (int, error) { <-r.done; return 0, io.EOF }

func TestQueryTerminalCompleteBeforeTimeout(t *testing.T) {
	var w bytes.Buffer
	start := time.Now()
	p := queryTerminal(newGoroutineReader(strings.NewReader(allReplies())), &w, 200*time.Millisecond)
	if d := time.Since(start); d > 50*time.Millisecond {
		t.Fatalf("took %v", d)
	}
	if !p.complete() {
		t.Fatalf("incomplete: %+v", p)
	}
	if w.String() != paletteQueries+"\x1b[c" {
		t.Fatalf("wrote %q", w.String())
	}
}

func TestQueryTerminalTimeout(t *testing.T) {
	r := blockReader{done: make(chan struct{})}
	defer close(r.done)
	start := time.Now()
	p := queryTerminal(newGoroutineReader(r), io.Discard, 200*time.Millisecond)
	d := time.Since(start)
	if d < 190*time.Millisecond || d > 400*time.Millisecond {
		t.Fatalf("took %v", d)
	}
	if p.hasFgBg() || !p.equal(termPalette{}) {
		t.Fatalf("not empty: %+v", p)
	}
}

func TestQueryTerminalPartial(t *testing.T) {
	in := "\x1b]10;rgb:cccc/cccc/cccc\x07\x1b]11;rgb:1111/1111/1111\x07\x1b[?1;2;4c"
	p := queryTerminal(newGoroutineReader(strings.NewReader(in)), io.Discard, 200*time.Millisecond)
	if !p.hasFgBg() || p.complete() {
		t.Fatalf("bad partial: %+v", p)
	}
}

func TestScanRepliesTruncatedBeforeNext(t *testing.T) {
	var p termPalette
	scanReplies([]byte("\x1b]11;rgb:00\x1b]10;rgb:aaaa/bbbb/cccc\x07"), &p)
	if p.bg != nil || p.fg == nil || hexOf(p.fg) != "#aabbcc" {
		t.Fatalf("got %+v", p)
	}
}

// goroutineReader adapts a plain io.Reader to timedReader for tests with a
// reader goroutine. The goroutine stays blocked in Read if the reader never answers.
type goroutineReader struct {
	chunks chan []byte
}

func newGoroutineReader(r io.Reader) *goroutineReader {
	g := &goroutineReader{chunks: make(chan []byte)}
	go func() {
		defer close(g.chunks)
		buf := make([]byte, 1024)
		for {
			n, err := r.Read(buf)
			if n > 0 {
				g.chunks <- append([]byte(nil), buf[:n]...)
			}
			if err != nil {
				return
			}
		}
	}()
	return g
}

func (g *goroutineReader) ReadTimeout(p []byte, d time.Duration) (int, error) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case c, ok := <-g.chunks:
		if !ok {
			return 0, io.EOF
		}
		return copy(p, c), nil
	case <-t.C:
		return 0, errReadTimeout
	}
}
