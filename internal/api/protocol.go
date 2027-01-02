// Package api implements argus's client↔node protocol: newline-delimited
// JSON-RPC 2.0 over a stream connection. The same message types serve both the
// unix socket (local) and WebSocket+TLS (remote/gateway) transports.
package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"

	"github.com/MunifTanjim/argus/internal/bundle"
	"github.com/MunifTanjim/argus/internal/transcript"
)

// ErrNoTerminalControl is returned for pane-bound actions on a session argus
// cannot drive (paneless vscode/external). Clients gate the action's UI on it.
var ErrNoTerminalControl = errors.New("session has no terminal control")

// ErrSessionBusy is returned for a prompt to a session that takes one only
// when idle, while it works or waits on an answer.
var ErrSessionBusy = errors.New("session is busy: send the prompt once its turn ends")

// ErrInputHeld is returned for a prompt the agent refuses from argus until
// someone types in its terminal, as Claude does after the user stops a turn.
var ErrInputHeld = errors.New("the agent takes no prompt from argus until someone types in its terminal")

// ErrShellNeedsPane is returned for "!" bash mode input to a session without a
// tmux pane, for an agent that takes it only as typed keys.
var ErrShellNeedsPane = errors.New("bash mode (!) needs a tmux session")

// ErrCannotAttachImage is returned for image attachments to a session that
// can't take them.
var ErrCannotAttachImage = errors.New("session can't take images")

// ErrDraftHasImages is returned when claude's own prompt draft already holds
// images, so attaching more would mix them up.
var ErrDraftHasImages = errors.New("claude's draft has images: send or clear it there first")

// ErrUnknownUpload is returned for an attachment id that is not a pending upload.
var ErrUnknownUpload = errors.New("unknown upload")

// ErrImageNotAttached is returned when claude did not attach a pasted image.
var ErrImageNotAttached = errors.New("claude did not attach the image")

// MaxUploadSize is the largest file.upload payload, in bytes.
const MaxUploadSize = 8 << 20

// ImageExts maps each image media type file.upload accepts to its extension.
var ImageExts = map[string]string{
	"image/png":  ".png",
	"image/jpeg": ".jpg",
	"image/gif":  ".gif",
	"image/webp": ".webp",
}

const jsonrpcVersion = "2.0"

