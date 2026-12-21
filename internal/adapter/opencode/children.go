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

// learnSession records s's parent link and title. When either is new, it moves
// prompts the child raised (while it looked like a root, or before its title
// was known) onto its root.
func (d *discoverer) learnSession(s ocSession) {
	if d.learnLink(s) {
		d.adoptPrompts(s.ID)
	}
}

// learnLink records that s is a child of s.ParentID, with its title, and reports
// whether either changed. A child that was registered as a root (its parent was
// unknown then) leaves the registry. Unlike learnSession it never calls
// showHead, so it is safe under showMu.
func (d *discoverer) learnLink(s ocSession) (changed bool) {
	id := s.ID
	if id == "" || s.ParentID == "" || id == s.ParentID {
		return false
	}
	d.mu.Lock()
	linkChanged := d.parents[id] != s.ParentID
	d.parents[id] = s.ParentID
	titleChanged := s.Title != "" && d.titles[id] != s.Title
	if titleChanged {
		d.titles[id] = s.Title
	}
	_, registered := d.presence[id]
	_, running := d.running[id]
	root := d.rootOfLocked(id)
	d.mu.Unlock()
	if registered {
		d.unregister(id)
	}
	// A new link moves running descendants to a new root; a new title changes
	// the chip text.
	if linkChanged || (titleChanged && running) {
		d.pushSubagents(root)
	}
	return linkChanged || titleChanged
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
	d.dropPromptsLocked(func(sid string) bool { return d.rootOfLocked(sid) == id })
	d.mu.Unlock()
	d.reg.ApplyHook(registry.HookUpdate{Agent: Agent, AgentSessionID: id, Status: session.StatusDead})
}

// childUpsert maps a child's status onto its root's running-subagents list.
func (d *discoverer) childUpsert(id string, st session.Status, in *session.Interaction) {
	switch {
	case st == session.StatusWorking:
		d.setChildRunning(id, true)
	case in != nil && in.Kind == session.InteractionIdle:
		// A child that waits on its own prompt is still running.
		d.mu.Lock()
		asking := d.pendPerm[id] != "" || d.pendForm[id] != nil
		d.mu.Unlock()
		if !asking {
			d.setChildRunning(id, false)
		}
	}
}

// setChildRunning adds or removes child from the running subagents. The root
// is resolved when the list is read, so a parent link learned later moves the
// entry without extra work.
func (d *discoverer) setChildRunning(child string, on bool) {
	d.mu.Lock()
	if _, was := d.running[child]; was == on {
		d.mu.Unlock()
		return
	}
	if on {
		d.running[child] = session.RunningSubagent{
			ID: child,
			// Only orders the list; the registry keeps its own first-seen Since.
			Since: time.Now().UTC().Format(time.RFC3339),
		}
	} else {
		delete(d.running, child)
	}
	root := d.rootOfLocked(child)
	d.mu.Unlock()
	d.pushSubagents(root)
}

// subagentsLocked lists root's running subagents, oldest first. Caller holds d.mu.
func (d *discoverer) subagentsLocked(root string) []session.RunningSubagent {
	var list []session.RunningSubagent
	for child, sa := range d.running {
		if d.rootOfLocked(child) == root {
			sa.Desc = d.titles[child] // read now: the title can arrive late
			list = append(list, sa)
		}
	}
	slices.SortFunc(list, func(a, b session.RunningSubagent) int {
		if c := strings.Compare(a.Since, b.Since); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return list
}

// pushSubagents publishes root's running subagents. A root argus does not track
// (never seen, or dismissed) stays out of the registry.
func (d *discoverer) pushSubagents(root string) {
	// Hold pushMu from the read to the registry write, so a concurrent push
	// cannot write an older list last.
	d.pushMu.Lock()
	defer d.pushMu.Unlock()
	d.mu.Lock()
	if _, tracked := d.presence[root]; !tracked {
		d.mu.Unlock()
		return
	}
	list := d.subagentsLocked(root)
	d.mu.Unlock()
	if list == nil {
		list = []session.RunningSubagent{}
	}
	d.reg.ApplyHook(registry.HookUpdate{Agent: Agent, AgentSessionID: root, Subagents: &list})
}

// stopInactiveChildren removes running children that left the active set, with
// one publish per affected root.
func (d *discoverer) stopInactiveChildren(active map[string]bool) {
	roots := map[string]bool{}
	d.mu.Lock()
	for child := range d.running {
		if !active[child] {
			roots[d.rootOfLocked(child)] = true
			delete(d.running, child)
		}
	}
	d.mu.Unlock()
	for root := range roots {
		d.pushSubagents(root)
	}
}

// forgetChild drops a deleted child: its running entry, its prompts, and its
// parent link. The root is updated only when one of those changed it.
func (d *discoverer) forgetChild(child string) {
	d.mu.Lock()
	root := d.rootOfLocked(child)
	_, wasRunning := d.running[child]
	delete(d.running, child)
	hadPrompt := false
	d.dropPromptsLocked(func(sid string) bool {
		if sid == child {
			hadPrompt = true
		}
		return sid == child
	})
	d.dropLinkLocked(child)
	d.mu.Unlock()
	if wasRunning {
		d.pushSubagents(root)
	}
	if hadPrompt {
		d.showHead(root)
	}
}

// pruneChildren forgets parent links and titles of children gone from a full
// session list, unless they still run or have an open prompt.
func (d *discoverer) pruneChildren(sessions []ocSession) {
	seen := make(map[string]bool, len(sessions))
	for _, s := range sessions {
		seen[s.ID] = true
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for id := range d.parents {
		_, running := d.running[id]
		if seen[id] || running || d.pendPerm[id] != "" || d.pendForm[id] != nil {
			continue
		}
		d.dropLinkLocked(id)
	}
}

// dropLinkLocked forgets id's parent link and title. id's own children are
// re-pointed to id's parent, so they keep resolving to the same root. Caller
// holds d.mu.
func (d *discoverer) dropLinkLocked(id string) {
	if parent, ok := d.parents[id]; ok {
		for c, p := range d.parents {
			if p == id {
				d.parents[c] = parent
			}
		}
	}
	delete(d.parents, id)
	delete(d.titles, id)
}
