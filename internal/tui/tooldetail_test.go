package tui

import (
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/transcript"
)

// TestMain resolves theme colors and icons once so rendering helpers under test
// produce real glyphs/colors (setTestTheme sets package globals). Frames
// show local times, so the zone is pinned for goldens recorded on any machine.
func TestMain(m *testing.M) {
	time.Local = time.UTC
	termProfile = colorprofile.TrueColor
	setTestTheme()
	strictScreens = true
	syncDueTick = func() tea.Cmd { return func() tea.Msg { return syncDueMsg{} } }
	code := m.Run()
	if u := unlistedBindings(); len(u) > 0 && code == 0 {
		fmt.Fprintf(os.Stderr, "bindings matched on a screen that does not list them:\n  %s\n", strings.Join(u, "\n  "))
		code = 1
	}
	if u := unusedNames(unusedExempt); len(u) > 0 && code == 0 && fullRun() {
		fmt.Fprintf(os.Stderr, "commands listed on a screen that no test matches there:\n  %s\n", strings.Join(u, "\n  "))
		code = 1
	}
	os.Exit(code)
}

// setTestTheme sets the theme from xterm's default dark palette, and the
// icons and styles from it.
func setTestTheme() {
	initTheme(deriveTokens(fixture("xterm-dark"), colorprofile.TrueColor))
	initIcons()
	initStyles()
}

// fullRun reports whether every test ran, so that a command no test matched is
// a registry error and not a filtered run.
func fullRun() bool {
	for _, f := range []string{"test.run", "test.skip"} {
		if fl := flag.Lookup(f); fl != nil && fl.Value.String() != "" {
			return false
		}
	}
	return true
}

func TestToolCategoryColorsActive(t *testing.T) {
	// After initTheme, category colors must be distinct from the dim default.
	if ColorToolBash == ColorTextDim {
		t.Error("ColorToolBash should not be the dim default")
	}
	if ColorToolRead == ColorTextDim {
		t.Error("ColorToolRead should not be the dim default")
	}
}

func TestGenericToolBodyReadableResult(t *testing.T) {
	m := bareTv() // jsonHL is nil → non-JSON path
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "UnknownTool",
		ToolInput: `{"x":1}`, Result: "plain non-json result line",
	}
	out := m.toolBody(it, 60)
	if !strings.Contains(out, "Input") {
		t.Errorf("missing Input label:\n%s", out)
	}
	if !strings.Contains(out, "Result") {
		t.Errorf("missing Result label:\n%s", out)
	}
	if !strings.Contains(out, "plain non-json result line") {
		t.Errorf("result content lost:\n%s", out)
	}
}

func TestGenericToolBodyError(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "UnknownTool",
		Result: "boom", ResultIsError: true,
	}
	out := m.toolBody(it, 60)
	if !strings.Contains(out, "Error") {
		t.Errorf("error result should use Error label:\n%s", out)
	}
}

func TestEditToolDetailShowsDiff(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "Edit",
		ToolInput: `{"file_path":"a.go","old_string":"foo","new_string":"bar"}`,
		Result:    "ok",
	}
	out := m.toolBody(it, 60)
	if !strings.Contains(out, "foo") || !strings.Contains(out, "bar") {
		t.Errorf("edit diff should show old/new:\n%s", out)
	}
}

func TestBashDetail(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "Bash",
		ToolInput: `{"command":"ls -la","description":"list files"}`,
		Result:    "total 5\nfile.go",
	}
	out := m.toolBody(it, 60)
	if !strings.Contains(out, "$ ls -la") {
		t.Errorf("missing command line:\n%s", out)
	}
	if !strings.Contains(out, "list files") {
		t.Errorf("missing description:\n%s", out)
	}
	if !strings.Contains(out, "file.go") {
		t.Errorf("missing result:\n%s", out)
	}
}

func TestExecCommandDetail(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "exec_command",
		ToolInput: `{"cmd":"pwd","workdir":"/repo","yield_time_ms":1000,"max_output_tokens":2000}`,
		Result:    "Chunk ID: abc123\nWall time: 0.0100 seconds\nProcess exited with code 0\nOriginal token count: 5\nOutput:\n/repo\n",
	}
	out := m.toolBody(it, 60)
	for _, want := range []string{
		"# /repo", "$ pwd", "yield 1000ms", "max 2000 tokens",
		"Chunk ID", "abc123", "Wall time", "0.0100 seconds", "Process exited with code 0", "Original token count", "5", "/repo",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
}

