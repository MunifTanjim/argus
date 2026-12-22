package claudecode

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/MunifTanjim/argus/internal/adapter"
	"github.com/MunifTanjim/argus/internal/api"
)

const (
	// mcpToolPrefix starts the name Claude gives every argus mod MCP tool.
	mcpToolPrefix = "mcp__plugin_argus_server__"
	// Outlasts a permission prompt left open for a while; entries are single-use.
	toolUseTTL      = 24 * time.Hour
	toolUseSweepGap = time.Minute
	toolUseMeta     = "claudecode/toolUseId"
)

type toolUseEntry struct {
	value string
	at    time.Time
}

// toolUseMap is a string map whose entries expire after toolUseTTL and are
// read once. The MCP lookup maps a tool use id to its session; promptUses maps
// a prompt call to its tool use id.
type toolUseMap struct {
	mu      sync.Mutex
	entries map[string]toolUseEntry
	sweptAt time.Time
}

func (m *toolUseMap) put(key, value string, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.entries == nil {
		m.entries = map[string]toolUseEntry{}
	}
	if now.Sub(m.sweptAt) > toolUseSweepGap {
		m.sweptAt = now
		for k, e := range m.entries {
			if now.Sub(e.at) > toolUseTTL {
				delete(m.entries, k)
			}
		}
	}
	m.entries[key] = toolUseEntry{value: value, at: now}
}

func (m *toolUseMap) take(key string, now time.Time) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[key]
	if !ok {
		return "", false
	}
	delete(m.entries, key)
	if now.Sub(e.at) > toolUseTTL {
		return "", false
	}
	return e.value, true
}

// drop removes key only while it still holds value, so a newer entry stays.
func (m *toolUseMap) drop(key, value string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e, ok := m.entries[key]; ok && e.value == value {
		delete(m.entries, key)
	}
}

func (m *toolUseMap) record(p hookPayload) {
	if p.SessionID == "" || p.ToolUseID == "" || !strings.HasPrefix(p.ToolName, mcpToolPrefix) {
		return
	}
	m.put(p.ToolUseID, p.SessionID, time.Now())
}

// MCPSessionID answers from the tool use id Claude puts in _meta, which the
// call's PreToolUse hook announced. Each id resolves once.
func (a ccAdapter) MCPSessionID(meta map[string]json.RawMessage) (string, error) {
	toolUseID, err := adapter.MetaSessionID(meta, toolUseMeta)
	if err != nil {
		return "", err
	}
	id, ok := a.toolUses.take(toolUseID, time.Now())
	if !ok {
		return "", fmt.Errorf("%w: no PreToolUse hook announced tool use %s", api.ErrNoCaller, toolUseID)
	}
	return id, nil
}
