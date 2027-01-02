package node

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/sim"
)

// screenQueue is the frame queue of each stream. A link too slow to drain it
// makes the stream resync at a keyframe rather than fall behind.
const screenQueue = 32

var errScreenUnsupported = &api.RPCError{Code: api.CodeInvalidRequest, Message: "screens not supported on this node"}

// screenBackend serves the targets of one screen kind. *sim.Manager is the
// backend of the simulator kind.
type screenBackend interface {
	List(ctx context.Context) ([]api.ScreenTarget, error)
	Start(ctx context.Context, id string, owner any) (api.ScreenTarget, error)
	Stop(id string, owner any)
	Screenshot(ctx context.Context, id string) ([]byte, error)
	Open(ctx context.Context, id string, owner any, queue int) (sim.Stream, error)
	InputBlocked(ctx context.Context, id string) (sim.InputState, error)
	Release(owner any)
	Close()
}

var _ screenBackend = (*sim.Manager)(nil)

// addScreenKind has the node serve kind through b and announce it in the
// capabilities. Call it before the node identifies to a gateway.
func (d *Node) addScreenKind(kind string, b screenBackend) {
	if d.screens == nil {
		d.screens = map[string]screenBackend{}
	}
	d.screens[kind] = b
	d.caps.Screen = slices.Sorted(maps.Keys(d.screens))
}

// screenKind returns the backend of kind. An empty or unknown kind is refused
// with the valid kinds; a valid kind the node does not serve is refused as
// unsupported.
func (d *Node) screenKind(kind string) (screenBackend, error) {
	if err := api.CheckScreenKind(kind); err != nil {
		return nil, err
	}
	b := d.screens[kind]
	if b == nil {
		return nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: kind + " screens not supported on this node"}
	}
	return b, nil
}

// screenLink returns the hold of the link a screen request arrived on. Screen
// traffic runs only on the local socket and on direct (p…) client channels;
// a relay channel, a channel another node opened, and a request off any link
// are refused.
func screenLink(ctx context.Context) (*sessionHold, error) {
	r := linkReqFrom(ctx)
	if r == nil || r.hold == nil {
		return nil, api.ErrScreenNeedsDirect
	}
	if _, ok := peerNodeFrom(ctx); ok {
		return nil, api.ErrScreenNeedsDirect
	}
	if r.cs == nil {
		return r.hold, nil
	}
	if r.cs.opener != "" || !isDirectChanID(r.cs.ch.ID()) {
		return nil, api.ErrScreenNeedsDirect
	}
	return r.hold, nil
}

// screenStreams holds the open streams of each link and the watchers that end
// them when the link closes.
type screenStreams struct {
	mu     sync.Mutex
	byHold map[*sessionHold]map[string]*screenStream
	watch  map[*sessionHold]struct{}
}

// screenStream is one stream a link opened under a client-chosen id. Its sender
// goroutine writes frames straight to the link's sink: they never enter the
// session's resume ring, so they never follow the session to another link.
type screenStream struct {
	id   string
	hold *sessionHold
	s    sim.Stream
	// quiet ends the stream without screen.closed: a screen.open that reused the id
	// replaced it, and the client knows.
	quiet atomic.Bool
	// byClient is set by screen.close.
	byClient atomic.Bool
	done     chan struct{} // closed when the sender has exited
}

// end closes the stream and waits for its sender.
func (st *screenStream) end() {
	st.s.Close()
	<-st.done
}

// screenReq checks the link and that this node serves screens.
func (d *Node) screenReq(ctx context.Context) (*sessionHold, error) {
	h, err := screenLink(ctx)
	if err != nil {
		return nil, err
	}
	if len(d.screens) == 0 {
		return nil, errScreenUnsupported
	}
	return h, nil
}

// screenParams decodes params, which arrive typed on ctx for a CBOR request.
func screenParams[T any](ctx context.Context, params json.RawMessage) (T, error) {
	if p, ok := api.CBORParams[T](ctx); ok {
		return p, nil
	}
	p, err := api.Decode[T](params)
	if err != nil {
		return p, &api.RPCError{Code: api.CodeInvalidRequest, Message: "invalid params: " + err.Error()}
	}
	return p, nil
}

