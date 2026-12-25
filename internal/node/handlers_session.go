package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/MunifTanjim/argus/internal/adapter"
	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/mux"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/rexmux"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/spawn"
	"github.com/MunifTanjim/argus/internal/tmux"
	"github.com/MunifTanjim/argus/internal/transcript"
	"github.com/google/uuid"
	"golang.org/x/sys/unix"
)

// Session-facing RPC handlers: reads from the registry and tmux control of panes.

// submitDelay is the pause between injecting text and the submitting Enter. A CR
// coalesced into the same stdin read as the text is swallowed (treated as paste),
// so the message never submits; holding Enter back as a separate read fixes it.
// See TestSessionInputDelaysEnterAfterText.
var submitDelay = 75 * time.Millisecond

func (d *Node) handleSessionsList(context.Context, json.RawMessage) (any, error) {
	return d.snapshotWithCaps(), nil
}

func (d *Node) snapshotWithCaps() []session.Session {
	snap := d.reg.Snapshot()
	for i := range snap {
		snap[i] = d.withCaps(snap[i])
	}
	return snap
}

// withCaps stamps node-computed capability fields onto a session before it is
// emitted to a client, so they reflect this node's tmux and installed agents.
func (d *Node) withCaps(s session.Session) session.Session {
	s.CanOpenTerminal = d.canOpenTerminal(s)
	q, ok := d.adapterFor(s.Agent).(adapter.PromptQueuer)
	s.CanPrompt = s.TakesPrompt(ok && q.QueuesPrompts(s))
	s.Parent = d.parentRef(s)
	_, s.CanAttachImage = d.imagePrompter(s)
	return s
}

// imagePrompter returns s's agent as an ImagePrompter when s can take images.
func (d *Node) imagePrompter(s session.Session) (adapter.ImagePrompter, bool) {
	ip, ok := d.adapterFor(s.Agent).(adapter.ImagePrompter)
	// The images are pasted into the pane, so its mux must paste them.
	_, pastes := d.clients[s.Tmux.Server].(adapter.ImagePane)
	return ip, ok && pastes && ip.CanAttachImage(s)
}

func (d *Node) parentRef(s session.Session) *session.ParentRef {
	key := registry.SessionAgentKey(s)
	if d.orch == nil || key == "" {
		return nil
	}
	link, ok, err := d.orch.Link(context.Background(), api.Actor{Node: d.id, Key: key})
	if err != nil {
		d.log.Debug("orch: link lookup failed", "session", s.ID, "err", err)
		return nil
	}
	if !ok {
		return nil
	}
	ref := &session.ParentRef{ID: actorID(link.Parent)}
	if link.Parent.Node != d.id {
		// The parent's node is not asked: it is gone once the link ended or the
		// parent's node said the parent ended.
		ref.Gone = link.EndedBy != "" || link.ParentEnded
		return ref
	}
	_, live := d.sessionForKey(link.Parent.Key)
	ref.Gone = !live
	return ref
}

// canOpenTerminal reports whether argus can show a terminal for this live session
// on this node.
func (d *Node) canOpenTerminal(s session.Session) bool {
	return (s.Controllable() && d.viewable(s.Tmux.Server)) || d.canSpawnViewer(s)
}

// canSpawnViewer reports whether argus can spawn a terminal viewer for a session
// whose agent is headless (adapter.IsHeadless): a pane is a disposable view of a
// session that lives on its own, not the session's own process.
func (d *Node) canSpawnViewer(s session.Session) bool {
	if !d.adapterFor(s.Agent).IsHeadless() || !d.caps.SpawnSession || !d.viewable(d.spawnServer) || s.Cwd == "" || s.AgentSessionID == "" {
		return false
	}
	name, _, ok := d.adapterFor(s.Agent).ResumeCommand(s.AgentSessionID)
	if !ok {
		return false
	}
	return d.binaryAvailable(name)
}

// recoverViewerPane recovers from a live terminal setup failure caused by an
// adopted viewer pane that died out-of-band, leaving a stale controllable record.
// It only applies to sessions whose pane is a viewer (canSpawnViewer); for any
// other session it reports ok=false so the original error stands.
func (d *Node) recoverViewerPane(ctx context.Context, s session.Session) (session.Session, mux.Mux, bool) {
	if !d.canSpawnViewer(s) {
		return s, nil, false
	}
	d.reg.ClearPane(s.AgentSessionID)
	if _, err := d.spawnAndAdopt(ctx, s.Agent, s.AgentSessionID, s.Cwd, s.ID); err != nil {
		return s, nil, false
	}
	s2, c2, err := d.resolve(s.ID)
	if err != nil {
		return s, nil, false
	}
	return s2, c2, true
}

// binaryAvailable memoizes a PATH lookup for an agent binary. It backs the
// display signal only; terminal.open does the authoritative check when it spawns.
func (d *Node) binaryAvailable(name string) bool {
	if name == "" {
		return false
	}
	d.binMu.Lock()
	defer d.binMu.Unlock()
	if d.binCache == nil {
		d.binCache = map[string]bool{}
	}
	if v, ok := d.binCache[name]; ok {
		return v
	}
	_, err := exec.LookPath(name)
	d.binCache[name] = err == nil
	return d.binCache[name]
}

