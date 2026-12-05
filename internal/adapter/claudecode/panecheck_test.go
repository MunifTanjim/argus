package claudecode

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/MunifTanjim/argus/internal/adapter"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/tmux"
)

func TestVerifyPane(t *testing.T) {
	dir := t.TempDir()
	SetSessionsDirForTest(dir)
	t.Cleanup(func() { SetSessionsDirForTest("") })
	for name, body := range map[string]string{
		"10.json": `{"pid":10,"sessionId":"in-pane"}`,
		"20.json": `{"pid":20,"sessionId":"inherited"}`,
		"30.json": `{"pid":30,"sessionId":"no-tty"}`,
		"40.json": `{"pid":40,"sessionId":"bg-job","jobId":"j1"}`,
		"50.json": `{"pid":50,"sessionId":"not-running"}`,
		"60.json": `{"pid":60,"sessionId":"vscode","entrypoint":"claude-vscode"}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	psCalls := 0
	t.Cleanup(SetRunPSForTest(func() (string, error) {
		psCalls++
		return "10 ttys001 S claude\n20 ttys009 S claude --resume x\n30 ?? S claude\n40 ttys009 S claude\n", nil
	}))
	var listErr error
	a := New().(*ccAdapter)
	a.panes.list = func(context.Context, session.TmuxServer) ([]tmux.Pane, error) {
		return []tmux.Pane{{PaneID: "%0", TTY: "/dev/ttys001"}}, listErr
	}
	verify := func(sid, pane string) string {
		payload, _ := json.Marshal(map[string]any{"session_id": sid})
		out, dropped := a.VerifyPane(context.Background(), adapter.HookEvent{TmuxPane: pane, TmuxSocket: "default", Payload: payload})
		// The dropped claim names what was refused; a kept pane drops nothing.
		switch {
		case out.TmuxPane == "" && pane != "":
			if dropped == nil || dropped.AgentSessionID != sid || dropped.PaneID != pane || dropped.Server != session.TmuxServerDefault {
				t.Errorf("%s/%s: dropped = %+v", sid, pane, dropped)
			}
		case dropped != nil:
			t.Errorf("%s/%s: kept, yet dropped %+v", sid, pane, dropped)
		}
		return out.TmuxPane
	}

	for _, tc := range []struct{ name, sid, pane, want string }{
		{"claude runs in the pane", "in-pane", "%0", "%0"},
		{"pane inherited from another terminal", "inherited", "%0", ""},
		{"pane gone", "in-pane", "%7", ""},
		{"no session file yet", "unknown", "%0", "%0"},
		{"process with no terminal", "no-tty", "%0", "%0"},
		{"background job", "bg-job", "%0", "%0"},
		{"process not seen by ps", "not-running", "%0", "%0"},
		{"VS Code session, once its file is there", "vscode", "%0", ""},
		{"no pane reported", "inherited", "", ""},
	} {
		if got := verify(tc.sid, tc.pane); got != tc.want {
			t.Errorf("%s: pane = %q, want %q", tc.name, got, tc.want)
		}
	}

	// A settled check is not run again.
	before := psCalls
	if verify("inherited", "%0") != "" || verify("in-pane", "%0") != "%0" || verify("no-tty", "%0") != "%0" ||
		verify("vscode", "%0") != "" || psCalls != before {
		t.Errorf("settled checks ran ps again (%d -> %d)", before, psCalls)
	}

	// A failed tmux query leaves the pane as reported, and is asked again.
	listErr = errors.New("tmux gone")
	if got := verify("in-pane", "%1"); got != "%1" {
		t.Errorf("failed query: pane = %q, want it kept", got)
	}
	listErr = nil
	if got := verify("in-pane", "%1"); got != "" {
		t.Errorf("after the query recovers: pane = %q, want dropped", got)
	}
}

// Before discovery wires the tmux clients, panes are taken as reported.
func TestVerifyPaneWithoutClients(t *testing.T) {
	a := New().(*ccAdapter)
	ev := adapter.HookEvent{TmuxPane: "%0", Payload: json.RawMessage(`{"session_id":"s"}`)}
	if got, dropped := a.VerifyPane(context.Background(), ev); got.TmuxPane != "%0" || dropped != nil {
		t.Errorf("pane = %q, want %%0", got.TmuxPane)
	}
}