// simErr maps the simulator kind's errors to replies. An unknown device whose
// error names the connectors that failed to list keeps that detail.
func simErr(id string, err error) error {
	if errors.Is(err, sim.ErrUnknownDevice) {
		msg := "unknown simulator: " + id
		if err != sim.ErrUnknownDevice {
			msg = err.Error()
		}
		return &api.RPCError{Code: api.CodeInvalidRequest, Message: msg}
	}
	if errors.Is(err, sim.ErrNotBooted) {
		return &api.RPCError{Code: api.CodeInvalidRequest, Message: "simulator not booted: " + id}
	}
	return err
}

func errScreenMissing(field string) error {
	return &api.RPCError{Code: api.CodeInvalidRequest, Message: "missing " + field}
}

// handleScreenList lists the targets of the kind in the params, or of every
// kind the node serves when it is empty. A kind whose list fails fails the
// call.
func (d *Node) handleScreenList(ctx context.Context, params json.RawMessage) (any, error) {
	if _, err := d.screenReq(ctx); err != nil {
		return nil, err
	}
	p, err := screenParams[api.ScreenListParams](ctx, params)
	if err != nil {
		return nil, err
	}
	kinds := slices.Sorted(maps.Keys(d.screens))
	if p.Kind != "" {
		if _, err := d.screenKind(p.Kind); err != nil {
			return nil, err
		}
		kinds = []string{p.Kind}
	}
	targets := []api.ScreenTarget{}
	for _, kind := range kinds {
		b := d.screens[kind]
		ts, err := b.List(ctx)
		if err != nil {
			return nil, err
		}
		if p.ProbeInput {
			var wg sync.WaitGroup
			for i := range ts {
				if !ts[i].Ready() {
					continue
				}
				wg.Go(func() {
					in := d.screenInputBlocked(ctx, b, ts[i].ID)
					ts[i].InputBlocked, ts[i].InputBlockedReason = in.Blocked, in.Reason
				})
			}
			wg.Wait()
		}
		targets = append(targets, ts...)
	}
	return api.ScreenListResult{Targets: targets}, nil
}

// screenInputBlocked reports whether the touch and keyboard input of a booted
// target is blocked, and the connector's reason. A failed check counts as not
// blocked.
func (d *Node) screenInputBlocked(ctx context.Context, b screenBackend, id string) sim.InputState {
	in, err := b.InputBlocked(ctx, id)
	if err != nil {
		d.log.Debug("screen: input check failed", "target", id, "err", err)
		return sim.InputState{}
	}
	return in
}

// screenBackendFor returns the backend of kind for a request that names the
// target id.
func (d *Node) screenBackendFor(kind, id string) (screenBackend, error) {
	b, err := d.screenKind(kind)
	if err != nil {
		return nil, err
	}
	if id == "" {
		return nil, errScreenMissing("id")
	}
	return b, nil
}

// screenTarget decodes the params of a request that names one target and
// returns them with the target kind's backend.
func (d *Node) screenTarget(ctx context.Context, params json.RawMessage) (api.ScreenTargetParams, screenBackend, error) {
	p, err := screenParams[api.ScreenTargetParams](ctx, params)
	if err != nil {
		return p, nil, err
	}
	b, err := d.screenBackendFor(p.Kind, p.ID)
	return p, b, err
}

func (d *Node) handleScreenStart(ctx context.Context, params json.RawMessage) (any, error) {
	h, err := d.screenReq(ctx)
	if err != nil {
		return nil, err
	}
	p, b, err := d.screenTarget(ctx, params)
	if err != nil {
		return nil, err
	}
	d.watchScreenLink(h)
	t, err := b.Start(ctx, p.ID, h)
	if err != nil {
		return nil, simErr(p.ID, err)
	}
	if h.ctx.Err() != nil {
		// The link closed during the start, maybe after its watcher ran.
		b.Release(h)
	}
	return t, nil
}

func (d *Node) handleScreenStop(ctx context.Context, params json.RawMessage) (any, error) {
	h, err := d.screenReq(ctx)
	if err != nil {
		return nil, err
	}
	p, b, err := d.screenTarget(ctx, params)
	if err != nil {
		return nil, err
	}
	// Stop closes the link's streams of the target; their senders report
	// screen.closed and drop them.
	b.Stop(p.ID, h)
	return nil, nil
}

