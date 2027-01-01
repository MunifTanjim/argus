package node

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/MunifTanjim/argus/internal/adapter"
	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/gitmeta"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/transcript"
)

// transcriptPollInterval is how often a subscription re-reads its file locally.
const transcriptPollInterval = time.Second

// queueStaleAfter is how long a session may sit idle with prompts still listed
// as queued before the list is dropped: Claude drains its queue as soon as it
// idles, so what is left is a record argus misread. A var so tests can shorten it.
var queueStaleAfter = 2 * time.Second

// connSubs holds one connection's active transcript subscriptions.
type connSubs struct {
	mu   sync.Mutex
	subs map[string]*subEntry // sub_id -> its poller
}

// subEntry is one poller's registration. Its pointer tells a poller's own
// entry apart from a later one under the same sub_id.
type subEntry struct{ cancel context.CancelFunc }

func newConnSubs() *connSubs { return &connSubs{subs: map[string]*subEntry{}} }

// add registers a poller under subID, replacing (and stopping) any earlier
// one with the same id, and returns its entry for removeEntry.
func (cs *connSubs) add(subID string, cancel context.CancelFunc) *subEntry {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if old, ok := cs.subs[subID]; ok {
		old.cancel()
	}
	e := &subEntry{cancel: cancel}
	cs.subs[subID] = e
	return e
}

func (cs *connSubs) remove(subID string) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if e, ok := cs.subs[subID]; ok {
		e.cancel()
		delete(cs.subs, subID)
	}
}

// removeEntry removes subID only while e is still its entry: a poller that a
// same-id subscribe replaced must not stop its replacement.
func (cs *connSubs) removeEntry(subID string, e *subEntry) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if cs.subs[subID] == e {
		e.cancel()
		delete(cs.subs, subID)
	}
}

func (cs *connSubs) closeAll() {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	for id, e := range cs.subs {
		e.cancel()
		delete(cs.subs, id)
	}
}

// registerConn / dropConn track per-connection subscription registries keyed by
// the connection's Notifier (the *Peer). Called from OnConnect. registerConn
// keeps a registry that a subscribe created first: a replacement would drop
// its subscriptions while their pollers run on.
func (d *Node) registerConn(n api.Notifier) *connSubs {
	d.subsMu.Lock()
	defer d.subsMu.Unlock()
	cs, ok := d.conns[n]
	if !ok {
		cs = newConnSubs()
		d.conns[n] = cs
	}
	return cs
}

func (d *Node) dropConn(n api.Notifier) {
	d.subsMu.Lock()
	cs := d.conns[n]
	delete(d.conns, n)
	d.subsMu.Unlock()
	if cs != nil {
		cs.closeAll()
	}
}

func (d *Node) connSubsFor(n api.Notifier) *connSubs {
	d.subsMu.Lock()
	defer d.subsMu.Unlock()
	return d.conns[n]
}

// getOrCreateConnSubs returns the per-connection registry for n, creating it on
// first use. Direct clients are pre-registered in OnConnect; the gateway uplink
// reaches handlers another way, so its connections are registered lazily here
// and dropped when their connection context ends.
func (d *Node) getOrCreateConnSubs(ctx context.Context, n api.Notifier) *connSubs {
	d.subsMu.Lock()
	cs, ok := d.conns[n]
	if !ok {
		cs = newConnSubs()
		d.conns[n] = cs
	}
	d.subsMu.Unlock()
	if !ok {
		done := connContext(ctx, n).Done()
		go func() { <-done; d.dropConn(n) }()
	}
	return cs
}

// connContext is the context n's per-connection state lives in: a link
// session's own, which outlives the channel a request arrived on, else the
// request's.
func connContext(ctx context.Context, n api.Notifier) context.Context {
	if s, ok := n.(*linkSession); ok {
		return s.Context()
	}
	return ctx
}

// transcriptSession returns the session, failing when it is unknown or has no
// transcript.
func (d *Node) transcriptSession(id string) (session.Session, error) {
	s, ok := d.reg.Get(id)
	if !ok {
		return s, &api.RPCError{Code: api.CodeInvalidRequest, Message: "unknown session: " + id}
	}
	if s.TranscriptPath == "" {
		return s, &api.RPCError{Code: api.CodeInvalidRequest, Message: "session has no transcript: " + id}
	}
	return s, nil
}

