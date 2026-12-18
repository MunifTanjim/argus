package claudecode

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MunifTanjim/argus/internal/adapter/claudecode/parser"
)

func TestFoldItem_SkillToolBecomesEntrySkill(t *testing.T) {
	pit := parser.DisplayItem{
		Type:        parser.ItemToolCall,
		ToolName:    "Skill",
		ToolID:      "call_1",
		ToolSummary: "superpowers:systematic-debugging",
		ToolResult:  "# Systematic Debugging\n\nFind root cause first.",
	}

	it, ok := (&folder{}).foldItem(pit, "0")
	if !ok {
		t.Fatal("foldItem dropped the Skill item")
	}
	if it.Kind != EntrySkill {
		t.Errorf("Kind = %q, want EntrySkill (not a subagent or plain tool)", it.Kind)
	}
	if it.ToolName != "Skill" {
		t.Errorf("ToolName = %q, want Skill", it.ToolName)
	}
	if it.InputPreview != "superpowers:systematic-debugging" {
		t.Errorf("InputPreview = %q, want the skill identifier", it.InputPreview)
	}
	if it.Result != "# Systematic Debugging\n\nFind root cause first." {
		t.Errorf("Result = %q, want the loaded skill body (for drill)", it.Result)
	}
	if len(it.Subagents) != 0 {
		t.Errorf("Subagents = %v, want none (Skill is not a spawn)", it.Subagents)
	}
}

func TestFoldItem_TaskToolStaysSubagent(t *testing.T) {
	pit := parser.DisplayItem{
		Type:         parser.ItemSubagent,
		ToolName:     "Task",
		ToolID:       "call_1",
		SubagentType: "Explore",
	}

	it, ok := (&folder{}).foldItem(pit, "0")
	if !ok {
		t.Fatal("foldItem dropped the Task item")
	}
	if it.Kind != EntrySubagent {
		t.Errorf("Kind = %q, want EntrySubagent", it.Kind)
	}
}

func TestFoldItem_SubagentCarriesSpawnName(t *testing.T) {
	pit := parser.DisplayItem{
		Type:           parser.ItemSubagent,
		ToolName:       "Agent",
		ToolID:         "call_1",
		SubagentType:   "general-purpose",
		TeamMemberName: "codex-comments",
	}

	it, ok := (&folder{}).foldItem(pit, "0")
	if !ok {
		t.Fatal("foldItem dropped the Agent item")
	}
	if len(it.Subagents) != 1 {
		t.Fatalf("Subagents = %d, want 1", len(it.Subagents))
	}
	if it.Subagents[0].Name != "codex-comments" {
		t.Errorf("Subagent.Name = %q, want codex-comments", it.Subagents[0].Name)
	}
}

func TestFoldItem_TeammateMessageBecomesTeammateSubagent(t *testing.T) {
	pit := parser.DisplayItem{
		Type:            parser.ItemTeammateMessage,
		Text:            "Task #1 complete.",
		TeammateID:      "md-docs",
		TeammateColor:   "red",
		TeammateSummary: "Task 1 complete",
	}

	it, ok := (&folder{}).foldItem(pit, "0")
	if !ok {
		t.Fatal("foldItem dropped the teammate item")
	}
	if !it.IsTeammate() {
		t.Fatalf("Kind=%q Subagents=%+v, want a teammate EntrySubagent", it.Kind, it.Subagents)
	}
	s := it.Subagents[0]
	if s.Name != "md-docs" || s.Color != "red" || s.Summary != "Task 1 complete" {
		t.Errorf("name/color/summary = %q/%q/%q, want md-docs/red/Task 1 complete", s.Name, s.Color, s.Summary)
	}
	if s.Idle {
		t.Error("Idle = true, want false for a real message")
	}
	if it.Text != "Task #1 complete." {
		t.Errorf("Text = %q, want the message body", it.Text)
	}
}