// Method names exchanged over the wire.
const (
	MethodPing                  = "ping"                    // request: no params; result: nil (latency probe)
	MethodSessionsList          = "sessions.list"           // request: no params; result: []session.Session
	MethodSessionsRefresh       = "sessions.refresh"        // request: no params; rescans, result: []session.Session
	MethodSessionEvent          = "session.event"           // notification: registry.Event
	MethodSessionTranscriptView = "sessions.transcriptView" // request: TranscriptParams; result: transcript.TranscriptView
	MethodSessionToolDetail     = "sessions.toolDetail"     // request: ToolDetailParams; result: ToolDetail
	MethodSessionCapture        = "sessions.capture"        // request: SessionRef; result: CaptureResult
	MethodSessionInput          = "sessions.input"          // request: InputParams; result: InputResult (nil-result callers still work)
	MethodFileUpload            = "file.upload"             // request: FileUploadParams; result: FileUploadResult
	MethodSessionKey            = "sessions.key"            // request: KeyParams; result: nil
	MethodSessionRespond        = "sessions.respond"        // request: RespondParams; result: nil
	MethodSessionSpawn          = "sessions.spawn"          // request: SpawnParams; result: SpawnResult
	MethodSessionResume         = "sessions.resume"         // request: ResumeParams; result: ResumeResult (reuses/adopts/launches a pane, waits until openable)
	// Probed live per call.
	MethodAgentsList             = "agents.list"              // request: AgentsListParams; result: AgentsListResult
	MethodAgentModelList         = "agent.model.list"         // request: AgentModelListParams; result: AgentModelListResult
	MethodSessionKill            = "sessions.kill"            // request: SessionRef; result: SessionKillResult (kills the tmux pane, or dismisses a paneless presence card)
	MethodSessionFocus           = "sessions.focus"           // request: SessionRef; result: nil (focus the session's tmux pane on its owning node)
	MethodSessionRename          = "session.rename"           // request: SessionRenameParams; result: SessionRenameResult
	MethodSessionPromptComplete  = "session.prompt.complete"  // request: PromptCompleteParams; result: PromptCompleteResult
	MethodSessionDescendantCount = "session.descendant.count" // request: SessionRef; result: DescendantCountResult
	// History (read-only, past sessions discovered on disk). Projects are aggregated
	// across nodes by the gateway; sessions/transcript are routed to the owning node.
	MethodSessionsHistoryProjects   = "sessions.historyProjects"   // request: no params; result: []session.HistoryProject
	MethodSessionsHistorySessions   = "sessions.historySessions"   // request: HistorySessionsParams; result: session.HistorySessionPage
	MethodSessionsHistoryTranscript = "sessions.historyTranscript" // request: HistoryTranscriptParams; result: transcript.TranscriptView
	MethodSessionHistoryToolDetail  = "sessions.historyToolDetail" // request: HistoryToolDetailParams; result: ToolDetail
	MethodSessionWorkflow           = "sessions.workflow"          // request: WorkflowParams; result: transcript.WorkflowView
	MethodSessionsHistoryWorkflow   = "sessions.historyWorkflow"   // request: HistoryWorkflowParams; result: transcript.WorkflowView
	MethodNodeIdentify              = "node.identify"              // request: IdentifyParams (optional); result: IdentifyResult
	MethodServerInfo                = "server.info"                // request: no params; result: ServerInfo
	MethodServerCheckUpgrade        = "server.checkUpgrade"        // request: UpgradeParams; result: CheckUpgradeResult
	MethodServerUpgrade             = "server.upgrade"             // request: UpgradeParams; result: UpgradeResult (swaps the binary, no restart)
	MethodServerRestart             = "server.restart"             // request: ServerTargetParams; result: nil (execs the binary on disk after replying)
	MethodServerStop                = "server.stop"                // request: no params; result: nil (shuts down after replying)
	MethodNodesList                 = "nodes.list"                 // request: no params; result: NodesListResult
	MethodNodeEvent                 = "node.event"                 // notification: NodeEvent
	MethodTranscriptSubscribe       = "transcript.subscribe"       // request: TranscriptSubscribeParams; result: TranscriptDelta
	MethodTranscriptUnsubscribe     = "transcript.unsubscribe"     // request: TranscriptUnsubscribeParams; result: nil
	// Server→client push.
	MethodTranscriptDelta = "transcript.delta" // notification: TranscriptDelta
	MethodTerminalOpen    = "terminal.open"    // request: TerminalOpenParams; result: nil
	MethodTerminalOutput  = "terminal.output"  // notification: TerminalOutput
	MethodTerminalInput   = "terminal.input"   // request: TerminalInputParams; result: nil
	MethodTerminalResize  = "terminal.resize"  // request: TerminalResizeParams; result: nil
	MethodTerminalClose   = "terminal.close"   // request: TerminalCloseParams; result: nil
	MethodTerminalExited  = "terminal.exited"  // notification: TerminalExited (server→client, PTY ended)
	MethodTerminalList    = "terminal.list"    // request: no params; result: TerminalListResult (node-local)
	MethodTerminalCreate  = "terminal.create"  // request: TerminalCreateParams; result: Terminal
	MethodTerminalKill    = "terminal.kill"    // request: TerminalRef; result: nil
	MethodTerminalRename  = "terminal.rename"  // request: TerminalRenameParams; result: nil
	MethodTerminalChanged = "terminal.changed" // notification: TerminalChanged (server→client); refetch terminal.list

	// MethodEventsDropped is never on the wire: a client puts it on its own
	// event stream when the consumer must resync what it may have missed.
	// Every client that drops events for a slow consumer emits it, through
	// DropSignal. The E2E client also emits it, with State set, when a node
	// link starts a fresh session instead of a resume.
	MethodEventsDropped = "client.eventsDropped" // notification: EventsDropped

	// Client-token management (gateway only, admin/master-token connections).
	// MethodClientsPairStart mints a temporary token + public URL for a pairing QR.
	MethodClientsPairStart = "clients.pairStart" // request: no params; result: PairStartResult
	// MethodClientsPairAwait blocks until the minted token's device connects, or the deadline elapses.
	MethodClientsPairAwait = "clients.pairAwait" // request: PairAwaitParams; result: PairAwaitResult
	// MethodClientsList returns the persisted client tokens.
	MethodClientsList = "clients.list" // request: no params; result: []ClientTokenInfo
	// MethodClientsRemove revokes a client token by deleting its record.
	MethodClientsRemove = "clients.remove" // request: ClientRemoveParams; result: nil
	// MethodPushRegister records (or refreshes) a device's push target, keyed by
	// device_id (so re-registration replaces the prior endpoint).
	MethodPushRegister = "push.register" // request: PushRegisterParams; result: nil
	// MethodPushUnregister drops a device's push target (called on unpair).
	MethodPushUnregister = "push.unregister" // request: PushDeviceRef; result: nil
	// MethodPushTest sends a test notification through the real backend to verify delivery.
	MethodPushTest = "push.test" // request: PushDeviceRef; result: nil
	// MethodPushSetPause pauses or resumes broadcasts to a device without re-registering.
	MethodPushSetPause = "push.setPause" // request: PushSetPauseParams; result: nil
	// MethodPushVAPIDKey returns the gateway's VAPID public key for a device to
	// subscribe with. Empty Key means Web Push is unavailable.
	MethodPushVAPIDKey = "push.vapidKey" // request: no params; result: PushVAPIDKey
	// MethodPushDeliver is a node->gateway request carrying an opaque, pre-encrypted
	// Web Push body for the gateway to VAPID-sign and POST. The gateway never sees
	// cleartext notification content.
	MethodPushDeliver = "push.deliver" // node->gateway request: PushDeliverParams; result: PushDeliverResult
	// MethodPushPortSetToken stores the PushPort instance token on the gateway
	// (admin only) and applies it live.
	MethodPushPortSetToken = "pushport.setToken"     // admin request: PushPortSetTokenParams; result: nil
	MethodSessionExport    = "sessions.exportBundle" // request: ExportBundleParams; result: ExportBundleResult
	// Changed-files review for a live session's working directory (vs HEAD).
	MethodSessionChangedFiles = "sessions.changedFiles" // request: SessionRef; result: ChangedFilesResult
	MethodSessionFileDiff     = "sessions.fileDiff"     // request: FileDiffParams; result: FileDiffResult
	MethodSessionCommits      = "sessions.commits"      // request: SessionRef; result: CommitsResult
	MethodSessionCommitFiles  = "sessions.commitFiles"  // request: CommitFilesParams; result: ChangedFilesResult
	// relay.open pairs a client with a node into a chan_id E2E channel.
	MethodRelayOpen  = "relay.open"  // request: RelayOpenParams; result: RelayOpenResult
	MethodRelayClose = "relay.close" // request: RelayCloseParams; result: nil
	// relay.closed tells both ends that the gateway dropped a channel, so each can
	// free what the channel holds and the opener can reopen it. A client opener
	// is not told when the node uplink closed or was replaced: the roster says so.
	MethodRelayClosed = "relay.closed" // gateway->node and gateway->client notification: RelayCloseParams
	// relay.peer_opened tells a node that another node opened a channel to it,
	// sent before the channel's first relayed frame.
	MethodRelayPeerOpened = "relay.peer_opened" // gateway->node notification: RelayPeerOpenedParams
	// channel.opened tells a p2p-capable node who opened a relay channel, sent
	// before the channel's first relayed frame. It replaces relay.peer_opened for
	// such nodes.
	MethodChannelOpened = "channel.opened" // gateway->node notification: ChannelOpenedParams
	// token.list.changed gives a p2p-capable node the hashes of the paired client
	// tokens, on identify and whenever the set changes.
	MethodTokenListChanged = "token.list.changed" // gateway->node notification: TokenListChangedParams
	// node.update replaces the caller's p2p_endpoints in the gateway roster.
	// A node sends it only to a gateway that declared the p2p capability.
	MethodNodeUpdate = "node.update" // node->gateway request: NodeUpdateParams; result: nil
	// Plaintext direct admission. The client proves which token it holds
	// without sending its hash, the node proves it knows that hash, and only
	// then does the client send the token.
	// Session resume. A client moving to another link to the same node keeps its
	// transcript and terminal handles by resuming the held session.
	MethodChannelResume  = "channel.resume"  // client->node request: ChannelResumeParams; result: ChannelResumeResult
	MethodChannelEnd     = "channel.end"     // client->node request: params null; result: null (ends the session now)
	MethodTokenChallenge = "token.challenge" // client->node request on a direct link: TokenChallengeParams; result: TokenChallengeResult
	MethodTokenPresent   = "token.present"   // client->node request on a direct link: TokenPresentParams; result: null
	// Trust-log distribution (locked mode). Cleartext, self-authenticating chain
	// bytes the blind gateway relays but cannot forge/roll back.
	MethodTrustLogSync = "trustlog.sync" // request: TrustLogSyncParams; result: TrustLogSyncResult (offer: known hashes; gateway set-subtracts diff)
	MethodTrustLogPush = "trustlog.push" // node->gateway request: TrustLogPushParams; result: nil (publish entries)
	// MethodTrustLogChanged is a gateway→node notification that a branch the gateway
	// did not previously hold has been offered. It is a hint with no authority: the
	// node's response is to pull and verify against its pinned genesis. It buys the
	// gateway strictly less than a timer tick does — the pull is rate-limited. A
	// forged or withheld notification changes only when the pull happens, never what
	// the node accepts or concludes.
	MethodTrustLogChanged = "trustlog.changed" // gateway->node notification: TrustLogChangedParams
	MethodSessionTasks    = "sessions.tasks"   // request: SessionRef; result: TasksResult
	MethodTasksChanged    = "tasks.changed"    // notification: TasksChanged (server→client)
	MethodProjectList     = "project.list"     // request: no params; result: ProjectListResult (node-local)
	// Read-only workspace RPCs. The client splits the composite workspace_id and
	// routes to the owning node.
	MethodWorkspaceChangedFiles = "workspace.changedFiles" // request: WorkspaceRef; result: ChangedFilesResult
	MethodWorkspaceDiff         = "workspace.diff"         // request: WorkspaceFileParams; result: WorkspaceDiffResult
	MethodWorkspaceListDir      = "workspace.listDir"      // request: WorkspaceFileParams; result: ListDirResult
	MethodWorkspaceReadFile     = "workspace.readFile"     // request: WorkspaceFileParams; result: ReadFileResult
	MethodWorkspaceCommits      = "workspace.commits"      // request: WorkspaceRef; result: CommitsResult (since the target merge base)
	MethodWorkspaceCommitFiles  = "workspace.commitFiles"  // request: WorkspaceCommitParams; result: ChangedFilesResult
	// Mutating workspace/project management (project_id-addressed except remove).
	MethodWorkspaceCreate  = "workspace.create"  // request: WorkspaceCreateParams; result: WorkspaceCreateResult
	MethodWorkspaceRemove  = "workspace.remove"  // request: WorkspaceRemoveParams; result: WorkspaceRemoveResult
	MethodProjectAdd       = "project.add"       // request: ProjectAddParams; result: ProjectAddResult
	MethodProjectRename    = "project.rename"    // request: ProjectRenameParams; result: ProjectRenameResult
	MethodProjectSetHidden = "project.setHidden" // request: ProjectFlagParams; result: nil
	MethodProjectSetPinned = "project.setPinned" // request: ProjectFlagParams; result: nil
	MethodProjectForget    = "project.forget"    // request: ProjectRef; result: nil (drops the rows, keeps the files)
	// Create-picker reads and target changes.
	MethodProjectBranches    = "project.branches"    // request: ProjectRef; result: BranchesResult
	MethodProjectPRs         = "project.prs"         // request: ProjectRef; result: PRsResult
	MethodProjectIssues      = "project.issues"      // request: ProjectRef; result: IssuesResult
	MethodWorkspaceSetTarget = "workspace.setTarget" // request: WorkspaceSetTargetParams; result: WorkspaceSetTargetResult
	MethodWorkspaceRunSetup  = "workspace.runSetup"  // request: WorkspaceRef; result: ScriptRun
	MethodWorkspaceSetupLog  = "workspace.setupLog"  // request: WorkspaceRef; result: SetupLogResult
	MethodProjectChanged     = "project.changed"     // notification: empty params (server→client); refetch project.list
	MethodHostInfo           = "host.info"           // request: HostInfoParams; result: HostInfo
	MethodHostSetWakelock    = "host.setWakelock"    // request: HostSetWakelockParams; result: HostWakelock
	MethodHostCompleteDir    = "host.completeDir"    // request: HostCompleteDirParams; result: HostCompleteDirResult
	// Locked-mode control: local unix-socket only. remoteDispatch rejects every
	// lock.* method, so only the CLI (which dials the unix socket) can invoke these.
	MethodLockInit               = "lock.init"               // request: LockInitParams; result: LockInitResult
	MethodLockSign               = "lock.sign"               // request: LockDeviceParams; result: LockDeviceResult
	MethodLockRevoke             = "lock.revoke"             // request: LockDeviceParams; result: LockDeviceResult
	MethodLockAddSigner          = "lock.addSigner"          // request: LockSignerParams; result: LockDeviceResult
	MethodLockRemoveSigner       = "lock.removeSigner"       // request: LockSignerParams; result: LockDeviceResult
	MethodLockDisable            = "lock.disable"            // request: LockDisableParams; result: LockDisableResult
	MethodLockPin                = "lock.pin"                // request: LockPinParams; result: nil
	MethodLockUnpin              = "lock.unpin"              // request: no params; result: nil
	MethodLockLocalDisable       = "lock.localDisable"       // request: no params; result: nil
	MethodLockStatus             = "lock.status"             // request: no params; result: LockStatusResult
	MethodLockLog                = "lock.log"                // request: no params; result: LockLogResult
	MethodLockRevokeSignerStart  = "lock.revokeSignerStart"  // request: LockRevokeSignerStartParams; result: LockRevokeSignerBlobResult
	MethodLockRevokeSignerCosign = "lock.revokeSignerCosign" // request: LockRevokeSignerCosignParams; result: LockRevokeSignerBlobResult
	MethodLockRevokeSignerFinish = "lock.revokeSignerFinish" // request: LockRevokeSignerFinishParams; result: LockRevokeSignerFinishResult
)

