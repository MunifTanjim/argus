//go:build unix

package node

import (
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"

	"github.com/MunifTanjim/argus/internal/config"
)

// TestLoadScreenConfigFIFO: a FIFO init.lua is refused at once; reading it
// would block until a writer opens it.
func TestLoadScreenConfigFIFO(t *testing.T) {
	path := filepath.Join(t.TempDir(), "init.lua")
	if err := syscall.Mkfifo(path, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, errs := LoadScreenConfig(path, config.DefaultScreenConfig())
	if !strings.Contains(errs.Lua, "is not a regular file") || len(errs.Keys) != 0 {
		t.Errorf("errs = %+v", errs)
	}
	if !reflect.DeepEqual(cfg, config.DefaultScreenConfig()) {
		t.Errorf("cfg = %+v, want the defaults", cfg)
	}
}
