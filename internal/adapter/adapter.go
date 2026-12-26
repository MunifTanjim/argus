// Package adapter defines the interface between argus's core and AI-coding-tool
// integrations such as Claude Code, Codex, or Antigravity.
package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/modbridge"
	"github.com/MunifTanjim/argus/internal/mux"
	"github.com/MunifTanjim/argus/internal/procwalk"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/transcript"
)

// InstallOptions configures an agent's argus integration. Empty fields keep what
// is already installed.
type InstallOptions struct {
	ArgusBin string // binary the hooks invoke (hook-based agents)
	Socket   string // argusd mod socket (Claude Code, Pi)
	MCPURL   string // node MCP base URL; see MCPEndpoint
	MCPToken string // bearer token for MCPURL
	MCPOff   bool   // MCP is configured off: remove argus's MCP entries
}

// MCPEndpoint is the agent's own endpoint under MCPURL.
func (o InstallOptions) MCPEndpoint(agent string) string { return o.MCPURL + "/" + agent }

// ErrAgentNotInstalled reports that an agent's CLI is not available, so there is
// nothing to install into.
var ErrAgentNotInstalled = errors.New("agent not installed")

// BundleRoot is the archive subtree every bundled file is rooted under.
const BundleRoot = "root"

// BundledFile pairs a source file on disk with its path inside an export bundle.
type BundledFile struct {
	AbsPath   string // source path on disk
	RelPath   string // path within the bundle (slash-separated, rooted at BundleRoot)
	Transient bool   // the export handler should remove this file after bundling
}

// RootedFile pairs p with its path inside an export bundle, rooted under
// BundleRoot relative to home. ok is false when p escapes home.
func RootedFile(home, p string) (BundledFile, bool) {
	rel, err := filepath.Rel(home, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return BundledFile{}, false
	}
	return BundledFile{
		AbsPath: p,
		RelPath: filepath.ToSlash(filepath.Join(BundleRoot, rel)),
	}, true
}