// WorkspaceNode is one git worktree (or a plain project's single directory) in
// the project tree. Branch and Head are computed live at read; they are empty
// for a gone or plain workspace, and Branch is empty for a detached HEAD.
type WorkspaceNode struct {
	ID     string `json:"id"`
	Dir    string `json:"dir"`
	IsMain bool   `json:"is_main,omitempty"`
	IsGone bool   `json:"is_gone,omitempty"`
	Branch string `json:"branch,omitempty"`
	Head   string `json:"head,omitempty"`
	// TargetBranch is the stored target, or the project's default branch.
	TargetBranch string     `json:"target_branch,omitempty"`
	CreatedAt    string     `json:"created_at,omitempty"`   // RFC3339
	LastSeenAt   string     `json:"last_seen_at,omitempty"` // RFC3339
	Setup        *ScriptRun `json:"setup,omitempty"`        // the last setup run; absent after a node restart
}

// ProjectNode is a repository or plain directory with its workspaces. Root is
// the main workspace's dir, empty for a bare repo.
type ProjectNode struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"` // git|plain
	Dir  string `json:"dir"`
	Root string `json:"root,omitempty"`
	// DefaultBranch is resolved live.
	DefaultBranch string          `json:"default_branch,omitempty"`
	IsGone        bool            `json:"is_gone,omitempty"`
	Error         string          `json:"error,omitempty"` // git failed on it this list; workspaces are the last known
	Hidden        bool            `json:"hidden,omitempty"`
	Pinned        bool            `json:"pinned,omitempty"`
	CreatedAt     string          `json:"created_at,omitempty"`   // RFC3339
	LastSeenAt    string          `json:"last_seen_at,omitempty"` // RFC3339
	Scripts       *ProjectScripts `json:"scripts,omitempty"`      // from .argus/settings*.toml in the main worktree
	Workspaces    []WorkspaceNode `json:"workspaces"`
	// Set only by the aggregating client, not the node.
	NodeID    string `json:"node_id,omitempty"`
	NodeLabel string `json:"node_label,omitempty"`
}

// ProjectListResult is one node's project tree (node-local; ids not composited).
type ProjectListResult struct {
	Projects []ProjectNode `json:"projects"`
}

// WorkspaceRef addresses a workspace by its (composite) id. Against selects
// the changed-files view: "" (uncommitted) or AgainstTarget.
type WorkspaceRef struct {
	WorkspaceID string `json:"workspace_id"`
	Against     string `json:"against,omitempty"`
}

type WorkspaceFileParams struct {
	WorkspaceID string `json:"workspace_id"`
	Path        string `json:"path"`                // repo-relative slash path ("" = root, for listDir)
	Against     string `json:"against,omitempty"`   // diff only: "" (vs HEAD) or AgainstTarget
	OrigPath    string `json:"orig_path,omitempty"` // diff only: rename source, so the diff shows the rename
	Rev         string `json:"rev,omitempty"`       // diff only: a commit sha; shows that commit's change and ignores Against
}

type WorkspaceCommitParams struct {
	WorkspaceID string `json:"workspace_id"`
	SHA         string `json:"sha"`
}

const (
	SourceNew    = "new"
	SourceBranch = "branch"
	SourcePR     = "pr"
	SourceIssue  = "issue"

	AgainstTarget = "target"
)

type WorkspaceCreateParams struct {
	ProjectID    string `json:"project_id"`
	Source       string `json:"source,omitempty"`        // SourceNew (default) | SourceBranch | SourcePR | SourceIssue
	Branch       string `json:"branch,omitempty"`        // new: name to create; branch: name to check out
	Number       int    `json:"number,omitempty"`        // pr, issue
	TargetBranch string `json:"target_branch,omitempty"` // "" = project default branch
}

// WorkspaceCreateResult's Prompt carries an issue's text for an optional agent
// spawn.
type WorkspaceCreateResult struct {
	WorkspaceID string `json:"workspace_id"`
	Dir         string `json:"dir"`
	Warning     string `json:"warning,omitempty"`
	Prompt      string `json:"prompt,omitempty"`
	Setup       string `json:"setup,omitempty"` // the setup command that started in the background
	// SetupRun is the setup's state when the reply was sent, absent with no setup.
	SetupRun     *ScriptRun `json:"setup_run,omitempty"`
	Branch       string     `json:"branch,omitempty"`
	TargetBranch string     `json:"target_branch,omitempty"` // empty: the repository's default branch
}

// ProjectAddParams adds the project containing Path. Path is absolute or starts with "~".
type ProjectAddParams struct {
	NodeID string `json:"node_id,omitempty"` // gateway routing key; ignored node-side
	Path   string `json:"path"`
}

type ProjectAddResult struct {
	ProjectID string `json:"project_id"`
	Name      string `json:"name"`
}

// ProjectRef addresses a project by its (composite) id.
type ProjectRef struct {
	ProjectID string `json:"project_id"`
}

type BranchInfo struct {
	Name       string `json:"name"`
	Remote     bool   `json:"remote,omitempty"`
	Local      bool   `json:"local,omitempty"`
	CheckedOut bool   `json:"checked_out,omitempty"`
}

type BranchesResult struct {
	Branches []BranchInfo `json:"branches"`
}

type PRInfo struct {
	Number     int    `json:"number"`
	Title      string `json:"title"`
	Author     string `json:"author,omitempty"`
	HeadBranch string `json:"head_branch"`
	BaseBranch string `json:"base_branch"`
	URL        string `json:"url,omitempty"`
}

type PRsResult struct {
	PRs       []PRInfo `json:"prs"`
	Truncated bool     `json:"truncated,omitempty"` // the forge's list limit cut it off
}

type IssueInfo struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	Author string `json:"author,omitempty"`
	URL    string `json:"url,omitempty"`
}

type IssuesResult struct {
	Issues    []IssueInfo `json:"issues"`
	Truncated bool        `json:"truncated,omitempty"` // the forge's list limit cut it off
}

// WorkspaceSetTargetParams sets a workspace's target branch ("" = default).
type WorkspaceSetTargetParams struct {
	WorkspaceID  string `json:"workspace_id"`
	TargetBranch string `json:"target_branch"`
}

// WorkspaceSetTargetResult is the target as stored; empty is the repository's
// default branch.
type WorkspaceSetTargetResult struct {
	TargetBranch string `json:"target_branch"`
}

// WorkspaceRemoveParams removes a worktree. Force removes a dirty worktree; a
// workspace with live sessions is refused either way.
type WorkspaceRemoveParams struct {
	WorkspaceID string `json:"workspace_id"`
	Force       bool   `json:"force,omitempty"`
}

// ScriptRun is a workspace's last setup run.
type ScriptRun struct {
	State      string `json:"state"` // running|ok|failed
	Command    string `json:"command"`
	ExitCode   int    `json:"exit_code,omitempty"`
	StartedAt  string `json:"started_at,omitempty"` // RFC3339
	EndedAt    string `json:"ended_at,omitempty"`   // RFC3339
	OutputTail string `json:"output_tail,omitempty"`
}

type ProjectScripts struct {
	Setup    string `json:"setup,omitempty"`
	Teardown string `json:"teardown,omitempty"`
}

// WorkspaceRemoveResult carries a teardown failure that a forced remove
// passed over.
type WorkspaceRemoveResult struct {
	Warning string `json:"warning,omitempty"`
}

type SetupLogResult struct {
	Output string `json:"output"`
}

// ProjectRenameParams sets a project's display name.
type ProjectRenameParams struct {
	ProjectID string `json:"project_id"`
	Name      string `json:"name"`
}

// ProjectRenameResult is the name as stored.
type ProjectRenameResult struct {
	Name string `json:"name"`
}

type ProjectFlagParams struct {
	ProjectID string `json:"project_id"`
	Value     bool   `json:"value"`
}

type WorkspaceDiffResult struct {
	Path     string `json:"path"`
	Diff     string `json:"diff,omitempty"`
	NotShown bool   `json:"not_shown,omitempty"` // binary or oversized
}

type DirEntry struct {
	Name    string `json:"name"`
	Path    string `json:"path"`             // repo-relative slash path
	IsDir   bool   `json:"is_dir,omitempty"` // for a symlink: its target is a directory in the repo
	Symlink bool   `json:"symlink,omitempty"`
	Target  string `json:"target,omitempty"` // symlink only: the link text
}

// ListDirResult lists one directory's children (git-ignored entries and .git
// hidden), directories first.
type ListDirResult struct {
	Root    string     `json:"root,omitempty"`
	Path    string     `json:"path,omitempty"`
	Entries []DirEntry `json:"entries"`
}

// ReadFileResult carries a working-tree file's content.
type ReadFileResult struct {
	Path     string `json:"path"`
	Content  string `json:"content,omitempty"`
	NotShown bool   `json:"not_shown,omitempty"` // binary or oversized
}

// ChangedFile is one entry in a session working directory's git status.
type ChangedFile struct {
	Path     string `json:"path"`                // current (working-tree) path
	OrigPath string `json:"orig_path,omitempty"` // rename source (HEAD-side), else ""
	Change   string `json:"change"`              // added|modified|deleted|renamed|untracked
	Staged   bool   `json:"staged"`              // index differs from HEAD
	Unstaged bool   `json:"unstaged,omitempty"`  // working tree differs from index
}

// ChangedFilesResult lists everything git status reports for the session's repo.
type ChangedFilesResult struct {
	Root  string        `json:"root,omitempty"` // repo top-level (for display)
	Files []ChangedFile `json:"files"`
}

