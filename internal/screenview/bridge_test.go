package screenview

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/MunifTanjim/argus/internal/api"
)

type call struct {
	method string
	params any
}

type fakeCaller struct {
	mu      sync.Mutex
	calls   []call
	openErr error
	// inputErr fails every screen.input; inputGate, when set, holds each
	// screen.input until it is closed.
	inputErr  error
	inputGate chan struct{}
	// openBlocked makes screen.open report the device's input blocked.
	openBlocked bool
	// openNoScreen makes screen.open report no screen.
	openNoScreen bool
	// openGate, when set, holds each screen.open until it is closed.
	openGate chan struct{}
	// afterInline, when set, runs after CallInline's inline, as the client
	// read loop goes on to the notifications that follow the reply.
	afterInline func()
	// errAfterInline, when set, is CallInline's error after inline ran, as
	// when the link closes right after the reply.
	errAfterInline error
}

func (f *fakeCaller) CallInline(m string, p, out any, inline func(error)) error {
	err := f.Call(m, p, out)
	inline(err)
	f.mu.Lock()
	after := f.afterInline
	f.mu.Unlock()
	if after != nil {
		after()
	}
	if f.errAfterInline != nil {
		return f.errAfterInline
	}
	return err
}

func (f *fakeCaller) Call(m string, p, out any) error {
	f.mu.Lock()
	f.calls = append(f.calls, call{m, p})
	openErr, inputErr, gate, openBlocked, noScreen, openGate := f.openErr, f.inputErr, f.inputGate, f.openBlocked, f.openNoScreen, f.openGate
	f.mu.Unlock()
	if m == api.MethodScreenInput {
		if gate != nil {
			<-gate
		}
		return inputErr
	}
	if m == api.MethodScreenOpen {
		if openGate != nil {
			<-openGate
		}
		if openErr != nil {
			return openErr
		}
		if !noScreen {
			out.(*api.ScreenOpenResult).Screen = api.ScreenGeometry{Width: 1206, Height: 2622}
		}
		out.(*api.ScreenOpenResult).InputBlocked = openBlocked
		if openBlocked {
			out.(*api.ScreenOpenResult).InputBlockedReason = "open reason"
		}
	}
	return nil
}

func (f *fakeCaller) find(method string) []any {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []any
	for _, c := range f.calls {
		if c.method == method {
			out = append(out, c.params)
		}
	}
	return out
}

func (f *fakeCaller) waitFor(t *testing.T, method string, n int) []any {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if got := f.find(method); len(got) >= n {
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d %s calls; got %d", n, method, len(f.find(method)))
	return nil
}

// directLink is a direct link that is never replaced.
func directLink() (bool, string) { return true, "L1" }

func startBridge(t *testing.T, fc *fakeCaller, link Link) (*Bridge, string) {
	t.Helper()
	b := NewBridge(fc, "n1", api.ScreenKindSimulator, "U1", link)
	u, err := b.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return b, u
}

func hostPort(t *testing.T, rawURL string) string {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	return u.Host
}

func portOf(t *testing.T, rawURL string) string {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	return u.Port()
}

func tokenOf(t *testing.T, rawURL string) string {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get("t")
}

// cookies holds the cookie each bridge URL's token was traded for.
var cookies sync.Map

// cookieHeader trades rawURL's one-time token for the bridge's cookie, once,
// and returns the Cookie header.
func cookieHeader(t *testing.T, rawURL string) string {
	t.Helper()
	if v, ok := cookies.Load(rawURL); ok {
		return v.(string)
	}
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Get(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	cks := res.Cookies()
	if res.StatusCode != http.StatusSeeOther || len(cks) != 1 {
		t.Fatalf("token exchange: %d, cookies %v", res.StatusCode, cks)
	}
	h := cks[0].Name + "=" + cks[0].Value
	cookies.Store(rawURL, h)
	return h
}

func dialViewer(t *testing.T, rawURL string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	host := hostPort(t, rawURL)
	c, _, err := websocket.Dial(ctx, "ws://"+host+"/ws", &websocket.DialOptions{
		HTTPHeader: http.Header{
			"Origin": {"http://" + host},
			"Cookie": {cookieHeader(t, rawURL)},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	return c
}

func frameNote(t *testing.T, streamID string, data []byte) api.Notification {
	t.Helper()
	b, err := api.EncodingCBOR.Marshal(api.ScreenFrame{StreamID: streamID, Data: data})
	if err != nil {
		t.Fatal(err)
	}
	return api.Notification{Method: api.MethodScreenFrame, Params: b, Enc: api.EncodingCBOR}
}

func jsonNote(t *testing.T, method string, v any) api.Notification {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return api.Notification{Method: method, Params: b, Enc: api.EncodingJSON}
}

func readMsg(t *testing.T, c *websocket.Conn) (websocket.MessageType, []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	typ, data, err := c.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return typ, data
}

func readCloseErr(t *testing.T, c *websocket.Conn) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		if _, _, err := c.Read(ctx); err != nil {
			return err
		}
	}
}

func openStreamID(t *testing.T, fc *fakeCaller, n int) string {
	t.Helper()
	opens := fc.waitFor(t, api.MethodScreenOpen, n)
	p := opens[n-1].(api.ScreenOpenParams)
	if p.NodeID != "n1" || p.Kind != api.ScreenKindSimulator || p.ID != "U1" || len(p.StreamID) != 16 {
		t.Fatalf("screen.open params %+v", p)
	}
	return p.StreamID
}

func TestBridgeAuthFlow(t *testing.T) {
	_, u := startBridge(t, &fakeCaller{}, directLink)
	if !strings.HasPrefix(u, "http://127.0.0.1:") {
		t.Fatalf("url %q", u)
	}
	if tok := tokenOf(t, u); len(tok) != 43 {
		t.Fatalf("token %q: want 43 base64url chars", tok)
	}
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	res, err := c.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 || res.Request.URL.RawQuery != "" {
		t.Fatalf("%d %s", res.StatusCode, res.Request.URL)
	}
	if got := res.Header.Get("Content-Security-Policy"); !strings.Contains(got, "default-src 'self'") {
		t.Fatalf("csp %q", got)
	}
	r2, err := http.Get(strings.Split(u, "?")[0])
	if err != nil {
		t.Fatal(err)
	}
	r2.Body.Close()
	if r2.StatusCode != 403 {
		t.Fatalf("no cookie: %d", r2.StatusCode)
	}
}

func TestBridgeSetsPortScopedCookie(t *testing.T) {
	_, u := startBridge(t, &fakeCaller{}, directLink)
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/" {
		t.Fatalf("%d %q", res.StatusCode, res.Header.Get("Location"))
	}
	sc := res.Header.Get("Set-Cookie")
	for _, part := range []string{"argus_screen_" + portOf(t, u) + "=", "HttpOnly", "SameSite=Strict", "Path=/"} {
		if !strings.Contains(sc, part) {
			t.Fatalf("Set-Cookie %q lacks %q", sc, part)
		}
	}
	cks := res.Cookies()
	if len(cks) != 1 || len(cks[0].Value) != 43 || cks[0].Value == tokenOf(t, u) {
		t.Fatalf("cookie %v: want a 43-char value that is not the token", cks)
	}
}

func TestBridgeTokenIsOneTime(t *testing.T) {
	_, u := startBridge(t, &fakeCaller{}, directLink)
	ck := cookieHeader(t, u) // spends the token
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	res, err := noRedirect.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden || res.Header.Get("Set-Cookie") != "" {
		t.Fatalf("reused token without cookie: %d cookie %q", res.StatusCode, res.Header.Get("Set-Cookie"))
	}

	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("Cookie", ck)
	res, err = noRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/" || res.Header.Get("Set-Cookie") != "" {
		t.Fatalf("reused token with cookie: %d %q cookie %q", res.StatusCode, res.Header.Get("Location"), res.Header.Get("Set-Cookie"))
	}

	req, _ = http.NewRequest("GET", strings.Split(u, "?")[0], nil)
	req.Header.Set("Cookie", "argus_screen_"+portOf(t, u)+"="+tokenOf(t, u))
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("token as the cookie value: %d", res.StatusCode)
	}
}

