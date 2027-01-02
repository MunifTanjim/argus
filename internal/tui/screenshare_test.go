package tui

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/client"
	"github.com/MunifTanjim/argus/internal/screenview"
	"github.com/MunifTanjim/argus/internal/session"
)

// screenFakeClient is a viasClient that answers screen.list with targets.
type screenFakeClient struct {
	viasClient
	devices []api.ScreenTarget
	listErr error
}

// CallInline is Call, with inline run on its result.
func (c *screenFakeClient) CallInline(method string, params, out any, inline func(error)) error {
	err := c.Call(method, params, out)
	inline(err)
	return err
}

func (c *screenFakeClient) Call(method string, params, out any) error {
	_ = c.viasClient.Call(method, params, out)
	if method == api.MethodScreenList {
		if c.listErr != nil {
			return c.listErr
		}
		kind := params.(api.ScreenListParams).Kind
		if p, ok := out.(*api.ScreenListResult); ok {
			for _, d := range c.devices {
				if kind == "" || d.Kind == kind {
					p.Targets = append(p.Targets, d)
				}
			}
		}
	}
	return nil
}

// screenKinds is the screen capability of a node: the simulator kind when
// capable, else none.
func screenKinds(capable bool) []string {
	if capable {
		return []string{api.ScreenKindSimulator}
	}
	return nil
}

// screenNodeModel is the tree on node n1's row, with the client c on via and
// the node's screen capability set to capable.
func screenNodeModel(t *testing.T, via string, capable bool, devices ...api.ScreenTarget) (model, *screenFakeClient) {
	t.Helper()
	m, c := withScreenNode(t, projectsTestModel(), via, capable, devices...)
	return selectRow(m, "n1"), c
}

// withScreenNode gives m node n1, labeled home, with the client c on via and
// the node's screen capability set to capable.
func withScreenNode(t *testing.T, m model, via string, capable bool, devices ...api.ScreenTarget) (model, *screenFakeClient) {
	t.Helper()
	c := &screenFakeClient{viasClient: viasClient{vias: map[string]string{"n1": via}}, devices: devices}
	m.nodeInfo = []api.NodeInfo{{ID: "n1", Label: "home", Capabilities: api.NodeCapabilities{Screen: screenKinds(capable)}}}
	m.client = c
	m.screenShares = newScreenShareBridges()
	t.Cleanup(m.screenShares.close)
	return m, c
}

// stubBrowser records the URLs the TUI opens in the browser.
func stubBrowser(t *testing.T) *[]string {
	t.Helper()
	var mu sync.Mutex
	var urls []string
	orig := screenShareOpenURL
	screenShareOpenURL = func(u string) error {
		mu.Lock()
		urls = append(urls, u)
		mu.Unlock()
		return nil
	}
	t.Cleanup(func() { screenShareOpenURL = orig })
	return &urls
}

// pressScreen runs the node screen command on m and what it returns back
// through Update.
func pressScreen(m model) model {
	m, cmd := upd(m, cmdMsg(nodeKeys.Screen.name))
	return deliver(m, cmd)
}

var booted = api.ScreenTarget{Kind: api.ScreenKindSimulator, ID: "U1", Name: "iPhone 17", State: api.ScreenStateOn}

// A link that does not turn direct within the wait fails the open.
func TestScreenKeyNeedsDirectLink(t *testing.T) {
	shortDirectWait(t, 20*time.Millisecond)
	for _, via := range []string{api.ViaGateway, ""} {
		for name, focus := range map[string]container{"tree": leftSidebar, "summary": mainPane} {
			m, c := screenNodeModel(t, via, true, booted)
			urls := stubBrowser(t)
			m = pressScreen(withFocus(m, focus))
			if m.flash != "screen sharing needs a direct link (Tailscale or SSH)" {
				t.Errorf("%s via %q: flash %q", name, via, m.flash)
			}
			if c.count(api.MethodScreenList) != 0 || len(*urls) != 0 {
				t.Errorf("%s via %q: screen.list %d, urls %v", name, via, c.count(api.MethodScreenList), *urls)
			}
		}
	}
}

func TestScreenKeyHiddenWithoutCapability(t *testing.T) {
	for _, capable := range []bool{true, false} {
		m, _ := screenNodeModel(t, api.ViaTCP, capable, booted)
		for name, mm := range map[string]model{"tree": m, "summary": withFocus(m, mainPane)} {
			f, ok := mm.focusedComp().(interface{ footer(*ctx) []binding })
			if !ok {
				t.Fatalf("%s: %T has no footer", name, mm.focusedComp())
			}
			if slices.ContainsFunc(f.footer(&ctx{m: &mm}), func(b binding) bool { return b.name == nodeKeys.Screen.name }) {
				t.Errorf("%s footer, capable=%v: has node screen", name, capable)
			}
			if got := slices.ContainsFunc(mm.commandSet(), func(b binding) bool { return b.name == nodeKeys.Screen.name }); got != capable {
				t.Errorf("%s commands, capable=%v: have node screen = %v", name, capable, got)
			}
		}
	}
	for name, focus := range map[string]container{"tree": leftSidebar, "summary": mainPane} {
		m, c := screenNodeModel(t, api.ViaTCP, false, booted)
		urls := stubBrowser(t)
		m = pressScreen(withFocus(m, focus))
		if c.count(api.MethodScreenList) != 0 || len(*urls) != 0 || strings.Contains(m.flash, "screen") {
			t.Errorf("%s: screen.list %d, urls %v, flash %q", name, c.count(api.MethodScreenList), *urls, m.flash)
		}
		if m.applies(nodeKeys.Screen) {
			t.Errorf("%s: node screen applies without the capability", name)
		}
	}
}

func TestScreenKeyOpensBridge(t *testing.T) {
	for name, focus := range map[string]container{"tree": leftSidebar, "summary": mainPane} {
		m, c := screenNodeModel(t, api.ViaTCP, true,
			api.ScreenTarget{Kind: api.ScreenKindSimulator, ID: "U0", State: api.ScreenStateOff}, booted)
		urls := stubBrowser(t)
		var tg api.ScreenTarget
		newBridge := m.screenShares.newBridge
		m.screenShares.newBridge = func(c screenview.InlineCaller, nodeID string, t api.ScreenTarget, link screenview.Link) screenShareBridge {
			tg = t
			return newBridge(c, nodeID, t, link)
		}
		m = pressScreen(withFocus(m, focus))
		if len(*urls) != 1 || !strings.HasPrefix((*urls)[0], "http://127.0.0.1:") {
			t.Fatalf("%s: urls %v", name, *urls)
		}
		if m.flash != "screen: "+(*urls)[0] {
			t.Fatalf("%s: flash %q", name, m.flash)
		}
		if p := c.paramsOf(api.MethodScreenList); len(p) != 1 || p[0].(api.ScreenListParams) != (api.ScreenListParams{NodeID: "n1", Kind: api.ScreenKindSimulator, ProbeInput: true}) {
			t.Fatalf("%s: screen.list %v", name, p)
		}
		if tg.ID != "U1" || tg.Kind != api.ScreenKindSimulator {
			t.Fatalf("%s: target %+v, want the booted one", name, tg)
		}
	}
}

func TestScreenKeyFlagsBlockedInput(t *testing.T) {
	m, _ := screenNodeModel(t, api.ViaTCP, true,
		api.ScreenTarget{Kind: api.ScreenKindSimulator, ID: "U1", State: api.ScreenStateOn, InputBlocked: true})
	urls := stubBrowser(t)
	m = pressScreen(m)
	if len(*urls) != 1 || m.flash != "screen: "+(*urls)[0]+" (touch input blocked, see viewer)" {
		t.Fatalf("flash %q, urls %v", m.flash, *urls)
	}
}

// stateBridge is a bridge whose input state the test sets.
type stateBridge struct {
	countingBridge
	mu             sync.Mutex
	blocked, known bool
}

func (b *stateBridge) InputBlocked() (bool, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.blocked, b.known
}

func (b *stateBridge) set(blocked bool) {
	b.mu.Lock()
	b.blocked, b.known = blocked, true
	b.mu.Unlock()
}