// Task is one entry in a session's Claude Code task list (the TaskCreate/
// TaskUpdate tools), read from ~/.claude/tasks/<session>/<id>.json.
type Task struct {
	ID          string   `json:"id"`
	Subject     string   `json:"subject"`
	Description string   `json:"description,omitempty"`
	ActiveForm  string   `json:"active_form,omitempty"` // spinner label while in_progress
	Status      string   `json:"status"`                // pending|in_progress|completed
	Blocks      []string `json:"blocks,omitempty"`
	BlockedBy   []string `json:"blocked_by,omitempty"`
}

// TasksResult is a session's current task list, ordered by numeric id.
type TasksResult struct {
	Tasks []Task `json:"tasks"`
}

// TasksChanged signals that a session's task list changed on disk; the client
// re-pulls via sessions.tasks. SubID routes it through the gateway like a
// transcript delta.
type TasksChanged struct {
	SubID     string `json:"sub_id"`
	SessionID string `json:"session_id"`
}

// Commit is one entry in a session's branch/unpushed commit log.
type Commit struct {
	SHA     string `json:"sha"`
	Short   string `json:"short"`
	Subject string `json:"subject"`
	Author  string `json:"author"`
	UnixSec int64  `json:"unix_sec"` // authored time; client formats
}

// CommitsResult carries the commit list. Unpushed is true when the scope is
// unpushed-vs-remote.
type CommitsResult struct {
	Commits  []Commit `json:"commits"`
	Unpushed bool     `json:"unpushed,omitempty"`
}

// CommitFilesParams selects one commit in a session's repo.
type CommitFilesParams struct {
	SessionID string `json:"session_id"`
	SHA       string `json:"sha"`
}

// FileDiffParams selects one changed file in a session's working directory.
type FileDiffParams struct {
	SessionID string `json:"session_id"`
	Path      string `json:"path"`
	OrigPath  string `json:"orig_path,omitempty"` // rename source, so the old side resolves
	Rev       string `json:"rev,omitempty"`       // commit sha; empty = HEAD vs worktree
}

// FileDiffResult carries a changed file's HEAD (old) and working-tree (new)
// content. Either side is "" when absent; NotShown (both empty) marks binary or
// oversized files.
type FileDiffResult struct {
	Path       string `json:"path"`
	OldContent string `json:"old_content,omitempty"`
	NewContent string `json:"new_content,omitempty"`
	NotShown   bool   `json:"not_shown,omitempty"`
}

// ExportBundleParams selects a session to export. Metadata is supplied by the
// client (what it already displays) and written verbatim into the manifest.
type ExportBundleParams struct {
	NodeID         string          `json:"node_id,omitempty"` // gateway routing
	Agent          string          `json:"agent"`
	TranscriptPath string          `json:"transcript_path"`
	Metadata       bundle.Metadata `json:"metadata"`
}

// ExportBundleResult carries the gzipped-tar bundle. Data marshals to base64.
type ExportBundleResult struct {
	Filename string `json:"filename"`
	Data     []byte `json:"data"`
}

// PushVAPIDKey carries the gateway's VAPID public key (the applicationServerKey a
// device subscribes with).
type PushVAPIDKey struct {
	Key string `json:"key,omitempty"`
}

// PushRegisterParams registers a device's Web Push target. DeviceID is the stable
// storage key; Endpoint is the distributor URL; P256dh/Auth are subscription keys.
type PushRegisterParams struct {
	DeviceID string `json:"device_id"`
	Endpoint string `json:"endpoint,omitempty"`
	P256dh   string `json:"p256dh,omitempty"`
	Auth     string `json:"auth,omitempty"`
	// PausedUntil carries the device's current pause preference so the node applies
	// it atomically at register time. Empty means enabled. See PushSetPauseParams.
	PausedUntil string `json:"paused_until,omitempty"`
}

// PushDeviceRef identifies a device by its stable id (for unregister/test).
type PushDeviceRef struct {
	DeviceID string `json:"device_id"`
}

// PushSetPauseParams updates only a device's pause state without re-registering.
// PausedUntil is an RFC3339 time; empty re-enables the device.
type PushSetPauseParams struct {
	DeviceID    string `json:"device_id"`
	PausedUntil string `json:"paused_until,omitempty"`
}

// PushDeliverParams carries an opaque, pre-encrypted (aes128gcm) Web Push body for
// the gateway to deliver on a node's behalf. Ciphertext is base64 (std encoding).
type PushDeliverParams struct {
	Endpoint   string `json:"endpoint"`
	Ciphertext string `json:"ciphertext"`
	TTL        string `json:"ttl,omitempty"`
	Urgency    string `json:"urgency,omitempty"`
}

// PushDeliverResult reports delivery outcome. Gone means the subscription is dead
// (404/410) and the node should prune its local record.
type PushDeliverResult struct {
	Gone bool `json:"gone,omitempty"`
}

// PushPortSetTokenParams is the request body for MethodPushPortSetToken.
type PushPortSetTokenParams struct {
	Token string `json:"token"`
}

// PairStartResult carries a freshly minted client token plus the gateway's public
// base URL for the pairing QR.
type PairStartResult struct {
	Token string `json:"token"`
	URL   string `json:"url"`
}

// PairAwaitParams identifies the minted token to wait on.
type PairAwaitParams struct {
	Token string `json:"token"`
}

// PairAwaitResult reports whether a device connected with the token before the
// pairing window closed.
type PairAwaitResult struct {
	Connected bool `json:"connected"`
}

// ClientTokenInfo is one persisted client token in a clients.list result.
type ClientTokenInfo struct {
	Token     string `json:"token"`
	CreatedAt string `json:"created_at"`
}

// ClientRemoveParams identifies the client token to revoke.
type ClientRemoveParams struct {
	Token string `json:"token"`
}

// NodeCapabilities describes what a node supports, so clients can gate features
// per node. Reported by node.identify and server.info.
type NodeCapabilities struct {
	// SpawnSession reports whether the node can spawn sessions (its spawn mux is available).
	SpawnSession bool `json:"spawn_session"`
	// Terminal reports whether the node can run persistent terminals (its terminal mux is available and supports terminals).
	Terminal bool `json:"terminal"`
	// HostWakelock reports whether the node can hold a wakelock (host.setWakelock).
	HostWakelock bool `json:"host_wakelock"`
	// CBOR reports whether the node accepts CBOR frames.
	CBOR bool `json:"cbor"`
	// CrossNodeOrch is the version of the node-to-node orch protocol the node
	// speaks; 0 means none. Version 2 adds orch.peer.state.
	CrossNodeOrch int `json:"cross_node_orch"`
	// P2P reports whether the node accepts channel.opened and token.list.changed.
	P2P bool `json:"p2p"`
	// Screen lists the screen kinds the node can serve (screen.*), such as
	// "simulator". An empty list means no screen support.
	Screen []string `json:"screen,omitempty"`

	// unknown keeps the keys this build does not know, so a gateway relays the
	// capabilities of a newer node unchanged.
	unknown map[string]json.RawMessage
}

// knownCapabilities has the fields of NodeCapabilities without its JSON methods.
type knownCapabilities NodeCapabilities

