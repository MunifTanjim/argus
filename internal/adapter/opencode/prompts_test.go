package opencode

import (
	"context"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/session"
)

func permAsked(sessionID, id string) sseFrame {
	return frame("permission.asked", `{"id":"`+id+`","sessionID":"`+sessionID+`","action":"bash"}`)
}

func respondRoot(d *discoverer, p api.RespondParams) error {
	a := &ocAdapter{disc: d}
	return a.Respond(context.Background(), session.Session{Agent: Agent, AgentSessionID: "ses_root"}, p)
}

func TestChildPermissionShowsOnRoot(t *testing.T) {
	_, d, reg := rootWithChild(t)
	d.applyEvent(permAsked("ses_child", "perm_1"))

	root := sessionOf(t, reg, "ses_root")
	ix := root.Interaction
	if root.Status != session.StatusAwaitingInput || ix == nil || ix.Kind != session.InteractionPermission {
		t.Fatalf("root = %s %+v, want awaiting a permission", root.Status, ix)
	}
	if ix.RequestID != "perm_1" || ix.Title != "Subagent · Survey home dir" {
		t.Fatalf("interaction = %+v", ix)
	}
	if ids := agentIDs(reg); len(ids) != 1 {
		t.Fatalf("registry = %v, want only the root", ids)
	}
}

func TestChildFormShowsOnRoot(t *testing.T) {
	_, d, reg := rootWithChild(t)
	d.applyEvent(frame("form.created", `{"id":"frm_1","sessionID":"ses_child","title":"Pick","fields":[{"key":"k","title":"Which?","type":"select","options":[{"value":"a","label":"A"}]}]}`))

	ix := sessionOf(t, reg, "ses_root").Interaction
	if ix == nil || ix.Kind != session.InteractionQuestion || ix.RequestID != "frm_1" || ix.Title != "Subagent · Survey home dir" {
		t.Fatalf("interaction = %+v", ix)
	}
}

func TestRespondRoutesToChildSession(t *testing.T) {
	f, d, _ := rootWithChild(t)
	d.applyEvent(permAsked("ses_child", "perm_1"))

	if err := respondRoot(d, api.RespondParams{RequestID: "perm_1", Behavior: "allow"}); err != nil {
		t.Fatalf("Respond: %v", err)
	}
	if got := f.postedPaths(); len(got) != 1 || got[0] != "/api/session/ses_child/permission/perm_1/reply" {
		t.Fatalf("posts = %v", got)
	}
}

func TestPromptQueueShowsOldestFirst(t *testing.T) {
	_, d, reg := rootWithChild(t)
	d.applyEvent(permAsked("ses_root", "perm_r"))
	d.applyEvent(permAsked("ses_child", "perm_c"))

	if ix := sessionOf(t, reg, "ses_root").Interaction; ix == nil || ix.RequestID != "perm_r" || ix.Title != "" {
		t.Fatalf("first shown = %+v, want perm_r with no subagent title", ix)
	}
	if err := respondRoot(d, api.RespondParams{RequestID: "perm_r", Behavior: "allow"}); err != nil {
		t.Fatalf("Respond: %v", err)
	}
	if ix := sessionOf(t, reg, "ses_root").Interaction; ix == nil || ix.RequestID != "perm_c" {
		t.Fatalf("next shown = %+v, want perm_c", ix)
	}
}

func TestRespondWithoutRequestIDAnswersOldest(t *testing.T) {
	f, d, _ := rootWithChild(t)
	d.applyEvent(permAsked("ses_child", "perm_c"))
	d.applyEvent(permAsked("ses_root", "perm_r"))

	if err := respondRoot(d, api.RespondParams{Behavior: "allow"}); err != nil {
		t.Fatalf("Respond: %v", err)
	}
	if got := f.postedPaths(); len(got) != 1 || got[0] != "/api/session/ses_child/permission/perm_c/reply" {
		t.Fatalf("posts = %v, want the oldest (child) prompt answered", got)
	}
}