// WithinDir reports whether p lies inside dir (cleaned paths only, no symlink
// resolution), confining an export entry to its session subtree.
func WithinDir(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

// HookMethod is the JSON-RPC method every argus hook invocation calls.
const HookMethod = "hook.event"

// MaxHookPayload caps the hook payload argus reads, from `argus hook` stdin or a
// mod request body.
const MaxHookPayload = 8 << 20

// HookEvent is the payload argus hook <event> sends to the node.
type HookEvent struct {
	Agent      string          `json:"agent"`       // originating coding agent, e.g. "claude"
	Event      string          `json:"event"`       // hook_event_name, e.g. "Stop"
	TmuxPane   string          `json:"tmux_pane"`   // $TMUX_PANE (e.g. "%3")
	TmuxSocket string          `json:"tmux_socket"` // basename of the $TMUX socket
	Payload    json.RawMessage `json:"payload"`     // raw hook stdin JSON
	// AutoMode reports whether the session enables plan auto mode.
	AutoMode bool `json:"auto_mode"`
	// Env carries whitelisted environment variables captured by argus hook.
	// nil for agents that don't use it.
	Env map[string]string `json:"env,omitempty"`
}

// PaneController is the part of a mux that input preparation uses.
type PaneController interface {
	PaneInMode(ctx context.Context, paneID string) (bool, error)
	CancelMode(ctx context.Context, paneID string) error
	SendKeys(ctx context.Context, paneID string, keys ...string) error
}

// Discoverer scans for live sessions and reconciles them into the registry.
type Discoverer interface {
	ScanOnce(ctx context.Context) error
}

// Closer is a Discoverer with background work, such as an event pump, that
// must stop when its node does. Close stops that work and waits for it to end;
// the Discoverer does no background work after it.
type Closer interface {
	Close()
}

// Settler is a Discoverer that registers sessions in the background. Settled is
// closed once its first sync has finished or failed.
type Settler interface {
	Settled() <-chan struct{}
}

// StreamingTranscript incrementally folds a transcript file. Not safe for concurrent use.
type StreamingTranscript interface {
	Refresh() ([]transcript.Entry, error)
}

// QueueSource is a StreamingTranscript that also follows the agent's prompt
// queue, as of its last Refresh.
type QueueSource interface {
	Queue() []transcript.QueuedPrompt
	ClearQueue()
}

// TaskSource is an optional adapter capability for agents that persist a
// structured task list (Claude Code's TaskCreate/TaskUpdate tools), so
// change-detection and reads live server-side rather than in each client.
type TaskSource interface {
	// ReadTasks returns the session's current task list, ordered by id. A
	// missing task store is empty, not an error.
	ReadTasks(sessionIDs []string, transcriptPath string) ([]api.Task, error)
	// TaskActivityCount counts signals in the folded entries that the task list
	// may have changed. The poller re-reads the transcript each tick anyway, so
	// this adds no I/O; the count only grows, so a rise means new activity to
	// push. hasTaskTool reports whether any task-tool call is present, letting
	// the caller gate teammate-only activity without a disk hit.
	TaskActivityCount(entries []transcript.Entry) (count int, hasTaskTool bool)
}

// WorkflowSource is an optional adapter capability for agents with a Workflow
// tool: scripted multi-agent runs whose state lives beside the transcript.
type WorkflowSource interface {
	// NewWorkflowTracker follows a transcript's Workflow launches
	// incrementally: the session transcript at rootPath or, with agentID, that
	// subagent's file. finished: history read, so unended runs read "stopped".
	NewWorkflowTracker(rootPath, agentID string, finished bool) WorkflowTracker
	// ReadWorkflow returns the run's view. ref carries the launch's resolved
	// status; rootPath is the session transcript. A run with no readable state
	// (remote, still pending, or nothing on disk) reads as ref with no phases.
	ReadWorkflow(rootPath string, ref transcript.WorkflowRef) (transcript.WorkflowView, error)
}

// FindWorkflow scans one transcript (session or, with agentID, a subagent
// file) for a run id. finished: history read.
func FindWorkflow(ws WorkflowSource, rootPath, agentID, runID string, finished bool) (transcript.WorkflowRef, bool, error) {
	refs, err := ws.NewWorkflowTracker(rootPath, agentID, finished).Refresh()
	if err != nil {
		return transcript.WorkflowRef{}, false, err
	}
	ref, ok := transcript.FindWorkflowRef(refs, runID)
	return ref, ok, nil
}

// ErrUnknownWorkflow reports a run id that no transcript launch names.
var ErrUnknownWorkflow = errors.New("unknown workflow")

// ReadHistoryWorkflow finds runID in a finished session's transcript (or,
// with agentID, a subagent file) and reads its view. With no such run it
// returns an error that wraps ErrUnknownWorkflow.
func ReadHistoryWorkflow(ws WorkflowSource, rootPath, agentID, runID string) (transcript.WorkflowView, error) {
	ref, found, err := FindWorkflow(ws, rootPath, agentID, runID, true)
	if err != nil {
		return transcript.WorkflowView{}, err
	}
	if !found {
		return transcript.WorkflowView{}, fmt.Errorf("%w: %s", ErrUnknownWorkflow, runID)
	}
	return ws.ReadWorkflow(rootPath, ref)
}

// WorkflowTracker incrementally follows a transcript's Workflow launches. Not
// safe for concurrent use.
type WorkflowTracker interface {
	// Refresh returns every launch in order with fold-resolved status (live:
	// unended → "running").
	Refresh() ([]transcript.WorkflowRef, error)
}

// Responder answers a pending interaction by an outbound action, for adapters
// that do not park a blocking hook call (for example an HTTP-service agent).
// The node type-asserts this on the session's adapter when no parked decision
// exists for the respond.
type Responder interface {
	Respond(ctx context.Context, sess session.Session, p api.RespondParams) error
}

// DecisionIDer gives the request id to park a blocking hook under, when an
// earlier hook already showed the same prompt with that id. It returns "" when
// it knows none, and the node then makes a new id.
type DecisionIDer interface {
	DecisionID(ev HookEvent) string
}

// InteractionOwner is implemented by a Responder that updates the session's
// interaction itself after Respond; the node then skips ClearInteraction.
type InteractionOwner interface {
	OwnsInteraction() bool
}

// Dismisser removes a session from the live list on the user's request, for
// sessions with no pane to kill (opencode, paneless Claude).
type Dismisser interface {
	Dismiss(ctx context.Context, sess session.Session) error
}

// Renamer renames a session through the agent's own rename feature, so the
// name shows in the agent's UI too. applied is false when the agent takes the
// name later and reports it itself; the node records only an applied name.
type Renamer interface {
	RenameSession(ctx context.Context, sess session.Session, name string) (applied bool, err error)
}

// Prompter delivers a user prompt to a session over the agent's own API. An agent
// that takes no prompt while a turn runs refuses it with api.ErrSessionBusy.
type Prompter interface {
	SendPrompt(ctx context.Context, sess session.Session, text string) error
}

// PromptQueuer is an adapter whose busy sessions take prompts, queued until the
// agent reads them.
type PromptQueuer interface {
	QueuesPrompts(s session.Session) bool
}

// PaneFiller puts a prompt in a session's own input box, for the node to submit
// with Enter in its pane: while the session is busy, or holds argus's prompts.
// filled is false when the agent took the prompt another way and needs no Enter.
type PaneFiller interface {
	FillPrompt(ctx context.Context, sess session.Session, text string) (filled bool, err error)
}

// ImagePane is a pane controller that can also paste text with its LFs kept.
// Unlike PasteText, which turns LFs into CRs and always brackets the text,
// PasteBuffer brackets the text only when the app enabled bracketed paste.
type ImagePane interface {
	PaneController
	PasteBuffer(ctx context.Context, paneID, text string) error
}

// ImagePrompter delivers a prompt with images, given as node file paths, to a
// session. text marks each image as "[Image #k]", k counting from 1 into paths.
// warning is a non-fatal note about a prompt that was sent.
type ImagePrompter interface {
	CanAttachImage(s session.Session) bool
	SendImagePrompt(ctx context.Context, pane ImagePane, sess session.Session, text string, paths []string) (warning string, err error)
}

// ShellInput runs input the agent's prompt API would send to the model as text:
// "!" bash mode, and commands only the agent's editor runs. submit is true when
// the input waits in the session's input box for the node to submit with Enter
// in its pane.
type ShellInput interface {
	IsShellInput(text string) bool
	SendShellInput(ctx context.Context, sess session.Session, text string) (submit bool, err error)
}

// ModBridged is an adapter whose sessions keep a mod connection to argusd (Claude
// Code); the node serves the mod socket from its bridge.
type ModBridged interface {
	ModBridge() *modbridge.Bridge
}

// Beaconed is an adapter whose sessions hold one open connection to argusd on
// the mod socket (Pi); the node hands it each connection upgraded there.
type Beaconed interface {
	ServeBeacon(conn net.Conn)
}

// Spawner creates a new session over the agent's own service API, for headless
// agents whose sessions are not launched as a tmux pane process (opencode). It
// returns the agent's own session id, which the registry keys the record by.
type Spawner interface {
	SpawnSession(ctx context.Context, cwd string, opts SpawnOptions) (agentSessionID string, err error)
}

// SpawnOptions are the per-spawn choices an adapter turns into a launch. An empty
// field means the agent's own default: the adapter adds nothing for it.
type SpawnOptions struct {
	Prompt    string
	Model     string // a ModelLister id
	SessionID string // agent session id to start under; used only by a SessionIDPresetter
	Name      string // the session's name in the agent; "" = the agent's default
}

// SessionIDPresetter is an adapter whose SpawnCommand starts the session under
// SpawnOptions.SessionID, so the agent session id is known before it registers.
type SessionIDPresetter interface {
	PresetsSessionID() bool
}

// AsideAsker is an adapter whose agent asks some questions outside any turn,
// such as before a model switch. Answering one resumes nothing, so it leaves the
// session's own state as it was.
type AsideAsker interface {
	AsksAside(ev HookEvent) bool
}

// ModelLister is an adapter that offers a model choice at spawn. The ids it
// returns are what SpawnOptions.Model carries back.
type ModelLister interface {
	ListModels(ctx context.Context) ([]api.ModelInfo, error)
}

// PromptCompleter is an adapter that lists the commands and skills a prompt
// can invoke after a trigger character.
type PromptCompleter interface {
	CompletePrompt(ctx context.Context, sess session.Session, trigger string) ([]api.PromptCompletion, error)
}

// CompactCompletion is /compact for agents whose API runs it.
var CompactCompletion = api.PromptCompletion{
	Name:        "compact",
	Description: "summarize conversation to prevent hitting the context limit",
}

func IsCompact(text string) bool { return strings.TrimSpace(text) == "/"+CompactCompletion.Name }

type Adapter interface {
	Agent() string
	AgentName() string
	AgentColor() string

	// IsHeadless reports that the agent's session runs with no attached terminal by
	// default (a background service): a tmux pane is an optional viewer of it. When
	// true, argus can spawn or respawn a pane for a live session without restarting
	// it; when false, the pane is the session's own process and losing it ends it.
	IsHeadless() bool

	NewDiscoverer(reg *registry.Registry, clients map[session.TmuxServer]mux.Mux) Discoverer

	// SpawnCommand returns the CLI command to launch a session.
	// An empty name means the agent cannot be spawned.
	SpawnCommand(opts SpawnOptions) (name string, args []string)

	// ResumeCommand returns the CLI invocation to resume a past session by its
	// agent session id. ok=false means this agent cannot resume by id; probe with
	// an empty id to test resume capability.
	ResumeCommand(agentSessionID string) (name string, args []string, ok bool)

	ProcessHook(reg *registry.Registry, ev HookEvent) (session.Session, bool)
	EventName(ev HookEvent) string
	RescanOnHook(ev HookEvent) bool
	PermissionPayload(ev HookEvent) (toolName string, toolInput json.RawMessage)
	// PermissionPrompt builds the prompt for a permission-request hook and names
	// the subagent that raised it ("" for the main thread). It returns nil for
	// any other event.
	PermissionPrompt(ev HookEvent) (ix *session.Interaction, agentID string)
	// ShouldBlock reports whether the hook must wait for the user's decision.
	ShouldBlock(ev HookEvent) bool
	// FormatDecision renders the user's answer into the stdout the hook expects.
	FormatDecision(toolName string, toolInput json.RawMessage, p api.RespondParams) string
	// HookOutput returns stdout for an unblocked hook. "" means print nothing.
	HookOutput(ev HookEvent) string

	// CollectSessionFiles returns every on-disk file the session consists of
	// (transcript, subagents, team members, tasks, config). Vanished optionals are skipped.
	CollectSessionFiles(transcriptPath string) ([]BundledFile, error)

	ReadTranscriptView(path string) (transcript.TranscriptView, error)
	ReadSubagentView(rootPath, agentID string) (transcript.TranscriptView, bool, error)
	FindToolDetail(path, agentID, toolID string) (transcript.ToolDetail, bool, error)
	NewStreamingTranscript(path, rootPath string, isSubagent bool) StreamingTranscript
	SubagentFilePath(rootPath, agentID string) (string, bool)

	ListHistoryProjects() ([]session.HistoryProject, error)
	ListHistorySessions(projectDir string, limit, offset int) (session.HistorySessionPage, error)
	ReadHistoryTranscript(path string) (transcript.TranscriptView, error)
	ReadHistorySubagentView(path, agentID string) (transcript.TranscriptView, bool, error)
	FindHistoryToolDetail(path, agentID, toolID string) (transcript.ToolDetail, bool, error)

	PrepareTextInput(ctx context.Context, pc PaneController, paneID string) error

	Install(opts InstallOptions) error
	// Reconcile installs or updates the integration; cheap when nothing changed.
	Reconcile(opts InstallOptions) (added []string, err error)
	Uninstall() error
	SettingsPath() (string, error)
	DefaultHookEvents() []string
}

// CallerIdentity lets argus tell which session ran a command.
type CallerIdentity interface {
	// CallerEnv is the variable the agent sets to its own session id on every command it runs.
	CallerEnv() string
	// IsAgentProcess reports whether p is this agent's own process.
	IsAgentProcess(p procwalk.Proc, env map[string]string) bool
}

// AgentProcessEnv is a CallerIdentity whose IsAgentProcess reads variables
// besides CallerEnv.
type AgentProcessEnv interface {
	AgentProcessEnv() []string
}

// RootSessionResolver maps a subagent's own session id to the session argus shows.
type RootSessionResolver interface {
	RootSession(ctx context.Context, agentSessionID string) (string, error)
}

// MCPIdentity reads the calling session's agent session id from an MCP tools/call _meta.
type MCPIdentity interface {
	MCPSessionID(meta map[string]json.RawMessage) (string, error)
}

// MCPUser is an adapter that needs the node's MCP settings outside its
// agent's config files.
type MCPUser interface {
	UseMCP(opts InstallOptions)
}

// MetaSessionID returns the session id stored under key, or an error wrapping
// api.ErrNoCaller.
func MetaSessionID(meta map[string]json.RawMessage, key string) (string, error) {
	if id, ok := MetaString(meta, key); ok {
		return id, nil
	}
	return "", fmt.Errorf("%w: the call carries no %s", api.ErrNoCaller, key)
}

// MetaString returns the non-empty JSON string stored under key.
func MetaString(meta map[string]json.RawMessage, key string) (string, bool) {
	var v string
	if err := json.Unmarshal(meta[key], &v); err != nil || v == "" {
		return "", false
	}
	return v, true
}

// DraftReader reports whether a captured pane shows text a person is typing in
// the agent's prompt, so argus does not submit over it.
type DraftReader interface {
	HasDraft(screen string) bool
}
