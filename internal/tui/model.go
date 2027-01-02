package tui

import (
	"encoding/json"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/glamour/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/bundle"
	"github.com/MunifTanjim/argus/internal/client"
	"github.com/MunifTanjim/argus/internal/config"
	"github.com/MunifTanjim/argus/internal/logbuf"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/transcript"
)

type cachedTranscript struct {
	entries []transcript.Entry
	queue   []transcript.QueuedPrompt
	// fromDisk marks entries restored from the disk cache, not yet synced by
	// the current subscription.
	fromDisk bool
	// resend marks entries that dropped events may have left wrong anywhere,
	// so the next subscribe asks the node for all of them. The next delta or
	// catch-up stored for the key clears it.
	resend bool
	// used orders the cache by recency for touchTranscript; higher is newer.
	used uint64
}

// toolBodyEntry caches one tool's on-demand-fetched body (see sessions.toolDetail).
// Transcript entries ship without ToolInput/Result; fetched per tool when visible.
// done marks a completed fetch so an empty body isn't retried or shown as loading.
type toolBodyEntry struct {
	toolInput     string
	result        string
	resultIsError bool
	loading       bool
	done          bool
}

// subRef identifies an active subscription and what it streams.
type subRef struct {
	subID     string
	sessionID string
	agentID   string // empty = session transcript
	// cacheKey is the AgentSessionID, which changes on /clear (new transcript file)
	// so pre-clear entries aren't reused. Falls back to sessionID before a hook sets it.
	cacheKey string
}

func (r subRef) key() string {
	base := r.cacheKey
	if base == "" {
		base = r.sessionID
	}
	if r.agentID != "" {
		return base + "/" + r.agentID
	}
	return base
}

// diskDirty marks a transcript with deltas not yet saved to disk.
type diskDirty struct {
	ref   subRef
	since time.Time // the first unsaved delta
}

