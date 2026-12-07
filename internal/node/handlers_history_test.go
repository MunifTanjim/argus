package node

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MunifTanjim/argus/internal/adapter"
	"github.com/MunifTanjim/argus/internal/adapter/claudecode"
	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/session"
)

const historyUserLine = `{"uuid":"u1","type":"user","timestamp":"2025-06-15T10:00:00Z","message":{"role":"user","content":"go"}}`

// writeHistorySpawnFixture writes a session of before's lines and a Task that
// spawns subagent A, with agentA's lines in A's transcript, under a temp
// projects root. It points HOME at the root so safeProjectsPath accepts the
// path. Returns the session transcript path and the subagents directory.
func writeHistorySpawnFixture(t *testing.T, before, agentA []string) (root, sd string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	proj := filepath.Join(home, ".claude", "projects", "demo")
	sd = filepath.Join(proj, "sess", "subagents")
	if err := os.MkdirAll(sd, 0o755); err != nil {
		t.Fatal(err)
	}
	root = filepath.Join(proj, "sess.jsonl")
	writeHistoryLines(t, root, append(before,
		`{"uuid":"a1","type":"assistant","timestamp":"2025-06-15T10:00:01Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"tool-gp","name":"Task","input":{"subagent_type":"general-purpose","description":"d"}}]}}`,
		`{"uuid":"r1","type":"user","timestamp":"2025-06-15T10:00:30Z","isMeta":true,"sourceToolUseID":"tool-gp","toolUseResult":{"agentId":"A"},"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tool-gp","content":"done"}]}}`,
	)...)
	writeHistoryLines(t, filepath.Join(sd, "agent-A.jsonl"), agentA...)
	writeHistoryLines(t, filepath.Join(sd, "agent-A.meta.json"), `{"agentType":"general-purpose","spawnDepth":1}`)
	return root, sd
}

func writeHistoryLines(t *testing.T, path string, lines ...string) {
	t.Helper()
	content := ""
	for _, l := range lines {
		content += strings.TrimSuffix(l, "\n") + "\n"
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// writeHistoryNestedFixture writes a session (general-purpose A → Explore B).
// Returns the session transcript path.
func writeHistoryNestedFixture(t *testing.T) string {
	t.Helper()
	root, sd := writeHistorySpawnFixture(t, []string{historyUserLine}, []string{
		`{"uuid":"au1","type":"user","timestamp":"2025-06-15T10:00:02Z","isSidechain":true,"message":{"role":"user","content":"d"}}`,
		`{"uuid":"aa1","type":"assistant","timestamp":"2025-06-15T10:00:03Z","isSidechain":true,"message":{"role":"assistant","content":[{"type":"tool_use","id":"tool-ex","name":"Task","input":{"subagent_type":"Explore","description":"e"}}]}}`,
		`{"uuid":"ar1","type":"user","timestamp":"2025-06-15T10:00:20Z","isSidechain":true,"isMeta":true,"sourceToolUseID":"tool-ex","toolUseResult":{"agentId":"B"},"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tool-ex","content":"f"}]}}`,
	})
	writeHistoryLines(t, filepath.Join(sd, "agent-B.jsonl"),
		`{"uuid":"bu1","type":"user","timestamp":"2025-06-15T10:00:04Z","isSidechain":true,"message":{"role":"user","content":"e"}}`,
	)
	return root
}

func subagentEntryIn(entries []claudecode.Entry) (claudecode.Entry, bool) {
	for _, e := range entries {
		if e.Kind == claudecode.EntrySubagent {
			return e, true
		}
	}
	return claudecode.Entry{}, false
}

func TestHandleHistorySessions_EmptyProjectDirIsUnknownBucket(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".claude", "projects"), 0o755); err != nil {
		t.Fatal(err)
	}
	d := &Node{adapterList: []adapter.Adapter{claudecode.New()}}
	params, _ := json.Marshal(api.HistorySessionsParams{ProjectDir: ""})
	res, err := d.handleHistorySessions(context.Background(), params)
	if err != nil {
		t.Fatalf("empty project_dir must be accepted (unknown bucket), got error: %v", err)
	}
	if _, ok := res.(session.HistorySessionPage); !ok {
		t.Fatalf("expected HistorySessionPage, got %T", res)
	}
}

func TestHandleHistoryTranscript_NestedByAgentID(t *testing.T) {
	root := writeHistoryNestedFixture(t)
	d := &Node{adapterList: []adapter.Adapter{claudecode.New()}}
	params, _ := json.Marshal(api.HistoryTranscriptParams{TranscriptPath: root, AgentID: "A"})
	res, err := d.handleHistoryTranscript(context.Background(), params)
	if err != nil {
		t.Fatal(err)
	}
	view := res.(claudecode.TranscriptView)
	it, ok := subagentEntryIn(view.Entries)
	if !ok || len(it.Subagents) == 0 || it.Subagents[0].ID != "B" {
		t.Fatalf("nested view should expose child B, got ok=%v subagents=%+v", ok, it.Subagents)
	}
}