// The command on a node with a viewer flags the input with the latest known state: the
// bridge's, or the device list's until the bridge has one.
func TestScreenKeyReuseFlagsLatestInputState(t *testing.T) {
	const blockedSuffix = " (touch input blocked, see viewer)"
	for _, c := range []struct {
		name        string
		listBlocked bool
		bridge      *bool
		want        bool
	}{
		{name: "list blocked, bridge unknown", listBlocked: true, want: true},
		{name: "list blocked, bridge unblocked", listBlocked: true, bridge: new(false)},
		{name: "list unblocked, bridge blocked", bridge: new(true), want: true},
		{name: "list unblocked, bridge unknown"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, _ := screenNodeModel(t, api.ViaTCP, true,
				api.ScreenTarget{Kind: api.ScreenKindSimulator, ID: "U1", State: api.ScreenStateOn, InputBlocked: c.listBlocked})
			b := &stateBridge{}
			m.screenShares.newBridge = func(screenview.InlineCaller, string, api.ScreenTarget, screenview.Link) screenShareBridge { return b }
			stubBrowser(t)
			m = pressScreen(m)
			if c.bridge != nil {
				b.set(*c.bridge)
			}
			m = pressScreen(m)
			if got := strings.HasSuffix(m.flash, blockedSuffix); got != c.want {
				t.Fatalf("flash %q, want blocked %v", m.flash, c.want)
			}
		})
	}
}

// The command again on the same node opens the same URL and starts no second bridge.
func TestScreenKeyReusesBridge(t *testing.T) {
	m, c := screenNodeModel(t, api.ViaSSH, true, booted)
	urls := stubBrowser(t)
	m = pressScreen(m)
	m = pressScreen(m)
	if len(*urls) != 2 || (*urls)[0] != (*urls)[1] {
		t.Fatalf("urls %v, want the same URL twice", *urls)
	}
	if m.flash != "screen: "+(*urls)[1] {
		t.Fatalf("flash %q", m.flash)
	}
	// A kept bridge knows its input state: only the first list probes.
	want := []any{
		api.ScreenListParams{NodeID: "n1", Kind: api.ScreenKindSimulator, ProbeInput: true},
		api.ScreenListParams{NodeID: "n1", Kind: api.ScreenKindSimulator},
	}
	if p := c.paramsOf(api.MethodScreenList); !slices.Equal(p, want) {
		t.Fatalf("screen.list %v, want %v: each reuse checks the target", p, want)
	}
	if n := m.screenShares.count(); n != 1 {
		t.Fatalf("%d bridges, want 1", n)
	}
}

// closeBridge is a bridge that records whether it was closed.
type closeBridge struct {
	countingBridge
	url    string
	closed chan struct{}
}

func (b *closeBridge) Start() (string, error) { return b.url, nil }
func (b *closeBridge) Close() error {
	close(b.closed)
	return nil
}

// A bridge whose target is no longer ready is closed and replaced by a bridge
// for the one ready target, and the flash says so. With none ready, the
// bridge is closed all the same.
func TestScreenKeyReplacesBridgeOfStoppedTarget(t *testing.T) {
	m, c := screenNodeModel(t, api.ViaTCP, true, booted)
	var bridges []*closeBridge
	var opened []string
	m.screenShares.newBridge = func(_ screenview.InlineCaller, _ string, tg api.ScreenTarget, _ screenview.Link) screenShareBridge {
		b := &closeBridge{url: "http://127.0.0.1:1/?t=" + tg.ID, closed: make(chan struct{})}
		bridges = append(bridges, b)
		opened = append(opened, tg.ID)
		return b
	}
	stubBrowser(t)
	m = pressScreen(m)

	c.devices = []api.ScreenTarget{
		{Kind: api.ScreenKindSimulator, ID: "U1", Name: "iPhone 17", State: api.ScreenStateOff},
		{Kind: api.ScreenKindSimulator, ID: "U2", Name: "iPad", State: api.ScreenStateOn},
	}
	m = pressScreen(m)
	select {
	case <-bridges[0].closed:
	default:
		t.Fatal("the stopped target's bridge was not closed")
	}
	if !slices.Equal(opened, []string{"U1", "U2"}) || m.screenShares.count() != 1 {
		t.Fatalf("opened %v, %d bridges", opened, m.screenShares.count())
	}
	// The replacement is a new bridge, so it lists again with the probe.
	if p := c.paramsOf(api.MethodScreenList); len(p) != 3 || !p[2].(api.ScreenListParams).ProbeInput || p[1].(api.ScreenListParams).ProbeInput {
		t.Fatalf("screen.list %v, want a probe only for the new bridges", p)
	}
	if want := "screen: http://127.0.0.1:1/?t=U2 (iPhone 17 is no longer ready; opened iPad)"; m.flash != want {
		t.Fatalf("flash %q, want %q", m.flash, want)
	}

	c.devices = nil
	m = pressScreen(m)
	select {
	case <-bridges[1].closed:
	default:
		t.Fatal("the gone target's bridge was not closed")
	}
	if want := "no booted simulator on home (iPad is no longer ready)"; m.flash != want || m.screenShares.count() != 0 {
		t.Fatalf("flash %q, want %q; %d bridges", m.flash, want, m.screenShares.count())
	}
}

func TestScreenKeyNoBootedDevice(t *testing.T) {
	m, _ := screenNodeModel(t, api.ViaTCP, true, api.ScreenTarget{Kind: api.ScreenKindSimulator, ID: "U0", State: api.ScreenStateOff})
	urls := stubBrowser(t)
	m = pressScreen(m)
	if m.flash != "no booted simulator on home" || len(*urls) != 0 || m.screenShares.count() != 0 {
		t.Fatalf("flash %q, urls %v, bridges %d", m.flash, *urls, m.screenShares.count())
	}
}

func TestScreenKeyListError(t *testing.T) {
	m, c := screenNodeModel(t, api.ViaTCP, true)
	c.listErr = errors.New("boom")
	stubBrowser(t)
	m = pressScreen(m)
	if m.flash != "screen failed: boom" {
		t.Fatalf("flash %q", m.flash)
	}
	c.listErr = api.ErrScreenNeedsDirect
	m = pressScreen(m)
	if m.flash != "screen sharing needs a direct link (Tailscale or SSH)" {
		t.Fatalf("flash %q", m.flash)
	}
	c.listErr = api.ErrScreenUnsupported(api.ScreenKindSimulator)
	m = pressScreen(m)
	if m.flash != "no simulator screens on home" {
		t.Fatalf("flash %q", m.flash)
	}
}

// The command returns a command and calls nothing on the Update loop.
func TestScreenKeyDoesNotCallOnUpdate(t *testing.T) {
	m, c := screenNodeModel(t, api.ViaTCP, true, booted)
	stubBrowser(t)
	_, cmd := upd(m, cmdMsg(nodeKeys.Screen.name))
	if cmd == nil || c.count(api.MethodScreenList) != 0 || m.screenShares.count() != 0 {
		t.Fatalf("cmd %v, screen.list %d, bridges %d", cmd != nil, c.count(api.MethodScreenList), m.screenShares.count())
	}
}

// countingBridge is a bridge that counts its LinkChanged calls.
type countingBridge struct {
	mu    sync.Mutex
	links int
}

func (b *countingBridge) Start() (string, error)                      { return "http://127.0.0.1:1/?t=x", nil }
func (b *countingBridge) DeliverStream(string, api.Notification) bool { return false }
func (b *countingBridge) Close() error                                { return nil }
func (b *countingBridge) InputBlocked() (bool, bool)                  { return false, false }
func (b *countingBridge) LinkChanged() {
	b.mu.Lock()
	b.links++
	b.mu.Unlock()
}

func (b *countingBridge) linkCalls() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.links
}

// A link change and the periodic tick re-read the link of each bridge.
func TestScreenLinksRecheck(t *testing.T) {
	m, _ := screenNodeModel(t, api.ViaTCP, true, booted)
	stubBrowser(t)
	b := &countingBridge{}
	m.screenShares.newBridge = func(screenview.InlineCaller, string, api.ScreenTarget, screenview.Link) screenShareBridge { return b }
	m, cmd := upd(m, cmdMsg(nodeKeys.Screen.name))
	msgs := execCmd(cmd)
	if len(msgs) != 1 {
		t.Fatalf("msgs %v", msgs)
	}
	m, cmd = upd(m, msgs[0])
	if cmd == nil {
		t.Fatal("opening a bridge must arm the link recheck tick")
	}
	m, _ = upd(m, linksChangedMsg{})
	if n := b.linkCalls(); n != 1 {
		t.Fatalf("LinkChanged calls %d after linksChangedMsg, want 1", n)
	}
	m, cmd = upd(m, screenShareTickMsg{})
	if n := b.linkCalls(); n != 2 || cmd == nil {
		t.Fatalf("LinkChanged calls %d, re-armed %v after a tick", n, cmd != nil)
	}
	// A second bridge does not arm a second tick.
	m.nodeInfo = append(m.nodeInfo, api.NodeInfo{ID: "n2", Capabilities: api.NodeCapabilities{Screen: screenKinds(true)}})
	if _, cmd = upd(m, screenShareOpenedMsg{url: "u", started: true}); cmd != nil {
		t.Fatal("a running tick must not be armed again")
	}
}

