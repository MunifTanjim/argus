package theme

import (
	"fmt"
	"strings"
)

// Markers delimit the generated override tables in docs/guide/themes.md.
const (
	DocsBegin = "<!-- overrides:begin -->"
	DocsEnd   = "<!-- overrides:end -->"
)

// OverridesDoc returns the override tables for themes.md: one markdown
// table per key group, in Keys order. The text starts and ends with a newline,
// to sit between DocsBegin and DocsEnd.
func OverridesDoc() string {
	var groups []string
	byGroup := map[string][]Key{}
	for _, k := range Keys {
		if _, ok := byGroup[k.Group]; !ok {
			groups = append(groups, k.Group)
		}
		byGroup[k.Group] = append(byGroup[k.Group], k)
	}
	var b strings.Builder
	b.WriteString("\n")
	for _, g := range groups {
		b.WriteString("\n### " + g + "\n\n")
		b.WriteString("| Key | Default | Clients | Meaning |\n|---|---|---|---|\n")
		for _, k := range byGroup[g] {
			b.WriteString("| `" + k.Name + "` | " + k.Default + " | " + clientsText(k.Clients) + " | " + k.Meaning + " |\n")
		}
	}
	return b.String() + "\n"
}

func clientsText(c Client) string {
	switch c {
	case App:
		return "App"
	case TUI:
		return "TUI"
	}
	return "App, TUI"
}

// ReplaceOverridesDoc returns doc with the text between DocsBegin and DocsEnd
// replaced by OverridesDoc. Each marker must appear exactly once, begin first.
func ReplaceOverridesDoc(doc string) (string, error) {
	if n := strings.Count(doc, DocsBegin); n != 1 {
		return "", fmt.Errorf("want one %s marker, found %d", DocsBegin, n)
	}
	if n := strings.Count(doc, DocsEnd); n != 1 {
		return "", fmt.Errorf("want one %s marker, found %d", DocsEnd, n)
	}
	i, j := strings.Index(doc, DocsBegin), strings.Index(doc, DocsEnd)
	if j < i {
		return "", fmt.Errorf("%s comes before %s", DocsEnd, DocsBegin)
	}
	return doc[:i+len(DocsBegin)] + OverridesDoc() + doc[j:], nil
}
