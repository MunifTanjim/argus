package tui

import (
	"cmp"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/MunifTanjim/argus/internal/transcript"
)

// resultMessage returns the `message` of a JSON result such as
// {"success":true,"message":"..."}, else the result itself.
func resultMessage(result string) string {
	var out struct {
		Message string `json:"message"`
	}
	if json.Unmarshal([]byte(result), &out) == nil && out.Message != "" {
		return out.Message
	}
	return result
}

// headedDetail shows [head] as a bold line, then the result. With no head it
// falls back to the generic body, so an unknown input shape stays visible.
func (m model) headedDetail(it transcript.Entry, width int, head, result string) string {
	if head == "" {
		return m.genericToolBody(it, width)
	}
	var sb strings.Builder
	sb.WriteString(StyleSecondaryBold.Render(head) + "\n")
	if result != "" {
		resultSection(&sb, it, width, m.renderToolText(result, width))
	}
	return strings.TrimRight(sb.String(), "\n")
}

// claudeSendMessageDetail shows the recipient and summary, then the message as
// markdown.
func (m model) claudeSendMessageDetail(it transcript.Entry, width int) string {
	var in struct {
		To      string `json:"to"`
		Summary string `json:"summary"`
		Message string `json:"message"`
	}
	unmarshalInput(it.ToolInput, &in)
	if in.To == "" && in.Message == "" {
		return m.genericToolBody(it, width)
	}

	var sb strings.Builder
	if in.To != "" {
		sb.WriteString(StyleSecondaryBold.Render("To: "+in.To) + "\n")
	}
	if in.Summary != "" {
		sb.WriteString(StyleDim.Render("# "+in.Summary) + "\n")
	}
	if in.Message != "" {
		if sb.Len() > 0 {
			sb.WriteString(sectionRule(width) + "\n")
		}
		sb.WriteString(m.renderMD(in.Message, width) + "\n")
	}
	if it.Result != "" {
		resultSection(&sb, it, width, hardWrap(resultMessage(it.Result), width))
	}
	return strings.TrimRight(sb.String(), "\n")
}

// subagentHandbackDetail shows the subagent's report as markdown.
func (m model) subagentHandbackDetail(it transcript.Entry, width int) string {
	var in struct {
		Message string `json:"message"`
	}
	unmarshalInput(it.ToolInput, &in)
	if in.Message == "" {
		return m.genericToolBody(it, width)
	}

	var sb strings.Builder
	sb.WriteString(m.renderMD(in.Message, width) + "\n")
	if it.Result != "" {
		resultSection(&sb, it, width, hardWrap(resultMessage(it.Result), width))
	}
	return strings.TrimRight(sb.String(), "\n")
}

func (m model) toolSearchDetail(it transcript.Entry, width int) string {
	var in struct {
		Query string `json:"query"`
	}
	unmarshalInput(it.ToolInput, &in)
	return m.headedDetail(it, width, in.Query, it.Result)
}

func (m model) taskStopDetail(it transcript.Entry, width int) string {
	var in struct {
		TaskID  string `json:"task_id"`
		ShellID string `json:"shell_id"` // older KillShell-style input
	}
	unmarshalInput(it.ToolInput, &in)
	id := cmp.Or(in.TaskID, in.ShellID)
	if id != "" {
		id = "Task " + id
	}
	return m.headedDetail(it, width, id, resultMessage(it.Result))
}

func (m model) scheduleWakeupDetail(it transcript.Entry, width int) string {
	var in struct {
		DelaySeconds float64 `json:"delaySeconds"`
		Reason       string  `json:"reason"`
		Prompt       string  `json:"prompt"`
		Stop         bool    `json:"stop"`
	}
	unmarshalInput(it.ToolInput, &in)
	if in.Stop {
		return m.headedDetail(it, width, "Stop the loop", it.Result)
	}
	if in.DelaySeconds <= 0 {
		return m.genericToolBody(it, width)
	}

	var sb strings.Builder
	head := "Wake in " + strconv.Itoa(int(in.DelaySeconds)) + "s"
	if in.Reason != "" {
		head += ": " + in.Reason
	}
	sb.WriteString(hardWrap(StyleSecondaryBold.Render(head), width) + "\n")
	if in.Prompt != "" {
		sb.WriteString(hardWrap(StyleDim.Render("# "+in.Prompt), width) + "\n")
	}
	if it.Result != "" {
		resultSection(&sb, it, width, hardWrap(it.Result, width))
	}
	return strings.TrimRight(sb.String(), "\n")
}

func (m model) enterWorktreeDetail(it transcript.Entry, width int) string {
	var in struct {
		Name string `json:"name"`
		Path string `json:"path"`
	}
	unmarshalInput(it.ToolInput, &in)
	return m.headedDetail(it, width, cmp.Or(in.Path, in.Name), it.Result)
}

func (m model) exitWorktreeDetail(it transcript.Entry, width int) string {
	var in struct {
		Action string `json:"action"`
	}
	unmarshalInput(it.ToolInput, &in)
	head := ""
	if in.Action != "" {
		head = "Action: " + in.Action
	}
	return m.headedDetail(it, width, head, it.Result)
}

// resultOnlyDetail shows only the result, for tools with no input.
func (m model) resultOnlyDetail(it transcript.Entry, width int) string {
	if it.Result == "" {
		return m.genericToolBody(it, width)
	}
	return m.renderToolText(it.Result, width)
}

// exitPlanModeDetail shows the plan as markdown.
func (m model) exitPlanModeDetail(it transcript.Entry, width int) string {
	var in struct {
		Plan         string `json:"plan"`
		PlanFilePath string `json:"planFilePath"`
	}
	unmarshalInput(it.ToolInput, &in)
	if in.Plan == "" && in.PlanFilePath == "" {
		return m.genericToolBody(it, width)
	}

	var sb strings.Builder
	if in.PlanFilePath != "" {
		sb.WriteString(StyleSecondary.Render(in.PlanFilePath) + "\n")
	}
	if in.Plan != "" {
		if sb.Len() > 0 {
			sb.WriteString(sectionRule(width) + "\n")
		}
		sb.WriteString(m.renderMD(in.Plan, width) + "\n")
	}
	if it.Result != "" {
		resultSection(&sb, it, width, m.renderMD(it.Result, width))
	}
	return strings.TrimRight(sb.String(), "\n")
}
