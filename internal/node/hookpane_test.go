package node

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/MunifTanjim/argus/internal/adapter"
	"github.com/MunifTanjim/argus/internal/adapter/claudecode"
	"github.com/MunifTanjim/argus/internal/mux"
	"github.com/MunifTanjim/argus/internal/rexmux"
	"github.com/MunifTanjim/argus/internal/session"
)

func TestHookPane(t *testing.T) {
	type answer struct {
		pane string
		err  error
	}
	setup := func(answers ...answer) (*Node, *int) {
		d := newNode(map[session.TmuxServer]mux.Mux{})
		calls := 0
		d.paneOf = func(context.Context, int) (session.TmuxServer, string, error) {
			a := answers[min(calls, len(answers)-1)]
			calls++
			if a.pane == "" {
				return "", "", a.err
			}
			return session.TmuxServerArgus, a.pane, nil
		}
		return d, &calls
	}
	fromPID := context.WithValue(context.Background(), hookPeerKey{}, 42)
	reported := adapter.HookEvent{TmuxPane: "%0", TmuxSocket: "default"}

	for _, tc := range []struct {
		name       string
		answer     answer
		pane, sock string
	}{
		{"agent in the pane", answer{"%0", nil}, "%0", "argus"},
		{"agent in another pane", answer{"%3", nil}, "%3", "argus"},
		{"agent in no pane", answer{"", nil}, "", ""},
		{"lookup failed: reported pane kept", answer{"", errors.New("ps failed")}, "%0", "default"},
	} {
		d, _ := setup(tc.answer)
		got := d.hookPane(fromPID, reported)
		if got.TmuxPane != tc.pane || got.TmuxSocket != tc.sock {
			t.Errorf("%s: pane %q on %q, want %q on %q", tc.name, got.TmuxPane, got.TmuxSocket, tc.pane, tc.sock)
		}
	}

	t.Run("nothing to check", func(t *testing.T) {
		d, calls := setup(answer{"%3", nil})
		if got := d.hookPane(context.Background(), reported); got.TmuxPane != "%0" {
			t.Errorf("no peer: pane %q, want the reported %%0", got.TmuxPane)
		}
		if got := d.hookPane(fromPID, adapter.HookEvent{}); got.TmuxPane != "" {
			t.Errorf("no reported pane: pane %q, want none", got.TmuxPane)
		}
		if *calls != 0 {
			t.Errorf("paneOf ran %d times", *calls)
		}
	})

	t.Run("kept per process until its session ends", func(t *testing.T) {
		d, calls := setup(answer{"", errors.New("ps failed")}, answer{"%3", nil}, answer{"%5", nil})
		d.hookPane(fromPID, reported) // failed: not kept
		d.hookPane(fromPID, reported)
		if got := d.hookPane(fromPID, reported); got.TmuxPane != "%3" || *calls != 2 {
			t.Errorf("pane %q after %d lookups, want %%3 after 2", got.TmuxPane, *calls)
		}
		end := reported
		end.Event = "SessionEnd"
		d.hookPane(fromPID, end)
		if got := d.hookPane(fromPID, reported); got.TmuxPane != "%5" || *calls != 3 {
			t.Errorf("after SessionEnd: pane %q after %d lookups, want %%5 after 3", got.TmuxPane, *calls)
		}
	})
}

// The mod socket hands the node the PID of the process that connected.
func TestModPeerPID(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	t.Setenv("HOME", t.TempDir())

	d := newNode(map[session.TmuxServer]mux.Mux{})
	var pid atomic.Int64
	d.paneOf = func(_ context.Context, p int) (session.TmuxServer, string, error) {
		pid.Store(int64(p))
		return "", "", errors.New("not looked up in this test")
	}
	socket := shortSocket(t)
	serveNode(t, ctx, d, socket)

	client := modSocketClient(socket)
	body := `{"event":"UserPromptSubmit","tmuxPane":"%0","payload":{"session_id":"s1"}}`
	var res *http.Response
	waitFor(t, func() bool {
		var err error
		res, err = client.Post("http://argus/claude/event", "application/json", strings.NewReader(body))
		return err == nil
	})
	res.Body.Close()
	if pid.Load() != int64(os.Getpid()) {
		t.Fatalf("pid = %d, want %d", pid.Load(), os.Getpid())
	}
}

// A mod event from a Rex block carries the block, not a tmux pane.
func TestModEventFromRexBlock(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	t.Setenv("HOME", t.TempDir())
	// No Claude runs, so the startup scan, which can end after the event,
	// would prune s1. A failed ps skips the reconcile.
	t.Cleanup(claudecode.SetRunPSForTest(func() (string, error) { return "", errors.New("no ps in this test") }))

	d := newNode(map[session.TmuxServer]mux.Mux{})
	d.paneOf = func(context.Context, int) (session.TmuxServer, string, error) {
		return "", "", errors.New("not looked up in this test")
	}
	socket := shortSocket(t)
	serveNode(t, ctx, d, socket)

	client := modSocketClient(socket)
	body := `{"event":"UserPromptSubmit","rexBlock":"block:1","rexServer":"` + rexmux.PrivateServerURL() + `","payload":{"session_id":"s1"}}`
	waitFor(t, func() bool {
		res, err := client.Post("http://argus/claude/event", "application/json", strings.NewReader(body))
		if err != nil {
			return false
		}
		res.Body.Close()
		return true
	})
	for _, s := range d.reg.Snapshot() {
		if s.AgentSessionID == "s1" {
			if s.Tmux.PaneID != "block:1" || s.Tmux.Server != session.TmuxServerRexArgus {
				t.Fatalf("pane %q on %q, want block:1 on rex-argus", s.Tmux.PaneID, s.Tmux.Server)
			}
			return
		}
	}
	t.Fatal("no session s1")
}

