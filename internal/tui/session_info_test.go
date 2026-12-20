package tui

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
)

func TestInfoFields(t *testing.T) {
	s := session.Session{ID: "n1:s1", Status: session.StatusAwaitingInput, Agent: "claude", Cwd: "/home/u/argus",
		Tmux: session.TmuxLocation{SessionName: "argus", PaneID: "%3", Server: session.TmuxServerDefault}}
	agent, _ := agentLabel("claude")
	want := [][2]string{{"status", statusWord(s)}, {"agent", agent}, {"dir", "/home/u/argus"}, {"tmux", "argus · %3 · default"}, {"id", "n1:s1"}}
	got := infoFields(s)
	if len(got) != len(want) {
		t.Fatalf("infoFields = %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("row %d = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestInfoFieldsOutwardID(t *testing.T) {
	s := session.Session{ID: "n1:%3", Agent: "claude", AgentSessionID: "abc"}
	got := infoFields(s)
	if want := ([2]string{"id", "claude:abc"}); got[len(got)-1] != want {
		t.Errorf("id row = %q, want %q", got[len(got)-1], want)
	}
	s.AgentSessionID = ""
	got = infoFields(s)
	if want := ([2]string{"id", "n1:%3"}); got[len(got)-1] != want {
		t.Errorf("id row without an agent session id = %q, want %q", got[len(got)-1], want)
	}
}

func TestInfoFieldsDropEmpty(t *testing.T) {
	s := session.Session{ID: "n1:s1", Status: session.StatusIdle, Agent: "codex", Tmux: session.TmuxLocation{SessionName: "argus"}}
	for _, f := range infoFields(s) {
		if f[0] == "dir" || f[0] == "tmux" {
			t.Errorf("infoFields has %q = %q, want it left out", f[0], f[1])
		}
	}
}

func TestInfoStatusOfflineAndAgo(t *testing.T) {
	at := time.Now().Add(-5 * time.Minute).UTC().Format(time.RFC3339)
	s := session.Session{ID: "n1:s1", Status: session.StatusIdle, StatusLabel: "idle", Offline: true, Summary: &session.Summary{LastActivity: at}}
	got := infoFields(s)[0]
	if want := ([2]string{"status", "idle, offline · " + relTime(at)}); got != want {
		t.Fatalf("status row = %q, want %q", got, want)
	}
}

// infoModel is the session view of a named session with a task, an agent and
// a directory.
func infoModel() model {
	m := namedSession(sessionModel(nil))
	m.width, m.height = 120, 40
	return withSession(m, func(s *session.Session) {
		s.Agent, s.Cwd = "claude", "/home/u/argus"
		s.Summary.Task = "Fix the login flow"
		s.Tmux.SessionName = "argus"
	})
}

func infoOpen(m model) bool {
	_, ok := m.popups.front().(infoPopup)
	return ok
}

func TestInfoCommandOpensPopup(t *testing.T) {
	m, _ := upd(infoModel(), cmdMsg(sessionKeys.Info.name))
	if !infoOpen(m) {
		t.Fatalf("front = %T, want infoPopup", m.popups.front())
	}
	view := viewText(m)
	for _, want := range []string{"Session", "fix-login", "Fix the login flow"} {
		if !strings.Contains(view, want) {
			t.Errorf("popup lacks %q:\n%s", want, view)
		}
	}
	for _, f := range infoFields(m.sessions["s1"]) {
		if !strings.Contains(view, f[0]+" ") {
			t.Errorf("popup lacks the %q row:\n%s", f[0], view)
		}
	}
	m, _ = upd(m, keyMsg("esc"))
	if infoOpen(m) {
		t.Error("esc should close the popup")
	}
}

func TestInfoCommandOffered(t *testing.T) {
	m := sessionModel(nil)
	if !slices.ContainsFunc(m.commandSet(), func(b binding) bool { return b.name == sessionKeys.Info.name }) {
		t.Errorf("the live transcript's commands lack %q", sessionKeys.Info.name)
	}
}

func TestInfoOpensFromTitleClick(t *testing.T) {
	m := withMouse(longSession())
	n := len(m.liveView().headerLines())
	m = withTr(m, func(t *transcriptComp) { t.transcript.scroll = n - 1 })
	m.View()
	title := ansi.Strip(m.frameTitle())
	i := strings.Index(title, "fix-login")
	if i < 0 {
		t.Fatalf("title = %q, want the session name", title)
	}
	m, _ = click(m, ansi.StringWidth(title[:i])+1, 0)
	if !infoOpen(m) {
		t.Fatalf("a click on the session name in the top bar: front = %T, want infoPopup", m.popups.front())
	}
}

func TestInfoOpensFromHeaderClick(t *testing.T) {
	m := withMouse(infoModel())
	x, y := itemCell(t, m, regMain, 0)
	if n, _ := click(m, x, y); infoOpen(n) {
		t.Fatal("a click on a transcript row opened the info popup")
	}
	lines := strings.Split(viewText(m), "\n")
	for y, l := range lines {
		if i := strings.Index(l, "fix-login"); i >= 0 && y > 0 {
			m, _ = click(m, ansi.StringWidth(l[:i])+1, y)
			if !infoOpen(m) {
				t.Fatalf("a click on the header: front = %T, want infoPopup", m.popups.front())
			}
			return
		}
	}
	t.Fatal("no header line names the session")
}

func TestInfoCopyID(t *testing.T) {
	got := captureClipboard(t)
	m, _ := upd(infoModel(), cmdMsg(sessionKeys.Info.name))
	m, cmd := typeKeysCmd(m, "y")
	runAll(m, cmd)
	if len(*got) != 1 || (*got)[0] != "s1" {
		t.Fatalf("clipboard = %q, want the session ID", *got)
	}
}

func TestInfoRename(t *testing.T) {
	rc := &recordingClient{}
	m, _ := upd(infoModel(), cmdMsg(sessionKeys.Info.name))
	m.client = rc
	m = typeKeys(m, "r")
	m = typeKeys(m, "-2")
	m, cmd := upd(m, keyMsg("enter"))
	runCmd(cmd)
	ps := rc.paramsOf(api.MethodSessionRename)
	if len(ps) != 1 || ps[0].(api.SessionRenameParams) != (api.SessionRenameParams{SessionID: "s1", Name: "fix-login-2"}) {
		t.Fatalf("session.rename params = %+v", ps)
	}
	if !infoOpen(m) {
		t.Error("the popup should stay open after a rename")
	}
}

func TestInfoKill(t *testing.T) {
	rc := &recordingClient{}
	m, _ := upd(infoModel(), cmdMsg(sessionKeys.Info.name))
	m.client = rc
	m, cmd := typeKeysCmd(m, "dd")
	runCmd(cmd)
	if ps := rc.paramsOf(api.MethodSessionDescendantCount); len(ps) != 1 || ps[0] != (api.SessionRef{SessionID: "s1"}) {
		t.Fatalf("dd: descendant count params = %v, want one for s1", ps)
	}
	m = countedKills(m)
	if view := viewText(m); !strings.Contains(view, "kill session") {
		t.Fatalf("dd shows no kill confirmation:\n%s", view)
	}
	m, cmd = typeKeysCmd(m, "y")
	runCmd(cmd)
	if ps := rc.paramsOf(api.MethodSessionKill); len(ps) != 1 || ps[0] != (api.SessionRef{SessionID: "s1"}) {
		t.Fatalf("y: kill params = %v, want one for s1", ps)
	}
}

func TestInfoClosesWhenSessionRemoved(t *testing.T) {
	m, _ := upd(infoModel(), cmdMsg(sessionKeys.Info.name))
	params, _ := json.Marshal(registry.Event{Type: registry.EventRemoved, Session: m.sessions["s1"]})
	m, _ = upd(m, notificationMsg(api.Notification{Method: api.MethodSessionEvent, Params: params}))
	if infoOpen(m) {
		t.Fatal("the popup should close once its session is gone")
	}
}

func TestInfoKillRefused(t *testing.T) {
	rc := &recordingClient{}
	m := withSession(infoModel(), func(s *session.Session) { s.Tmux.PaneID = "" })
	m, _ = upd(m, cmdMsg(sessionKeys.Info.name))
	m.client = rc
	m, cmd := typeKeysCmd(m, "dd")
	runCmd(cmd)
	if m.flash != killRefusal(m.sessions["s1"]) || m.flash == "" {
		t.Errorf("flash = %q, want the refusal", m.flash)
	}
	if n := rc.count(api.MethodSessionDescendantCount); n != 0 || m.popups.front().(infoPopup).killing {
		t.Errorf("a refused kill armed: %d count calls, killing=%v", n, m.popups.front().(infoPopup).killing)
	}
}

func TestInfoClosesUnderAnotherPopup(t *testing.T) {
	m, _ := upd(infoModel(), cmdMsg(sessionKeys.Info.name))
	m.popups = m.popups.open(confirmPopup{popupID: "other", title: "Other", action: "OK", accept: func(*ctx) tea.Cmd { return nil }})
	params, _ := json.Marshal(registry.Event{Type: registry.EventRemoved, Session: m.sessions["s1"]})
	m, _ = upd(m, notificationMsg(api.Notification{Method: api.MethodSessionEvent, Params: params}))
	if len(m.popups) != 1 || m.popups.front().id() != "other" {
		t.Fatalf("popups = %v, want only the popup on top", m.popups)
	}
}

func TestInfoTitleZoneOnlyOverTheLiveStream(t *testing.T) {
	m := withMouse(namedSession(withVerbose(liveWith(sampleEntries()))))
	m.width, m.height = 120, 40
	m = withTr(m, func(t *transcriptComp) { t.transcript.cursor = 6 })
	m, _ = onTr(m, func(v tview) tea.Cmd { return v.actDrill(tea.KeyPressMsg{}) })
	if trOf(m).historyView != histDetail {
		t.Fatal("want a detail frame open")
	}
	m.View()
	title := ansi.Strip(m.frameTitle())
	i := strings.Index(title, "fix-login")
	if i < 0 {
		t.Fatalf("title = %q, want the session name", title)
	}
	m, _ = click(m, ansi.StringWidth(title[:i])+1, 0)
	if infoOpen(m) {
		t.Fatal("a click on the title over a detail frame opened the info popup")
	}
}

// headerCell is a cell on the session name in the transcript header.
func headerCell(t *testing.T, m model) (x, y int) {
	t.Helper()
	for y, l := range strings.Split(viewText(m), "\n") {
		if i := strings.Index(l, "fix-login"); i >= 0 && y > 0 {
			return ansi.StringWidth(l[:i]) + 1, y
		}
	}
	t.Fatal("no header line names the session")
	return 0, 0
}

func TestInfoHeaderDragSelects(t *testing.T) {
	m := withMouse(infoModel())
	x, y := headerCell(t, m)
	rx, ry := itemCell(t, m, regMain, 1)
	m = dragXY(m, x, y, rx+4, ry)
	if infoOpen(m) {
		t.Fatal("a drag from the header opened the info popup")
	}
	if !trOf(m).visualActive() {
		t.Fatal("a drag from the header should select")
	}
}

func TestInfoKeysFollowRemaps(t *testing.T) {
	m := withKeymap(infoModel(), map[string]map[string]string{"home": {"x": ":session kill<CR>", "R": ":session rename<CR>"}, "visual": {"Y": ":copy<CR>"}})
	m, _ = upd(m, cmdMsg(sessionKeys.Info.name))
	if view := viewText(m); !strings.Contains(view, "R rename") || !strings.Contains(view, "x kill") || !strings.Contains(view, "Y copy id") {
		t.Fatalf("hints do not follow the remaps:\n%s", view)
	}
	rc := &recordingClient{}
	m.client = rc
	m, cmd := typeKeysCmd(m, "x")
	runCmd(cmd)
	if n := rc.count(api.MethodSessionDescendantCount); n != 1 || !m.popups.front().(infoPopup).killing {
		t.Fatalf("x (mapped to session kill): %d count calls, want 1", n)
	}
	m = typeKeys(m, "n")
	m = typeKeys(m, "R")
	if !m.popups.front().(infoPopup).rename.on() {
		t.Fatal("R (mapped to session rename) did not start a rename")
	}
	m, _ = upd(m, keyMsg("esc"))
	got := captureClipboard(t)
	m, cmd = typeKeysCmd(m, "Y")
	runAll(m, cmd)
	if len(*got) != 1 || (*got)[0] != "s1" {
		t.Fatalf("Y (mapped to copy): clipboard = %q", *got)
	}
}

// A sequence typed with its first key's modifier held matches, as the keymap
// resolves it.
func TestInfoKeysHeldModifier(t *testing.T) {
	m := withKeymap(infoModel(), map[string]map[string]string{"home": {"<C-x>y": ":session kill<CR>"}})
	m, _ = upd(m, cmdMsg(sessionKeys.Info.name))
	m.client = &recordingClient{}
	m, _ = upd(m, tea.KeyPressMsg{Code: 'x', Mod: tea.ModCtrl})
	m, _ = upd(m, tea.KeyPressMsg{Code: 'y', Mod: tea.ModCtrl})
	if !m.popups.front().(infoPopup).killing {
		t.Fatal("<C-x><C-y> should run the <C-x>y kill mapping")
	}
}
