package tui

import (
	"strings"
	"testing"

	"github.com/MunifTanjim/argus/internal/transcript"
)

func agyItem(name, input, result string) transcript.Entry {
	return transcript.Entry{Kind: transcript.EntryTool, ToolName: name, ToolInput: input, Result: result}
}

func assertContains(t *testing.T, out string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(out, w) {
			t.Errorf("missing %q:\n%s", w, out)
		}
	}
}

func assertNotContains(t *testing.T, out string, unwanted ...string) {
	t.Helper()
	for _, u := range unwanted {
		if strings.Contains(out, u) {
			t.Errorf("should not contain %q:\n%s", u, out)
		}
	}
}

// agy-legacy: agy 1.0.x tool, absent in agy 1.5.25.
func TestGrepSearchDetail(t *testing.T) {
	m := bareTv()
	res := `Created At: 2026-07-04T22:12:53+06:00
Completed At: 2026-07-04T22:12:53+06:00
{"File":"/a/b.go","LineNumber":41,"LineContent":"  probe against a"}
{"File":"/a/c.go","LineNumber":9,"LineContent":"probe here"}`
	out := m.toolBody(agyItem("grep_search",
		`{"Query":"probe","SearchPath":"/a","IsRegex":false,"CaseInsensitive":true}`, res), 80)
	assertContains(t, out, `"probe"`, "in /a", "case-insensitive", "/a/b.go:41", "probe against a", "/a/c.go:9")
	assertNotContains(t, out, "Created At", "LineContent")
}

// agy-legacy: agy 1.0.x tool, absent in agy 1.5.25.
func TestListDirDetail(t *testing.T) {
	m := bareTv()
	res := `Created At: x
{"name":".git","isDir":true}
{"name":"Makefile","sizeBytes":"2365"}`
	out := m.toolBody(agyItem("list_dir", `{"DirectoryPath":"/repo"}`, res), 80)
	assertContains(t, out, "/repo", ".git/", "Makefile", "2.3k")
	assertNotContains(t, out, "Created At", "sizeBytes")
}

// agy-legacy: agy 1.0.x tool, absent in agy 1.5.25.
func TestViewFileDetail(t *testing.T) {
	m := bareTv()
	res := "Created At: x\nCompleted At: x\nFile Path: `file:///a.go`\nTotal Lines: 21\nTotal Bytes: 17924\nShowing lines 1 to 21\nThe following code has been modified to include a line number before every line.\n1: package main\n2: func main() {}"
	out := m.toolBody(agyItem("view_file", `{"AbsolutePath":"/a.go"}`, res), 80)
	assertContains(t, out, "/a.go", "Total Lines: 21", "1: package main", "2: func main() {}")
	assertNotContains(t, out, "Created At", "File Path:", "The following code")
}

// agy-legacy: agy 1.0.x tool, absent in agy 1.5.25.
func TestWriteToFileDetail(t *testing.T) {
	m := bareTv()
	res := "Created At: x\nCompleted At: x\nCreated file file:///a.md with requested content.\nIf relevant, proactively run terminal commands to execute this code for the USER. Don't ask for permission."
	out := m.toolBody(agyItem("write_to_file",
		`{"TargetFile":"/a.md","Description":"make notes","CodeContent":"# Title\nbody","Overwrite":true}`, res), 80)
	assertContains(t, out, "make notes", "/a.md", "(overwrite)", "+ # Title", "+ body", "Created file")
	assertNotContains(t, out, "Created At", "proactively run terminal commands")
}

// agy-legacy: agy 1.0.x tool, absent in agy 1.5.25.
func TestReplaceFileContentDetail(t *testing.T) {
	m := bareTv()
	out := m.toolBody(agyItem("replace_file_content",
		`{"TargetFile":"/a.md","Description":"edit","StartLine":6,"EndLine":11,"TargetContent":"- Item 1\n- Item 2","ReplacementContent":"- New 1\n- Item 2"}`, "Created At: x\ndiff echo"), 80)
	assertContains(t, out, "edit", "/a.md", "lines 6", "- - Item 1", "+ - New 1", "- Item 2")
	// result is just the diff echo; shown only on error
	assertNotContains(t, out, "diff echo")
}

