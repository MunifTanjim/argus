package parser_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/adapter/claudecode/parser"
)

// helper to build an Entry quickly.
func makeEntry(typ, uuid, ts string, content json.RawMessage, opts ...func(*parser.Entry)) parser.Entry {
	e := parser.Entry{
		Type:      typ,
		UUID:      uuid,
		Timestamp: ts,
	}
	e.Message.Role = typ // default role = type
	e.Message.Content = content
	for _, fn := range opts {
		fn(&e)
	}
	return e
}

func withModel(m string) func(*parser.Entry) {
	return func(e *parser.Entry) { e.Message.Model = m }
}

func withSidechain() func(*parser.Entry) {
	return func(e *parser.Entry) { e.IsSidechain = true }
}

func withMeta() func(*parser.Entry) {
	return func(e *parser.Entry) { e.IsMeta = true }
}

func withStopReason(r string) func(*parser.Entry) {
	return func(e *parser.Entry) {
		e.Message.StopReason = &r
	}
}

// --- Classify tests ---

func TestClassify_UserMessage(t *testing.T) {
	e := makeEntry("user", "u1", "2025-01-15T10:00:00.000Z",
		json.RawMessage(`"Can you help me with this?"`))

	msg, ok := parser.Classify(e)
	if !ok {
		t.Fatal("expected Classify to succeed for user message")
	}
	u, isUser := msg.(parser.UserMsg)
	if !isUser {
		t.Fatalf("expected UserMsg, got %T", msg)
	}
	if u.Text != "Can you help me with this?" {
		t.Errorf("Text = %q, want %q", u.Text, "Can you help me with this?")
	}
	if u.Timestamp.IsZero() {
		t.Error("Timestamp should not be zero")
	}
}

func TestClassify_AssistantMessage(t *testing.T) {
	content := json.RawMessage(`[
		{"type":"thinking","thinking":"Let me consider..."},
		{"type":"text","text":"Here is my answer."},
		{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"ls"}},
		{"type":"tool_use","id":"t2","name":"Read","input":{"path":"foo.go"}}
	]`)

	e := makeEntry("assistant", "a1", "2025-01-15T10:00:05.500Z", content,
		withModel("claude-opus-4-6"),
		withStopReason("end_turn"),
	)
	e.Message.Usage.InputTokens = 100
	e.Message.Usage.OutputTokens = 50
	e.Message.Usage.CacheReadInputTokens = 25
	e.Message.Usage.CacheCreationInputTokens = 10

	msg, ok := parser.Classify(e)
	if !ok {
		t.Fatal("expected Classify to succeed for assistant message")
	}
	ai, isAI := msg.(parser.AIMsg)
	if !isAI {
		t.Fatalf("expected AIMsg, got %T", msg)
	}
	if ai.Model != "claude-opus-4-6" {
		t.Errorf("Model = %q, want %q", ai.Model, "claude-opus-4-6")
	}
	if ai.Text != "Here is my answer." {
		t.Errorf("Text = %q, want %q", ai.Text, "Here is my answer.")
	}
	if ai.ThinkingCount != 1 {
		t.Errorf("Thinking = %d, want 1", ai.ThinkingCount)
	}
	if len(ai.ToolCalls) != 2 {
		t.Errorf("len(ToolCalls) = %d, want 2", len(ai.ToolCalls))
	}
	if ai.Usage.TotalTokens() != 185 {
		t.Errorf("TotalTokens = %d, want 185", ai.Usage.TotalTokens())
	}
	if ai.StopReason != "end_turn" {
		t.Errorf("StopReason = %q, want %q", ai.StopReason, "end_turn")
	}
}

func TestClassify_SystemMessage(t *testing.T) {
	content := json.RawMessage(`"<local-command-stdout>Hello from command</local-command-stdout>"`)
	e := makeEntry("user", "s1", "2025-01-15T10:00:06.000Z", content)

	msg, ok := parser.Classify(e)
	if !ok {
		t.Fatal("expected Classify to succeed for system message")
	}
	sys, isSys := msg.(parser.SystemMsg)
	if !isSys {
		t.Fatalf("expected SystemMsg, got %T", msg)
	}
	if sys.Output != "Hello from command" {
		t.Errorf("Output = %q, want %q", sys.Output, "Hello from command")
	}
}

func TestClassify_AwaySummarySurfaced(t *testing.T) {
	e := parser.Entry{
		Type:      "system",
		Subtype:   "away_summary",
		UUID:      "as1",
		Timestamp: "2025-01-15T10:00:00Z",
		Content:   json.RawMessage(`"You explored the parser and fixed a bug."`),
	}
	msg, ok := parser.Classify(e)
	if !ok {
		t.Fatal("away_summary recap should surface")
	}
	sys, isSys := msg.(parser.SystemMsg)
	if !isSys {
		t.Fatalf("expected SystemMsg, got %T", msg)
	}
	if sys.Output != "You explored the parser and fixed a bug." {
		t.Errorf("Output = %q", sys.Output)
	}
	if sys.Label != "Recap" {
		t.Errorf("Label = %q, want Recap", sys.Label)
	}
}

func TestClassify_OtherSystemStillNoise(t *testing.T) {
	e := parser.Entry{
		Type:      "system",
		Subtype:   "post_tool_use",
		UUID:      "sx1",
		Timestamp: "2025-01-15T10:00:00Z",
		Content:   json.RawMessage(`"internal bookkeeping"`),
	}
	if _, ok := parser.Classify(e); ok {
		t.Fatal("non-away_summary system entries should remain noise")
	}
}

func TestClassify_MetaSidecarsDropped(t *testing.T) {
	// Startup/resume metadata sidecars carry no visible content and must not fold
	// into an empty "(no output)" chunk.
	for _, typ := range []string{"last-prompt", "mode"} {
		e := parser.Entry{Type: typ, UUID: "m1", Timestamp: "2025-01-15T10:00:00Z"}
		if _, ok := parser.Classify(e); ok {
			t.Fatalf("%q entry should be dropped as noise", typ)
		}
	}
}

func TestClassify_SidechainFiltered(t *testing.T) {
	e := makeEntry("assistant", "sc1", "2025-01-15T10:00:00Z",
		json.RawMessage(`[{"type":"text","text":"sidechain"}]`),
		withSidechain(), withModel("claude-opus-4-6"),
	)
	_, ok := parser.Classify(e)
	if ok {
		t.Fatal("sidechain messages should be filtered out")
	}
}

