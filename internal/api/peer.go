package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// DispatchFunc handles an incoming request. params is the raw JSON params (may be
// nil); the returned value is marshaled as the result. ctx is cancelled when the
// peer's connection closes.
type DispatchFunc func(ctx context.Context, method string, params json.RawMessage) (any, error)

// PeerOptions configures a Peer's inbound behavior.
type PeerOptions struct {
	// Dispatch handles requests the remote end issues. Nil means this peer serves
	// no methods (every inbound request gets method-not-found).
	Dispatch DispatchFunc
	// OnNotify receives notifications the remote end sends. Nil drops them.
	OnNotify func(Notification)
	// OnRelayFrame receives frames carrying a Route header (relayed E2E frames),
	// along with the source Peer so the gateway can enforce channel ownership. Set
	// on the gateway (to forward by chan_id) and on endpoints (to decrypt Body).
	// Nil drops relay frames — they never reach Dispatch/OnNotify/the pending path.
	OnRelayFrame func(*Peer, RelayFrame)
	// BaseContext is the parent of each served request's context (so values like
	// an auth Principal flow to handlers). Defaults to context.Background().
	BaseContext context.Context
	// Request, when set, wraps each served request's context before dispatch.
	// It runs on the read loop, so it sees requests in the order they arrive,
	// and must not wait on the connection. The after it returns, when
	// non-nil, runs once the response is written.
	Request func(ctx context.Context, method string) (_ context.Context, after func())
	// InOrder, when set, picks the requests that are served one at a time per
	// key in the order they arrive; others are served concurrently.
	InOrder OrderKey
	// KeepaliveInterval > 0 pings the remote every interval; used to detect a
	// half-open link that never errors on read. Zero disables keepalive.
	KeepaliveInterval time.Duration
	// KeepaliveTimeout bounds each ping's wait for a reply. Defaults to KeepaliveInterval.
	KeepaliveTimeout time.Duration
	// KeepaliveFailureThreshold is how many consecutive failed pings close the
	// peer; an answered ping resets the count. Defaults to 1.
	KeepaliveFailureThreshold int
	// WriteTimeout bounds how long a single frame write may block, so one stuck
	// consumer can't wedge a shared writer (e.g. a slow terminal viewer blocking
	// the node uplink). Exceeding it errors and closes the peer. Zero uses
	// defaultWriteTimeout; a negative value disables the deadline.
	WriteTimeout time.Duration
}

// Link keepalive defaults, shared by every long-lived connection (node uplinks in
// both directions, client<->gateway) so all sides agree on how fast a half-open
// link is detected. Two failures ride out a transient blip.
const (
	DefaultKeepaliveInterval = 15 * time.Second
	DefaultKeepaliveTimeout  = 5 * time.Second
	DefaultKeepaliveFailures = 2
)

// defaultWriteTimeout bounds a blocked frame write when WriteTimeout is unset:
// generous enough not to hit a slow-but-live consumer, short enough to drop a
// truly stuck one before it starves the keepalive path.
const defaultWriteTimeout = 10 * time.Second

// writeDeadliner is the optional deadline support on the underlying transport
// (net.Conn satisfies it; an in-memory pipe used in tests does too).
type writeDeadliner interface{ SetWriteDeadline(time.Time) error }

// FrameWriter is optional on the transport: when present the Peer hands it each
// complete framed frame instead of writing to its buffered stream (e.g. one
// WebSocket message per frame).
type FrameWriter interface {
	WriteFrame(enc Encoding, frame []byte) error
}

// Peer is one end of a symmetric JSON-RPC 2.0 connection: it both issues and
// serves requests/notifications over a single stream. The gateway↔node uplink uses
// a Peer directly so both sides can call each other.
type Peer struct {
	rwc io.ReadWriteCloser

	wmu sync.Mutex // serializes writes so frames never interleave
	bw  *bufio.Writer

	mu      sync.Mutex
	nextID  int
	pending map[int]chan message
	inline  map[int]func(Encoding, json.RawMessage, *RPCError)

	dispatch     DispatchFunc
	onNotify     func(Notification)
	onRelayFrame func(*Peer, RelayFrame)
	request      func(context.Context, string) (context.Context, func())
	inOrder      OrderKey
	ordered      Serial // serves the requests inOrder picks
	writeTimeout time.Duration
	remoteCBOR   atomic.Bool

	ctx     context.Context
	cancel  context.CancelFunc
	closeMu sync.Once
	closed  chan struct{}
}