// agy-legacy: agy 1.0.x tool, absent in agy 1.5.25.
func TestMultiReplaceFileContentDetail(t *testing.T) {
	m := bareTv()
	out := m.toolBody(agyItem("multi_replace_file_content",
		`{"TargetFile":"/a.md","Description":"multi","ReplacementChunks":[{"StartLine":3,"EndLine":4,"TargetContent":"old a","ReplacementContent":"new a"},{"StartLine":13,"EndLine":14,"TargetContent":"old b","ReplacementContent":"new b"}]}`, ""), 80)
	assertContains(t, out, "/a.md", "(2 edits)", "edit 1", "edit 2", "- old a", "+ new a", "- old b", "+ new b")
}

func TestSearchWebDetail(t *testing.T) {
	m := bareTv()
	res := `Created At: x
Completed At: x
The search for "q" returned the following summary:
The **answer** is here.`
	out := m.toolBody(agyItem("search_web", `{"query":"q","domain":"example.com"}`, res), 80)
	assertContains(t, out, `"q"`, "example.com", "answer")
	assertNotContains(t, out, "Created At", "returned the following summary")
}

// agy-legacy: agy 1.0.x tool, absent in agy 1.5.25.
func TestGenerateImageDetail(t *testing.T) {
	m := bareTv()
	res := "Created At: x\nCompleted At: x\nUsing prompt: a logo\n\nGenerated image is saved at /out.jpg.\n\n Do not output the path of this image to show to the user since the user can already see it. However, you can embed this image in artifacts for the USER's review."
	out := m.toolBody(agyItem("generate_image", `{"ImageName":"logo","AspectRatio":"1:1","Prompt":"a logo"}`, res), 80)
	assertContains(t, out, "logo", "1:1", "a logo", "Generated image is saved at /out.jpg")
	assertNotContains(t, out, "Created At", "Using prompt:", "Do not output the path")
}

// agy-legacy: agy 1.0.x snake_case keys and enable_* flags.
func TestDefineSubagentDetail(t *testing.T) {
	m := bareTv()
	out := m.toolBody(agyItem("define_subagent",
		`{"name":"helper","description":"a helper","system_prompt":"You are a helper.","enable_write_tools":true,"enable_mcp_tools":false,"enable_subagent_tools":false}`, "Created At: x\nSubagent defined."), 80)
	assertContains(t, out, "helper", "a helper", "tools: write", "System Prompt", "You are a helper.")
}

func TestManageTaskDetail(t *testing.T) {
	m := bareTv()
	res := "Created At: x\nCompleted At: x\nTask: t-1\nStatus: RUNNING\nLog: /l.log\nLast progress: never\n\nREMINDER: Do not call this tool again to poll."
	out := m.toolBody(agyItem("manage_task", `{"Action":"status","TaskId":"t-1"}`, res), 80)
	assertContains(t, out, "status", "t-1", "Status:", "RUNNING", "Last progress:")
	assertNotContains(t, out, "Created At", "REMINDER")
}

func TestAskQuestionDetail(t *testing.T) {
	m := bareTv()
	in := `{"questions":[{"is_multi_select":false,"question":"Pick one","options":["Run all, including a, b","Only files"]}]}`
	res := "Created At: x\nCompleted At: x\nA1: Run all, including a, b"
	out := m.toolBody(agyItem("ask_question", in, res), 80)
	assertContains(t, out, "Agent is asking", "Pick one", "Run all, including a, b", "Only files", "◉")
}

// agy-legacy: agy 1.0.x tool, absent in agy 1.5.25.
func TestAskPermissionDetail(t *testing.T) {
	m := bareTv()
	res := "Created At: x\nCompleted At: x\nPermission for command(echo) was granted. Reason provided by agent: testing."
	out := m.toolBody(agyItem("ask_permission",
		`{"Action":"command","Target":"echo","Reason":"testing"}`, res), 80)
	assertContains(t, out, "command(echo)", "testing", "was granted")
	assertNotContains(t, out, "Created At")
}

