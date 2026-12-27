// The data connection streams a block's terminal.
//
// data.connect returns a ticket: 16 bytes in unpadded URL-safe base64, such
// as "AAECAwQFBgcICQoLDA0ODw". A WebSocket to /api/data with DataSubprotocol
// sends HELLO, 0x01 and the 16 ticket bytes. The server answers with 32 bytes:
// WELCOME is 0x81, the 16-byte resume token, 4 more bytes, keep_ms as a
// little-endian uint32 at 20, and the channel nonce as a little-endian uint64
// at 24. REJECT is 0x82 and a reason byte. Then come a GHOSTSNP snapshot, which
// can share a frame with the output after it, and the raw output. Rex puts
// ESC _ rex1;<nonce>;<json> ESC \ messages into the output.

package rex

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// DataSubprotocol is the WebSocket subprotocol of a terminal data connection.
const DataSubprotocol = "rex.data.terminal.v1"

const (
	dataPath       = "/api/data"
	closeBlockGone = websocket.StatusCode(4000)
	welcomeLen     = 32
	// maxMessage is the most bytes of an unfinished rex1 message that Next
	// holds back. Longer, the bytes go out as output.
	maxMessage = 1 << 16
)

// maxSnapshot is the most bytes of a snapshot that Next takes. A variable for
// tests.
var maxSnapshot = 64 << 20

// holdWait is how long Next holds a lone ESC, or a part of the rex1 prefix,
// for the rest of it. After that, with no more data, the bytes go out as
// output, so the screen does not stay one sequence behind when the block goes
// quiet. A message whose whole prefix came waits for its body with no
// timeout. A variable for tests.
var holdWait = 25 * time.Millisecond

// ErrBlockGone is the end of a data connection because the block is gone.
var ErrBlockGone = errors.New("rex: block is gone")

// Message is one rex1 message from the stream.
type Message struct {
	// Kind is the type field of the JSON, such as resize, theme, or
	// child_exited.
	Kind    string
	Payload json.RawMessage
}

// DataFrame is one part of the stream. Exactly one field is set.
type DataFrame struct {
	Snapshot []byte
	Output   []byte
	Message  *Message
}

// DataConn is a data connection to one block's terminal.
type DataConn struct {
	ws     *websocket.Conn
	prefix []byte // ESC _ rex1;<nonce>;

	inSnap  bool
	snap    []byte
	snapOff int    // where snapshotEnd goes on in snap
	carry   []byte // the start of an unfinished rex1 message
	queue   []DataFrame
	err     error // the end of the stream, once it came

	// reads gets each read of the read goroutine, which ends at the first
	// error or when done closes.
	reads     chan dataRead
	done      chan struct{}
	closeOnce sync.Once
}

type dataRead struct {
	msg []byte
	err error
}

// DialData opens a data connection to the server at the Unix socket path with
// a ticket from data.connect.
func DialData(ctx context.Context, socketPath, ticket string) (*DataConn, error) {
	tk, err := base64.RawURLEncoding.DecodeString(ticket)
	if err != nil || len(tk) != 16 {
		return nil, fmt.Errorf("rex: data ticket %q is not 16 bytes of base64", ticket)
	}
	hctx, cancel := context.WithTimeout(ctx, handshakeWait)
	defer cancel()
	ws, _, err := websocket.Dial(hctx, "ws://localhost"+dataPath, &websocket.DialOptions{
		HTTPClient:   unixClient(socketPath),
		Subprotocols: []string{DataSubprotocol},
	})
	if err != nil {
		return nil, fmt.Errorf("rex: dial data %s: %w", socketPath, err)
	}
	ws.SetReadLimit(readLimit)
	nonce, err := dataHandshake(hctx, ws, tk)
	if err != nil {
		_ = ws.CloseNow()
		return nil, err
	}
	c := &DataConn{
		ws:     ws,
		prefix: []byte("\x1b_rex1;" + strconv.FormatUint(nonce, 10) + ";"),
		inSnap: true,
		reads:  make(chan dataRead),
		done:   make(chan struct{}),
	}
	go c.readLoop()
	return c, nil
}

// readLoop reads the stream in its own goroutine, so that Next can stop
// waiting for the rest of a held message without a read timeout: a read that
// ends with its ctx closes the connection.
func (c *DataConn) readLoop() {
	for {
		_, msg, err := c.ws.Read(context.Background())
		select {
		case c.reads <- dataRead{msg, err}:
		case <-c.done:
			return
		}
		if err != nil {
			return
		}
	}
}

func dataHandshake(ctx context.Context, ws *websocket.Conn, ticket []byte) (uint64, error) {
	if err := ws.Write(ctx, websocket.MessageBinary, append([]byte{0x01}, ticket...)); err != nil {
		return 0, fmt.Errorf("rex: data hello: %w", err)
	}
	_, msg, err := ws.Read(ctx)
	if err != nil {
		return 0, fmt.Errorf("rex: data hello: %w", err)
	}
	if len(msg) >= 2 && msg[0] == 0x82 {
		return 0, fmt.Errorf("rex: server refused the data connection (reason %d)", msg[1])
	}
	if len(msg) != welcomeLen || msg[0] != 0x81 {
		return 0, fmt.Errorf("rex: data welcome is not valid: % x", msg[:min(len(msg), welcomeLen)])
	}
	return binary.LittleEndian.Uint64(msg[24:]), nil
}

