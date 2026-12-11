package tui

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
)

func TestTileStatusOf(t *testing.T) {
	blocked := session.Session{Status: session.StatusAwaitingInput, Interaction: &session.Interaction{Kind: session.InteractionPermission}}
	for name, tc := range map[string]struct {
		s    session.Session
		want tileStatus
		ok   bool
	}{
		"blocked":    {blocked, tileBlocked, true},
		"waiting":    {session.Session{Status: session.StatusAwaitingInput}, tileWaiting, true},
		"working":    {session.Session{Status: session.StatusWorking}, tileWorking, true},
		"starting":   {session.Session{Status: session.StatusStarting}, tileWorking, true},
		"idle":       {session.Session{Status: session.StatusIdle}, 0, false},
		"dead":       {session.Session{Status: session.StatusDead}, 0, false},
		"discovered": {session.Session{Status: session.StatusDiscovered}, 0, false},
	} {
		got, ok := tileStatusOf(tc.s)
		if ok != tc.ok || (ok && got != tc.want) {
			t.Errorf("%s: got (%v, %v), want (%v, %v)", name, got, ok, tc.want, tc.ok)
		}
	}
}

// statusModel has one session per tile plus an idle one.
func statusModel() model {
	m := homeTestModel()
	m.sessions = map[string]session.Session{
		"n1:s1": {ID: "n1:s1", WorkspaceID: "n1:w1", Name: "alpha", Status: session.StatusAwaitingInput, Interaction: &session.Interaction{Kind: session.InteractionPermission}},
		"n1:s2": {ID: "n1:s2", WorkspaceID: "n1:w1", Name: "beta", Status: session.StatusAwaitingInput},
		"n1:s3": {ID: "n1:s3", WorkspaceID: "n1:w2", Name: "gamma", Status: session.StatusWorking},
		"n1:s4": {ID: "n1:s4", WorkspaceID: "n1:w2", Name: "delta", Status: session.StatusIdle},
	}
	m.refilter("")
	return m
}

func orderSet(m model) []string {
	o := slices.Clone(m.order)
	slices.Sort(o)
	return o
}

func TestTileCountsIgnoreFilters(t *testing.T) {
	m := statusModel()
	m.sessionFilter = "alpha"
	m.statusFilters = map[string][3]bool{homeStatusScope: {tileWorking: true}}
	m.refilter("")
	if got := m.tileCountsFor(homeStatusScope); got != [3]int{1, 1, 1} {
		t.Errorf("counts = %v, want [1 1 1]", got)
	}
}

func TestStatusFilterKeys(t *testing.T) {
	m := statusModel()
	m.sessionFilter = "a" // matches alpha, beta, gamma, delta
	m.refilter("")
	m = pressKeys(m, keyMsg("2"))
	if got := orderSet(m); !slices.Equal(got, []string{"n1:s2"}) {
		t.Fatalf("2: order = %v, want only waiting", got)
	}
	m = pressKeys(m, keyMsg("1"))
	if got := orderSet(m); !slices.Equal(got, []string{"n1:s1", "n1:s2"}) {
		t.Fatalf("1: order = %v, want blocked and waiting", got)
	}
	m = pressKeys(m, keyMsg("2"))
	if got := orderSet(m); !slices.Equal(got, []string{"n1:s1"}) {
		t.Fatalf("2 again: order = %v, want only blocked", got)
	}
	m = pressKeys(m, keyMsg("0"))
	if m.statusFilterOn(homeStatusScope) || len(m.order) != 4 {
		t.Fatalf("0: filter=%v order=%v, want all shown", m.statusFilters, m.order)
	}
	if m.sessionFilter != "a" {
		t.Errorf("0 cleared the text filter: %q", m.sessionFilter)
	}
}

func TestStatusFilterCombines(t *testing.T) {
	m := statusModel()
	m.statusFilters = map[string][3]bool{homeStatusScope: {tileWaiting: true, tileWorking: true}}
	m.sessionFilter = "gam"
	for id, want := range map[string]bool{"n1:s1": false, "n1:s2": false, "n1:s3": true, "n1:s4": false} {
		if got := m.shows(m.sessions[id]); got != want {
			t.Errorf("%s shows = %v, want %v", id, got, want)
		}
	}
	m.sessionFilter = ""
	if m.shows(m.sessions["n1:s4"]) || !m.shows(m.sessions["n1:s2"]) {
		t.Error("status filter must hide idle and keep waiting")
	}
}