func (c *NodeCapabilities) UnmarshalJSON(b []byte) error {
	var known knownCapabilities
	if err := json.Unmarshal(b, &known); err != nil {
		return err
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(b, &all); err != nil {
		return err
	}
	knownKeys, err := capabilityKeys(known)
	if err != nil {
		return err
	}
	for k := range knownKeys {
		delete(all, k)
	}
	if len(all) > 0 {
		known.unknown = all
	}
	*c = NodeCapabilities(known)
	return nil
}

func (c NodeCapabilities) MarshalJSON() ([]byte, error) {
	if len(c.unknown) == 0 {
		return json.Marshal(knownCapabilities(c))
	}
	all, err := capabilityKeys(knownCapabilities(c))
	if err != nil {
		return nil, err
	}
	for k, v := range c.unknown {
		if _, ok := all[k]; !ok {
			all[k] = v
		}
	}
	return json.Marshal(all)
}

func capabilityKeys(known knownCapabilities) (map[string]json.RawMessage, error) {
	b, err := json.Marshal(known)
	if err != nil {
		return nil, err
	}
	var m map[string]json.RawMessage
	return m, json.Unmarshal(b, &m)
}

// PeerCapabilities is what a connection peer supports, sent in the identify
// handshake and echoed in server.info.
type PeerCapabilities struct {
	CBOR bool `json:"cbor"`
	P2P  bool `json:"p2p,omitempty"`
	// Resume means the peer holds sessions across link switches: it issues
	// resume tokens and accepts channel.resume.
	Resume bool `json:"resume,omitempty"`
}

// ChannelResumeParams asks a node to move the held session Token onto this
// link. LastSeq is the highest notification seq the client has applied.
type ChannelResumeParams struct {
	Token   string `json:"token"`
	LastSeq uint64 `json:"last_seq"`
}

// ChannelResumeResult carries the token for the next resume.
type ChannelResumeResult struct {
	Token string `json:"token"`
}

// ChannelOpenedParams tells a p2p-capable node who opened a relay channel.
// TokenHash is the opener's client token hash; NodeID is set only when another
// node opened the channel.
type ChannelOpenedParams struct {
	ChanID    string `json:"chan_id"`
	TokenHash string `json:"token_hash"`
	NodeID    string `json:"node_id,omitempty"`
}

// NodeUpdateParams carries the node's full current set of direct URLs; empty
// clears them.
type NodeUpdateParams struct {
	P2PEndpoints []string `json:"p2p_endpoints"`
}

// TokenListChangedParams carries the hashes of the paired client tokens.
type TokenListChangedParams struct {
	Hashes []string `json:"hashes"`
}

// TokenChallengeParams opens plaintext direct admission. Nonce is 32 random
// bytes, base64; Tag is P2PTag of the client's token hash.
type TokenChallengeParams struct {
	ChanID string `json:"chan_id"`
	Nonce  string `json:"nonce"`
	Tag    string `json:"tag"`
}

// TokenChallengeResult carries P2PMAC of the matched token hash.
type TokenChallengeResult struct {
	MAC string `json:"mac"`
}

// TokenPresentParams carries the client's token, sent only after it verified
// the node's MAC.
type TokenPresentParams struct {
	ChanID string `json:"chan_id"`
	Token  string `json:"token"`
}

// P2PTag is the client's proof of its token hash in token.challenge:
// hex(HMAC-SHA256(key = hex-decoded tokenHash, "client|" + nonce)).
func P2PTag(tokenHash, nonce string) (string, error) {
	return p2pHMAC(tokenHash, "client|"+nonce)
}

// P2PMAC is the node's proof of the same hash, bound to its id and the channel:
// hex(HMAC-SHA256(key = hex-decoded tokenHash, "node|" + nodeID + "|" + chanID + "|" + nonce)).
func P2PMAC(tokenHash, nodeID, chanID, nonce string) (string, error) {
	return p2pHMAC(tokenHash, "node|"+nodeID+"|"+chanID+"|"+nonce)
}

func p2pHMAC(tokenHash, msg string) (string, error) {
	key, err := hex.DecodeString(tokenHash)
	if err != nil || len(key) == 0 {
		return "", errors.New("api: token hash is not hex")
	}
	m := hmac.New(sha256.New, key)
	m.Write([]byte(msg))
	return hex.EncodeToString(m.Sum(nil)), nil
}

// IdentifyParams is what a client sends to declare its capabilities.
// Capabilities is nil when absent, which leaves the recorded ones unchanged.
type IdentifyParams struct {
	Capabilities *PeerCapabilities `json:"capabilities,omitempty"`
}

// CBORNegotiator records whether the remote end of a connection accepts CBOR
// frames.
type CBORNegotiator interface {
	SetRemoteCBOR(ok bool)
}

// CBORMethods are the methods whose messages travel as CBOR frames once negotiated.
var CBORMethods = map[string]bool{
	MethodTerminalOutput:   true,
	MethodTerminalInput:    true,
	MethodFileUpload:       true,
	MethodScreenFrame:      true,
	MethodScreenInput:      true,
	MethodScreenScreenshot: true,
}

// LinkScopedMethods are the notifications that belong to one link, not to a
// session: the node sends them unnumbered and out of the resume buffer, and
// only the link they arrive on delivers them.
var LinkScopedMethods = map[string]bool{
	MethodScreenFrame:      true,
	MethodScreenConfig:     true,
	MethodScreenClosed:     true,
	MethodScreenInputState: true,
}

// IsLinkScoped reports whether method is one of LinkScopedMethods.
func IsLinkScoped(method string) bool { return LinkScopedMethods[method] }

// ServerInfo carries server-wide metadata for a connected client: server version
// and connected nodes. Served by the gateway.
type ServerInfo struct {
	Version            string            `json:"version"`
	StartedAt          string            `json:"started_at,omitempty"` // RFC3339
	Nodes              []NodeInfo        `json:"nodes"`
	PushPortConfigured bool              `json:"pushPortConfigured"`
	Capabilities       *PeerCapabilities `json:"capabilities,omitempty"`
}

// ServerTargetParams addresses a server.* call: the client sends it to the
// node named by NodeID, or to the gateway when NodeID is empty.
type ServerTargetParams struct {
	NodeID string `json:"node_id,omitempty"`
}

type UpgradeParams struct {
	ServerTargetParams
	Beta bool `json:"beta,omitempty"`
	// Fresh makes server.checkUpgrade skip its cache.
	Fresh bool `json:"fresh,omitempty"`
}

type CheckUpgradeResult struct {
	Current string `json:"current"`
	Latest  string `json:"latest"`
	// Beta is true when the result includes prereleases.
	Beta bool `json:"beta,omitempty"`
}

// UpgradeResult: To == From means the target already runs the latest version.
type UpgradeResult struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// IdentifyResult announces a node's identity to the gateway. ID is the stable node
// id (composite-id prefix and routing key).
type IdentifyResult struct {
	ID             string           `json:"id"`
	Label          string           `json:"label"`
	Version        string           `json:"version"` // node's binary version
	Capabilities   NodeCapabilities `json:"capabilities"`
	IdentityPubKey string           `json:"identity_pubkey,omitempty"` // base64 Curve25519 static public (E2E)
	SignerPubKey   string           `json:"signer_pubkey,omitempty"`   // base64 Ed25519 signer public (locked-mode trust log)
	Tip            []byte           `json:"tip,omitempty"`             // resolved trust-log tip (nil when locked mode is off)
	LockDisabled   bool             `json:"lock_disabled,omitempty"`   // see NodeDescriptor.LockDisabled
	P2PEndpoints   []string         `json:"p2p_endpoints,omitempty"`   // direct URLs clients may dial; see NodeDescriptor.P2PEndpoints
	ResumeToken    string           `json:"resume_token,omitempty"`    // session token the client presents to channel.resume on another link
}

// NodeInfo identifies a node connected to the gateway (the unit in server.info).
// ID is the routing key a client passes to sessions.spawn as node_id.
type NodeInfo struct {
	ID           string           `json:"id"`
	Label        string           `json:"label"`
	Version      string           `json:"version"` // node's binary version
	Capabilities NodeCapabilities `json:"capabilities"`
}

// DisplayName names n for people: its label, or its id without one.
func (n NodeInfo) DisplayName() string {
	if n.Label != "" {
		return n.Label
	}
	return n.ID
}

// HostWakelockIndefinite is the HostWakelock.Until value for "until turned off".
// It equals the push pause sentinel, so clients share one value.
const HostWakelockIndefinite = "9999-12-31T23:59:59Z"

type HostInfoParams struct {
	NodeID string `json:"node_id,omitempty"`
}

// HostInfo describes the machine a node runs on.
type HostInfo struct {
	OS            string       `json:"os,omitempty"` // e.g. "macOS 26.0.1 (arm64)"
	UptimeSeconds int64        `json:"uptime_seconds"`
	Battery       *HostBattery `json:"battery,omitempty"` // nil when the host has no battery
	Wakelock      HostWakelock `json:"wakelock"`
}

type HostBattery struct {
	Percent int    `json:"percent"`
	State   string `json:"state"` // charging | discharging | full | not_charging | unknown
}

type HostWakelock struct {
	Until string `json:"until,omitempty"` // RFC3339; empty = off; HostWakelockIndefinite = until turned off
}

type HostSetWakelockParams struct {
	NodeID string `json:"node_id,omitempty"`
	Until  string `json:"until,omitempty"`
}

// HostCompleteDirParams.Path may lead with "~" for the node user's home.
type HostCompleteDirParams struct {
	NodeID string `json:"node_id,omitempty"`
	Path   string `json:"path"`
}

// HostCompleteDirResult lists the subdirectories, sorted, in Path's parent that
// start with Path's last segment, each as Path's parent (as given) plus the name
// and a trailing slash. An empty Path lists Home. Home is the node user's home
// directory.
type HostCompleteDirResult struct {
	Home  string   `json:"home"`
	Paths []string `json:"paths"`
}

type SpawnParams struct {
	NodeID  string `json:"node_id,omitempty"` // gateway routing key; ignored node-side
	Name    string `json:"name,omitempty"`    // session name, in the agent and in tmux; blank = the agent's default and a node-generated tmux name
	Cwd     string `json:"cwd,omitempty"`
	Agent   string `json:"agent,omitempty"`   // node resolves to a command; blank = default
	Command string `json:"command,omitempty"` // explicit launch command; overrides Agent when set
	Prompt  string `json:"prompt,omitempty"`  // initial prompt; how it reaches the CLI is agent-specific (an argument, or a flag like --prompt-interactive)
	Model   string `json:"model,omitempty"`   // a ModelInfo.ID from agent.model.list; blank = the agent's default
}

// SpawnResult identifies the newly created session. AgentID is its outward ID,
// "" when the agent session id is not known at spawn.
type SpawnResult struct {
	SessionID string `json:"session_id"`
	PaneID    string `json:"pane_id"`
	AgentID   string `json:"agent_id,omitempty"`
}

// ResumeParams asks a node to resume a past session by its agent session id, in
// the session's original working directory.
type ResumeParams struct {
	NodeID         string `json:"node_id,omitempty"` // gateway routing key; ignored node-side
	Agent          string `json:"agent"`             // owning agent id
	AgentSessionID string `json:"agent_session_id"`  // the tool's own session id to resume
	Cwd            string `json:"cwd"`               // original working directory
}

// ResumeResult identifies the session to open, whether newly spawned or an
// already-live session the resume jumped to.
type ResumeResult struct {
	SessionID string `json:"session_id"`
}

type AgentsListParams struct {
	NodeID string `json:"node_id,omitempty"` // gateway routing key; empty = sole node
}

type AgentInfo struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Color     string `json:"color"`
	Spawnable bool   `json:"spawnable"`
}

