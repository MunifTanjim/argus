package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/transcript"
)

func claudeDetail(t *testing.T, name, input, result string) string {
	t.Helper()
	body, ok := testModel().toolDetailBody(transcript.AgentClaude, transcript.Entry{
		ToolName: name, ToolInput: input, Result: result,
	}, 80)
	if !ok {
		t.Fatalf("%s has no detail renderer", name)
	}
	return ansi.Strip(body)
}

func TestWriteDetailShowsContentWithoutDiffMarks(t *testing.T) {
	out := claudeDetail(t, "Write", `{"file_path":"/n.go","content":"package n\nvar x = 1\n"}`, "File created")
	for _, want := range []string{"/n.go", "package n", "var x = 1", "File created"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "+ package n") {
		t.Errorf("Write should not show diff marks:\n%s", out)
	}
}

func TestClaudeToolDetails(t *testing.T) {
	cases := []struct {
		name, input, result string
		want                []string
	}{
		{"SendMessage", `{"to":"team-lead","summary":"Done","message":"All **green**."}`,
			`{"success":true,"message":"Message sent"}`, []string{"To: team-lead", "# Done", "All green.", "Message sent"}},
		{"SubagentHandback", `{"message":"Report: **ok**"}`, `{"success":true,"message":"Report delivered"}`,
			[]string{"Report: ok", "Report delivered"}},
		{"Monitor", `{"command":"until x; do sleep 3; done","description":"Wait for x"}`, "Monitor started",
			[]string{"# Wait for x", "$ until x", "Monitor started"}},
		{"ToolSearch", `{"query":"select:SendMessage"}`, "Loaded: SendMessage",
			[]string{"select:SendMessage", "Loaded: SendMessage"}},
		{"TaskStop", `{"task_id":"b42"}`, `{"message":"Successfully stopped task: b42"}`,
			[]string{"Task b42", "Successfully stopped task: b42"}},
		{"ScheduleWakeup", `{"delaySeconds":60,"reason":"CI run","prompt":"check CI"}`, "Next wakeup",
			[]string{"Wake in 60s: CI run", "# check CI", "Next wakeup"}},
		{"ScheduleWakeup", `{"stop":true}`, "", []string{"Stop the loop"}},
		{"EnterWorktree", `{"name":"tui-key-help"}`, "Entered worktree", []string{"tui-key-help", "Entered worktree"}},
		{"ExitWorktree", `{"action":"keep"}`, "", []string{"Action: keep"}},
		{"ListAgents", `{}`, "Peer sessions (2):", []string{"Peer sessions (2):"}},
		{"Skill", `{"skill":"superpowers:writing-plans","args":"Plan for the audit log"}`, "# Writing Plans\n\nWrite **small** steps.",
			[]string{"superpowers:writing-plans", "Plan for the audit log", "Writing Plans", "Write small steps."}},
		{"ExitPlanMode", `{"plan":"# Plan\n\nDo **x**."}`, "", []string{"Plan", "Do x."}},
	}
	for _, c := range cases {
		out := claudeDetail(t, c.name, c.input, c.result)
		for _, w := range c.want {
			if !strings.Contains(out, w) {
				t.Errorf("%s: missing %q in:\n%s", c.name, w, out)
			}
		}
		if strings.Contains(out, "Input") {
			t.Errorf("%s: fell back to the generic body:\n%s", c.name, out)
		}
	}
}
