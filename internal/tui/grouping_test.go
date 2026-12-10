package tui

import (
	"fmt"
	"image/color"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
)

// groupTree is a registry with the same project name on two hosts, a second
// workspace on alpha, and projects that sort before and after "other".
var groupTree = []api.ProjectNode{
	{ID: "a:p1", Name: "argus", NodeID: "a", NodeLabel: "alpha", Workspaces: []api.WorkspaceNode{
		{ID: "a:w1", Dir: "/src/argus", IsMain: true}, {ID: "a:w2", Dir: "/src/argus-feat"},
		{ID: "a:w5", Dir: "/src/.worktrees/aaa"}, {ID: "a:w6", Dir: "/src/.worktrees/zzz"},
	}},
	{ID: "b:p1", Name: "argus", NodeID: "b", NodeLabel: "beta", Workspaces: []api.WorkspaceNode{
		{ID: "b:w1", Dir: "/src/argus", IsMain: true},
	}},
	{ID: "a:p2", Name: "dotfiles", NodeID: "a", NodeLabel: "alpha", Workspaces: []api.WorkspaceNode{
		{ID: "a:w3", Dir: "/src/dotfiles", IsMain: true},
	}},
	{ID: "a:p3", Name: "zeta", NodeID: "a", NodeLabel: "alpha", Workspaces: []api.WorkspaceNode{
		{ID: "a:w4", Dir: "/src/zeta"},
	}},
}

func groupedModel(g groupBy, sessions ...session.Session) model {
	m := testModel()
	m.groupBy = g
	m.left.tree.data = groupTree
	m.sessions = map[string]session.Session{}
	for _, s := range sessions {
		m.sessions[s.ID] = s
	}
	m.refilter(m.rootSessionID())
	return m
}

func gs(id, label, ws, agent string, st session.Status) session.Session {
	return session.Session{
		ID: id, NodeID: label, NodeLabel: label, WorkspaceID: ws, Agent: agent, Status: st,
		Tmux: session.TmuxLocation{PaneID: "%1"},
	}
}

func sectionTitles(m model) []string {
	var out []string
	for i, id := range m.order {
		sec := m.sessionSection(m.sessions[id])
		if i == 0 || !sec.same(m.sessionSection(m.sessions[m.order[i-1]])) {
			out = append(out, sec.title)
		}
	}
	return out
}

