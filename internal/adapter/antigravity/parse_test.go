package antigravity

import (
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/MunifTanjim/argus/internal/transcript"
)

// agy-legacy: agy 1.0.x format (one call per line, typed results). The behavior tests on it
// still apply to agy 1.5; port them to sampleTranscriptV15 before you drop it.
const sampleTranscript = `{"type":"USER_INPUT","source":"USER_EXPLICIT","content":"<USER_REQUEST>\nlist the files\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nThe current local time is: 2026-07-05T01:00:00+06:00.\n</ADDITIONAL_METADATA>","step_index":0,"created_at":"2026-07-05T01:00:00Z"}
{"type":"CONVERSATION_HISTORY","source":"SYSTEM","step_index":1}
{"type":"PLANNER_RESPONSE","source":"MODEL","thinking":"I should list the dir.","content":"Listing now.","step_index":2}
{"type":"PLANNER_RESPONSE","source":"MODEL","tool_calls":[{"name":"list_dir","args":{"DirectoryPath":"/x","toolSummary":"List /x"}}],"step_index":3}
{"type":"LIST_DIRECTORY","source":"MODEL","content":"- a.go\n- b.go","step_index":4}
{"type":"PLANNER_RESPONSE","source":"MODEL","tool_calls":[{"name":"view_file","args":{"AbsolutePath":"/x/a.go","toolSummary":"View a.go"}}],"step_index":5}
{"type":"ERROR_MESSAGE","source":"SYSTEM","content":"Error: file not found","step_index":6}
{"type":"SYSTEM_MESSAGE","source":"SYSTEM","content":"<SYSTEM_MESSAGE>\nTask completed.\n</SYSTEM_MESSAGE>","step_index":7}
{"type":"PLANNER_RESPONSE","source":"MODEL","content":"Done.","step_index":8}
`

func parseSample(t *testing.T) []transcript.Entry {
	t.Helper()
	entries, err := parseTranscript(writeLines(t, sampleTranscript), false)
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func TestParseUserEntryStripsWrappers(t *testing.T) {
	c := parseSample(t)
	if len(c) < 1 || c[0].Kind != transcript.EntryUser {
		t.Fatalf("first entry should be user, got %+v", c)
	}
	if c[0].Text != "list the files" {
		t.Fatalf("user text = %q; want %q", c[0].Text, "list the files")
	}
}

func TestParseThinkingTextToolOrder(t *testing.T) {
	es := parseSample(t)
	kinds := []transcript.EntryKind{}
	for _, e := range es {
		kinds = append(kinds, e.Kind)
	}
	// All MODEL lines fold into one turn; no footer until the next USER_INPUT.
	want := []transcript.EntryKind{transcript.EntryUser, transcript.EntryThinking, transcript.EntryText, transcript.EntryTool, transcript.EntryTool, transcript.EntrySystem, transcript.EntryText}
	if !reflect.DeepEqual(kinds, want) {
		t.Fatalf("entry kinds = %v; want %v", kinds, want)
	}
}

func TestParseTurnFooterCounts(t *testing.T) {
	es := foldTranscript(append(mustScan(t, sampleTranscript), line{Type: "USER_INPUT", Content: "next"}), false)
	end := es[len(es)-2]
	if end.Kind != transcript.EntryTurnEnd || end.Thinking != 1 || end.ToolCount != 2 {
		t.Fatalf("footer = %+v; want thinking=1 toolCount=2", end)
	}
}

func mustScan(t *testing.T, content string) []line {
	t.Helper()
	lines, err := scanTranscript(writeLines(t, content))
	if err != nil {
		t.Fatal(err)
	}
	return lines
}

func TestParseToolResultAdjacency(t *testing.T) {
	var listTool, viewTool transcript.Entry
	for _, it := range parseSample(t) {
		if it.ToolName == "list_dir" {
			listTool = it
		}
		if it.ToolName == "view_file" {
			viewTool = it
		}
	}
	if listTool.Result != "- a.go\n- b.go" {
		t.Fatalf("list_dir result = %q", listTool.Result)
	}
	if listTool.InputPreview != "List /x" {
		t.Fatalf("list_dir preview = %q; want %q", listTool.InputPreview, "List /x")
	}
	if viewTool.Result != "Error: file not found" || !viewTool.ResultIsError {
		t.Fatalf("view_file result=%q err=%v; want error", viewTool.Result, viewTool.ResultIsError)
	}
}

func TestParseToolIDsUnique(t *testing.T) {
	seen := map[string]bool{}
	for _, it := range parseSample(t) {
		if it.Kind != transcript.EntryTool {
			continue
		}
		if it.ToolID == "" || seen[it.ToolID] {
			t.Fatalf("tool id missing/duplicate: %q (seen %v)", it.ToolID, seen)
		}
		seen[it.ToolID] = true
	}
}

func TestFoldTranscriptFlatEntries(t *testing.T) {
	es := foldTranscript([]line{
		{Type: "USER_INPUT", Content: "<USER_REQUEST>hi</USER_REQUEST>", CreatedAt: "2026-10-06T00:00:00Z"},
		{Type: "PLANNER_RESPONSE", Thinking: "hmm", Content: "hello", CreatedAt: "2026-10-06T00:00:01Z"},
		{Type: "USER_INPUT", Content: "<USER_REQUEST>more</USER_REQUEST>"},
	}, false)
	var got []transcript.EntryKind
	for _, e := range es {
		got = append(got, e.Kind)
	}
	want := []transcript.EntryKind{transcript.EntryUser, transcript.EntryThinking, transcript.EntryText,
		transcript.EntryTurnEnd, transcript.EntryUser}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("kinds = %v, want %v", got, want)
	}
	for i, e := range es {
		if want := "e" + strconv.Itoa(i); e.ID != want {
			t.Errorf("entry %d id = %q, want %q", i, e.ID, want)
		}
	}
}

