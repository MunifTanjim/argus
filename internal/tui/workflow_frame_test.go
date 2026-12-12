package tui

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/transcript"
)

func workflowEntry(ref *transcript.WorkflowRef) transcript.Entry {
	return transcript.Entry{ID: "w", Kind: transcript.EntryTool, ToolName: "Workflow", ToolID: "toolu_w", Workflow: ref}
}

func TestWorkflowEntries(t *testing.T) {
	v := transcript.WorkflowView{
		WorkflowRef: transcript.WorkflowRef{RunID: "wf1", Name: "review", Status: "running"},
		Phases: []transcript.WorkflowPhase{
			{Title: "Scan", Agents: []transcript.WorkflowAgent{
				{ID: "a1", Label: "scan api", State: "done", HasTrace: true},
				{ID: "a2", Label: "scan tui", State: "running"},
			}},
			{Title: "Fix", Agents: []transcript.WorkflowAgent{
				{ID: "a3", Label: "fix", State: "running", HasTrace: true},
			}},
		},
	}
	es := workflowEntries(v)
	if len(es) != 5 {
		t.Fatalf("want 2 headers + 3 agents, got %d: %+v", len(es), es)
	}
	wantAgents := map[int]transcript.WorkflowAgent{1: v.Phases[0].Agents[0], 2: v.Phases[0].Agents[1], 4: v.Phases[1].Agents[0]}
	for i, title := range map[int]string{0: "Scan", 3: "Fix"} {
		if es[i].Kind != transcript.EntryCompact || es[i].Summary != title {
			t.Errorf("entry %d: want phase header %q, got %+v", i, title, es[i])
		}
	}
	for i, a := range wantAgents {
		e := es[i]
		s, ok := soleSubagent(e)
		if !ok || e.ID != a.ID || s.ID != a.ID || s.Name != a.Label || s.Status != a.State || s.HasTrace != a.HasTrace {
			t.Errorf("entry %d: want agent %+v, got %+v", i, a, e)
		}
	}
}

func TestWorkflowEntriesSkipsSoleUntitledPhase(t *testing.T) {
	es := workflowEntries(transcript.WorkflowView{Phases: []transcript.WorkflowPhase{
		{Agents: []transcript.WorkflowAgent{{ID: "a1", Label: "one", State: "running"}}},
	}})
	if len(es) != 1 || es[0].ID != "a1" {
		t.Fatalf("a sole untitled phase needs no header: %+v", es)
	}
}

func TestWorkflowRowDrillable(t *testing.T) {
	if !drillable(workflowEntry(&transcript.WorkflowRef{RunID: "wf1", Status: "running"})) {
		t.Error("a local run with a run id should be drillable")
	}
	for name, ref := range map[string]*transcript.WorkflowRef{
		"no run id": {Status: "running"},
		"remote":    {RunID: "wf1", Status: "running", Remote: true},
		"no ref":    nil,
	} {
		if drillable(workflowEntry(ref)) {
			t.Errorf("%s: should not be drillable", name)
		}
	}
}

func TestWorkflowRowNoProgress(t *testing.T) {
	m := bareTv()
	e := workflowEntry(&transcript.WorkflowRef{RunID: "wf1", Name: "final-review", Status: "running"})
	row := ansi.Strip(m.entryBlock(e, false, false, false, false, 100))
	if strings.Count(row, "\n") != 0 {
		t.Errorf("row should be one line:\n%s", row)
	}
	if !strings.Contains(row, "Workflow") || !strings.Contains(row, "final-review") || !strings.Contains(row, "running") {
		t.Errorf("row should show the name and status: %q", row)
	}
	if strings.Contains(row, "/") {
		t.Errorf("row must not show a progress count: %q", row)
	}
}

