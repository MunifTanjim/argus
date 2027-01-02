// Package ios is the iOS Simulator connector. It runs serve-sim, the
// iOS Simulator screen server, on darwin/arm64 nodes, reads devices through
// simctl, and translates serve-sim's streams into Argus's format.
package ios

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/MunifTanjim/argus/internal/sim"
)

// MaxFrame is the largest frame body ReadFrame accepts.
const MaxFrame = 16 << 20

// ReadFrame reads one frame of serve-sim's stream.avcc: a 4-byte big-endian
// length, then the body. serve-sim's body tags are Argus's api.ScreenTag values,
// so the body is a sim.Frame as is. It returns io.EOF at a clean end
// of stream and io.ErrUnexpectedEOF when the stream ends inside a frame.
func ReadFrame(r *bufio.Reader) (sim.Frame, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n == 0 {
		return nil, errors.New("sim: zero-length frame")
	}
	if n > MaxFrame {
		return nil, fmt.Errorf("sim: frame length %d exceeds %d", n, MaxFrame)
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return nil, err
	}
	return sim.Frame(body), nil
}
