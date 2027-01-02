package node

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/config"
)

// loadScreenSrc runs src as init.lua through LoadScreenConfig and returns
// every error.
func loadScreenSrc(t *testing.T, src string) (config.ScreenConfig, []string) {
	t.Helper()
	cfg, errs := loadScreenFile(t, src)
	return cfg, errs.All()
}

func loadScreenFile(t *testing.T, src string) (config.ScreenConfig, ScreenConfigErrors) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "init.lua")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return LoadScreenConfig(path, config.DefaultScreenConfig())
}

func TestLoadScreenConfigNoFile(t *testing.T) {
	for _, path := range []string{"", filepath.Join(t.TempDir(), "init.lua")} {
		cfg, errs := LoadScreenConfig(path, config.DefaultScreenConfig())
		if len(errs.All()) != 0 || !reflect.DeepEqual(cfg, config.DefaultScreenConfig()) {
			t.Errorf("%q: cfg = %+v, errs = %v", path, cfg, errs)
		}
	}
}

func TestLoadScreenConfigGoodValues(t *testing.T) {
	cases := []struct {
		src  string
		edit func(*config.ScreenConfig)
	}{
		{`argus.set("screen.disabled", true)`, func(c *config.ScreenConfig) { c.Disabled = true }},
		{`argus.set("screen.simulator.ios.connector", "stub")`, func(c *config.ScreenConfig) { c.Connectors[api.ScreenPlatformIOS] = "stub" }},
		{`argus.set("screen.simulator.ios.serve-sim.command", {"bunx", "serve-sim@0.2"})`, func(c *config.ScreenConfig) {
			c.ServeSim.Command = []string{"bunx", "serve-sim@0.2"}
		}},
	}
	for _, c := range cases {
		cfg, errs := loadScreenSrc(t, c.src)
		want := config.DefaultScreenConfig()
		c.edit(&want)
		if len(errs) != 0 || !reflect.DeepEqual(cfg, want) {
			t.Errorf("%s: cfg = %+v, errs = %v", c.src, cfg, errs)
		}
	}
}

// TestLoadScreenConfigUnknownConnectorName: the loader takes any connector
// name; enableScreen turns the platform off (TestEnableScreenUnknownConnector).
func TestLoadScreenConfigUnknownConnectorName(t *testing.T) {
	cfg, errs := loadScreenSrc(t, `argus.set("screen.simulator.ios.connector", "adb")`)
	if len(errs) != 0 || cfg.Connectors[api.ScreenPlatformIOS] != "adb" {
		t.Errorf("cfg = %+v, errs = %v", cfg, errs)
	}
}

func TestLoadScreenConfigBadValues(t *testing.T) {
	cases := []struct{ src, key string }{
		{`argus.set("screen.disabled", "yes")`, "screen.disabled must be a boolean"},
		{`argus.set("screen.simulator.ios.connector", 3)`, "screen.simulator.ios.connector must be a non-empty string"},
		{`argus.set("screen.simulator.ios.serve-sim.command", {})`, "screen.simulator.ios.serve-sim.command must be a non-empty list of strings"},
		{`argus.set("screen.simulator.ios.serve-sim.command", {"npx", 1})`, "screen.simulator.ios.serve-sim.command must be a non-empty list of strings"},
	}
	for _, c := range cases {
		// A good value before the bad one is dropped too.
		cfg, all := loadScreenFile(t, `argus.set("screen.disabled", true)`+"\n"+c.src)
		errs := all.Keys
		if all.Lua != "" {
			t.Errorf("%s: Lua = %q, want none", c.src, all.Lua)
		}
		if len(errs) != 1 || !strings.Contains(errs[0], c.key) || !strings.HasPrefix(errs[0], "init.lua:2: ") {
			t.Errorf("%s: errs = %v, want one naming %q", c.src, errs, c.key)
		}
		if !reflect.DeepEqual(cfg, config.DefaultScreenConfig()) {
			t.Errorf("%s: cfg = %+v, want the defaults", c.src, cfg)
		}
	}
}

func TestLoadScreenConfigUnknownKeys(t *testing.T) {
	valid := "valid keys: screen.disabled, screen.simulator.ios.connector, screen.simulator.ios.serve-sim.command"
	for _, key := range []string{"screen.simulator.ios.nope", "screen.browser.x.connector"} {
		cfg, errs := loadScreenSrc(t, `argus.set("`+key+`", "x")`)
		if len(errs) != 1 || !strings.Contains(errs[0], `unknown key "`+key+`"`) || !strings.Contains(errs[0], valid) {
			t.Errorf("%s: errs = %v", key, errs)
		}
		if !reflect.DeepEqual(cfg, config.DefaultScreenConfig()) {
			t.Errorf("%s: cfg = %+v, want the defaults", key, cfg)
		}
	}
}

