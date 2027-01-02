// Package simtest provides a fake of serve-sim's loopback HTTP/WS server.
package simtest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

const screenConfig = `{"width":1206,"height":2622,"orientation":"portrait"}`

// DevicesJSON is `xcrun simctl list devices -j` output with U1 booted and U2
// shut down, both iOS 26.5.
const DevicesJSON = `{"devices":{
 "com.apple.CoreSimulator.SimRuntime.iOS-26-5":[
  {"udid":"U1","name":"iPhone 17","state":"Booted","isAvailable":true},
  {"udid":"U2","name":"iPhone 17 Pro","state":"Shutdown","isAvailable":true}]
}}`

// PNG is what Runner returns for a screenshot.
var PNG = []byte("\x89PNG\r\n\x1a\nsimtest")

// inputFlag is the guest notify key that is 1 while Xcode's Device Hub has
// disconnected the legacy input.
const inputFlag = "com.apple.coredevice.dtuhidd.active"

// ShadowedMessage is serve-sim's refusal for input to a device whose legacy
// input Device Hub has disconnected.
func ShadowedMessage(udid string) string {
	return "Device Hub has disconnected legacy input. Run serve-sim repair-input -d " + udid + " before using touch or keyboard. Repair restarts SpringBoard and closes running apps."
}

// Runner returns a sim.Runner that answers `xcrun simctl list devices -j`
// with devicesJSON, succeeds for `xcrun simctl bootstatus <udid> -b` and lists
// that device as booted from then on, returns PNG for
// `xcrun simctl io <udid> screenshot --type=png -`, and reads the Device Hub
// input flag as 0. Any other command fails.
func Runner(devicesJSON string) func(ctx context.Context, name string, args ...string) ([]byte, error) {
	return ShadowedRunner(devicesJSON)
}

// ShadowedRunner is Runner, but the Device Hub input flag of each of shadowed
// reads as 1.
func ShadowedRunner(devicesJSON string, shadowed ...string) func(ctx context.Context, name string, args ...string) ([]byte, error) {
	var mu sync.Mutex
	return func(_ context.Context, name string, args ...string) ([]byte, error) {
		call := strings.Join(append([]string{name}, args...), " ")
		switch {
		case call == "xcrun simctl list devices -j":
			mu.Lock()
			defer mu.Unlock()
			return []byte(devicesJSON), nil
		case len(args) == 4 && args[1] == "bootstatus" && args[3] == "-b":
			mu.Lock()
			defer mu.Unlock()
			devicesJSON = bootedIn(devicesJSON, args[2])
			return nil, nil
		case strings.HasPrefix(call, "xcrun simctl io ") && strings.HasSuffix(call, " screenshot --type=png -"):
			return bytes.Clone(PNG), nil
		case len(args) == 6 && strings.Join(args[:2], " ") == "simctl spawn" && strings.Join(args[3:], " ") == "notifyutil -g "+inputFlag:
			v := "0"
			for _, u := range shadowed {
				if u == args[2] {
					v = "1"
				}
			}
			return []byte(inputFlag + " " + v + "\n"), nil
		}
		return nil, errors.New("simtest: unexpected command " + call)
	}
}

// bootedIn returns devicesJSON with the state of udid set to Booted.
func bootedIn(devicesJSON, udid string) string {
	re := regexp.MustCompile(`("udid":"` + regexp.QuoteMeta(udid) + `"[^}]*"state":")[^"]*"`)
	return re.ReplaceAllString(devicesJSON, `${1}Booted"`)
}

// Fake serves the three serve-sim helper routes for one device. Every other
// path returns 404.
type Fake struct {
	// URL is the server origin.
	URL string
	// Interval is the delay between delta frames. Set it before opening a stream.
	Interval time.Duration
	// BadFrames makes each stream.avcc request send one seed frame and then a
	// zero-length frame header. Set it before opening a stream.
	BadFrames bool

	// shadowed makes input acks refuse touch and keyboard as serve-sim does
	// while Device Hub has disconnected the legacy input.
	shadowed atomic.Bool

	srv       *httptest.Server
	done      chan struct{}
	closeOnce sync.Once

	mu      sync.Mutex
	inputs  [][]byte
	streams int
	active  int
	sockets map[*websocket.Conn]context.CancelFunc
}

// NewFake starts a fake for udid. It is closed automatically at test cleanup.
func NewFake(t *testing.T, udid string) *Fake {
	f := newFake()
	f.srv = httptest.NewServer(f.handler(udid))
	f.URL = f.srv.URL
	t.Cleanup(f.Close)
	return f
}

// Handler returns the fake's routes for udid without starting a server. Its
// streams and sockets end when the client disconnects.
func Handler(udid string) http.Handler {
	return newFake().handler(udid)
}

// Port returns the TCP port the fake listens on.
func (f *Fake) Port() int {
	return f.srv.Listener.Addr().(*net.TCPAddr).Port
}

