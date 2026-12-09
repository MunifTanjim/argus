package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/session"
)

func goldenSessions() []struct {
	s   session.Session
	sel bool
} {
	idle := bodySession()
	idle.Summary.LastActivity = agoISO(2*time.Minute + 30*time.Second)
	working := session.Session{
		ID: "n1:s2", Agent: "claude", Status: session.StatusWorking, Repo: "argus",
		Summary: &session.Summary{Task: "Tidy the card tests", LastActivity: agoISO(30 * time.Second)},
	}
	offline := bodySession()
	offline.ID = "n1:s3"
	offline.Name = "old-branch"
	offline.Offline = true
	offline.Summary.LastActivity = agoISO(2*time.Hour + 30*time.Minute)
	perm := blockedPerm()
	question := blockedSession(&session.Interaction{
		Kind: session.InteractionQuestion,
		Questions: []session.QuestionSpec{
			{Question: "Which store should hold the cache?", Options: []string{"Memory", "SQLite", "Redis", "Postgres", "Files"}},
		},
	})
	question.Summary = &session.Summary{LastActivity: agoISO(5*time.Minute + 30*time.Second)}
	plan := blockedSession(&session.Interaction{Kind: session.InteractionPlan, Plan: "# Plan\n\n- split the store\n- add tests\n- update docs"})
	plan.Summary = &session.Summary{LastActivity: agoISO(10*time.Minute + 30*time.Second)}
	return []struct {
		s   session.Session
		sel bool
	}{
		{idle, false},
		{idle, true},
		{working, false},
		{offline, false},
		{perm, false},
		{question, false},
		{plan, false},
	}
}

func TestCardGoldens(t *testing.T) {
	for _, style := range []statusStyle{styleStripe, styleDot, styleFilled} {
		m := cardModel(style)
		m.spin = 0
		sep := "\n"
		if m.cardGap() {
			sep = "\n\n"
		}
		var cards []string
		for _, c := range goldenSessions() {
			cards = append(cards, m.sessionCard(c.s, c.sel, 60, true, true))
		}
		assertGoldenText(t, "cards-"+string(style), strings.Join(cards, sep)+"\n")
	}
}
