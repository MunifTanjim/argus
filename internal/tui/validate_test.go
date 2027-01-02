package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MunifTanjim/argus/internal/config"
)

func TestValidateConfigReturnsEveryErrorInFull(t *testing.T) {
	t.Cleanup(func() { loadUserThemes("") })
	dir := t.TempDir()
	themes := filepath.Join(dir, "themes")
	if err := os.Mkdir(themes, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(themes, "a.yaml"), "- id: gruvbox\n  overrides:\n    no_such_key: \"#000000\"\n")
	write(filepath.Join(themes, "b.yaml"), "- id: nord\n  dark:\n    red: #ff0000\n")
	luaPath := filepath.Join(dir, "init.lua")
	write(luaPath, `argus.set("no.such.key", 1)`)

	errs, warnings, luaFailed := ValidateConfig(config.TUIConfig{}, luaPath)
	if !luaFailed {
		t.Error("luaFailed = false; the unknown key stops init.lua")
	}
	if len(warnings) != 0 {
		t.Errorf("warnings = %q, want none", warnings)
	}
	want := []string{
		`theme: a.yaml: gruvbox: unknown override "no_such_key"`,
		"theme: b.yaml: line 3: red has no value; " + `quote the color, for example "#rrggbb" (YAML reads an unquoted # as a comment)`,
		`unknown key "no.such.key"`,
	}
	if len(errs) != len(want) {
		t.Fatalf("errs = %q, want %d errors", errs, len(want))
	}
	for i, w := range want {
		if !strings.Contains(errs[i], w) {
			t.Errorf("errs[%d] = %q, want it to contain %q", i, errs[i], w)
		}
	}
}

func TestValidateConfigNoErrors(t *testing.T) {
	t.Cleanup(func() { loadUserThemes("") })
	errs, warnings, luaFailed := ValidateConfig(config.TUIConfig{}, filepath.Join(t.TempDir(), "init.lua"))
	if len(errs) != 0 || len(warnings) != 0 || luaFailed {
		t.Errorf("errs = %q, warnings = %q, want none", errs, warnings)
	}
}

func TestValidateConfigKeepsWarningsApart(t *testing.T) {
	t.Cleanup(func() { loadUserThemes("") })
	luaPath := filepath.Join(t.TempDir(), "init.lua")
	if err := os.WriteFile(luaPath, []byte(`argus.set("appearance.palette", "nord")`+"\nerror(\"boom\")"), 0o644); err != nil {
		t.Fatal(err)
	}
	errs, warnings, _ := ValidateConfig(config.TUIConfig{}, luaPath)
	if len(errs) != 1 || !strings.Contains(errs[0], "boom") {
		t.Errorf("errs = %q, want the init.lua error only", errs)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "appearance.palette is deprecated") {
		t.Errorf("warnings = %q, want the deprecation warning only", warnings)
	}
}