func TestRespondUnknownRequestIDErrors(t *testing.T) {
	f, d, _ := rootWithChild(t)
	d.applyEvent(permAsked("ses_child", "perm_c"))

	if err := respondRoot(d, api.RespondParams{RequestID: "nope", Behavior: "allow"}); err == nil {
		t.Fatal("Respond with an unknown request id must fail")
	}
	if got := f.postedPaths(); len(got) != 0 {
		t.Fatalf("posts = %v, want none", got)
	}
}

func TestRootWorkingAfterChildPromptReply(t *testing.T) {
	_, d, reg := rootWithChild(t)
	d.applyEvent(frame("session.execution.started", `{"sessionID":"ses_child"}`))
	d.applyEvent(permAsked("ses_child", "perm_c"))
	d.applyEvent(frame("permission.replied", `{"sessionID":"ses_child"}`))

	root := sessionOf(t, reg, "ses_root")
	if root.Status != session.StatusWorking || root.Interaction != nil {
		t.Fatalf("root = %s %+v, want Working with no interaction", root.Status, root.Interaction)
	}
	if ids := subagentIDs(t, reg, "ses_root"); len(ids) != 1 {
		t.Fatalf("subagents = %v, want the child still running", ids)
	}
}

func TestScanDropsChildPromptAnsweredElsewhere(t *testing.T) {
	f, d, reg := rootWithChild(t)
	f.setActive("ses_root", "ses_child")
	f.perms["ses_child"] = `[{"id":"perm_c","action":"bash"}]`
	_ = d.ScanOnce(context.Background())
	if ix := sessionOf(t, reg, "ses_root").Interaction; ix == nil || ix.RequestID != "perm_c" {
		t.Fatalf("backfilled = %+v, want perm_c on the root", ix)
	}

	f.mu.Lock()
	delete(f.perms, "ses_child")
	f.mu.Unlock()
	_ = d.ScanOnce(context.Background())
	if ix := sessionOf(t, reg, "ses_root").Interaction; ix != nil && ix.Kind == session.InteractionPermission {
		t.Fatalf("root still shows %+v after the prompt was answered elsewhere", ix)
	}
}

func TestRootWithChildFormDoesNotAgeOut(t *testing.T) {
	_, d, reg := rootWithChild(t)
	d.applyEvent(frame("form.created", `{"id":"frm_1","sessionID":"ses_child","title":"Pick","fields":[{"key":"k","title":"Which?","type":"select","options":[{"value":"a","label":"A"}]}]}`))
	d.mu.Lock()
	d.presence["ses_root"].lastActivity = time.Now().Add(-2 * sessionIdleTTL)
	d.mu.Unlock()

	d.sweepIdle()
	if ids := agentIDs(reg); len(ids) != 1 {
		t.Fatalf("registry = %v, want the root kept while a child form waits", ids)
	}
}

func TestChildPromptSurfacesDismissedRoot(t *testing.T) {
	f, d, reg := rootWithChild(t)
	f.setActive()
	a := &ocAdapter{disc: d}
	if err := a.Dismiss(context.Background(), session.Session{Agent: Agent, AgentSessionID: "ses_root"}); err != nil {
		t.Fatalf("Dismiss: %v", err)
	}
	d.applyEvent(permAsked("ses_child", "perm_c"))
	if ix := sessionOf(t, reg, "ses_root").Interaction; ix == nil || ix.RequestID != "perm_c" {
		t.Fatalf("root interaction = %+v, want the child prompt", ix)
	}
}

