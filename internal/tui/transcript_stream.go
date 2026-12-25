package tui

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/transcript"
)

func nextQueue(prev []transcript.QueuedPrompt, d api.TranscriptDelta) []transcript.QueuedPrompt {
	if d.Queue == nil {
		return prev
	}
	return *d.Queue
}

// resubscribeOnClear re-subscribes when a /clear changes the open session's
// AgentSessionID, so pre-clear entries don't survive into the new transcript.
func (m *model) resubscribeOnClear(prev session.Session, existed bool, cur session.Session) tea.Cmd {
	t, ok := m.baseComp().(transcriptComp)
	if !ok || !t.live || cur.ID != t.sessionID {
		return nil
	}
	if t.activeSub.subID == "" || t.activeSub.agentID != "" {
		return nil
	}
	if !existed || cur.AgentSessionID == "" || prev.AgentSessionID == cur.AgentSessionID {
		return nil
	}
	old := t.activeSub.subID
	delete(m.transcriptCache, t.activeSub.key()) // superseded transcript; free its entries
	ref := subRef{subID: newSubID(), sessionID: t.sessionID, cacheKey: m.cacheKeyFor(t.sessionID)}
	bind := m.editTranscript(m.baseTop()-1, func(v tview) tea.Cmd {
		v.transcript.err = nil // drop any stale pre-clear error
		// Entry ids are positional, so pre-clear expansion would land on
		// unrelated entries of the new transcript.
		clear(v.transcript.expanded)
		clear(v.transcript.groups)
		return v.bindStream(ref)
	})
	return tea.Batch(m.unsubscribeCmd(old), bind)
}

// resubscribeLive re-opens the open live stream after its subscription was
// lost, catching up from the cached entries. sessionID limits it to that
// session's stream ("" = any). The stream can sit under the live screen, which
// does not stop its deltas.
func (m model) resubscribeLive(sessionID string) tea.Cmd {
	t, ok := m.liveTranscript()
	if !ok || t.activeSub.subID == "" || (sessionID != "" && t.sessionID != sessionID) {
		return nil
	}
	return m.subscribeCmd(t.activeSub, m.haveEntries(t.activeSub))
}

// resyncLive fetches the open live stream again after the client dropped
// events, with every cached transcript marked for a full resend (see
// resyncDropped). The cached entries stay on screen until the catch-up
// replaces them. A new sub id keeps the old stream's deltas out, and older
// nodes stop a stream replaced under the same id. While drilled into a
// subagent, its frame follows the new id. The stream can sit under the live
// screen, which does not stop its deltas.
func (m *model) resyncLive() tea.Cmd {
	i := m.transcriptAt(isLive)
	if i < 0 {
		return nil
	}
	t := m.main[i].(transcriptComp)
	if t.activeSub.subID == "" {
		return nil
	}
	old := t.activeSub
	ref := old
	ref.subID = newSubID()
	rebind := m.editTranscript(i, func(v tview) tea.Cmd {
		v.activeSub = ref
		for j := range v.transcript.detailStack {
			if f := &v.transcript.detailStack[j]; f.subID == old.subID {
				f.subID = ref.subID
			}
		}
		return nil
	})
	return tea.Batch(m.unsubscribeCmd(old.subID), rebind, m.subscribeCmd(ref, m.haveEntries(ref)))
}

// refreshLive fetches the open live stream again in full, on the user's
// request. The cached entries stay on screen until the catch-up replaces them.
func (m *model) refreshLive() tea.Cmd {
	t, ok := m.liveTranscript()
	if !ok || t.activeSub.subID == "" {
		return nil
	}
	if c, ok := m.transcriptCache[t.activeSub.key()]; ok {
		c.resend = true
		m.transcriptCache[t.activeSub.key()] = c
	}
	return m.resyncLive()
}

// markAllResend makes the next subscribe of every cached transcript ask for
// all its entries. A dropped delta can leave any entry wrong, not only the
// open turn's, and the catch-up of a usual subscribe resends only that turn.
func (m *model) markAllResend() {
	for key, c := range m.transcriptCache {
		c.resend = true
		m.transcriptCache[key] = c
	}
}

// The repair after dropped events runs once no signal came for
// dropResyncQuiet, and at most dropResyncMaxWait after the first signal. A
// flood that keeps dropping events gets one repair at its end, not one per
// signal: each repair refetches whole transcripts or attaches the screens
// again, which a client that is already behind must not do over and over.
const (
	dropResyncQuiet   = 500 * time.Millisecond
	dropResyncMaxWait = 5 * time.Second
)