func TestClassify_HardNoise(t *testing.T) {
	tests := []struct {
		name    string
		typ     string
		content json.RawMessage
		opts    []func(*parser.Entry)
	}{
		{
			name:    "system type",
			typ:     "system",
			content: json.RawMessage(`"system prompt"`),
		},
		{
			name:    "system-reminder wrapped",
			typ:     "user",
			content: json.RawMessage(`"<system-reminder>Remember this</system-reminder>"`),
		},
		{
			name:    "synthetic assistant",
			typ:     "assistant",
			content: json.RawMessage(`"synthetic content"`),
			opts:    []func(*parser.Entry){withModel("<synthetic>")},
		},
		{
			name:    "empty stdout",
			typ:     "user",
			content: json.RawMessage(`"<local-command-stdout></local-command-stdout>"`),
		},
		{
			name:    "empty stderr",
			typ:     "user",
			content: json.RawMessage(`"<local-command-stderr></local-command-stderr>"`),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := makeEntry(tt.typ, "noise", "2025-01-15T10:00:00Z", tt.content, tt.opts...)
			_, ok := parser.Classify(e)
			if ok {
				t.Errorf("expected noise entry %q to be filtered out", tt.name)
			}
		})
	}
}

func TestClassify_InterruptMarker(t *testing.T) {
	for _, content := range []json.RawMessage{
		json.RawMessage(`"[Request interrupted by user at 2025-01-15T10:00:00Z]"`),
		json.RawMessage(`[{"type":"text","text":"[Request interrupted by user at 2025-01-15T10:00:00Z]"}]`),
	} {
		e := makeEntry("user", "int", "2025-01-15T10:00:00Z", content)
		msg, ok := parser.Classify(e)
		if !ok {
			t.Fatalf("interrupt marker should classify, content=%s", content)
		}
		ai, isAI := msg.(parser.AIMsg)
		if !isAI || !ai.IsMeta || !ai.Interrupted {
			t.Errorf("want interrupted meta AIMsg, got %+v", msg)
		}
	}
}

func TestClassify_MetaUserMessage(t *testing.T) {
	e := makeEntry("user", "m1", "2025-01-15T10:00:03.500Z",
		json.RawMessage(`"Tool result: success"`),
		withMeta(),
	)
	msg, ok := parser.Classify(e)
	if !ok {
		t.Fatal("expected Classify to succeed for meta user message")
	}
	ai, isAI := msg.(parser.AIMsg)
	if !isAI {
		t.Fatalf("expected AIMsg for meta user message, got %T", msg)
	}
	if !ai.IsMeta {
		t.Error("IsMeta should be true")
	}
}

// --- parseTimestamp tests ---

func TestParseTimestamp_RFC3339Nano(t *testing.T) {
	ts := parser.ParseTimestamp("2025-01-15T10:00:05.500Z")
	if ts.IsZero() {
		t.Fatal("expected non-zero time")
	}
	if ts.Year() != 2025 || ts.Month() != time.January || ts.Day() != 15 {
		t.Errorf("date = %v, want 2025-01-15", ts)
	}
}

func TestParseTimestamp_RFC3339(t *testing.T) {
	ts := parser.ParseTimestamp("2025-01-15T10:00:05Z")
	if ts.IsZero() {
		t.Fatal("expected non-zero time")
	}
	if ts.Second() != 5 {
		t.Errorf("Second = %d, want 5", ts.Second())
	}
}

func TestParseTimestamp_NoTimezone(t *testing.T) {
	ts := parser.ParseTimestamp("2025-01-15T10:00:05.500")
	if ts.IsZero() {
		t.Fatal("expected non-zero time for format without timezone")
	}
}

func TestParseTimestamp_Invalid(t *testing.T) {
	ts := parser.ParseTimestamp("not-a-timestamp")
	if !ts.IsZero() {
		t.Errorf("expected zero time for invalid input, got %v", ts)
	}
}

// --- ContentBlock tests ---

func TestClassify_AssistantBlocks_ThinkingTextToolUse(t *testing.T) {
	content := json.RawMessage(`[
		{"type":"thinking","thinking":"Let me think about this..."},
		{"type":"text","text":"Here is the answer."},
		{"type":"tool_use","id":"call_1","name":"Read","input":{"file_path":"/tmp/foo.go"}}
	]`)

	e := makeEntry("assistant", "a1", "2025-01-15T10:00:00Z", content,
		withModel("claude-opus-4-6"), withStopReason("end_turn"))

	msg, ok := parser.Classify(e)
	if !ok {
		t.Fatal("expected Classify to succeed")
	}
	ai := msg.(parser.AIMsg)

	if len(ai.Blocks) != 3 {
		t.Fatalf("len(Blocks) = %d, want 3", len(ai.Blocks))
	}

	// Block 0: thinking
	if ai.Blocks[0].Type != "thinking" {
		t.Errorf("Blocks[0].Type = %q, want thinking", ai.Blocks[0].Type)
	}
	if ai.Blocks[0].Text != "Let me think about this..." {
		t.Errorf("Blocks[0].Text = %q, want thinking text", ai.Blocks[0].Text)
	}

	// Block 1: text
	if ai.Blocks[1].Type != "text" {
		t.Errorf("Blocks[1].Type = %q, want text", ai.Blocks[1].Type)
	}
	if ai.Blocks[1].Text != "Here is the answer." {
		t.Errorf("Blocks[1].Text = %q, want text content", ai.Blocks[1].Text)
	}

	// Block 2: tool_use
	if ai.Blocks[2].Type != "tool_use" {
		t.Errorf("Blocks[2].Type = %q, want tool_use", ai.Blocks[2].Type)
	}
	if ai.Blocks[2].ToolID != "call_1" {
		t.Errorf("Blocks[2].ToolID = %q, want call_1", ai.Blocks[2].ToolID)
	}
	if ai.Blocks[2].ToolName != "Read" {
		t.Errorf("Blocks[2].ToolName = %q, want Read", ai.Blocks[2].ToolName)
	}
	if string(ai.Blocks[2].ToolInput) != `{"file_path":"/tmp/foo.go"}` {
		t.Errorf("Blocks[2].ToolInput = %s, want file_path JSON", string(ai.Blocks[2].ToolInput))
	}
}

func TestClassify_AssistantBlocks_ThinkingTextCaptured(t *testing.T) {
	content := json.RawMessage(`[
		{"type":"thinking","thinking":"Deep thoughts here"},
		{"type":"thinking","thinking":"More deep thoughts"},
		{"type":"text","text":"Output"}
	]`)
	e := makeEntry("assistant", "a1", "2025-01-15T10:00:00Z", content, withModel("claude-opus-4-6"))

	msg, _ := parser.Classify(e)
	ai := msg.(parser.AIMsg)

	// Thinking count still correct for backward compat
	if ai.ThinkingCount != 2 {
		t.Errorf("Thinking count = %d, want 2", ai.ThinkingCount)
	}

	// But blocks capture the actual text
	if ai.Blocks[0].Text != "Deep thoughts here" {
		t.Errorf("Blocks[0].Text = %q, want first thinking text", ai.Blocks[0].Text)
	}
	if ai.Blocks[1].Text != "More deep thoughts" {
		t.Errorf("Blocks[1].Text = %q, want second thinking text", ai.Blocks[1].Text)
	}
}