func TestStatusFilterKeepsCursor(t *testing.T) {
	m := statusModel()
	m.main = m.main.replaceAt(0, homeComp{cursor: slices.Index(m.order, "n1:s2")})
	m.selectRootID("n1:s2")
	m = pressKeys(m, keyMsg("2"))
	if got := m.rootSessionID(); got != "n1:s2" {
		t.Errorf("cursor = %q, want n1:s2", got)
	}

	m = statusModel()
	m.selectRootID("n1:s3")
	m = pressKeys(m, keyMsg("2"))
	if got := m.rootSessionID(); got != "n1:s2" || len(m.order) != 1 {
		t.Errorf("cursor = %q order=%v, want it clamped onto the only session", got, m.order)
	}
}

func TestStatusFilterEmptyHint(t *testing.T) {
	m := statusModel()
	delete(m.sessions, "n1:s1")
	m.refilter("")
	m = pressKeys(m, keyMsg("1"))
	if len(m.order) != 0 {
		t.Fatalf("order = %v, want empty", m.order)
	}
	if out := ansi.Strip(m.View().Content); !strings.Contains(out, "no sessions match the status filter · 0 clears the status filter") {
		t.Errorf("hint missing:\n%s", out)
	}
	m.sessionFilter = "zzz"
	if out := ansi.Strip(m.View().Content); !strings.Contains(out, "no sessions match /zzz") {
		t.Errorf("the text filter hint must keep priority:\n%s", out)
	}
}

func TestStatusKeysDoNothingInProject(t *testing.T) {
	m := statusModel()
	m.main = backStack{summaryComp{kind: rowProject, id: "n1:p1"}}
	m = pressKeys(m, keyMsg("1"), keyMsg("2"), keyMsg("3"))
	if len(m.statusFilters) != 0 {
		t.Errorf("statusFilters = %v, want none set in the project view", m.statusFilters)
	}
}

// wsStatusModel is statusModel with a session per tile in workspace n1:w1
// and a waiting one in n1:w2, shown in n1:w1's workspace view.
func wsStatusModel() model {
	m := statusModel()
	m.sessions["n1:s5"] = session.Session{ID: "n1:s5", WorkspaceID: "n1:w1", Name: "epsilon", Status: session.StatusWorking}
	m.sessions["n1:s6"] = session.Session{ID: "n1:s6", WorkspaceID: "n1:w2", Name: "zeta", Status: session.StatusAwaitingInput}
	m.main = backStack{workspaceComp{ws: "n1:w1"}}
	m.refilter("")
	return m
}

func wsIDs(m model, ws string) []string {
	var ids []string
	for _, s := range m.wsSessions(ws) {
		ids = append(ids, s.ID)
	}
	slices.Sort(ids)
	return ids
}

func TestWorkspaceTileCounts(t *testing.T) {
	m := wsStatusModel()
	m.sessionFilter = "alpha"
	m.statusFilters = map[string][3]bool{"n1:w1": {tileWorking: true}}
	m.refilter("")
	out := ansi.Strip(mainView(m))
	for _, want := range []string{"1  BLOCKED", "1  WAITING", "1  WORKING"} {
		if !strings.Contains(out, want) {
			t.Errorf("n1:w1 row lacks %q:\n%s", want, out)
		}
	}
	m.main = backStack{workspaceComp{ws: "n1:w2"}}
	out = ansi.Strip(mainView(m))
	for _, want := range []string{"0  BLOCKED", "1  WAITING", "1  WORKING"} {
		if !strings.Contains(out, want) {
			t.Errorf("n1:w2 row lacks %q:\n%s", want, out)
		}
	}
}

func TestWorkspaceStatusFilterKeys(t *testing.T) {
	m := wsStatusModel()
	m.statusFilters = map[string][3]bool{homeStatusScope: {tileWorking: true}}
	m.refilter("")
	if got := wsIDs(m, "n1:w1"); len(got) != 3 {
		t.Fatalf("the home filter hides workspace sessions: %v", got)
	}
	m = pressKeys(m, keyMsg("2"))
	if got := wsIDs(m, "n1:w1"); !slices.Equal(got, []string{"n1:s2"}) {
		t.Fatalf("2: workspace sessions = %v, want only waiting", got)
	}
	if got := m.statusFilterFor(homeStatusScope); got != [3]bool{tileWorking: true} {
		t.Errorf("2 changed the home filter: %v", got)
	}
	m = pressKeys(m, keyMsg("0"))
	if m.statusFilterOn("n1:w1") || len(wsIDs(m, "n1:w1")) != 3 {
		t.Fatalf("0: filter=%v sessions=%v, want all shown", m.statusFilters, wsIDs(m, "n1:w1"))
	}
	if got := m.statusFilterFor(homeStatusScope); got != [3]bool{tileWorking: true} {
		t.Errorf("0 changed the home filter: %v", got)
	}
}

