// Package theme holds the themes shared by the argus app and TUI. The
// built-in themes live in themes.yaml. The TUI also loads the user's theme
// files with LoadDir.
package theme

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"image/color"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"go.yaml.in/yaml/v3"
)

//go:embed themes.yaml
var themesYAML []byte

// Theme is one variant of a theme: its base colors and overrides. Every
// color is a color.RGBA.
type Theme struct {
	// ID is the family id that the dark and light variants share, for
	// example gruvbox.
	ID string
	// DartName is the name of the variant's constant in the app's
	// palettes.g.dart.
	DartName string
	Name     string
	Dark     bool
	// Custom is true for a theme from a user file that does not change a
	// built-in theme.
	Custom bool

	Bg0, Bg1, Bg2                                  color.Color
	Fg0, Fg1, Dim                                  color.Color
	Red, Orange, Yellow, Green, Aqua, Blue, Purple color.Color

	// ANSI is the 16 terminal colors: 8 normal, then 8 bright, each in
	// ansiNames order.
	ANSI                   [16]color.Color
	TerminalFg, TerminalBg color.Color

	// Overrides is the colors the theme sets itself. Keys are in Keys.
	Overrides Overrides
}

// Is reports whether t is the variant of family id that is dark or light.
func (t Theme) Is(id string, dark bool) bool { return t.ID == id && t.Dark == dark }

// The appearance.theme values that are not themes.
const (
	IDAuto    = "auto"
	IDDerived = "derived"
)

// The ids of theme file entries that change other themes and add none.
const (
	// SpecialAll changes every theme.
	SpecialAll = "_all"
	// SpecialDerived changes the theme derived from the terminal.
	SpecialDerived = "_derived"
)

// rawEntry is one theme in a theme file. The top-level overrides apply to
// both variants, below the overrides of a variant.
type rawEntry struct {
	ID        string         `yaml:"id"`
	Overrides map[string]any `yaml:"overrides"`
	Dark      *rawVariant    `yaml:"dark"`
	Light     *rawVariant    `yaml:"light"`
}

type rawVariant struct {
	DartName   string         `yaml:"dart_name"`
	Name       string         `yaml:"name"`
	Bg0        string         `yaml:"bg0"`
	Bg1        string         `yaml:"bg1"`
	Bg2        string         `yaml:"bg2"`
	Fg0        string         `yaml:"fg0"`
	Fg1        string         `yaml:"fg1"`
	Dim        string         `yaml:"dim"`
	Red        string         `yaml:"red"`
	Orange     string         `yaml:"orange"`
	Yellow     string         `yaml:"yellow"`
	Green      string         `yaml:"green"`
	Aqua       string         `yaml:"aqua"`
	Blue       string         `yaml:"blue"`
	Purple     string         `yaml:"purple"`
	ANSI       *rawANSI       `yaml:"ansi"`
	TerminalFg string         `yaml:"terminal_fg"`
	TerminalBg string         `yaml:"terminal_bg"`
	Overrides  map[string]any `yaml:"overrides"`
}

// ansiNames are the names of the 8 ANSI colors, in terminal order.
var ansiNames = [8]string{"black", "red", "green", "yellow", "blue", "magenta", "cyan", "white"}

// The groups of the ansi field: the normal colors, then the bright colors.
var ansiGroups = [2]string{"normal", "bright"}

// rawANSI is the ansi field of a variant: ansi.normal.red, ansi.bright.red.
type rawANSI struct {
	Normal rawANSIGroup `yaml:"normal"`
	Bright rawANSIGroup `yaml:"bright"`
}

type rawANSIGroup struct {
	Black   string `yaml:"black"`
	Red     string `yaml:"red"`
	Green   string `yaml:"green"`
	Yellow  string `yaml:"yellow"`
	Blue    string `yaml:"blue"`
	Magenta string `yaml:"magenta"`
	Cyan    string `yaml:"cyan"`
	White   string `yaml:"white"`
}

