package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
)

// handle is a transcript subscription or terminal attach on a node. The node
// ties both to the channel, so a link switch replays the open on the new link
// with the same id.
type handle struct {
	nodeID string
	open   json.RawMessage // node-local open params; nil until the open succeeds
	have   int             // transcript entries the caller holds (subscriptions)
	// link is the link a subscription's last subscribe went to; an unsubscribe
	// sent while that subscribe awaits its reply goes there too.
	link *nodeChan
	// lost is set, under mu, when the node is lost.
	lost bool
	// replay is set while a link switch reopens a terminal attach; input and
	// resizes wait for it (see termLink).
	replay *termReplay
}

// termReplay is one switch's reopen of a terminal attach. done closes when it
// ends; failed is set before. ended is guarded by mu.
type termReplay struct {
	done   chan struct{}
	failed bool
	ended  bool
}

// termOpen is a terminal.open awaiting its reply. lost is set, under mu, when
// the node is lost first.
type termOpen struct {
	nodeID string
	lost   bool
}

// deltaExtent is the part of a TranscriptDelta that tracking needs; entries
// decode to empty structs, in JSON or CBOR.
type deltaExtent struct {
	SubID     string     `json:"sub_id"`
	FromIndex int        `json:"from_index"`
	Entries   []struct{} `json:"entries"`
}

// subscribe opens a transcript subscription and records it. The handle exists
// before the call so an unsubscribe sent meanwhile still reaches the node; the
// entry count is taken from the reply on the read loop, before any later delta.
// The node ties the subscription to the link the subscribe went out on, so one
// that a switch replaced while the subscribe was in flight is subscribed again
// on the node's current link. A subscribe whose link dies first is sent again
// on the node's next link.
func (m *E2EClient) subscribe(nodeID, subID string, local json.RawMessage, out any) error {
	p, err := api.Decode[api.TranscriptSubscribeParams](local)
	if err != nil {
		return err
	}
	h := &handle{nodeID: nodeID}
	m.mu.Lock()
	nc := m.byNode[nodeID]
	h.link = nc
	m.subs[subID] = h
	m.mu.Unlock()
	if nc == nil {
		m.dropSub(subID, h)
		return fmt.Errorf("client: no channel to node %q", nodeID)
	}
	deadline := time.Now().Add(callTimeoutFor(api.MethodTranscriptSubscribe))
	for {
		link := nc
		inline := func(r pendingReply) {
			if r.rpcErr != nil {
				return
			}
			// A reply without a delta leaves the caller's entry count as it was.
			have := p.HaveEntries
			if len(r.result) > 0 && string(r.result) != "null" {
				var d deltaExtent
				if err := r.enc.Unmarshal(r.result, &d); err != nil {
					return
				}
				have = min(d.FromIndex, p.HaveEntries) + len(d.Entries)
			}
			m.mu.Lock()
			defer m.mu.Unlock()
			if m.subs[subID] != h {
				return // unsubscribed or lost meanwhile
			}
			h.open, h.have = local, have
			if cur := m.byNode[nodeID]; cur != nil && cur != link {
				h.link = cur
				go m.resubscribe(nodeID, cur, subID, h)
			}
		}
		err = m.callChan(link, api.MethodTranscriptSubscribe, local, out, inline)
		if !linkDied(link, err) {
			break
		}
		next, werr := m.awaitRelink(nodeID, link, deadline, func() bool { return m.subs[subID] != h })
		if werr != nil {
			break
		}
		m.mu.Lock()
		live := m.subs[subID] == h
		if live {
			h.link = next
		}
		m.mu.Unlock()
		if !live {
			break
		}
		nc = next
	}
	m.mu.Lock()
	lost := h.lost
	m.mu.Unlock()
	if err == nil && lost {
		err = fmt.Errorf("client: node %q was lost", nodeID)
	}
	if err != nil {
		m.dropSub(subID, h)
	}
	return err
}