func TestBridgeRefusesWrongToken(t *testing.T) {
	_, u := startBridge(t, &fakeCaller{}, directLink)
	base := strings.Split(u, "?")[0]
	for _, target := range []string{
		base + "?t=wrong",
		base + "viewer.js?t=" + tokenOf(t, u),
		base + "ws?t=" + tokenOf(t, u),
	} {
		c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		res, err := c.Get(target)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 403 || res.Header.Get("Set-Cookie") != "" {
			t.Fatalf("%s: %d cookie %q", target, res.StatusCode, res.Header.Get("Set-Cookie"))
		}
	}
	req, _ := http.NewRequest("GET", base, nil)
	req.Header.Set("Cookie", "argus_screen_"+portOf(t, u)+"=wrong")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Fatalf("wrong cookie: %d", res.StatusCode)
	}
	req, _ = http.NewRequest("GET", base, nil)
	req.Header.Set("Cookie", "argus_screen="+tokenOf(t, u))
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Fatalf("unscoped cookie name: %d", res.StatusCode)
	}
}

func TestBridgeRefusesWrongHost(t *testing.T) {
	_, u := startBridge(t, &fakeCaller{}, directLink)
	for _, host := range []string{"evil.example:" + portOf(t, u), "127.0.0.1:1", "localhost"} {
		req, _ := http.NewRequest("GET", u, nil)
		req.Host = host
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusMisdirectedRequest {
			t.Fatalf("host %q: %d", host, res.StatusCode)
		}
	}
	req, _ := http.NewRequest("GET", u, nil)
	req.Host = "localhost:" + portOf(t, u)
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("localhost host: %d", res.StatusCode)
	}
}

func TestBridgeRefusesWrongOrigin(t *testing.T) {
	fc := &fakeCaller{}
	_, u := startBridge(t, fc, directLink)
	host := hostPort(t, u)
	for _, origin := range []string{"http://evil.example", "http://127.0.0.1:1", "", "null"} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		h := http.Header{"Cookie": {cookieHeader(t, u)}}
		if origin != "" {
			h.Set("Origin", origin)
		}
		_, res, err := websocket.Dial(ctx, "ws://"+host+"/ws", &websocket.DialOptions{HTTPHeader: h})
		cancel()
		if err == nil {
			t.Fatalf("origin %q: dial succeeded", origin)
		}
		if res == nil || res.StatusCode != 403 {
			t.Fatalf("origin %q: %v %v", origin, res, err)
		}
	}
	// Right origin without the cookie is also refused.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, res, err := websocket.Dial(ctx, "ws://"+host+"/ws", &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": {"http://" + host}},
	})
	if err == nil || res == nil || res.StatusCode != 403 {
		t.Fatalf("no cookie: %v %v", res, err)
	}
	if n := len(fc.find(api.MethodScreenOpen)); n != 0 {
		t.Fatalf("screen.open called %d times", n)
	}
}

