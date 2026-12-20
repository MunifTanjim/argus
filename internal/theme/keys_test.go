package theme

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

var keyName = regexp.MustCompile(`^[a-z0-9_]+(\.[a-z0-9_]+)?$`)

func TestKeysMatchSpec(t *testing.T) {
	seen := map[string]bool{}
	for _, k := range Keys {
		if seen[k.Name] {
			t.Errorf("duplicate key %s", k.Name)
		}
		seen[k.Name] = true
		if !keyName.MatchString(k.Name) {
			t.Errorf("key %q is not snake_case with at most one scope", k.Name)
		}
		if (k.DartField != "") != (k.Clients&App != 0) {
			t.Errorf("%s: DartField %q does not match clients %b", k.Name, k.DartField, k.Clients)
		}
		if k.Default == "" || k.Meaning == "" || k.Group == "" || k.Clients == 0 {
			t.Errorf("%s: Default, Meaning, Group and Clients are required", k.Name)
		}
	}
	rows := []struct {
		name    string
		clients Client
		def     string
	}{
		{"status.waiting_surface", App, ""},
		{"transcript.cursor_background", TUI, "`surface_raised`"},
		{"session_card.background", App | TUI, ""},
	}
	for _, want := range rows {
		k, ok := LookupKey(want.name)
		if !ok {
			t.Errorf("key %s missing", want.name)
			continue
		}
		if k.Clients != want.clients {
			t.Errorf("%s clients = %b, want %b", want.name, k.Clients, want.clients)
		}
		if want.def != "" && k.Default != want.def {
			t.Errorf("%s default = %s, want %s", want.name, k.Default, want.def)
		}
	}
	for _, removed := range []string{"caution", "thinking"} {
		if _, ok := LookupKey(removed); ok {
			t.Errorf("key %s should be removed", removed)
		}
	}
}

func TestGetUnknownKeyPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("Get of an unknown key did not panic")
		}
	}()
	Overrides{}.Get("nope")
}

func TestPaletteDartFieldsMatchKeys(t *testing.T) {
	src, err := os.ReadFile("../../app/lib/ui/theme/palette.dart")
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)
	start := strings.Index(text, "class PaletteOverrides")
	end := strings.Index(text, "class ArgusPalette")
	if start < 0 || end < start {
		t.Fatal("PaletteOverrides class not found in palette.dart")
	}
	got := map[string]bool{}
	for _, m := range regexp.MustCompile(`final Color\? (\w+);`).FindAllStringSubmatch(text[start:end], -1) {
		got[m[1]] = true
	}
	want := map[string]bool{}
	for _, k := range Keys {
		if k.Clients&App != 0 {
			want[k.DartField] = true
		}
	}
	for f := range want {
		if !got[f] {
			t.Errorf("PaletteOverrides lacks %s", f)
		}
	}
	for f := range got {
		if !want[f] {
			t.Errorf("PaletteOverrides has %s, which is not an App key", f)
		}
	}
}

func TestOverridesDocIsCurrent(t *testing.T) {
	b, err := os.ReadFile("../../docs/guide/themes.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	want, err := ReplaceOverridesDoc(s)
	if err != nil {
		t.Fatal(err)
	}
	if want != s {
		t.Errorf("the override tables in themes.md are stale; run: go run ./internal/theme/cmd/gen-docs")
	}
}

func TestReplaceOverridesDocMarkers(t *testing.T) {
	b, e := DocsBegin, DocsEnd
	got, err := ReplaceOverridesDoc("x\n" + b + "old" + e + "\ny")
	if err != nil || got != "x\n"+b+OverridesDoc()+e+"\ny" {
		t.Errorf("valid markers: got %q, %v", got, err)
	}
	for name, doc := range map[string]string{
		"none":            "text",
		"missing begin":   e,
		"missing end":     b,
		"duplicate begin": b + b + e,
		"duplicate end":   b + e + e,
		"reversed":        e + b,
	} {
		if _, err := ReplaceOverridesDoc(doc); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}
