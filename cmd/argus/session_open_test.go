package main

import (
	"strings"
	"testing"

	"github.com/MunifTanjim/argus/internal/session"
)

// openList is a gateway's session list: registry ids are pane-based, the
// agent-facing ids are <node>:<agent>:<agent session id>.
func openList() []session.Session {
	return []session.Session{
		{ID: "optibox:argus:%1", NodeID: "optibox", Agent: "claude", AgentSessionID: "u1", Name: "feat-space-38"},
		{ID: "optibox:argus:%2", NodeID: "optibox", Agent: "codex", AgentSessionID: "u2", Name: "x"},
		{ID: "other:argus:%3", NodeID: "other", Agent: "claude", AgentSessionID: "u3", Name: "x"},
		{ID: "optibox:argus:%4", NodeID: "optibox", Agent: "claude", AgentSessionID: "u4", Name: "optibox:argus:%1"},
		{ID: "other:argus:%5", NodeID: "other", Agent: "claude", AgentSessionID: "u1"},
	}
}

func TestResolveSessionArgExactID(t *testing.T) {
	if s, err := resolveSessionArg("optibox:argus:%2", openList()); err != nil || s.ID != "optibox:argus:%2" {
		t.Fatalf("got %q, %v", s.ID, err)
	}
}

func TestResolveSessionArgBareID(t *testing.T) {
	if s, err := resolveSessionArg("argus:%3", openList()); err != nil || s.ID != "other:argus:%3" {
		t.Fatalf("got %q, %v", s.ID, err)
	}
}

func TestResolveSessionArgAgentID(t *testing.T) {
	for arg, want := range map[string]string{
		"optibox:claude:u1": "optibox:argus:%1",
		"other:claude:u1":   "other:argus:%5",
		"claude:u3":         "other:argus:%3",
	} {
		if s, err := resolveSessionArg(arg, openList()); err != nil || s.ID != want {
			t.Errorf("%s: got %q, %v; want %s", arg, s.ID, err, want)
		}
	}
	if _, err := resolveSessionArg("claude:u1", openList()); err == nil {
		t.Error("claude:u1 runs on two nodes and should be ambiguous")
	}
}

func TestResolveSessionArgAgentIDOnLocalSocket(t *testing.T) {
	local := []session.Session{{ID: "argus:%1", Agent: "claude", AgentSessionID: "u1"}}
	if s, err := resolveSessionArg("optibox:claude:u1", local); err != nil || s.ID != "argus:%1" {
		t.Fatalf("got %q, %v", s.ID, err)
	}
}

func TestResolveSessionArgName(t *testing.T) {
	if s, err := resolveSessionArg("feat-space-38", openList()); err != nil || s.ID != "optibox:argus:%1" {
		t.Fatalf("got %q, %v", s.ID, err)
	}
}

func TestResolveSessionArgAmbiguousName(t *testing.T) {
	_, err := resolveSessionArg("x", openList())
	if err == nil || !strings.Contains(err.Error(), "optibox:argus:%2") || !strings.Contains(err.Error(), "other:argus:%3") {
		t.Fatalf("err = %v, want both ids", err)
	}
}

func TestResolveSessionArgUnknown(t *testing.T) {
	_, err := resolveSessionArg("nope", openList())
	if err == nil || err.Error() != `no session matches "nope"` {
		t.Fatalf("err = %v", err)
	}
}

func TestResolveSessionArgIDBeatsName(t *testing.T) {
	if s, err := resolveSessionArg("optibox:argus:%1", openList()); err != nil || s.ID != "optibox:argus:%1" {
		t.Fatalf("got %q, %v", s.ID, err)
	}
}

func TestResolveSessionArgEmpty(t *testing.T) {
	unnamed := []session.Session{{ID: "argus:%1"}}
	if _, err := resolveSessionArg("", unnamed); err == nil {
		t.Fatal("an empty argument should not match an unnamed session")
	}
}

func TestResolveSessionArgOffline(t *testing.T) {
	ss := openList()
	ss[0].Offline = true
	_, err := resolveSessionArg("feat-space-38", ss)
	if err == nil || !strings.Contains(err.Error(), "offline") {
		t.Fatalf("err = %v, want an offline error", err)
	}
	// claude:u1 also runs on other's live s5, so the offline s1 does not make it ambiguous.
	if s, err := resolveSessionArg("claude:u1", ss); err != nil || s.ID != "other:argus:%5" {
		t.Fatalf("got %q, %v; want the live other:argus:%%5", s.ID, err)
	}
	if _, err := resolveSessionArg("nope", ss); err == nil || err.Error() != `no session matches "nope"` {
		t.Fatalf("err = %v", err)
	}
	// Both sessions named x are offline, so the error names them, not "no match".
	ss[1].Offline, ss[2].Offline = true, true
	if _, err := resolveSessionArg("x", ss); err == nil || !strings.Contains(err.Error(), "more than one") {
		t.Fatalf("err = %v, want an ambiguity error", err)
	}
}