// dropResyncState is the repair that dropped events wait for.
type dropResyncState struct {
	kinds api.EventsDropped // kinds dropped since the last repair
	since time.Time         // the first signal since the last repair; zero when none
	gen   int               // only the tick of the latest signal runs the repair
}

// scheduleDropResync records the kinds of a drop signal and schedules the
// repair. A signal without kinds repairs everything.
func (m *model) scheduleDropResync(n api.Notification) tea.Cmd {
	var k api.EventsDropped
	if n.Decode(&k) != nil || k.Empty() {
		k = api.EventsDropped{Terminal: true, State: true}
	}
	now := clockNow()
	d := &m.dropResync
	if d.since.IsZero() {
		d.since = now
	}
	d.kinds.Merge(k)
	d.gen++
	gen := d.gen
	return tea.Tick(dropResyncWait(d.since, now), func(time.Time) tea.Msg { return dropResyncMsg{gen: gen} })
}

// dropResyncWait is how long a signal at now waits for the repair, when the
// first signal since the last repair came at since.
func dropResyncWait(since, now time.Time) time.Duration {
	return max(0, min(dropResyncQuiet, since.Add(dropResyncMaxWait).Sub(now)))
}

// dropResyncMsg runs the repair that scheduleDropResync scheduled, unless a
// later signal moved it.
type dropResyncMsg struct{ gen int }

// resyncDropped repairs what the dropped kinds could have left wrong: the open
// screens for terminal events; the session list, projects, terminals, tasks
// and transcripts for the others.
func (m *model) resyncDropped(msg dropResyncMsg) tea.Cmd {
	d := m.dropResync
	if msg.gen != d.gen || d.since.IsZero() {
		return nil
	}
	m.dropResync = dropResyncState{gen: d.gen}
	log.Printf("tui: %s; repairing", droppedText(d.kinds))
	var cmds []tea.Cmd
	if d.kinds.Terminal {
		cmds = append(cmds, m.reattachScreens(d.kinds.TermIDs))
	}
	if d.kinds.State {
		m.markAllResend()
		cmds = append(cmds, m.resyncCmd(), m.loadProjects(), m.loadTerminalsCmd())
		if c := m.resyncLive(); c != nil {
			cmds = append(cmds, c, m.fetchTasks(m.liveSessionID()))
		}
	}
	return tea.Batch(cmds...)
}

// droppedText says what dropped events d records, for the log.
func droppedText(d api.EventsDropped) string {
	var kinds []string
	if d.Terminal {
		if n := len(d.TermIDs); n == 1 {
			kinds = append(kinds, "terminal output of 1 screen")
		} else if n > 1 {
			kinds = append(kinds, fmt.Sprintf("terminal output of %d screens", n))
		} else {
			kinds = append(kinds, "terminal output")
		}
	}
	if d.State {
		kinds = append(kinds, "session state")
	}
	what := strings.Join(kinds, " and ")
	if d.Count == 0 {
		return "dropped events (" + what + ")"
	}
	return fmt.Sprintf("dropped %d events (%s)", d.Count, what)
}

// haveEntries is the have_entries count to subscribe ref with: 0 for a
// disk-restored transcript, which the node must resend in full.
func (m model) haveEntries(r subRef) int {
	c := m.transcriptCache[r.key()]
	if c.fromDisk || c.resend {
		return 0
	}
	return len(c.entries)
}

const (
	diskSaveDebounce = time.Second
	diskSaveMaxWait  = 5 * time.Second
)

// saveDue bumps ref's save generation and schedules the debounced save, at
// most diskSaveMaxWait after the first unsaved delta.
func (m model) saveDue(ref subRef) tea.Cmd {
	if m.disk == nil {
		return nil
	}
	key := ref.key()
	m.diskGen[key]++
	gen := m.diskGen[key]
	return tea.Tick(m.markDirty(ref), func(time.Time) tea.Msg { return diskSaveDueMsg{ref: ref, gen: gen} })
}

// markDirty records ref's unsaved delta and returns how long to wait before
// saving it.
func (m model) markDirty(ref subRef) time.Duration {
	now := clockNow()
	d, ok := m.diskDirty[ref.key()]
	if !ok {
		d.since = now
	}
	d.ref = ref
	m.diskDirty[ref.key()] = d
	return max(0, min(diskSaveDebounce, d.since.Add(diskSaveMaxWait).Sub(now)))
}

