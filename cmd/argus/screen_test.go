package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/client"
	"github.com/MunifTanjim/argus/internal/screenview"
)

// fakeScreenClient answers screen.list and nodes.list; vias, when set, makes it a
// gateway client that reports links.
type fakeScreenClient struct {
	devices []api.ScreenTarget
	listErr error
	block   chan struct{} // when set, screen.list waits on it
	// startBlock, when set, makes screen.start wait on it.
	startBlock chan struct{}
	nodes      []api.NodeDescriptor
	vias       map[string]string
	paths      chan client.NodePath
	events     chan api.Notification

	shotErr error
	order   []string // the screen methods called, in order
	// openBlocked makes screen.open report the device's input blocked, for
	// openReason.
	openBlocked bool
	openReason  string
	// identity is the node id node.identify returns.
	identity string
	// noNodesList fails nodes.list, as a local socket does.
	noNodesList bool
	// refuseScreen refuses every screen call, as a gateway client does for a
	// node off a direct link.
	refuseScreen bool

	mu      sync.Mutex
	listed  []api.ScreenListParams
	started []api.ScreenTargetParams
	shot    []api.ScreenTargetParams
	closed  atomic.Bool
	once    sync.Once
}

// CallInline is Call, with inline run on its result.
func (f *fakeScreenClient) CallInline(method string, params, out any, inline func(error)) error {
	err := f.Call(method, params, out)
	inline(err)
	return err
}

func (f *fakeScreenClient) Call(method string, params, out any) error {
	if api.IsScreenMethod(method) {
		f.mu.Lock()
		f.order = append(f.order, method)
		f.mu.Unlock()
		if f.refuseScreen {
			return api.ErrScreenNeedsDirect
		}
	}
	switch method {
	case api.MethodNodeIdentify:
		raw, _ := json.Marshal(api.IdentifyResult{ID: f.identity})
		return json.Unmarshal(raw, out)
	case api.MethodScreenStart:
		p := params.(api.ScreenTargetParams)
		f.mu.Lock()
		f.started = append(f.started, p)
		f.mu.Unlock()
		if f.startBlock != nil {
			<-f.startBlock
		}
		if out == nil {
			return nil
		}
		raw, _ := json.Marshal(api.ScreenTarget{Kind: p.Kind, ID: p.ID, State: api.ScreenStateOn})
		return json.Unmarshal(raw, out)
	case api.MethodScreenScreenshot:
		f.mu.Lock()
		f.shot = append(f.shot, params.(api.ScreenTargetParams))
		f.mu.Unlock()
		if f.shotErr != nil {
			return f.shotErr
		}
		raw, _ := json.Marshal(api.ScreenScreenshotResult{PNG: []byte("PNGDATA")})
		return json.Unmarshal(raw, out)
	case api.MethodScreenList:
		f.mu.Lock()
		f.listed = append(f.listed, params.(api.ScreenListParams))
		f.mu.Unlock()
		if f.block != nil {
			<-f.block
		}
		if f.listErr != nil {
			return f.listErr
		}
		raw, _ := json.Marshal(api.ScreenListResult{Targets: f.devices})
		return json.Unmarshal(raw, out)
	case api.MethodNodesList:
		if f.noNodesList {
			return &api.RPCError{Code: api.CodeMethodNotFound, Message: "method not found"}
		}
		raw, _ := json.Marshal(api.NodesListResult{Nodes: f.nodes})
		return json.Unmarshal(raw, out)
	case api.MethodScreenOpen:
		raw, _ := json.Marshal(api.ScreenOpenResult{Screen: api.ScreenGeometry{Width: 1, Height: 2}, InputBlocked: f.openBlocked, InputBlockedReason: f.openReason})
		return json.Unmarshal(raw, out)
	}
	return errors.New("unexpected " + method)
}

func (f *fakeScreenClient) Events() <-chan api.Notification {
	f.once.Do(func() {
		if f.events == nil {
			f.events = make(chan api.Notification)
		}
	})
	return f.events
}

func (f *fakeScreenClient) Close() error { f.closed.Store(true); return nil }

// fakeScreenGateway adds the link accessors of a gateway client.
type fakeScreenGateway struct{ *fakeScreenClient }

func (g fakeScreenGateway) NodeVias() map[string]string   { return g.vias }
func (g fakeScreenGateway) Paths() <-chan client.NodePath { return g.paths }

type fakeBridge struct {
	mu        sync.Mutex
	kind      string
	device    string
	node      string
	link      screenview.Link
	delivered []api.Notification
	linkCalls int
	closed    chan struct{}
	startErr  error
	// opens is how many times Start opens a stream through the caller, as
	// browser tabs would.
	opens  int
	caller screenview.InlineCaller
}

func (b *fakeBridge) Start() (string, error) {
	for range b.opens {
		var res api.ScreenOpenResult
		_ = b.caller.CallInline(api.MethodScreenOpen, api.ScreenOpenParams{NodeID: b.node, StreamID: "s1", Kind: b.kind, ID: b.device}, &res, func(error) {})
	}
	return "http://127.0.0.1:1/?t=x", b.startErr
}
func (b *fakeBridge) Deliver(n api.Notification) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.delivered = append(b.delivered, n)
	return true
}
func (b *fakeBridge) LinkChanged() { b.mu.Lock(); b.linkCalls++; b.mu.Unlock() }
func (b *fakeBridge) Close() error { close(b.closed); return nil }

func (b *fakeBridge) linkFn() screenview.Link {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.link
}

func (b *fakeBridge) state() (int, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.delivered), b.linkCalls
}

