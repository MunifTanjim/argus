package antigravity

import (
	"context"
	"encoding/json"

	"github.com/MunifTanjim/argus/internal/adapter"
	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/tmux"
	"github.com/MunifTanjim/argus/internal/transcript"
)

type agAdapter struct{}

func New() adapter.Adapter { return agAdapter{} }

var _ adapter.Adapter = agAdapter{}

func (agAdapter) Agent() string      { return Agent }
func (agAdapter) AgentName() string  { return "Antigravity" }
func (agAdapter) AgentColor() string { return "#83a598" } // blue
func (agAdapter) IsHeadless() bool   { return false }

func (agAdapter) NewDiscoverer(reg *registry.Registry, clients map[session.TmuxServer]*tmux.Client) adapter.Discoverer {
	return NewDiscoverer(reg, clients)
}

// SpawnCommand launches agy. --prompt-interactive keeps the session interactive
// after the prompt runs (a bare positional arg is not a prompt).
func (agAdapter) SpawnCommand(opts adapter.SpawnOptions) (string, []string) {
	if opts.Prompt == "" {
		return "agy", nil
	}
	return "agy", []string{"--prompt-interactive", opts.Prompt}
}

func (agAdapter) ResumeCommand(agentSessionID string) (string, []string, bool) {
	return "agy", []string{"--conversation", agentSessionID}, true
}

func (agAdapter) ProcessHook(reg *registry.Registry, ev adapter.HookEvent) (session.Session, bool) {
	return ProcessHook(reg, ev)
}

func (agAdapter) EventName(ev adapter.HookEvent) string { return EventName(ev) }

func (agAdapter) RescanOnHook(ev adapter.HookEvent) bool { return RescanOnHook(ev) }

func (agAdapter) PermissionPrompt(adapter.HookEvent) (*session.Interaction, string) {
	return nil, ""
}

func (agAdapter) PermissionPayload(ev adapter.HookEvent) (string, json.RawMessage) {
	return PermissionPayload(ev)
}

func (agAdapter) ShouldBlock(ev adapter.HookEvent) bool { return ShouldBlock(ev) }

func (agAdapter) FormatDecision(toolName string, toolInput json.RawMessage, p api.RespondParams) string {
	return FormatDecision(toolName, toolInput, p)
}

func (agAdapter) HookOutput(ev adapter.HookEvent) string { return HookOutput(EventName(ev)) }

func (agAdapter) CollectSessionFiles(transcriptPath string) ([]adapter.BundledFile, error) {
	return collectSessionFiles(transcriptPath)
}

func (agAdapter) ReadTranscriptView(path string) (transcript.TranscriptView, error) {
	return ReadTranscriptView(path)
}

func (agAdapter) ReadSubagentView(rootPath, agentID string) (transcript.TranscriptView, bool, error) {
	return ReadSubagentView(rootPath, agentID)
}

func (agAdapter) FindToolDetail(path, agentID, toolID string) (transcript.ToolDetail, bool, error) {
	return FindToolDetail(path, agentID, toolID)
}

func (agAdapter) NewStreamingTranscript(path, rootPath string, isSubagent bool) adapter.StreamingTranscript {
	return NewStreamingTranscript(path, rootPath, isSubagent)
}

func (agAdapter) SubagentFilePath(rootPath, agentID string) (string, bool) {
	return SubagentFilePath(rootPath, agentID)
}

func (agAdapter) ListHistoryProjects() ([]session.HistoryProject, error) {
	return ListHistoryProjects()
}

func (agAdapter) ListHistorySessions(projectDir string, limit, offset int) (session.HistorySessionPage, error) {
	return ListHistorySessions(projectDir, limit, offset)
}

func (agAdapter) ReadHistoryTranscript(path string) (transcript.TranscriptView, error) {
	return ReadHistoryTranscript(path)
}

func (agAdapter) ReadHistorySubagentView(path, agentID string) (transcript.TranscriptView, bool, error) {
	return ReadHistorySubagentView(path, agentID)
}

func (agAdapter) FindHistoryToolDetail(path, agentID, toolID string) (transcript.ToolDetail, bool, error) {
	return FindHistoryToolDetail(path, agentID, toolID)
}

func (agAdapter) PrepareTextInput(ctx context.Context, pc adapter.PaneController, paneID string) error {
	return PrepareTextInput(ctx, pc, paneID)
}