// diskSaveCmd writes ref's synced entries to disk, off the update loop, if no
// newer delta has arrived since msg was scheduled.
func (m model) diskSaveCmd(msg diskSaveDueMsg) tea.Cmd {
	if m.diskGen[msg.ref.key()] != msg.gen {
		return nil
	}
	return m.diskSave(msg.ref)
}

// diskSave returns a cmd that writes ref's synced entries to disk and clears
// its dirty mark; nil if there is nothing to save.
func (m model) diskSave(ref subRef) tea.Cmd {
	key := ref.key()
	delete(m.diskDirty, key)
	c, ok := m.transcriptCache[key]
	if !ok || c.fromDisk {
		return nil
	}
	disk, entries := m.disk, c.entries
	agentSessionID := ref.cacheKey
	if agentSessionID == ref.sessionID {
		agentSessionID = "" // no agent session yet
	}
	return func() tea.Msg {
		if err := disk.save(ref.sessionID, agentSessionID, entries); err != nil {
			log.Printf("transcript disk cache: %v", err)
		}
		return nil
	}
}

// flushDisk writes every transcript with a pending debounced save. Run calls
// it after the program exits.
func (m model) flushDisk() {
	for _, d := range m.diskDirty {
		if save := m.diskSave(d.ref); save != nil {
			save()
		}
	}
}

// bindStream shows ref's cached entries at once (empty for a fresh key) and pins
// the view to the bottom so the catch-up delta keeps tailing (see
// restoreEntryCursor).
func (m tview) bindStream(ref subRef) tea.Cmd {
	m.activeSub = ref
	cached, ok := m.c.m.transcriptCache[ref.key()]
	if !ok && ref.agentID == "" && m.c.m.disk != nil {
		if entries, ok := m.c.m.disk.load(ref.sessionID, m.c.m.sessions[ref.sessionID].AgentSessionID); ok {
			cached = cachedTranscript{entries: entries, fromDisk: true}
			m.c.m.transcriptCache[ref.key()] = cached
		}
	}
	if cached.queue != nil {
		// Not followed while unsubscribed: the catch-up delta brings it anew.
		cached.queue = nil
		m.c.m.transcriptCache[ref.key()] = cached
	}
	m.c.m.touchTranscript(ref.key())
	m.setEntries(cached.entries)
	m.transcript.cursor = max(0, len(m.displayRows())-1)
	m.transcript.scroll = m.maxScroll()
	m.transcript.follow = true
	return m.c.m.subscribeCmd(ref, m.c.m.haveEntries(ref))
}

func (m model) cacheKeyFor(sessionID string) string {
	if s, ok := m.sessions[sessionID]; ok && s.AgentSessionID != "" {
		return s.AgentSessionID
	}
	return sessionID
}

// newSubID returns a globally-unique subscription id (the gateway keys on it).
func newSubID() string { return randID() }

// newTermID returns a globally-unique terminal-attach id (the gateway/node key on it).
func newTermID() string { return randID() }

func randID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func applyDelta(entries []transcript.Entry, d api.TranscriptDelta) []transcript.Entry {
	from := d.FromIndex
	if from > len(entries) {
		from = len(entries)
	}
	out := make([]transcript.Entry, 0, from+len(d.Entries))
	out = append(out, entries[:from]...)
	out = append(out, d.Entries...)
	return out
}

func (m tview) setEntries(entries []transcript.Entry) {
	m.transcript.entries = entries
	clear(m.transcript.rows)
	m.followGroupFrame(0, entries)
}

func (m tview) applyEntryDelta(d api.TranscriptDelta) tea.Cmd {
	for _, e := range m.transcript.entries[min(d.FromIndex, len(m.transcript.entries)):] {
		delete(m.transcript.rows, rowRef{id: e.ID})
	}
	m.transcript.entries = applyDelta(m.transcript.entries, d)
	m.followGroupFrame(0, m.transcript.entries)
	return m.refetchStaleToolBodies(d.Entries, "")
}

