package tui

import (
	"fmt"
	"slices"
	"strings"

	lua "github.com/yuin/gopher-lua"

	"github.com/MunifTanjim/argus/internal/palette"
)

// statusStyle is how a session card shows its status.
type statusStyle string

const (
	styleStripe statusStyle = "stripe"
	styleDot    statusStyle = "dot"
	styleFilled statusStyle = "filled"
)

// appearance holds the init.lua settings that argus.set changes.
type appearance struct {
	statusStyle statusStyle
	palette     paletteChoice
	// hideSessionCardMeta hides the agent/model/context/tokens line on session cards.
	hideSessionCardMeta bool
}

func defaultAppearance() appearance {
	return appearance{statusStyle: styleStripe, palette: choiceAuto}
}

// set validates one key and applies it. A bad key or value changes nothing.
func (a *appearance) set(key string, v lua.LValue) error {
	s, isStr := v.(lua.LString)
	switch key {
	case "appearance.status_style":
		if isStr {
			switch statusStyle(s) {
			case styleStripe, styleDot, styleFilled:
				a.statusStyle = statusStyle(s)
				return nil
			}
		}
		return fmt.Errorf("argus.set: %s: invalid value %q (want stripe, dot or filled)", key, v.String())
	case "appearance.palette":
		if isStr {
			if c, ok := parsePaletteChoice(string(s)); ok {
				a.palette = c
				return nil
			}
		}
		return fmt.Errorf("argus.set: %s: invalid value %q (want %s)", key, v.String(), paletteChoiceNames())
	case "appearance.hide_session_card_meta":
		if b, ok := v.(lua.LBool); ok {
			a.hideSessionCardMeta = bool(b)
			return nil
		}
		return fmt.Errorf("argus.set: %s: invalid value %q (want true or false)", key, v.String())
	case "appearance.radius":
		// The app's corner radius. The TUI draws square corners and ignores
		// the value, so one init.lua can set it for both clients.
		return nil
	}
	return fmt.Errorf("argus.set: unknown key %q", key)
}

// set is argus.set(key, value).
func (rt *luaRuntime) set(L *lua.LState) int {
	key := L.CheckString(1)
	if err := rt.appearance.set(key, L.Get(2)); err != nil {
		L.RaiseError("%s", err)
	}
	if rt.cur != nil {
		changed := rt.cur.appearance.palette != rt.appearance.palette
		rt.cur.appearance = rt.appearance
		if changed {
			rt.cur.applyPalette(rt.cur.palette)
		}
	}
	return 0
}

// paletteChoiceNames lists the values appearance.palette takes.
func paletteChoiceNames() string {
	names := []string{string(choiceAuto), string(choiceDerived)}
	for _, p := range palette.All() {
		if !slices.Contains(names, p.ID) {
			names = append(names, p.ID)
		}
	}
	return strings.Join(names, ", ")
}