// stubScreen installs c and a fake bridge, records openURLFn calls, and
// makes the commands see no terminal.
func stubScreen(t *testing.T, c screenClient) (*fakeBridge, *[]string) {
	t.Helper()
	origDial, origLocal, origBridge, origOpen, origTerm := screenDialFn, screenLocalDialFn, screenBridgeFn, openURLFn, screenTerminalFn
	t.Cleanup(func() {
		screenDialFn, screenLocalDialFn, screenBridgeFn, openURLFn, screenTerminalFn = origDial, origLocal, origBridge, origOpen, origTerm
	})
	// A test never reads the real terminal.
	screenTerminalFn = func() bool { return false }
	screenDialFn = func(*cobra.Command) (screenClient, error) { return c, nil }
	screenLocalDialFn = func(*cobra.Command) (screenClient, error) { return nil, errors.New("no local node") }
	fb := &fakeBridge{closed: make(chan struct{})}
	screenBridgeFn = func(c screenview.InlineCaller, node, kind, id string, link screenview.Link) screenBridge {
		fb.mu.Lock()
		fb.node, fb.kind, fb.device, fb.link, fb.caller = node, kind, id, link, c
		fb.mu.Unlock()
		return fb
	}
	var opened []string
	openURLFn = func(u string) error { opened = append(opened, u); return nil }
	return fb, &opened
}

func runScreen(t *testing.T, ctx context.Context, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	root := newRootCmd("test")
	root.SetOut(new(bytes.Buffer))
	root.SetErr(new(bytes.Buffer))
	root.SetArgs(append([]string{"screen"}, args...))
	stdout, stderr = captureOutput(t, func() { err = root.ExecuteContext(ctx) })
	return stdout, stderr, err
}

func TestScreenListOutput(t *testing.T) {
	stubScreen(t, &fakeScreenClient{devices: []api.ScreenTarget{
		{Kind: "simulator", ID: "U1", Platform: "ios", Connector: "serve-sim", Name: "iPhone 17", Runtime: "iOS 26.5", State: "on", Streaming: true},
		{Kind: "simulator", ID: "U2", Platform: "ios", Connector: "serve-sim", Name: "iPad", Runtime: "iOS 26.5", State: "off"},
	}})
	out, _, err := runScreen(t, context.Background(), "list")
	if err != nil {
		t.Fatal(err)
	}
	want := "simulator  U1  iPhone 17  ios  iOS 26.5  on  streaming\nsimulator  U2  iPad  ios  iOS 26.5  off\n"
	if out != want {
		t.Fatalf("%q, want %q", out, want)
	}
}

func TestScreenListInputBlocked(t *testing.T) {
	stubScreen(t, &fakeScreenClient{devices: []api.ScreenTarget{
		{Kind: "simulator", ID: "U1", Platform: "ios", Name: "iPhone 17", Runtime: "iOS 26.5", State: "on", Streaming: true, InputBlocked: true, InputBlockedReason: "r"},
		{Kind: "simulator", ID: "U3", Platform: "ios", Name: "iPhone 16", Runtime: "iOS 26.5", State: "on", InputBlocked: true},
	}})
	out, _, err := runScreen(t, context.Background(), "list")
	if err != nil {
		t.Fatal(err)
	}
	want := "simulator  U1  iPhone 17  ios  iOS 26.5  on  streaming  input-blocked\nsimulator  U3  iPhone 16  ios  iOS 26.5  on  input-blocked\n"
	if out != want {
		t.Fatalf("%q, want %q", out, want)
	}
}

func TestScreenViewWarnsWhenInputBlocked(t *testing.T) {
	const reason = "Do the thing."
	const warning = "argus: touch and keyboard input is blocked on U1: " + reason + "\n"
	for _, c := range []struct {
		name        string
		listBlocked bool
		openBlocked bool
		reason      string
		opens       int
		want        int
		warning     string
	}{
		// The list warns before any viewer connects.
		{name: "list only", listBlocked: true, reason: reason, want: 1, warning: warning},
		{name: "list and open result", listBlocked: true, openBlocked: true, reason: reason, opens: 2, want: 1, warning: warning},
		{name: "open result", openBlocked: true, reason: reason, opens: 2, want: 1, warning: warning},
		{name: "no reason", openBlocked: true, opens: 1, want: 1, warning: "argus: touch and keyboard input is blocked on U1\n"},
		{name: "neither", opens: 1, want: 0, warning: warning},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &fakeScreenClient{
				devices:     []api.ScreenTarget{{Kind: "simulator", ID: "U1", State: "on", InputBlocked: c.listBlocked, InputBlockedReason: c.reason}},
				openBlocked: c.openBlocked,
				openReason:  c.reason,
			}
			fb, _ := stubScreen(t, f)
			fb.opens = c.opens
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			_, stderr, err := runScreen(t, ctx, "view")
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Count(stderr, c.warning); got != c.want || (c.want == 0 && stderr != "") {
				t.Fatalf("stderr %q, want the warning %d times", stderr, c.want)
			}
			if len(f.listed) != 1 || !f.listed[0].ProbeInput {
				t.Fatalf("screen.list %+v, want probe_input", f.listed)
			}
		})
	}
}

// screen list and open ask the node for the input state; screenshot does not.
func TestScreenListProbesInput(t *testing.T) {
	t.Chdir(t.TempDir())
	for sub, want := range map[string]bool{"list": true, "screenshot": false} {
		f := &fakeScreenClient{devices: []api.ScreenTarget{{Kind: "simulator", ID: "U1", State: "on"}}}
		stubScreen(t, f)
		if _, _, err := runScreen(t, context.Background(), sub); err != nil {
			t.Fatal(err)
		}
		if len(f.listed) != 1 || f.listed[0].ProbeInput != want {
			t.Errorf("%s: screen.list %+v, want probe_input %v", sub, f.listed, want)
		}
	}
}

