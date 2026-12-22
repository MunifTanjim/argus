// Package tmuxtest isolates the tmux servers a test binary starts.
package tmuxtest

import "os"

// Isolate gives this test process its own tmux socket directory, so concurrent
// test processes never share a server, and runs pane commands through /bin/sh:
// a login zsh still starting when its test server dies blocks forever opening
// the dead pty and leaks it. Call it from TestMain; the returned func removes
// the directory.
func Isolate() (cleanup func()) {
	os.Setenv("SHELL", "/bin/sh")
	os.Unsetenv("TMUX") // else the default server resolves to the caller's tmux
	// Short and under /tmp, not $TMPDIR, to keep socket paths (dir + name)
	// within the 104-byte limit; macOS's $TMPDIR alone is about 50.
	dir, err := os.MkdirTemp("/tmp", "t")
	if err != nil {
		panic(err)
	}
	os.Setenv("TMUX_TMPDIR", dir)
	return func() { os.RemoveAll(dir) }
}