func TestClassify_AssistantBlocks_ToolInputCaptured(t *testing.T) {
	content := json.RawMessage(`[
		{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"go test ./...","description":"Run tests"}}
	]`)
	e := makeEntry("assistant", "a1", "2025-01-15T10:00:00Z", content, withModel("claude-opus-4-6"))

	msg, _ := parser.Classify(e)
	ai := msg.(parser.AIMsg)

	if len(ai.Blocks) != 1 {
		t.Fatalf("len(Blocks) = %d, want 1", len(ai.Blocks))
	}

	// Verify the raw JSON is captured
	var parsed map[string]string
	if err := json.Unmarshal(ai.Blocks[0].ToolInput, &parsed); err != nil {
		t.Fatalf("failed to parse ToolInput: %v", err)
	}
	if parsed["command"] != "go test ./..." {
		t.Errorf("ToolInput.command = %q, want 'go test ./...'", parsed["command"])
	}
}

func TestClassify_AssistantBlocks_OrderMatchesRawArray(t *testing.T) {
	content := json.RawMessage(`[
		{"type":"text","text":"first"},
		{"type":"thinking","thinking":"middle"},
		{"type":"tool_use","id":"t1","name":"Bash","input":{}},
		{"type":"text","text":"last"}
	]`)
	e := makeEntry("assistant", "a1", "2025-01-15T10:00:00Z", content, withModel("claude-opus-4-6"))

	msg, _ := parser.Classify(e)
	ai := msg.(parser.AIMsg)

	if len(ai.Blocks) != 4 {
		t.Fatalf("len(Blocks) = %d, want 4", len(ai.Blocks))
	}

	wantTypes := []string{"text", "thinking", "tool_use", "text"}
	for i, want := range wantTypes {
		if ai.Blocks[i].Type != want {
			t.Errorf("Blocks[%d].Type = %q, want %q", i, ai.Blocks[i].Type, want)
		}
	}
}

func TestClassify_AssistantBlocks_BackwardCompat(t *testing.T) {
	// Verify flat fields are still populated correctly alongside Blocks
	content := json.RawMessage(`[
		{"type":"thinking","thinking":"hmm"},
		{"type":"text","text":"answer"},
		{"type":"tool_use","id":"t1","name":"Read","input":{"file_path":"x.go"}}
	]`)

	e := makeEntry("assistant", "a1", "2025-01-15T10:00:00Z", content,
		withModel("claude-opus-4-6"), withStopReason("tool_use"))
	e.Message.Usage.InputTokens = 50
	e.Message.Usage.OutputTokens = 30

	msg, _ := parser.Classify(e)
	ai := msg.(parser.AIMsg)

	// Flat fields
	if ai.Text != "answer" {
		t.Errorf("Text = %q, want 'answer'", ai.Text)
	}
	if ai.ThinkingCount != 1 {
		t.Errorf("Thinking = %d, want 1", ai.ThinkingCount)
	}
	if len(ai.ToolCalls) != 1 || ai.ToolCalls[0].Name != "Read" {
		t.Errorf("ToolCalls = %v, want [{t1 Read}]", ai.ToolCalls)
	}
	if ai.StopReason != "tool_use" {
		t.Errorf("StopReason = %q, want 'tool_use'", ai.StopReason)
	}
	if ai.Usage.InputTokens != 50 || ai.Usage.OutputTokens != 30 {
		t.Errorf("Usage = %+v, want {50 30 0 0}", ai.Usage)
	}

	// Blocks also populated
	if len(ai.Blocks) != 3 {
		t.Errorf("len(Blocks) = %d, want 3", len(ai.Blocks))
	}
}

func TestClassify_MetaUser_ArrayWithToolResult(t *testing.T) {
	content := json.RawMessage(`[
		{"type":"tool_result","tool_use_id":"call_1","content":"file contents here","is_error":false},
		{"type":"tool_result","tool_use_id":"call_2","content":"error: not found","is_error":true}
	]`)
	e := makeEntry("user", "m1", "2025-01-15T10:00:01Z", content, withMeta())

	msg, ok := parser.Classify(e)
	if !ok {
		t.Fatal("expected meta user to classify")
	}
	ai := msg.(parser.AIMsg)
	if !ai.IsMeta {
		t.Error("IsMeta should be true")
	}

	if len(ai.Blocks) != 2 {
		t.Fatalf("len(Blocks) = %d, want 2", len(ai.Blocks))
	}

	// Block 0
	if ai.Blocks[0].Type != "tool_result" {
		t.Errorf("Blocks[0].Type = %q, want tool_result", ai.Blocks[0].Type)
	}
	if ai.Blocks[0].ToolID != "call_1" {
		t.Errorf("Blocks[0].ToolID = %q, want call_1", ai.Blocks[0].ToolID)
	}
	if ai.Blocks[0].Content != "file contents here" {
		t.Errorf("Blocks[0].Content = %q, want 'file contents here'", ai.Blocks[0].Content)
	}
	if ai.Blocks[0].IsError {
		t.Error("Blocks[0].IsError should be false")
	}

	// Block 1
	if ai.Blocks[1].ToolID != "call_2" {
		t.Errorf("Blocks[1].ToolID = %q, want call_2", ai.Blocks[1].ToolID)
	}
	if !ai.Blocks[1].IsError {
		t.Error("Blocks[1].IsError should be true")
	}
}

func TestClassify_MetaUser_StringContent(t *testing.T) {
	e := makeEntry("user", "m1", "2025-01-15T10:00:01Z",
		json.RawMessage(`"plain text tool result"`), withMeta())

	msg, _ := parser.Classify(e)
	ai := msg.(parser.AIMsg)

	if len(ai.Blocks) != 1 {
		t.Fatalf("len(Blocks) = %d, want 1", len(ai.Blocks))
	}
	if ai.Blocks[0].Type != "text" {
		t.Errorf("Blocks[0].Type = %q, want text", ai.Blocks[0].Type)
	}
	if ai.Blocks[0].Text != "plain text tool result" {
		t.Errorf("Blocks[0].Text = %q, want original text", ai.Blocks[0].Text)
	}
}

func TestClassify_MetaUser_ToolResultWithArrayContent(t *testing.T) {
	// tool_result blocks can have structured content (array of text blocks)
	content := json.RawMessage(`[
		{"type":"tool_result","tool_use_id":"call_1","content":[{"type":"text","text":"structured result"}],"is_error":false}
	]`)
	e := makeEntry("user", "m1", "2025-01-15T10:00:01Z", content, withMeta())

	msg, _ := parser.Classify(e)
	ai := msg.(parser.AIMsg)

	if len(ai.Blocks) != 1 {
		t.Fatalf("len(Blocks) = %d, want 1", len(ai.Blocks))
	}
	if ai.Blocks[0].Type != "tool_result" {
		t.Errorf("Type = %q, want tool_result", ai.Blocks[0].Type)
	}
	// Content should be stringified
	if ai.Blocks[0].Content == "" {
		t.Error("Content should not be empty for array content")
	}
}

