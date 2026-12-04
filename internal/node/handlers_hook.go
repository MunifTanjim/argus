package node

import (
	"context"
	"encoding/json"

	"github.com/MunifTanjim/argus/internal/adapter"
	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/session"
)

// handleHook applies an agent hook event. Blocking hooks park until the user
// answers; the agent's own prompt stays live in parallel (whoever answers first wins).
func (d *Node) handleHook(ctx context.Context, params json.RawMessage) (any, error) {
	ev, err := api.Decode[adapter.HookEvent](params)
	if err != nil {
		return api.HookResult{}, err
	}
	a, ok := d.adapterList[0], true
	if ev.Agent != "" {
		a, ok = d.adapters[ev.Agent]
	}
	if !ok {
		return api.HookResult{}, nil
	}
	ev = d.verifyPane(ctx, a, ev)
	s, alive := d.applyHook(ctx, a, ev)
	if alive && a.ShouldBlock(ev) {
		return api.HookResult{Output: d.awaitDecision(ctx, a, s.ID, newID(), ev)}, nil
	}
	return api.HookResult{}, nil
}

// verifyPane drops a pane the agent only inherited, before anything acts on it.
func (d *Node) verifyPane(ctx context.Context, a adapter.Adapter, ev adapter.HookEvent) adapter.HookEvent {
	v, ok := a.(adapter.PaneVerifier)
	if !ok {
		return ev
	}
	ev, dropped := v.VerifyPane(ctx, ev)
	if dropped != nil {
		d.releasePane(a.Agent(), *dropped)
	}
	return ev
}

// releasePane takes back a pane the session was given before it could be told it
// was not its own (its first events can beat Claude's session file), and rescans
// so the pane goes back to whoever runs in it.
func (d *Node) releasePane(agent string, p adapter.DroppedPane) {
	s, ok := d.reg.FindByAgentSession(agent, p.AgentSessionID)
	if !ok || s.Tmux.PaneID != p.PaneID || s.Tmux.Server != p.Server {
		return
	}
	d.reg.ClearPane(p.AgentSessionID)
	go d.scan(context.Background())
}

// applyHook never waits on a decision.
func (d *Node) applyHook(ctx context.Context, a adapter.Adapter, ev adapter.HookEvent) (s session.Session, alive bool) {
	api.LogAttr(ctx, "agent", a.Agent())
	s, alive = a.ProcessHook(d.reg, ev)
	api.LogAttr(ctx, "event", a.EventName(ev))
	if tool, _ := a.PermissionPayload(ev); tool != "" {
		api.LogAttr(ctx, "tool", tool)
	}
	// Rescan only for lifecycle events; per-tool-call hooks come from known
	// sessions and scanning is pure churn.
	if a.RescanOnHook(ev) {
		go d.scan(context.Background())
	}
	return s, alive
}

// canRespond reports whether handleSessionRespond has a path that answers s:
// the parked request its interaction names, or the adapter's Responder.
func (d *Node) canRespond(s session.Session) bool {
	if s.Interaction != nil {
		d.pendingMu.Lock()
		pd := d.pending[s.Interaction.RequestID]
		d.pendingMu.Unlock()
		if pd != nil && pd.sessionID == s.ID {
			return true
		}
	}
	_, ok := d.adapterFor(s.Agent).(adapter.Responder)
	return ok
}

// handleSessionRespond resolves a parked PermissionRequest with the hook
// decision JSON: the one p.RequestID names, else the one the session shows.
// When none is parked, falls back to the adapter's Responder capability for
// HTTP-service agents (e.g. opencode).
func (d *Node) handleSessionRespond(ctx context.Context, params json.RawMessage) (any, error) {
	p, err := api.Decode[api.RespondParams](params)
	if err != nil {
		return nil, err
	}
	s, ok := d.reg.Get(p.SessionID)
	rid := p.RequestID
	if rid == "" && ok && s.Interaction != nil {
		rid = s.Interaction.RequestID
	}
	if pd := d.claimPending(p.SessionID, rid); pd != nil {
		pd.ch <- p
		d.log.Info("respond delivered to parked decision", "session", p.SessionID, "request", rid, "kind", p.Kind)
		return nil, nil
	}
	if ok {
		if r, ok := d.adapterFor(s.Agent).(adapter.Responder); ok {
			if err := r.Respond(ctx, s, p); err != nil {
				d.log.Warn("responder failed", "session", p.SessionID, "err", err)
				return nil, err
			}
			if o, ok := r.(adapter.InteractionOwner); !ok || !o.OwnsInteraction() {
				d.reg.ClearInteraction(p.SessionID)
			}
			return nil, nil
		}
	}
	if p.RequestID != "" {
		d.log.Warn("respond to a request no longer parked", "session", p.SessionID, "request", p.RequestID)
		return nil, errRequestGone
	}
	d.log.Warn("respond with no parked decision, dropped", "session", p.SessionID, "kind", p.Kind)
	return nil, nil
}