func TestSendMessageDetail(t *testing.T) {
	m := bareTv()
	out := m.toolBody(agyItem("send_message", `{"Recipient":"agent-1","Message":"hello there"}`, "Created At: x\nMessage sent."), 80)
	assertContains(t, out, "agent-1", "hello there")
}

// agy-legacy: agy 1.0.x string DurationSeconds.
func TestScheduleDetail(t *testing.T) {
	m := bareTv()
	res := "Created At: x\nTool is running as a background task with task id: t-39\nTask Description: Timer: 5s"
	out := m.toolBody(agyItem("schedule", `{"DurationSeconds":"5","Prompt":"ping","TimerCondition":"never"}`, res), 80)
	assertContains(t, out, "Timer 5s", "condition: never", "ping", "t-39")
	assertNotContains(t, out, "Created At")
}

// agy-legacy: agy 1.0.x tool, absent in agy 1.5.25.
func TestListPermissionsDetail(t *testing.T) {
	m := bareTv()
	res := "Created At: x\nCompleted At: x\nYou have read and write access to:\n- /repo"
	out := m.toolBody(agyItem("list_permissions", `{}`, res), 80)
	assertContains(t, out, "read and write access", "/repo")
	assertNotContains(t, out, "Created At")
}

func TestRunCommandDetailShapes(t *testing.T) {
	m := bareTv()
	tests := []struct {
		name, in, res  string
		want, unwanted []string
	}{
		{
			name:     "current",
			in:       `{"CommandLine":"echo hi","Cwd":"/repo","WaitMsBeforeAsync":5000,"toolSummary":"Echo hi"}`,
			res:      "Created At: x\nCompleted At: x\nCommand exited with code 0.\n\nCommand output:\nhi\r\nthere\r\n",
			want:     []string{"# /repo", "$ echo hi", "Command exited with code 0.", "Command output:", "hi", "there"},
			unwanted: []string{"\r"},
		},
		{
			name:     "legacy",
			in:       `{"CommandLine":"git status","Cwd":"/repo"}`,
			res:      "Created At: x\nCompleted At: x\n\t\t\t\tThe command completed successfully.\n\t\t\t\tOutput:\n\t\t\t\tclean tree",
			want:     []string{"$ git status", "The command completed successfully.", "Output:", "clean tree"},
			unwanted: []string{"\t"},
		},
		{
			name:     "background",
			in:       `{"CommandLine":"sleep 100"}`,
			res:      "Created At: x\nTool is running as a background task with task id: c/task-6\nTask Description: sleep 100\nTask logs are available at: file:///l/task-6.log\nYOU MUST TAKE ONE OF THE FOLLOWING TWO ACTIONS: wait or poll",
			want:     []string{"c/task-6", "task-6.log"},
			unwanted: []string{"YOU MUST TAKE", "wait or poll"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := m.toolBody(agyItem("run_command", tt.in, tt.res), 80)
			assertContains(t, out, tt.want...)
			assertNotContains(t, out, tt.unwanted...)
		})
	}
}

func TestAgyErroredResult(t *testing.T) {
	m := bareTv()
	it := agyItem("read_file", `{"Path":"/missing.txt"}`,
		"Created At: x\nCompleted At: x\nEncountered error in step execution: file not found")
	it.ResultIsError = true
	out := m.toolBody(it, 80)
	assertContains(t, out, "/missing.txt", "Error", "file not found")
	assertNotContains(t, out, "Created At", "Encountered error in step execution")
}

func TestReadFileDetail(t *testing.T) {
	m := bareTv()
	res := "Created At: x\nCompleted At: x\nShowing lines 1-2 of 2\n1: Hello from Antigravity!\n2: Line 2: updated"
	tests := []struct {
		name, in string
		want     []string
	}{
		{"range", `{"Path":"/a.txt","StartLine":1,"EndLine":40}`, []string{"/a.txt", "lines 1–40", "Showing lines 1-2 of 2", "1: Hello from Antigravity!", "2: Line 2: updated"}},
		{"whole file", `{"Path":"/a.txt"}`, []string{"/a.txt", "Showing lines 1-2 of 2", "1: Hello from Antigravity!"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := m.toolBody(agyItem("read_file", tt.in, res), 80)
			assertContains(t, out, tt.want...)
			assertNotContains(t, out, "Created At")
		})
	}
	out := m.toolBody(agyItem("read_file", `{"Path":"/a.txt"}`, res), 80)
	assertNotContains(t, out, "lines 0")
}

