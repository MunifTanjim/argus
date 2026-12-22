package parser

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const (
	wfRoot  = "testdata/workflow-parent.jsonl"
	wfRunID = "wf_fd74c488-8d1"
	wfAgent = "a684b9c31f9c90f4a"
)

func TestReadWorkflowRunJournal(t *testing.T) {
	run, ok, err := ReadWorkflowRun(wfRoot, wfRunID, false)
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	if len(run.Phases) != 1 || run.Phases[0].Title != "Review" {
		t.Fatalf("phases = %+v", run.Phases)
	}
	agents := run.Phases[0].Agents
	if len(agents) != 7 {
		t.Fatalf("agents = %d", len(agents))
	}
	if agents[0].ID != wfAgent || agents[0].Label != "review:pkg" || agents[0].State != "done" {
		t.Errorf("first = %+v", agents[0])
	}
	if last := agents[6]; last.Label != "review:app" || last.State != "running" {
		t.Errorf("last = %+v", last)
	}
}

func TestReadWorkflowRunEndedMarksFailed(t *testing.T) {
	run, _, _ := ReadWorkflowRun(wfRoot, wfRunID, true)
	agents := run.Phases[0].Agents
	for i, a := range agents[:6] {
		if a.State != "done" {
			t.Errorf("agent %d = %+v", i, a)
		}
	}
	if agents[6].State != "failed" {
		t.Errorf("last = %+v", agents[6])
	}
}

func TestReadWorkflowRunSummaryReplacesJournal(t *testing.T) {
	run, ok, err := ReadWorkflowRun(wfRoot, "wf_done-1", false)
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	if len(run.Phases) != 2 {
		t.Fatalf("run = %+v", run)
	}
	if run.Phases[0].Title != "Plan" || len(run.Phases[0].Agents) != 1 {
		t.Errorf("plan = %+v", run.Phases[0])
	}
	build := run.Phases[1]
	if build.Title != "Build" || len(build.Agents) != 2 ||
		build.Agents[0] != (WorkflowRunAgent{ID: "abuild1", Label: "build:a", State: "done"}) ||
		build.Agents[1].State != "failed" {
		t.Errorf("build = %+v", build)
	}
}

func TestMapSummaryState(t *testing.T) {
	for in, want := range map[string]string{
		"done": "done", "running": "running", "queued": "queued", "pending": "queued",
		"failed": "failed", "error": "failed", "weird": "weird",
	} {
		if got := mapSummaryState(in); got != want {
			t.Errorf("%s -> %s, want %s", in, got, want)
		}
	}
}

