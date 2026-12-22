package claudecode

import (
	"os"
	"testing"

	"github.com/MunifTanjim/argus/internal/tmux/tmuxtest"
)

func TestMain(m *testing.M) {
	cleanup := tmuxtest.Isolate()
	code := m.Run()
	cleanup()
	os.Exit(code)
}
