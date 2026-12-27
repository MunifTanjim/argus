package rex

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

var testTicket = []byte("0123456789abcdef")

// fakeData is a Rex data endpoint on a Unix socket. After a good HELLO it
// sends welcome, then each of frames, then closes with closeCode (after wait
// closes, when set).
type fakeData struct {
	welcome   []byte
	frames    [][]byte
	closeCode websocket.StatusCode
	wait      <-chan struct{} // when set, the close waits for it
	gap       time.Duration   // the wait before each frame after the first
}

func (f *fakeData) start(t *testing.T) string {
	t.Helper()
	sock := filepath.Join(socketDir(t), "rex.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(f.serve)}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return sock
}

func (f *fakeData) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != dataPath {
		http.NotFound(w, r)
		return
	}
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{DataSubprotocol}})
	if err != nil {
		return
	}
	ctx := context.Background()
	if ws.Subprotocol() != DataSubprotocol {
		_ = ws.Close(websocket.StatusPolicyViolation, "subprotocol")
		return
	}
	typ, msg, err := ws.Read(ctx)
	if err != nil {
		return
	}
	if typ != websocket.MessageBinary || !bytes.Equal(msg, append([]byte{0x01}, testTicket...)) {
		_ = ws.Close(websocket.StatusPolicyViolation, "hello")
		return
	}
	_ = ws.Write(ctx, websocket.MessageBinary, f.welcome)
	for i, fr := range f.frames {
		if i > 0 {
			time.Sleep(f.gap)
		}
		_ = ws.Write(ctx, websocket.MessageBinary, fr)
	}
	if f.wait != nil {
		<-f.wait
	}
	code := f.closeCode
	if code == 0 {
		code = websocket.StatusNormalClosure
	}
	_ = ws.Close(code, "")
}

func welcomeFrame(nonce uint64) []byte {
	b := make([]byte, 32)
	b[0] = 0x81
	binary.LittleEndian.PutUint32(b[20:], 60000)
	binary.LittleEndian.PutUint64(b[24:], nonce)
	return b
}

// testSnapshot is a GHOSTSNP envelope with one section and the finish section.
func testSnapshot() []byte {
	b := []byte("GHOSTSNP\x01\x00")
	section := func(tag uint16, data []byte) {
		h := make([]byte, 10)
		binary.LittleEndian.PutUint16(h, tag)
		binary.LittleEndian.PutUint32(h[2:], uint32(len(data)))
		b = append(b, h...)
		b = append(b, data...)
	}
	section(1, []byte("screen"))
	section(6, nil)
	return b
}

