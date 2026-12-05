package client

import (
	"encoding/json"
	"testing"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/session"
)

func TestWithOriginKeepsParentAgentID(t *testing.T) {
	parent := &session.ParentRef{ID: "n2:claude:p"}
	got := withOrigin(session.Session{ID: "local1", Parent: parent}, "n1", "n1-box")
	if got.Parent.ID != "n2:claude:p" {
		t.Errorf("Parent.ID = %q", got.Parent.ID)
	}
}

func TestWithOriginStampsCompositeAndNode(t *testing.T) {
	s := session.Session{ID: "local1", Offline: true}
	got := withOrigin(s, "n1", "n1-box")
	if got.ID != session.CompositeID("n1", "local1") {
		t.Errorf("ID = %q, want composite", got.ID)
	}
	if got.NodeID != "n1" || got.NodeLabel != "n1-box" {
		t.Errorf("node stamp = %q/%q", got.NodeID, got.NodeLabel)
	}
	if got.Offline {
		t.Error("Offline should be cleared (session is currently reported)")
	}
}

func TestSetStringFieldReplacesOnlyThatField(t *testing.T) {
	in := json.RawMessage(`{"session_id":"n1:local1","text":"hi","submit":true}`)
	out, err := setStringField(in, "session_id", "local1")
	if err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if m["session_id"] != "local1" {
		t.Errorf("session_id = %v, want local1", m["session_id"])
	}
	if m["text"] != "hi" || m["submit"] != true {
		t.Errorf("other fields not preserved: %v", m)
	}
}

func TestParamFieldExtractors(t *testing.T) {
	p := json.RawMessage(`{"session_id":"n1:s","node_id":"n2","sub_id":"sub-9","term_id":"t-3"}`)
	if s, _ := sessionIDFromParams(p); s != "n1:s" {
		t.Errorf("session_id = %q", s)
	}
	if s, _ := nodeIDFromParams(p); s != "n2" {
		t.Errorf("node_id = %q", s)
	}
	if s, _ := subIDFromParams(p); s != "sub-9" {
		t.Errorf("sub_id = %q", s)
	}
	if s, _ := termIDFromParams(p); s != "t-3" {
		t.Errorf("term_id = %q", s)
	}
}

func TestMethodSetsMirrorGateway(t *testing.T) {
	if !sessionAddressed[api.MethodSessionInput] || !sessionAddressed[api.MethodTranscriptSubscribe] ||
		!sessionAddressed[api.MethodTerminalOpen] || !sessionAddressed[api.MethodSessionFocus] ||
		!sessionAddressed[api.MethodSessionRename] || !sessionAddressed[api.MethodSessionDescendantCount] {
		t.Error("sessionAddressed missing an expected method")
	}
	if !nodeAddressed[api.MethodSessionSpawn] || !nodeAddressed[api.MethodProjectAdd] || !nodeAddressed[api.MethodSessionsHistorySessions] {
		t.Error("nodeAddressed missing an expected method")
	}
	if !terminalHandleAddressed[api.MethodTerminalInput] || !terminalHandleAddressed[api.MethodTerminalClose] {
		t.Error("terminalHandleAddressed missing an expected method")
	}
	if compositeResultFields[api.MethodSessionSpawn] != "session_id" || compositeResultFields[api.MethodSessionResume] != "session_id" ||
		compositeResultFields[api.MethodProjectAdd] != "project_id" || compositeResultFields[api.MethodWorkspaceCreate] != "workspace_id" {
		t.Error("compositeResultFields missing spawn/resume/project.add/workspace.create")
	}
	if !terminalAddressed[api.MethodTerminalKill] || !terminalAddressed[api.MethodTerminalRename] {
		t.Error("terminalAddressed missing kill/rename")
	}
	if !nodeAddressed[api.MethodAgentModelList] {
		t.Error("nodeAddressed missing agent.model.list")
	}
	if !nodeAddressed[api.MethodTerminalCreate] {
		t.Error("nodeAddressed missing terminal.create")
	}
	if !nodeAddressed[api.MethodHostInfo] || !nodeAddressed[api.MethodHostSetWakelock] {
		t.Error("nodeAddressed missing host.info/host.setWakelock")
	}
	if !sessionAddressed[api.MethodSessionWorkflow] || !nodeAddressed[api.MethodSessionsHistoryWorkflow] {
		t.Error("workflow methods not routed")
	}
}
