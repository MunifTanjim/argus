package tui

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/session"
)

// twoNodeProjects is two projects on this machine (no node info) and one on
// node mini.
func twoNodeProjects() []session.HistoryProject {
	ago := func(d time.Duration) string { return time.Now().Add(-d).Format(time.RFC3339) }
	return []session.HistoryProject{
		{ProjectDir: "/a", Label: "argus", Cwd: "/Users/me/Dev/github/me/argus", SessionCount: 12, LastActivity: ago(2 * time.Hour)},
		{ProjectDir: "/b", Label: "gone", Cwd: "/tmp/gone", SessionCount: 1, Missing: true, LastActivity: ago(3 * time.Hour)},
		{NodeID: "n2", NodeLabel: "mini", ProjectDir: "/c", Label: "web", Cwd: "/srv/web", SessionCount: 3, LastActivity: ago(4 * time.Hour)},
	}
}

func historyWith(ps []session.HistoryProject) model {
	m := typeKeys(testModel(), "gt")
	m, _ = upd(m, histProjectsMsg{projects: ps})
	return m
}

// historyLines is the projects view's list: the lines under the title, with
// the view's centering margin and trailing blanks cut.
func historyLines(m model) []string {
	lines := strings.Split(ansi.Strip(mainView(m)), "\n")
	margin := centerGutter(historyWidth(m.bodyWidth()), m.bodyWidth())
	out := []string{}
	for _, l := range lines[3:] {
		if len(l) >= margin {
			l = l[margin:]
		}
		out = append(out, strings.TrimRight(l, " "))
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return out
}

// foldRow is a group header as the history list draws it, w cells wide after
// the gutter: the label, then the count and the chevron at the right edge.
func foldRow(label string, count int, glyph string, w int) string {
	head, tail := " "+label, strconv.Itoa(count)+" "+glyph
	return head + strings.Repeat(" ", w-lipgloss.Width(head)-lipgloss.Width(tail)) + tail
}

// historyRowWidth is the drawn width of a history row after its gutter.
func historyRowWidth(m model) int { return historyWidth(m.bodyWidth()) - detailGutter }

func TestHistoryProjectRows(t *testing.T) {
	m := historyWith(twoNodeProjects())
	got := historyLines(m)
	rw := historyRowWidth(m)
	want := []string{
		GlyphAccentBarFocused + "argus", GlyphAccentBarFocused + "12 sessions · ~/Dev/…/argus", "",
		" gone missing", " 1 session · /tmp/gone", "",
		foldRow("MINI", 1, "⌄", rw), "",
		" web", " 3 sessions · /srv/web",
	}
	if len(got) != len(want)+2 {
		t.Fatalf("lines = %q", got)
	}
	if got[0] != foldRow("THIS MACHINE", 2, "⌄", rw) || got[1] != "" {
		t.Fatalf("the first group's header = %q, %q", got[0], got[1])
	}
	for i, w := range want {
		if g := got[i+2]; !strings.HasPrefix(g, w) {
			t.Errorf("line %d = %q, want prefix %q", i+2, g, w)
		}
	}
	cardW := historyWidth(m.bodyWidth())
	if first := got[2]; !strings.HasSuffix(first, "2h") || lipgloss.Width(first) != cardW-detailGutter {
		t.Errorf("the age should end the row a gutter short of the fill: %q (width %d, want %d)", first, lipgloss.Width(first), cardW-detailGutter)
	}
	for _, l := range got {
		if strings.ContainsAny(l, "╭╮╰╯│┏┓┗┛┃─━") {
			t.Fatalf("rows should have no frame: %q", l)
		}
	}
}

func TestHistoryProjectsSingleNodeNoHeader(t *testing.T) {
	m := historyWith(historyProjectsAB())
	for _, l := range historyLines(m) {
		if strings.Contains(l, "⌄") || strings.Contains(l, "›") {
			t.Fatalf("one node should show no header: %q", l)
		}
	}
	if h := historyOf(m); h.projCursor != 0 || len(h.projRows()) != 2 {
		t.Errorf("rows = %v cursor = %d", h.projRows(), h.projCursor)
	}
}

func TestHistoryProjectFold(t *testing.T) {
	m := historyWith(twoNodeProjects())
	if h := historyOf(m); h.projCursor != 1 {
		t.Fatalf("the cursor should start on the first project, got row %d", h.projCursor)
	}
	m = typeKeys(m, "h")
	h := historyOf(m)
	if !h.projFolded[""] || h.projCursor != 0 || len(h.projRows()) != 3 {
		t.Fatalf("h on an item should fold its group and move to the header: folded=%v cursor=%d rows=%v", h.projFolded, h.projCursor, h.projRows())
	}
	if out := ansi.Strip(mainView(m)); !strings.Contains(out, strings.TrimPrefix(foldRow("THIS MACHINE", 2, "›", historyRowWidth(m)), " ")) || strings.Contains(out, "argus") {
		t.Errorf("a folded group shows › and hides its rows:\n%s", out)
	}
	m = typeKeys(m, "l")
	if h := historyOf(m); h.projFolded[""] || h.projCursor != 0 || len(h.projRows()) != 5 {
		t.Fatalf("l should unfold: folded=%v cursor=%d", h.projFolded, h.projCursor)
	}
	// A click on a header toggles its group.
	h = historyOf(m)
	comp, _ := h.click(&ctx{m: &m}, hitTarget{kind: hitRow, index: 3}, true)
	h = comp.(historyComp)
	if !h.projFolded["n2"] || h.projCursor != 3 {
		t.Fatalf("a click on mini's header should fold it: folded=%v cursor=%d", h.projFolded, h.projCursor)
	}
	comp, _ = h.click(&ctx{m: &m}, hitTarget{kind: hitRow, index: 3}, false)
	if h = comp.(historyComp); h.projFolded["n2"] {
		t.Fatal("a second click should unfold it")
	}
	// Enter on a header toggles it too.
	m = typeKeys(m, "gg")
	m, _ = upd(m, keyMsg("enter"))
	if h := historyOf(m); h.inProject || !h.projFolded[""] {
		t.Fatalf("enter on a header should fold it: inProject=%v folded=%v", h.inProject, h.projFolded)
	}
}

func TestHistoryProjectFilterOpensFolds(t *testing.T) {
	m := historyWith(twoNodeProjects())
	m = typeKeys(m, "h")
	m = typeKeys(m, "/argus")
	m, _ = upd(m, keyMsg("enter"))
	h := historyOf(m)
	rows := h.projRows()
	if h.projCursor >= len(rows) || rows[h.projCursor].kind != histItem || h.shownProjects()[rows[h.projCursor].item].Label != "argus" {
		t.Fatalf("the cursor should be on the match: cursor=%d rows=%v", h.projCursor, rows)
	}
	if out := ansi.Strip(mainView(m)); !strings.Contains(out, "argus") {
		t.Errorf("a folded group's match should show while filtering:\n%s", out)
	}
	m, _ = upd(m, keyMsg("enter"))
	if h := historyOf(m); !h.inProject || h.project.ProjectDir != "/a" {
		t.Errorf("enter should open the match: %q", h.project.ProjectDir)
	}
	// A query that matches on both nodes keeps the headers; the cursor goes
	// to the first match, not the header above it.
	m = historyWith(twoNodeProjects())
	m = typeKeys(m, "/r")
	m, _ = upd(m, keyMsg("enter"))
	h = historyOf(m)
	rows = h.projRows()
	if len(rows) != 4 || rows[0].kind != histHeader || h.projCursor != 1 {
		t.Fatalf("the cursor should be on the first match under its header: cursor=%d rows=%v", h.projCursor, rows)
	}
}

// A refresh that reopens a project in a folded group unfolds the group.
func TestHistoryProjectReopenUnfolds(t *testing.T) {
	m := historyWith(twoNodeProjects())
	m = typeKeys(m, "h")
	h := historyOf(m)
	h.reopen, h.project = true, twoNodeProjects()[0]
	m.main = m.main.replaceAt(m.historyAt(), h)
	m, _ = upd(m, histProjectsMsg{projects: twoNodeProjects()})
	h = historyOf(m)
	if h.projFolded[""] || !h.inProject || h.project.ProjectDir != "/a" {
		t.Errorf("the reopened project's group should unfold and the project open: folded=%v inProject=%v project=%q", h.projFolded, h.inProject, h.project.ProjectDir)
	}
}

func TestHistoryProjectFooterFoldKey(t *testing.T) {
	hasFold := func(m model) bool {
		return slices.ContainsFunc(historyOf(m).footer(&ctx{m: &m}), func(b binding) bool {
			return offersKey([]binding{historyProjectsKeys.Fold}, b)
		})
	}
	if !hasFold(historyWith(twoNodeProjects())) {
		t.Error("the footer should show the fold key when headers show")
	}
	if hasFold(historyWith(historyProjectsAB())) {
		t.Error("the footer should not show the fold key without headers")
	}
}

func TestHistoryProjectsEmpty(t *testing.T) {
	m := historyWith(nil)
	m, _ = upd(m, histProjectsMsg{projects: []session.HistoryProject{}})
	if out := ansi.Strip(mainView(m)); !strings.Contains(out, "No past sessions found.") {
		t.Errorf("no projects should say so:\n%s", out)
	}
	m = historyWith(twoNodeProjects())
	m = typeKeys(m, "/zzz")
	m, _ = upd(m, keyMsg("enter"))
	if out := ansi.Strip(mainView(m)); !strings.Contains(out, "No projects match.") {
		t.Errorf("a filter with no match should say so:\n%s", out)
	}
}

func TestHistoryProjectCursorLook(t *testing.T) {
	m := historyWith(twoNodeProjects())
	bar := lipgloss.NewStyle().Foreground(ColorFocus).Background(ColorSurfaceRaised).Render(GlyphAccentBarFocused)
	lines := strings.Split(mainView(m), "\n")
	var marked []int
	for i, l := range lines {
		if strings.Contains(l, bar) {
			marked = append(marked, i)
			if !hasBg(l, ColorSurfaceRaised) {
				t.Errorf("line %d has the bar but not the raised fill", i)
			}
		}
	}
	if len(marked) != 2 || marked[1] != marked[0]+1 {
		t.Fatalf("the selected row should carry the bar on both lines: %v", marked)
	}
	if !strings.Contains(ansi.Strip(lines[marked[0]]), "argus") {
		t.Errorf("the bar should be on argus: %q", ansi.Strip(lines[marked[0]]))
	}
}

func TestHistRows(t *testing.T) {
	groups := []histGroup{{key: "a", label: "A", items: []int{0, 1}, hideHeader: true}}
	if rows := histRows(groups, nil, false); len(rows) != 2 || rows[0].kind != histItem {
		t.Errorf("a lone hidden-header group = %v", rows)
	}
	groups[0].hideHeader = false
	if rows := histRows(groups, map[string]bool{"a": true}, false); len(rows) != 1 || rows[0].kind != histHeader || rows[0].count != 2 {
		t.Errorf("a folded group = %v", rows)
	}
	if rows := histRows(groups, map[string]bool{"a": true}, true); len(rows) != 3 {
		t.Errorf("a filter opens the group: %v", rows)
	}
}

// fixHistoryClock sets the TUI clock to 2026-03-10 12:00 UTC for the test.
func fixHistoryClock(t *testing.T) {
	t.Helper()
	old := clockNow
	clockNow = func() time.Time { return time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { clockNow = old })
}

func daySessions() []session.HistorySession {
	return []session.HistorySession{
		{SessionID: "s1", Agent: "claude", Title: "fix login", TurnCount: 14, DurationMs: 72 * 60_000, ModelName: "Opus 4.8", Tokens: 12300,
			LastActivity: "2026-03-10T11:05:00Z", TranscriptPath: "/t/s1", Resumable: true},
		{SessionID: "s2", Agent: "claude", FirstMessage: "add a filter", TurnCount: 1, DurationMs: 24 * 60_000,
			LastActivity: "2026-03-10T09:30:00Z", TranscriptPath: "/t/s2"},
		{SessionID: "s3", Agent: "claude", Title: "old", TurnCount: 2, LastActivity: "2026-03-09T18:00:00Z", TranscriptPath: "/t/s3"},
	}
}

// sessionsWith is Home's History open on project a with ss loaded.
func sessionsWith(ss []session.HistorySession) model {
	m := historyWith(historyProjectsAB())
	m, _ = upd(m, keyMsg("enter"))
	m, _ = upd(m, histSessionsMsg{nodeID: "n1", projectDir: "/a", page: session.HistorySessionPage{Items: ss}})
	return m
}

// listLines is the history view's list under a title titleH lines high, with
// the centering margin and trailing blanks cut.
func listLines(m model, titleH int) []string {
	lines := strings.Split(ansi.Strip(mainView(m)), "\n")
	margin := centerGutter(historyWidth(m.bodyWidth()), m.bodyWidth())
	out := []string{}
	for _, l := range lines[titleH+1:] {
		if len(l) >= margin {
			l = l[margin:]
		}
		out = append(out, strings.TrimRight(l, " "))
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return out
}

func TestHistorySessionRows(t *testing.T) {
	fixHistoryClock(t)
	m := sessionsWith(daySessions())
	got := listLines(m, 1)
	rw := historyRowWidth(m)
	want := []string{
		foldRow("TODAY", 2, "⌄", rw), "",
		GlyphAccentBarFocused + "fix login", GlyphAccentBarFocused + "14 turns · 1h 12m", "",
		" “add a filter", " 1 turn · 24m", "",
		foldRow("YESTERDAY", 1, "⌄", rw), "",
		" old", " 2 turns",
	}
	if len(got) != len(want) {
		t.Fatalf("lines = %q", got)
	}
	for i, w := range want {
		if !strings.HasPrefix(got[i], w) {
			t.Errorf("line %d = %q, want prefix %q", i, got[i], w)
		}
	}
	for i, tm := range map[int]string{2: "11:05", 5: "09:30", 10: "18:00"} {
		if !strings.HasSuffix(got[i], tm) {
			t.Errorf("line %d = %q, want %s at the right", i, got[i], tm)
		}
	}
	if w := lipgloss.Width(got[2]); w != historyWidth(m.bodyWidth())-detailGutter {
		t.Errorf("the time should end the row a gutter short of the fill: width %d", w)
	}
	if got[3] != GlyphAccentBarFocused+"14 turns · 1h 12m" {
		t.Errorf("one agent: line 2 = %q, want no agent", got[3])
	}
	out := strings.Join(got, "\n")
	for _, bad := range []string{"○", "Opus", "tok"} {
		if strings.Contains(out, bad) {
			t.Errorf("rows should not show %q:\n%s", bad, out)
		}
	}
	// The quote mark before a first message is dim.
	if raw := mainView(m); !strings.Contains(raw, StyleDim.Render("“")) {
		t.Error("the quote mark should be dim")
	}
	// Two agents: the agent joins line 2.
	ss := daySessions()
	ss[2].Agent = "codex"
	got = listLines(sessionsWith(ss), 1)
	if got[3] != GlyphAccentBarFocused+"14 turns · 1h 12m · Claude" || !strings.HasPrefix(got[11], " 2 turns · Codex") {
		t.Errorf("two agents: line 2 = %q / %q", got[3], got[11])
	}
}

func TestHistorySessionNoDate(t *testing.T) {
	fixHistoryClock(t)
	ss := []session.HistorySession{
		{SessionID: "x", Agent: "claude", Title: "undated", LastActivity: "garbage", TranscriptPath: "/t/x"},
		{SessionID: "s1", Agent: "claude", Title: "dated", LastActivity: "2026-03-10T11:05:00Z", TranscriptPath: "/t/s1"},
	}
	m := sessionsWith(ss)
	got := listLines(m, 1)
	rw := historyRowWidth(m)
	i := slices.Index(got, foldRow("NO DATE", 1, "⌄", rw))
	if i < 0 || slices.Index(got, foldRow("TODAY", 1, "⌄", rw)) > i {
		t.Fatalf("No date should be the last group: %q", got)
	}
	if row := got[i+2]; strings.TrimSpace(row) != "undated" {
		t.Errorf("an undated row has no time: %q", row)
	}
}

func TestHistorySessionHeaderKeys(t *testing.T) {
	fixHistoryClock(t)
	m := sessionsWith(daySessions())
	m = typeKeys(m, "gg")
	if h := historyOf(m); h.sessCursor != 0 {
		t.Fatalf("gg should go to the header: %d", h.sessCursor)
	}
	if _, cmd := m.baseKey(keyMsg("R")); cmd != nil {
		t.Error("R on a header should not resume")
	}
	m, _ = upd(m, keyMsg("E"))
	if historyOf(m).pendingExport {
		t.Error("E on a header should not ask to export")
	}
	m, _ = upd(m, keyMsg("enter"))
	if h := historyOf(m); viewOf(m) != viewHistorySessions || !h.sessFolded["2026-03-10"] {
		t.Errorf("enter on a header should fold it: view=%v folded=%v", viewOf(m), h.sessFolded)
	}
	// On an item, R and E work as before.
	m = typeKeys(sessionsWith(daySessions()), "")
	if _, cmd := m.baseKey(keyMsg("R")); cmd == nil {
		t.Error("R on a resumable session should resume")
	}
	m, _ = upd(m, keyMsg("E"))
	if !historyOf(m).pendingExport {
		t.Error("E on a session should ask to export")
	}
}

func TestHistorySessionPagingKeepsFold(t *testing.T) {
	fixHistoryClock(t)
	m := sessionsWith(daySessions())
	m = typeKeys(m, "h")
	m, _ = upd(m, histSessionsMsg{nodeID: "n1", projectDir: "/a", offset: 3, page: session.HistorySessionPage{Items: []session.HistorySession{
		{SessionID: "s4", Agent: "claude", Title: "early", LastActivity: "2026-03-10T08:00:00Z", TranscriptPath: "/t/s4"},
	}}})
	h := historyOf(m)
	if !h.sessFolded["2026-03-10"] {
		t.Fatal("a new page should keep Today folded")
	}
	if out := ansi.Strip(mainView(m)); !strings.Contains(out, strings.TrimPrefix(foldRow("TODAY", 3, "›", historyRowWidth(m)), " ")) || strings.Contains(out, "early") {
		t.Errorf("Today should stay folded with its count updated:\n%s", out)
	}
}

func TestHistorySessionsHomeTitle(t *testing.T) {
	m := typeKeys(testModel(), "gt")
	p := session.HistoryProject{NodeID: "n1", ProjectDir: "/a", Label: "argus", Cwd: "/Users/me/Dev/github/me/argus"}
	m, _ = upd(m, histProjectsMsg{projects: []session.HistoryProject{p}})
	m, _ = upd(m, keyMsg("enter"))
	m, _ = upd(m, histSessionsMsg{nodeID: "n1", projectDir: "/a", page: histPage("s1")})
	first := strings.TrimSpace(strings.Split(ansi.Strip(mainView(m)), "\n")[0])
	if first != "argus  ~/Dev/…/argus" {
		t.Errorf("Home's title = %q, want the label and the short path", first)
	}
	m = projectHistory(t, histFolder("n1", "/repo"))
	m = pressKeys(m, keyMsg("enter"))
	m, _ = upd(m, histSessionsMsg{nodeID: "n1", projectDir: "/repo", page: histPage("s1")})
	if out := ansi.Strip(mainView(m)); !strings.Contains(out, "Workspaces  History") || !strings.Contains(out, "project · argus › repo  /repo") {
		t.Errorf("a scope keeps its tabs and scope line:\n%s", out)
	}
}

// Folds belong to the project open: another project opens with its days open.
func TestHistorySessionFoldsResetPerProject(t *testing.T) {
	fixHistoryClock(t)
	m := sessionsWith(daySessions())
	m = typeKeys(m, "h")
	m, _ = upd(m, keyMsg("esc"))
	m = typeKeys(m, "j")
	m, _ = upd(m, keyMsg("enter"))
	m, _ = upd(m, histSessionsMsg{nodeID: "n1", projectDir: "/b", page: session.HistorySessionPage{Items: daySessions()}})
	h := historyOf(m)
	if s, ok := h.sessAt(); h.project.ProjectDir != "/b" || h.sessFolded["2026-03-10"] || !ok || s.SessionID != "s1" {
		t.Errorf("b should open with Today open and the cursor on s1: folded=%v cursor=%d", h.sessFolded, h.sessCursor)
	}
}

// A page that adds a day above the cursor keeps the cursor on its session.
func TestHistorySessionPageKeepsCursorSession(t *testing.T) {
	fixHistoryClock(t)
	m := sessionsWith([]session.HistorySession{{SessionID: "x", Agent: "claude", Title: "undated", LastActivity: "bad", TranscriptPath: "/t/x"}})
	if s, ok := historyOf(m).sessAt(); !ok || s.SessionID != "x" {
		t.Fatalf("the cursor should start on x: %q", s.SessionID)
	}
	m, _ = upd(m, histSessionsMsg{nodeID: "n1", projectDir: "/a", offset: 1, page: session.HistorySessionPage{Items: daySessions()}})
	if s, ok := historyOf(m).sessAt(); !ok || s.SessionID != "x" {
		t.Errorf("the cursor should stay on x after the page: got %q (row %d)", s.SessionID, historyOf(m).sessCursor)
	}
}

// A refresh of a scoped History's sessions keeps the cursor on its session.
func TestHistorySessionRefreshKeepsCursorSession(t *testing.T) {
	fixHistoryClock(t)
	m := projectHistory(t, histFolder("n1", "/repo"))
	m = pressKeys(m, keyMsg("enter"))
	m, _ = upd(m, histSessionsMsg{nodeID: "n1", projectDir: "pd/repo", page: session.HistorySessionPage{Items: daySessions()}})
	m = typeKeys(m, "jjj")
	if s, _ := historyOf(m).sessAt(); s.SessionID != "s3" {
		t.Fatalf("jjj should reach s3: %q", s.SessionID)
	}
	m = typeKeys(m, "gr")
	m, _ = upd(m, histProjectsMsg{projects: []session.HistoryProject{histFolder("n1", "/repo")}})
	m, _ = upd(m, histSessionsMsg{nodeID: "n1", projectDir: "pd/repo", page: session.HistorySessionPage{Items: daySessions()}})
	if s, ok := historyOf(m).sessAt(); !ok || s.SessionID != "s3" {
		t.Errorf("the refresh should keep the cursor on s3: got %q", s.SessionID)
	}
}

// A later page asked for before a refresh does not take the refresh's cursor
// session.
func TestHistorySessionRefreshDropsStaleLaterPage(t *testing.T) {
	fixHistoryClock(t)
	m := projectHistory(t, histFolder("n1", "/repo"))
	m = pressKeys(m, keyMsg("enter"))
	m, _ = upd(m, histSessionsMsg{nodeID: "n1", projectDir: "pd/repo", page: session.HistorySessionPage{Items: daySessions(), HasMore: true}})
	m = typeKeys(m, "jjj")
	if s, _ := historyOf(m).sessAt(); s.SessionID != "s3" {
		t.Fatalf("jjj should reach s3: %q", s.SessionID)
	}
	m = typeKeys(m, "m")
	m = typeKeys(m, "gr")
	stale := histSessionsMsg{nodeID: "n1", projectDir: "pd/repo", offset: 3, page: session.HistorySessionPage{Items: []session.HistorySession{
		{SessionID: "s4", Agent: "claude", Title: "early", LastActivity: "2026-03-08T08:00:00Z", TranscriptPath: "/t/s4"},
	}}}
	m, _ = upd(m, stale)
	m, _ = upd(m, histProjectsMsg{projects: []session.HistoryProject{histFolder("n1", "/repo")}})
	m, _ = upd(m, stale)
	m, _ = upd(m, histSessionsMsg{nodeID: "n1", projectDir: "pd/repo", page: session.HistorySessionPage{Items: daySessions()}})
	h := historyOf(m)
	if s, ok := h.sessAt(); !ok || s.SessionID != "s3" || len(h.sessions) != 3 {
		t.Errorf("the refresh should keep the cursor on s3 with 3 sessions: got %q, %d sessions", s.SessionID, len(h.sessions))
	}
}