func TestFoldTranscriptTrailingTurnHasNoFooter(t *testing.T) {
	es := foldTranscript([]line{
		{Type: "USER_INPUT", Content: "hi"},
		{Type: "PLANNER_RESPONSE", Content: "hello"},
	}, false)
	if es[len(es)-1].Kind == transcript.EntryTurnEnd {
		t.Fatalf("trailing turn got a footer")
	}
}

func TestStampTurnModel(t *testing.T) {
	es := []transcript.Entry{{Kind: transcript.EntryText}, {Kind: transcript.EntryTurnEnd}}
	stampTurnModelWith(es, "Gemini 3", "#123456")
	if es[1].ModelName != "Gemini 3" || es[0].ModelName != "" {
		t.Errorf("stamped = %+v", es)
	}
}

func TestFoldTranscriptEmptyTurnHasNoFooter(t *testing.T) {
	es := foldTranscript([]line{
		{Type: "USER_INPUT", Content: "hi"},
		{Type: "PLANNER_RESPONSE"},
		{Type: "USER_INPUT", Content: "next"},
	}, false)
	for _, e := range es {
		if e.Kind == transcript.EntryTurnEnd {
			t.Fatalf("empty turn got a footer: %+v", es)
		}
	}
}

func TestFoldTranscriptFooterKeepsTimestamp(t *testing.T) {
	es := foldTranscript([]line{
		{Type: "USER_INPUT", Content: "hi"},
		{Type: "PLANNER_RESPONSE", Content: "a", CreatedAt: "2026-10-06T00:00:01Z"},
		{Type: "PLANNER_RESPONSE", Content: "b"},
		{Type: "USER_INPUT", Content: "next"},
	}, false)
	if got := es[3].Timestamp; es[3].Kind != transcript.EntryTurnEnd || got != "2026-10-06T00:00:01Z" {
		t.Fatalf("footer = %+v", es[3])
	}
}

func TestFoldTranscriptFinishedClosesFinalTurn(t *testing.T) {
	es := foldTranscript(mustScan(t, sampleTranscript), true)
	end := es[len(es)-1]
	if end.Kind != transcript.EntryTurnEnd || end.Thinking != 1 || end.ToolCount != 2 {
		t.Fatalf("finished final turn footer = %+v", end)
	}
	es = foldTranscript([]line{{Type: "USER_INPUT", Content: "hi"}, {Type: "PLANNER_RESPONSE"}}, true)
	if es[len(es)-1].Kind == transcript.EntryTurnEnd {
		t.Fatalf("empty finished turn got a footer: %+v", es)
	}
}

