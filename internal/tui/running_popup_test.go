package tui

import (
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/session"
)

var twoWorkflows = []session.RunningWorkflow{
	{RunID: "wf1", Name: "final-branch-review", Done: 3, Total: 7, Since: "2026-10-16T09:00:00Z"},
	{RunID: "wf2", Since: "2026-10-16T08:58:55Z"},
}

func TestRunningWorkflowsCount(t *testing.T) {
	m := withSession(sessionModel(nil), func(s *session.Session) { s.Workflows = twoWorkflows })
	if n := m.runningCount(runningWorkflows); n != 2 {
		t.Fatalf("count = %d, want 2", n)
	}
	if got, want := ansi.Strip(m.chipRow(&ctx{m: &m}, 80, 0)), " "+Icon.Workflow.Glyph+" 2 "; got != want {
		t.Fatalf("chips = %q, want %q", got, want)
	}
}

func TestRunningWorkflowRows(t *testing.T) {
	m := withSession(sessionModel(nil), func(s *session.Session) { s.Workflows = twoWorkflows })
	rows := m.runningRows(runningWorkflows)
	if len(rows) != 2 || rows[0].text != "final-branch-review · 3/7" || rows[1].text != "Workflow · 0/0" {
		t.Fatalf("rows = %+v", rows)
	}
	if rows[0].since != twoWorkflows[0].Since || rows[0].open == nil {
		t.Fatalf("row should carry since and open: %+v", rows[0])
	}
}

func TestOpenWorkflowCommand(t *testing.T) {
	m := withSession(sessionModel(nil), func(s *session.Session) { s.Workflows = twoWorkflows })
	m, cmd := upd(m, cmdMsg(sessionKeys.Workflows.name))
	runCmd(cmd)
	if _, ok := runningFront(m, runningWorkflows); !ok {
		t.Fatalf("open workflow should open the popup; front = %T", m.popups.front())
	}
}
