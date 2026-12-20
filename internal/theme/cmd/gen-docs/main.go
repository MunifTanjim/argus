// Command gen-docs rewrites the override tables in docs/guide/themes.md from
// the theme key list. Run it from the repo root.
package main

import (
	"fmt"
	"os"

	"github.com/MunifTanjim/argus/internal/theme"
)

const file = "docs/guide/themes.md"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "gen-docs:", err)
		os.Exit(1)
	}
}

func run() error {
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	s, err := theme.ReplaceOverridesDoc(string(b))
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	return os.WriteFile(file, []byte(s), 0o644)
}
