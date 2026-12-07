package transcript

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Group is the summary of a group of thinking and tool calls, carried by the
// group's last entry.
type Group struct {
	Summary     string      `json:"summary"` // "Read auth.go, ran 2 commands, 1 failed"
	Count       int         `json:"count"`   // entries in the group
	CountByKind []KindCount `json:"countByKind"`
	// ThinkingDuration is the time spent in the group's thinking, in
	// milliseconds, when the agent records it.
	ThinkingDuration int64 `json:"thinkingDuration,omitempty"`
}

// KindCount is one kind's entry count in a Group. It is a JSON pair:
// ["read",2].
type KindCount struct {
	Kind  string
	Count int
}

func (k KindCount) MarshalJSON() ([]byte, error) {
	return json.Marshal([]any{k.Kind, k.Count})
}

func (k *KindCount) UnmarshalJSON(b []byte) error {
	var p [2]json.RawMessage
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	if err := json.Unmarshal(p[0], &k.Kind); err != nil {
		return err
	}
	return json.Unmarshal(p[1], &k.Count)
}

// isSpawn reports whether e starts a subagent, as opposed to referring to one.
func isSpawn(e Entry) bool {
	return e.Kind == EntrySubagent && !e.IsTeammate() && !IsAgentRefTool(e.ToolName)
}

// InGroup reports whether e belongs to a group of entries summarized as one.
func InGroup(e Entry) bool {
	return e.Kind == EntryThinking || (e.IsToolCall() && !isSpawn(e) && !e.IsWorkflow())
}

// MarkGroups returns es with Group set on the last entry of each group, a
// maximal sequence of InGroup entries, and cleared everywhere else, including
// in subagent traces. It does not modify es or its traces.
func MarkGroups(es []Entry, agent string) []Entry {
	if len(es) == 0 {
		return es
	}
	out := make([]Entry, len(es))
	copy(out, es)
	start := -1
	for i := range out {
		e := &out[i]
		e.Group = nil
		if len(e.Subagents) > 0 {
			subs := make([]Subagent, len(e.Subagents))
			copy(subs, e.Subagents)
			for j := range subs {
				if len(subs[j].Trace) > 0 {
					subs[j].Trace = MarkGroups(subs[j].Trace, agent)
				}
			}
			e.Subagents = subs
		}
		if InGroup(*e) {
			if start < 0 {
				start = i
			}
		} else if start >= 0 {
			setGroup(out, start, i, agent)
			start = -1
		}
	}
	if start >= 0 {
		setGroup(out, start, len(out), agent)
	}
	return out
}

func setGroup(es []Entry, from, to int, agent string) {
	g := summarize(es[from:to], agent)
	es[to-1].Group = &g
}

// Group kinds, as they appear in CountByKind.
const (
	GroupKindThinking = "thinking"
	GroupKindFailed   = "failed"
	GroupKindRead     = "read"
	GroupKindSearch   = "search"
	GroupKindEdit     = "edit"
	GroupKindBash     = "bash"
	GroupKindWeb      = "web"
	GroupKindTodo     = "todo"
	GroupKindSkill    = "skill"
	GroupKindTask     = "task"
	GroupKindOther    = "other"
)

var kindCategory = map[string]ToolCategory{
	GroupKindRead:   CatRead,
	GroupKindSearch: CatGrep,
	GroupKindEdit:   CatEdit,
	GroupKindBash:   CatBash,
	GroupKindWeb:    CatWeb,
	GroupKindTodo:   CatTodo,
	GroupKindSkill:  CatSkill,
	GroupKindTask:   CatTask,
}

// GroupKindCategory is the tool category whose icon stands for a tool kind in
// CountByKind. Other and unknown kinds are CatOther.
func GroupKindCategory(kind string) ToolCategory {
	return kindCategory[kind]
}

func summarize(members []Entry, agent string) Group {
	thinking, failed := 0, 0
	var thinkingMs int64
	var order, phrases []string
	counts := map[string]int{}
	// A call that performed a git operation reads as that operation, not as one
	// of its kind's calls, so it leaves its kind's phrase.
	rest := map[string][]Entry{}
	seen := map[string]bool{}
	for _, e := range members {
		if e.Kind == EntryThinking {
			thinking++
			thinkingMs += e.DurationMs
			continue
		}
		if e.ResultIsError {
			failed++
		}
		g := groupOf(e, agent)
		if counts[g] == 0 {
			order = append(order, g)
		}
		counts[g]++
		switch p := gitPhrase(e.GitOp); {
		case p == "":
			rest[g] = append(rest[g], e)
		case !seen[p]:
			seen[p] = true
			phrases = append(phrases, p)
		}
	}
	for _, g := range order {
		if len(rest[g]) > 0 {
			phrases = append(phrases, phrase(g, rest[g], agent))
		}
	}
	// Thinking leads when its time is known. Without it, only a group of
	// thinking alone says it thought.
	switch {
	case thinkingMs > 0:
		phrases = append([]string{"thought for " + Seconds(thinkingMs)}, phrases...)
	case len(phrases) == 0 && thinking > 0:
		phrases = append(phrases, timesPhrase("thought", thinking))
	}
	if failed > 0 {
		phrases = append(phrases, fmt.Sprintf("%d failed", failed))
	}

	byKind := []KindCount{}
	if thinking > 0 {
		byKind = append(byKind, KindCount{GroupKindThinking, thinking})
	}
	for _, g := range order {
		byKind = append(byKind, KindCount{g, counts[g]})
	}
	if failed > 0 {
		byKind = append(byKind, KindCount{GroupKindFailed, failed})
	}
	return Group{
		Summary:          capitalize(strings.Join(phrases, ", ")),
		Count:            len(members),
		CountByKind:      byKind,
		ThinkingDuration: thinkingMs,
	}
}

