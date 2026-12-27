package rexmux

import (
	"strings"
	"unicode/utf8"
)

// keyNames maps tmux key names to Rex key names.
var keyNames = map[string]string{
	"Enter":    "enter",
	"BSpace":   "backspace",
	"Escape":   "escape",
	"Tab":      "tab",
	"BTab":     "shift+tab",
	"Space":    "space",
	"Up":       "up",
	"Down":     "down",
	"Left":     "left",
	"Right":    "right",
	"Home":     "home",
	"End":      "end",
	"PageUp":   "pageup",
	"PPage":    "pageup",
	"PgUp":     "pageup",
	"PageDown": "pagedown",
	"NPage":    "pagedown",
	"PgDn":     "pagedown",
	"DC":       "delete",
	"Delete":   "delete",
	"F1":       "f1", "F2": "f2", "F3": "f3", "F4": "f4", "F5": "f5", "F6": "f6",
	"F7": "f7", "F8": "f8", "F9": "f9", "F10": "f10", "F11": "f11", "F12": "f12",
}

// modifiers maps tmux modifier prefixes to Rex modifiers.
var modifiers = map[string]string{"C-": "ctrl+", "M-": "alt+", "S-": "shift+"}

// keyPart turns a tmux key name into an input part. A name with modifiers,
// such as "C-c", or a named key, such as "Enter", becomes a Rex key. Any other
// string is typed as text, as tmux send-keys types a string that is not a key.
func keyPart(name string) inputPart {
	if k, ok := rexKey(name); ok {
		return inputPart{Key: &k}
	}
	return inputPart{Text: &name}
}

func rexKey(name string) (string, bool) {
	if k, ok := keyNames[name]; ok {
		return k, true
	}
	var mods string
	rest := name
	for len(rest) > 2 {
		m, ok := modifiers[rest[:2]]
		if !ok {
			break
		}
		mods += m
		rest = rest[2:]
	}
	if mods == "" {
		return "", false
	}
	if k, ok := keyNames[rest]; ok {
		return mods + k, true
	}
	if utf8.RuneCountInString(rest) == 1 {
		return mods + strings.ToLower(rest), true
	}
	return "", false
}