func TestExecCommandDetailOutputColonNotSplit(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "exec_command",
		ToolInput: `{"cmd":"foo --help"}`,
		Result:    "Chunk ID: abc123\nWall time: 0.0100 seconds\nProcess exited with code 0\nOriginal token count: 5\nOutput:\nusage: foo [-h]\nnote: see docs\n",
	}
	out := m.toolBody(it, 60)
	if !strings.Contains(out, "usage: foo [-h]") {
		t.Errorf("output line with a colon should render verbatim:\n%s", out)
	}
	if !strings.Contains(out, "note: see docs") {
		t.Errorf("output line with a colon should render verbatim:\n%s", out)
	}
}

func TestExecCommandDetailInputMissingCommandFallsBackToDump(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "exec_command",
		ToolInput: `{"session_id":"s1","chars":"y\n"}`,
	}
	out := m.toolBody(it, 60)
	for _, want := range []string{`"session_id"`, `"s1"`, `"chars"`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
}

func TestExecCommandDetailNonZeroExit(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "exec_command", ResultIsError: true,
		ToolInput: `{"cmd":"false"}`,
		Result:    "Chunk ID: abc123\nWall time: 0.0100 seconds\nProcess exited with code 1\nOriginal token count: 0\nOutput:\n",
	}
	out := m.toolBody(it, 60)
	if !strings.Contains(out, "Process exited with code 1") {
		t.Errorf("missing exit code line:\n%s", out)
	}
	if !strings.Contains(out, "Error") {
		t.Errorf("non-zero exit should label as Error:\n%s", out)
	}
}

func TestExecCommandDetailNoWorkdirOrLimits(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "exec_command",
		ToolInput: `{"cmd":"echo hi"}`,
		Result:    "hi",
	}
	out := m.toolBody(it, 60)
	if !strings.Contains(out, "$ echo hi") {
		t.Errorf("missing command line:\n%s", out)
	}
	if !strings.Contains(out, "hi") {
		t.Errorf("missing raw result:\n%s", out)
	}
}

func TestRunCommandDetail(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "run_command",
		ToolInput: `{"CommandLine":"git status","Cwd":"/repo","WaitMsBeforeAsync":5000,"toolSummary":"Check status"}`,
		Result:    "Created At: 2026-07-04T22:06:13+06:00\nCompleted At: 2026-07-04T22:06:16+06:00\n\n\t\t\t\tThe command completed successfully.\n\t\t\t\tOutput:\n\t\t\t\tOn branch main\nnothing to commit\n\n",
	}
	out := m.toolBody(it, 60)
	for _, want := range []string{
		"# /repo", "$ git status",
		"Created At", "Completed At", "The command completed successfully.",
		"On branch main", "nothing to commit",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "\t\t\t\t") {
		t.Errorf("scaffolding tab indent should be stripped:\n%s", out)
	}
}

func TestRunCommandDetailOutputColonNotSplit(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "run_command",
		ToolInput: `{"CommandLine":"foo --help","Cwd":"/repo"}`,
		Result:    "Created At: x\n\n\t\t\t\tThe command completed successfully.\n\t\t\t\tOutput:\n\t\t\t\tusage: foo [-h]\nnote: see docs\n",
	}
	out := m.toolBody(it, 60)
	for _, want := range []string{"usage: foo [-h]", "note: see docs"} {
		if !strings.Contains(out, want) {
			t.Errorf("output line with a colon should render verbatim:\n%s", out)
		}
	}
}

func TestRunCommandDetailBackgroundTaskNoOutput(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "run_command",
		ToolInput: `{"CommandLine":"agy --print hi"}`,
		Result:    "Created At: x\nTool is running as a background task with task id: t-1\nTask Description: agy --print hi\n",
	}
	out := m.toolBody(it, 60)
	for _, want := range []string{"$ agy --print hi", "Tool is running as a background task", "t-1", "Task Description"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
}

func TestRunCommandDetailInputMissingCommandFallsBackToDump(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "run_command",
		ToolInput: `{"Cwd":"/repo","WaitMsBeforeAsync":5000}`,
	}
	out := m.toolBody(it, 60)
	for _, want := range []string{`"Cwd"`, `"/repo"`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
}

