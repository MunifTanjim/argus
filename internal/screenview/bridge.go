// Package screenview serves a local browser page that shows and controls a
// screen of a node, such as its iOS Simulator. The bridge listens on
// 127.0.0.1, relays screen.* calls from the page to the Argus client, and
// forwards screen.* notifications back.
package screenview

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/MunifTanjim/argus/internal/api"
)

//go:embed assets
var assets embed.FS

// Caller sends a request to the node and decodes the result into out.
type Caller interface {
	Call(method string, params, out any) error
}

const (
	contentSecurityPolicy = "default-src 'self'; img-src 'self' blob:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"

	// closeLinkLost is the close code the page treats as "retry later".
	closeLinkLost       = 4001
	closeLinkLostReason = "Direct link lost"

	// viewerQueueSize bounds the messages waiting for one browser tab.
	viewerQueueSize = 256
	writeTimeout    = 5 * time.Second

	// inputQueueSize bounds the input messages waiting for the screen.input in
	// flight; the page's reads wait while it is full.
	inputQueueSize = 64
)

// Bridge serves the viewer page for one screen target and relays its streams.
type Bridge struct {
	c      Caller
	nodeID string
	kind   string
	id     string
	link   Link

	// token is traded once for the cookie, whose value is cookie.
	token      string
	tokenUsed  atomic.Bool
	cookie     string
	cookieName string
	hosts      [2]string
	srv        *http.Server
	queueSize  int

	// input is the last input state a stream reported: inputUnknown until
	// a screen.open result or a screen.input_state arrives.
	input atomic.Int32

	mu      sync.Mutex
	viewers map[string]*viewer
	closed  bool
	wg      sync.WaitGroup

	closeOnce sync.Once
	closeErr  error
}

// NewBridge returns a bridge for the target of kind with id on nodeID. link
// reports the client's link to the node; screen streams run only on direct
// links, and end when the link is replaced.
func NewBridge(c Caller, nodeID, kind, id string, link Link) *Bridge {
	return &Bridge{
		c:         c,
		nodeID:    nodeID,
		kind:      kind,
		id:        id,
		link:      link,
		viewers:   map[string]*viewer{},
		queueSize: viewerQueueSize,
	}
}

