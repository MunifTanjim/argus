package tui

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/transcript"
)

// liveView is the live transcript of m, bound to m.
func (m *model) liveView() tview {
	t := m.main[m.transcriptAt(isLive)].(transcriptComp)
	return t.bind(&ctx{m: m})
}

// stripAll strips the styles from each line and trims its right end.
func stripAll(lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = strings.TrimRight(ansi.Strip(l), " ")
	}
	return out
}

func namedSession(m model) model {
	return withSession(m, func(s *session.Session) {
		s.Repo, s.Name, s.Branch = "argus", "fix-login", "main"
		s.Summary = &session.Summary{ModelName: "Opus 4.8", HasContext: true, ContextPct: 42}
	})
}

func TestHeaderNamedSession(t *testing.T) {
	m := namedSession(sessionModel(nil))
	lines := stripAll(m.liveView().headerLines())
	if len(lines) != 5 {
		t.Fatalf("want 5 lines: %q", lines)
	}
	want1 := statusGlyph(session.StatusAwaitingInput) + " argus"
	if !strings.Contains(lines[0], want1) {
		t.Fatalf("line 1 = %q", lines[0])
	}
	if strings.TrimSpace(lines[1]) != "fix-login" {
		t.Fatalf("line 2 = %q", lines[1])
	}
	if !strings.Contains(lines[2], Icon.Branch.Glyph+" main · Opus 4.8 · 42% ctx") {
		t.Fatalf("meta = %q", lines[2])
	}
	if !strings.HasPrefix(strings.TrimSpace(lines[3]), "───") {
		t.Fatalf("rule = %q", lines[3])
	}
	if lines[4] != "" {
		t.Fatalf("want a blank last line: %q", lines)
	}
}

func TestHeaderUnnamedSessionHasNoLabelLine(t *testing.T) {
	m := withSession(sessionModel(nil), func(s *session.Session) {
		s.Repo, s.Name, s.Tmux.SessionName, s.Branch = "argus", "", "", "main"
	})
	lines := stripAll(m.liveView().headerLines())
	if len(lines) != 4 {
		t.Fatalf("want 4 lines: %q", lines)
	}
	if !strings.Contains(lines[0], statusGlyph(session.StatusAwaitingInput)+" argus") {
		t.Fatalf("line 1 = %q", lines[0])
	}
	if !strings.Contains(lines[1], Icon.Branch.Glyph+" main") {
		t.Fatalf("line 2 = %q, want the meta", lines[1])
	}
}

func TestHeaderNoMetaDropsLine(t *testing.T) {
	m := withSession(sessionModel(nil), func(s *session.Session) {
		s.Repo, s.Name, s.Frontend = "argus", "fix-login", session.FrontendTmux
	})
	lines := stripAll(m.liveView().headerLines())
	if len(lines) != 4 {
		t.Fatalf("want 4 lines: %q", lines)
	}
	if strings.TrimSpace(lines[1]) != "fix-login" || !strings.HasPrefix(strings.TrimSpace(lines[2]), "───") {
		t.Fatalf("want name then rule: %q", lines)
	}
}

func TestHeaderShowsNodeOnlyWhenGrouped(t *testing.T) {
	node := Icon.Node.Glyph + " mac-mini"
	m := namedSession(sessionModel(nil))
	m = withSession(m, func(s *session.Session) { s.NodeLabel = "mac-mini" })
	if !m.grouped() {
		t.Fatal("want grouped with a node label")
	}
	if l := stripAll(m.liveView().headerLines())[0]; !strings.HasSuffix(l, node) {
		t.Fatalf("grouped line 1 = %q, want the node", l)
	}
	// Ungrouped: no session carries a node label.
	m = withSession(m, func(s *session.Session) { s.NodeLabel = "" })
	if m.grouped() {
		t.Fatal("want ungrouped")
	}
	if l := stripAll(m.liveView().headerLines())[0]; strings.Contains(l, Icon.Node.Glyph) {
		t.Fatalf("ungrouped line 1 = %q, want no node", l)
	}
}

func TestHeaderFrontendWhenNotTmux(t *testing.T) {
	m := namedSession(sessionModel(nil))
	m = withSession(m, func(s *session.Session) { s.Frontend = session.FrontendVSCode })
	if l := stripAll(m.liveView().headerLines())[2]; !strings.HasSuffix(l, " · vscode") {
		t.Fatalf("meta = %q, want the frontend last", l)
	}
	m = withSession(m, func(s *session.Session) { s.Frontend = session.FrontendTmux })
	if l := stripAll(m.liveView().headerLines())[2]; strings.Contains(l, "tmux") {
		t.Fatalf("meta = %q, want no tmux", l)
	}
}