func TestBridgeServesAssetsWithHeaders(t *testing.T) {
	_, u := startBridge(t, &fakeCaller{}, directLink)
	base := strings.Split(u, "?")[0]
	for path, want := range map[string]struct{ ctype, body string }{
		"":          {"text/html", "viewer.js"},
		"viewer.js": {"text/javascript", "VideoDecoder"},
	} {
		req, _ := http.NewRequest("GET", base+path, nil)
		req.Header.Set("Cookie", cookieHeader(t, u))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 200 {
			t.Fatalf("%q: %d", path, res.StatusCode)
		}
		if got := res.Header.Get("Content-Security-Policy"); got != "default-src 'self'; img-src 'self' blob:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'" {
			t.Fatalf("%q csp %q", path, got)
		}
		if got := res.Header.Get("Cache-Control"); got != "no-store" {
			t.Fatalf("%q cache-control %q", path, got)
		}
		if got := res.Header.Get("Content-Type"); !strings.HasPrefix(got, want.ctype) {
			t.Fatalf("%q content-type %q", path, got)
		}
		if !strings.Contains(string(body), want.body) {
			t.Fatalf("%q body lacks %q", path, want.body)
		}
	}
	req, _ := http.NewRequest("GET", base+"nope", nil)
	req.Header.Set("Cookie", cookieHeader(t, u))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 404 {
		t.Fatalf("unknown path: %d", res.StatusCode)
	}
}

func TestBlockedInputBanner(t *testing.T) {
	if got := blockedInputBanner("r."); got != "Touch and keyboard input is blocked: r." {
		t.Errorf("got %q", got)
	}
	if got := blockedInputBanner(""); got != "Touch and keyboard input is blocked." {
		t.Errorf("empty reason: got %q", got)
	}
}

func TestBridgeForwardsInputState(t *testing.T) {
	fc := &fakeCaller{}
	b, u := startBridge(t, fc, directLink)
	c := dialViewer(t, u)
	id := openStreamID(t, fc, 1)
	if typ, data := readMsg(t, c); typ != websocket.MessageText || !strings.Contains(string(data), `"config"`) {
		t.Fatalf("config msg %v %s", typ, data)
	}

	if b.Deliver(jsonNote(t, api.MethodScreenInputState, api.ScreenInputState{StreamID: "other", Blocked: true})) {
		t.Fatal("Deliver other stream's screen.input_state = true")
	}
	if !b.Deliver(jsonNote(t, api.MethodScreenInputState, api.ScreenInputState{StreamID: id, Blocked: true, Reason: "note reason"})) {
		t.Fatal("Deliver screen.input_state = false")
	}
	want := `{"type":"input","blocked":true,"message":"Touch and keyboard input is blocked: note reason"}`
	if typ, data := readMsg(t, c); typ != websocket.MessageText || string(data) != want {
		t.Fatalf("blocked msg %v %s, want %s", typ, data, want)
	}
	if !b.Deliver(jsonNote(t, api.MethodScreenInputState, api.ScreenInputState{StreamID: id})) {
		t.Fatal("Deliver screen.input_state = false")
	}
	if typ, data := readMsg(t, c); typ != websocket.MessageText || string(data) != `{"type":"input","blocked":false}` {
		t.Fatalf("unblocked msg %v %s", typ, data)
	}
	// A note without a reason still shows the banner.
	b.Deliver(jsonNote(t, api.MethodScreenInputState, api.ScreenInputState{StreamID: id, Blocked: true}))
	if typ, data := readMsg(t, c); typ != websocket.MessageText || string(data) != `{"type":"input","blocked":true,"message":"Touch and keyboard input is blocked."}` {
		t.Fatalf("blocked msg without reason %v %s", typ, data)
	}
}

func TestBridgeOpenBlockedSendsBannerFirst(t *testing.T) {
	fc := &fakeCaller{openBlocked: true}
	_, u := startBridge(t, fc, directLink)
	c := dialViewer(t, u)
	want := `{"type":"input","blocked":true,"message":"Touch and keyboard input is blocked: open reason"}`
	if typ, data := readMsg(t, c); typ != websocket.MessageText || string(data) != want {
		t.Fatalf("first msg %v %s, want %s", typ, data, want)
	}
	if typ, data := readMsg(t, c); typ != websocket.MessageText || string(data) != `{"type":"config","screen":{"width":1206,"height":2622}}` {
		t.Fatalf("second msg %v %s", typ, data)
	}
}

// TestBridgeOpenSendsConfigWithoutScreen: the viewer gets the config message
// after every successful open, as it shows "Live" on it, even with no screen.
func TestBridgeOpenSendsConfigWithoutScreen(t *testing.T) {
	fc := &fakeCaller{openNoScreen: true}
	_, u := startBridge(t, fc, directLink)
	c := dialViewer(t, u)
	if typ, data := readMsg(t, c); typ != websocket.MessageText || string(data) != `{"type":"config","screen":{"width":0,"height":0}}` {
		t.Fatalf("first msg %v %s", typ, data)
	}
}

