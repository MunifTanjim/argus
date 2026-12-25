package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/MunifTanjim/argus/internal/api"
)

// handle is a transcript subscribe or terminal open in flight on a node. The
// node keeps the subscriptions and attaches in the link session, which a
// switch resumes on the new link; the client tracks them to route their calls
// and to drop them when the node, or its session, is lost.
type handle struct {
	nodeID string
	// lost is set, under mu, when the node is lost.
	lost bool
	// settled is closed once the open has replied and, when a free was
	// sent, its free has replied too.
	settled chan struct{}
}

// settle closes h.settled after freeing subs or terms on nc, when free is
// set.
func (m *E2EClient) settle(h *handle, nc *nodeChan, free bool, subs, terms []string) {
	if !free {
		close(h.settled)
		return
	}
	go func() {
		m.freeHandles(nc, subs, terms)
		close(h.settled)
	}()
}

// inflight counts calls in flight, and tells a waiter when none is.
type inflight struct {
	mu   sync.Mutex
	n    int
	idle chan struct{} // closed when n reaches 0; nil while none waits
}

func (f *inflight) begin() {
	f.mu.Lock()
	f.n++
	f.mu.Unlock()
}

func (f *inflight) end() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.n--; f.n == 0 && f.idle != nil {
		close(f.idle)
		f.idle = nil
	}
}

// drained returns a channel closed once no call is in flight.
func (f *inflight) drained() <-chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.n == 0 {
		return closedCh
	}
	if f.idle == nil {
		f.idle = make(chan struct{})
	}
	return f.idle
}

var closedCh = func() chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}()

// linkSwitch is a node's link switch in progress. New transcript subscribes
// and terminal opens wait for released, so none goes out on the old link
// once the switch has started.
type linkSwitch struct {
	released chan struct{}
	// settled is set, under mu, by whichever of the resume reply and the
	// switch giving up on it comes first.
	settled bool
}

// releaseLocked lets the held opens go, and a switch waiting for the opens
// in flight stop waiting. The caller holds mu.
func (sw *linkSwitch) releaseLocked() {
	select {
	case <-sw.released:
	default:
		close(sw.released)
	}
}

// pickOpenLocked returns nodeID's link for a transcript subscribe or terminal
// open, with the call counted in its calls and opens. It waits for a
// switch in progress. The caller holds mu; it is released while waiting.
func (m *E2EClient) pickOpenLocked(nodeID string) (*nodeChan, error) {
	for {
		if err := m.waitSwitchLocked(nodeID); err != nil {
			return nil, err
		}
		nc, err := m.pickLinkLocked(nodeID)
		if err != nil {
			return nil, err
		}
		// A wait for the node's open released mu: a switch may have begun.
		if m.switchLocked(nodeID) == nil {
			nc.opens.begin()
			return nc, nil
		}
		nc.calls.end()
	}
}

// waitSwitchLocked waits until nodeID has no link switch in progress, or the
// client closes. It is called and returns with mu held.
func (m *E2EClient) waitSwitchLocked(nodeID string) error {
	for {
		sw := m.switchLocked(nodeID)
		if sw == nil {
			return nil
		}
		m.mu.Unlock()
		select {
		case <-sw.released:
		case <-m.trustCtx.Done():
			m.mu.Lock()
			return errors.New("client closed")
		}
		m.mu.Lock()
	}
}

// subscribe opens transcript subscription subID on nodeID.
func (m *E2EClient) subscribe(nodeID, subID string, local json.RawMessage, out any) error {
	return m.openHandle(nodeID, subID, api.MethodTranscriptSubscribe, local, out, m.subOpens, m.subs)
}

// unsubscribe forgets subscription id, and a subscribe of it in flight,
// before sending the unsubscribe, so the subscribe's reply does not record it
// again.
func (m *E2EClient) unsubscribe(id string, params, out any) error {
	method := api.MethodTranscriptUnsubscribe
	if id == "" {
		return &api.RPCError{Code: api.CodeInvalidRequest, Message: method + " requires a handle id"}
	}
	nodeID := m.forgetHandle(id, m.subOpens, m.subs)
	if nodeID == "" {
		return &api.RPCError{Code: api.CodeInvalidRequest, Message: method + ": unknown handle " + id}
	}
	return m.callNode(nodeID, method, params, out)
}

