package tui

import (
	"maps"

	"github.com/MunifTanjim/argus/internal/session"
)

// tileStatus is a status tile, in display order.
type tileStatus int

const (
	tileBlocked tileStatus = iota
	tileWaiting
	tileWorking
)

// tileStatusOf maps a session to its status tile; sessions in other statuses
// have none.
func tileStatusOf(s session.Session) (tileStatus, bool) {
	switch {
	case s.Blocked():
		return tileBlocked, true
	case s.Status == session.StatusAwaitingInput:
		return tileWaiting, true
	case s.Status == session.StatusWorking, s.Status == session.StatusStarting:
		return tileWorking, true
	}
	return 0, false
}

// tileCounts counts every session per tile, before any filter.
func tileCounts(sessions map[string]session.Session) [3]int {
	var n [3]int
	for _, s := range sessions {
		if t, ok := tileStatusOf(s); ok {
			n[t]++
		}
	}
	return n
}

// homeStatusScope is home's status filter scope; a workspace's scope is its
// ID.
const homeStatusScope = "home"

// tileCountsFor counts the sessions in scope per tile, before any filter.
func (m model) tileCountsFor(scope string) [3]int {
	if scope == homeStatusScope {
		return tileCounts(m.sessions)
	}
	var n [3]int
	for _, s := range m.sessions {
		if t, ok := tileStatusOf(s); ok && s.WorkspaceID == scope {
			n[t]++
		}
	}
	return n
}

func (m model) statusFilterFor(scope string) [3]bool { return m.statusFilters[scope] }

func (m model) statusFilterOn(scope string) bool {
	return m.statusFilterFor(scope) != [3]bool{}
}

// passesStatusFilter reports whether s is in a status selected in scope; with
// no status selected every session passes.
func (m model) passesStatusFilter(scope string, s session.Session) bool {
	f := m.statusFilterFor(scope)
	if f == [3]bool{} {
		return true
	}
	t, ok := tileStatusOf(s)
	return ok && f[t]
}

// setStatusFilter replaces scope's filter. The map is copied first, since
// model copies share it.
func (m *model) setStatusFilter(scope string, f [3]bool) {
	sel := m.rootSessionID()
	next := maps.Clone(m.statusFilters)
	if next == nil {
		next = map[string][3]bool{}
	}
	if f == [3]bool{} {
		delete(next, scope)
	} else {
		next[scope] = f
	}
	m.statusFilters = next
	m.refilter(sel)
}

func (m *model) toggleStatusFilter(scope string, t tileStatus) {
	f := m.statusFilterFor(scope)
	f[t] = !f[t]
	m.setStatusFilter(scope, f)
}

func (m *model) clearStatusFilter(scope string) { m.setStatusFilter(scope, [3]bool{}) }