func TestBridgeInputBlockedState(t *testing.T) {
	fc := &fakeCaller{openBlocked: true}
	b, u := startBridge(t, fc, directLink)
	if blocked, known := b.InputBlocked(); blocked || known {
		t.Fatalf("before any open: %v, %v", blocked, known)
	}
	c := dialViewer(t, u)
	id := openStreamID(t, fc, 1)
	readMsg(t, c) // the banner
	if blocked, known := b.InputBlocked(); !blocked || !known {
		t.Fatalf("after a blocked open: %v, %v", blocked, known)
	}
	b.Deliver(jsonNote(t, api.MethodScreenInputState, api.ScreenInputState{StreamID: "other", Blocked: false}))
	if blocked, _ := b.InputBlocked(); !blocked {
		t.Fatal("another stream's note changed the state")
	}
	b.Deliver(jsonNote(t, api.MethodScreenInputState, api.ScreenInputState{StreamID: id}))
	if blocked, known := b.InputBlocked(); blocked || !known {
		t.Fatalf("after an unblocked note: %v, %v", blocked, known)
	}
}

// The open result reaches the page, and sets the input state, before the
// notifications the node sends after its reply.
func TestBridgeSendsOpenResultBeforeLaterNotes(t *testing.T) {
	fc := &fakeCaller{}
	var b *Bridge
	fc.afterInline = func() {
		id := fc.find(api.MethodScreenOpen)[0].(api.ScreenOpenParams).StreamID
		if !b.Deliver(frameNote(t, id, []byte{2, 0xAA})) {
			t.Error("Deliver frame = false")
		}
		if !b.Deliver(jsonNote(t, api.MethodScreenInputState, api.ScreenInputState{StreamID: id, Blocked: true})) {
			t.Error("Deliver input state = false")
		}
	}
	b, u := startBridge(t, fc, directLink)
	c := dialViewer(t, u)

	want := []string{
		`{"type":"config","screen":{"width":1206,"height":2622}}`,
		"\x02\xaa",
		`{"type":"input","blocked":true,"message":"Touch and keyboard input is blocked."}`,
	}
	for i, w := range want {
		if _, data := readMsg(t, c); string(data) != w {
			t.Fatalf("msg %d = %q, want %q", i, data, w)
		}
	}
	// The note is newer than the open result, which said not blocked.
	if blocked, known := b.InputBlocked(); !blocked || !known {
		t.Fatalf("InputBlocked = %v, %v, want the note's blocked state", blocked, known)
	}
}

// An open whose reply arrived is a success, even when the call then fails: the
// page got the open result, so it must not also get a stream error.
func TestBridgeOpenWithReplyIsSuccess(t *testing.T) {
	fc := &fakeCaller{errAfterInline: errors.New("link closed")}
	b, u := startBridge(t, fc, directLink)
	c := dialViewer(t, u)
	id := openStreamID(t, fc, 1)
	if _, data := readMsg(t, c); string(data) != `{"type":"config","screen":{"width":1206,"height":2622}}` {
		t.Fatalf("first msg %s", data)
	}
	if !b.Deliver(frameNote(t, id, []byte{2, 0xAA})) {
		t.Fatal("viewer gone after an open with a reply")
	}
	if typ, data := readMsg(t, c); typ != websocket.MessageBinary || !bytes.Equal(data, []byte{2, 0xAA}) {
		t.Fatalf("msg %v %q, want the frame", typ, data)
	}
}

func TestBridgeRelaysFramesAndInput(t *testing.T) {
	fc := &fakeCaller{}
	b, u := startBridge(t, fc, directLink)
	c := dialViewer(t, u)
	id := openStreamID(t, fc, 1)

	typ, data := readMsg(t, c)
	if typ != websocket.MessageText || string(data) != `{"type":"config","screen":{"width":1206,"height":2622}}` {
		t.Fatalf("config msg %v %s", typ, data)
	}

	if !b.Deliver(frameNote(t, id, []byte{2, 0xAA})) {
		t.Fatal("Deliver own frame = false")
	}
	typ, data = readMsg(t, c)
	if typ != websocket.MessageBinary || !bytes.Equal(data, []byte{2, 0xAA}) {
		t.Fatalf("frame msg %v %x", typ, data)
	}
	if b.Deliver(frameNote(t, "other", []byte{2})) {
		t.Fatal("Deliver other stream = true")
	}
	if b.Deliver(api.Notification{Method: api.MethodTerminalOutput}) {
		t.Fatal("Deliver other method = true")
	}

	if !b.Deliver(jsonNote(t, api.MethodScreenConfig, api.ScreenConfigNote{StreamID: id, Screen: api.ScreenGeometry{Width: 800, Height: 600, Orientation: "landscape_left"}})) {
		t.Fatal("Deliver screen.config = false")
	}
	typ, data = readMsg(t, c)
	if typ != websocket.MessageText || string(data) != `{"type":"config","screen":{"width":800,"height":600,"orientation":"landscape_left"}}` {
		t.Fatalf("config note %v %s", typ, data)
	}

	in := append([]byte{0x03}, `{"type":"begin","x":0.5,"y":0.5}`...)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Write(ctx, websocket.MessageBinary, in); err != nil {
		t.Fatal(err)
	}
	inputs := fc.waitFor(t, api.MethodScreenInput, 1)
	ip := inputs[0].(api.ScreenInputParams)
	if ip.NodeID != "n1" || ip.StreamID != id || !bytes.Equal(ip.Data, in) {
		t.Fatalf("screen.input %+v", ip)
	}

	c.Close(websocket.StatusNormalClosure, "")
	closes := fc.waitFor(t, api.MethodScreenClose, 1)
	if cp := closes[0].(api.ScreenCloseParams); cp.NodeID != "n1" || cp.StreamID != id {
		t.Fatalf("screen.close %+v", cp)
	}
	if b.Deliver(frameNote(t, id, []byte{2})) {
		t.Fatal("Deliver after viewer closed = true")
	}
}

