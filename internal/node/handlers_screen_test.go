package node

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/config"
	"github.com/MunifTanjim/argus/internal/e2e"
	"github.com/MunifTanjim/argus/internal/sim"
	"github.com/MunifTanjim/argus/internal/sim/ios"
	"github.com/MunifTanjim/argus/internal/sim/ios/simtest"
)

// simServers is an ios.Servers whose every device runs at ep.
type simServers struct{ ep ios.Endpoint }

func (s simServers) Ensure(context.Context, string) (ios.Endpoint, error) { return s.ep, nil }
func (s simServers) Endpoint(string) (ios.Endpoint, bool)                 { return s.ep, true }
func (s simServers) Stop(string)                                          {}

// iosManager returns a manager whose only connector is the iOS one over
// servers and run.
func iosManager(d *Node, servers ios.Servers, run ios.Runner, idle time.Duration) *sim.Manager {
	return sim.NewManager([]sim.Connector{ios.New(servers, run, nil, d.log)}, idle, d.log)
}

// enableTestSim gives d a simulator manager over a serve-sim fake for U1.
func enableTestSim(t *testing.T, d *Node) *simtest.Fake {
	t.Helper()
	return enableTestSimWith(t, d, simtest.Runner(simtest.DevicesJSON))
}

func enableTestSimWith(t *testing.T, d *Node, run ios.Runner) *simtest.Fake {
	t.Helper()
	f := simtest.NewFake(t, "U1")
	d.addScreenKind(api.ScreenKindSimulator, iosManager(d, simServers{ep: ios.Endpoint{Origin: f.URL}}, run, time.Minute))
	t.Cleanup(d.closeScreens)
	return f
}

// screenRig is a resume rig whose node has simulators enabled.
func screenRig(t *testing.T, chans map[string]string) (*resumeRig, *simtest.Fake) {
	t.Helper()
	return screenRigWith(t, chans, simtest.Runner(simtest.DevicesJSON))
}

// screenRigWith is screenRig with the node's commands run by run.
func screenRigWith(t *testing.T, chans map[string]string, run ios.Runner) (*resumeRig, *simtest.Fake) {
	t.Helper()
	var fake *simtest.Fake
	rig := newResumeRig(t, func(d *Node) { fake = enableTestSimWith(t, d, run) }, chans)
	return rig, fake
}

// screenReply is a response a screenClient read.
type screenReply struct {
	enc    api.Encoding
	result []byte
	err    *api.RPCError
}

// screenNote is a notification a screenClient read.
type screenNote struct {
	method string
	enc    api.Encoding
	seq    uint64
	params []byte
}

// screenClient is a client end of one channel. It opens every frame in arrival
// order, so no frame is lost to the channel's nonce, and hands responses to
// their callers and notifications to notes.
type screenClient struct {
	t      *testing.T
	nodeID string
	send   func(enc api.Encoding, b []byte) error
	hangup func()

	ch      atomic.Pointer[api.Channel]
	hs      chan api.RelayFrame
	openErr atomic.Pointer[error]
	lastSeq atomic.Uint64
	ids     atomic.Int64

	mu      sync.Mutex
	pending map[string]chan screenReply
	notes   chan screenNote
}

func newScreenClient(t *testing.T, nodeID string) *screenClient {
	return &screenClient{
		t: t, nodeID: nodeID,
		hs:      make(chan api.RelayFrame, 1),
		pending: map[string]chan screenReply{},
		notes:   make(chan screenNote, 1<<14),
	}
}

func (c *screenClient) fail(err error) { c.openErr.CompareAndSwap(nil, &err) }

func (c *screenClient) onFrame(f api.RelayFrame) {
	ch := c.ch.Load()
	if ch == nil {
		select {
		case c.hs <- f:
		default:
		}
		return
	}
	if f.Method != "" {
		p, err := ch.OpenParams(f)
		if err != nil {
			c.fail(err)
			return
		}
		if f.Route.Seq > c.lastSeq.Load() {
			c.lastSeq.Store(f.Route.Seq)
		}
		select {
		case c.notes <- screenNote{method: f.Method, enc: f.Enc, seq: f.Route.Seq, params: p}:
		default:
		}
		return
	}
	res, rpcErr, err := ch.OpenResponse(f)
	if err != nil {
		c.fail(err)
		return
	}
	var id string
	if f.ID != nil {
		id = string(*f.ID)
	}
	c.mu.Lock()
	w := c.pending[id]
	delete(c.pending, id)
	c.mu.Unlock()
	if w != nil {
		w <- screenReply{enc: f.Enc, result: res, err: rpcErr}
	}
}

func (c *screenClient) checkOpen() {
	c.t.Helper()
	if e := c.openErr.Load(); e != nil {
		c.t.Fatalf("open frame: %v", *e)
	}
}

