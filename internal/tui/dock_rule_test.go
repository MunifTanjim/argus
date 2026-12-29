package tui

import (
	"errors"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/transcript"
)

func TestDockRuleIsAlwaysItsWidth(t *testing.T) {
	for _, w := range []int{0, 1, 3, 4, 10, 20, 37, 120} {
		for _, labels := range [][2]string{{"", ""}, {"✻ Working… 12s", ""}, {"", "Opus 5.5 · high"}, {"✻ Working… 12s", "Opus 5.5 · high"}} {
			got := dockRule(labels[0], labels[1], w, ColorBorder)
			if lipgloss.Width(got) != w || strings.Contains(got, "\n") {
				t.Errorf("w=%d labels=%q: width %d, %q", w, labels, lipgloss.Width(got), ansi.Strip(got))
			}
		}
	}
}

func TestDockRuleLabels(t *testing.T) {
	got := ansi.Strip(dockRule("Working… 12s", "Opus 5.5 · high", 60, ColorBorder))
	if !strings.HasPrefix(got, "── Working… 12s ─") || !strings.HasSuffix(got, "─ Opus 5.5 · high ──") {
		t.Fatalf("labels not set into the rule: %q", got)
	}
}

func TestDockRuleDropsLeftBeforeRight(t *testing.T) {
	got := ansi.Strip(dockRule("Working on a very long label", "Opus 5.5", 24, ColorBorder))
	if !strings.Contains(got, "Opus 5.5") || strings.Contains(got, "Working") {
		t.Fatalf("left should drop first: %q", got)
	}
	got = ansi.Strip(dockRule("Working", "Opus 5.5 · high", 12, ColorBorder))
	if strings.Contains(got, "Opus") {
		t.Fatalf("a right label that cannot fit should be dropped: %q", got)
	}
}

func TestDockRuleDropsLeftLabelThatCannotFit(t *testing.T) {
	got := dockRule("◆ 12", "Opus 5.5", 14, ColorBorder)
	if dockRuleFits("◆ 12", "Opus 5.5", 14) || strings.Contains(ansi.Strip(got), "◆") || strings.Contains(ansi.Strip(got), "…") {
		t.Fatalf("a left label that cannot fit whole should be dropped: %q", ansi.Strip(got))
	}
	got = dockRule("◆ 12", "Opus 5.5", 40, ColorBorder)
	if !dockRuleFits("◆ 12", "Opus 5.5", 40) || !strings.Contains(ansi.Strip(got), "◆ 12") {
		t.Fatalf("a left label that fits should be drawn whole: %q", ansi.Strip(got))
	}
}

func TestFormatElapsed(t *testing.T) {
	for d, want := range map[time.Duration]string{
		-time.Second:                              "0s",
		12 * time.Second:                          "12s",
		3*time.Minute + 4*time.Second:             "3m 04s",
		time.Hour + 2*time.Minute + 9*time.Second: "1h 02m",
	} {
		if got := formatElapsed(d); got != want {
			t.Errorf("formatElapsed(%v) = %q, want %q", d, got, want)
		}
	}
}

func withSession(m model, f func(*session.Session)) model {
	s := m.sessions["s1"]
	f(&s)
	m.sessions["s1"] = s
	return m
}

// lineWith is the first line of the stripped view holding s, trailing spaces
// trimmed.
func lineWith(view, s string) string {
	for _, l := range strings.Split(ansi.Strip(view), "\n") {
		if strings.Contains(l, s) {
			return strings.TrimRight(l, " ")
		}
	}
	return ""
}

func TestTopRuleShowsActivity(t *testing.T) {
	old := clockNow
	clockNow = func() time.Time { return time.Date(2026, 10, 15, 9, 0, 12, 0, time.UTC) }
	t.Cleanup(func() { clockNow = old })

	m := withSession(sessionModel(nil), func(s *session.Session) {
		s.Status = session.StatusWorking
		s.StatusSince = "2026-10-15T09:00:00Z"
	})
	if l := lineWith(paneView(m), "Working…"); !strings.HasSuffix(l, " Working… 12s ──") || strings.HasPrefix(strings.TrimLeft(l, " │"), "── "+spinnerFrame(m)) {
		t.Fatalf("top rule should end with the working time: %q", l)
	}
	m = withSession(m, func(s *session.Session) { s.StatusSince = "" })
	if out := ansi.Strip(paneView(m)); !strings.Contains(out, "Working…") || strings.Contains(out, "Working… 1") {
		t.Fatalf("no status_since: Working… without a time:\n%s", out)
	}
	m = withSession(m, func(s *session.Session) { s.Status = session.StatusStarting })
	if out := ansi.Strip(paneView(m)); !strings.Contains(out, "Starting…") {
		t.Fatalf("starting label missing:\n%s", out)
	}
	m = withInteraction(withSession(m, func(s *session.Session) { s.Status = session.StatusAwaitingInput }), dockPermission)
	if l := lineWith(paneView(m), "Permission"); !strings.HasSuffix(l, "─ Permission ──") {
		t.Fatalf("top rule should end with the prompt kind: %q", l)
	}
}