// keysMux records the keys and text sent to its panes, and fails each with err.
type keysMux struct {
	mux.Mux
	calls *[]string
	err   error
}

func (m keysMux) SendKeys(_ context.Context, pane string, keys ...string) error {
	*m.calls = append(*m.calls, "keys "+pane+" "+strings.Join(keys, ","))
	return m.err
}

func (m keysMux) SendText(_ context.Context, pane, text string) error {
	*m.calls = append(*m.calls, "text "+pane+" "+text)
	return m.err
}

// modKeysPoster posts /claude/keys bodies, as the agent process 42, to a node
// whose peer runs in pane (or in none, on err), and returns the mux calls.
func modKeysPoster(pane string, err error) (func(body string) int, *[]string) {
	var calls []string
	fromPID := context.WithValue(context.Background(), hookPeerKey{}, 42)
	post := func(body string) int {
		code, _, c := modKeysAnswer(fromPID, session.TmuxServerRexArgus, pane, err, nil, body)
		calls = append(calls, c...)
		return code
	}
	return post, &calls
}

func TestModKeysSendsToPeerPane(t *testing.T) {
	post, calls := modKeysPoster("block:1", nil)
	if code := post(`{"keys":["i","BSpace"]}`); code != http.StatusNoContent {
		t.Fatalf("keys: status %d, want 204", code)
	}
	if code := post(`{"text":"!"}`); code != http.StatusNoContent {
		t.Fatalf("text: status %d, want 204", code)
	}
	for _, body := range []string{`{}`, `{"keys":["Enter"],"text":"!"}`, `not json`} {
		if code := post(body); code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", body, code)
		}
	}
	want := []string{"keys block:1 i,BSpace", "text block:1 !"}
	if !slices.Equal(*calls, want) {
		t.Fatalf("calls %q, want %q", *calls, want)
	}
}

func TestModKeysRefusesPeerWithoutPane(t *testing.T) {
	post, calls := modKeysPoster("", errors.New("no pane"))
	if code := post(`{"keys":["Enter"]}`); code != http.StatusConflict {
		t.Fatalf("status %d, want 409", code)
	}
	if len(*calls) != 0 {
		t.Fatalf("mux calls %q, want none", *calls)
	}
}

// modKeysAnswer posts body to /claude/keys on a node whose peer runs in pane
// on server (or in none, on paneErr), and returns the status, the body and the
// mux calls. The node keeps another pane for the PID 42, as one of a process
// that crashed before SessionEnd: the keys must not go there.
func modKeysAnswer(ctx context.Context, server session.TmuxServer, pane string, paneErr, muxErr error, body string) (int, string, []string) {
	var calls []string
	d := newNode(map[session.TmuxServer]mux.Mux{session.TmuxServerRexArgus: keysMux{calls: &calls, err: muxErr}})
	d.agentPanes[42] = paneRef{session.TmuxServerRexArgus, "block:stale"}
	d.paneOf = func(context.Context, int) (session.TmuxServer, string, error) {
		if paneErr != nil {
			return "", "", paneErr
		}
		return server, pane, nil
	}
	code, text := postModKeys(ctx, d, body)
	return code, text, calls
}

// postModKeys posts body to /claude/keys on d and returns the status and the
// body.
func postModKeys(ctx context.Context, d *Node, body string) (int, string) {
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/claude/keys", strings.NewReader(body))
	rec := httptest.NewRecorder()
	d.modHandler().ServeHTTP(rec, req)
	return rec.Code, strings.TrimSpace(rec.Body.String())
}

func TestModKeysAnswers(t *testing.T) {
	fromPID := context.WithValue(context.Background(), hookPeerKey{}, 42)
	for _, tc := range []struct {
		name   string
		ctx    context.Context
		server session.TmuxServer
		pane   string
		muxErr error
		body   string
		code   int
		text   string
		calls  []string
	}{
		{"mux keys fail", fromPID, session.TmuxServerRexArgus, "block:1", errors.New("block gone"), `{"keys":["Enter"]}`, http.StatusBadGateway, "block gone", []string{"keys block:1 Enter"}},
		{"mux text fails", fromPID, session.TmuxServerRexArgus, "block:1", errors.New("block gone"), `{"text":"!"}`, http.StatusBadGateway, "block gone", []string{"text block:1 !"}},
		{"no peer process", context.Background(), session.TmuxServerRexArgus, "block:1", nil, `{"keys":["Enter"]}`, http.StatusConflict, "the agent process is unknown", nil},
		{"peer in no pane", fromPID, "", "", nil, `{"keys":["Enter"]}`, http.StatusConflict, "agent process 42 runs in no pane", nil},
		{"no mux for the pane", fromPID, session.TmuxServerArgus, "%1", nil, `{"keys":["Enter"]}`, http.StatusConflict, `no mux for server "argus"`, nil},
	} {
		code, text, calls := modKeysAnswer(tc.ctx, tc.server, tc.pane, nil, tc.muxErr, tc.body)
		if code != tc.code || text != tc.text || !slices.Equal(calls, tc.calls) {
			t.Errorf("%s: %d %q after mux calls %q, want %d %q after %q", tc.name, code, text, calls, tc.code, tc.text, tc.calls)
		}
	}
}
