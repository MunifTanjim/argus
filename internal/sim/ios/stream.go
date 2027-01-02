package ios

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/sim"
)

// Server-to-client socket tags: tagScreenConfig carries the screen config
// JSON, and tagInputAck is serve-sim's reply to an input frame that carries an
// ack id. Every other server tag is ignored.
const (
	tagScreenConfig byte = 0x82
	tagInputAck     byte = 0x84
)

const (
	maxOpenFailures = 3
	retryDelay      = 20 * time.Millisecond
	drainPoll       = 16 * time.Millisecond
)

// httpClient bounds the wait for response headers only. The body has no
// deadline: a static screen can send nothing for long periods.
var httpClient = &http.Client{Transport: func() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = 10 * time.Second
	return t
}()}

// Endpoint locates a running serve-sim server.
type Endpoint struct {
	Origin string
}

// Stream reads the AVCC video of one simulator from serve-sim and sends input
// to it. It is the connector's sim.Stream.
type Stream struct {
	ep   Endpoint
	udid string
	// blockedReason is the reason reported when serve-sim refuses input.
	blockedReason string
	ctx           context.Context
	cancel        context.CancelFunc
	ws            *websocket.Conn

	frames      chan sim.Frame
	screens     chan api.ScreenGeometry
	inputStates chan sim.InputState
	wg          sync.WaitGroup

	// ackSeq is the last ack id sent. lastAck is the newest ack id applied,
	// read and written only by the socket reader.
	ackSeq  atomic.Uint64
	lastAck uint64

	mu     sync.Mutex
	screen api.ScreenGeometry
	input  sim.InputState
	err    error
}

var _ sim.Stream = (*Stream)(nil)

// orientations are the orientation names serve-sim reports and api.ScreenGeometry
// uses.
var orientations = map[string]bool{
	"portrait": true, "portrait_upside_down": true, "landscape_left": true, "landscape_right": true,
}

// parseScreen translates serve-sim's screen config JSON into an api.ScreenGeometry.
// An orientation that is not one of the four names is left empty; fields
// Argus does not use are dropped.
func parseScreen(b []byte) (api.ScreenGeometry, error) {
	var c struct {
		Width       float64 `json:"width"`
		Height      float64 `json:"height"`
		Orientation string  `json:"orientation"`
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return api.ScreenGeometry{}, err
	}
	scr := api.ScreenGeometry{Width: int(math.Round(c.Width)), Height: int(math.Round(c.Height))}
	if orientations[c.Orientation] {
		scr.Orientation = c.Orientation
	}
	return scr, nil
}

// OpenStream reads the screen config, opens the input socket and the first
// stream.avcc request. It fails if any of them fails. queue is the frame
// channel capacity. ctx bounds only the setup: once OpenStream returns, the
// stream lives until Close or until serve-sim goes away, even if ctx ends.
// blockedReason is the reason of the input state when serve-sim refuses input.
func OpenStream(ctx context.Context, ep Endpoint, udid string, queue int, blockedReason string) (*Stream, error) {
	if queue < 1 {
		queue = 1
	}
	cctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stopSetup := context.AfterFunc(ctx, cancel)
	defer stopSetup()
	s := &Stream{
		ep: ep, udid: udid, blockedReason: blockedReason, ctx: cctx, cancel: cancel,
		frames:      make(chan sim.Frame, queue),
		screens:     make(chan api.ScreenGeometry, 4),
		inputStates: make(chan sim.InputState, 1),
	}
	fail := func(err error) (*Stream, error) {
		cancel()
		if s.ws != nil {
			_ = s.ws.CloseNow()
		}
		return nil, err
	}

	scr, err := s.fetchScreen(cctx)
	if err != nil {
		return fail(err)
	}
	s.screen = scr

	ws, _, err := websocket.Dial(cctx, s.helperURL("ws", "/ws"), nil)
	if err != nil {
		return fail(fmt.Errorf("sim: open input socket: %w", err))
	}
	ws.SetReadLimit(MaxFrame)
	s.ws = ws

	rc, body, err := s.openRequest(cctx)
	if err != nil {
		return fail(err)
	}

	if !stopSetup() {
		body.Close()
		return fail(ctx.Err())
	}
	s.wg.Add(2)
	go s.readSocket()
	go s.readVideo(rc, body)
	return s, nil
}