// NewPeer wraps an established connection and starts its read loop.
func NewPeer(rwc io.ReadWriteCloser, opts PeerOptions) *Peer {
	base := opts.BaseContext
	if base == nil {
		base = context.Background()
	}
	ctx, cancel := context.WithCancel(base)
	writeTimeout := opts.WriteTimeout
	if writeTimeout == 0 {
		writeTimeout = defaultWriteTimeout
	}
	p := &Peer{
		rwc:          rwc,
		bw:           bufio.NewWriter(rwc),
		pending:      make(map[int]chan message),
		inline:       make(map[int]func(Encoding, json.RawMessage, *RPCError)),
		dispatch:     opts.Dispatch,
		onNotify:     opts.OnNotify,
		onRelayFrame: opts.OnRelayFrame,
		request:      opts.Request,
		inOrder:      opts.InOrder,
		writeTimeout: writeTimeout,
		ctx:          ctx,
		cancel:       cancel,
		closed:       make(chan struct{}),
	}
	go p.readLoop()
	if opts.KeepaliveInterval > 0 {
		go p.keepalive(opts.KeepaliveInterval, opts.KeepaliveTimeout, opts.KeepaliveFailureThreshold)
	}
	return p
}

// keepalive pings the remote every interval and closes the peer after threshold
// consecutive unanswered pings (any reply resets the streak). Catches a half-open
// connection whose read side never errors. Stops when the peer closes.
func (p *Peer) keepalive(interval, timeout time.Duration, threshold int) {
	if timeout <= 0 {
		timeout = interval
	}
	if threshold < 1 {
		threshold = 1
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	fails := 0
	for {
		select {
		case <-p.closed:
			return
		case <-t.C:
			ctx, cancel := context.WithTimeout(p.ctx, timeout)
			err := p.CallContext(ctx, MethodPing, nil, nil)
			cancel()
			if answered(err) {
				fails = 0
				continue
			}
			if fails++; fails >= threshold {
				_ = p.Abort() // the remote cannot answer a close handshake
				return
			}
		}
	}
}

// answered: a protocol-level error reply still proves the remote is alive and
// processing frames — only a transport failure (closed connection, no reply within
// the timeout) means the link is gone. Treating an error reply as a miss would let
// a remote's dispatch policy tear down its own healthy link.
func answered(err error) bool {
	if err == nil {
		return true
	}
	var rpcErr *RPCError
	return errors.As(err, &rpcErr)
}

// SetRemoteCBOR records whether the remote accepts CBOR frames.
func (p *Peer) SetRemoteCBOR(ok bool) { p.remoteCBOR.Store(ok) }

var _ CBORNegotiator = (*Peer)(nil)

func (p *Peer) RemoteCBOR() bool { return p.remoteCBOR.Load() }

// Done is closed when the peer's read loop ends (connection closed or errored).
func (p *Peer) Done() <-chan struct{} { return p.closed }

// Close terminates the connection and unblocks in-flight calls.
func (p *Peer) Close() error {
	p.closeMu.Do(func() { p.cancel() })
	return p.rwc.Close()
}

// Abort is Close without a graceful shutdown, for a connection known to be
// dead: a websocket skips the close handshake, which waits up to 5s for a
// remote that cannot answer.
func (p *Peer) Abort() error {
	p.closeMu.Do(func() { p.cancel() })
	if c, ok := p.rwc.(interface{ CloseNow() error }); ok {
		return c.CloseNow()
	}
	return p.rwc.Close()
}

// Call issues a request and unmarshals the result into out (which may be nil).
// It blocks until the reply arrives or the connection closes; use CallContext to
// bound the wait.
func (p *Peer) Call(method string, params, out any) error {
	return p.CallContext(context.Background(), method, params, out)
}

// CallContext is Call with a context: on cancel/deadline it abandons the request
// and returns ctx.Err(), reclaiming the pending slot so a late reply isn't leaked.
func (p *Peer) CallContext(ctx context.Context, method string, params, out any) error {
	return p.CallContextWith(ctx, method, params, out, CallHooks{})
}

// CallInline is Call with inline, which runs on the read loop with the
// reply decoded into out and the reply's error, before any later frame is
// read. A notification the remote sends after its reply thus reaches OnNotify
// after inline. inline does not run when no reply comes.
func (p *Peer) CallInline(method string, params, out any, inline func(error)) error {
	var replyErr error
	err := p.CallContextWith(context.Background(), method, params, nil, CallHooks{
		Inline: func(enc Encoding, result json.RawMessage, rpcErr *RPCError) {
			replyErr = DecodeReply(enc, result, rpcErr, out)
			inline(replyErr)
		},
	})
	if err != nil {
		return err
	}
	return replyErr
}

// DecodeReply is the error of a reply: rpcErr, else the error of decoding
// result into out, which may be nil.
func DecodeReply(enc Encoding, result json.RawMessage, rpcErr *RPCError, out any) error {
	if rpcErr != nil {
		return rpcErr
	}
	if out != nil && len(result) > 0 {
		return enc.Unmarshal(result, out)
	}
	return nil
}

// CallHooks are a call's optional hooks.
type CallHooks struct {
	// Inline sees the reply on the read loop before any later frame is read.
	Inline func(enc Encoding, result json.RawMessage, rpcErr *RPCError)
	// Sent runs once the request is written, with nil, or once the call
	// failed before it was, with the error.
	Sent func(error)
}

// CallContextWith is CallContext with hooks.
func (p *Peer) CallContextWith(ctx context.Context, method string, params, out any, hooks CallHooks) error {
	sent := hooks.Sent
	if sent == nil {
		sent = func(error) {}
	}
	inline := hooks.Inline
	enc, rawParams, err := EncodeParams(method, params, p.RemoteCBOR())
	if err != nil {
		sent(err)
		return err
	}

	p.mu.Lock()
	id := p.nextID
	p.nextID++
	idRaw := json.RawMessage(strconv.Itoa(id))
	resCh := make(chan message, 1)
	p.pending[id] = resCh
	if inline != nil {
		p.inline[id] = inline
	}
	p.mu.Unlock()

	forget := func() {
		p.mu.Lock()
		delete(p.pending, id)
		delete(p.inline, id)
		p.mu.Unlock()
	}

	err = p.send(message{enc: enc, ID: &idRaw, Method: method, Params: rawParams})
	sent(err)
	if err != nil {
		forget()
		return err
	}

	select {
	case resp := <-resCh:
		return DecodeReply(resp.enc, resp.Result, resp.Error, out)
	case <-ctx.Done():
		forget()
		return ctx.Err()
	case <-p.closed:
		return fmt.Errorf("api: connection closed")
	}
}

// Notify sends a one-way notification (no response expected).
func (p *Peer) Notify(method string, params any) error { return p.NotifySeq(method, 0, params) }

// NotifySeq is Notify with a sequence number the remote reads as
// Notification.Seq; 0 sends none.
func (p *Peer) NotifySeq(method string, seq uint64, params any) error {
	enc, raw, err := EncodeParams(method, params, p.RemoteCBOR())
	if err != nil {
		return err
	}
	return p.NotifyEncoded(method, seq, enc, raw)
}

// NotifyEncoded is NotifySeq for params already encoded in enc.
func (p *Peer) NotifyEncoded(method string, seq uint64, enc Encoding, params []byte) error {
	return p.send(message{enc: enc, Method: method, Params: params, Seq: seq})
}

func (p *Peer) send(m message) error {
	b, err := m.marshal()
	if err != nil {
		return err
	}
	return p.SendRawFrame(m.enc, b)
}

// SendRawFrame writes a pre-marshaled payload verbatim, adding the framing for
// enc. A blind gateway uses it to forward a relayed frame's Raw bytes to the
// paired peer without re-encoding — the sealed Body is never touched.
func (p *Peer) SendRawFrame(enc Encoding, payload []byte) error {
	fw, isFW := p.rwc.(FrameWriter)
	var frame []byte
	if isFW {
		frame = appendFrame(nil, enc, payload)
	}
	p.wmu.Lock()
	defer p.wmu.Unlock()
	if p.writeTimeout > 0 {
		if wd, ok := p.rwc.(writeDeadliner); ok {
			_ = wd.SetWriteDeadline(time.Now().Add(p.writeTimeout))
		}
	}
	var err error
	if isFW {
		err = fw.WriteFrame(enc, frame)
	} else {
		err = writeFrame(p.bw, enc, payload)
	}
	if err != nil {
		// A failed or timed-out write leaves the frame half-emitted, so the stream
		// is unusable: drop the peer rather than desync every later frame.
		_ = p.Close()
		return err
	}
	return nil
}

func (p *Peer) readLoop() {
	defer close(p.closed)
	defer p.cancel()
	r := bufio.NewReaderSize(p.rwc, 64*1024)
	for {
		enc, payload, err := readFrame(r)
		if err != nil {
			return
		}
		m, err := unmarshalMessage(enc, payload)
		if err != nil {
			_ = p.send(message{Error: &RPCError{Code: CodeParseError, Message: "parse error"}})
			continue
		}
		if m.isRelay() {
			if p.onRelayFrame != nil {
				p.onRelayFrame(p, m.relayFrame(payload))
			}
			continue
		}
		switch {
		case m.isRequest():
			ctx, after := p.requestContext(m)
			if key, ok := p.orderKey(m); ok {
				p.ordered.Go(key, func() { p.serveRequest(m, ctx, after) })
			} else {
				go p.serveRequest(m, ctx, after)
			}
		case m.isNotification():
			if p.onNotify != nil {
				p.onNotify(Notification{Method: m.Method, Params: m.Params, Enc: m.enc, Seq: m.Seq})
			}
		default: // response: route to the waiting caller by id
			var id int
			if m.ID != nil {
				_ = json.Unmarshal(*m.ID, &id)
			}
			p.mu.Lock()
			ch := p.pending[id]
			inline := p.inline[id]
			delete(p.pending, id)
			delete(p.inline, id)
			p.mu.Unlock()
			if ch != nil {
				if inline != nil {
					inline(m.enc, m.Result, m.Error)
				}
				ch <- m
			}
		}
	}
}

// orderKey returns the key request m is served in order under, if it is.
func (p *Peer) orderKey(m message) (string, bool) {
	if p.inOrder == nil {
		return "", false
	}
	return p.inOrder(m.Method, m.enc, m.Params)
}

// requestContext returns the context to serve request m in, and the work for
// once its response is written.
func (p *Peer) requestContext(m message) (context.Context, func()) {
	ctx := WithNotifier(p.ctx, p)
	if p.request == nil || m.Method == MethodPing || p.dispatch == nil {
		return ctx, nil
	}
	return p.request(ctx, m.Method)
}

func (p *Peer) serveRequest(m message, ctx context.Context, after func()) {
	resp := message{enc: m.enc, ID: m.ID}
	// ping is a transport-level liveness probe, answered by the Peer itself so no
	// application dispatch policy can break its own link's keepalive. Handlers may
	// still register ping for callers that reach dispatch without a Peer (for example,
	// a caller of Node.DispatchFunc).
	if m.Method == MethodPing {
		resp.Result, _ = m.enc.Marshal(nil)
		_ = p.send(resp)
		return
	}
	if p.dispatch == nil {
		resp.Error = &RPCError{Code: CodeMethodNotFound, Message: "method not found: " + m.Method}
		_ = p.send(resp)
		return
	}
	resp.Result, resp.Error = Serve(ctx, p.dispatch, m.enc, m.Method, m.Params)
	_ = p.send(resp)
	if after != nil {
		after()
	}
}

// Serve dispatches a request whose params are encoded in enc and returns the
// result encoded in enc. CBOR params are decoded by WithCBORParams, so dispatch
// sees no params for them.
func Serve(ctx context.Context, dispatch DispatchFunc, enc Encoding, method string, params []byte) ([]byte, *RPCError) {
	if enc == EncodingCBOR {
		var rpcErr *RPCError
		if ctx, rpcErr = WithCBORParams(ctx, method, params); rpcErr != nil {
			return nil, rpcErr
		}
		params = nil
	}
	result, err := dispatch(ctx, method, params)
	if err != nil {
		if rpcErr, ok := err.(*RPCError); ok {
			return nil, rpcErr
		}
		return nil, &RPCError{Code: CodeInternalError, Message: err.Error()}
	}
	raw, err := enc.Marshal(result)
	if err != nil {
		return nil, &RPCError{Code: CodeInternalError, Message: err.Error()}
	}
	return raw, nil
}
