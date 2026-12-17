package tui

import (
	"fmt"
	"image/color"
	"strings"
	"testing"
	"time"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/session"
)

// sessionCard draws a session as the app's SessionCard: the status frame
// around the session body.
func (m model) sessionCard(s session.Session, selected bool, cardW int, showAgent, showNode bool) string {
	f, body := m.sessionCardParts(s, selected, cardW, showAgent, showNode)
	return m.statusCard(f, body, cardW)
}

// hasBg reports whether out sets c as a background anywhere. The drawn frame
// merges SGR sequences, so match the color parameters, not a whole sequence.
func hasBg(out string, c color.Color) bool {
	return strings.Contains(out, strings.TrimSuffix(strings.TrimPrefix(bgPrefix(c), "\x1b["), "m"))
}

func agoISO(d time.Duration) string { return time.Now().Add(-d).UTC().Format(time.RFC3339) }

func bodySession() session.Session {
	return session.Session{
		ID: "n1:s1", Agent: "claude", Status: session.StatusIdle, Repo: "argus", Name: "fix-login",
		Summary: &session.Summary{
			ModelName: "Opus 4.8", HasContext: true, ContextPct: 34, Tokens: 12300,
			Task: "Fix the login redirect", LastActivity: agoISO(2*time.Minute + 5*time.Second),
		},
	}
}

func plainLines(lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = ansi.Strip(l)
	}
	return out
}

func TestSessionBodyNamed(t *testing.T) {
	m := cardModel(styleStripe)
	got := plainLines(m.sessionBody(bodySession(), 46, false, false))
	want := []string{
		"○ argus" + strings.Repeat(" ", 46-lipgloss.Width("○ argus")-2) + "2m",
		"fix-login",
		"Fix the login redirect",
		"Claude · Opus 4.8 · 34% ctx · 12.3k tok",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("body =\n%q\nwant\n%q", got, want)
	}
}

func TestSessionBodyUnnamed(t *testing.T) {
	m := cardModel(styleStripe)
	s := bodySession()
	s.Name = ""
	s.Status = session.StatusAwaitingInput
	lines := m.sessionBody(s, 46, false, false)
	if len(lines) != 3 {
		t.Fatalf("lines = %q, want 3", plainLines(lines))
	}
	if !inCardText(lines[0], "argus") {
		t.Errorf("line 1 should show the repo in the card text color: %q", lines[0])
	}
}

func TestSessionBodyTaskWraps(t *testing.T) {
	m := cardModel(styleStripe)
	s := bodySession()
	s.Summary.Task = strings.Repeat("redirect loop after the callback ", 8)
	got := plainLines(m.sessionBody(s, 30, false, false))
	if len(got) != 5 {
		t.Fatalf("lines = %q, want header, name, two task lines, meta", got)
	}
	if !strings.HasSuffix(got[3], "…") || strings.HasSuffix(got[2], "…") {
		t.Errorf("task lines = %q, want the second to end with …", got[2:4])
	}
	for i, l := range got {
		if w := lipgloss.Width(l); w > 30 {
			t.Errorf("line %d is %d wide: %q", i, w, l)
		}
	}
}

func TestSessionBodyNoSummary(t *testing.T) {
	m := cardModel(styleStripe)
	s := bodySession()
	s.Summary = nil
	got := plainLines(m.sessionBody(s, 46, false, false))
	if len(got) != 3 || got[2] != "Claude" {
		t.Fatalf("lines = %q, want header, name, and the agent as meta", got)
	}
	s.Name = ""
	got = plainLines(m.sessionBody(s, 46, false, false))
	if len(got) != 2 || got[1] != "Claude" {
		t.Fatalf("lines = %q, want header and the agent as meta", got)
	}
	if strings.Contains(strings.Join(got, "\n"), "(idle)") {
		t.Errorf("(idle) should be gone: %q", got)
	}
}

func TestSessionBodyNarrowKeepsTime(t *testing.T) {
	m := cardModel(styleStripe)
	s := bodySession()
	s.Repo = strings.Repeat("r", 40)
	s.NodeLabel = strings.Repeat("n", 20)
	l1 := ansi.Strip(m.sessionBody(s, 28, false, true)[0])
	if w := lipgloss.Width(l1); w > 28 {
		t.Fatalf("line 1 is %d wide: %q", w, l1)
	}
	if !strings.Contains(l1, " 2m ") || !strings.Contains(l1, "r…") || !strings.HasSuffix(l1, "…") {
		t.Errorf("line 1 = %q, want the title and node cut and the time kept", l1)
	}
}

func TestSessionBodyFilled(t *testing.T) {
	m := cardModel(styleFilled)
	got := plainLines(m.sessionBody(bodySession(), 46, false, false))
	if strings.Contains(got[0], "2m") {
		t.Errorf("filled header should have no time: %q", got[0])
	}
	if meta := got[len(got)-1]; meta != "Opus 4.8  ·  34% ctx  ·  12.3k tok" {
		t.Errorf("filled meta = %q", meta)
	}
	got = plainLines(m.sessionBody(bodySession(), 46, true, false))
	if !strings.HasSuffix(got[0], "Claude") {
		t.Errorf("filled header should end with the agent badge: %q", got[0])
	}
}

func hiddenMetaModel(style statusStyle) model {
	m := cardModel(style)
	m.appearance.hideSessionCardMeta = true
	return m
}