// --- Teammate message classification tests ---

func jsonStr(s string) json.RawMessage {
	b, _ := json.Marshal(s)
	return b
}

func TestClassify_TeammateMessageProducesTeammateMsg(t *testing.T) {
	content := `<teammate-message teammate_id="researcher">Task #1 is done</teammate-message>`
	e := makeEntry("user", "u1", "2025-01-15T10:00:00Z", jsonStr(content))

	msg, ok := parser.Classify(e)
	if !ok {
		t.Fatal("teammate message should not be filtered")
	}

	tm, is := msg.(parser.TeammateMsg)
	if !is {
		t.Fatalf("got %T, want TeammateMsg", msg)
	}
	if tm.TeammateID != "researcher" {
		t.Errorf("TeammateID = %q, want researcher", tm.TeammateID)
	}
	if tm.Text != "Task #1 is done" {
		t.Errorf("Text = %q, want 'Task #1 is done'", tm.Text)
	}
}

func TestClassify_TeammateMessageExtractsColor(t *testing.T) {
	content := `<teammate-message teammate_id="worker" color="yellow">Task done</teammate-message>`
	e := makeEntry("user", "u1", "2025-01-15T10:00:00Z", jsonStr(content))

	msg, ok := parser.Classify(e)
	if !ok {
		t.Fatal("teammate message should not be filtered")
	}

	tm := msg.(parser.TeammateMsg)
	if tm.Color != "yellow" {
		t.Errorf("Color = %q, want yellow", tm.Color)
	}
}

func TestClassify_TeammateMessageExtractsSummary(t *testing.T) {
	content := `<teammate-message teammate_id="worker" color="yellow" summary="Fixed the retry header bug">Task done</teammate-message>`
	e := makeEntry("user", "u1", "2025-01-15T10:00:00Z", jsonStr(content))

	msg, ok := parser.Classify(e)
	if !ok {
		t.Fatal("teammate message should not be filtered")
	}
	if tm := msg.(parser.TeammateMsg); tm.Summary != "Fixed the retry header bug" {
		t.Errorf("Summary = %q, want the tag's summary", tm.Summary)
	}
}

// Claude Code delivers teammate messages that arrive together in one prompt.
func TestClassifyAll_SplitsBatchedTeammateMessages(t *testing.T) {
	content := "Another Claude session sent a message:\n" +
		`<teammate-message teammate_id="beta" color="green" summary="Reply with name">` + "\nbeta ready\n</teammate-message>\n\n" +
		`<teammate-message teammate_id="gamma" color="yellow">` + "\n" + `{"type":"shutdown_approved","from":"gamma"}` + "\n</teammate-message>\n\n" +
		`<teammate-message teammate_id="alpha" color="blue">` + "\n" + `{"type":"idle_notification","from":"alpha"}` + "\n</teammate-message>\n\n" +
		`<teammate-message teammate_id="gamma" color="yellow" summary="Reply">` + "\ngamma ready\n</teammate-message>\n\n" +
		"This came from another Claude session."
	e := makeEntry("user", "u1", "2025-01-15T10:00:00Z", jsonStr(content))

	msgs := parser.ClassifyAll(e)
	want := []parser.TeammateMsg{
		{TeammateID: "beta", Color: "green", Text: "beta ready", Summary: "Reply with name"},
		{TeammateID: "alpha", Color: "blue", IsIdle: true},
		{TeammateID: "gamma", Color: "yellow", Text: "gamma ready", Summary: "Reply"},
	}
	if len(msgs) != len(want) {
		t.Fatalf("ClassifyAll = %d messages, want %d (the shutdown drops): %+v", len(msgs), len(want), msgs)
	}
	for i, w := range want {
		tm, ok := msgs[i].(parser.TeammateMsg)
		if !ok {
			t.Fatalf("msgs[%d] = %T, want TeammateMsg", i, msgs[i])
		}
		w.Timestamp = tm.Timestamp
		if tm != w {
			t.Errorf("msgs[%d] = %+v, want %+v", i, tm, w)
		}
	}
	if m, ok := parser.Classify(e); !ok || m.(parser.TeammateMsg).TeammateID != "beta" {
		t.Errorf("Classify = %+v, %v; want the first message, beta's", m, ok)
	}
}

// A dropped protocol block first does not hide the messages after it.
func TestClassify_TeammateBatchSkipsLeadingProtocol(t *testing.T) {
	content := `<teammate-message teammate_id="gamma">{"type":"shutdown_approved","from":"gamma"}</teammate-message>` + "\n" +
		`<teammate-message teammate_id="alpha">alpha ready</teammate-message>`
	e := makeEntry("user", "u1", "2025-01-15T10:00:00Z", jsonStr(content))
	m, ok := parser.Classify(e)
	if !ok || m.(parser.TeammateMsg).TeammateID != "alpha" {
		t.Fatalf("Classify = %+v, %v; want alpha's message", m, ok)
	}
	if n := len(parser.ClassifyAll(e)); n != 1 {
		t.Errorf("ClassifyAll = %d messages, want 1", n)
	}
}

func TestClassify_TeammateMessageNoColor(t *testing.T) {
	content := `<teammate-message teammate_id="worker">No color here</teammate-message>`
	e := makeEntry("user", "u1", "2025-01-15T10:00:00Z", jsonStr(content))

	msg, _ := parser.Classify(e)
	tm := msg.(parser.TeammateMsg)
	if tm.Color != "" {
		t.Errorf("Color = %q, want empty", tm.Color)
	}
}

func TestClassify_TeammateMessageExtractsContent(t *testing.T) {
	content := "<teammate-message teammate_id=\"lead\">You are working on task #1.\nPlease commit when done.</teammate-message>"
	e := makeEntry("user", "u1", "2025-01-15T10:00:00Z", jsonStr(content))

	msg, ok := parser.Classify(e)
	if !ok {
		t.Fatal("teammate message should not be filtered")
	}

	tm, is := msg.(parser.TeammateMsg)
	if !is {
		t.Fatalf("got %T, want TeammateMsg", msg)
	}
	if tm.TeammateID != "lead" {
		t.Errorf("TeammateID = %q, want lead", tm.TeammateID)
	}
	if tm.Text == "" {
		t.Error("Text should not be empty")
	}
}

// --- Teammate protocol noise tests ---