func TestHeaderTextAlignsWithRows(t *testing.T) {
	m := namedSession(sessionModel(nil))
	m = withSession(m, func(s *session.Session) { s.NodeLabel = "mac-mini" })
	m = withEntries(m, []transcript.Entry{{ID: "t", Kind: transcript.EntryText, Text: strings.Repeat("x", 1000)}})
	v := m.liveView()
	header := stripAll(v.headerLines())
	mark := statusGlyph(session.StatusAwaitingInput)
	if col := ansi.StringWidth(header[0][:strings.Index(header[0], mark)]); col != m.transcriptTextX() {
		t.Fatalf("mark column = %d, want %d", col, m.transcriptTextX())
	}
	lines, first, _ := v.layoutEntries()
	row := strings.TrimRight(ansi.Strip(lines[first[0]]), " ")
	if !strings.HasSuffix(row, "x") {
		t.Fatalf("want a full-width row: %q", row)
	}
	if got, want := ansi.StringWidth(header[0]), ansi.StringWidth(row); got != want {
		t.Fatalf("node ends at %d, want the row's last text cell %d", got, want)
	}
	if got, want := ansi.StringWidth(header[3]), ansi.StringWidth(row); got != want {
		t.Fatalf("rule ends at %d, want %d", got, want)
	}
}

// longSession is a named session with a transcript taller than the view.
func longSession() model {
	m := namedSession(sessionModel(nil))
	var es []transcript.Entry
	for i := range 40 {
		es = append(es, transcript.Entry{ID: fmt.Sprintf("u%d", i), Kind: transcript.EntryUser, Text: fmt.Sprintf("prompt %d", i)})
	}
	return withEntries(m, es)
}

func TestHeaderBackOnTopRow(t *testing.T) {
	for _, tc := range []struct {
		name string
		top  func(model) model
	}{
		{"gg", func(m model) model { return typeKeys(m, "gg") }},
		{"k", func(m model) model {
			for range 200 {
				m = typeKeys(m, "k")
			}
			return m
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := typeKeys(longSession(), "G")
			if trOf(m).transcript.scroll == 0 {
				t.Fatal("want scrolled down after G")
			}
			m = tc.top(m)
			if tr := trOf(m); tr.transcript.cursor != 0 || tr.transcript.scroll != 0 {
				t.Fatalf("cursor, scroll = %d, %d, want 0, 0", tr.transcript.cursor, tr.transcript.scroll)
			}
			view := ansi.Strip(m.liveView().historyBody())
			if first := strings.Split(view, "\n")[0]; !strings.Contains(first, "argus") {
				t.Fatalf("first line = %q, want the repo", first)
			}
		})
	}
}

func TestHeaderNotOnDrilled(t *testing.T) {
	m := namedSession(sessionModel(nil))
	m = withTr(m, func(t *transcriptComp) { t.sessionSub = subRef{subID: "sub1"} })
	if got := m.liveView().headerLines(); len(got) != 0 {
		t.Fatalf("drilled header = %q, want none", got)
	}
}

func TestHeaderNeedsTheSession(t *testing.T) {
	m := sessionModel(nil)
	delete(m.sessions, "s1")
	if got := m.liveView().headerLines(); len(got) != 0 {
		t.Fatalf("header = %q, want none without the session", got)
	}
}

func TestHeaderOverEmptyTranscript(t *testing.T) {
	m := withEntries(namedSession(sessionModel(nil)), nil)
	v := m.liveView()
	header := v.headerLines()
	lines := strings.Split(v.historyBody(), "\n")
	if len(lines) <= len(header) {
		t.Fatalf("view = %q", lines)
	}
	for i, l := range header {
		if lines[i] != l {
			t.Fatalf("line %d = %q, want the header %q", i, lines[i], l)
		}
	}
	if !strings.Contains(ansi.Strip(lines[len(header)]), "(no transcript yet)") {
		t.Fatalf("line after the header = %q, want the notice", lines[len(header)])
	}
}

func TestHeaderOverErrorNotice(t *testing.T) {
	m := withEntries(namedSession(sessionModel(nil)), nil)
	m = withTr(m, func(t *transcriptComp) { t.transcript.err = errors.New("boom") })
	v := m.liveView()
	header := v.headerLines()
	lines := strings.Split(v.historyBody(), "\n")
	if len(header) == 0 || len(lines) <= len(header) {
		t.Fatalf("view = %q", lines)
	}
	for i, l := range header {
		if lines[i] != l {
			t.Fatalf("line %d = %q, want the header %q", i, lines[i], l)
		}
	}
	if !strings.Contains(ansi.Strip(lines[len(header)]), "transcript unavailable: boom") {
		t.Fatalf("line after the header = %q, want the error notice", lines[len(header)])
	}
}

