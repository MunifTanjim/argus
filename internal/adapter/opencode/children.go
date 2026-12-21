package opencode

import (
	"slices"
	"strings"
	"time"

	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
)

// OpenCode runs a subagent as a child session (parentID set). argus shows only
// root sessions; a child's activity and prompts belong to its root.

// learnParent records that id is a child of parentID. A child that was already
// registered as a root (its parent was unknown then) leaves the registry.
func (d *discoverer) learnParent(id, parentID string) {
	if id == "" || parentID == "" || id == parentID {
		return
	}
	d.mu.Lock()
	d.parents[id] = parentID
	_, registered := d.presence[id]
	d.mu.Unlock()
	if registered {
		d.unregister(id)
	}
}

// learnSession records s's parent link and, for a child, its title.
func (d *discoverer) learnSession(s ocSession) {
	if s.ParentID == "" {
		return
	}
	d.learnParent(s.ID, s.ParentID)
	if s.Title != "" {
		d.mu.Lock()
		d.titles[s.ID] = s.Title
		d.mu.Unlock()
	}
}

// rootOfLocked follows the parent chain to the top session. Caller holds d.mu.
func (d *discoverer) rootOfLocked(id string) string {
	for range maxParentDepth {
		p, ok := d.parents[id]
		if !ok {
			return id
		}
		id = p
	}
	return id
}

func (d *discoverer) isChild(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, ok := d.parents[id]
	return ok
}

// unregister drops a root session from argus.
func (d *discoverer) unregister(id string) {
	d.mu.Lock()
	delete(d.presence, id)
	delete(d.panes, id)
	delete(d.pendPerm, id)
	delete(d.pendForm, id)
	d.mu.Unlock()
	d.reg.ApplyHook(registry.HookUpdate{Agent: Agent, AgentSessionID: id, Status: session.StatusDead})
}

// childUpsert maps a child's status onto its root's running-subagents list.
func (d *discoverer) childUpsert(id string, st session.Status, in *session.Interaction) {
	switch {
	case st == session.StatusWorking:
		d.setChildRunning(id, true)
	case in != nil && in.Kind == session.InteractionIdle:
		d.setChildRunning(id, false)
	}
}

// setChildRunning adds or removes child from its root's running subagents.
func (d *discoverer) setChildRunning(child string, on bool) {
	d.mu.Lock()
	root := d.rootOfLocked(child)
	m := d.running[root]
	_, was := m[child]
	switch {
	case on && !was:
		if m == nil {
			m = map[string]session.RunningSubagent{}
			d.running[root] = m
		}
		m[child] = session.RunningSubagent{
			ID:    child,
			Desc:  d.titles[child],
			Since: time.Now().UTC().Format(time.RFC3339),
		}
	case !on && was:
		delete(m, child)
		if len(m) == 0 {
			delete(d.running, root)
		}
	default:
		d.mu.Unlock()
		return
	}
	d.mu.Unlock()
	d.pushSubagents(root)
}

// pushSubagents publishes root's running subagents. A root argus does not track
// (never seen, or dismissed) stays out of the registry.
func (d *discoverer) pushSubagents(root string) {
	d.mu.Lock()
	if _, tracked := d.presence[root]; !tracked {
		d.mu.Unlock()
		return
	}
	list := make([]session.RunningSubagent, 0, len(d.running[root]))
	for _, sa := range d.running[root] {
		list = append(list, sa)
	}
	d.mu.Unlock()
	slices.SortFunc(list, func(a, b session.RunningSubagent) int {
		if c := strings.Compare(a.Since, b.Since); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	d.reg.ApplyHook(registry.HookUpdate{Agent: Agent, AgentSessionID: root, Subagents: &list})
}

// stopInactiveChildren removes running children that left the active set.
func (d *discoverer) stopInactiveChildren(active map[string]bool) {
	var stale []string
	d.mu.Lock()
	for _, m := range d.running {
		for child := range m {
			if !active[child] {
				stale = append(stale, child)
			}
		}
	}
	d.mu.Unlock()
	for _, child := range stale {
		d.setChildRunning(child, false)
	}
}

// forgetChild drops a deleted child and its running entry.
func (d *discoverer) forgetChild(child string) {
	d.setChildRunning(child, false)
	d.mu.Lock()
	delete(d.parents, child)
	delete(d.titles, child)
	d.mu.Unlock()
}