// AgentsListResult lists every agent the node knows, in priority order (first =
// default spawn target among the spawnable ones).
type AgentsListResult struct {
	Agents []AgentInfo `json:"agents"`
}

type AgentModelListParams struct {
	NodeID string `json:"node_id,omitempty"` // gateway routing key; empty = sole node
	Agent  string `json:"agent"`
}

// ModelInfo is one model an agent can spawn with. ID is opaque to clients: they
// show Name and send ID back unchanged in SpawnParams.Model.
type ModelInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// AgentModelListResult lists the models the agent offers. Empty means the agent
// offers no model choice.
type AgentModelListResult struct {
	Models []ModelInfo `json:"models"`
}

type PromptCompleteParams struct {
	SessionID string `json:"session_id"`
	Trigger   string `json:"trigger"` // "/", "$" or "@"
}

// PromptCompletion is one menu entry. Name omits the trigger character.
type PromptCompletion struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// PromptCompleteResult is empty when the agent has nothing for the trigger.
type PromptCompleteResult struct {
	Items []PromptCompletion `json:"items"`
}

// HistorySessionsParams: Limit <= 0 returns all from Offset.
type HistorySessionsParams struct {
	NodeID     string `json:"node_id,omitempty"`
	ProjectDir string `json:"project_dir"` // cwd merge key (node-local) shared across agents
	Limit      int    `json:"limit,omitempty"`
	Offset     int    `json:"offset,omitempty"`
}

// HistoryTranscriptParams reads a past session's transcript by node-local path.
// AgentID selects a nested subagent trace.
type HistoryTranscriptParams struct {
	NodeID         string `json:"node_id,omitempty"`
	Agent          string `json:"agent,omitempty"` // owning agent; selects the adapter
	TranscriptPath string `json:"transcript_path"`
	AgentID        string `json:"agent_id,omitempty"`
}

// WorkflowParams selects one Workflow run of a live session. AgentID names the
// trace whose transcript launched the run; "" is the main session.
type WorkflowParams struct {
	SessionID string `json:"session_id"`
	AgentID   string `json:"agent_id,omitempty"`
	RunID     string `json:"run_id"`
}

// HistoryWorkflowParams selects one Workflow run of a past session by
// node-local transcript path.
type HistoryWorkflowParams struct {
	NodeID         string `json:"node_id,omitempty"`
	Agent          string `json:"agent"`
	TranscriptPath string `json:"transcript_path"`
	AgentID        string `json:"agent_id,omitempty"`
	RunID          string `json:"run_id"`
}

// SessionRef selects a session by id.
type SessionRef struct {
	SessionID string `json:"session_id"`
}

// SessionRenameParams renames a session through the agent's own rename
// feature. Name is trimmed; blank names are rejected.
type SessionRenameParams struct {
	SessionID string `json:"session_id"`
	Name      string `json:"name"`
}

// DescendantCountResult is the number of live sessions that sessions.kill on
// the session also kills.
type DescendantCountResult struct {
	Count int `json:"count"`
}

// SessionRenameResult is the requested name. Applied is false when the agent
// takes the name later; the session update follows once it has.
type SessionRenameResult struct {
	Name    string `json:"name"`
	Applied bool   `json:"applied"`
}

// TranscriptParams selects a session for MethodSessionTranscriptView.
type TranscriptParams = SessionRef

// ToolDetailParams selects one tool entry's full body in a live session's
// transcript. AgentID selects a subagent trace; ToolID is the entry's toolId.
type ToolDetailParams struct {
	SessionID string `json:"session_id"`
	AgentID   string `json:"agent_id,omitempty"`
	ToolID    string `json:"tool_id"`
}

// HistoryToolDetailParams is the history counterpart of ToolDetailParams,
// addressed by node-local path.
type HistoryToolDetailParams struct {
	NodeID         string `json:"node_id,omitempty"`
	Agent          string `json:"agent,omitempty"` // owning agent; selects the adapter
	TranscriptPath string `json:"transcript_path"`
	AgentID        string `json:"agent_id,omitempty"`
	ToolID         string `json:"tool_id"`
}

// ToolDetail is one tool entry's heavy body, fetched on demand. The json tags
// match the Entry fields so clients can fill a cached entry in place.
type ToolDetail struct {
	ToolInput     string `json:"toolInput,omitempty"`
	Result        string `json:"result,omitempty"`
	ResultIsError bool   `json:"resultIsError,omitempty"`
}

// CaptureResult is the rendered screen of a session's tmux pane.
type CaptureResult struct {
	Screen string `json:"screen"`
}

// InputParams sends text to a session. Submit appends an Enter. Prepare first
// normalizes the pane for input (exit copy mode; leave vim mode in insert) — set
// for discrete composer sends, not live key streaming.
type InputParams struct {
	SessionID string `json:"session_id"`
	Text      string `json:"text"`
	Submit    bool   `json:"submit"`
	Prepare   bool   `json:"prepare"`
	// Attachments are ids from file.upload, attached to the prompt in order.
	Attachments []string `json:"attachments,omitempty"`
	// InputSeq, when non-zero, numbers the input among the link session's
	// sessions.input and sessions.key for the session, which the node
	// starts in that order (see input_seq in docs/protocol.md).
	InputSeq uint64 `json:"input_seq,omitempty"`
}

// InputResult is the result of sessions.input.
type InputResult struct {
	Warning string `json:"warning,omitempty"`
}

// FileUploadParams uploads a file for a session, to attach to a later prompt.
type FileUploadParams struct {
	SessionID string `json:"session_id" cbor:"session_id"`
	Data      []byte `json:"data"`
}

// FileUploadResult identifies an uploaded file in InputParams.Attachments.
type FileUploadResult struct {
	ID string `json:"id"`
}

// KeyParams sends one or more named keys (e.g. "Escape", "C-c", "Enter").
type KeyParams struct {
	SessionID string   `json:"session_id"`
	Keys      []string `json:"keys"`
	// InputSeq, when non-zero, numbers the input among the link session's
	// sessions.input and sessions.key for the session, which the node
	// starts in that order (see input_seq in docs/protocol.md).
	InputSeq uint64 `json:"input_seq,omitempty"`
}

// RespondParams answers a pending interaction (see session.Interaction). Preferred
// path: a parked PermissionRequest hook turns this into the hook's decision JSON
// (Behavior, Reason, Answers). Without a parked hook it falls back to pane
// keystrokes (Kind/OptionIndex/Text).
type RespondParams struct {
	SessionID string `json:"session_id"`

	// Structured hook decision (PermissionRequest path).
	Behavior string         `json:"behavior,omitempty"` // "allow" | "deny"
	Reason   string         `json:"reason,omitempty"`   // deny message
	Answers  map[string]any `json:"answers,omitempty"`  // AskUserQuestion: question -> label|[label]|text
	// QuestionAction is a non-answer action on an AskUserQuestion prompt.
	// "" = normal answer submit; "chat" = reject with a clarify request;
	// "cancel" = reject the tool the way native Claude Code cancel does.
	QuestionAction string `json:"question_action,omitempty"`
	// Notes carries a free-text note per question (question text -> note) for
	// questions with AllowNotes. Adapters without note support ignore it.
	Notes map[string]string `json:"notes,omitempty"`
	// SetMode, on an allow decision (e.g. ExitPlanMode approval), switches the
	// session's permission mode: "acceptEdits" | "default" | "auto".
	SetMode string `json:"set_mode,omitempty"`
	// OptionValue echoes a server-built DecisionOption.Value. Node maps it:
	// "deny" → deny; "allow" → plain allow; any other → allow + setMode <value>.
	OptionValue string `json:"option_value,omitempty"`
	// RequestID echoes Interaction.RequestID so the answer reaches the request the
	// user saw, not one that replaced it.
	RequestID string `json:"request_id,omitempty"`

	// Keystroke fallback (no parked hook / idle).
	Kind        string `json:"kind,omitempty"`
	OptionIndex int    `json:"option_index,omitempty"`
	Text        string `json:"text,omitempty"`
}

// HookResult is the node's reply to a hook.event call. Output is the
// hookSpecificOutput JSON `argus hook` prints to stdout (blocking PermissionRequest path).
type HookResult struct {
	Output string `json:"output,omitempty"`
}

// RouteHeader is the cleartext routing metadata a blind gateway reads to relay a
// frame between a client and a node. It appears only on relayed (gateway) links;
// the local unix-socket path leaves it nil and uses Params/Result directly.
type RouteHeader struct {
	ChanID string `json:"chan_id"`           // client<->node E2E channel; the routing key
	NodeID string `json:"node_id,omitempty"` // target node (set on the channel-open request)
	SubID  string `json:"sub_id,omitempty"`  // streaming handle; the client demuxes on it
	TermID string `json:"term_id,omitempty"` // terminal handle; the client demuxes on it
	// Seq numbers a session notification so a resumed link replays only what the
	// client missed. When set, the sealed plaintext starts with the same value as
	// an 8-byte big-endian prefix, so the gateway cannot alter it unnoticed.
	Seq uint64 `json:"seq,omitempty"`
}

