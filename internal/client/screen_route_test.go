package client

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
)

func requireScreenNeedsDirect(t *testing.T, err error) {
	t.Helper()
	var rpc *api.RPCError
	if !errors.As(err, &rpc) || rpc.Message != api.ErrScreenNeedsDirect.Message {
		t.Fatalf("err = %v, want %q", err, api.ErrScreenNeedsDirect.Message)
	}
}

// recordMethods wraps n's handler to record every method the relay side sees.
func recordMethods(n *fakeNode) (seen func() []string) {
	var mu sync.Mutex
	var got []string
	inner := n.handle
	n.handle = func(method string, params json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote) {
		mu.Lock()
		got = append(got, method)
		mu.Unlock()
		return inner(method, params)
	}
	return func() []string {
		time.Sleep(100 * time.Millisecond)
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), got...)
	}
}

func requireNoScreen(t *testing.T, methods []string) {
	t.Helper()
	for _, m := range methods {
		if api.IsScreenMethod(m) {
			t.Fatalf("relay side saw %s", m)
		}
	}
}

var screenRequestMethods = []string{
	api.MethodScreenList, api.MethodScreenStart, api.MethodScreenStop, api.MethodScreenScreenshot,
	api.MethodScreenOpen, api.MethodScreenInput, api.MethodScreenClose,
}

func TestScreenCallRefusedOnGatewayLink(t *testing.T) {
	f, conn := newFakeGatewayNode(t, "n1")
	defer f.peer.Close()
	var mu sync.Mutex
	var seen []string
	f.handle = func(method string, _ json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote) {
		mu.Lock()
		seen = append(seen, method)
		mu.Unlock()
		return json.RawMessage(`null`), nil, nil
	}
	c, _ := NewE2EClient(conn)
	defer c.Close()
	if err := c.Connect(); err != nil {
		t.Fatal(err)
	}
	for _, method := range screenRequestMethods {
		requireScreenNeedsDirect(t, c.Call(method, map[string]string{"node_id": "n1", "kind": "simulator", "id": "d"}, nil))
	}
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	for _, m := range seen {
		if api.IsScreenMethod(m) {
			t.Fatalf("node saw %s over the relay", m)
		}
	}
}

func TestScreenCallRoutedOnDirectLink(t *testing.T) {
	s := connectP2P(t, true, nil)
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})

	var out api.ScreenListResult
	if err := s.c.Call(api.MethodScreenList, api.ScreenListParams{NodeID: "n1"}, &out); err != nil {
		t.Fatalf("screen.list: %v", err)
	}
	if s.d.callCount(api.MethodScreenList) != 1 {
		t.Fatal("screen.list did not reach the node over the direct link")
	}
	for _, method := range screenRequestMethods[1:] {
		if err := s.c.Call(method, map[string]string{"node_id": "n1", "kind": "simulator", "id": "d"}, nil); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		if s.d.callCount(method) != 1 {
			t.Fatalf("%s did not reach the node over the direct link", method)
		}
	}
}

func TestScreenCallRefusedAfterFallbackToGateway(t *testing.T) {
	var relaySeen func() []string
	s := connectP2P(t, true, func(n *fakeNode, _ *fakeDirect) { relaySeen = recordMethods(n) })
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	if err := s.c.Call(api.MethodScreenList, api.ScreenListParams{NodeID: "n1"}, nil); err != nil {
		t.Fatalf("screen.list on tcp: %v", err)
	}

	s.d.refuse.Store(true)
	s.d.killAll()
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "gateway"})
	requireScreenNeedsDirect(t, s.c.Call(api.MethodScreenList, api.ScreenListParams{NodeID: "n1"}, nil))
	requireNoScreen(t, relaySeen())
}

// A link the call picked after routeByNode checked may be a relay one.
func TestScreenCallRefusedAtSendOnGatewayLink(t *testing.T) {
	f, conn := newFakeGatewayNode(t, "n1")
	defer f.peer.Close()
	var mu sync.Mutex
	var seen []string
	f.handle = func(method string, _ json.RawMessage) (json.RawMessage, *api.RPCError, *fakeNote) {
		mu.Lock()
		seen = append(seen, method)
		mu.Unlock()
		return json.RawMessage(`null`), nil, nil
	}
	c, _ := NewE2EClient(conn)
	defer c.Close()
	if err := c.Connect(); err != nil {
		t.Fatal(err)
	}
	nc, err := c.pickLink("n1")
	if err != nil {
		t.Fatal(err)
	}
	requireScreenNeedsDirect(t, c.callCounted(nc, api.MethodScreenList, api.ScreenListParams{NodeID: "n1"}, nil, nil, nil))
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	requireNoScreen(t, seen)
}

func TestViaDirect(t *testing.T) {
	for via, want := range map[string]bool{"": false, api.ViaGateway: false, api.ViaTCP: true, api.ViaSSH: true} {
		if got := api.ViaDirect(via); got != want {
			t.Errorf("ViaDirect(%q) = %v, want %v", via, got, want)
		}
	}
}

func TestScreenNotificationsReachEvents(t *testing.T) {
	s := connectP2P(t, true, nil)
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	drainEvents(s.c, 100*time.Millisecond)

	for _, method := range []string{api.MethodScreenFrame, api.MethodScreenConfig, api.MethodScreenClosed} {
		want := map[string]any{"screen_id": "s1", "marker": method}
		s.d.notify(method, want)
		got := awaitEvent(t, s.c, method, func(json.RawMessage) bool { return true })
		var m map[string]any
		if err := json.Unmarshal(got, &m); err != nil || m["marker"] != method || m["screen_id"] != "s1" {
			t.Fatalf("%s params = %s, %v", method, got, err)
		}
	}
}

