package session

import (
	"os"
	"time"
)

// FileActivity is a file's mod time as RFC3339 UTC, the LastActivity of a
// session whose agent appends to that file as it works. It is "" when the
// path is empty or cannot be read.
func FileActivity(path string) string {
	fi, err := os.Stat(path)
	if err != nil {
		return ""
	}
	return fi.ModTime().UTC().Format(time.RFC3339)
}