func TestRunCommandDetailNonZeroExit(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "run_command", ResultIsError: true,
		ToolInput: `{"CommandLine":"false"}`,
		Result:    "Created At: x\n\n\t\t\t\tThe command failed with exit code: 2\n\t\t\t\tOutput:\n\t\t\t\tboom\n",
	}
	out := m.toolBody(it, 60)
	if !strings.Contains(out, "The command failed with exit code") {
		t.Errorf("missing failure line:\n%s", out)
	}
	if !strings.Contains(out, "Error") {
		t.Errorf("error result should label as Error:\n%s", out)
	}
}

func TestReadDetail(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "Read",
		ToolInput: `{"file_path":"/repo/main.go"}`,
		Result:    "     1\tpackage main\n     2\tfunc main(){}",
	}
	out := m.toolBody(it, 60)
	if !strings.Contains(out, "/repo/main.go") {
		t.Errorf("missing file path:\n%s", out)
	}
	if !strings.Contains(out, "package main") {
		t.Errorf("missing file content:\n%s", out)
	}
}

func TestTodoWriteDetail(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "TodoWrite",
		ToolInput: `{"todos":[
			{"content":"do A","status":"completed","activeForm":"doing A"},
			{"content":"do B","status":"in_progress","activeForm":"doing B"},
			{"content":"do C","status":"pending","activeForm":"doing C"}
		]}`,
	}
	out := m.toolBody(it, 60)
	if !strings.Contains(out, Icon.Task.Done.Glyph) {
		t.Errorf("missing done glyph:\n%s", out)
	}
	if !strings.Contains(out, "do A") {
		t.Errorf("missing completed item:\n%s", out)
	}
	if !strings.Contains(out, "doing B") {
		t.Errorf("in-progress should show activeForm:\n%s", out)
	}
	if !strings.Contains(out, "do C") {
		t.Errorf("missing pending item:\n%s", out)
	}
}

func TestTodoWriteAllGlyphs(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "TodoWrite",
		ToolInput: `{"todos":[
			{"content":"a","status":"completed"},
			{"content":"b","status":"in_progress","activeForm":"doing b"},
			{"content":"c","status":"pending"}
		]}`,
	}
	out := m.toolBody(it, 60)
	for _, glyph := range []string{Icon.Task.Done.Glyph, Icon.Task.Active.Glyph, Icon.Task.Pending.Glyph} {
		if !strings.Contains(out, glyph) {
			t.Errorf("todo list missing %q glyph:\n%s", glyph, out)
		}
	}
}

func TestTodoWriteEmptyFallsBackToGeneric(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "TodoWrite",
		ToolInput: `{"todos":[]}`, Result: "updated",
	}
	out := m.toolBody(it, 60)
	if !strings.Contains(out, "Result") || !strings.Contains(out, "updated") {
		t.Errorf("empty todos should fall back to generic body:\n%s", out)
	}
}

func TestUpdatePlanDetail(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "update_plan",
		ToolInput: `{"plan":[
			{"step":"do A","status":"completed"},
			{"step":"do B","status":"in_progress"},
			{"step":"do C","status":"pending"}
		]}`,
	}
	out := m.toolBody(it, 60)
	for _, glyph := range []string{Icon.Task.Done.Glyph, Icon.Task.Active.Glyph, Icon.Task.Pending.Glyph} {
		if !strings.Contains(out, glyph) {
			t.Errorf("plan list missing %q glyph:\n%s", glyph, out)
		}
	}
	for _, step := range []string{"do A", "do B", "do C"} {
		if !strings.Contains(out, step) {
			t.Errorf("missing step %q:\n%s", step, out)
		}
	}
}

func TestUpdatePlanEmptyFallsBackToGeneric(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "update_plan",
		ToolInput: `{"plan":[]}`, Result: "Plan updated",
	}
	out := m.toolBody(it, 60)
	if !strings.Contains(out, "Result") || !strings.Contains(out, "Plan updated") {
		t.Errorf("empty plan should fall back to generic body:\n%s", out)
	}
}

func TestBashOutputUsesGeneric(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "BashOutput",
		ToolInput: `{"bash_id":"123"}`, Result: "streamed output",
	}
	out := m.toolBody(it, 60)
	// Generic layout shows an Input label; the command renderer would not.
	if !strings.Contains(out, "Input") {
		t.Errorf("BashOutput should use the generic Input/Result layout:\n%s", out)
	}
	if strings.Contains(out, "$ ") {
		t.Errorf("BashOutput should not render a command prompt:\n%s", out)
	}
}