func (d *Node) handleScreenScreenshot(ctx context.Context, params json.RawMessage) (any, error) {
	if _, err := d.screenReq(ctx); err != nil {
		return nil, err
	}
	p, b, err := d.screenTarget(ctx, params)
	if err != nil {
		return nil, err
	}
	png, err := b.Screenshot(ctx, p.ID)
	if err != nil {
		return nil, simErr(p.ID, err)
	}
	return api.ScreenScreenshotResult{PNG: png}, nil
}

func (d *Node) handleScreenOpen(ctx context.Context, params json.RawMessage) (any, error) {
	h, err := d.screenReq(ctx)
	if err != nil {
		return nil, err
	}
	p, err := screenParams[api.ScreenOpenParams](ctx, params)
	if err != nil {
		return nil, err
	}
	if p.StreamID == "" {
		return nil, errScreenMissing("stream_id")
	}
	b, err := d.screenBackendFor(p.Kind, p.ID)
	if err != nil {
		return nil, err
	}
	if !h.sink.remoteCBOR() {
		return nil, api.ErrScreenNeedsCBOR
	}
	d.watchScreenLink(h)
	// If the open below fails, the replaced stream stays closed without a
	// screen.closed; the error reply tells the client.
	if old := d.takeScreenStream(h, p.StreamID); old != nil {
		old.quiet.Store(true)
		old.end()
	}
	// The input check runs beside the open; it can take seconds.
	probe := make(chan sim.InputState, 1)
	go func() { probe <- d.screenInputBlocked(ctx, b, p.ID) }()
	s, err := b.Open(ctx, p.ID, h, screenQueue)
	if err != nil {
		return nil, simErr(p.ID, err)
	}
	in := <-probe
	s.SetInputState(in)
	st := &screenStream{id: p.StreamID, hold: h, s: s, done: make(chan struct{})}
	if !d.putScreenStream(st) {
		s.Close()
		return nil, errors.New("screen: link closed")
	}
	// Start sending after the reply, so the client has it before any frame.
	if r, ok := afterReplyFrom(ctx); ok && r.afterFn == nil {
		r.afterFn = func() { go d.sendScreenStream(st) }
	} else {
		go d.sendScreenStream(st)
	}
	return api.ScreenOpenResult{Screen: s.Screen(), InputBlocked: in.Blocked, InputBlockedReason: in.Reason}, nil
}

func (d *Node) handleScreenInput(ctx context.Context, params json.RawMessage) (any, error) {
	h, err := d.screenReq(ctx)
	if err != nil {
		return nil, err
	}
	p, err := screenParams[api.ScreenInputParams](ctx, params)
	if err != nil {
		return nil, err
	}
	st := d.lookupScreenStream(h, p.StreamID)
	if st == nil {
		return nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: "unknown stream_id: " + p.StreamID}
	}
	if err := st.s.Input(p.Data); err != nil {
		if errors.Is(err, sim.ErrInputRefused) {
			return nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: "input refused"}
		}
		return nil, err
	}
	return nil, nil
}

// handleScreenClose closes a stream; screen.closed with reason closed precedes the
// reply. An unknown stream id is not an error: the stream may have ended.
func (d *Node) handleScreenClose(ctx context.Context, params json.RawMessage) (any, error) {
	h, err := d.screenReq(ctx)
	if err != nil {
		return nil, err
	}
	p, err := screenParams[api.ScreenCloseParams](ctx, params)
	if err != nil {
		return nil, err
	}
	if st := d.takeScreenStream(h, p.StreamID); st != nil {
		st.byClient.Store(true)
		st.end()
	}
	return nil, nil
}

// sendScreenStream sends the stream's frames, config and input state changes on
// its link until the stream ends, then reports why with screen.closed, unless the
// link is gone or the stream was replaced.
func (d *Node) sendScreenStream(st *screenStream) {
	defer close(st.done)
	send := func(method string, note any) error {
		enc, b, err := api.EncodeParams(method, note, true)
		if err != nil {
			return err
		}
		return st.hold.sink.sendNote(method, 0, enc, b)
	}
	frames, screens, inputs := st.s.Frames(), st.s.Screens(), st.s.InputStates()
	for frames != nil {
		var what, method string
		var note any
		select {
		case f, ok := <-frames:
			if !ok {
				frames = nil
				continue
			}
			what, method, note = "frame", api.MethodScreenFrame, api.ScreenFrame{StreamID: st.id, Data: f}
		case c := <-screens:
			what, method, note = "config", api.MethodScreenConfig, api.ScreenConfigNote{StreamID: st.id, Screen: c}
		case in := <-inputs:
			what, method, note = "input state", api.MethodScreenInputState, api.ScreenInputState{StreamID: st.id, Blocked: in.Blocked, Reason: in.Reason}
		}
		if err := send(method, note); err != nil {
			d.log.Debug("screen: send "+what+" failed; closing stream", "stream", st.id, "err", err)
			st.s.Close()
		}
	}
	d.dropScreenStream(st)
	if st.hold.ctx.Err() != nil || st.quiet.Load() {
		return
	}
	reason := api.ScreenClosedClosed
	if !st.byClient.Load() {
		switch err := st.s.Err(); {
		case err == nil:
		case errors.Is(err, sim.ErrUpstreamGone):
			reason = api.ScreenClosedExited
		default:
			reason = api.ScreenClosedError
		}
	}
	_ = send(api.MethodScreenClosed, api.ScreenClosed{StreamID: st.id, Reason: reason})
}