func TestWorkflowFrameRefetchOnProgress(t *testing.T) {
	rc := &recordingClient{}
	m := streamModel(rc)
	s := m.sessions["n1:s1"]
	s.Workflows = []session.RunningWorkflow{{RunID: "wf1", Done: 1, Total: 3}, {RunID: "wf2", Done: 0, Total: 2}}
	m.sessions["n1:s1"] = s
	m = resumeInto(m, "n1:s1", workflowEntry(&transcript.WorkflowRef{RunID: "wf1", Name: "review", Status: "running"}))
	m, cmd := upd(m, keyMsg("enter"))
	runCmd(cmd)
	if n := rc.count(api.MethodSessionWorkflow); n != 1 {
		t.Fatalf("enter on the row should fetch the run once, got %d", n)
	}
	if f := trOf(m).transcript.detailStack; len(f) != 1 || f[0].workflowRunID != "wf1" {
		t.Fatalf("enter should push the workflow frame: %+v", f)
	}

	event := func(m model, wfs []session.RunningWorkflow) model {
		s.Workflows = wfs
		m, cmd := upd(m, notificationMsg(sessionEventNote(registry.EventUpdated, s)))
		runCmd(cmd)
		return m
	}
	m = event(m, []session.RunningWorkflow{{RunID: "wf1", Done: 1, Total: 3}, {RunID: "wf2", Done: 1, Total: 2}})
	if n := rc.count(api.MethodSessionWorkflow); n != 1 {
		t.Fatalf("progress on an unrelated run must not refetch, got %d calls", n)
	}
	m = event(m, []session.RunningWorkflow{{RunID: "wf1", Done: 2, Total: 3}, {RunID: "wf2", Done: 1, Total: 2}})
	if n := rc.count(api.MethodSessionWorkflow); n != 2 {
		t.Fatalf("progress on the frame's run should refetch, got %d calls", n)
	}
	event(m, []session.RunningWorkflow{{RunID: "wf2", Done: 1, Total: 2}})
	if n := rc.count(api.MethodSessionWorkflow); n != 3 {
		t.Fatalf("the frame's run ending should refetch, got %d calls", n)
	}
}

func TestWorkflowFrameShowsFetchedView(t *testing.T) {
	m := detailTestModel(workflowEntry(&transcript.WorkflowRef{RunID: "wf1", Status: "running"}))
	m.c.m.width, m.c.m.height = 100, 30
	m.updateMsg(workflowMsg{owner: m.owner(), runID: "wf1", view: transcript.WorkflowView{
		WorkflowRef: transcript.WorkflowRef{RunID: "wf1", Name: "review", Status: "running"},
		Phases: []transcript.WorkflowPhase{{Title: "Scan", Agents: []transcript.WorkflowAgent{
			{ID: "a1", Label: "scan api", State: "done", HasTrace: true},
		}}},
	}})
	f := m.topFrame()
	if got := ansi.Strip(f.detailHeaderText(80)); !strings.Contains(got, "review · running") {
		t.Errorf("header should show name · status, got %q", got)
	}
	lines, _, _ := m.frameLines(f, 100)
	body := ansi.Strip(strings.Join(lines, "\n"))
	for _, want := range []string{"Scan", "scan api", "done"} {
		if !strings.Contains(body, want) {
			t.Errorf("frame should show %q:\n%s", want, body)
		}
	}
}

func TestWorkflowDrillHistoryUsesHistoryMethod(t *testing.T) {
	rc := &recordingClient{}
	mm := withView(testModel(), viewHistoryTranscript)
	mm.client = rc
	m := tvOf(&mm)
	m.history.openNodeID, m.history.openPath, m.history.openAgent = "n1", "/p/sess.jsonl", "claude"
	runCmd(m.drillWorkflow("wf1", "agentX"))
	if rc.count(api.MethodSessionsHistoryWorkflow) != 1 {
		t.Fatalf("history drill should call %s, got %v", api.MethodSessionsHistoryWorkflow, rc.calls)
	}
	p, ok := rc.params[0].(api.HistoryWorkflowParams)
	if !ok || p.RunID != "wf1" || p.AgentID != "agentX" || p.TranscriptPath != "/p/sess.jsonl" || p.Agent != "claude" {
		t.Errorf("history params: %+v", rc.params[0])
	}
}

