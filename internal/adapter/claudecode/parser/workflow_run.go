package parser

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type WorkflowRunAgent struct {
	ID, Label string
	State     string // "running" | "done" | "failed" | "queued", or the raw summary state when unrecognised
}

type WorkflowRunPhase struct {
	Title  string
	Agents []WorkflowRunAgent
}

type WorkflowRun struct {
	Phases []WorkflowRunPhase
}

// WorkflowAgentTraces returns the ids of the run's agents that have a
// transcript (subagents/workflows/<runID>/agent-<agentID>.jsonl). Results are
// cached until the run directory's entries change, so polls of a settled run
// only stat it. Callers must not modify the map.
func WorkflowAgentTraces(rootPath, runID string) map[string]bool {
	dir := filepath.Join(subagentsDir(rootPath), "workflows", runID)
	st, err := stampOf(dir)
	if err != nil || !st.exists {
		return map[string]bool{}
	}
	if ids, ok := tracesCache.get(dir, st); ok {
		return ids
	}
	ids := readAgentTraces(dir)
	tracesCache.put(dir, st, ids)
	return ids
}

func readAgentTraces(dir string) map[string]bool {
	files, _ := os.ReadDir(dir)
	ids := make(map[string]bool, len(files))
	for _, f := range files {
		name := f.Name()
		if f.Type().IsRegular() && strings.HasPrefix(name, "agent-") && strings.HasSuffix(name, ".jsonl") {
			ids[AgentIDFromPath(name)] = true
		}
	}
	return ids
}

// agentFilePath finds agent-<id>.jsonl under subagents/, then under
// subagents/workflows/*/.
func agentFilePath(rootPath, agentID string) (string, bool) {
	name := "agent-" + agentID + ".jsonl"
	if p, ok := regularFile(filepath.Join(subagentsDir(rootPath), name)); ok {
		return p, true
	}
	dir := filepath.Join(subagentsDir(rootPath), "workflows")
	runs, _ := os.ReadDir(dir)
	for _, run := range runs {
		if !run.IsDir() {
			continue
		}
		if p, ok := regularFile(filepath.Join(dir, run.Name(), name)); ok {
			return p, true
		}
	}
	return "", false
}

func regularFile(p string) (string, bool) {
	if info, err := os.Stat(p); err != nil || info.IsDir() {
		return "", false
	}
	return p, true
}

// ReadWorkflowRun reads the run under the session root. ended: the run has an
// end record; agents still running then read "failed". ok=false when neither
// journal nor summary exists. The summary, once written, takes precedence over
// the journal. Results are cached until either file changes.
func ReadWorkflowRun(rootPath, runID string, ended bool) (WorkflowRun, bool, error) {
	summaryPath, journalPath := workflowSummaryPath(rootPath, runID), workflowJournalPath(rootPath, runID)
	ss, err := stampOf(summaryPath)
	if err != nil {
		return WorkflowRun{}, false, err
	}
	js, err := stampOf(journalPath)
	if err != nil {
		return WorkflowRun{}, false, err
	}
	if !ss.exists && !js.exists {
		return WorkflowRun{}, false, nil
	}
	key := summaryPath + "\x00" + strconv.FormatBool(ended)
	stamp := stampPair{ss, js}
	if run, ok := runCache.get(key, stamp); ok {
		return run, true, nil
	}
	run, ok, err := readWorkflowRun(summaryPath, journalPath, ended)
	if err == nil && ok {
		runCache.put(key, stamp, run)
	}
	return run, ok, err
}

