package tui

import (
	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/transcript"
)

type notificationMsg api.Notification

// connStateMsg reports a connection-state transition from the reconnecting client.
type connStateMsg struct{ connected bool }

// linksChangedMsg reports that a node's link changed.
type linksChangedMsg struct{}

// sessionsReplacedMsg carries an authoritative session list for a post-reconnect resync.
type sessionsReplacedMsg []session.Session

// resyncedMsg is the reply to resync gen. Only the last resync's reply is
// applied: an older one can miss a node that joined since.
type resyncedMsg struct {
	gen      int
	sessions sessionsReplacedMsg
}

// sessionsRefreshedMsg says a sessions.refresh call returned.
type sessionsRefreshedMsg struct{}
type transcriptMsg struct {
	id      string
	subID   string // the failed subscription, on a subscribe error
	entries []transcript.Entry
	err     error
}
type histProjectsMsg struct {
	projects []session.HistoryProject
	err      error
}

type projectsTreeMsg struct {
	tree []api.ProjectNode
	seq  int
	err  error
}

// projectsActionMsg is a management action's result; verb labels it on the
// flash line.
type projectsActionMsg struct {
	verb    string
	ok      string // flash on success; defaults to "<verb> done"
	removed string // workspace whose remove finished, ok or not
	// reloadChanges drops the Changes list so it re-fetches against the new
	// target (set target).
	reloadChanges bool
	err           error
}

type changedFilesMsg struct {
	ws      string
	against string
	gen     int
	files   []api.ChangedFile
	err     error
}

// changesCountMsg is the count of workspace ws's uncommitted changed files.
type changesCountMsg struct {
	ws  string
	gen int
	n   int
	err error
}

// tasksMsg is session sessionID's task list.
type tasksMsg struct {
	sessionID string
	gen       int
	tasks     []api.Task
	err       error
}

type wsDiffMsg struct {
	ws, path, diff string
	against, rev   string
	notShown       bool
	err            error
}

type commitsMsg struct {
	ws      string
	gen     int
	commits []api.Commit
	err     error
}

type commitFilesMsg struct {
	ws, sha string
	files   []api.ChangedFile
	err     error
}

type listDirMsg struct {
	ws, dir string
	entries []api.DirEntry
	err     error
}

type readFileMsg struct {
	ws, path, content string
	notShown          bool
	err               error
}
type histSessionsMsg struct {
	nodeID     string
	projectDir string
	offset     int
	page       session.HistorySessionPage
	err        error
}
type histTranscriptMsg struct {
	addr    histAddr
	entries []transcript.Entry
	err     error
	refresh bool // a refresh of a shown transcript: keep the view
}

// addProjectNodesMsg carries the server.info reply for a pending "add project"
// action.
type addProjectNodesMsg struct{ nodes []api.NodeInfo }

type projectAddedMsg struct {
	projectID, name string
	err             error
}

// spawnNodesMsg carries the server.info reply for a pending "new session" action.
type spawnNodesMsg struct {
	nodes    []api.NodeInfo
	projects []session.HistoryProject
	err      error
}

// nodeID identifies the probed node so a stale reply (node changed under a slow
// probe) can be discarded.
type spawnAgentsMsg struct {
	nodeID string
	agents []api.AgentInfo
	err    error
}

type spawnModelsMsg struct {
	nodeID string
	agent  string
	models []api.ModelInfo
	err    error
}

// dirsDueMsg ends the debounce of the path edit numbered seq.
type dirsDueMsg struct{ seq int }

type dirsMsg struct {
	nodeID string
	path   string
	res    api.HostCompleteDirResult
	err    error
}

// Successful spawns surface via registry events; only the error is acted on.
type spawnResultMsg struct{ err error }

type killResultMsg struct{ err error }

// sessionRenameResultMsg is a session.rename result; the renamed card arrives
// as a registry event.
type sessionRenameResultMsg struct {
	name    string
	applied bool
	err     error
}

// terminalsMsg is one load of every node's terminals and the node list.
type terminalsMsg struct {
	list   []api.Terminal
	failed []string
	nodes  []api.NodeInfo
	err    error
}

type hostInfoMsg struct {
	nodeID string
	info   api.HostInfo
	err    error
}

type hostTickMsg struct {
	nodeID string
	gen    int
}

// promptCompleteMsg is the agent's menu items for trigger; seq tells a
// superseded fetch.
type promptCompleteMsg struct {
	id      string
	trigger byte
	seq     int
	items   []api.PromptCompletion
	err     error
}

// inputSentMsg reports a sent input; id, text and images let a failure restore
// the draft. warning is a send the node could not confirm.
type inputSentMsg struct {
	err      error
	id, text string
	warning  string
	images   []draftImage
}

// clipImageMsg is the clipboard read for image n of session's draft.
type clipImageMsg struct {
	session string
	n       int
	data    []byte
	err     error
	text    string // the clipboard text, when it held no image
}

// clipTextMsg is a clipboard text read for session's input.
type clipTextMsg struct {
	session string
	text    string
	err     error
}

// uploadDoneMsg is the upload of image n of session's draft.
type uploadDoneMsg struct {
	session string
	n       int
	id      string
	err     error
}

type respondResultMsg struct{ err error }

type hostWakelockMsg struct {
	nodeID   string
	wakelock api.HostWakelock
	err      error
}

// terminalActionMsg is a terminal create, rename, or kill result; created is the
// new terminal, which opens.
type terminalActionMsg struct {
	verb    string
	created *api.Terminal
	err     error
}

// resumeResultMsg carries the result of a resume; on success the resumed
// session's transcript view is entered.
type resumeResultMsg struct {
	sessionID string
	err       error
}
type logTickMsg struct{}  // managed-server logs changed; wake the render loop
type spinTickMsg struct{} // list spinner animation frame
type syncDueMsg struct{}  // a catch-up may have run long enough to show syncing

// toolDetailMsg carries an on-demand tool-body fetch (sessions.toolDetail),
// keyed by the tool_use id so it can be filed into the toolBodies cache.
type toolDetailMsg struct {
	owner  transcriptOwner
	toolID string
	detail api.ToolDetail
	err    error
}

// transcriptDeltaMsg carries a subscription catch-up (initial) or a live push.
type transcriptDeltaMsg struct {
	ref     subRef
	delta   api.TranscriptDelta
	initial bool
}

// transcriptPrefetchMsg carries a session's catch-up fetched with no view open.
// have is the cached entry count the catch-up was requested against.
type transcriptPrefetchMsg struct {
	ref   subRef
	have  int
	delta api.TranscriptDelta
	err   error
}

// diskSaveDueMsg fires a debounced transcript save; gen drops all but the latest.
type diskSaveDueMsg struct {
	ref subRef
	gen int
}

type branchesMsg struct {
	projectID string
	branches  []api.BranchInfo
	err       error
}

type prsMsg struct {
	projectID string
	prs       []api.PRInfo
	truncated bool
	err       error
}

type issuesMsg struct {
	projectID string
	issues    []api.IssueInfo
	truncated bool
	err       error
}

// removeConfirmedMsg is the answer of the remove-workspace popup: remove
// workspace wsID, with force for uncommitted changes.
type removeConfirmedMsg struct {
	wsID  string
	force bool
}

type createDoneMsg struct {
	res    api.WorkspaceCreateResult
	source string
	seq    int // createPicker.seq of the picker that sent it
	err    error
}

type setupLogMsg struct {
	ws, output string
	err        error
}

type setupLogTickMsg struct {
	ws   string
	tick int // fileComp.tick when it was set
}
