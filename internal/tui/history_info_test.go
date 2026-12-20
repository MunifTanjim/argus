package tui

import (
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/session"
)

// popupLines draws p alone on m's screen and returns its rows, stripped of
// styles and of the border.
func popupLines(m model, p popup) []string {
	scr := uv.NewScreenBuffer(m.width, m.height)
	p.draw(&ctx{m: &m}, scr, scr.Bounds())
	var out []string
	for _, l := range strings.Split(ansi.Strip(scr.Render()), "\n") {
		if l = strings.TrimSpace(l); strings.HasPrefix(l, "│") {
			out = append(out, strings.TrimSpace(strings.Trim(l, "│")))
		}
	}
	return out
}

// sessionPopupLines is popupLines of past session s's popup, with s open
// over History in m.
func sessionPopupLines(m model, s session.HistorySession, p session.HistoryProject, viewer bool) []string {
	return popupLines(pastOver(m, historyComp{}, p, s, 0), histSessionPopup{key: histKeyOf(s, p), viewer: viewer})
}

func hasLine(lines []string, want string) bool { return slices.Contains(lines, want) }

func hasLinePrefix(lines []string, prefix string) bool {
	return slices.ContainsFunc(lines, func(l string) bool { return strings.HasPrefix(l, prefix) })
}

func TestHistorySessionPopup(t *testing.T) {
	pinClock(t, time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC))
	m := homeTestModel()
	lines := sessionPopupLines(m, resumableSession(), headerProj, false)
	if len(lines) == 0 || lines[0] != "Session" {
		t.Fatalf("title = %q, want Session", lines)
	}
	if !slices.ContainsFunc(lines, func(l string) bool {
		return strings.HasPrefix(l, "argus") && strings.HasSuffix(l, Icon.Node.Glyph+" mini")
	}) {
		t.Errorf("no project and node line:\n%s", strings.Join(lines, "\n"))
	}
	for _, want := range []string{
		"fix the login",
		"Claude · Opus 4.8 · 14 turns · 1h 12m · 12.3k tok",
		"“please fix the login",
		"last active Today 09:05",
		"dir         /repo",
		"id          claude:h1",
		"R resume · E export · y copy id · esc close",
	} {
		if !hasLine(lines, want) {
			t.Errorf("popup lacks line %q:\n%s", want, strings.Join(lines, "\n"))
		}
	}

	// The first message shows only when a title hides it.
	for _, s := range []session.HistorySession{
		{SessionID: "h2", FirstMessage: "please fix the login"},
		{SessionID: "h3", Title: "please fix the login", FirstMessage: "please fix the login"},
	} {
		if l := sessionPopupLines(m, s, headerProj, false); hasLinePrefix(l, "“") {
			t.Errorf("session %s shows the first message:\n%s", s.SessionID, strings.Join(l, "\n"))
		}
	}

	notResumable := sessionPopupLines(m, headerSession, headerProj, false)
	if !hasLine(notResumable, "E export · y copy id · esc close") {
		t.Errorf("not resumable: help is not without R:\n%s", strings.Join(notResumable, "\n"))
	}
	// The offline viewer has no node to resume on, and export does nothing in
	// it.
	viewer := sessionPopupLines(m, resumableSession(), headerProj, true)
	if !hasLine(viewer, "y copy id · esc close") {
		t.Errorf("viewer: help is not without R and E:\n%s", strings.Join(viewer, "\n"))
	}
}

func TestHistorySessionFields(t *testing.T) {
	pinClock(t, time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC))
	got := historySessionFields(headerSession, headerProj)
	want := [][2]string{{"last active", "Today 09:05"}, {"dir", "/repo"}, {"id", "claude:h1"}}
	if !slices.Equal(got, want) {
		t.Fatalf("fields = %q, want %q", got, want)
	}
	got = historySessionFields(session.HistorySession{SessionID: "h1"}, session.HistoryProject{})
	if want := [][2]string{{"id", "h1"}}; !slices.Equal(got, want) {
		t.Fatalf("fields = %q, want the empty ones left out", got)
	}
}

