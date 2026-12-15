package tui

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	lipgloss "charm.land/lipgloss/v2"
	xansi "github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/transcript"
)

// singleModel is a single-session TUI on s1, wide enough for both sidebars.
func singleModel() model {
	m := sessionModel(nil)
	m.single = "s1"
	m.width, m.height = 160, 30
	m.left.hidden, m.right.hidden = true, true // as openSingle sets them
	return m
}

func TestSingleHidesSidebars(t *testing.T) {
	m := singleModel()
	if m.sidebarVisible() || m.filesVisible() {
		t.Fatal("single mode must hide both sidebars")
	}
	if l := m.layout(); l.left != 0 || l.right != 0 {
		t.Fatalf("layout = %+v, want no sidebars", l)
	}
}

func TestSingleIgnoresSidebarToggles(t *testing.T) {
	m := singleModel()
	for _, tok := range []string{"<Leader>o", "<Leader>e"} {
		m, _ = pressDefault(t, m, tok)
		if m.focused != mainPane || m.sidebarVisible() || m.filesVisible() {
			t.Fatalf("%s: focused=%v, want the main pane and no sidebars", tok, m.focused)
		}
	}
	cmds := m.focusCommands()
	for _, b := range []binding{projectsKeys.ToggleSidebar, projectsKeys.ToggleFiles} {
		if offersKey(cmds, b) {
			t.Errorf("single mode offers %s", b.name)
		}
	}
}

func TestSingleBackQuits(t *testing.T) {
	m := singleModel()
	_, cmd := upd(m, keyMsg("esc"))
	if !quits(cmd) {
		t.Fatal("back on the session should quit")
	}
}

func TestSingleBackInDetailDoesNotQuit(t *testing.T) {
	m := withTr(singleModel(), func(t *transcriptComp) { t.historyView = histDetail })
	m, cmd := upd(m, keyMsg("esc"))
	if quits(cmd) {
		t.Fatal("back in the detail view should close it, not quit")
	}
	if tr, _ := m.baseComp().(transcriptComp); tr.historyView == histDetail {
		t.Fatal("back should leave the detail view")
	}
}

func TestSingleDropsNavigationActions(t *testing.T) {
	cases := map[string]func(c *ctx){
		"home":         func(c *ctx) { c.home() },
		"openRow":      func(c *ctx) { c.openRow("x") },
		"goToRow":      func(c *ctx) { c.goToRow("x") },
		"openSession":  func(c *ctx) { c.openSession("s2") },
		"leaveSession": func(c *ctx) { c.leaveSession("") },
		"focusTree":    func(c *ctx) { c.focusTree() },
	}
	for name, act := range cases {
		m := singleModel()
		m.sessions["s2"] = session.Session{ID: "s2"}
		c := &ctx{m: &m}
		act(c)
		m.apply(c)
		if viewOf(m) != viewSession || m.liveSessionID() != "s1" || m.focused == leftSidebar {
			t.Errorf("%s: view=%v live=%q focused=%v, want s1's session view", name, viewOf(m), m.liveSessionID(), m.focused)
		}
	}
}

func TestSingleAllowsReopeningItsSession(t *testing.T) {
	m := singleModel()
	c := &ctx{m: &m}
	c.openSession("s1")
	m.apply(c)
	if viewOf(m) != viewSession || m.liveSessionID() != "s1" {
		t.Fatalf("view=%v live=%q, want s1's session view", viewOf(m), m.liveSessionID())
	}
}

func TestSingleKeepsViewWhenSessionRemoved(t *testing.T) {
	m := singleModel()
	params, _ := json.Marshal(registry.Event{Type: registry.EventRemoved, Session: session.Session{ID: "s1"}})
	m, _ = upd(m, notificationMsg(api.Notification{Method: api.MethodSessionEvent, Params: params}))
	if viewOf(m) != viewSession || m.liveSessionID() != "s1" {
		t.Fatalf("view=%v live=%q, want s1's session view", viewOf(m), m.liveSessionID())
	}
}

func TestSingleHidesWorkspaceKey(t *testing.T) {
	m := singleModel()
	s := m.sessions["s1"]
	s.WorkspaceID = "w1"
	m.sessions["s1"] = s
	if offersKey(m.focusedComp().commands(&ctx{m: &m}), sessionKeys.Workspace) {
		t.Fatal("single mode offers the workspace key")
	}
	c := &ctx{m: &m}
	openSessionWorkspace(c)
	if len(c.actions) > 0 {
		m.apply(c)
	}
	if viewOf(m) != viewSession {
		t.Fatalf("view=%v, want the session view", viewOf(m))
	}
}

func TestSingleHidesChangesChip(t *testing.T) {
	m := chipModel(2, nil, nil)
	m.single = "s1"
	for _, c := range m.sessionChips() {
		if c.kind == chipChanges {
			t.Fatalf("single mode cannot open the workspace, so it should not show %q", c.label)
		}
	}
}

