package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/MunifTanjim/argus/internal/adapter"
	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/config"
	"github.com/MunifTanjim/argus/internal/procwalk"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/tmux"
	"github.com/MunifTanjim/argus/internal/transcript"
)

type cxAdapter struct {
	disc *discoverer
}

func New() adapter.Adapter { return &cxAdapter{} }

var _ adapter.Adapter = (*cxAdapter)(nil)
var _ adapter.Responder = (*cxAdapter)(nil)
var _ adapter.InteractionOwner = (*cxAdapter)(nil)
var _ adapter.Dismisser = (*cxAdapter)(nil)
var _ adapter.Prompter = (*cxAdapter)(nil)
var _ adapter.Spawner = (*cxAdapter)(nil)
var _ adapter.ModelLister = (*cxAdapter)(nil)
var _ adapter.Renamer = (*cxAdapter)(nil)

func (cxAdapter) Agent() string      { return Agent }
func (cxAdapter) AgentName() string  { return "Codex" }
func (cxAdapter) AgentColor() string { return "#b8bb26" } // green
func (cxAdapter) IsHeadless() bool   { return true }

func (cxAdapter) CallerEnv() string { return "CODEX_THREAD_ID" }
func (cxAdapter) MCPSessionID(meta map[string]json.RawMessage) (string, error) {
	return adapter.MetaSessionID(meta, "sessionId")
}

func (cxAdapter) IsAgentProcess(p procwalk.Proc, env map[string]string) bool {
	return p.Runs("codex")
}

func (a *cxAdapter) NewDiscoverer(reg *registry.Registry, clients map[session.TmuxServer]*tmux.Client) adapter.Discoverer {
	a.disc = newDiscoverer(reg, clients)
	return a.disc
}

// SpawnCommand names the binary only: spawn goes through the daemon
// (SpawnSession). The name backs the installed-agent PATH probe.
func (cxAdapter) SpawnCommand(adapter.SpawnOptions) (string, []string) { return "codex", nil }

// ResumeCommand is the viewer pane: another client on the same daemon thread.
// It is unavailable until the thread can be resumed (see discoverer.resumable).
func (a *cxAdapter) ResumeCommand(agentSessionID string) (string, []string, bool) {
	if agentSessionID != "" && a.disc != nil && !a.disc.resumable(agentSessionID) {
		return "codex", nil, false
	}
	return "codex", []string{"resume", agentSessionID}, true
}

// Codex uses no shell hooks; status and approvals arrive from the daemon.
func (cxAdapter) ProcessHook(*registry.Registry, adapter.HookEvent) (session.Session, bool) {
	return session.Session{}, false
}
func (cxAdapter) EventName(adapter.HookEvent) string                               { return "" }
func (cxAdapter) RescanOnHook(adapter.HookEvent) bool                              { return false }
func (cxAdapter) PermissionPayload(adapter.HookEvent) (string, json.RawMessage)    { return "", nil }
func (cxAdapter) ShouldBlock(adapter.HookEvent) bool                               { return false }
func (cxAdapter) FormatDecision(string, json.RawMessage, api.RespondParams) string { return "" }
func (cxAdapter) HookOutput(adapter.HookEvent) string                              { return "" }

func (cxAdapter) PermissionPrompt(adapter.HookEvent) (*session.Interaction, string) { return nil, "" }

func (cxAdapter) CollectSessionFiles(transcriptPath string) ([]adapter.BundledFile, error) {
	return collectSessionFiles(transcriptPath)
}

func (a *cxAdapter) ReadTranscriptView(path string) (transcript.TranscriptView, error) {
	return readTranscriptView(a.disc, path, false)
}

func (a *cxAdapter) ReadSubagentView(rootPath, agentID string) (transcript.TranscriptView, bool, error) {
	return readSubagentView(a.disc, rootPath, agentID)
}

func (a *cxAdapter) FindToolDetail(path, agentID, toolID string) (transcript.ToolDetail, bool, error) {
	return findToolDetail(a.disc, path, agentID, toolID)
}

func (a *cxAdapter) NewStreamingTranscript(path, rootPath string, _ bool) adapter.StreamingTranscript {
	return newStreamingTranscript(a.disc, path, rootPath)
}

func (a *cxAdapter) SubagentFilePath(rootPath, agentID string) (string, bool) {
	return subagentFilePath(a.disc, rootPath, agentID)
}

func (cxAdapter) ListHistoryProjects() ([]session.HistoryProject, error) {
	return ListHistoryProjects()
}

func (cxAdapter) ListHistorySessions(projectDir string, limit, offset int) (session.HistorySessionPage, error) {
	return ListHistorySessions(projectDir, limit, offset)
}

func (a *cxAdapter) ReadHistoryTranscript(path string) (transcript.TranscriptView, error) {
	return readHistoryTranscript(a.disc, path)
}

func (cxAdapter) ReadHistorySubagentView(path, agentID string) (transcript.TranscriptView, bool, error) {
	return ReadHistorySubagentView(path, agentID)
}

