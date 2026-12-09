package tui

import (
	"strings"
	"testing"
	"time"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/session"
)

func TestHistResumeGating(t *testing.T) {
	p := session.HistoryProject{NodeID: "n1", Cwd: "/tmp/proj"}
	s := session.HistorySession{SessionID: "s1", Agent: "claude", Resumable: false}
	m := withHistorySessions(model{}, p, session.HistorySessionPage{Items: []session.HistorySession{s}})
	_, cmd := m.baseKey(keyMsg("R"))
	if cmd != nil {
		t.Fatal("non-resumable session must not issue a resume command")
	}
	s.Resumable = true
	m = withHistorySessions(model{}, p, session.HistorySessionPage{Items: []session.HistorySession{s}})
	if _, cmd := m.baseKey(keyMsg("R")); cmd == nil {
		t.Fatal("resumable session must issue a resume command")
	}
}

func TestHistResumeGatingUnknownCwd(t *testing.T) {
	p := session.HistoryProject{NodeID: "n1", Cwd: ""} // unknown cwd
	m := withHistorySessions(model{}, p, session.HistorySessionPage{Items: []session.HistorySession{{SessionID: "s1", Agent: "claude", Resumable: true}}})
	mm, cmd := m.baseKey(keyMsg("R"))
	if cmd != nil {
		t.Fatal("unknown-cwd session must not issue a resume command")
	}
	if !strings.Contains(mm.(model).flash, "working directory") {
		t.Fatalf("expected unknown-cwd flash, got %q", mm.(model).flash)
	}
}

func TestHistResumeGatingMissingDir(t *testing.T) {
	p := session.HistoryProject{NodeID: "n1", Cwd: "/gone", Missing: true}
	m := withHistorySessions(model{}, p, session.HistorySessionPage{Items: []session.HistorySession{{SessionID: "s1", Agent: "claude", Resumable: true}}})
	mm, cmd := m.baseKey(keyMsg("R"))
	if cmd != nil {
		t.Fatal("missing-directory session must not issue a resume command")
	}
	if !strings.Contains(mm.(model).flash, "no longer exists") {
		t.Fatalf("expected missing-directory flash, got %q", mm.(model).flash)
	}
}

func TestHistorySessionsViewShowsFlash(t *testing.T) {
	m := model{width: 80, height: 24, left: leftSidebarState{hidden: true}}
	m = withHistorySessions(m, session.HistoryProject{Label: "proj", Cwd: "/tmp"}, session.HistorySessionPage{Items: []session.HistorySession{
		{SessionID: "s1", Agent: "claude", LastActivity: "2026-01-01T00:00:00Z"},
	}})
	m.flash = "resume unavailable: unknown working directory"
	out := ansi.Strip(m.View().Content)
	if !strings.Contains(out, "unknown working directory") {
		t.Fatalf("flash not rendered in history sessions view:\n%s", out)
	}
}

func TestHistorySessionRowShowsAgentWhenMixed(t *testing.T) {
	s := session.HistorySession{SessionID: "s1", Agent: "codex", LastActivity: "2026-01-01T00:00:00Z"}
	m := testModel()
	shown := ansi.Strip(m.historySessionCard(s, false, 78, true))
	if !strings.Contains(shown, "Codex") {
		t.Errorf("showAgent=true should render agent label:\n%s", shown)
	}
	hidden := ansi.Strip(m.historySessionCard(s, false, 78, false))
	if strings.Contains(hidden, "Codex") {
		t.Errorf("showAgent=false should not render agent label:\n%s", hidden)
	}
}

func historyProjectsAB() []session.HistoryProject {
	return []session.HistoryProject{
		{NodeID: "n1", ProjectDir: "/a", Label: "a", Cwd: "/a"},
		{NodeID: "n1", ProjectDir: "/b", Label: "b", Cwd: "/b"},
	}
}

func histPage(ids ...string) session.HistorySessionPage {
	var p session.HistorySessionPage
	for _, id := range ids {
		p.Items = append(p.Items, session.HistorySession{SessionID: id, Agent: "claude", TranscriptPath: "/t/" + id})
	}
	return p
}