// callRaw sends method with params already encoded in enc.
func (c *screenClient) callRaw(enc api.Encoding, method string, params []byte) screenReply {
	c.t.Helper()
	id := strconv.FormatInt(c.ids.Add(1), 10)
	w := make(chan screenReply, 1)
	c.mu.Lock()
	c.pending[id] = w
	c.mu.Unlock()
	rid := json.RawMessage(id)
	frame, err := c.ch.Load().SealRequestFrame(enc, &rid, method, c.nodeID, params)
	if err != nil {
		c.t.Fatalf("SealRequestFrame: %v", err)
	}
	if err := c.send(enc, frame); err != nil {
		c.t.Fatalf("send %s: %v", method, err)
	}
	select {
	case r := <-w:
		return r
	case <-time.After(5 * time.Second):
		c.checkOpen()
		c.t.Fatalf("no reply to %s", method)
	}
	return screenReply{}
}

// call sends method with JSON params.
func (c *screenClient) call(method string, params any) (json.RawMessage, *api.RPCError) {
	c.t.Helper()
	var raw []byte
	if params != nil {
		raw = mustJSON(params)
	}
	r := c.callRaw(api.EncodingJSON, method, raw)
	return r.result, r.err
}

// callCBOR sends method with CBOR params.
func (c *screenClient) callCBOR(method string, params any) screenReply {
	c.t.Helper()
	raw, err := api.CBORMarshal(params)
	if err != nil {
		c.t.Fatal(err)
	}
	return c.callRaw(api.EncodingCBOR, method, raw)
}

// identify declares caps and returns the resume token.
func (c *screenClient) identify(caps api.PeerCapabilities) string {
	c.t.Helper()
	res, err := c.call(api.MethodNodeIdentify, api.IdentifyParams{Capabilities: &caps})
	if err != nil {
		c.t.Fatalf("identify: %v", err)
	}
	var out api.IdentifyResult
	if err := json.Unmarshal(res, &out); err != nil {
		c.t.Fatal(err)
	}
	return out.ResumeToken
}

// open identifies with CBOR and opens streamID on U1.
func (c *screenClient) open(streamID string) {
	c.t.Helper()
	c.identify(api.PeerCapabilities{CBOR: true})
	res, err := c.call(api.MethodScreenOpen, api.ScreenOpenParams{StreamID: streamID, Kind: api.ScreenKindSimulator, ID: "U1"})
	if err != nil || !strings.Contains(string(res), "1206") {
		c.t.Fatalf("screen.open = %s, %v", res, err)
	}
}

// note returns the next notification of method.
func (c *screenClient) note(method string, timeout time.Duration) (screenNote, bool) {
	c.t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case n := <-c.notes:
			if n.method == method {
				return n, true
			}
		case <-deadline:
			c.checkOpen()
			return screenNote{}, false
		}
	}
}

// awaitNote returns the next notification of method or fails.
func (c *screenClient) awaitNote(method string) screenNote {
	c.t.Helper()
	n, ok := c.note(method, 5*time.Second)
	if !ok {
		c.t.Fatalf("no %s notification", method)
	}
	return n
}

func (c *screenClient) drain() {
	for {
		select {
		case <-c.notes:
		default:
			return
		}
	}
}

// frame decodes a screen.frame notification.
func (n screenNote) frame(t *testing.T) api.ScreenFrame {
	t.Helper()
	if n.enc != api.EncodingCBOR {
		t.Fatalf("screen.frame in encoding %v, want CBOR", n.enc)
	}
	var f api.ScreenFrame
	if err := api.CBORUnmarshal(n.params, &f); err != nil {
		t.Fatalf("decode screen.frame: %v", err)
	}
	return f
}

func (n screenNote) closed(t *testing.T) api.ScreenClosed {
	t.Helper()
	var c api.ScreenClosed
	if err := n.enc.Unmarshal(n.params, &c); err != nil {
		t.Fatalf("decode screen.closed: %v", err)
	}
	return c
}

// collectFrameTags returns the tags of the first n frames of streamID.
func collectFrameTags(t *testing.T, c *screenClient, streamID string, n int) []byte {
	t.Helper()
	var tags []byte
	for len(tags) < n {
		f := c.awaitNote(api.MethodScreenFrame).frame(t)
		if f.StreamID != streamID || len(f.Data) == 0 {
			t.Fatalf("frame %+v, want stream %s with data", f, streamID)
		}
		tags = append(tags, f.Data[0])
	}
	return tags
}

// dialScreen opens the direct channel for the rig's client key.
func dialScreen(t *testing.T, rig *resumeRig) *screenClient {
	t.Helper()
	return dialScreenAs(t, rig.d, rig.url, rig.kp)
}

