package node

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	lua "github.com/yuin/gopher-lua"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/config"
	"github.com/MunifTanjim/argus/internal/luasandbox"
	"github.com/MunifTanjim/argus/internal/sim/ios"
)

// screenLuaTimeout bounds the node's run of init.lua.
const screenLuaTimeout = 2 * time.Second

// screenValueType is the Lua type a screen setting takes.
type screenValueType int

const (
	screenBool screenValueType = iota
	screenString
	screenStringList
)

func (t screenValueType) String() string {
	switch t {
	case screenBool:
		return "a boolean"
	case screenString:
		return "a non-empty string"
	}
	return "a non-empty list of strings"
}

// convert returns v as the Go value of t: a bool, a string, or a []string.
func (t screenValueType) convert(v lua.LValue) (any, bool) {
	switch t {
	case screenBool:
		b, ok := v.(lua.LBool)
		return bool(b), ok
	case screenString:
		s, ok := v.(lua.LString)
		return string(s), ok && s != ""
	}
	tbl, ok := v.(*lua.LTable)
	if !ok || tbl.Len() == 0 {
		return nil, false
	}
	n := 0
	tbl.ForEach(func(lua.LValue, lua.LValue) { n++ })
	if n != tbl.Len() {
		return nil, false
	}
	list := make([]string, 0, n)
	for i := 1; i <= n; i++ {
		s, ok := tbl.RawGetInt(i).(lua.LString)
		if !ok {
			return nil, false
		}
		list = append(list, string(s))
	}
	return list, true
}

// screenSetting is one screen.* key of init.lua.
type screenSetting struct {
	typ   screenValueType
	apply func(cfg *config.ScreenConfig, v any)
}

// simConnectorOptions are the options of each simulator connector, set with
// screen.simulator.<platform>.<connector>.<option>.
var simConnectorOptions = map[simConnectorKey]map[string]screenSetting{
	{api.ScreenPlatformIOS, ios.Name}: {
		"command": {screenStringList, func(c *config.ScreenConfig, v any) { c.ServeSim.Command = v.([]string) }},
	},
}

// screenSettings returns the valid screen.* keys: screen.disabled, then
// screen.<kind>.<platform>.connector and
// screen.<kind>.<platform>.<connector>.<option> for the registered
// connectors.
func screenSettings() map[string]screenSetting {
	s := map[string]screenSetting{
		"screen.disabled": {screenBool, func(c *config.ScreenConfig, v any) { c.Disabled = v.(bool) }},
	}
	kind := api.ScreenKindSimulator
	for k := range simConnectors {
		platform := k.platform
		s["screen."+kind+"."+platform+".connector"] = screenSetting{screenString, func(c *config.ScreenConfig, v any) { c.Connectors[platform] = v.(string) }}
		for name, opt := range simConnectorOptions[k] {
			s["screen."+kind+"."+platform+"."+k.name+"."+name] = opt
		}
	}
	return s
}

// ScreenConfigErrors are the problems LoadScreenConfig found.
type ScreenConfigErrors struct {
	// Lua is the error that stopped init.lua: it could not be read, it raised
	// an error, or it ran out of time. "" for none.
	Lua string
	// Keys are the errors of the screen keys that argus.set got.
	Keys []string
}

// All returns the Lua error, if any, then the key errors.
func (e ScreenConfigErrors) All() []string {
	if e.Lua == "" {
		return e.Keys
	}
	return append([]string{e.Lua}, e.Keys...)
}

