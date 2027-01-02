// Package luasandbox limits what init.lua can do. The TUI and the node run
// init.lua in their own Lua states, and both set them up with Apply.
package luasandbox

import (
	"strings"

	lua "github.com/yuin/gopher-lua"
)

// Apply disables the functions that run processes, exit, or use the
// standard streams, removes the channel library, and sets package.path to
// dir. It leaves print to the caller.
func Apply(L *lua.LState, dir string) {
	disabled := func(msg string) *lua.LFunction {
		return L.NewFunction(func(L *lua.LState) int {
			L.RaiseError("%s", msg)
			return 0
		})
	}
	disable := func(table, name, hint string) {
		if t, ok := L.GetGlobal(table).(*lua.LTable); ok {
			L.SetField(t, name, disabled(table+"."+name+" is disabled"+hint))
		}
	}
	disable("os", "execute", "; use argus.exec")
	disable("os", "exit", "")
	disable("io", "popen", "; use argus.exec")
	disable("io", "write", "")
	disable("io", "read", "")
	disable("io", "input", "")
	disable("io", "output", "")
	// Without a file, these read stdin or close stdout.
	requireArg := func(t *lua.LTable, name, msg string) {
		fn := L.GetField(t, name)
		L.SetField(t, name, L.NewFunction(func(L *lua.LState) int {
			n := L.GetTop()
			if first := L.Get(1); n == 0 || first == lua.LNil || first == lua.LString("") {
				L.RaiseError("%s", msg)
			}
			L.Insert(fn, 1)
			L.Call(n, lua.MultRet)
			return L.GetTop()
		}))
	}
	requireArg(L.G.Global, "dofile", "dofile is disabled without a file name")
	requireArg(L.G.Global, "loadfile", "loadfile is disabled without a file name")
	if io, ok := L.GetGlobal("io").(*lua.LTable); ok {
		for _, name := range []string{"stdin", "stdout", "stderr"} {
			f := L.NewTable()
			for _, method := range []string{"write", "read", "lines", "close", "flush", "seek", "setvbuf"} {
				L.SetField(f, method, disabled("io."+name+" is disabled"))
			}
			L.SetField(io, name, f)
		}
		requireArg(io, "lines", "io.lines is disabled without a file name")
		requireArg(io, "close", "io.close is disabled without a file")
	}

	// channel operations block without checking the call deadline.
	L.SetGlobal(lua.ChannelLibName, lua.LNil)
	if pkg, ok := L.GetGlobal("package").(*lua.LTable); ok {
		if loaded, ok := L.GetField(pkg, "loaded").(*lua.LTable); ok {
			L.SetField(loaded, lua.ChannelLibName, lua.LNil)
		}
		L.SetField(pkg, "path", lua.LString(dir+"/?.lua;"+dir+"/?/init.lua"))
	}
}

// ErrText returns the message of an init.lua error without the traceback,
// prefixed with "init.lua: " when it names no location.
func ErrText(err error) string {
	msg := err.Error()
	if ae, ok := err.(*lua.ApiError); ok {
		msg = ae.Object.String()
	}
	msg = strings.TrimSpace(msg)
	// Syntax errors read "init.lua line:1(column:5) ...".
	if !strings.HasPrefix(msg, "init.lua:") && !strings.HasPrefix(msg, "init.lua line:") {
		msg = "init.lua: " + msg
	}
	return msg
}