// handleNodeIdentify announces this node's identity over the gateway uplink. An
// explicit capabilities object records whether the caller accepts CBOR frames;
// identify without one (clients re-identify during trust sync) or with malformed
// params leaves that unchanged. A caller holding a link session that declares
// resume gets the session's resume token and the session keeps notifications
// for a resume. A session that speaks for no principal (a plaintext relay
// channel whose gateway named no admitting token) is never resumable: no
// client could take it over, so it gets no token.
func (d *Node) handleNodeIdentify(ctx context.Context, params json.RawMessage) (any, error) {
	var resumeToken string
	if p, err := api.Decode[api.IdentifyParams](params); err == nil && p.Capabilities != nil {
		// The CBOR choice belongs to the link the identify arrived on, which
		// may no longer hold its session.
		if h, ok := holdFrom(ctx); ok {
			if r, ok := h.sink.(api.CBORNegotiator); ok {
				r.SetRemoteCBOR(p.Capabilities.CBOR)
			}
		} else if n, ok := api.NotifierFrom(ctx); ok {
			if r, ok := n.(api.CBORNegotiator); ok {
				r.SetRemoteCBOR(p.Capabilities.CBOR)
			}
		}
		if n, ok := api.NotifierFrom(ctx); ok {
			if s, ok := n.(*linkSession); ok {
				resume := p.Capabilities.Resume && s.principal != (principal{})
				s.SetResumable(resume)
				if resume {
					resumeToken = s.Token()
				}
			}
		}
	}
	res := api.IdentifyResult{ID: d.id, Label: d.label, Version: d.version, Capabilities: d.caps, IdentityPubKey: d.identityPubB64, SignerPubKey: d.signerPubB64, LockDisabled: d.localDisabled(), P2PEndpoints: d.advertisedEndpoints(), ResumeToken: resumeToken}
	if st := d.trust.Load(); st != nil {
		res.Tip = st.Tip()
	}
	return res, nil
}

// handleServerInfo lets a client talking directly to a plain node read the
// version and spawn target (just this node) so it can gate the spawn UI on tmux
// availability up front. The ID is empty: a plain node has no routing namespace,
// so the client addresses it implicitly. The gateway overrides this with its own
// cross-node aggregation.
func (d *Node) handleServerInfo(context.Context, json.RawMessage) (any, error) {
	return api.ServerInfo{
		Version:   d.version,
		StartedAt: api.StartedAtRFC3339(),
		Nodes:     []api.NodeInfo{{Label: d.label, Version: d.version, Capabilities: d.caps}},
	}, nil
}

// handleSessionsRefresh rescans on demand, then returns the current snapshot.
func (d *Node) handleSessionsRefresh(ctx context.Context, _ json.RawMessage) (any, error) {
	d.scan(ctx)
	return d.snapshotWithCaps(), nil
}

func (d *Node) handleTranscriptView(_ context.Context, params json.RawMessage) (any, error) {
	p, err := api.Decode[api.TranscriptParams](params)
	if err != nil {
		return nil, err
	}
	s, ok := d.reg.Get(p.SessionID)
	if !ok {
		return nil, fmt.Errorf("unknown session: %s", p.SessionID)
	}
	v, err := d.transcriptView(s)
	if err != nil {
		return v, err
	}
	v.Entries = transcript.MarkGroups(v.Entries, s.Agent)
	return v, nil
}

// handleSessionToolDetail returns one tool entry's full input/result by tool_use
// id; transcript entries ship without these heavy bodies.
func (d *Node) handleSessionToolDetail(_ context.Context, params json.RawMessage) (any, error) {
	p, err := api.Decode[api.ToolDetailParams](params)
	if err != nil {
		return nil, err
	}
	s, ok := d.reg.Get(p.SessionID)
	if !ok {
		return nil, fmt.Errorf("unknown session: %s", p.SessionID)
	}
	if s.TranscriptPath == "" {
		return nil, fmt.Errorf("session has no transcript: %s", p.SessionID)
	}
	td, found, err := d.adapterFor(s.Agent).FindToolDetail(s.TranscriptPath, p.AgentID, p.ToolID)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: "unknown tool: " + p.ToolID}
	}
	return toAPIToolDetail(td), nil
}

func toAPIToolDetail(td transcript.ToolDetail) api.ToolDetail {
	return api.ToolDetail{ToolInput: td.ToolInput, Result: td.Result, ResultIsError: td.ResultIsError}
}

// handleSessionCapture returns a live capture of a session's tmux pane.
func (d *Node) handleSessionCapture(ctx context.Context, params json.RawMessage) (any, error) {
	p, err := api.Decode[api.SessionRef](params)
	if err != nil {
		return nil, err
	}
	s, c, err := d.resolve(p.SessionID)
	if err != nil {
		return nil, err
	}
	// NoJoin: keep physical rows so the app renders the pane exactly (no wrap).
	screen, err := c.CapturePane(ctx, s.Tmux.PaneID, mux.CaptureOpts{Escapes: true, NoJoin: true})
	if err != nil {
		return nil, err
	}
	return api.CaptureResult{Screen: screen}, nil
}