// colors returns the 16 colors of a, in the order of Theme.ANSI. A color
// that a does not set is "".
func (a rawANSI) colors() [16]string {
	var out [16]string
	for i, g := range [2]rawANSIGroup{a.Normal, a.Bright} {
		copy(out[i*8:], []string{g.Black, g.Red, g.Green, g.Yellow, g.Blue, g.Magenta, g.Cyan, g.White})
	}
	return out
}

// ansiField names the color at index i of Theme.ANSI, for example
// ansi.bright.red.
func ansiField(i int) string {
	return "ansi." + ansiGroups[i/8] + "." + ansiNames[i%8]
}

// onlyOverrides reports whether v sets no field but overrides.
func (v rawVariant) onlyOverrides() bool {
	return v.ANSI == nil && v.DartName+v.Name == "" &&
		!slices.ContainsFunc(baseFields, func(f baseField) bool { return f.raw(&v) != "" })
}

// variants returns the variant blocks of e that are set, dark first.
func (e rawEntry) variants() []variantBlock {
	var out []variantBlock
	if e.Dark != nil {
		out = append(out, variantBlock{true, e.Dark})
	}
	if e.Light != nil {
		out = append(out, variantBlock{false, e.Light})
	}
	return out
}

type variantBlock struct {
	dark bool
	v    *rawVariant
}

// builtins parses themes.yaml once.
var builtins = sync.OnceValue(func() []Theme {
	ts, err := parse(themesYAML)
	if err != nil {
		panic(fmt.Errorf("theme: themes.yaml: %w", err))
	}
	return ts
})

// All returns every built-in theme variant, in the order of themes.yaml.
func All() []Theme {
	return slices.Clone(builtins())
}

// Lookup returns the built-in variant of family id that is dark or light.
func Lookup(id string, dark bool) (Theme, bool) {
	return Find(builtins(), id, dark)
}

// Find returns the variant in ts of family id that is dark or light.
func Find(ts []Theme, id string, dark bool) (Theme, bool) {
	if i := slices.IndexFunc(ts, func(t Theme) bool { return t.Is(id, dark) }); i >= 0 {
		return ts[i], true
	}
	return Theme{}, false
}

// parse reads the built-in themes. Each variant must give every field,
// dart_name too.
func parse(data []byte) ([]Theme, error) {
	entries, err := decodeEntries(data)
	if err != nil {
		return nil, err
	}
	var out []Theme
	for _, e := range entries {
		if err := checkID(e.ID); err != nil {
			return nil, err
		}
		top, err := parseOverrides(e.Overrides)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", e.ID, err)
		}
		vs := e.variants()
		if len(vs) == 0 {
			return nil, fmt.Errorf("%s: give a dark or light variant", e.ID)
		}
		for _, b := range vs {
			t, err := b.v.build(e.ID, b.dark, nil, true)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", idLabel(e.ID, b.dark), err)
			}
			t.Overrides = layer(top, t.Overrides)
			out = append(out, t)
		}
	}
	return out, nil
}

// decodeEntries parses a theme file: one list of entries. An empty document
// is an empty list.
func decodeEntries(data []byte) ([]rawEntry, error) {
	// The node checks run first: their errors are clearer than the decoder's.
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if err := checkColorNodes(&doc); err != nil {
		return nil, err
	}
	var entries []rawEntry
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&entries); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if err := dec.Decode(new(yaml.Node)); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("more than one YAML document; put all themes in one list")
	}
	return entries, nil
}

// baseField is a variant field that holds a base color: its YAML name, its
// value in a rawVariant, and its field in a Theme.
type baseField struct {
	name string
	raw  func(*rawVariant) string
	dst  func(*Theme) *color.Color
}