func TestSectionsByDimension(t *testing.T) {
	idle, wait := session.StatusIdle, session.StatusAwaitingInput
	cases := []struct {
		name      string
		by        groupBy
		sessions  []session.Session
		wantTitle []string
		wantOrder []string
	}{
		{"zero value is host", "", []session.Session{
			gs("b:1", "beta", "", "", idle), gs("a:1", "alpha", "", "", idle), gs("a:2", "alpha", "", "", wait),
		}, []string{"Needs you", "alpha", "beta"}, []string{"a:2", "a:1", "b:1"}},
		{"host", groupByHost, []session.Session{
			gs("b:1", "beta", "", "", idle), gs("a:1", "alpha", "", "", idle),
		}, []string{"alpha", "beta"}, nil},
		{"project merges by name across hosts; other last", groupByProject, []session.Session{
			gs("b:1", "beta", "b:w1", "", idle), gs("a:1", "alpha", "a:w1", "", idle),
			gs("a:3", "alpha", "a:w4", "", idle), gs("a:2", "alpha", "a:w3", "", idle),
			gs("a:9", "alpha", "", "", idle), gs("a:8", "alpha", "a:gone", "", idle),
		}, []string{"argus", "dotfiles", "zeta", "other"}, []string{"a:1", "b:1", "a:2", "a:3", "a:8", "a:9"}},
		{"workspace stays per host and names it on a gateway", groupByWorkspace, []session.Session{
			gs("b:1", "beta", "b:w1", "", idle), gs("a:1", "alpha", "a:w1", "", idle),
			gs("a:2", "alpha", "a:w2", "", idle), gs("a:9", "alpha", "", "", idle),
		}, []string{"argus / argus · alpha", "argus / argus · beta", "argus / argus-feat · alpha", "other"}, nil},
		{"workspace without a gateway", groupByWorkspace, []session.Session{
			gs("s1", "", "a:w1", "", idle),
		}, []string{"argus / argus"}, nil},
		{"workspaces of a project stay together, main first", groupByWorkspace, []session.Session{
			gs("s1", "", "a:w6", "", idle), gs("s2", "", "a:w3", "", idle), gs("s3", "", "a:w5", "", idle),
			gs("s4", "", "a:w2", "", idle), gs("s5", "", "a:w1", "", idle),
		}, []string{"argus / argus", "argus / aaa", "argus / argus-feat", "argus / zzz", "dotfiles / dotfiles"}, nil},
		{"agent", groupByAgent, []session.Session{
			gs("a:1", "alpha", "", "codex", idle), gs("a:2", "alpha", "", "claude", idle), gs("a:3", "alpha", "", "", idle),
		}, []string{"Claude", "Codex", "other"}, nil},
		{"status in lifecycle order after waiting", groupByStatus, []session.Session{
			gs("a:1", "alpha", "", "", session.StatusDead), gs("a:2", "alpha", "", "", idle),
			gs("a:3", "alpha", "", "", session.StatusWorking), gs("a:4", "alpha", "", "", session.StatusStarting),
			gs("a:5", "alpha", "", "", wait),
		}, []string{"Waiting", "starting", "working", "idle", "dead"}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := groupedModel(c.by, c.sessions...)
			if got := sectionTitles(m); !slices.Equal(got, c.wantTitle) {
				t.Errorf("titles = %q, want %q", got, c.wantTitle)
			}
			if c.wantOrder != nil && !slices.Equal(m.order, c.wantOrder) {
				t.Errorf("order = %q, want %q", m.order, c.wantOrder)
			}
		})
	}
}

func TestGroupByCycle(t *testing.T) {
	g := groupByHost
	var seen []groupBy
	for range groupByCycle {
		g = g.next()
		seen = append(seen, g)
	}
	want := []groupBy{groupByProject, groupByWorkspace, groupByAgent, groupByStatus, groupByHost}
	if !slices.Equal(seen, want) {
		t.Fatalf("cycle = %q, want %q", seen, want)
	}
	if groupBy("").next() != groupByProject {
		t.Fatal("the zero value is host, so it should advance to project")
	}
	if _, ok := parseGroupBy("folder"); ok {
		t.Fatal("unknown dimension should not parse")
	}
	if g, ok := parseGroupBy("agent"); !ok || g != groupByAgent {
		t.Fatalf("parseGroupBy(agent) = %q, %v", g, ok)
	}
}

func TestProjectTreeLoadRegroups(t *testing.T) {
	m := groupedModel(groupByProject, gs("a:1", "alpha", "a:w1", "", session.StatusIdle))
	m.left.tree.data = nil
	m.refilter(m.rootSessionID())
	if got := sectionTitles(m); !slices.Equal(got, []string{"other"}) {
		t.Fatalf("without a tree the session is in other, got %q", got)
	}
	res, _ := m.Update(projectsTreeMsg{seq: m.left.tree.fetchSeq, tree: groupTree})
	if got := sectionTitles(res.(model)); !slices.Equal(got, []string{"argus"}) {
		t.Fatalf("after the tree loads the session moves to its project, got %q", got)
	}
}

func TestProjectSectionsRender(t *testing.T) {
	m := groupedModel(groupByProject,
		gs("a:1", "alpha", "a:w1", "", session.StatusIdle),
		gs("b:1", "beta", "b:w1", "", session.StatusIdle),
	)
	out := ansi.Strip(paneView(m))
	if strings.Count(out, "\n"+Icon.Repo.Glyph+" ARGUS") != 1 {
		t.Fatalf("one merged argus header expected:\n%s", out)
	}
	if strings.Contains(out, hostHeader("alpha")) || strings.Contains(out, hostHeader("beta")) {
		t.Fatalf("project grouping draws no host headers:\n%s", out)
	}
	// The section does not name the host, so each card does.
	for _, h := range []string{"alpha", "beta"} {
		if !strings.Contains(out, Icon.Node.Glyph+" "+h) {
			t.Errorf("card should name host %s:\n%s", h, out)
		}
	}
}