// handleSessionInput delivers input to a session over its input channel: the
// agent's own prompt API for an InputAPI session (opencode, Claude over its
// mod), or tmux keystrokes for an InputPane session.
func (d *Node) handleSessionInput(ctx context.Context, params json.RawMessage) (any, error) {
	p, err := api.Decode[api.InputParams](params)
	if err != nil {
		return nil, err
	}
	if err := orderInput(ctx, "s:"+p.SessionID, p.InputSeq); err != nil {
		return nil, err
	}
	s, ok := d.reg.Get(p.SessionID)
	if !ok {
		return nil, fmt.Errorf("unknown session: %s", p.SessionID)
	}
	if len(p.Attachments) > 0 {
		return d.sendImageInput(ctx, s, p)
	}
	res, err := d.sendInput(ctx, s, p)
	// The agent holds argus's prompts until someone types in its pane: fill the
	// owner's prompt in place of the draft and press Enter there, which lifts the
	// hold. Agents' messages are not typed: they wait for the owner.
	if errors.Is(err, api.ErrInputHeld) {
		if f, ok := d.paneFiller(s); ok {
			return nil, d.fillAndSubmit(ctx, s, f, p.Text)
		}
	}
	return res, err
}

// paneFiller returns s's agent as a PaneFiller when s has a pane to press Enter in.
func (d *Node) paneFiller(s session.Session) (adapter.PaneFiller, bool) {
	f, ok := d.adapterFor(s.Agent).(adapter.PaneFiller)
	return f, ok && s.Controllable()
}

func (d *Node) sendInput(ctx context.Context, s session.Session, p api.InputParams) (any, error) {
	switch s.Input {
	case session.InputAPI:
		return d.sendPromptInput(ctx, s, p)
	case session.InputPane:
		return d.sendPaneInput(ctx, s, p)
	default:
		return nil, fmt.Errorf("%s: %w", s.ID, api.ErrNoTerminalControl)
	}
}

func (d *Node) deliverPrompt(ctx context.Context, s session.Session, text string) error {
	_, err := d.sendInput(ctx, s, api.InputParams{SessionID: s.ID, Text: text, Submit: true, Prepare: true})
	return err
}

// tmux and Rex paste images. sendImageInput checks for ImagePane at run time,
// so these checks make a change to the interface fail at compile time.
var (
	_ adapter.ImagePane = (*tmux.Client)(nil)
	_ adapter.ImagePane = (*rexmux.Mux)(nil)
)

// sendImageInput delivers a prompt with uploaded images. Once the adapter was
// called the uploads are removed whatever it returned: on success the agent has
// read them, on failure the client re-uploads from its own copy.
func (d *Node) sendImageInput(ctx context.Context, s session.Session, p api.InputParams) (any, error) {
	if !p.Submit {
		return nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: "attachments require submit"}
	}
	paths := make([]string, len(p.Attachments))
	for i, id := range p.Attachments {
		path, ok := d.uploads.Path(s.ID, id)
		if !ok {
			return nil, &api.RPCError{Code: api.CodeUnknownUpload, Message: api.ErrUnknownUpload.Error() + ": " + id}
		}
		paths[i] = path
	}
	cannotAttach := fmt.Errorf("%s: %w", s.ID, api.ErrCannotAttachImage)
	ip, ok := d.imagePrompter(s)
	if !ok {
		return nil, cannotAttach
	}
	_, c, err := d.resolve(s.ID)
	if err != nil {
		return nil, err
	}
	pane, ok := c.(adapter.ImagePane)
	if !ok {
		return nil, cannotAttach
	}
	warning, err := ip.SendImagePrompt(ctx, pane, s, p.Text, paths)
	for _, id := range p.Attachments {
		d.uploads.Remove(id)
	}
	if err != nil {
		return nil, err
	}
	return api.InputResult{Warning: warning}, nil
}