var baseFields = []baseField{
	{"bg0", func(v *rawVariant) string { return v.Bg0 }, func(t *Theme) *color.Color { return &t.Bg0 }},
	{"bg1", func(v *rawVariant) string { return v.Bg1 }, func(t *Theme) *color.Color { return &t.Bg1 }},
	{"bg2", func(v *rawVariant) string { return v.Bg2 }, func(t *Theme) *color.Color { return &t.Bg2 }},
	{"fg0", func(v *rawVariant) string { return v.Fg0 }, func(t *Theme) *color.Color { return &t.Fg0 }},
	{"fg1", func(v *rawVariant) string { return v.Fg1 }, func(t *Theme) *color.Color { return &t.Fg1 }},
	{"dim", func(v *rawVariant) string { return v.Dim }, func(t *Theme) *color.Color { return &t.Dim }},
	{"red", func(v *rawVariant) string { return v.Red }, func(t *Theme) *color.Color { return &t.Red }},
	{"orange", func(v *rawVariant) string { return v.Orange }, func(t *Theme) *color.Color { return &t.Orange }},
	{"yellow", func(v *rawVariant) string { return v.Yellow }, func(t *Theme) *color.Color { return &t.Yellow }},
	{"green", func(v *rawVariant) string { return v.Green }, func(t *Theme) *color.Color { return &t.Green }},
	{"aqua", func(v *rawVariant) string { return v.Aqua }, func(t *Theme) *color.Color { return &t.Aqua }},
	{"blue", func(v *rawVariant) string { return v.Blue }, func(t *Theme) *color.Color { return &t.Blue }},
	{"purple", func(v *rawVariant) string { return v.Purple }, func(t *Theme) *color.Color { return &t.Purple }},
	{"terminal_fg", func(v *rawVariant) string { return v.TerminalFg }, func(t *Theme) *color.Color { return &t.TerminalFg }},
	{"terminal_bg", func(v *rawVariant) string { return v.TerminalBg }, func(t *Theme) *color.Color { return &t.TerminalBg }},
}

func isBaseField(name string) bool {
	return slices.ContainsFunc(baseFields, func(f baseField) bool { return f.name == name })
}

// checkColorNodes rejects a variant color with no value. YAML reads an
// unquoted #rrggbb as a comment, so `red: #ff5f5f` is null, and a change
// block would skip it silently. parseOverrides rejects a null override. It
// also checks the shape of ansi, so that a bad shape gets a clear error.
func checkColorNodes(doc *yaml.Node) error {
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.SequenceNode {
		return nil
	}
	for _, entry := range doc.Content[0].Content {
		for _, v := range mapValues(entry) {
			if v.key.Value != "dark" && v.key.Value != "light" {
				continue
			}
			for _, f := range mapValues(v.val) {
				switch {
				case f.key.Value == "ansi":
					if err := checkANSINode(f.key, f.val); err != nil {
						return err
					}
				case isBaseField(f.key.Value) && isNull(f.val):
					return nullColorError(f.key.Line, f.key.Value)
				}
			}
		}
	}
	return nil
}

// checkANSINode checks that val, the value of the ansi key, is a map of the
// normal and bright groups, and that each group maps color names to colors.
func checkANSINode(key, val *yaml.Node) error {
	if val.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: ansi must be a map with the groups %s", key.Line, ansiShape)
	}
	for _, g := range mapValues(val) {
		field := "ansi." + g.key.Value
		if !slices.Contains(ansiGroups[:], g.key.Value) {
			return fmt.Errorf("line %d: unknown group %s (want %s)", g.key.Line, field, ansiShape)
		}
		if g.val.Kind != yaml.MappingNode {
			return fmt.Errorf("line %d: %s must be a map of the colors %s", g.key.Line, field, strings.Join(ansiNames[:], ", "))
		}
		for _, c := range mapValues(g.val) {
			name := field + "." + c.key.Value
			if !slices.Contains(ansiNames[:], c.key.Value) {
				return fmt.Errorf("line %d: unknown color %s (want %s)", c.key.Line, name, strings.Join(ansiNames[:], ", "))
			}
			if isNull(c.val) {
				return nullColorError(c.key.Line, name)
			}
		}
	}
	return nil
}

// ansiShape names the groups of the ansi field.
const ansiShape = "normal and bright"

type mapPair struct{ key, val *yaml.Node }