type model struct {
	client        Client
	gatewayURL    string   // empty: client drives a local socket
	settings      Settings // nil: the settings screen is unavailable
	settingsSeq   int
	reconnectErr  error // the last failed client rebuild; nil after one succeeds
	rebuilding    bool
	rebuildQueued bool // a rebuild waits for the running one to end
	sessions      map[string]session.Session
	killCounts    map[string]killCountMsg // session id -> the count its kill prompt waits for
	changeCounts  map[string]int          // workspace id -> its uncommitted changed files, for the changes chip
	changeGens    map[string]int          // workspace id -> the last changes count fetch; older replies drop
	changeSeq     int                     // the last changes count generation, across workspaces
	tasks         map[string][]api.Task   // session id -> its task list, for the tasks chip
	taskGens      map[string]int          // session id -> the last tasks fetch; older replies drop
	order         []string                // session IDs, sorted for stable display
	statusFilters map[string][3]bool      // each scope (home, a workspace ID) shows only its selected status tiles; none selected shows all
	sessionFilter string                  // the session lists show only the sessions that match it
	groupBy       groupBy                 // the home sessions list's grouping dimension ("" is host)
	statePath     string                  // tui.json; empty: UI state is not saved (tests, viewer)
	terminals     []api.Terminal          // every node's terminals, from the last load
	terminalsErr  error
	terminalsDone bool                          // a terminal load has finished
	nodeInfo      []api.NodeInfo                // nodes and their capabilities, from the last load
	hosts         map[string]hostEntry          // node id -> last host.info reply
	nodeVias      map[string]string             // node id -> link it uses (gateway, tcp, ssh); absent: none
	linkFailures  map[string]client.LinkFailure // node id -> why it has no direct link
	terminalLoads *loadCoalescer                // coalesces terminal loads; nil runs each one
	hostGen       int
	screenShares  *screenShareBridges // the screen sharing bridges; shared with the event pump
	shareTicking  bool                // the link recheck tick of the bridges runs
	shareOpens    int                 // screen opens started; node.screen.view compares it
	width         int
	height        int
	reconnecting  bool            // connection dropped; the client is retrying
	dropResync    dropResyncState // the repair that dropped events wait for
	refreshes     int             // sessions.refresh calls in flight; the session lists show a hint
	resyncGen     int             // the last session resync; older replies drop
	viewer        bool            // offline viewer mode: opens directly in transcript view
	single        string          // single-session mode: the one live session shown; "" is the full TUI
	startCmd      tea.Cmd         // run once by Init: opens the single session's streams
	singleKey     string          // the single session's agent session key, once known (see followSingle)
	brand         int             // the title icon, an index into brandGlyphs

	redactMode   bool   // --redact: interactive redaction affordance in the viewer
	bundlePath   string // source .argus path (for the -redacted output name)
	redactSrcDir string // extracted cache dir to redact from

	main    backStack // the main pane's components; the last one shows
	focused container
	blurred bool // the terminal window lost focus: every pane draws as unfocused
	left    leftSidebarState
	right   rightSidebarState

	memory viewMemory

	transcriptCache map[string]cachedTranscript // cacheKey -> last-known entries (per TUI run)
	disk            *transcriptDisk             // nil: no disk cache
	diskGen         map[string]int              // cacheKey -> latest debounced save
	diskDirty       map[string]diskDirty        // cacheKey -> unsaved transcript
	syncSince       map[string]time.Time        // subID -> when its catch-up was requested
	prefetching     map[string]bool             // sessionID -> a transcript prefetch is in flight
	listScroll      map[string]int              // list key -> first line shown (see itemLines.scroll)
	render          renderCache
	palette         termPalette          // the terminal palette the theme was last set from
	profile         colorprofile.Profile // the terminal's color profile
	themeQuery      themeQuery           // the live re-query of the palette

	termKeyCh chan termKey // ordered keystroke queue drained by sendTermKeyLoop

	dock        dockComp
	completions map[string]map[byte][]api.PromptCompletion // session id -> trigger -> the agent's menu items

	flash string // transient list-view status (e.g. why a jump was refused)

	spin     int  // animation frame for the list's working-session spinner
	spinning bool // whether a spin tick is currently scheduled (avoids double-arming)

	showHelp   bool // the key help covers the screen
	helpScroll int  // the help's top row, when it is taller than the screen
	// helpFilter keeps the help rows that have it; helpInput edits it.
	helpFilter string
	helpInput  filterPrompt
	cmdHistory []string   // the command line's history for this run
	popups     popupStack // the open popups; the last one takes the keys
	hovered    string     // the key of the item the hover shows; "" when closed

	keys       *keymap     // resolved keymaps; nil in models built without withKeymaps
	lua        *luaRuntime // nil when there is no init.lua
	appearance appearance  // init.lua settings for how cards look and which palette the theme uses
	kittyKeys  bool        // the terminal reported the Kitty keyboard protocol
	mouse      bool        // the mouse is captured on every screen
	hits       *hitMap     // what the last frame drew that takes the mouse
	drag       dragTarget  // the divider that the mouse drags
	sel        selectDrag  // the press a text drag starts from

	groupSummary      config.GroupSummaryStyle // how a folded group reads: text or icons
	verboseTranscript bool                     // transcript groups of thinking/tool calls start expanded

	keyBuf    []tea.KeyPressMsg // keys of a pending sequence
	keyMatch  string            // id of the complete match inside keyBuf, "" when none
	keyMatchN int               // keys of keyBuf that keyMatch covers
	keyGen    int               // bumped on every wait; a keyTimeoutMsg from an older wait is stale

	logs *logbuf.Buffer // the managed server's log lines; nil without one
}

type transcriptState struct {
	entries     []transcript.Entry
	err         error
	cursor      int                 // selected display row index (see buildRows)
	scroll      int                 // top line offset into the rendered transcript
	detailStack []detailFrame       // deepest = active
	expanded    map[string]bool     // entry id -> expanded
	rows        map[rowRef]rowEntry // rendered row lines
	groups      map[string]bool     // group key -> expanded, overriding verboseTranscript
	visual      *selection          // visual-mode selection in the stream; nil outside visual mode
	follow      bool                // the stream stays at its tail (see syncFollow, pinFollowing)
	headerText  int                 // the stream header block's rows in the last layout (see streamHeaderRows)
	anchor      viewAnchor          // where the selected row was on screen (see holdSelection)
}

