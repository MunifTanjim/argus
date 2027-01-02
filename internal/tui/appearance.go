package tui

import (
	"errors"
	"fmt"
	"slices"
	"strings"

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
	theme       themeChoice
	// hideSessionCardMeta hides the agent/model/context/tokens line on session cards.
	hideSessionCardMeta bool
}

func defaultAppearance() appearance {
	return appearance{statusStyle: styleStripe, theme: choiceAuto}
}

// set validates one key and applies it. A bad key or value changes nothing,
// except as a fallbackWarning says.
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
	case "appearance.theme", deprecatedThemeKey:
		if isStr {
			if c, ok := parseThemeChoice(string(s)); ok {
				a.theme = c
				return nil
			}
			if userThemesFailed {
				a.theme = choiceAuto
				return fallbackWarning(fmt.Sprintf("argus.set: %s: no theme %q (a theme file failed to load); using auto", key, string(s)))
			}
		}
		return fmt.Errorf("argus.set: %s: invalid value %q (want %s)", key, v.String(), themeChoiceNames())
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

// fallbackWarning is a set error that applied a fallback value. argus.set
// shows it and does not raise, so the rest of init.lua runs.
type fallbackWarning string

func (w fallbackWarning) Error() string { return string(w) }

// deprecatedThemeKey is the old name of appearance.theme. It still works, with
// a warning.
const deprecatedThemeKey = "appearance.palette"

// set is argus.set(key, value).
func (rt *luaRuntime) set(L *lua.LState) int {
	key := L.CheckString(1)
	// The node reads and checks the screen keys.
	if strings.HasPrefix(key, "screen.") {
		return 0
	}
	if err := rt.appearance.set(key, L.Get(2)); err != nil {
		var w fallbackWarning
		if errors.As(err, &w) {
			rt.warn(w.Error())
		} else {
			L.RaiseError("%s", err)
		}
	}
	if key == deprecatedThemeKey {
		rt.warn("argus.set: " + deprecatedThemeKey + " is deprecated; use appearance.theme")
	}
	if rt.cur != nil {
		changed := rt.cur.appearance.theme != rt.appearance.theme
		rt.cur.appearance = rt.appearance
		if changed {
			rt.cur.applyPalette(rt.cur.palette)
		}
	}
	return 0
}

// themeChoiceNames lists the values appearance.theme takes.
func themeChoiceNames() string {
	names := []string{string(choiceAuto), string(choiceDerived)}
	for _, p := range allThemes() {
		if !slices.Contains(names, p.ID) {
			names = append(names, p.ID)
		}
	}
	return strings.Join(names, ", ")
}