func (agAdapter) Install(opts adapter.InstallOptions) error {
	return Install(opts.ArgusBin, DefaultHookEvents)
}

func (agAdapter) Reconcile(opts adapter.InstallOptions) ([]string, error) {
	return Reconcile(opts.ArgusBin)
}

func (agAdapter) Uninstall() error { return Uninstall() }

func (agAdapter) SettingsPath() (string, error) { return SettingsPath() }

func (agAdapter) DefaultHookEvents() []string { return DefaultHookEvents }

var _ adapter.PromptCompleter = agAdapter{}

// builtinCommands are agy 1.5.25's compiled-in slash commands. Skills (bundled
// or user) are left out; /record and /voice need a microphone on the agy host.
var builtinCommands = []api.PromptCompletion{
	{Name: "add-dir", Description: "Add a directory to the workspace"},
	{Name: "agents", Description: "List available custom agents"},
	{Name: "artifact", Description: "View and review artifacts"},
	{Name: "boost", Description: "Invoke the Boost multi-agent orchestrator for complex tasks"},
	{Name: "browser", Description: "Invoke a browser agent for web tasks"},
	{Name: "btw", Description: "Ask a side question without interrupting the current task"},
	{Name: "changelog", Description: "Show release notes and changes"},
	{Name: "clear", Description: "Clear conversation and start a new one"},
	{Name: "new", Description: "Clear conversation and start a new one"},
	{Name: "codesearch", Description: "Search code in the workspace"},
	{Name: "compact", Description: "Compact the conversation now"},
	{Name: "config", Description: "Open settings panel"},
	{Name: "context", Description: "Visualize current context usage"},
	{Name: "copy", Description: "Copy the last planner response to the clipboard"},
	{Name: "credits", Description: "Show remaining G1 credits and purchase link"},
	{Name: "diff", Description: "View uncommitted changes and per-turn diffs"},
	{Name: "effort", Description: "Set the reasoning effort"},
	{Name: "exit", Description: "Exit the CLI"},
	{Name: "feedback", Description: "Submit qualitative feedback to improve the agent"},
	{Name: "fork", Description: "Create a branch of the current conversation at this point"},
	{Name: "goal", Description: "Run until the specified goal is completely finished"},
	{Name: "grill-me", Description: "Interview me to align on a plan"},
	{Name: "help", Description: "Show available commands and keybindings"},
	{Name: "hooks", Description: "Manage hook configurations for tool events"},
	{Name: "keybindings", Description: "Set custom keybindings"},
	{Name: "learn", Description: "Capture reusable skills or rules from recent work"},
	{Name: "logout", Description: "Log out"},
	{Name: "mcp", Description: "Manage MCP servers"},
	{Name: "model", Description: "Set a model, or run a single prompt on another model"},
	{Name: "open", Description: "Open a file or view opened/edited files"},
	{Name: "permissions", Description: "Manage tool permissions"},
	{Name: "plan", Description: "Plan carefully before executing a task"},
	{Name: "plugin", Description: "Manage, discover, install, and enable plugins"},
	{Name: "projects", Description: "Create and edit projects"},
	{Name: "remote-control", Description: "Turn on remote control for this session"},
	{Name: "rename", Description: "Rename the current conversation"},
	{Name: "resume", Description: "Browse and resume past conversations"},
	{Name: "rewind", Description: "Rewind conversation to a previous message"},
	{Name: "schedule", Description: "Run an instruction on a recurring schedule or as a one-time timer"},
	{Name: "skills", Description: "List available skills"},
	{Name: "statusline", Description: "Toggle the statusline"},
	{Name: "swarm", Description: "Run several agents in parallel on one task"},
	{Name: "tasks", Description: "View background tasks"},
	{Name: "teamwork", Description: "Invoke a team of agents to tackle large projects"},
	{Name: "theme", Description: "Select the CLI color scheme"},
	{Name: "thinking", Description: "Toggle streaming the model's full thinking"},
	{Name: "title", Description: "Toggle custom terminal window title"},
	{Name: "usage", Description: "View model quota usage"},
}

func (agAdapter) CompletePrompt(_ context.Context, _ session.Session, trigger string) ([]api.PromptCompletion, error) {
	if trigger != "/" {
		return nil, nil
	}
	return builtinCommands, nil
}