// liveWorkflowFrame opens run wf1's page, launched from trace agentID, in a
// live session and delivers a view with status.
func liveWorkflowFrame(t *testing.T, rc *recordingClient, agentID, status string) (tview, tea.Cmd) {
	t.Helper()
	m := resumeInto(streamModel(rc), "n1:s1")
	v := tvOf(&m)
	v.drillWorkflow("wf1", agentID)
	cmd := v.updateMsg(workflowMsg{owner: v.owner(), runID: "wf1", agentID: agentID, view: transcript.WorkflowView{
		WorkflowRef: transcript.WorkflowRef{RunID: "wf1", Name: "review", Status: status},
	}})
	return v, cmd
}

func TestWorkflowTraceFramePollsWhileRunning(t *testing.T) {
	rc := &recordingClient{}
	v, cmd := liveWorkflowFrame(t, rc, "agentX", "running")
	token := v.topFrame().workflowTick
	if cmd == nil || token == "" {
		t.Fatalf("a running page opened from a trace should schedule a poll: cmd=%v token=%q", cmd != nil, token)
	}
	runCmd(v.updateMsg(workflowTickMsg{owner: v.owner(), token: token}))
	if n := rc.count(api.MethodSessionWorkflow); n != 1 {
		t.Fatalf("the poll should refetch the run, got %d calls", n)
	}
	if v.updateMsg(workflowTickMsg{owner: v.owner(), token: token}) != nil {
		t.Error("a spent poll token must not refetch again")
	}
}

func TestWorkflowTraceFrameStopsPollingWhenDone(t *testing.T) {
	v, cmd := liveWorkflowFrame(t, &recordingClient{}, "agentX", "completed")
	if cmd != nil || v.topFrame().workflowTick != "" {
		t.Error("a finished run should schedule no poll")
	}
}

func TestWorkflowClosedFrameIgnoresPoll(t *testing.T) {
	rc := &recordingClient{}
	v, _ := liveWorkflowFrame(t, rc, "agentX", "running")
	token := v.topFrame().workflowTick
	v.detailBack()
	if v.updateMsg(workflowTickMsg{owner: v.owner(), token: token}) != nil {
		t.Error("a poll for a closed page must not refetch")
	}
}

// Session.Workflows carries only counts, so a main-session page polls too:
// an agent going from queued to running changes no count.
func TestWorkflowMainFramePollsWhileRunning(t *testing.T) {
	v, cmd := liveWorkflowFrame(t, &recordingClient{}, "", "running")
	if cmd == nil || v.topFrame().workflowTick == "" {
		t.Error("a running main-session page should schedule a poll")
	}
}

func flashCount(v tview) int {
	n := 0
	for _, a := range v.c.actions {
		if a.kind == actFlash {
			n++
		}
	}
	return n
}

// A failed poll (a reconnect, a node restart) must not freeze a running page:
// nothing else refetches a page opened from a trace.
func TestWorkflowFrameKeepsPollingAfterError(t *testing.T) {
	rc := &recordingClient{}
	v, _ := liveWorkflowFrame(t, rc, "agentX", "running")
	errMsg := workflowMsg{owner: v.owner(), runID: "wf1", agentID: "agentX", err: errors.New("disconnected")}
	for i := range 2 {
		prev := v.topFrame().workflowTick
		if v.updateMsg(errMsg) == nil || v.topFrame().workflowTick == "" || v.topFrame().workflowTick == prev {
			t.Fatalf("failure %d: a running page should schedule a new poll", i+1)
		}
	}
	if n := flashCount(v); n != 1 {
		t.Errorf("only the first failure in a row should flash, got %d", n)
	}
	v.updateMsg(workflowMsg{owner: v.owner(), runID: "wf1", agentID: "agentX", view: transcript.WorkflowView{
		WorkflowRef: transcript.WorkflowRef{RunID: "wf1", Status: "running"},
	}})
	v.updateMsg(errMsg)
	if n := flashCount(v); n != 2 {
		t.Errorf("a failure after a success should flash again, got %d", n)
	}
}

func TestWorkflowFramePollsAfterFirstFetchError(t *testing.T) {
	m := resumeInto(streamModel(&recordingClient{}), "n1:s1")
	v := tvOf(&m)
	v.drillWorkflow("wf1", "agentX")
	cmd := v.updateMsg(workflowMsg{owner: v.owner(), runID: "wf1", agentID: "agentX", err: errors.New("timeout")})
	if cmd == nil || v.topFrame().workflowTick == "" {
		t.Error("a page that never loaded should retry")
	}
}