func TestSinglePaletteOnlyCommands(t *testing.T) {
	modes := paletteModes(true)
	if len(modes) != 1 {
		t.Fatalf("modes = %+v, want one mode", modes)
	}
	for _, typed := range []string{"quit", ">quit"} {
		if i, q := modeFor(modes, typed); i != 0 || q != "quit" {
			t.Errorf("modeFor(%q) = %d %q, want 0 \"quit\"", typed, i, q)
		}
	}
	if _, ok := modes[0].sources[0].(commandsSource); !ok {
		t.Fatal("want commandsSource")
	}
	if len(paletteModes(false)) != 2 {
		t.Fatal("the normal palette keeps both modes")
	}
}

func TestSingleHidesSettingsAndUpgradeKeys(t *testing.T) {
	m := singleModel()
	cmds := m.focusCommands()
	for _, b := range []binding{settingsKeys.Open, upgradeKeys.Node, upgradeKeys.Gateway} {
		if slices.ContainsFunc(cmds, func(o binding) bool { return o.name == b.name }) {
			t.Errorf("single mode offers %s", b.name)
		}
	}
}

// scrolledSingle has the transcript's own header scrolled out, so the top bar
// names the session.
func scrolledSingle() model {
	var es []transcript.Entry
	for i := range 40 {
		es = append(es, transcript.Entry{ID: fmt.Sprintf("u%d", i), Kind: transcript.EntryUser, Text: "x"})
	}
	m := withEntries(singleModel(), es)
	return withTr(m, func(t *transcriptComp) { t.transcript.scroll = 10 })
}

func singleTitle(t *testing.T, m model) string {
	t.Helper()
	return xansi.Strip(m.frameTitle())
}

func TestSingleTitleHasNoBranding(t *testing.T) {
	m := scrolledSingle()
	title := singleTitle(t, m)
	if strings.Contains(title, "Argus") || strings.Contains(title, xansi.Strip(m.brandIcon())) {
		t.Fatalf("title %q has the argus branding", title)
	}
}

func TestSingleTitleShowsPaneTitle(t *testing.T) {
	m := scrolledSingle()
	header, _, _ := m.paneTitle()
	if header == "" {
		t.Fatal("the live session should have a pane title")
	}
	if title := singleTitle(t, m); !strings.Contains(title, xansi.Strip(header)) {
		t.Fatalf("title %q lacks the pane title %q", title, xansi.Strip(header))
	}
}

func TestSingleTitleDropsAttentionCounts(t *testing.T) {
	m := singleModel()
	m.sessions["s2"] = session.Session{ID: "s2", Status: session.StatusAwaitingInput,
		Interaction: &session.Interaction{Kind: session.InteractionPermission}}
	m.sessions["s3"] = session.Session{ID: "s3", Status: session.StatusAwaitingInput,
		Interaction: &session.Interaction{Kind: session.InteractionIdle}}
	if b, w := m.attentionCounts(); b+w == 0 {
		t.Fatal("the fixture should count sessions that need you")
	}
	if title := singleTitle(t, m); strings.Contains(title, "blocked") || strings.Contains(title, "waiting") {
		t.Fatalf("title %q has the fleet counts", title)
	}
}

func TestSingleTitleKeepsReconnecting(t *testing.T) {
	m := singleModel()
	m.reconnecting = true
	if title := singleTitle(t, m); !strings.Contains(title, "reconnecting…") {
		t.Fatalf("title %q lacks reconnecting…", title)
	}
}

func TestSingleTitleTruncates(t *testing.T) {
	m := scrolledSingle()
	m.width = 40
	title := singleTitle(t, m)
	if w := lipgloss.Width(title); w > m.width-screenMargin || strings.TrimSpace(title) == "" {
		t.Fatalf("title %q (%d cells) should fit %d cells and show the pane title", title, w, m.width-screenMargin)
	}
}

func TestOpenSingleOpensTheSession(t *testing.T) {
	s := session.Session{ID: "s1", Agent: "claude", AgentSessionID: "u1"}
	m := newModel(&recordingClient{}, nil)
	m.disk = newTranscriptDisk() // as setupLive sets it up before openSingle
	m, cmd := m.openSingle(s)
	if m.single != "s1" || m.liveSessionID() != "s1" || viewOf(m) != viewSession {
		t.Fatalf("single=%q live=%q view=%v, want s1's session view", m.single, m.liveSessionID(), viewOf(m))
	}
	if cmd == nil {
		t.Fatal("want the stream subscribe cmd")
	}
	if !m.left.hidden || !m.right.hidden {
		t.Fatal("openSingle must hide both sidebars")
	}
	if m.statePath != "" {
		t.Fatal("single mode must not save UI state")
	}
	if got := trOf(m).activeSub.key(); got != "u1" {
		t.Fatalf("stream key = %q, want the agent session id u1", got)
	}
	if m.singleKey != agentSessionKey(s) {
		t.Fatalf("singleKey = %q, want the session's key", m.singleKey)
	}
}

