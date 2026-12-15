package claudecode

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/modbridge"
	"github.com/MunifTanjim/argus/internal/session"
)

func TestMapMarkers(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		claude     []int
		want       string
		wantErr    bool
	}{
		{"reorders", "a [Image #2] b [Image #1]", []int{7, 8}, "a [Image #8] b [Image #7]", false},
		{"repeat", "[Image #1] [Image #2] [Image #1]", []int{7, 8}, "[Image #7] [Image #8] [Image #7]", false},
		{"out of range passes through", "[Image #2] [Image #1] [Image #3] [Image #0]", []int{7, 8}, "[Image #8] [Image #7] [Image #3] [Image #0]", false},
		{"no images passes through", "see [Image #1]", nil, "see [Image #1]", false},
		{"missing", "only [Image #1]", []int{7, 8}, "", true},
		{"no images", "plain", nil, "plain", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := mapMarkers(tc.text, tc.claude)
			if (err != nil) != tc.wantErr || got != tc.want {
				t.Fatalf("mapMarkers = %q, %v; want %q, err=%v", got, err, tc.want, tc.wantErr)
			}
		})
	}
}

func TestBoxImageNumbers(t *testing.T) {
	if got := boxImageNumbers("[Image #7] [Image #8]"); !reflect.DeepEqual(got, []int{7, 8}) {
		t.Fatalf("got %v", got)
	}
	if got := boxImageNumbers("/tmp/x.png"); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
}

// imageHarness wires an adapter, a scripted mod and a recording pane.
type imageHarness struct {
	a    *ccAdapter
	sess session.Session

	mu   sync.Mutex
	log  []string
	cmds []modbridge.Command
	// ack scripts the mod's answer per kind; reads counts read commands.
	ack   func(c modbridge.Command, reads int) (failure string, ran bool, data json.RawMessage)
	reads int
	// filled is the text of the last fill command.
	filled string
}

func (h *imageHarness) record(s string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.log = append(h.log, s)
}

func (h *imageHarness) calls() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.log...)
}

func (h *imageHarness) kinds() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var k []string
	for _, c := range h.cmds {
		k = append(k, c.Kind)
	}
	return k
}

func (h *imageHarness) command(kind string) (modbridge.Command, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, c := range h.cmds {
		if c.Kind == kind {
			return c, true
		}
	}
	return modbridge.Command{}, false
}

var allImageKinds = []string{modbridge.KindPrompt, modbridge.KindFill, modbridge.KindRead, modbridge.KindHold, modbridge.KindRelease, modbridge.KindSubmitted}

func newImageHarness(t *testing.T, ack func(c modbridge.Command, reads int) (string, bool, json.RawMessage)) *imageHarness {
	t.Helper()
	oldT, oldP, oldE := imageAttachTimeout, imageBoxPoll, imageEnterDelay
	imageAttachTimeout, imageBoxPoll, imageEnterDelay = 300*time.Millisecond, time.Millisecond, time.Millisecond
	t.Cleanup(func() { imageAttachTimeout, imageBoxPoll, imageEnterDelay = oldT, oldP, oldE })

	a, _ := newWiredAdapter(t)
	h := &imageHarness{a: a, ack: ack, sess: session.Session{ID: "x", AgentSessionID: "s1", Tmux: session.TmuxLocation{PaneID: "%1"}}}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		for ctx.Err() == nil {
			for _, c := range a.ModBridge().Wait(ctx, "s1", time.Minute, allImageKinds) {
				h.mu.Lock()
				h.cmds = append(h.cmds, c)
				h.log = append(h.log, "mod:"+c.Kind+":"+c.Text)
				if c.Kind == modbridge.KindRead {
					h.reads++
				}
				if c.Kind == modbridge.KindFill {
					h.filled = c.Text
				}
				reads, filled := h.reads, h.filled
				h.mu.Unlock()
				failure, ran, data := h.ack(c, reads)
				if c.Kind == modbridge.KindSubmitted && strings.TrimSpace(c.Text) != strings.TrimSpace(filled) {
					// Like the mod: no submit matches the text, so no images are confirmed.
					failure, ran, data = "", true, json.RawMessage(`{"images":-1}`)
				}
				a.ModBridge().Ack(c.ID, failure, ran, data)
			}
		}
	}()
	waitUntil(t, func() bool { return a.ModBridge().Reachable("s1") })
	return h
}

func okAck(c modbridge.Command, reads int) (string, bool, json.RawMessage) {
	switch c.Kind {
	case modbridge.KindRead:
		if reads < 2 {
			return "", true, json.RawMessage(`{"text":"","cursor":0}`)
		}
		return "", true, json.RawMessage(`{"text":"[Image #7] [Image #8]","cursor":0}`)
	case modbridge.KindSubmitted:
		return "", true, json.RawMessage(`{"images":2}`)
	}
	return "", true, nil
}

type fakeImagePane struct{ h *imageHarness }