func TestWriteFileDetail(t *testing.T) {
	m := bareTv()
	out := m.toolBody(agyItem("write_file",
		`{"Path":"/a.txt","Content":"hello\n","Overwrite":true}`, "Created At: x\nCompleted At: x\nCreated file."), 80)
	assertContains(t, out, "/a.txt", "(overwrite)", "+ hello", "Created file.")
	assertNotContains(t, out, "Created At")
	for _, ln := range strings.Split(out, "\n") {
		if strings.Contains(ln, "hello") && strings.Contains(ln, GlyphHRule) {
			t.Errorf("result rule should start its own line: %q", ln)
		}
	}
}

func TestEditFileDetail(t *testing.T) {
	m := bareTv()
	res := "Created At: x\nCompleted At: x\nMade 1 replacement in /a.txt starting at line 2 (+1/-1 lines)."
	tests := []struct {
		name, in       string
		want, unwanted []string
	}{
		{
			name:     "single",
			in:       `{"Path":"/a.txt","Target":"Line 2: initial","Replacement":"Line 2: new","AllowMultiple":false}`,
			want:     []string{"/a.txt", "- Line 2: initial", "+ Line 2: new", "Made 1 replacement"},
			unwanted: []string{"edits)", "edit 1"},
		},
		{
			name:     "multiple",
			in:       `{"Path":"/a.txt","Edits":[{"Target":"old a","Replacement":"new a","AllowMultiple":false},{"Target":"old b","Replacement":"new b"}]}`,
			want:     []string{"/a.txt", "(2 edits)", "edit 1", "edit 2", "- old a", "+ new a", "- old b", "+ new b"},
			unwanted: []string{"Created At"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := m.toolBody(agyItem("edit_file", tt.in, res), 80)
			assertContains(t, out, tt.want...)
			assertNotContains(t, out, tt.unwanted...)
		})
	}
}

func TestUpdateStepsDetail(t *testing.T) {
	m := bareTv()
	in := `{"steps":[{"title":"Run web search","status":"done"},{"title":"Ask a question","status":"in_progress"},{"title":"Wrap up","status":"pending"}]}`
	out := m.toolBody(agyItem("update_steps", in, "Created At: x\nOK"), 80)
	assertContains(t, out, Icon.Task.Done.Render()+" Run web search",
		Icon.Task.Active.Render()+" Ask a question", Icon.Task.Pending.Render()+" Wrap up")
	assertNotContains(t, out, "OK")
}

func TestRunWorkflowDetail(t *testing.T) {
	m := bareTv()
	res := "Created At: x\nCompleted At: x\nWorkflow \"Simple demo workflow\" completed.\nOutput:\n{'message': 'hi'}"
	out := m.toolBody(agyItem("run_workflow",
		`{"Description":"Simple demo workflow","Script":"return {\"message\": \"hi\"}","WaitMsBeforeAsync":5000}`, res), 80)
	assertContains(t, out, "# Simple demo workflow", "return", "message", "completed.", "{'message': 'hi'}")
	assertNotContains(t, out, "Created At")
}

func TestDefineSubagentDetailPascalCase(t *testing.T) {
	m := bareTv()
	res := `Created At: x
Subagent "demo_echo" defined successfully. It can now be invoked via invoke_subagent.`
	out := m.toolBody(agyItem("define_subagent",
		`{"Name":"demo_echo","Description":"echoes input","SystemPrompt":"You echo."}`, res), 80)
	assertContains(t, out, "demo_echo", "echoes input", "System Prompt", "You echo.")
	assertNotContains(t, out, "tools:")
}

