package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/session"
)

func TestListViewEmptyStateIsFriendly(t *testing.T) {
	m := testModel() // no sessions: m.order is empty
	// Footers render via the help bubble (per-token styled); strip ANSI so the
	// assertions see the plain text.
	out := ansi.Strip(m.View().Content)

	for _, want := range []string{
		"Watch and control all your AI agents.", // tagline
		"No sessions yet.",                      // greeting
		"s spawn · gr refresh · Q quit",         // trimmed footer
	} {
		if !strings.Contains(out, want) {
			t.Errorf("empty welcome should contain %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "No sessions discovered yet.") {
		t.Errorf("old spartan copy should be gone:\n%s", out)
	}
}

// Both home tabs render their labels on the Sessions list and the History view.
func TestHomeTabsRendered(t *testing.T) {
	m := testModel()
	out := ansi.Strip(paneView(m))
	for _, want := range []string{"Sessions", "History"} {
		if !strings.Contains(out, want) {
			t.Errorf("Sessions list should show the %q tab:\n%s", want, out)
		}
	}
	m = withView(m, viewHistoryProjects)
	hout := ansi.Strip(mainView(m))
	for _, want := range []string{"Sessions", "History"} {
		if !strings.Contains(hout, want) {
			t.Errorf("History view should show the %q tab:\n%s", want, hout)
		}
	}
}

func TestListViewPopulatedHidesTagline(t *testing.T) {
	m := testModel()
	m.sessions = map[string]session.Session{
		"s1": {ID: "s1", Status: session.StatusWorking, Tmux: session.TmuxLocation{
			SessionName: "work", PaneID: "%1", CurrentPath: "/tmp",
		}},
	}
	m.order = []string{"s1"}
	out := paneView(m)

	if !strings.Contains(out, "work") {
		t.Errorf("populated list should show the session row:\n%s", out)
	}
	if strings.Contains(out, "your AI coding sessions, one place") {
		t.Errorf("tagline is empty-state only, should not show when populated:\n%s", out)
	}
}

func TestSessionCardShowsRichMetadata(t *testing.T) {
	m := testModel()
	s := session.Session{
		ID: "s1", Status: session.StatusIdle, Repo: "argus",
		Tmux: session.TmuxLocation{SessionName: "api-refactor", PaneID: "%3", Server: session.TmuxServerDefault},
		Summary: &session.Summary{
			ModelName: "Opus 4.8", HasContext: true, ContextPct: 42, Tokens: 128000,
			Task: "Revamp the session list view", LastActivity: time.Now().Add(-2 * time.Hour).Format(time.RFC3339),
		},
	}
	out := m.sessionCard(s, false, 78, false, false)

	for _, want := range []string{
		"▗", "▝", // card edges, with the stripe through them
		"api-refactor",
		"argus",    // repo
		"Opus 4.8", // short model
		"42% ctx",
		"128.0k tok",
		"Revamp the session list view", // task
		"2h",                           // relative last-activity
	} {
		if !strings.Contains(out, want) {
			t.Errorf("card should contain %q:\n%s", want, out)
		}
	}
	// The tmux pane and server are gone from the card, as in the app.
	if plain := ansi.Strip(out); strings.Contains(plain, "%3") || strings.Contains(plain, "default") {
		t.Errorf("card should not show the tmux pane or server:\n%s", plain)
	}
}

// The selected card is raised, and its stripe keeps the status color.
func TestSessionCardSelectionUsesRaisedSurface(t *testing.T) {
	m := testModel()
	s := session.Session{
		ID: "s1", Status: session.StatusAwaitingInput,
		Tmux: session.TmuxLocation{SessionName: "api-refactor", PaneID: "%3"},
	}
	selected := m.sessionCard(s, true, 78, false, false)
	if !painted(selected, "▗", sessionColor(s)) || !hasBg(selected, ColorSurfaceRaised) {
		t.Errorf("selected card should be raised with the status stripe:\n%q", selected)
	}
	plain := m.sessionCard(s, false, 78, false, false)
	if hasBg(plain, ColorSurfaceRaised) {
		t.Errorf("unselected card should not be raised:\n%q", plain)
	}
}

func TestSessionCardAwaitingShowsMessage(t *testing.T) {
	m := testModel()
	s := session.Session{
		ID: "s1", Status: session.StatusAwaitingInput,
		Tmux:        session.TmuxLocation{SessionName: "bugfix", PaneID: "%5"},
		Interaction: &session.Interaction{Kind: session.InteractionIdle, Message: "Claude is waiting for your input"},
	}
	out := m.sessionCard(s, true, 78, false, false)
	if !strings.Contains(out, "Claude is waiting for your input") {
		t.Errorf("awaiting card should show the interaction message as its task:\n%s", out)
	}
}

func TestRelTime(t *testing.T) {
	now := time.Now()
	cases := map[string]string{
		now.Add(-30 * time.Second).Format(time.RFC3339): "now",
		now.Add(-90 * time.Second).Format(time.RFC3339): "1m",
		now.Add(-2 * time.Hour).Format(time.RFC3339):    "2h",
		now.Add(-49 * time.Hour).Format(time.RFC3339):   "2d",
		"":           "",
		"not-a-time": "",
	}
	for in, want := range cases {
		if got := relTime(in); got != want {
			t.Errorf("relTime(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStatusColorDistinguishesStates(t *testing.T) {
	// Working and awaiting must differ from each other and from idle/dead so the
	// card borders read at a glance.
	working := statusColor(session.StatusWorking)
	awaiting := statusColor(session.StatusAwaitingInput)
	idle := statusColor(session.StatusIdle)
	if working == awaiting || working == idle || awaiting == idle {
		t.Errorf("statusColor should differ across working/awaiting/idle: %v/%v/%v", working, awaiting, idle)
	}
}

// The card prefers Claude's own session name (from discovery), falling back to the
// tmux session name when absent.
func TestSessionCardPrefersClaudeName(t *testing.T) {
	m := testModel()
	base := session.Session{
		ID: "s1", Repo: "argus",
		Tmux: session.TmuxLocation{SessionName: "tmux-name", PaneID: "%3", Server: session.TmuxServerDefault},
	}
	withName := base
	withName.Name = "claude-name"
	line2 := func(s session.Session) string {
		rows := strings.Split(ansi.Strip(m.sessionCard(s, false, 78, false, false)), "\n")
		return strings.TrimSpace(strings.TrimPrefix(rows[2], "▐"))
	}
	if got := line2(withName); got != "claude-name" {
		t.Errorf("line 2 = %q, want Claude's name", got)
	}
	if got := line2(base); got != "tmux-name" {
		t.Errorf("line 2 = %q, want the tmux name as fallback", got)
	}
	if out := ansi.Strip(m.sessionCard(withName, false, 78, false, false)); strings.Contains(out, "%3") {
		t.Errorf("card should not show the tmux pane tag:\n%s", out)
	}
}