// sendPaneInput sends text (and optionally Enter) to a session's pane, after
// optionally normalizing the pane for input (exit copy mode; ensure vim insert).
func (d *Node) sendPaneInput(ctx context.Context, s session.Session, p api.InputParams) (any, error) {
	_, c, err := d.resolve(s.ID)
	if err != nil {
		return nil, err
	}
	sentText := false
	if p.Text != "" {
		if p.Prepare {
			if err := d.adapterFor(s.Agent).PrepareTextInput(ctx, c, s.Tmux.PaneID); err != nil {
				return nil, err
			}
		}
		// Multi-line must be pasted: as literal keystrokes a raw LF is dropped and a
		// raw CR submits early, so newlines are lost; bracketed paste preserves them.
		// Single-line stays literal so interactive triggers (slash menus, @-mentions)
		// still fire as typed.
		if strings.Contains(p.Text, "\n") {
			if err := c.PasteText(ctx, s.Tmux.PaneID, p.Text); err != nil {
				return nil, err
			}
		} else if err := c.SendText(ctx, s.Tmux.PaneID, p.Text); err != nil {
			return nil, err
		}
		sentText = true
	}
	if p.Submit {
		// Hold Enter back after injecting text so the TUI reads it separately. See submitDelay.
		if sentText {
			if err := sleepCtx(ctx, submitDelay); err != nil {
				return nil, err
			}
		}
		if err := c.SendKeys(ctx, s.Tmux.PaneID, "Enter"); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

// sendPromptInput delivers a prompt to an InputAPI session over its agent's API.
// A working session whose agent fills its own input box gets the text filled
// and submitted with Enter in its pane, so the agent queues it as typed there.
func (d *Node) sendPromptInput(ctx context.Context, s session.Session, p api.InputParams) (any, error) {
	a := d.adapterFor(s.Agent)
	if p.Text == "" {
		return nil, fmt.Errorf("%s: %w", s.ID, api.ErrNoTerminalControl)
	}
	if si, ok := a.(adapter.ShellInput); ok && p.Submit && si.IsShellInput(p.Text) {
		submit, err := si.SendShellInput(ctx, s, p.Text)
		if err != nil || !submit {
			return nil, err
		}
		return nil, d.submitInPane(ctx, s)
	}
	if f, ok := d.paneFiller(s); ok && s.Status == session.StatusWorking {
		return nil, d.fillAndSubmit(ctx, s, f, p.Text)
	}
	pr, ok := a.(adapter.Prompter)
	if !ok {
		return nil, fmt.Errorf("%s: %w", s.ID, api.ErrNoTerminalControl)
	}
	if err := pr.SendPrompt(ctx, s, p.Text); err != nil {
		return nil, err
	}
	return nil, nil
}

func (d *Node) fillAndSubmit(ctx context.Context, s session.Session, f adapter.PaneFiller, text string) error {
	if _, _, err := d.resolve(s.ID); err != nil {
		return err
	}
	filled, err := f.FillPrompt(ctx, s, text)
	if err != nil || !filled {
		return err
	}
	return d.submitInPane(ctx, s)
}

// submitInPane presses Enter in s's pane, leaving copy mode first so the key
// reaches the agent. A permission, question or plan that opened since the input
// was staged gets no Enter: the key would answer it.
func (d *Node) submitInPane(ctx context.Context, s session.Session) error {
	_, c, err := d.resolve(s.ID)
	if err != nil {
		return err
	}
	if cur, ok := d.reg.Get(s.ID); !ok || cur.InteractionPending() {
		return fmt.Errorf("%s: %w", s.ID, api.ErrSessionBusy)
	}
	inMode, err := c.PaneInMode(ctx, s.Tmux.PaneID)
	if err != nil {
		return err
	}
	if inMode {
		if err := c.CancelMode(ctx, s.Tmux.PaneID); err != nil {
			return err
		}
	}
	return c.SendKeys(ctx, s.Tmux.PaneID, "Enter")
}

// sleepCtx waits for d, returning early if ctx is cancelled.
func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// handleSessionKey sends one or more named keys (Escape, C-c, ...) to a pane.
func (d *Node) handleSessionKey(ctx context.Context, params json.RawMessage) (any, error) {
	p, err := api.Decode[api.KeyParams](params)
	if err != nil {
		return nil, err
	}
	if err := orderInput(ctx, "s:"+p.SessionID, p.InputSeq); err != nil {
		return nil, err
	}
	s, c, err := d.resolve(p.SessionID)
	if err != nil {
		return nil, err
	}
	if len(p.Keys) == 0 {
		return nil, nil
	}
	return nil, c.SendKeys(ctx, s.Tmux.PaneID, p.Keys...)
}

// resolveSpawnCommand: an explicit p.Command wins; otherwise the agent's adapter
// owns construction (adapterFor falls back to the first adapter for unknown agents).
func (d *Node) resolveSpawnCommand(p api.SpawnParams, presetID string) (command string, args []string) {
	if p.Command != "" {
		if p.Prompt != "" {
			args = []string{p.Prompt}
		}
		return p.Command, args
	}
	return d.adapterFor(p.Agent).SpawnCommand(adapter.SpawnOptions{Prompt: p.Prompt, Model: p.Model, SessionID: presetID, Name: p.Name})
}

func (d *Node) handleAgentModelList(ctx context.Context, params json.RawMessage) (any, error) {
	p, err := api.Decode[api.AgentModelListParams](params)
	if err != nil {
		return nil, err
	}
	a, ok := d.adapters[p.Agent]
	if !ok {
		return nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: "unknown agent " + p.Agent}
	}
	ml, ok := a.(adapter.ModelLister)
	if !ok {
		return api.AgentModelListResult{Models: []api.ModelInfo{}}, nil
	}
	models, err := ml.ListModels(ctx)
	if err != nil {
		return nil, &api.RPCError{
			Code:    api.CodeInvalidRequest,
			Message: "cannot list " + a.AgentName() + " models: " + err.Error(),
		}
	}
	if models == nil {
		models = []api.ModelInfo{}
	}
	return api.AgentModelListResult{Models: models}, nil
}

func (d *Node) handleSessionPromptComplete(ctx context.Context, params json.RawMessage) (any, error) {
	p, err := api.Decode[api.PromptCompleteParams](params)
	if err != nil {
		return nil, err
	}
	s, ok := d.reg.Get(p.SessionID)
	if !ok {
		return nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: "unknown session " + p.SessionID}
	}
	var items []api.PromptCompletion
	if pc, ok := d.adapterFor(s.Agent).(adapter.PromptCompleter); ok {
		if items, err = pc.CompletePrompt(ctx, s, p.Trigger); err != nil {
			return nil, &api.RPCError{
				Code:    api.CodeInvalidRequest,
				Message: "cannot complete prompt: " + err.Error(),
			}
		}
	}
	if items == nil {
		items = []api.PromptCompletion{}
	}
	return api.PromptCompleteResult{Items: items}, nil
}

// handleAgentsList reports agents with spawnable flags. Probed live per call so an
// agent installed after startup is offered.
func (d *Node) handleAgentsList(_ context.Context, params json.RawMessage) (any, error) {
	if _, err := api.Decode[api.AgentsListParams](params); err != nil {
		return nil, err
	}
	agents := make([]api.AgentInfo, 0, len(d.adapterList))
	for _, a := range d.adapterList {
		name, _ := a.SpawnCommand(adapter.SpawnOptions{})
		// A Spawner (headless) agent creates sessions over its service API, so it
		// spawns without tmux; every other agent's spawn opens a tmux pane.
		_, isSpawner := a.(adapter.Spawner)
		spawnable := false
		if (d.caps.SpawnSession || isSpawner) && name != "" {
			if _, err := exec.LookPath(name); err == nil {
				spawnable = true
			}
		}
		agents = append(agents, api.AgentInfo{
			ID:        a.Agent(),
			Name:      a.AgentName(),
			Color:     a.AgentColor(),
			Spawnable: spawnable,
		})
	}
	return api.AgentsListResult{Agents: agents}, nil
}