// close ends every bridge; open after close fails.
func TestScreenBridgesClose(t *testing.T) {
	s := newScreenShareBridges()
	c := &screenFakeClient{viasClient: viasClient{vias: map[string]string{"n1": api.ViaTCP}}}
	if _, err := s.open(c, "n1", simTarget("U1")); err != nil {
		t.Fatal(err)
	}
	s.close()
	if s.count() != 0 {
		t.Fatalf("%d bridges after close", s.count())
	}
	if _, err := s.open(c, "n1", simTarget("U1")); err == nil {
		t.Fatal("open after close must fail")
	}
}

// deliver takes every screen notification, so none reaches the event queue.
func TestScreenBridgesDeliverTakesSimMethods(t *testing.T) {
	s := newScreenShareBridges()
	defer s.close()
	if !s.deliver(api.Notification{Method: api.MethodScreenFrame, Params: []byte(`{}`)}) {
		t.Fatal("a screen notification must be diverted")
	}
	if s.deliver(api.Notification{Method: api.MethodSessionEvent, Params: []byte(`{}`)}) {
		t.Fatal("a session event must not be diverted")
	}
}

// streamBridge claims the notifications of one stream id and logs every
// DeliverStream call, by its stream id, in calls.
type streamBridge struct {
	countingBridge
	stream string
	calls  *[]string
	got    []string
}

func (b *streamBridge) DeliverStream(stream string, n api.Notification) bool {
	*b.calls = append(*b.calls, b.stream)
	if stream != b.stream {
		return false
	}
	b.got = append(b.got, string(n.Params))
	return true
}

// Each of two bridges gets only the notifications of its own stream, and no
// bridge is called after the owner took one.
func TestScreenBridgesDeliverToOwner(t *testing.T) {
	s := newScreenShareBridges()
	defer s.close()
	var calls []string
	fakes := map[string]*streamBridge{"n1": {stream: "a", calls: &calls}, "n2": {stream: "b", calls: &calls}}
	s.newBridge = func(_ screenview.InlineCaller, nodeID string, _ api.ScreenTarget, _ screenview.Link) screenShareBridge {
		return fakes[nodeID]
	}
	c := &screenFakeClient{viasClient: viasClient{vias: map[string]string{"n1": api.ViaTCP, "n2": api.ViaTCP}}}
	for id := range fakes {
		if _, err := s.open(c, id, simTarget("U1")); err != nil {
			t.Fatal(err)
		}
	}
	na := `{"stream_id":"a"}`
	nb := `{"stream_id":"b"}`
	for _, p := range []string{na, nb, na, nb} {
		calls = nil
		if !s.deliver(api.Notification{Method: api.MethodScreenFrame, Params: []byte(p)}) {
			t.Fatalf("%s not diverted", p)
		}
		owner := p[len(`{"stream_id":"`) : len(p)-2]
		if len(calls) == 0 || calls[len(calls)-1] != owner || slices.Index(calls, owner) != len(calls)-1 {
			t.Fatalf("%s: calls %v, want the owner %s last and once", p, calls, owner)
		}
	}
	if a, b := fakes["n1"].got, fakes["n2"].got; !slices.Equal(a, []string{na, na}) || !slices.Equal(b, []string{nb, nb}) {
		t.Fatalf("a got %v, b got %v", a, b)
	}
}

// simTarget is a booted simulator target with id.
func simTarget(id string) api.ScreenTarget {
	return api.ScreenTarget{Kind: api.ScreenKindSimulator, ID: id, State: api.ScreenStateOn}
}

func (s *screenShareBridges) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.bridges)
}

// A browser that does not open leaves the URL in the flash with a hint.
func TestScreenKeyBrowserOpenFails(t *testing.T) {
	m, _ := screenNodeModel(t, api.ViaTCP, true, booted)
	orig := screenShareOpenURL
	var url string
	screenShareOpenURL = func(u string) error { url = u; return errors.New("no browser") }
	t.Cleanup(func() { screenShareOpenURL = orig })
	for range 2 { // a new bridge, then the reused one
		m = pressScreen(m)
		if url == "" || m.flash != "screen: "+url+" (open it in a browser)" {
			t.Fatalf("flash %q, url %q", m.flash, url)
		}
	}
}

// blockingListClient is a screenFakeClient whose screen.list waits on block.
type blockingListClient struct {
	*screenFakeClient
	block chan struct{}
}

func (c blockingListClient) Call(method string, params, out any) error {
	if method == api.MethodScreenList {
		<-c.block
	}
	return c.screenFakeClient.Call(method, params, out)
}

// A screen.list past its bound fails the command with its error.
func TestScreenKeyListBounded(t *testing.T) {
	m, c := screenNodeModel(t, api.ViaTCP, true, booted)
	block := make(chan struct{})
	defer close(block)
	m.client = blockingListClient{screenFakeClient: c, block: block}
	orig := screenShareCallBounds
	screenShareCallBounds = func() map[string]time.Duration {
		return map[string]time.Duration{api.MethodScreenList: 20 * time.Millisecond}
	}
	t.Cleanup(func() { screenShareCallBounds = orig })
	stubBrowser(t)
	m = pressScreen(m)
	if !strings.HasPrefix(m.flash, "screen failed: screen.list: no reply within") {
		t.Fatalf("flash %q", m.flash)
	}
}

// Two opens at once for one node start one bridge and return one URL.
func TestScreenBridgesOpenConcurrent(t *testing.T) {
	s := newScreenShareBridges()
	defer s.close()
	var mu sync.Mutex
	made := 0
	s.newBridge = func(c screenview.InlineCaller, nodeID string, tg api.ScreenTarget, link screenview.Link) screenShareBridge {
		mu.Lock()
		made++
		mu.Unlock()
		return screenview.NewBridge(c, nodeID, tg.Kind, tg.ID, link)
	}
	c := &screenFakeClient{viasClient: viasClient{vias: map[string]string{"n1": api.ViaTCP}}}
	var wg sync.WaitGroup
	urls := make([]string, 2)
	errs := make([]error, 2)
	start := make(chan struct{})
	for i := range 2 {
		wg.Go(func() {
			<-start
			urls[i], errs[i] = s.open(c, "n1", simTarget("U1"))
		})
	}
	close(start)
	wg.Wait()
	if errs[0] != nil || errs[1] != nil || urls[0] == "" || urls[0] != urls[1] {
		t.Fatalf("urls %v, errs %v", urls, errs)
	}
	if made != 1 || s.count() != 1 {
		t.Fatalf("%d bridges made, %d held, want 1", made, s.count())
	}
}

// linkedScreenClient reports an identity for each node link.
type linkedScreenClient struct {
	*screenFakeClient
	mu sync.Mutex
	id string
}

func (c *linkedScreenClient) LinkID(string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.id, true
}

// A bridge follows the client's link: its direct rule and its identity.
func TestScreenBridgesOpenPassesTheClientLink(t *testing.T) {
	s := newScreenShareBridges()
	defer s.close()
	var link screenview.Link
	s.newBridge = func(c screenview.InlineCaller, nodeID string, tg api.ScreenTarget, l screenview.Link) screenShareBridge {
		link = l
		return screenview.NewBridge(c, nodeID, tg.Kind, tg.ID, l)
	}
	c := &linkedScreenClient{screenFakeClient: &screenFakeClient{viasClient: viasClient{vias: map[string]string{"n1": api.ViaTCP}}}, id: "5"}
	if _, err := s.open(c, "n1", simTarget("U1")); err != nil {
		t.Fatal(err)
	}
	if direct, id := link(); !direct || id != "5" {
		t.Fatalf("link = %v, %q; want true, 5", direct, id)
	}
	c.mu.Lock()
	c.id = "6"
	c.mu.Unlock()
	if _, id := link(); id != "6" {
		t.Fatalf("link id %q after a new link, want 6", id)
	}
	c.vias["n1"] = api.ViaGateway
	if direct, _ := link(); direct {
		t.Fatal("gateway link reported direct")
	}
}