// resolveTranscriptPath returns the file to tail for a subscription: the session
// transcript, or a subagent file when AgentID is set.
//
// A main-transcript subscription to a starting session with no path yet gets
// the empty path: a Claude at its startup prompts writes its session file only
// after them. Such a subscription reads as empty until the poller finds the
// path (see nextTranscript), so a client that opened the session early needs
// no subscribe again.
func (d *Node) resolveTranscriptPath(p api.TranscriptSubscribeParams) (string, session.Session, error) {
	s, err := d.transcriptSession(p.SessionID)
	if err != nil {
		if p.AgentID == "" && s.TranscriptPath == "" && s.Status == session.StatusStarting {
			return "", s, nil
		}
		return "", s, err
	}
	if p.AgentID == "" {
		return s.TranscriptPath, s, nil
	}
	sub, ok := d.adapterFor(s.Agent).SubagentFilePath(s.TranscriptPath, p.AgentID)
	if !ok {
		return "", s, &api.RPCError{Code: api.CodeInvalidRequest, Message: "unknown subagent: " + p.AgentID}
	}
	return sub, s, nil
}

// groupMarker applies transcript.MarkGroups to a stream of folds. An unchanged
// fold returns the same slice, which diffEntries relies on to skip the compare;
// MarkGroups always copies, so the last result is reused while the input is
// unchanged: the same slice, or a fresh fold equal to the last one (Claude's
// Refresh folds into a new slice every tick).
type groupMarker struct {
	agent   string
	in, out []transcript.Entry
}

func (m *groupMarker) mark(es []transcript.Entry) []transcript.Entry {
	if _, changed := diffEntries(m.in, es); !changed && m.out != nil {
		return m.out
	}
	m.in, m.out = es, transcript.MarkGroups(es, m.agent)
	return m.out
}

// diffEntries returns the first index at which cur differs from old, and whether
// they differ. Folding only changes the tail, so the index is near the end.
func diffEntries(old, cur []transcript.Entry) (from int, changed bool) {
	if len(old) == len(cur) && (len(cur) == 0 || &old[0] == &cur[0]) {
		return 0, false // an unchanged fold returns the same slice
	}
	n := len(old)
	if len(cur) < n {
		n = len(cur)
	}
	for i := 0; i < n; i++ {
		if !reflect.DeepEqual(old[i], cur[i]) {
			return i, true
		}
	}
	if len(cur) != len(old) {
		return n, true
	}
	return 0, false
}

// clampFrom picks the index to resend from on (re)subscribe. Entries of the
// open turn can mutate after they were first sent (a tool result lands, a spawn
// resolves its subagent), so it resends the whole turn that holds the client's
// last cached entry. A user entry is not a boundary: a prompt queued while the
// agent is busy lands inside the open turn.
func clampFrom(entries []transcript.Entry, haveEntries int) int {
	last := haveEntries - 1
	if last >= len(entries) {
		last = len(entries) - 1
	}
	if last < 0 {
		return 0
	}
	if turnBoundary(entries[last].Kind) {
		return last
	}
	for i := last - 1; i >= 0; i-- {
		if turnBoundary(entries[i].Kind) {
			return i + 1
		}
	}
	return 0
}

func turnBoundary(k transcript.EntryKind) bool {
	switch k {
	case transcript.EntryTurnEnd, transcript.EntrySystem, transcript.EntryCompact,
		transcript.EntryShell:
		return true
	}
	return false
}

func (d *Node) handleTranscriptSubscribe(ctx context.Context, params json.RawMessage) (any, error) {
	p, err := api.Decode[api.TranscriptSubscribeParams](params)
	if err != nil {
		return nil, err
	}
	if p.SubID == "" {
		return nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: "sub_id required"}
	}
	n, ok := api.NotifierFrom(ctx)
	if !ok {
		return nil, &api.RPCError{Code: api.CodeInternalError, Message: "no connection notifier"}
	}
	cs := d.getOrCreateConnSubs(ctx, n)
	path, s, err := d.resolveTranscriptPath(p)
	if err != nil {
		return nil, err
	}
	a, cwd := d.adapterFor(s.Agent), s.Cwd

	// Opening a session is a reliable moment to refresh its git branch: a
	// mid-session checkout fires no agent hook, so we recompute from cwd here.
	// Subagent opens (AgentID set) share the parent cwd, so skip them.
	if p.AgentID == "" && cwd != "" {
		d.reg.SetBranch(p.SessionID, gitmeta.Branch(cwd))
	}

	st, entries, err := d.openTranscript(a, s.Agent, path, s.TranscriptPath, p.AgentID != "")
	if err != nil {
		return nil, err
	}
	entries = markStaleWorkflows(entries, d.reg.ProcStart(p.SessionID))
	from := clampFrom(entries, p.HaveEntries)

	// Task-change detection rides this subscription: only for the main session
	// (not subagent views), and only when the agent persists a task list. It
	// reuses the entries the poller already folds each tick — no extra I/O.
	var taskSignals func([]transcript.Entry) (int, bool)
	if p.AgentID == "" {
		if ts, ok := a.(adapter.TaskSource); ok {
			taskSignals = ts.TaskActivityCount
		}
	}

	// Interrupt-aware idle surfacing rides the main-session poll: an interrupted
	// turn fires no Stop hook, so the poll re-derives idle from the folded
	// transcript and surfaces the compose prompt. Subagent views never drive status.
	driveStatus := p.AgentID == ""

	// Start the poller bound to the connection ctx.
	pollCtx, cancel := context.WithCancel(connContext(ctx, n))
	entry := cs.add(p.SubID, cancel)
	var queue *[]transcript.QueuedPrompt
	if p.AgentID == "" {
		if q, ok := st.Queue(); ok {
			queue = &q
		}
	}
	go func() {
		defer cs.removeEntry(p.SubID, entry)
		d.pollTranscript(pollCtx, n, p.SubID, p.SessionID, a, path, st, taskSignals, entries, driveStatus, queue)
	}()

	return api.TranscriptDelta{SubID: p.SubID, FromIndex: from, Entries: entries[from:], Queue: queue}, nil
}