func TestClassify_TeammateProtocolIdleNotification(t *testing.T) {
	content := `<teammate-message teammate_id="worker" color="green">{"type":"idle_notification","from":"worker","timestamp":"2026-01-15T10:00:00Z","idleReason":"available"}</teammate-message>`
	e := makeEntry("user", "u1", "2025-01-15T10:00:00Z", jsonStr(content))

	msg, ok := parser.Classify(e)
	if !ok {
		t.Fatal("idle_notification should surface as a teammate 'done' marker, not be filtered")
	}
	tm, is := msg.(parser.TeammateMsg)
	if !is {
		t.Fatalf("got %T, want TeammateMsg", msg)
	}
	if !tm.IsIdle {
		t.Error("IsIdle = false, want true for idle_notification")
	}
	if tm.TeammateID != "worker" || tm.Color != "green" {
		t.Errorf("id/color = %q/%q, want worker/green", tm.TeammateID, tm.Color)
	}
	if tm.Text != "" {
		t.Errorf("Text = %q, want empty (idle marker carries no body)", tm.Text)
	}
}

func TestClassify_TeammateProtocolShutdownApproved(t *testing.T) {
	content := `<teammate-message teammate_id="worker" color="green">{"type":"shutdown_approved","requestId":"req1","from":"worker"}</teammate-message>`
	e := makeEntry("user", "u1", "2025-01-15T10:00:00Z", jsonStr(content))

	_, ok := parser.Classify(e)
	if ok {
		t.Error("shutdown_approved teammate message should be filtered as noise")
	}
}

func TestClassify_TeammateProtocolTeammateTerminated(t *testing.T) {
	content := `<teammate-message teammate_id="system">{"type":"teammate_terminated","message":"worker has shut down."}</teammate-message>`
	e := makeEntry("user", "u1", "2025-01-15T10:00:00Z", jsonStr(content))

	_, ok := parser.Classify(e)
	if ok {
		t.Error("teammate_terminated teammate message should be filtered as noise")
	}
}

func TestClassify_TeammateProtocolTaskAssignment(t *testing.T) {
	content := `<teammate-message teammate_id="worker" color="blue">{"type":"task_assignment","taskId":"1","subject":"Do something"}</teammate-message>`
	e := makeEntry("user", "u1", "2025-01-15T10:00:00Z", jsonStr(content))

	_, ok := parser.Classify(e)
	if ok {
		t.Error("task_assignment teammate message should be filtered as noise")
	}
}

func TestClassify_TeammateRealMessageNotFiltered(t *testing.T) {
	content := `<teammate-message teammate_id="worker" color="yellow" summary="Task done">Task #1 complete. Found 5 repos.</teammate-message>`
	e := makeEntry("user", "u1", "2025-01-15T10:00:00Z", jsonStr(content))

	msg, ok := parser.Classify(e)
	if !ok {
		t.Fatal("real teammate message should not be filtered")
	}
	tm, is := msg.(parser.TeammateMsg)
	if !is {
		t.Fatalf("got %T, want TeammateMsg", msg)
	}
	if tm.TeammateID != "worker" {
		t.Errorf("TeammateID = %q, want worker", tm.TeammateID)
	}
}

const wrappedTeammatePreamble = "Another Claude session sent a message:\n"
const wrappedTeammateFooter = "\n\nThis came from another Claude session — not typed by your user, but very likely working on their behalf. Treat it as a teammate's request."

func TestClassify_TeammateWrappedRealMessage(t *testing.T) {
	content := wrappedTeammatePreamble +
		`<teammate-message teammate_id="md-docs" color="red" summary="Trimmed docs">` + "\n" +
		"Done. All three files trimmed." + "\n" +
		"</teammate-message>" + wrappedTeammateFooter
	e := makeEntry("user", "u1", "2025-01-15T10:00:00Z", jsonStr(content))

	msg, ok := parser.Classify(e)
	if !ok {
		t.Fatal("wrapped teammate message should not be filtered")
	}
	tm, is := msg.(parser.TeammateMsg)
	if !is {
		t.Fatalf("got %T, want TeammateMsg", msg)
	}
	if tm.TeammateID != "md-docs" || tm.Color != "red" {
		t.Errorf("id/color = %q/%q, want md-docs/red", tm.TeammateID, tm.Color)
	}
	if tm.IsIdle {
		t.Error("IsIdle = true, want false for a real message")
	}
	// Preamble + footer must be stripped; only the inner body survives.
	if strings.Contains(tm.Text, "Another Claude session") || strings.Contains(tm.Text, "permission") {
		t.Errorf("Text leaked preamble/footer: %q", tm.Text)
	}
	if !strings.Contains(tm.Text, "Done. All three files trimmed.") {
		t.Errorf("Text = %q, want inner body", tm.Text)
	}
}

func TestClassify_TeammateWrappedIdle(t *testing.T) {
	content := wrappedTeammatePreamble +
		`<teammate-message teammate_id="md-docs" color="red">` + "\n" +
		`{"type":"idle_notification","from":"md-docs","timestamp":"2026-07-06T04:28:55.278Z","idleReason":"available"}` + "\n" +
		"</teammate-message>" + wrappedTeammateFooter
	e := makeEntry("user", "u1", "2025-01-15T10:00:00Z", jsonStr(content))

	msg, ok := parser.Classify(e)
	if !ok {
		t.Fatal("wrapped idle_notification should surface as a 'done' marker")
	}
	tm, is := msg.(parser.TeammateMsg)
	if !is {
		t.Fatalf("got %T, want TeammateMsg", msg)
	}
	if !tm.IsIdle {
		t.Error("IsIdle = false, want true")
	}
	if tm.TeammateID != "md-docs" {
		t.Errorf("TeammateID = %q, want md-docs", tm.TeammateID)
	}
}

func TestClassify_TeammateWrappedShutdownDropped(t *testing.T) {
	content := wrappedTeammatePreamble +
		`<teammate-message teammate_id="worker" color="blue">` + "\n" +
		`{"type":"shutdown_request","requestId":"req1"}` + "\n" +
		"</teammate-message>" + wrappedTeammateFooter
	e := makeEntry("user", "u1", "2025-01-15T10:00:00Z", jsonStr(content))

	if _, ok := parser.Classify(e); ok {
		t.Error("wrapped shutdown_request should still be filtered as noise")
	}
}

func TestClassify_SummaryProducesCompactMsg(t *testing.T) {
	// Summary entries carry text in the top-level "summary" field, not message.content.
	e := makeEntry("summary", "s1", "2025-01-15T10:00:00Z",
		json.RawMessage(`""`),
		func(e *parser.Entry) { e.Summary = "conversation summary text" })

	msg, ok := parser.Classify(e)
	if !ok {
		t.Fatal("summary entry should be classified, not filtered")
	}

	cm, is := msg.(parser.CompactMsg)
	if !is {
		t.Fatalf("got %T, want CompactMsg", msg)
	}
	if cm.Text != "conversation summary text" {
		t.Errorf("Text = %q, want 'conversation summary text'", cm.Text)
	}
	if cm.Timestamp.IsZero() {
		t.Error("Timestamp should not be zero")
	}
}