func TestInvokeScreenOpen(t *testing.T) {
	for name, focus := range map[string]container{"tree": leftSidebar, "summary": mainPane} {
		m, c := screenNodeModel(t, api.ViaTCP, true, booted)
		urls := stubBrowser(t)
		m = withFocus(m, focus)
		after, cmd, err := m.invokeAction("node.screen.view")
		if ok := actions["node.screen.view"].changed(m, after); err != nil || !ok {
			t.Fatalf("%s: err=%v ok=%v", name, err, ok)
		}
		deliver(after, cmd)
		if c.count(api.MethodScreenList) != 1 || len(*urls) != 1 {
			t.Errorf("%s: screen.list %d, urls %v", name, c.count(api.MethodScreenList), *urls)
		}
	}
}

func TestInvokeScreenOpenNotStarted(t *testing.T) {
	for name, tc := range map[string]struct {
		via     string
		capable bool
	}{
		"no capability": {api.ViaTCP, false},
	} {
		m, c := screenNodeModel(t, tc.via, tc.capable, booted)
		urls := stubBrowser(t)
		after, cmd, err := m.invokeAction("node.screen.view")
		if err != nil {
			t.Fatalf("%s: err=%v", name, err)
		}
		if actions["node.screen.view"].changed(m, after) {
			t.Errorf("%s: ok = true", name)
		}
		execCmd(cmd)
		if c.count(api.MethodScreenList) != 0 || len(*urls) != 0 {
			t.Errorf("%s: screen.list %d, urls %v", name, c.count(api.MethodScreenList), *urls)
		}
	}
}

// openedOn runs the node screen command on m and reports the node that
// screen.list went to, and whether the browser opened.
func openedOn(t *testing.T, m model, c *screenFakeClient) (string, bool) {
	t.Helper()
	urls := stubBrowser(t)
	pressScreen(m)
	p := c.paramsOf(api.MethodScreenList)
	if len(p) != 1 {
		return "", false
	}
	return p[0].(api.ScreenListParams).NodeID, len(*urls) == 1
}

// The command opens the screen of the node of the item in focus.
func TestScreenCommandFollowsContextNode(t *testing.T) {
	for name, build := range map[string]func() model{
		"session view": func() model { return workspaceSession(nil) },
		"session dock": func() model {
			return withFocus(workspaceSession(&session.Interaction{Kind: session.InteractionPermission}), sessionDock)
		},
		"workspace view": func() model { return withFocus(wideWorkspace(), mainPane) },
		"project row":    func() model { return selectRow(projectsTestModel(), "n1:p1") },
		"workspace row":  func() model { return selectRow(projectsTestModel(), "n1:w1") },
		"sessions row":   func() model { return *sidebarSessionsCtx().m },
		"home list":      homeTestModel,
	} {
		m, c := withScreenNode(t, build(), api.ViaTCP, true, booted)
		if !m.applies(nodeKeys.Screen) {
			t.Errorf("%s: node screen does not apply", name)
		}
		if node, opened := openedOn(t, m, c); node != "n1" || !opened {
			t.Errorf("%s: screen.list on %q, opened %v", name, node, opened)
		}
	}
}

// A session on a node without screens gets no node screen.
func TestScreenCommandSessionWithoutCapability(t *testing.T) {
	m, c := withScreenNode(t, workspaceSession(nil), api.ViaTCP, false, booted)
	if m.applies(nodeKeys.Screen) {
		t.Error("node screen applies")
	}
	if slices.ContainsFunc(m.commandSet(), func(b binding) bool { return b.name == nodeKeys.Screen.name }) {
		t.Error("node screen is offered")
	}
	urls := stubBrowser(t)
	after := pressScreen(m)
	if c.count(api.MethodScreenList) != 0 || len(*urls) != 0 || after.shareOpens != m.shareOpens {
		t.Fatalf("screen.list %d, urls %v, opens %d", c.count(api.MethodScreenList), *urls, after.shareOpens)
	}
}

// S has no default binding: it opens no screen.
func TestScreenCommandHasNoDefaultKey(t *testing.T) {
	for name, focus := range map[string]container{"tree": leftSidebar, "summary": mainPane} {
		m, c := screenNodeModel(t, api.ViaTCP, true, booted)
		m = withFocus(m, focus)
		urls := stubBrowser(t)
		after, cmd := upd(m, keyMsg("S"))
		execCmd(cmd)
		if c.count(api.MethodScreenList) != 0 || len(*urls) != 0 || after.shareOpens != m.shareOpens {
			t.Errorf("%s: screen.list %d, urls %v", name, c.count(api.MethodScreenList), *urls)
		}
	}
}

func TestInvokeScreenOpenFromSession(t *testing.T) {
	m, c := withScreenNode(t, workspaceSession(nil), api.ViaTCP, true, booted)
	stubBrowser(t)
	if _, ok, err := invokeOK(m, "node.screen.view"); err != nil || !ok {
		t.Fatalf("err=%v ok=%v", err, ok)
	}
	if n := c.count(api.MethodScreenList); n != 0 {
		t.Fatalf("screen.list %d on Update", n)
	}
}

// screenKindsNode is screenNodeModel with node n1 serving kinds.
func screenKindsNode(t *testing.T, kinds []string, devices ...api.ScreenTarget) (model, *screenFakeClient, *api.ScreenTarget) {
	t.Helper()
	m, c := screenNodeModel(t, api.ViaTCP, true, devices...)
	m.nodeInfo[0].Capabilities.Screen = kinds
	var tg api.ScreenTarget
	newBridge := m.screenShares.newBridge
	m.screenShares.newBridge = func(c screenview.InlineCaller, nodeID string, t api.ScreenTarget, link screenview.Link) screenShareBridge {
		tg = t
		return newBridge(c, nodeID, t, link)
	}
	return m, c, &tg
}

func listedKinds(c *screenFakeClient) []string {
	var out []string
	for _, p := range c.paramsOf(api.MethodScreenList) {
		out = append(out, p.(api.ScreenListParams).Kind)
	}
	return out
}

// A node with one kind opens it with no picker.
func TestScreenCommandOneKindOpens(t *testing.T) {
	m, c, tg := screenKindsNode(t, []string{api.ScreenKindSimulator}, booted)
	stubBrowser(t)
	m = pressScreen(m)
	if m.popups.front() != nil || tg.ID != "U1" || !slices.Equal(listedKinds(c), []string{api.ScreenKindSimulator}) {
		t.Fatalf("popup %T, target %+v, listed %v", m.popups.front(), *tg, listedKinds(c))
	}
}

const fakeDesktop = "desktop"

// twoKindsPicker is node n1 with the simulator and desktop kinds, after the
// command opened the kind picker.
func twoKindsPicker(t *testing.T, devices ...api.ScreenTarget) (model, *screenFakeClient, *api.ScreenTarget) {
	t.Helper()
	m, c, tg := screenKindsNode(t, []string{api.ScreenKindSimulator, fakeDesktop}, devices...)
	m = pressScreen(m)
	p, ok := m.popups.front().(choicePicker)
	if !ok || p.id() != screenKindPickerID || !slices.Equal(p.labels, []string{api.ScreenKindSimulator, fakeDesktop}) {
		t.Fatalf("front popup %T %+v, want the kind picker", m.popups.front(), p)
	}
	if n := c.count(api.MethodScreenList); n != 0 {
		t.Fatalf("screen.list %d before a choice", n)
	}
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, "Open which screen of home?") || !strings.Contains(v, fakeDesktop) {
		t.Fatalf("picker not drawn:\n%s", v)
	}
	return m, c, tg
}

// choose moves the picker's cursor down by down and chooses, running what it
// returns through Update.
func choose(m model, down int) model {
	for range down {
		m, _ = upd(m, keyMsg("j"))
	}
	m, cmd := upd(m, keyMsg("enter"))
	return deliver(m, cmd)
}

// A node with two kinds opens the picker, and the chosen kind opens alone.
func TestScreenCommandTwoKindsPicker(t *testing.T) {
	desk := api.ScreenTarget{Kind: fakeDesktop, ID: "D1", State: api.ScreenStateOn}
	m, c, tg := twoKindsPicker(t, booted, desk)
	urls := stubBrowser(t)
	m = choose(m, 1)
	if got := listedKinds(c); !slices.Equal(got, []string{fakeDesktop}) || tg.ID != "D1" || len(*urls) != 1 {
		t.Fatalf("listed %v, target %+v, urls %v", got, *tg, *urls)
	}
	if m.popups.front() != nil {
		t.Fatalf("popup %T after the choice", m.popups.front())
	}
}

