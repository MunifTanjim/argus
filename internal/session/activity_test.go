package session

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFileActivity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	mt := time.Date(2026, 1, 2, 10, 5, 0, 0, time.FixedZone("x", 6*3600))
	if err := os.Chtimes(path, mt, mt); err != nil {
		t.Fatal(err)
	}
	if got := FileActivity(path); got != "2026-01-02T04:05:00Z" {
		t.Errorf("FileActivity = %q, want the mod time in UTC", got)
	}
	for _, p := range []string{"", filepath.Join(t.TempDir(), "missing")} {
		if got := FileActivity(p); got != "" {
			t.Errorf("FileActivity(%q) = %q, want empty", p, got)
		}
	}
}