func dialScreenAs(t *testing.T, d *Node, url string, kp e2e.KeyPair) *screenClient {
	t.Helper()
	c := newScreenClient(t, d.id)
	peer, err := api.DialWSPeer(context.Background(), url, "", nil, api.PeerOptions{
		OnRelayFrame: func(_ *api.Peer, f api.RelayFrame) { c.onFrame(f) },
	})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { peer.Close() })
	c.send = peer.SendRawFrame
	c.hangup = func() { peer.Close() }
	init, msg1, err := e2e.NewInitiator(kp, d.identity.Public, api.ChannelPrologue(d.id, directChanID))
	if err != nil {
		t.Fatal(err)
	}
	hf, _ := api.MarshalHandshakeFrame(directChanID, msg1)
	if err := peer.SendRawFrame(api.EncodingJSON, hf); err != nil {
		t.Fatal(err)
	}
	select {
	case f := <-c.hs:
		msg2, err := api.HandshakeFromFrame(f)
		if err != nil {
			t.Fatal(err)
		}
		sess, err := init.Finish(msg2)
		if err != nil {
			t.Fatal(err)
		}
		c.ch.Store(api.NewChannel(directChanID, sess))
	case <-time.After(5 * time.Second):
		t.Fatal("no direct handshake reply")
	}
	return c
}

// screenSocket serves d's local API on a unix socket and dials it.
func screenSocket(t *testing.T, d *Node) *api.Client {
	t.Helper()
	socket := shortSocket(t)
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = d.server.ServeContext(ctx, l) }()
	t.Cleanup(func() { cancel(); l.Close(); <-done })
	c := dialWithRetry(t, socket)
	t.Cleanup(func() { c.Close() })
	return c
}

// deviceStreaming reports whether screen.list over sock marks id as streaming.
func deviceStreaming(t *testing.T, sock *api.Client, id string) bool {
	t.Helper()
	var out api.ScreenListResult
	if err := sock.Call(api.MethodScreenList, nil, &out); err != nil {
		t.Fatalf("screen.list: %v", err)
	}
	for _, dev := range out.Targets {
		if dev.ID == id {
			return dev.Streaming
		}
	}
	t.Fatalf("screen.list has no %s: %+v", id, out.Targets)
	return false
}

func wantDirectRefusal(t *testing.T, err *api.RPCError) {
	t.Helper()
	if err == nil || err.Message != "screen requires a direct connection" {
		t.Fatalf("err %v, want screen requires a direct connection", err)
	}
}

func TestScreenRefusedOnRelay(t *testing.T) {
	rig, _ := screenRig(t, map[string]string{"c1": "h1"})
	c := rig.relay["c1"]
	for _, m := range []string{api.MethodScreenList, api.MethodScreenStart, api.MethodScreenStop, api.MethodScreenScreenshot, api.MethodScreenOpen, api.MethodScreenInput, api.MethodScreenClose} {
		wantDirectRefusal(t, c.call(m, map[string]string{"kind": "simulator", "id": "U1", "stream_id": "s1"}).err)
	}
}

func TestScreenRefusedOnPlainRelay(t *testing.T) {
	d := newE2ETestNode(t) // plaintext
	enableTestSim(t, d)
	r := d.newRelayResponder(nil)
	gw, fromNode := gatewayUplink(t, r)
	_, err := callOver(t, api.NewPlainChannel("c1"), gw, fromNode, d.id, api.MethodScreenList, nil)
	wantDirectRefusal(t, err)
}

func TestScreenRefusedOnPeerChannel(t *testing.T) {
	d, _, url := plainDirectNode(t)
	enableTestSim(t, d)
	rosterPlain(d, "b")
	c := dialPlain(t, d, url, identifyAs("b"))
	c.admit(masterTok)
	_, err := c.call(api.MethodScreenList, nil)
	wantDirectRefusal(t, err)
}

func TestScreenRefusedOffLink(t *testing.T) {
	if _, err := screenLink(context.Background()); err != api.ErrScreenNeedsDirect {
		t.Fatalf("screenLink with no link = %v", err)
	}
}

func TestScreenRefusedOnNodeOpenedChannel(t *testing.T) {
	cs := &chanState{ch: api.NewPlainChannel(directChanID)}
	cs.ctx = context.Background()
	ctx := withLinkReq(context.Background(), &linkReq{cs: cs, hold: &cs.sessionHold})
	if h, err := screenLink(ctx); err != nil || h != &cs.sessionHold {
		t.Fatalf("client direct channel: %v, %v", h, err)
	}
	// A channel another node opened, served as a client channel after a key
	// mismatch, carries no peer node but is still refused.
	cs.opener = "x"
	if _, err := screenLink(ctx); err != api.ErrScreenNeedsDirect {
		t.Fatalf("node-opened channel: %v", err)
	}
}

func TestScreenUnsupportedNode(t *testing.T) {
	rig := newResumeRig(t, nil, nil)
	c := dialScreen(t, rig)
	_, err := c.call(api.MethodScreenList, nil)
	if err == nil || err.Code != api.CodeInvalidRequest || err.Message != "screens not supported on this node" {
		t.Fatalf("err %v", err)
	}
}