func TestBottomRuleShowsModelAndEffort(t *testing.T) {
	m := withSession(sessionModel(nil), func(s *session.Session) {
		s.Summary = &session.Summary{ModelName: "Opus 5.5", Effort: "high"}
	})
	m.width = 120
	if out := ansi.Strip(paneView(m)); !strings.Contains(out, " Opus 5.5 · high ──") {
		t.Fatalf("bottom rule should show model · effort:\n%s", out)
	}
	m = withSession(m, func(s *session.Session) { s.Summary.Effort = "" })
	out := ansi.Strip(paneView(m))
	var rule string
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, " Opus 5.5 ──") {
			rule = line
		}
	}
	if rule == "" || strings.Contains(rule, "·") {
		t.Fatalf("no effort: bottom rule shows the model alone:\n%s", out)
	}
}

func TestRegionSpinsOnlyWhileWorking(t *testing.T) {
	m := sessionModel(nil)
	c := &ctx{m: &m}
	if m.dock.spins(c) {
		t.Fatal("an idle session should not spin")
	}
	m = withSession(m, func(s *session.Session) { s.Status = session.StatusWorking })
	c = &ctx{m: &m}
	if !m.dock.spins(c) {
		t.Fatal("a working session should spin")
	}
}

func TestDockRuleShowsSessionInfo(t *testing.T) {
	m := withSession(sessionModel(nil), func(s *session.Session) {
		s.Summary = &session.Summary{ModelName: "Opus 5.5", Effort: "high",
			HasContext: true, ContextPct: 42.5, Tokens: 84_000, HasCost: true, CostUSD: 1.234}
	})
	full := "Opus 5.5 · high · 84.0k (43%) · $1.23"
	_, bottom := m.dockRules(80, ColorBorder)
	if got := ansi.Strip(bottom); !strings.HasSuffix(got, " "+full+" ──") {
		t.Fatalf("bottom rule should end with the session info: %q", got)
	}
	// A rule fits its label exactly in 2*2 edge cells plus the label padded by 2.
	fit := func(label string) int { return 4 + ansi.StringWidth(label) + 2 }
	for _, tc := range []struct {
		w    int
		want string
	}{
		{fit(full) - 1, "Opus 5.5 · high · 84.0k (43%)"},
		{fit("Opus 5.5 · high · 84.0k (43%)") - 1, "Opus 5.5 · high"},
		{fit("Opus 5.5 · high") - 1, "Opus 5.5"},
		{fit("Opus 5.5") - 1, ""},
	} {
		_, bottom := m.dockRules(tc.w, ColorBorder)
		got := ansi.Strip(bottom)
		wantSuffix := "─ " + tc.want + " ──"
		if tc.want == "" {
			wantSuffix = "────"
		}
		if !strings.HasSuffix(got, wantSuffix) {
			t.Fatalf("width %d: want %q, got %q", tc.w, tc.want, got)
		}
	}
}

func TestUsageLabel(t *testing.T) {
	for _, tc := range []struct {
		sum  session.Summary
		want string
	}{
		{session.Summary{Tokens: 84_000, HasContext: true, ContextPct: 42}, "84.0k (42%)"},
		{session.Summary{HasContext: true, ContextPct: 42}, "42%"},
		{session.Summary{Tokens: 84_000}, "84.0k"},
		{session.Summary{}, ""},
		// An empty context, as after a compaction until the next answer,
		// reads as Claude's status line does.
		{session.Summary{HasContext: true}, "0 (0%)"},
	} {
		if got := ansi.Strip(usageLabel(&tc.sum)); got != tc.want {
			t.Errorf("%+v: got %q, want %q", tc.sum, got, tc.want)
		}
	}
}