func TestBridgeForwardsStreamClosed(t *testing.T) {
	fc := &fakeCaller{}
	b, u := startBridge(t, fc, directLink)
	c := dialViewer(t, u)
	id := openStreamID(t, fc, 1)
	readMsg(t, c) // config

	if !b.Deliver(jsonNote(t, api.MethodScreenClosed, api.ScreenClosed{StreamID: id, Reason: api.ScreenClosedExited})) {
		t.Fatal("Deliver screen.closed = false")
	}
	typ, data := readMsg(t, c)
	if typ != websocket.MessageText || string(data) != `{"type":"closed","reason":"exited"}` {
		t.Fatalf("closed msg %v %s", typ, data)
	}
	if err := readCloseErr(t, c); websocket.CloseStatus(err) != websocket.StatusNormalClosure {
		t.Fatalf("close %v", err)
	}
	if b.Deliver(frameNote(t, id, []byte{2})) {
		t.Fatal("Deliver after screen.closed = true")
	}
	// The node already ended the stream, so the bridge does not send screen.close.
	// Close waits for every viewer handler, so any screen.close has happened by now.
	b.Close()
	if n := len(fc.find(api.MethodScreenClose)); n != 0 {
		t.Fatalf("screen.close called %d times", n)
	}
}

func TestBridgeOpenFailureSendsStreamError(t *testing.T) {
	fc := &fakeCaller{openErr: errors.New("boom")}
	_, u := startBridge(t, fc, directLink)
	c := dialViewer(t, u)
	typ, data := readMsg(t, c)
	if typ != websocket.MessageText || string(data) != `{"type":"closed","reason":"error"}` {
		t.Fatalf("msg %v %s", typ, data)
	}
	if err := readCloseErr(t, c); websocket.CloseStatus(err) != websocket.StatusInternalError {
		t.Fatalf("want close 1011, got %v", err)
	}
	// The open may still finish on the node after it failed here, so the
	// bridge closes the stream anyway.
	closes := fc.waitFor(t, api.MethodScreenClose, 1)
	if cp := closes[0].(api.ScreenCloseParams); cp.StreamID != openStreamID(t, fc, 1) {
		t.Fatalf("screen.close %+v", cp)
	}
}

func TestBridgeClosesViewerWhenKeyframeDoesNotFit(t *testing.T) {
	fc := &fakeCaller{}
	b := NewBridge(fc, "n1", api.ScreenKindSimulator, "U1", directLink)
	b.queueSize = 1
	u, err := b.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	c := dialViewer(t, u)
	c.SetReadLimit(-1)
	id := openStreamID(t, fc, 1)

	// The page does not read yet, so large keyframes fill the socket buffers,
	// then the one-slot queue, and the next keyframe does not fit.
	payload := make([]byte, 1<<20)
	payload[0] = 2
	note := frameNote(t, id, payload)
	for i := 0; b.get(id) != nil; i++ {
		if i == 1000 {
			t.Fatal("viewer never overflowed")
		}
		if !b.Deliver(note) {
			break
		}
	}
	if b.get(id) != nil {
		t.Fatal("viewer still registered")
	}
	if err := readCloseErr(t, c); websocket.CloseStatus(err) != websocket.StatusTryAgainLater {
		t.Fatalf("want close 1013, got %v", err)
	}
	closes := fc.waitFor(t, api.MethodScreenClose, 1)
	if cp := closes[0].(api.ScreenCloseParams); cp.StreamID != id {
		t.Fatalf("screen.close %+v", cp)
	}
}

func TestBridgeClosedTextSurvivesFullQueue(t *testing.T) {
	fc := &fakeCaller{}
	b := NewBridge(fc, "n1", api.ScreenKindSimulator, "U1", directLink)
	b.queueSize = 1
	u, err := b.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	c := dialViewer(t, u)
	c.SetReadLimit(-1)
	id := openStreamID(t, fc, 1)

	// Fill the socket buffers and the one-slot queue with deltas, which are
	// dropped rather than closing the viewer.
	payload := make([]byte, 1<<20)
	payload[0] = 3
	note := frameNote(t, id, payload)
	for i := 0; i < 64; i++ {
		b.Deliver(note)
	}
	if !b.Deliver(jsonNote(t, api.MethodScreenClosed, api.ScreenClosed{StreamID: id, Reason: api.ScreenClosedExited})) {
		t.Fatal("Deliver screen.closed = false")
	}
	var last []byte
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for {
		typ, data, err := c.Read(ctx)
		if err != nil {
			if websocket.CloseStatus(err) != websocket.StatusNormalClosure {
				t.Fatalf("close %v", err)
			}
			break
		}
		if typ == websocket.MessageText {
			last = data
		}
	}
	if string(last) != `{"type":"closed","reason":"exited"}` {
		t.Fatalf("last text %s", last)
	}
}

