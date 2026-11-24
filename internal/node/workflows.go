package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/MunifTanjim/argus/internal/adapter"
	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/transcript"
)

// workflowPollInterval is how often the node re-reads live sessions' Workflow
// runs.
const workflowPollInterval = 2 * time.Second

// workflowWatcher follows each live session's Workflow launches. The watch
// loop alone refreshes trackers; mu guards the map and each track's refs, what
// the loop last read, for handlers. subs follows the subagent files that pages
// opened from a trace poll.
type workflowWatcher struct {
	mu     sync.Mutex
	tracks map[string]*workflowTrack // session id

	subsMu sync.Mutex
	subs   map[subTrackKey]*subTrack
}

// subTrack serializes Refresh on one subagent file's tracker, so polls of
// other files do not wait on its I/O. used (guarded by subsMu) is the last
// poll, for dropping trackers no page polls.
type subTrack struct {
	mu      sync.Mutex
	tracker adapter.WorkflowTracker
	used    time.Time
}

// subIdleAfter is how long a subagent tracker lives without a poll. Open pages
// poll every few seconds; a dropped tracker is rebuilt on the next poll.
const subIdleAfter = time.Minute

type subTrackKey struct{ session, path, agent string }

type workflowTrack struct {
	path    string
	tracker adapter.WorkflowTracker
	refs    []transcript.WorkflowRef
}

func newWorkflowWatcher() *workflowWatcher {
	return &workflowWatcher{
		tracks: map[string]*workflowTrack{},
		subs:   map[subTrackKey]*subTrack{},
	}
}

// ref returns the last-read launch of runID in the session's transcript path.
func (w *workflowWatcher) ref(sessionID, path, runID string) (transcript.WorkflowRef, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	t, ok := w.tracks[sessionID]
	if !ok || t.path != path {
		return transcript.WorkflowRef{}, false
	}
	return transcript.FindWorkflowRef(t.refs, runID)
}

// track returns the session's track for path, replacing one for another path
// (created reports that).
func (w *workflowWatcher) track(ws adapter.WorkflowSource, sessionID, path string) (t *workflowTrack, created bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	t = w.tracks[sessionID]
	if t == nil || t.path != path {
		t = &workflowTrack{path: path, tracker: ws.NewWorkflowTracker(path, "", false)}
		w.tracks[sessionID] = t
		created = true
	}
	return t, created
}

func (w *workflowWatcher) setRefs(t *workflowTrack, refs []transcript.WorkflowRef) {
	w.mu.Lock()
	defer w.mu.Unlock()
	t.refs = refs
}

// subRef finds runID in a subagent file, through a tracker kept per file so
// each poll reads only appended lines.
func (w *workflowWatcher) subRef(ws adapter.WorkflowSource, sessionID, path, agentID, runID string) (transcript.WorkflowRef, bool, error) {
	w.subsMu.Lock()
	k := subTrackKey{sessionID, path, agentID}
	t := w.subs[k]
	if t == nil {
		t = &subTrack{tracker: ws.NewWorkflowTracker(path, agentID, false)}
		w.subs[k] = t
	}
	t.used = time.Now()
	w.subsMu.Unlock()
	t.mu.Lock()
	refs, err := t.tracker.Refresh()
	t.mu.Unlock()
	if err != nil {
		return transcript.WorkflowRef{}, false, err
	}
	ref, ok := transcript.FindWorkflowRef(refs, runID)
	return ref, ok, nil
}

// dropSubs forgets the session's subagent trackers not under keepPath.
func (w *workflowWatcher) dropSubs(sessionID, keepPath string) {
	w.subsMu.Lock()
	defer w.subsMu.Unlock()
	for k := range w.subs {
		if k.session == sessionID && k.path != keepPath {
			delete(w.subs, k)
		}
	}
}

// dropIdleSubs forgets the subagent trackers last polled before cutoff.
func (w *workflowWatcher) dropIdleSubs(cutoff time.Time) {
	w.subsMu.Lock()
	defer w.subsMu.Unlock()
	for k, t := range w.subs {
		if t.used.Before(cutoff) {
			delete(w.subs, k)
		}
	}
}

// dropExcept forgets the sessions not in live, returning their ids.
func (w *workflowWatcher) dropExcept(live map[string]bool) []string {
	w.mu.Lock()
	var gone []string
	for id := range w.tracks {
		if !live[id] {
			delete(w.tracks, id)
			gone = append(gone, id)
		}
	}
	w.mu.Unlock()
	for _, id := range gone {
		w.dropSubs(id, "")
	}
	return gone
}

// watchWorkflowsLoop keeps each live session's running workflows current, so
// clients see them without viewing the transcript.
func (d *Node) watchWorkflowsLoop(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			d.refreshWorkflows()
		}
	}
}