func (d *Node) handleSessionSpawn(ctx context.Context, params json.RawMessage) (any, error) {
	p, err := api.Decode[api.SpawnParams](params)
	if err != nil {
		return nil, err
	}
	// adapterFor falls back to the default agent: a named agent this node does
	// not run must not start another one.
	if _, known := d.adapters[p.Agent]; p.Agent != "" && p.Command == "" && !known {
		return nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: "unknown agent: " + p.Agent}
	}
	res, key, err := d.spawnAgent(ctx, d.adapterFor(p.Agent), p)
	if err != nil {
		return nil, err
	}
	res.AgentID = actorID(api.Actor{Node: d.id, Key: key})
	return res, nil
}

// presetsID reports whether a's sessions start under an agent session id argus
// chooses.
func presetsID(a adapter.Adapter) bool {
	ps, ok := a.(adapter.SessionIDPresetter)
	return ok && ps.PresetsSessionID()
}

// spawnAgent spawns p with a's agent and returns the key its session lists
// under: the session id of a headless agent, the agent session key argus
// chose for one that presets it, else "" when that is not known at spawn.
func (d *Node) spawnAgent(ctx context.Context, a adapter.Adapter, p api.SpawnParams) (api.SpawnResult, string, error) {
	_, headless := a.(adapter.Spawner)
	var presetID string
	if !headless && p.Command == "" && presetsID(a) {
		presetID = uuid.NewString()
	}
	res, err := d.spawnFn(ctx, p, presetID)
	switch {
	case err != nil:
		return res, "", err
	case headless:
		return res, res.SessionID, nil
	case presetID == "":
		return res, "", nil
	}
	if res.PaneID != "" {
		d.reg.PresetAgentSession(a.Agent(), d.spawnServer, res.PaneID, presetID)
	}
	return res, registry.AgentSessionKey(a.Agent(), presetID), nil
}

// spawn starts a session; presetID is the agent session id for an adapter.SessionIDPresetter.
func (d *Node) spawn(ctx context.Context, p api.SpawnParams, presetID string) (api.SpawnResult, error) {
	home, _ := os.UserHomeDir()
	p.Cwd = expandHome(p.Cwd, home)
	// The name also names the session in the agent, as a rename does.
	name, err := sessionName(p.Name)
	if err != nil {
		return api.SpawnResult{}, err
	}
	p.Name = name
	// Checked for every agent; tmux would silently fall back to $HOME.
	if err := d.cwdError("cannot spawn", p.Cwd); err != nil {
		return api.SpawnResult{}, err
	}
	a := d.adapterFor(p.Agent)
	// Never drop a model choice silently: reject what cannot apply it.
	if p.Model != "" {
		if p.Command != "" {
			return api.SpawnResult{}, &api.RPCError{Code: api.CodeInvalidRequest, Message: "cannot choose a model with an explicit command"}
		}
		if _, ok := a.(adapter.ModelLister); !ok {
			return api.SpawnResult{}, &api.RPCError{Code: api.CodeInvalidRequest, Message: a.AgentName() + " has no model choice"}
		}
	}
	// A Spawner agent (headless, e.g. opencode) has no pane process: create the
	// session over its service API and register it under the canonical agent-keyed
	// id. This path needs no tmux, so it runs ahead of the pane-spawn tmux guard.
	if sp, ok := a.(adapter.Spawner); ok {
		id, err := sp.SpawnSession(ctx, p.Cwd, adapter.SpawnOptions{Prompt: p.Prompt, Model: p.Model, Name: p.Name})
		if err != nil {
			return api.SpawnResult{}, &api.RPCError{
				Code:    api.CodeInvalidRequest,
				Message: "cannot spawn " + a.AgentName() + " session: " + err.Error(),
			}
		}
		sid := registry.AgentSessionKey(p.Agent, id)
		if p.Name != "" {
			d.reg.RenameSession(sid, p.Name) // ahead of the agent's own event
		}
		return api.SpawnResult{SessionID: sid}, nil
	}
	if !d.caps.SpawnSession {
		return api.SpawnResult{}, &api.RPCError{
			Code:    api.CodeInvalidRequest,
			Message: "spawn unavailable: " + d.spawnKind() + " not found on node " + d.label,
		}
	}
	command, args := d.resolveSpawnCommand(p, presetID)
	// Fail loudly rather than opening a tmux pane that dies "command not found".
	if _, err := exec.LookPath(command); err != nil {
		return api.SpawnResult{}, &api.RPCError{
			Code:    api.CodeInvalidRequest,
			Message: fmt.Sprintf("cannot spawn: %q is not installed on node %s", command, d.label),
		}
	}
	paneID, err := d.launchPane(ctx, p.Name, command, args, p.Cwd)
	if err != nil {
		return api.SpawnResult{}, err
	}
	// Discovery registers the session, but only once the agent process is visible in
	// ps — which can lag the pane's creation. Retry with backoff so the session shows
	// up without a manual refresh, stopping early once it's registered.
	sid := string(d.spawnServer) + ":" + paneID
	d.bg.Go(func(ctx context.Context) { d.rescanUntilRegistered(ctx, sid) })
	return api.SpawnResult{SessionID: sid, PaneID: paneID}, nil
}