// watchScreenLink ends h's leases and streams when its link closes. It registers
// one watcher per link.
func (d *Node) watchScreenLink(h *sessionHold) {
	ss := &d.screenStreams
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if _, ok := ss.watch[h]; ok {
		return
	}
	if ss.watch == nil {
		ss.watch = map[*sessionHold]struct{}{}
	}
	ss.watch[h] = struct{}{}
	context.AfterFunc(h.ctx, func() { d.screenLinkClosed(h) })
}

func (d *Node) screenLinkClosed(h *sessionHold) {
	ss := &d.screenStreams
	ss.mu.Lock()
	streams := ss.byHold[h]
	delete(ss.byHold, h)
	delete(ss.watch, h)
	ss.mu.Unlock()
	for _, b := range d.screens {
		b.Release(h)
	}
	for _, st := range streams {
		st.s.Close()
	}
}

// putScreenStream records st under its link. It reports false when the link has
// closed, so nothing would end st. A stream already under st's id is replaced.
func (d *Node) putScreenStream(st *screenStream) bool {
	ss := &d.screenStreams
	ss.mu.Lock()
	if st.hold.ctx.Err() != nil {
		ss.mu.Unlock()
		return false
	}
	if ss.byHold == nil {
		ss.byHold = map[*sessionHold]map[string]*screenStream{}
	}
	m := ss.byHold[st.hold]
	if m == nil {
		m = map[string]*screenStream{}
		ss.byHold[st.hold] = m
	}
	prev := m[st.id]
	m[st.id] = st
	ss.mu.Unlock()
	if prev != nil {
		// A concurrent screen.open with the same id won the race to open.
		prev.quiet.Store(true)
		prev.s.Close()
	}
	return true
}

func (d *Node) lookupScreenStream(h *sessionHold, id string) *screenStream {
	ss := &d.screenStreams
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return ss.byHold[h][id]
}

// takeScreenStream removes and returns h's stream id.
func (d *Node) takeScreenStream(h *sessionHold, id string) *screenStream {
	ss := &d.screenStreams
	ss.mu.Lock()
	defer ss.mu.Unlock()
	st := ss.byHold[h][id]
	if st != nil {
		ss.deleteLocked(st)
	}
	return st
}

// dropScreenStream removes st if it is still recorded.
func (d *Node) dropScreenStream(st *screenStream) {
	ss := &d.screenStreams
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.byHold[st.hold][st.id] == st {
		ss.deleteLocked(st)
	}
}

func (ss *screenStreams) deleteLocked(st *screenStream) {
	m := ss.byHold[st.hold]
	delete(m, st.id)
	if len(m) == 0 {
		delete(ss.byHold, st.hold)
	}
}

// closeScreenStreams closes every stream, as the node stops.
func (d *Node) closeScreenStreams() {
	ss := &d.screenStreams
	ss.mu.Lock()
	var all []*screenStream
	for _, m := range ss.byHold {
		for _, st := range m {
			all = append(all, st)
		}
	}
	ss.mu.Unlock()
	for _, st := range all {
		st.s.Close()
	}
}

func (d *Node) screenStreamCountForTest() int {
	ss := &d.screenStreams
	ss.mu.Lock()
	defer ss.mu.Unlock()
	n := 0
	for _, m := range ss.byHold {
		n += len(m)
	}
	return n
}

func (d *Node) screenHoldCountForTest() int {
	ss := &d.screenStreams
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return len(ss.watch)
}