// message is the unified JSON-RPC envelope. A request has Method and ID; a
// notification has Method and no ID; a response has ID and Result/Error. On a
// relayed (gateway) link, Route carries cleartext routing and Body carries the
// sealed payload; Params/Result/Error are used only on the local unix-socket path.
type message struct {
	JSONRPC string           `json:"jsonrpc"`
	ID      *json.RawMessage `json:"id,omitempty"`
	Method  string           `json:"method,omitempty"`
	Route   *RouteHeader     `json:"route,omitempty"`
	Body    json.RawMessage  `json:"body,omitempty"`
	Params  json.RawMessage  `json:"params,omitempty"`
	Result  json.RawMessage  `json:"result,omitempty"`
	Error   *RPCError        `json:"error,omitempty"`
	// Seq numbers a notification on a plain (non-relayed) link.
	Seq uint64 `json:"seq,omitempty"`

	// enc is the frame encoding; when CBOR, Params and Result hold CBOR bytes.
	enc Encoding
}

func (m *message) isRequest() bool      { return m.Method != "" && m.ID != nil }
func (m *message) isNotification() bool { return m.Method != "" && m.ID == nil }
func (m *message) isRelay() bool        { return m.Route != nil }

// Decode unmarshals JSON-RPC params into T, centralizing the decode-and-check
// boilerplate shared by node and gateway handlers. Empty params yield the zero value
// (handlers validate required fields themselves).
func Decode[T any](params json.RawMessage) (T, error) {
	var v T
	if len(params) == 0 {
		return v, nil
	}
	err := json.Unmarshal(params, &v)
	return v, err
}

// RPCError is a JSON-RPC error object.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string { return e.Message }

// SessionKillResult lists the outward IDs of the sessions killed, the session
// and its local descendants, and the descendants on other nodes that could not
// be reached or killed.
type SessionKillResult struct {
	Killed    []string `json:"killed,omitempty"`
	NotKilled []string `json:"not_killed,omitempty"`
}

// Standard JSON-RPC error codes used by argus.
const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternalError  = -32603
)

// Application-defined error codes (outside the JSON-RPC reserved range).
const (
	// CodePushGone marks a push.test or push.register against a permanently dead
	// target (404/410). The node has marked it gone; the client must fetch a fresh
	// endpoint, since the node refuses to re-register the dead one.
	CodePushGone = 410
	// CodeUnknownSession marks a call whose target session the node does not hold.
	CodeUnknownSession = 4404
	// CodeNoCaller marks an orch call from a process that is not inside an
	// argus agent session.
	CodeNoCaller = 4401
	// CodeNotReady marks a call that came before the node finished its startup
	// discovery, so a missing target can still appear. The caller retries.
	CodeNotReady = 4503
	// CodePushRejected marks a node-to-node push that the receiver refuses
	// for good, for example a bad sender or a malformed message. The sender
	// drops it. Every other error reply is transient, and the sender retries.
	CodePushRejected = 4422
	// CodeUnknownUpload marks a sessions.input whose attachment id is not a
	// pending upload. The client can upload the images again and retry.
	CodeUnknownUpload = 4040
)

// TranscriptSubscribeParams opens a subscription. AgentID selects a subagent
// trace. HaveEntries is the client's cached entry count, for a minimal catch-up.
type TranscriptSubscribeParams struct {
	SubID       string `json:"sub_id"`
	SessionID   string `json:"session_id"`
	AgentID     string `json:"agent_id,omitempty"`
	HaveEntries int    `json:"have_entries"`
}

// TranscriptUnsubscribeParams closes the subscription identified by SubID.
type TranscriptUnsubscribeParams struct {
	SubID string `json:"sub_id"`
}

// TranscriptDelta is both the subscribe result (initial catch-up) and the push
// payload. The client truncates its cached entries to FromIndex, then appends
// Entries. Queue, when present, replaces the client's queued prompts; absent,
// they are unchanged.
type TranscriptDelta struct {
	SubID     string                     `json:"sub_id"`
	FromIndex int                        `json:"from_index"`
	Entries   []transcript.Entry         `json:"entries"`
	Queue     *[]transcript.QueuedPrompt `json:"queue,omitempty"`
}

// TerminalOpenParams opens a terminal session with the given dimensions.
type TerminalOpenParams struct {
	TermID    string `json:"term_id"`
	SessionID string `json:"session_id"`
	Cols      int    `json:"cols"`
	Rows      int    `json:"rows"`
	// ClientPane is the caller's own tmux pane ($TMUX_PANE) or Rex block
	// ($REX_BLOCK) when co-located on the node; empty otherwise (e.g. the mobile
	// app). On tmux, the node uses it to refuse an open that would share the
	// agent pane's window. On tmux and Rex, the node uses it to refuse to show
	// the terminal that holds the caller.
	ClientPane string `json:"client_pane,omitempty"`
	// TerminalID names a persistent terminal to attach instead of a session.
	TerminalID string `json:"terminal_id,omitempty"`
}

// TerminalOutput is server→client output from a terminal session (base64 in JSON, raw in CBOR).
type TerminalOutput struct {
	TermID string `json:"term_id"`
	Data   []byte `json:"data"`
}

// TerminalExited notifies the client that a terminal attach ended. Reason tells
// the client why so it can show a fitting message (see the TermExited* consts).
type TerminalExited struct {
	TermID string `json:"term_id"`
	// Reason is why the attach ended; empty is treated as TermExitedProcess.
	Reason string `json:"reason,omitempty"`
}

// Reasons carried by TerminalExited.Reason.
const (
	// TermExitedProcess: the PTY ended on its own (process exited / mirror died).
	TermExitedProcess = "exited"
	// TermExitedEvicted: booted because the same session was opened elsewhere
	// (single-viewer enforcement; last opener wins).
	TermExitedEvicted = "evicted"
	// TermExitedDetached: the client lost the node, so the attach is gone.
	// Clients synthesize it; nodes never send it.
	TermExitedDetached = "detached"
)

// InputMethods carry a user's input, which a node applies in the order it
// was sent when numbered with input_seq.
var InputMethods = map[string]bool{
	MethodTerminalInput: true,
	MethodSessionInput:  true,
	MethodSessionKey:    true,
}

// TerminalInputParams sends input data to a terminal session.
type TerminalInputParams struct {
	TermID string `json:"term_id"`
	Data   []byte `json:"data"`
	// InputSeq, when non-zero, numbers the input among the link session's
	// input for the terminal, which the node starts in that order (see
	// input_seq in docs/protocol.md).
	InputSeq uint64 `json:"input_seq,omitempty"`
}

// TerminalResizeParams resizes a terminal session.
type TerminalResizeParams struct {
	TermID string `json:"term_id"`
	Cols   int    `json:"cols"`
	Rows   int    `json:"rows"`
}

// TerminalCloseParams closes a terminal session.
type TerminalCloseParams struct {
	TermID string `json:"term_id"`
	// LastInputSeq, when non-zero, is the input_seq of the last
	// terminal.input sent for the terminal; the node closes it once that
	// input has finished (see input_seq in docs/protocol.md).
	LastInputSeq uint64 `json:"last_input_seq,omitempty"`
}

// Terminal is a persistent shell on a node: one window of its terminal tmux
// session. ID is the tmux window id.
type Terminal struct {
	ID       string `json:"id"`
	Name     string `json:"name,omitempty"` // empty until renamed
	Cwd      string `json:"cwd"`            // the node user's home shows as ~
	Command  string `json:"command"`
	Attached bool   `json:"attached,omitempty"`
	// WorkspaceID is the workspace the terminal was created in, composited by
	// the aggregating client like session.workspace_id.
	WorkspaceID string `json:"workspace_id,omitempty"`
	// Set only by the aggregating client, not the node.
	NodeID    string `json:"node_id,omitempty"`
	NodeLabel string `json:"node_label,omitempty"`
}

// TerminalListResult is one node's terminals (node-local; ids not composited).
// FailedNodes is set only by a client merge: nodes whose list failed.
type TerminalListResult struct {
	Terminals   []Terminal `json:"terminals"`
	FailedNodes []string   `json:"failed_nodes,omitempty"`
}

// TerminalChanged is empty from a node; a gateway client sets NodeID.
type TerminalChanged struct {
	NodeID string `json:"node_id,omitempty"`
}

// SortTerminalsByNode orders terminals by node, keeping each node's own order.
func SortTerminalsByNode(ts []Terminal) {
	sort.SliceStable(ts, func(i, j int) bool {
		a, b := ts[i], ts[j]
		if a.NodeLabel != b.NodeLabel {
			return a.NodeLabel < b.NodeLabel
		}
		return a.NodeID < b.NodeID
	})
}

// TerminalCreateParams opens the terminal in $HOME, or in the directory of the
// node-local WorkspaceID, which the terminal then belongs to.
type TerminalCreateParams struct {
	NodeID      string `json:"node_id,omitempty"`
	WorkspaceID string `json:"workspace_id,omitempty"`
}

type TerminalRef struct {
	TerminalID string `json:"terminal_id"`
}

type TerminalRenameParams struct {
	TerminalID string `json:"terminal_id"`
	Name       string `json:"name"`
}

type RelayOpenParams struct {
	NodeID string `json:"node_id"`
}

type RelayOpenResult struct {
	ChanID string `json:"chan_id"`
}

// RelayCloseParams tears down an E2E channel the client owns.
type RelayCloseParams struct {
	ChanID string `json:"chan_id"`
}

// RelayPeerOpenedParams names the node that opened ChanID to the receiving node.
type RelayPeerOpenedParams struct {
	ChanID   string `json:"chan_id"`
	FromNode string `json:"from_node"`
}

