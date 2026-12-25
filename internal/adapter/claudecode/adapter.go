package claudecode

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/MunifTanjim/argus/internal/adapter"
	"github.com/MunifTanjim/argus/internal/adapter/claudecode/parser"
	"github.com/MunifTanjim/argus/internal/adapter/hookdecision"
	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/modbridge"
	"github.com/MunifTanjim/argus/internal/procwalk"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/tmux"
	"github.com/MunifTanjim/argus/internal/transcript"
)

type ccAdapter struct {
	bridge   *modbridge.Bridge
	toolUses *toolUseMap
	// promptUses links PermissionRequest to the PreToolUse prompt of the same call.
	promptUses *toolUseMap
	// switches holds the sessions argus just sent "/model <name>" to.
	switches *switchExpect
}

func New() adapter.Adapter {
	return &ccAdapter{toolUses: &toolUseMap{}, promptUses: &toolUseMap{}, switches: &switchExpect{}}
}

var _ adapter.Adapter = (*ccAdapter)(nil)
var _ adapter.TaskSource = (*ccAdapter)(nil)
var _ adapter.WorkflowSource = (*ccAdapter)(nil)
var _ adapter.Prompter = (*ccAdapter)(nil)
var _ adapter.ModBridged = (*ccAdapter)(nil)
var _ adapter.DecisionIDer = (*ccAdapter)(nil)
var _ adapter.Dismisser = (*ccAdapter)(nil)
var _ adapter.ModelLister = (*ccAdapter)(nil)
var _ adapter.AsideAsker = (*ccAdapter)(nil)
var _ adapter.PromptQueuer = (*ccAdapter)(nil)
var _ adapter.PaneFiller = (*ccAdapter)(nil)
var _ adapter.MCPIdentity = (*ccAdapter)(nil)

func (ccAdapter) Agent() string      { return Agent }
func (ccAdapter) AgentName() string  { return "Claude" }
func (ccAdapter) AgentColor() string { return "#fe8019" }
func (ccAdapter) IsHeadless() bool   { return false }

func (ccAdapter) CallerEnv() string         { return "CLAUDE_CODE_SESSION_ID" }
func (ccAdapter) AgentProcessEnv() []string { return []string{claudePIDEnv} }

const claudePIDEnv = "CLAUDE_PID"

func (ccAdapter) IsAgentProcess(p procwalk.Proc, env map[string]string) bool {
	return strconv.Itoa(p.PID) == env[claudePIDEnv]
}

// NewDiscoverer also wires the mod bridge: the node calls it once, so the bridge
// and the input policy live on the node's adapter instance.
func (a *ccAdapter) NewDiscoverer(reg *registry.Registry, clients map[session.TmuxServer]*tmux.Client) adapter.Discoverer {
	a.bridge = modbridge.New(modGrace, modAckTimeout, reg.RefreshInput)
	reg.SetInputPolicy(Agent, a.inputMode)
	return NewDiscoverer(reg, clients)
}

func (ccAdapter) PresetsSessionID() bool { return true }

func (ccAdapter) SpawnCommand(opts adapter.SpawnOptions) (string, []string) {
	var args []string
	if opts.SessionID != "" {
		args = append(args, "--session-id", opts.SessionID)
	}
	if opts.Model != "" {
		args = append(args, "--model", opts.Model)
	}
	if opts.Name != "" {
		args = append(args, "--name", opts.Name)
	}
	if opts.Prompt != "" {
		args = append(args, opts.Prompt)
	}
	return "claude", args
}

// ListModels returns Claude's model aliases; the CLI resolves each to the current
// model, so the list needs no upkeep per release.
func (ccAdapter) ListModels(context.Context) ([]api.ModelInfo, error) {
	return []api.ModelInfo{
		{ID: "opus", Name: "Opus"}, {ID: "opus[1m]", Name: "Opus (1M)"},
		{ID: "sonnet", Name: "Sonnet"}, {ID: "sonnet[1m]", Name: "Sonnet (1M)"},
		{ID: "haiku", Name: "Haiku"}, {ID: "haiku[1m]", Name: "Haiku (1M)"},
		{ID: "fable", Name: "Fable"}, {ID: "fable[1m]", Name: "Fable (1M)"},
	}, nil
}

func (ccAdapter) ResumeCommand(agentSessionID string) (string, []string, bool) {
	return "claude", []string{"--resume", agentSessionID}, true
}

func (a ccAdapter) ProcessHook(reg *registry.Registry, ev adapter.HookEvent) (session.Session, bool) {
	p := decodeHook(ev)
	event := eventOf(ev, p)
	if event == "PreToolUse" {
		a.toolUses.record(p)
	}
	observePrompt(a.promptUses, event, p, time.Now())
	return processHook(reg, ev, p)
}

func (ccAdapter) EventName(ev adapter.HookEvent) string { return EventName(ev) }

func (ccAdapter) RescanOnHook(ev adapter.HookEvent) bool {
	e := EventName(ev)
	return e == "SessionStart" || e == "SessionEnd"
}

// AsksAside reports a model switch, and the card for Claude's own dialog: both
// come between turns, not inside one.
func (ccAdapter) AsksAside(ev adapter.HookEvent) bool {
	name := EventName(ev)
	return name == modelSwitchEvent || name == terminalDialogEvent
}

