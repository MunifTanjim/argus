package antigravity

import (
	"encoding/json"
	"testing"

	"github.com/MunifTanjim/argus/internal/transcript"
)

// agy-legacy: agy 1.0.x INVOKE_SUBAGENT result.
const invokeResult = `Created At: 2026-07-05T01:01:24+06:00
Completed At: 2026-07-05T01:01:24+06:00
Created the following subagents:
{
  "conversationId": "acec302c-335c-46b5-b75a-4d7695c26a3c",
  "logAbsoluteUri": "file:///x/brain/acec302c-335c-46b5-b75a-4d7695c26a3c/.system_generated/logs/transcript.jsonl",
  "workspaceUris": ["file:///x"]
}
`

func jsonQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestSubagentChildID(t *testing.T) {
	if got := subagentChildID(invokeResult); got != "acec302c-335c-46b5-b75a-4d7695c26a3c" {
		t.Fatalf("child id = %q", got)
	}
	if got := subagentChildID("no json here"); got != "" {
		t.Fatalf("want empty for no id, got %q", got)
	}
}

// agy-legacy: agy 1.0.x Subagents list form.
func TestParseSubagentItem(t *testing.T) {
	tr := `{"type":"PLANNER_RESPONSE","source":"MODEL","tool_calls":[{"name":"invoke_subagent","args":{"toolSummary":"Run subagent","Subagents":[{"name":"test_subagent","TypeName":"General"}]}}],"step_index":0}
{"type":"INVOKE_SUBAGENT","source":"MODEL","content":` + jsonQuote(invokeResult) + `,"step_index":1}
`
	entries, err := parseTranscript(writeLines(t, tr), false)
	if err != nil {
		t.Fatal(err)
	}
	var sub transcript.Entry
	for _, e := range entries {
		if e.Kind == transcript.EntrySubagent {
			sub = e
		}
	}
	if sub.Kind != transcript.EntrySubagent {
		t.Fatalf("expected a subagent entry, got entries %+v", entries)
	}
	if len(sub.Subagents) != 1 || sub.Subagents[0].ID != "acec302c-335c-46b5-b75a-4d7695c26a3c" {
		t.Fatalf("subagent link wrong: %+v", sub.Subagents)
	}
	if got := sub.Subagents[0].Type; got != "General" {
		t.Fatalf("subagent type = %q, want General", got)
	}
	if got := sub.Subagents[0].Name; got != "test_subagent" {
		t.Fatalf("subagent name = %q, want test_subagent", got)
	}
}

func TestParseSubagentItemV15FlatArgs(t *testing.T) {
	result := "Created At: 2026-12-05T22:13:04+06:00\nCreated the following subagent:\n{\n  \"conversationId\":  \"c1c4aca1-e38c-4c89-8829-71c9af30dc26\",\n  \"workspaceUris\":  [\"file:///u\"]\n}\nThe subagent will send you a message when it has completed its task or requires guidance."
	tr := `{"type":"PLANNER_RESPONSE","source":"MODEL","tool_calls":[{"name":"invoke_subagent","args":{"TypeName":"demo_echo","Role":"Echo Tester","Prompt":"Say hello."}}],"step_index":0}
{"type":"GENERIC","source":"MODEL","status":"DONE","content":` + jsonQuote(result) + `,"step_index":1}
`
	entries, err := parseTranscript(writeLines(t, tr), false)
	if err != nil {
		t.Fatal(err)
	}
	var sub transcript.Entry
	for _, e := range entries {
		if e.Kind == transcript.EntrySubagent {
			sub = e
		}
	}
	if len(sub.Subagents) != 1 {
		t.Fatalf("expected one linked subagent, got entries %+v", entries)
	}
	got := sub.Subagents[0]
	if got.ID != "c1c4aca1-e38c-4c89-8829-71c9af30dc26" || got.Type != "demo_echo" || got.Name != "Echo Tester" || got.Desc != "Echo Tester" {
		t.Fatalf("subagent = %+v; want id c1c4aca1…, type demo_echo, name/desc Echo Tester", got)
	}
}

func TestParseSwarmAddLinksMember(t *testing.T) {
	result := "Created At: 2026-12-05T23:04:15+06:00\nCompleted At: 2026-12-05T23:04:16+06:00\n" +
		`{"status":"added","name":"summarizer-1","model":"gemini-4-hydrogen-low","conversation_id":"26bc1690-6322-4284-b42a-73e007df2da3","note":"The brief is on the board as #1."}`
	tr := `{"type":"PLANNER_RESPONSE","source":"MODEL","tool_calls":[{"name":"swarm","args":{"action":"title","title":"demo"}},{"name":"swarm","args":{"action":"add","name":"summarizer-1","brief":"Read demo.txt and summarize it.\nPost to @coordinator when done."}}],"step_index":0}
{"type":"GENERIC","source":"MODEL","status":"DONE","content":"{\"status\":\"titled\",\"title\":\"demo\"}","step_index":1}
{"type":"GENERIC","source":"MODEL","status":"DONE","content":` + jsonQuote(result) + `,"step_index":2}
`
	entries, err := parseTranscript(writeLines(t, tr), false)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []transcript.EntryKind
	var sub transcript.Entry
	for _, e := range entries {
		kinds = append(kinds, e.Kind)
		if e.Kind == transcript.EntrySubagent {
			sub = e
		}
	}
	if len(sub.Subagents) != 1 {
		t.Fatalf("want one linked swarm member; kinds %v", kinds)
	}
	got := sub.Subagents[0]
	if got.ID != "26bc1690-6322-4284-b42a-73e007df2da3" || got.Name != "summarizer-1" || got.Type != "swarm" || got.Desc != "Read demo.txt and summarize it." {
		t.Fatalf("member = %+v", got)
	}
	if entries[0].Kind != transcript.EntryTool {
		t.Errorf("swarm title call kind = %q; want a plain tool entry", entries[0].Kind)
	}
}