func TestNonHostSectionsHaveHeadersWithoutGateway(t *testing.T) {
	m := groupedModel(groupByProject, gs("s1", "", "a:w1", "", session.StatusIdle))
	out := ansi.Strip(paneView(m))
	if !strings.Contains(out, "\n"+Icon.Repo.Glyph+" ARGUS") {
		t.Fatalf("project header expected without a gateway:\n%s", out)
	}
	if strings.Contains(out, Icon.Node.Glyph) {
		t.Fatalf("no host on a single node:\n%s", out)
	}
}

func TestHostSectionCardsOmitHost(t *testing.T) {
	m := groupedModel(groupByHost, gs("a:1", "alpha", "", "", session.StatusIdle))
	out := ansi.Strip(paneView(m))
	if strings.Count(out, Icon.Node.Glyph+" ALPHA") != 1 {
		t.Fatalf("only the host header names alpha:\n%s", out)
	}
}

func TestLocalSectionAfterNeedsYouKeepsHeader(t *testing.T) {
	// On a gateway with a local session, Needs you and the local host section
	// both have an empty key; the header check must tell them apart by rank.
	m := groupedModel(groupByHost,
		gs("a:1", "alpha", "", "", session.StatusIdle),
		gs("s1", "", "", "", session.StatusAwaitingInput),
		gs("s2", "", "", "", session.StatusIdle),
	)
	out := ansi.Strip(paneView(m))
	ny := indexOf(t, out, "NEEDS YOU")
	if local := indexOf(t, out, hostHeader("local")); local < ny {
		t.Fatalf("the local header should follow Needs you:\n%s", out)
	}
}

func TestOfflineNonHostSection(t *testing.T) {
	off := gs("a:1", "alpha", "", "claude", session.StatusIdle)
	off.Offline = true
	m := groupedModel(groupByAgent, off)
	out := ansi.Strip(paneView(m))
	if !strings.Contains(out, "\n"+glyphRobotSolid+" CLAUDE  (OFFLINE)") {
		t.Fatalf("an all-offline section should be flagged:\n%s", out)
	}
}

func TestCycleGroupByKey(t *testing.T) {
	m := homeTestModel()
	m.statePath = filepath.Join(t.TempDir(), "tui.json")
	m.refilter(m.rootSessionID())
	m = typeKeys(m, "zg")
	if m.groupBy != groupByProject || m.flash != "grouped by project" {
		t.Fatalf("groupBy = %q, flash = %q", m.groupBy, m.flash)
	}
	if g, _ := loadGroupBy(m.statePath); g != groupByProject {
		t.Fatalf("saved %q, want project", g)
	}
	for range 4 {
		m = typeKeys(m, "zg")
	}
	if m.groupBy != groupByHost {
		t.Fatalf("five presses should return to host, got %q", m.groupBy)
	}
}

func TestCycleGroupByKeepsSelection(t *testing.T) {
	m := homeTestModel() // n1:s1 and n1:s3 in /repo, n1:s2 in /repo-feat
	m.refilter(m.rootSessionID())
	m = typeKeys(m, "j") // n1:s2
	if m.rootSessionID() != "n1:s2" {
		t.Fatalf("setup: selected %q", m.rootSessionID())
	}
	m = typeKeys(m, "zgzg") // workspace: s1, s3, then s2
	if m.groupBy != groupByWorkspace || m.rootSessionID() != "n1:s2" {
		t.Fatalf("groupBy = %q, selected %q, order %q", m.groupBy, m.rootSessionID(), m.order)
	}
}