func (p fakeImagePane) PaneInMode(context.Context, string) (bool, error) { return false, nil }
func (p fakeImagePane) CancelMode(context.Context, string) error         { return nil }
func (p fakeImagePane) SendKeys(_ context.Context, _ string, keys ...string) error {
	p.h.record("keys:" + strings.Join(keys, ","))
	return nil
}
func (p fakeImagePane) PasteBuffer(_ context.Context, _, text string) error {
	p.h.record("paste:" + text)
	return nil
}

func TestSendImagePromptOrder(t *testing.T) {
	h := newImageHarness(t, okAck)
	warning, err := h.a.SendImagePrompt(context.Background(), fakeImagePane{h}, h.sess,
		"compare [Image #1] with [Image #2]", []string{"p1", "p2"})
	if err != nil || warning != "" {
		t.Fatalf("warning=%q err=%v", warning, err)
	}
	want := []string{
		"mod:hold:",
		"keys:i,BSpace",
		"paste:p1 p2",
		"mod:read:", "mod:read:",
		"mod:fill:compare [Image #7] with [Image #8]",
		"keys:Enter",
		"mod:submitted:compare [Image #7] with [Image #8]",
	}
	if got := h.calls(); !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %q\nwant    %q", got, want)
	}
}

func TestSendImagePromptDraftHasImages(t *testing.T) {
	h := newImageHarness(t, func(c modbridge.Command, reads int) (string, bool, json.RawMessage) {
		if c.Kind == modbridge.KindHold {
			return modbridge.FailDraftImages, false, nil
		}
		return okAck(c, reads)
	})
	_, err := h.a.SendImagePrompt(context.Background(), fakeImagePane{h}, h.sess, "[Image #1]", []string{"p1"})
	if !errors.Is(err, api.ErrDraftHasImages) {
		t.Fatalf("err = %v", err)
	}
	if got := h.calls(); !reflect.DeepEqual(got, []string{"mod:hold:"}) {
		t.Fatalf("calls = %q", got)
	}
}

func TestSendImagePromptPathStaysText(t *testing.T) {
	h := newImageHarness(t, func(c modbridge.Command, reads int) (string, bool, json.RawMessage) {
		if c.Kind == modbridge.KindRead {
			return "", true, json.RawMessage(`{"text":"/up/p1.png","cursor":0}`)
		}
		return okAck(c, reads)
	})
	_, err := h.a.SendImagePrompt(context.Background(), fakeImagePane{h}, h.sess, "[Image #1]", []string{"/up/p1.png"})
	if !errors.Is(err, api.ErrImageNotAttached) {
		t.Fatalf("err = %v", err)
	}
	if got := h.kinds(); !reflect.DeepEqual(got, []string{"hold", "read", "release"}) {
		t.Fatalf("kinds = %v", got)
	}
	for _, c := range h.calls() {
		if c == "keys:Enter" {
			t.Fatal("Enter was sent")
		}
	}
}

func TestSendImagePromptAttachTimeoutReleases(t *testing.T) {
	h := newImageHarness(t, func(c modbridge.Command, reads int) (string, bool, json.RawMessage) {
		if c.Kind == modbridge.KindRead {
			return "", true, json.RawMessage(`{"text":"","cursor":0}`)
		}
		return okAck(c, reads)
	})
	_, err := h.a.SendImagePrompt(context.Background(), fakeImagePane{h}, h.sess, "[Image #1]", []string{"p1"})
	if !errors.Is(err, api.ErrImageNotAttached) {
		t.Fatalf("err = %v", err)
	}
	k := h.kinds()
	if k[len(k)-1] != modbridge.KindRelease {
		t.Fatalf("kinds = %v, want release last", k)
	}
}

func TestSendImagePromptAcceptedOnlyHoldSendsNoRelease(t *testing.T) {
	h := newImageHarness(t, func(c modbridge.Command, reads int) (string, bool, json.RawMessage) {
		if c.Kind == modbridge.KindHold {
			return "", false, nil
		}
		return okAck(c, reads)
	})
	_, err := h.a.SendImagePrompt(context.Background(), fakeImagePane{h}, h.sess, "[Image #1]", []string{"p1"})
	if err == nil {
		t.Fatal("want error")
	}
	if got := h.kinds(); !reflect.DeepEqual(got, []string{"hold"}) {
		t.Fatalf("kinds = %v", got)
	}
}

func TestSendImagePromptDeadlineBeforeEnterReleases(t *testing.T) {
	old := imageSendTimeout
	imageSendTimeout = 100 * time.Millisecond
	t.Cleanup(func() { imageSendTimeout = old })
	h := newImageHarness(t, func(c modbridge.Command, reads int) (string, bool, json.RawMessage) {
		if c.Kind == modbridge.KindFill {
			time.Sleep(200 * time.Millisecond)
		}
		return okAck(c, reads)
	})
	_, err := h.a.SendImagePrompt(context.Background(), fakeImagePane{h}, h.sess, "[Image #1] [Image #2]", []string{"p1", "p2"})
	if err == nil || !strings.Contains(err.Error(), "did not take the images within 100ms") {
		t.Fatalf("err = %v", err)
	}
	k := h.kinds()
	if k[len(k)-1] != modbridge.KindRelease {
		t.Fatalf("kinds = %v, want release last", k)
	}
	for _, c := range h.calls() {
		if c == "keys:Enter" {
			t.Fatal("Enter was sent")
		}
	}
}

