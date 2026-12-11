package tui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/session"
)

func act(ts string) *session.Summary { return &session.Summary{LastActivity: ts} }

func TestSidebarSessionGroups(t *testing.T) {
	ss := map[string]session.Session{
		"idle-old": {ID: "idle-old", Status: session.StatusIdle, Summary: act("2026-10-11T08:00:00Z")},
		"idle-new": {ID: "idle-new", Status: session.StatusIdle, Summary: act("2026-10-11T09:00:00+02:00")},
		"disc":     {ID: "disc", Status: session.StatusDiscovered},
		"work":     {ID: "work", Status: session.StatusWorking, Summary: act("2026-10-11T07:00:00Z")},
		"start":    {ID: "start", Status: session.StatusStarting, Summary: act("2026-10-11T07:30:00Z")},
		"wait":     {ID: "wait", Status: session.StatusAwaitingInput},
		"dead":     {ID: "dead", Status: session.StatusDead, Summary: act("2026-10-11T10:00:00Z")},
		"off-wait": {ID: "off-wait", Status: session.StatusAwaitingInput, Offline: true},
		"off-dead": {ID: "off-dead", Status: session.StatusDead, Offline: true},
		"bad-time": {ID: "bad-time", Status: session.StatusIdle, Summary: act("yesterday")},
	}
	got := sidebarSessionGroups(ss)
	want := []sidebarSessionGroup{
		{sideWaiting, []string{"wait"}},
		{sideWorking, []string{"start", "work"}},
		// 09:00+02:00 is 07:00Z, older than 08:00Z; no or bad activity sorts last, by id.
		{sideIdle, []string{"idle-old", "idle-new", "bad-time", "disc"}},
		{sideOffline, []string{"off-wait"}},
	}
	if len(got) != len(want) {
		t.Fatalf("groups = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i].section != want[i].section || !slices.Equal(got[i].ids, want[i].ids) {
			t.Errorf("group %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	if ids := sidebarSessionIDs(got); !slices.Equal(ids, []string{"wait", "start", "work", "idle-old", "idle-new", "bad-time", "disc", "off-wait"}) {
		t.Errorf("ids = %v", ids)
	}
}

func TestSidebarSessionGroupsHidesEmptySections(t *testing.T) {
	got := sidebarSessionGroups(map[string]session.Session{
		"a": {ID: "a", Status: session.StatusIdle},
	})
	if len(got) != 1 || got[0].section != sideIdle {
		t.Fatalf("groups = %+v, want only Idle", got)
	}
	if got := sidebarSessionGroups(nil); len(got) != 0 {
		t.Fatalf("no sessions: groups = %+v", got)
	}
}

func TestSidebarBlockedSectionPrecedesWaiting(t *testing.T) {
	ss := map[string]session.Session{
		"wait":  {ID: "wait", Status: session.StatusAwaitingInput, Summary: act("2026-10-11T09:00:00Z"), Interaction: &session.Interaction{Kind: session.InteractionIdle}},
		"block": {ID: "block", Status: session.StatusAwaitingInput, Summary: act("2026-10-11T08:00:00Z"), Interaction: &session.Interaction{Kind: session.InteractionQuestion}},
		"work2": {ID: "work2", Status: session.StatusWorking, Summary: act("2026-10-11T09:00:00Z")},
		"work1": {ID: "work1", Status: session.StatusWorking, Summary: act("2026-10-11T08:00:00Z")},
	}
	got := sidebarSessionGroups(ss)
	if len(got) != 3 || !slices.Equal(got[0].ids, []string{"block"}) || !slices.Equal(got[1].ids, []string{"wait"}) || !slices.Equal(got[2].ids, []string{"work2", "work1"}) {
		t.Fatalf("groups = %+v", got)
	}
}

func TestSidebarSplitsNeedsYou(t *testing.T) {
	blocked := &session.Interaction{Kind: session.InteractionPermission}
	ss := map[string]session.Session{
		"wait":  {ID: "wait", Status: session.StatusAwaitingInput},
		"block": {ID: "block", Status: session.StatusAwaitingInput, Interaction: blocked},
		"work":  {ID: "work", Status: session.StatusWorking},
		"idle":  {ID: "idle", Status: session.StatusIdle},
		"off":   {ID: "off", Status: session.StatusIdle, Offline: true},
	}
	want := []sidebarSessionGroup{
		{sideBlocked, []string{"block"}},
		{sideWaiting, []string{"wait"}},
		{sideWorking, []string{"work"}},
		{sideIdle, []string{"idle"}},
		{sideOffline, []string{"off"}},
	}
	check := func(got []sidebarSessionGroup) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("groups = %+v, want %+v", got, want)
		}
		for i := range want {
			if got[i].section != want[i].section || !slices.Equal(got[i].ids, want[i].ids) {
				t.Errorf("group %d = %+v, want %+v", i, got[i], want[i])
			}
		}
	}
	check(sidebarSessionGroups(ss))
	delete(ss, "block")
	want = want[1:]
	check(sidebarSessionGroups(ss))
	if sidebarSectionTitles[sideBlocked] != "BLOCKED" || sidebarSectionTitles[sideWaiting] != "WAITING" {
		t.Errorf("titles = %v", sidebarSectionTitles)
	}
}

