package node

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/push"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
)

type delivererFunc func(context.Context, string, []byte, string, string) error

func (f delivererFunc) Deliver(ctx context.Context, ep string, b []byte, ttl, u string) error {
	return f(ctx, ep, b, ttl, u)
}

func mustMarshal(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func TestNodeHandlePushRegisterAndTest(t *testing.T) {
	d := New()
	d.SetPushStore(push.NewStore(t.TempDir()))
	var delivered []byte
	d.SetPushDeliverer(delivererFunc(func(_ context.Context, _ string, body []byte, _, _ string) error {
		delivered = body
		return nil
	}))

	curve := ecdh.P256()
	uaPriv, err := curve.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ua key: %v", err)
	}
	authSecret := make([]byte, 16)
	if _, err := rand.Read(authSecret); err != nil {
		t.Fatal(err)
	}
	enc := base64.RawURLEncoding
	testP256dh := enc.EncodeToString(uaPriv.PublicKey().Bytes())
	testAuth := enc.EncodeToString(authSecret)

	dispatch := d.server.DispatchFunc()

	reg := mustMarshal(api.PushRegisterParams{DeviceID: "dev1", Endpoint: "https://p/ep", P256dh: testP256dh, Auth: testAuth})
	if _, err := dispatch(context.Background(), api.MethodPushRegister, reg); err != nil {
		t.Fatalf("register: %v", err)
	}
	ref := mustMarshal(api.PushDeviceRef{DeviceID: "dev1"})
	if _, err := dispatch(context.Background(), api.MethodPushTest, ref); err != nil {
		t.Fatalf("test: %v", err)
	}
	if len(delivered) == 0 {
		t.Fatal("push.test did not deliver an encrypted body")
	}
}

func TestNodeHandlePushGoneEndpoint(t *testing.T) {
	d := New()
	store := push.NewStore(t.TempDir())
	d.SetPushStore(store)
	d.SetPushDeliverer(delivererFunc(func(context.Context, string, []byte, string, string) error {
		return push.ErrGone
	}))
	dispatch := d.server.DispatchFunc()

	curve := ecdh.P256()
	uaPriv, err := curve.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	enc := base64.RawURLEncoding
	params := api.PushRegisterParams{
		DeviceID: "dev1",
		Endpoint: "https://p/dead",
		P256dh:   enc.EncodeToString(uaPriv.PublicKey().Bytes()),
		Auth:     enc.EncodeToString(make([]byte, 16)),
	}
	if _, err := dispatch(context.Background(), api.MethodPushRegister, mustMarshal(params)); err != nil {
		t.Fatalf("register: %v", err)
	}
	ref := mustMarshal(api.PushDeviceRef{DeviceID: "dev1"})
	_, err = dispatch(context.Background(), api.MethodPushTest, ref)
	if rpcErr, ok := err.(*api.RPCError); !ok || rpcErr.Code != api.CodePushGone {
		t.Fatalf("test of a dead endpoint = %v, want CodePushGone", err)
	}

	_, err = dispatch(context.Background(), api.MethodPushRegister, mustMarshal(params))
	if rpcErr, ok := err.(*api.RPCError); !ok || rpcErr.Code != api.CodePushGone {
		t.Fatalf("re-register of the dead endpoint = %v, want CodePushGone", err)
	}

	params.Endpoint = "https://p/fresh"
	if _, err := dispatch(context.Background(), api.MethodPushRegister, mustMarshal(params)); err != nil {
		t.Fatalf("register of a fresh endpoint: %v", err)
	}
}

func TestNodeHandlePushSetPause(t *testing.T) {
	d := New()
	store := push.NewStore(t.TempDir())
	d.SetPushStore(store)
	dispatch := d.server.DispatchFunc()

	reg := mustMarshal(api.PushRegisterParams{DeviceID: "dev1", Endpoint: "https://p/ep"})
	if _, err := dispatch(context.Background(), api.MethodPushRegister, reg); err != nil {
		t.Fatalf("register: %v", err)
	}

	pause := mustMarshal(api.PushSetPauseParams{DeviceID: "dev1", PausedUntil: "2999-01-01T00:00:00Z"})
	if _, err := dispatch(context.Background(), api.MethodPushSetPause, pause); err != nil {
		t.Fatalf("setPause: %v", err)
	}
	recs, _ := store.List()
	if len(recs) != 1 || recs[0].PausedUntil != "2999-01-01T00:00:00Z" {
		t.Fatalf("records = %+v, want dev1 paused", recs)
	}

	clear := mustMarshal(api.PushSetPauseParams{DeviceID: "dev1"})
	if _, err := dispatch(context.Background(), api.MethodPushSetPause, clear); err != nil {
		t.Fatalf("setPause clear: %v", err)
	}
	if recs, _ := store.List(); recs[0].PausedUntil != "" {
		t.Fatalf("after clear, PausedUntil = %q, want empty", recs[0].PausedUntil)
	}
}

// chanSink is a thread-safe push.Sink for asserting across the Watch goroutine.
type chanSink struct{ ch chan push.Notification }

func (c chanSink) Notify(_ context.Context, n push.Notification) { c.ch <- n }

func waitSubscribed(t *testing.T, d *Node) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for d.reg.SubscriberCount() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("StartPush did not subscribe within 10s")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestNodeStartPushRendersDesktopWhenEnabled(t *testing.T) {
	d := New()
	d.SetDesktopNotify(true, nil)
	sink := chanSink{ch: make(chan push.Notification, 1)}
	d.notifier = sink

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go d.StartPush(ctx, 0)
	waitSubscribed(t, d)

	d.reg.ApplyHook(registry.HookUpdate{Agent: "claude", AgentSessionID: "s1", Status: session.StatusWorking})
	d.reg.ApplyHook(registry.HookUpdate{Agent: "claude", AgentSessionID: "s1", Status: session.StatusAwaitingInput})

	select {
	case <-sink.ch:
	case <-time.After(2 * time.Second):
		t.Fatal("no desktop notification rendered when enabled")
	}
}