// refetchStaleToolBodies drops the cached body of each resent tool call that was
// fetched while still running (done, empty, not an error), so its result is
// picked up, and re-fetches the ones on screen: expanded in the main stream, or
// shown in a detail frame of the same trace (agentID, "" = main transcript).
func (m tview) refetchStaleToolBodies(resent []transcript.Entry, agentID string) tea.Cmd {
	var cmds []tea.Cmd
	for _, e := range resent {
		if !e.IsToolCall() || e.ToolID == "" {
			continue
		}
		b, ok := m.toolBodies[e.ToolID]
		if !ok || !b.done || b.result != "" || b.resultIsError {
			continue
		}
		delete(m.toolBodies, e.ToolID)
		if m.toolOnScreen(e, agentID) {
			cmds = append(cmds, m.fetchToolBodyCmd(e, agentID))
		}
	}
	return tea.Batch(cmds...)
}

func (m tview) toolOnScreen(e transcript.Entry, agentID string) bool {
	if agentID == "" && m.entryExpanded(e) {
		return true
	}
	for i := range m.transcript.detailStack {
		f := &m.transcript.detailStack[i]
		if f.toolAgent() != agentID {
			continue
		}
		for j, it := range f.items {
			if it.ToolID == e.ToolID && (f.focused || f.isExpanded(j)) {
				return true
			}
		}
	}
	return false
}

// syncLabelDelay is how long a catch-up runs before the dock says it is syncing.
const syncLabelDelay = 300 * time.Millisecond

// syncDueTick schedules the syncDueMsg. A var so tests can fire it at once
// instead of waiting out the delay.
var syncDueTick = func() tea.Cmd {
	return tea.Tick(syncLabelDelay, func(time.Time) tea.Msg { return syncDueMsg{} })
}

// subscribeCmd opens a subscription and delivers the catch-up as a
// transcriptDeltaMsg. The sub counts as syncing until that catch-up arrives.
func (m model) subscribeCmd(ref subRef, haveEntries int) tea.Cmd {
	m.syncSince[ref.subID] = clockNow()
	client := m.client
	return tea.Batch(syncDueTick(), func() tea.Msg {
		var d api.TranscriptDelta
		err := client.Call(api.MethodTranscriptSubscribe, api.TranscriptSubscribeParams{
			SubID: ref.subID, SessionID: ref.sessionID, AgentID: ref.agentID, HaveEntries: haveEntries,
		}, &d)
		if err != nil {
			return transcriptMsg{id: ref.sessionID, subID: ref.subID, err: err}
		}
		return transcriptDeltaMsg{ref: ref, delta: d, initial: true}
	})
}

// liveTranscript is the live transcript view, if one is open.
func (m model) liveTranscript() (transcriptComp, bool) {
	i := m.transcriptAt(isLive)
	if i < 0 {
		return transcriptComp{}, false
	}
	return m.main[i].(transcriptComp), true
}

// syncing reports whether t's catch-up has run for syncLabelDelay with entries
// on screen. An empty pane says "loading transcript…" instead.
func (m model) syncing(t transcriptComp) bool {
	if len(t.transcript.entries) == 0 {
		return false
	}
	since, ok := m.syncSince[t.activeSub.subID]
	return ok && clockNow().Sub(since) >= syncLabelDelay
}

// liveSyncing reports whether the live view is syncing.
func (m model) liveSyncing() bool {
	t, ok := m.liveTranscript()
	return ok && m.syncing(t)
}

// streamLabel is the dock's top-rule left label: the subscribe error while the
// live view shows entries despite it, else a syncing spinner, else "".
func (m model) streamLabel() string {
	t, ok := m.liveTranscript()
	if !ok {
		return ""
	}
	failed := t.transcript.err != nil && len(t.transcript.entries) > 0
	if st := t.transcript.detailStack; len(st) > 0 {
		failed = st[len(st)-1].err != nil // an empty frame has no other error indicator
	}
	switch {
	case failed:
		return lipgloss.NewStyle().Foreground(ColorError).Render("Transcript unavailable")
	case m.syncing(t):
		return dimStyle.Render(spinnerFrame(m) + " Syncing…")
	}
	return ""
}

// unsubscribeCmd closes a subscription (fire-and-forget).
func (m model) unsubscribeCmd(subID string) tea.Cmd {
	delete(m.syncSince, subID)
	client := m.client
	return func() tea.Msg {
		_ = client.Call(api.MethodTranscriptUnsubscribe, api.TranscriptUnsubscribeParams{SubID: subID}, nil)
		return nil
	}
}