// Start listens on a random loopback port and returns the URL to open. The URL
// carries a one-time token that the page trades for a cookie.
func (b *Bridge) Start() (string, error) {
	if b.srv != nil {
		return "", errors.New("screenview: bridge already started")
	}
	tok, err := randomValue()
	if err != nil {
		return "", err
	}
	cookie, err := randomValue()
	if err != nil {
		return "", err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	b.token, b.cookie = tok, cookie
	// Cookies ignore the port, so each bridge names its cookie by port to keep
	// bridges on other ports from overwriting it.
	b.cookieName = "argus_screen_" + port
	b.hosts = [2]string{"127.0.0.1:" + port, "localhost:" + port}
	b.srv = &http.Server{Handler: b, ReadHeaderTimeout: 10 * time.Second}
	go b.srv.Serve(ln)
	return "http://127.0.0.1:" + port + "/?t=" + b.token, nil
}

// randomValue returns 32 random bytes in base64url.
func randomValue() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// Close ends every viewer, stops the server and waits for the viewers to
// finish. It calls screen.close through the Caller, so do not call it from the
// goroutine that serves the Caller's responses.
func (b *Bridge) Close() error {
	b.closeOnce.Do(func() {
		b.mu.Lock()
		b.closed = true
		vs := b.takeAll()
		b.mu.Unlock()
		for _, v := range vs {
			v.finish(websocket.StatusGoingAway, "Bridge closed")
		}
		if b.srv != nil {
			b.closeErr = b.srv.Close()
		}
		b.wg.Wait()
	})
	return b.closeErr
}

const (
	inputUnknown int32 = iota
	inputOpen
	inputBlocked
)

func (b *Bridge) setInputBlocked(blocked bool) {
	if blocked {
		b.input.Store(inputBlocked)
	} else {
		b.input.Store(inputOpen)
	}
}

// InputBlocked reports the last input state a stream of the bridge reported,
// from its screen.open result or a later screen.input_state. known is false until
// one has.
func (b *Bridge) InputBlocked() (blocked, known bool) {
	switch b.input.Load() {
	case inputBlocked:
		return true, true
	case inputOpen:
		return false, true
	}
	return false, false
}

// Deliver forwards a screen notification to the viewer that owns its stream. It
// never blocks, and reports whether the notification belonged to this bridge.
func (b *Bridge) Deliver(n api.Notification) bool {
	return b.DeliverStream(api.ScreenStreamID(n), n)
}

// DeliverStream is Deliver for a notification whose stream id, stream, the
// caller already decoded, so that a caller routing n to several bridges
// decodes the id once.
func (b *Bridge) DeliverStream(stream string, n api.Notification) bool {
	v := b.get(stream)
	if v == nil {
		return false
	}
	switch n.Method {
	case api.MethodScreenFrame:
		var f api.ScreenFrame
		if n.Decode(&f) != nil {
			return false
		}
		if !v.enqueueFrame(f.Data) {
			b.dropSlow(v)
		}
		return true
	case api.MethodScreenConfig:
		var c api.ScreenConfigNote
		if n.Decode(&c) != nil {
			return false
		}
		b.sendText(v, configMsg(c.Screen))
		return true
	case api.MethodScreenInputState:
		var st api.ScreenInputState
		if n.Decode(&st) != nil {
			return false
		}
		v.noteInput()
		b.setInputBlocked(st.Blocked)
		b.sendText(v, inputMsg(st.Blocked, st.Reason))
		return true
	case api.MethodScreenClosed:
		var c api.ScreenClosed
		if n.Decode(&c) != nil {
			return false
		}
		// Set before remove, so a page close racing with this does not send
		// screen.close for a stream the node already ended.
		v.streamEnded.Store(true)
		b.remove(v.id)
		msg, _ := json.Marshal(pageMsg{Type: "closed", Reason: c.Reason})
		v.finishWith(websocket.StatusNormalClosure, "", msg)
		return true
	}
	return false
}

// LinkChanged ends every viewer when the link to the node is no longer
// direct, and the viewers opened on another link when it was replaced: the
// node closed their streams with that link. Each viewer's handler then sends
// screen.close on its own goroutine.
func (b *Bridge) LinkChanged() {
	b.mu.Lock()
	direct, id := b.link()
	var vs []*viewer
	if !direct {
		vs = b.takeAll()
	} else {
		for vid, v := range b.viewers {
			if v.linkID != id {
				vs = append(vs, v)
				delete(b.viewers, vid)
			}
		}
	}
	b.mu.Unlock()
	for _, v := range vs {
		v.finish(closeLinkLost, closeLinkLostReason)
	}
}

// pageMsg is a text message to the page.
type pageMsg struct {
	Type    string              `json:"type"`
	Screen  *api.ScreenGeometry `json:"screen,omitempty"`
	Reason  string              `json:"reason,omitempty"`
	Blocked *bool               `json:"blocked,omitempty"`
	Message string              `json:"message,omitempty"`
}

// blockedInputBanner is what the page shows while the device's touch and
// keyboard input is blocked, for the node connector's reason.
func blockedInputBanner(reason string) string {
	if reason == "" {
		return "Touch and keyboard input is blocked."
	}
	return "Touch and keyboard input is blocked: " + reason
}

// inputMsg is the page message for the input state. While blocked it carries
// the banner, so the page shows the text built here whichever way the state
// was learned.
func inputMsg(blocked bool, reason string) []byte {
	m := pageMsg{Type: "input", Blocked: &blocked}
	if blocked {
		m.Message = blockedInputBanner(reason)
	}
	msg, _ := json.Marshal(m)
	return msg
}

// configMsg is the page message for the screen geometry.
func configMsg(scr api.ScreenGeometry) []byte {
	msg, _ := json.Marshal(pageMsg{Type: "config", Screen: &scr})
	return msg
}

func (b *Bridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Host != b.hosts[0] && r.Host != b.hosts[1] {
		http.Error(w, "misdirected request", http.StatusMisdirectedRequest)
		return
	}
	h := w.Header()
	h.Set("Content-Security-Policy", contentSecurityPolicy)
	h.Set("Cache-Control", "no-store")

	hasCookie := b.validCookie(r)
	if q := r.URL.Query(); q.Has("t") {
		if r.URL.Path != "/" || r.Method != http.MethodGet {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		// The token is good once. After that, a browser that holds the
		// cookie is only sent on, so the URL can be opened again in it.
		if !hasCookie {
			if !b.validToken(q.Get("t")) || !b.tokenUsed.CompareAndSwap(false, true) {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			http.SetCookie(w, &http.Cookie{
				Name:     b.cookieName,
				Value:    b.cookie,
				Path:     "/",
				HttpOnly: true,
				SameSite: http.SameSiteStrictMode,
			})
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if !hasCookie {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	switch r.URL.Path {
	case "/":
		b.serveAsset(w, r, "assets/index.html", "text/html; charset=utf-8")
	case "/viewer.js":
		b.serveAsset(w, r, "assets/viewer.js", "text/javascript; charset=utf-8")
	case "/ws":
		if o := r.Header.Get("Origin"); o != "http://"+b.hosts[0] && o != "http://"+b.hosts[1] {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		b.serveWS(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (b *Bridge) validToken(s string) bool {
	return subtle.ConstantTimeCompare([]byte(s), []byte(b.token)) == 1
}

func (b *Bridge) validCookie(r *http.Request) bool {
	ck, err := r.Cookie(b.cookieName)
	return err == nil && subtle.ConstantTimeCompare([]byte(ck.Value), []byte(b.cookie)) == 1
}

func (b *Bridge) serveAsset(w http.ResponseWriter, r *http.Request, name, ctype string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	data, err := assets.ReadFile(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", ctype)
	w.Write(data)
}

func (b *Bridge) serveWS(w http.ResponseWriter, r *http.Request) {
	// The Origin is checked above against both loopback names; the library's
	// own check would refuse localhost when Host is 127.0.0.1 and vice versa.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	id, err := newStreamID()
	if err != nil {
		conn.Close(websocket.StatusInternalError, "Stream error")
		return
	}
	v := newViewer(id, b.queueSize)
	ok, direct := b.add(v)
	if !ok {
		conn.Close(websocket.StatusGoingAway, "Bridge closed")
		return
	}
	defer b.wg.Done()
	if !direct {
		b.remove(id)
		conn.Close(closeLinkLost, closeLinkLostReason)
		return
	}

	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		v.writeLoop(conn)
	}()

	if v.ended() {
		// LinkChanged or Close finished the viewer before the stream opened.
		v.streamEnded.Store(true)
	} else if res, err := b.open(v); err != nil {
		// streamEnded stays unset: an open that timed out or was abandoned
		// here may still finish on the node, so the stream is closed below
		// all the same.
		b.remove(id)
		msg, _ := json.Marshal(pageMsg{Type: "closed", Reason: api.ScreenClosedError})
		v.finishWith(websocket.StatusInternalError, "Stream error", msg)
	} else {
		var first [][]byte
		if res.InputBlocked {
			first = append(first, inputMsg(true, res.InputBlockedReason))
		}
		// The viewer shows "Live" on this message, so it goes even with no
		// screen.
		first = append(first, configMsg(res.Screen))
		// An input state note held during the open is newer than res.
		sawInput, ok := v.start(first...)
		if !sawInput {
			b.setInputBlocked(res.InputBlocked)
		}
		if !ok {
			b.dropSlow(v)
		}
	}

	in := newInputQueue(inputQueueSize)
	senderDone := make(chan struct{})
	go func() {
		defer close(senderDone)
		b.sendInput(v, in)
	}()
	// A finished viewer stops taking input.
	go func() {
		select {
		case <-v.done:
			in.close()
		case <-senderDone:
		}
	}()

	ctx := r.Context()
	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			break
		}
		if typ != websocket.MessageBinary {
			continue
		}
		if !in.push(data) {
			break
		}
	}
	b.remove(id)
	v.finish(websocket.StatusNormalClosure, "")
	in.close()
	<-senderDone
	<-writerDone
	if !v.streamEnded.Load() {
		b.closeStream(id)
	}
}

// open sends screen.open for v's stream. A viewer that finishes first, as
// on Close, abandons the call, which finishes on its own goroutine.
func (b *Bridge) open(v *viewer) (api.ScreenOpenResult, error) {
	type reply struct {
		res api.ScreenOpenResult
		err error
	}
	done := make(chan reply, 1)
	go func() {
		var r reply
		r.err = b.c.Call(api.MethodScreenOpen, api.ScreenOpenParams{NodeID: b.nodeID, StreamID: v.id, Kind: b.kind, ID: b.id}, &r.res)
		done <- r
	}()
	select {
	case r := <-done:
		return r.res, r.err
	case <-v.done:
		// The node can finish the open after the viewer's screen.close, so a
		// late success closes the stream again.
		go func() {
			if r := <-done; r.err == nil {
				b.closeStream(v.id)
			}
		}()
		return api.ScreenOpenResult{}, errors.New("screenview: viewer ended during screen.open")
	}
}

// closeStream sends screen.close for the stream id.
func (b *Bridge) closeStream(id string) {
	_ = b.c.Call(api.MethodScreenClose, api.ScreenCloseParams{NodeID: b.nodeID, StreamID: id}, nil)
}

// sendInput sends v's input in order, one screen.input at a time, until in is
// closed. The node filters input tags, so a failed input is not fatal to the
// stream, but an unknown stream means the node ended it without a word (its
// link was replaced), and the viewer ends as on a lost link. However it
// ends, it closes in, which frees a read waiting on a full queue.
func (b *Bridge) sendInput(v *viewer, in *inputQueue) {
	defer in.close()
	for {
		data, ok := in.pop()
		if !ok {
			return
		}
		err := b.c.Call(api.MethodScreenInput, api.ScreenInputParams{NodeID: b.nodeID, StreamID: v.id, Data: data}, nil)
		if rpcErr, ok := errors.AsType[*api.RPCError](err); ok && strings.HasPrefix(rpcErr.Message, "unknown stream_id") {
			v.streamEnded.Store(true)
			b.remove(v.id)
			v.finish(closeLinkLost, closeLinkLostReason)
			return
		}
	}
}

// inputQueue holds a viewer's input messages while a screen.input is in flight.
// Consecutive touch moves collapse into the newest, so a drag does not lag
// behind the round trips; every other message is kept, in order.
type inputQueue struct {
	mu     sync.Mutex
	cond   sync.Cond
	msgs   []queuedInput
	max    int
	closed bool
}

// queuedInput is one input message and whether it is a touch move.
type queuedInput struct {
	data []byte
	move bool
}

func newInputQueue(max int) *inputQueue {
	q := &inputQueue{max: max}
	q.cond.L = &q.mu
	return q
}

// push queues data, waiting while the queue is full. It returns false once
// the queue is closed.
func (q *inputQueue) push(data []byte) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	move := isTouchMove(data)
	if n := len(q.msgs); move && n > 0 && q.msgs[n-1].move {
		q.msgs[n-1].data = data
		return !q.closed
	}
	for len(q.msgs) >= q.max && !q.closed {
		q.cond.Wait()
	}
	if q.closed {
		return false
	}
	q.msgs = append(q.msgs, queuedInput{data: data, move: move})
	q.cond.Broadcast()
	return true
}

// pop returns the oldest message, waiting for one. It returns false once the
// queue is closed; messages still queued then are dropped.
func (q *inputQueue) pop() ([]byte, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for len(q.msgs) == 0 && !q.closed {
		q.cond.Wait()
	}
	if q.closed {
		return nil, false
	}
	data := q.msgs[0].data
	q.msgs[0] = queuedInput{}
	q.msgs = q.msgs[1:]
	q.cond.Broadcast()
	return data, true
}

func (q *inputQueue) close() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	q.cond.Broadcast()
}

// isTouchMove reports whether data is a touch input of type move.
func isTouchMove(data []byte) bool {
	if len(data) < 2 || data[0] != api.ScreenInputTouch {
		return false
	}
	var t struct {
		Type string `json:"type"`
	}
	return json.Unmarshal(data[1:], &t) == nil && t.Type == "move"
}

func newStreamID() (string, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf[:]), nil
}

// add registers v on the current link and counts its handler in wg; it fails
// once the bridge is closed. direct reports whether the link is direct. It
// reads the link under the lock LinkChanged holds, so a LinkChanged either
// sees v or ran before this read.
func (b *Bridge) add(v *viewer) (ok, direct bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return false, false
	}
	direct, v.linkID = b.link()
	b.wg.Add(1)
	b.viewers[v.id] = v
	return true, direct
}

func (b *Bridge) get(id string) *viewer {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.viewers[id]
}

func (b *Bridge) remove(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.viewers, id)
}

// takeAll empties the viewer map. b.mu must be held.
func (b *Bridge) takeAll() []*viewer {
	vs := make([]*viewer, 0, len(b.viewers))
	for id, v := range b.viewers {
		vs = append(vs, v)
		delete(b.viewers, id)
	}
	return vs
}

// sendText queues a text message for v, and ends v when its queue is full.
func (b *Bridge) sendText(v *viewer, msg []byte) {
	if !v.enqueueText(msg) {
		b.dropSlow(v)
	}
}

// dropSlow ends a viewer whose queue cannot take a message that must not be
// skipped.
func (b *Bridge) dropSlow(v *viewer) {
	b.remove(v.id)
	v.finish(websocket.StatusTryAgainLater, "Viewer too slow")
}

type outMsg struct {
	typ  websocket.MessageType
	data []byte
}

// viewer is one browser tab. Deliver fills out without blocking; writeLoop
// drains it to the socket.
type viewer struct {
	id  string
	out chan outMsg
	// linkID is the identity of the link the viewer opened on; set by add
	// and read under Bridge.mu.
	linkID string

	// mu guards the fields below it up to done.
	mu         sync.Mutex
	skipDeltas bool
	// started is set once the screen.open result is queued. Until then,
	// messages wait in held, so the page gets the open result first.
	started bool
	held    []outMsg
	// sawInput is set when a screen.inputState is held.
	sawInput bool

	done        chan struct{}
	endOnce     sync.Once
	closeCode   websocket.StatusCode
	closeReason string
	// final is a text message sent after the queue is flushed, so it reaches
	// the page even when the queue is full.
	final []byte

	// streamEnded is set when the node has no stream to close: the viewer
	// ended before screen.open, the node sent screen.closed, or it reported the
	// stream unknown.
	streamEnded atomic.Bool
}

func newViewer(id string, queue int) *viewer {
	return &viewer{id: id, out: make(chan outMsg, queue), done: make(chan struct{})}
}

func (v *viewer) enqueueFrame(data []byte) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.put(outMsg{websocket.MessageBinary, data})
}

func (v *viewer) enqueueText(data []byte) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.put(outMsg{websocket.MessageText, data})
}

// noteInput records that a screen.inputState came before start, so that the
// older open result does not replace its state.
func (v *viewer) noteInput() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.started {
		v.sawInput = true
	}
}