func TestNodeStartPushSkipsDesktopWhenDisabled(t *testing.T) {
	d := New()
	d.SetDesktopNotify(false, nil) // disabled: StartPush must not wire the desktop sink
	sink := chanSink{ch: make(chan push.Notification, 1)}
	d.notifier = sink

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go d.StartPush(ctx, 0)
	waitSubscribed(t, d)

	d.reg.ApplyHook(registry.HookUpdate{Agent: "claude", AgentSessionID: "s1", Status: session.StatusWorking})
	d.reg.ApplyHook(registry.HookUpdate{Agent: "claude", AgentSessionID: "s1", Status: session.StatusAwaitingInput})

	select {
	case <-sink.ch:
		t.Fatal("desktop notification rendered while disabled")
	case <-time.After(200 * time.Millisecond):
	}
}

func TestNodeStartPushDeliversMobileOnAwaitingInput(t *testing.T) {
	curve := ecdh.P256()
	uaPriv, err := curve.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ua key: %v", err)
	}
	authSecret := make([]byte, 16)
	if _, err := rand.Read(authSecret); err != nil {
		t.Fatal(err)
	}
	enc := base64.RawURLEncoding
	testP256dh := enc.EncodeToString(uaPriv.PublicKey().Bytes())
	testAuth := enc.EncodeToString(authSecret)

	d := New()
	d.SetPushStore(push.NewStore(t.TempDir()))
	got := make(chan []byte, 1)
	d.SetPushDeliverer(delivererFunc(func(_ context.Context, _ string, body []byte, _, _ string) error {
		got <- body
		return nil
	}))

	dispatch := d.server.DispatchFunc()
	reg := mustMarshal(api.PushRegisterParams{DeviceID: "dev1", Endpoint: "https://p/ep", P256dh: testP256dh, Auth: testAuth})
	if _, err := dispatch(context.Background(), api.MethodPushRegister, reg); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go d.StartPush(ctx, 0) // delay 0 => mobile fires immediately

	waitSubscribed(t, d)

	d.reg.ApplyHook(registry.HookUpdate{Agent: "claude", AgentSessionID: "s1", Status: session.StatusWorking})
	d.reg.ApplyHook(registry.HookUpdate{Agent: "claude", AgentSessionID: "s1", Status: session.StatusAwaitingInput})

	select {
	case body := <-got:
		if len(body) == 0 {
			t.Fatal("empty ciphertext delivered")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no mobile push delivered")
	}
}

type captureSink struct{ last push.Notification }

func (c *captureSink) Notify(_ context.Context, n push.Notification) { c.last = n }

func TestNodeIDStampSinkStampsNodeID(t *testing.T) {
	var cap1 captureSink
	orig := push.Notification{Data: map[string]string{"session_id": "s1"}}
	nodeIDStampSink{nodeID: "n1", inner: &cap1}.Notify(context.Background(), orig)

	if got := cap1.last.Data["node_id"]; got != "n1" {
		t.Errorf("node_id = %q, want %q", got, "n1")
	}
	if got := cap1.last.Data["session_id"]; got != "s1" {
		t.Errorf("session_id = %q, want %q", got, "s1")
	}
	if _, ok := orig.Data["node_id"]; ok {
		t.Error("original Data was mutated: node_id present")
	}

	// nil Data case
	var cap2 captureSink
	nodeIDStampSink{nodeID: "n1", inner: &cap2}.Notify(context.Background(), push.Notification{})
	if got := cap2.last.Data["node_id"]; got != "n1" {
		t.Errorf("nil-Data case: node_id = %q, want %q", got, "n1")
	}
}

func TestNodeStartPushDelivererRefreshedAfterStart(t *testing.T) {
	// Reconnect scenario: runUplink refreshes the deliverer via SetPushDeliverer
	// while the Watch loop is already running.
	curve := ecdh.P256()
	uaPriv, err := curve.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ua key: %v", err)
	}
	authSecret := make([]byte, 16)
	if _, err := rand.Read(authSecret); err != nil {
		t.Fatal(err)
	}
	enc := base64.RawURLEncoding
	testP256dh := enc.EncodeToString(uaPriv.PublicKey().Bytes())
	testAuth := enc.EncodeToString(authSecret)

	d := New()
	d.SetPushStore(push.NewStore(t.TempDir()))
	// No deliverer set yet — simulates node starting before uplink connects.

	dispatch := d.server.DispatchFunc()
	reg := mustMarshal(api.PushRegisterParams{DeviceID: "dev1", Endpoint: "https://p/ep", P256dh: testP256dh, Auth: testAuth})
	if _, err := dispatch(context.Background(), api.MethodPushRegister, reg); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go d.StartPush(ctx, 0)

	waitSubscribed(t, d)

	got := make(chan []byte, 1)
	d.SetPushDeliverer(delivererFunc(func(_ context.Context, _ string, body []byte, _, _ string) error {
		got <- body
		return nil
	}))

	d.reg.ApplyHook(registry.HookUpdate{Agent: "claude", AgentSessionID: "s2", Status: session.StatusWorking})
	d.reg.ApplyHook(registry.HookUpdate{Agent: "claude", AgentSessionID: "s2", Status: session.StatusAwaitingInput})

	select {
	case body := <-got:
		if len(body) == 0 {
			t.Fatal("empty ciphertext delivered")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no mobile push delivered after deliverer refresh")
	}
}