// clockAt pins clockNow to *now for the test.
func clockAt(t *testing.T, now *time.Time) {
	old := clockNow
	clockNow = func() time.Time { return *now }
	t.Cleanup(func() { clockNow = old })
}

// cachedStreamModel is a streamModel whose live session already has cached
// entries, so a pending catch-up has something on screen.
func cachedStreamModel(c Client) model {
	m := streamModel(c)
	m.transcriptCache["n1:s1"] = cachedTranscript{entries: []transcript.Entry{userEntry("c1", "cached")}}
	return m
}

func TestSyncLabelHiddenWithoutEntries(t *testing.T) {
	t0 := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	now := t0
	clockAt(t, &now)
	m, _ := upd(streamModel(&recordingClient{}), resumeResultMsg{sessionID: "n1:s1"})
	now = t0.Add(time.Second)
	out := viewText(m)
	if strings.Contains(out, "Syncing…") || !strings.Contains(out, "loading transcript…") {
		t.Fatalf("a pending catch-up with no entries shows loading, not the syncing label:\n%s", out)
	}
}

func TestSyncLabelAfterDelay(t *testing.T) {
	t0 := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	now := t0
	clockAt(t, &now)
	m, cmd := upd(cachedStreamModel(&recordingClient{}), resumeResultMsg{sessionID: "n1:s1"})
	now = t0.Add(299 * time.Millisecond)
	if out := viewText(m); strings.Contains(out, "Syncing…") {
		t.Fatalf("no syncing label before 300ms:\n%s", out)
	}
	now = t0.Add(300 * time.Millisecond)
	if l := lineWith(m.View().Content, "Syncing…"); !strings.Contains(l, spinnerFrame(m)+" Syncing…") {
		t.Fatalf("top rule should show the syncing label at 300ms: %q\n%s", l, viewText(m))
	}
	if !m.spinShown() {
		t.Error("the syncing spinner should animate")
	}
	m = liveDeltas(m, cmd, nil)
	if out := viewText(m); strings.Contains(out, "Syncing…") {
		t.Fatalf("the initial delta should clear the syncing label:\n%s", out)
	}
}

func TestSyncLabelClearsOnSubscribeError(t *testing.T) {
	t0 := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	now := t0
	clockAt(t, &now)
	m, cmd := upd(cachedStreamModel(&failingClient{err: errors.New("boom")}), resumeResultMsg{sessionID: "n1:s1"})
	now = t0.Add(time.Second)
	if out := viewText(m); !strings.Contains(out, "Syncing…") {
		t.Fatalf("syncing label should show while the subscribe is pending:\n%s", out)
	}
	for _, msg := range execCmd(cmd) {
		m, _ = upd(m, msg)
	}
	if out := viewText(m); strings.Contains(out, "Syncing…") {
		t.Fatalf("a failed subscribe should clear the syncing label:\n%s", out)
	}
}

func failedSubscribe(t *testing.T, m model) model {
	t.Helper()
	m, cmd := upd(m, resumeResultMsg{sessionID: "n1:s1"})
	for _, msg := range execCmd(cmd) {
		m, _ = upd(m, msg)
	}
	return m
}

func TestSubscribeErrorShowsRuleLabelWithEntries(t *testing.T) {
	m := failedSubscribe(t, cachedStreamModel(&failingClient{err: errors.New("boom")}))
	out := viewText(m)
	if !strings.Contains(out, "cached") || strings.Contains(out, "transcript unavailable: boom") {
		t.Fatalf("entries should stay on screen:\n%s", out)
	}
	if l := lineWith(m.View().Content, "Transcript unavailable"); l == "" {
		t.Fatalf("top rule should show the error label:\n%s", out)
	}
}

func TestSubscribeErrorEmptyShowsMessage(t *testing.T) {
	m := failedSubscribe(t, streamModel(&failingClient{err: errors.New("boom")}))
	out := viewText(m)
	if !strings.Contains(out, "transcript unavailable: boom") {
		t.Fatalf("pane should show the error:\n%s", out)
	}
	if strings.Contains(out, "Transcript unavailable") {
		t.Fatalf("rule should have no error label without entries:\n%s", out)
	}
}

