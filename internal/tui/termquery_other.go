//go:build !(darwin || linux || freebsd || netbsd || openbsd)

package tui

import "time"

// queryTTY is not supported on this platform; it returns an empty palette.
func queryTTY(time.Duration) termPalette { return termPalette{} }
