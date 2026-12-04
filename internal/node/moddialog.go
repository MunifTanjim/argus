package node

import (
	"context"
	"time"

	"github.com/MunifTanjim/argus/internal/adapter"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/tmux"
)

// modDialogLease ends a dialog request the mod never took down: Claude exited,
// or the mod reloaded while its dialog was up. A var so tests can shorten it.
var modDialogLease = 10 * time.Minute

// dialogKeyTimeout pads the wait for typing an answer into the pane.
const dialogKeyTimeout = 5 * time.Second

// startModDialog parks a question the agent also asks in its own terminal
// dialog, and returns the id the mod takes it down with once that dialog is
// answered. Nothing waits on it from the mod: an answer given in argus is typed
// into the session's pane, and the dialog's own handling does the rest.
func (d *Node) startModDialog(a adapter.Adapter, dk adapter.DialogKeyer, s session.Session, ev adapter.HookEvent) string {
	toolName, toolInput := a.PermissionPayload(ev)
	ctx, cancel := context.WithCancel(context.Background())
	p := &modPermission{
		id:             newID(),
		agentSessionID: s.AgentSessionID,
		toolName:       toolName,
		toolInput:      toolInput,
		out:            make(chan string, 1),
		cancel:         cancel,
	}
	p.lease = time.AfterFunc(modDialogLease, func() { d.endModPermission(p) })
	d.modPermsMu.Lock()
	d.modPerms[p.id] = p
	d.modPermsMu.Unlock()
	go func() {
		// awaitDecision clears the question on every exit; a take-down ends it empty.
		out := d.awaitDecision(ctx, a, s.ID, p.id, ev)
		p.lease.Stop()
		d.forgetModPermission(p)
		cancel()
		if out != "" {
			d.typeDialogAnswer(s, dk, dk.DialogKeys(out))
		}
	}()
	return p.id
}

// dialogWait is how long typing an answer waits for the dialog to be drawn,
// and then to close; dialogPoll is how often the pane is read meanwhile.
var (
	dialogWait = 5 * time.Second
	dialogPoll = 150 * time.Millisecond
)

// typeDialogAnswer types keys into s's pane once the dialog is on screen: an
// answer given the moment the question shows can beat the dialog's drawing,
// and keys typed then land in the prompt instead. Out of any copy mode first,
// so they reach the dialog. If the dialog is still up after, the keys are typed
// once more.
func (d *Node) typeDialogAnswer(s session.Session, dk adapter.DialogKeyer, keys []string) {
	if len(keys) == 0 {
		return
	}
	c, err := d.clientFor(s)
	if err != nil {
		d.log.Warn("cannot answer the dialog", "session", s.ID, "err", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*dialogWait+dialogKeyTimeout)
	defer cancel()
	shown := func() bool {
		screen, err := c.CapturePane(ctx, s.Tmux.PaneID, tmux.CaptureOpts{})
		return err == nil && dk.DialogShown(screen)
	}
	waitFor := func(want bool) bool {
		for end := time.Now().Add(dialogWait); time.Now().Before(end); time.Sleep(dialogPoll) {
			if shown() == want {
				return true
			}
		}
		return false
	}
	if !waitFor(true) {
		d.log.Warn("cannot answer the dialog", "session", s.ID, "err", "the dialog never showed in the pane")
		return
	}
	for try := 1; try <= 2; try++ {
		if inMode, err := c.PaneInMode(ctx, s.Tmux.PaneID); err == nil && inMode {
			_ = c.CancelMode(ctx, s.Tmux.PaneID)
		}
		if err := c.SendKeys(ctx, s.Tmux.PaneID, keys...); err != nil {
			d.log.Warn("cannot answer the dialog", "session", s.ID, "err", err)
			return
		}
		if waitFor(false) {
			d.log.Info("answered the dialog in the pane", "session", s.ID, "keys", keys, "try", try)
			return
		}
	}
	d.log.Warn("cannot answer the dialog", "session", s.ID, "err", "the dialog stayed open after the keys")
}
