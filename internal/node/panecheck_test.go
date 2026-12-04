package node

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/MunifTanjim/argus/internal/adapter/claudecode"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/tmux"
)

// A Claude on another terminal, inheriting $TMUX_PANE, whose first event beats
// its session file is given the pane. Once the file is there, the pane is taken
// back and goes to the session that runs in it.
func TestInheritedPaneGivenEarlyIsTakenBack(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	ctx := context.Background()
	tmuxClient := tmux.New("argus-pane-test")
	t.Cleanup(func() { _ = tmuxClient.KillServer(context.Background()) })
	paneID, err := tmuxClient.NewSession(ctx, tmux.NewSessionOpts{Name: "owner", Command: "/bin/sh"})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	panes, err := tmuxClient.ListPanes(ctx)
	if err != nil || len(panes) == 0 {
		t.Fatalf("ListPanes: err=%v len=%d", err, len(panes))
	}
	tty := claudecode.NormalizeTTYForTest(panes[0].TTY)

	d, srv := modTestNodeWith(t, map[session.TmuxServer]*tmux.Client{session.TmuxServerDefault: tmuxClient})
	procDir := t.TempDir()
	claudecode.SetSessionsDirForTest(procDir)
	t.Cleanup(func() { claudecode.SetSessionsDirForTest("") })
	t.Cleanup(claudecode.SetRunPSForTest(func() (string, error) {
		return "10 " + tty + " S+ claude\n20 ttys999 S+ claude\n", nil
	}))
	writeSession := func(pid, id string) {
		if err := os.WriteFile(filepath.Join(procDir, pid+".json"),
			[]byte(`{"pid":`+pid+`,"sessionId":"`+id+`","cwd":"/repo","entrypoint":"cli"}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	paneOf := func(id string) string {
		s, _ := d.reg.FindByAgentSession(claudecode.Agent, id)
		return s.Tmux.PaneID
	}
	ghostEvent := func() {
		modPost(t, ctx, srv.URL+"/claude/event", map[string]any{
			"event": "UserPromptSubmit", "tmuxPane": paneID, "tmux": "/tmp/tmux/default,1,0",
			"payload": map[string]any{"session_id": "ghost", "cwd": "/repo"},
		}, nil)
	}

	writeSession("10", "owner")
	d.scan(ctx)
	if got := paneOf("owner"); got != paneID {
		t.Fatalf("owner pane = %q, want %q", got, paneID)
	}
	ghostEvent() // before Claude wrote the ghost's session file: nothing to check
	if got := paneOf("ghost"); got != paneID {
		t.Fatalf("ghost pane = %q, want the unchecked %q", got, paneID)
	}
	writeSession("20", "ghost")
	ghostEvent()
	if got := paneOf("ghost"); got != "" {
		t.Errorf("ghost pane = %q, want it taken back", got)
	}
	waitFor(t, func() bool { return paneOf("owner") == paneID && paneOf("ghost") == "" })
}