func TestReadWorkflowRunMissing(t *testing.T) {
	_, ok, err := ReadWorkflowRun(wfRoot, "wf_nope", false)
	if ok || err != nil {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
}

func TestReadWorkflowRunIgnoresUnknownEvents(t *testing.T) {
	base, _, _ := ReadWorkflowRun(wfRoot, wfRunID, false)
	orig, err := os.ReadFile("testdata/workflow-parent/subagents/workflows/" + wfRunID + "/journal.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	noisy := "{\"type\":\"mystery\"}\n{\"type\":\"mystery\",\"agentId\":\"x\"}\nnot json\n" + string(orig)
	f := writeTempFile(t, noisy)
	defer f.Close()
	got, err := readWorkflowJournal(f, false)
	if err != nil || !reflect.DeepEqual(got, base) {
		t.Fatalf("got=%+v err=%v", got, err)
	}
}

// Claude Code 2.1.332 appends "failed" when an agent fails. A "result" or
// "failed" with an empty agentId names its agent through the key.
func TestReadWorkflowJournalFailedAndKeyed(t *testing.T) {
	journal := `{"type":"launched"}
{"type":"started","key":"k1","agentId":"a1","label":"one","phase":"P"}
{"type":"started","key":"k2","agentId":"a2","label":"two","phase":"P"}
{"type":"started","key":"k3","agentId":"a3","label":"three","phase":"P"}
{"type":"started","key":"k4","agentId":"a4","label":"four","phase":"P"}
{"type":"failed","key":"k1","agentId":"a1"}
{"type":"failed","key":"k2","agentId":""}
{"type":"result","key":"k3","agentId":"","result":"ok"}
{"type":"failed","key":"k9","agentId":""}
`
	f := writeTempFile(t, journal)
	defer f.Close()
	got, err := readWorkflowJournal(f, false)
	if err != nil {
		t.Fatal(err)
	}
	want := WorkflowRun{Phases: []WorkflowRunPhase{{Title: "P", Agents: []WorkflowRunAgent{
		{ID: "a1", Label: "one", State: "failed"},
		{ID: "a2", Label: "two", State: "failed"},
		{ID: "a3", Label: "three", State: "done"},
		{ID: "a4", Label: "four", State: "running"},
	}}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}

func TestSubagentFilePathWorkflowAgent(t *testing.T) {
	p, ok := SubagentFilePath(wfRoot, wfAgent)
	if !ok || !strings.Contains(p, "subagents/workflows/"+wfRunID+"/") {
		t.Fatalf("p=%q ok=%v", p, ok)
	}
	if _, ok := SubagentFilePath(wfRoot, "missing"); ok {
		t.Error("missing agent resolved")
	}
}

func TestWorkflowAgentTraces(t *testing.T) {
	if ids := WorkflowAgentTraces(wfRoot, wfRunID); !ids[wfAgent] || len(ids) != 1 {
		t.Fatalf("ids=%v", ids)
	}
	if ids := WorkflowAgentTraces(wfRoot, "wf_other"); len(ids) != 0 {
		t.Errorf("agent found under the wrong run: %v", ids)
	}
}

// The cache follows the run directory: an agent file added after a read is
// seen on the next read.
func TestWorkflowAgentTracesSeesNewAgent(t *testing.T) {
	root := filepath.Join(t.TempDir(), "s.jsonl")
	dir := filepath.Join(strings.TrimSuffix(root, ".jsonl"), "subagents", "workflows", "wf_n")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if ids := WorkflowAgentTraces(root, "wf_n"); len(ids) != 0 {
		t.Fatalf("empty run: %v", ids)
	}
	if err := os.WriteFile(filepath.Join(dir, "agent-a1.jsonl"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if ids := WorkflowAgentTraces(root, "wf_n"); !ids["a1"] || len(ids) != 1 {
		t.Errorf("after adding a1: %v", ids)
	}
}

func TestSubagentFilePathWorkflowAgentGlobCharsInRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "p[1]*?", "s.jsonl")
	dir := filepath.Join(strings.TrimSuffix(root, ".jsonl"), "subagents", "workflows", "wf_x")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "agent-a1.jsonl"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if p, ok := SubagentFilePath(root, "a1"); !ok || filepath.Dir(p) != dir {
		t.Fatalf("p=%q ok=%v", p, ok)
	}
}

func TestSpawnDepthWorkflowAgent(t *testing.T) {
	if d := SpawnDepth(wfRoot, wfAgent); d != 1 {
		t.Errorf("depth = %d", d)
	}
}

func writeTempFile(t *testing.T, content string) *os.File {
	t.Helper()
	p := filepath.Join(t.TempDir(), "journal.jsonl")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestReadWorkflowFinal(t *testing.T) {
	if got, err := ReadWorkflowFinal(wfRoot, "wf_done-1"); err != nil || got != "completed" {
		t.Errorf("present: got %q err %v, want completed", got, err)
	}
	if got, err := ReadWorkflowFinal(wfRoot, wfRunID); err != nil || got != "" {
		t.Errorf("journal only: got %q err %v, want empty", got, err)
	}
	if got, err := ReadWorkflowFinal(wfRoot, "wf_nope"); err != nil || got != "" {
		t.Errorf("absent: got %q err %v, want empty", got, err)
	}
}

// writeSummary writes run wf_x's summary JSON under a temp session root.
func writeSummary(t *testing.T, root, body string) {
	t.Helper()
	p := workflowSummaryPath(root, "wf_x")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func summaryJSON(status, agentState string) string {
	return `{"status":"` + status + `","phases":[{"title":"P"}],"workflowProgress":[` +
		`{"type":"workflow_agent","label":"a","phaseTitle":"P","agentId":"a1","state":"` + agentState + `"}]}`
}

// A summary rewritten after it was read is read again: a resumed run can go
// from a terminal status back to running.
func TestReadWorkflowFinalRereadsRewrittenSummary(t *testing.T) {
	root := filepath.Join(t.TempDir(), "s.jsonl")
	steps := []struct{ status, want string }{
		{"running", ""}, {"completed", "completed"}, {"running", ""}, {"failed", "failed"},
	}
	for _, s := range steps {
		writeSummary(t, root, summaryJSON(s.status, "done"))
		if got, err := ReadWorkflowFinal(root, "wf_x"); err != nil || got != s.want {
			t.Fatalf("after writing %q: got %q err %v, want %q", s.status, got, err, s.want)
		}
	}
}

func TestReadWorkflowRunRereadsChangedSummary(t *testing.T) {
	root := filepath.Join(t.TempDir(), "s.jsonl")
	state := func() string {
		t.Helper()
		run, ok, err := ReadWorkflowRun(root, "wf_x", false)
		if err != nil || !ok || len(run.Phases) != 1 || len(run.Phases[0].Agents) != 1 {
			t.Fatalf("run=%+v ok=%v err=%v", run, ok, err)
		}
		return run.Phases[0].Agents[0].State
	}
	writeSummary(t, root, summaryJSON("running", "queued"))
	if s := state(); s != "queued" {
		t.Fatalf("state = %q, want queued", s)
	}
	writeSummary(t, root, summaryJSON("running", "running"))
	if s := state(); s != "running" {
		t.Fatalf("state = %q after the rewrite, want running", s)
	}
}

// Once the run has ended, an agent the summary still lists as running reads
// failed, as it does from the journal.
func TestReadWorkflowRunSummaryEndedMarksRunningFailed(t *testing.T) {
	root := filepath.Join(t.TempDir(), "s.jsonl")
	writeSummary(t, root, summaryJSON("stopped", "running"))
	run, _, err := ReadWorkflowRun(root, "wf_x", true)
	if err != nil || run.Phases[0].Agents[0].State != "failed" {
		t.Fatalf("run=%+v err=%v, want the agent failed", run, err)
	}
	run, _, _ = ReadWorkflowRun(root, "wf_x", false)
	if s := run.Phases[0].Agents[0].State; s != "running" {
		t.Errorf("a running run keeps its running agent, got %q", s)
	}
}

// testStamp is settled unless negative.
type testStamp int

func (s testStamp) settled() bool { return s >= 0 }

func TestStampCacheBounded(t *testing.T) {
	c := newStampCache[testStamp, int](2)
	c.put("a", 1, 10)
	c.put("b", 1, 20)
	c.put("b", 2, 21) // replacing a key does not count toward the bound
	if v, ok := c.get("a", 1); !ok || v != 10 {
		t.Fatalf("a: %v %v", v, ok)
	}
	if _, ok := c.get("b", 1); ok {
		t.Error("a changed stamp must miss")
	}
	c.put("c", 1, 30)
	if len(c.m) > 2 {
		t.Errorf("cache grew past its bound: %d entries", len(c.m))
	}
	if v, ok := c.get("c", 1); !ok || v != 30 {
		t.Errorf("c: %v %v", v, ok)
	}
	c.put("c", -1, 31)
	if _, ok := c.get("c", -1); ok {
		t.Error("a value under an unsettled stamp must not be cached")
	}
}
