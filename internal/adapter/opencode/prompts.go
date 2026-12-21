package opencode

import "github.com/MunifTanjim/argus/internal/session"

// A root session shows one prompt at a time: the oldest one open in the root or
// any of its children. pendPerm and pendForm stay the per-session record of
// what is open; prompts adds the arrival order and the interaction to show.

// queuedPrompt is one open permission or form, keyed in d.prompts by its
// OpenCode request id (permission id or form id).
type queuedPrompt struct {
	sessionID string // session that raised it: the root or a child
	seq       uint64
	ix        session.Interaction
}

// queueLocked records a prompt raised by sessionID. A repeat of the same request
// keeps its place in the queue. Caller holds d.mu.
func (d *discoverer) queueLocked(sessionID, requestID string, ix session.Interaction) {
	ix.RequestID = requestID
	if q, ok := d.prompts[requestID]; ok {
		q.ix = ix
		return
	}
	d.promptSeq++
	d.prompts[requestID] = &queuedPrompt{sessionID: sessionID, seq: d.promptSeq, ix: ix}
}

// promptTitleLocked names the subagent on a child's prompt ("" for a root's own).
// Caller holds d.mu.
func (d *discoverer) promptTitleLocked(sessionID string) string {
	if _, child := d.parents[sessionID]; !child {
		return ""
	}
	if t := d.titles[sessionID]; t != "" {
		return "Subagent · " + t
	}
	return "Subagent"
}

// adoptPrompts shows on the root the prompts that a newly linked child raised.
// A child that asks is running.
func (d *discoverer) adoptPrompts(child string) {
	d.mu.Lock()
	has := false
	for _, q := range d.prompts {
		if q.sessionID == child {
			has = true
			break
		}
	}
	root := d.rootOfLocked(child)
	d.mu.Unlock()
	if has {
		d.setChildRunning(child, true)
		d.showHead(root)
	}
}

func (d *discoverer) setPerm(sessionID, requestID string, ix session.Interaction) {
	d.openPrompt(sessionID, requestID, ix,
		func() string { return d.pendPerm[sessionID] },
		func() { d.pendPerm[sessionID] = requestID })
}

func (d *discoverer) setForm(sessionID string, pf *pendingForm, ix session.Interaction) {
	d.openPrompt(sessionID, pf.formID, ix,
		func() string { return d.pendFormID(sessionID) },
		func() { d.pendForm[sessionID] = pf })
}

// openPrompt records a new open prompt for sessionID; it replaces the session's
// previous one of the same kind (cur), which store then overwrites. cur and
// store run under d.mu.
func (d *discoverer) openPrompt(sessionID, requestID string, ix session.Interaction, cur func() string, store func()) {
	d.mu.Lock()
	if old := cur(); old != "" && old != requestID {
		delete(d.prompts, old)
	}
	store()
	d.queueLocked(sessionID, requestID, ix)
	d.mu.Unlock()
	d.markPromptRaised(sessionID)
}

// pendFormID is the open form's id for sessionID, or "". Caller holds d.mu.
func (d *discoverer) pendFormID(sessionID string) string {
	if pf := d.pendForm[sessionID]; pf != nil {
		return pf.formID
	}
	return ""
}

// markPromptRaised shows the new head on the root. A child that asks is running,
// so it also joins the root's running subagents.
func (d *discoverer) markPromptRaised(sessionID string) {
	if d.isChild(sessionID) {
		d.setChildRunning(sessionID, true)
	}
	d.showHead(d.rootOf(sessionID))
}

// clearPerm closes the session's open permission. A non-empty requestID closes
// it only while it is still that request, so a newer one survives.
func (d *discoverer) clearPerm(sessionID, requestID string) {
	d.closePrompt(sessionID, requestID,
		func() string { return d.pendPerm[sessionID] },
		func() { delete(d.pendPerm, sessionID) })
}

// clearForm closes the session's open form, with the same rule as clearPerm.
func (d *discoverer) clearForm(sessionID, formID string) {
	d.closePrompt(sessionID, formID,
		func() string { return d.pendFormID(sessionID) },
		func() { delete(d.pendForm, sessionID) })
}

// closePrompt removes the session's open prompt of one kind (cur names it, drop
// forgets it) and shows the next head. cur and drop run under d.mu.
func (d *discoverer) closePrompt(sessionID, requestID string, cur func() string, drop func()) {
	d.mu.Lock()
	if c := cur(); requestID == "" || c == requestID {
		delete(d.prompts, c)
		drop()
	} else {
		delete(d.prompts, requestID)
	}
	root := d.rootOfLocked(sessionID)
	d.mu.Unlock()
	d.showHead(root)
}

// childPromptOpen reports whether id is a root whose shown prompt came from a child.
func (d *discoverer) childPromptOpen(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, child := d.parents[id]; child {
		return false
	}
	head := d.headLocked(id)
	return head != nil && head.sessionID != id
}

// dropPromptsLocked forgets every prompt raised by a session for which match
// returns true. Caller holds d.mu.
func (d *discoverer) dropPromptsLocked(match func(sessionID string) bool) {
	for id, q := range d.prompts {
		if match(q.sessionID) {
			delete(d.prompts, id)
		}
	}
	for sid := range d.pendPerm {
		if match(sid) {
			delete(d.pendPerm, sid)
		}
	}
	for sid := range d.pendForm {
		if match(sid) {
			delete(d.pendForm, sid)
		}
	}
}

func (d *discoverer) rootOf(id string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.rootOfLocked(id)
}

// headLocked returns the oldest prompt open in root's family. Caller holds d.mu.
func (d *discoverer) headLocked(root string) *queuedPrompt {
	var head *queuedPrompt
	for _, q := range d.prompts {
		if d.rootOfLocked(q.sessionID) == root && (head == nil || q.seq < head.seq) {
			head = q
		}
	}
	return head
}

// showHead puts root's oldest open prompt on the root. With none left, the root
// is Working while a child runs (it waits in its task call), else idle. A prompt
// surfaces even an untracked root, since the agent waits on the answer; with no
// prompt, an untracked (dismissed) root stays out.
func (d *discoverer) showHead(root string) {
	// Hold showMu from the read to the registry write, so a concurrent caller
	// cannot write an older head last.
	becameChild := func() bool {
		d.showMu.Lock()
		defer d.showMu.Unlock()
		d.mu.Lock()
		_, tracked := d.presence[root]
		var ix *session.Interaction
		if head := d.headLocked(root); head != nil {
			cp := head.ix
			// Read the title now: the child's link or title can arrive late.
			cp.Title = d.promptTitleLocked(head.sessionID)
			ix = &cp
		}
		childRunning := len(d.subagentsLocked(root)) > 0
		d.mu.Unlock()

		st := session.StatusAwaitingInput
		switch {
		case ix != nil:
		case !tracked:
			return false
		case childRunning:
			st = session.StatusWorking
		default:
			ix = &session.Interaction{Kind: session.InteractionIdle}
		}
		return d.upsertRoot(root, st, ix)
	}()
	// Hydration found root to be a child: its prompts belong to the real root.
	// adoptPrompts calls showHead again, so it must run after showMu is released.
	if becameChild {
		d.adoptPrompts(root)
	}
}
