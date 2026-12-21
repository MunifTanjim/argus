package opencode

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
)

// fakeOC is an in-memory OpenCode service: sessions, the active set, pending
// permissions and forms per session, and a log of POSTed paths.
type fakeOC struct {
	mu       sync.Mutex
	sessions map[string]string // id -> session JSON
	order    []string
	active   map[string]bool
	perms    map[string]string // session id -> JSON array of pending permissions
	forms    map[string]string // session id -> JSON array of pending forms
	failGet  map[string]bool   // session ids whose GET /api/session/<id> returns 500
	posts    []string
	onPost   func() // runs after a POST is recorded, outside f.mu
}

func newFakeOC() *fakeOC {
	return &fakeOC{
		sessions: map[string]string{},
		active:   map[string]bool{},
		perms:    map[string]string{},
		forms:    map[string]string{},
		failGet:  map[string]bool{},
	}
}

// add registers a session updated now; parent may be "".
func (f *fakeOC) add(id, parent, title string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := ""
	if parent != "" {
		p = fmt.Sprintf(`"parentID":%q,`, parent)
	}
	if _, ok := f.sessions[id]; !ok {
		f.order = append(f.order, id)
	}
	f.sessions[id] = fmt.Sprintf(`{"id":%q,%s"title":%q,"location":{"directory":"/repo"},"time":{"updated":%d}}`,
		id, p, title, time.Now().UnixMilli())
}

func (f *fakeOC) setActive(ids ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.active = map[string]bool{}
	for _, id := range ids {
		f.active[id] = true
	}
}

func (f *fakeOC) postedPaths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.posts...)
}

