package parser

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// MaxSubagentDepth caps how deep subagent drilling is offered: a child is
// drillable only when its depth is <= this value.
const MaxSubagentDepth = 5

// agentMeta is the agent-<id>.meta.json sidecar written at subagent spawn.
type agentMeta struct {
	SpawnDepth int    `json:"spawnDepth"`
	ToolUseID  string `json:"toolUseId"` // parent Task tool_use id
	Color      string `json:"color"`     // team color name; teammates only
}

// metaPath is the meta.json sidecar beside a subagent's .jsonl file.
func metaPath(subPath string) string {
	return strings.TrimSuffix(subPath, ".jsonl") + ".meta.json"
}

// readAgentMeta parses a subagent's agent-<id>.meta.json, returning the zero
// value when the file is missing/unreadable. ok is false when it cannot be read.
func readAgentMeta(path string) (m agentMeta, ok bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return m, false
	}
	json.Unmarshal(b, &m) // zero value on malformed JSON is fine
	return m, true
}

// SpawnDepth reads spawnDepth from a subagent's agent-<id>.meta.json. Returns 0
// when the meta file is missing/unreadable, treating it as shallow so drilling stays visible.
func SpawnDepth(rootPath, agentID string) int {
	p, ok := SubagentFilePath(rootPath, agentID)
	if !ok {
		p = filepath.Join(subagentsDir(rootPath), "agent-"+agentID+".jsonl")
	}
	return SubagentDepth(p)
}

// SubagentDepth is SpawnDepth for a known subagent file: its meta.json sits
// beside it, so no directory search is needed.
func SubagentDepth(subPath string) int {
	m, _ := readAgentMeta(metaPath(subPath))
	return m.SpawnDepth
}

// TeamColor is the team color in agentID's meta.json under rootPath: "" when
// the agent is not a teammate. found is false when the meta.json is not on disk
// yet, so a caller must not remember that answer.
func TeamColor(rootPath, agentID string) (color string, found bool) {
	p, ok := SubagentFilePath(rootPath, agentID)
	if !ok {
		return "", false
	}
	m, ok := readAgentMeta(metaPath(p))
	return m.Color, ok
}
