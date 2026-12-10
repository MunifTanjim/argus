package tui

import (
	"bytes"
	"errors"
	"image/color"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
)

const (
	replyFg = -1
	replyBg = -2

	da1Query = "\x1b[c"

	// ttyDrainWindow is how long queryTTY keeps discarding bytes after the
	// DA1 reply, so a late color reply is not read as keys by Bubble Tea.
	ttyDrainWindow = 20 * time.Millisecond
	// ttyDrainMax caps the whole drain when input keeps arriving.
	ttyDrainMax = 100 * time.Millisecond
)

// paletteQueries asks for the foreground (OSC 10), the background (OSC 11),
// and ANSI colors 0-15 (OSC 4). Each query ends in BEL.
const paletteQueries = fgBgQueries + ansiQueries

// fgBgQueries asks for the foreground and the background.
const fgBgQueries = "\x1b]10;?\x07\x1b]11;?\x07"

// ansiQueries asks for ANSI colors 0-15.
const ansiQueries = "\x1b]4;0;?\x07\x1b]4;1;?\x07\x1b]4;2;?\x07\x1b]4;3;?\x07" +
	"\x1b]4;4;?\x07\x1b]4;5;?\x07\x1b]4;6;?\x07\x1b]4;7;?\x07" +
	"\x1b]4;8;?\x07\x1b]4;9;?\x07\x1b]4;10;?\x07\x1b]4;11;?\x07" +
	"\x1b]4;12;?\x07\x1b]4;13;?\x07\x1b]4;14;?\x07\x1b]4;15;?\x07"

// parseColorReply parses the body of one OSC reply: "10;<color>",
// "11;<color>" or "4;N;<color>". The index is replyFg for the foreground,
// replyBg for the background, and 0-15 for an ANSI color.
func parseColorReply(osc string) (index int, c color.Color, ok bool) {
	var spec string
	switch {
	case strings.HasPrefix(osc, "10;"):
		index, spec = replyFg, osc[len("10;"):]
	case strings.HasPrefix(osc, "11;"):
		index, spec = replyBg, osc[len("11;"):]
	case strings.HasPrefix(osc, "4;"):
		num, rest, found := strings.Cut(osc[len("4;"):], ";")
		if !found {
			return 0, nil, false
		}
		n, err := strconv.Atoi(num)
		if err != nil || n < 0 || n > 15 {
			return 0, nil, false
		}
		index, spec = n, rest
	default:
		return 0, nil, false
	}
	c = ansi.XParseColor(spec)
	if c == nil {
		return 0, nil, false
	}
	return index, c, true
}

// scanReplies finds every complete OSC color reply (ended by BEL or ST) in b
// and stores it in p. It reports whether a DA1 reply (CSI ? ... c) is in b.
// Anything else, including a reply cut off at the end, is ignored.
func scanReplies(b []byte, p *termPalette) (sawDA1 bool) {
	for i := 0; i < len(b); i++ {
		if b[i] != 0x1b || i+1 >= len(b) {
			continue
		}
		switch b[i+1] {
		case ']':
			body := b[i+2:]
			end, termLen := oscEnd(body)
			if end < 0 {
				continue
			}
			if idx, c, ok := parseColorReply(string(body[:end])); ok {
				p.set(idx, c)
			}
			i += 2 + end + termLen - 1
		case '[':
			if isDA1(b[i+2:]) {
				sawDA1 = true
			}
		}
	}
	return sawDA1
}

// oscEnd returns the offset of the terminator in an OSC body and its length,
// or -1 if the body is cut off or interrupted by another sequence.
func oscEnd(body []byte) (end, termLen int) {
	for j := 0; j < len(body); j++ {
		switch {
		case body[j] == 0x07:
			return j, 1
		case body[j] == 0x1b:
			// ST ends the body. Any other ESC starts a new sequence, so the
			// body was cut off and the caller resumes scanning at that ESC.
			if j+1 < len(body) && body[j+1] == '\\' {
				return j, 2
			}
			return -1, 0
		}
	}
	return -1, 0
}

// isDA1 reports whether s (the bytes after "\x1b[") starts with "?" and
// digits or semicolons, then "c".
func isDA1(s []byte) bool {
	if len(s) == 0 || s[0] != '?' {
		return false
	}
	for _, ch := range s[1:] {
		switch {
		case ch == 'c':
			return true
		case ch == ';' || (ch >= '0' && ch <= '9'):
		default:
			return false
		}
	}
	return false
}

// errReadTimeout is returned by timedReader.ReadTimeout when no bytes arrive.
var (
	errReadTimeout  = errors.New("read timeout")
	errWriteTimeout = errors.New("write timeout")
)

// timedReader reads only when bytes are ready, waiting at most d. It returns
// errReadTimeout when nothing arrived. It never leaves a read pending.
type timedReader interface {
	ReadTimeout(p []byte, d time.Duration) (int, error)
}

// queryTerminal writes the palette queries and a DA1 request to w, then reads
// r until the DA1 reply arrives or the timeout ends. Terminals answer in
// order, so the DA1 reply means all other replies have arrived. The palette
// holds whatever was received.
func queryTerminal(tr timedReader, w io.Writer, timeout time.Duration) termPalette {
	if _, err := io.WriteString(w, paletteQueries+da1Query); err != nil {
		return termPalette{}
	}

	var p termPalette
	var acc bytes.Buffer
	buf := make([]byte, 1024)
	deadline := time.Now().Add(timeout)
	for {
		wait := time.Until(deadline)
		if wait <= 0 {
			return p
		}
		n, err := tr.ReadTimeout(buf, wait)
		if n > 0 {
			acc.Write(buf[:n])
			var got termPalette
			sawDA1 := scanReplies(acc.Bytes(), &got)
			p = got
			if sawDA1 {
				return p
			}
		}
		if err != nil {
			return p
		}
	}
}