// openTerm opens a terminal attach on nodeID.
func (m *E2EClient) openTerm(nodeID string, raw, local json.RawMessage, out any) error {
	id, _ := termIDFromParams(raw)
	return m.openHandle(nodeID, id, api.MethodTerminalOpen, local, out, m.termOpens, m.terms)
}

// openHandle calls method, a transcript subscribe or terminal open, for
// handle id on nodeID. opens holds the open while it is in flight, so a call
// on the handle meanwhile still routes; its reply records the handle in
// handles, on the read loop, before any later notification for it. An open
// without an id is not tracked. A node lost meanwhile fails the open, and the
// handle is freed on the node unless a newer open took its id.
func (m *E2EClient) openHandle(nodeID, id, method string, local json.RawMessage, out any, opens map[string]*handle, handles map[string]string) error {
	h := &handle{nodeID: nodeID, settled: make(chan struct{})}
	m.mu.Lock()
	nc, err := m.pickOpenLocked(nodeID)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	if id != "" {
		opens[id] = h
	}
	m.mu.Unlock()
	var inline func(pendingReply)
	if id != "" {
		inline = func(r pendingReply) {
			m.mu.Lock()
			defer m.mu.Unlock()
			if opens[id] != h {
				return // ended, reopened or lost meanwhile
			}
			delete(opens, id)
			if r.rpcErr == nil {
				handles[id] = nodeID
			}
		}
	}
	err = m.callCounted(nc, method, local, out, inline, nil)
	m.mu.Lock()
	nc.opens.end()
	if id != "" && opens[id] == h {
		delete(opens, id)
	}
	lost := h.lost
	_, newer := handles[id]
	if !newer {
		_, newer = opens[id]
	}
	m.mu.Unlock()
	var subs, terms []string
	if method == api.MethodTranscriptSubscribe {
		subs = []string{id}
	} else {
		terms = []string{id}
	}
	m.settle(h, nc, err == nil && lost && id != "" && !newer, subs, terms)
	if err == nil && lost {
		return fmt.Errorf("client: node %q was lost", nodeID)
	}
	return err
}

// forgetHandle forgets handle id and an open of it in flight, and returns its
// node, "" if unknown.
func (m *E2EClient) forgetHandle(id string, opens map[string]*handle, handles map[string]string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	nodeID := handles[id]
	if h := opens[id]; h != nil {
		nodeID = h.nodeID
	}
	delete(handles, id)
	delete(opens, id)
	return nodeID
}

// closeTerm forgets attach id, and an open of it in flight, before sending the
// close, so the open's reply does not record it again. While the node resumes
// the link session, the close carries the input_seq of the last input sent
// for the terminal, so the node closes it only once that input has finished,
// also when an earlier link carries it.
func (m *E2EClient) closeTerm(id string, params, out any, sent func(error)) error {
	if id == "" {
		return &api.RPCError{Code: api.CodeInvalidRequest, Message: api.MethodTerminalClose + " requires a handle id"}
	}
	nodeID := m.forgetHandle(id, m.termOpens, m.terms)
	if nodeID == "" {
		return &api.RPCError{Code: api.CodeInvalidRequest, Message: api.MethodTerminalClose + ": unknown handle " + id}
	}
	nc, err := m.pickLink(nodeID)
	if err != nil {
		return err
	}
	if last := nc.sess.Load().lastInputSeq("t:" + id); last > 0 {
		raw, err := toRaw(params)
		if err == nil {
			params, err = setField(raw, "last_input_seq", last)
		}
		if err != nil {
			nc.calls.end()
			return err
		}
	}
	return m.callCounted(nc, api.MethodTerminalClose, params, out, nil, sent)
}

// termNode returns the node of terminal attach id, for a call on it.
func (m *E2EClient) termNode(id, method string) (string, error) {
	if id == "" {
		return "", &api.RPCError{Code: api.CodeInvalidRequest, Message: method + " requires a handle id"}
	}
	m.mu.Lock()
	nodeID, ok := m.terms[id]
	m.mu.Unlock()
	if !ok {
		return "", &api.RPCError{Code: api.CodeInvalidRequest, Message: method + ": unknown handle " + id}
	}
	return nodeID, nil
}