// agy 1.5: several tool calls per PLANNER_RESPONSE, GENERIC results in call
// order, errors flagged by status, and model + tokens on each response.
const sampleTranscriptV15 = `{"type":"USER_INPUT","source":"USER_EXPLICIT","content":"<USER_REQUEST>\ndo it\n</USER_REQUEST>","step_index":0,"created_at":"2026-12-05T16:10:00Z"}
{"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","model":"gemini-4-hydrogen-low","input_tokens":2393,"cache_read_tokens":9668,"output_tokens":463,"tool_calls":[{"name":"run_command","args":{"CommandLine":"echo hi","toolSummary":"Echo hi"}},{"name":"read_file","args":{"Path":"/x/a.go"}},{"name":"write_file","args":{"Path":"/x/b.txt","Content":"hello"}}],"step_index":1,"created_at":"2026-12-05T16:10:01Z"}
{"type":"GENERIC","source":"MODEL","status":"DONE","content":"Created At: 2026-12-05T22:10:03+06:00\nCompleted At: 2026-12-05T22:10:04+06:00\nCommand exited with code 0.\n\nCommand output:\nhi\r\n","step_index":2}
{"type":"GENERIC","source":"MODEL","status":"ERROR","error":"tool call denied by pre-tool hook: ","content":"Encountered error in step execution: tool call denied by pre-tool hook: ","step_index":3}
{"type":"SYSTEM_MESSAGE","source":"SYSTEM","content":"<SYSTEM_MESSAGE>timer</SYSTEM_MESSAGE>","step_index":4}
{"type":"GENERIC","source":"MODEL","status":"DONE","content":"Created file.","step_index":5}
{"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","model":"gemini-4-hydrogen-low","input_tokens":2651,"cache_read_tokens":10012,"output_tokens":114,"content":"done","step_index":6,"created_at":"2026-12-05T16:10:09Z"}
`

func TestFoldV15PairsResultsInCallOrder(t *testing.T) {
	es := foldTranscript(mustScan(t, sampleTranscriptV15), false)
	var tools []transcript.Entry
	for _, e := range es {
		if e.Kind == transcript.EntryTool {
			tools = append(tools, e)
		}
	}
	if len(tools) != 3 {
		t.Fatalf("got %d tool entries; want 3", len(tools))
	}
	want := []struct {
		name, result string
		isErr        bool
	}{
		{"run_command", "Command exited with code 0.", false},
		{"read_file", "Encountered error in step execution", true},
		{"write_file", "Created file.", false},
	}
	for i, w := range want {
		got := tools[i]
		if got.ToolName != w.name || !strings.Contains(got.Result, w.result) || got.ResultIsError != w.isErr {
			t.Errorf("tool %d = {%s, %q, err=%v}; want {%s, ~%q, err=%v}", i, got.ToolName, got.Result, got.ResultIsError, w.name, w.result, w.isErr)
		}
	}
}

func TestFoldV15FooterModelAndUsage(t *testing.T) {
	es := foldTranscript(mustScan(t, sampleTranscriptV15), true)
	end := es[len(es)-1]
	if end.Kind != transcript.EntryTurnEnd {
		t.Fatalf("last entry = %+v; want turn end", end)
	}
	if end.ModelName != "gemini-4-hydrogen-low" || end.ModelColor == "" {
		t.Errorf("footer model = %q (%q); want gemini-4-hydrogen-low with gemini color", end.ModelName, end.ModelColor)
	}
	want := transcript.Usage{Input: 2651, CacheRead: 10012, Output: 463 + 114}
	if end.Usage != want {
		t.Errorf("footer usage = %+v; want %+v (latest input/cache, summed output)", end.Usage, want)
	}
	if end.ToolCount != 3 {
		t.Errorf("footer toolCount = %d; want 3", end.ToolCount)
	}
}

