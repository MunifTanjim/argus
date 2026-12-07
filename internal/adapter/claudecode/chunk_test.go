package claudecode

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MunifTanjim/argus/internal/transcript"
)

// writeSession writes a parent transcript plus a linked subagent file laid out
// the way Claude Code does, and returns the parent path.
func writeSession(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	sessionID := "11111111-1111-1111-1111-111111111111"
	parentPath := filepath.Join(dir, sessionID+".jsonl")

	parent := `{"type":"user","uuid":"u1","timestamp":"2026-06-12T10:00:00Z","message":{"role":"user","content":[{"type":"text","text":"map the code"}]}}
{"type":"assistant","uuid":"a1","timestamp":"2026-06-12T10:00:01Z","message":{"role":"assistant","model":"claude-opus-4-8","stop_reason":"tool_use","usage":{"input_tokens":1000,"output_tokens":20,"cache_read_input_tokens":500},"content":[{"type":"thinking","thinking":"let me explore"},{"type":"text","text":"on it"},{"type":"tool_use","id":"T1","name":"Task","input":{"subagent_type":"Explore","description":"map code"}}]}}
{"type":"user","uuid":"u2","isSidechain":false,"toolUseResult":{"agentId":"abc123","status":"completed"},"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"T1","content":"explored"}]}}
{"type":"assistant","uuid":"a2","timestamp":"2026-06-12T10:00:09Z","message":{"role":"assistant","model":"claude-opus-4-8","stop_reason":"end_turn","usage":{"input_tokens":1200,"output_tokens":40,"cache_read_input_tokens":900},"content":[{"type":"text","text":"all done"}]}}
`
	if err := os.WriteFile(parentPath, []byte(parent), 0o644); err != nil {
		t.Fatal(err)
	}

	subDir := filepath.Join(dir, sessionID, "subagents")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	agent := `{"type":"user","uuid":"s1","isSidechain":true,"agentId":"abc123","message":{"role":"user","content":[{"type":"text","text":"map code"}]}}
{"type":"assistant","uuid":"s2","isSidechain":true,"agentId":"abc123","message":{"role":"assistant","model":"claude-opus-4-8","content":[{"type":"text","text":"mapped it"}]}}
`
	if err := os.WriteFile(filepath.Join(subDir, "agent-abc123.jsonl"), []byte(agent), 0o644); err != nil {
		t.Fatal(err)
	}
	return parentPath
}

func TestReadTranscriptViewShellChunk(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "22222222-2222-2222-2222-222222222222.jsonl")
	session := `{"type":"user","uuid":"u1","timestamp":"2026-06-12T10:00:00Z","message":{"role":"user","content":"<bash-input>echo hi</bash-input>"}}
{"type":"user","uuid":"u2","timestamp":"2026-06-12T10:00:01Z","message":{"role":"user","content":"<bash-stdout>hi</bash-stdout>"}}
`
	if err := os.WriteFile(path, []byte(session), 0o644); err != nil {
		t.Fatal(err)
	}
	view, err := ReadTranscriptView(path)
	if err != nil {
		t.Fatalf("ReadTranscriptView: %v", err)
	}
	var shell *Entry
	for i := range view.Entries {
		if view.Entries[i].Kind == EntryShell {
			shell = &view.Entries[i]
		}
	}
	if shell == nil {
		t.Fatalf("no shell entry found in %+v", view.Entries)
	}
	if shell.Text != "echo hi" {
		t.Errorf("Text = %q, want the command %q", shell.Text, "echo hi")
	}
	if shell.Detail != "hi" {
		t.Errorf("Detail = %q, want the output %q", shell.Detail, "hi")
	}
}

func TestReadTranscriptViewSkillChunk(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "33333333-3333-3333-3333-333333333333.jsonl")
	session := `{"type":"user","uuid":"u1","timestamp":"2026-07-04T10:00:00Z","message":{"role":"user","content":"<command-message>superpowers:brainstorming</command-message>\n<command-name>/superpowers:brainstorming</command-name>"}}
{"type":"user","isMeta":true,"uuid":"u2","timestamp":"2026-07-04T10:00:00Z","message":{"role":"user","content":[{"type":"text","text":"Base directory for this skill: /Users/x/.claude/skills/brainstorming\n\n# Brainstorming Ideas Into Designs\n\nHelp turn ideas into designs."}]}}
`
	if err := os.WriteFile(path, []byte(session), 0o644); err != nil {
		t.Fatal(err)
	}
	view, err := ReadTranscriptView(path)
	if err != nil {
		t.Fatalf("ReadTranscriptView: %v", err)
	}
	if len(view.Entries) != 2 || view.Entries[0].Kind != EntryUser {
		t.Fatalf("want user + skill entries, got %+v", view.Entries)
	}
	user := view.Entries[0]
	if user.Text != "/superpowers:brainstorming" {
		t.Errorf("Text = %q, want the user's slash command", user.Text)
	}
	it := view.Entries[1]
	if it.Kind != EntrySkill {
		t.Errorf("Kind = %q, want EntrySkill", it.Kind)
	}
	if it.InputPreview != "superpowers:brainstorming" {
		t.Errorf("InputPreview = %q, want the skill identifier", it.InputPreview)
	}
	if !strings.HasPrefix(it.Result, "# Brainstorming Ideas Into Designs") {
		t.Errorf("Result = %q, want the skill body", it.Result)
	}
}