func readWorkflowRun(summaryPath, journalPath string, ended bool) (WorkflowRun, bool, error) {
	if b, err := os.ReadFile(summaryPath); err == nil {
		if run, ok := parseWorkflowSummary(b, ended); ok {
			return run, true, nil
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return WorkflowRun{}, false, err
	}

	f, err := os.Open(journalPath)
	if errors.Is(err, fs.ErrNotExist) {
		return WorkflowRun{}, false, nil
	}
	if err != nil {
		return WorkflowRun{}, false, err
	}
	defer f.Close()
	run, err := readWorkflowJournal(f, ended)
	return run, err == nil, err
}

// ReadWorkflowFinal returns the terminal status from a run's summary JSON, or
// "" while the run is still running or the summary is absent or unreadable as
// JSON. It does not read the journal. Results are cached until the summary
// changes, so live polls of an unchanged run only stat it.
func ReadWorkflowFinal(rootPath, runID string) (string, error) {
	path := workflowSummaryPath(rootPath, runID)
	st, err := stampOf(path)
	if err != nil || !st.exists {
		return "", err
	}
	if v, ok := finalCache.get(path, st); ok {
		return v, nil
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var final string
	var s workflowSummary
	if json.Unmarshal(b, &s) == nil && s.Status != "running" {
		final = s.Status
	}
	finalCache.put(path, st, final)
	return final, nil
}

var (
	finalCache  = newStampCache[fileStamp, string](stampCacheMax)
	runCache    = newStampCache[stampPair, WorkflowRun](stampCacheMax)
	tracesCache = newStampCache[fileStamp, map[string]bool](stampCacheMax)
)

func workflowJournalPath(rootPath, runID string) string {
	return filepath.Join(subagentsDir(rootPath), "workflows", runID, "journal.jsonl")
}

func workflowSummaryPath(rootPath, runID string) string {
	return filepath.Join(filepath.Dir(subagentsDir(rootPath)), "workflows", runID+".json")
}

// workflowSummary is the run's summary JSON (workflows/<runID>.json).
type workflowSummary struct {
	Status string `json:"status"`
	Phases []struct {
		Title string `json:"title"`
	} `json:"phases"`
	Progress []struct {
		Type       string `json:"type"`
		Label      string `json:"label"`
		PhaseTitle string `json:"phaseTitle"`
		AgentID    string `json:"agentId"`
		State      string `json:"state"`
	} `json:"workflowProgress"`
}

// parseWorkflowSummary reads the summary JSON. ended: as in the journal, an
// agent still "running" once the run has ended reads "failed".
func parseWorkflowSummary(b []byte, ended bool) (WorkflowRun, bool) {
	var s workflowSummary
	if json.Unmarshal(b, &s) != nil {
		return WorkflowRun{}, false
	}
	pb := newPhaseBuilder()
	for _, p := range s.Phases {
		pb.phase(p.Title)
	}
	for _, p := range s.Progress {
		if p.Type != "workflow_agent" {
			continue
		}
		state := mapSummaryState(p.State)
		if ended && state == "running" {
			state = "failed"
		}
		pb.add(p.PhaseTitle, WorkflowRunAgent{ID: p.AgentID, Label: p.Label, State: state})
	}
	return WorkflowRun{Phases: pb.phases}, true
}

func mapSummaryState(s string) string {
	switch s {
	case "queued", "pending":
		return "queued"
	case "failed", "error":
		return "failed"
	}
	return s
}

// readWorkflowJournal reads the run journal. Claude Code appends "started"
// when an agent starts, then "result" when it returns or "failed" when it
// fails. A "result" or "failed" can carry an empty agentId; its key then names
// the agent through the key's latest "started".
func readWorkflowJournal(f *os.File, ended bool) (WorkflowRun, error) {
	pb := newPhaseBuilder()
	seen := map[string]bool{}
	byKey := map[string]string{} // key -> agentId of its latest "started"
	final := map[string]string{} // agentId -> "done" | "failed"
	lr := newLineReader(f)
	for {
		line, ok := lr.next()
		if !ok {
			break
		}
		var ev struct {
			Type    string `json:"type"`
			Key     string `json:"key"`
			AgentID string `json:"agentId"`
			Label   string `json:"label"`
			Phase   string `json:"phase"`
		}
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		switch ev.Type {
		case "started":
			if ev.AgentID == "" {
				continue
			}
			if ev.Key != "" {
				byKey[ev.Key] = ev.AgentID
			}
			if seen[ev.AgentID] {
				continue
			}
			seen[ev.AgentID] = true
			pb.add(ev.Phase, WorkflowRunAgent{ID: ev.AgentID, Label: ev.Label, State: "running"})
		case "result", "failed":
			id := ev.AgentID
			if id == "" {
				id = byKey[ev.Key]
			}
			if id == "" {
				continue
			}
			if ev.Type == "result" {
				final[id] = "done"
			} else {
				final[id] = "failed"
			}
		}
	}
	if err := lr.Err(); err != nil {
		return WorkflowRun{}, err
	}
	for i := range pb.phases {
		for j := range pb.phases[i].Agents {
			a := &pb.phases[i].Agents[j]
			switch {
			case final[a.ID] != "":
				a.State = final[a.ID]
			case ended:
				a.State = "failed"
			}
		}
	}
	return WorkflowRun{Phases: pb.phases}, nil
}

// phaseBuilder accumulates agents into phases in first-seen order.
type phaseBuilder struct {
	phases []WorkflowRunPhase
	index  map[string]int
}

func newPhaseBuilder() *phaseBuilder { return &phaseBuilder{index: map[string]int{}} }

func (b *phaseBuilder) phase(title string) int {
	i, ok := b.index[title]
	if !ok {
		i = len(b.phases)
		b.index[title] = i
		b.phases = append(b.phases, WorkflowRunPhase{Title: title})
	}
	return i
}

func (b *phaseBuilder) add(title string, a WorkflowRunAgent) {
	i := b.phase(title)
	b.phases[i].Agents = append(b.phases[i].Agents, a)
}