func TestSubscribeErrorClearsOnResubscribe(t *testing.T) {
	m := failedSubscribe(t, cachedStreamModel(&failingClient{err: errors.New("boom")}))
	m.client = &recordingClient{}
	m, cmd := upd(m, resumeResultMsg{sessionID: "n1:s1"})
	m = liveDeltas(m, cmd, nil)
	if out := viewText(m); strings.Contains(out, "Transcript unavailable") {
		t.Fatalf("a successful subscribe should clear the error label:\n%s", out)
	}
}

func TestSubagentSubscribeErrorStaysOnFrame(t *testing.T) {
	m, _ := upd(cachedStreamModel(&recordingClient{}), resumeResultMsg{sessionID: "n1:s1"})
	m = withTr(m, func(t *transcriptComp) {
		t.transcript.detailStack = []detailFrame{{label: "sub", subID: "sub1", agentID: "a1",
			items: []transcript.Entry{userEntry("f1", "framed")}}}
	})
	m, _ = upd(m, transcriptMsg{id: "n1:s1", subID: "sub1", err: errors.New("boom")})
	if trOf(m).transcript.err != nil {
		t.Fatal("a subagent subscribe error must not set the session stream error")
	}
	if l := lineWith(m.View().Content, "Transcript unavailable"); l == "" {
		t.Fatalf("label should show while the failed frame is on top:\n%s", viewText(m))
	}
	m = withTr(m, func(t *transcriptComp) { t.transcript.detailStack = nil })
	if out := viewText(m); strings.Contains(out, "Transcript unavailable") {
		t.Fatalf("no label after popping the frame:\n%s", out)
	}
}

func TestEmptySubagentFrameShowsSubscribeError(t *testing.T) {
	m, _ := upd(cachedStreamModel(&recordingClient{}), resumeResultMsg{sessionID: "n1:s1"})
	m = withTr(m, func(t *transcriptComp) {
		t.transcript.detailStack = []detailFrame{{label: "sub", subID: "sub1", agentID: "a1"}}
	})
	m, _ = upd(m, transcriptMsg{id: "n1:s1", subID: "sub1", err: errors.New("boom")})
	if l := lineWith(m.View().Content, "Transcript unavailable"); l == "" {
		t.Fatalf("an empty failed frame should still show the error label:\n%s", viewText(m))
	}
}

func TestSubagentSubscribeErrorAfterPopIgnored(t *testing.T) {
	m, _ := upd(cachedStreamModel(&recordingClient{}), resumeResultMsg{sessionID: "n1:s1"})
	m, _ = upd(m, transcriptMsg{id: "n1:s1", subID: "gone", err: errors.New("boom")})
	if trOf(m).transcript.err != nil {
		t.Fatal("an error for an unknown subscription must not set the session stream error")
	}
	if out := viewText(m); strings.Contains(out, "Transcript unavailable") {
		t.Fatalf("no label expected:\n%s", out)
	}
}

func TestSubagentInitialDeltaKeepsMainError(t *testing.T) {
	m := failedSubscribe(t, cachedStreamModel(&failingClient{err: errors.New("boom")}))
	m = withTr(m, func(t *transcriptComp) {
		t.transcript.detailStack = []detailFrame{{label: "sub", subID: "sub1", agentID: "a1"}}
	})
	m, _ = upd(m, transcriptDeltaMsg{ref: subRef{subID: "sub1", sessionID: "n1:s1", agentID: "a1", cacheKey: "n1:s1"},
		delta: api.TranscriptDelta{SubID: "sub1"}, initial: true})
	if trOf(m).transcript.err == nil {
		t.Fatal("a subagent's initial delta must not clear the session stream error")
	}
}

// The session header and its card say an empty context outright, as the dock does.
func TestEmptyContextShowsZeroTokens(t *testing.T) {
	s := session.Session{ID: "n1:s1", Agent: "claude", Summary: &session.Summary{ModelName: "Sonnet 5.5", HasContext: true}}
	if got := ansi.Strip(headerMeta(s)); !strings.Contains(got, "0% ctx") || !strings.Contains(got, "0 tok") {
		t.Errorf("header meta = %q, want 0%% ctx and 0 tok", got)
	}
	s.Summary = &session.Summary{ModelName: "Sonnet 5.5", HasContext: true, ContextPct: 42}
	if got := ansi.Strip(headerMeta(s)); strings.Contains(got, "tok") {
		t.Errorf("header meta = %q: a percent with no token count names no tokens", got)
	}
}