// A reply for a project the user has left is dropped: the project open now
// keeps loading its own sessions.
func TestHistoryReplyForAnOldProjectIsDropped(t *testing.T) {
	m := typeKeys(testModel(), "gt")
	m, _ = upd(m, histProjectsMsg{projects: historyProjectsAB()})
	m, _ = upd(m, keyMsg("enter"))
	m, _ = upd(m, keyMsg("esc"))
	m = typeKeys(m, "j")
	m, _ = upd(m, keyMsg("enter"))
	if h := historyOf(m); h.project.ProjectDir != "/b" || !h.loading {
		t.Fatalf("enter should open b and load it: project=%q loading=%v", h.project.ProjectDir, h.loading)
	}
	m, _ = upd(m, histSessionsMsg{nodeID: "n1", projectDir: "/a", page: histPage("a1")})
	if h := historyOf(m); len(h.sessions) != 0 || !h.loading {
		t.Errorf("the reply for a landed in b's list: sessions=%v loading=%v", h.sessions, h.loading)
	}
}

// A reply that arrives after History closed changes nothing the user sees:
// History opens again from the start.
func TestHistoryReplyAfterCloseIsDropped(t *testing.T) {
	m := typeKeys(testModel(), "gt")
	m = typeKeys(m, "gT")
	m, _ = upd(m, histProjectsMsg{projects: historyProjectsAB()})
	if m.historyAt() >= 0 || viewOf(m) != viewHome {
		t.Fatalf("the reply should not open History: stack=%#v", m.main)
	}
	m = typeKeys(m, "gt")
	if h := historyOf(m); h.projects != nil || h.projCursor != 0 {
		t.Errorf("History should open loading: projects=%v cursor=%d", h.projects, h.projCursor)
	}
}

// The sessions list keeps its rows and cursor under an open transcript, and a
// page that arrives meanwhile still lands in it.
func TestHistoryTranscriptRoundTripKeepsTheSessions(t *testing.T) {
	m := typeKeys(testModel(), "gt")
	m, _ = upd(m, histProjectsMsg{projects: historyProjectsAB()})
	m, _ = upd(m, keyMsg("enter"))
	m, _ = upd(m, histSessionsMsg{nodeID: "n1", projectDir: "/a", page: histPage("s1", "s2")})
	m = typeKeys(m, "j")
	m, _ = upd(m, keyMsg("enter"))
	if viewOf(m) != viewHistoryTranscript || trOf(m).history.openSession.SessionID != "s2" {
		t.Fatalf("enter should open s2: view=%v open=%q", viewOf(m), trOf(m).history.openSession.SessionID)
	}
	m, _ = upd(m, histSessionsMsg{nodeID: "n1", projectDir: "/a", offset: 2, page: histPage("s3")})
	m, _ = upd(m, keyMsg("esc"))
	h := historyOf(m)
	if viewOf(m) != viewHistorySessions || h.sessCursor != 1 || len(h.sessions) != 3 {
		t.Errorf("esc should return to the sessions on s2: view=%v cursor=%d sessions=%d", viewOf(m), h.sessCursor, len(h.sessions))
	}
}

func TestHistoryProjectFilterMatchesPath(t *testing.T) {
	m := typeKeys(testModel(), "gt")
	m, _ = upd(m, histProjectsMsg{projects: []session.HistoryProject{
		{NodeID: "n1", ProjectDir: "/a", Label: "argus", Cwd: "/src/argus"},
		{NodeID: "n1", ProjectDir: "/b", Label: "argus", Cwd: "/src/argus/.worktrees/feat-x"},
		{NodeID: "n1", ProjectDir: "/c", Label: "other", Cwd: "/src/other"},
	}})
	m = typeKeys(m, "/FEAT")
	m, _ = upd(m, keyMsg("enter"))
	h := historyOf(m)
	if shown := h.shownProjects(); len(shown) != 1 || shown[0].ProjectDir != "/b" {
		t.Fatalf("the filter should keep the worktree only: %v", shown)
	}
	m, _ = upd(m, keyMsg("enter"))
	if h := historyOf(m); !h.inProject || h.project.ProjectDir != "/b" {
		t.Fatalf("enter should open the filtered row: project=%q", h.project.ProjectDir)
	}
	m, _ = upd(m, keyMsg("esc"))
	m, _ = upd(m, keyMsg("esc"))
	if h := historyOf(m); h.projQuery != "" || len(h.shownProjects()) != 3 || viewOf(m) != viewHistoryProjects {
		t.Errorf("esc should clear the filter before it leaves: query=%q view=%v", h.projQuery, viewOf(m))
	}
}

