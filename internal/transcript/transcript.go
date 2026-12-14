// Package transcript defines argus's tool-agnostic display model for a coding
// session's conversation: a flat list of entries shipped over RPC and rendered
// by clients.
package transcript

import "encoding/json"

// Usage is a turn's token count. Input and cache come from the turn's last API
// call, so Context() is the context size at the end of the turn. Output is
// summed across every call in the turn.
type Usage struct {
	Input         int `json:"input,omitempty"`
	Output        int `json:"output,omitempty"`
	CacheRead     int `json:"cacheRead,omitempty"`
	CacheCreation int `json:"cacheCreation,omitempty"`
}

func (u Usage) Context() int { return u.Input + u.CacheRead + u.CacheCreation }

func (u Usage) Total() int { return u.Input + u.Output + u.CacheRead + u.CacheCreation }

type EntryKind string

const (
	EntryUser     EntryKind = "user"
	EntryThinking EntryKind = "thinking"
	EntryText     EntryKind = "text"
	EntryTool     EntryKind = "tool"
	EntrySubagent EntryKind = "subagent" // a subagent op (spawn/wait/close), or a teammate message
	EntrySkill    EntryKind = "skill"    // a skill file loaded into context
	EntryTurnEnd  EntryKind = "turn_end" // footer of a finished turn
	EntrySystem   EntryKind = "system"   // runtime event / meta row
	EntryCompact  EntryKind = "compact"  // context-compression boundary
	EntryShell    EntryKind = "shell"    // user ran `!cmd` directly in the CLI
)

// Subagent is one referenced agent. A teammate is also modeled here with
// IsTeammate set; its message body (if any) is on the entry's Text.
type Subagent struct {
	ID         string  `json:"id"`
	Name       string  `json:"name,omitempty"`   // codex per-spawn nickname (e.g. "Volta"); teammate id when IsTeammate
	Type       string  `json:"type,omitempty"`   // agent subtype (e.g. Explore, Plan)
	Desc       string  `json:"desc,omitempty"`   // task/spawn message
	Status     string  `json:"status,omitempty"` // running/closed
	Color      string  `json:"color,omitempty"`  // team color; teammate only
	IsTeammate bool    `json:"isTeammate,omitempty"`
	Idle       bool    `json:"idle,omitempty"`    // teammate went idle / finished (IsTeammate only)
	Summary    string  `json:"summary,omitempty"` // the sender's one-line summary of its message (IsTeammate only)
	HasTrace   bool    `json:"hasTrace,omitempty"`
	Trace      []Entry `json:"trace,omitempty"` // inline execution trace (history only)
}

// WorkflowRef identifies one Workflow run and its status.
type WorkflowRef struct {
	RunID      string `json:"runId,omitempty"`
	ToolID     string `json:"toolId,omitempty"` // the Workflow tool_use id (tool detail fetch)
	Name       string `json:"name,omitempty"`
	Status     string `json:"status"` // running|completed|failed|stopped|raw
	Remote     bool   `json:"remote,omitempty"`
	LaunchedAt string `json:"launchedAt,omitempty"` // RFC 3339
}

// FindWorkflowRef returns the ref of runID in refs.
func FindWorkflowRef(refs []WorkflowRef, runID string) (WorkflowRef, bool) {
	for _, r := range refs {
		if r.RunID == runID {
			return r, true
		}
	}
	return WorkflowRef{}, false
}

type WorkflowAgent struct {
	ID       string `json:"id"`
	Label    string `json:"label,omitempty"`
	State    string `json:"state"`
	HasTrace bool   `json:"hasTrace,omitempty"`
}

type WorkflowPhase struct {
	Title  string          `json:"title,omitempty"`
	Agents []WorkflowAgent `json:"agents"`
}

// WorkflowView is a Workflow run with its phases and agents.
type WorkflowView struct {
	WorkflowRef
	Phases []WorkflowPhase `json:"phases"`
}

// GitOp is a git or GitHub operation a tool call performed: a pull request
// created, edited or found already open, or a branch pushed.
type GitOp struct {
	Kind   string `json:"kind"` // "pr" or "push"
	Number int    `json:"number,omitempty"`
	URL    string `json:"url,omitempty"`
	Action string `json:"action,omitempty"` // pr: "created", "edited" or "existing"
	Branch string `json:"branch,omitempty"` // push
}

