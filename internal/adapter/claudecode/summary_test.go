package claudecode

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/adapter/claudecode/parser"
	"github.com/MunifTanjim/argus/internal/session"
)

// answeredChunks are a prompt and its answer, which used 128k of the window.
func answeredChunks() []parser.Chunk {
	u := parser.Usage{InputTokens: 100000, CacheReadTokens: 28000}
	return []parser.Chunk{
		{Type: parser.UserChunk, UserText: "Revamp the list\nmore detail", Timestamp: time.Date(2026, 6, 14, 10, 0, 0, 0, time.UTC)},
		{Type: parser.AIChunk, Model: "claude-opus-4-8", Timestamp: time.Date(2026, 6, 14, 10, 0, 5, 0, time.UTC),
			Usage: u, Cycles: []parser.InferenceCycle{{Model: "claude-opus-4-8", Usage: u}}},
	}
}

func TestSummarizeChunks(t *testing.T) {
	chunks := answeredChunks()
	wantPct := parser.ComputeContextDelta(chunks[1].Cycles).LastUsagePct
	s := summarizeChunks(chunks, false)
	if s == nil {
		t.Fatal("expected a summary")
	}
	if s.ModelName != "Opus 4.8" {
		t.Errorf("model = %q", s.ModelName)
	}
	if !s.HasContext || s.ContextPct != wantPct || wantPct <= 0 {
		t.Errorf("context = %v/%v", s.HasContext, s.ContextPct)
	}
	if s.Tokens != 128000 { // Usage.Context() = input + cacheRead
		t.Errorf("tokens = %d, want 128000", s.Tokens)
	}
	if s.Task != "Revamp the list" { // first line of the latest user prompt
		t.Errorf("task = %q", s.Task)
	}
	if s.LastActivity != "2026-06-14T10:00:05Z" { // last chunk's timestamp
		t.Errorf("lastActivity = %q", s.LastActivity)
	}
}

func TestSummarizeChunksEmpty(t *testing.T) {
	if s := summarizeChunks(nil, false); s != nil {
		t.Errorf("nil chunks should yield nil summary, got %+v", s)
	}
	if s := summarizeChunks([]parser.Chunk{{Type: parser.AIChunk}}, false); s != nil {
		t.Errorf("a contentless chunk should yield nil summary, got %+v", s)
	}
}

func TestSummarize_CapturesTaskSessionID(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "current.jsonl")
	lines := `{"uuid":"u1","type":"user","session_id":"root-x","message":{"role":"user","content":"do it"}}` + "\n" +
		`{"uuid":"u2","type":"assistant","session_id":"root-x","message":{"role":"assistant","model":"claude-opus-4","content":[{"type":"tool_use","id":"t1","name":"TaskCreate","input":{"subject":"x"}}]}}` + "\n"
	if err := os.WriteFile(path, []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}

	s := summarize(path)
	if s == nil {
		t.Fatal("expected a summary")
	}
	if s.TaskSessionKeys != "root-x" {
		t.Errorf("TaskSessionKeys = %q, want %q (session_id of the TaskCreate line)", s.TaskSessionKeys, "root-x")
	}
}

// TestSummarize_TaskOnlyTranscriptStillCapturesKeys covers the s == nil branch:
// a line with no timestamp, model, or user text yields no display summary, but its
// session_id must still surface as TaskSessionKeys.
func TestSummarize_TaskOnlyTranscriptStillCapturesKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "current.jsonl")
	line := `{"uuid":"u1","type":"assistant","session_id":"root-x","message":{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"TaskCreate","input":{"subject":"x"}}]}}` + "\n"
	if err := os.WriteFile(path, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}

	s := summarize(path)
	if s == nil {
		t.Fatal("expected a summary carrying only TaskSessionKeys")
	}
	if s.TaskSessionKeys != "root-x" {
		t.Errorf("TaskSessionKeys = %q, want %q", s.TaskSessionKeys, "root-x")
	}
	if s.ModelName != "" || s.Task != "" || s.LastActivity != "" {
		t.Errorf("expected empty display fields, got %+v", s)
	}
}