// A selection never reaches into the header: a position above the first row
// snaps to the row's first line.
func TestHeaderNeverCopied(t *testing.T) {
	for _, keys := range []string{"vkkkk0y", "Vkkkky"} {
		got := captureClipboard(t)
		m := namedSession(sessionModel(nil))
		m = withEntries(m, []transcript.Entry{{ID: "t1", Kind: transcript.EntryText, Text: "alpha beta gamma"}})
		m.View()
		m, cmd := typeKeysCmd(m, keys)
		runAll(m, cmd)
		if len(*got) != 1 || strings.Contains((*got)[0], "argus") || strings.Contains((*got)[0], "fix-login") {
			t.Fatalf("%s: clipboard = %q, want one copy without the header", keys, *got)
		}
	}
}

func TestTopBarSwapsWhenHeaderScrollsAway(t *testing.T) {
	m := longSession()
	if title := ansi.Strip(m.frameTitle()); strings.Contains(title, "fix-login") {
		t.Fatalf("scroll 0: title = %q, want no session name", title)
	}
	// A file over the transcript hides the header, so the top bar names the session.
	if title := ansi.Strip(withFile(m, fileComp{path: "a.go", lines: []string{"x"}}).frameTitle()); !strings.Contains(title, "fix-login") {
		t.Fatalf("file over the header: title = %q, want the session name", title)
	}
	// The header's last line is blank: once only it shows, the top bar
	// names the session; while the rule above it shows, it names nothing.
	header := m.liveView().headerLines()
	n := len(header)
	if strings.TrimSpace(ansi.Strip(header[n-1])) != "" || strings.TrimSpace(ansi.Strip(header[n-2])) == "" {
		t.Fatalf("want a blank last header line under a text line: %q", header)
	}
	m = withTr(m, func(t *transcriptComp) { t.transcript.scroll = n - 2 })
	if title := ansi.Strip(m.frameTitle()); strings.Contains(title, "fix-login") {
		t.Fatalf("rule in view: title = %q, want no session name", title)
	}
	m = withTr(m, func(t *transcriptComp) { t.transcript.scroll = n - 1 })
	mark, _ := m.sessionMark(m.sessions["s1"])
	if title := ansi.Strip(m.frameTitle()); !strings.Contains(title, mark+" fix-login") {
		t.Fatalf("only the blank line in view: title = %q, want %q", title, mark+" fix-login")
	}

	// A short stream draws at scroll 0 whatever scroll it holds, so its
	// header shows and the top bar names nothing.
	m = namedSession(sessionModel(nil))
	m = withTr(m, func(t *transcriptComp) { t.transcript.scroll = 100 })
	if title := ansi.Strip(m.frameTitle()); strings.Contains(title, "fix-login") {
		t.Fatalf("short stream, stale scroll: title = %q, want no session name", title)
	}
}

// Once the header scrolls away, the top bar adds the repo and the branch
// after the session's name while they fit, and drops the branch first.
func TestTopBarAddsRepoAndBranch(t *testing.T) {
	m := longSession()
	m = withTr(m, func(t *transcriptComp) { t.transcript.scroll = len(m.liveView().headerLines()) })
	if title := ansi.Strip(m.frameTitle()); !strings.Contains(title, "fix-login  argus  main") {
		t.Fatalf("title = %q, want the name, the repo and the branch", title)
	}
	if got := withDetail("fix-login", []string{"argus", "main"}, len("fix-login  argus")); ansi.Strip(got) != "fix-login  argus" {
		t.Errorf("no room for the branch: %q, want the repo alone", ansi.Strip(got))
	}
	if got := withDetail("fix-login", []string{"argus", "main"}, len("fix-login  arg")); ansi.Strip(got) != "fix-login" {
		t.Errorf("no room for the repo: %q, want the name alone", ansi.Strip(got))
	}
	// An unnamed session's title is its repo, so only the branch follows it.
	m = withSession(m, func(s *session.Session) { s.Name, s.Tmux.SessionName = "", "" })
	if title := ansi.Strip(m.frameTitle()); !strings.Contains(title, "argus  main") || strings.Contains(title, "argus  argus") {
		t.Errorf("unnamed: title = %q, want the repo once, then the branch", title)
	}
}
