package parser

import "encoding/json"

// Entry represents a raw JSONL line from a Claude Code session file.
// Fields map directly to the on-disk format at ~/.claude/projects/{project}/{session}.jsonl.
type Entry struct {
	Type      string `json:"type"`
	Subtype   string `json:"subtype"` // system entries only (e.g. "away_summary")
	UUID      string `json:"uuid"`
	Timestamp string `json:"timestamp"`
	// ThinkingDurationMs is how long the model thought, on an assistant line
	// with a thinking block.
	ThinkingDurationMs int64 `json:"thinkingDurationMs"`
	IsSidechain        bool  `json:"isSidechain"`
	IsMeta             bool  `json:"isMeta"`
	// Content is the top-level payload on system entries (the recap text on
	// away_summary) and queue-operation entries (the queued text); distinct from
	// Message.Content on user/assistant entries.
	Content json.RawMessage `json:"content"`
	// Operation is a queue-operation entry's change to Claude's prompt queue.
	Operation string `json:"operation"`
	Message   struct {
		ID         string          `json:"id"` // API message id; repeated on each line of a split message
		Role       string          `json:"role"`
		Content    json.RawMessage `json:"content"`
		Model      string          `json:"model"`
		StopReason *string         `json:"stop_reason"`
		Usage      struct {
			InputTokens              int `json:"input_tokens"`
			OutputTokens             int `json:"output_tokens"`
			CacheReadInputTokens     int `json:"cache_read_input_tokens"`
			CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	} `json:"message"`

	Origin Origin `json:"origin"`

	// SessionID is the snake_case session_id, one candidate key for the on-disk
	// tasks/ and teams/ dirs. It is usually the root session that owns those dirs,
	// but it is not guaranteed: it can equal the transcript filename, differ from
	// it (resume into a new file), or change mid-file across a resume or fork. So
	// callers treat it as one candidate among several, not the sole key (see
	// SessionDirKeys). Distinct from the camelCase sessionId, which equals the
	// current transcript filename.
	SessionID string `json:"session_id"`

	// Session-level metadata. Present on most entry types.
	Cwd            string `json:"cwd"`
	GitBranch      string `json:"gitBranch"`
	PermissionMode string `json:"permissionMode"` // "default", "acceptEdits", "bypassPermissions", "plan"

	// ToolUseResult is a tool's structured output: a JSON object for regular
	// tools, but a JSON array for MCP tools — RawMessage tolerates both. Use
	// ToolUseResultMap() for object access.
	ToolUseResult   json.RawMessage `json:"toolUseResult"`
	SourceToolUseID string          `json:"sourceToolUseID"`

	// Summary entries use leafUuid (not uuid) and carry the compression title
	// in Summary (not message.content).
	LeafUUID string `json:"leafUuid"`
	Summary  string `json:"summary"`

	// Attachment payload (Claude Code 2.1+ UI side-events); Classify picks the
	// subtypes that surface. Memory body omitted by design — we show the path,
	// not contents.
	Attachment struct {
		Type        string `json:"type"`
		DisplayPath string `json:"displayPath"`
		Prompt      string `json:"prompt"`      // queued_command: the queued text
		CommandMode string `json:"commandMode"` // queued_command: "prompt" for user input and peer messages
		Origin      Origin `json:"origin"`
	} `json:"attachment"`
}

// Origin marks who a user-role line or queued command came from. Kind "peer"
// is another agent (a subagent's hand-back report, or a session messaging this
// one); Body is the message text when present.
type Origin struct {
	Kind     string `json:"kind"`
	From     string `json:"from"`
	Name     string `json:"name"`
	Body     string `json:"body"`
	Handback bool   `json:"handback"`
	// SenderTaskID is the sending agent's ID (an in-process teammate's or a
	// subagent's): its subagent files are named after it.
	SenderTaskID string `json:"senderTaskId"`
}

// ToolUseResultMap attempts to parse ToolUseResult as a JSON object.
// Returns nil if ToolUseResult is absent, empty, or a non-object type (e.g.
// the JSON array that MCP tools produce).
func (e Entry) ToolUseResultMap() map[string]json.RawMessage {
	if len(e.ToolUseResult) == 0 || e.ToolUseResult[0] != '{' {
		return nil
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(e.ToolUseResult, &m) != nil {
		return nil
	}
	return m
}

// ParseEntry parses a single JSONL line into an Entry.
// Returns false if the JSON is invalid or the entry has no UUID.
func ParseEntry(line []byte) (Entry, bool) {
	var e Entry
	if err := json.Unmarshal(line, &e); err != nil || !e.hasID() {
		return Entry{}, false
	}
	return e, true
}

// Summary entries use leafUuid instead of uuid.
func (e Entry) hasID() bool { return e.UUID != "" || e.LeafUUID != "" }