// TestResumeFlow_TaskSessionIDKeysReadTasks wires the two halves of the resume
// fix: summarize captures the root session_id from the transcript, and ReadTasks
// uses it to read the dir keyed by that id rather than the (new) filename.
func TestResumeFlow_TaskSessionIDKeysReadTasks(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	claude := filepath.Join(home, ".claude")

	rootID := "root-1111-2222-3333"
	tp := filepath.Join(claude, "projects", "-proj", "new-filename-uuid.jsonl")
	if err := os.MkdirAll(filepath.Dir(tp), 0o755); err != nil {
		t.Fatal(err)
	}
	line := `{"uuid":"u1","type":"assistant","session_id":"` + rootID + `","message":{"role":"assistant","model":"claude-opus-4","content":[{"type":"tool_use","id":"t1","name":"TaskCreate","input":{"subject":"x"}}]}}` + "\n"
	if err := os.WriteFile(tp, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(claude, "tasks", rootID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTask(t, dir, "7", "in_progress")

	s := summarize(tp)
	if s == nil || s.TaskSessionKeys != rootID {
		t.Fatalf("summarize TaskSessionKeys = %+v, want %q", s, rootID)
	}
	tasks, err := ReadTasks(strings.Fields(s.TaskSessionKeys), tp)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 || tasks[0].ID != "7" {
		t.Fatalf("resume flow should read tasks from the root-keyed dir: got %+v", tasks)
	}
}

func TestRefreshesSummary(t *testing.T) {
	refresh := []string{"SessionStart", "UserPromptSubmit", "Stop", "Notification", "PermissionRequest"}
	for _, e := range refresh {
		if !refreshesSummary(e) {
			t.Errorf("%s should refresh the summary", e)
		}
	}
	for _, e := range []string{"PreToolUse", "PostToolUse", "PostToolUseFailure", "PreCompact", "SessionEnd", ""} {
		if refreshesSummary(e) {
			t.Errorf("%s should NOT refresh the summary", e)
		}
	}
}

// After a compaction, Claude knows no fill until its next answer, and its
// status line shows 0 (0%).
func TestSummarizeChunksAfterACompactionShowsAnEmptyContext(t *testing.T) {
	s := summarizeChunks(answeredChunks(), true)
	if s == nil {
		t.Fatal("expected a summary")
	}
	if !s.HasContext || s.ContextPct != 0 || s.Tokens != 0 {
		t.Errorf("context = %v %v%% %d tokens, want 0 (0%%)", s.HasContext, s.ContextPct, s.Tokens)
	}
	if s.ModelName != "Opus 4.8" {
		t.Errorf("model = %q, want it kept", s.ModelName)
	}
}

// goPrompt is a transcript's first line: the prompt "go".
const goPrompt = `{"uuid":"u1","type":"user","timestamp":"2026-06-14T10:00:00Z","message":{"role":"user","content":"go"}}`

// summarizeLines summarizes a transcript of lines.
func summarizeLines(t *testing.T, lines ...string) *session.Summary {
	t.Helper()
	path := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return summarize(path)
}

// An auto-compaction inside the last answer came before its last usage, which
// counts.
func TestSummarizeKeepsTheUsageAfterAnAutoCompaction(t *testing.T) {
	s := summarizeLines(t, goPrompt,
		`{"uuid":"a1","type":"assistant","timestamp":"2026-06-14T10:00:05Z","message":{"role":"assistant","model":"claude-opus-4-8","content":[{"type":"tool_use","id":"t1","name":"Read","input":{}}],"usage":{"input_tokens":2,"cache_creation_input_tokens":150000,"output_tokens":10}}}`,
		`{"uuid":"c1","type":"system","subtype":"compact_boundary","timestamp":"2026-06-14T10:00:06Z","compactMetadata":{"trigger":"auto"}}`,
		`{"uuid":"a2","type":"assistant","timestamp":"2026-06-14T10:00:09Z","message":{"role":"assistant","model":"claude-opus-4-8","content":[{"type":"text","text":"done"}],"usage":{"input_tokens":2,"cache_creation_input_tokens":20000,"output_tokens":10}}}`)
	if s == nil || !s.HasContext || s.Tokens != 20002 {
		t.Fatalf("summary = %+v, want the 20002 tokens after the compaction", s)
	}
}

func TestSummarizeReadsTheCompactBoundary(t *testing.T) {
	s := summarizeLines(t, goPrompt,
		`{"uuid":"a1","type":"assistant","timestamp":"2026-06-14T10:00:05Z","message":{"role":"assistant","model":"claude-opus-4-8","content":[{"type":"text","text":"done"}],"usage":{"input_tokens":2,"cache_creation_input_tokens":20000,"output_tokens":10}}}`,
		`{"uuid":"c1","type":"system","subtype":"compact_boundary","timestamp":"2026-06-14T10:01:00Z","compactMetadata":{"trigger":"manual","preTokens":20012,"postTokens":3000}}`,
		`{"uuid":"u2","type":"user","timestamp":"2026-06-14T10:01:00Z","isCompactSummary":true,"isVisibleInTranscriptOnly":true,"message":{"role":"user","content":"This session is being continued"}}`)
	if s == nil || !s.HasContext || s.Tokens != 0 || s.ContextPct != 0 {
		t.Fatalf("summary = %+v, want 0 (0%%) after the compaction", s)
	}
}