func TestToolPreviewFallsBackToMainArg(t *testing.T) {
	cases := map[string]string{
		`{"CommandLine":"echo hi","toolSummary":"Echo hi"}`: "Echo hi",
		`{"Path":"/x/a.go"}`:                  "/x/a.go",
		`{"query":"tmux passthrough"}`:        "tmux passthrough",
		`{"steps":[]}`:                        "",
		`{"Description":"demo\nsecond line"}`: "demo",
	}
	for args, want := range cases {
		if got := toolPreview([]byte(args)); got != want {
			t.Errorf("toolPreview(%s) = %q; want %q", args, got, want)
		}
	}
}

func TestSystemEntry(t *testing.T) {
	wrap := func(s string) line {
		return line{Type: "SYSTEM_MESSAGE", Content: "The following is a <SYSTEM_MESSAGE> not actually sent by the user.\n\n<SYSTEM_MESSAGE>\n" + s + "\n</SYSTEM_MESSAGE>"}
	}
	cases := []struct {
		in            line
		label, detail string
	}{
		{wrap("[Message] timestamp=2026-12-05T17:04:16Z sender=b2a9bd1a-4ce0 priority=MESSAGE_PRIORITY_HIGH content=You have just started.\n\nRead demo.txt."), "Message from b2a9bd1a-4ce0", "You have just started.\n\nRead demo.txt."},
		{wrap("[Message] timestamp=2026-12-05T16:03:25Z sender=b2a9bd1a-4ce0/task-6 priority=MESSAGE_PRIORITY_HIGH content=60s timer finished"), "Message from b2a9bd1a-4ce0/task-6", "60s timer finished"},
		{wrap("[Message] timestamp=2026-12-05T17:04:21Z sender=system priority=MESSAGE_PRIORITY_HIGH content=[swarm] new board message #4"), "System notice", "[swarm] new board message #4"},
		{wrap("[board] the latest message is #4 (you have read up to #3)."), "System message", "[board] the latest message is #4 (you have read up to #3)."},
	}
	for _, c := range cases {
		e, ok := systemEntry(c.in)
		if !ok || e.Kind != transcript.EntrySystem || e.Label != c.label || e.Detail != c.detail {
			t.Errorf("systemEntry = %+v, %v; want label %q detail %q", e, ok, c.label, c.detail)
		}
	}
	if _, ok := systemEntry(wrap("  ")); ok {
		t.Error("empty SYSTEM_MESSAGE should yield no entry")
	}
}

func TestFoldCheckpointIsCompact(t *testing.T) {
	cp := "{{ CHECKPOINT 0 }}\n **The earlier parts of this conversation have been truncated due to its long length. The following content summarizes the truncated context so that you may continue your work. **\n\n\n# USER Objective:\nGreeting And Initial Introduction\n\n# User Requests\n1. Hello\n\n**IMPORTANT: this summary is just for your reference. DO NOT ACKNOWLEDGE THIS CHECKPOINT MESSAGE.**"
	lines := []line{
		{Type: "USER_INPUT", Content: "<USER_REQUEST>\nHello\n</USER_REQUEST>"},
		{Type: "PLANNER_RESPONSE", Content: "Hi!"},
		{Type: "CHECKPOINT", Content: cp, CreatedAt: "2026-07-05T16:00:00Z"},
		{Type: "USER_INPUT", Content: "<USER_REQUEST>\nnext\n</USER_REQUEST>"},
	}
	es := foldTranscript(lines, false)
	var kinds []transcript.EntryKind
	for _, e := range es {
		kinds = append(kinds, e.Kind)
	}
	want := []transcript.EntryKind{transcript.EntryUser, transcript.EntryText, transcript.EntryTurnEnd, transcript.EntryCompact, transcript.EntryUser}
	if !reflect.DeepEqual(kinds, want) {
		t.Fatalf("kinds = %v; want %v", kinds, want)
	}
	got := es[3].Summary
	if !strings.HasPrefix(got, "# USER Objective:") || !strings.HasSuffix(got, "1. Hello") {
		t.Errorf("summary = %q; want the body without header, notice, or instruction", got)
	}
	if es[3].Timestamp != "2026-07-05T16:00:00Z" {
		t.Errorf("timestamp = %q", es[3].Timestamp)
	}
}