// mapValues returns the key and value pairs of n, or none if n is not a map.
func mapValues(n *yaml.Node) []mapPair {
	if n.Kind != yaml.MappingNode {
		return nil
	}
	var out []mapPair
	for i := 0; i+1 < len(n.Content); i += 2 {
		out = append(out, mapPair{n.Content[i], n.Content[i+1]})
	}
	return out
}

func isNull(n *yaml.Node) bool {
	return n.Kind == yaml.ScalarNode && n.ShortTag() == "!!null"
}

func nullColorError(line int, field string) error {
	return fmt.Errorf("line %d: %s has no value; %s", line, field, quoteHint)
}

// quoteHint explains the usual cause of a null color.
const quoteHint = `quote the color, for example "#rrggbb" (YAML reads an unquoted # as a comment)`

// idLabel names a variant by its id, for example "nord (dark)".
func idLabel(id string, dark bool) string {
	return fmt.Sprintf("%s (%s)", id, variant(dark))
}

func variant(dark bool) string {
	if dark {
		return "dark"
	}
	return "light"
}

// variantIndex is the index of a variant in a [2]Overrides: 0 light, 1 dark.
func variantIndex(dark bool) int {
	if dark {
		return 1
	}
	return 0
}

// layer merges the overrides in order: a key in a later map wins. It returns
// nil when no map sets a key.
func layer(os ...Overrides) Overrides {
	var out Overrides
	for _, o := range os {
		if len(o) == 0 {
			continue
		}
		if out == nil {
			out = Overrides{}
		}
		maps.Copy(out, o)
	}
	return out
}

// User is what LoadDir reads from the user's theme files.
type User struct {
	ids    []string // the entry ids so far, to find repeats
	themes []userTheme
	// all and derived are the overrides of the _all and _derived entries, by
	// variantIndex.
	all, derived [2]Overrides
}

// userTheme is a variant from a user file. Its Overrides are the file's own.
type userTheme struct {
	Theme
	// base is the overrides of the built-in variant it changes, nil for a
	// new theme.
	base Overrides
}

// Themes returns every theme that appearance.theme can pick: the built-in
// variants, with the user's changes in place, then the user's new themes.
// The overrides apply in this order: the built-in variant's, _all's, then
// the user entry's.
func (u User) Themes() []Theme {
	out := All()
	for i, t := range out {
		out[i].Overrides = layer(t.Overrides, u.all[variantIndex(t.Dark)])
	}
	for _, ut := range u.themes {
		t := ut.Theme
		t.Overrides = layer(ut.base, u.all[variantIndex(t.Dark)], ut.Overrides)
		if i := slices.IndexFunc(out, func(b Theme) bool { return b.Is(t.ID, t.Dark) }); i >= 0 {
			out[i] = t
		} else {
			out = append(out, t)
		}
	}
	return out
}

// Derived returns the overrides for the theme derived from the terminal:
// _all's, then _derived's.
func (u User) Derived(dark bool) Overrides {
	i := variantIndex(dark)
	return layer(u.all[i], u.derived[i])
}

// LoadDir reads the user's theme files in dir: every *.yaml and *.yml file,
// in name order. A file that fails to parse, or that repeats the id of an
// entry before it, is skipped whole, and its error is returned. A missing
// dir is not an error.
func LoadDir(dir string) (User, []error) {
	var u User
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return u, nil
	}
	if err != nil {
		return u, []error{err}
	}
	var errs []error
	for _, e := range entries {
		name := e.Name()
		ext := strings.ToLower(filepath.Ext(name))
		// Dot files are editor lock and swap files, such as Emacs's .#name.yaml.
		if e.IsDir() || strings.HasPrefix(name, ".") || (ext != ".yaml" && ext != ".yml") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err == nil {
			err = u.add(data)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
	}
	return u, errs
}