func newFake() *Fake {
	return &Fake{Interval: 10 * time.Millisecond, done: make(chan struct{})}
}

func (f *Fake) handler(udid string) http.Handler {
	base := "/helper/" + udid
	mux := http.NewServeMux()
	mux.HandleFunc(base+"/config", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(screenConfig))
	})
	mux.HandleFunc(base+"/stream.avcc", f.serveStream)
	mux.HandleFunc(base+"/ws", func(w http.ResponseWriter, r *http.Request) { f.serveWS(w, r, udid) })
	return mux
}

func frame(body ...byte) []byte {
	n := len(body)
	return append([]byte{byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)}, body...)
}

func (f *Fake) serveStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	f.mu.Lock()
	f.streams++
	f.active++
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.active--
		f.mu.Unlock()
	}()
	w.Header().Set("Content-Type", "application/octet-stream")
	fl, _ := w.(http.Flusher)
	send := func(b []byte) bool {
		if _, err := w.Write(b); err != nil {
			return false
		}
		if fl != nil {
			fl.Flush()
		}
		return true
	}
	if f.BadFrames {
		if send(frame(4, 0xff, 0xd8)) {
			send([]byte{0, 0, 0, 0})
		}
		return
	}
	for _, b := range [][]byte{frame(4, 0xff, 0xd8), frame(1, 0x01, 0x64, 0x00, 0x1f), frame(2, 0xAA)} {
		if !send(b) {
			return
		}
	}
	tick := time.NewTicker(f.Interval)
	defer tick.Stop()
	for n := byte(0); ; n++ {
		select {
		case <-r.Context().Done():
			return
		case <-f.done:
			return
		case <-tick.C:
			if !send(frame(3, n)) {
				return
			}
		}
	}
}

func (f *Fake) serveWS(w http.ResponseWriter, r *http.Request, udid string) {
	if r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.mu.Lock()
	if f.sockets == nil {
		f.sockets = map[*websocket.Conn]context.CancelFunc{}
	}
	f.sockets[c] = cancel
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		delete(f.sockets, c)
		f.mu.Unlock()
	}()
	go func() {
		select {
		case <-f.done:
			cancel()
		case <-ctx.Done():
		}
	}()
	if err := c.Write(ctx, websocket.MessageBinary, append([]byte{0x82}, screenConfig...)); err != nil {
		return
	}
	for {
		_, msg, err := c.Read(ctx)
		if err != nil {
			return
		}
		f.mu.Lock()
		f.inputs = append(f.inputs, msg)
		f.mu.Unlock()
		if reply := f.ackReply(udid, msg); reply != nil {
			if err := c.Write(ctx, websocket.MessageBinary, reply); err != nil {
				return
			}
		}
	}
}

// SetShadowed sets whether Device Hub has disconnected the device's legacy
// input. While it has, acks refuse every input but the Home button.
func (f *Fake) SetShadowed(on bool) { f.shadowed.Store(on) }

// ackReply is serve-sim's 0x84 reply to an input frame whose JSON carries a
// numeric ack id, or nil for a frame that asks for none.
func (f *Fake) ackReply(udid string, msg []byte) []byte {
	if len(msg) < 2 {
		return nil
	}
	switch msg[0] {
	case 0x03, 0x04, 0x05, 0x06, 0x0a, 0x0b:
	default:
		return nil
	}
	// page and usage are raw, so any value decodes; a null is nil, as in
	// serve-sim's `!= null` test.
	var m struct {
		Ack    *float64         `json:"ack"`
		Button string           `json:"button"`
		Page   *json.RawMessage `json:"page"`
		Usage  *json.RawMessage `json:"usage"`
	}
	if json.Unmarshal(msg[1:], &m) != nil || m.Ack == nil {
		return nil
	}
	body := map[string]any{"ack": *m.Ack, "ok": true}
	home := msg[0] == 0x04 && m.Button == "home" && !(m.Page != nil && m.Usage != nil)
	if f.shadowed.Load() && !home {
		body["ok"] = false
		body["error"] = ShadowedMessage(udid)
	}
	b, _ := json.Marshal(body)
	return append([]byte{0x84}, b...)
}

// Inputs returns every socket message received so far.
func (f *Fake) Inputs() [][]byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]byte(nil), f.inputs...)
}

// Streams returns the number of stream.avcc requests so far.
func (f *Fake) Streams() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.streams
}

// ActiveStreams returns the number of stream.avcc requests still being served.
func (f *Fake) ActiveStreams() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.active
}

// DropInputSockets closes every open input socket and leaves the video
// streams running.
func (f *Fake) DropInputSockets() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, cancel := range f.sockets {
		cancel()
	}
}

// Close stops the server, simulating a crash. It is safe to call twice.
func (f *Fake) Close() {
	f.closeOnce.Do(func() {
		close(f.done)
		f.srv.CloseClientConnections()
		f.srv.Close()
	})
}
