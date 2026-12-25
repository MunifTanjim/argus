package gateway

import (
	"encoding/json"
	"sort"
	"sync"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
)

// DefaultOfflineGrace is how long a disconnected node stays visible
// (marked Offline) before the aggregator removes it.
const DefaultOfflineGrace = 30 * time.Second

// Aggregator tracks roster liveness across all sources; session state flows
// through the relay layer.
type Aggregator struct {
	grace time.Duration

	mu         sync.Mutex
	sources    map[string]*srcState
	rosterSubs map[int]chan api.NodeEvent
	nextRoster int
}

type srcState struct {
	src    Source
	stop   chan struct{}
	halted bool
	online bool
	timer  *time.Timer
}

// New returns an empty Aggregator. grace <= 0 uses DefaultOfflineGrace.
func New(grace time.Duration) *Aggregator {
	if grace <= 0 {
		grace = DefaultOfflineGrace
	}
	return &Aggregator{
		grace:      grace,
		sources:    make(map[string]*srcState),
		rosterSubs: make(map[int]chan api.NodeEvent),
	}
}

// Nodes lists the connected nodes sorted by label, so a client can pick a spawn
// target independent of which nodes already have sessions.
func (a *Aggregator) Nodes() []api.NodeInfo {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]api.NodeInfo, 0, len(a.sources))
	for id, st := range a.sources {
		out = append(out, api.NodeInfo{
			ID:           id,
			Label:        st.src.Label(),
			Version:      st.src.Version(),
			Capabilities: st.src.Capabilities(),
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	return out
}

// SoleNode returns the id of the only connected node, or "" when zero or more than
// one are connected.
func (a *Aggregator) SoleNode() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.sources) != 1 {
		return ""
	}
	for id := range a.sources {
		return id
	}
	return ""
}

// NodeLabel returns the human label for a registered node id, or "" if unknown.
func (a *Aggregator) NodeLabel(nodeID string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if st := a.sources[nodeID]; st != nil {
		return st.src.Label()
	}
	return ""
}

// AddSource registers a source and starts a liveness watcher. A reconnect under the
// same node id replaces the prior source (cancelling its pending removal).
//
// A node can redial before its old uplink is seen dead (a laptop switching
// networks). Channels are bound to the uplink they were opened on, so the old
// source still online is reported offline first: peers drop their channels to it
// and reopen them on the online event, instead of ignoring it as a duplicate.
func (a *Aggregator) AddSource(src Source) {
	a.mu.Lock()
	evType := api.NodeEventAdded
	var evs []api.NodeEvent
	if old, ok := a.sources[src.ID()]; ok {
		old.halt()
		evType = api.NodeEventOnline
		if old.online {
			old.online = false
			evs = append(evs, api.NodeEvent{Type: api.NodeEventOffline, Node: descriptor(src.ID(), old)})
		}
	}
	st := &srcState{src: src, stop: make(chan struct{}), online: true}
	a.sources[src.ID()] = st
	evs = append(evs, api.NodeEvent{Type: evType, Node: descriptor(src.ID(), st)})
	a.publishRosterLocked(evs...)
	a.mu.Unlock()
	go a.watchLiveness(st)
}

// p2pUpdater is a source whose direct URLs can change while it is connected.
type p2pUpdater interface {
	setP2PEndpoints(urls []string)
}

// UpdateP2PEndpoints replaces src's direct URLs and publishes an updated
// roster event. It reports false, changing nothing, unless src is the node's
// current, online source.
func (a *Aggregator) UpdateP2PEndpoints(src Source, urls []string) bool {
	u, ok := src.(p2pUpdater)
	if !ok {
		return false
	}
	a.mu.Lock()
	st := a.sources[src.ID()]
	if st == nil || st.src != src || !st.online {
		a.mu.Unlock()
		return false
	}
	u.setP2PEndpoints(urls)
	a.publishRosterLocked(api.NodeEvent{Type: api.NodeEventUpdated, Node: descriptor(src.ID(), st)})
	a.mu.Unlock()
	return true
}

