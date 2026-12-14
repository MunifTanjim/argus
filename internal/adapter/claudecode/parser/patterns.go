package parser

import (
	"encoding/json"
	"regexp"
)

// Tag constants matching the TypeScript messageTags.ts.
const (
	localCommandStdoutTag = "<local-command-stdout>"
	localCommandStderrTag = "<local-command-stderr>"
)

// Bash mode tags -- inline command execution via !bash in Claude Code.
const (
	bashInputTag        = "<bash-input>"
	bashStdoutTag       = "<bash-stdout>"
	bashStderrTag       = "<bash-stderr>"
	taskNotificationTag = "<task-notification>"
)

// Command extraction regexes -- used by sanitize.go and session.go.
var (
	reCommandName = regexp.MustCompile(`<command-name>/([^<]+)</command-name>`)
	reCommandArgs = regexp.MustCompile(`<command-args>([^<]*)</command-args>`)
	reStdout      = regexp.MustCompile(`(?is)<local-command-stdout>(.*?)</local-command-stdout>`)
	reStderr      = regexp.MustCompile(`(?is)<local-command-stderr>(.*?)</local-command-stderr>`)
)

// Bash mode regexes -- used by classify.go and sanitize.go.
var (
	reBashStdout          = regexp.MustCompile(`(?is)<bash-stdout>(.*?)</bash-stdout>`)
	reBashStderr          = regexp.MustCompile(`(?is)<bash-stderr>(.*?)</bash-stderr>`)
	reBashInput           = regexp.MustCompile(`(?is)<bash-input>(.*?)</bash-input>`)
	reTaskNotifySummary   = regexp.MustCompile(`(?is)<summary>(.*?)</summary>`)
	reTaskNotification    = regexp.MustCompile(`(?is)<task-notification>(.*?)</task-notification>`)
	reTaskNotifyStatus    = regexp.MustCompile(`(?is)<status>(.*?)</status>`)
	reTaskNotifyToolUseID = regexp.MustCompile(`(?is)<tool-use-id>(.*?)</tool-use-id>`)
	reXMLTag              = regexp.MustCompile(`<[^>]+>`)
	reWhitespace          = regexp.MustCompile(`\s+`)
)

// Teammate message regexes -- used by classify.go, session.go, and subagent.go.
var (
	// (?m) so the tag matches at the start of any line: newer Claude Code
	// wraps it in a preamble + footer that the extraction regexes strip.
	teammateMessageRe  = regexp.MustCompile(`(?m)^<teammate-message\s+teammate_id="[^"]+"`)
	teammateIDRe       = regexp.MustCompile(`teammate_id="([^"]+)"`)
	teammateBlockRe    = regexp.MustCompile(`(?s)(<teammate-message\s[^>]*>)(.*?)</teammate-message>`)
	teammateSummaryRe  = regexp.MustCompile(`<teammate-message[^>]*\bsummary="([^"]+)"`)
	teammateColorRe    = regexp.MustCompile(`<teammate-message[^>]*\bcolor="([^"]+)"`)
	teammateProtocolRe = regexp.MustCompile(`^\s*\{\s*"type"\s*:\s*"(idle_notification|shutdown_approved|shutdown_request|teammate_terminated|task_assignment)"`)
)

var agentMessageRe = regexp.MustCompile(`(?s)<agent-message[^>]*>(.*?)</agent-message>`)

// contentBlockJSON is the common shape for partially unmarshaling JSONL content
// blocks; callers use different field subsets.
type contentBlockJSON struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	Signature string          `json:"signature"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

// textBlockJSON is a minimal content block for cheaply extracting text.
type textBlockJSON struct {
	Type string `json:"type"`
	Text string `json:"text"`
}