func TestSingleFollowsResumeIntoNewPane(t *testing.T) {
	m := singleModel()
	s := m.sessions["s1"]
	s.Agent, s.AgentSessionID = "claude", "u1"
	m, _ = upd(m, notificationMsg(sessionEventNote(registry.EventUpdated, s)))
	m, _ = upd(m, notificationMsg(sessionEventNote(registry.EventRemoved, session.Session{ID: "s1"})))
	m, _ = upd(m, notificationMsg(sessionEventNote(registry.EventAdded, session.Session{ID: "s9", Agent: "claude", AgentSessionID: "u1"})))
	if m.single != "s9" || m.liveSessionID() != "s9" || viewOf(m) != viewSession {
		t.Fatalf("single=%q live=%q view=%v, want the resumed s9", m.single, m.liveSessionID(), viewOf(m))
	}
}

func TestSingleIgnoresOtherAgentSessions(t *testing.T) {
	m := singleModel()
	s := m.sessions["s1"]
	s.Agent, s.AgentSessionID = "claude", "u1"
	m, _ = upd(m, notificationMsg(sessionEventNote(registry.EventUpdated, s)))
	for _, o := range []session.Session{
		{ID: "s8", Agent: "claude", AgentSessionID: "u2"},
		{ID: "s7", Agent: "codex", AgentSessionID: "u1"},
		{ID: "s6", Agent: "claude"},
	} {
		m, _ = upd(m, notificationMsg(sessionEventNote(registry.EventAdded, o)))
	}
	if m.single != "s1" || m.liveSessionID() != "s1" {
		t.Fatalf("single=%q live=%q, want s1", m.single, m.liveSessionID())
	}
}

// keyedSingle is singleModel with s1 known as claude session u1.
func keyedSingle() model {
	m := singleModel()
	s := m.sessions["s1"]
	s.Agent, s.AgentSessionID = "claude", "u1"
	m, _ = upd(m, notificationMsg(sessionEventNote(registry.EventUpdated, s)))
	return m
}

func TestSingleStaysWhileItsSessionIsLive(t *testing.T) {
	m := keyedSingle()
	for _, ev := range []notificationMsg{
		notificationMsg(sessionEventNote(registry.EventAdded, session.Session{ID: "s2", Agent: "claude", AgentSessionID: "u1"})),
		notificationMsg(sessionEventNote(registry.EventUpdated, m.sessions["s1"])),
	} {
		m, _ = upd(m, ev)
		if m.single != "s1" || m.liveSessionID() != "s1" {
			t.Fatalf("single=%q live=%q, want s1 while it runs", m.single, m.liveSessionID())
		}
	}
}

func TestSingleFollowsWhenAddedBeforeRemoved(t *testing.T) {
	m := keyedSingle()
	m, _ = upd(m, notificationMsg(sessionEventNote(registry.EventAdded, session.Session{ID: "s2", Agent: "claude", AgentSessionID: "u1"})))
	m, _ = upd(m, notificationMsg(sessionEventNote(registry.EventRemoved, session.Session{ID: "s1"})))
	if m.single != "s2" || m.liveSessionID() != "s2" {
		t.Fatalf("single=%q live=%q, want s2 once s1 is gone", m.single, m.liveSessionID())
	}
}

func TestSingleFollowsAfterResync(t *testing.T) {
	m := keyedSingle()
	m, _ = upd(m, sessionsReplacedMsg{{ID: "s9", Agent: "claude", AgentSessionID: "u1"}})
	if m.single != "s9" || m.liveSessionID() != "s9" {
		t.Fatalf("single=%q live=%q, want s9", m.single, m.liveSessionID())
	}
}

func TestSingleFollowKeepsTheDraft(t *testing.T) {
	m := keyedSingle()
	m.dock.reply.SetValue("half a thought")
	m, _ = upd(m, notificationMsg(sessionEventNote(registry.EventRemoved, session.Session{ID: "s1"})))
	m, _ = upd(m, notificationMsg(sessionEventNote(registry.EventAdded, session.Session{ID: "s9", Agent: "claude", AgentSessionID: "u1"})))
	if m.liveSessionID() != "s9" || m.dock.reply.Value() != "half a thought" {
		t.Fatalf("live=%q draft=%q, want s9 with the draft", m.liveSessionID(), m.dock.reply.Value())
	}
}

func TestSingleShowsOnlyItsSession(t *testing.T) {
	m := keyedSingle()
	for _, c := range []struct {
		s    session.Session
		want bool
	}{
		{session.Session{ID: "s1"}, true},
		{session.Session{ID: "s9", Agent: "claude", AgentSessionID: "u1"}, true}, // a resume of s1
		{session.Session{ID: "s8", Agent: "claude", AgentSessionID: "u2"}, false},
		{session.Session{ID: "s7"}, false},
	} {
		if got := m.showsSession(c.s); got != c.want {
			t.Errorf("showsSession(%s) = %v, want %v", c.s.ID, got, c.want)
		}
	}
	m.single = ""
	if !m.showsSession(session.Session{ID: "s7"}) {
		t.Error("the full TUI shows every session")
	}
}