// LoadScreenConfig reads the screen.* keys of the init.lua at path over
// defaults. It returns defaults with no error when path is empty or the file
// does not exist. When init.lua is not a regular file, fails, times out, or
// sets a screen key that is unknown or has a bad value, it returns defaults
// and the errors.
func LoadScreenConfig(path string, defaults config.ScreenConfig) (config.ScreenConfig, ScreenConfigErrors) {
	if path == "" {
		return defaults, ScreenConfigErrors{}
	}
	// A FIFO or a device would block the read past the time limit.
	fi, err := os.Stat(path)
	if os.IsNotExist(err) {
		return defaults, ScreenConfigErrors{}
	}
	if err == nil && !fi.Mode().IsRegular() {
		return defaults, ScreenConfigErrors{Lua: "init.lua: " + path + " is not a regular file"}
	}
	var src []byte
	if err == nil {
		src, err = os.ReadFile(path)
	}
	if err != nil {
		return defaults, ScreenConfigErrors{Lua: luasandbox.ErrText(err)}
	}
	return loadScreenLua(string(src), filepath.Dir(path), defaults)
}

// loadScreenLua runs src in a Lua state of its own. argus.set takes the
// screen keys and ignores the others; the other argus functions do nothing.
func loadScreenLua(src, dir string, defaults config.ScreenConfig) (config.ScreenConfig, ScreenConfigErrors) {
	L := lua.NewState()
	defer L.Close()
	luasandbox.Apply(L, dir)
	L.SetGlobal("print", L.NewFunction(screenLuaPrint))

	cfg := defaults
	cfg.Connectors = maps.Clone(defaults.Connectors)
	if cfg.Connectors == nil {
		cfg.Connectors = map[string]string{}
	}
	cfg.ServeSim.Command = slices.Clone(defaults.ServeSim.Command)
	settings := screenSettings()
	var errs ScreenConfigErrors
	fail := func(L *lua.LState, format string, args ...any) {
		where := L.Where(1)
		if where == "" {
			where = "init.lua:"
		}
		errs.Keys = append(errs.Keys, where+" argus.set: "+fmt.Sprintf(format, args...))
	}

	argus := L.NewTable()
	L.SetField(argus, "set", L.NewFunction(func(L *lua.LState) int {
		key := L.CheckString(1)
		if !strings.HasPrefix(key, "screen.") {
			return 0
		}
		s, ok := settings[key]
		if !ok {
			fail(L, "unknown key %q; valid keys: %s", key, strings.Join(slices.Sorted(maps.Keys(settings)), ", "))
			return 0
		}
		v, ok := s.typ.convert(L.Get(2))
		if !ok {
			fail(L, "%s must be %s", key, s.typ)
			return 0
		}
		s.apply(&cfg, v)
		return 0
	}))
	nothing := L.NewFunction(func(*lua.LState) int { return 0 })
	L.SetField(argus, "bind", nothing)
	L.SetField(argus, "invoke", nothing)
	L.SetField(argus, "action", L.NewFunction(func(L *lua.LState) int {
		L.Push(L.NewTable())
		return 1
	}))
	L.SetField(argus, "exec", L.NewFunction(func(L *lua.LState) int {
		t := L.NewTable()
		L.SetField(t, "ok", lua.LFalse)
		L.SetField(t, "code", lua.LNumber(-1))
		L.SetField(t, "stdout", lua.LString(""))
		L.SetField(t, "stderr", lua.LString("argus.exec is not available in the node"))
		L.SetField(t, "timed_out", lua.LFalse)
		L.Push(t)
		return 1
	}))
	L.SetGlobal("argus", argus)

	ctx, cancel := context.WithTimeout(context.Background(), screenLuaTimeout)
	defer cancel()
	L.SetContext(ctx)
	fn, err := L.Load(strings.NewReader(src), "init.lua")
	if err == nil {
		L.Push(fn)
		err = L.PCall(0, 0, nil)
	}
	if err != nil {
		errs.Lua = luasandbox.ErrText(err)
	}
	if errs.Lua != "" || len(errs.Keys) > 0 {
		return defaults, errs
	}
	return cfg, errs
}

// screenLuaPrint writes print's arguments to the node log at debug level.
func screenLuaPrint(L *lua.LState) int {
	parts := make([]string, L.GetTop())
	for i := range parts {
		parts[i] = L.ToStringMeta(L.Get(i + 1)).String()
	}
	slog.Default().With("scope", "node").Debug("init.lua: " + strings.Join(parts, "\t"))
	return 0
}