// unsubscribe forgets subscription id before sending the unsubscribe, so
// neither a link switch nor the subscribe's reply subscribes it again. While
// the subscribe awaits its reply, the unsubscribe follows it on its link.
func (m *E2EClient) unsubscribe(id string, params, out any) error {
	method := api.MethodTranscriptUnsubscribe
	if id == "" {
		return &api.RPCError{Code: api.CodeInvalidRequest, Message: method + " requires a handle id"}
	}
	m.mu.Lock()
	h := m.subs[id]
	delete(m.subs, id)
	var link *nodeChan
	if h != nil && h.open == nil {
		link = h.link
	}
	m.wakeRelinkLocked()
	m.mu.Unlock()
	if h == nil {
		return &api.RPCError{Code: api.CodeInvalidRequest, Message: method + ": unknown handle " + id}
	}
	if link == nil {
		return m.callNode(h.nodeID, method, params, out)
	}
	err := m.callChan(link, method, params, out, nil)
	if linkDied(link, err) {
		return nil // the node dropped the subscription with the link
	}
	return err
}

func (m *E2EClient) dropSub(subID string, h *handle) {
	m.mu.Lock()
	if m.subs[subID] == h {
		delete(m.subs, subID)
	}
	m.mu.Unlock()
}

// trackDelta advances a subscription's entry count by a delivered delta.
// base is the count the delta applies to, or -1 for the tracked one.
func (m *E2EClient) trackDelta(params json.RawMessage, base int) {
	var d deltaExtent
	if err := json.Unmarshal(params, &d); err != nil {
		return
	}
	m.mu.Lock()
	if h := m.subs[d.SubID]; h != nil && h.open != nil {
		if base < 0 {
			base = h.have
		}
		h.have = min(d.FromIndex, base) + len(d.Entries)
	}
	m.mu.Unlock()
}

// openTerm opens a terminal attach on nodeID and records it from the reply,
// on the read loop. The node ties the attach to the link the open went out on,
// so one that a switch replaced while the open was in flight is opened again
// on the node's current link, holding input like a switch's replay. An open
// whose link dies first is sent again on the node's next link.
func (m *E2EClient) openTerm(nodeID string, raw, local json.RawMessage, out any) error {
	id, _ := termIDFromParams(raw)
	if id == "" {
		return m.callNode(nodeID, api.MethodTerminalOpen, local, out)
	}
	o := &termOpen{nodeID: nodeID}
	m.mu.Lock()
	nc := m.byNode[nodeID]
	if nc != nil {
		m.termOpens[id] = o
	}
	m.mu.Unlock()
	if nc == nil {
		return fmt.Errorf("client: no channel to node %q", nodeID)
	}
	deadline := time.Now().Add(callTimeoutFor(api.MethodTerminalOpen))
	var err error
	for {
		link := nc
		inline := func(r pendingReply) {
			m.mu.Lock()
			defer m.mu.Unlock()
			if m.termOpens[id] != o {
				return // closed, reopened or lost meanwhile
			}
			delete(m.termOpens, id)
			if r.rpcErr != nil {
				return
			}
			h := &handle{nodeID: nodeID, open: local}
			m.terms[id] = h
			if cur := m.byNode[nodeID]; cur != nil && cur != link {
				h.replay = &termReplay{done: make(chan struct{})}
				go m.replayTerm(nodeID, cur, id, termMark{h, h.replay})
			}
		}
		err = m.callChan(link, api.MethodTerminalOpen, local, out, inline)
		if !linkDied(link, err) {
			break
		}
		next, werr := m.awaitRelink(nodeID, link, deadline, func() bool { return m.termOpens[id] != o })
		if werr != nil {
			break
		}
		nc = next
	}
	m.mu.Lock()
	if m.termOpens[id] == o {
		delete(m.termOpens, id)
	}
	lost := o.lost
	m.mu.Unlock()
	if err == nil && lost {
		return fmt.Errorf("client: node %q was lost", nodeID)
	}
	return err
}