func TestScheduleDetailNumericDuration(t *testing.T) {
	m := bareTv()
	res := "Created At: x\nTool is running as a background task with task id: c/task-6\nTask Description: Timer: 1m, Prompt: 60s timer finished\nTask logs are available at: file:///l/task-6.log\nYOU MUST TAKE ONE OF THE FOLLOWING TWO ACTIONS: wait or poll"
	out := m.toolBody(agyItem("schedule", `{"DurationSeconds":60,"Prompt":"60s timer finished"}`, res), 80)
	assertContains(t, out, "Timer 60s", "60s timer finished", "c/task-6")
	assertNotContains(t, out, "Created At", "YOU MUST TAKE", "condition:")
}

func TestAskQuestionDetailWithDuration(t *testing.T) {
	m := bareTv()
	in := `{"questions":[{"is_multi_select":true,"question":"Pick","options":["Alpha","Beta"]},{"is_multi_select":false,"question":"One","options":["Yes","No"]}]}`
	res := "Created At: x\nCompleted At: x\nDuration: 4m15s\nA1: Alpha\nA2: No"
	out := m.toolBody(agyItem("ask_question", in, res), 80)
	assertContains(t, out, "[x] ", "[ ] ", "◉")
	if got := parseAgyAnswers(res); got[0] != "Alpha" || got[1] != "No" || len(got) != 2 {
		t.Errorf("answers = %v", got)
	}
}

func TestScheduleDetailCron(t *testing.T) {
	m := bareTv()
	res := "Created At: x\nTool is running as a background task with task id: c/task-6\nTask Description: Cron: */3 * * * *, Prompt: tick"
	out := m.toolBody(agyItem("schedule", `{"CronExpression":"*/3 * * * *","IsDaemon":true,"Prompt":"[monitor] tick"}`, res), 80)
	assertContains(t, out, "Cron */3 * * * *", "(daemon)", "[monitor] tick", "c/task-6")
	assertNotContains(t, out, "Timer")
}

func TestSwarmDetail(t *testing.T) {
	m := bareTv()
	res := "Created At: x\nCompleted At: y\n" + `{"status":"added","name":"summarizer-2","model":"gemini-4-hydrogen-low","model_display_name":"Gemini 4 Hydrogen (Low)","conversation_id":"52c8b1cd","open_board":"Run /swarm board.","note":"Add the rest of the workers, then end your turn."}`
	out := m.toolBody(agyItem("swarm", `{"action":"add","name":"summarizer-2","brief":"Summarize SKILL.md in 1-2 sentences."}`, res), 80)
	assertContains(t, out, "add", "summarizer-2", "Summarize SKILL.md", "added", "Gemini 4 Hydrogen (Low)", "52c8b1cd")
	assertNotContains(t, out, "Created At", "open_board", "end your turn")

	out = m.toolBody(agyItem("swarm", `{"action":"title","title":"demo two-file summary"}`, `{"status":"titled","title":"demo two-file summary"}`), 80)
	assertContains(t, out, "title", "demo two-file summary", "titled")
}

func TestPostMessageDetail(t *testing.T) {
	m := bareTv()
	out := m.toolBody(agyItem("post_message", `{"text":"[done] Both demo files summarized."}`, "Created At: x\nCompleted At: y\n"+`{"status":"posted","seq":6}`), 80)
	assertContains(t, out, "posted as #6", "Both demo files summarized.")
}

func TestReadBoardDetail(t *testing.T) {
	m := bareTv()
	res := "Created At: x\nCompleted At: y\n" + `{"messages":[{"seq":4,"agent":"summarizer-1","text":"@coordinator [done] demo.txt holds a greeting.","time":"2026-12-05 23:04:21","request_id":"r"}],"head":4}`
	out := m.toolBody(agyItem("read_board", `{"since":3}`, res), 80)
	assertContains(t, out, "after #3", "#4 summarizer-1", "23:04:21", "demo.txt holds a greeting.")
	assertNotContains(t, out, "request_id")
}

func TestSwarmWaitDetail(t *testing.T) {
	m := bareTv()
	res := "Created At: x\nCompleted At: y\nWaiting for a message that calls on you by name, or on @all posted after #3."
	out := m.toolBody(agyItem("swarm_wait", `{"since":3,"mentions_only":true}`, res), 80)
	assertContains(t, out, "after #3, mentions only", "Waiting for a message")
}
