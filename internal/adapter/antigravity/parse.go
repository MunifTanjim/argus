package antigravity

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/MunifTanjim/argus/internal/transcript"
)

// parseTranscript reads transcript_full.jsonl.
func parseTranscript(path string, finished bool) ([]transcript.Entry, error) {
	lines, err := scanTranscript(path)
	if err != nil {
		return nil, err
	}
	return foldTranscript(lines, finished), nil
}

// foldTranscript is pure in its input, so streaming can re-fold an
// accumulating line slice each Refresh. A PLANNER_RESPONSE's tool calls take
// their results from the next non-role lines, in call order. finished closes
// the final turn (history reads).
func foldTranscript(lines []line, finished bool) []transcript.Entry {
	var out []transcript.Entry
	var turn transcript.Turn
	var pending []int // indexes into out of tool entries awaiting a result, in call order
	toolSeq := 0

	add := func(e transcript.Entry) {
		e.ID = "e" + strconv.Itoa(len(out))
		out = append(out, e)
	}
	addToTurn := func(e transcript.Entry) {
		turn.Count(e)
		add(e)
	}
	closeTurn := func() {
		if f, ok := turn.Close(); ok {
			add(f)
		}
	}

	for _, l := range lines {
		switch l.Type {
		case "USER_INPUT":
			closeTurn()
			pending = nil
			text := stripUserWrappers(l.Content)
			for _, e := range transcript.UserEntries(transcript.Entry{Kind: transcript.EntryUser, Timestamp: l.CreatedAt, Text: text}) {
				add(e)
			}
		case "PLANNER_RESPONSE":
			pending = nil // a new step: earlier tool calls got no result
			if turn.Footer == nil {
				turn.Open(transcript.Entry{Kind: transcript.EntryTurnEnd})
			}
			stampFooter(turn.Footer, l)
			if strings.TrimSpace(l.Thinking) != "" {
				addToTurn(transcript.Entry{Kind: transcript.EntryThinking, Timestamp: l.CreatedAt, Text: l.Thinking})
			}
			if strings.TrimSpace(l.Content) != "" {
				addToTurn(transcript.Entry{Kind: transcript.EntryText, Timestamp: l.CreatedAt, Text: l.Content})
			}
			for _, tc := range l.ToolCalls {
				addToTurn(transcript.Entry{
					Kind:         transcript.EntryTool,
					Timestamp:    l.CreatedAt,
					ToolName:     tc.Name,
					ToolID:       "t" + strconv.Itoa(toolSeq),
					ToolInput:    string(tc.Args),
					InputPreview: toolPreview(tc.Args),
				})
				toolSeq++
				pending = append(pending, len(out)-1)
			}
		case "SYSTEM_MESSAGE":
			// A conversation-flow event, never a tool's own result.
			if e, ok := systemEntry(l); ok {
				add(e)
			}
		case "CHECKPOINT":
			// Context compaction: a boundary, so it closes the turn before it.
			closeTurn()
			pending = nil
			add(transcript.Entry{Kind: transcript.EntryCompact, Timestamp: l.CreatedAt, Summary: checkpointSummary(l.Content)})
		default:
			// A non-role line while calls await results is the next call's
			// result; otherwise it is scaffolding and is skipped.
			if len(pending) > 0 {
				e := &out[pending[0]]
				pending = pending[1:]
				e.Result = l.Content
				// agy-legacy: ERROR_MESSAGE is the agy 1.0.x error type.
				e.ResultIsError = l.Type == "ERROR_MESSAGE" || l.Status == "ERROR"
				switch e.ToolName {
				case "invoke_subagent":
					linkSubagent(e)
				case "swarm":
					linkSwarmMember(e)
				}
			}
		}
	}
	if finished {
		closeTurn()
	}
	return out
}

