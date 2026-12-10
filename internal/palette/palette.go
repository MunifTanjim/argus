// Package palette holds the color palettes shared by the argus app and TUI.
// The palettes live in palettes.yaml.
package palette

import (
	"bytes"
	_ "embed"
	"fmt"
	"image/color"
	"reflect"
	"strconv"
	"strings"
	"sync"

	"go.yaml.in/yaml/v3"
)

//go:embed palettes.yaml
var palettesYAML []byte

// Overrides holds the per-token colors a palette sets itself. A nil field
// means the palette does not override that token. The fields mirror
// PaletteOverrides in app/lib/ui/theme/palette.dart.
type Overrides struct {
	SurfaceRaised  color.Color
	TextDim        color.Color
	Accent         color.Color
	ErrorSurface   color.Color
	BlockedSurface color.Color
	BlockedBorder  color.Color
	WaitingSurface color.Color
	WaitingBorder  color.Color
	Warning        color.Color
	Caution        color.Color
	Busy           color.Color
	WorkingBadge   color.Color
	Thinking       color.Color
	ChangeAdded    color.Color
	ChangeModified color.Color
	ChangeDeleted  color.Color
	CommitHash     color.Color
	SyntaxComment  color.Color
	SyntaxTag      color.Color
	SyntaxKeyword  color.Color
	SyntaxString   color.Color
	SyntaxNumber   color.Color
	SyntaxBuiltIn  color.Color
	SyntaxFunction color.Color
	SyntaxVariable color.Color
	SyntaxMeta     color.Color
}

// Palette is the base colors of one theme. Every color is a color.RGBA.
type Palette struct {
	// ID is the family id: gruvbox, catppuccin, tokyo-night, nord, solarized
	// or kanagawa.
	ID string
	// DartName is the name of the palette's constant in the app's palettes.dart.
	DartName string
	Name     string
	Dark     bool

	Bg0, Bg1, Bg2                                  color.Color
	Fg0, Fg1, Dim                                  color.Color
	Red, Orange, Yellow, Green, Aqua, Blue, Purple color.Color

	// ANSI is the 16 terminal colors: 8 normal, then 8 bright.
	ANSI                   [16]color.Color
	TerminalFg, TerminalBg color.Color

	Overrides Overrides
}

type rawPalette struct {
	ID         string            `yaml:"id"`
	DartName   string            `yaml:"dartName"`
	Name       string            `yaml:"name"`
	Dark       bool              `yaml:"dark"`
	Bg0        string            `yaml:"bg0"`
	Bg1        string            `yaml:"bg1"`
	Bg2        string            `yaml:"bg2"`
	Fg0        string            `yaml:"fg0"`
	Fg1        string            `yaml:"fg1"`
	Dim        string            `yaml:"dim"`
	Red        string            `yaml:"red"`
	Orange     string            `yaml:"orange"`
	Yellow     string            `yaml:"yellow"`
	Green      string            `yaml:"green"`
	Aqua       string            `yaml:"aqua"`
	Blue       string            `yaml:"blue"`
	Purple     string            `yaml:"purple"`
	ANSI       []string          `yaml:"ansi"`
	TerminalFg string            `yaml:"terminalFg"`
	TerminalBg string            `yaml:"terminalBg"`
	Overrides  map[string]string `yaml:"overrides"`
}

var loadPalettes = sync.OnceValues(load)

// All returns every palette, in the order of palettes.yaml.
func All() []Palette {
	return append([]Palette(nil), mustLoad()...)
}

// Lookup returns the palette of family id in the dark or light variant.
func Lookup(id string, dark bool) (Palette, bool) {
	for _, p := range mustLoad() {
		if p.ID == id && p.Dark == dark {
			return p, true
		}
	}
	return Palette{}, false
}

func mustLoad() []Palette {
	ps, err := loadPalettes()
	if err != nil {
		panic(err)
	}
	return ps
}

func load() ([]Palette, error) {
	return parse(palettesYAML)
}

func parse(data []byte) ([]Palette, error) {
	var raws []rawPalette
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&raws); err != nil {
		return nil, fmt.Errorf("palette: parse palettes.yaml: %w", err)
	}
	var out []Palette
	for _, r := range raws {
		p, err := r.build()
		if err != nil {
			return nil, fmt.Errorf("palette: %s (%s): %w", r.DartName, r.ID, err)
		}
		out = append(out, p)
	}
	return out, nil
}

func (r rawPalette) build() (Palette, error) {
	p := Palette{ID: r.ID, DartName: r.DartName, Name: r.Name, Dark: r.Dark}
	if r.ID == "" || r.DartName == "" || r.Name == "" {
		return p, fmt.Errorf("id, dartName and name are required")
	}
	var err error
	set := func(dst *color.Color, field, s string) {
		if err != nil {
			return
		}
		c, e := parseHex(s)
		if e != nil {
			err = fmt.Errorf("%s: %w", field, e)
			return
		}
		*dst = c
	}
	set(&p.Bg0, "bg0", r.Bg0)
	set(&p.Bg1, "bg1", r.Bg1)
	set(&p.Bg2, "bg2", r.Bg2)
	set(&p.Fg0, "fg0", r.Fg0)
	set(&p.Fg1, "fg1", r.Fg1)
	set(&p.Dim, "dim", r.Dim)
	set(&p.Red, "red", r.Red)
	set(&p.Orange, "orange", r.Orange)
	set(&p.Yellow, "yellow", r.Yellow)
	set(&p.Green, "green", r.Green)
	set(&p.Aqua, "aqua", r.Aqua)
	set(&p.Blue, "blue", r.Blue)
	set(&p.Purple, "purple", r.Purple)
	set(&p.TerminalFg, "terminalFg", r.TerminalFg)
	set(&p.TerminalBg, "terminalBg", r.TerminalBg)
	if err != nil {
		return p, err
	}
	if len(r.ANSI) != len(p.ANSI) {
		return p, fmt.Errorf("ansi has %d colors, want %d", len(r.ANSI), len(p.ANSI))
	}
	for i, s := range r.ANSI {
		set(&p.ANSI[i], fmt.Sprintf("ansi[%d]", i), s)
	}
	if err != nil {
		return p, err
	}
	ov := reflect.ValueOf(&p.Overrides).Elem()
	for key, s := range r.Overrides {
		if key == "" {
			return p, fmt.Errorf("empty override name")
		}
		name := strings.ToUpper(key[:1]) + key[1:]
		f := ov.FieldByName(name)
		if !f.IsValid() || strings.ToLower(name[:1])+name[1:] != key {
			return p, fmt.Errorf("unknown override %q", key)
		}
		c, e := parseHex(s)
		if e != nil {
			return p, fmt.Errorf("override %s: %w", key, e)
		}
		f.Set(reflect.ValueOf(&c).Elem())
	}
	return p, nil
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