// TestClassify_ToolResultWithoutIsMeta: tool_result entries with isMeta unset
// (the real-world shape) are detected by content, not the flag.
func TestClassify_ToolResultWithoutIsMeta(t *testing.T) {
	content := json.RawMessage(`[
		{"type":"tool_result","tool_use_id":"toolu_abc","content":[{"type":"text","text":"On branch main\nnothing to commit"}]}
	]`)
	e := makeEntry("user", "u2", "2025-01-15T10:00:02.000Z", content)
	// IsMeta is intentionally NOT set (zero value = false).

	msg, ok := parser.Classify(e)
	if !ok {
		t.Fatal("expected Classify to succeed for tool_result entry without isMeta")
	}
	ai, isAI := msg.(parser.AIMsg)
	if !isAI {
		t.Fatalf("expected AIMsg, got %T", msg)
	}
	if !ai.IsMeta {
		t.Error("IsMeta should be true")
	}
	if len(ai.Blocks) != 1 {
		t.Fatalf("len(Blocks) = %d, want 1", len(ai.Blocks))
	}
	b := ai.Blocks[0]
	if b.Type != "tool_result" {
		t.Errorf("Block.Type = %q, want tool_result", b.Type)
	}
	if b.ToolID != "toolu_abc" {
		t.Errorf("Block.ToolID = %q, want toolu_abc", b.ToolID)
	}
	if b.Content != "On branch main\nnothing to commit" {
		t.Errorf("Block.Content = %q", b.Content)
	}
}

// TestClassify_ToolPipelineEndToEnd: Entry -> Classify -> BuildChunks with
// isMeta unset. Regression guard against silently dropping tool results/tokens.
func TestClassify_ToolPipelineEndToEnd(t *testing.T) {
	assistantContent := json.RawMessage(`[
		{"type":"tool_use","id":"toolu_abc","name":"Bash","input":{"command":"git status","description":"Check git status"}}
	]`)
	toolResultContent := json.RawMessage(`[
		{"type":"tool_result","tool_use_id":"toolu_abc","content":[{"type":"text","text":"On branch main\nnothing to commit, working tree clean"}]}
	]`)

	eAssistant := makeEntry("assistant", "a1", "2025-01-15T10:00:00.000Z", assistantContent, withModel("claude-sonnet-4-6"))
	eResult := makeEntry("user", "u1", "2025-01-15T10:00:01.500Z", toolResultContent)
	// eResult.IsMeta is false — the real-world shape.

	var msgs []parser.ClassifiedMsg
	for _, e := range []parser.Entry{eAssistant, eResult} {
		msg, ok := parser.Classify(e)
		if !ok {
			t.Fatalf("Classify(%s entry) returned false", e.Type)
		}
		msgs = append(msgs, msg)
	}

	chunks := parser.BuildChunks(msgs)
	if len(chunks) != 1 {
		t.Fatalf("len(chunks) = %d, want 1", len(chunks))
	}
	items := chunks[0].Items
	if len(items) != 1 {
		t.Fatalf("len(Items) = %d, want 1", len(items))
	}
	item := items[0]
	if item.Type != parser.ItemToolCall {
		t.Errorf("Type = %v, want ItemToolCall", item.Type)
	}
	if item.ToolResult == "" {
		t.Error("ToolResult is empty — tool result was not linked to tool_use")
	}
	if item.DurationMs != 1500 {
		t.Errorf("DurationMs = %d, want 1500", item.DurationMs)
	}
}

func TestClassify_SummaryEmptyContent(t *testing.T) {
	e := makeEntry("summary", "s1", "2025-01-15T10:00:00Z",
		json.RawMessage(`""`))

	msg, ok := parser.Classify(e)
	if !ok {
		t.Fatal("summary entry should be classified even with empty content")
	}

	cm, is := msg.(parser.CompactMsg)
	if !is {
		t.Fatalf("got %T, want CompactMsg", msg)
	}
	// Empty content is fine -- the TUI fills in a default
	_ = cm
}

// --- Bash mode and task notification tests ---

func TestClassify_BashOutputWithStderr(t *testing.T) {
	content := json.RawMessage(`"<bash-stdout>fatal: not a git repository\n</bash-stdout><bash-stderr>fatal: not a git repository\n</bash-stderr>"`)
	e := makeEntry("user", "b1", "2025-01-15T10:00:00Z", content)

	msg, ok := parser.Classify(e)
	if !ok {
		t.Fatal("expected Classify to succeed for bash output")
	}
	out, isOut := msg.(parser.ShellOutputMsg)
	if !isOut {
		t.Fatalf("expected ShellOutputMsg, got %T", msg)
	}
	if out.Output != "fatal: not a git repository" {
		t.Errorf("Output = %q, want %q", out.Output, "fatal: not a git repository")
	}
	if !out.IsError {
		t.Error("IsError should be true when bash-stderr is present")
	}
}

func TestClassify_BashOutputStdoutOnly(t *testing.T) {
	content := json.RawMessage(`"<bash-stdout>hello world</bash-stdout>"`)
	e := makeEntry("user", "b2", "2025-01-15T10:00:00Z", content)

	msg, ok := parser.Classify(e)
	if !ok {
		t.Fatal("expected Classify to succeed for bash stdout")
	}
	out, isOut := msg.(parser.ShellOutputMsg)
	if !isOut {
		t.Fatalf("expected ShellOutputMsg, got %T", msg)
	}
	if out.Output != "hello world" {
		t.Errorf("Output = %q, want %q", out.Output, "hello world")
	}
	if out.IsError {
		t.Error("IsError should be false when only stdout is present")
	}
}

func TestClassify_TaskNotificationCompleted(t *testing.T) {
	content := json.RawMessage(`"<task-notification>\n<task-id>abc123</task-id>\n<status>completed</status>\n<summary>Background command \"Run tests\" completed (exit code 0)</summary>\n</task-notification>\nRead the output file..."`)
	e := makeEntry("user", "t1", "2025-01-15T10:00:00Z", content)

	msg, ok := parser.Classify(e)
	if !ok {
		t.Fatal("expected Classify to succeed for task notification")
	}
	sys, isSys := msg.(parser.SystemMsg)
	if !isSys {
		t.Fatalf("expected SystemMsg, got %T", msg)
	}
	want := `Background command "Run tests" completed (exit code 0)`
	if sys.Output != want {
		t.Errorf("Output = %q, want %q", sys.Output, want)
	}
	if sys.IsError {
		t.Error("IsError should be false for completed status")
	}
}

func TestClassify_TaskNotificationKilled(t *testing.T) {
	content := json.RawMessage(`"<task-notification>\n<task-id>abc123</task-id>\n<status>killed</status>\n<summary>Background command \"Run server\" was stopped</summary>\n</task-notification>"`)
	e := makeEntry("user", "t2", "2025-01-15T10:00:00Z", content)

	msg, ok := parser.Classify(e)
	if !ok {
		t.Fatal("expected Classify to succeed for killed task notification")
	}
	sys := msg.(parser.SystemMsg)
	if !sys.IsError {
		t.Error("IsError should be true for killed status")
	}
}