func TestReadTranscriptViewGrouping(t *testing.T) {
	view, err := ReadTranscriptView(writeSession(t))
	if err != nil {
		t.Fatalf("ReadTranscriptView: %v", err)
	}

	var user, end *Entry
	var lastText *Entry
	for i := range view.Entries {
		e := &view.Entries[i]
		switch e.Kind {
		case EntryUser:
			if user == nil {
				user = e
			}
		case EntryTurnEnd:
			if end == nil {
				end = e
			}
		case EntryText:
			lastText = e
		}
	}
	if user == nil || user.Text != "map the code" {
		t.Fatalf("user entry = %+v", user)
	}
	if end == nil {
		t.Fatalf("no turn_end entry in %+v", view.Entries)
	}
	// a1 + a2 merge into one turn (the tool-result-only turn doesn't split it).
	if end.ModelName != "Opus 4.8" {
		t.Errorf("model = %q", end.ModelName)
	}
	if end.Thinking != 1 || end.ToolCount != 1 {
		t.Errorf("stats: thinking=%d toolCount=%d", end.Thinking, end.ToolCount)
	}
	if end.Usage.Output == 0 || end.Usage.Context() == 0 {
		t.Errorf("usage not mapped: %+v", end.Usage)
	}
	if !end.HasContext || end.ContextPct <= 0 {
		t.Errorf("context delta not populated: has=%v pct=%v", end.HasContext, end.ContextPct)
	}
	if lastText == nil || lastText.Text != "all done" {
		t.Errorf("last text entry = %+v", lastText)
	}
}

func TestReadTranscriptViewSubagentTrace(t *testing.T) {
	session := writeSession(t)
	view, err := ReadTranscriptView(session)
	if err != nil {
		t.Fatalf("ReadTranscriptView: %v", err)
	}
	var sub *Entry
	for i := range view.Entries {
		if view.Entries[i].Kind == EntrySubagent {
			sub = &view.Entries[i]
		}
	}
	if sub == nil {
		t.Fatalf("no subagent entry found in %+v", view.Entries)
	}
	if len(sub.Subagents) != 1 {
		t.Fatalf("want 1 subagent, got %d", len(sub.Subagents))
	}
	sa := sub.Subagents[0]
	if sa.Type != "Explore" {
		t.Errorf("subagent type = %q, want Explore", sa.Type)
	}
	if sa.ID != "abc123" {
		t.Errorf("agent id = %q, want abc123", sa.ID)
	}
	// Lazy contract: the entry is drillable but its trace is NOT inlined.
	if !sa.HasTrace {
		t.Errorf("subagent item should be drillable (HasTrace)")
	}
	if len(sa.Trace) != 0 {
		t.Errorf("trace should not be inlined, got %d entries", len(sa.Trace))
	}
	// The trace is fetched on demand via ReadSubagentView.
	tv, ok, err := ReadSubagentView(session, "abc123")
	if err != nil || !ok {
		t.Fatalf("ReadSubagentView(abc123) ok=%v err=%v", ok, err)
	}
	if len(tv.Entries) == 0 {
		t.Fatalf("fetched subagent trace is empty")
	}
	var lastText string
	for _, e := range tv.Entries {
		if e.Kind == EntryText {
			lastText = e.Text
		}
	}
	if lastText != "mapped it" {
		t.Errorf("unexpected trace tail: last text = %q in %+v", lastText, tv.Entries)
	}
}

