package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/transcript"
)

var (
	headerProj    = session.HistoryProject{NodeID: "n1", NodeLabel: "mini", ProjectDir: "/p", Label: "argus", Cwd: "/repo"}
	headerSession = session.HistorySession{
		SessionID: "h1", Agent: "claude", Title: "fix the login", FirstMessage: "please fix the login",
		ModelName: "Opus 4.8", TurnCount: 14, DurationMs: 72 * 60 * 1000, Tokens: 12300,
		LastActivity: "2026-03-10T09:05:00Z", TranscriptPath: "/p/h1.jsonl",
	}
)

func pinClock(t *testing.T, now time.Time) {
	old := clockNow
	clockNow = func() time.Time { return now }
	t.Cleanup(func() { clockNow = old })
}

// pastOver is model m with past session s of project p open over History
// scope h, holding n user prompts.
func pastOver(m model, h historyComp, p session.HistoryProject, s session.HistorySession, n int) model {
	m.main = backStack{homeComp{}, h, newHistoryTranscript(p, s)}
	var es []transcript.Entry
	for i := range n {
		es = append(es, transcript.Entry{ID: fmt.Sprintf("u%d", i), Kind: transcript.EntryUser, Text: fmt.Sprintf("prompt %d", i)})
	}
	return withEntries(m, es)
}

func TestHistoryHeaderLines(t *testing.T) {
	pinClock(t, time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC))
	m := pastOver(homeTestModel(), historyComp{}, headerProj, headerSession, 3)
	lines := stripAll(tvOf(&m).headerLines())
	if len(lines) != 5 {
		t.Fatalf("want 5 lines: %q", lines)
	}
	l1 := strings.TrimSpace(lines[0])
	if !strings.HasPrefix(l1, "argus") || !strings.HasSuffix(l1, Icon.Node.Glyph+" mini") {
		t.Fatalf("line 1 = %q, want the project left and the node right", lines[0])
	}
	if strings.TrimSpace(lines[1]) != "fix the login" {
		t.Fatalf("line 2 = %q", lines[1])
	}
	want := "Claude · Opus 4.8 · 14 turns · 1h 12m · 12.3k tok · Today 09:05"
	if strings.TrimSpace(lines[2]) != want {
		t.Fatalf("line 3 = %q, want %q", lines[2], want)
	}
	if !strings.HasPrefix(strings.TrimSpace(lines[3]), "───") {
		t.Fatalf("rule = %q", lines[3])
	}
	if lines[4] != "" {
		t.Fatalf("want a blank last line: %q", lines)
	}
	for _, g := range []string{"○", statusGlyph(session.StatusIdle)} {
		if strings.Contains(lines[0]+lines[1], g) {
			t.Fatalf("want no status mark: %q", lines)
		}
	}

	// The title is bold; the first message stands in for a missing title, and
	// empty meta parts are left out.
	raw := m.historyHeaderBlock(headerSession, headerProj, 80, true)
	if !strings.Contains(raw[1], lipgloss.NewStyle().Bold(true).Render("fix the login")) {
		t.Fatalf("title not bold: %q", raw[1])
	}
	bare := session.HistorySession{FirstMessage: "please fix the login", TurnCount: 1}
	got := stripAll(m.historyHeaderBlock(bare, headerProj, 80, true))
	if len(got) != 3 || strings.TrimSpace(got[1]) != "please fix the login" || strings.TrimSpace(got[2]) != "1 turn" {
		t.Fatalf("bare header = %q", got)
	}
	// withTime false drops the last-activity time.
	got = stripAll(m.historyHeaderBlock(headerSession, headerProj, 80, false))
	if strings.Contains(got[2], "Today") {
		t.Fatalf("withTime false: meta = %q", got[2])
	}
}

func TestHistoryHeaderTopBar(t *testing.T) {
	m := pastOver(homeTestModel(), historyComp{projectID: "n1:p1"}, headerProj, headerSession, 40)
	scope, _ := m.main[1].(historyComp).paneHeader(&ctx{m: &m}, m.mainRect().Dx())
	if scope == "" {
		t.Fatal("want a scope header to compare")
	}
	if title := ansi.Strip(m.frameTitle()); !strings.Contains(title, ansi.Strip(scope)) || strings.Contains(title, "fix the login") {
		t.Fatalf("header in view: title = %q, want the scope header %q", title, ansi.Strip(scope))
	}
	n := len(tvOf(&m).headerLines())
	m = withTr(m, func(t *transcriptComp) { t.transcript.scroll = n - 1 })
	if title := ansi.Strip(m.frameTitle()); !strings.Contains(title, "fix the login") {
		t.Fatalf("header scrolled out: title = %q, want the session title", title)
	}
}

func TestHistoryNoBreadcrumb(t *testing.T) {
	m := historyTranscript(false)
	out := ansi.Strip(m.View().Content)
	if strings.Contains(out, "history · ") {
		t.Fatalf("breadcrumb still drawn:\n%s", out)
	}
}