// sidebarViewLines draws the Sessions tab w cells wide and splits it into lines.
func sidebarViewLines(c *ctx, w int) []string {
	return strings.Split(sidebarSessionsComp{}.view(c, w, 30), "\n")
}

// sidebarLineWith is the index of the first line whose text contains s.
func sidebarLineWith(t *testing.T, lines []string, s string) int {
	t.Helper()
	for i, l := range lines {
		if strings.Contains(ansi.Strip(l), s) {
			return i
		}
	}
	t.Fatalf("no line with %q:\n%s", s, ansi.Strip(strings.Join(lines, "\n")))
	return -1
}

func TestSidebarSectionTitlesUpper(t *testing.T) {
	setTestTheme()
	c := sidebarSessionsCtx()
	c.m.sessions["n1:x"] = session.Session{ID: "n1:x", Name: "blk", Status: session.StatusAwaitingInput, Interaction: &session.Interaction{Kind: session.InteractionQuestion}}
	c.m.sessions["n1:y"] = session.Session{ID: "n1:y", Name: "off", Status: session.StatusIdle, Offline: true}
	lines := sidebarViewLines(c, 34)
	for _, title := range []string{"BLOCKED", "WAITING", "WORKING", "IDLE", "OFFLINE"} {
		l := lines[sidebarLineWith(t, lines, title)]
		if strings.TrimSpace(ansi.Strip(l)) != title {
			t.Errorf("title line = %q, want only %q", ansi.Strip(l), title)
		}
		buf := rowCells(l, screenMargin+34)
		if c := buf.CellAt(screenMargin, 0); !sameColor(c.Style.Fg, ColorTextDim) {
			t.Errorf("%s color = %v, want the dim text color", title, c.Style.Fg)
		}
	}
}

func TestSidebarSessionTime(t *testing.T) {
	setTestTheme()
	c := sidebarSessionsCtx()
	const w = 34
	for _, cur := range []string{"n1:a", "n1:b"} {
		for id, s := range c.m.sessions {
			s.Summary = nil
			if id == cur {
				s.Summary = act(time.Now().Add(-3*time.Minute - 10*time.Second).UTC().Format(time.RFC3339))
			}
			c.m.sessions[id] = s
		}
		lines := sidebarViewLines(c, w)
		name := c.m.sessions[cur].Name
		top := lines[sidebarLineWith(t, lines, name)]
		// A selected row's fill runs one cell past the text, to the divider.
		plain := strings.TrimRight(ansi.Strip(top), " ")
		if !strings.HasSuffix(plain, " 3m") || lipgloss.Width(plain) != screenMargin+w {
			t.Errorf("%s line 1 = %q (%d wide), want 3m at column %d", name, plain, lipgloss.Width(plain), screenMargin+w)
		}
		buf := rowCells(top, screenMargin+w)
		if c := buf.CellAt(screenMargin+w-1, 0); !sameColor(c.Style.Fg, ColorTextDim) {
			t.Errorf("%s time color = %v, want the dim text color", name, c.Style.Fg)
		}
		// gamma has no summary and is not selected: line 1 ends at its title.
		if got := ansi.Strip(lines[sidebarLineWith(t, lines, "gamma")]); !strings.HasSuffix(got, "gamma") {
			t.Errorf("no-summary line 1 = %q, want it to end at the title", got)
		}
	}
	// A summary without last activity shows no time either.
	g := c.m.sessions["n1:c"]
	g.Summary = &session.Summary{Task: "x"}
	c.m.sessions["n1:c"] = g
	lines := sidebarViewLines(c, w)
	if got := ansi.Strip(lines[sidebarLineWith(t, lines, "gamma")]); !strings.HasSuffix(got, "gamma") {
		t.Errorf("empty LastActivity line 1 = %q, want it to end at the title", got)
	}
}

func TestSidebarSelectedBothLines(t *testing.T) {
	setTestTheme()
	const w = 34
	for _, open := range []string{"", "n1:a", "n1:b"} {
		c := sidebarSessionsCtx()
		if open != "" {
			m := withFocus(openLive(*c.m, open), leftSidebar)
			c = &ctx{m: &m}
		}
		lines := sidebarViewLines(c, w)
		// alpha is the cursor row.
		i := sidebarLineWith(t, lines, "alpha")
		for _, l := range lines[i : i+2] {
			buf := rowCells(l, screenMargin+w)
			if c := buf.CellAt(0, 0); c.Content != "▌" || !sameColor(c.Style.Fg, ColorFocus) {
				t.Errorf("open=%q: col 0 = %q, want the focused bar", open, c.Content)
			}
			for x := 1; x < screenMargin+w; x++ {
				if c := buf.CellAt(x, 0); !sameColor(c.Style.Bg, ColorSurfaceRaised) {
					t.Errorf("open=%q: line %q cell %d bg = %v, want the raised fill", open, ansi.Strip(l), x, c.Style.Bg)
					break
				}
			}
		}
		bold := func(name string) bool {
			l := lines[sidebarLineWith(t, lines, name)]
			plain := ansi.Strip(l)
			x := lipgloss.Width(plain[:strings.Index(plain, name)])
			return rowCells(l, screenMargin+w).CellAt(x, 0).Style.Attrs&uv.AttrBold != 0
		}
		if !bold("alpha") {
			t.Errorf("open=%q: the selected title is not bold", open)
		}
		if bold("beta") {
			t.Errorf("open=%q: an unselected title is bold", open)
		}
	}
}