func TestGrepDetail(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "Grep",
		ToolInput: `{"pattern":"handler","glob":"*.go","path":"internal"}`,
		Result:    "internal/x.go:10:func handler()",
	}
	out := m.toolBody(it, 60)
	if !strings.Contains(out, `"handler"`) {
		t.Errorf("missing quoted pattern header:\n%s", out)
	}
	if strings.Contains(out, `"pattern"`) {
		t.Errorf("should not show raw JSON input:\n%s", out)
	}
	if !strings.Contains(out, "internal/x.go:10") {
		t.Errorf("missing matches:\n%s", out)
	}
}

func TestGlobDetail(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "Glob",
		ToolInput: `{"pattern":"**/*.go"}`,
		Result:    "a.go\nb.go",
	}
	out := m.toolBody(it, 60)
	if !strings.Contains(out, "**/*.go") || !strings.Contains(out, "a.go") {
		t.Errorf("glob render wrong:\n%s", out)
	}
}

func TestParseAnsweredAnswers(t *testing.T) {
	single := `Your questions have been answered: "Pick a color"="Blue". You can now continue with these answers in mind.`
	got := parseAnsweredAnswers(single, []string{"Pick a color"})
	if got["Pick a color"] != "Blue" {
		t.Errorf("single answer = %q, want Blue (map: %v)", got["Pick a color"], got)
	}

	multi := `Your questions have been answered: "Q one"="A1", "Q two"="A2". You can now continue.`
	got = parseAnsweredAnswers(multi, []string{"Q one", "Q two"})
	if got["Q one"] != "A1" || got["Q two"] != "A2" {
		t.Errorf("multi answers parsed wrong: %v", got)
	}

	if g := parseAnsweredAnswers("no pairs here", []string{"Q one"}); len(g) != 0 {
		t.Errorf("garbage result should parse to empty map, got %v", g)
	}

	// Quotes inside questions and answers (real Claude Code output).
	quoted := "Your questions have been answered: \"What should \"chat about this\" do?\"=\"Interrupt (Recommended)\", " +
		"\"With Esc back to \"back\", how?\"=\"Use `c` (\"chat\" slot)\". You can now continue with these answers in mind."
	got = parseAnsweredAnswers(quoted, []string{`With Esc back to "back", how?`, `What should "chat about this" do?`})
	if got[`What should "chat about this" do?`] != "Interrupt (Recommended)" || got[`With Esc back to "back", how?`] != "Use `c` (\"chat\" slot)" {
		t.Errorf("quoted answers parsed wrong: %q", got)
	}
}

func TestSplitAnswerPicks(t *testing.T) {
	labels := []string{"Red, warm", "Blue", "Green"}
	cases := []struct {
		name   string
		answer string
		multi  bool
		want   []string
	}{
		{"empty", "", true, nil},
		{"single custom with comma", "Yes, but later", false, []string{"Yes, but later"}},
		{"single label with comma", "Red, warm", false, []string{"Red, warm"}},
		{"multi labels", "Blue, Green", true, []string{"Blue", "Green"}},
		{"multi label with comma", "Red, warm, Blue", true, []string{"Red, warm", "Blue"}},
		{"multi exact label", "Red, warm", true, []string{"Red, warm"}},
		{"multi custom with comma", "Blue, my own, choice", true, []string{"Blue", "my own, choice"}},
		{"multi custom between labels", "Blue, a, b, Green", true, []string{"Blue", "a, b", "Green"}},
	}
	for _, c := range cases {
		if got := splitAnswerPicks(c.answer, labels, c.multi); !slices.Equal(got, c.want) {
			t.Errorf("%s: splitAnswerPicks(%q) = %q, want %q", c.name, c.answer, got, c.want)
		}
	}
}

func TestAskUserQuestionDetailSingle(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "AskUserQuestion",
		ToolInput: `{"questions":[{"header":"Color","question":"Pick a color",
			"multiSelect":false,"options":[
				{"label":"Red","description":"warm hue"},
				{"label":"Blue","description":"cool hue"}
			]}]}`,
		Result: `Your questions have been answered: "Pick a color"="Blue". You can now continue.`,
	}
	out := m.toolBody(it, 60)
	if strings.Contains(out, `"questions"`) || strings.Contains(out, `"multiSelect"`) {
		t.Errorf("should not dump raw JSON:\n%s", out)
	}
	for _, want := range []string{"Pick a color", "Red", "Blue", "warm hue", "cool hue"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "◉") {
		t.Errorf("chosen single-select option should show a filled radio:\n%s", out)
	}
}