func TestHistoryProjectPopup(t *testing.T) {
	m := homeTestModel()
	p := headerProj
	p.SessionCount = 12
	p.LastActivity = time.Now().Add(-2*time.Hour - time.Minute).UTC().Format(time.RFC3339)
	lines := popupLines(withHistoryProjects(m, p), histProjectPopup{key: histKeyOf(session.HistorySession{}, p)})
	if len(lines) == 0 || lines[0] != "Project" {
		t.Fatalf("title = %q, want Project", lines)
	}
	if !slices.ContainsFunc(lines, func(l string) bool {
		return strings.HasPrefix(l, "argus") && strings.HasSuffix(l, Icon.Node.Glyph+" mini")
	}) {
		t.Errorf("no label and node line:\n%s", strings.Join(lines, "\n"))
	}
	for _, want := range []string{"12 sessions · active 2h ago", "dir /repo", "y copy dir · esc close"} {
		if !hasLine(lines, want) {
			t.Errorf("popup lacks line %q:\n%s", want, strings.Join(lines, "\n"))
		}
	}
	p.Missing, p.SessionCount = true, 1
	if lines := popupLines(withHistoryProjects(m, p), histProjectPopup{key: histKeyOf(session.HistorySession{}, p)}); !hasLine(lines, "1 session · active 2h ago · folder missing") {
		t.Errorf("missing folder:\n%s", strings.Join(lines, "\n"))
	}
}

func sessionPopupOf(m model) (histSessionPopup, bool) {
	p, ok := m.popups.front().(histSessionPopup)
	return p, ok
}

func projectPopupOf(m model) (histProjectPopup, bool) {
	p, ok := m.popups.front().(histProjectPopup)
	return p, ok
}

func historySessionsModel() model {
	return withHistorySessions(homeTestModel(), headerProj, session.HistorySessionPage{Items: []session.HistorySession{resumableSession()}})
}

func TestHistoryInfoKey(t *testing.T) {
	// A project row opens the Project popup; a node header opens nothing.
	other := session.HistoryProject{NodeID: "n2", NodeLabel: "box", ProjectDir: "/q", Label: "other", Cwd: "/q"}
	m := withHistoryProjects(homeTestModel(), headerProj, other)
	if p, ok := projectPopupOf(typeKeys(m, "i")); !ok || p.key.projectDir != "/p" {
		t.Fatalf("i on a project row: front = %T", typeKeys(m, "i").popups.front())
	}
	if n := typeKeys(m, "ki"); n.popups.front() != nil {
		t.Fatalf("i on a node header: front = %T, want none", n.popups.front())
	}

	// A session row opens the Session popup; a day header opens nothing.
	m = historySessionsModel()
	if p, ok := sessionPopupOf(typeKeys(m, "i")); !ok || p.key.sessionID != "h1" || p.key.projectDir != "/p" {
		t.Fatalf("i on a session row: front = %T", typeKeys(m, "i").popups.front())
	}
	if n := typeKeys(m, "ki"); n.popups.front() != nil {
		t.Fatalf("i on a day header: front = %T, want none", n.popups.front())
	}

	// A past transcript opens its Session popup.
	m = pastOver(homeTestModel(), historyComp{}, headerProj, resumableSession(), 3)
	if p, ok := sessionPopupOf(typeKeys(m, "i")); !ok || p.key.sessionID != "h1" || p.viewer {
		t.Fatalf("i in a past transcript: front = %T", typeKeys(m, "i").popups.front())
	}

	// i is not a live transcript's key.
	if n := typeKeys(infoModel(), "i"); n.popups.front() != nil {
		t.Fatalf("i in a live transcript: front = %T, want none", n.popups.front())
	}
}

// clickText clicks the first cell of the first frame row below the top bar
// that holds text.
func clickText(t *testing.T, m model, text string) model {
	t.Helper()
	for y, l := range strings.Split(viewText(m), "\n") {
		if i := strings.Index(l, text); i >= 0 && y > 0 {
			m, _ = click(m, ansi.StringWidth(l[:i])+1, y)
			return m
		}
	}
	t.Fatalf("no row holds %q:\n%s", text, viewText(m))
	return m
}

func TestHistoryInfoClicks(t *testing.T) {
	m := withMouse(pastOver(homeTestModel(), historyComp{}, headerProj, resumableSession(), 3))
	if n := clickText(t, m, "prompt 1"); n.popups.front() != nil {
		t.Fatalf("a click on a row: front = %T, want none", n.popups.front())
	}
	if p, ok := sessionPopupOf(clickText(t, m, "fix the login")); !ok || p.key.sessionID != "h1" {
		t.Fatalf("a click on the header: front = %T, want the Session popup", clickText(t, m, "fix the login").popups.front())
	}

	m = withMouse(historySessionsModel())
	if p, ok := projectPopupOf(clickText(t, m, "argus  /repo")); !ok || p.key.projectDir != "/p" {
		t.Fatalf("a click on the sessions list title: front = %T, want the Project popup", clickText(t, m, "argus  /repo").popups.front())
	}
}