// openTranscript acquires the shared transcript for path and reads it. An
// empty path opens the shared pendingTranscript: every path-less
// subscription shares it, and no real file has that key.
func (d *Node) openTranscript(a adapter.Adapter, agent, path, root string, isSub bool) (*sharedTranscript, []transcript.Entry, error) {
	st := d.transcripts.acquire(transcriptKey{path: path, isSubagent: isSub}, agent, func() adapter.StreamingTranscript {
		if path == "" {
			return pendingTranscript{}
		}
		return a.NewStreamingTranscript(path, root, isSub)
	})
	entries, err := st.Refresh()
	if err != nil {
		d.transcripts.release(st)
		return nil, nil, err
	}
	return st, entries, nil
}

// pendingTranscript stands in for a transcript whose path is not known yet. It
// reads as empty, with an empty queue, so the poller follows the queue once it
// switches to the real file.
type pendingTranscript struct{}

func (pendingTranscript) Refresh() ([]transcript.Entry, error) { return nil, nil }
func (pendingTranscript) Queue() []transcript.QueuedPrompt     { return []transcript.QueuedPrompt{} }
func (pendingTranscript) ClearQueue()                          {}

func (d *Node) handleTranscriptUnsubscribe(ctx context.Context, params json.RawMessage) (any, error) {
	p, err := api.Decode[api.TranscriptUnsubscribeParams](params)
	if err != nil {
		return nil, err
	}
	if n, ok := api.NotifierFrom(ctx); ok {
		if cs := d.connSubsFor(n); cs != nil {
			cs.remove(p.SubID)
		}
	}
	return nil, nil
}

// surfaceIdleAfterInterrupt surfaces the idle composer when the folded transcript's
// last turn ended by an interrupt (which fires no Stop hook). It handles both a
// stranded prompt (interrupted in the user's terminal while argus showed a
// question/permission) and a turn the parked-decision cleanup already reset to
// working. The observed interaction kind drives SurfaceIdle's compare-and-swap.
func (d *Node) surfaceIdleAfterInterrupt(sessionID string) {
	expect, ok := d.reg.BaseInteractionKind(sessionID)
	if !ok {
		return
	}
	d.reg.SurfaceIdle(sessionID, expect)
}

// nextTranscript opens the session's transcript file when it is no longer
// path. ok is false while the path is unchanged or the new file fails to open
// (the caller keeps the old file and retries next tick).
func (d *Node) nextTranscript(sessionID string, a adapter.Adapter, path string) (string, *sharedTranscript, []transcript.Entry, bool) {
	next, s, err := d.resolveTranscriptPath(api.TranscriptSubscribeParams{SessionID: sessionID})
	if err != nil || next == "" || next == path {
		return "", nil, nil, false
	}
	st, entries, err := d.openTranscript(a, s.Agent, next, s.TranscriptPath, false)
	if err != nil {
		return "", nil, nil, false
	}
	return next, st, entries, true
}