// refreshWorkflows is one watch pass. Only the watch loop (or a test) calls it.
func (d *Node) refreshWorkflows() {
	w := d.workflows
	live := map[string]bool{}
	for _, s := range d.reg.Snapshot() {
		if s.Status == session.StatusDead || s.Offline || s.TranscriptPath == "" {
			continue
		}
		ws, ok := d.adapters[s.Agent].(adapter.WorkflowSource)
		if !ok {
			continue
		}
		live[s.ID] = true
		t, created := w.track(ws, s.ID, s.TranscriptPath)
		if created {
			w.dropSubs(s.ID, s.TranscriptPath)
		}
		refs, err := t.tracker.Refresh()
		if err != nil {
			d.log.Debug("workflow refresh", "session", s.ID, "err", err)
			continue
		}
		w.setRefs(t, refs)
		d.reg.SetWorkflows(s.ID, runningWorkflows(ws, s.TranscriptPath, refs, d.reg.ProcStart(s.ID)))
	}
	for _, id := range w.dropExcept(live) {
		d.reg.SetWorkflows(id, nil)
	}
	w.dropIdleSubs(time.Now().Add(-subIdleAfter))
}

// runningWorkflows lists the local runs still running, nil when none.
func runningWorkflows(ws adapter.WorkflowSource, root string, refs []transcript.WorkflowRef, procStart time.Time) []session.RunningWorkflow {
	var out []session.RunningWorkflow
	for _, ref := range refs {
		if ref.Remote || ref.RunID == "" || workflowStatus(ref, procStart) != "running" {
			continue
		}
		rw := session.RunningWorkflow{RunID: ref.RunID, Name: ref.Name, Since: ref.LaunchedAt}
		if at, err := time.Parse(time.RFC3339, ref.LaunchedAt); err == nil {
			rw.Since = rfc3339(at)
		}
		if v, err := ws.ReadWorkflow(root, ref); err == nil {
			for _, p := range v.Phases {
				for _, a := range p.Agents {
					rw.Total++
					if a.State == "done" {
						rw.Done++
					}
				}
			}
		}
		out = append(out, rw)
	}
	return out
}

// workflowStatus is ref's status, with a run still "running" but launched
// before the agent process started read as "stopped": the process that ran it
// has exited, so it can never finish.
func workflowStatus(ref transcript.WorkflowRef, procStart time.Time) string {
	if ref.Status != "running" || procStart.IsZero() {
		return ref.Status
	}
	at, err := time.Parse(time.RFC3339, ref.LaunchedAt)
	if err != nil || !at.Before(procStart) {
		return ref.Status
	}
	return "stopped"
}

// markStaleWorkflows applies workflowStatus to the workflow entries. It copies
// the slice and the changed refs, never mutating entries (shared with the
// transcript cache); with nothing to change it returns entries itself.
func markStaleWorkflows(entries []transcript.Entry, procStart time.Time) []transcript.Entry {
	out := entries
	copied := false
	for i, e := range entries {
		if !e.IsWorkflow() {
			continue
		}
		status := workflowStatus(*e.Workflow, procStart)
		if status == e.Workflow.Status {
			continue
		}
		if !copied {
			out, copied = slices.Clone(entries), true
		}
		ref := *e.Workflow
		ref.Status = status
		out[i].Workflow = &ref
	}
	return out
}

func unknownWorkflow(runID string) error {
	return &api.RPCError{Code: api.CodeInvalidRequest, Message: "unknown workflow: " + runID}
}

func (d *Node) handleSessionWorkflow(_ context.Context, params json.RawMessage) (any, error) {
	p, err := api.Decode[api.WorkflowParams](params)
	if err != nil {
		return nil, err
	}
	if p.RunID == "" {
		return nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: "run_id required"}
	}
	s, err := d.transcriptSession(p.SessionID)
	if err != nil {
		return nil, err
	}
	ws, ok := d.adapterFor(s.Agent).(adapter.WorkflowSource)
	if !ok {
		return nil, unknownWorkflow(p.RunID)
	}
	var ref transcript.WorkflowRef
	var found bool
	if p.AgentID != "" {
		ref, found, err = d.workflows.subRef(ws, s.ID, s.TranscriptPath, p.AgentID, p.RunID)
	} else if ref, found = d.workflows.ref(s.ID, s.TranscriptPath, p.RunID); !found {
		ref, found, err = adapter.FindWorkflow(ws, s.TranscriptPath, "", p.RunID, false)
	}
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, unknownWorkflow(p.RunID)
	}
	ref.Status = workflowStatus(ref, d.reg.ProcStart(s.ID))
	return ws.ReadWorkflow(s.TranscriptPath, ref)
}

func (d *Node) handleHistoryWorkflow(_ context.Context, params json.RawMessage) (any, error) {
	p, err := api.Decode[api.HistoryWorkflowParams](params)
	if err != nil {
		return nil, err
	}
	if p.TranscriptPath == "" {
		return nil, fmt.Errorf("historyWorkflow: transcript_path is required")
	}
	ws, ok := d.adapterFor(p.Agent).(adapter.WorkflowSource)
	if !ok {
		return nil, unknownWorkflow(p.RunID)
	}
	v, err := adapter.ReadHistoryWorkflow(ws, p.TranscriptPath, p.AgentID, p.RunID)
	if errors.Is(err, adapter.ErrUnknownWorkflow) {
		return nil, unknownWorkflow(p.RunID)
	}
	if err != nil {
		return nil, err
	}
	return v, nil
}