// closeTerm forgets attach id, and an open of it in flight, before sending the
// close, so neither a link switch nor the open's reply records it again.
func (m *E2EClient) closeTerm(id string, params, out any) error {
	if id == "" {
		return &api.RPCError{Code: api.CodeInvalidRequest, Message: api.MethodTerminalClose + " requires a handle id"}
	}
	m.mu.Lock()
	var nodeID string
	if h := m.terms[id]; h != nil {
		nodeID = h.nodeID
	}
	if o := m.termOpens[id]; o != nil {
		nodeID = o.nodeID
	}
	delete(m.terms, id)
	delete(m.termOpens, id)
	m.wakeRelinkLocked()
	m.mu.Unlock()
	if nodeID == "" {
		return &api.RPCError{Code: api.CodeInvalidRequest, Message: api.MethodTerminalClose + ": unknown handle " + id}
	}
	return m.callNode(nodeID, api.MethodTerminalClose, params, out)
}

// trackTermCall keeps a terminal attach's replay params current: a resize
// updates its size.
func (m *E2EClient) trackTermCall(id, method string, params any) {
	if method != api.MethodTerminalResize {
		return
	}
	raw, err := toRaw(params)
	if err != nil {
		return
	}
	p, err := api.Decode[api.TerminalResizeParams](raw)
	if err != nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if h := m.terms[id]; h != nil {
		if open, err := setFields(h.open, map[string]any{"cols": p.Cols, "rows": p.Rows}); err == nil {
			h.open = open
		}
	}
}

// termMark is a terminal attach and the replay markTermReplays set on it.
type termMark struct {
	h *handle
	r *termReplay
}

// markTermReplays marks nodeID's terminal attaches as replaying. It must be
// called with mu held, as the node's link changes, so no input reaches the new
// link before the attach does.
func (m *E2EClient) markTermReplays(nodeID string) map[string]termMark {
	out := map[string]termMark{}
	for id, h := range m.terms {
		if h.nodeID == nodeID {
			h.replay = &termReplay{done: make(chan struct{})}
			out[id] = termMark{h, h.replay}
		}
	}
	return out
}

// endTermReplay releases the calls waiting on h's replay r.
func (m *E2EClient) endTermReplay(h *handle, r *termReplay, failed bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.endTermReplayLocked(h, r, failed)
}

// endTermReplayLocked is endTermReplay with mu held. A replay ends once: one
// the node's loss already failed stays failed.
func (m *E2EClient) endTermReplayLocked(h *handle, r *termReplay, failed bool) {
	if r.ended {
		return
	}
	r.ended, r.failed = true, failed
	if h.replay == r {
		h.replay = nil
	}
	close(r.done)
}

// termLink returns the link for a call on terminal attach id. While the
// attach is being reopened on a new link it waits, so input is sent after the
// attach; it fails when the reopen failed. The link is picked under the same
// lock that confirms no reopen is pending, so a switch cannot slip between.
func (m *E2EClient) termLink(id, method string) (*nodeChan, error) {
	if id == "" {
		return nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: method + " requires a handle id"}
	}
	for {
		m.mu.Lock()
		h := m.terms[id]
		if h == nil {
			m.mu.Unlock()
			return nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: method + ": unknown handle " + id}
		}
		r := h.replay
		if r == nil {
			nc := m.byNode[h.nodeID]
			m.mu.Unlock()
			if nc == nil {
				return nil, fmt.Errorf("client: no channel to node %q", h.nodeID)
			}
			return nc, nil
		}
		m.mu.Unlock()
		<-r.done
		if !r.failed {
			continue
		}
		m.mu.Lock()
		same := m.terms[id] == h && h.replay == nil
		m.mu.Unlock()
		if same {
			return nil, fmt.Errorf("client: terminal %s was not reattached after a link switch", id)
		}
	}
}

