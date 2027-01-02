package main

import (
	"io"
	"log"
	"log/slog"
	"os"
	"testing"

	"github.com/MunifTanjim/argus/internal/config"
)

// At the default level a command drops the client's warnings, such as a
// failed direct link to a node it does not use; at debug it keeps them.
func TestQuietClientLogs(t *testing.T) {
	orig, origLevel := log.Writer(), config.LogLevel.Level()
	t.Cleanup(func() { log.SetOutput(orig); config.LogLevel.Set(origLevel) })

	log.SetOutput(os.Stderr)
	config.LogLevel.Set(slog.LevelInfo)
	quietClientLogs()
	if log.Writer() != io.Discard {
		t.Fatalf("info: client logs go to %v, want discarded", log.Writer())
	}

	log.SetOutput(os.Stderr)
	config.LogLevel.Set(slog.LevelDebug)
	quietClientLogs()
	if log.Writer() != os.Stderr {
		t.Fatalf("debug: client logs go to %v, want stderr", log.Writer())
	}
}