// --- ToolSearch result tests ---

func withToolUseResult(raw json.RawMessage) func(*parser.Entry) {
	return func(e *parser.Entry) { e.ToolUseResult = raw }
}

func TestClassify_ToolSearchSingleTool(t *testing.T) {
	// Real JSONL shape: content array with tool_result + "Tool loaded." text,
	// toolUseResult has matches array.
	content := json.RawMessage(`[
		{"type":"tool_result","tool_use_id":"toolu_abc","content":[{"type":"tool_reference","tool_name":"Grep"}]},
		{"type":"text","text":"Tool loaded."}
	]`)
	toolResult := json.RawMessage(`{"matches":["Grep"],"query":"select:Grep","total_deferred_tools":116}`)

	e := makeEntry("user", "u1", "2025-01-15T10:00:00Z", content,
		withToolUseResult(toolResult))

	msg, ok := parser.Classify(e)
	if !ok {
		t.Fatal("expected Classify to succeed for ToolSearch result")
	}
	sys, isSys := msg.(parser.SystemMsg)
	if !isSys {
		t.Fatalf("expected SystemMsg, got %T", msg)
	}
	if sys.Output != "Loaded: Grep" {
		t.Errorf("Output = %q, want %q", sys.Output, "Loaded: Grep")
	}
}

func TestClassify_ToolSearchMultipleTools(t *testing.T) {
	content := json.RawMessage(`[
		{"type":"tool_result","tool_use_id":"toolu_abc","content":[
			{"type":"tool_reference","tool_name":"Bash"},
			{"type":"tool_reference","tool_name":"Glob"},
			{"type":"tool_reference","tool_name":"Read"}
		]},
		{"type":"text","text":"Tool loaded."}
	]`)
	toolResult := json.RawMessage(`{"matches":["Bash","Glob","Read"],"query":"select:Bash,Glob,Read","total_deferred_tools":116}`)

	e := makeEntry("user", "u1", "2025-01-15T10:00:00Z", content,
		withToolUseResult(toolResult))

	msg, ok := parser.Classify(e)
	if !ok {
		t.Fatal("expected Classify to succeed")
	}
	sys := msg.(parser.SystemMsg)
	if sys.Output != "Loaded: Bash, Glob, Read" {
		t.Errorf("Output = %q, want %q", sys.Output, "Loaded: Bash, Glob, Read")
	}
}

func TestClassify_ToolSearchWithoutMatches_FallsThrough(t *testing.T) {
	// If toolUseResult doesn't have matches, it should fall through to UserMsg.
	content := json.RawMessage(`"Tool loaded."`)

	e := makeEntry("user", "u1", "2025-01-15T10:00:00Z", content)

	msg, ok := parser.Classify(e)
	if !ok {
		t.Fatal("expected Classify to succeed")
	}
	_, isUser := msg.(parser.UserMsg)
	if !isUser {
		t.Fatalf("expected UserMsg (fallthrough), got %T", msg)
	}
}

// --- Attachment / MemoryLoadMsg classification tests ---

func withAttachment(attachType, displayPath string) func(*parser.Entry) {
	return func(e *parser.Entry) {
		e.Attachment.Type = attachType
		e.Attachment.DisplayPath = displayPath
	}
}

func TestClassify_AttachmentNestedMemoryProducesMemoryLoadMsg(t *testing.T) {
	e := makeEntry("attachment", "att1", "2026-04-18T09:09:00.000Z",
		json.RawMessage(`null`),
		withAttachment("nested_memory", "claude-code/CLAUDE.md"),
	)

	msg, ok := parser.Classify(e)
	if !ok {
		t.Fatal("expected nested_memory attachment to be classified")
	}
	ml, is := msg.(parser.MemoryLoadMsg)
	if !is {
		t.Fatalf("got %T, want MemoryLoadMsg", msg)
	}
	if ml.DisplayPath != "claude-code/CLAUDE.md" {
		t.Errorf("DisplayPath = %q, want claude-code/CLAUDE.md", ml.DisplayPath)
	}
	if ml.Timestamp.IsZero() {
		t.Error("Timestamp should not be zero")
	}
}

func TestClassify_AttachmentNestedMemoryEmptyPathDropped(t *testing.T) {
	// Defensive: if displayPath is ever empty (shouldn't happen in practice),
	// we drop rather than render an unlabeled pill.
	e := makeEntry("attachment", "att1", "2026-04-18T09:09:00.000Z",
		json.RawMessage(`null`),
		withAttachment("nested_memory", ""),
	)
	_, ok := parser.Classify(e)
	if ok {
		t.Error("nested_memory with empty displayPath should be dropped")
	}
}

func TestClassify_AttachmentOtherSubtypesDropped(t *testing.T) {
	// All attachment subtypes except nested_memory are infra and drop silently
	// (list observed in 2.1.114).
	subtypes := []string{
		"async_hook_response",
		"hook_success",
		"hook_additional_context",
		"command_permissions",
		"deferred_tools_delta",
		"mcp_instructions_delta",
		"output_style",
		"skill_listing",
		"something_new_we_havent_seen",
	}
	for _, st := range subtypes {
		t.Run(st, func(t *testing.T) {
			e := makeEntry("attachment", "att1", "2026-04-18T09:09:00.000Z",
				json.RawMessage(`null`),
				withAttachment(st, ""),
			)
			_, ok := parser.Classify(e)
			if ok {
				t.Errorf("attachment.type=%q should be dropped", st)
			}
		})
	}
}

func TestClassify_BashInputIsShellMsg(t *testing.T) {
	content := json.RawMessage(`"<bash-input>git push</bash-input>"`)
	e := makeEntry("user", "bi1", "2025-01-15T10:00:00Z", content)

	msg, ok := parser.Classify(e)
	if !ok {
		t.Fatal("expected Classify to succeed for bash input")
	}
	sh, isShell := msg.(parser.ShellMsg)
	if !isShell {
		t.Fatalf("expected ShellMsg, got %T", msg)
	}
	if sh.Command != "git push" {
		t.Errorf("Command = %q, want %q (bash-input tags should be stripped)", sh.Command, "git push")
	}
}

func withQueuedCommand(mode, prompt string) func(*parser.Entry) {
	return func(e *parser.Entry) {
		e.Attachment.Type = "queued_command"
		e.Attachment.CommandMode = mode
		e.Attachment.Prompt = prompt
	}
}