func TestBridgeClosesViewersWhenLinkNotDirect(t *testing.T) {
	direct := atomic.Bool{}
	direct.Store(true)
	fc := &fakeCaller{}
	b, u := startBridge(t, fc, func() (bool, string) { return direct.Load(), "L1" })
	c := dialViewer(t, u)
	id := openStreamID(t, fc, 1)
	readMsg(t, c) // config

	b.LinkChanged() // still direct: no effect
	direct.Store(false)
	b.LinkChanged()
	err := readCloseErr(t, c)
	var ce websocket.CloseError
	if !errors.As(err, &ce) || ce.Code != 4001 || ce.Reason != "Direct link lost" {
		t.Fatalf("close %v", err)
	}
	closes := fc.waitFor(t, api.MethodScreenClose, 1)
	if cp := closes[0].(api.ScreenCloseParams); cp.StreamID != id {
		t.Fatalf("screen.close %+v", cp)
	}

	c2 := dialViewer(t, u)
	err = readCloseErr(t, c2)
	if !errors.As(err, &ce) || ce.Code != 4001 || ce.Reason != "Direct link lost" {
		t.Fatalf("second close %v", err)
	}
	if n := len(fc.find(api.MethodScreenOpen)); n != 1 {
		t.Fatalf("screen.open called %d times", n)
	}
}

func wantLinkLost(t *testing.T, c *websocket.Conn) {
	t.Helper()
	err := readCloseErr(t, c)
	var ce websocket.CloseError
	if !errors.As(err, &ce) || ce.Code != 4001 || ce.Reason != "Direct link lost" {
		t.Fatalf("close %v, want 4001 Direct link lost", err)
	}
}

// A direct link replaced by another direct link ends the viewers of the old
// one: the node closed their streams with the old link.
func TestBridgeClosesViewersWhenLinkReplaced(t *testing.T) {
	var id atomic.Value
	id.Store("L1")
	fc := &fakeCaller{}
	b, u := startBridge(t, fc, func() (bool, string) { return true, id.Load().(string) })
	c := dialViewer(t, u)
	openStreamID(t, fc, 1)
	readMsg(t, c) // config

	b.LinkChanged() // same link: no effect
	if b.get(openStreamID(t, fc, 1)) == nil {
		t.Fatal("viewer ended while its link stayed")
	}
	id.Store("L2")
	b.LinkChanged()
	wantLinkLost(t, c)

	// A viewer that opens on the new link stays.
	c2 := dialViewer(t, u)
	id2 := openStreamID(t, fc, 2)
	readMsg(t, c2) // config
	b.LinkChanged()
	if b.get(id2) == nil {
		t.Fatal("viewer on the current link ended")
	}
}

// The node answers "unknown stream_id" for a stream it ended without telling
// the bridge; the viewer then ends as on a lost link.
func TestBridgeUnknownStreamEndsViewer(t *testing.T) {
	fc := &fakeCaller{inputErr: &api.RPCError{Code: api.CodeInvalidRequest, Message: "unknown stream_id: x"}}
	b, u := startBridge(t, fc, directLink)
	c := dialViewer(t, u)
	openStreamID(t, fc, 1)
	readMsg(t, c) // config
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Write(ctx, websocket.MessageBinary, append([]byte{0x04}, `{"button":"home"}`...)); err != nil {
		t.Fatal(err)
	}
	wantLinkLost(t, c)
	b.Close()
	if n := len(fc.find(api.MethodScreenClose)); n != 0 {
		t.Fatalf("screen.close called %d times for a stream the node does not know", n)
	}
}

// The backstop ends the viewer while the page's read waits on a full input
// queue; the queue still closes, so Close returns. The watcher picks at random
// between the finished viewer and the finished sender, so try several times.
func TestBridgeBackstopFreesReadOnFullQueue(t *testing.T) {
	for round := 0; round < 8; round++ {
		gate := make(chan struct{})
		fc := &fakeCaller{
			inputGate: gate,
			inputErr:  &api.RPCError{Code: api.CodeInvalidRequest, Message: "unknown stream_id: x"},
		}
		b := NewBridge(fc, "n1", api.ScreenKindSimulator, "U1", directLink)
		u, err := b.Start()
		if err != nil {
			t.Fatal(err)
		}
		c := dialViewer(t, u)
		openStreamID(t, fc, 1)
		readMsg(t, c) // config
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		key := append([]byte{0x06}, `{"type":"down","usage":4}`...)
		if err := c.Write(ctx, websocket.MessageBinary, key); err != nil {
			t.Fatal(err)
		}
		fc.waitFor(t, api.MethodScreenInput, 1) // in flight, held by the gate
		// Keys do not merge: these fill the queue, and the read waits.
		for i := 0; i < inputQueueSize+2; i++ {
			if err := c.Write(ctx, websocket.MessageBinary, key); err != nil {
				t.Fatal(err)
			}
		}
		cancel()
		time.Sleep(50 * time.Millisecond)
		// Read like a page, so the close handshake completes.
		go func() {
			for {
				if _, _, err := c.Read(context.Background()); err != nil {
					return
				}
			}
		}()
		close(gate) // the held input fails with unknown stream_id
		closed := make(chan struct{})
		go func() { b.Close(); close(closed) }()
		select {
		case <-closed:
		case <-time.After(5 * time.Second):
			t.Fatalf("round %d: Close hung", round)
		}
	}
}