func TestHistoryPopupKeys(t *testing.T) {
	got := captureClipboard(t)
	m := typeKeys(historySessionsModel(), "i")
	m, cmd := typeKeysCmd(m, "y")
	runAll(m, cmd)
	if _, ok := sessionPopupOf(m); !ok || len(*got) != 1 || (*got)[0] != "claude:h1" {
		t.Fatalf("y: clipboard = %q, popup open = %v; want the session ID copied", *got, ok)
	}

	m = typeKeys(withHistoryProjects(homeTestModel(), headerProj), "i")
	m, cmd = typeKeysCmd(m, "y")
	runAll(m, cmd)
	if len(*got) != 2 || (*got)[1] != "/repo" {
		t.Fatalf("y in the Project popup: clipboard = %q, want the dir", *got)
	}
	if m, _ = upd(m, keyMsg("esc")); m.popups.front() != nil {
		t.Fatalf("esc: front = %T, want none", m.popups.front())
	}

	m = typeKeys(historySessionsModel(), "i")
	if m, _ = upd(m, keyMsg("esc")); m.popups.front() != nil {
		t.Fatalf("esc: front = %T, want none", m.popups.front())
	}

	// R resumes and closes the popup.
	for _, base := range []model{historySessionsModel(), pastOver(homeTestModel(), historyComp{}, headerProj, resumableSession(), 3)} {
		rc := &recordingClient{}
		m = typeKeys(base, "i")
		m.client = rc
		m, cmd = typeKeysCmd(m, "R")
		runAll(m, cmd)
		if !slices.Contains(rc.calls, api.MethodSessionResume) || m.popups.front() != nil {
			t.Fatalf("R: calls = %v, front = %T; want a resume and no popup", rc.calls, m.popups.front())
		}
	}

	// E closes the popup and starts the export confirm of the list or the
	// transcript.
	m = typeKeys(typeKeys(historySessionsModel(), "i"), "E")
	if m.popups.front() != nil || !historyOf(m).pendingExport {
		t.Fatalf("E over the list: front = %T, pending = %v", m.popups.front(), historyOf(m).pendingExport)
	}
	m = typeKeys(typeKeys(pastOver(homeTestModel(), historyComp{}, headerProj, resumableSession(), 3), "i"), "E")
	if m.popups.front() != nil || !trOf(m).pendingExport {
		t.Fatalf("E over the transcript: front = %T, pending = %v", m.popups.front(), trOf(m).pendingExport)
	}
}

func TestHistoryPopupViewer(t *testing.T) {
	m := homeTestModel()
	m.viewer = true
	m = pastOver(m, historyComp{}, headerProj, resumableSession(), 3)
	m.main = backStack{m.main.top()}
	m = withMouse(m)
	p, ok := sessionPopupOf(clickText(t, m, "fix the login"))
	if !ok || !p.viewer {
		t.Fatalf("viewer header click: front = %T, want the Session popup marked viewer", clickText(t, m, "fix the login").popups.front())
	}
	rc := &recordingClient{}
	m = typeKeys(m, "i")
	m.client = rc
	m, cmd := typeKeysCmd(m, "RE")
	runAll(m, cmd)
	if len(rc.calls) != 0 || trOf(m).pendingExport {
		t.Fatalf("viewer: R and E acted: calls = %v, pending = %v", rc.calls, trOf(m).pendingExport)
	}
}

func TestHistorySessionPopupShortPane(t *testing.T) {
	pinClock(t, time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC))
	m := homeTestModel()
	// A pane that fits the popup without the first message and its blank row.
	for m.height = 10; m.mainRect().Dy() < 13; m.height++ {
	}
	lines := sessionPopupLines(m, resumableSession(), headerProj, false)
	if !hasLine(lines, "id          claude:h1") || hasLinePrefix(lines, "“") {
		t.Fatalf("short pane: want the fields and no first message:\n%s", strings.Join(lines, "\n"))
	}
}