func TestScreenListOnDirectAndSocket(t *testing.T) {
	rig, _ := screenRig(t, nil)
	direct := dialScreen(t, rig)
	res, err := direct.call(api.MethodScreenList, nil)
	if err != nil || !strings.Contains(string(res), `"kind":"simulator","id":"U1","platform":"ios","connector":"serve-sim"`) {
		t.Fatalf("%s %v", res, err)
	}
	sock := screenSocket(t, rig.d)
	var out api.ScreenListResult
	if e := sock.Call(api.MethodScreenList, nil, &out); e != nil || len(out.Targets) == 0 {
		t.Fatalf("socket screen.list = %+v, %v", out, e)
	}
}

func TestScreenScreenshotOnDirect(t *testing.T) {
	rig, _ := screenRig(t, nil)
	direct := dialScreen(t, rig)
	direct.identify(api.PeerCapabilities{CBOR: true})
	r := direct.callCBOR(api.MethodScreenScreenshot, api.ScreenTargetParams{Kind: api.ScreenKindSimulator, ID: "U1"})
	if r.err != nil || r.enc != api.EncodingCBOR {
		t.Fatalf("screen.screenshot: enc %v, err %v", r.enc, r.err)
	}
	var out api.ScreenScreenshotResult
	if err := api.CBORUnmarshal(r.result, &out); err != nil || !bytes.Equal(out.PNG, simtest.PNG) {
		t.Fatalf("png %q, %v; want %q", out.PNG, err, simtest.PNG)
	}
}

func TestScreenStartStopOnDirect(t *testing.T) {
	rig, _ := screenRig(t, nil)
	direct := dialScreen(t, rig)
	res, err := direct.call(api.MethodScreenStart, api.ScreenTargetParams{Kind: api.ScreenKindSimulator, ID: "U2"})
	if err != nil {
		t.Fatalf("screen.start: %v", err)
	}
	var dev api.ScreenTarget
	if e := json.Unmarshal(res, &dev); e != nil || dev.ID != "U2" || dev.Name != "iPhone 17 Pro" || dev.State != api.ScreenStateOn {
		t.Fatalf("screen.start result %s: %v", res, e)
	}
	if _, err := direct.call(api.MethodScreenStop, api.ScreenTargetParams{Kind: api.ScreenKindSimulator, ID: "U2"}); err != nil {
		t.Fatalf("screen.stop: %v", err)
	}
	if _, err := direct.call(api.MethodScreenStart, api.ScreenTargetParams{Kind: api.ScreenKindSimulator, ID: "U9"}); err == nil || err.Code != api.CodeInvalidRequest || err.Message != "unknown simulator: U9" {
		t.Fatalf("screen.start of an unknown device: %v", err)
	}
}

func TestScreenOpenNeedsCBOR(t *testing.T) {
	rig, _ := screenRig(t, nil)
	direct := dialScreen(t, rig)
	_, err := direct.call(api.MethodScreenOpen, api.ScreenOpenParams{StreamID: "s1", Kind: api.ScreenKindSimulator, ID: "U1"})
	if err == nil || err.Message != "screen requires CBOR" {
		t.Fatalf("err %v", err)
	}
	if n := rig.d.screenStreamCountForTest(); n != 0 {
		t.Fatalf("%d streams after a refused open", n)
	}
}

func TestScreenOpenRefusesShutdownDevice(t *testing.T) {
	rig, fake := screenRig(t, nil)
	direct := dialScreen(t, rig)
	direct.identify(api.PeerCapabilities{CBOR: true})
	_, err := direct.call(api.MethodScreenOpen, api.ScreenOpenParams{StreamID: "s1", Kind: api.ScreenKindSimulator, ID: "U2"})
	if err == nil || err.Code != api.CodeInvalidRequest || err.Message != "simulator not booted: U2" {
		t.Fatalf("err %v", err)
	}
	if n := rig.d.screenStreamCountForTest(); n != 0 || fake.ActiveStreams() != 0 {
		t.Fatalf("%d streams after a refused open", n)
	}
}

func TestScreenOpenStreamsFramesOnDirect(t *testing.T) {
	rig, _ := screenRig(t, nil)
	direct := dialScreen(t, rig)
	direct.open("s1")
	tags := collectFrameTags(t, direct, "s1", 3)
	if !bytes.Equal(tags, []byte{api.ScreenTagSeed, api.ScreenTagConfig, api.ScreenTagKeyframe}) {
		t.Fatalf("tags %v", tags)
	}
	if n := direct.awaitNote(api.MethodScreenFrame); n.seq != 0 {
		t.Fatalf("screen.frame seq %d, want unnumbered", n.seq)
	}
}

