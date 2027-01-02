package ios

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
	"testing"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/sim"
)

func TestReadFrame(t *testing.T) {
	var buf bytes.Buffer
	for _, f := range []sim.Frame{{api.ScreenTagSeed, 0xff, 0xd8}, {api.ScreenTagConfig, 1, 2, 3}, {api.ScreenTagKeyframe, 9}} {
		if err := binary.Write(&buf, binary.BigEndian, uint32(len(f))); err != nil {
			t.Fatal(err)
		}
		if _, err := buf.Write(f); err != nil {
			t.Fatal(err)
		}
	}
	r := bufio.NewReader(&buf)
	for _, want := range []sim.Frame{{api.ScreenTagSeed, 0xff, 0xd8}, {api.ScreenTagConfig, 1, 2, 3}, {api.ScreenTagKeyframe, 9}} {
		got, err := ReadFrame(r)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("got %v, %v; want %v", got, err, want)
		}
	}
	if _, err := ReadFrame(r); err != io.EOF {
		t.Fatalf("end err = %v, want io.EOF", err)
	}
}

func TestReadFrameTruncated(t *testing.T) {
	cases := map[string][]byte{
		"partial header": {0, 0},
		"header no body": {0, 0, 0, 5},
		"partial body":   {0, 0, 0, 5, api.ScreenTagDelta, 1},
	}
	for name, in := range cases {
		r := bufio.NewReader(bytes.NewReader(in))
		if _, err := ReadFrame(r); err != io.ErrUnexpectedEOF {
			t.Errorf("%s: err = %v, want io.ErrUnexpectedEOF", name, err)
		}
	}
}

func TestReadFrameRefusesZeroAndHuge(t *testing.T) {
	for _, n := range []uint32{0, MaxFrame + 1} {
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], n)
		if _, err := ReadFrame(bufio.NewReader(bytes.NewReader(b[:]))); err == nil {
			t.Errorf("len %d: no error", n)
		}
	}
}