func TestSendImagePromptSlowSubmittedCheckWarns(t *testing.T) {
	old := imageSubmittedTimeout
	imageSubmittedTimeout = 50 * time.Millisecond
	t.Cleanup(func() { imageSubmittedTimeout = old })
	h := newImageHarness(t, func(c modbridge.Command, reads int) (string, bool, json.RawMessage) {
		if c.Kind == modbridge.KindSubmitted {
			time.Sleep(200 * time.Millisecond)
		}
		return okAck(c, reads)
	})
	warning, err := h.a.SendImagePrompt(context.Background(), fakeImagePane{h}, h.sess, "[Image #1] [Image #2]", []string{"p1", "p2"})
	if err != nil || warning != "Claude confirmed 0 of 2 images" {
		t.Fatalf("warning=%q err=%v", warning, err)
	}
}

func TestSendImagePromptAcceptedOnlyFillReleases(t *testing.T) {
	h := newImageHarness(t, func(c modbridge.Command, reads int) (string, bool, json.RawMessage) {
		if c.Kind == modbridge.KindFill {
			return "", false, nil
		}
		return okAck(c, reads)
	})
	_, err := h.a.SendImagePrompt(context.Background(), fakeImagePane{h}, h.sess, "[Image #1] [Image #2]", []string{"p1", "p2"})
	if err == nil {
		t.Fatal("want error")
	}
	k := h.kinds()
	if k[len(k)-1] != modbridge.KindRelease {
		t.Fatalf("kinds = %v, want release last", k)
	}
	for _, c := range h.calls() {
		if c == "keys:Enter" {
			t.Fatal("Enter was sent")
		}
	}
}

func TestSendImagePromptBadMarkersTouchNothing(t *testing.T) {
	h := newImageHarness(t, okAck)
	_, err := h.a.SendImagePrompt(context.Background(), fakeImagePane{h}, h.sess, "no markers", []string{"p1"})
	if err == nil {
		t.Fatal("want error")
	}
	if got := h.calls(); len(got) != 0 {
		t.Fatalf("calls = %q", got)
	}
}

func TestSendImagePromptShortConfirmationWarns(t *testing.T) {
	h := newImageHarness(t, func(c modbridge.Command, reads int) (string, bool, json.RawMessage) {
		if c.Kind == modbridge.KindSubmitted {
			return "", true, json.RawMessage(`{"images":1}`)
		}
		return okAck(c, reads)
	})
	warning, err := h.a.SendImagePrompt(context.Background(), fakeImagePane{h}, h.sess, "[Image #1] [Image #2]", []string{"p1", "p2"})
	if err != nil || warning != "Claude confirmed 1 of 2 images" {
		t.Fatalf("warning=%q err=%v", warning, err)
	}
}

func TestCanAttachImageNeedsPaneAndKinds(t *testing.T) {
	a, _ := newWiredAdapter(t)
	sess := session.Session{ID: "x", AgentSessionID: "s1", Tmux: session.TmuxLocation{PaneID: "%1"}}
	if a.CanAttachImage(sess) {
		t.Fatal("no mod connected")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	poll := func(kinds []string) {
		go a.ModBridge().Wait(ctx, "s1", time.Minute, kinds)
		waitUntil(t, func() bool {
			return a.ModBridge().Runs("s1", modbridge.KindFill) == slicesContains(kinds, modbridge.KindFill) && a.ModBridge().Reachable("s1")
		})
	}
	poll([]string{modbridge.KindFill, modbridge.KindRead})
	if a.CanAttachImage(sess) {
		t.Fatal("mod lacks hold/release/submitted")
	}
	cancel()
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	poll(allImageKinds)
	waitUntil(t, func() bool { return a.CanAttachImage(sess) })
	paneless := sess
	paneless.Tmux = session.TmuxLocation{}
	if a.CanAttachImage(paneless) {
		t.Fatal("paneless session cannot attach")
	}
}

func slicesContains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

func TestFillPromptDraftHasImages(t *testing.T) {
	a, _ := newWiredAdapter(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for _, c := range a.ModBridge().Wait(ctx, "s1", time.Minute, nil) {
			a.ModBridge().Ack(c.ID, modbridge.FailDraftImages, false, nil)
		}
	}()
	waitUntil(t, func() bool { return a.ModBridge().Reachable("s1") })
	_, err := a.FillPrompt(ctx, session.Session{ID: "x", AgentSessionID: "s1"}, "hi")
	if !errors.Is(err, api.ErrDraftHasImages) {
		t.Fatalf("err = %v", err)
	}
}