func TestScreenListJSON(t *testing.T) {
	stubScreen(t, &fakeScreenClient{
		devices: []api.ScreenTarget{{Kind: "simulator", ID: "U1", Platform: "ios", Connector: "serve-sim", Name: "iPhone 17", Runtime: "iOS 26.5", State: "on"}},
		nodes:   []api.NodeDescriptor{{ID: "n1", Label: "studio", Online: true}},
	})
	out, _, err := runScreen(t, context.Background(), "list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var res screenListJSON
	if err := json.Unmarshal([]byte(out), &res); err != nil || len(res.Targets) != 1 || res.Targets[0].ID != "U1" || res.Targets[0].Kind != "simulator" {
		t.Fatalf("%q: %v %+v", out, err, res)
	}
	if res.Node != (screenNodeJSON{ID: "n1", Label: "studio"}) {
		t.Fatalf("node %+v, want the only node", res.Node)
	}
	if !strings.Contains(out, `"platform": "ios"`) || !strings.Contains(out, `"connector": "serve-sim"`) {
		t.Fatalf("--json lacks platform or connector: %s", out)
	}
}

// --json names the node given by --node, with its label.
func TestScreenListJSONNamedNode(t *testing.T) {
	stubScreen(t, &fakeScreenClient{nodes: []api.NodeDescriptor{{ID: "n1", Online: true}, {ID: "n2", Label: "studio", Online: true}}})
	out, _, err := runScreen(t, context.Background(), "list", "--node", "studio", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var res screenListJSON
	if err := json.Unmarshal([]byte(out), &res); err != nil || res.Node != (screenNodeJSON{ID: "n2", Label: "studio"}) {
		t.Fatalf("%q: %v %+v", out, err, res)
	}
	if !strings.Contains(out, `"targets": []`) {
		t.Fatalf("no screens must print an empty targets list: %s", out)
	}
}

// On a local socket, which lists no nodes, --json names the node by its
// identity.
func TestScreenListJSONLocalSocket(t *testing.T) {
	stubScreen(t, &fakeScreenClient{noNodesList: true, identity: "n9"})
	out, _, err := runScreen(t, context.Background(), "list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var res screenListJSON
	if err := json.Unmarshal([]byte(out), &res); err != nil || res.Node.ID != "n9" {
		t.Fatalf("%q: %v %+v", out, err, res)
	}
}

func TestScreenListPassesNode(t *testing.T) {
	f := &fakeScreenClient{nodes: []api.NodeDescriptor{{ID: "n1", Online: true}, {ID: "n2", Online: true}}}
	stubScreen(t, f)
	if _, _, err := runScreen(t, context.Background(), "list", "--node", "n2"); err != nil {
		t.Fatal(err)
	}
	if len(f.listed) != 1 || f.listed[0].NodeID != "n2" {
		t.Fatalf("listed %+v", f.listed)
	}
}

func TestScreenDirectHint(t *testing.T) {
	stubScreen(t, &fakeScreenClient{listErr: api.ErrScreenNeedsDirect, nodes: []api.NodeDescriptor{{ID: "n1", Online: true}, {ID: "n2", Online: true}}})
	for _, sub := range []string{"list", "view"} {
		_, stderr, err := runScreen(t, context.Background(), sub, "--node", "n1")
		if err == nil {
			t.Fatalf("%s: want failure", sub)
		}
		want := `argus: screen sharing needs a direct link to n1 (Tailscale or SSH); see "Direct connections" in the multi-machine guide`
		if !strings.Contains(stderr, want) {
			t.Fatalf("%s: stderr %q", sub, stderr)
		}
	}
}

// A node that serves no screens, or not the kind, is named by its label.
func TestScreenUnsupportedNamesTheNode(t *testing.T) {
	nodes := []api.NodeDescriptor{{ID: "n1", Online: true}, {ID: "n2", Label: "gamma", Online: true}}
	for kind, want := range map[string]string{"": "argus: no screens on gamma\n", api.ScreenKindSimulator: "argus: no simulator screens on gamma\n"} {
		stubScreen(t, &fakeScreenClient{listErr: api.ErrScreenUnsupported(kind), nodes: nodes})
		_, stderr, err := runScreen(t, context.Background(), "list", "--node", "gamma")
		if err == nil || stderr != want {
			t.Fatalf("kind %q: err %v, stderr %q, want %q", kind, err, stderr, want)
		}
	}
}

// Without --node, the hint names the node when the client knows only one.
func TestScreenDirectHintNamesTheOnlyNode(t *testing.T) {
	hint := func(name string) string {
		return `argus: screen sharing needs a direct link to ` + name + ` (Tailscale or SSH); see "Direct connections" in the multi-machine guide`
	}
	for _, c := range []struct {
		name  string
		nodes []api.NodeDescriptor
		want  string
	}{
		{name: "label", nodes: []api.NodeDescriptor{{ID: "n1", Label: "studio", Online: true}}, want: "studio"},
		{name: "id", nodes: []api.NodeDescriptor{{ID: "n1", Online: true}}, want: "n1"},
		{name: "unknown", want: "the node"},
	} {
		t.Run(c.name, func(t *testing.T) {
			stubScreen(t, &fakeScreenClient{listErr: api.ErrScreenNeedsDirect, nodes: c.nodes})
			for _, sub := range []string{"list", "view", "screenshot"} {
				_, stderr, err := runScreen(t, context.Background(), sub)
				if err == nil || !strings.Contains(stderr, hint(c.want)) {
					t.Fatalf("%s: err %v, stderr %q, want %q", sub, err, stderr, hint(c.want))
				}
			}
		})
	}
}

// stubTerminal makes the screen commands see a terminal, when on, that reads
// input.
func stubTerminal(t *testing.T, on bool, input string) {
	t.Helper()
	origTerm, origIn := screenTerminalFn, screenStdin
	t.Cleanup(func() { screenTerminalFn, screenStdin = origTerm, origIn })
	screenTerminalFn = func() bool { return on }
	screenStdin = strings.NewReader(input)
}

// One ready device opens with no question; an off device does not count.
func TestScreenViewPicksTheOneBooted(t *testing.T) {
	f := &fakeScreenClient{devices: []api.ScreenTarget{
		{Kind: "simulator", ID: "U2", State: "off"}, {Kind: "simulator", ID: "U1", State: "on"},
	}}
	fb, opened := stubScreen(t, f)
	stubTerminal(t, true, "")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out, _, err := runScreen(t, ctx, "view")
	if err != nil {
		t.Fatal(err)
	}
	if fb.device != "U1" {
		t.Fatalf("device %q", fb.device)
	}
	if len(*opened) != 1 || (*opened)[0] != "http://127.0.0.1:1/?t=x" {
		t.Fatalf("opened %v", *opened)
	}
	if !strings.Contains(out, "Screen viewer: http://127.0.0.1:1/?t=x\n") || strings.Contains(out, "1)") {
		t.Fatalf("stdout %q", out)
	}
	select {
	case <-fb.closed:
	default:
		t.Fatal("bridge not closed")
	}
	if !f.closed.Load() {
		t.Fatal("client not closed")
	}
}

var severalBooted = []api.ScreenTarget{
	{Kind: "simulator", ID: "U0", Name: "iPad", State: "off"},
	{Kind: "simulator", ID: "U1", Name: "iPhone 17", Runtime: "iOS 26.5", State: "on"},
	{Kind: "simulator", ID: "U3", Name: "iPhone 17 Pro", Runtime: "iOS 26.5", State: "on"},
}

// On a terminal, several ready devices are listed by number, and the chosen
// one opens. A word, an empty line and a number out of range are asked again,
// and a last answer without a newline counts.
func TestScreenViewAsksAmongBooted(t *testing.T) {
	fb, _ := stubScreen(t, &fakeScreenClient{devices: severalBooted})
	stubTerminal(t, true, "abc\n\n7\n2")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out, _, err := runScreen(t, ctx, "view")
	if err != nil {
		t.Fatal(err)
	}
	if fb.device != "U3" {
		t.Fatalf("device %q, want the second booted", fb.device)
	}
	for _, want := range []string{"1) iPhone 17  U1  iOS 26.5\n", "2) iPhone 17 Pro  U3  iOS 26.5\n", "Choose a simulator [1-2]: "} {
		if !strings.Contains(out, want) {
			t.Fatalf("stdout %q, want %q", out, want)
		}
	}
	if strings.Contains(out, "iPad") || strings.Count(out, "Choose a simulator") != 4 {
		t.Fatalf("stdout %q: only ready devices, asked again after a bad answer", out)
	}
}

// Without an answer, nothing opens.
func TestScreenViewAskEndsWithoutAnswer(t *testing.T) {
	fb, opened := stubScreen(t, &fakeScreenClient{devices: severalBooted})
	stubTerminal(t, true, "")
	_, stderr, err := runScreen(t, context.Background(), "view")
	if err == nil || !strings.Contains(stderr, "no simulator chosen") {
		t.Fatalf("err %v, stderr %q", err, stderr)
	}
	if fb.link != nil || len(*opened) != 0 {
		t.Fatal("bridge must not be created")
	}
}

// Without a terminal, several ready devices fail with their ids.
func TestScreenSeveralBootedNeedID(t *testing.T) {
	for _, sub := range []string{"view", "screenshot"} {
		t.Chdir(t.TempDir())
		f := &fakeScreenClient{devices: severalBooted}
		fb, opened := stubScreen(t, f)
		stubTerminal(t, false, "2\n")
		_, stderr, err := runScreen(t, context.Background(), sub)
		want := "several simulators are on; pass an ID: U1 (iPhone 17), U3 (iPhone 17 Pro)"
		if err == nil || !strings.Contains(stderr, want) {
			t.Fatalf("%s: err %v, stderr %q, want %q", sub, err, stderr, want)
		}
		if fb.link != nil || len(*opened) != 0 || len(f.shot) != 0 {
			t.Fatalf("%s: opened or shot", sub)
		}
	}
}

func TestScreenViewExplicitID(t *testing.T) {
	f := &fakeScreenClient{devices: []api.ScreenTarget{{Kind: "simulator", ID: "U1", State: "on"}, {Kind: "simulator", ID: "U3", State: "on"}}}
	fb, _ := stubScreen(t, f)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out, _, err := runScreen(t, ctx, "view", "U3")
	if err != nil {
		t.Fatal(err)
	}
	if fb.device != "U3" {
		t.Fatalf("device %q", fb.device)
	}
	if len(f.started) != 0 || strings.Contains(out, "Booting") {
		t.Fatalf("a booted device was started: %+v, stdout %q", f.started, out)
	}
}

// A shut-down device named on the command line is booted with screen.start
// before the viewer opens.
func TestScreenViewBootsShutdownDevice(t *testing.T) {
	f := &fakeScreenClient{devices: []api.ScreenTarget{{Kind: "simulator", ID: "U1", State: "on"}, {Kind: "simulator", ID: "U9", Name: "iPad", State: "off"}}}
	fb, _ := stubScreen(t, f)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out, _, err := runScreen(t, ctx, "view", "U9")
	if err != nil {
		t.Fatal(err)
	}
	if len(f.started) != 1 || f.started[0].ID != "U9" || f.started[0].Kind != "simulator" {
		t.Fatalf("started %+v", f.started)
	}
	if fb.device != "U9" {
		t.Fatalf("device %q", fb.device)
	}
	if !strings.HasPrefix(out, "Booting iPad...\n") || !strings.Contains(out, "Screen viewer:") {
		t.Fatalf("stdout %q", out)
	}
	if got := strings.Join(f.order, ","); got != "screen.list,screen.start" {
		t.Fatalf("calls %s", got)
	}
}

func TestScreenViewBootFailure(t *testing.T) {
	f := &fakeScreenClient{devices: []api.ScreenTarget{{Kind: "simulator", ID: "U9", Name: "iPad", State: "off"}}}
	fb, _ := stubScreen(t, f)
	orig := screenBoundsFn
	screenBoundsFn = func() map[string]time.Duration {
		return map[string]time.Duration{api.MethodScreenStart: 20 * time.Millisecond}
	}
	t.Cleanup(func() { screenBoundsFn = orig })
	block := make(chan struct{})
	defer close(block)
	f.startBlock = block
	_, stderr, err := runScreen(t, context.Background(), "view", "U9")
	if err == nil || !strings.Contains(stderr, "screen.start: no reply within") {
		t.Fatalf("err %v stderr %q", err, stderr)
	}
	if fb.link != nil {
		t.Fatal("bridge must not be created")
	}
}

func TestScreenViewUnknownID(t *testing.T) {
	fb, opened := stubScreen(t, &fakeScreenClient{devices: []api.ScreenTarget{{Kind: "simulator", ID: "U1", State: "on"}}})
	_, stderr, err := runScreen(t, context.Background(), "view", "U9")
	if err == nil || !strings.Contains(stderr, `argus: unknown simulator U9; see "argus screen list"`) {
		t.Fatalf("err %v stderr %q", err, stderr)
	}
	if fb.link != nil || len(*opened) != 0 {
		t.Fatal("bridge must not be created")
	}
}

func TestScreenViewConnectionClosed(t *testing.T) {
	f := &fakeScreenClient{devices: []api.ScreenTarget{{Kind: "simulator", ID: "U1", State: "on"}}, events: make(chan api.Notification)}
	fb, _ := stubScreen(t, f)
	close(f.events)
	_, stderr, err := runScreen(t, context.Background(), "view")
	if err == nil || !strings.Contains(stderr, "argus: connection to the node closed") {
		t.Fatalf("err %v stderr %q", err, stderr)
	}
	<-fb.closed
}

func TestScreenViewRechecksLink(t *testing.T) {
	orig := screenLinkRecheck
	screenLinkRecheck = 5 * time.Millisecond
	t.Cleanup(func() { screenLinkRecheck = orig })
	fb, _ := stubScreen(t, &fakeScreenClient{devices: []api.ScreenTarget{{Kind: "simulator", ID: "U1", State: "on"}}})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, _, err := runScreen(t, ctx, "view"); done <- err }()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, l := fb.state(); l >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no periodic LinkChanged")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestScreenViewNoBootedDevice(t *testing.T) {
	fb, opened := stubScreen(t, &fakeScreenClient{devices: []api.ScreenTarget{{Kind: "simulator", ID: "U1", State: "off"}}})
	_, stderr, err := runScreen(t, context.Background(), "view")
	if err == nil {
		t.Fatal("want failure")
	}
	if !strings.Contains(stderr, "argus screen list") || !strings.Contains(stderr, "no booted") {
		t.Fatalf("stderr %q", stderr)
	}
	if fb.link != nil || len(*opened) != 0 {
		t.Fatal("bridge must not be created")
	}
}

func TestScreenViewForwardsEventsAndPaths(t *testing.T) {
	g := fakeScreenGateway{&fakeScreenClient{
		devices: []api.ScreenTarget{{Kind: "simulator", ID: "U1", State: "on"}},
		nodes:   []api.NodeDescriptor{{ID: "n1", Online: true}, {ID: "n2", Online: true}},
		vias:    map[string]string{"n1": api.ViaTCP},
		paths:   make(chan client.NodePath, 4),
		events:  make(chan api.Notification, 4),
	}}
	fb, _ := stubScreen(t, g)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, _, err := runScreen(t, ctx, "view", "--node", "n1")
		done <- err
	}()
	g.events <- api.Notification{Method: api.MethodScreenConfig}
	g.paths <- client.NodePath{NodeID: "n1", Via: api.ViaSSH}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if d, l := fb.state(); d == 1 && l == 1 {
			break
		}
		if time.Now().After(deadline) {
			d, l := fb.state()
			t.Fatalf("delivered=%d link=%d", d, l)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if direct, _ := fb.link(); !direct {
		t.Fatal("tcp link should be direct")
	}
	g.vias["n1"] = api.ViaGateway
	if direct, _ := fb.link(); direct {
		t.Fatal("gateway link is not direct")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// A screen.list past its bound fails list and open.
func TestScreenListBounded(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	stubScreen(t, &fakeScreenClient{block: block, devices: []api.ScreenTarget{{Kind: "simulator", ID: "U1", State: "on"}}})
	orig := screenBoundsFn
	screenBoundsFn = func() map[string]time.Duration {
		return map[string]time.Duration{api.MethodScreenList: 20 * time.Millisecond}
	}
	t.Cleanup(func() { screenBoundsFn = orig })
	for _, sub := range []string{"list", "view"} {
		_, stderr, err := runScreen(t, context.Background(), sub)
		if err == nil || !strings.Contains(stderr, "screen.list: no reply within") {
			t.Fatalf("%s: err %v, stderr %q", sub, err, stderr)
		}
	}
}

func TestScreenScreenshotWritesFile(t *testing.T) {
	t.Chdir(t.TempDir())
	f := &fakeScreenClient{devices: []api.ScreenTarget{{Kind: "simulator", ID: "U2", State: "off"}, {Kind: "simulator", ID: "U1", State: "on"}}}
	stubScreen(t, f)
	out, _, err := runScreen(t, context.Background(), "screenshot")
	if err != nil {
		t.Fatal(err)
	}
	if len(f.shot) != 1 || f.shot[0].ID != "U1" || f.shot[0].Kind != "simulator" {
		t.Fatalf("screenshot calls %+v", f.shot)
	}
	data, err := os.ReadFile("simulator-U1.png")
	if err != nil || string(data) != "PNGDATA" {
		t.Fatalf("file %q, %v", data, err)
	}
	if !strings.Contains(out, "simulator-U1.png") {
		t.Fatalf("stdout %q", out)
	}
}

func TestScreenScreenshotOutputAndNode(t *testing.T) {
	dir := t.TempDir()
	f := &fakeScreenClient{
		devices: []api.ScreenTarget{{Kind: "simulator", ID: "U1", State: "on"}, {Kind: "simulator", ID: "U3", State: "on"}},
		nodes:   []api.NodeDescriptor{{ID: "n1", Online: true}, {ID: "n2", Online: true}},
	}
	stubScreen(t, f)
	file := filepath.Join(dir, "shot.png")
	if _, _, err := runScreen(t, context.Background(), "screenshot", "U3", "--node", "n2", "-o", file); err != nil {
		t.Fatal(err)
	}
	if len(f.shot) != 1 || f.shot[0] != (api.ScreenTargetParams{NodeID: "n2", Kind: "simulator", ID: "U3"}) {
		t.Fatalf("screenshot calls %+v", f.shot)
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "PNGDATA" {
		t.Fatalf("file %q, %v", data, err)
	}
}

func TestScreenScreenshotErrors(t *testing.T) {
	t.Chdir(t.TempDir())
	stubScreen(t, &fakeScreenClient{devices: []api.ScreenTarget{{Kind: "simulator", ID: "U1", State: "on"}}})
	_, stderr, err := runScreen(t, context.Background(), "screenshot", "U9")
	if err == nil || !strings.Contains(stderr, `argus: unknown simulator U9; see "argus screen list"`) {
		t.Fatalf("unknown device: err %v stderr %q", err, stderr)
	}

	stubScreen(t, &fakeScreenClient{devices: []api.ScreenTarget{{Kind: "simulator", ID: "U1", State: "off"}}})
	_, stderr, err = runScreen(t, context.Background(), "screenshot")
	if err == nil || !strings.Contains(stderr, "no booted") {
		t.Fatalf("no booted device: err %v stderr %q", err, stderr)
	}

	stubScreen(t, &fakeScreenClient{
		devices: []api.ScreenTarget{{Kind: "simulator", ID: "U1", State: "on"}},
		shotErr: api.ErrScreenNeedsDirect,
		nodes:   []api.NodeDescriptor{{ID: "n1", Online: true}, {ID: "n2", Online: true}},
	})
	_, stderr, err = runScreen(t, context.Background(), "screenshot", "--node", "n1")
	want := `argus: screen sharing needs a direct link to n1 (Tailscale or SSH)`
	if err == nil || !strings.Contains(stderr, want) {
		t.Fatalf("relay: err %v stderr %q", err, stderr)
	}
	if _, err := os.Stat("simulator-U1.png"); err == nil {
		t.Fatal("file written after a failed screenshot")
	}
}

// A screen.screenshot past its bound fails.
func TestScreenScreenshotBounded(t *testing.T) {
	t.Chdir(t.TempDir())
	stubScreen(t, &fakeScreenClient{})
	orig := screenBoundsFn
	screenBoundsFn = func() map[string]time.Duration {
		return map[string]time.Duration{api.MethodScreenScreenshot: 20 * time.Millisecond}
	}
	t.Cleanup(func() { screenBoundsFn = orig })
	block := make(chan struct{})
	defer close(block)
	origDial := screenDialFn
	c := &slowShotClient{fakeScreenClient: &fakeScreenClient{devices: []api.ScreenTarget{{Kind: "simulator", ID: "U1", State: "on"}}}, block: block}
	screenDialFn = func(*cobra.Command) (screenClient, error) { return c, nil }
	t.Cleanup(func() { screenDialFn = origDial })
	_, stderr, err := runScreen(t, context.Background(), "screenshot")
	if err == nil || !strings.Contains(stderr, "screen.screenshot: no reply within") {
		t.Fatalf("err %v stderr %q", err, stderr)
	}
}

// slowShotClient holds screen.screenshot until block closes.
type slowShotClient struct {
	*fakeScreenClient
	block chan struct{}
}

func (c *slowShotClient) Call(method string, params, out any) error {
	if method == api.MethodScreenScreenshot {
		<-c.block
	}
	return c.fakeScreenClient.Call(method, params, out)
}

// --kind defaults to simulator and reaches screen.list on every subcommand.
func TestScreenKindFlag(t *testing.T) {
	for _, args := range [][]string{
		{"list"},
		{"list", "--kind", "simulator"},
		{"screenshot"},
		{"view"},
	} {
		f := &fakeScreenClient{}
		stubScreen(t, f)
		_, _, _ = runScreen(t, context.Background(), args...)
		if len(f.listed) != 1 || f.listed[0].Kind != api.ScreenKindSimulator {
			t.Errorf("%v: screen.list %+v, want kind simulator", args, f.listed)
		}
	}
}

// An empty or unknown --kind is refused before any call, with the valid kinds.
func TestScreenKindFlagRefused(t *testing.T) {
	for _, sub := range [][]string{{"list"}, {"screenshot"}, {"view"}} {
		for _, kind := range []string{"", "desktop"} {
			f := &fakeScreenClient{}
			stubScreen(t, f)
			dialed := false
			orig := screenDialFn
			screenDialFn = func(cmd *cobra.Command) (screenClient, error) { dialed = true; return orig(cmd) }
			_, stderr, err := runScreen(t, context.Background(), append(sub, "--kind", kind)...)
			screenDialFn = orig
			if err == nil || !strings.Contains(stderr, "valid kinds: simulator") {
				t.Errorf("%v --kind %q: err %v, stderr %q", sub, kind, err, stderr)
			}
			if dialed || len(f.order) != 0 {
				t.Errorf("%v --kind %q: dialed %v, calls %v", sub, kind, dialed, f.order)
			}
		}
	}
}

// upgradingGateway is a gateway client whose links turn direct over time and
// that reports why a node has no direct link.
type upgradingGateway struct {
	*fakeScreenClient
	linkMu   sync.Mutex
	links    map[string]string
	failures map[string]client.LinkFailure
}

func (g *upgradingGateway) NodeVias() map[string]string {
	g.linkMu.Lock()
	defer g.linkMu.Unlock()
	out := map[string]string{}
	for k, v := range g.links {
		out[k] = v
	}
	return out
}

func (g *upgradingGateway) LinkFailures() map[string]client.LinkFailure {
	g.linkMu.Lock()
	defer g.linkMu.Unlock()
	out := map[string]client.LinkFailure{}
	for k, v := range g.failures {
		out[k] = v
	}
	return out
}

func (g *upgradingGateway) setLink(nodeID, via string) {
	g.linkMu.Lock()
	g.links[nodeID] = via
	g.linkMu.Unlock()
}

// Call refuses screen calls to a node off a direct link, as the client does.
func (g *upgradingGateway) CallInline(method string, params, out any, inline func(error)) error {
	err := g.Call(method, params, out)
	inline(err)
	return err
}

func (g *upgradingGateway) Call(method string, params, out any) error {
	if api.IsScreenMethod(method) {
		g.linkMu.Lock()
		via := g.links[screenParamsNode(params)]
		g.linkMu.Unlock()
		if !api.ViaDirect(via) {
			return api.ErrScreenNeedsDirect
		}
	}
	return g.fakeScreenClient.Call(method, params, out)
}

func screenParamsNode(params any) string {
	switch p := params.(type) {
	case api.ScreenListParams:
		return p.NodeID
	case api.ScreenTargetParams:
		return p.NodeID
	}
	return ""
}

func newUpgradingGateway(links map[string]string) *upgradingGateway {
	return &upgradingGateway{
		fakeScreenClient: &fakeScreenClient{
			devices: []api.ScreenTarget{{Kind: "simulator", ID: "R1", State: "on"}},
			nodes:   []api.NodeDescriptor{{ID: "mac", Online: true}, {ID: "box", Online: true}},
		},
		links: links,
	}
}

// stubScreenLocal makes local the client of the node on this machine's socket.
func stubScreenLocal(t *testing.T, local *fakeScreenClient) {
	t.Helper()
	screenLocalDialFn = func(*cobra.Command) (screenClient, error) { return local, nil }
}

// With a gateway, the screen work for the node on this machine goes over its
// local socket, for the default node and for --node naming it.
func TestScreenLocalNodeThroughGatewayUsesSocket(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, args := range [][]string{
		{"list"},
		{"list", "--node", "mac"},
		{"screenshot"},
		{"screenshot", "--node", "mac"},
	} {
		gw := fakeScreenGateway{&fakeScreenClient{
			nodes:        []api.NodeDescriptor{{ID: "mac", Online: true}, {ID: "box", Online: true}},
			vias:         map[string]string{"mac": api.ViaGateway, "box": api.ViaGateway},
			refuseScreen: true,
		}}
		local := &fakeScreenClient{identity: "mac", devices: []api.ScreenTarget{{Kind: "simulator", ID: "U1", State: "on"}}}
		stubScreen(t, gw)
		stubScreenLocal(t, local)
		_, stderr, err := runScreen(t, context.Background(), args...)
		if err != nil {
			t.Fatalf("%v: %v, stderr %q", args, err, stderr)
		}
		if len(gw.order) != 0 {
			t.Errorf("%v: screen calls on the gateway: %v", args, gw.order)
		}
		if len(local.listed) != 1 || local.listed[0].NodeID != "mac" {
			t.Errorf("%v: local screen.list %+v", args, local.listed)
		}
		if args[0] == "screenshot" && len(local.shot) != 1 {
			t.Errorf("%v: local screenshots %+v", args, local.shot)
		}
		if !local.closed.Load() || !gw.closed.Load() {
			t.Errorf("%v: connections left open: local %v, gateway %v", args, !local.closed.Load(), !gw.closed.Load())
		}
	}
}

// screen view on the local node through a gateway opens the bridge over the
// local socket and takes its notifications from that connection.
func TestScreenViewLocalNodeThroughGateway(t *testing.T) {
	gw := fakeScreenGateway{&fakeScreenClient{
		nodes:        []api.NodeDescriptor{{ID: "mac", Online: true}, {ID: "box", Online: true}},
		vias:         map[string]string{"mac": api.ViaGateway, "box": api.ViaGateway},
		refuseScreen: true,
		events:       make(chan api.Notification, 4),
	}}
	local := &fakeScreenClient{
		identity: "mac",
		devices:  []api.ScreenTarget{{Kind: "simulator", ID: "U1", State: "on"}},
		events:   make(chan api.Notification, 4),
	}
	fb, _ := stubScreen(t, gw)
	stubScreenLocal(t, local)
	fb.opens = 1
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, _, err := runScreen(t, ctx, "view"); done <- err }()
	local.events <- api.Notification{Method: api.MethodScreenConfig}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if d, _ := fb.state(); d == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the local connection's notification did not reach the bridge")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if direct, _ := fb.link(); !direct {
		t.Fatal("the local socket is a direct link")
	}
	if !gw.closed.Load() {
		t.Fatal("the unused gateway connection stays open during view")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(gw.order) != 0 {
		t.Fatalf("screen calls on the gateway: %v", gw.order)
	}
	if fb.node != "mac" || len(local.order) != 2 || local.order[1] != api.MethodScreenOpen {
		t.Fatalf("bridge node %q, local calls %v", fb.node, local.order)
	}
}

// A node that is not the local one still needs a direct link.
func TestScreenRemoteNodeWithLocalNodeNeedsDirect(t *testing.T) {
	orig := screenDirectWait
	screenDirectWait = 50 * time.Millisecond
	t.Cleanup(func() { screenDirectWait = orig })
	gw := newUpgradingGateway(map[string]string{"mac": api.ViaGateway, "box": api.ViaGateway})
	local := &fakeScreenClient{identity: "mac", devices: []api.ScreenTarget{{Kind: "simulator", ID: "U1", State: "on"}}}
	stubScreen(t, gw)
	stubScreenLocal(t, local)
	_, stderr, err := runScreen(t, context.Background(), "list", "--node", "box")
	if err == nil || !strings.Contains(stderr, "screen sharing needs a direct link to box") {
		t.Fatalf("err %v, stderr %q", err, stderr)
	}
	if len(local.order) != 0 {
		t.Fatalf("screen calls on the local socket: %v", local.order)
	}
	if !local.closed.Load() {
		t.Fatal("the unused local connection is left open")
	}
}

// The first screen call to a remote node waits for its direct link.
func TestScreenWaitsForDirectLink(t *testing.T) {
	gw := newUpgradingGateway(map[string]string{"mac": api.ViaGateway, "box": api.ViaGateway})
	stubScreen(t, gw)
	time.AfterFunc(150*time.Millisecond, func() { gw.setLink("box", api.ViaTCP) })
	out, stderr, err := runScreen(t, context.Background(), "list", "--node", "box")
	if err != nil {
		t.Fatalf("%v, stderr %q", err, stderr)
	}
	if !strings.Contains(out, "R1") || len(gw.listed) != 1 {
		t.Fatalf("out %q, listed %+v", out, gw.listed)
	}
}

// A link that stays on the gateway fails after the bound.
func TestScreenDirectWaitBound(t *testing.T) {
	orig := screenDirectWait
	screenDirectWait = 200 * time.Millisecond
	t.Cleanup(func() { screenDirectWait = orig })
	gw := newUpgradingGateway(map[string]string{"mac": api.ViaGateway, "box": api.ViaGateway})
	stubScreen(t, gw)
	start := time.Now()
	_, stderr, err := runScreen(t, context.Background(), "list", "--node", "box")
	want := `argus: screen sharing needs a direct link to box (Tailscale or SSH); see "Direct connections" in the multi-machine guide`
	if err == nil || !strings.Contains(stderr, want) {
		t.Fatalf("err %v, stderr %q", err, stderr)
	}
	if d := time.Since(start); d < 200*time.Millisecond {
		t.Fatalf("failed after %s, before the bound", d)
	}
	if len(gw.order) != 0 {
		t.Fatalf("screen calls sent: %v", gw.order)
	}
}

// A node the client knows cannot be direct fails at once, with the reason.
func TestScreenDirectKnownFailureFailsAtOnce(t *testing.T) {
	gw := newUpgradingGateway(map[string]string{"mac": api.ViaGateway, "box": api.ViaGateway})
	gw.failures = map[string]client.LinkFailure{"box": {Kind: api.ViaTCP, Reason: "the node announces no direct endpoints"}}
	stubScreen(t, gw)
	start := time.Now()
	_, stderr, err := runScreen(t, context.Background(), "list", "--node", "box")
	want := `argus: screen sharing needs a direct link to box (Tailscale or SSH): the node announces no direct endpoints; see "Direct connections" in the multi-machine guide`
	if err == nil || !strings.Contains(stderr, want) {
		t.Fatalf("err %v, stderr %q", err, stderr)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("failed after %s, want at once", d)
	}
}

// A remote view closes the unused local-socket connection once it routes.
func TestScreenViewRemoteClosesLocalSocket(t *testing.T) {
	gw := newUpgradingGateway(map[string]string{"mac": api.ViaGateway, "box": api.ViaTCP})
	local := &fakeScreenClient{identity: "mac"}
	fb, _ := stubScreen(t, gw)
	stubScreenLocal(t, local)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, _, err := runScreen(t, ctx, "view", "--node", "box"); done <- err }()
	deadline := time.Now().Add(2 * time.Second)
	for fb.linkFn() == nil {
		if time.Now().After(deadline) {
			t.Fatal("no bridge")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !local.closed.Load() {
		t.Fatal("the unused local connection stays open during view")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// A node the client opens no channel to fails at once as not connected.
func TestScreenNodeOfflineFailsAtOnce(t *testing.T) {
	gw := newUpgradingGateway(map[string]string{"mac": api.ViaGateway})
	gw.nodes = []api.NodeDescriptor{{ID: "mac", Online: true}, {ID: "box"}}
	stubScreen(t, gw)
	start := time.Now()
	_, stderr, err := runScreen(t, context.Background(), "list", "--node", "box")
	if err == nil || !strings.Contains(stderr, "argus: node box is not connected: the node is offline") {
		t.Fatalf("err %v, stderr %q", err, stderr)
	}
	if strings.Contains(stderr, "direct link") {
		t.Fatalf("stderr %q blames the direct link", stderr)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("failed after %s, want at once", d)
	}
}

// A node that never gets a link is not connected, after the bound.
func TestScreenNodeWithoutLinkNotConnected(t *testing.T) {
	orig := screenDirectWait
	screenDirectWait = 50 * time.Millisecond
	t.Cleanup(func() { screenDirectWait = orig })
	gw := newUpgradingGateway(map[string]string{"mac": api.ViaGateway})
	stubScreen(t, gw)
	_, stderr, err := runScreen(t, context.Background(), "list", "--node", "box")
	if err == nil || !strings.Contains(stderr, "argus: node box is not connected\n") {
		t.Fatalf("err %v, stderr %q", err, stderr)
	}
}

// A failed local socket is reported with the error, apart from a missing
// direct link, while a socket with no node behind it is not.
func TestScreenLocalSocketFailureReported(t *testing.T) {
	for name, c := range map[string]struct {
		dialErr error
		want    bool
	}{
		"failed":  {errors.New("node.identify: no reply"), true},
		"no node": {fmt.Errorf("dial unix: %w", syscall.ENOENT), false},
	} {
		gw := newUpgradingGateway(map[string]string{"mac": api.ViaGateway, "box": api.ViaGateway})
		gw.failures = map[string]client.LinkFailure{"box": {Kind: api.ViaTCP, Reason: "r"}}
		stubScreen(t, gw)
		screenLocalDialFn = func(*cobra.Command) (screenClient, error) { return nil, c.dialErr }
		_, stderr, err := runScreen(t, context.Background(), "list", "--node", "box")
		line := "argus: the local node's socket failed: " + fmt.Sprint(c.dialErr)
		if err == nil || strings.Contains(stderr, line) != c.want {
			t.Errorf("%s: err %v, stderr %q", name, err, stderr)
		}
	}
}

// The local node goes over its socket also when the gateway does not list it:
// the default node's id then comes from the socket alone.
func TestScreenLocalNodeNotOnGatewayUsesSocket(t *testing.T) {
	gw := fakeScreenGateway{&fakeScreenClient{
		nodes:        []api.NodeDescriptor{{ID: "box", Online: true}, {ID: "studio", Online: true}},
		vias:         map[string]string{"box": api.ViaGateway, "studio": api.ViaGateway},
		refuseScreen: true,
	}}
	local := &fakeScreenClient{identity: "mac", devices: []api.ScreenTarget{{Kind: "simulator", ID: "U1", State: "on"}}}
	stubScreen(t, gw)
	stubScreenLocal(t, local)
	start := time.Now()
	out, stderr, err := runScreen(t, context.Background(), "list")
	if err != nil {
		t.Fatalf("%v, stderr %q", err, stderr)
	}
	if !strings.Contains(out, "U1") || len(local.listed) != 1 || len(gw.order) != 0 {
		t.Fatalf("out %q, local listed %+v, gateway calls %v", out, local.listed, gw.order)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("took %s", d)
	}
}
