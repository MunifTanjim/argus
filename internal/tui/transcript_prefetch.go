package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/session"
)

// transcriptsKeptInMemory is how many transcripts transcriptCache keeps. An open
// view's transcripts and ones with an unsaved disk write stay over the limit.
const transcriptsKeptInMemory = 25

// awaitsNewInput reports whether cur waits for the user on something prev did
// not: it changed to awaiting input, or a new decision replaced the one it
// waited on. A session that did not exist comes from the first list, not from
// a change.
func awaitsNewInput(prev session.Session, existed bool, cur session.Session) bool {
	if !existed || cur.Status != session.StatusAwaitingInput {
		return false
	}
	if prev.Status != session.StatusAwaitingInput {
		return true
	}
	was, now := prev.Interaction, cur.Interaction
	if was == nil || now == nil {
		return was != now
	}
	return was.Kind != now.Kind || was.RequestID != now.RequestID
}

// prefetchTranscriptCmd brings sessionID's cached transcript up to date with one
// catch-up and no live stream, so the session opens with current entries. Nil
// when a live view streams the session already or a prefetch of it is in flight.
func (m *model) prefetchTranscriptCmd(sessionID string) tea.Cmd {
	if m.transcriptAt(streamsSession(sessionID)) >= 0 || m.prefetching[sessionID] {
		return nil
	}
	if m.prefetching == nil {
		m.prefetching = map[string]bool{}
	}
	m.prefetching[sessionID] = true
	ref := subRef{subID: newSubID(), sessionID: sessionID, cacheKey: m.cacheKeyFor(sessionID)}
	have := m.haveEntries(ref)
	client := m.client
	unsubscribe := m.unsubscribeCmd(ref.subID)
	return func() tea.Msg {
		var d api.TranscriptDelta
		err := client.Call(api.MethodTranscriptSubscribe, api.TranscriptSubscribeParams{
			SubID: ref.subID, SessionID: ref.sessionID, HaveEntries: have,
		}, &d)
		// The node can hold the sub even when the call fails, so always
		// unsubscribe. The catch-up need not wait for that round trip.
		return tea.BatchMsg{
			func() tea.Msg { return transcriptPrefetchMsg{ref: ref, have: have, delta: d, err: err} },
			unsubscribe,
		}
	}
}

// applyPrefetch stores a prefetched catch-up, unless it failed, a live view
// opened on the session meanwhile, a /clear moved it to a new transcript, or
// the cache changed since the request (the delta counts from that state).
func (m model) applyPrefetch(msg transcriptPrefetchMsg) {
	delete(m.prefetching, msg.ref.sessionID)
	if msg.err != nil ||
		m.transcriptAt(streamsSession(msg.ref.sessionID)) >= 0 ||
		msg.ref.cacheKey != m.cacheKeyFor(msg.ref.sessionID) ||
		m.haveEntries(msg.ref) != msg.have {
		return
	}
	key := msg.ref.key()
	m.transcriptCache[key] = cachedTranscript{entries: applyDelta(m.transcriptCache[key].entries, msg.delta)}
	m.touchTranscript(key)
}

// touchTranscript marks key as the most recently used, then drops the least
// recently used transcripts over transcriptsKeptInMemory.
func (m model) touchTranscript(key string) {
	c, ok := m.transcriptCache[key]
	if !ok {
		return
	}
	var top uint64
	for _, o := range m.transcriptCache {
		top = max(top, o.used)
	}
	c.used = top + 1
	m.transcriptCache[key] = c
	if len(m.transcriptCache) <= transcriptsKeptInMemory {
		return
	}
	pinned := m.pinnedTranscript()
	for len(m.transcriptCache) > transcriptsKeptInMemory {
		oldest, at := "", uint64(0)
		for k, o := range m.transcriptCache {
			if !pinned(k) && (oldest == "" || o.used < at) {
				oldest, at = k, o.used
			}
		}
		if oldest == "" {
			return
		}
		delete(m.transcriptCache, oldest)
	}
}

// pinnedTranscript reports whether a cache key must stay cached: an open view
// shows it (a session transcript or one of its subagents), or a disk save
// waits on it.
func (m model) pinnedTranscript() func(key string) bool {
	var bases []string
	for _, c := range m.main {
		t, ok := c.(transcriptComp)
		if !ok {
			continue
		}
		for _, r := range []subRef{t.activeSub, t.sessionSub} {
			if r.sessionID != "" {
				bases = append(bases, subRef{sessionID: r.sessionID, cacheKey: r.cacheKey}.key())
			}
		}
	}
	return func(key string) bool {
		if _, dirty := m.diskDirty[key]; dirty {
			return true
		}
		for _, base := range bases {
			if key == base || strings.HasPrefix(key, base+"/") {
				return true
			}
		}
		return false
	}
}