// Entry is one visible unit of the conversation timeline. Fields are used per
// Kind.
type Entry struct {
	ID        string    `json:"id"` // stable across re-folds, for cursor preservation
	Kind      EntryKind `json:"kind"`
	Timestamp string    `json:"timestamp,omitempty"`

	// user, thinking, text, skill, teammate message; shell: the command run.
	Text      string `json:"text,omitempty"`
	Signature bool   `json:"signature,omitempty"` // thinking carried a signature

	// tool, skill, subagent.
	ToolName      string     `json:"toolName,omitempty"`
	ToolID        string     `json:"toolId,omitempty"` // tool_use id (subagent linking, detail fetch)
	ToolInput     string     `json:"toolInput,omitempty"`
	InputPreview  string     `json:"inputPreview,omitempty"`
	Result        string     `json:"result,omitempty"`
	ResultIsError bool       `json:"resultIsError,omitempty"`
	GitOp         *GitOp     `json:"gitOp,omitempty"` // tool: a git or GitHub operation the call performed
	Subagents     []Subagent `json:"subagents,omitempty"`

	// The last entry of a run of thinking and tool calls: the run's summary.
	// Set by MarkGroups, not by the folders.
	Group *Group `json:"group,omitempty"`

	// tool: set when the call is a Workflow run. The kind stays "tool" so
	// older clients still render the row.
	Workflow *WorkflowRef `json:"workflow,omitempty"`

	// tool, skill, subagent: set on the wire when there is no input or result to
	// fetch. Absent from older nodes. Meaningful only on a decoded entry;
	// MarshalJSON computes it otherwise.
	NoBody  bool `json:"noBody,omitempty"`
	decoded bool // read from JSON, so already stripped: NoBody is final

	// turn_end.
	ModelName   string `json:"modelName,omitempty"`
	ModelColor  string `json:"modelColor,omitempty"` // hex like "#d3869b"; "" = uncolored
	Usage       Usage  `json:"usage,omitzero"`
	StopReason  string `json:"stopReason,omitempty"`
	DurationMs  int64  `json:"durationMs,omitempty"` // thinking too: time spent thinking, when the agent records it
	Thinking    int    `json:"thinking,omitempty"`   // thinking entries in the turn
	ToolCount   int    `json:"toolCount,omitempty"`  // tool/skill/subagent-op entries in the turn
	Interrupted bool   `json:"interrupted,omitempty"`

	// turn_end: context-window evolution across the turn.
	HasContext         bool    `json:"hasContext,omitempty"`
	ContextPct         float64 `json:"contextPct,omitempty"`         // last cycle, 0..100
	ContextFirstPct    float64 `json:"contextFirstPct,omitempty"`    // first cycle, 0..100
	ContextDeltaTokens int     `json:"contextDeltaTokens,omitempty"` // growth, >= 0

	// system / compact / shell.
	Summary string `json:"summary,omitempty"` // compact: the compression title
	Label   string `json:"label,omitempty"`   // system: preview after the timestamp (e.g. "Recap")
	Detail  string `json:"detail,omitempty"`  // system/shell: detail text (shell: raw result scaffolding)
	IsError bool   `json:"isError,omitempty"` // system: error flag; shell: nonzero exit code

	// user: the prompt's <argus-message> blocks, parsed; Text keeps the raw prompt.
	ArgusMessages []ArgusMessage `json:"argusMessages,omitempty"`
}

// MarshalJSON drops ToolInput/Result from the wire form; clients fetch them on
// demand, and NoBody tells them when there is nothing to fetch.
func (e Entry) MarshalJSON() ([]byte, error) {
	type alias Entry // avoid recursing into MarshalJSON
	a := alias(e)
	if !e.decoded {
		a.NoBody = e.IsToolCall() && (e.ToolInput == "" || e.ToolInput == "{}") && e.Result == ""
	}
	a.ToolInput = "" // ,omitempty drops the now-empty fields
	a.Result = ""
	return json.Marshal(a)
}

// UnmarshalJSON notes that the entry came off the wire, so marshaling it again
// keeps the NoBody it arrived with.
func (e *Entry) UnmarshalJSON(b []byte) error {
	type alias Entry // avoid recursing into UnmarshalJSON
	if err := json.Unmarshal(b, (*alias)(e)); err != nil {
		return err
	}
	e.decoded = true
	return nil
}

type QueuedPrompt struct {
	Text string `json:"text"`
}

// IsTeammate reports whether this entry is a teammate message rather than a spawn.
func (e Entry) IsTeammate() bool {
	return e.Kind == EntrySubagent && len(e.Subagents) == 1 && e.Subagents[0].IsTeammate
}

// IsToolCall reports whether the entry is a call the agent made. Teammate
// messages are peer chatter, not calls.
func (e Entry) IsToolCall() bool {
	switch e.Kind {
	case EntryTool, EntrySkill:
		return true
	case EntrySubagent:
		return !e.IsTeammate()
	}
	return false
}

// IsWorkflow reports whether the entry is a Workflow tool call.
func (e Entry) IsWorkflow() bool {
	return e.Kind == EntryTool && e.Workflow != nil
}

// FindToolDetail returns the input and result of the tool call with toolID.
func FindToolDetail(entries []Entry, toolID string) (ToolDetail, bool) {
	for _, e := range entries {
		if e.IsToolCall() && e.ToolID == toolID {
			return ToolDetail{ToolInput: e.ToolInput, Result: e.Result, ResultIsError: e.ResultIsError}, true
		}
	}
	return ToolDetail{}, false
}

// Turn tracks the footer of the assistant turn being folded. A turn that adds
// no entries gets no footer.
type Turn struct {
	Footer     *Entry // nil when no turn is open
	hasEntries bool
}

// Open starts a new turn with footer f.
func (t *Turn) Open(f Entry) {
	t.Footer, t.hasEntries = &f, false
}

// Count records e as an entry of the open turn.
func (t *Turn) Count(e Entry) {
	switch {
	case e.Kind == EntryThinking:
		t.Footer.Thinking++
	case e.IsToolCall():
		t.Footer.ToolCount++
	}
	t.hasEntries = true
}

// Close ends the turn and returns its footer, if the turn added entries.
func (t *Turn) Close() (Entry, bool) {
	f, ok := t.Footer, t.hasEntries
	t.Footer, t.hasEntries = nil, false
	if f == nil || !ok {
		return Entry{}, false
	}
	return *f, true
}

type TranscriptView struct {
	Entries []Entry `json:"entries"`
}

// ToolDetail is one tool entry's heavy body (input + result), fetched on demand.
type ToolDetail struct {
	ToolInput     string
	Result        string
	ResultIsError bool
}
