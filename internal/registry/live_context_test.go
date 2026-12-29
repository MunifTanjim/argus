package registry

import (
	"testing"

	"github.com/MunifTanjim/argus/internal/session"
)

func TestLiveContextOverlaysTheSummary(t *testing.T) {
	r := New()
	r.ApplyHook(HookUpdate{Agent: "a", AgentSessionID: "s1", Status: session.StatusIdle,
		Summary: &session.Summary{ModelName: "Sonnet 5.5", HasContext: true, ContextPct: 2.9, Tokens: 29000, Task: "t1"}})

	s, _ := r.ApplyHook(HookUpdate{Agent: "a", AgentSessionID: "s1",
		Context: &ContextUpdate{Tokens: new(26000), Window: 200000}})
	if sum := s.Summary; !sum.HasContext || sum.Tokens != 26000 || sum.ContextPct != 13 || sum.ModelName != "Sonnet 5.5" {
		t.Fatalf("live context not laid over the summary: %+v", sum)
	}

	s, _ = r.ApplyHook(HookUpdate{Agent: "a", AgentSessionID: "s1",
		Summary: &session.Summary{ModelName: "Sonnet 5.5", HasContext: true, ContextPct: 2.9, Tokens: 29000, Task: "t2"}})
	if sum := s.Summary; sum.Tokens != 26000 || sum.ContextPct != 13 || sum.Task != "t2" {
		t.Fatalf("a refreshed transcript summary replaced the live context: %+v", sum)
	}
}

// An agent that knows no fill, as some do right after a compaction, shows
// none: the old fill is gone.
func TestLiveContextUnknownShowsNone(t *testing.T) {
	r := New()
	r.ApplyHook(HookUpdate{Agent: "a", AgentSessionID: "s1", Status: session.StatusIdle,
		Summary: &session.Summary{HasContext: true, ContextPct: 2.9, Tokens: 29000}})
	s, _ := r.ApplyHook(HookUpdate{Agent: "a", AgentSessionID: "s1", Context: &ContextUpdate{Window: 1000000}})
	if sum := s.Summary; sum.HasContext || sum.Tokens != 0 || sum.ContextPct != 0 {
		t.Fatalf("an unknown fill should show no context: %+v", sum)
	}
}

func TestLiveContextEmptyShowsZero(t *testing.T) {
	r := New()
	s, _ := r.ApplyHook(HookUpdate{Agent: "a", AgentSessionID: "s1", Status: session.StatusIdle,
		Context: &ContextUpdate{Tokens: new(0), Window: 1000000}})
	if sum := s.Summary; !sum.HasContext || sum.Tokens != 0 || sum.ContextPct != 0 {
		t.Fatalf("an empty context should show 0 (0%%): %+v", sum)
	}
}

func TestLiveContextWithoutAWindowShowsTokensOnly(t *testing.T) {
	r := New()
	s, _ := r.ApplyHook(HookUpdate{Agent: "a", AgentSessionID: "s1", Status: session.StatusIdle,
		Context: &ContextUpdate{Tokens: new(5000)}})
	if sum := s.Summary; sum.HasContext || sum.Tokens != 5000 {
		t.Fatalf("tokens with no window should show without a percent: %+v", sum)
	}
}

// A new conversation's fill is unknown until the agent reports it.
func TestLiveContextResetsOnClear(t *testing.T) {
	r := New()
	hook := func(u HookUpdate) session.Session {
		u.Agent, u.Server, u.PaneID, u.Status = "claude", session.TmuxServerDefault, "%0", session.StatusIdle
		s, _ := r.ApplyHook(u)
		return s
	}
	hook(HookUpdate{AgentSessionID: "c0", Context: &ContextUpdate{Tokens: new(26000), Window: 200000}})
	s := hook(HookUpdate{AgentSessionID: "c1", Cleared: true})
	if sum := s.Summary; sum.HasContext || sum.Tokens != 0 || sum.ContextPct != 0 {
		t.Fatalf("/clear should leave the context unknown until the agent reports it: %+v", sum)
	}
}