func TestAskUserQuestionDetailSingleWithComma(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "AskUserQuestion",
		ToolInput: `{"questions":[{"question":"Ship now?","multiSelect":false,
			"options":[{"label":"Yes, but later"},{"label":"No"}]}]}`,
		Result: `Your questions have been answered: "Ship now?"="Yes, but later". You can now continue.`,
	}
	out := ansi.Strip(m.toolBody(it, 60))
	if !strings.Contains(out, "◉ Yes, but later") {
		t.Errorf("label with a comma should be marked chosen:\n%s", out)
	}
	if strings.Contains(out, "Answer:") {
		t.Errorf("label with a comma should not show as custom answers:\n%s", out)
	}
}

func TestAskUserQuestionDetailMultiSelect(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "AskUserQuestion",
		ToolInput: `{"questions":[{"header":"Toppings","question":"Choose toppings",
			"multiSelect":true,"options":[
				{"label":"Cheese"},{"label":"Olives"},{"label":"Onions"}
			]}]}`,
		Result: `Your questions have been answered: "Choose toppings"="Cheese, Olives". Continue.`,
	}
	out := m.toolBody(it, 60)
	if !strings.Contains(out, "[x]") {
		t.Errorf("selected multi options should show [x]:\n%s", out)
	}
	if !strings.Contains(out, "[ ]") {
		t.Errorf("unselected multi options should show [ ]:\n%s", out)
	}
}

func TestAskUserQuestionDetailCustomAnswer(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "AskUserQuestion",
		ToolInput: `{"questions":[{"header":"Color","question":"Pick a color",
			"multiSelect":false,"options":[{"label":"Red"},{"label":"Blue"}]}]}`,
		Result: `Your questions have been answered: "Pick a color"="Chartreuse". Continue.`,
	}
	out := m.toolBody(it, 60)
	if !strings.Contains(out, "Chartreuse") {
		t.Errorf("custom answer not matching an option should appear as a fallback line:\n%s", out)
	}
}

func TestQuestionDetailOpenCode(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "question",
		ToolInput: `{"questions":[{"header":"Storage","question":"Where should it be stored?",
			"options":[
				{"label":"In the sealed token","description":"cleaner migration"},
				{"label":"App credential only","description":"no token change"}
			]}]}`,
		Result: `User has answered your questions: "Where should it be stored?"="In the sealed token". You can now continue.`,
	}
	out := m.toolBody(it, 60)
	if strings.Contains(out, `"questions"`) || strings.Contains(out, `"options"`) {
		t.Errorf("should not dump raw JSON:\n%s", out)
	}
	for _, want := range []string{"OpenCode is asking", "Where should it be stored?", "In the sealed token", "App credential only", "cleaner migration"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "◉") {
		t.Errorf("chosen option should show a filled radio:\n%s", out)
	}
}

func TestQuestionDetailOpenCodeMultiple(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "question",
		ToolInput: `{"questions":[{"header":"Areas","question":"Which areas?","multiple":true,
			"options":[{"label":"Docs"},{"label":"Tests"},{"label":"CI"}]}]}`,
		Result: `User has answered your questions: "Which areas?"="Docs, CI". You can now continue.`,
	}
	out := ansi.Strip(m.toolBody(it, 60))
	if !strings.Contains(out, "[x] Docs") || !strings.Contains(out, "[ ] Tests") || !strings.Contains(out, "[x] CI") {
		t.Errorf("multiple answer should check Docs and CI:\n%s", out)
	}
	if strings.Contains(out, "Answer:") {
		t.Errorf("multiple answer should not show a custom answer:\n%s", out)
	}
}

func TestAskUserQuestionDetailEmptyFallsBackToGeneric(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "AskUserQuestion",
		ToolInput: `{"questions":[]}`, Result: "updated",
	}
	out := m.toolBody(it, 60)
	if !strings.Contains(out, "Result") || !strings.Contains(out, "updated") {
		t.Errorf("no questions should fall back to generic body:\n%s", out)
	}
}