func TestWorkflowFinishedFrameStopsPollingAfterError(t *testing.T) {
	v, _ := liveWorkflowFrame(t, &recordingClient{}, "agentX", "completed")
	cmd := v.updateMsg(workflowMsg{owner: v.owner(), runID: "wf1", agentID: "agentX", err: errors.New("x")})
	if cmd != nil || v.topFrame().workflowTick != "" {
		t.Error("a finished page should not poll after a failed fetch")
	}
}

func TestWorkflowHistoryFrameDoesNotPollAfterError(t *testing.T) {
	mm := withView(testModel(), viewHistoryTranscript)
	mm.client = &recordingClient{}
	v := tvOf(&mm)
	v.history.openNodeID, v.history.openPath, v.history.openAgent = "n1", "/p/sess.jsonl", "claude"
	v.drillWorkflow("wf1", "")
	if v.updateMsg(workflowMsg{owner: v.owner(), runID: "wf1", err: errors.New("x")}) != nil {
		t.Error("a history page should not poll")
	}
}

func TestWorkflowEntriesQueuedAgentIDsUnique(t *testing.T) {
	es := workflowEntries(transcript.WorkflowView{Phases: []transcript.WorkflowPhase{
		{Title: "Scan", Agents: []transcript.WorkflowAgent{{Label: "a", State: "queued"}, {Label: "b", State: "queued"}}},
		{Title: "Fix", Agents: []transcript.WorkflowAgent{{ID: "x1", Label: "c"}, {Label: "d", State: "queued"}}},
	}})
	seen := map[string]bool{}
	for _, e := range es {
		if seen[e.ID] {
			t.Fatalf("duplicate row ID %q in %+v", e.ID, es)
		}
		seen[e.ID] = true
	}
	if !seen["x1"] {
		t.Errorf("an agent with an ID should keep it as its row ID: %+v", es)
	}
}

func TestWorkflowFrameRefetchOnSessionRemoved(t *testing.T) {
	rc := &recordingClient{}
	m := streamModel(rc)
	s := m.sessions["n1:s1"]
	s.NodeID, s.Agent, s.TranscriptPath = "n1", "claude", "/p/s1.jsonl"
	s.Workflows = []session.RunningWorkflow{{RunID: "wf1", Done: 1, Total: 3}}
	m.sessions["n1:s1"] = s
	m = resumeInto(m, "n1:s1", workflowEntry(&transcript.WorkflowRef{RunID: "wf1", Status: "running"}))
	m, cmd := upd(m, keyMsg("enter"))
	runCmd(cmd)
	owner := transcriptOwner{live: true, sessionID: "n1:s1"}
	m, _ = upd(m, workflowMsg{owner: owner, runID: "wf1", view: transcript.WorkflowView{
		WorkflowRef: transcript.WorkflowRef{RunID: "wf1", Status: "running"},
	}})

	m, cmd = upd(m, notificationMsg(sessionEventNote(registry.EventRemoved, session.Session{ID: "n1:s1"})))
	runCmd(cmd)
	if n := rc.count(api.MethodSessionsHistoryWorkflow); n != 1 {
		t.Fatalf("a removed session's running page should be reread from its transcript, got %v", rc.calls)
	}
	p := rc.params[len(rc.params)-1].(api.HistoryWorkflowParams)
	if p.RunID != "wf1" || p.TranscriptPath != "/p/s1.jsonl" || p.Agent != "claude" || p.NodeID != "n1" {
		t.Errorf("history params: %+v", p)
	}

	m, _ = upd(m, workflowMsg{owner: owner, runID: "wf1", view: transcript.WorkflowView{
		WorkflowRef: transcript.WorkflowRef{RunID: "wf1", Status: "stopped"},
	}})
	if got := trOf(m).transcript.detailStack[0].workflowStatus; got != "stopped" {
		t.Errorf("page status = %q, want stopped", got)
	}
}

