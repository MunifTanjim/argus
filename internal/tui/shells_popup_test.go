package tui

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/transcript"
)

var twoShells = []session.RunningShell{
	{ID: "b1", ToolUseID: "t1", Command: "make test", Desc: "run tests", Since: "2026-10-16T09:00:00Z"},
	{ID: "b2", ToolUseID: "t2", Command: "npm run dev", Since: "2026-10-16T08:58:55Z"},
}

// withShells publishes the live session with shells running, as the node would.
func withShells(m model, shells []session.RunningShell) model {
	s := m.sessions[m.liveSessionID()]
	s.Shells = shells
	params, _ := json.Marshal(registry.Event{Type: registry.EventUpdated, Session: s})
	m, _ = upd(m, notificationMsg(api.Notification{Method: api.MethodSessionEvent, Params: params}))
	return m
}

func openShellsPopup(t *testing.T, m model) model {
	t.Helper()
	m, cmd := upd(m, cmdMsg(sessionKeys.Shells.name))
	runCmd(cmd)
	if _, ok := runningFront(m, runningShells); !ok {
		t.Fatalf("open shell should open the popup; front = %T", m.popups.front())
	}
	return m
}

func runningFront(m model, k runningKind) (runningPopup, bool) {
	p, ok := m.popups.front().(runningPopup)
	return p, ok && p.kind == k
}

// zoneAt is the screen cell where the chip of running kind k starts.
func zoneAt(m model, k runningKind) (x, y int, ok bool) { return chipZoneAt(m, runningChips[k]) }

func TestDockRuleShowsRunningShells(t *testing.T) {
	m := withSession(sessionModel(nil), func(s *session.Session) {
		s.Summary = &session.Summary{ModelName: "Opus 5.5", Effort: "high"}
	})
	m.width = 120
	_, before := m.dockRules(80, ColorBorder)
	m = withSession(m, func(s *session.Session) { s.Subagents, s.Shells = twoRunning, twoShells })
	_, bottom := m.dockRules(80, ColorBorder)
	if bottom != before {
		t.Fatalf("running work should leave the rule unchanged: %q", ansi.Strip(bottom))
	}
	if got := ansi.Strip(bottom); strings.Contains(got, Icon.ShellRunning.Glyph) || strings.Contains(got, Icon.Subagent.Glyph) {
		t.Fatalf("the rule should hold no running counts: %q", got)
	}
}

func TestShellsPopupListsRunning(t *testing.T) {
	fixClock(t)
	m := withShells(sessionModel(nil), twoShells)
	m.width, m.height = 120, 30
	m = openShellsPopup(t, m)
	out := viewText(m)
	for _, want := range []string{"Shells", "run tests", "npm run dev"} {
		if !strings.Contains(out, want) {
			t.Fatalf("popup should show %q:\n%s", want, out)
		}
	}
	if l := lineWith(out, "run tests"); !strings.Contains(l, formatElapsed(12*time.Second)) {
		t.Fatalf("row should show its elapsed time: %q", l)
	}
	if l := lineWith(out, "npm run dev"); !strings.Contains(l, formatElapsed(77*time.Second)) {
		t.Fatalf("row should show its elapsed time: %q", l)
	}
	if !m.popups.front().spins(&ctx{m: &m}) {
		t.Fatal("the popup should tick while open")
	}
}

func TestShellsPopupEnterDrills(t *testing.T) {
	rc := &recordingClient{}
	m := withShells(resumeInto(streamModel(rc), "n1:s1", subagentEntry()), twoShells)
	m = openShellsPopup(t, m)
	before := countCalls(rc, api.MethodSessionToolDetail)
	m, cmd := upd(m, keyMsg("enter"))
	runCmd(cmd)
	if len(m.popups) != 0 {
		t.Fatalf("enter should close the popup: %v", m.popups)
	}
	tr := trOf(m)
	if tr.historyView != histDetail || len(tr.transcript.detailStack) != 1 {
		t.Fatalf("want one detail frame: view=%v frames=%d", tr.historyView, len(tr.transcript.detailStack))
	}
	f := tr.transcript.detailStack[0]
	if len(f.items) != 1 || f.items[0].Kind != transcript.EntryTool || f.items[0].ToolName != "Bash" || f.items[0].ToolID != "t1" {
		t.Fatalf("frame should hold the shell's Bash call: %+v", f.items)
	}
	if got := countCalls(rc, api.MethodSessionToolDetail); got != before+1 {
		t.Fatalf("the drill should fetch the call's detail: %d calls, want %d", got, before+1)
	}
	if m.focused != mainPane {
		t.Fatalf("focus = %v, want the transcript", m.focused)
	}
}