func TestReorderKeepsSelectionWhenSectionsShift(t *testing.T) {
	m := groupedModel(groupByStatus,
		gs("a:1", "alpha", "", "", session.StatusIdle),
		gs("a:2", "alpha", "", "", session.StatusIdle),
		gs("a:3", "alpha", "", "", session.StatusWorking),
	) // working a:3, then idle a:1, a:2
	m.main = m.main.replaceAt(0, homeComp{cursor: 1})
	if m.rootSessionID() != "a:1" {
		t.Fatalf("setup: selected %q in %q", m.rootSessionID(), m.order)
	}
	s := m.sessions["a:3"]
	s.Status = session.StatusIdle
	m.sessions["a:3"] = s
	m.refilter(m.rootSessionID()) // idle a:1, a:2, a:3: a:1 moves up a row
	if m.rootSessionID() != "a:1" {
		t.Fatalf("selection moved to %q, order %q", m.rootSessionID(), m.order)
	}
}

func TestSectionHeaderIcons(t *testing.T) {
	idle := session.StatusIdle
	cases := []struct {
		name     string
		by       groupBy
		sessions []session.Session
		want     []string
	}{
		{"needs you", groupByHost, []session.Session{gs("s1", "", "", "", session.StatusAwaitingInput)},
			[]string{statusGlyph(session.StatusAwaitingInput) + " NEEDS YOU"}},
		{"project and other", groupByProject, []session.Session{gs("s1", "", "a:w1", "", idle), gs("s2", "", "", "", idle)},
			[]string{Icon.Repo.Glyph + " ARGUS", Icon.Repo.Glyph + " OTHER"}},
		{"main workspace and worktree", groupByWorkspace, []session.Session{gs("s1", "", "a:w1", "", idle), gs("s2", "", "a:w2", "", idle)},
			[]string{Icon.Folder.Glyph + " ARGUS / ARGUS", Icon.Branch.Glyph + " ARGUS / ARGUS-FEAT"}},
		{"agent and other", groupByAgent, []session.Session{gs("s1", "", "", "claude", idle), gs("s2", "", "", "", idle)},
			[]string{glyphRobotSolid + " CLAUDE", glyphRobotSolid + " OTHER"}},
		{"status", groupByStatus, []session.Session{gs("s1", "", "", "", idle), gs("s2", "", "", "", session.StatusWorking)},
			[]string{statusGlyph(session.StatusWorking) + " WORKING", statusGlyph(idle) + " IDLE"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out := ansi.Strip(paneView(groupedModel(c.by, c.sessions...)))
			for _, h := range c.want {
				if !strings.Contains(out, "\n"+h) {
					t.Errorf("header %q missing:\n%s", h, out)
				}
			}
		})
	}
}

// active gives s a last activity at the minute m past 10:00 UTC.
func active(s session.Session, m int) session.Session {
	s.Summary = &session.Summary{LastActivity: fmt.Sprintf("2026-01-02T10:%02d:00Z", m)}
	return s
}

func blockedOn(s session.Session) session.Session {
	s.Status = session.StatusAwaitingInput
	s.Interaction = &session.Interaction{Kind: session.InteractionPermission}
	return s
}

func TestReorderSortsSectionsByActivity(t *testing.T) {
	m := groupedModel(groupByHost,
		active(gs("a:old", "alpha", "", "", session.StatusIdle), 1),
		gs("a:none", "alpha", "", "", session.StatusIdle),
		active(gs("a:new", "alpha", "", "", session.StatusWorking), 9),
		active(gs("a:wait-old", "alpha", "", "", session.StatusAwaitingInput), 2),
		active(gs("b:wait-new", "beta", "", "", session.StatusAwaitingInput), 8),
		active(blockedOn(gs("b:blocked", "beta", "", "", "")), 0),
	)
	want := []string{"b:blocked", "b:wait-new", "a:wait-old", "a:new", "a:old", "a:none"}
	if !slices.Equal(m.order, want) {
		t.Fatalf("order = %v, want %v", m.order, want)
	}
}