func TestScreenOpenSameStreamIDReplaces(t *testing.T) {
	rig, fake := screenRig(t, nil)
	direct := dialScreen(t, rig)
	direct.open("s1")
	direct.awaitNote(api.MethodScreenFrame)
	if _, err := direct.call(api.MethodScreenOpen, api.ScreenOpenParams{StreamID: "s1", Kind: api.ScreenKindSimulator, ID: "U1"}); err != nil {
		t.Fatalf("second screen.open: %v", err)
	}
	if n := rig.d.screenStreamCountForTest(); n != 1 {
		t.Fatalf("%d streams, want 1", n)
	}
	waitFor(t, func() bool { return fake.ActiveStreams() == 1 })
	if n, ok := direct.note(api.MethodScreenClosed, 100*time.Millisecond); ok {
		t.Fatalf("replaced stream sent screen.closed %+v", n.closed(t))
	}
}

func TestScreenInputReachesServeSim(t *testing.T) {
	rig, fake := screenRig(t, nil)
	direct := dialScreen(t, rig)
	direct.open("s1")
	touch := append([]byte{0x03}, `{"type":"begin","x":0.1,"y":0.2}`...)
	if r := direct.callCBOR(api.MethodScreenInput, api.ScreenInputParams{StreamID: "s1", Data: touch}); r.err != nil {
		t.Fatalf("screen.input: %v", r.err)
	}
	waitFor(t, func() bool { return len(fake.Inputs()) == 1 })
	var got map[string]any
	if in := fake.Inputs()[0]; in[0] != 0x03 || json.Unmarshal(in[1:], &got) != nil ||
		got["type"] != "begin" || got["x"] != 0.1 || got["y"] != 0.2 || got["ack"] == nil {
		t.Fatalf("serve-sim got %q", in)
	}
	if r := direct.callCBOR(api.MethodScreenInput, api.ScreenInputParams{StreamID: "s1", Data: []byte{0x10}}); r.err == nil {
		t.Fatal("tag 0x10 accepted")
	}
	if r := direct.callCBOR(api.MethodScreenInput, api.ScreenInputParams{StreamID: "nope", Data: touch}); r.err == nil {
		t.Fatal("input to an unknown stream accepted")
	}
	time.Sleep(50 * time.Millisecond)
	if n := len(fake.Inputs()); n != 1 {
		t.Fatalf("serve-sim got %d inputs, want 1", n)
	}
}

func TestScreenListReportsInputBlocked(t *testing.T) {
	// U2 reads as blocked too, but it is shut down, so it is not checked.
	rig, _ := screenRigWith(t, nil, simtest.ShadowedRunner(simtest.DevicesJSON, "U1", "U2"))
	direct := dialScreen(t, rig)
	if res, err := direct.call(api.MethodScreenList, nil); err != nil || strings.Contains(string(res), "input_blocked") {
		t.Fatalf("screen.list without probe_input %s, %v", res, err)
	}
	res, err := direct.call(api.MethodScreenList, api.ScreenListParams{ProbeInput: true})
	if err != nil {
		t.Fatal(err)
	}
	var out api.ScreenListResult
	if e := json.Unmarshal(res, &out); e != nil || len(out.Targets) != 2 {
		t.Fatalf("screen.list %s: %v", res, e)
	}
	for _, d := range out.Targets {
		want, reason := d.ID == "U1", ""
		if want {
			reason = ios.BlockedReason(nil, "U1")
		}
		if d.InputBlocked != want || d.InputBlockedReason != reason {
			t.Errorf("%s input_blocked %v %q, want %v %q", d.ID, d.InputBlocked, d.InputBlockedReason, want, reason)
		}
	}
}

func TestScreenListProbeFailureLeavesInputUnblocked(t *testing.T) {
	base := simtest.Runner(simtest.DevicesJSON)
	run := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if slices.Contains(args, "notifyutil") {
			return nil, errors.New("spawn failed")
		}
		return base(ctx, name, args...)
	}
	rig, _ := screenRigWith(t, nil, run)
	direct := dialScreen(t, rig)
	res, err := direct.call(api.MethodScreenList, api.ScreenListParams{ProbeInput: true})
	if err != nil || strings.Contains(string(res), "input_blocked") {
		t.Fatalf("screen.list %s, %v", res, err)
	}
}