func (f *fakeOC) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		_, _ = io.Copy(io.Discard, r.Body)
		f.mu.Lock()
		f.posts = append(f.posts, r.URL.Path)
		hook := f.onPost
		f.mu.Unlock()
		if hook != nil {
			hook()
		}
		_, _ = w.Write([]byte("true"))
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	path := r.URL.Path
	switch {
	case path == "/api/session/active":
		parts := []string{}
		for id := range f.active {
			parts = append(parts, fmt.Sprintf(`%q:{"type":"running"}`, id))
		}
		_, _ = w.Write([]byte(`{"data":{` + strings.Join(parts, ",") + `}}`))
	case path == "/api/session":
		parts := []string{}
		for _, id := range f.order {
			parts = append(parts, f.sessions[id])
		}
		_, _ = w.Write([]byte(`{"data":[` + strings.Join(parts, ",") + `]}`))
	case strings.HasSuffix(path, "/permission"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/api/session/"), "/permission")
		body := f.perms[id]
		if body == "" {
			body = "[]"
		}
		_, _ = w.Write([]byte(`{"data":` + body + `}`))
	case strings.HasSuffix(path, "/form"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/api/session/"), "/form")
		body := f.forms[id]
		if body == "" {
			body = "[]"
		}
		_, _ = w.Write([]byte(`{"data":` + body + `}`))
	case strings.HasPrefix(path, "/api/session/"):
		id := strings.TrimPrefix(path, "/api/session/")
		if f.failGet[id] {
			w.WriteHeader(500)
			return
		}
		s, ok := f.sessions[id]
		if !ok {
			w.WriteHeader(404)
			return
		}
		_, _ = w.Write([]byte(`{"data":` + s + `}`))
	default:
		w.WriteHeader(404)
	}
}

// startFake serves f and returns a discoverer bound to it.
func startFake(t *testing.T, f *fakeOC) (*discoverer, *registry.Registry) {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	reg := registry.New()
	return newTestDiscoverer(reg, newClient(serviceInfo{URL: srv.URL})), reg
}

func agentIDs(reg *registry.Registry) []string {
	var ids []string
	for _, s := range reg.Snapshot() {
		ids = append(ids, s.AgentSessionID)
	}
	return ids
}

func sessionOf(t *testing.T, reg *registry.Registry, id string) session.Session {
	t.Helper()
	s, ok := reg.Get(registry.AgentSessionKey(Agent, id))
	if !ok {
		t.Fatalf("session %q not in registry: %v", id, agentIDs(reg))
	}
	return s
}

func frame(typ, data string) sseFrame {
	return sseFrame{Type: typ, Data: json.RawMessage(data)}
}

func TestActiveChildNotRegistered(t *testing.T) {
	f := newFakeOC()
	f.add("ses_root", "", "Root")
	f.add("ses_child", "ses_root", "Survey home dir")
	f.setActive("ses_root", "ses_child")
	d, reg := startFake(t, f)

	if err := d.ScanOnce(context.Background()); err != nil {
		t.Fatalf("ScanOnce: %v", err)
	}
	if ids := agentIDs(reg); len(ids) != 1 || ids[0] != "ses_root" {
		t.Fatalf("registry = %v, want only ses_root", ids)
	}
}

func TestChildExecutionEventNotRegistered(t *testing.T) {
	f := newFakeOC()
	f.add("ses_root", "", "Root")
	f.add("ses_child", "ses_root", "Survey home dir")
	d, reg := startFake(t, f)

	d.applyEvent(frame("session.execution.started", `{"sessionID":"ses_child"}`))
	if ids := agentIDs(reg); len(ids) != 0 {
		t.Fatalf("registry = %v, want empty", ids)
	}
}

func TestChildSessionUpdatedNotRegistered(t *testing.T) {
	f := newFakeOC()
	d, reg := startFake(t, f)

	d.applyEvent(frame("session.updated", `{"info":{"id":"ses_child","parentID":"ses_root","title":"Sub"}}`))
	if ids := agentIDs(reg); len(ids) != 0 {
		t.Fatalf("registry = %v, want empty", ids)
	}
}

func TestSeedIdleSkipsChildren(t *testing.T) {
	f := newFakeOC()
	f.add("ses_root", "", "Root")
	f.add("ses_child", "ses_root", "Survey home dir")
	d, reg := startFake(t, f)

	if err := d.ScanOnce(context.Background()); err != nil {
		t.Fatalf("ScanOnce: %v", err)
	}
	if ids := agentIDs(reg); len(ids) != 1 || ids[0] != "ses_root" {
		t.Fatalf("registry = %v, want only ses_root", ids)
	}
}

func TestLateParentRemovesRegisteredChild(t *testing.T) {
	f := newFakeOC()
	f.add("ses_child", "ses_root", "Sub")
	f.failGet["ses_child"] = true
	d, reg := startFake(t, f)

	d.applyEvent(frame("session.execution.started", `{"sessionID":"ses_child"}`))
	if ids := agentIDs(reg); len(ids) != 1 {
		t.Fatalf("failed hydrate keeps today's behavior: registry = %v", ids)
	}
	d.applyEvent(frame("session.updated", `{"info":{"id":"ses_child","parentID":"ses_root","title":"Sub"}}`))
	if ids := agentIDs(reg); len(ids) != 0 {
		t.Fatalf("registry = %v, want child removed once its parent is known", ids)
	}
}

func TestGrandchildResolvesToTopRoot(t *testing.T) {
	d, _ := startFake(t, newFakeOC())
	d.learnLink(ocSession{ID: "ses_c1", ParentID: "ses_root"})
	d.learnLink(ocSession{ID: "ses_c2", ParentID: "ses_c1"})

	d.mu.Lock()
	got := d.rootOfLocked("ses_c2")
	d.mu.Unlock()
	if got != "ses_root" {
		t.Fatalf("rootOfLocked(ses_c2) = %q, want ses_root", got)
	}
	if !d.isChild("ses_c2") || d.isChild("ses_root") {
		t.Fatal("isChild mismatch")
	}
}

func subagentIDs(t *testing.T, reg *registry.Registry, root string) []string {
	t.Helper()
	var ids []string
	for _, sa := range sessionOf(t, reg, root).Subagents {
		ids = append(ids, sa.ID)
	}
	return ids
}

// rootWithChild serves ses_root (active) and its child ses_child, and runs one scan.
func rootWithChild(t *testing.T) (*fakeOC, *discoverer, *registry.Registry) {
	t.Helper()
	f := newFakeOC()
	f.add("ses_root", "", "Root")
	f.add("ses_child", "ses_root", "Survey home dir")
	f.setActive("ses_root")
	d, reg := startFake(t, f)
	if err := d.ScanOnce(context.Background()); err != nil {
		t.Fatalf("ScanOnce: %v", err)
	}
	return f, d, reg
}

func TestActiveChildShowsInRootSubagents(t *testing.T) {
	f, d, reg := rootWithChild(t)
	f.setActive("ses_root", "ses_child")
	if err := d.ScanOnce(context.Background()); err != nil {
		t.Fatalf("ScanOnce: %v", err)
	}
	subs := sessionOf(t, reg, "ses_root").Subagents
	if len(subs) != 1 || subs[0].ID != "ses_child" || subs[0].Desc != "Survey home dir" {
		t.Fatalf("root subagents = %+v", subs)
	}
}

func TestChildExecutionEndsRemovesSubagent(t *testing.T) {
	_, d, reg := rootWithChild(t)
	d.applyEvent(frame("session.execution.started", `{"sessionID":"ses_child"}`))
	if ids := subagentIDs(t, reg, "ses_root"); len(ids) != 1 {
		t.Fatalf("after start: subagents = %v", ids)
	}
	d.applyEvent(frame("session.execution.succeeded", `{"sessionID":"ses_child"}`))
	if ids := subagentIDs(t, reg, "ses_root"); len(ids) != 0 {
		t.Fatalf("after end: subagents = %v", ids)
	}
}

func TestChildLeavesActiveRemovesSubagent(t *testing.T) {
	f, d, reg := rootWithChild(t)
	f.setActive("ses_root", "ses_child")
	_ = d.ScanOnce(context.Background())
	if ids := subagentIDs(t, reg, "ses_root"); len(ids) != 1 {
		t.Fatalf("while active: subagents = %v", ids)
	}
	f.setActive("ses_root")
	_ = d.ScanOnce(context.Background())
	if ids := subagentIDs(t, reg, "ses_root"); len(ids) != 0 {
		t.Fatalf("subagents = %v, want empty", ids)
	}
}

func TestChildDeletedRemovesSubagent(t *testing.T) {
	_, d, reg := rootWithChild(t)
	d.applyEvent(frame("session.execution.started", `{"sessionID":"ses_child"}`))
	if ids := subagentIDs(t, reg, "ses_root"); len(ids) != 1 {
		t.Fatalf("after start: subagents = %v", ids)
	}
	d.applyEvent(frame("session.deleted", `{"sessionID":"ses_child"}`))
	if ids := subagentIDs(t, reg, "ses_root"); len(ids) != 0 {
		t.Fatalf("subagents = %v, want empty", ids)
	}
	if ids := agentIDs(reg); len(ids) != 1 || ids[0] != "ses_root" {
		t.Fatalf("registry = %v, want root untouched", ids)
	}
}

func TestChildActivityDoesNotResurrectDismissedRoot(t *testing.T) {
	f, d, reg := rootWithChild(t)
	f.setActive()
	a := &ocAdapter{disc: d}
	if err := a.Dismiss(context.Background(), session.Session{Agent: Agent, AgentSessionID: "ses_root"}); err != nil {
		t.Fatalf("Dismiss: %v", err)
	}
	d.applyEvent(frame("session.execution.started", `{"sessionID":"ses_child"}`))
	if ids := agentIDs(reg); len(ids) != 0 {
		t.Fatalf("registry = %v, want empty", ids)
	}
}

func TestChipPublishedWhenRootTrackedAfterChild(t *testing.T) {
	f := newFakeOC()
	f.add("ses_root", "", "Root")
	f.add("ses_child", "ses_root", "Survey home dir")
	d, reg := startFake(t, f)
	d.learnSession(ocSession{ID: "ses_child", ParentID: "ses_root", Title: "Survey home dir"})
	d.setChildRunning("ses_child", true) // root not tracked yet

	d.upsert("ses_root", session.StatusWorking, nil)
	if ids := subagentIDs(t, reg, "ses_root"); len(ids) != 1 || ids[0] != "ses_child" {
		t.Fatalf("subagents = %v, want ses_child once the root is tracked", ids)
	}
}

func TestGrandchildMovesToTopRootChip(t *testing.T) {
	_, d, reg := rootWithChild(t)
	d.learnSession(ocSession{ID: "ses_g", ParentID: "ses_mid", Title: "G"})
	d.setChildRunning("ses_g", true) // ses_mid -> ses_root not known yet
	d.learnSession(ocSession{ID: "ses_mid", ParentID: "ses_root", Title: "Mid"})

	d.setChildRunning("ses_g", true)
	if ids := subagentIDs(t, reg, "ses_root"); len(ids) != 1 || ids[0] != "ses_g" {
		t.Fatalf("subagents = %v, want ses_g on the top root", ids)
	}
	d.setChildRunning("ses_g", false)
	if ids := subagentIDs(t, reg, "ses_root"); len(ids) != 0 {
		t.Fatalf("subagents = %v, want empty", ids)
	}
	d.mu.Lock()
	n := len(d.running)
	d.mu.Unlock()
	if n != 0 {
		t.Fatalf("running = %d roots, want no leftover entries", n)
	}
}

func TestDeletedMiddleChildLeavesNoGhostChip(t *testing.T) {
	_, d, reg := rootWithChild(t)
	d.learnSession(ocSession{ID: "ses_g", ParentID: "ses_child", Title: "G"})
	d.setChildRunning("ses_g", true)
	d.applyEvent(frame("session.deleted", `{"sessionID":"ses_child"}`))

	d.setChildRunning("ses_g", false)
	if ids := subagentIDs(t, reg, "ses_root"); len(ids) != 0 {
		t.Fatalf("subagents = %v, want no ghost entry", ids)
	}
}

func TestSiblingStartsWhileChildPromptOpen(t *testing.T) {
	f, d, reg := rootWithChild(t)
	f.add("ses_b", "ses_root", "Sibling")
	d.learnSession(ocSession{ID: "ses_b", ParentID: "ses_root", Title: "Sibling"})
	d.applyEvent(permAsked("ses_child", "perm_c"))

	d.applyEvent(frame("session.execution.started", `{"sessionID":"ses_b"}`))
	ids := subagentIDs(t, reg, "ses_root")
	if len(ids) != 2 {
		t.Fatalf("subagents = %v, want ses_child and ses_b", ids)
	}
}

func (f *fakeOC) drop(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.sessions, id)
	for i, o := range f.order {
		if o == id {
			f.order = append(f.order[:i], f.order[i+1:]...)
			break
		}
	}
}