func TestFindToolDetail(t *testing.T) {
	path := writeSession(t)

	// Subagent tool in the parent transcript (the Task tool_use), addressed in the
	// session transcript (agentID empty).
	td, ok, err := FindToolDetail(path, "", "T1")
	if err != nil || !ok {
		t.Fatalf("FindToolDetail(T1) ok=%v err=%v", ok, err)
	}
	if !strings.Contains(td.ToolInput, "Explore") {
		t.Errorf("T1 input = %q, want it to carry the subagent input", td.ToolInput)
	}
	if td.Result == "" {
		t.Errorf("T1 result empty, want the tool_result content")
	}

	// Unknown tool id → not found, no error.
	if _, ok, err := FindToolDetail(path, "", "nope"); ok || err != nil {
		t.Errorf("FindToolDetail(nope) ok=%v err=%v, want false/nil", ok, err)
	}

	// Unknown subagent → not found (resolved file doesn't exist).
	if _, ok, err := FindToolDetail(path, "missing", "T1"); ok || err != nil {
		t.Errorf("FindToolDetail(agent=missing) ok=%v err=%v, want false/nil", ok, err)
	}
}

func TestReadTranscriptViewGitOperation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "33333333-3333-3333-3333-333333333333.jsonl")
	session := `{"type":"user","uuid":"u1","timestamp":"2026-06-12T10:00:00Z","message":{"role":"user","content":[{"type":"text","text":"open the pr"}]}}
{"type":"assistant","uuid":"a1","timestamp":"2026-06-12T10:00:01Z","message":{"role":"assistant","model":"claude-opus-4-8","stop_reason":"tool_use","content":[{"type":"tool_use","id":"T1","name":"Bash","input":{"command":"gh pr create"}},{"type":"tool_use","id":"T2","name":"Bash","input":{"command":"gh pr create"}},{"type":"tool_use","id":"T3","name":"Bash","input":{"command":"ls"}}]}}
{"type":"user","uuid":"u2","toolUseResult":{"stdout":"https://github.com/o/r/pull/7","gitOperation":{"pr":{"number":7,"url":"https://github.com/o/r/pull/7","action":"created"}}},"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"T1","content":"https://github.com/o/r/pull/7"}]}}
{"type":"user","uuid":"u3","toolUseResult":{"gitOperation":{"pr":{"number":7,"url":"https://github.com/o/r/pull/7","action":"created"}}},"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"T2","content":"a pull request for branch x into main already exists:\nhttps://github.com/o/r/pull/7"}]}}
{"type":"user","uuid":"u4","toolUseResult":{"stdout":"a"},"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"T3","content":"a"}]}}
{"type":"assistant","uuid":"a2","timestamp":"2026-06-12T10:00:05Z","message":{"role":"assistant","model":"claude-opus-4-8","stop_reason":"end_turn","content":[{"type":"text","text":"done"}]}}
`
	if err := os.WriteFile(path, []byte(session), 0o644); err != nil {
		t.Fatal(err)
	}
	view, err := ReadTranscriptView(path)
	if err != nil {
		t.Fatalf("ReadTranscriptView: %v", err)
	}
	got := map[string]*transcript.GitOp{}
	for _, e := range view.Entries {
		if e.Kind == EntryTool {
			got[e.ToolID] = e.GitOp
		}
	}
	if g := got["T1"]; g == nil || g.Kind != "pr" || g.Number != 7 || g.Action != "created" {
		t.Errorf("T1 GitOp = %+v, want PR 7 created", g)
	}
	if g := got["T2"]; g == nil || g.Action != "existing" {
		t.Errorf("T2 GitOp = %+v, want PR 7 existing (output says it already exists)", g)
	}
	if g := got["T3"]; g != nil {
		t.Errorf("T3 GitOp = %+v, want none", g)
	}
}

func TestReadTranscriptViewThinkingDuration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "44444444-4444-4444-4444-444444444444.jsonl")
	session := `{"type":"user","uuid":"u1","timestamp":"2026-06-12T10:00:00Z","message":{"role":"user","content":[{"type":"text","text":"go"}]}}
{"type":"assistant","uuid":"a1","timestamp":"2026-06-12T10:00:42Z","thinkingDurationMs":41800,"message":{"id":"m1","role":"assistant","model":"claude-opus-4-8","content":[{"type":"thinking","thinking":"hmm","signature":"s"}]}}
{"type":"assistant","uuid":"a2","timestamp":"2026-06-12T10:00:43Z","message":{"id":"m1","role":"assistant","model":"claude-opus-4-8","stop_reason":"end_turn","content":[{"type":"text","text":"done"}]}}
`
	if err := os.WriteFile(path, []byte(session), 0o644); err != nil {
		t.Fatal(err)
	}
	view, err := ReadTranscriptView(path)
	if err != nil {
		t.Fatalf("ReadTranscriptView: %v", err)
	}
	for _, e := range view.Entries {
		if e.Kind == EntryThinking {
			if e.DurationMs != 41800 {
				t.Errorf("thinking DurationMs = %d, want 41800", e.DurationMs)
			}
			return
		}
	}
	t.Fatalf("no thinking entry in %+v", view.Entries)
}