// add applies one theme file to u. On an error, u does not change.
func (u *User) add(data []byte) error {
	entries, err := decodeEntries(data)
	if err != nil {
		return err
	}
	next := User{ids: slices.Clone(u.ids), themes: slices.Clone(u.themes), all: u.all, derived: u.derived}
	for _, e := range entries {
		if slices.Contains(next.ids, e.ID) {
			return fmt.Errorf("%s is already defined", e.ID)
		}
		next.ids = append(next.ids, e.ID)
		switch e.ID {
		case SpecialAll, SpecialDerived:
			ov, err := e.special()
			if err != nil {
				return fmt.Errorf("%s: %w", e.ID, err)
			}
			if e.ID == SpecialAll {
				next.all = ov
			} else {
				next.derived = ov
			}
		default:
			ts, err := e.userThemes()
			if err != nil {
				return err
			}
			next.themes = append(next.themes, ts...)
		}
	}
	*u = next
	return nil
}

// special reads a _all or _derived entry, which only sets overrides.
func (e rawEntry) special() ([2]Overrides, error) {
	var out [2]Overrides
	top, err := parseOverrides(e.Overrides)
	if err != nil {
		return out, err
	}
	out[0], out[1] = top, top
	for _, b := range e.variants() {
		if !b.v.onlyOverrides() {
			return out, fmt.Errorf("%s: only overrides can be set", variant(b.dark))
		}
		own, err := parseOverrides(b.v.Overrides)
		if err != nil {
			return out, fmt.Errorf("%s: %w", variant(b.dark), err)
		}
		out[variantIndex(b.dark)] = layer(top, own)
	}
	return out, nil
}

// userThemes reads an entry that adds a theme or changes a built-in theme.
// A variant block of a built-in variant changes that variant, and its fields
// are optional. Any other block adds a variant and must give every field.
// Top-level overrides also change the built-in variants without a block.
func (e rawEntry) userThemes() ([]userTheme, error) {
	switch {
	case strings.HasPrefix(e.ID, "_"):
		return nil, fmt.Errorf("%s: unknown special id (want %s or %s)", e.ID, SpecialAll, SpecialDerived)
	case e.ID == IDAuto || e.ID == IDDerived:
		return nil, fmt.Errorf("%s: id %q is reserved", e.ID, e.ID)
	}
	if err := checkID(e.ID); err != nil {
		return nil, err
	}
	top, err := parseOverrides(e.Overrides)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", e.ID, err)
	}
	blocks := e.variants()
	if top != nil {
		for _, dark := range []bool{true, false} {
			if _, ok := Lookup(e.ID, dark); ok && !slices.ContainsFunc(blocks, func(b variantBlock) bool { return b.dark == dark }) {
				blocks = append(blocks, variantBlock{dark, &rawVariant{}})
			}
		}
	}
	if len(blocks) == 0 {
		return nil, fmt.Errorf("%s: give a dark or light variant", e.ID)
	}
	var out []userTheme
	for _, b := range blocks {
		var base *Theme
		if t, ok := Lookup(e.ID, b.dark); ok {
			base = &t
		}
		t, err := b.v.build(e.ID, b.dark, base, false)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", idLabel(e.ID, b.dark), err)
		}
		t.Overrides = layer(top, t.Overrides)
		ut := userTheme{Theme: t}
		if base != nil {
			ut.base = base.Overrides
		} else {
			ut.Custom = true
		}
		out = append(out, ut)
	}
	return out, nil
}

// idPattern is a kebab-case id. The TUI also accepts an id in camelCase, so
// an id must not have upper-case letters of its own.
var idPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

func checkID(id string) error {
	if !idPattern.MatchString(id) {
		return fmt.Errorf("id %q is not kebab-case (a-z, 0-9 and -)", id)
	}
	return nil
}