// renderCache is what the transcript and the dock draw markdown and code with.
type renderCache struct {
	mdRenderers map[int]*glamour.TermRenderer // markdown renderers, keyed by wrap width
	mdCache     map[string]string             // markdown cache, keyed by width+content
	jsonHL      *codeHighlighter              // JSON syntax highlighter for tool bodies
	jsHL        *codeHighlighter              // JavaScript highlighter for opencode execute
	codeCache   map[string]string             // highlighted file content, keyed by path+content
}

func newRenderCache() renderCache {
	return renderCache{
		mdRenderers: make(map[int]*glamour.TermRenderer),
		mdCache:     make(map[string]string),
		jsonHL:      newCodeHighlighter("json"),
		jsHL:        newCodeHighlighter("javascript"),
		codeCache:   make(map[string]string),
	}
}

// historyState is the open past-session transcript: its project and the
// address its reads go to.
type historyState struct {
	project     session.HistoryProject
	openSession session.HistorySession // retained for export metadata and resume
	// openNodeID/openPath/openAgent route per-tool detail fetches to the right adapter.
	openNodeID string
	openPath   string
	openAgent  string // owning agent of the open transcript, for read routing
}

func newModel(client Client, logs *logbuf.Buffer) model {
	return model{
		appearance:      defaultAppearance(),
		main:            backStack{homeComp{}},
		hits:            &hitMap{},
		client:          client,
		logs:            logs,
		termKeyCh:       make(chan termKey, termKeyBuf),
		sessions:        make(map[string]session.Session),
		hosts:           make(map[string]hostEntry),
		nodeVias:        make(map[string]string),
		screenShares:    newScreenShareBridges(),
		terminalLoads:   &loadCoalescer{},
		transcriptCache: make(map[string]cachedTranscript),
		diskGen:         make(map[string]int),
		diskDirty:       make(map[string]diskDirty),
		syncSince:       make(map[string]time.Time),
		prefetching:     make(map[string]bool),
		listScroll:      make(map[string]int),
		completions:     make(map[string]map[byte][]api.PromptCompletion),
		render:          newRenderCache(), // applyPalette replaces it at startup
		dock:            newDock(),
		left:            leftSidebarState{tree: newProjectTree()},
	}
}

// bare reports a TUI with no navigation around its one transcript: the
// offline viewer, or a single live session.
func (m *model) bare() bool { return m.viewer || m.single != "" }

func (m model) sessionInteraction() *session.Interaction {
	return m.sessions[m.liveSessionID()].Interaction
}

// liveSessionID is the session of the topmost live transcript on the main pane:
// the one the header, the dock, the right sidebar, and the attach act on. It is
// derived, not stored, so every pop restores it.
func (m *model) liveSessionID() string {
	if i := m.transcriptAt(isLive); i >= 0 {
		return m.main[i].(transcriptComp).sessionID
	}
	return ""
}

// liveAgent is the agent of the live session (see liveSessionID).
func (m model) liveAgent() string { return m.sessions[m.liveSessionID()].Agent }

func (m model) liveQueue() []transcript.QueuedPrompt {
	id := m.liveSessionID()
	if id == "" {
		return nil
	}
	return m.transcriptCache[m.cacheKeyFor(id)].queue
}

// interactionKey is a stable identity for a pending interaction: changes for a
// different prompt, stays equal across re-publishes of the same one.
func interactionKey(ix *session.Interaction) string {
	if ix == nil {
		return ""
	}
	b, _ := json.Marshal(ix) // content hash: same prompt → same key
	return string(b)
}

// redactState holds queued secrets plus input/confirm state for interactive redaction.
type redactState struct {
	literals    []string
	inputActive bool
	input       textinput.Model
	listActive  bool
	listCursor  int
	listReturn  bool // input was opened from the list (D); reopen it when the input closes
	pendingSave bool
	warnConfirm bool // prepare found un-scrubbable content; require an extra ack before saving
	report      *bundle.Report
	tempPath    string // staged bundle awaiting confirmation; renamed to outPath on save
	outPath     string // resolved sibling bundle path
}