// helperURL returns the URL of path under the device's helper on the server,
// with the origin's scheme replaced by scheme.
func (s *Stream) helperURL(scheme, path string) string {
	host := s.ep.Origin
	if i := strings.Index(host, "://"); i >= 0 {
		host = host[i+3:]
	}
	return scheme + "://" + host + "/helper/" + s.udid + path
}

func (s *Stream) fetchScreen(ctx context.Context) (api.ScreenGeometry, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.helperURL("http", "/config"), nil)
	if err != nil {
		return api.ScreenGeometry{}, err
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return api.ScreenGeometry{}, fmt.Errorf("sim: read config: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return api.ScreenGeometry{}, fmt.Errorf("sim: read config: status %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return api.ScreenGeometry{}, fmt.Errorf("sim: read config: %w", err)
	}
	scr, err := parseScreen(b)
	if err != nil {
		return api.ScreenGeometry{}, errors.New("sim: read config: invalid JSON")
	}
	return scr, nil
}

// openRequest starts a stream.avcc request bound to ctx.
func (s *Stream) openRequest(ctx context.Context) (*bufio.Reader, io.Closer, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.helperURL("http", "/stream.avcc"), nil)
	if err != nil {
		return nil, nil, err
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("sim: open stream: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, nil, fmt.Errorf("sim: open stream: status %d", resp.StatusCode)
	}
	return bufio.NewReader(resp.Body), resp.Body, nil
}

func (s *Stream) readSocket() {
	defer s.wg.Done()
	for {
		_, msg, err := s.ws.Read(s.ctx)
		if err != nil {
			// A live stream without its input socket takes no input and
			// sees no screen change: it ends as if serve-sim went away.
			if s.ctx.Err() == nil {
				s.setErr(sim.ErrUpstreamGone)
				s.cancel()
			}
			return
		}
		if len(msg) >= 2 && msg[0] == tagInputAck {
			s.handleAck(msg[1:])
			continue
		}
		if len(msg) < 2 || msg[0] != tagScreenConfig {
			continue
		}
		cfg, err := parseScreen(msg[1:])
		if err != nil {
			continue
		}
		s.mu.Lock()
		s.screen = cfg
		s.mu.Unlock()
		putLatest(s.screens, cfg)
	}
}

// handleAck applies serve-sim's reply to an acked input. Only the newest
// reply to an id this stream sent counts: a refusal with a reason blocks
// input, a delivery unblocks it, and anything else leaves the state alone.
// The blocked state carries the connector's reason, not serve-sim's, so it
// reads the same as the one InputBlocked reports.
func (s *Stream) handleAck(b []byte) {
	var a struct {
		Ack   uint64 `json:"ack"`
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if json.Unmarshal(b, &a) != nil || a.Ack == 0 || a.Ack > s.ackSeq.Load() || a.Ack <= s.lastAck {
		return
	}
	s.lastAck = a.Ack
	if !a.OK && a.Error == "" {
		return
	}
	var st sim.InputState
	if !a.OK {
		st = sim.InputState{Blocked: true, Reason: s.blockedReason}
	}
	s.mu.Lock()
	changed := st.Blocked != s.input.Blocked
	if changed {
		s.input = st
	}
	s.mu.Unlock()
	if !changed {
		return
	}
	// Keep only the newest state for a slow consumer.
	putLatest(s.inputStates, st)
}

// putLatest sends v on ch without blocking. When ch is full it drops the
// oldest value to make room; if another sender fills the room first, v is
// dropped.
func putLatest[T any](ch chan T, v T) {
	select {
	case ch <- v:
		return
	default:
	}
	select {
	case <-ch:
	default:
	}
	select {
	case ch <- v:
	default:
	}
}

// readVideo pumps frames from the current request. When the queue is full it
// drops the request, waits for the consumer to drain, and starts a new one so
// the consumer resumes at a seed, config and keyframe.
func (s *Stream) readVideo(rc *bufio.Reader, body io.Closer) {
	defer s.wg.Done()
	defer close(s.frames)
	defer func() {
		s.cancel()
		_ = s.ws.CloseNow()
	}()

	// retry ends the stream after maxOpenFailures failures in a row, or
	// waits before the next request. It returns false when the stream ends.
	failures := 0
	retry := func() bool {
		if failures >= maxOpenFailures {
			s.setErr(sim.ErrUpstreamGone)
			return false
		}
		return s.sleep(retryDelay)
	}
	for {
		if rc == nil {
			var err error
			rc, body, err = s.openRequest(s.ctx)
			if err != nil {
				if s.ctx.Err() != nil {
					return
				}
				failures++
				if !retry() {
					return
				}
				continue
			}
		}

		got, full, bad := s.pump(rc, body)
		body.Close()
		rc = nil
		if s.ctx.Err() != nil {
			return
		}
		if full {
			failures = 0
			for len(s.frames) > 0 {
				if !s.sleep(drainPoll) {
					return
				}
			}
			continue
		}
		// The server ended the request.
		if got && !bad {
			failures = 0
		} else {
			failures++
		}
		if !retry() {
			return
		}
	}
}

// pump reads frames until the request ends or the queue is full.
func (s *Stream) pump(rc *bufio.Reader, body io.Closer) (got, full, bad bool) {
	stop := context.AfterFunc(s.ctx, func() { body.Close() })
	defer stop()
	for {
		f, err := ReadFrame(rc)
		if err != nil {
			return got, false, err != io.EOF
		}
		got = true
		select {
		case s.frames <- f:
		default:
			return got, true, false
		}
	}
}

func (s *Stream) sleep(d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-s.ctx.Done():
		return false
	}
}

