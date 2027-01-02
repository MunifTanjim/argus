package sim

import "github.com/MunifTanjim/argus/internal/api"

// AllowedInput reports whether msg is in Argus's input format: a non-empty
// message whose tag is touch, button, key or orientation. A stream drops every
// other message.
func AllowedInput(msg []byte) bool {
	if len(msg) == 0 {
		return false
	}
	switch msg[0] {
	case api.ScreenInputTouch, api.ScreenInputButton, api.ScreenInputKey, api.ScreenInputOrientation:
		return true
	}
	return false
}