// ShouldBlock parks a permission request, and a model switch argus asked for
// while Claude's prompt cache is warm: that is when Claude shows its "Switch
// model?" dialog, which no one at argus can otherwise see.
func (a *ccAdapter) ShouldBlock(ev adapter.HookEvent) bool {
	if ShouldBlock(ev) || EventName(ev) == terminalDialogEvent {
		return true
	}
	if EventName(ev) != modelSwitchEvent {
		return false
	}
	return a.parksSwitch(decodeHook(ev))
}

func (ccAdapter) PermissionPayload(ev adapter.HookEvent) (string, json.RawMessage) {
	return PermissionPayload(ev)
}

func (ccAdapter) PermissionPrompt(ev adapter.HookEvent) (*session.Interaction, string) {
	return PermissionPrompt(ev)
}

func (ccAdapter) FormatDecision(toolName string, toolInput json.RawMessage, p api.RespondParams) string {
	switch toolName {
	case modelSwitchTool:
		return formatModelSwitch(p)
	case terminalDialogEvent:
		return "" // the dialog is answered in the terminal: no hook waits on this
	}
	return hookdecision.FormatDecision(toolName, toolInput, p)
}

func (ccAdapter) HookOutput(adapter.HookEvent) string { return "" }

func (ccAdapter) CollectSessionFiles(transcriptPath string) ([]adapter.BundledFile, error) {
	return collectSessionFiles(transcriptPath, claudeHome())
}

func (ccAdapter) ReadTasks(sessionIDs []string, transcriptPath string) ([]api.Task, error) {
	return ReadTasks(sessionIDs, transcriptPath)
}

func (ccAdapter) TaskActivityCount(entries []transcript.Entry) (int, bool) {
	return TaskActivityCount(entries)
}

func (ccAdapter) ReadTranscriptView(path string) (transcript.TranscriptView, error) {
	return ReadTranscriptView(path)
}

func (ccAdapter) ReadSubagentView(rootPath, agentID string) (transcript.TranscriptView, bool, error) {
	return ReadSubagentView(rootPath, agentID)
}

func (ccAdapter) FindToolDetail(path, agentID, toolID string) (transcript.ToolDetail, bool, error) {
	return FindToolDetail(path, agentID, toolID)
}

func (ccAdapter) NewStreamingTranscript(path, rootPath string, isSubagent bool) adapter.StreamingTranscript {
	return NewStreamingTranscript(path, rootPath, isSubagent)
}

func (ccAdapter) SubagentFilePath(rootPath, agentID string) (string, bool) {
	return parser.SubagentFilePath(rootPath, agentID)
}

func (ccAdapter) ListHistoryProjects() ([]session.HistoryProject, error) {
	return ListHistoryProjects()
}

func (ccAdapter) ListHistorySessions(projectDir string, limit, offset int) (session.HistorySessionPage, error) {
	return ListHistorySessions(projectDir, limit, offset)
}

func (ccAdapter) ReadHistoryTranscript(path string) (transcript.TranscriptView, error) {
	return ReadHistoryTranscript(path)
}

func (ccAdapter) ReadHistorySubagentView(path, agentID string) (transcript.TranscriptView, bool, error) {
	return ReadHistorySubagentView(path, agentID)
}

func (ccAdapter) FindHistoryToolDetail(path, agentID, toolID string) (transcript.ToolDetail, bool, error) {
	return FindHistoryToolDetail(path, agentID, toolID)
}

func (ccAdapter) PrepareTextInput(ctx context.Context, pc adapter.PaneController, paneID string) error {
	return PrepareTextInput(ctx, pc, paneID)
}

// Install and Reconcile add the allow rule for the mod's MCP tools once the mod
// is in place, or remove it with MCP off unless another node owns the mod; a new
// rule applies to the next Claude session.
func (ccAdapter) Install(opts adapter.InstallOptions) error {
	ctx, cancel := context.WithTimeout(context.Background(), claudeTimeout)
	defer cancel()
	foreign := modOwnedElsewhere(opts.Socket, configuredSocket())
	if err := installMod(ctx, opts); err != nil || foreign && opts.MCPOff {
		return err
	}
	_, err := syncMCPAllowRule(opts)
	return err
}

func (ccAdapter) Reconcile(opts adapter.InstallOptions) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), claudeTimeout)
	defer cancel()
	configured := configuredSocket()
	foreign := modOwnedElsewhere(opts.Socket, configured)
	changed, err := reconcileMod(ctx, opts, configured, foreign)
	if err != nil || foreign && opts.MCPOff {
		return changed, err
	}
	allowed, err := syncMCPAllowRule(opts)
	if allowed {
		changed = append(changed, "permissions.allow "+mcpAllowRule)
	}
	return changed, err
}

// syncMCPAllowRule reports whether it added the rule.
func syncMCPAllowRule(opts adapter.InstallOptions) (added bool, err error) {
	switch {
	case opts.MCPOff:
		_, err = disallowMCPTools()
		return false, err
	case opts.MCPURL != "":
		return allowMCPTools()
	}
	return false, nil
}

func (ccAdapter) Uninstall() error {
	ctx, cancel := context.WithTimeout(context.Background(), claudeTimeout)
	defer cancel()
	return uninstallMod(ctx)
}

func (ccAdapter) SettingsPath() (string, error) { return SettingsPath() }

// DefaultHookEvents is empty: Claude Code is integrated through the mod.
func (ccAdapter) DefaultHookEvents() []string { return nil }