// build makes the variant of id from v. Without a base, v must give every
// field. With one, a field that v leaves out keeps the base's value. The
// result's Overrides are v's own.
func (v rawVariant) build(id string, dark bool, base *Theme, requireDart bool) (Theme, error) {
	t := Theme{ID: id, Dark: dark}
	if base != nil {
		t = *base
	}
	t.Overrides = nil
	if v.Name != "" {
		t.Name = v.Name
	} else if base == nil {
		return t, fmt.Errorf("name is required")
	}
	if v.DartName != "" {
		t.DartName = v.DartName
	} else if requireDart {
		return t, fmt.Errorf("dart_name is required")
	}
	var err error
	set := func(dst *color.Color, field, s string) {
		if err != nil {
			return
		}
		if s == "" {
			if base == nil {
				err = fmt.Errorf("%s is required", field)
			}
			return
		}
		c, e := parseHex(s)
		if e != nil {
			err = fmt.Errorf("%s: %w", field, e)
			return
		}
		*dst = c
	}
	for _, f := range baseFields {
		set(f.dst(&t), f.name, f.raw(&v))
	}
	if err != nil {
		return t, err
	}
	var ansi rawANSI
	if v.ANSI != nil {
		ansi = *v.ANSI
	}
	for i, s := range ansi.colors() {
		set(&t.ANSI[i], ansiField(i), s)
	}
	if err != nil {
		return t, err
	}
	t.Overrides, err = parseOverrides(v.Overrides)
	return t, err
}

// parseOverrides flattens the one level of scopes in raw into dotted key
// names, and checks each against Keys.
func parseOverrides(raw map[string]any) (Overrides, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := Overrides{}
	set := func(name string, v any) error {
		k, ok := LookupKey(name)
		if !ok {
			if isScope(name) {
				return fmt.Errorf("override %s is a scope, not a key; set its keys in a nested map", name)
			}
			return fmt.Errorf("unknown override %q", name)
		}
		if v == nil {
			return fmt.Errorf("override %s has no value; %s", name, quoteHint)
		}
		s, ok := v.(string)
		if !ok {
			return fmt.Errorf("override %s: want a quoted #rrggbb color, not %s", name, yamlKind(v))
		}
		if s == "none" {
			if !k.AllowNone {
				return fmt.Errorf("override %s: none is not allowed", name)
			}
			out[name] = None
			return nil
		}
		c, err := parseHex(s)
		if err != nil {
			return fmt.Errorf("override %s: %w", name, err)
		}
		out[name] = c
		return nil
	}
	for _, key := range slices.Sorted(maps.Keys(raw)) {
		scope, isScope := scopeMap(raw[key])
		if !isScope {
			if strings.Contains(key, ".") {
				return nil, fmt.Errorf("override %q: write a scope as a nested map", key)
			}
			if err := set(key, raw[key]); err != nil {
				return nil, err
			}
			continue
		}
		if _, isKey := LookupKey(key); isKey {
			return nil, fmt.Errorf("override %s is a key, not a scope", key)
		}
		for _, name := range slices.Sorted(maps.Keys(scope)) {
			if err := set(key+"."+name, scope[name]); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// isScope reports whether name is the scope of a key, as status is the scope
// of status.waiting.
func isScope(name string) bool {
	return slices.ContainsFunc(Keys, func(k Key) bool { return strings.HasPrefix(k.Name, name+".") })
}

// yamlKind names the YAML type of a decoded value that is not a string.
func yamlKind(v any) string {
	switch v.(type) {
	case bool:
		return "a boolean"
	case int, int64, uint64, float64:
		return "a number"
	case []any:
		return "a list"
	case map[string]any, map[any]any:
		return "a nested map"
	}
	return fmt.Sprintf("a %T", v)
}

// scopeMap returns the children of a scope with string names. YAML decodes a
// map with integer keys (team: {1: ...}) as map[any]any.
func scopeMap(v any) (map[string]any, bool) {
	switch m := v.(type) {
	case map[string]any:
		return m, true
	case map[any]any:
		out := make(map[string]any, len(m))
		for k, c := range m {
			out[fmt.Sprint(k)] = c
		}
		return out, true
	}
	return nil, false
}

func parseHex(s string) (color.Color, error) {
	if len(s) != 7 || s[0] != '#' {
		return nil, fmt.Errorf("%q is not #rrggbb", s)
	}
	n, err := strconv.ParseUint(s[1:], 16, 24)
	if err != nil {
		return nil, fmt.Errorf("%q is not #rrggbb", s)
	}
	return color.RGBA{R: uint8(n >> 16), G: uint8(n >> 8), B: uint8(n), A: 0xff}, nil
}