func TestClassify_QueuedPromptSurfaced(t *testing.T) {
	e := makeEntry("attachment", "att1", "2026-10-07T16:07:34.000Z",
		json.RawMessage(`null`), withQueuedCommand("prompt", "also check the subscription"))
	msg, ok := parser.Classify(e)
	if !ok {
		t.Fatal("queued prompt should be classified")
	}
	q, is := msg.(parser.QueuedPromptMsg)
	if !is {
		t.Fatalf("got %T, want QueuedPromptMsg", msg)
	}
	if q.Text != "also check the subscription" || q.Timestamp.IsZero() {
		t.Errorf("QueuedPromptMsg = %+v", q)
	}
}

func TestClassify_QueuedNonPromptDropped(t *testing.T) {
	for _, tc := range []struct{ mode, prompt string }{
		{"task-notification", "<task-notification>done</task-notification>"},
		{"prompt", "   "},
	} {
		e := makeEntry("attachment", "att1", "2026-10-07T16:07:34.000Z",
			json.RawMessage(`null`), withQueuedCommand(tc.mode, tc.prompt))
		if _, ok := parser.Classify(e); ok {
			t.Errorf("queued_command mode=%q prompt=%q should be dropped", tc.mode, tc.prompt)
		}
	}
}

func TestClassify_QueuedPeerHandbackIsTeammateMessage(t *testing.T) {
	line := `{"type":"attachment","uuid":"att1","timestamp":"2026-10-14T02:41:48.728Z",` +
		`"attachment":{"type":"queued_command","commandMode":"prompt","isMeta":true,` +
		`"prompt":"<agent-message from=\"a1\">\n[Subagent hand-back] The report follows:\n  done\n</agent-message>",` +
		`"origin":{"kind":"peer","from":"a1","name":"general-purpose","handback":true,` +
		`"body":"[Subagent hand-back] The report follows:\n  done"}}}`
	e, ok := parser.ParseEntry([]byte(line))
	if !ok {
		t.Fatal("ParseEntry failed")
	}
	msg, ok := parser.Classify(e)
	if !ok {
		t.Fatal("queued peer hand-back should be classified")
	}
	tm, is := msg.(parser.TeammateMsg)
	if !is {
		t.Fatalf("got %T, want TeammateMsg", msg)
	}
	if tm.TeammateID != "general-purpose" || tm.Text != "done" {
		t.Errorf("TeammateMsg = %+v, want text 'done' from 'general-purpose'", tm)
	}
}

func TestClassify_QueuedPeerWithoutBodyStripsWrapper(t *testing.T) {
	e := makeEntry("attachment", "att1", "2026-10-14T02:41:48.728Z", json.RawMessage(`null`),
		withQueuedCommand("prompt", "<agent-message from=\"a1\">\nsay banana\n</agent-message>"))
	e.Attachment.Origin.Kind = "peer"
	e.Attachment.Origin.From = "a1"
	msg, _ := parser.Classify(e)
	if tm, ok := msg.(parser.TeammateMsg); !ok || tm.Text != "say banana" || tm.TeammateID != "a1" {
		t.Errorf("got %#v", msg)
	}
}

func withPeer(from, name, body string, handback bool) func(*parser.Entry) {
	return func(e *parser.Entry) {
		e.IsMeta = true
		e.Origin.Kind = "peer"
		e.Origin.From = from
		e.Origin.Name = name
		e.Origin.Body = body
		e.Origin.Handback = handback
	}
}

func TestClassify_PeerHandbackIsTeammateMessage(t *testing.T) {
	body := "[Subagent hand-back] The text below is the final report of a subagent. The report follows:\n" +
		"  ## Findings\n  \n  - one\n    - nested"
	e := makeEntry("user", "u1", "2026-10-07T16:00:00.000Z",
		json.RawMessage(`"Another Claude session sent a message:\n<agent-message from=\"a1\">..."`),
		withPeer("a1", "Explore", body, true))
	msg, ok := parser.Classify(e)
	if !ok {
		t.Fatal("peer hand-back should be classified")
	}
	tm, is := msg.(parser.TeammateMsg)
	if !is {
		t.Fatalf("got %T, want TeammateMsg", msg)
	}
	if tm.TeammateID != "Explore" {
		t.Errorf("TeammateID = %q, want Explore", tm.TeammateID)
	}
	if want := "## Findings\n\n- one\n  - nested"; tm.Text != want {
		t.Errorf("Text = %q, want %q (preamble and indent stripped)", tm.Text, want)
	}
}

func TestClassify_PeerMessageWithoutBodyUsesContent(t *testing.T) {
	e := makeEntry("user", "u1", "2026-10-07T16:00:00.000Z",
		json.RawMessage(`[{"type":"text","text":"Another Claude session sent a message:\nsay banana\n\n"}]`),
		withPeer("unknown", "", "", false))
	msg, ok := parser.Classify(e)
	if !ok {
		t.Fatal("peer message should be classified")
	}
	tm := msg.(parser.TeammateMsg)
	if tm.Text != "say banana" || tm.TeammateID != "agent" {
		t.Errorf("TeammateMsg = %+v, want text 'say banana' from 'agent'", tm)
	}
}

func TestClassify_PeerMessageUsesFromWhenNoName(t *testing.T) {
	e := makeEntry("user", "u1", "2026-10-07T16:00:00.000Z", json.RawMessage(`null`),
		withPeer("audit-1", "", "PR 1 — 0 findings", false))
	msg, _ := parser.Classify(e)
	if tm, ok := msg.(parser.TeammateMsg); !ok || tm.TeammateID != "audit-1" || tm.Text != "PR 1 — 0 findings" {
		t.Errorf("got %#v", msg)
	}
}

func TestClassify_PeerMessageCarriesSenderAgentID(t *testing.T) {
	e := makeEntry("user", "u1", "2026-12-18T06:32:10.782Z", json.RawMessage(`null`),
		withPeer("beta", "beta", "Lint found 0 issues.", false))
	e.Origin.SenderTaskID = "abeta-f2dc25797d323831"
	msg, _ := parser.Classify(e)
	tm, ok := msg.(parser.TeammateMsg)
	if !ok || tm.AgentID != "abeta-f2dc25797d323831" {
		t.Errorf("got %#v, want a TeammateMsg with the sender's agent ID", msg)
	}
}

func TestClassify_CompactBoundaryMarksTheCompaction(t *testing.T) {
	e := parser.Entry{
		Type:      "system",
		Subtype:   "compact_boundary",
		UUID:      "cb1",
		Timestamp: "2025-01-15T10:00:00Z",
	}
	msg, ok := parser.Classify(e)
	if !ok {
		t.Fatal("compact_boundary should classify")
	}
	cb, isCB := msg.(parser.CompactBoundaryMsg)
	if !isCB {
		t.Fatalf("expected CompactBoundaryMsg, got %T", msg)
	}
	if want := time.Date(2025, 1, 15, 10, 0, 0, 0, time.UTC); !cb.Timestamp.Equal(want) {
		t.Errorf("Timestamp = %v, want %v", cb.Timestamp, want)
	}
}
