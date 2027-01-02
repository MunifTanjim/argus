package sim

import "testing"

func TestAllowedInput(t *testing.T) {
	for _, tag := range []byte{0x03, 0x04, 0x06, 0x07} {
		if !AllowedInput([]byte{tag, '{', '}'}) {
			t.Errorf("tag %#x refused", tag)
		}
	}
	for _, m := range [][]byte{nil, {}, {0x01}, {0x10, '{', '}'}, {0x82}} {
		if AllowedInput(m) {
			t.Errorf("%v allowed", m)
		}
	}
}