// callInput is callNode for an input call. While the node resumes the link
// session, the call carries input_seq, numbering it among the session's
// input for its target, so the node applies the input in the order it was
// sent also across a link switch. written, when set, runs once the request
// is written, with nil, or has failed to be, with the error.
func (m *E2EClient) callInput(nodeID, method string, params, out any, written func(error)) error {
	target, err := inputTarget(method, params)
	if err != nil {
		return err
	}
	// Counted as input under the pick's lock: a refused resume settling
	// after the pick waits for this call (see priorGate).
	m.mu.Lock()
	nc, err := m.pickLinkLocked(nodeID)
	if err == nil {
		nc.inputs.begin()
	}
	m.mu.Unlock()
	if err != nil {
		return err
	}
	callHook(m.hooks.afterInputPick, nodeID)
	sess := nc.sess.Load()
	release, err := m.passPriorGate(nodeID, sess)
	if err != nil {
		nc.calls.end()
		nc.inputs.end()
		return err
	}
	params, unlock, err := sess.numberInput(target, params)
	if err != nil {
		release()
		nc.calls.end()
		nc.inputs.end()
		return err
	}
	done := func(err error) {
		if unlock != nil {
			unlock()
		}
		release()
		if written != nil {
			written(err)
		}
	}
	err = m.callCounted(nc, method, params, out, nil, done)
	if errors.Is(err, errCallTimeout) {
		// Before the count drops: a refused resume's gate sees it.
		nc.inputTimedOut.Store(true)
	}
	nc.inputs.end()
	return err
}

// priorGate holds the input of a session that a refused resume started
// until the input calls in flight on the old session's link have ended,
// since input_seq cannot order input across the two sessions. If one of
// those calls timed out, the old link is closed first, so its input cannot
// land after the new session's. Input passes the gate one at a time in
// arrival order; each holds its turn until its request is written. The
// session drops the gate once it is open and nothing waits.
type priorGate struct {
	old *nodeChan

	mu    sync.Mutex
	open  bool
	busy  bool // an input that passed is not yet written
	queue []chan struct{}
}

// holdPriorInput gates s's input on old's input in flight.
func (m *E2EClient) holdPriorInput(s *nodeSession, old *nodeChan) {
	g := &priorGate{old: old}
	s.prior.Store(g)
	go func() {
		select {
		case <-old.inputs.drained():
			if old.inputTimedOut.Load() {
				old.close()
			}
		case <-old.done:
		case <-m.trustCtx.Done():
			return
		}
		g.mu.Lock()
		defer g.mu.Unlock()
		g.open = true
		g.advanceLocked(s)
	}()
}

// passPriorGate waits for s's prior gate, if any, to let an input call pass
// and returns the func that ends its turn.
func (m *E2EClient) passPriorGate(nodeID string, s *nodeSession) (func(), error) {
	g := s.prior.Load()
	if g == nil {
		return func() {}, nil
	}
	var once sync.Once
	release := func() {
		once.Do(func() {
			g.mu.Lock()
			defer g.mu.Unlock()
			g.busy = false
			g.advanceLocked(s)
		})
	}
	g.mu.Lock()
	if g.open && !g.busy && len(g.queue) == 0 {
		g.busy = true
		g.mu.Unlock()
		return release, nil
	}
	turn := make(chan struct{})
	g.queue = append(g.queue, turn)
	g.mu.Unlock()
	callHook(m.hooks.beforePriorInputWait, nodeID)
	select {
	case <-turn:
		return release, nil
	case <-m.trustCtx.Done():
		return nil, errors.New("client closed")
	}
}

// advanceLocked gives the next waiting input its turn, or drops the gate
// from s once it is open and nothing waits.
func (g *priorGate) advanceLocked(s *nodeSession) {
	if !g.open || g.busy {
		return
	}
	if len(g.queue) == 0 {
		s.prior.CompareAndSwap(g, nil)
		return
	}
	turn := g.queue[0]
	g.queue = g.queue[1:]
	g.busy = true
	close(turn)
}

// abandon closes the old link while its input is still awaited: the
// session behind the gate is gone, and input on a later link must not be
// overtaken by the old link's.
func (g *priorGate) abandon() {
	g.mu.Lock()
	open := g.open
	g.mu.Unlock()
	if !open {
		g.old.close()
	}
}