// dirMissing marks a history project whose cwd is gone; other stat errors (e.g.
// permissions) do not hide it.
func dirMissing(cwd string) bool {
	if cwd == "" {
		return false
	}
	fi, err := os.Stat(cwd)
	if err != nil {
		return errors.Is(err, fs.ErrNotExist)
	}
	return !fi.IsDir()
}

// cwdError rejects a cwd tmux would silently swap for $HOME: one that is
// relative, missing, not a directory, or not enterable. An empty cwd is left to
// the caller.
func (d *Node) cwdError(action, cwd string) error {
	if cwd == "" {
		return nil
	}
	var reason string
	switch fi, err := os.Stat(cwd); {
	case !filepath.IsAbs(cwd):
		reason = "is not an absolute path"
	case errors.Is(err, fs.ErrNotExist), err == nil && !fi.IsDir():
		reason = "does not exist"
	case err != nil, unix.Access(cwd, unix.X_OK) != nil:
		reason = "is not accessible"
	default:
		return nil
	}
	return &api.RPCError{
		Code:    api.CodeInvalidRequest,
		Message: fmt.Sprintf("%s: directory %s %s on node %s", action, cwd, reason, d.label),
	}
}

// rescanUntilRegistered rescans discovery until the given session id appears in
// the registry or the attempts are exhausted.
func (d *Node) rescanUntilRegistered(ctx context.Context, id string) {
	d.rescanUntil(ctx, func() bool {
		_, ok := d.reg.Get(id)
		return ok
	})
}

// rescanUntil rescans discovery with backoff until done reports true, the
// attempts are exhausted or ctx ends, and returns done's last answer. Covers the
// window between a spawned pane existing and the agent process becoming visible
// to discovery's ps probe.
func (d *Node) rescanUntil(ctx context.Context, done func() bool) bool {
	// Leading 0 scans immediately to catch the fast case, then backs off while
	// waiting for the process to appear in ps.
	backoffs := []time.Duration{0, 250 * time.Millisecond, 500 * time.Millisecond, 750 * time.Millisecond, 1500 * time.Millisecond, 2 * time.Second}
	for _, wait := range backoffs {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(wait):
		}
		d.scan(ctx)
		if done() {
			return true
		}
	}
	return false
}

// spawnEnv returns extra environment assignments for a spawned command. An
// OpenCode viewer pane (opencode --session <id>) runs with tabs disabled so one
// pane maps to exactly one session, which is how argus tracks and adopts it.
func spawnEnv(command string) []string {
	if filepath.Base(command) == "opencode" {
		return []string{`OPENCODE_CLI_CONFIG_CONTENT={"tabs":{"enabled":false}}`}
	}
	return nil
}

// launchPane opens a new pane running command in cwd, on the private server of
// mux.spawn. A blank sessionName gets a node-generated default; the terminals'
// session name gets a suffix. Discovery registers the pane shortly; a scan is
// triggered for immediacy.
func (d *Node) launchPane(ctx context.Context, sessionName, command string, args []string, cwd string) (string, error) {
	c, ok := d.clients[d.spawnServer]
	if !ok {
		return "", &api.RPCError{Code: api.CodeInvalidRequest, Message: fmt.Sprintf("cannot spawn: no %s server on node %s", d.spawnServer, d.label)}
	}
	if sessionName == "" {
		sessionName = spawn.SessionName(ctx, c, cwd)
	} else {
		sessionName = spawn.AvoidReserved(ctx, c, sessionName)
	}
	paneID, err := c.NewSession(ctx, mux.NewSessionOpts{Name: sessionName, Cwd: cwd, Command: command, Args: args, Env: spawnEnv(command)})
	if err != nil {
		return "", err
	}
	d.bg.Go(d.scan)
	return paneID, nil
}

// resumeGraceWindow must outlast the discovery + agent-hook latency that
// re-registers a resumed session under its own id, after which the registry check
// takes over from the in-flight guard.
var resumeGraceWindow = 30 * time.Second

// handleSessionResume restarts a past (not currently live) session by its agent
// session id in a tmux pane, and returns an id the caller can enter once the pane
// is live. A session that is already running is reused rather than duplicated.
// This is distinct from opening a terminal view of a live session (terminal.open).
func (d *Node) handleSessionResume(ctx context.Context, params json.RawMessage) (any, error) {
	p, err := api.Decode[api.ResumeParams](params)
	if err != nil {
		return nil, err
	}
	if p.Agent == "" || p.AgentSessionID == "" {
		return nil, &api.RPCError{
			Code:    api.CodeInvalidRequest,
			Message: "resume requires agent and agent_session_id",
		}
	}
	// Resume must reopen in the session's original directory; an unknown cwd (e.g.
	// some antigravity sessions) would launch the agent somewhere arbitrary.
	if p.Cwd == "" {
		return nil, &api.RPCError{
			Code:    api.CodeInvalidRequest,
			Message: "cannot resume: session working directory is unknown",
		}
	}
	if err := d.cwdError("cannot resume", p.Cwd); err != nil {
		return nil, err
	}
	if !d.caps.SpawnSession {
		return nil, &api.RPCError{
			Code:    api.CodeInvalidRequest,
			Message: "resume unavailable: " + d.spawnKind() + " not found on node " + d.label,
		}
	}

	// Reconcile discovery so a pane killed out-of-band is detached before we reuse
	// or relaunch; a still-live pane stays adopted and is reused below.
	d.scan(ctx)

	// A live controllable session with this agent session id is reused as-is; a
	// paneless record (an OpenCode presence card) is adopted onto by the launch.
	adoptID := ""
	for _, s := range d.reg.Snapshot() {
		if s.Agent != p.Agent || s.AgentSessionID != p.AgentSessionID {
			continue
		}
		if s.Controllable() {
			return api.ResumeResult{SessionID: s.ID}, nil
		}
		if _, _, ok := d.adapterFor(p.Agent).ResumeCommand(p.AgentSessionID); !ok {
			return api.ResumeResult{SessionID: s.ID}, nil
		}
		adoptID = s.ID
	}

	sid, err := d.spawnAndAdopt(ctx, p.Agent, p.AgentSessionID, p.Cwd, adoptID)
	if err != nil {
		return nil, err
	}
	return api.ResumeResult{SessionID: sid}, nil
}

