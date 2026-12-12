package tui

import (
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/session"
)

func resumableSession() session.HistorySession {
	s := headerSession
	s.Resumable = true
	return s
}

// barRow is the screen row of the resume bar's middle line in m's frame, or -1.
func barRow(m model) int {
	for y, l := range strings.Split(ansi.Strip(m.View().Content), "\n") {
		if strings.Contains(l, "▶ Resume") {
			return y
		}
	}
	return -1
}

func TestResumeBarShown(t *testing.T) {
	m := pastOver(homeTestModel(), historyComp{}, headerProj, resumableSession(), 3)
	lines := strings.Split(ansi.Strip(m.View().Content), "\n")
	y := len(lines) - 1 - footerRows - 1 // the bar's middle line
	mid := strings.TrimSpace(lines[y][max(0, strings.Index(lines[y], "▶")):])
	if !strings.HasPrefix(mid, "▶ Resume  "+Icon.Node.Glyph+" mini · /repo") || !strings.HasSuffix(mid, " R") {
		t.Fatalf("bar line = %q", lines[y])
	}
	if !strings.Contains(lines[y-1], "───") || !strings.Contains(lines[y+1], "───") {
		t.Fatalf("bar rules = %q / %q", lines[y-1], lines[y+1])
	}
	if strings.Trim(lines[y-2], " │") != "" {
		t.Fatalf("row above the bar = %q, want blank, as above the dock", lines[y-2])
	}
	if got, want := tvOf(&m).viewportHeight(), m.sessionRows()-resumeBarRows; got != want {
		t.Fatalf("viewport = %d, want %d (the bar takes %d rows)", got, want, resumeBarRows)
	}
}

func TestResumeBarHidden(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*session.HistorySession, *session.HistoryProject)
	}{
		{"not resumable", func(s *session.HistorySession, _ *session.HistoryProject) { s.Resumable = false }},
		{"no cwd", func(_ *session.HistorySession, p *session.HistoryProject) { p.Cwd = "" }},
		{"missing", func(_ *session.HistorySession, p *session.HistoryProject) { p.Missing = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, p := resumableSession(), headerProj
			tc.edit(&s, &p)
			if historyResumable(s, p) {
				t.Fatal("want not resumable")
			}
			m := pastOver(homeTestModel(), historyComp{}, p, s, 3)
			if y := barRow(m); y >= 0 {
				t.Fatalf("bar drawn at row %d", y)
			}
			if got, want := tvOf(&m).viewportHeight(), m.sessionRows(); got != want {
				t.Fatalf("viewport = %d, want the full %d", got, want)
			}
		})
	}
}

func TestResumeBarClick(t *testing.T) {
	m := withMouse(pastOver(homeTestModel(), historyComp{}, headerProj, resumableSession(), 3))
	y := barRow(m)
	if y < 0 {
		t.Fatal("no bar")
	}
	x := m.mainRect().Min.X + m.transcriptTextX() + 2
	// The rules around the line do not resume.
	for _, ry := range []int{y - 1, y + 1} {
		rc := &recordingClient{}
		m.client = rc
		_, cmd := click(m, x, ry)
		runAll(m, cmd)
		if slices.Contains(rc.calls, api.MethodSessionResume) {
			t.Fatalf("a click on row %d resumed", ry)
		}
	}
	rc := &recordingClient{}
	m.client = rc
	_, cmd := click(m, x, y)
	runAll(m, cmd)
	if !slices.Contains(rc.calls, api.MethodSessionResume) {
		t.Fatalf("a click on the bar did not resume: calls = %v", rc.calls)
	}
}

func TestResumeBarViewer(t *testing.T) {
	m := homeTestModel()
	m.viewer = true
	m = pastOver(m, historyComp{}, headerProj, resumableSession(), 3)
	m.main = backStack{m.main.top()}
	if y := barRow(m); y >= 0 {
		t.Fatalf("viewer drew a bar at row %d", y)
	}
}

func TestResumeBarNarrow(t *testing.T) {
	m := pastOver(homeTestModel(), historyComp{}, headerProj, resumableSession(), 3)
	bar, _ := tvOf(&m).resumeBar(20)
	for _, l := range bar {
		if w := ansi.StringWidth(l); w > 20 {
			t.Fatalf("bar line %q is %d wide, want at most 20", ansi.Strip(l), w)
		}
	}
	if mid := strings.TrimRight(ansi.Strip(bar[1]), " "); !strings.HasSuffix(mid, " R") || !strings.HasPrefix(mid, "▶") {
		t.Fatalf("narrow bar line = %q, want it to start with ▶ and end with R", mid)
	}
}

func TestResumeBarInDetailView(t *testing.T) {
	m := pastOver(homeTestModel(), historyComp{}, headerProj, resumableSession(), 3)
	m = pressKeys(typeKeys(m, "gg"), keyMsg("enter"))
	if trOf(m).historyView != histDetail {
		t.Fatal("want the detail view open")
	}
	if barRow(m) < 0 {
		t.Fatal("want the bar under the detail view")
	}
}

func TestResumeBarHiddenUnderRedactList(t *testing.T) {
	m := pastOver(homeTestModel(), historyComp{}, headerProj, resumableSession(), 3)
	m.redactMode = true
	m = withTr(m, func(t *transcriptComp) { t.redact.listActive = true })
	if y := barRow(m); y >= 0 {
		t.Fatalf("bar drawn at row %d over the redact list", y)
	}
	if got, want := tvOf(&m).viewportHeight(), m.sessionRows(); got != want {
		t.Fatalf("viewport = %d, want the full %d", got, want)
	}
}

func TestHistoryResumeBlock(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*session.HistorySession, *session.HistoryProject)
		want string
	}{
		{"resumable", func(*session.HistorySession, *session.HistoryProject) {}, ""},
		{"not resumable", func(s *session.HistorySession, _ *session.HistoryProject) { s.Resumable = false }, "resume not supported for this session"},
		{"no cwd", func(_ *session.HistorySession, p *session.HistoryProject) { p.Cwd = "" }, "resume unavailable: unknown working directory"},
		{"missing", func(_ *session.HistorySession, p *session.HistoryProject) { p.Missing = true }, "resume unavailable: directory no longer exists"},
	} {
		s, p := resumableSession(), headerProj
		tc.edit(&s, &p)
		if got := historyResumeBlock(s, p); got != tc.want {
			t.Errorf("%s: block = %q, want %q", tc.name, got, tc.want)
		}
		if historyResumable(s, p) != (tc.want == "") {
			t.Errorf("%s: resumable = %v", tc.name, historyResumable(s, p))
		}
	}
}