// halt stops a source's goroutine and pending removal timer. Caller holds a.mu.
func (st *srcState) halt() {
	if !st.halted {
		st.halted = true
		close(st.stop)
	}
	if st.timer != nil {
		st.timer.Stop()
		st.timer = nil
	}
}

func (a *Aggregator) watchLiveness(st *srcState) {
	select {
	case <-st.src.Done():
		a.handleGone(st)
	case <-st.stop:
	}
}

func (a *Aggregator) handleGone(st *srcState) {
	nodeID := st.src.ID()
	a.mu.Lock()
	if a.sources[nodeID] != st {
		a.mu.Unlock()
		return
	}
	st.online = false
	st.timer = time.AfterFunc(a.grace, func() { a.removeNode(nodeID, st) })
	a.publishRosterLocked(api.NodeEvent{Type: api.NodeEventOffline, Node: descriptor(nodeID, st)})
	a.mu.Unlock()
}

func (a *Aggregator) removeNode(nodeID string, st *srcState) {
	a.mu.Lock()
	if a.sources[nodeID] != st {
		a.mu.Unlock()
		return
	}
	delete(a.sources, nodeID)
	a.publishRosterLocked(api.NodeEvent{Type: api.NodeEventRemoved, Node: descriptor(nodeID, st)})
	a.mu.Unlock()
}

// Roster lists all known nodes (online + within-grace offline) sorted by label.
func (a *Aggregator) Roster() []api.NodeDescriptor {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]api.NodeDescriptor, 0, len(a.sources))
	for id, st := range a.sources {
		out = append(out, descriptor(id, st))
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	return out
}

func (a *Aggregator) SubscribeRoster() (<-chan api.NodeEvent, func()) {
	ch := make(chan api.NodeEvent, 64)
	a.mu.Lock()
	id := a.nextRoster
	a.nextRoster++
	a.rosterSubs[id] = ch
	a.mu.Unlock()
	return ch, func() {
		a.mu.Lock()
		if _, ok := a.rosterSubs[id]; ok {
			delete(a.rosterSubs, id)
			close(ch)
		}
		a.mu.Unlock()
	}
}

// PublishTrustChanged broadcasts a trust-changed roster event to all subscribers,
// signalling that clients should pull the trust log promptly.
func (a *Aggregator) PublishTrustChanged() {
	a.publishRoster(api.NodeEvent{Type: api.NodeEventTrustChanged})
}

func (a *Aggregator) publishRoster(evs ...api.NodeEvent) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.publishRosterLocked(evs...)
}

// publishRosterLocked sends evs to every subscriber that has room for all of
// them, so a subscriber with a full buffer never gets an offline without its
// online. It never blocks. Caller holds a.mu, the same section that changed the
// roster, so subscribers see events in roster order, and only it sends, so the
// free space cannot shrink mid-loop.
func (a *Aggregator) publishRosterLocked(evs ...api.NodeEvent) {
	for _, ch := range a.rosterSubs {
		if cap(ch)-len(ch) < len(evs) {
			continue
		}
		for _, ev := range evs {
			ch <- ev
		}
	}
}

// descriptor builds the roster view of a source. Caller holds a.mu.
func descriptor(id string, st *srcState) api.NodeDescriptor {
	return api.NodeDescriptor{
		ID:             id,
		Label:          st.src.Label(),
		Version:        st.src.Version(),
		Capabilities:   st.src.Capabilities(),
		IdentityPubKey: st.src.IdentityPubKey(),
		SignerPubKey:   st.src.SignerPubKey(),
		P2PEndpoints:   st.src.P2PEndpoints(),
		LockDisabled:   st.src.LockDisabled(),
		Online:         st.online,
	}
}

// nodeIDFromParams extracts the "node_id" field from raw JSON params.
func nodeIDFromParams(params json.RawMessage) (string, error) {
	var m struct {
		NodeID string `json:"node_id"`
	}
	if len(params) > 0 {
		if err := json.Unmarshal(params, &m); err != nil {
			return "", err
		}
	}
	return m.NodeID, nil
}
