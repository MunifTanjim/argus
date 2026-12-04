package tui

import (
	"crypto/rand"
	"encoding/hex"
	"log"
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
		clear(v.transcript.runs)
		return v.bindStream(ref)
	})
	return tea.Batch(m.unsubscribeCmd(old), bind)
}

// resubscribeLive re-opens the open live stream after its subscription was
// lost, catching up from the cached entries. sessionID limits it to that
// session's stream ("" = any).
func (m model) resubscribeLive(sessionID string) tea.Cmd {
	t, ok := m.baseComp().(transcriptComp)
	if !ok || !t.live || t.activeSub.subID == "" || (sessionID != "" && t.sessionID != sessionID) {
		return nil
	}
	return m.subscribeCmd(t.activeSub, m.haveEntries(t.activeSub))
}

// haveEntries is the have_entries count to subscribe ref with: 0 for a
// disk-restored transcript, which the node must resend in full.
func (m model) haveEntries(r subRef) int {
	c := m.transcriptCache[r.key()]
	if c.fromDisk {
		return 0
	}
	return len(c.entries)
}

// saveDue bumps ref's save generation and schedules the debounced save.
func (m model) saveDue(ref subRef) tea.Cmd {
	if m.disk == nil {
		return nil
	}
	key := ref.key()
	m.diskGen[key]++
	gen := m.diskGen[key]
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return diskSaveDueMsg{ref: ref, gen: gen} })
}

// diskSaveCmd writes ref's synced entries to disk, off the update loop, if no
// newer delta has arrived since msg was scheduled.
func (m model) diskSaveCmd(msg diskSaveDueMsg) tea.Cmd {
	key := msg.ref.key()
	if m.disk == nil || m.diskGen[key] != msg.gen {
		return nil
	}
	c, ok := m.transcriptCache[key]
	if !ok || c.fromDisk {
		return nil
	}
	disk, entries := m.disk, c.entries
	diskKey, agentSessionID := msg.ref.diskKey(), msg.ref.cacheKey
	if agentSessionID == msg.ref.sessionID {
		agentSessionID = "" // no agent session yet
	}
	return func() tea.Msg {
		if err := disk.save(diskKey, agentSessionID, entries); err != nil {
			log.Printf("transcript disk cache: %v", err)
		}
		return nil
	}
}

// bindStream shows ref's cached entries at once (empty for a fresh key) and pins
// the view to the bottom so the catch-up delta keeps tailing (see
// restoreEntryCursor).
func (m tview) bindStream(ref subRef) tea.Cmd {
	m.activeSub = ref
	cached, ok := m.c.m.transcriptCache[ref.key()]
	if !ok && ref.agentID == "" && m.c.m.disk != nil {
		if entries, ok := m.c.m.disk.load(ref.diskKey(), m.c.m.sessions[ref.sessionID].AgentSessionID); ok {
			cached = cachedTranscript{entries: entries, fromDisk: true}
			m.c.m.transcriptCache[ref.key()] = cached
		}
	}
	if cached.queue != nil {
		// Not followed while unsubscribed: the catch-up delta brings it anew.
		cached.queue = nil
		m.c.m.transcriptCache[ref.key()] = cached
	}
	m.setEntries(cached.entries)
	m.transcript.cursor = max(0, len(m.displayRows())-1)
	m.transcript.scroll = m.maxScroll()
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
}

func (m tview) applyEntryDelta(d api.TranscriptDelta) tea.Cmd {
	for _, e := range m.transcript.entries[min(d.FromIndex, len(m.transcript.entries)):] {
		delete(m.transcript.rows, rowRef{id: e.ID})
	}
	m.transcript.entries = applyDelta(m.transcript.entries, d)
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

// syncLabel is the dock's top-rule left label while the live view's catch-up
// has run for syncLabelDelay with entries on screen; "" otherwise.
func (m model) syncLabel() string {
	i := m.transcriptAt(isLive)
	if i < 0 {
		return ""
	}
	t := m.main[i].(transcriptComp)
	if len(t.transcript.entries) == 0 {
		return "" // the pane says "loading transcript…"
	}
	since, ok := m.syncSince[t.activeSub.subID]
	if !ok || clockNow().Sub(since) < syncLabelDelay {
		return ""
	}
	return dimStyle.Render(spinnerFrame(m) + " Syncing…")
}

// streamLabel is the dock's top-rule left label: the subscribe error while the
// live view shows entries despite it, else syncLabel.
func (m model) streamLabel() string {
	if i := m.transcriptAt(isLive); i >= 0 {
		t := m.main[i].(transcriptComp)
		failed := t.transcript.err != nil && len(t.transcript.entries) > 0
		if st := t.transcript.detailStack; len(st) > 0 {
			f := st[len(st)-1]
			failed = f.err != nil && len(f.items) > 0
		}
		if failed {
			return lipgloss.NewStyle().Foreground(ColorError).Render("Transcript unavailable")
		}
	}
	return m.syncLabel()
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