// numberInput returns params with the next input_seq for target, and a sent
// to run once the request is written, when the node resumes s; else params
// as they are and a nil sent. Input numbered meanwhile waits for sent.
func (s *nodeSession) numberInput(target string, params any) (any, func(), error) {
	s.mu.Lock()
	resumes := s.token != ""
	s.mu.Unlock()
	if !resumes {
		return params, nil, nil
	}
	s.inputMu.Lock()
	seq := s.inputSeqs[target] + 1
	params, err := withInputSeq(params, seq)
	if err != nil {
		s.inputMu.Unlock()
		return nil, nil, err
	}
	if s.inputSeqs == nil {
		s.inputSeqs = map[string]uint64{}
	}
	s.inputSeqs[target] = seq
	return params, s.inputMu.Unlock, nil
}

// lastInputSeq returns the input_seq of the last input numbered for target,
// 0 when none was or the session does not resume. It waits for input being
// numbered to be written.
func (s *nodeSession) lastInputSeq(target string) uint64 {
	s.mu.Lock()
	resumes := s.token != ""
	s.mu.Unlock()
	if !resumes {
		return 0
	}
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	return s.inputSeqs[target]
}

// inputTarget returns what an input call's input_seq counts within: its
// terminal for terminal.input, else its session.
func inputTarget(method string, params any) (string, error) {
	if method == api.MethodTerminalInput {
		id, err := handleTermID(params)
		return "t:" + id, err
	}
	raw, err := toRaw(params)
	if err != nil {
		return "", err
	}
	id, err := sessionIDFromParams(raw)
	return "s:" + id, err
}

// withInputSeq returns input call params with input_seq set to seq.
func withInputSeq(params any, seq uint64) (any, error) {
	if p, ok := params.(api.TerminalInputParams); ok {
		p.InputSeq = seq
		return p, nil
	}
	raw, err := toRaw(params)
	if err != nil {
		return nil, err
	}
	return setField(raw, "input_seq", seq)
}

// inFlightLocked returns nodeID's transcript subscribes and terminal opens in
// flight. The caller holds mu.
func (m *E2EClient) inFlightLocked(nodeID string) []*handle {
	var out []*handle
	for _, opens := range []map[string]*handle{m.subOpens, m.termOpens} {
		for _, h := range opens {
			if h.nodeID == nodeID {
				out = append(out, h)
			}
		}
	}
	return out
}

// nodeHandlesLocked returns nodeID's transcript subscriptions and terminal
// attaches, without opens in flight: those are freed when they reply. The
// caller holds mu.
func (m *E2EClient) nodeHandlesLocked(nodeID string) (subs, terms []string) {
	return handlesOn(m.subs, nodeID), handlesOn(m.terms, nodeID)
}

// handlesOn returns the ids in handles on nodeID.
func handlesOn(handles map[string]string, nodeID string) []string {
	var ids []string
	for id, n := range handles {
		if n == nodeID {
			ids = append(ids, id)
		}
	}
	return ids
}

// freeHandles ends subscriptions subs and attaches terms on nc, best effort:
// the client dropped them, but the node may still hold them in the session nc
// carries. It returns once every free has replied.
func (m *E2EClient) freeHandles(nc *nodeChan, subs, terms []string) {
	var wg sync.WaitGroup
	free := func(method string, params any) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = m.callChan(nc, method, params, nil, nil)
		}()
	}
	for _, id := range subs {
		free(api.MethodTranscriptUnsubscribe, api.TranscriptUnsubscribeParams{SubID: id})
	}
	for _, id := range terms {
		free(api.MethodTerminalClose, api.TerminalCloseParams{TermID: id})
	}
	wg.Wait()
}

// dropHandlesLocked forgets a lost node's handles and opens in flight. Each
// terminal attach is reported exited, as the node can no longer report it.
// The caller holds mu.
func (m *E2EClient) dropHandlesLocked(nodeID string) {
	for _, id := range handlesOn(m.terms, nodeID) {
		delete(m.terms, id)
		params, _ := json.Marshal(api.TerminalExited{TermID: id, Reason: api.TermExitedDetached})
		m.emit(api.Notification{Method: api.MethodTerminalExited, Params: params})
	}
	for _, id := range handlesOn(m.subs, nodeID) {
		delete(m.subs, id)
	}
	for _, opens := range []map[string]*handle{m.subOpens, m.termOpens} {
		for id, h := range opens {
			if h.nodeID == nodeID {
				h.lost = true
				delete(opens, id)
			}
		}
	}
}
