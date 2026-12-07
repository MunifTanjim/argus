package tui

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/bundle"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/transcript"
)

func copyFileForTest(t *testing.T, src, dst string) error {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

func TestFileClientServesHistory(t *testing.T) {
	// Reuse a real claudecode transcript fixture from the parser testdata.
	fixture := filepath.Join("..", "adapter", "claudecode", "parser", "testdata", "multi_turn.jsonl")
	dir := t.TempDir()
	// Lay the fixture where manifest.Entry points.
	entry := "root/session.jsonl"
	if err := copyFileForTest(t, fixture, filepath.Join(dir, filepath.FromSlash(entry))); err != nil {
		t.Fatalf("fixture unavailable: %v", err)
	}
	m := bundle.Manifest{Agent: "claude", Entry: entry, Metadata: bundle.Metadata{Title: "T"}}
	fc, err := newFileClient(dir, m)
	if err != nil {
		t.Fatal(err)
	}

	var page session.HistorySessionPage
	if err := fc.Call(api.MethodSessionsHistorySessions, api.HistorySessionsParams{}, &page); err != nil {
		t.Fatalf("historySessions: %v", err)
	}
	if len(page.Items) != 1 || page.Items[0].Title != "T" {
		t.Fatalf("want one session titled T, got %+v", page.Items)
	}

	var view transcript.TranscriptView
	if err := fc.Call(api.MethodSessionsHistoryTranscript, api.HistoryTranscriptParams{
		TranscriptPath: filepath.Join(dir, filepath.FromSlash(entry)), Agent: "claude",
	}, &view); err != nil {
		t.Fatalf("historyTranscript: %v", err)
	}
	if len(view.Entries) == 0 {
		t.Fatal("expected entries from fixture")
	}
}

func TestFileClientCloseIdempotent(t *testing.T) {
	fixture := filepath.Join("..", "adapter", "claudecode", "parser", "testdata", "multi_turn.jsonl")
	dir := t.TempDir()
	entry := "root/session.jsonl"
	if err := copyFileForTest(t, fixture, filepath.Join(dir, filepath.FromSlash(entry))); err != nil {
		t.Fatalf("fixture unavailable: %v", err)
	}
	m := bundle.Manifest{Agent: "claude", Entry: entry, Metadata: bundle.Metadata{Title: "T"}}
	fc, err := newFileClient(dir, m)
	if err != nil {
		t.Fatal(err)
	}

	if err := fc.Close(); err != nil && !os.IsNotExist(err) {
		t.Fatalf("first Close: %v", err)
	}
	// Second call must not panic.
	if err := fc.Close(); err != nil {
		t.Fatalf("second Close returned error: %v", err)
	}
}

func TestFileClientSubagentDrill(t *testing.T) {
	// Fixture mirrors the claudecode subagents layout:
	//   destDir/root/session.jsonl             (main transcript)
	//   destDir/root/session/subagents/agent-abc1234.jsonl  (subagent file)
	baseFixture := filepath.Join("..", "adapter", "claudecode", "parser", "testdata", "test-session.jsonl")
	subagentFixture := filepath.Join("..", "adapter", "claudecode", "parser", "testdata", "test-session", "subagents", "agent-abc1234.jsonl")

	dir := t.TempDir()
	entry := "root/session.jsonl"
	entryAbs := filepath.Join(dir, filepath.FromSlash(entry))
	if err := copyFileForTest(t, baseFixture, entryAbs); err != nil {
		t.Fatalf("main fixture unavailable: %v", err)
	}
	// subagentsDir for session.jsonl is session/subagents/
	subDir := filepath.Join(filepath.Dir(entryAbs), "session", "subagents")
	if err := copyFileForTest(t, subagentFixture, filepath.Join(subDir, "agent-abc1234.jsonl")); err != nil {
		t.Fatalf("subagent fixture unavailable: %v", err)
	}

	m := bundle.Manifest{Agent: "claude", Entry: entry, Metadata: bundle.Metadata{Title: "T"}}
	fc, err := newFileClient(dir, m)
	if err != nil {
		t.Fatal(err)
	}
	defer fc.Close()

	var view transcript.TranscriptView
	if err := fc.Call(api.MethodSessionsHistoryTranscript, api.HistoryTranscriptParams{
		TranscriptPath: entryAbs, Agent: "claude", AgentID: "abc1234",
	}, &view); err != nil {
		t.Fatalf("subagent Call: %v", err)
	}
	if len(view.Entries) == 0 {
		t.Fatal("expected entries from subagent fixture")
	}
}

func TestFileClientServesHistoryWorkflow(t *testing.T) {
	testdata := filepath.Join("..", "adapter", "claudecode", "parser", "testdata")
	dir := t.TempDir()
	entry := "root/session.jsonl"
	entryAbs := filepath.Join(dir, filepath.FromSlash(entry))
	if err := copyFileForTest(t, filepath.Join(testdata, "workflow-parent.jsonl"), entryAbs); err != nil {
		t.Fatalf("fixture unavailable: %v", err)
	}
	journal := filepath.Join("subagents", "workflows", "wf_fd74c488-8d1", "journal.jsonl")
	if err := copyFileForTest(t, filepath.Join(testdata, "workflow-parent", journal),
		filepath.Join(filepath.Dir(entryAbs), "session", journal)); err != nil {
		t.Fatalf("journal fixture unavailable: %v", err)
	}
	fc, err := newFileClient(dir, bundle.Manifest{Agent: "claude", Entry: entry})
	if err != nil {
		t.Fatal(err)
	}
	defer fc.Close()

	var view transcript.WorkflowView
	if err := fc.Call(api.MethodSessionsHistoryWorkflow, api.HistoryWorkflowParams{
		Agent: "claude", TranscriptPath: entryAbs, RunID: "wf_fd74c488-8d1",
	}, &view); err != nil {
		t.Fatalf("historyWorkflow: %v", err)
	}
	if view.RunID != "wf_fd74c488-8d1" || len(view.Phases) == 0 {
		t.Fatalf("view = %+v, want the run with phases", view)
	}
	if err := fc.Call(api.MethodSessionsHistoryWorkflow, api.HistoryWorkflowParams{
		Agent: "claude", TranscriptPath: entryAbs, RunID: "wf_nope",
	}, &view); err == nil {
		t.Fatal("unknown run: want error")
	}
}

// The bundle's transcript files carry no Group: the viewer marks groups
// itself, for the main transcript and for a subagent.
func TestFileClientMarksGroups(t *testing.T) {
	fixture := filepath.Join("..", "adapter", "claudecode", "parser", "testdata", "multi_turn.jsonl")
	dir := t.TempDir()
	entry := "root/session.jsonl"
	entryAbs := filepath.Join(dir, filepath.FromSlash(entry))
	if err := copyFileForTest(t, fixture, entryAbs); err != nil {
		t.Fatalf("fixture unavailable: %v", err)
	}
	subFile := filepath.Join(filepath.Dir(entryAbs), "session", "subagents", "agent-abc1234.jsonl")
	if err := copyFileForTest(t, fixture, subFile); err != nil {
		t.Fatalf("subagent fixture unavailable: %v", err)
	}
	fc, err := newFileClient(dir, bundle.Manifest{Agent: "claude", Entry: entry})
	if err != nil {
		t.Fatal(err)
	}
	defer fc.Close()

	for _, agentID := range []string{"", "abc1234"} {
		var view transcript.TranscriptView
		if err := fc.Call(api.MethodSessionsHistoryTranscript, api.HistoryTranscriptParams{
			TranscriptPath: entryAbs, Agent: "claude", AgentID: agentID,
		}, &view); err != nil {
			t.Fatalf("agent %q: %v", agentID, err)
		}
		var groups []*transcript.Group
		for _, e := range view.Entries {
			if e.Group != nil {
				groups = append(groups, e.Group)
			}
		}
		if len(groups) != 1 || groups[0].Count != 1 || groups[0].Summary == "" {
			t.Fatalf("agent %q: groups = %+v, want one group of 1 with a summary", agentID, groups)
		}
	}
}