func TestHandleHistoryTranscript_UnknownAgentID(t *testing.T) {
	root := writeHistoryNestedFixture(t)
	d := &Node{adapterList: []adapter.Adapter{claudecode.New()}}
	params, _ := json.Marshal(api.HistoryTranscriptParams{TranscriptPath: root, AgentID: "nope"})
	if _, err := d.handleHistoryTranscript(context.Background(), params); err == nil {
		t.Fatal("expected error for unknown agent_id")
	}
}

func TestHistorySessionsStampResumable(t *testing.T) {
	// Seed a real Claude session under a temp HOME so the handler returns a
	// non-empty page; every real adapter is resumable today, so each returned
	// session must be stamped resumable. This asserts the stamping happens.
	writeHistoryNestedFixture(t)
	d := &Node{adapterList: []adapter.Adapter{claudecode.New()}}

	pres, err := d.handleHistoryProjects(context.Background(), nil)
	if err != nil {
		t.Fatalf("handleHistoryProjects: %v", err)
	}
	projects, ok := pres.([]session.HistoryProject)
	if !ok {
		t.Fatalf("expected []session.HistoryProject, got %T", pres)
	}
	var projectDir string
	for _, p := range projects {
		if p.SessionCount > 0 {
			projectDir = p.ProjectDir
			break
		}
	}
	if projectDir == "" {
		t.Fatal("fixture produced no project with sessions")
	}

	raw, err := json.Marshal(api.HistorySessionsParams{ProjectDir: projectDir})
	if err != nil {
		t.Fatal(err)
	}
	res, err := d.handleHistorySessions(context.Background(), raw)
	if err != nil {
		t.Fatalf("handleHistorySessions: %v", err)
	}
	page, ok := res.(session.HistorySessionPage)
	if !ok {
		t.Fatalf("expected session.HistorySessionPage, got %T", res)
	}
	if len(page.Items) == 0 {
		t.Fatal("expected at least one seeded session to exercise stamping")
	}
	for _, s := range page.Items {
		if !s.Resumable {
			t.Fatalf("session %q not stamped resumable", s.SessionID)
		}
	}
}

type fakeHistoryAdapter struct {
	adapter.Adapter
	projects []session.HistoryProject
}

func (f fakeHistoryAdapter) Agent() string { return "fake" }
func (f fakeHistoryAdapter) ListHistoryProjects() ([]session.HistoryProject, error) {
	return f.projects, nil
}

func TestHandleHistoryProjectsMarksMissingDirs(t *testing.T) {
	here := t.TempDir()
	gone := filepath.Join(here, "gone")
	d := New()
	d.adapterList = []adapter.Adapter{fakeHistoryAdapter{projects: []session.HistoryProject{
		{ProjectDir: "a", Cwd: here},
		{ProjectDir: "b", Cwd: gone},
		{ProjectDir: "c"}, // unknown cwd is not missing
	}}}
	res, err := d.handleHistoryProjects(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, p := range res.([]session.HistoryProject) {
		got[p.ProjectDir] = p.Missing
	}
	if got["a"] || !got["b"] || got["c"] {
		t.Fatalf("missing flags = %v, want only b", got)
	}
}

func writeHistoryGroupFixture(t *testing.T) string {
	t.Helper()
	sideUser := strings.Replace(historyUserLine, `"type":"user"`, `"type":"user","isSidechain":true`, 1)
	root, _ := writeHistorySpawnFixture(t,
		[]string{historyUserLine, claudeToolLine("ta", "/x/a.go"), claudeToolLine("tb", "/x/b.go")},
		[]string{sideUser, claudeToolLine("sa", "/y/a.go"), claudeToolLine("sb", "/y/b.go")},
	)
	return root
}

func TestHistoryTranscriptHasGroups(t *testing.T) {
	root := writeHistoryGroupFixture(t)
	d := &Node{adapterList: []adapter.Adapter{claudecode.New()}}

	res, err := d.handleHistoryTranscript(context.Background(), mustJSON(api.HistoryTranscriptParams{TranscriptPath: root}))
	if err != nil {
		t.Fatal(err)
	}
	es := res.(claudecode.TranscriptView).Entries
	if len(es) < 3 || es[1].Group != nil || es[2].Group == nil || es[2].Group.Count != 2 {
		t.Fatalf("main entries = %+v", es)
	}

	res, err = d.handleHistoryTranscript(context.Background(), mustJSON(api.HistoryTranscriptParams{TranscriptPath: root, AgentID: "A"}))
	if err != nil {
		t.Fatal(err)
	}
	es = res.(claudecode.TranscriptView).Entries
	if len(es) < 3 || es[1].Group != nil || es[2].Group == nil || es[2].Group.Count != 2 {
		t.Fatalf("subagent entries = %+v", es)
	}
}