// The chosen kind with no ready target, or a failed list, stops there.
func TestScreenCommandChosenKindStops(t *testing.T) {
	sim := api.ScreenTarget{Kind: api.ScreenKindSimulator, ID: "S0", State: api.ScreenStateOff}
	desk := api.ScreenTarget{Kind: fakeDesktop, ID: "D1", State: api.ScreenStateOn}
	t.Run("none ready", func(t *testing.T) {
		m, c, _ := twoKindsPicker(t, sim, desk)
		urls := stubBrowser(t)
		m = choose(m, 0)
		if m.flash != "no booted simulator on home" || len(*urls) != 0 || !slices.Equal(listedKinds(c), []string{api.ScreenKindSimulator}) {
			t.Fatalf("flash %q, urls %v, listed %v", m.flash, *urls, listedKinds(c))
		}
	})
	t.Run("list fails", func(t *testing.T) {
		m, c, _ := twoKindsPicker(t, booted, desk)
		c.listErr = errors.New("boom")
		urls := stubBrowser(t)
		m = choose(m, 0)
		if m.flash != "screen failed: boom" || len(*urls) != 0 || !slices.Equal(listedKinds(c), []string{api.ScreenKindSimulator}) {
			t.Fatalf("flash %q, urls %v, listed %v", m.flash, *urls, listedKinds(c))
		}
	})
}

// The action is ok when it opens the kind picker.
func TestInvokeScreenOpenPicker(t *testing.T) {
	m, c, _ := screenKindsNode(t, []string{api.ScreenKindSimulator, fakeDesktop}, booted)
	after, ok, err := invokeOK(m, "node.screen.view")
	if picker := screenKindPickerOpen(after); err != nil || !ok || !picker || c.count(api.MethodScreenList) != 0 {
		t.Fatalf("err=%v ok=%v picker=%v screen.list %d", err, ok, picker, c.count(api.MethodScreenList))
	}
}

func TestResolveKind(t *testing.T) {
	two := []string{api.ScreenKindSimulator, fakeDesktop}
	for _, tc := range []struct {
		name, named string
		advertised  []string
		kind        string
		choices     []string
		err         string
	}{
		{name: "named, advertised", named: api.ScreenKindSimulator, advertised: two, kind: api.ScreenKindSimulator},
		{name: "named, not advertised", named: api.ScreenKindSimulator, advertised: []string{fakeDesktop}, err: "no simulator screens"},
		{name: "named, unknown", named: "hologram", advertised: two, err: "unknown screen kind"},
		{name: "one kind", advertised: []string{fakeDesktop}, kind: fakeDesktop},
		{name: "several kinds", advertised: two, choices: two},
	} {
		kind, choices, err := resolveKind(tc.named, tc.advertised)
		if kind != tc.kind || !slices.Equal(choices, tc.choices) || (err == nil) != (tc.err == "") || err != nil && !strings.Contains(err.Error(), tc.err) {
			t.Errorf("%s: kind %q, choices %v, err %v", tc.name, kind, choices, err)
		}
	}
}

// The tree's Home row has no node.
func TestScreenCommandHomeRow(t *testing.T) {
	m, c := withScreenNode(t, selectRow(projectsTestModel(), homeRowID), api.ViaTCP, true, booted)
	if m.applies(nodeKeys.Screen) {
		t.Error("node screen applies on the Home row")
	}
	urls := stubBrowser(t)
	pressScreen(m)
	if c.count(api.MethodScreenList) != 0 || len(*urls) != 0 {
		t.Fatalf("screen.list %d, urls %v", c.count(api.MethodScreenList), *urls)
	}
}

// With the main pane focused, the view's node counts, not the tree cursor's.
func TestScreenCommandViewNodeOverTreeCursor(t *testing.T) {
	for _, n1Capable := range []bool{true, false} {
		m, c := withScreenNode(t, withFocus(wideWorkspace(), mainPane), api.ViaTCP, n1Capable, booted)
		c.vias["n2"] = api.ViaTCP
		m.nodeInfo = append(m.nodeInfo, api.NodeInfo{ID: "n2", Label: "work", Capabilities: api.NodeCapabilities{Screen: screenKinds(!n1Capable)}})
		m.left.tree.data = append(m.left.tree.data, api.ProjectNode{ID: "n2:p2", Name: "other", Kind: "git", Dir: "/o/.git", NodeID: "n2", NodeLabel: "work",
			Workspaces: []api.WorkspaceNode{{ID: "n2:w1", Dir: "/o", IsMain: true, Branch: "main"}}})
		m.left.tree.rebuild()
		m.left.tree.selectRow("n2")
		if got := m.applies(nodeKeys.Screen); got != n1Capable {
			t.Errorf("n1 capable=%v: applies %v", n1Capable, got)
		}
		stubBrowser(t)
		pressScreen(m)
		var nodes []string
		for _, p := range c.paramsOf(api.MethodScreenList) {
			nodes = append(nodes, p.(api.ScreenListParams).NodeID)
		}
		want := []string{"n1"}
		if !n1Capable {
			want = nil
		}
		if !slices.Equal(nodes, want) {
			t.Errorf("n1 capable=%v: screen.list on %v, want %v", n1Capable, nodes, want)
		}
	}
}

// The tree's right-click menu on a node row runs node screen.
func TestScreenCommandFromTreeMenu(t *testing.T) {
	m, c := screenNodeModel(t, api.ViaTCP, true, booted)
	urls := stubBrowser(t)
	m = m.openMenuOnly(tea.Mouse{})
	menu, ok := m.popups.front().(contextMenu)
	if !ok {
		t.Fatalf("front popup %T", m.popups.front())
	}
	i := slices.IndexFunc(menu.entries, func(b binding) bool { return b.name == nodeKeys.Screen.name })
	if i < 0 {
		t.Fatalf("menu entries %v lack node screen", menu.entries)
	}
	for range i {
		m, _ = upd(m, keyMsg("j"))
	}
	m, cmd := upd(m, keyMsg("enter"))
	for range 3 {
		var next []tea.Cmd
		for _, msg := range execCmd(cmd) {
			if msg != nil {
				var cc tea.Cmd
				m, cc = upd(m, msg)
				next = append(next, cc)
			}
		}
		cmd = tea.Batch(next...)
	}
	if c.count(api.MethodScreenList) != 1 || len(*urls) != 1 {
		t.Fatalf("screen.list %d, urls %v", c.count(api.MethodScreenList), *urls)
	}
}

// Each kind on a node gets its own bridge, and the same kind reuses its own.
func TestScreenBridgesPerKind(t *testing.T) {
	desk := api.ScreenTarget{Kind: fakeDesktop, ID: "D1", State: api.ScreenStateOn}
	m, c, _ := screenKindsNode(t, []string{api.ScreenKindSimulator, fakeDesktop}, booted, desk)
	urls := stubBrowser(t)
	for _, down := range []int{0, 1, 0, 1} {
		m = choose(pressScreen(m), down)
	}
	if len(*urls) != 4 || (*urls)[0] == (*urls)[1] || (*urls)[0] != (*urls)[2] || (*urls)[1] != (*urls)[3] {
		t.Fatalf("urls %v, want a URL per kind, each reused", *urls)
	}
	if n := m.screenShares.count(); n != 2 {
		t.Fatalf("%d bridges, want 2", n)
	}
	if got := listedKinds(c); !slices.Equal(got, []string{api.ScreenKindSimulator, fakeDesktop, api.ScreenKindSimulator, fakeDesktop}) {
		t.Fatalf("listed %v, want each kind per open", got)
	}
	if !m.screenShares.has("n1", api.ScreenKindSimulator) {
		t.Fatal("no simulator bridge")
	}
	if !m.screenShares.has("n1", fakeDesktop) {
		t.Fatal("no desktop bridge")
	}
}

// localScreenModel is the tree on a local socket, whose project, workspace
// and session ids name no node, and whose one node, with an empty id, serves
// screens.
func localScreenModel(t *testing.T) (model, *screenFakeClient) {
	t.Helper()
	m := testModel()
	m = withView(m, viewTree)
	m.left.hidden = false
	m.focused = leftSidebar
	m.left.tree.collapsed = map[string]bool{}
	m.left.tree.data = []api.ProjectNode{{
		ID: "p1", Name: "argus", Kind: "git", Dir: "/repo/.git",
		Workspaces: []api.WorkspaceNode{{ID: "w1", Dir: "/repo", IsMain: true, Branch: "main"}},
	}}
	m.left.tree.rebuild()
	m.sessions = map[string]session.Session{"default:%1": {ID: "default:%1", WorkspaceID: "w1", Repo: "repo"}}
	c := &screenFakeClient{devices: []api.ScreenTarget{booted}}
	m.nodeInfo = []api.NodeInfo{{Label: "mac", Capabilities: api.NodeCapabilities{Screen: screenKinds(true)}}}
	m.client = c
	m.screenShares = newScreenShareBridges()
	t.Cleanup(m.screenShares.close)
	return m, c
}

