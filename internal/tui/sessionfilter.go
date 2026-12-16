package tui

import (
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"github.com/MunifTanjim/argus/internal/session"
)

// sessionMatches reports whether q, case-insensitively, is in a field that s's
// card shows.
func sessionMatches(s session.Session, q string) bool {
	if q == "" {
		return true
	}
	q = strings.ToLower(q)
	fields := []string{s.Name, s.Repo, s.Branch, s.NodeLabel}
	if s.Summary != nil {
		fields = append(fields, s.Summary.Task)
	}
	for _, f := range fields {
		if strings.Contains(strings.ToLower(f), q) {
			return true
		}
	}
	return false
}

func (m *model) setSessionFilter(q string) {
	sel := m.rootSessionID()
	m.sessionFilter = strings.TrimSpace(q)
	m.refilter(sel)
}

// filterPrompt edits a list's text filter: a session list's, or the help's.
type filterPrompt struct {
	input textinput.Model
	on    bool
}

func (f filterPrompt) start(q string) (filterPrompt, tea.Cmd) {
	f.input = newProjectsInput()
	f.input.SetValue(q)
	f.on = true
	return f, f.input.Focus()
}

// handleKey edits the prompt and returns the query to apply: "" once esc
// clears it.
func (f filterPrompt) handleKey(msg tea.KeyPressMsg) (filterPrompt, tea.Cmd, string) {
	switch {
	case msg.Code == tea.KeyEscape:
		f.on = false
		return f, nil, ""
	case msg.String() == "enter":
		f.on = false
		return f, nil, f.input.Value()
	}
	var cmd tea.Cmd
	f.input, cmd = f.input.Update(msg)
	return f, cmd, f.input.Value()
}

func (f filterPrompt) view() string {
	return asstStyle.Render("filter: " + f.input.View() + "  enter keep · esc clear")
}

// sessionFilterTitle is the title suffix that names the session filters on.
func (m model) sessionFilterTitle() string {
	var s string
	if m.sessionFilter != "" {
		s += "  /" + m.sessionFilter
	}
	return dimStyle.Render(s)
}

// refreshTitle follows a session list's title while a refresh is in flight.
func (m model) refreshTitle() string {
	if m.refreshes == 0 {
		return ""
	}
	return dimStyle.Render("  refreshing…")
}

// emptyFilterHint is the line a session list shows when its filters hide every
// session; scope is its status filter scope and back the key that clears the
// text filter.
func (m model) emptyFilterHint(section, scope string, back binding) string {
	if m.sessionFilter != "" {
		return "no sessions match /" + m.sessionFilter + " · " + m.keyTextOn(section, back) + " clears"
	}
	return "no sessions match the status filter · " + m.keyTextOn(section, listKeys.StatusClear) + " clears the status filter"
}