// start queues first, then the messages held since the viewer was added, and
// lets later messages go to the queue directly. sawInput reports a held
// screen.inputState. ok is false when a message that must not be dropped does
// not fit.
func (v *viewer) start(first ...[]byte) (sawInput, ok bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.started = true
	held, skip := v.held, v.skipDeltas
	v.held, v.skipDeltas = nil, false
	ok = true
	for _, data := range first {
		ok = ok && v.put(outMsg{websocket.MessageText, data})
	}
	for _, m := range held {
		ok = ok && v.put(m)
	}
	// A delta held after a skipped delta needs a keyframe first.
	v.skipDeltas = v.skipDeltas || skip
	return v.sawInput, ok
}

// put queues m, or holds it before start. When the queue is full, a delta
// frame is dropped and later deltas are skipped until a keyframe is queued, so
// the decoder never sees a delta whose reference is missing. It returns false
// when a message that must not be dropped does not fit. v.mu must be held.
func (v *viewer) put(m outMsg) bool {
	frame := m.typ == websocket.MessageBinary
	delta := frame && len(m.data) > 0 && m.data[0] == api.ScreenTagDelta
	if delta && v.skipDeltas {
		return true
	}
	queued := false
	if !v.started {
		if len(v.held) < cap(v.out) {
			v.held = append(v.held, m)
			queued = true
		}
	} else {
		select {
		case v.out <- m:
			queued = true
		default:
		}
	}
	if queued {
		if frame && !delta {
			v.skipDeltas = false
		}
		return true
	}
	if delta {
		v.skipDeltas = true
		return true
	}
	return false
}