func TestChipDescFollowsLateTitle(t *testing.T) {
	_, d, reg := rootWithChild(t)
	d.mu.Lock()
	delete(d.titles, "ses_child") // title not known when the child starts
	d.mu.Unlock()
	d.setChildRunning("ses_child", true)

	d.applyEvent(frame("session.updated", `{"info":{"id":"ses_child","parentID":"ses_root","title":"Late title"}}`))
	subs := sessionOf(t, reg, "ses_root").Subagents
	if len(subs) != 1 || subs[0].Desc != "Late title" {
		t.Fatalf("root subagents = %+v, want Desc from the late title", subs)
	}
}

func TestDeletedMiddleChildKeepsGrandchildOnRoot(t *testing.T) {
	f, d, reg := rootWithChild(t)
	f.add("ses_g", "ses_child", "G")
	d.learnSession(ocSession{ID: "ses_g", ParentID: "ses_child", Title: "G"})
	d.applyEvent(frame("session.deleted", `{"sessionID":"ses_child"}`))

	d.applyEvent(permAsked("ses_g", "perm_g"))
	if ids := agentIDs(reg); len(ids) != 1 || ids[0] != "ses_root" {
		t.Fatalf("registry = %v, want only ses_root", ids)
	}
	if ix := sessionOf(t, reg, "ses_root").Interaction; ix == nil || ix.RequestID != "perm_g" {
		t.Fatalf("root interaction = %+v, want the grandchild prompt", ix)
	}
}