func dialFake(t *testing.T, f *fakeData) *DataConn {
	t.Helper()
	sock := f.start(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := DialData(ctx, sock, base64.RawURLEncoding.EncodeToString(testTicket))
	if err != nil {
		t.Fatalf("DialData: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func next(t *testing.T, c *DataConn) DataFrame {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	f, err := c.Next(ctx)
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	return f
}

func wantOutput(t *testing.T, f DataFrame, want string) {
	t.Helper()
	if f.Snapshot != nil || f.Message != nil || string(f.Output) != want {
		t.Fatalf("frame = {Snapshot:%q Output:%q Message:%+v}, want Output %q", f.Snapshot, f.Output, f.Message, want)
	}
}

func TestDataSnapshotFirst(t *testing.T) {
	snap := testSnapshot()
	c := dialFake(t, &fakeData{
		welcome: welcomeFrame(7),
		frames:  [][]byte{snap, []byte("out")},
	})
	f := next(t, c)
	if !bytes.Equal(f.Snapshot, snap) || f.Output != nil || f.Message != nil {
		t.Fatalf("first frame = %+v, want the snapshot", f)
	}
	wantOutput(t, next(t, c), "out")
}

func TestDataSnapshotAcrossFramesWithTrailingMessage(t *testing.T) {
	snap := testSnapshot()
	tail := "\x1b_rex1;7;{\"type\":\"resize\",\"cols\":80}\x1b\\"
	c := dialFake(t, &fakeData{
		welcome: welcomeFrame(7),
		frames:  [][]byte{snap[:12], append(append([]byte{}, snap[12:]...), tail...)},
	})
	f := next(t, c)
	if !bytes.Equal(f.Snapshot, snap) {
		t.Fatalf("first frame = %+v, want the snapshot", f)
	}
	f = next(t, c)
	if f.Message == nil || f.Message.Kind != "resize" || string(f.Message.Payload) != `{"type":"resize","cols":80}` {
		t.Fatalf("second frame = %+v, want the resize message", f)
	}
}

func TestDataStripsRexMessagesAcrossFrames(t *testing.T) {
	other := "x\x1b_rex1;8;{\"type\":\"theme\"}\x1b\\y"
	c := dialFake(t, &fakeData{
		welcome: welcomeFrame(7),
		frames: [][]byte{
			testSnapshot(),
			[]byte("ab\x1b_rex1;7;{\"type\":\"res"),
			[]byte("ize\",\"columns\":90}\x1b\\cd"),
			[]byte(other),
			[]byte("e\x1b"),
			[]byte("_rex1;7;{\"type\":\"child_exited\"}\x1b\\"),
		},
	})
	if f := next(t, c); f.Snapshot == nil {
		t.Fatalf("first frame = %+v, want the snapshot", f)
	}
	wantOutput(t, next(t, c), "ab")
	f := next(t, c)
	if f.Message == nil || f.Message.Kind != "resize" || string(f.Message.Payload) != `{"type":"resize","columns":90}` {
		t.Fatalf("frame = %+v, want the resize message", f)
	}
	wantOutput(t, next(t, c), "cd")
	wantOutput(t, next(t, c), other)
	wantOutput(t, next(t, c), "e")
	if f := next(t, c); f.Message == nil || f.Message.Kind != "child_exited" {
		t.Fatalf("frame = %+v, want the child_exited message", f)
	}
}

func TestDataBlockGone(t *testing.T) {
	c := dialFake(t, &fakeData{
		welcome:   welcomeFrame(7),
		frames:    [][]byte{testSnapshot()},
		closeCode: closeBlockGone,
	})
	next(t, c)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := c.Next(ctx); !errors.Is(err, ErrBlockGone) {
		t.Fatalf("Next error = %v, want ErrBlockGone", err)
	}
}

func TestDataRefusesBadWelcome(t *testing.T) {
	for name, welcome := range map[string][]byte{
		"reject": {0x82, 0x01},
		"other":  append([]byte{0x80}, welcomeFrame(7)[1:]...),
		"short":  {0x81},
	} {
		t.Run(name, func(t *testing.T) {
			sock := (&fakeData{welcome: welcome}).start(t)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			c, err := DialData(ctx, sock, base64.RawURLEncoding.EncodeToString(testTicket))
			if err == nil {
				_ = c.Close()
				t.Fatal("DialData succeeded, want an error")
			}
		})
	}
}

func TestDataRefusesBadTicket(t *testing.T) {
	sock := (&fakeData{welcome: welcomeFrame(7)}).start(t)
	if _, err := DialData(context.Background(), sock, "short"); err == nil {
		t.Fatal("DialData succeeded, want an error")
	}
}

func TestDataReleasesLongUnfinishedMessage(t *testing.T) {
	long := "\x1b_rex1;7;" + string(bytes.Repeat([]byte("x"), maxMessage))
	c := dialFake(t, &fakeData{
		welcome: welcomeFrame(7),
		frames:  [][]byte{testSnapshot(), []byte("a" + long)},
	})
	next(t, c)
	wantOutput(t, next(t, c), "a"+long)
}

func TestDataSnapshotEndsAtFrameBoundary(t *testing.T) {
	snap := testSnapshot()
	c := dialFake(t, &fakeData{
		welcome: welcomeFrame(7),
		frames:  [][]byte{snap[:12], snap[12:], []byte("out")},
	})
	if f := next(t, c); !bytes.Equal(f.Snapshot, snap) {
		t.Fatalf("first frame = %+v, want the snapshot", f)
	}
	wantOutput(t, next(t, c), "out")
}

func TestDataFrameWithOnlyMessage(t *testing.T) {
	c := dialFake(t, &fakeData{
		welcome: welcomeFrame(7),
		frames:  [][]byte{testSnapshot(), []byte("\x1b_rex1;7;{\"type\":\"theme\"}\x1b\\"), []byte("out")},
	})
	next(t, c)
	if f := next(t, c); f.Message == nil || f.Message.Kind != "theme" || f.Output != nil {
		t.Fatalf("frame = %+v, want only the theme message", f)
	}
	wantOutput(t, next(t, c), "out")
}

// TestDataRefusesLargeSnapshot checks that Next stops at a snapshot over
// maxSnapshot, from the section lengths, without waiting for its data.
func TestDataRefusesLargeSnapshot(t *testing.T) {
	prev := maxSnapshot
	maxSnapshot = 64
	t.Cleanup(func() { maxSnapshot = prev })
	for name, n := range map[string]uint32{"over the cap": 100, "largest length": 0xffffffff} {
		t.Run(name, func(t *testing.T) {
			h := make([]byte, 10)
			binary.LittleEndian.PutUint16(h, 1)
			binary.LittleEndian.PutUint32(h[2:], n)
			c := dialFake(t, &fakeData{
				welcome: welcomeFrame(7),
				frames:  [][]byte{append([]byte("GHOSTSNP\x01\x00"), h...)},
			})
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if _, err := c.Next(ctx); err == nil || !strings.Contains(err.Error(), "snapshot") {
				t.Fatalf("Next: got %v, want a snapshot size error", err)
			}
		})
	}
}

func setHoldWait(t *testing.T, d time.Duration) {
	t.Helper()
	prev := holdWait
	holdWait = d
	t.Cleanup(func() { holdWait = prev })
}

// TestDataSendsHeldBytesWhenQuiet checks that a lone ESC, or the start of a
// rex1 prefix, at the end of a read goes out as output after holdWait with no
// more data.
func TestDataSendsHeldBytesWhenQuiet(t *testing.T) {
	for name, tail := range map[string]string{"lone ESC": "\x1b", "prefix start": "\x1b_re"} {
		t.Run(name, func(t *testing.T) {
			setHoldWait(t, 10*time.Millisecond)
			release := make(chan struct{})
			c := dialFake(t, &fakeData{
				welcome: welcomeFrame(7),
				frames:  [][]byte{testSnapshot(), []byte("ab" + tail)},
				wait:    release,
			})
			defer close(release)
			next(t, c)
			wantOutput(t, next(t, c), "ab")
			wantOutput(t, next(t, c), tail)
		})
	}
}

// TestDataHeldMessageAcrossFrames checks that a rex1 message split across
// frames that come within holdWait is still one message.
func TestDataHeldMessageAcrossFrames(t *testing.T) {
	setHoldWait(t, 5*time.Second)
	c := dialFake(t, &fakeData{
		welcome: welcomeFrame(7),
		frames:  [][]byte{testSnapshot(), []byte("a\x1b"), []byte("_rex1;7;{\"type\":\"theme\"}\x1b\\b")},
	})
	next(t, c)
	wantOutput(t, next(t, c), "a")
	if f := next(t, c); f.Message == nil || f.Message.Kind != "theme" {
		t.Fatalf("frame = %+v, want the theme message", f)
	}
	wantOutput(t, next(t, c), "b")
}

// TestDataHeldMessageWaitsForBody checks that a rex1 message whose whole
// prefix came waits for its body past holdWait.
func TestDataHeldMessageWaitsForBody(t *testing.T) {
	setHoldWait(t, 10*time.Millisecond)
	c := dialFake(t, &fakeData{
		welcome: welcomeFrame(7),
		frames:  [][]byte{testSnapshot(), []byte("a\x1b_rex1;7;{\"type\""), []byte(":\"theme\"}\x1b\\b")},
		gap:     100 * time.Millisecond,
	})
	next(t, c)
	wantOutput(t, next(t, c), "a")
	if f := next(t, c); f.Message == nil || f.Message.Kind != "theme" {
		t.Fatalf("frame = %+v, want the theme message", f)
	}
	wantOutput(t, next(t, c), "b")
}