// The sender closes the queue when the backstop ends it, so a read that
// waits on the full queue returns, whether or not anything else closes it.
func TestSendInputClosesQueueOnBackstop(t *testing.T) {
	fc := &fakeCaller{inputErr: &api.RPCError{Code: api.CodeInvalidRequest, Message: "unknown stream_id: x"}}
	b := NewBridge(fc, "n1", api.ScreenKindSimulator, "U1", directLink)
	v := newViewer("s1", 4)
	in := newInputQueue(2)
	key := append([]byte{0x06}, `{"type":"down","usage":4}`...)
	in.push(key)
	b.sendInput(v, in)
	if !v.ended() {
		t.Fatal("backstop did not finish the viewer")
	}
	pushed := make(chan bool, 1)
	go func() {
		ok := true
		for i := 0; i < 3 && ok; i++ {
			ok = in.push(key)
		}
		pushed <- ok
	}()
	select {
	case ok := <-pushed:
		if ok {
			t.Fatal("push succeeded on a closed queue")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("push waits on a full queue after the sender ended")
	}
}

// Other input errors leave the stream open.
func TestBridgeInputErrorKeepsViewer(t *testing.T) {
	fc := &fakeCaller{inputErr: &api.RPCError{Code: api.CodeInvalidRequest, Message: "input refused"}}
	b, u := startBridge(t, fc, directLink)
	c := dialViewer(t, u)
	id := openStreamID(t, fc, 1)
	readMsg(t, c) // config
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Write(ctx, websocket.MessageBinary, []byte{0x10}); err != nil {
		t.Fatal(err)
	}
	fc.waitFor(t, api.MethodScreenInput, 1)
	if !b.Deliver(frameNote(t, id, []byte{2, 1})) {
		t.Fatal("viewer ended after a refused input")
	}
}

func touchMsg(typ string, x float64) []byte {
	b, _ := json.Marshal(map[string]any{"type": typ, "x": x, "y": 0.5})
	return append([]byte{0x03}, b...)
}

// While a screen.input is in flight, later touch moves collapse into the newest
// one; every other message is sent, in order.
func TestBridgeCoalescesMovesWhileInputInFlight(t *testing.T) {
	gate := make(chan struct{})
	fc := &fakeCaller{inputGate: gate}
	_, u := startBridge(t, fc, directLink)
	c := dialViewer(t, u)
	openStreamID(t, fc, 1)
	readMsg(t, c) // config

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var sent [][]byte
	sent = append(sent, touchMsg("begin", 0))
	for i := 1; i <= 20; i++ {
		sent = append(sent, touchMsg("move", float64(i)/20))
	}
	key := append([]byte{0x06}, `{"type":"down","usage":4}`...)
	sent = append(sent, touchMsg("end", 1), key)
	for i := 1; i <= 5; i++ {
		sent = append(sent, touchMsg("move", float64(i)))
	}
	for _, m := range sent {
		if err := c.Write(ctx, websocket.MessageBinary, m); err != nil {
			t.Fatal(err)
		}
	}
	fc.waitFor(t, api.MethodScreenInput, 1) // begin is in flight
	time.Sleep(100 * time.Millisecond)      // the rest queue behind it
	close(gate)

	var got [][]byte
	deadline := time.Now().Add(5 * time.Second)
	for {
		got = got[:0]
		for _, p := range fc.find(api.MethodScreenInput) {
			got = append(got, p.(api.ScreenInputParams).Data)
		}
		if len(got) > 0 && bytes.Equal(got[len(got)-1], sent[len(sent)-1]) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("last input never sent; got %d", len(got))
		}
		time.Sleep(5 * time.Millisecond)
	}
	// begin, the last of the first moves, end, key, the last of the later moves.
	want := [][]byte{sent[0], sent[20], sent[21], sent[22], sent[len(sent)-1]}
	if len(got) != len(want) {
		t.Fatalf("sent %d inputs, want %d: %q", len(got), len(want), got)
	}
	for i := range want {
		if !bytes.Equal(got[i], want[i]) {
			t.Fatalf("input %d = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestIsTouchMove(t *testing.T) {
	for _, c := range []struct {
		data []byte
		want bool
	}{
		{touchMsg("move", 0.5), true},
		{touchMsg("begin", 0.5), false},
		{touchMsg("end", 0.5), false},
		{append([]byte{0x06}, `{"type":"move"}`...), false},
		{[]byte{0x03}, false},
		{append([]byte{0x03}, `not json`...), false},
	} {
		if got := isTouchMove(c.data); got != c.want {
			t.Errorf("isTouchMove(%q) = %v, want %v", c.data, got, c.want)
		}
	}
}

func TestViewerQueueDropsDeltasUntilKeyframe(t *testing.T) {
	v := newViewer("s1", 2)
	ok := func(data []byte) {
		t.Helper()
		if !v.enqueueFrame(data) {
			t.Fatalf("enqueue %x closed the viewer", data)
		}
	}
	next := func() []byte {
		t.Helper()
		select {
		case m := <-v.out:
			return m.data
		default:
			t.Fatal("queue empty")
			return nil
		}
	}
	ok([]byte{3, 1})
	ok([]byte{3, 2})
	ok([]byte{3, 3}) // full: dropped, now skipping deltas
	if got := next(); got[1] != 1 {
		t.Fatalf("got %x", got)
	}
	ok([]byte{3, 4}) // room, but skipping until a keyframe
	ok([]byte{2, 5}) // keyframe fits
	ok([]byte{3, 6}) // full again: dropped
	if got := next(); got[1] != 2 {
		t.Fatalf("got %x", got)
	}
	if got := next(); got[0] != 2 || got[1] != 5 {
		t.Fatalf("got %x", got)
	}
	ok([]byte{3, 7}) // still skipping
	if len(v.out) != 0 {
		t.Fatalf("queue len %d", len(v.out))
	}
	ok([]byte{2, 8})
	ok([]byte{3, 9})
	if a, b := next(), next(); a[1] != 8 || b[1] != 9 {
		t.Fatalf("got %x %x", a, b)
	}

	// A frame that is not a delta and does not fit closes the viewer.
	ok([]byte{3, 10})
	ok([]byte{3, 11})
	if v.enqueueFrame([]byte{2, 12}) {
		t.Fatal("full queue accepted a keyframe")
	}
	if v.enqueueText([]byte(`{}`)) {
		t.Fatal("full queue accepted text")
	}
}

func TestBridgeDeliverDoesNotBlockOnSlowViewer(t *testing.T) {
	fc := &fakeCaller{}
	b, u := startBridge(t, fc, directLink)
	c := dialViewer(t, u) // never read
	_ = c
	id := openStreamID(t, fc, 1)
	payload := make([]byte, 64<<10)
	payload[0] = 3
	note := frameNote(t, id, payload)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 5000; i++ {
			b.Deliver(note)
		}
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Deliver blocked on a slow viewer")
	}
}

func TestBridgeCloseEndsViewers(t *testing.T) {
	fc := &fakeCaller{}
	b := NewBridge(fc, "n1", api.ScreenKindSimulator, "U1", directLink)
	u, err := b.Start()
	if err != nil {
		t.Fatal(err)
	}
	c := dialViewer(t, u)
	openStreamID(t, fc, 1)
	readMsg(t, c)
	// Read while closing: the bridge waits for the close handshake.
	closeErr := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for {
			if _, _, err := c.Read(ctx); err != nil {
				closeErr <- err
				return
			}
		}
	}()
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-closeErr; websocket.CloseStatus(err) != websocket.StatusGoingAway {
		t.Fatalf("close %v", err)
	}
	fc.waitFor(t, api.MethodScreenClose, 1)
	if _, err := http.Get(u); err == nil {
		t.Fatal("server still listening")
	}
}

// Close abandons a screen.open in flight, returns at once, and closes the
// stream. An open that then succeeds on the node started the stream after
// that screen.close, so the stream is closed again.
func TestBridgeCloseDuringSlowOpen(t *testing.T) {
	gate := make(chan struct{})
	fc := &fakeCaller{openGate: gate}
	b := NewBridge(fc, "n1", api.ScreenKindSimulator, "U1", directLink)
	u, err := b.Start()
	if err != nil {
		t.Fatal(err)
	}
	c := dialViewer(t, u)
	defer c.CloseNow()
	id := openStreamID(t, fc, 1)
	// Read while closing: the bridge waits for the close handshake.
	go func() {
		for {
			if _, _, err := c.Read(context.Background()); err != nil {
				return
			}
		}
	}()
	closed := make(chan error, 1)
	go func() { closed <- b.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close waited for the screen.open in flight")
	}
	if got := fc.find(api.MethodScreenClose); len(got) != 1 || got[0].(api.ScreenCloseParams).StreamID != id {
		t.Fatalf("screen.close %v, want one for %s", got, id)
	}
	close(gate)
	deadline := time.Now().Add(2 * time.Second)
	for len(fc.find(api.MethodScreenClose)) < 2 {
		if time.Now().After(deadline) {
			t.Fatal("no screen.close after the abandoned open succeeded")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := fc.find(api.MethodScreenClose); len(got) != 2 || got[1].(api.ScreenCloseParams).StreamID != id {
		t.Fatalf("screen.close %v, want a second one for %s", got, id)
	}
}

// After an abnormal finish the writer sends no queued frame, even though both
// the queue and done are ready and select picks between them at random.
func TestViewerWriterSkipsFramesAfterAbnormalFinish(t *testing.T) {
	for i := 0; i < 20; i++ {
		v := newViewer("s1", 8)
		for j := 0; j < 4; j++ {
			v.enqueueFrame([]byte{2, byte(j)})
		}
		v.enqueueText([]byte(`{"type":"config","screen":{"width":1,"height":1}}`))
		v.finish(websocket.StatusTryAgainLater, "Viewer too slow")

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			v.writeLoop(conn)
		}))
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatal(err)
		}
		var texts int
		for {
			typ, _, err := c.Read(ctx)
			if err != nil {
				if websocket.CloseStatus(err) != websocket.StatusTryAgainLater {
					t.Fatalf("close %v", err)
				}
				break
			}
			if typ == websocket.MessageBinary {
				t.Fatalf("round %d: got a frame after an abnormal finish", i)
			}
			texts++
		}
		cancel()
		c.CloseNow()
		srv.Close()
		if texts != 1 {
			t.Fatalf("round %d: got %d text messages", i, texts)
		}
	}
}