func TestScreenOpenReportsInputBlocked(t *testing.T) {
	rig, _ := screenRigWith(t, nil, simtest.ShadowedRunner(simtest.DevicesJSON, "U1"))
	direct := dialScreen(t, rig)
	direct.identify(api.PeerCapabilities{CBOR: true})
	res, err := direct.call(api.MethodScreenOpen, api.ScreenOpenParams{StreamID: "s1", Kind: api.ScreenKindSimulator, ID: "U1"})
	var out api.ScreenOpenResult
	if err != nil || json.Unmarshal(res, &out) != nil || !out.InputBlocked || out.InputBlockedReason != ios.BlockedReason(nil, "U1") || out.Screen.Width != 1206 {
		t.Fatalf("screen.open = %s, %v", res, err)
	}
	// Not blocked: the field is left out.
	rig2, _ := screenRig(t, nil)
	direct2 := dialScreen(t, rig2)
	direct2.identify(api.PeerCapabilities{CBOR: true})
	if res, err := direct2.call(api.MethodScreenOpen, api.ScreenOpenParams{StreamID: "s1", Kind: api.ScreenKindSimulator, ID: "U1"}); err != nil || strings.Contains(string(res), "input_blocked") {
		t.Fatalf("screen.open = %s, %v", res, err)
	}
}

// inputState decodes a screen.input_state notification.
func (n screenNote) inputState(t *testing.T) api.ScreenInputState {
	t.Helper()
	if n.enc != api.EncodingJSON {
		t.Fatalf("screen.input_state in encoding %v, want JSON", n.enc)
	}
	if n.seq != 0 {
		t.Fatalf("screen.input_state seq %d, want unnumbered", n.seq)
	}
	var s api.ScreenInputState
	if err := json.Unmarshal(n.params, &s); err != nil {
		t.Fatalf("decode screen.input_state: %v", err)
	}
	return s
}

func TestScreenInputStateReachesDirect(t *testing.T) {
	rig, fake := screenRig(t, nil)
	direct := dialScreen(t, rig)
	direct.open("s1")
	touch := append([]byte{0x03}, `{"type":"begin","x":0.1,"y":0.2}`...)
	input := func() {
		t.Helper()
		if r := direct.callCBOR(api.MethodScreenInput, api.ScreenInputParams{StreamID: "s1", Data: touch}); r.err != nil {
			t.Fatalf("screen.input: %v", r.err)
		}
	}
	fake.SetShadowed(true)
	input()
	if s := direct.awaitNote(api.MethodScreenInputState).inputState(t); s.StreamID != "s1" || !s.Blocked || s.Reason != ios.BlockedReason(nil, "U1") {
		t.Fatalf("screen.input_state %+v", s)
	}
	fake.SetShadowed(false)
	input()
	if s := direct.awaitNote(api.MethodScreenInputState).inputState(t); s.StreamID != "s1" || s.Blocked {
		t.Fatalf("screen.input_state %+v", s)
	}
}

func TestScreenCloseSendsClosed(t *testing.T) {
	rig, fake := screenRig(t, nil)
	direct := dialScreen(t, rig)
	direct.open("s1")
	if _, err := direct.call(api.MethodScreenClose, api.ScreenCloseParams{StreamID: "s1"}); err != nil {
		t.Fatalf("screen.close: %v", err)
	}
	if c := direct.awaitNote(api.MethodScreenClosed).closed(t); c.StreamID != "s1" || c.Reason != api.ScreenClosedClosed {
		t.Fatalf("screen.closed %+v", c)
	}
	waitFor(t, func() bool { return rig.d.screenStreamCountForTest() == 0 && fake.ActiveStreams() == 0 })
}

func TestScreenStreamEndsWhenLinkCloses(t *testing.T) {
	rig, fake := screenRig(t, nil)
	sock := screenSocket(t, rig.d)
	direct := dialScreen(t, rig)
	direct.open("s1")
	if _, err := direct.call(api.MethodScreenStart, api.ScreenTargetParams{Kind: api.ScreenKindSimulator, ID: "U2"}); err != nil {
		t.Fatalf("screen.start: %v", err)
	}
	if !deviceStreaming(t, sock, "U1") {
		t.Fatal("U1 not streaming after screen.open")
	}
	direct.hangup()
	waitFor(t, func() bool { return rig.d.screenStreamCountForTest() == 0 })
	waitFor(t, func() bool { return !deviceStreaming(t, sock, "U1") })
	waitFor(t, func() bool { return fake.ActiveStreams() == 0 })
	waitFor(t, func() bool { return rig.d.screenHoldCountForTest() == 0 })
}

func TestScreenFramesNeverReachRelayAfterResume(t *testing.T) {
	rig, _ := screenRig(t, map[string]string{"c1": "h1"})
	direct := dialScreen(t, rig)
	token := direct.identify(api.PeerCapabilities{CBOR: true, Resume: true})
	if token == "" {
		t.Fatal("no resume token")
	}
	if _, err := direct.call(api.MethodScreenOpen, api.ScreenOpenParams{StreamID: "s1", Kind: api.ScreenKindSimulator, ID: "U1"}); err != nil {
		t.Fatalf("screen.open: %v", err)
	}
	direct.awaitNote(api.MethodScreenFrame)

	relay := rig.relay["c1"]
	resumed(t, relay.call(api.MethodChannelResume, api.ChannelResumeParams{Token: token, LastSeq: direct.lastSeq.Load()}))
	// The stream stays on the link that opened it.
	direct.drain()
	direct.awaitNote(api.MethodScreenFrame)

	direct.hangup()
	deadline := time.After(300 * time.Millisecond)
	for {
		select {
		case <-deadline:
			return
		default:
		}
		m, ok := relay.next(50 * time.Millisecond)
		if ok && api.IsScreenMethod(m.method) {
			t.Fatalf("relay got %s", m.method)
		}
	}
}