func TestHistoryPopupKeysFollowRemaps(t *testing.T) {
	remaps := map[string]map[string]string{
		"history": {"x": ":session resume<CR>", "gx": ":transcript export<CR>"},
		"visual":  {"Y": ":copy<CR>"},
	}
	m := typeKeys(withKeymap(historySessionsModel(), remaps), "i")
	if view := viewText(m); !strings.Contains(view, "x resume") || !strings.Contains(view, "gx export") || !strings.Contains(view, "Y copy id") {
		t.Fatalf("hints do not follow the remaps:\n%s", view)
	}
	got := captureClipboard(t)
	m, cmd := typeKeysCmd(m, "Y")
	runAll(m, cmd)
	if len(*got) != 1 || (*got)[0] != "claude:h1" {
		t.Fatalf("Y (mapped to copy): clipboard = %q", *got)
	}
	rc := &recordingClient{}
	m.client = rc
	m, cmd = typeKeysCmd(m, "x")
	runAll(m, cmd)
	if !slices.Contains(rc.calls, api.MethodSessionResume) || m.popups.front() != nil {
		t.Fatalf("x (mapped to session resume): calls = %v, front = %T", rc.calls, m.popups.front())
	}
	m = typeKeys(m, "i")
	if m = typeKeys(m, "g"); m.popups.front() == nil || historyOf(m).pendingExport {
		t.Fatal("g alone should wait for the rest of the sequence")
	}
	if m = typeKeys(m, "x"); m.popups.front() != nil || !historyOf(m).pendingExport {
		t.Fatalf("gx (mapped to transcript export): front = %T, pending = %v", m.popups.front(), historyOf(m).pendingExport)
	}
}

func TestHistoryPopupsFollowData(t *testing.T) {
	// A refresh that drops the folder closes its Session popup, also under
	// another popup.
	m := typeKeys(historySessionsModel(), "i")
	m.popups = m.popups.open(confirmPopup{popupID: "other", title: "Other", action: "OK", accept: func(*ctx) tea.Cmd { return nil }})
	other := session.HistoryProject{NodeID: "n2", ProjectDir: "/q", Label: "other", Cwd: "/q"}
	m, _ = upd(m, histProjectsMsg{projects: []session.HistoryProject{other}})
	if slices.ContainsFunc(m.popups, func(p popup) bool { _, ok := p.(histSessionPopup); return ok }) {
		t.Fatalf("the folder is gone, but its Session popup is open: %v", m.popups)
	}

	// A refresh that finds the folder missing shows it in the open Project
	// popup.
	m = typeKeys(withHistoryProjects(homeTestModel(), headerProj), "i")
	gone := headerProj
	gone.Missing = true
	m, _ = upd(m, histProjectsMsg{projects: []session.HistoryProject{gone}})
	if _, ok := projectPopupOf(m); !ok || !strings.Contains(viewText(m), "folder missing") {
		t.Fatalf("Project popup after the refresh: front = %T\n%s", m.popups.front(), viewText(m))
	}
}

func TestHistoryInfoTitleClick(t *testing.T) {
	m := withMouse(pastOver(homeTestModel(), historyComp{}, headerProj, resumableSession(), 40))
	n := len(tvOf(&m).headerLines())
	m = withTr(m, func(t *transcriptComp) { t.transcript.scroll = n - 1 })
	m.View()
	title := ansi.Strip(m.frameTitle())
	i := strings.Index(title, "fix the login")
	if i < 0 {
		t.Fatalf("title = %q, want the session title", title)
	}
	m, _ = click(m, ansi.StringWidth(title[:i])+1, 0)
	if p, ok := sessionPopupOf(m); !ok || p.key.sessionID != "h1" {
		t.Fatalf("a click on the past session's title in the top bar: front = %T, want the Session popup", m.popups.front())
	}
}

// While the header is in view, the top bar names History's scope, which a
// click does not open the Session popup from.
func TestHistoryInfoTitleClickScope(t *testing.T) {
	m := withMouse(pastOver(homeTestModel(), historyComp{projectID: "n1:p1"}, headerProj, resumableSession(), 40))
	m.View()
	title := ansi.Strip(m.frameTitle())
	if strings.Contains(title, "fix the login") {
		t.Fatalf("title = %q, want the scope header", title)
	}
	for x := range ansi.StringWidth(title) {
		if n, _ := click(m, x, 0); n.popups.front() != nil {
			t.Fatalf("a click at %d on the top bar opened %T", x, n.popups.front())
		}
	}
}