func TestWorkspaceSessionsSortLikeStatusSections(t *testing.T) {
	m := groupedModel(groupByHost,
		active(gs("a:idle-new", "alpha", "a:w1", "", session.StatusIdle), 9),
		active(gs("a:work-old", "alpha", "a:w1", "", session.StatusWorking), 1),
		active(gs("a:work-new", "alpha", "a:w1", "", session.StatusWorking), 5),
		active(gs("a:wait", "alpha", "a:w1", "", session.StatusAwaitingInput), 7),
		active(blockedOn(gs("a:blocked", "alpha", "a:w1", "", "")), 0),
		active(gs("a:other-ws", "alpha", "a:w2", "", session.StatusWorking), 9),
	)
	var got []string
	for _, s := range m.wsSessions("a:w1") {
		got = append(got, s.ID)
	}
	want := []string{"a:blocked", "a:wait", "a:work-new", "a:work-old", "a:idle-new"}
	if !slices.Equal(got, want) {
		t.Fatalf("workspace sessions = %v, want %v", got, want)
	}
}

func TestWorkspaceCursorFollowsSessionAcrossActivityResort(t *testing.T) {
	m := groupedModel(groupByHost,
		active(gs("a:a", "alpha", "a:w1", "", session.StatusIdle), 5),
		active(gs("a:b", "alpha", "a:w1", "", session.StatusIdle), 1),
	)
	m.main = m.main.replaceAt(0, workspaceComp{ws: "a:w1", cursor: 1})
	if id := m.rootSessionID(); id != "a:b" {
		t.Fatalf("selected = %q, want a:b", id)
	}
	m, _ = upd(m, notificationMsg(sessionEventNote(registry.EventUpdated, active(m.sessions["a:b"], 9))))
	if id := m.rootSessionID(); id != "a:b" {
		t.Fatalf("after a:b became the newest, selected = %q, want a:b", id)
	}
}

func TestStatusGroupingSplitsNeedsYou(t *testing.T) {
	m := groupedModel(groupByStatus,
		gs("idle", "", "", "", session.StatusIdle),
		gs("work", "", "", "", session.StatusWorking),
		gs("wait", "", "", "", session.StatusAwaitingInput),
		blockedOn(gs("block", "", "", "", session.StatusIdle)),
	)
	if got, want := m.order, []string{"block", "wait", "work", "idle"}; !slices.Equal(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	b, w := m.sessionSection(m.sessions["block"]), m.sessionSection(m.sessions["wait"])
	if b.title != "Blocked" || w.title != "Waiting" {
		t.Errorf("titles = %q, %q; want Blocked, Waiting", b.title, w.title)
	}
	if !b.needsYou || !w.needsYou {
		t.Errorf("needsYou = %v, %v; want true, true", b.needsYou, w.needsYou)
	}
	if b.same(w) {
		t.Error("Blocked and Waiting must be distinct sections")
	}
}

func TestOtherGroupingKeepsNeedsYou(t *testing.T) {
	for _, g := range []groupBy{groupByHost, groupByProject} {
		m := groupedModel(g,
			gs("wait", "", "a:w1", "", session.StatusAwaitingInput),
			blockedOn(gs("block", "", "a:w1", "", session.StatusIdle)),
		)
		for _, id := range []string{"wait", "block"} {
			if got := m.sessionSection(m.sessions[id]).title; got != "Needs you" {
				t.Errorf("%s/%s title = %q, want Needs you", g, id, got)
			}
		}
	}
}

func TestStatusSectionHeaders(t *testing.T) {
	m := groupedModel(groupByStatus,
		gs("wait", "", "", "", session.StatusAwaitingInput),
		blockedOn(gs("block", "", "", "", session.StatusIdle)),
	)
	for id, c := range map[string]color.Color{"block": ColorBlocked, "wait": ColorWaiting} {
		sec := m.sessionSection(m.sessions[id])
		if sec.icon.Color != c {
			t.Errorf("%s icon color = %v, want %v", id, sec.icon.Color, c)
		}
		h := m.sectionHeader(sec)
		if want := sec.icon.style().Bold(true).Render(strings.ToUpper(sec.title)); !strings.Contains(h, want) {
			t.Errorf("%s header %q lacks the colored title %q", id, h, want)
		}
	}
}