// spawnAndAdopt launches the agent's resume command in a tmux pane and waits for
// discovery to adopt it, returning the id of the now-controllable session. A
// non-empty existingID adopts the pane onto a live paneless record (keeping its
// id); an empty existingID is a fresh launch keyed by the pane. An in-flight guard
// stops a concurrent duplicate launch of the same session.
func (d *Node) spawnAndAdopt(ctx context.Context, agent, agentSessionID, cwd, existingID string) (string, error) {
	if cwd == "" {
		return "", &api.RPCError{Code: api.CodeInvalidRequest, Message: "cannot open terminal: session working directory is unknown"}
	}
	if err := d.cwdError("cannot open terminal", cwd); err != nil {
		return "", err
	}
	if !d.caps.SpawnSession {
		return "", &api.RPCError{Code: api.CodeInvalidRequest, Message: "terminal unavailable: " + d.spawnKind() + " not found on node " + d.label}
	}

	key := resumeKey(agent, agentSessionID)
	d.resumeMu.Lock()
	unlocked := false
	unlock := func() {
		if !unlocked {
			d.resumeMu.Unlock()
			unlocked = true
		}
	}
	defer unlock()

	// Don't relaunch while a prior launch of this session is in flight — a duplicate
	// would race discovery. Jump to it once live, else tell the caller to retry (a
	// kill clears this guard immediately; see clearResuming).
	if id, ok := d.resuming[key]; ok {
		if live, ok := d.controllableFor(id, agent, agentSessionID); ok {
			return live, nil
		}
		return "", &api.RPCError{Code: api.CodeInvalidRequest, Message: "session is starting; try again in a moment"}
	}

	name, args, ok := d.adapterFor(agent).ResumeCommand(agentSessionID)
	if !ok {
		return "", &api.RPCError{Code: api.CodeInvalidRequest, Message: "terminal not supported for agent " + agent}
	}
	if _, err := exec.LookPath(name); err != nil {
		return "", &api.RPCError{Code: api.CodeInvalidRequest, Message: fmt.Sprintf("cannot open terminal: %q is not installed on node %s", name, d.label)}
	}
	paneID, err := d.launchPane(ctx, "", name, args, cwd)
	if err != nil {
		return "", err
	}
	// An adopted record keeps its id; a fresh launch is pane-keyed, matching the
	// record discovery will create.
	sid := existingID
	if sid == "" {
		sid = string(d.spawnServer) + ":" + paneID
	}
	d.resuming[key] = sid
	time.AfterFunc(resumeGraceWindow, func() {
		d.resumeMu.Lock()
		delete(d.resuming, key)
		d.resumeMu.Unlock()
	})
	// Release before the wait so an unrelated launch is not blocked behind it.
	unlock()

	live, ok := d.waitControllable(ctx, sid, agent, agentSessionID)
	if !ok {
		return "", &api.RPCError{Code: api.CodeInvalidRequest, Message: "session is starting; try again in a moment"}
	}
	return live, nil
}

// waitControllable rescans discovery until the session has adopted its spawned
// pane (Controllable). It returns the id of the controllable record, or false if
// none adopts in time.
func (d *Node) waitControllable(ctx context.Context, id, agent, agentSessionID string) (string, bool) {
	var live string
	ok := d.rescanUntil(ctx, func() bool {
		var ok bool
		live, ok = d.controllableFor(id, agent, agentSessionID)
		return ok
	})
	return live, ok
}

// controllableFor finds the controllable record for a launch: id itself, or the
// agent's own record found by its session id (a pi beacon, whose record id
// stays the first session's across a session switch).
func (d *Node) controllableFor(id, agent, agentSessionID string) (string, bool) {
	if s, ok := d.reg.Get(id); ok && s.Controllable() {
		return id, true
	}
	if agentSessionID == "" {
		return "", false
	}
	if s, ok := d.reg.FindByAgentSession(agent, agentSessionID); ok && s.Controllable() {
		return s.ID, true
	}
	return "", false
}

// handleSessionKill removes a session from the list: it kills the tmux pane when
// the session has one, otherwise it dismisses a paneless presence card (OpenCode).
func (d *Node) handleSessionKill(ctx context.Context, params json.RawMessage) (any, error) {
	p, err := api.Decode[api.SessionRef](params)
	if err != nil {
		return nil, err
	}
	s, ok := d.reg.Get(p.SessionID)
	if !ok {
		return nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: "unknown session " + p.SessionID}
	}
	killed, notKilled, err := d.killTree(ctx, s, "owner")
	if err != nil {
		return nil, err
	}
	if len(notKilled) > 0 {
		d.log.Warn("orch: owner kill left children on other nodes", "session", s.ID, "not_killed", notKilled)
	}
	return api.SessionKillResult{Killed: killed, NotKilled: notKilled}, nil
}