// Next returns the snapshot first, then output and messages in stream order.
// It returns ErrBlockGone when the block is gone. When ctx ends during a wait,
// the connection closes. Next is not safe for concurrent use.
func (c *DataConn) Next(ctx context.Context) (DataFrame, error) {
	for len(c.queue) == 0 {
		if c.err != nil {
			return DataFrame{}, c.err
		}
		msg, held, err := c.read(ctx)
		if err != nil {
			if websocket.CloseStatus(err) == closeBlockGone {
				err = ErrBlockGone
			} else {
				err = fmt.Errorf("rex: data: %w", err)
			}
			c.err = err
			return DataFrame{}, err
		}
		if held {
			// holdWait passed with no more data.
			c.output(c.carry)
			c.carry = nil
			continue
		}
		if c.inSnap {
			c.snap = append(c.snap, msg...)
			end, off, err := snapshotEnd(c.snap, c.snapOff)
			if err != nil {
				return DataFrame{}, err
			}
			if end < 0 {
				c.snapOff = off
				continue
			}
			c.queue = append(c.queue, DataFrame{Snapshot: c.snap[:end:end]})
			msg = c.snap[end:]
			c.snap, c.snapOff, c.inSnap = nil, 0, false
		}
		c.split(msg)
	}
	f := c.queue[0]
	c.queue = c.queue[1:]
	return f, nil
}

// read returns the next read of the stream. It returns held, with no read,
// when carry holds a part of the message prefix and holdWait passes with no
// read. Once carry holds the whole prefix, read waits for the body with no
// timeout. When ctx ends, the connection closes.
func (c *DataConn) read(ctx context.Context) (msg []byte, held bool, err error) {
	var hold <-chan time.Time
	if len(c.carry) > 0 && len(c.carry) < len(c.prefix) {
		t := time.NewTimer(holdWait)
		defer t.Stop()
		hold = t.C
	}
	select {
	case r := <-c.reads:
		return r.msg, false, r.err
	case <-hold:
		return nil, true, nil
	case <-ctx.Done():
		c.closeOnce.Do(func() { close(c.done) })
		_ = c.ws.CloseNow()
		return nil, false, ctx.Err()
	}
}

// split queues the output and the rex1 messages of msg. It keeps an unfinished
// message for the next call.
func (c *DataConn) split(msg []byte) {
	buf := msg
	if len(c.carry) > 0 {
		buf = append(c.carry, msg...)
		c.carry = nil
	}
	out := 0
	for i := 0; i < len(buf); {
		j := bytes.IndexByte(buf[i:], 0x1b)
		if j < 0 {
			break
		}
		i += j
		rest := buf[i:]
		if len(rest) < len(c.prefix) {
			if bytes.HasPrefix(c.prefix, rest) {
				c.hold(buf, out, i)
				return
			}
			i++
			continue
		}
		if !bytes.HasPrefix(rest, c.prefix) {
			i++
			continue
		}
		body := rest[len(c.prefix):]
		k := bytes.Index(body, []byte("\x1b\\"))
		if k < 0 {
			c.hold(buf, out, i)
			return
		}
		c.output(buf[out:i])
		c.message(body[:k])
		i += len(c.prefix) + k + 2
		out = i
	}
	c.output(buf[out:])
}

// hold queues buf[out:i] as output and keeps buf[i:], the start of a message,
// unless it is longer than maxMessage.
func (c *DataConn) hold(buf []byte, out, i int) {
	if len(buf)-i > maxMessage {
		c.output(buf[out:])
		return
	}
	c.output(buf[out:i])
	c.carry = append([]byte(nil), buf[i:]...)
}

// output and message keep slices of buf, which each read allocates anew. The
// capacity is cut so that an append by the caller copies.
func (c *DataConn) output(b []byte) {
	if len(b) > 0 {
		c.queue = append(c.queue, DataFrame{Output: b[:len(b):len(b)]})
	}
}

func (c *DataConn) message(b []byte) {
	var head struct {
		Type string `json:"type"`
	}
	// A message that is not JSON gets an empty Kind, which the consumers
	// ignore, as any kind they do not know.
	_ = json.Unmarshal(b, &head)
	c.queue = append(c.queue, DataFrame{Message: &Message{
		Kind:    head.Type,
		Payload: json.RawMessage(b[:len(b):len(b)]),
	}})
}

// snapshotEnd returns the length of the GHOSTSNP snapshot at the start of b,
// or -1 if b does not hold all of it yet. The snapshot is the envelope header
// and sections of a 10-byte header (tag uint16, length uint32, checksum
// uint32) and the data. The section with tag 6 ends it. off is where an
// earlier call stopped, 0 at first; the next call goes on from next. A
// snapshot over maxSnapshot is an error.
func snapshotEnd(b []byte, off int) (end, next int, err error) {
	const header = "GHOSTSNP\x01\x00"
	const sectionHeader, finish = 10, 6
	if off == 0 {
		if len(b) < len(header) {
			return -1, 0, nil
		}
		if string(b[:len(header)]) != header {
			return 0, 0, errors.New("rex: data stream does not start with a snapshot")
		}
		off = len(header)
	}
	for len(b) >= off+sectionHeader {
		tag := binary.LittleEndian.Uint16(b[off:])
		// In uint64, so a large length cannot overflow int.
		n := uint64(binary.LittleEndian.Uint32(b[off+2:]))
		if uint64(off)+sectionHeader+n > uint64(maxSnapshot) {
			return 0, 0, fmt.Errorf("rex: snapshot is larger than %d bytes", maxSnapshot)
		}
		end := off + sectionHeader + int(n)
		if end > len(b) {
			return -1, off, nil
		}
		if tag == finish {
			return end, 0, nil
		}
		off = end
	}
	return -1, off, nil
}

// Close ends the connection.
func (c *DataConn) Close() error {
	c.closeOnce.Do(func() { close(c.done) })
	return c.ws.Close(websocket.StatusNormalClosure, "")
}
