package node

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/adapters"
	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/db"
	"github.com/MunifTanjim/argus/internal/orch"
	"github.com/MunifTanjim/argus/internal/procwalk"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/tmux"
	"github.com/MunifTanjim/argus/internal/transcript"
	"github.com/google/uuid"
)

func TestLastAssistantText(t *testing.T) {
	e := func(k transcript.EntryKind, text string) transcript.Entry {
		return transcript.Entry{Kind: k, Text: text}
	}
	cases := []struct {
		name    string
		entries []transcript.Entry
		want    string
	}{
		{"after last user", []transcript.Entry{
			e(transcript.EntryUser, "q1"), e(transcript.EntryText, "a1"), e(transcript.EntryUser, "q2"),
			e(transcript.EntryTool, ""), e(transcript.EntryText, "a2"), e(transcript.EntryText, "a3"),
		}, "a2\n\na3"},
		{"no user entry", []transcript.Entry{e(transcript.EntryText, "a"), e(transcript.EntryText, "b")}, "a\n\nb"},
		{"no text", []transcript.Entry{e(transcript.EntryUser, "q")}, ""},
	}
	for _, c := range cases {
		if got := lastAssistantText(c.entries); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func homeNode() *Node {
	d := callerNode()
	d.SetIdentity("home", "")
	d.reg.ApplyHook(registry.HookUpdate{
		Agent: "claude", Server: session.TmuxServerArgus, PaneID: "%3", Status: session.StatusIdle,
	})
	return d
}

func TestAgentWhoamiNeedsCaller(t *testing.T) {
	d := homeNode()
	params, _ := json.Marshal(api.CallerParams{Caller: api.CallerInfo{PID: 5}})
	_, err := d.handleOrchSessionCurrent(t.Context(), params)
	var rpcErr *api.RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != api.CodeNoCaller {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(rpcErr.Message, "not running inside an argus agent session") {
		t.Fatalf("message = %q", rpcErr.Message)
	}
}

func TestAgentShowDisabledWithoutOrch(t *testing.T) {
	d := homeNode()
	params, _ := json.Marshal(api.OrchTargetParams{SessionID: "home:argus:%3"})
	_, err := d.handleOrchSessionGet(t.Context(), params)
	if err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("err = %v", err)
	}
}

func TestAgentShowReturnsAllQueued(t *testing.T) {
	d, store := orchNode(t)
	d.SetIdentity("home", "")
	hookSession(d, "%3", "c1")
	for range 2 {
		if _, err := store.Insert(t.Context(), api.Message{
			Kind: api.MessageText, From: api.Actor{Node: "home", Key: api.ActorOwner},
			To: api.Actor{Node: "home", Key: "claude:c1"}, Body: "hi", State: api.MessageQueued,
		}); err != nil {
			t.Fatal(err)
		}
	}
	params, _ := json.Marshal(api.OrchTargetParams{SessionID: "home:claude:c1"})
	out, err := d.handleOrchSessionGet(t.Context(), params)
	if err != nil {
		t.Fatal(err)
	}
	res := out.(api.OrchGetResult)
	if len(res.Queued) != 2 || res.Session.ID != "home:claude:c1" {
		t.Fatalf("got %+v", res)
	}
}

func spawnNode(t *testing.T, withCaller bool) (*Node, *fakeSpawner, api.CallerInfo) {
	t.Helper()
	d, _ := orchNode(t)
	d.SetIdentity("home", "")
	fs := &fakeSpawner{id: "ses_x"}
	d.adapters["fake"] = fs
	d.adapterList = adapters.All()
	args := "zsh"
	if withCaller {
		args = "/usr/local/bin/claude"
	}
	table := procwalk.Table{
		1:   {PID: 1, PPID: 0, Args: "/sbin/launchd"},
		100: {PID: 100, PPID: 1, Args: args},
		120: {PID: 120, PPID: 100, Args: "argus session spawn"},
	}
	d.procTable = func(context.Context) (procwalk.Table, error) { return table, nil }
	d.addAgentSession("claude", "p1")
	env := map[string]string{}
	if withCaller {
		env = map[string]string{"CLAUDE_PID": "100", "CLAUDE_CODE_SESSION_ID": "p1"}
	}
	return d, fs, api.CallerInfo{PID: 120, Env: env}
}

func TestAgentSpawnLinksParentAndTask(t *testing.T) {
	d, fs, caller := spawnNode(t, true)
	params, _ := json.Marshal(api.OrchSpawnParams{Caller: caller, Agent: "fake", Cwd: t.TempDir(), Prompt: "build it"})
	out, err := d.handleOrchSessionSpawn(t.Context(), params)
	if err != nil {
		t.Fatal(err)
	}
	res := out.(api.OrchSpawnResult)
	if res.SessionID != "home:fake:ses_x" || !strings.HasPrefix(res.TaskID, "home:m-") {
		t.Fatalf("got %+v", res)
	}
	if !strings.Contains(fs.gotPrompt, "build it") || !strings.Contains(fs.gotPrompt, `id="`+res.TaskID+`" kind="task"`) {
		t.Fatalf("prompt = %q", fs.gotPrompt)
	}
	link, ok, err := d.orch.Link(t.Context(), api.Actor{Node: d.id, Key: "fake:ses_x"})
	if err != nil || !ok || link.Parent.Key != "claude:p1" || link.TaskID != res.TaskID {
		t.Fatalf("link = %+v ok=%v err=%v", link, ok, err)
	}
	m, ok, err := d.orch.Get(t.Context(), res.TaskID)
	if err != nil || !ok || m.State != api.MessageDelivered || m.To.Key != "fake:ses_x" || m.Kind != api.MessageTask {
		t.Fatalf("message = %+v ok=%v err=%v", m, ok, err)
	}
}

func TestAgentSpawnWithoutPromptHasNoTask(t *testing.T) {
	d, _, caller := spawnNode(t, true)
	params, _ := json.Marshal(api.OrchSpawnParams{Caller: caller, Agent: "fake", Cwd: t.TempDir()})
	out, err := d.handleOrchSessionSpawn(t.Context(), params)
	if err != nil {
		t.Fatal(err)
	}
	if res := out.(api.OrchSpawnResult); res.TaskID != "" {
		t.Fatalf("task id = %q", res.TaskID)
	}
	link, ok, err := d.orch.Link(t.Context(), api.Actor{Node: d.id, Key: "fake:ses_x"})
	if err != nil || !ok || link.TaskID != "" {
		t.Fatalf("link = %+v ok=%v err=%v", link, ok, err)
	}
}

func TestAgentSpawnNeedsCaller(t *testing.T) {
	d, fs, caller := spawnNode(t, false)
	params, _ := json.Marshal(api.OrchSpawnParams{Caller: caller, Agent: "fake", Cwd: t.TempDir(), Prompt: "x"})
	_, err := d.handleOrchSessionSpawn(t.Context(), params)
	if rpcErr, ok := errors.AsType[*api.RPCError](err); !ok || rpcErr.Code != api.CodeNoCaller {
		t.Fatalf("err = %v", err)
	}
	if fs.gotCwd != "" {
		t.Fatal("spawner was called")
	}
}

func TestAgentSpawnRequiresAbsoluteCwd(t *testing.T) {
	d, fs, caller := spawnNode(t, true)
	params, _ := json.Marshal(api.OrchSpawnParams{Caller: caller, Agent: "fake", Cwd: "rel/dir"})
	if _, err := d.handleOrchSessionSpawn(t.Context(), params); err == nil || !strings.Contains(err.Error(), "cwd") {
		t.Fatalf("err = %v", err)
	}
	if fs.gotCwd != "" {
		t.Fatal("spawner was called")
	}
}

func TestAgentSpawnFailureLeavesNoLink(t *testing.T) {
	d, fs, caller := spawnNode(t, true)
	fs.err = errors.New("boom")
	params, _ := json.Marshal(api.OrchSpawnParams{Caller: caller, Agent: "fake", Cwd: t.TempDir(), Prompt: "x"})
	if _, err := d.handleOrchSessionSpawn(t.Context(), params); err == nil {
		t.Fatal("expected error")
	}
	links, err := d.orch.Links(t.Context())
	if err != nil || len(links) != 0 {
		t.Fatalf("links = %+v err=%v", links, err)
	}
}

type dismissSpawner struct {
	*fakeSpawner
	dismissed []string
}

func (f *dismissSpawner) Dismiss(_ context.Context, s session.Session) error {
	f.dismissed = append(f.dismissed, s.AgentSessionID)
	return nil
}

func TestAgentSpawnKillsChildWhenLinkFails(t *testing.T) {
	d, fs, caller := spawnNode(t, true)
	ds := &dismissSpawner{fakeSpawner: fs}
	d.adapters["fake"] = ds
	sqlDB, err := db.Open(t.TempDir() + "/broken.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	if _, err := sqlDB.Exec("CREATE TRIGGER no_link BEFORE INSERT ON orch_link BEGIN SELECT RAISE(ABORT, 'boom'); END"); err != nil {
		t.Fatal(err)
	}
	d.orch = orch.NewStore(sqlDB, time.Now)
	params, _ := json.Marshal(api.OrchSpawnParams{Caller: caller, Agent: "fake", Cwd: t.TempDir(), Prompt: "x"})
	if _, err := d.handleOrchSessionSpawn(t.Context(), params); err == nil {
		t.Fatal("expected error")
	}
	if len(ds.dismissed) != 1 || ds.dismissed[0] != "ses_x" {
		t.Fatalf("dismissed = %v, want the spawned child", ds.dismissed)
	}
}

func fakePaneSpawn(d *Node, onSpawn func()) *string {
	var preset string
	d.spawnFn = func(_ context.Context, _ api.SpawnParams, presetID string) (api.SpawnResult, error) {
		preset = presetID
		if onSpawn != nil {
			onSpawn()
		}
		return api.SpawnResult{SessionID: "argus:%9", PaneID: "%9"}, nil
	}
	return &preset
}

func assertChildKey(t *testing.T, d *Node, key, taskID string) {
	t.Helper()
	link, ok, err := d.orch.Link(t.Context(), api.Actor{Node: d.id, Key: key})
	if err != nil || !ok || link.Parent.Key != "claude:p1" || link.TaskID != taskID {
		t.Fatalf("link = %+v ok=%v err=%v", link, ok, err)
	}
	m, ok, err := d.orch.Get(t.Context(), taskID)
	if err != nil || !ok || m.To.Key != key {
		t.Fatalf("message = %+v ok=%v err=%v", m, ok, err)
	}
}

func TestAgentSpawnPresetsClaudeSessionID(t *testing.T) {
	d, _, caller := spawnNode(t, true)
	preset := fakePaneSpawn(d, nil)
	params, _ := json.Marshal(api.OrchSpawnParams{Caller: caller, Agent: "claude", Cwd: t.TempDir(), Prompt: "go"})
	out, err := d.handleOrchSessionSpawn(t.Context(), params)
	if err != nil {
		t.Fatal(err)
	}
	res := out.(api.OrchSpawnResult)
	if _, err := uuid.Parse(*preset); err != nil {
		t.Fatalf("preset = %q: %v", *preset, err)
	}
	if res.SessionID != "home:claude:"+*preset {
		t.Fatalf("session id = %q", res.SessionID)
	}
	assertChildKey(t, d, "claude:"+*preset, res.TaskID)
}

func TestAgentSpawnRejectsUnorchestratedAgent(t *testing.T) {
	d, _, caller := spawnNode(t, true)
	spawned := false
	fakePaneSpawn(d, func() { spawned = true })
	params, _ := json.Marshal(api.OrchSpawnParams{Caller: caller, Agent: "antigravity", Cwd: t.TempDir(), Prompt: "go"})
	_, err := d.handleOrchSessionSpawn(t.Context(), params)
	if err == nil || err.Error() != "antigravity does not support agent sessions" {
		t.Fatalf("err = %v", err)
	}
	if spawned {
		t.Fatal("spawner was called")
	}
}

func killNode(t *testing.T) (*Node, *fakeDismisser, api.CallerInfo) {
	t.Helper()
	d, _, caller := spawnNode(t, true)
	fd := &fakeDismisser{}
	d.adapters["claude"] = fd
	d.addAgentSession("claude", "p2")
	if err := d.orch.PutLink(t.Context(), api.Link{
		Child:  api.Actor{Node: "home", Key: "claude:p2"},
		Parent: api.Actor{Node: "home", Key: "claude:p1"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.orch.Insert(t.Context(), api.Message{
		ID: "m-00000001", Kind: api.MessageText, From: api.Actor{Node: "home", Key: api.ActorOwner},
		To: api.Actor{Node: "home", Key: "claude:p2"}, Body: "hi", State: api.MessageQueued,
	}); err != nil {
		t.Fatal(err)
	}
	return d, fd, caller
}

func assertEnded(t *testing.T, d *Node, by string) {
	t.Helper()
	link, ok, err := d.orch.Link(t.Context(), api.Actor{Node: d.id, Key: "claude:p2"})
	if err != nil || !ok || link.EndedBy != by {
		t.Fatalf("link = %+v ok=%v err=%v", link, ok, err)
	}
	m, ok, err := d.orch.Get(t.Context(), "m-00000001")
	if err != nil || !ok || m.State != api.MessageFailed {
		t.Fatalf("message = %+v ok=%v err=%v", m, ok, err)
	}
}

func TestAgentKillByParent(t *testing.T) {
	d, fd, caller := killNode(t)
	params, _ := json.Marshal(api.OrchTargetParams{Caller: caller, SessionID: "home:claude:p2"})
	if _, err := d.handleOrchSessionKill(t.Context(), params); err != nil {
		t.Fatal(err)
	}
	if !fd.called {
		t.Fatal("dismiss not called")
	}
	assertEnded(t, d, "parent")
}

func TestAgentKillBySelf(t *testing.T) {
	d, fd, caller := killNode(t)
	table := procwalk.Table{
		1:   {PID: 1, PPID: 0, Args: "/sbin/launchd"},
		200: {PID: 200, PPID: 1, Args: "/usr/local/bin/claude"},
		220: {PID: 220, PPID: 200, Args: "argus session kill"},
	}
	d.procTable = func(context.Context) (procwalk.Table, error) { return table, nil }
	caller = api.CallerInfo{PID: 220, Env: map[string]string{"CLAUDE_PID": "200", "CLAUDE_CODE_SESSION_ID": "p2"}}
	params, _ := json.Marshal(api.OrchTargetParams{Caller: caller, SessionID: "home:claude:p2"})
	if _, err := d.handleOrchSessionKill(t.Context(), params); err != nil {
		t.Fatal(err)
	}
	if !fd.called {
		t.Fatal("dismiss not called")
	}
	assertEnded(t, d, "self")
}

func TestAgentKillByOtherFails(t *testing.T) {
	d, fd, caller := killNode(t)
	d.addAgentSession("claude", "p3")
	params, _ := json.Marshal(api.OrchTargetParams{Caller: caller, SessionID: "home:claude:p3"})
	_, err := d.handleOrchSessionKill(t.Context(), params)
	if err == nil || !strings.Contains(err.Error(), "only the parent of home:claude:p3") {
		t.Fatalf("err = %v", err)
	}
	if fd.called {
		t.Fatal("dismiss called")
	}
}

// noCaller makes d see no agent process above the caller it returns.
func noCaller(d *Node) api.CallerInfo {
	table := procwalk.Table{
		1:   {PID: 1, PPID: 0, Args: "/sbin/launchd"},
		100: {PID: 100, PPID: 1, Args: "zsh"},
		120: {PID: 120, PPID: 100, Args: "argus session"},
	}
	d.procTable = func(context.Context) (procwalk.Table, error) { return table, nil }
	return api.CallerInfo{PID: 120, Env: map[string]string{}}
}

func assertNoCaller(t *testing.T, err error) {
	t.Helper()
	if rpcErr, ok := errors.AsType[*api.RPCError](err); !ok || rpcErr.Code != api.CodeNoCaller {
		t.Fatalf("err = %v", err)
	}
}

func TestAgentKillNeedsCaller(t *testing.T) {
	d, fd, _ := killNode(t)
	params, _ := json.Marshal(api.OrchTargetParams{Caller: noCaller(d), SessionID: "home:claude:p2"})
	_, err := d.handleOrchSessionKill(t.Context(), params)
	assertNoCaller(t, err)
	if fd.called {
		t.Fatal("dismiss called")
	}
	if link, _, _ := d.orch.Link(t.Context(), api.Actor{Node: d.id, Key: "claude:p2"}); link.EndedBy != "" {
		t.Fatalf("link ended by %q", link.EndedBy)
	}
}

func TestAgentSendNeedsCaller(t *testing.T) {
	d, _, _ := spawnNode(t, true)
	d.addAgentSession("claude", "p2")
	params, _ := json.Marshal(api.OrchSendParams{Caller: noCaller(d), SessionID: "home:claude:p2", Text: "hi"})
	_, err := d.handleOrchMessageSend(t.Context(), params)
	assertNoCaller(t, err)
	if ms, err := d.orch.List(t.Context(), 10); err != nil || len(ms) != 0 {
		t.Fatalf("messages = %+v, err = %v", ms, err)
	}
}

func TestOwnerKillFailsQueued(t *testing.T) {
	d, fd, _ := killNode(t)
	params, _ := json.Marshal(api.SessionRef{SessionID: "default:%p2"})
	if _, err := d.handleSessionKill(t.Context(), params); err != nil {
		t.Fatal(err)
	}
	if !fd.called {
		t.Fatal("dismiss not called")
	}
	assertEnded(t, d, "owner")
}

func TestOwnerKillRecordsAfterCallerCancelled(t *testing.T) {
	d, _, _ := killNode(t)
	params, _ := json.Marshal(api.SessionRef{SessionID: "default:%p2"})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := d.handleSessionKill(ctx, params); err != nil {
		t.Fatal(err)
	}
	assertEnded(t, d, "owner")
}

func insertNotice(t *testing.T, d *Node, id string, state api.MessageState) {
	t.Helper()
	if _, err := d.orch.Insert(t.Context(), api.Message{
		ID: id, Kind: api.MessageInteraction, From: api.Actor{Node: "home", Key: api.ActorArgus},
		To: api.Actor{Node: "home", Key: "claude:p1"}, Child: &api.Actor{Node: "home", Key: "claude:p2"},
		Interaction: &session.Interaction{Kind: session.InteractionPermission}, Body: "asks", State: state,
	}); err != nil {
		t.Fatal(err)
	}
}

func messagesTo(t *testing.T, d *Node, key string) []api.Message {
	t.Helper()
	msgs, err := d.orch.List(t.Context(), 100)
	if err != nil {
		t.Fatal(err)
	}
	var out []api.Message
	for _, m := range msgs {
		if m.To.Key == key {
			out = append(out, m)
		}
	}
	return out
}

func TestOwnerKillWithdrawsQueuedNotice(t *testing.T) {
	d, _, _ := killNode(t)
	insertNotice(t, d, "m-0000000a", api.MessageQueued)
	params, _ := json.Marshal(api.SessionRef{SessionID: "default:%p2"})
	if _, err := d.handleSessionKill(t.Context(), params); err != nil {
		t.Fatal(err)
	}
	if st := msgState(t, d, "m-0000000a"); st != api.MessageWithdrawn {
		t.Fatalf("notice state = %s", st)
	}
	if got := messagesTo(t, d, "claude:p1"); len(got) != 1 {
		t.Fatalf("messages to the parent = %+v", got)
	}
}

func TestOwnerKillEndsDeliveredInteraction(t *testing.T) {
	d, _, _ := killNode(t)
	insertNotice(t, d, "m-0000000a", api.MessageDelivered)
	params, _ := json.Marshal(api.SessionRef{SessionID: "default:%p2"})
	if _, err := d.handleSessionKill(t.Context(), params); err != nil {
		t.Fatal(err)
	}
	if st := msgState(t, d, "m-0000000a"); st != api.MessageWithdrawn {
		t.Fatalf("notice state = %s", st)
	}
	var closed []api.Message
	for _, m := range messagesTo(t, d, "claude:p1") {
		if m.Kind == api.MessageInteractionEnded {
			closed = append(closed, m)
		}
	}
	want := "claude (home:claude:p2) was killed by owner; its interaction m-0000000a ended."
	if len(closed) != 1 || closed[0].Body != want || closed[0].State != api.MessageQueued {
		t.Fatalf("closed notices = %+v", closed)
	}
}

func TestMessageLookupBareLegacyID(t *testing.T) {
	d, store := orchNode(t)
	d.SetIdentity("home", "")
	ctx := context.Background()
	if _, err := store.Insert(ctx, api.Message{
		ID: "m-1a2b3c4d", Kind: api.MessageText, State: api.MessageQueued,
		From: api.Actor{Key: api.ActorOwner}, To: api.Actor{Key: "claude:a"}, Body: "hi",
	}); err != nil {
		t.Fatal(err)
	}
	m, ok, err := d.message(ctx, "m-1a2b3c4d")
	if err != nil || !ok || m.ID != "m-1a2b3c4d" {
		t.Fatalf("message: %+v ok=%v err=%v", m, ok, err)
	}
	if _, ok, _ := d.message(ctx, "other:m-1a2b3c4d"); ok {
		t.Fatal("foreign-qualified ID resolved")
	}
}

func replyNode(t *testing.T) (*Node, *sql.DB, session.Session, session.Session) {
	t.Helper()
	d, sqlDB := orchNodeDB(t, "home")
	d.adapterList = adapters.All()
	d.adapters["opencode"] = orchPrompter{&fakePrompter{}}
	return d, sqlDB, apiSession(d, "a", session.StatusIdle, nil), apiSession(d, "b", session.StatusIdle, nil)
}

func TestReplyToClosedMessageFails(t *testing.T) {
	d, _, a, b := replyNode(t)
	m, err := d.orch.Insert(t.Context(), api.Message{
		Kind: api.MessageText, From: d.actor(a), To: d.actor(b), Body: "q", State: api.MessageFailed,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.reply(t.Context(), d.localCallerRef(b), m.ID, "late"); err == nil {
		t.Fatal("a reply to a failed message succeeded")
	}
	if got, _, _ := d.orch.Get(t.Context(), m.ID); got.State != api.MessageFailed {
		t.Fatalf("state = %s, want failed", got.State)
	}
	if replies := messagesOf(t, d, api.MessageReply); len(replies) != 0 {
		t.Fatalf("stored replies %+v", replies)
	}
}

func TestReplyAndStateChangeAreAtomic(t *testing.T) {
	d, sqlDB, a, b := replyNode(t)
	m, err := d.orch.Insert(t.Context(), api.Message{
		Kind: api.MessageText, From: d.actor(a), To: d.actor(b), Body: "q", State: api.MessageDelivered,
	})
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, sqlDB, `CREATE TRIGGER no_replied BEFORE UPDATE ON orch_message
		WHEN NEW.state = 'replied' BEGIN SELECT RAISE(ABORT, 'boom'); END`)
	if _, err := d.reply(t.Context(), d.localCallerRef(b), m.ID, "done"); err == nil {
		t.Fatal("reply succeeded although marking the message replied failed")
	}
	if replies := messagesOf(t, d, api.MessageReply); len(replies) != 0 {
		t.Fatalf("a reply was stored without the state change: %+v", replies)
	}
}

func agentNode(t *testing.T) *Node {
	t.Helper()
	d, _ := orchNode(t)
	d.SetIdentity("home", "")
	d.markOrchSettled()
	return d
}

func isCode(err error, code int) bool {
	var rpcErr *api.RPCError
	return errors.As(err, &rpcErr) && rpcErr.Code == code
}

func mustList(t *testing.T, d *Node) []session.Session {
	t.Helper()
	out, err := d.handleOrchSessionList(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return out.(api.OrchListResult).Sessions
}

func TestAgentListUsesAgentIDs(t *testing.T) {
	d := agentNode(t)
	hookSession(d, "%3", "")
	d.addAgentSession("claude", "c1")
	list := mustList(t, d)
	if len(list) != 1 || list[0].ID != "home:claude:c1" {
		t.Fatalf("got %+v", list)
	}
}

func TestAgentTargetRejectsArgusIDs(t *testing.T) {
	d := agentNode(t)
	d.addAgentSession("claude", "c1")
	for _, id := range []string{"home:default:%c1", "default:%c1", "claude:c1", "home:claude:c2"} {
		if _, err := d.agentTarget(t.Context(), id); !isCode(err, api.CodeUnknownSession) {
			t.Errorf("agentTarget(%q) err = %v, want unknown session", id, err)
		}
	}
	if s, err := d.agentTarget(t.Context(), "home:claude:c1"); err != nil || s.AgentSessionID != "c1" {
		t.Fatalf("got %+v, %v", s, err)
	}
}

func TestAgentTargetForeignNode(t *testing.T) {
	d := agentNode(t)
	_, err := d.agentTarget(t.Context(), "other:claude:c1")
	if err == nil || !strings.Contains(err.Error(), "on node other, which is not connected") {
		t.Fatalf("err = %v", err)
	}
}

func TestAgentTargetBeforeSettleReturnsNotReady(t *testing.T) {
	d, _ := orchNode(t)
	d.SetIdentity("home", "")
	if _, err := d.agentTarget(t.Context(), "home:claude:nope"); !isCode(err, api.CodeNotReady) {
		t.Fatalf("before settle: err = %v", err)
	}
	d.markOrchSettled()
	if _, err := d.agentTarget(t.Context(), "home:claude:nope"); !isCode(err, api.CodeUnknownSession) {
		t.Fatalf("after settle: err = %v", err)
	}
}

func TestParentRefIsAgentID(t *testing.T) {
	d := agentNode(t)
	d.addAgentSession("claude", "p1")
	d.addAgentSession("claude", "c1")
	d.addAgentSession("claude", "c2")
	for _, l := range []api.Link{
		{Child: api.Actor{Node: "home", Key: "claude:c1"}, Parent: api.Actor{Node: "home", Key: "claude:p1"}},
		{Child: api.Actor{Node: "home", Key: "claude:c2"}, Parent: api.Actor{Node: "far", Key: "claude:p9"}},
	} {
		if err := d.orch.PutLink(t.Context(), l); err != nil {
			t.Fatal(err)
		}
	}
	parentOf := func(child string) *session.ParentRef {
		s, _ := d.reg.FindByAgentSession("claude", child)
		return d.agentView(s).Parent
	}
	if p := parentOf("c1"); p == nil || *p != (session.ParentRef{ID: "home:claude:p1"}) {
		t.Fatalf("local parent = %+v", p)
	}
	if p := parentOf("c2"); p == nil || *p != (session.ParentRef{ID: "far:claude:p9"}) {
		t.Fatalf("remote parent = %+v", p)
	}
	d.reg.ReconcileSessions("claude", nil)
	d.addAgentSession("claude", "c1")
	if p := parentOf("c1"); p == nil || *p != (session.ParentRef{ID: "home:claude:p1", Gone: true}) {
		t.Fatalf("gone parent = %+v", p)
	}
}

func TestTranscriptViewHasGroups(t *testing.T) {
	d, b := toolNode(t)
	d.adapters["codex"] = transcriptAdapter{Adapter: d.adapters["codex"], view: transcript.TranscriptView{Entries: []transcript.Entry{
		{ID: "0", Kind: transcript.EntryUser, Text: "go"},
		{ID: "1", Kind: transcript.EntryTool, ToolName: "Read", InputPreview: "a.go"},
		{ID: "2", Kind: transcript.EntryTool, ToolName: "Read", InputPreview: "b.go"},
	}}}
	s, _ := d.reg.ApplyHook(registry.HookUpdate{
		Agent: "codex", Server: session.TmuxServerDefault, PaneID: "%g1",
		AgentSessionID: "g1", Status: session.StatusIdle, TranscriptPath: "/g1.jsonl",
	})
	res, err := d.handleTranscriptView(context.Background(), mustJSON(api.TranscriptParams{SessionID: s.ID}))
	if err != nil {
		t.Fatal(err)
	}
	v := res.(transcript.TranscriptView)
	if v.Entries[1].Group != nil || v.Entries[2].Group == nil || v.Entries[2].Group.Count != 2 {
		t.Fatalf("entries = %+v", v.Entries)
	}

	var tr api.OrchTranscriptResult
	r := b.Call(t.Context(), "codex", "get_session_transcript", nil, json.RawMessage(`{"session_id":"home:codex:g1","last":2}`))
	if r.IsError || json.Unmarshal([]byte(r.Text), &tr) != nil {
		t.Fatalf("res = %+v", r)
	}
	if len(tr.Entries) != 2 || tr.Entries[0].Group != nil || tr.Entries[1].Group == nil || tr.Entries[1].Group.Count != 2 {
		t.Fatalf("orch transcript entries = %+v", tr.Entries)
	}
}

func sessionSpawn(t *testing.T, d *Node, p api.SpawnParams) api.SpawnResult {
	t.Helper()
	params, _ := json.Marshal(p)
	out, err := d.handleSessionSpawn(t.Context(), params)
	if err != nil {
		t.Fatal(err)
	}
	return out.(api.SpawnResult)
}

func TestSessionSpawnPresetsClaudeAgentID(t *testing.T) {
	d, _, _ := spawnNode(t, false)
	preset := fakePaneSpawn(d, nil)
	res := sessionSpawn(t, d, api.SpawnParams{Agent: "claude", Cwd: t.TempDir()})
	if _, err := uuid.Parse(*preset); err != nil {
		t.Fatalf("preset = %q: %v", *preset, err)
	}
	if res.AgentID != "home:claude:"+*preset {
		t.Fatalf("agent id = %q", res.AgentID)
	}
	// Before Claude reports its id, the pane lists under the preset one.
	d.reg.ReconcileSessions("claude", []registry.DiscoveredSession{{HasPane: true, Server: session.TmuxServerArgus, PaneID: "%9"}})
	if s, ok := d.reg.FindByAgentSession("claude", *preset); !ok || s.ID != "argus:%9" {
		t.Fatalf("FindByAgentSession = %+v, %v", s, ok)
	}
}

func TestSessionSpawnCommandHasNoPreset(t *testing.T) {
	d, _, _ := spawnNode(t, false)
	preset := fakePaneSpawn(d, nil)
	res := sessionSpawn(t, d, api.SpawnParams{Agent: "claude", Command: "claude --foo", Cwd: t.TempDir()})
	if *preset != "" || res.AgentID != "" {
		t.Fatalf("preset = %q, agent id = %q; want neither", *preset, res.AgentID)
	}
}

func TestSessionSpawnHeadlessAgentID(t *testing.T) {
	d, _, _ := spawnNode(t, false)
	res := sessionSpawn(t, d, api.SpawnParams{Agent: "fake", Cwd: t.TempDir()})
	if res.AgentID != "home:fake:ses_x" {
		t.Fatalf("agent id = %q", res.AgentID)
	}
}

// An agent process whose session the registry does not hold is still an
// agent: it must never read as a process outside any agent session.
func TestOrchCurrentUnknownAgentSessionIsNotNoCaller(t *testing.T) {
	d, _, caller := spawnNode(t, true)
	caller.Env["CLAUDE_CODE_SESSION_ID"] = "unknown"
	params, _ := json.Marshal(api.CallerParams{Caller: caller})
	_, err := d.handleOrchSessionCurrent(t.Context(), params)
	if err == nil {
		t.Fatal("want an error")
	}
	if rpcErr, ok := errors.AsType[*api.RPCError](err); ok && rpcErr.Code == api.CodeNoCaller {
		t.Fatalf("err = %v, want it not coded no-caller", err)
	}
}

// sessions.kill lists each session killed under its outward ID, else its
// session ID while the agent has not reported its own.
func TestSessionKillReturnsKilled(t *testing.T) {
	for _, tc := range []struct {
		name string
		hook registry.HookUpdate
		want func(session.Session) string
	}{
		{"agent id", registry.HookUpdate{AgentSessionID: "ses_1"}, func(session.Session) string { return "home:opencode:ses_1" }},
		{"session id", registry.HookUpdate{Server: session.TmuxServerDefault, PaneID: "%7"}, func(s session.Session) string { return s.ID }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newNode(map[session.TmuxServer]*tmux.Client{})
			d.SetIdentity("home", "")
			d.adapters["opencode"] = &fakeDismisser{}
			tc.hook.Agent, tc.hook.Status = "opencode", session.StatusIdle
			s, _ := d.reg.ApplyHook(tc.hook)
			params, _ := json.Marshal(api.SessionRef{SessionID: s.ID})
			out, err := d.handleSessionKill(t.Context(), params)
			if err != nil {
				t.Fatal(err)
			}
			if res := out.(api.SessionKillResult); !slices.Equal(res.Killed, []string{tc.want(s)}) {
				t.Fatalf("killed = %q, want [%s]", res.Killed, tc.want(s))
			}
		})
	}
}

func TestSessionSpawnRejectsUnknownAgent(t *testing.T) {
	d, _, _ := spawnNode(t, false)
	preset := fakePaneSpawn(d, nil)
	params, _ := json.Marshal(api.SpawnParams{Agent: "claud", Cwd: t.TempDir()})
	_, err := d.handleSessionSpawn(t.Context(), params)
	if err == nil || !strings.Contains(err.Error(), "unknown agent: claud") {
		t.Fatalf("err = %v", err)
	}
	if *preset != "" {
		t.Fatal("spawner was called")
	}
}