func (d *Node) handleSessionDescendantCount(ctx context.Context, params json.RawMessage) (any, error) {
	p, err := api.Decode[api.SessionRef](params)
	if err != nil {
		return nil, err
	}
	s, ok := d.reg.Get(p.SessionID)
	if !ok {
		return nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: "unknown session " + p.SessionID}
	}
	below, remote, err := d.descendants(ctx, s)
	if err != nil {
		return nil, err
	}
	// A remote child counts alone: its own subtree is on its node.
	return api.DescendantCountResult{Count: len(below) + len(remote)}, nil
}

func (d *Node) killSession(ctx context.Context, s session.Session) error {
	// A headless agent's pane is a disposable viewer, not the session's process:
	// killing it alone leaves the session in the list. Remove the session, tearing
	// down a viewer pane argus launched; a pane on another server is the user's.
	if d.adapterFor(s.Agent).IsHeadless() {
		if killsViewerPane(s) {
			if c, err := d.clientFor(s); err == nil {
				_ = c.KillPane(ctx, s.Tmux.PaneID)
			}
		}
		d.clearResuming(s)
		_, err := d.dismissSession(ctx, s)
		return err
	}
	if !s.Controllable() {
		_, err := d.dismissSession(ctx, s)
		return err
	}
	c, err := d.clientFor(s)
	if err != nil {
		return err
	}
	if err := c.KillPane(ctx, s.Tmux.PaneID); err != nil {
		return err
	}
	d.clearResuming(s)
	d.bg.Go(d.scan)
	return nil
}

// killsViewerPane reports whether killing a headless session also closes its
// pane: argus launches viewer panes only on its own private servers.
func killsViewerPane(s session.Session) bool {
	return s.Controllable() && s.Tmux.Server.IsPrivate()
}

// handleSessionRename renames a session through its agent; it needs no tmux
// pane. An applied name is recorded at once, ahead of the agent's own event.
func (d *Node) handleSessionRename(ctx context.Context, params json.RawMessage) (any, error) {
	p, err := api.Decode[api.SessionRenameParams](params)
	if err != nil {
		return nil, err
	}
	if p.SessionID == "" {
		return nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: "session_id and name are required"}
	}
	s, ok := d.reg.Get(p.SessionID)
	if !ok {
		return nil, &api.RPCError{Code: api.CodeInvalidRequest, Message: "unknown session " + p.SessionID}
	}
	return d.renameSession(ctx, s, p.Name)
}

// sessionName trims a session name and rejects control characters. An empty
// name passes: the caller decides whether a name is required.
func sessionName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if strings.ContainsFunc(name, unicode.IsControl) {
		return "", &api.RPCError{Code: api.CodeInvalidRequest, Message: "name must not contain control characters"}
	}
	return name, nil
}

// renameSession names s through its agent; the registry follows once the agent
// has applied it.
func (d *Node) renameSession(ctx context.Context, s session.Session, name string) (api.SessionRenameResult, error) {
	name, err := sessionName(name)
	if err != nil {
		return api.SessionRenameResult{}, err
	}
	if name == "" {
		return api.SessionRenameResult{}, &api.RPCError{Code: api.CodeInvalidRequest, Message: "session_id and name are required"}
	}
	r, ok := d.adapterFor(s.Agent).(adapter.Renamer)
	if !ok {
		return api.SessionRenameResult{}, &api.RPCError{Code: api.CodeInvalidRequest, Message: "rename unsupported for " + s.Agent + " sessions"}
	}
	applied, err := r.RenameSession(ctx, s, name)
	if err != nil {
		return api.SessionRenameResult{}, &api.RPCError{Code: api.CodeInvalidRequest, Message: err.Error()}
	}
	if applied {
		d.reg.RenameSession(s.ID, name)
	}
	return api.SessionRenameResult{Name: name, Applied: applied}, nil
}

// dismissSession removes a session via the adapter's Dismisser. Kill is
// unconditional, matching pane kill for other agents.
func (d *Node) dismissSession(ctx context.Context, s session.Session) (any, error) {
	r, ok := d.adapterFor(s.Agent).(adapter.Dismisser)
	if !ok {
		return nil, fmt.Errorf("cannot remove %s session: no terminal pane and dismiss is unsupported", s.Agent)
	}
	if err := r.Dismiss(ctx, s); err != nil {
		return nil, err
	}
	return nil, nil
}

func resumeKey(agent, agentSessionID string) string {
	return agent + "\x00" + agentSessionID
}

// clearResuming drops s's in-flight guard so a session killed inside the grace
// window can be resumed again immediately. The guard holds the launched pane's
// id, which an agent keyed by session id (pi) does not keep, so match its key too.
func (d *Node) clearResuming(s session.Session) {
	key := resumeKey(s.Agent, s.AgentSessionID)
	d.resumeMu.Lock()
	defer d.resumeMu.Unlock()
	for k, v := range d.resuming {
		if v == s.ID || (s.AgentSessionID != "" && k == key) {
			delete(d.resuming, k)
		}
	}
}

// spawnKind names the software of the spawn server, for messages.
func (d *Node) spawnKind() string {
	if d.spawnServer.IsRex() {
		return "rex"
	}
	return "tmux"
}
