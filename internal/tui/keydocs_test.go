package tui

import (
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
)

// keyWhere names the part of a section where a binding's keys work, when that
// is less than the section.
var keyWhere = map[[2]string]string{
	{"transcript", historySessionsKeys.Info.defKey}: "past transcript",
}

func commandTable() string {
	// A key that works in fewer sections than its command does names them,
	// or the sections it does not work in when that list is shorter.
	type column struct {
		keys []string
		secs map[string][]string
	}
	type row struct {
		sections        []string
		builtin, mapped column
	}
	rows := map[string]*row{}
	add := func(c *column, toks, sec string) {
		for _, tok := range strings.Fields(toks) {
			v := "`" + tok + "`"
			if !slices.Contains(c.keys, v) {
				c.keys = append(c.keys, v)
			}
			if !slices.Contains(c.secs[v], sec) {
				c.secs[v] = append(c.secs[v], sec)
			}
		}
	}
	for section, bs := range screenBindings {
		for _, b := range bs {
			r := rows[b.name]
			if r == nil {
				r = &row{builtin: column{secs: map[string][]string{}}, mapped: column{secs: map[string][]string{}}}
				rows[b.name] = r
			}
			label := section
			if o := sectionOffers[section]; o.where != "" && offersKey(o.keys, b) {
				label += " (" + o.where + ")"
			}
			if !slices.Contains(r.sections, label) {
				r.sections = append(r.sections, label)
			}
			keySec := label
			if w := keyWhere[[2]string{section, b.defKey}]; w != "" {
				keySec = w
			}
			add(&r.builtin, b.defaults+" "+b.quiet, keySec)
			add(&r.mapped, b.maps, keySec)
		}
	}
	keys := func(c column, sections []string) string {
		slices.Sort(c.keys)
		out := make([]string, len(c.keys))
		for i, v := range c.keys {
			out[i] = v
			secs := slices.Sorted(slices.Values(c.secs[v]))
			if slices.Equal(secs, sections) {
				continue
			}
			var not []string
			for _, sec := range sections {
				if !slices.Contains(secs, sec) {
					not = append(not, sec)
				}
			}
			if len(not) < len(secs) {
				out[i] += " (not " + strings.Join(not, ", ") + ")"
			} else {
				out[i] += " (" + strings.Join(secs, ", ") + ")"
			}
		}
		return strings.Join(out, " ")
	}
	var b strings.Builder
	b.WriteString("| Command | Action | Sections | Built-in keys | Default mappings |\n|---|---|---|---|---|\n")
	for _, name := range slices.Sorted(maps.Keys(rows)) {
		r := rows[name]
		slices.Sort(r.sections)
		act := ""
		if a := actionFor(name); a != "" {
			act = "`" + a + "`"
		}
		b.WriteString("| `" + name + "` | " + act + " | " + strings.Join(r.sections, ", ") + " | " + keys(r.builtin, r.sections) + " | " + keys(r.mapped, r.sections) + " |\n")
	}
	return b.String()
}

func TestDocsListEveryCommand(t *testing.T) {
	data, err := os.ReadFile("../../docs/guide/tui.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(data)
	start := strings.Index(doc, "<!-- keymap-commands:start -->\n")
	end := strings.Index(doc, "<!-- keymap-commands:end -->")
	if start < 0 || end < 0 {
		t.Fatal("tui.md has no keymap-commands markers")
	}
	got := doc[start+len("<!-- keymap-commands:start -->\n") : end]
	if want := commandTable(); got != want {
		t.Errorf("the command table in tui.md is out of date; replace it with:\n%s", want)
	}
}