func TestWorkflowDetailShowsScript(t *testing.T) {
	m := bareTv()
	it := transcript.Entry{
		Kind: transcript.EntryTool, ToolName: "Workflow",
		ToolInput: `{"script":"export const meta = { name: 'review' }\nawait agent('scan')","args":{"pr":7}}`,
		Result:    "done",
	}
	out := ansi.Strip(m.toolBody(it, 80))
	for _, want := range []string{"export const meta = { name: 'review' }", "await agent('scan')", "Args", `"pr"`, "done"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, `\n`) {
		t.Errorf("the script must not show escaped newlines:\n%s", out)
	}

	it = transcript.Entry{Kind: transcript.EntryTool, ToolName: "Workflow", ToolInput: `{"scriptPath":"/w/review.js"}`}
	if out := ansi.Strip(m.toolBody(it, 80)); !strings.Contains(out, "/w/review.js") || strings.Contains(out, "scriptPath") {
		t.Errorf("a script path call should show the path:\n%s", out)
	}
}

func TestWorkflowFrameScriptRow(t *testing.T) {
	rc := &recordingClient{}
	m := resumeInto(streamModel(rc), "n1:s1")
	v := tvOf(&m)
	v.c.m.width, v.c.m.height = 100, 30
	v.c.m.verboseTranscript = false
	v.drillWorkflow("wf1", "")
	v.updateMsg(workflowMsg{owner: v.owner(), runID: "wf1", view: transcript.WorkflowView{
		WorkflowRef: transcript.WorkflowRef{RunID: "wf1", ToolID: "toolu_w", Name: "review", Status: "completed"},
		Phases: []transcript.WorkflowPhase{{Title: "Scan", Agents: []transcript.WorkflowAgent{
			{ID: "a1", Label: "scan api", State: "done", HasTrace: true},
		}}},
	}})
	f := v.topFrame()
	rows := v.frameRows(f)
	if len(rows) == 0 || rows[0].kind != entryRow || !isWorkflowScript(f.items[rows[0].entry]) {
		t.Fatalf("the first row should be the unfolded script row: %+v", rows)
	}
	lines, _, _ := v.frameLines(f, 100)
	if body := ansi.Strip(strings.Join(lines, "\n")); !strings.Contains(body, "Script") {
		t.Errorf("the page should show a Script row:\n%s", body)
	}

	f.cursor = 0
	runCmd(v.handleDetailKey(keyMsg("enter")))
	top := v.topFrame()
	if len(v.transcript.detailStack) != 2 || top.label != "Script" || len(top.items) != 1 || top.items[0].ToolID != "toolu_w" {
		t.Fatalf("enter on the script row should open the tool detail: %+v", v.transcript.detailStack)
	}
	if n := rc.count(api.MethodSessionToolDetail); n != 1 {
		t.Fatalf("want one tool detail fetch, got %d", n)
	}
}

// A run launched from a subagent trace has its Workflow call in that trace,
// so the script row reads the tool detail there.
func TestWorkflowFrameScriptRowFromSubagent(t *testing.T) {
	rc := &recordingClient{}
	m := resumeInto(streamModel(rc), "n1:s1")
	v := tvOf(&m)
	v.c.m.width, v.c.m.height = 100, 30
	v.drillWorkflow("wf1", "a9")
	v.updateMsg(workflowMsg{owner: v.owner(), runID: "wf1", agentID: "a9", view: transcript.WorkflowView{
		WorkflowRef: transcript.WorkflowRef{RunID: "wf1", ToolID: "toolu_w", Name: "review", Status: "completed"},
	}})
	f := v.topFrame()
	f.cursor = 0
	runCmd(v.handleDetailKey(keyMsg("enter")))
	var got []api.ToolDetailParams
	rc.mu.Lock()
	for i, c := range rc.calls {
		if c == api.MethodSessionToolDetail {
			got = append(got, rc.params[i].(api.ToolDetailParams))
		}
	}
	rc.mu.Unlock()
	if len(got) != 1 || got[0].AgentID != "a9" || got[0].ToolID != "toolu_w" {
		t.Fatalf("the script row should read toolu_w from trace a9, got %+v", got)
	}
}