func TestHistorySessionFilterAndLoadMore(t *testing.T) {
	m := typeKeys(testModel(), "gt")
	m, _ = upd(m, histProjectsMsg{projects: historyProjectsAB()})
	m, _ = upd(m, keyMsg("enter"))
	page := session.HistorySessionPage{HasMore: true, Items: []session.HistorySession{
		{SessionID: "s1", Title: "fix the login bug", TranscriptPath: "/t/s1"},
		{SessionID: "s2", Title: "add history filter", TranscriptPath: "/t/s2"},
		{SessionID: "s3", FirstMessage: "Filter the logs", TranscriptPath: "/t/s3"},
	}}
	m, _ = upd(m, histSessionsMsg{nodeID: "n1", projectDir: "/a", page: page})
	m = typeKeys(m, "/filter")
	m, _ = upd(m, keyMsg("enter"))
	m = typeKeys(m, "j")
	h := historyOf(m)
	if shown := h.shownSessions(); len(shown) != 2 || shown[h.sessCursor].SessionID != "s3" {
		t.Fatalf("the cursor should move over the filtered rows: shown=%v cursor=%d", shown, h.sessCursor)
	}
	rc := &recordingClient{}
	m.client = rc
	m, cmd := upd(m, keyMsg("m"))
	if cmd == nil {
		t.Fatal("m should load more sessions")
	}
	if sm, ok := cmd().(histSessionsMsg); !ok || sm.offset != 3 {
		t.Errorf("load more should start after all loaded sessions: %#v", sm)
	}
	m, _ = upd(m, histSessionsMsg{nodeID: "n1", projectDir: "/a", offset: 3, page: session.HistorySessionPage{Items: []session.HistorySession{
		{SessionID: "s4", Title: "filter again", TranscriptPath: "/t/s4"},
	}}})
	if shown := historyOf(m).shownSessions(); len(shown) != 3 {
		t.Errorf("the filter should apply to the new page: %v", shown)
	}
}

func TestHistoryFilterShowsNoMatchHint(t *testing.T) {
	m := typeKeys(testModel(), "gt")
	m, _ = upd(m, histProjectsMsg{projects: historyProjectsAB()})
	m = typeKeys(m, "/zzz")
	m, _ = upd(m, keyMsg("enter"))
	out := ansi.Strip(m.View().Content)
	if !strings.Contains(out, "no projects match /zzz") {
		t.Errorf("the empty filter result should say so:\n%s", out)
	}
}

// A past session uses the session card: mark, title and time, the first
// message, then agent, model, turns, tokens and duration.
func TestHistorySessionCard(t *testing.T) {
	m := testModel()
	s := session.HistorySession{
		SessionID: "s1", Agent: "claude", Title: "Fix the login", FirstMessage: "the login loops after the OAuth callback",
		ModelName: "Opus 4.8", TurnCount: 1, Tokens: 12300, DurationMs: 90_000,
		LastActivity: time.Now().Add(-2*time.Hour - 30*time.Second).Format(time.RFC3339),
	}
	rows := strings.Split(ansi.Strip(m.historySessionCard(s, false, 60, true)), "\n")
	want := []string{"▐ ○ Fix the login", "▐ the login loops after the OAuth callback", "▐ Claude · Opus 4.8 · 1 turn · 12.3k tok · 1m 30s"}
	if len(rows) != len(want)+2 {
		t.Fatalf("rows = %q", rows)
	}
	for i, w := range want {
		if !strings.HasPrefix(rows[i+1], w) {
			t.Errorf("row %d = %q, want prefix %q", i+1, rows[i+1], w)
		}
	}
	if !strings.HasSuffix(strings.TrimRight(rows[1], " "), "2h") {
		t.Errorf("row 1 = %q, want the time at the right", rows[1])
	}
	for _, r := range rows {
		if lipgloss.Width(r) != 60 {
			t.Errorf("row width = %d, want 60: %q", lipgloss.Width(r), r)
		}
	}
	// The title alone leaves out the first-message line.
	s.FirstMessage = s.Title
	if got := strings.Count(m.historySessionCard(s, false, 60, true), "\n"); got != 3 {
		t.Errorf("rows without a preview = %d, want 4", got+1)
	}
}