// finish asks writeLoop to flush the queue and close the socket. Only the first
// call sets the close code.
func (v *viewer) finish(code websocket.StatusCode, reason string) {
	v.finishWith(code, reason, nil)
}

// finishWith is finish with a text message to send last, before the close.
func (v *viewer) finishWith(code websocket.StatusCode, reason string, final []byte) {
	v.endOnce.Do(func() {
		v.closeCode, v.closeReason, v.final = code, reason, final
		close(v.done)
	})
}

func (v *viewer) ended() bool {
	select {
	case <-v.done:
		return true
	default:
		return false
	}
}

func (v *viewer) writeLoop(conn *websocket.Conn) {
	write := func(m outMsg) error {
		ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
		defer cancel()
		return conn.Write(ctx, m.typ, m.data)
	}
	// closeOut flushes what the page still needs after finish, then closes.
	// pending is a message already taken from the queue, or nil. On a normal
	// close the page gets every queued frame; otherwise the frames are useless
	// to it, so only text messages are sent.
	closeOut := func(pending *outMsg) {
		keepFrames := v.closeCode == websocket.StatusNormalClosure
		send := func(m outMsg) bool {
			if m.typ == websocket.MessageBinary && !keepFrames {
				return true
			}
			return write(m) == nil
		}
		if pending != nil && !send(*pending) {
			conn.CloseNow()
			return
		}
	drain:
		for {
			select {
			case m := <-v.out:
				if !send(m) {
					conn.CloseNow()
					return
				}
			default:
				break drain
			}
		}
		if v.final != nil && write(outMsg{websocket.MessageText, v.final}) != nil {
			conn.CloseNow()
			return
		}
		conn.Close(v.closeCode, v.closeReason)
	}
	for {
		select {
		case m := <-v.out:
			// select picks a ready case at random, so check done here too: no
			// frame is written under the normal path once the viewer finished.
			if v.ended() {
				closeOut(&m)
				return
			}
			if write(m) != nil {
				v.finish(websocket.StatusInternalError, "")
				conn.CloseNow()
				return
			}
		case <-v.done:
			closeOut(nil)
			return
		}
	}
}