func TestScreenClosedExitedWhenServeSimDies(t *testing.T) {
	rig, fake := screenRig(t, nil)
	direct := dialScreen(t, rig)
	direct.open("s1")
	direct.awaitNote(api.MethodScreenFrame)
	fake.Close()
	if c := direct.awaitNote(api.MethodScreenClosed).closed(t); c.StreamID != "s1" || c.Reason != api.ScreenClosedExited {
		t.Fatalf("screen.closed %+v", c)
	}
	waitFor(t, func() bool { return rig.d.screenStreamCountForTest() == 0 })
}

func TestScreenStopKeepsOtherClientsStream(t *testing.T) {
	rig, _ := screenRig(t, nil)
	a := dialScreen(t, rig)
	b := dialScreen(t, rig)
	a.open("s1")
	b.open("s1")
	a.awaitNote(api.MethodScreenFrame)
	b.awaitNote(api.MethodScreenFrame)

	if _, err := a.call(api.MethodScreenStop, api.ScreenTargetParams{Kind: api.ScreenKindSimulator, ID: "U1"}); err != nil {
		t.Fatalf("screen.stop: %v", err)
	}
	if c := a.awaitNote(api.MethodScreenClosed).closed(t); c.StreamID != "s1" || c.Reason != api.ScreenClosedClosed {
		t.Fatalf("A screen.closed %+v", c)
	}
	waitFor(t, func() bool { return rig.d.screenStreamCountForTest() == 1 })
	b.drain()
	for range 3 {
		if f := b.awaitNote(api.MethodScreenFrame).frame(t); f.StreamID != "s1" {
			t.Fatalf("B frame %+v", f)
		}
	}
	if n, ok := b.note(api.MethodScreenClosed, 50*time.Millisecond); ok {
		t.Fatalf("B got screen.closed %+v", n.closed(t))
	}
}

// hookServers runs onEnsure inside Ensure, after the manager took the lease,
// and counts Stop calls.
type hookServers struct {
	ep       ios.Endpoint
	onEnsure func()
	stops    atomic.Int32
}

func (s *hookServers) Ensure(context.Context, string) (ios.Endpoint, error) {
	s.onEnsure()
	return s.ep, nil
}

func (s *hookServers) Endpoint(string) (ios.Endpoint, bool) { return s.ep, true }

func (s *hookServers) Stop(string) { s.stops.Add(1) }

// nopSink is a link sink that accepts CBOR and drops every notification.
type nopSink struct{}

func (nopSink) sendNote(string, uint64, api.Encoding, []byte) error { return nil }
func (nopSink) remoteCBOR() bool                                    { return true }
func (nopSink) closeLink()                                          {}

// closingHold returns a node whose manager ends the returned hold's link
// while a start or open is in flight, and a request context on that hold.
// The hold's watcher slot is taken and never fires: this is the case where
// the watcher's Release ran before the lease was taken, so only the
// handler's own check can end the lease.
func closingHold(t *testing.T) (*Node, *hookServers, *simtest.Fake, context.Context) {
	t.Helper()
	d := newE2ETestNode(t)
	f := simtest.NewFake(t, "U1")
	linkCtx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	h := &sessionHold{ctx: linkCtx, sink: nopSink{}}
	sup := &hookServers{ep: ios.Endpoint{Origin: f.URL}, onEnsure: cancel}
	d.addScreenKind(api.ScreenKindSimulator, iosManager(d, sup, simtest.Runner(simtest.DevicesJSON), 10*time.Millisecond))
	t.Cleanup(d.closeScreens)
	d.screenStreams.watch = map[*sessionHold]struct{}{h: {}}
	return d, sup, f, withLinkReq(context.Background(), &linkReq{hold: h})
}

func TestScreenOpenLinkClosesDuringOpen(t *testing.T) {
	d, sup, f, ctx := closingHold(t)
	_, err := d.handleScreenOpen(ctx, mustJSON(api.ScreenOpenParams{StreamID: "s1", Kind: api.ScreenKindSimulator, ID: "U1"}))
	if err == nil || err.Error() != "screen: link closed" {
		t.Fatalf("screen.open = %v, want screen: link closed", err)
	}
	if n := d.screenStreamCountForTest(); n != 0 {
		t.Fatalf("%d streams recorded", n)
	}
	waitFor(t, func() bool { return f.ActiveStreams() == 0 })
	// The lease ended, so the idle timer stops the server.
	waitFor(t, func() bool { return sup.stops.Load() > 0 })
}