func TestLateParentMovesPromptToRoot(t *testing.T) {
	f, d, reg := rootWithChild(t)
	f.mu.Lock()
	f.failGet["ses_child"] = true
	f.mu.Unlock()
	d.mu.Lock()
	delete(d.parents, "ses_child") // parent not known yet, as after a failed hydrate
	d.mu.Unlock()

	d.applyEvent(permAsked("ses_child", "perm_c"))
	d.applyEvent(frame("session.updated", `{"info":{"id":"ses_child","parentID":"ses_root","title":"Survey home dir"}}`))

	if ids := agentIDs(reg); len(ids) != 1 || ids[0] != "ses_root" {
		t.Fatalf("registry = %v, want only the root", ids)
	}
	ix := sessionOf(t, reg, "ses_root").Interaction
	if ix == nil || ix.RequestID != "perm_c" || ix.Title != "Subagent · Survey home dir" {
		t.Fatalf("root interaction = %+v, want the moved child prompt", ix)
	}
}

func TestRespondKeepsNewerPromptFromSameSession(t *testing.T) {
	f, d, reg := rootWithChild(t)
	d.applyEvent(permAsked("ses_child", "perm_1"))
	f.onPost = func() {
		// OpenCode answers perm_1 and the child asks again before respond returns.
		d.applyEvent(frame("permission.replied", `{"sessionID":"ses_child"}`))
		d.applyEvent(permAsked("ses_child", "perm_2"))
	}

	if err := respondRoot(d, api.RespondParams{RequestID: "perm_1", Behavior: "allow"}); err != nil {
		t.Fatalf("Respond: %v", err)
	}
	if ix := sessionOf(t, reg, "ses_root").Interaction; ix == nil || ix.RequestID != "perm_2" {
		t.Fatalf("root interaction = %+v, want perm_2 kept", ix)
	}
}

func TestRespondRefusesWhenRequestChanged(t *testing.T) {
	f, d, _ := rootWithChild(t)
	d.applyEvent(permAsked("ses_child", "perm_1"))
	d.mu.Lock()
	d.pendPerm["ses_child"] = "perm_2" // perm_1 answered elsewhere, perm_2 open, queue not yet updated
	d.mu.Unlock()

	if err := respondRoot(d, api.RespondParams{RequestID: "perm_1", Behavior: "allow"}); err == nil {
		t.Fatal("Respond must refuse: the claimed request is no longer the open one")
	}
	if got := f.postedPaths(); len(got) != 0 {
		t.Fatalf("posts = %v, want none", got)
	}
}

func TestRootExecutionEndKeepsChildPrompt(t *testing.T) {
	_, d, reg := rootWithChild(t)
	d.applyEvent(permAsked("ses_child", "perm_c"))
	d.applyEvent(frame("session.execution.succeeded", `{"sessionID":"ses_root"}`))

	if ix := sessionOf(t, reg, "ses_root").Interaction; ix == nil || ix.RequestID != "perm_c" {
		t.Fatalf("root interaction = %+v, want the open child prompt", ix)
	}
}

func TestPromptFromUnknownChildDoesNotDeadlock(t *testing.T) {
	f := newFakeOC()
	f.add("ses_root", "", "Root")
	f.add("ses_child", "ses_root", "Survey home dir")
	d, reg := startFake(t, f)

	done := make(chan struct{})
	go func() {
		defer close(done)
		d.applyEvent(permAsked("ses_child", "perm_c")) // first event argus sees for the child
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("permission.asked from an unknown child deadlocked")
	}
	ix := sessionOf(t, reg, "ses_root").Interaction
	if ix == nil || ix.RequestID != "perm_c" || ix.Title != "Subagent · Survey home dir" {
		t.Fatalf("root interaction = %+v, want the child prompt", ix)
	}
	if ids := agentIDs(reg); len(ids) != 1 {
		t.Fatalf("registry = %v, want only the root", ids)
	}
}

func TestSelfParentSessionDoesNotLoop(t *testing.T) {
	f := newFakeOC()
	f.add("ses_x", "ses_x", "Self")
	d, _ := startFake(t, f)

	done := make(chan struct{})
	go func() {
		defer close(done)
		d.applyEvent(permAsked("ses_x", "perm_x"))
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("a session that names itself as parent looped")
	}
}
