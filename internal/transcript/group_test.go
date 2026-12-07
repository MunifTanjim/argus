package transcript

import (
	"encoding/json"
	"reflect"
	"testing"
)

func grpTool(name, preview string) Entry {
	return Entry{ID: "t-" + name, Kind: EntryTool, ToolName: name, InputPreview: preview}
}

func grpFailed(e Entry) Entry { e.ResultIsError = true; return e }

var grpThinking = Entry{ID: "th", Kind: EntryThinking, Text: "hmm"}

func grpThought(ms int64) Entry {
	e := grpThinking
	e.DurationMs = ms
	return e
}

func grpGit(op GitOp) Entry {
	e := grpTool("Bash", "")
	e.GitOp = &op
	return e
}

func grpSummaryOf(members []Entry, agent string) string {
	s := summarize(members, agent)
	return s.Summary
}

func TestSummaryMatchesApp(t *testing.T) {
	created := GitOp{Kind: "pr", Number: 142, Action: "created"}
	cases := []struct {
		name    string
		members []Entry
		agent   string
		want    string
	}{
		{"read one", []Entry{grpTool("Read", "/src/auth.dart")}, "claude", "Read auth.dart"},
		{"read many", []Entry{grpTool("Read", "a"), grpTool("Read", "b")}, "claude", "Read 2 files"},
		{"grep", []Entry{grpTool("Grep", "token")}, "claude", "Searched"},
		{"grep glob", []Entry{grpTool("Grep", ""), grpTool("Glob", ""), grpTool("Grep", "")}, "claude", "Searched 3×"},
		{"edit one", []Entry{grpTool("Edit", "lib/a.dart")}, "claude", "Edited a.dart"},
		{"edit write", []Entry{grpTool("Edit", "a"), grpTool("Write", "b")}, "claude", "Edited 2 files"},
		{"bash one", []Entry{grpTool("Bash", "flutter test")}, "claude", "Ran flutter test"},
		{"bash many", []Entry{grpTool("Bash", ""), grpTool("Bash", "")}, "claude", "Ran 2 commands"},
		{"codex", []Entry{grpTool("exec_command", "ls")}, "codex", "Ran ls"},
		{"web one", []Entry{grpTool("WebFetch", "")}, "claude", "Used the web"},
		{"web many", []Entry{grpTool("WebFetch", ""), grpTool("WebSearch", "")}, "claude", "Used the web 2×"},
		{"todo", []Entry{grpTool("TodoWrite", ""), grpTool("TodoWrite", "")}, "claude", "Updated tasks"},
		{"skill", []Entry{{ID: "s", Kind: EntrySkill, ToolName: "Skill", InputPreview: "pdf"}}, "claude", "Used skill pdf"},
		{"subagent", []Entry{{ID: "w", Kind: EntrySubagent, ToolName: "wait_agent"}}, "codex", "Managed subagents"},
		{"mcp", []Entry{grpTool("mcp__x__do_thing", "")}, "claude", "Used x › do_thing"},
		{"unregistered one", []Entry{grpTool("ZZSolo", "")}, "claude", "Used ZZSolo"},
		{"unregistered two", []Entry{grpTool("ZZAlpha", ""), grpTool("ZZBeta", "")}, "claude", "Used 2 other tools"},
		{"thinking alone", []Entry{grpThinking}, "claude", "Thought"},
		{"thinking twice", []Entry{grpThinking, grpThinking}, "claude", "Thought 2×"},
		{"thinking time adds up", []Entry{grpThought(30_000), grpThought(12_400)}, "claude", "Thought for 42s"},
		{"thinking time leads", []Entry{grpTool("Read", "a.dart"), grpThought(65_000), grpTool("Bash", "ls")}, "claude", "Thought for 1m 5s, read a.dart, ran ls"},
		{"thinking time before git", []Entry{grpThought(300), grpGit(created)}, "claude", "Thought for 1s, created PR #142"},
		{"thinking time partly known", []Entry{grpThinking, grpThought(2_000)}, "claude", "Thought for 2s"},
		{"thinking time in hours", []Entry{grpThought(3_725_000)}, "claude", "Thought for 1h 2m"},
		{"thinking leads", []Entry{grpThinking, grpTool("Read", "a.dart"), grpThinking}, "claude", "Read a.dart"},
		{"first-run order", []Entry{grpTool("Bash", "make"), grpTool("Read", "x"), grpTool("Bash", "make test")}, "claude", "Ran 2 commands, read x"},
		{"many kinds", []Entry{grpTool("Read", "a"), grpTool("Grep", ""), grpTool("Edit", "b"), grpTool("Bash", "c"), grpTool("WebFetch", ""), grpTool("TodoWrite", "")}, "claude", "Read a, searched, edited b, ran c, used the web, updated tasks"},
		{"failed counted", []Entry{grpFailed(grpTool("Bash", "flutter test")), grpTool("Read", "a"), grpFailed(grpTool("Bash", "make"))}, "claude", "Ran 2 commands, read a, 2 failed"},
		{"long command", []Entry{grpTool("Bash", "flutter test --tags golden --update-goldens")}, "claude", "Ran flutter test --tags golden --update-goldens"},
		{"no preview read", []Entry{grpTool("Read", "")}, "claude", "Read a file"},
		{"no preview edit", []Entry{grpTool("Edit", "")}, "claude", "Edited a file"},
		{"no preview bash", []Entry{grpTool("Bash", "")}, "claude", "Ran a command"},
		{"no preview skill", []Entry{{ID: "s", Kind: EntrySkill, ToolName: "Skill"}}, "claude", "Used a skill"},
		{"claude bash description", []Entry{grpTool("Bash", "Run the Flutter tests: flutter test")}, "claude", "Ran flutter test"},
		{"claude read line count", []Entry{grpTool("Read", "lib/auth.dart - 120 lines")}, "claude", "Read auth.dart"},
		{"claude edit line count", []Entry{grpTool("Edit", "ui/auth.dart - 3 -> 5 lines")}, "claude", "Edited auth.dart"},
		{"antigravity read", []Entry{grpTool("view_file", "View a.go")}, "antigravity", "Read a file"},
		{"antigravity run", []Entry{grpTool("run_command", "Run tests")}, "antigravity", "Ran a command"},
		{"edit files once", []Entry{grpTool("Edit", "ui/auth.dart - 1 line"), grpTool("Edit", "ui/auth.dart - 3 lines"), grpTool("Edit", "ui/auth.dart - 2 lines")}, "claude", "Edited auth.dart"},
		{"read files once", []Entry{grpTool("Read", "a.dart"), grpTool("Read", "b.dart"), grpTool("Read", "a.dart")}, "claude", "Read 2 files"},
		{"empty tool name", []Entry{grpTool("", "")}, "claude", "Used a tool"},
		{"git created", []Entry{grpGit(created), grpTool("Bash", "ls")}, "claude", "Created PR #142, ran ls"},
		{"git only", []Entry{grpGit(created)}, "claude", "Created PR #142"},
		{"git edited", []Entry{grpGit(GitOp{Kind: "pr", Number: 139, Action: "edited"})}, "claude", "Edited PR #139"},
		{"git existing", []Entry{grpGit(GitOp{Kind: "pr", Number: 143, Action: "existing"})}, "claude", "PR #143 already open"},
		{"git push", []Entry{grpGit(GitOp{Kind: "push", Branch: "fix/app-a"})}, "claude", "Pushed fix/app-a"},
		{"git twice", []Entry{grpGit(created), grpGit(created)}, "claude", "Created PR #142"},
		{"git unknown action", []Entry{grpGit(GitOp{Kind: "pr", Number: 1, Action: "merged"})}, "claude", "Ran a command"},
		{"git empty push", []Entry{grpGit(GitOp{Kind: "push"})}, "claude", "Ran a command"},
		{"words thinking", []Entry{grpThinking, grpGit(created), grpTool("Bash", "")}, "claude", "Created PR #142, ran a command"},
		{"words failed", []Entry{grpGit(created), grpFailed(grpTool("Bash", ""))}, "claude", "Created PR #142, ran a command, 1 failed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := grpSummaryOf(c.members, c.agent); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestThinkingDuration(t *testing.T) {
	g := summarize([]Entry{grpThought(30_000), grpTool("Read", "a"), grpThinking, grpThought(12_400)}, "claude")
	if g.ThinkingDuration != 42_400 {
		t.Errorf("ThinkingDuration = %d, want 42400", g.ThinkingDuration)
	}
	if g := summarize([]Entry{grpThinking, grpTool("Read", "a")}, "claude"); g.ThinkingDuration != 0 {
		t.Errorf("unknown time = %d, want 0", g.ThinkingDuration)
	}
}

func TestCountByKindOrder(t *testing.T) {
	g := summarize([]Entry{grpThinking, grpTool("Read", "a"), grpTool("Bash", "make"), grpFailed(grpTool("Read", "a"))}, "claude")
	want := []KindCount{{"thinking", 1}, {"read", 2}, {"bash", 1}, {"failed", 1}}
	if !reflect.DeepEqual(g.CountByKind, want) {
		t.Errorf("got %v, want %v", g.CountByKind, want)
	}
}

func TestGroupKinds(t *testing.T) {
	g := summarize([]Entry{
		grpTool("Grep", ""), grpTool("Glob", ""), grpTool("Write", "a"), grpTool("WebFetch", ""), grpTool("TodoWrite", ""),
		{ID: "s", Kind: EntrySkill, ToolName: "Skill"},
		{ID: "w", Kind: EntrySubagent, ToolName: "wait_agent"},
		grpTool("ZZ", ""),
	}, "claude")
	want := []KindCount{{"search", 2}, {"edit", 1}, {"web", 1}, {"todo", 1}, {"skill", 1}, {"task", 1}, {"other", 1}}
	if !reflect.DeepEqual(g.CountByKind, want) {
		t.Errorf("got %v, want %v", g.CountByKind, want)
	}
}

func TestKindCountJSON(t *testing.T) {
	k := KindCount{"read", 2}
	b, err := json.Marshal(k)
	if err != nil || string(b) != `["read",2]` {
		t.Fatalf("got %s, %v", b, err)
	}
	var back KindCount
	if err := json.Unmarshal(b, &back); err != nil || back != k {
		t.Fatalf("got %v, %v", back, err)
	}
}

func TestGroupRoundTripsThroughEntryJSON(t *testing.T) {
	es := MarkGroups([]Entry{grpTool("Read", "a")}, "claude")
	b, err := json.Marshal(es[0])
	if err != nil {
		t.Fatal(err)
	}
	var back Entry
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back.Group, es[0].Group) || back.Group == nil {
		t.Errorf("got %+v, want %+v", back.Group, es[0].Group)
	}
}

func grpSpawn() Entry {
	return Entry{ID: "sp", Kind: EntrySubagent, ToolName: "spawn_agent", Subagents: []Subagent{{ID: "x"}}}
}

func grpWorkflow() Entry {
	e := grpTool("Workflow", "")
	e.ID = "wf"
	e.Workflow = &WorkflowRef{RunID: "r"}
	return e
}

func TestMarkGroupsSplits(t *testing.T) {
	in := []Entry{
		{ID: "x", Kind: EntryText}, grpThinking, grpTool("Read", "a"), grpTool("Bash", "b"),
		{ID: "y", Kind: EntryText}, grpSpawn(), grpTool("Read", "c"), grpWorkflow(),
	}
	out := MarkGroups(in, "codex")
	for i, e := range out {
		switch i {
		case 3:
			if e.Group == nil || e.Group.Count != 3 {
				t.Errorf("[3] group = %+v", e.Group)
			}
		case 6:
			if e.Group == nil || e.Group.Count != 1 {
				t.Errorf("[6] group = %+v", e.Group)
			}
		default:
			if e.Group != nil {
				t.Errorf("[%d] has group %+v", i, e.Group)
			}
		}
	}
}

func TestMarkGroupsMovesToNewLast(t *testing.T) {
	t1, t2, t3 := grpTool("Read", "a"), grpTool("Read", "b"), grpTool("Read", "c")
	first := MarkGroups([]Entry{t1, t2}, "claude")
	second := MarkGroups(append(first, t3), "claude")
	if second[1].Group != nil {
		t.Errorf("t2 keeps group %+v", second[1].Group)
	}
	if second[2].Group == nil || second[2].Group.Count != 3 {
		t.Errorf("t3 group = %+v", second[2].Group)
	}
}

func TestMarkGroupsDoesNotMutateInput(t *testing.T) {
	stale := &Group{Summary: "stale", Count: 9}
	a, b := grpTool("Read", "a"), grpTool("Read", "b")
	a.Group = stale
	sub := grpSpawn()
	sub.Subagents[0].Trace = []Entry{grpThinking, grpTool("Read", "z")}
	in := []Entry{a, b, sub}
	MarkGroups(in, "claude")
	if in[0].Group != stale || in[1].Group != nil || in[2].Subagents[0].Trace[1].Group != nil {
		t.Error("input mutated")
	}
}

func TestMarkGroupsInTrace(t *testing.T) {
	sub := grpSpawn()
	sub.Subagents[0].Trace = []Entry{grpThinking, grpTool("Read", "z")}
	out := MarkGroups([]Entry{sub}, "claude")
	tr := out[0].Subagents[0].Trace
	if tr[1].Group == nil || tr[1].Group.Count != 2 || tr[0].Group != nil {
		t.Errorf("trace groups = %+v / %+v", tr[0].Group, tr[1].Group)
	}
}

func TestTaskOutputAndStopAreShellWork(t *testing.T) {
	members := []Entry{grpTool("TaskOutput", ""), grpTool("TaskStop", "")}
	g := summarize(members, "claude")
	if g.Summary != "Ran 2 commands" {
		t.Errorf("summary = %q", g.Summary)
	}
	if want := []KindCount{{"bash", 2}}; !reflect.DeepEqual(g.CountByKind, want) {
		t.Errorf("got %v, want %v", g.CountByKind, want)
	}
	out := MarkGroups(members, "claude")
	if got := out[1].Group; got == nil || got.Summary != "Ran 2 commands" || !reflect.DeepEqual(got.CountByKind, []KindCount{{"bash", 2}}) {
		t.Errorf("marked group = %+v", got)
	}
}

func TestCountByKindMirrorsApp(t *testing.T) {
	g := summarize([]Entry{
		grpThinking,
		grpTool("Read", "a"),
		grpTool("Grep", ""),
		grpTool("Glob", ""),
		grpTool("Read", "a"),
		grpFailed(grpTool("Bash", "make")),
		grpThinking,
	}, "claude")
	want := []KindCount{{"thinking", 2}, {"read", 2}, {"search", 2}, {"bash", 1}, {"failed", 1}}
	if !reflect.DeepEqual(g.CountByKind, want) {
		t.Errorf("got %v, want %v", g.CountByKind, want)
	}
	if g.Count != 7 {
		t.Errorf("count = %d", g.Count)
	}

	git := summarize([]Entry{grpGit(GitOp{Kind: "pr", Number: 142, Action: "created"}), grpTool("Bash", "ls")}, "claude")
	if want := []KindCount{{"bash", 2}}; !reflect.DeepEqual(git.CountByKind, want) {
		t.Errorf("git: got %v, want %v", git.CountByKind, want)
	}
}

func TestMarkGroupsEmpty(t *testing.T) {
	if got := MarkGroups(nil, "claude"); got != nil {
		t.Errorf("nil became %v", got)
	}
	in := []Entry{}
	if got := MarkGroups(in, "claude"); got == nil || len(got) != 0 {
		t.Errorf("empty became %v", got)
	}
}

func grpSummaryOne(e Entry) string { return grpSummaryOf([]Entry{e}, "claude") }