func TestViewerHeader(t *testing.T) {
	pinClock(t, time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC))
	m := historyTranscript(true)
	p := headerProj
	p.NodeID, p.NodeLabel = "", ""
	m = withTr(m, func(t *transcriptComp) {
		t.history.project = p
		t.history.openSession = headerSession
	})
	want := stripAll(m.historyHeaderBlock(headerSession, p, 40, true))
	if strings.TrimSpace(want[0]) != "argus" {
		t.Fatalf("viewer line 1 = %q, want the project and no node", want[0])
	}
	out := ansi.Strip(m.View().Content)
	for _, l := range []string{"fix the login", "Claude · Opus 4.8 · 14 turns · 1h 12m · 12.3k tok · Today 09:05"} {
		if !strings.Contains(out, l) {
			t.Fatalf("viewer lacks %q:\n%s", l, out)
		}
	}
	if strings.Contains(strings.Split(out, "\n")[0], "fix the login") {
		t.Fatalf("header in view: title line = %q, want no session title", strings.Split(out, "\n")[0])
	}

	// Scrolled past the header, the viewer's title line names the session.
	m = pastOver(m, historyComp{}, p, headerSession, 40)
	m.main = backStack{m.main.top()}
	n := len(tvOf(&m).headerLines())
	m = withTr(m, func(t *transcriptComp) { t.transcript.scroll = n - 1 })
	if first := strings.Split(ansi.Strip(m.View().Content), "\n")[0]; !strings.Contains(first, "Argus  fix the login") {
		t.Fatalf("header scrolled out: title line = %q, want the session title", first)
	}
}

// pastViewportCases are the past transcript's frames whose viewport ends just
// above the resume bar when it shows, then the blank row and the footer:
// framed over History, resumable (with the bar), and the viewer (never a bar).
var pastViewportCases = []struct {
	name      string
	viewer    bool
	resumable bool
	bar       int // the resume bar's rows under the viewport
}{
	{"framed", false, false, 0},
	{"resumable", false, true, resumeBarRows},
	{"viewer", true, false, 0},
	{"viewer resumable", true, true, 0},
}

func TestPastViewportHeight(t *testing.T) {
	for _, tc := range pastViewportCases {
		t.Run(tc.name, func(t *testing.T) {
			m := homeTestModel()
			m.viewer = tc.viewer
			s := headerSession
			s.Resumable = tc.resumable
			m = pastOver(m, historyComp{}, headerProj, s, 40)
			if tc.viewer {
				m.main = backStack{m.main.top()}
			}
			m = typeKeys(m, "G")
			lines := strings.Split(ansi.Strip(m.View().Content), "\n")
			if len(lines) != m.height {
				t.Fatalf("lines = %d, want %d", len(lines), m.height)
			}
			// The last rows: the viewport's last, the bar, the border row (a
			// blank row in the bare viewer), the footer. The selected prompt's band ends the viewport: its text,
			// then its padding row.
			last := len(lines) - 1 - footerRows - tc.bar
			if !strings.Contains(lines[last-1], "prompt 39") || !strings.HasSuffix(strings.TrimRight(lines[last], " "), GlyphAccentBarFocused) {
				t.Fatalf("rows %d-%d = %q, want prompt 39's band:\n%s", last-1, last, lines[last-1:last+1], strings.Join(lines, "\n"))
			}
			if tc.bar > 0 {
				bar := lines[last+1 : last+1+tc.bar]
				if len(bar) != 4 || strings.Trim(bar[0], " │") != "" || !strings.Contains(bar[1], "───") || !strings.Contains(bar[2], "▶ Resume") || !strings.Contains(bar[3], "───") {
					t.Fatalf("bar rows = %q, want a blank row, rule, resume line, rule", bar)
				}
			}
			row := lines[last+1+tc.bar]
			if tc.viewer && strings.TrimSpace(row) != "" {
				t.Fatalf("row %d = %q, want the blank row above the footer", last+1+tc.bar, row)
			}
			if !tc.viewer && !isFrameRule(row) {
				t.Fatalf("row %d = %q, want the border row above the footer", last+1+tc.bar, row)
			}
		})
	}
}

// A title with line breaks shows as one line: the header keeps its height and
// the top bar its row.
func TestHistoryHeaderFlattensTitle(t *testing.T) {
	s := headerSession
	s.Title = "fix the\nlogin  bug"
	m := pastOver(homeTestModel(), historyComp{projectID: "n1:p1"}, headerProj, s, 40)
	lines := strings.Split(strings.Join(stripAll(tvOf(&m).headerLines()), "\n"), "\n")
	if len(lines) != 5 || strings.TrimSpace(lines[1]) != "fix the login bug" {
		t.Fatalf("want 5 lines with a one-line title: %q", lines)
	}
	n := len(tvOf(&m).headerLines())
	m = withTr(m, func(t *transcriptComp) { t.transcript.scroll = n - 1 })
	if title := ansi.Strip(m.frameTitle()); !strings.Contains(title, "fix the login bug") || strings.Contains(title, "\n") {
		t.Fatalf("top bar title = %q, want the flat session title", title)
	}
}