// stampFooter records a model call on its turn footer. Input and cache come
// from the latest call; output sums across the turn (see transcript.Usage).
func stampFooter(f *transcript.Entry, l line) {
	if l.CreatedAt != "" {
		f.Timestamp = l.CreatedAt
	}
	if name, color := modelNameColor(l.Model); name != "" {
		f.ModelName, f.ModelColor = name, color
	}
	if l.InputTokens > 0 || l.CacheReadTokens > 0 || l.OutputTokens > 0 {
		f.Usage.Input = l.InputTokens
		f.Usage.CacheRead = l.CacheReadTokens
		f.Usage.Output += l.OutputTokens
	}
}

// stripUserWrappers extracts the text from agy's <USER_REQUEST>...</USER_REQUEST>
// wrapper, stripping <ADDITIONAL_METADATA>.
func stripUserWrappers(s string) string {
	if i := strings.Index(s, "<USER_REQUEST>"); i >= 0 {
		rest := s[i+len("<USER_REQUEST>"):]
		if j := strings.Index(rest, "</USER_REQUEST>"); j >= 0 {
			return strings.TrimSpace(rest[:j])
		}
	}
	if i := strings.Index(s, "<ADDITIONAL_METADATA>"); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

// toolPreview returns a short label for a tool call: its toolSummary or
// toolAction, else (agy 1.5 tools mostly carry neither) its main argument.
func toolPreview(args json.RawMessage) string {
	var a struct {
		ToolSummary string `json:"toolSummary"`
		ToolAction  string `json:"toolAction"` // agy-legacy: agy 1.0.x only
		CommandLine string `json:"CommandLine"`
		Path        string `json:"Path"`
		Query       string `json:"query"`
		Role        string `json:"Role"`
		Name        string `json:"Name"`
		Description string `json:"Description"`
		Prompt      string `json:"Prompt"`
		Action      string `json:"Action"`
		Text        string `json:"text"`
	}
	_ = json.Unmarshal(args, &a)
	for _, v := range []string{a.ToolSummary, a.ToolAction, a.CommandLine, a.Path, a.Query, a.Role, a.Name, a.Description, a.Prompt, a.Action, a.Text} {
		if v = strings.TrimSpace(v); v != "" {
			return firstLine(v)
		}
	}
	return ""
}

// systemEntry turns a SYSTEM_MESSAGE line into a system row. agy wraps the
// text in <SYSTEM_MESSAGE> tags; a message between agents reads
// "[Message] timestamp=… sender=<id> priority=… content=<text>".
func systemEntry(l line) (transcript.Entry, bool) {
	// The intro sentence also names <SYSTEM_MESSAGE>, so take the last opening
	// tag before the closing one.
	body := l.Content
	if j := strings.LastIndex(body, "</SYSTEM_MESSAGE>"); j >= 0 {
		body = body[:j]
	}
	if i := strings.LastIndex(body, "<SYSTEM_MESSAGE>"); i >= 0 {
		body = body[i+len("<SYSTEM_MESSAGE>"):]
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return transcript.Entry{}, false
	}
	label := "System message"
	if rest, ok := strings.CutPrefix(body, "[Message] "); ok {
		if i := strings.Index(rest, " content="); i >= 0 {
			meta := rest[:i]
			body = strings.TrimSpace(rest[i+len(" content="):])
			label = "System notice"
			for _, f := range strings.Fields(meta) {
				if sender, ok := strings.CutPrefix(f, "sender="); ok && sender != "system" {
					label = "Message from " + sender
				}
			}
		}
	}
	return transcript.Entry{Kind: transcript.EntrySystem, Timestamp: l.CreatedAt, Label: label, Detail: body}, true
}

var checkpointHeaderRe = regexp.MustCompile(`^\{\{ CHECKPOINT \d+ \}\}\s*`)

// checkpointSummary keeps a CHECKPOINT's summary body. It drops the
// "{{ CHECKPOINT N }}" header, the bold truncation notice after it, and the
// trailing "**IMPORTANT: …**" instruction to the model.
func checkpointSummary(s string) string {
	s = checkpointHeaderRe.ReplaceAllString(strings.TrimSpace(s), "")
	if strings.HasPrefix(s, "**The earlier parts of this conversation") {
		if i := strings.Index(s[2:], "**"); i >= 0 {
			s = s[i+4:]
		}
	}
	if i := strings.LastIndex(s, "**IMPORTANT:"); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}