// On a local socket, a plain project, workspace or session id is the local
// node's.
func TestScreenCommandLocalPlainIDs(t *testing.T) {
	for name, build := range map[string]func(model) model{
		"project row":   func(m model) model { return selectRow(m, "p1") },
		"workspace row": func(m model) model { return selectRow(m, "w1") },
		"home list": func(m model) model {
			m.width, m.height = 120, 30
			m = withView(m, viewHome)
			m = withFocus(m, mainPane)
			m.order = []string{"default:%1"}
			return m
		},
	} {
		m, c := localScreenModel(t)
		m = build(m)
		if !m.applies(nodeKeys.Screen) {
			t.Errorf("%s: node screen does not apply", name)
			continue
		}
		if node, opened := openedOn(t, m, c); node != "" || !opened {
			t.Errorf("%s: screen.list on %q, opened %v", name, node, opened)
		}
	}
}

// Without a local node, a plain id names no node.
func TestScreenCommandPlainIDWithoutLocalNode(t *testing.T) {
	m, _ := localScreenModel(t)
	m.nodeInfo = nil
	if m = selectRow(m, "p1"); m.applies(nodeKeys.Screen) {
		t.Fatal("node screen applies to a plain id with no local node")
	}
}

// screenLocalClient is the connection to the node on this machine's socket:
// node.identify names the node, screen.list answers with targets, and the
// test sends its notifications.
type screenLocalClient struct {
	screenFakeClient
	identity string
	events   chan api.Notification
	closed   chan struct{}
	once     sync.Once
}

func newScreenLocalClient(identity string, devices ...api.ScreenTarget) *screenLocalClient {
	return &screenLocalClient{
		screenFakeClient: screenFakeClient{devices: devices},
		identity:         identity,
		events:           make(chan api.Notification, 4),
		closed:           make(chan struct{}),
	}
}

func (c *screenLocalClient) CallInline(method string, params, out any, inline func(error)) error {
	err := c.Call(method, params, out)
	inline(err)
	return err
}

func (c *screenLocalClient) Call(method string, params, out any) error {
	if method == api.MethodNodeIdentify {
		if p, ok := out.(*api.IdentifyResult); ok {
			p.ID = c.identity
		}
	}
	return c.screenFakeClient.Call(method, params, out)
}

func (c *screenLocalClient) Events() <-chan api.Notification { return c.events }
func (c *screenLocalClient) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}

// notifiedBridge is a bridge that passes each notification of its stream
// to got.
type notifiedBridge struct {
	countingBridge
	got chan api.Notification
}

func (b *notifiedBridge) DeliverStream(stream string, n api.Notification) bool {
	if stream != "s1" {
		return false
	}
	select {
	case b.got <- n:
	default:
	}
	return true
}

// A TUI on a gateway opens the screen of the node on this machine over its
// local socket, with that connection's notifications routed to the bridge,
// and closes the connection when it quits.
func TestScreenLocalNodeThroughGatewayUsesSocket(t *testing.T) {
	m, gw := screenNodeModel(t, api.ViaGateway, true, booted)
	gw.listErr = api.ErrScreenNeedsDirect
	local := newScreenLocalClient("n1", booted)
	dials := 0
	m.screenShares.dialLocal = func() (Client, error) { dials++; return local, nil }
	b := &notifiedBridge{got: make(chan api.Notification, 1)}
	var link screenview.Link
	var caller screenview.Caller
	m.screenShares.newBridge = func(c screenview.InlineCaller, _ string, _ api.ScreenTarget, l screenview.Link) screenShareBridge {
		caller, link = c, l
		return b
	}
	urls := stubBrowser(t)
	m = pressScreen(m)
	if len(*urls) != 1 || m.flash != "screen: "+(*urls)[0] {
		t.Fatalf("flash %q, urls %v", m.flash, *urls)
	}
	if gw.count(api.MethodScreenList) != 0 || local.count(api.MethodScreenList) != 1 {
		t.Fatalf("screen.list on the gateway %d, on the socket %d", gw.count(api.MethodScreenList), local.count(api.MethodScreenList))
	}
	if direct, _ := link(); !direct {
		t.Fatal("the local socket is a direct link")
	}
	_ = caller.Call(api.MethodScreenClose, api.ScreenCloseParams{NodeID: "n1", StreamID: "s1"}, nil)
	if local.count(api.MethodScreenClose) != 1 || gw.count(api.MethodScreenClose) != 0 {
		t.Fatal("the bridge's calls must go to the local socket")
	}
	local.events <- api.Notification{Method: api.MethodScreenFrame, Params: []byte(`{"stream_id":"s1"}`)}
	select {
	case <-b.got:
	case <-time.After(2 * time.Second):
		t.Fatal("the local connection's notification did not reach the bridge")
	}
	// A reopen reuses the connection.
	m = pressScreen(m)
	if dials != 1 || local.count(api.MethodScreenList) != 2 {
		t.Fatalf("dials %d, local screen.list %d", dials, local.count(api.MethodScreenList))
	}
	m.screenShares.close()
	select {
	case <-local.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("quitting leaves the local connection open")
	}
}

// A node that is not the one on this machine still needs a direct link, and
// the local connection does not stay open for it.
func TestScreenRemoteNodeThroughGatewayNeedsDirect(t *testing.T) {
	shortDirectWait(t, 50*time.Millisecond)
	m, gw := screenNodeModel(t, api.ViaGateway, true, booted)
	local := newScreenLocalClient("mac", booted)
	m.screenShares.dialLocal = func() (Client, error) { return local, nil }
	urls := stubBrowser(t)
	m = pressScreen(m)
	if m.flash != screenShareNeedsDirectFlash || len(*urls) != 0 {
		t.Fatalf("flash %q, urls %v", m.flash, *urls)
	}
	if gw.count(api.MethodScreenList) != 0 || local.count(api.MethodScreenList) != 0 {
		t.Fatal("no screen call may go out")
	}
	select {
	case <-local.closed:
	default:
		t.Fatal("the local connection of another node is left open")
	}
}

// shortDirectWait bounds the wait for a direct link to d.
func shortDirectWait(t *testing.T, d time.Duration) {
	t.Helper()
	orig := screenShareDirectWait
	screenShareDirectWait = d
	t.Cleanup(func() { screenShareDirectWait = orig })
}

// The open waits for a node's link to turn direct.
func TestScreenOpenWaitsForDirectLink(t *testing.T) {
	m, c := screenNodeModel(t, api.ViaGateway, true, booted)
	lc := &lockedViasClient{screenFakeClient: c, vias: map[string]string{"n1": api.ViaGateway}}
	m.client = lc
	time.AfterFunc(100*time.Millisecond, func() { lc.set("n1", api.ViaTCP) })
	urls := stubBrowser(t)
	m = pressScreen(m)
	if len(*urls) != 1 || c.count(api.MethodScreenList) != 1 {
		t.Fatalf("flash %q, urls %v", m.flash, *urls)
	}
}

// A node the client knows has no direct link fails at once, with the reason.
func TestScreenOpenKnownLinkFailure(t *testing.T) {
	m, c := screenNodeModel(t, api.ViaGateway, true, booted)
	c.failures = map[string]client.LinkFailure{"n1": {Kind: api.ViaTCP, Reason: "the node announces no direct endpoints"}}
	start := time.Now()
	m = pressScreen(m)
	if m.flash != screenShareNeedsDirectFlash+": the node announces no direct endpoints" {
		t.Fatalf("flash %q", m.flash)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("took %s, want at once", d)
	}
}

// lockedViasClient is a screenFakeClient whose links change under a lock.
type lockedViasClient struct {
	*screenFakeClient
	lmu  sync.Mutex
	vias map[string]string
}

func (c *lockedViasClient) NodeVias() map[string]string {
	c.lmu.Lock()
	defer c.lmu.Unlock()
	out := map[string]string{}
	for k, v := range c.vias {
		out[k] = v
	}
	return out
}

func (c *lockedViasClient) set(nodeID, via string) {
	c.lmu.Lock()
	c.vias[nodeID] = via
	c.lmu.Unlock()
}