func TestLoadScreenConfigLuaErrors(t *testing.T) {
	cases := []struct {
		name, src string
		mod       string // mod.lua next to init.lua
	}{
		{"runtime", `argus.set("screen.disabled", true)` + "\n" + `error("boom")`, ""},
		{"timeout", `argus.set("screen.disabled", true)` + "\n" + `while true do end`, ""},
		{"syntax", `argus.set(`, ""},
		{"timeout in a module", `argus.set("screen.disabled", true)` + "\n" + `require("mod")`, `while true do end`},
		{"timeout in a coroutine", `argus.set("screen.disabled", true)` + "\n" + `coroutine.wrap(function() while true do end end)()`, ""},
	}
	for _, c := range cases {
		dir := t.TempDir()
		if c.mod != "" {
			if err := os.WriteFile(filepath.Join(dir, "mod.lua"), []byte(c.mod), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		path := filepath.Join(dir, "init.lua")
		if err := os.WriteFile(path, []byte(c.src), 0o644); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		cfg, errs := LoadScreenConfig(path, config.DefaultScreenConfig())
		if errs.Lua == "" || len(errs.Keys) != 0 {
			t.Errorf("%s: errs = %+v, want one Lua error", c.name, errs)
		}
		if !reflect.DeepEqual(cfg, config.DefaultScreenConfig()) {
			t.Errorf("%s: cfg = %+v, want the defaults", c.name, cfg)
		}
		if d := time.Since(start); d > screenLuaTimeout+time.Second {
			t.Errorf("%s: took %v", c.name, d)
		}
	}
}

// TestLoadScreenConfigNotRegular: a directory at the init.lua path is an
// error, with the defaults.
func TestLoadScreenConfigNotRegular(t *testing.T) {
	path := filepath.Join(t.TempDir(), "init.lua")
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg, errs := LoadScreenConfig(path, config.DefaultScreenConfig())
	if !strings.Contains(errs.Lua, "is not a regular file") || len(errs.Keys) != 0 {
		t.Errorf("errs = %+v", errs)
	}
	if !reflect.DeepEqual(cfg, config.DefaultScreenConfig()) {
		t.Errorf("cfg = %+v, want the defaults", cfg)
	}
}

func TestLoadScreenConfigUnreadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a file with mode 000")
	}
	path := filepath.Join(t.TempDir(), "init.lua")
	if err := os.WriteFile(path, []byte(`argus.set("screen.disabled", true)`), 0o000); err != nil {
		t.Fatal(err)
	}
	cfg, errs := LoadScreenConfig(path, config.DefaultScreenConfig())
	if !strings.Contains(errs.Lua, "permission denied") || len(errs.Keys) != 0 {
		t.Errorf("errs = %+v", errs)
	}
	if !reflect.DeepEqual(cfg, config.DefaultScreenConfig()) {
		t.Errorf("cfg = %+v, want the defaults", cfg)
	}
}

// TestLoadScreenConfigTUIFunctions: a file written for the TUI loads in the
// node; the TUI functions do nothing and the other keys are ignored.
func TestLoadScreenConfigTUIFunctions(t *testing.T) {
	cfg, errs := loadScreenSrc(t, `
argus.set("appearance.status_style", "dot")
argus.set("appearance.theme", 3)
local a = argus.action({name = "hi", title = "Hi", run = function() end})
argus.bind("g.", "hi")
argus.bind("g,", a)
argus.bind("gx", function() argus.invoke("quit") end)
argus.invoke("quit")
local r = argus.exec({"touch", "/should-not-exist"})
assert(r.ok == false and r.code == -1 and r.stdout == "" and r.timed_out == false)
assert(r.stderr == "argus.exec is not available in the node")
print("loaded", 1)
argus.set("screen.disabled", true)
`)
	want := config.DefaultScreenConfig()
	want.Disabled = true
	if len(errs) != 0 || !reflect.DeepEqual(cfg, want) {
		t.Errorf("cfg = %+v, errs = %v", cfg, errs)
	}
}

func TestLoadScreenConfigSandbox(t *testing.T) {
	for _, src := range []string{`os.execute("true")`, `io.popen("true")`, `io.write("x")`, `channel.make()`} {
		if _, errs := loadScreenSrc(t, src); len(errs) != 1 {
			t.Errorf("%s: errs = %v, want 1", src, errs)
		}
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "mod.lua"), []byte(`return {on = true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "init.lua")
	if err := os.WriteFile(path, []byte(`argus.set("screen.disabled", require("mod").on)`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, errs := LoadScreenConfig(path, config.DefaultScreenConfig())
	if len(errs.All()) != 0 || !cfg.Disabled {
		t.Errorf("require: cfg = %+v, errs = %v", cfg, errs)
	}
}

// TestLoadScreenConfigDisabledNoCapability: screen.disabled = true leaves
// capabilities.screen empty.
func TestLoadScreenConfigDisabledNoCapability(t *testing.T) {
	cfg, errs := loadScreenSrc(t, `argus.set("screen.disabled", true)`)
	if len(errs) != 0 {
		t.Fatalf("errs = %v", errs)
	}
	d := newTestNode(t)
	found := func(string) (string, error) { return "/x", nil }
	d.enableScreen(cfg, "darwin", "arm64", found)
	if len(d.caps.Screen) != 0 {
		t.Fatalf("caps.screen = %v, want empty", d.caps.Screen)
	}
	d.closeScreens()
}