func TestFoldItem_TeammateIdleCarriesFlag(t *testing.T) {
	pit := parser.DisplayItem{
		Type:          parser.ItemTeammateMessage,
		TeammateID:    "md-docs",
		TeammateColor: "red",
		TeammateIdle:  true,
	}

	it, ok := (&folder{}).foldItem(pit, "0")
	if !ok {
		t.Fatal("foldItem dropped the idle teammate item")
	}
	if !it.IsTeammate() || !it.Subagents[0].Idle {
		t.Errorf("IsTeammate=%v Idle=%v, want true/true", it.IsTeammate(), it.Subagents[0].Idle)
	}
}

// writeAgentMeta writes the meta.json sidecar of agentID under the session
// root at path, as Claude Code does when it spawns the agent.
func writeAgentMeta(t *testing.T, path, agentID, meta string) {
	t.Helper()
	dir := filepath.Join(strings.TrimSuffix(path, ".jsonl"), "subagents")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"agent-" + agentID + ".jsonl":     "{}\n",
		"agent-" + agentID + ".meta.json": meta,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// An in-process teammate's message arrives as a peer prompt, which carries no
// color: it comes from the sender's meta.json, which holds the same color.
func TestFoldItem_PeerTeammateMessageTakesColorFromMeta(t *testing.T) {
	root := filepath.Join(t.TempDir(), "s.jsonl")
	writeAgentMeta(t, root, "abeta-1", `{"name":"beta","taskKind":"in_process_teammate","color":"yellow"}`)
	pit := parser.DisplayItem{
		Type:            parser.ItemTeammateMessage,
		Text:            "Lint found 0 issues.",
		TeammateID:      "beta",
		TeammateAgentID: "abeta-1",
	}
	it, ok := (&folder{rootPath: root}).foldItem(pit, "0")
	if !ok || !it.IsTeammate() {
		t.Fatalf("got %+v, want a teammate entry", it)
	}
	if c := it.Subagents[0].Color; c != "yellow" {
		t.Errorf("Color = %q, want yellow from meta.json", c)
	}
}

func TestFoldItem_TeammateTagColorWinsOverMeta(t *testing.T) {
	root := filepath.Join(t.TempDir(), "s.jsonl")
	writeAgentMeta(t, root, "abeta-1", `{"color":"yellow"}`)
	pit := parser.DisplayItem{
		Type:            parser.ItemTeammateMessage,
		Text:            "x",
		TeammateID:      "beta",
		TeammateColor:   "red",
		TeammateAgentID: "abeta-1",
	}
	it, _ := (&folder{rootPath: root}).foldItem(pit, "0")
	if c := it.Subagents[0].Color; c != "red" {
		t.Errorf("Color = %q, want the tag's red", c)
	}
}

func TestFoldItem_PeerMessageWithoutMetaHasNoColor(t *testing.T) {
	pit := parser.DisplayItem{
		Type:            parser.ItemTeammateMessage,
		Text:            "x",
		TeammateID:      "Explore",
		TeammateAgentID: "a-missing",
	}
	it, _ := (&folder{rootPath: filepath.Join(t.TempDir(), "s.jsonl")}).foldItem(pit, "0")
	if c := it.Subagents[0].Color; c != "" {
		t.Errorf("Color = %q, want none", c)
	}
}

func TestFindToolDetail_ResolvesUserChunkSkill(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "skill-session.jsonl")
	const skillUUID = "skill-entry-uuid"
	session := "{\"uuid\":\"skill-entry-uuid\",\"type\":\"user\",\"timestamp\":\"2025-01-15T10:00:00.000Z\",\"isSidechain\":false,\"isMeta\":false,\"message\":{\"role\":\"user\",\"content\":\"/superpowers:systematic-debugging\"}}\n" +
		"{\"uuid\":\"meta-uuid\",\"type\":\"user\",\"timestamp\":\"2025-01-15T10:00:01.000Z\",\"isSidechain\":false,\"isMeta\":true,\"message\":{\"role\":\"user\",\"content\":\"Base directory for this skill: /p/skills\\n\\n# Systematic Debugging\\n\\nFind root cause first.\"}}\n"
	if err := os.WriteFile(path, []byte(session), 0o644); err != nil {
		t.Fatal(err)
	}
	td, ok, err := FindToolDetail(path, "", skillUUID)
	if err != nil || !ok || td.Result == "" {
		t.Fatalf("want body, got ok=%v err=%v result=%q", ok, err, td.Result)
	}
}