func TestLinkIDChangesWhenTheLinkIsReplaced(t *testing.T) {
	s := connectP2P(t, true, nil)
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	tcp1, ok := s.c.LinkID("n1")
	if !ok || tcp1 == "" {
		t.Fatalf("LinkID(n1) = %q, %v", tcp1, ok)
	}
	if id, ok := s.c.LinkID(""); !ok || id != tcp1 {
		t.Fatalf("LinkID of the sole node = %q, %v; want %q", id, ok, tcp1)
	}
	if id, ok := s.c.LinkID("nope"); ok {
		t.Fatalf("LinkID of an unknown node = %q, true", id)
	}

	s.d.killAll()
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "gateway"})
	relay, ok := s.c.LinkID("n1")
	if !ok || relay == tcp1 {
		t.Fatalf("LinkID on the relay = %q, %v; tcp was %q", relay, ok, tcp1)
	}
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	tcp2, ok := s.c.LinkID("n1")
	if !ok || tcp2 == tcp1 || tcp2 == relay {
		t.Fatalf("LinkID on the new tcp link = %q, %v; before %q, %q", tcp2, ok, tcp1, relay)
	}
}

// The node sends screen notifications unnumbered, out of the resume buffer,
// even once the link resumes: they are no gap in the session.
func TestUnnumberedScreenNoteOnResumableLink(t *testing.T) {
	logs := captureLog(t)
	s := connectP2P(t, true, nil)
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	drainEvents(s.c, 100*time.Millisecond)
	st := s.d.lastConn()
	s.d.fs.mu.Lock()
	sess := st.sess.Load()
	numbered := sess != nil && sess.numbered
	s.d.fs.mu.Unlock()
	if !numbered {
		t.Fatal("the direct link does not resume")
	}

	s.d.notify(api.MethodScreenFrame, api.ScreenFrame{StreamID: "st1", Data: []byte("frame")})
	s.d.notify(api.MethodTasksChanged, map[string]any{})

	var sawFrame bool
	for _, n := range drainEvents(s.c, 300*time.Millisecond) {
		switch n.Method {
		case api.MethodScreenFrame:
			sawFrame = true
		case api.MethodEventsDropped, api.MethodSessionEvent:
			t.Fatalf("unexpected %s: %s", n.Method, n.Params)
		}
	}
	if !sawFrame {
		t.Fatal("screen.frame did not reach Events")
	}
	if strings.Contains(logs.String(), "notifications lost") {
		t.Fatalf("logged a gap: %s", logs.String())
	}
}

// noEvent fails when c delivers a method event within wait.
func noEvent(t *testing.T, c *E2EClient, method string, wait time.Duration) {
	t.Helper()
	for _, n := range drainEvents(c, wait) {
		if n.Method == method {
			t.Fatalf("%s delivered while inline ran", method)
		}
	}
}

// CallInline runs inline with the reply on a tcp link, and the link delivers
// no later notification until inline returns.
func TestCallInlineOrdersReplyOnTCP(t *testing.T) {
	s := connectP2P(t, true, nil)
	s.c.SetP2POptions(P2POptions{Enabled: true, dialable: alwaysDialable})
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "n1", Via: "tcp"})
	drainEvents(s.c, 100*time.Millisecond)

	ran := false
	err := s.c.CallInline(api.MethodScreenList, api.ScreenListParams{NodeID: "n1"}, nil, func(err error) {
		ran = err == nil
		s.d.notify(api.MethodScreenFrame, map[string]any{"screen_id": "s1"})
		noEvent(t, s.c, api.MethodScreenFrame, 100*time.Millisecond)
	})
	if err != nil || !ran {
		t.Fatalf("CallInline: err %v, inline ran %v", err, ran)
	}
	awaitEvent(t, s.c, api.MethodScreenFrame, func(json.RawMessage) bool { return true })
}

// CallInline runs inline with the reply's error on an ssh link, and the link
// delivers no later notification until inline returns.
func TestCallInlineOrdersReplyOnSSH(t *testing.T) {
	s := startSSHFleet(t, "ssh-node", "ssh-node", false)
	installFakeSSH(t, map[string]string{"u@box": s.sock})
	s.c.SetP2POptions(P2POptions{Enabled: true, SSH: map[string]string{"ssh-node": "ssh://u@box:2222"}})
	awaitPath(t, s.c.Paths(), NodePath{NodeID: "ssh-node", Via: "ssh"})
	drainEvents(s.c, 100*time.Millisecond)

	// The node serves no screens, so it replies with an error.
	var inlineErr error
	err := s.c.CallInline(api.MethodScreenList, api.ScreenListParams{NodeID: "ssh-node"}, nil, func(err error) {
		inlineErr = err
		s.n.Registry().ApplyHook(registry.HookUpdate{
			Agent: "claude", Server: session.TmuxServerDefault, PaneID: "%11",
			AgentSessionID: "late-session", Status: session.StatusIdle,
		})
		noEvent(t, s.c, api.MethodSessionEvent, 100*time.Millisecond)
	})
	if _, ok := api.ScreenUnsupportedKind(err); !ok || inlineErr != err {
		t.Fatalf("err %v, inline err %v, want the node's unsupported error in both", err, inlineErr)
	}
	awaitAddedSession(t, s.c, "ssh-node", "late-session")
}

func TestCallInlineRefusesOtherMethods(t *testing.T) {
	s := connectP2P(t, true, nil)
	err := s.c.CallInline(api.MethodSessionsList, nil, nil, func(error) { t.Error("inline ran") })
	if err == nil || s.d.callCount(api.MethodSessionsList) != 0 {
		t.Fatalf("err %v, want a refusal before any call", err)
	}
}
