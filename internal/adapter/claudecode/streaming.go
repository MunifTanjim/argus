package claudecode

import (
	"os"

	"github.com/MunifTanjim/argus/internal/adapter"
	"github.com/MunifTanjim/argus/internal/adapter/claudecode/parser"
	"github.com/MunifTanjim/argus/internal/transcript"
)

// StreamingTranscript incrementally folds a growing transcript file. A byte
// cursor plus accumulated msgs and links let each Refresh parse only newly
// appended lines and re-fold in memory. Output matches ReadStreamingView of the
// same content. Not safe for concurrent use.
type StreamingTranscript struct {
	path       string
	rootPath   string // session root, for resolving sibling subagent files (flat dir)
	isSubagent bool
	offset     int64
	msgs       []parser.ClassifiedMsg
	links      map[string]string // agentID -> toolUseID (cumulative)
	metaCache  map[string]string // agentID -> toolUseID, from meta.json sidecars
	teamColors map[string]string // agentID -> team color, from meta.json sidecars
	queue      promptQueue
	workflows  *parser.WorkflowScanner
	depth      int // subagent spawn depth once read; 0 = not yet known
}

var _ adapter.QueueSource = (*StreamingTranscript)(nil)

// NewStreamingTranscript returns a folder positioned at the file start. rootPath
// resolves subagent files (pass path itself for a session root). isSubagent
// clears the sidechain flag while reading a subagent file. Nested children are
// linked, suppressed past MaxSubagentDepth.
func NewStreamingTranscript(path, rootPath string, isSubagent bool) *StreamingTranscript {
	return &StreamingTranscript{path: path, rootPath: rootPath, isSubagent: isSubagent, links: map[string]string{}, metaCache: map[string]string{}, teamColors: map[string]string{},
		workflows: parser.NewWorkflowScanner(path)}
}

// Refresh reads newly appended lines, updates state, and returns the full folded
// entry list (subagent traces de-inlined). If the file shrank below the cursor
// (truncation/rotation) it rebuilds from the start.
func (s *StreamingTranscript) Refresh() ([]Entry, error) {
	if fi, err := os.Stat(s.path); err == nil && fi.Size() < s.offset {
		s.offset = 0
		s.msgs = nil
		s.links = map[string]string{}
		s.metaCache = map[string]string{}
		s.teamColors = map[string]string{}
		s.queue.clear()
	}

	newMsgs, newLinks, ops, newOffset, err := parser.ReadSessionIncrementalWithQueue(s.path, s.offset, s.isSubagent)
	if err != nil {
		return nil, err
	}
	if !s.isSubagent {
		for _, op := range ops {
			s.queue.apply(op)
		}
	}
	// Compact boundaries draw nothing: dropped as they arrive, so BuildChunks
	// does not copy the whole session on every rebuild.
	s.msgs = append(s.msgs, parser.WithoutCompactBoundaries(newMsgs)...)
	for agentID, toolUseID := range newLinks {
		s.links[agentID] = toolUseID
	}
	s.offset = newOffset
	// Scanned after the session read so every folded Workflow call has been seen.
	if err := s.workflows.Scan(); err != nil {
		return nil, err
	}

	pchunks := parser.BuildChunks(s.msgs)
	agentRefs := parser.AgentRefsFromLinks(s.rootPath, s.links)
	if s.isSubagent && s.depth == 0 {
		s.depth = parser.SubagentDepth(s.path)
	}
	if s.isSubagent && s.depth >= parser.MaxSubagentDepth {
		agentRefs = nil
	} else {
		// meta.json sidecars link still-running subagents (no tool_result yet).
		addMetaRefs(agentRefs, s.rootPath, s.metaCache)
	}
	f := &folder{agentRefs: agentRefs, workflows: s.workflows.Launch, rootPath: s.rootPath, teamColors: s.teamColors}
	return f.fold(pchunks), nil
}

func (s *StreamingTranscript) Queue() []transcript.QueuedPrompt { return s.queue.prompts() }

// ClearQueue forgets the queue until new records arrive: Claude has drained it.
func (s *StreamingTranscript) ClearQueue() { s.queue.clear() }