func TestSessionBodyHiddenMeta(t *testing.T) {
	m := hiddenMetaModel(styleStripe)
	got := plainLines(m.sessionBody(bodySession(), 46, false, false))
	want := []string{
		"○ argus" + strings.Repeat(" ", 46-lipgloss.Width("○ argus")-2) + "2m",
		"fix-login",
		"Fix the login redirect",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("body =\n%q\nwant\n%q", got, want)
	}
}

func TestSessionBodyHiddenMetaKeepsHighContext(t *testing.T) {
	for _, style := range []statusStyle{styleStripe, styleFilled} {
		for _, pct := range []float64{79, 80} {
			s := bodySession()
			s.Summary.ContextPct = pct
			got := plainLines(hiddenMetaModel(style).sessionBody(s, 46, false, false))
			if len(got) != 3 {
				t.Errorf("%s %v%%: want header, name and task only, got %q", style, pct, got)
				continue
			}
			want := fmt.Sprintf("%v%% ctx", pct)
			if style != styleFilled {
				want += "  2m"
			}
			if pct < highContextPct {
				if strings.Contains(strings.Join(got, "\n"), "ctx") {
					t.Errorf("%s %v%%: a low context should be hidden: %q", style, pct, got)
				}
			} else if !strings.HasSuffix(got[0], want) {
				t.Errorf("%s %v%%: line 1 should end with %q: %q", style, pct, want, got[0])
			}
		}
	}
}

func TestSessionBodyHiddenMetaAgentBesideTitle(t *testing.T) {
	m := hiddenMetaModel(styleStripe)
	s := bodySession()
	s.Name = ""
	got := plainLines(m.sessionBody(s, 46, true, false))
	if !strings.HasPrefix(got[0], "○ argus · Claude ") {
		t.Errorf("header should name the agent beside the repo: %q", got[0])
	}
	// One agent in the list: no tag.
	got = plainLines(m.sessionBody(s, 46, false, false))
	if strings.Contains(got[0], "Claude") {
		t.Errorf("header should not name the only agent: %q", got[0])
	}
	// A long repo gives way to the tag, and the time stays.
	s.Repo = strings.Repeat("r", 60)
	got = plainLines(m.sessionBody(s, 30, true, false))
	if !strings.Contains(got[0], "… · Claude") || !strings.HasSuffix(got[0], "2m") {
		t.Errorf("long repo should be cut before the tag: %q", got[0])
	}
}

func TestHomeCursorCardFullyVisible(t *testing.T) {
	m := homeTestModel()
	m.height = 20
	m.sessions = map[string]session.Session{}
	m.order = nil
	for i := range 12 {
		id := fmt.Sprintf("n1:s%02d", i)
		m.sessions[id] = session.Session{ID: id, WorkspaceID: "n1:w1", Repo: "repo", Name: fmt.Sprintf("name-%02d", i), Agent: "claude", Status: session.StatusIdle}
		m.order = append(m.order, id)
	}
	m = withHome(m, homeComp{cursor: 11})
	rows := strings.Split(ansi.Strip(m.View().Content), "\n")
	at := -1
	for i, r := range rows {
		if strings.Contains(r, "name-11") {
			at = i
		}
	}
	if at < 0 {
		t.Fatalf("the cursor card's name is not drawn:\n%s", strings.Join(rows, "\n"))
	}
	for _, r := range rows[at+1:] {
		if strings.Contains(r, "▀▀▀") {
			return
		}
	}
	t.Fatalf("the cursor card's bottom edge is not drawn:\n%s", strings.Join(rows, "\n"))
}

func TestSessionBodyQuietTitleStyle(t *testing.T) {
	m := cardModel(styleStripe)
	s := bodySession()
	s.Name = ""
	lines := m.sessionBody(s, 46, false, false)
	if want := lipgloss.NewStyle().Foreground(ColorQuietTitle).Render("argus"); !strings.Contains(lines[0], want) {
		t.Errorf("idle title should use the quiet title color: %q", lines[0])
	}
	s.Status = session.StatusWorking
	lines = m.sessionBody(s, 46, false, false)
	if !inCardText(lines[0], "argus") {
		t.Errorf("working title should be in the card text color: %q", lines[0])
	}
}

func TestSessionBodyOfflineMuted(t *testing.T) {
	m := cardModel(styleStripe)
	s := bodySession()
	s.Offline = true
	lines := m.sessionBody(s, 46, false, false)
	muted := func(text string) string { return lipgloss.NewStyle().Foreground(ColorTextMuted).Render(text) }
	if !strings.Contains(lines[2], muted("Fix the login redirect")) {
		t.Errorf("offline task should be muted: %q", lines[2])
	}
	meta := lines[3]
	for _, part := range []string{"Claude", "Opus 4.8", "34% ctx", "12.3k tok"} {
		if !strings.Contains(meta, muted(part)) {
			t.Errorf("offline meta %q should be muted: %q", part, meta)
		}
	}
}

func TestCardHeaderWideMarkFits(t *testing.T) {
	m := cardModel(styleStripe)
	s := bodySession()
	s.Name = ""
	s.Repo = strings.Repeat("r", 40)
	l1 := m.cardHeader(s, 30, "◆◆", ColorAccent, StyleDim, "", []string{"2m"})[0]
	if w := lipgloss.Width(l1); w > 30 {
		t.Errorf("line 1 is %d wide with a 2-cell mark: %q", w, ansi.Strip(l1))
	}
}