func TestScreenStartLinkClosesDuringStart(t *testing.T) {
	d, sup, _, ctx := closingHold(t)
	if _, err := d.handleScreenStart(ctx, mustJSON(api.ScreenTargetParams{Kind: api.ScreenKindSimulator, ID: "U1"})); err != nil {
		t.Fatalf("screen.start: %v", err)
	}
	// The handler released the lease, so the idle timer stops the server.
	waitFor(t, func() bool { return sup.stops.Load() > 0 })
}

// TestScreenKindRefused: a request that names a target with an empty or an
// unknown kind is refused with an error naming the valid kinds, and so is a
// screen.list with an unknown kind.
func TestScreenKindRefused(t *testing.T) {
	rig, _ := screenRig(t, nil)
	direct := dialScreen(t, rig)
	for _, kind := range []string{"", "desktop"} {
		for _, m := range []string{api.MethodScreenStart, api.MethodScreenStop, api.MethodScreenScreenshot, api.MethodScreenOpen} {
			_, err := direct.call(m, map[string]string{"kind": kind, "id": "U1", "stream_id": "s1"})
			if err == nil || err.Code != api.CodeInvalidRequest || !strings.Contains(err.Message, "simulator") {
				t.Errorf("%s with kind %q: %v, want a refusal naming simulator", m, kind, err)
			}
		}
	}
	_, err := direct.call(api.MethodScreenList, api.ScreenListParams{Kind: "desktop"})
	if err == nil || err.Code != api.CodeInvalidRequest || !strings.Contains(err.Message, "simulator") {
		t.Errorf("screen.list with kind desktop: %v, want a refusal naming simulator", err)
	}
}

// TestScreenListEveryKind: screen.list with no kind lists the simulator
// targets, each with its kind; with the simulator kind it lists the same.
func TestScreenListEveryKind(t *testing.T) {
	rig, _ := screenRig(t, nil)
	direct := dialScreen(t, rig)
	for _, params := range []any{nil, api.ScreenListParams{}, api.ScreenListParams{Kind: api.ScreenKindSimulator}} {
		res, err := direct.call(api.MethodScreenList, params)
		if err != nil {
			t.Fatalf("screen.list %+v: %v", params, err)
		}
		var out api.ScreenListResult
		if e := json.Unmarshal(res, &out); e != nil || len(out.Targets) != 2 {
			t.Fatalf("screen.list %+v = %s, %v", params, res, e)
		}
		for _, tg := range out.Targets {
			if tg.Kind != api.ScreenKindSimulator {
				t.Errorf("screen.list %+v: %s has kind %q", params, tg.ID, tg.Kind)
			}
		}
	}
}

// TestScreenCapabilities: a node with the simulator kind announces
// "screen":["simulator"]; a node with none has no screen key.
func TestScreenCapabilities(t *testing.T) {
	d := newTestNode(t)
	b, _ := json.Marshal(d.caps)
	if strings.Contains(string(b), `"screen"`) {
		t.Errorf("caps without screens %s have a screen key", b)
	}
	found := func(string) (string, error) { return "/x", nil }
	d.enableScreen(config.DefaultScreenConfig(), "darwin", "arm64", found)
	t.Cleanup(d.closeScreens)
	b, _ = json.Marshal(d.caps)
	if !strings.Contains(string(b), `"screen":["simulator"]`) {
		t.Errorf("caps %s lack \"screen\":[\"simulator\"]", b)
	}
}

// failingConnector is a connector whose List fails.
type failingConnector struct{ stubConnector }

func (failingConnector) Platform() string { return "test" }
func (failingConnector) Name() string     { return "broken" }
func (failingConnector) List(context.Context) ([]api.ScreenTarget, error) {
	return nil, errors.New("simctl broke")
}

// TestScreenStartUnknownNamesFailedConnectors: an unknown simulator id, while
// a connector failed to list, is refused with the connectors that failed.
func TestScreenStartUnknownNamesFailedConnectors(t *testing.T) {
	rig := newResumeRig(t, func(n *Node) {
		n.addScreenKind(api.ScreenKindSimulator, sim.NewManager([]sim.Connector{stubConnector{name: "stub"}, failingConnector{}}, time.Minute, n.log))
	}, nil)
	t.Cleanup(rig.d.closeScreens)
	direct := dialScreen(t, rig)
	_, err := direct.call(api.MethodScreenStart, api.ScreenTargetParams{Kind: api.ScreenKindSimulator, ID: "U9"})
	want := "unknown simulator: U9; failed to list: test/broken: simctl broke"
	if err == nil || err.Code != api.CodeInvalidRequest || !strings.Contains(err.Message, "failed to list") || err.Message != want {
		t.Fatalf("screen.start of an unknown id: %v, want %q", err, want)
	}
}