// pollTranscript re-folds the transcript every interval and pushes a delta when
// entries change. `sent` must be the FULL entry list the client holds (cached
// prefix plus resent tail), not entries[from:]: diffEntries compares against the
// full fold to compute the from_index. Passing a tail slice would report
// from_index=0 every tick and resend the whole transcript.
func (d *Node) pollTranscript(ctx context.Context, n api.Notifier, subID, sessionID string, a adapter.Adapter, path string, st *sharedTranscript, taskSignals func([]transcript.Entry) (int, bool), sent []transcript.Entry, driveStatus bool, sentQueue *[]transcript.QueuedPrompt) {
	defer func() { d.transcripts.release(st) }()
	var lastSignals int
	if taskSignals != nil {
		lastSignals, _ = taskSignals(sent) // seed from catch-up; don't fire on open
	}
	var idleSurfaced bool
	var idleSince time.Time
	// A run left running by an exited agent process reads as stopped.
	markStale := func(entries []transcript.Entry) []transcript.Entry {
		return markStaleWorkflows(entries, d.reg.ProcStart(sessionID))
	}
	t := time.NewTicker(transcriptPollInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			// A main-session view follows the session when the agent switches
			// transcript files (/resume, /clear); the client replaces from 0.
			if driveStatus {
				if next, nextSt, entries, ok := d.nextTranscript(sessionID, a, path); ok {
					d.transcripts.release(st)
					d.log.Info("transcript.switch", "sub_id", subID, "from", path, "to", next)
					entries = markStale(entries)
					st, path = nextSt, next
					if sentQueue != nil {
						if q, ok := nextSt.Queue(); ok {
							sentQueue = &q
						}
					}
					if err := n.Notify(api.MethodTranscriptDelta, api.TranscriptDelta{SubID: subID, FromIndex: 0, Entries: entries, Queue: sentQueue}); err != nil {
						return // connection gone
					}
					sent = entries
					idleSince = time.Time{}
					if taskSignals != nil {
						lastSignals, _ = taskSignals(entries)
					}
					idleSurfaced = false
					continue
				}
			}
			cur, err := st.Refresh()
			if err != nil {
				continue // transient (file rotated/locked); try next tick
			}
			cur = markStale(cur)
			if driveStatus {
				interrupted := lastTurnInterrupted(cur)
				if interrupted && !idleSurfaced {
					d.surfaceIdleAfterInterrupt(sessionID)
				}
				idleSurfaced = interrupted
			}
			if taskSignals != nil {
				// Count only grows; resync the baseline on a shrink (transcript
				// rotation), but push only on a rise — and only once a task tool
				// has appeared (hasTool). Without one, a teammate message is just
				// chatter from a task-less team; those tasks are caught on open /
				// manual refresh.
				if c, hasTool := taskSignals(cur); c != lastSignals {
					rose := c > lastSignals
					lastSignals = c
					if rose && hasTool {
						if err := n.Notify(api.MethodTasksChanged, api.TasksChanged{SubID: subID, SessionID: sessionID}); err != nil {
							return // connection gone
						}
					}
				}
			}
			from, changed := diffEntries(sent, cur)
			var queue *[]transcript.QueuedPrompt
			if sentQueue != nil {
				if q := d.liveQueue(st, sessionID, &idleSince); !slices.Equal(q, *sentQueue) {
					queue = &q
				}
			}
			if !changed && queue == nil {
				continue
			}
			if !changed {
				from = len(sent) // a queue-only change resends no entries
			}
			d.log.Info("transcript.delta", "sub_id", subID, "from", from, "entries", len(cur)-from, "total", len(cur), "queue", queue != nil)
			if err := n.Notify(api.MethodTranscriptDelta, api.TranscriptDelta{
				SubID: subID, FromIndex: from, Entries: cur[from:], Queue: queue,
			}); err != nil {
				return // connection gone
			}
			sent = cur
			if queue != nil {
				sentQueue = queue
			}
		}
	}
}

// liveQueue drops the queue once the session has sat idle past
// queueStaleAfter; idleSince tracks when that idle stretch began.
func (d *Node) liveQueue(st *sharedTranscript, sessionID string, idleSince *time.Time) []transcript.QueuedPrompt {
	q, _ := st.Queue()
	if len(q) == 0 {
		*idleSince = time.Time{}
		return q
	}
	if s, ok := d.reg.Get(sessionID); !ok || !s.ReadyForPrompt() {
		*idleSince = time.Time{}
		return q
	}
	if idleSince.IsZero() {
		*idleSince = time.Now()
	} else if time.Since(*idleSince) >= queueStaleAfter {
		st.ClearQueue()
		return []transcript.QueuedPrompt{}
	}
	return q
}

func lastTurnInterrupted(entries []transcript.Entry) bool {
	if len(entries) == 0 {
		return false
	}
	last := entries[len(entries)-1]
	return last.Kind == transcript.EntryTurnEnd && last.Interrupted
}
