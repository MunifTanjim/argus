package parser

import (
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// DisplayItemType discriminates the display item categories.
type DisplayItemType int

const (
	ItemThinking DisplayItemType = iota
	ItemOutput
	ItemToolCall
	ItemSubagent        // Task tool spawned subagent
	ItemTeammateMessage // message from a teammate agent
	ItemMemoryLoad      // nested memory file loaded into context ("Loaded X")
	ItemQueuedPrompt    // message the user sent while the agent was busy
)

// DisplayItem is a structured element within an AI chunk's detail view.
type DisplayItem struct {
	Type        DisplayItemType
	Text        string
	ToolName    string
	ToolID      string
	ToolInput   json.RawMessage
	ToolSummary string // "main.go" for Read, "go test" for Bash
	ToolResult  string
	ToolError   bool
	GitOp       *GitOp    // the git operation the call performed, when Claude Code recorded one
	DurationMs  int64     // tool_use -> tool_result timestamp delta; thinking: time spent thinking
	Timestamp   time.Time // when the item was written (ItemQueuedPrompt only)

	// SessionID is the snake_case session_id of the line this item came from,
	// used to key the on-disk tasks/ and teams/ dirs (see Entry.SessionID).
	SessionID string

	// Tool categorization
	ToolCategory ToolCategory // broad functional group (Read, Edit, Bash, etc.)

	// Subagent fields (ItemSubagent only)
	SubagentType   string // "Explore", "Plan", "general-purpose", etc.
	SubagentDesc   string // Task description
	TeamMemberName string // team member name from Task input (e.g. "file-counter")

	// Teammate fields (ItemTeammateMessage only)
	TeammateID      string
	TeammateColor   string // team color name (e.g. "blue", "green")
	TeammateIdle    bool   // idle_notification: the teammate went idle / finished
	TeammateSummary string // the sender's one-line summary
	TeammateAgentID string // the sender's agent ID (peer messages)
}

// ChunkType discriminates the chunk categories.
type ChunkType int

const (
	UserChunk ChunkType = iota
	AIChunk
	SystemChunk
	CompactChunk // context compression boundary
	ShellChunk   // user ran `!cmd` directly in the CLI
)

// InferenceCycle is one LLM call plus its dispatched tool calls. A derived
// view over Chunk.Items: [StartItem, EndItem). The next non-meta assistant
// entry starts the next cycle.
type InferenceCycle struct {
	Index       int    // 0-based, per chunk
	StartItem   int    // inclusive index into Chunk.Items
	EndItem     int    // exclusive
	Model       string // model that produced this response
	Usage       Usage  // context-window snapshot for this call
	StopReason  string
	HasThinking bool
	ToolCount   int   // ItemToolCall + ItemSubagent in range
	DurationMs  int64 // wall time from this assistant entry to the next, or to chunk end
}

// Chunk is one visible unit in the conversation timeline.
type Chunk struct {
	Type      ChunkType
	Timestamp time.Time

	// SessionID is the snake_case session_id of the source line(s); for AI chunks
	// it is the last non-meta message's. Backs the tasks/teams dir fallback so
	// a user-only transcript (e.g. right after a resume) still yields the key.
	SessionID string

	// User chunk fields.
	UserText       string
	ExpandedPrompt string // expanded skill/command prompt (from isMeta=true entry after /command)

	// AI chunk fields.
	Model         string
	Text          string
	ThinkingCount int
	ToolCalls     []ToolCall
	Items         []DisplayItem    // structured detail, nil until populated
	Cycles        []InferenceCycle // one per non-meta assistant entry; nil for non-AI chunks
	Usage         Usage            // the last API call's usage: the current context
	OutputTokens  int              // output tokens across the turn's API calls
	StopReason    string
	DurationMs    int64 // first to last message timestamp in chunk
	Interrupted   bool  // the turn ended here by a user interrupt (fires no Stop hook)

	// System chunk fields.
	Output      string
	IsError     bool   // bash stderr present or task killed
	SystemLabel string // preview shown after the timestamp (e.g. "Recap"); empty for none

	// Shell chunk: the !cmd command.
	ShellCommand string
}

// BuildChunks folds classified messages into display chunks. Consecutive AI
// messages buffer into one chunk, flushed when a User/System message appears
// or at EOF. Teammate/memory entries fold into the AI buffer. Compact
// boundaries draw nothing and are dropped first, so they never split a pair.
func BuildChunks(msgs []ClassifiedMsg) []Chunk {
	msgs = WithoutCompactBoundaries(msgs)
	var chunks []Chunk
	var aiBuf []AIMsg

	flush := func() {
		if len(aiBuf) == 0 {
			return
		}
		chunks = append(chunks, mergeAIBuffer(aiBuf))
		aiBuf = aiBuf[:0]
	}

	for i := 0; i < len(msgs); i++ {
		switch m := msgs[i].(type) {
		case UserMsg:
			flush()
			c := Chunk{
				Type:      UserChunk,
				Timestamp: m.Timestamp,
				SessionID: m.SessionID,
				UserText:  m.Text,
			}
			// Skill loads fold into the user chunk as a Skill item; other expanded prompts attach.
			if strings.HasPrefix(m.Text, "/") && i+1 < len(msgs) {
				expanded := extractExpandedPrompt(msgs[i+1])
				if name, _, body, ok := skillLoad(m.Text, expanded); ok {
					input, _ := json.Marshal(map[string]string{"skill": name})
					c.Items = append(c.Items, DisplayItem{
						Type:         ItemToolCall,
						ToolName:     "Skill",
						ToolID:       m.UUID,
						ToolInput:    json.RawMessage(input),
						ToolSummary:  name,
						ToolResult:   body,
						ToolCategory: CategorizeToolName("Skill"),
					})
					chunks = append(chunks, c)
					i++
					continue
				}
				if expanded != "" {
					c.ExpandedPrompt = expanded
					i++
				}
			}
			chunks = append(chunks, c)
		case SystemMsg:
			flush()
			chunks = append(chunks, Chunk{
				Type:        SystemChunk,
				Timestamp:   m.Timestamp,
				Output:      m.Output,
				IsError:     m.IsError,
				SystemLabel: m.Label,
			})
		case AIMsg:
			aiBuf = append(aiBuf, m)
		case TeammateMsg:
			// Fold into the AI buffer as a synthetic meta AIMsg so the teammate
			// message stays within the AI turn rather than splitting it.
			aiBuf = append(aiBuf, AIMsg{
				Timestamp: m.Timestamp,
				IsMeta:    true,
				Blocks: []ContentBlock{{
					Type:            "teammate",
					Text:            m.Text,
					TeammateID:      m.TeammateID,
					TeammateColor:   m.Color,
					TeammateIdle:    m.IsIdle,
					TeammateSummary: m.Summary,
					TeammateAgentID: m.AgentID,
				}},
			})
		case MemoryLoadMsg:
			// Same fold pattern as TeammateMsg: memory loads happen mid-turn
			// and belong with the surrounding AI turn, not a standalone chunk.
			aiBuf = append(aiBuf, AIMsg{
				Timestamp: m.Timestamp,
				IsMeta:    true,
				Blocks: []ContentBlock{{
					Type:        "memory_load",
					DisplayPath: m.DisplayPath,
				}},
			})
		case QueuedPromptMsg:
			// Same fold pattern as TeammateMsg: Claude Code delivers a queued
			// prompt inside the running turn, so it does not start a user chunk.
			aiBuf = append(aiBuf, AIMsg{
				Timestamp: m.Timestamp,
				IsMeta:    true,
				Blocks:    []ContentBlock{{Type: "queued_prompt", Text: m.Text}},
			})
		case CompactMsg:
			flush()
			chunks = append(chunks, Chunk{
				Type:      CompactChunk,
				Timestamp: m.Timestamp,
				Output:    m.Text,
			})
		case ShellMsg:
			flush()
			sc := Chunk{
				Type:         ShellChunk,
				Timestamp:    m.Timestamp,
				ShellCommand: m.Command,
			}
			if i+1 < len(msgs) {
				if out, ok := msgs[i+1].(ShellOutputMsg); ok {
					sc.Output = out.Output
					sc.IsError = out.IsError
					i++
				}
			}
			chunks = append(chunks, sc)
		case ShellOutputMsg:
			// Orphan output (no preceding !cmd): surface rather than drop.
			flush()
			chunks = append(chunks, Chunk{
				Type:      ShellChunk,
				Timestamp: m.Timestamp,
				Output:    m.Output,
				IsError:   m.IsError,
			})
		}
	}
	flush()

	return chunks
}

// WithoutCompactBoundaries returns msgs without CompactBoundaryMsg, copying
// only when there is one to drop.
func WithoutCompactBoundaries(msgs []ClassifiedMsg) []ClassifiedMsg {
	if !slices.ContainsFunc(msgs, isCompactBoundary) {
		return msgs
	}
	return slices.DeleteFunc(slices.Clone(msgs), isCompactBoundary)
}

func isCompactBoundary(m ClassifiedMsg) bool {
	_, ok := m.(CompactBoundaryMsg)
	return ok
}
