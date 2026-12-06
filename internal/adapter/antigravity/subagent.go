package antigravity

import (
	"encoding/json"
	"os"
	"strings"

	"github.com/MunifTanjim/argus/internal/transcript"
)

// subagentChildID extracts the child conversation id from an INVOKE_SUBAGENT result's
// embedded JSON.
func subagentChildID(resultContent string) string {
	i := strings.Index(resultContent, "{")
	if i < 0 {
		return ""
	}
	var payload struct {
		ConversationID string `json:"conversationId"`
	}
	j := strings.LastIndex(resultContent, "}")
	if j < i {
		return ""
	}
	if json.Unmarshal([]byte(resultContent[i:j+1]), &payload) != nil {
		return ""
	}
	return payload.ConversationID
}

// childTranscriptPath resolves a subagent's transcript_full.jsonl. ok is false when missing.
func childTranscriptPath(convID string) (string, bool) {
	dir, err := homeDir()
	if err != nil {
		return "", false
	}
	return childTranscriptPathIn(dir, convID)
}

// childTranscriptPathIn resolves a subagent's transcript under an explicit home.
func childTranscriptPathIn(home, convID string) (string, bool) {
	p := transcriptPathForIn(home, convID)
	if p == "" {
		return "", false
	}
	if _, err := os.Stat(p); err != nil {
		return "", false
	}
	return p, true
}

// linkSubagent converts an invoke_subagent tool entry into a drillable subagent entry.
func linkSubagent(e *transcript.Entry) {
	id := subagentChildID(e.Result)
	if id == "" {
		return
	}
	e.Kind = transcript.EntrySubagent
	_, hasTrace := childTranscriptPath(id)
	name, typ := subagentNameType(e.ToolInput)
	e.Subagents = []transcript.Subagent{{ID: id, Name: name, Type: typ, Desc: e.InputPreview, HasTrace: hasTrace}}
}

// linkSwarmMember converts a `swarm` add call into a drillable subagent entry:
// each swarm member runs in its own conversation, named in the result JSON.
func linkSwarmMember(e *transcript.Entry) {
	var args struct {
		Action string `json:"action"`
		Name   string `json:"name"`
		Brief  string `json:"brief"`
	}
	if json.Unmarshal([]byte(e.ToolInput), &args) != nil || args.Action != "add" {
		return
	}
	i, j := strings.Index(e.Result, "{"), strings.LastIndex(e.Result, "}")
	if i < 0 || j < i {
		return
	}
	var res struct {
		ConversationID string `json:"conversation_id"`
	}
	if json.Unmarshal([]byte(e.Result[i:j+1]), &res) != nil || res.ConversationID == "" {
		return
	}
	e.Kind = transcript.EntrySubagent
	_, hasTrace := childTranscriptPath(res.ConversationID)
	e.Subagents = []transcript.Subagent{{ID: res.ConversationID, Name: args.Name, Type: "swarm", Desc: firstLine(args.Brief), HasTrace: hasTrace}}
}

// subagentNameType reads agy 1.5's flat args ({TypeName, Role}) or agy 1.0's
// {Subagents: [{name, TypeName}]}.
func subagentNameType(toolInput string) (name, typ string) {
	var args struct {
		TypeName string `json:"TypeName"`
		Role     string `json:"Role"`
		// agy-legacy: the Subagents list is the agy 1.0.x form.
		Subagents []struct {
			Name     string `json:"name"`
			TypeName string `json:"TypeName"`
		} `json:"Subagents"`
	}
	if json.Unmarshal([]byte(toolInput), &args) != nil {
		return "", ""
	}
	if args.TypeName != "" {
		return args.Role, args.TypeName
	}
	if len(args.Subagents) == 0 {
		return "", ""
	}
	return args.Subagents[0].Name, args.Subagents[0].TypeName
}
