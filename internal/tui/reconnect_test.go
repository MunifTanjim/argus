package tui

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/session"
)

func TestConnStateTogglesReconnecting(t *testing.T) {
	m := modelWith(session.Session{ID: "a"})

	// Disconnect: flag set, stale sessions kept visible.
	nm, _ := m.Update(connStateMsg{connected: false})
	dm := nm.(model)
	if !dm.reconnecting {
		t.Error("disconnect should set reconnecting")
	}
	if len(dm.sessions) != 1 {
		t.Error("disconnect should keep the last-known sessions")
	}

	// Reconnect: flag cleared, a resync command is issued.
	nm2, cmd := dm.Update(connStateMsg{connected: true})
	if nm2.(model).reconnecting {
		t.Error("reconnect should clear reconnecting")
	}
	if cmd == nil {
		t.Error("reconnect should trigger a resync command")
	}
}

func TestReconnectReloadsTheProjectTree(t *testing.T) {
	m := projectsTestModel()
	rc := &recordingClient{}
	m.client = rc
	m.reconnecting = true
	_, cmd := m.Update(connStateMsg{connected: true})
	runCmd(cmd)
	if !slices.Contains(rc.calledMethods(), api.MethodProjectList) {
		t.Errorf("reconnect should reload the project tree: calls=%v", rc.calledMethods())
	}
}

// nodeEvent is a node.event of type typ for nodeID.
func nodeEvent(typ, nodeID string) notificationMsg {
	b, _ := json.Marshal(api.NodeEvent{Type: typ, Node: api.NodeDescriptor{ID: nodeID, Online: typ == api.NodeEventOnline}})
	return notificationMsg{Method: api.MethodNodeEvent, Params: b}
}

// nodeOnline is the node.event the client sends when a channel to nodeID opens
// after connect.
func nodeOnline(nodeID string) notificationMsg { return nodeEvent(api.NodeEventOnline, nodeID) }

// A node that joins after the reconnect resync was not in it: its projects and
// terminals load only when its channel opens.
func TestNodeOnlineReloadsTheProjectTree(t *testing.T) {
	m := projectsTestModel()
	rc := &recordingClient{}
	m.client = rc
	_, cmd := m.Update(nodeOnline("n1"))
	runCmd(cmd)
	for _, want := range []string{api.MethodSessionsList, api.MethodProjectList, api.MethodTerminalList} {
		if !slices.Contains(rc.calledMethods(), want) {
			t.Errorf("a node coming online should call %s: calls=%v", want, rc.calledMethods())
		}
	}
}

// Only the client's online announcement loads anything.
func TestOtherNodeEventsLoadNothing(t *testing.T) {
	for _, typ := range []string{api.NodeEventAdded, api.NodeEventOffline, api.NodeEventRemoved} {
		m := projectsTestModel()
		rc := &recordingClient{}
		m.client = rc
		_, cmd := m.Update(nodeEvent(typ, "n1"))
		runCmd(cmd)
		if calls := rc.calledMethods(); len(calls) != 0 {
			t.Errorf("node.event %s made calls %v, want none", typ, calls)
		}
	}
}

// After a gateway restart the TUI keeps its sessions online, so the sessions a
// late node replays do not resubscribe its live stream. Its announcement does.
// A stream on another node is left alone.
func TestNodeOnlineResubscribesTheLiveStream(t *testing.T) {
	rc := &recordingClient{}
	m := resumeInto(streamModel(rc), "n1:s1", userEntry("u", "hi"))
	ref := trOf(m).activeSub
	before := len(subscribeCalls(rc))

	m, cmd := upd(m, nodeOnline("n2"))
	runCmd(cmd)
	if got := len(subscribeCalls(rc)); got != before {
		t.Fatalf("another node coming online subscribed %d times, want none", got-before)
	}

	_, cmd = upd(m, nodeOnline("n1"))
	runCmd(cmd)
	subs := subscribeCalls(rc)
	if len(subs) != before+1 || subs[len(subs)-1].SubID != ref.subID {
		t.Fatalf("want one re-subscribe of %+v after its node came online, got %+v", ref, subs[before:])
	}
	if !slices.Contains(rc.calledMethods(), api.MethodSessionTasks) {
		t.Errorf("the live session's tasks should load again: calls=%v", rc.calledMethods())
	}
}

// A resync reply that a later resync superseded is dropped: it can miss a node
// that joined since, and would remove that node's sessions.
func TestStaleResyncReplyIsDropped(t *testing.T) {
	m := modelWith(session.Session{ID: "a"})
	m.resyncCmd()
	m.resyncCmd()
	m, _ = upd(m, resyncedMsg{gen: 1, sessions: sessionsReplacedMsg{{ID: "b"}}})
	if _, ok := m.sessions["a"]; !ok {
		t.Fatal("a superseded resync reply replaced the sessions")
	}
	m, _ = upd(m, resyncedMsg{gen: 2, sessions: sessionsReplacedMsg{{ID: "b"}}})
	if _, ok := m.sessions["b"]; !ok || len(m.sessions) != 1 {
		t.Fatalf("the last resync reply was not applied: %v", m.sessions)
	}
}

func TestSessionsReplacedDropsStale(t *testing.T) {
	m := modelWith(session.Session{ID: "a"})
	nm, _ := m.Update(sessionsReplacedMsg([]session.Session{{ID: "b"}}))
	got := nm.(model).sessions
	if _, ok := got["b"]; !ok {
		t.Error("resync should add the new session")
	}
	if _, ok := got["a"]; ok {
		t.Error("resync should drop a session no longer present")
	}
}