func TestShellsPopupClosesWhenNoneRun(t *testing.T) {
	m := withShells(sessionModel(nil), twoShells)
	m = openShellsPopup(t, m)
	m = pressKeys(m, keyMsg("j"))
	m = withShells(m, twoShells[:1])
	if p, ok := runningFront(m, runningShells); !ok || p.cursor != 0 {
		t.Fatalf("a dropped row should clamp the cursor: %+v", m.popups.front())
	}
	m = withShells(m, nil)
	if len(m.popups) != 0 {
		t.Fatalf("the popup should close when none run: %v", m.popups)
	}
}

func TestShellsListCommand(t *testing.T) {
	m := sessionModel(nil)
	m, _ = upd(m, cmdMsg(sessionKeys.Shells.name))
	if len(m.popups) != 0 {
		t.Fatalf("no running shells: nothing should open: %v", m.popups)
	}
	m = withShells(m, twoShells)
	openShellsPopup(t, m)
	openShellsPopup(t, withFocus(m, sessionDock))
}

func TestShellsClickOpensPopup(t *testing.T) {
	m := withShells(withRunning(sessionModel(nil), twoRunning), twoShells)
	m.width, m.height = 120, 30
	m = withMouse(m)
	x, y, ok := zoneAt(m, runningShells)
	if !ok {
		t.Fatal("no shells hit zone")
	}
	if cell := ansi.Cut(strings.Split(ansi.Strip(m.View().Content), "\n")[y], x+1, x+2); cell != Icon.ShellRunning.Glyph {
		t.Fatalf("the pill holds %q after its pad, want the shell glyph", cell)
	}
	m2, _ := click(m, x, y)
	if _, ok := runningFront(m2, runningShells); !ok || m2.focused != mainPane {
		t.Fatalf("a click on the chip should open the popup and keep focus: %T focus=%v", m2.popups.front(), m2.focused)
	}
	x, y, _ = zoneAt(m, runningSubagents)
	m, _ = click(m, x, y)
	if _, ok := runningFront(m, runningSubagents); !ok {
		t.Fatalf("the subagent chip should still open its popup: %T", m.popups.front())
	}
}

func TestChipZoneNeedsThePillDrawn(t *testing.T) {
	m := withSession(sessionModel(nil), func(s *session.Session) { s.Subagents, s.Shells = twoRunning, twoShells })
	pw := ansi.StringWidth(" " + Icon.Subagent.Glyph + " 2 ")
	c := &ctx{m: &m, area: &hitArea{}}
	row := ansi.Strip(m.chipRow(c, pw+1+pw-1, 0))
	if strings.Contains(row, Icon.ShellRunning.Glyph) || !strings.Contains(row, Icon.Subagent.Glyph) {
		t.Fatalf("only the subagents pill fits: %q", row)
	}
	if len(c.area.zones) != 1 || c.area.zones[0].target != (hitTarget{kind: hitChip, index: int(chipSubagents)}) {
		t.Fatalf("zones = %+v, want the subagents chip only", c.area.zones)
	}
	if got := m.chipRow(&ctx{m: &m}, pw-1, 0); got != "" {
		t.Fatalf("no pill fits: %q", got)
	}
}

func TestShellsPopupRowWithoutCallStaysOpen(t *testing.T) {
	rc := &recordingClient{}
	m := withShells(resumeInto(streamModel(rc), "n1:s1", subagentEntry()), []session.RunningShell{{ID: "b9", Command: "sleep 9"}})
	m = withFocus(m, sessionDock)
	m = openShellsPopup(t, m)
	m, cmd := upd(m, keyMsg("enter"))
	runCmd(cmd)
	if _, ok := runningFront(m, runningShells); !ok || m.focused != sessionDock {
		t.Fatalf("a shell with no call has nothing to open: popup=%T focus=%v", m.popups.front(), m.focused)
	}
}

func TestShellsPopupRowText(t *testing.T) {
	m := withShells(sessionModel(nil), []session.RunningShell{
		{ID: "b1", Command: "make test", Desc: "run tests"},
		{ID: "b2"},
	})
	m.width, m.height = 120, 30
	m = openShellsPopup(t, m)
	out := viewText(m)
	if !strings.Contains(out, "run tests · make test") {
		t.Fatalf("a row should show its description and command:\n%s", out)
	}
	if lineWith(out, "Shell ") == "" {
		t.Fatalf("a shell with neither should read Shell:\n%s", out)
	}
}

func TestRunningPopupsKeepTheirOwnScroll(t *testing.T) {
	m := withShells(withRunning(sessionModel(nil), twoRunning), twoShells)
	m.width, m.height = 120, 30
	m = openSubagentsPopup(t, m)
	viewText(m)
	m = pressKeys(m, keyMsg("esc"))
	m = openShellsPopup(t, m)
	viewText(m)
	for _, k := range []string{"subagents", "shells"} {
		if _, ok := m.listScroll[k]; !ok {
			t.Fatalf("each popup should keep its scroll under its own key; have %v", m.listScroll)
		}
	}
}
