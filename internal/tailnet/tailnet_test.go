package tailnet

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"sync"
	"testing"
	"time"

	"tailscale.com/client/local"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
	"tailscale.com/types/netmap"
)

type fakeDaemon struct {
	notFound int // WhoIs calls that return not-found before succeeding
	err      error
	calls    int
	last     string
	status   *ipnstate.Status
}

func (f *fakeDaemon) WhoIs(ctx context.Context, addr string) (*apitype.WhoIsResponse, error) {
	f.calls++
	f.last = addr
	if f.err != nil {
		return nil, f.err
	}
	if f.calls <= f.notFound {
		return nil, local.ErrPeerNotFound
	}
	return &apitype.WhoIsResponse{Node: &tailcfg.Node{StableID: "n1"}}, nil
}

func (f *fakeDaemon) Status(ctx context.Context) (*ipnstate.Status, error) {
	if f.status == nil {
		return nil, errors.New("down")
	}
	return f.status, nil
}

func (f *fakeDaemon) StatusWithoutPeers(ctx context.Context) (*ipnstate.Status, error) {
	return f.Status(ctx)
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func running() *ipnstate.Status {
	return &ipnstate.Status{
		BackendState: "Running",
		TUN:          true,
		Self: &ipnstate.PeerStatus{
			TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.64.0.1")},
			DNSName:      "box.tail.ts.net.",
		},
	}
}

func TestPeerRetriesNotFound(t *testing.T) {
	d := &fakeDaemon{notFound: 2}
	ok, err := isPeer(context.Background(), d, "127.0.0.1:1234")
	if err != nil || !ok {
		t.Fatalf("got %v, %v", ok, err)
	}
	if d.calls != 3 {
		t.Fatalf("calls = %d", d.calls)
	}
}

// TestPeerNoRetryOffLoopback: only userspace forwarding (loopback) needs the
// retry; any other source is answered at once so it cannot hold a pre-auth
// slot for the retry window.
func TestPeerNoRetryOffLoopback(t *testing.T) {
	d := &fakeDaemon{notFound: 1 << 30}
	ok, err := isPeer(context.Background(), d, "192.168.1.5:1234")
	if ok || err != nil {
		t.Fatalf("got %v, %v", ok, err)
	}
	if d.calls != 1 {
		t.Fatalf("calls = %d", d.calls)
	}
}

func TestPeerGivesUp(t *testing.T) {
	d := &fakeDaemon{notFound: 1 << 30}
	start := time.Now()
	ok, err := isPeer(context.Background(), d, "127.0.0.1:1234")
	if ok || err != nil {
		t.Fatalf("got %v, %v", ok, err)
	}
	if el := time.Since(start); el > 600*time.Millisecond {
		t.Fatalf("took %v", el)
	}
}

func TestPeerIdentity(t *testing.T) {
	id, err := PeerIdentity(context.Background(), &fakeDaemon{notFound: 1}, "127.0.0.1:1234")
	if err != nil || id != "n1" {
		t.Fatalf("got %q, %v; want n1", id, err)
	}
	id, err = PeerIdentity(context.Background(), &fakeDaemon{err: errors.New("boom")}, "100.64.0.2:1234")
	if err == nil || id != "" {
		t.Fatalf("daemon error: got %q, %v", id, err)
	}
}

func TestPeerOtherErrorFailsFast(t *testing.T) {
	d := &fakeDaemon{err: errors.New("boom")}
	ok, err := isPeer(context.Background(), d, "100.64.0.2:1234")
	if ok || err == nil {
		t.Fatalf("got %v, %v", ok, err)
	}
	if d.calls != 1 {
		t.Fatalf("calls = %d", d.calls)
	}
}

func TestDialableRequiresRunning(t *testing.T) {
	st := running()
	d := &fakeDaemon{status: st}
	if _, err := DialAddr(context.Background(), d, "100.64.0.2"); err != nil {
		t.Fatal("running peer should be dialable")
	}
	st.BackendState = "Stopped"
	if _, err := DialAddr(context.Background(), d, "100.64.0.2"); err == nil {
		t.Fatal("stopped backend should not be dialable")
	}
	d = &fakeDaemon{status: running(), notFound: 1 << 30}
	if _, err := DialAddr(context.Background(), d, "8.8.8.8"); err == nil {
		t.Fatal("non-peer should not be dialable")
	}
}

func TestAdvertisedKeepsOwnHosts(t *testing.T) {
	d := &fakeDaemon{status: running()}
	got := Advertised(context.Background(), d,
		[]string{"100.64.0.1:7777", "192.168.1.5:7777"}, nil, quiet())
	want := []string{"ws://100.64.0.1:7777/p2p"}
	if len(got) != 1 || got[0] != want[0] {
		t.Fatalf("got %v", got)
	}
	got = Advertised(context.Background(), d, nil,
		[]string{"ws://box.tail.ts.net:7777/p2p", "ws://other.example:1/p2p", "ws://100.64.0.1:1/p2p"}, quiet())
	if len(got) != 2 || got[0] != "ws://box.tail.ts.net:7777/p2p" || got[1] != "ws://100.64.0.1:1/p2p" {
		t.Fatalf("got %v", got)
	}
}

func TestAdvertisedLoopbackNeedsOverride(t *testing.T) {
	d := &fakeDaemon{status: running()}
	got := Advertised(context.Background(), d, []string{"127.0.0.1:7777"}, nil, quiet())
	if len(got) != 0 {
		t.Fatalf("got %v", got)
	}
	got = Advertised(context.Background(), d, []string{"127.0.0.1:7777"}, []string{"ws://box.tail.ts.net:7777/p2p"}, quiet())
	if len(got) != 1 {
		t.Fatalf("got %v", got)
	}
}

func TestAdvertisedDaemonDown(t *testing.T) {
	if got := Advertised(context.Background(), &fakeDaemon{}, []string{"100.64.0.1:1"}, nil, quiet()); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
}

func withPeer() *ipnstate.Status {
	st := running()
	st.Peer = map[key.NodePublic]*ipnstate.PeerStatus{
		key.NewNode().Public(): {DNSName: "peer.tail.ts.net.", TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.64.0.9")}},
	}
	return st
}

func TestDialableResolvesNameViaPeers(t *testing.T) {
	d := &fakeDaemon{status: withPeer()}
	ip, err := DialAddr(context.Background(), d, "Peer.tail.ts.net")
	if err != nil || ip.String() != "100.64.0.9" {
		t.Fatalf("named peer: ip=%v err=%v", ip, err)
	}
	if d.last != "100.64.0.9" {
		t.Fatalf("WhoIs addr = %q", d.last)
	}
}

// TestPinnedClientDialsIP: the client connects to the pinned IP, not the URL
// host, and not through a proxy from the environment, which would bypass the
// tailnet peer check.
func TestPinnedClientDialsIP(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("NO_PROXY", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.Host)
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	resp, err := PinnedClient(netip.MustParseAddr("127.0.0.1")).Get("http://name.invalid:" + u.Port() + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "name.invalid:"+u.Port() {
		t.Fatalf("Host = %q", body)
	}
}

func TestDialableUnknownName(t *testing.T) {
	d := &fakeDaemon{status: withPeer()}
	if _, err := DialAddr(context.Background(), d, "nobody.tail.ts.net"); err == nil {
		t.Fatal("unknown name should not be dialable")
	}
	if d.calls != 0 {
		t.Fatalf("WhoIs calls = %d", d.calls)
	}
}

func TestDialableIPv6(t *testing.T) {
	d := &fakeDaemon{status: running()}
	if _, err := DialAddr(context.Background(), d, "fd7a:115c:a1e0::1"); err != nil {
		t.Fatal("ipv6 peer should be dialable")
	}
	if d.last != "fd7a:115c:a1e0::1" {
		t.Fatalf("WhoIs addr = %q", d.last)
	}
}

// isPeer reports whether remoteAddr belongs to a tailnet peer.
func isPeer(ctx context.Context, d Daemon, remoteAddr string) (bool, error) {
	res, err := whoIs(ctx, d, remoteAddr)
	return res != nil, err
}

func TestDialAddrUserspace(t *testing.T) {
	st := withPeer()
	st.TUN = false
	d := &fakeDaemon{status: st}
	_, err := DialAddr(context.Background(), d, "100.64.0.9")
	if !errors.Is(err, ErrUserspace) {
		t.Fatalf("err = %v, want ErrUserspace", err)
	}
	if d.calls != 0 {
		t.Fatalf("WhoIs calls = %d", d.calls)
	}
}

func peerNamed(dns, ip string) *ipnstate.PeerStatus {
	return &ipnstate.PeerStatus{DNSName: dns, TailscaleIPs: []netip.Addr{netip.MustParseAddr(ip)}}
}

func TestPeerIPShortName(t *testing.T) {
	st := running()
	st.Peer = map[key.NodePublic]*ipnstate.PeerStatus{
		key.NewNode().Public(): peerNamed("Laptop.tail.ts.net.", "100.64.0.9"),
		key.NewNode().Public(): peerNamed("dup.tail.ts.net.", "100.64.0.10"),
		key.NewNode().Public(): peerNamed("dup.other.ts.net.", "100.64.0.11"),
	}
	if ip, ok := peerIP(st, "laptop"); !ok || ip.String() != "100.64.0.9" {
		t.Fatalf("short name: %v %v", ip, ok)
	}
	if _, ok := peerIP(st, "dup"); ok {
		t.Fatal("ambiguous short name matched")
	}
	if _, ok := peerIP(st, "lap"); ok {
		t.Fatal("prefix matched")
	}
	if ip, ok := peerIP(st, "dup.tail.ts.net"); !ok || ip.String() != "100.64.0.10" {
		t.Fatalf("full name: %v %v", ip, ok)
	}
}

func TestPeerIPSelf(t *testing.T) {
	st := running()
	for _, name := range []string{"box", "BOX.tail.ts.net"} {
		if ip, ok := peerIP(st, name); !ok || ip.String() != "100.64.0.1" {
			t.Fatalf("%s: %v %v", name, ip, ok)
		}
	}
}

type fakeBus struct {
	ctx context.Context
	ch  chan ipn.Notify
}

func (b fakeBus) Next() (ipn.Notify, error) {
	select {
	case n, ok := <-b.ch:
		if !ok {
			return ipn.Notify{}, io.EOF
		}
		return n, nil
	case <-b.ctx.Done():
		return ipn.Notify{}, b.ctx.Err()
	}
}
func (b fakeBus) Close() error { return nil }

type fakeWatcher struct {
	mu    sync.Mutex
	calls int
	fail  int // connect attempts that fail first
	bus   chan chan ipn.Notify
	// noRateLimit rejects NotifyRateLimit as tailscaled 1.107 and later do.
	noRateLimit bool
	masks       []ipn.NotifyWatchOpt
}

func (w *fakeWatcher) WatchIPNBus(ctx context.Context, mask ipn.NotifyWatchOpt) (Bus, error) {
	w.mu.Lock()
	w.calls++
	w.masks = append(w.masks, mask)
	fail := w.calls <= w.fail
	reject := w.noRateLimit && mask&ipn.NotifyRateLimit != 0
	w.mu.Unlock()
	if fail {
		return nil, errors.New("tailscaled down")
	}
	if reject {
		return nil, errors.New("400 Bad Request")
	}
	select {
	case ch := <-w.bus:
		return fakeBus{ctx, ch}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestWatchKicksAndReconnects(t *testing.T) {
	b, m := watchRetryBase, watchRetryMax
	watchRetryBase, watchRetryMax = 5*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { watchRetryBase, watchRetryMax = b, m })
	w := &fakeWatcher{fail: 3, bus: make(chan chan ipn.Notify, 2)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	kicks := make(chan struct{}, 16)
	go func() {
		defer close(done)
		Watch(ctx, w, func(bool) { kicks <- struct{}{} }, slog.New(slog.DiscardHandler))
	}()
	first := make(chan ipn.Notify, 1)
	w.bus <- first
	running := ipn.Running
	first <- ipn.Notify{State: &running}
	select {
	case <-kicks:
	case <-time.After(2 * time.Second):
		t.Fatal("no kick on state change")
	}
	first <- ipn.Notify{State: &running} // the same state again
	first <- ipn.Notify{}                // not a state or netmap change
	select {
	case <-kicks:
		t.Fatal("kick without a change")
	case <-time.After(50 * time.Millisecond):
	}
	close(first) // stream ends: reconnect
	second := make(chan ipn.Notify, 1)
	w.bus <- second
	deadline := time.After(2 * time.Second)
	select {
	case <-kicks:
	case <-deadline:
		t.Fatal("no kick after the stream ended")
	}
	second <- ipn.Notify{NetMap: &netmap.NetworkMap{}}
	select {
	case <-kicks:
	case <-time.After(2 * time.Second):
		t.Fatal("no kick on netmap change after reconnect")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Watch did not stop")
	}
}

func TestWatchBacksOffWhileDown(t *testing.T) {
	b, m := watchRetryBase, watchRetryMax
	watchRetryBase, watchRetryMax = 20*time.Millisecond, 40*time.Millisecond
	t.Cleanup(func() { watchRetryBase, watchRetryMax = b, m })
	w := &fakeWatcher{fail: 1 << 30}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	Watch(ctx, w, func(bool) {}, slog.New(slog.DiscardHandler))
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.calls > 15 || w.calls < 3 {
		t.Fatalf("connect attempts = %d in 300ms, want a handful", w.calls)
	}
}

// A tailscaled that rejects NotifyRateLimit is watched without it, at once
// and on every reconnect.
func TestWatchDropsRateLimitOnBadRequest(t *testing.T) {
	b, m := watchRetryBase, watchRetryMax
	watchRetryBase, watchRetryMax = 5*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { watchRetryBase, watchRetryMax = b, m })
	w := &fakeWatcher{noRateLimit: true, bus: make(chan chan ipn.Notify, 2)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	kicks := make(chan struct{}, 16)
	go func() {
		defer close(done)
		Watch(ctx, w, func(bool) { kicks <- struct{}{} }, slog.New(slog.DiscardHandler))
	}()
	first := make(chan ipn.Notify, 1)
	w.bus <- first
	running := ipn.Running
	first <- ipn.Notify{State: &running}
	select {
	case <-kicks:
	case <-time.After(2 * time.Second):
		t.Fatal("no kick: Watch did not connect without NotifyRateLimit")
	}
	close(first) // stream ends: one kick, then a reconnect
	<-kicks
	second := make(chan ipn.Notify, 1)
	w.bus <- second
	second <- ipn.Notify{State: &running}
	select {
	case <-kicks:
	case <-time.After(2 * time.Second):
		t.Fatal("no kick after the reconnect")
	}
	cancel()
	<-done
	w.mu.Lock()
	defer w.mu.Unlock()
	want := []ipn.NotifyWatchOpt{
		ipn.NotifyInitialState | ipn.NotifyRateLimit,
		ipn.NotifyInitialState,
		ipn.NotifyInitialState,
	}
	if !slices.Equal(w.masks, want) {
		t.Fatalf("masks = %v, want %v", w.masks, want)
	}
}

// Watch reports whether tailscaled is Running: a state other than Running,
// and a stream that ends, report false.
func TestWatchReportsRunning(t *testing.T) {
	b, m := watchRetryBase, watchRetryMax
	watchRetryBase, watchRetryMax = 5*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { watchRetryBase, watchRetryMax = b, m })
	w := &fakeWatcher{bus: make(chan chan ipn.Notify, 2)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ups := make(chan bool, 16)
	go Watch(ctx, w, func(up bool) { ups <- up }, slog.New(slog.DiscardHandler))
	next := func() bool {
		t.Helper()
		select {
		case up := <-ups:
			return up
		case <-time.After(2 * time.Second):
			t.Fatal("no change reported")
			return false
		}
	}
	first := make(chan ipn.Notify, 1)
	w.bus <- first
	running, stopped := ipn.Running, ipn.Stopped
	first <- ipn.Notify{State: &running}
	if !next() {
		t.Fatal("Running reported as down")
	}
	first <- ipn.Notify{NetMap: &netmap.NetworkMap{}}
	if !next() {
		t.Fatal("a netmap change while Running reported as down")
	}
	first <- ipn.Notify{State: &stopped}
	if next() {
		t.Fatal("Stopped reported as up")
	}
	first <- ipn.Notify{State: &running}
	if !next() {
		t.Fatal("Running again reported as down")
	}
	close(first)
	if next() {
		t.Fatal("an ended stream reported as up")
	}
}