// learnedLocal gives m's bridges a local node with id, learned as at start.
func learnedLocal(t *testing.T, m model, id string) *screenLocalClient {
	t.Helper()
	local := newScreenLocalClient(id, booted)
	m.screenShares.dialLocal = func() (Client, error) { return local, nil }
	m.screenShares.learnLocal()
	return local
}

// p2pOffClient is a screenFakeClient with direct links off.
type p2pOffClient struct{ *screenFakeClient }

func (p2pOffClient) P2PEnabled() bool { return false }

// An open the client already knows will fail is refused at once, on the
// event goroutine, with no picker and ok=false.
func TestScreenRefusedAtOnceWhenKnown(t *testing.T) {
	failed := func(m model, c *screenFakeClient) model {
		c.failures = map[string]client.LinkFailure{"n1": {Kind: api.ViaTCP, Reason: "the node announces no direct endpoints"}}
		return m
	}
	p2pOff := func(m model, c *screenFakeClient) model {
		m.client = p2pOffClient{c}
		return m
	}
	for name, tc := range map[string]struct {
		setup func(model, *screenFakeClient) model
		flash string
	}{
		"known failure": {failed, screenShareNeedsDirectFlash + ": the node announces no direct endpoints"},
		"p2p off":       {p2pOff, screenShareNeedsDirectFlash + ": direct links are off (p2p.enabled)"},
	} {
		for _, kinds := range [][]string{{api.ScreenKindSimulator}, {api.ScreenKindSimulator, fakeDesktop}} {
			m, c := screenNodeModel(t, api.ViaGateway, true, booted)
			m.nodeInfo[0].Capabilities.Screen = kinds
			m = tc.setup(m, c)
			learnedLocal(t, m, "mac")
			after, ok, err := invokeOK(m, "node.screen.view")
			if err != nil || ok {
				t.Errorf("%s %v: ok %v err %v", name, kinds, ok, err)
			}
			if after.flash != tc.flash || after.popups.front() != nil {
				t.Errorf("%s %v: flash %q, popup %T", name, kinds, after.flash, after.popups.front())
			}
			if c.count(api.MethodScreenList) != 0 {
				t.Errorf("%s %v: screen.list sent", name, kinds)
			}
		}
	}
}

// Until the local node's id is known, a node that may be local is not
// refused: the open checks it off the event goroutine.
func TestScreenNotRefusedBeforeLocalIsKnown(t *testing.T) {
	m, c := screenNodeModel(t, api.ViaGateway, true, booted)
	c.failures = map[string]client.LinkFailure{"n1": {Kind: api.ViaTCP, Reason: "r"}}
	local := newScreenLocalClient("n1", booted)
	m.screenShares.dialLocal = func() (Client, error) { return local, nil }
	urls := stubBrowser(t)
	m = pressScreen(m)
	if len(*urls) != 1 || local.count(api.MethodScreenList) != 1 {
		t.Fatalf("flash %q, urls %v", m.flash, *urls)
	}
}

// The local node is never refused, however its gateway link fares.
func TestScreenLocalNodeNotRefused(t *testing.T) {
	m, c := screenNodeModel(t, api.ViaGateway, true, booted)
	c.failures = map[string]client.LinkFailure{"n1": {Kind: api.ViaTCP, Reason: "r"}}
	local := learnedLocal(t, m, "n1")
	urls := stubBrowser(t)
	m = pressScreen(m)
	if len(*urls) != 1 || local.count(api.MethodScreenList) != 1 || c.count(api.MethodScreenList) != 0 {
		t.Fatalf("flash %q, urls %v", m.flash, *urls)
	}
}

// While the open waits for a direct link, the status line says so.
func TestScreenWaitingFlash(t *testing.T) {
	m, _ := screenNodeModel(t, api.ViaGateway, true, booted)
	learnedLocal(t, m, "mac")
	m, cmd := upd(m, cmdMsg(nodeKeys.Screen.name))
	if cmd == nil || m.flash != "screen: waiting for a direct link to home…" {
		t.Fatalf("flash %q, cmd %v", m.flash, cmd != nil)
	}
	// A direct link or the local node shows no wait.
	for name, mm := range map[string]model{
		"direct": func() model { m, _ := screenNodeModel(t, api.ViaTCP, true, booted); return m }(),
		"local": func() model {
			m, _ := screenNodeModel(t, api.ViaGateway, true, booted)
			learnedLocal(t, m, "n1")
			return m
		}(),
	} {
		stubBrowser(t)
		mm, _ = upd(mm, cmdMsg(nodeKeys.Screen.name))
		if strings.Contains(mm.flash, "waiting") {
			t.Errorf("%s: flash %q", name, mm.flash)
		}
	}
}

// With the local node's id unknown, as on a machine with no node of its own,
// the wait still shows.
func TestScreenWaitingFlashLocalUnknown(t *testing.T) {
	m, _ := screenNodeModel(t, api.ViaGateway, true, booted)
	m.screenShares.dialLocal = func() (Client, error) { return nil, errors.New("no local node") }
	m.screenShares.learnLocal()
	m, cmd := upd(m, cmdMsg(nodeKeys.Screen.name))
	if cmd == nil || m.flash != "screen: waiting for a direct link to home…" {
		t.Fatalf("flash %q, cmd %v", m.flash, cmd != nil)
	}
}

// A node the client has no link to is reported as not connected, at once.
func TestScreenNodeNotConnected(t *testing.T) {
	m, c := screenNodeModel(t, api.ViaGateway, true, booted)
	delete(c.vias, "n1")
	learnedLocal(t, m, "mac")
	m = pressScreen(m)
	if m.flash != "screen failed: home is not connected" || c.count(api.MethodScreenList) != 0 {
		t.Fatalf("flash %q", m.flash)
	}
}

// A failed local socket is named in the flash of a failed wait.
func TestScreenLocalSocketFailureInFlash(t *testing.T) {
	shortDirectWait(t, 20*time.Millisecond)
	m, _ := screenNodeModel(t, api.ViaGateway, true, booted)
	m.screenShares.dialLocal = func() (Client, error) { return nil, errors.New("identify timed out") }
	m = pressScreen(m)
	if m.flash != screenShareNeedsDirectFlash+" (local socket: identify timed out)" {
		t.Fatalf("flash %q", m.flash)
	}
}

// A TUI with a gateway, the full one or the one of argus session open, gets
// the local dial and learns the local node's id; a local-socket TUI does not.
func TestWithLocalScreens(t *testing.T) {
	local := newScreenLocalClient("mac")
	dial := func() (Client, error) { return local, nil }
	m := testModel()
	m.screenShares = newScreenShareBridges()
	withLocalScreens(m, "", dial)
	if m.screenShares.dialLocal != nil {
		t.Fatal("a local-socket TUI dials the socket")
	}
	m = testModel()
	m.screenShares = newScreenShareBridges()
	withLocalScreens(m, "wss://gw", dial)
	if m.screenShares.dialLocal == nil {
		t.Fatal("no local dial")
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if id, _ := m.screenShares.localState(); id == "mac" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the local node's id is not learned")
		}
		time.Sleep(5 * time.Millisecond)
	}
	m.screenShares.close()
}

// A first lookup of the local id that fails does not make the local node
// remote: once the node runs on the socket, the next open uses it.
func TestScreenLocalNodeStartsAfterFailedLookup(t *testing.T) {
	m, c := screenNodeModel(t, api.ViaGateway, true, booted)
	c.failures = map[string]client.LinkFailure{"n1": {Kind: api.ViaTCP, Reason: "the node announces no direct endpoints"}}
	var local *screenLocalClient
	m.screenShares.dialLocal = func() (Client, error) {
		if local == nil {
			return nil, fmt.Errorf("dial unix: %w", syscall.ENOENT)
		}
		return local, nil
	}
	m.screenShares.learnLocal()
	local = newScreenLocalClient("n1", booted)
	m, cmd := upd(m, cmdMsg(nodeKeys.Screen.name))
	if cmd == nil || strings.Contains(m.flash, "waiting") || strings.Contains(m.flash, "direct link") {
		t.Fatalf("flash %q, cmd %v", m.flash, cmd != nil)
	}
	urls := stubBrowser(t)
	m = deliver(m, cmd)
	if len(*urls) != 1 || local.count(api.MethodScreenList) != 1 || c.count(api.MethodScreenList) != 0 {
		t.Fatalf("flash %q, urls %v", m.flash, *urls)
	}
}

