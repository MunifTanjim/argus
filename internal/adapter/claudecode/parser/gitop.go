package parser

import (
	"bytes"
	"encoding/json"
	"strings"
)

// gitOperationJSON is toolUseResult.gitOperation. Claude Code derives it from
// the command and its output, so it can name the wrong pull request (a `gh pr
// list` after a create) or call an existing one created; see parseGitOp.
type gitOperationJSON struct {
	PR *struct {
		Number int    `json:"number"`
		URL    string `json:"url"`
		Action string `json:"action"`
	} `json:"pr"`
	Push *struct {
		Branch string `json:"branch"`
	} `json:"push"`
}

// parseGitOp reads toolUseResult.gitOperation, or returns nil when it is
// absent. result is the call's output: when it says the pull request already
// exists, Claude Code's "created" is corrected to "existing".
func parseGitOp(toolUseResult json.RawMessage, result string) *GitOp {
	// Most results are large tool outputs with no git operation; skip decoding those.
	if len(toolUseResult) == 0 || toolUseResult[0] != '{' || !bytes.Contains(toolUseResult, []byte(`"gitOperation"`)) {
		return nil
	}
	var r struct {
		GitOperation *gitOperationJSON `json:"gitOperation"`
	}
	if err := json.Unmarshal(toolUseResult, &r); err != nil || r.GitOperation == nil {
		return nil
	}
	g := r.GitOperation
	switch {
	case g.PR != nil && g.PR.Number > 0:
		action := g.PR.Action
		if action == "created" && strings.Contains(strings.ToLower(result), "already exists") {
			action = "existing"
		}
		return &GitOp{Kind: "pr", Number: g.PR.Number, URL: g.PR.URL, Action: action}
	case g.Push != nil && g.Push.Branch != "":
		return &GitOp{Kind: "push", Branch: g.Push.Branch}
	}
	return nil
}