func TestStatusFilterPerWorkspace(t *testing.T) {
	m := wsStatusModel()
	m = pressKeys(m, keyMsg("2"))
	m.main = backStack{workspaceComp{ws: "n1:w2"}}
	if got := wsIDs(m, "n1:w2"); !slices.Equal(got, []string{"n1:s3", "n1:s4", "n1:s6"}) {
		t.Errorf("n1:w2 sessions = %v, want all three", got)
	}
	if m.statusFilterOn("n1:w2") || !m.statusFilterOn("n1:w1") {
		t.Errorf("statusFilters = %v, want only n1:w1 on", m.statusFilters)
	}
}

func TestWorkspaceStatusFilterEmptyHint(t *testing.T) {
	m := wsStatusModel()
	delete(m.sessions, "n1:s5")
	m.refilter("")
	if f := ansi.Strip(m.View().Content); !strings.Contains(f, "1 status") {
		t.Errorf("the workspace footer should list the status keys:\n%s", f)
	}
	m = pressKeys(m, keyMsg("3"))
	if got := wsIDs(m, "n1:w1"); len(got) != 0 {
		t.Fatalf("sessions = %v, want none", got)
	}
	out := ansi.Strip(m.View().Content)
	if !strings.Contains(out, "no sessions match the status filter · 0 clears the status filter") {
		t.Errorf("hint missing:\n%s", out)
	}
	if !strings.Contains(out, "0 clear status") {
		t.Errorf("the footer should offer 0:\n%s", out)
	}
}

func TestStatusFilterKeysInHomeFooter(t *testing.T) {
	m := statusModel()
	if f := ansi.Strip(m.View().Content); !strings.Contains(f, "1 status") {
		t.Errorf("home footer should list the status keys:\n%s", f)
	}
	m = statusModel()
	delete(m.sessions, "n1:s1")
	m.refilter("")
	m = pressKeys(m, keyMsg("1"))
	if len(m.order) != 0 {
		t.Fatalf("order = %v, want empty", m.order)
	}
	if f := ansi.Strip(m.View().Content); !strings.Contains(f, "0 clear status") {
		t.Errorf("the empty status-filtered footer should offer 0:\n%s", f)
	}
}

func TestStatusFilterKeysInHelp(t *testing.T) {
	var names []string
	for _, g := range statusModel().helpGroups() {
		for _, r := range g.rows {
			if strings.HasPrefix(r.name, "filter status-") && strings.HasPrefix(r.desc, "filter by status") {
				names = append(names, r.name)
			}
		}
	}
	want := []string{"filter status-blocked"}
	if !slices.Equal(names, want) {
		t.Errorf("help rows = %q, want %q", names, want)
	}
}

func TestStatusFilterLiveStatusChange(t *testing.T) {
	m := statusModel()
	m.sessions["n1:s5"] = session.Session{ID: "n1:s5", WorkspaceID: "n1:w2", Name: "zeta", Status: session.StatusAwaitingInput}
	m.refilter("")
	m = pressKeys(m, keyMsg("2"))
	m.selectRootID("n1:s2")
	if got := m.tileCountsFor(homeStatusScope); got != [3]int{1, 2, 1} {
		t.Fatalf("counts = %v, want [1 2 1]", got)
	}
	s2 := m.sessions["n1:s2"]
	s2.Status = session.StatusWorking
	params, _ := json.Marshal(registry.Event{Type: registry.EventUpdated, Session: s2})
	m, _ = upd(m, notificationMsg(api.Notification{Method: api.MethodSessionEvent, Params: params}))
	if !slices.Equal(m.order, []string{"n1:s5"}) {
		t.Errorf("order = %v, want only the other waiting session", m.order)
	}
	if got := m.rootSessionID(); got != "n1:s5" {
		t.Errorf("cursor = %q, want it clamped onto n1:s5", got)
	}
	if got := m.tileCountsFor(homeStatusScope); got != [3]int{1, 1, 2} {
		t.Errorf("counts = %v, want [1 1 2]", got)
	}
	if !m.statusFilterFor(homeStatusScope)[tileWaiting] {
		t.Error("filter should stay on")
	}
}

// A workspace whose sessions all ended draws no tile row, so a leftover status
// filter must not take over its empty hint.
func TestWorkspaceLeftoverStatusFilterHint(t *testing.T) {
	m := wsStatusModel()
	m.main = backStack{workspaceComp{ws: "n1:w2"}}
	m = pressKeys(m, keyMsg("2"))
	for id, s := range m.sessions {
		if s.WorkspaceID == "n1:w2" {
			delete(m.sessions, id)
		}
	}
	m.refilter("")
	out := ansi.Strip(m.View().Content)
	if strings.Contains(out, "status filter") || !strings.Contains(out, "no sessions in this workspace") {
		t.Errorf("want the empty workspace hint, not the status-filter one:\n%s", out)
	}
}