// TrustLogSyncParams states what the caller holds. Known lists the hash of every
// entry it retains — adopted chain and rejected branches alike — so the gateway
// computes the delta by set subtraction and never infers ancestry from a head.
// Truncated reports that Known was capped and is partial: the caller will receive
// entries it already holds, which dedupe, and the gateway must not treat a
// truncated offer as disjoint.
type TrustLogSyncParams struct {
	Known     [][]byte `json:"known,omitempty"`
	Truncated bool     `json:"truncated,omitempty"`
}

// TrustLogSyncResult answers a trustlog.sync. Entries holds every retained entry
// the caller does not hold, as individually marshalled trustlog.MarshalEntry
// bytes, ordered parents before children; the gateway computes this by set
// subtraction over the caller's Known offer. Want names hashes in the caller's
// Known that the gateway does not hold; a node answers it with trustlog.push,
// a client ignores it — clients are supplicants and must not publish trust state.
// Disjoint reports that a non-empty, untruncated Known shared no entry with
// the gateway's store — the caller is almost certainly following a different
// trust root. Advisory only: the entries are still returned, because a client
// discovering the network's genesis and a device detecting supersession both
// need them.
type TrustLogSyncResult struct {
	Entries  [][]byte `json:"entries,omitempty"`
	Want     [][]byte `json:"want,omitempty"`
	Disjoint bool     `json:"disjoint,omitempty"`
}

// TrustLogPushParams carries individually marshalled entries a node is publishing
// to the gateway, ordered parents before children.
type TrustLogPushParams struct {
	Entries [][]byte `json:"entries,omitempty"`
}

// TrustLogChangedParams is the payload of a MethodTrustLogChanged notification.
// Heads are the gateway's head hashes after the change. A receiver that already
// holds every one of them has nothing to fetch and can skip the sync entirely.
type TrustLogChangedParams struct {
	Heads [][]byte `json:"heads,omitempty"`
}

// NodeDescriptor is one node in the gateway's roster (nodes.list / node.event). It
// carries the node's Noise static public key so an E2E client can open a channel
// (Noise IK precondition), and the online flag the gateway derives from socket +
// grace state.
type NodeDescriptor struct {
	ID             string           `json:"id"`
	Label          string           `json:"label"`
	Version        string           `json:"version"`
	Capabilities   NodeCapabilities `json:"capabilities"`
	IdentityPubKey string           `json:"identity_pubkey,omitempty"`
	// SignerPubKey is served by the untrusted gateway roster and is therefore
	// gateway-forgeable. Use it for discovery only (e.g. picking a signer to add).
	// Any trust or enforcement decision must read the signer key from the
	// authenticated node.identify reply, never from this roster copy.
	SignerPubKey string `json:"signer_pubkey,omitempty"`
	Online       bool   `json:"online"`
	// LockDisabled reports that the node turned off locked-mode enforcement for
	// itself (`argus lock local-disable`), so it accepts channels from any device.
	// Gateway-forgeable: a hint for which nodes to try, never a trust decision.
	LockDisabled bool `json:"lock_disabled,omitempty"`
	// P2PEndpoints are direct URLs the node accepts clients on. Gateway-forgeable:
	// a hint for where to dial; the Noise handshake still authenticates the node.
	P2PEndpoints []string `json:"p2p_endpoints,omitempty"`
}

// DisplayName names n for people: its label, or its id without one.
func (n NodeDescriptor) DisplayName() string {
	if n.Label != "" {
		return n.Label
	}
	return n.ID
}

type NodesListResult struct {
	Nodes []NodeDescriptor `json:"nodes"`
}

// NodeEvent transitions on the roster stream (node.event).
const (
	NodeEventAdded        = "added"
	NodeEventOnline       = "online"
	NodeEventOffline      = "offline"
	NodeEventRemoved      = "removed"
	NodeEventUpdated      = "updated"       // an online node's descriptor changed on the same uplink (node.update)
	NodeEventTrustChanged = "trust-changed" // gateway→client: trust log changed; client should pull promptly
)

// NodeEvent is one roster change streamed to a client.
type NodeEvent struct {
	Type string         `json:"type"` // added | online | offline | removed | updated | trust-changed
	Node NodeDescriptor `json:"node"`
}

// LockInitParams enables locked mode. Signers lists Ed25519 signer pubkeys (this
// node's own key must be included explicitly). Devices lists Curve25519 identity
// pubkeys to authorize in the genesis.
type LockInitParams struct {
	Signers         [][]byte `json:"signers,omitempty"`
	Devices         [][]byte `json:"devices,omitempty"`
	GenDisablements int      `json:"gen_disablements,omitempty"`
}

// LockInitResult reports the new genesis tip and the final signer count.
type LockInitResult struct {
	Tip                []byte   `json:"tip"`
	SignerCount        int      `json:"signer_count"`
	DisablementSecrets [][]byte `json:"disablement_secrets,omitempty"`
}

// LockDeviceParams identifies a device to authorize/revoke by its Curve25519
// identity pubkey.
type LockDeviceParams struct {
	Device []byte `json:"device"`
}

// LockDeviceResult reports the trust-log tip after the sign/revoke. Changed is
// false when the device was already in the target state (idempotent no-op).
type LockDeviceResult struct {
	Tip     []byte `json:"tip"`
	Changed bool   `json:"changed"`
}

// LockSignerParams identifies a signer to add/remove by its Ed25519 pubkey.
type LockSignerParams struct {
	Signer []byte `json:"signer"`
}

// LockDisableParams carries the raw disablement secret to consume.
type LockDisableParams struct {
	Secret []byte `json:"secret"`
}

// LockDisableResult reports the trust-log tip and disabled flag after lock.disable.
type LockDisableResult struct {
	Tip      []byte `json:"tip"`
	Disabled bool   `json:"disabled"`
}

// Revoked is the list of signer pubkeys to revoke (required, non-empty).
// Replaces is an optional list of replacement signer pubkeys added atomically.
// ForkFrom overrides the fork-point hash; nil = auto-select (parent of the revoked
// signer's earliest action, erasing it from the chain).
type LockRevokeSignerStartParams struct {
	Revoked  [][]byte `json:"revoked"`
	Replaces [][]byte `json:"replaces,omitempty"`
	ForkFrom []byte   `json:"fork_from,omitempty"`
}

type LockRevokeSignerBlobResult struct {
	Blob []byte `json:"blob"`
}

type LockRevokeSignerCosignParams struct {
	Blob []byte `json:"blob"`
}

type LockRevokeSignerFinishParams struct {
	Blob []byte `json:"blob"`
}

type LockRevokeSignerFinishResult struct {
	Tip []byte `json:"tip"`
}

// LockPinParams pins a node to a trust-log genesis hash.
type LockPinParams struct {
	Genesis []byte `json:"genesis"`
}

// LockLogEntry summarises one entry in the trust-log chain, as returned by lock.log.
type LockLogEntry struct {
	Index       int      `json:"index"`
	Kind        string   `json:"kind"`                   // genesis|add-signer|remove-signer|authorize-device|revoke-device|revoke-signer|disable
	Hash        []byte   `json:"hash,omitempty"`         // this entry's chain hash; entry 0's is the genesis
	Target      []byte   `json:"target,omitempty"`       // single-key entries: the target pubkey
	Signers     [][]byte `json:"signers,omitempty"`      // genesis: initial signer set
	Revoked     [][]byte `json:"revoked,omitempty"`      // revoke-signer: revoked signer pubkeys
	Replaces    [][]byte `json:"replaces,omitempty"`     // revoke-signer: replacement signer pubkeys
	CoSignCount int      `json:"cosign_count,omitempty"` // revoke-signer: number of co-signs
}

// LockLogResult is the reply to lock.log.
type LockLogResult struct {
	Entries []LockLogEntry `json:"entries"`
	Tip     []byte         `json:"tip,omitempty"`
	Signers [][]byte       `json:"signers,omitempty"` // current trusted signer set (for fingerprint computation)
}

// LockStatusResult is the audit view of a node's locked state.
type LockStatusResult struct {
	Enabled     bool     `json:"enabled"`
	Tip         []byte   `json:"tip,omitempty"`
	Signers     [][]byte `json:"signers,omitempty"`
	DeviceCount int      `json:"device_count"`
	// Devices is the authorized set. A non-zero DeviceCount with no Devices means the
	// running daemon predates this field — upgraded binary, not yet restarted.
	Devices        [][]byte `json:"devices,omitempty"`
	Length         int      `json:"length,omitempty"`
	SignerTrusted  bool     `json:"signer_trusted"`
	Authorized     bool     `json:"authorized"`
	SignerPubKey   []byte   `json:"signer_pubkey,omitempty"`
	IdentityPubKey []byte   `json:"identity_pubkey,omitempty"`
	Disabled       bool     `json:"disabled,omitempty"`
	LocalDisabled  bool     `json:"local_disabled,omitempty"`
	Pinned         bool     `json:"pinned,omitempty"`
	PinGenesis     []byte   `json:"pin_genesis,omitempty"`  // this device's own pin
	SeenGenesis    []byte   `json:"seen_genesis,omitempty"` // genesis observed by a tripped quarantine gate
	PinSource      string   `json:"pin_source,omitempty"`   // "config" or "file"
	Quarantined    bool     `json:"quarantined,omitempty"`
}