var bootedPro = api.ScreenTarget{Kind: api.ScreenKindSimulator, ID: "U2", Name: "iPhone 17 Pro", State: api.ScreenStateOn}

// targetPicker returns the front popup as the screen target picker.
func targetPicker(t *testing.T, m model) choicePicker {
	t.Helper()
	p, ok := m.popups.front().(choicePicker)
	if !ok || p.id() != screenTargetPickerID {
		t.Fatalf("front popup %T, want the screen picker", m.popups.front())
	}
	return p
}

// recordBridges makes m's bridges closeBridges and records the target of
// each one it starts.
func recordBridges(m model) (*[]*closeBridge, *[]string) {
	var bridges []*closeBridge
	var opened []string
	m.screenShares.newBridge = func(_ screenview.InlineCaller, _ string, tg api.ScreenTarget, _ screenview.Link) screenShareBridge {
		b := &closeBridge{url: "http://127.0.0.1:1/?t=" + tg.ID, closed: make(chan struct{})}
		bridges = append(bridges, b)
		opened = append(opened, tg.ID)
		return b
	}
	return &bridges, &opened
}

// Several ready screens open a picker of the ready ones only; the chosen one
// opens.
func TestScreenKeyPicksAmongReadyScreens(t *testing.T) {
	off := api.ScreenTarget{Kind: api.ScreenKindSimulator, ID: "U0", Name: "iPad", State: api.ScreenStateOff}
	m, c := screenNodeModel(t, api.ViaTCP, true, off, booted, bootedPro)
	urls := stubBrowser(t)
	_, opened := recordBridges(m)
	m = pressScreen(m)
	p := targetPicker(t, m)
	if !slices.Equal(p.labels, []string{"iPhone 17", "iPhone 17 Pro"}) {
		t.Fatalf("labels %q, want the ready screens", p.labels)
	}
	if len(*urls) != 0 || m.screenShares.count() != 0 {
		t.Fatalf("urls %v, %d bridges before a choice", *urls, m.screenShares.count())
	}
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, "Open which booted simulator on home?") {
		t.Fatalf("picker not drawn:\n%s", v)
	}
	m = choose(m, 1)
	if !slices.Equal(*opened, []string{"U2"}) || len(*urls) != 1 || m.popups.front() != nil {
		t.Fatalf("opened %v, urls %v, popup %T", *opened, *urls, m.popups.front())
	}
	if m.flash != "screen: http://127.0.0.1:1/?t=U2" {
		t.Fatalf("flash %q", m.flash)
	}
	// The pick lists again, with the probe for the new bridge.
	if p := c.paramsOf(api.MethodScreenList); len(p) != 2 || !p[1].(api.ScreenListParams).ProbeInput {
		t.Fatalf("screen.list %v", p)
	}
}

// Rows name the device, with the runtime, or else the id, only where two
// names are equal.
func TestScreenTargetLabels(t *testing.T) {
	ts := []api.ScreenTarget{
		{ID: "A", Name: "iPhone 17", Runtime: "iOS 26.5"},
		{ID: "B", Name: "iPhone 17", Runtime: "iOS 18.0"},
		{ID: "C", Name: "iPad", Runtime: "iOS 26.5"},
		{ID: "D", Name: "iPad", Runtime: "iOS 26.5"},
		{ID: "E", Name: "Pixel"},
		{ID: "F"},
	}
	want := []string{"iPhone 17 (iOS 26.5)", "iPhone 17 (iOS 18.0)", "iPad (C)", "iPad (D)", "Pixel", "F"}
	if got := screenTargetLabels(ts); !slices.Equal(got, want) {
		t.Fatalf("labels %q, want %q", got, want)
	}
}

// Each device gets its own bridge, so two can be viewed at once, and a
// reopen of a device reuses its bridge.
func TestScreenBridgesPerDevice(t *testing.T) {
	m, _ := screenNodeModel(t, api.ViaTCP, true, booted, bootedPro)
	urls := stubBrowser(t)
	bridges, opened := recordBridges(m)
	for _, down := range []int{0, 1, 0} {
		m = choose(pressScreen(m), down)
	}
	if !slices.Equal(*opened, []string{"U1", "U2"}) || m.screenShares.count() != 2 {
		t.Fatalf("opened %v, %d bridges", *opened, m.screenShares.count())
	}
	if len(*urls) != 3 || (*urls)[0] == (*urls)[1] || (*urls)[0] != (*urls)[2] {
		t.Fatalf("urls %v, want a URL per device, the first reused", *urls)
	}
	// Quitting closes every bridge.
	m.screenShares.close()
	for i, b := range *bridges {
		select {
		case <-b.closed:
		default:
			t.Fatalf("bridge %d not closed", i)
		}
	}
}

// A bridge whose screen is no longer ready is closed; with several others
// ready, the picker opens and none opens on its own.
func TestScreenKeyReplaceAsksAmongSeveral(t *testing.T) {
	m, c := screenNodeModel(t, api.ViaTCP, true, booted)
	urls := stubBrowser(t)
	bridges, opened := recordBridges(m)
	m = pressScreen(m)
	c.devices = []api.ScreenTarget{
		{Kind: api.ScreenKindSimulator, ID: "U1", Name: "iPhone 17", State: api.ScreenStateOff},
		bootedPro,
		{Kind: api.ScreenKindSimulator, ID: "U3", Name: "iPad", State: api.ScreenStateOn},
	}
	m = pressScreen(m)
	select {
	case <-(*bridges)[0].closed:
	default:
		t.Fatal("the stopped screen's bridge was not closed")
	}
	if p := targetPicker(t, m); !slices.Equal(p.labels, []string{"iPhone 17 Pro", "iPad"}) {
		t.Fatalf("labels %q", p.labels)
	}
	if !slices.Equal(*opened, []string{"U1"}) || len(*urls) != 1 || m.screenShares.count() != 0 {
		t.Fatalf("opened %v, urls %v, %d bridges", *opened, *urls, m.screenShares.count())
	}
	if m.flash != "iPhone 17 is no longer ready" {
		t.Fatalf("flash %q", m.flash)
	}
}

// A chosen screen that stopped before the choice opens nothing, and no other
// screen opens in its place.
func TestScreenPickedScreenStopped(t *testing.T) {
	m, c := screenNodeModel(t, api.ViaTCP, true, booted, bootedPro)
	urls := stubBrowser(t)
	_, opened := recordBridges(m)
	m = pressScreen(m)
	targetPicker(t, m)
	c.devices = []api.ScreenTarget{booted, {Kind: api.ScreenKindSimulator, ID: "U2", Name: "iPhone 17 Pro", State: api.ScreenStateOff}}
	m = choose(m, 1)
	if len(*opened) != 0 || len(*urls) != 0 || m.popups.front() != nil {
		t.Fatalf("opened %v, urls %v, popup %T", *opened, *urls, m.popups.front())
	}
	if m.flash != "iPhone 17 Pro is no longer ready" {
		t.Fatalf("flash %q", m.flash)
	}
}

// The action is ok when the open starts, and the picker follows from its
// result.
func TestInvokeScreenOpenSeveralReady(t *testing.T) {
	m, c := screenNodeModel(t, api.ViaTCP, true, booted, bootedPro)
	urls := stubBrowser(t)
	after, cmd, err := m.invokeAction("node.screen.view")
	if ok := actions["node.screen.view"].changed(m, after); err != nil || !ok {
		t.Fatalf("err=%v ok=%v", err, ok)
	}
	after = deliver(after, cmd)
	targetPicker(t, after)
	if c.count(api.MethodScreenList) != 1 || len(*urls) != 0 {
		t.Fatalf("screen.list %d, urls %v", c.count(api.MethodScreenList), *urls)
	}
}

// A second list result with several ready screens replaces the open screen
// picker instead of stacking a second one.
func TestScreenTargetPickerDoesNotStack(t *testing.T) {
	m, _ := screenNodeModel(t, api.ViaTCP, true, booted, bootedPro)
	msg := screenShareOpenedMsg{choices: []api.ScreenTarget{booted, bootedPro}, node: m.nodeInfo[0], kind: api.ScreenKindSimulator}
	m, _ = upd(m, msg)
	msg.choices = []api.ScreenTarget{bootedPro, booted}
	m, _ = upd(m, msg)
	if n := len(m.popups); n != 1 {
		t.Fatalf("%d popups, want one picker", n)
	}
	if p := targetPicker(t, m); !slices.Equal(p.labels, []string{"iPhone 17 Pro", "iPhone 17"}) {
		t.Fatalf("labels %q, want the newest choices", p.labels)
	}
}