func capitalize(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 {
		return s
	}
	return strings.ToUpper(string(r)) + s[n:]
}

func gitPhrase(g *GitOp) string {
	if g == nil {
		return ""
	}
	switch {
	case g.Kind == "pr" && g.Number > 0:
		n := strconv.Itoa(g.Number)
		switch g.Action {
		case "created":
			return "created PR #" + n
		case "edited":
			return "edited PR #" + n
		case "existing":
			return "PR #" + n + " already open"
		}
	case g.Kind == "push" && g.Branch != "":
		return "pushed " + g.Branch
	}
	return ""
}

func groupOf(e Entry, agent string) string {
	if e.Kind == EntrySkill {
		return GroupKindSkill
	}
	if e.Kind == EntrySubagent {
		return GroupKindTask
	}
	info, ok := LookupTool(agent, e.ToolName)
	if !ok {
		return GroupKindOther
	}
	switch info.Category {
	case CatRead:
		return GroupKindRead
	case CatGrep, CatGlob:
		return GroupKindSearch
	case CatEdit, CatWrite:
		return GroupKindEdit
	case CatBash:
		return GroupKindBash
	case CatWeb:
		return GroupKindWeb
	case CatTodo:
		return GroupKindTodo
	case CatSkill:
		return GroupKindSkill
	case CatTask:
		return GroupKindTask
	}
	return GroupKindOther
}

func phrase(g string, es []Entry, agent string) string {
	n := len(es)
	targets := make([]string, n)
	distinct := map[string]bool{}
	blanks := 0
	for i, e := range es {
		targets[i] = target(e, g, agent)
		if targets[i] == "" {
			blanks++
		} else {
			distinct[path.Base(targets[i])] = true
		}
	}
	files := len(distinct) + blanks
	file := ""
	if files == 1 && blanks == 0 {
		file = path.Base(targets[0])
	}
	one := ""
	if n == 1 {
		one = targets[0]
	}
	switch g {
	case GroupKindRead:
		return filesPhrase("read", file, files)
	case GroupKindEdit:
		return filesPhrase("edited", file, files)
	case GroupKindSearch:
		return timesPhrase("searched", n)
	case GroupKindBash:
		switch {
		case n > 1:
			return fmt.Sprintf("ran %d commands", n)
		case one != "":
			return "ran " + one
		}
		return "ran a command"
	case GroupKindWeb:
		return timesPhrase("used the web", n)
	case GroupKindTodo:
		return "updated tasks"
	case GroupKindSkill:
		switch {
		case n > 1:
			return fmt.Sprintf("used %d skills", n)
		case one != "":
			return "used skill " + one
		}
		return "used a skill"
	case GroupKindTask:
		return "managed subagents"
	}
	if n == 1 {
		return "used " + toolName(es[0], agent)
	}
	return fmt.Sprintf("used %d other tools", n)
}

func filesPhrase(verb, file string, files int) string {
	switch {
	case file != "":
		return verb + " " + file
	case files == 1:
		return verb + " a file"
	}
	return fmt.Sprintf("%s %d files", verb, files)
}

// Seconds formats ms as "42s", "1m 5s" or "1h 2m", rounded to the second
// and never under 1s.
func Seconds(ms int64) string {
	s := max((ms+500)/1000, 1)
	switch {
	case s >= 3600:
		return fmt.Sprintf("%dh %dm", s/3600, s%3600/60)
	case s >= 60:
		return fmt.Sprintf("%dm %ds", s/60, s%60)
	}
	return fmt.Sprintf("%ds", s)
}

func timesPhrase(verb string, n int) string {
	if n == 1 {
		return verb
	}
	return fmt.Sprintf("%s %d×", verb, n)
}

// Claude adds a line count to Read and Edit previews ("a.go - 3 lines").
var lineCount = regexp.MustCompile(`\s+-\s+\d+(\s+->\s+\d+)?\s+lines?$`)

// target is the file or command e's preview names, or "" when it names none
// that reads well. Claude's Bash preview is "description: command";
// Antigravity's previews are prose ("View a.go").
func target(e Entry, g, agent string) string {
	if agent == AgentAntigravity {
		return ""
	}
	t, _, _ := strings.Cut(e.InputPreview, "\n")
	t = strings.TrimSpace(t)
	t = lineCount.ReplaceAllString(t, "")
	if g == GroupKindBash && agent == AgentClaude {
		if _, after, ok := strings.Cut(t, ": "); ok {
			t = strings.TrimSpace(after)
		}
	}
	return t
}

func toolName(e Entry, agent string) string {
	if info, ok := LookupTool(agent, e.ToolName); ok && info.Display != "" {
		return info.Display
	}
	if e.ToolName != "" {
		return e.ToolName
	}
	return "a tool"
}