func TestWebDetail(t *testing.T) {
	m := bareTv()
	fetch := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "WebFetch",
		ToolInput: `{"url":"https://example.com","prompt":"summarize"}`,
		Result:    "the page says hi",
	}
	out := m.toolBody(fetch, 60)
	if !strings.Contains(out, "https://example.com") {
		t.Errorf("missing url:\n%s", out)
	}
	if !strings.Contains(out, "the page says hi") {
		t.Errorf("missing result:\n%s", out)
	}
	if strings.Contains(out, `"url"`) {
		t.Errorf("should not show raw JSON input:\n%s", out)
	}

	search := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "WebSearch",
		ToolInput: `{"query":"golang lipgloss"}`,
		Result:    "result list",
	}
	out = m.toolBody(search, 60)
	if !strings.Contains(out, "golang lipgloss") {
		t.Errorf("missing query:\n%s", out)
	}
}

func TestOpenCodeEditDetailShowsDiff(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "edit",
		ToolInput: `{"path":"a.go","oldString":"foo","newString":"bar"}`,
		Result:    "Edited a.go (1 replacement)",
	}
	out := m.toolBody(it, 60)
	if !strings.Contains(out, "foo") || !strings.Contains(out, "bar") {
		t.Errorf("opencode edit diff should show old/new:\n%s", out)
	}
	if !strings.Contains(out, "a.go") {
		t.Errorf("opencode edit should show the path:\n%s", out)
	}
}

func TestOpenCodeWriteDetailShowsContent(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "write",
		ToolInput: `{"filePath":"/x.go","content":"package x\nfunc f(){}"}`,
		Result:    "Wrote file successfully.",
	}
	out := ansi.Strip(m.toolBody(it, 60))
	if !strings.Contains(out, "package x") || !strings.Contains(out, "/x.go") {
		t.Errorf("opencode write should show path and content:\n%s", out)
	}
}

func TestOpenCodeReadDetailUsesPath(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "read",
		ToolInput: `{"path":"/repo/main.go"}`,
		Result:    "package main",
	}
	out := m.toolBody(it, 60)
	if !strings.Contains(out, "/repo/main.go") || !strings.Contains(out, "package main") {
		t.Errorf("opencode read should show path and content:\n%s", out)
	}
}

func TestOpenCodeBashAndShellDetail(t *testing.T) {
	m := bareTv()
	for _, name := range []string{"bash", "shell"} {
		it := transcript.Entry{
			Kind: transcript.EntryTool, ToolName: name,
			ToolInput: `{"command":"ls -la","description":"list"}`,
			Result:    "file.go",
		}
		out := m.toolBody(it, 60)
		if !strings.Contains(out, "$ ls -la") || !strings.Contains(out, "file.go") {
			t.Errorf("opencode %s should render the command and result:\n%s", name, out)
		}
	}
}

func TestOpenCodeGrepDetailUsesInclude(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "grep",
		ToolInput: `{"pattern":"handler","include":"*.go"}`,
		Result:    "x.go:1:func handler()",
	}
	out := m.toolBody(it, 60)
	if !strings.Contains(out, `"handler"`) || !strings.Contains(out, "*.go") {
		t.Errorf("opencode grep should show pattern and include scope:\n%s", out)
	}
	if strings.Contains(out, `"pattern"`) {
		t.Errorf("should not dump raw JSON:\n%s", out)
	}
}

func TestOpenCodeTodoWriteDetail(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "todowrite",
		ToolInput: `{"todos":[
			{"content":"do A","status":"completed","priority":"high"},
			{"content":"do B","status":"pending","priority":"low"}
		]}`,
	}
	out := m.toolBody(it, 60)
	if !strings.Contains(out, Icon.Task.Done.Glyph) || !strings.Contains(out, "do A") {
		t.Errorf("opencode todowrite should render the list:\n%s", out)
	}
}

func TestOpenCodeExecuteDetail(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "execute",
		ToolInput: `{"code":"print(1+1)"}`,
		Result:    "2",
	}
	out := m.toolBody(it, 60)
	if !strings.Contains(out, "print(1+1)") || !strings.Contains(out, "2") {
		t.Errorf("opencode execute should show code and result:\n%s", out)
	}
	if strings.Contains(out, "$ ") {
		t.Errorf("execute is code, not a shell command; no $ prompt:\n%s", out)
	}
}