func (s *Stream) setErr(err error) {
	s.mu.Lock()
	s.err = err
	s.mu.Unlock()
}

// Screen returns the last screen.
func (s *Stream) Screen() api.ScreenGeometry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.screen
}

// Frames returns the frame queue. It is closed when the stream ends.
func (s *Stream) Frames() <-chan sim.Frame { return s.frames }

// Screens returns screen changes received on the input socket.
func (s *Stream) Screens() <-chan api.ScreenGeometry { return s.screens }

// InputStates reports changes of the input state, read from serve-sim's acks.
// It holds only the newest change.
func (s *Stream) InputStates() <-chan sim.InputState { return s.inputStates }

// SetInputState sets the known input state, as read when the stream opened,
// without reporting it. Later acks report changes from it.
func (s *Stream) SetInputState(st sim.InputState) {
	s.mu.Lock()
	s.input = st
	s.mu.Unlock()
}

// Input sends msg to serve-sim. It returns sim.ErrInputRefused, without
// sending, for a message sim.AllowedInput refuses. serve-sim's input tags are
// Argus's, so msg goes as is. A touch, button or key message whose
// body is a JSON object gets an ack id, so serve-sim reports whether it
// delivered the input.
func (s *Stream) Input(msg []byte) error {
	if !sim.AllowedInput(msg) {
		return sim.ErrInputRefused
	}
	return s.ws.Write(s.ctx, websocket.MessageBinary, s.withAck(msg))
}

// withAck returns msg with a new ack id in its JSON object, replacing any the
// client set. Orientation, a body that is not an object, and the Home button
// are sent unchanged: serve-sim acks Home as delivered even while Device Hub
// blocks input, so its ack would wrongly report input as unblocked.
func (s *Stream) withAck(msg []byte) []byte {
	switch msg[0] {
	case api.ScreenInputTouch, api.ScreenInputButton, api.ScreenInputKey:
	default:
		return msg
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(msg[1:], &m) != nil || m == nil {
		return msg
	}
	if msg[0] == api.ScreenInputButton && isHome(m) {
		return msg
	}
	m["ack"] = json.RawMessage(strconv.FormatUint(s.ackSeq.Add(1), 10))
	b, err := json.Marshal(m)
	if err != nil {
		return msg
	}
	return append([]byte{msg[0]}, b...)
}

// isHome reports whether a button message is serve-sim's Home button, which
// it sends through SpringBoard rather than the legacy input.
func isHome(m map[string]json.RawMessage) bool {
	var button string
	if json.Unmarshal(m["button"], &button) != nil || button != "home" {
		return false
	}
	has := func(k string) bool { v, ok := m[k]; return ok && string(v) != "null" }
	return !has("page") || !has("usage")
}

// Err reports why the stream ended once Frames is closed: nil after Close,
// sim.ErrUpstreamGone when serve-sim went away.
func (s *Stream) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// Close stops the stream and waits for its goroutines. It is safe to call
// more than once.
func (s *Stream) Close() {
	s.cancel()
	_ = s.ws.CloseNow()
	s.wg.Wait()
}

// Done is closed when the stream ends, whether by Close or because serve-sim
// went away. Unlike Frames it can be watched without consuming frames.
func (s *Stream) Done() <-chan struct{} { return s.ctx.Done() }
