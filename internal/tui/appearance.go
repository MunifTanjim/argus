package tui

import (
	"fmt"

	lua "github.com/yuin/gopher-lua"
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
}

func defaultAppearance() appearance {
	return appearance{statusStyle: styleStripe}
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
		rt.cur.appearance = rt.appearance
	}
	return 0
}