func TestOpenCodeWebDetail(t *testing.T) {
	m := bareTv()
	fetch := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "webfetch",
		ToolInput: `{"url":"https://example.com","format":"markdown"}`, Result: "page body",
	}
	if out := m.toolBody(fetch, 60); !strings.Contains(out, "https://example.com") || !strings.Contains(out, "page body") {
		t.Errorf("opencode webfetch should show url and result:\n%s", out)
	}
	search := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "websearch",
		ToolInput: `{"query":"golang lipgloss"}`, Result: "result list",
	}
	if out := m.toolBody(search, 60); !strings.Contains(out, "golang lipgloss") {
		t.Errorf("opencode websearch should show the query:\n%s", out)
	}
}

func TestOpenCodeSkillDetailShowsIDNotXML(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "skill",
		ToolInput: `{"id":"my-skill"}`,
		Result:    "<skill_content>a huge blob of xml</skill_content>",
	}
	out := m.toolBody(it, 60)
	if !strings.Contains(out, "my-skill") {
		t.Errorf("opencode skill should show the id:\n%s", out)
	}
	if strings.Contains(out, "huge blob of xml") {
		t.Errorf("opencode skill should not dump the XML result:\n%s", out)
	}
}

func TestOpenCodeTaskDetailShowsDescriptor(t *testing.T) {
	m := bareTv()
	for _, in := range []string{
		`{"subagent_type":"researcher","description":"find X","prompt":"do the thing"}`,
		`{"agent":"researcher","description":"find X","prompt":"do the thing"}`,
	} {
		it := transcript.Entry{Kind: transcript.EntryTool, ToolName: "task", ToolInput: in}
		out := m.toolBody(it, 60)
		for _, want := range []string{"researcher", "find X", "do the thing"} {
			if !strings.Contains(out, want) {
				t.Errorf("opencode task should show %q:\n%s", want, out)
			}
		}
	}
}

func TestWaitAgentDetailShowsNicknameAndStatus(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "wait_agent",
		ToolInput: `{"targets":["019f278e-50a5-7f83-91f2-c30e8ac18e19"],"timeout_ms":30000}`,
		Result:    `{"status":{"019f278e-50a5-7f83-91f2-c30e8ac18e19":{"completed":"role=subagent, result=ok"}}}`,
		Subagents: []transcript.Subagent{
			{ID: "019f278e-50a5-7f83-91f2-c30e8ac18e19", Name: "Volta"},
		},
	}
	out := m.toolBody(it, 60)
	if !strings.Contains(out, "Volta") {
		t.Errorf("expected nickname in output, got:\n%s", out)
	}
	if strings.Contains(out, "019f278e") {
		t.Errorf("raw agent id should not leak when nickname is known:\n%s", out)
	}
	if !strings.Contains(out, "completed") {
		t.Errorf("expected status state in output, got:\n%s", out)
	}
	if !strings.Contains(out, "role=subagent, result=ok") {
		t.Errorf("expected the agent's message in output, got:\n%s", out)
	}
	if !strings.Contains(out, "timeout 30000ms") {
		t.Errorf("expected timeout in output, got:\n%s", out)
	}
}

func TestWaitAgentDetailFallsBackToRawIDWithoutNickname(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "wait_agent",
		ToolInput: `{"targets":["agent-xyz"]}`,
		Result:    `{"status":{"agent-xyz":{"running":"still working"}}}`,
	}
	out := m.toolBody(it, 60)
	if !strings.Contains(out, "agent-xyz") {
		t.Errorf("expected raw id fallback when no nickname known, got:\n%s", out)
	}
}

func TestCloseAgentDetailShowsNicknameAndStatus(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "close_agent",
		ToolInput: `{"target":"019f278e-50a5-7f83-91f2-c30e8ac18e19"}`,
		Result:    `{"previous_status":{"completed":"all done here"}}`,
		Subagents: []transcript.Subagent{
			{ID: "019f278e-50a5-7f83-91f2-c30e8ac18e19", Name: "Volta"},
		},
	}
	out := m.toolBody(it, 60)
	if !strings.Contains(out, "Volta") {
		t.Errorf("expected nickname in output, got:\n%s", out)
	}
	if strings.Contains(out, "019f278e") {
		t.Errorf("raw agent id should not leak when nickname is known:\n%s", out)
	}
	if !strings.Contains(out, "all done here") {
		t.Errorf("expected the agent's message in output, got:\n%s", out)
	}
}