func (a *cxAdapter) FindHistoryToolDetail(path, agentID, toolID string) (transcript.ToolDetail, bool, error) {
	return findHistoryToolDetail(a.disc, path, agentID, toolID)
}

func (cxAdapter) PrepareTextInput(ctx context.Context, pc adapter.PaneController, paneID string) error {
	return PrepareTextInput(ctx, pc, paneID)
}

// live returns the discoverer, or an error before the node starts it.
func (a *cxAdapter) live() (*discoverer, error) {
	if a.disc == nil {
		return nil, fmt.Errorf("codex: no active discoverer")
	}
	return a.disc, nil
}

func (a *cxAdapter) Respond(ctx context.Context, sess session.Session, p api.RespondParams) error {
	d, err := a.live()
	if err != nil {
		return err
	}
	return d.respond(ctx, sess, p)
}

// OwnsInteraction: respond refreshes the card itself to show the next queued request.
func (*cxAdapter) OwnsInteraction() bool { return true }

// SendPrompt takes a prompt only while the session is idle.
func (a *cxAdapter) SendPrompt(ctx context.Context, sess session.Session, text string) error {
	if !sess.ReadyForPrompt() {
		return fmt.Errorf("%s: %w", sess.ID, api.ErrSessionBusy)
	}
	d, err := a.live()
	if err != nil {
		return err
	}
	if adapter.IsCompact(text) {
		return d.compact(ctx, sess.AgentSessionID)
	}
	return d.sendPrompt(ctx, sess.AgentSessionID, d.promptInput(ctx, sess, text))
}

func (a *cxAdapter) SpawnSession(ctx context.Context, cwd string, opts adapter.SpawnOptions) (string, error) {
	d, err := a.live()
	if err != nil {
		return "", err
	}
	return d.spawnSession(ctx, cwd, opts)
}

func (a *cxAdapter) ListModels(ctx context.Context) ([]api.ModelInfo, error) {
	d, err := a.live()
	if err != nil {
		return nil, err
	}
	return d.listModels(ctx)
}

func (a *cxAdapter) Dismiss(ctx context.Context, sess session.Session) error {
	d, err := a.live()
	if err != nil {
		return err
	}
	d.dismiss(ctx, sess.AgentSessionID)
	return nil
}

// RenameSession renames the thread through the daemon.
func (a *cxAdapter) RenameSession(ctx context.Context, sess session.Session, name string) (bool, error) {
	d, err := a.live()
	if err != nil {
		return false, err
	}
	if sess.AgentSessionID == "" {
		return false, fmt.Errorf("codex: session has no agent session id")
	}
	if err := d.renameSession(ctx, sess.AgentSessionID, name); err != nil {
		return false, err
	}
	return true, nil
}

// Codex gets the argus MCP server in config.toml. Node start also strips hooks
// older argus versions installed; `argus hooks uninstall` removes both. Only the
// node's own adapter has a discoverer to reload the daemon's MCP servers; a
// change made elsewhere (`argus hooks install`) leaves a marker, so the next node
// start reloads them.
func (a *cxAdapter) Install(opts adapter.InstallOptions) error {
	changed, err := applyMCPServer(opts)
	if changed {
		a.reloadMCPServers()
	}
	return err
}

func (a *cxAdapter) Reconcile(opts adapter.InstallOptions) ([]string, error) {
	if _, err := removeLegacyHooks(); err != nil {
		return nil, err
	}
	changed, err := applyMCPServer(opts)
	if changed || a.disc != nil && mcpReloadMarked() {
		a.reloadMCPServers()
	}
	if err != nil || !changed || opts.MCPOff {
		return nil, err
	}
	return []string{"mcp_servers.argus"}, nil
}

func (a *cxAdapter) Uninstall() error {
	if _, err := removeLegacyHooks(); err != nil {
		return err
	}
	changed, err := removeMCPServer()
	if changed {
		a.reloadMCPServers()
	}
	return err
}

func applyMCPServer(opts adapter.InstallOptions) (changed bool, err error) {
	return adapter.SyncMCP(Agent, opts, mcpServerURL, removeMCPServer, writeMCPServer)
}

func (a *cxAdapter) reloadMCPServers() {
	if a.disc == nil {
		markMCPReload()
		return
	}
	a.disc.reloadMCPServers()
}

// mcpReloadMarker, in the state dir, records an MCP config change no discoverer
// could reload; the next reload the node sends clears it.
const mcpReloadMarker = "codex-mcp-reload"

func markMCPReload() {
	if err := os.MkdirAll(config.StateDir, 0o700); err != nil {
		return
	}
	_ = os.WriteFile(config.GetStatePath(mcpReloadMarker), nil, 0o600)
}

func mcpReloadMarked() bool {
	_, err := os.Stat(config.GetStatePath(mcpReloadMarker))
	return err == nil
}

func clearMCPReloadMark() {
	_ = os.Remove(config.GetStatePath(mcpReloadMarker))
}

func (cxAdapter) SettingsPath() (string, error) { return "", nil }
func (cxAdapter) DefaultHookEvents() []string   { return nil }
