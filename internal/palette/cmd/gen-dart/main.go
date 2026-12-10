// Command gen-dart writes app/lib/ui/theme/palettes.g.dart from the palette
// registry. Run it from the repo root.
package main

import (
	"fmt"
	"os"

	"github.com/MunifTanjim/argus/internal/palette"
)

const out = "app/lib/ui/theme/palettes.g.dart"

func main() {
	if err := os.WriteFile(out, palette.Dart(), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "gen-dart:", err)
		os.Exit(1)
	}
}