func TestScanPrunesVanishedChildren(t *testing.T) {
	f, d, _ := rootWithChild(t)
	f.add("ses_busy", "ses_root", "Busy")
	f.setActive("ses_root", "ses_busy")
	_ = d.ScanOnce(context.Background())
	if !d.isChild("ses_child") || !d.isChild("ses_busy") {
		t.Fatal("children not learned")
	}

	f.drop("ses_child")
	f.drop("ses_busy") // still running: must be kept
	_ = d.ScanOnce(context.Background())
	if d.isChild("ses_child") {
		t.Fatal("a child gone from the session list must be pruned")
	}
	if !d.isChild("ses_busy") {
		t.Fatal("a running child must be kept")
	}
}

func TestPruneKeepsGrandchildOnRoot(t *testing.T) {
	f, d, reg := rootWithChild(t)
	f.add("ses_g", "ses_child", "G")
	f.setActive("ses_root", "ses_g")
	_ = d.ScanOnce(context.Background())

	f.drop("ses_child") // middle child gone from the list; its child still runs
	_ = d.ScanOnce(context.Background())
	if d.isChild("ses_child") {
		t.Fatal("the vanished middle child must be pruned")
	}
	if got := d.rootOf("ses_g"); got != "ses_root" {
		t.Fatalf("rootOf(ses_g) = %q, want ses_root", got)
	}
	d.applyEvent(permAsked("ses_g", "perm_g"))
	if ids := agentIDs(reg); len(ids) != 1 || ids[0] != "ses_root" {
		t.Fatalf("registry = %v, want the grandchild prompt on ses_root only", ids)
	}
}

func TestConcurrentSiblingsAllShowInChip(t *testing.T) {
	for iter := 0; iter < 200; iter++ {
		_, d, reg := rootWithChild(t)
		const n = 8
		for i := 0; i < n; i++ {
			d.learnLink(ocSession{ID: fmt.Sprintf("ses_s%d", i), ParentID: "ses_root"})
		}
		var wg sync.WaitGroup
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				d.setChildRunning(fmt.Sprintf("ses_s%d", i), true)
			}(i)
		}
		wg.Wait()
		if ids := subagentIDs(t, reg, "ses_root"); len(ids) != n {
			t.Fatalf("iteration %d: subagents = %v, want all %d siblings", iter, ids, n)
		}
	}
}

func TestChildTurnEndKeepsItRunningWhilePromptOpen(t *testing.T) {
	_, d, reg := rootWithChild(t)
	d.applyEvent(permAsked("ses_child", "perm_c"))
	d.applyEvent(frame("session.execution.succeeded", `{"sessionID":"ses_child"}`))
	if ids := subagentIDs(t, reg, "ses_root"); len(ids) != 1 {
		t.Fatalf("subagents = %v, want the prompting child kept", ids)
	}
}