// replayTerms opens nodeID's terminal attaches again on next, its new link,
// and releases the input held for each. terms are the attaches marked by
// markTermReplays.
func (m *E2EClient) replayTerms(nodeID string, next *nodeChan, terms map[string]termMark) {
	for id, t := range terms {
		m.replayTerm(nodeID, next, id, t)
	}
	// Terminal changes during the switch were dropped with the old link.
	params, _ := json.Marshal(api.TerminalChanged{NodeID: nodeID})
	select {
	case m.events <- api.Notification{Method: api.MethodTerminalChanged, Params: params}:
	default:
	}
}

// replayTerm opens attach id again on next and releases the input held for
// it by t. A failed open is logged; the handle stays for the next switch. When
// next dies first, the input stays held for the replay on the node's next link.
func (m *E2EClient) replayTerm(nodeID string, next *nodeChan, id string, t termMark) {
	m.mu.Lock()
	// Skipped when closed, or marked again by a later switch.
	if m.terms[id] != t.h || t.h.replay != t.r {
		m.mu.Unlock()
		m.endTermReplay(t.h, t.r, true)
		return
	}
	params := t.h.open
	m.mu.Unlock()
	err := m.callChan(next, api.MethodTerminalOpen, params, nil, nil)
	if linkDied(next, err) {
		// Off the switch's goroutine: the fallback the wait is for runs there.
		go m.awaitReplayRelink(nodeID, next, id, t)
		return
	}
	if err != nil {
		log.Printf("client: node %s: reattach %s after switch failed: %v", nodeID, id, err)
	} else if m.termAbandoned(id) {
		// Closed meanwhile, possibly before the replay reached the node.
		_ = m.callChan(next, api.MethodTerminalClose, api.TerminalCloseParams{TermID: id}, nil, nil)
	}
	m.endTermReplay(t.h, t.r, err != nil)
}

// awaitReplayRelink holds the input waiting on t, a replay of attach id whose
// link next died, until the node's next link: that switch marks the attach
// again, under the same lock, and the input waits on its replay instead. It
// fails the input if the node is lost, the attach closes or no link comes.
func (m *E2EClient) awaitReplayRelink(nodeID string, next *nodeChan, id string, t termMark) {
	deadline := time.Now().Add(callTimeoutFor(api.MethodTerminalOpen))
	_, err := m.awaitRelink(nodeID, next, deadline, func() bool { return t.r.ended || m.terms[id] != t.h })
	if err != nil {
		log.Printf("client: node %s: reattach %s after switch failed: %v", nodeID, id, err)
	}
	m.endTermReplay(t.h, t.r, err != nil)
}

// linkDied reports whether a call on nc failed because nc died, not because
// the node answered it with an error.
func linkDied(nc *nodeChan, err error) bool {
	var rpcErr *api.RPCError
	if err == nil || errors.As(err, &rpcErr) {
		return false
	}
	select {
	case <-nc.done:
		return true
	default:
	}
	if nc.out != nil {
		select {
		case <-nc.out.Done():
			return true
		default:
		}
	}
	return false
}

// errRelinkGone is awaitRelink's error for a call no longer wanted.
var errRelinkGone = errors.New("closed or lost while waiting for a new link")

// awaitRelink waits for nodeID to move off dead, a link that died, and returns
// its new link. It fails once gone, called with mu held, reports the call no
// longer wanted (closed, or the node lost), at deadline, or when the client or
// its gateway connection ends.
func (m *E2EClient) awaitRelink(nodeID string, dead *nodeChan, deadline time.Time, gone func() bool) (*nodeChan, error) {
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	for {
		m.mu.Lock()
		if gone() {
			m.mu.Unlock()
			return nil, errRelinkGone
		}
		if nc := m.byNode[nodeID]; nc != nil && nc != dead {
			m.mu.Unlock()
			return nc, nil
		}
		if m.relink == nil {
			m.relink = make(chan struct{})
		}
		wake := m.relink
		m.mu.Unlock()
		select {
		case <-wake:
		case <-timer.C:
			return nil, fmt.Errorf("client: no new link to node %q in time", nodeID)
		case <-m.trustCtx.Done():
			return nil, errors.New("client closed")
		case <-m.peer.Done():
			return nil, errors.New("client: connection closed")
		}
	}
}

