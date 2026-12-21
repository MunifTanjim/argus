package opencode

import (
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