// wakeRelinkLocked wakes the calls in awaitRelink to check again. The caller
// holds mu.
func (m *E2EClient) wakeRelinkLocked() {
	if m.relink != nil {
		close(m.relink)
		m.relink = nil
	}
}

// termAbandoned reports whether attach id was closed with no newer open of id
// recorded or in flight: a close sent then would end the newer attach.
func (m *E2EClient) termAbandoned(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.terms[id] == nil && m.termOpens[id] == nil
}

// dropHandlesLocked forgets a lost node's handles and opens in flight, failing
// the calls waiting on a replay. Each terminal attach is reported exited, as
// the node can no longer report it. The caller holds mu.
func (m *E2EClient) dropHandlesLocked(nodeID string) {
	for id, h := range m.terms {
		if h.nodeID != nodeID {
			continue
		}
		delete(m.terms, id)
		if h.replay != nil {
			m.endTermReplayLocked(h, h.replay, true)
		}
		params, _ := json.Marshal(api.TerminalExited{TermID: id, Reason: api.TermExitedDetached})
		select {
		case m.events <- api.Notification{Method: api.MethodTerminalExited, Params: params}:
		default:
		}
	}
	for id, o := range m.termOpens {
		if o.nodeID == nodeID {
			o.lost = true
			delete(m.termOpens, id)
		}
	}
	for id, h := range m.subs {
		if h.nodeID == nodeID {
			h.lost = true
			delete(m.subs, id)
		}
	}
}

// replaySubs opens nodeID's subscriptions again on next, its new link. A
// subscription's catch-up is delivered as a delta, so the caller sees no gap.
// A failed open is logged; the handle stays for the next switch or the
// caller's own resync. A subscription already moved onto next, by its
// subscribe's reply, is skipped.
func (m *E2EClient) replaySubs(nodeID string, next *nodeChan) {
	type replay struct {
		id string
		h  *handle
	}
	var subs []replay
	m.mu.Lock()
	for id, h := range m.subs {
		if h.nodeID == nodeID && h.open != nil && h.link != next {
			h.link = next
			subs = append(subs, replay{id, h})
		}
	}
	m.mu.Unlock()
	for _, r := range subs {
		m.resubscribe(nodeID, next, r.id, r.h)
	}
}

// resubscribe opens subscription id, handle h, again on next, delivering its
// catch-up as a delta.
func (m *E2EClient) resubscribe(nodeID string, next *nodeChan, id string, h *handle) {
	m.mu.Lock()
	if m.subs[id] != h {
		m.mu.Unlock()
		return
	}
	have := h.have
	params, err := setFields(h.open, map[string]any{"have_entries": have})
	m.mu.Unlock()
	if err != nil {
		return
	}
	inline := func(rep pendingReply) {
		if rep.rpcErr != nil {
			return
		}
		res := rep.result
		if rep.enc == api.EncodingCBOR {
			var cerr error
			if res, cerr = api.CBORToJSON(res); cerr != nil {
				return
			}
		}
		m.mu.Lock()
		live := m.subs[id] == h
		m.mu.Unlock()
		if !live {
			return
		}
		m.trackDelta(res, have)
		select {
		case m.events <- api.Notification{Method: api.MethodTranscriptDelta, Params: res}:
		default:
		}
	}
	if err := m.callChan(next, api.MethodTranscriptSubscribe, params, nil, inline); err != nil {
		log.Printf("client: node %s: resubscribe %s after switch failed: %v", nodeID, id, err)
	} else if m.handleGone(m.subs, id) {
		// Unsubscribed meanwhile, possibly before the replay reached the node.
		_ = m.callChan(next, api.MethodTranscriptUnsubscribe, api.TranscriptUnsubscribeParams{SubID: id}, nil, nil)
	}
}

// handleGone reports whether id was closed. A handle reopened under the same
// id is not gone: closing it would end the caller's new open.
func (m *E2EClient) handleGone(handles map[string]*handle, id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return handles[id] == nil
}
