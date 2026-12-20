package tui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
)

// histInfoScreen is the section whose mappings the history popups' resume
// and export keys follow; their copy keys are visual mode's, as in the info
// popup.
const histInfoScreen = "history"

// histFirstLines bounds the first message in the Session popup.
const histFirstLines = 4

var (
	histSessionKeys = []popupKeys{
		{histInfoScreen, []string{historySessionsKeys.Resume.name, transcriptKeys.Export.name}},
		{"visual", []string{infoCopy.name}},
	}
	histProjectKeys = []popupKeys{{"visual", []string{infoCopy.name}}}
)

// histKey names a past project folder and, for a session, the session in
// it.
type histKey struct{ nodeID, projectDir, sessionID string }

func histKeyOf(s session.HistorySession, p session.HistoryProject) histKey {
	return histKey{nodeID: p.NodeID, projectDir: p.ProjectDir, sessionID: s.SessionID}
}

func (k histKey) folder() session.HistoryProject {
	return session.HistoryProject{NodeID: k.nodeID, ProjectDir: k.projectDir}
}

// holds reports whether q is k's folder.
func (k histKey) holds(q session.HistoryProject) bool {
	return q.NodeID == k.nodeID && q.ProjectDir == k.projectDir
}

// historyProjectOf is past folder k's current data: History's folder list,
// else the project of a past transcript open on it (the offline viewer's
// only source).
func (m model) historyProjectOf(k histKey) (session.HistoryProject, bool) {
	if i := m.historyAt(); i >= 0 {
		all := m.main[i].(historyComp).all
		if j := folderIndex(all, k.folder()); j >= 0 {
			return all[j], true
		}
	}
	for _, comp := range slices.Backward(m.main) {
		if t, ok := comp.(transcriptComp); ok && !t.live && k.holds(t.history.project) {
			return t.history.project, true
		}
	}
	return session.HistoryProject{}, false
}

// historySessionOf is past session k's current data and its folder's: a past
// transcript open on it, else the sessions History lists for the folder.
func (m model) historySessionOf(k histKey) (session.HistorySession, session.HistoryProject, bool) {
	p, ok := m.historyProjectOf(k)
	if !ok {
		return session.HistorySession{}, session.HistoryProject{}, false
	}
	for _, comp := range slices.Backward(m.main) {
		switch c := comp.(type) {
		case transcriptComp:
			if !c.live && k.holds(c.history.project) && c.history.openSession.SessionID == k.sessionID {
				return c.history.openSession, p, true
			}
		case historyComp:
			if !c.inProject || !k.holds(c.project) {
				continue
			}
			if i := slices.IndexFunc(c.sessions, func(s session.HistorySession) bool { return s.SessionID == k.sessionID }); i >= 0 {
				return c.sessions[i], p, true
			}
		}
	}
	return session.HistorySession{}, session.HistoryProject{}, false
}

// syncHistoryPopups closes every history popup whose data is gone.
func (m *model) syncHistoryPopups() {
	if !slices.ContainsFunc(m.popups, isHistoryPopup) {
		return
	}
	m.popups = slices.DeleteFunc(slices.Clone(m.popups), func(p popup) bool {
		switch p := p.(type) {
		case histSessionPopup:
			_, _, ok := m.historySessionOf(p.key)
			return !ok
		case histProjectPopup:
			_, ok := m.historyProjectOf(p.key)
			return !ok
		}
		return false
	})
}

func isHistoryPopup(p popup) bool {
	switch p.(type) {
	case histSessionPopup, histProjectPopup:
		return true
	}
	return false
}

// histSessionPopup is past session key's details, in the info popup's frame;
// it reads the session on each draw. viewer marks the offline viewer, which
// has no node to resume on and does not export. pending holds the keys of a
// sequence.
type histSessionPopup struct {
	key     histKey
	viewer  bool
	pending []tea.KeyPressMsg
}

func openHistSession(c *ctx, s session.HistorySession, p session.HistoryProject) {
	c.openPopup(histSessionPopup{key: histKeyOf(s, p), viewer: c.m.viewer})
}

func (p histSessionPopup) id() string                            { return "history-session" }
func (p histSessionPopup) keySection() string                    { return "" }
func (p histSessionPopup) spins(*ctx) bool                       { return false }
func (p histSessionPopup) update(*ctx, tea.Msg) (popup, tea.Cmd) { return p, nil }

func (p histSessionPopup) resumable(s session.HistorySession, hp session.HistoryProject) bool {
	return !p.viewer && historyResumable(s, hp)
}

// handleKey resumes and exports as the list and the transcript do: export
// closes the popup and runs the export command there, which asks first.
func (p histSessionPopup) handleKey(c *ctx, msg tea.KeyPressMsg) (popup, tea.Cmd) {
	c.setFlash("")
	s, hp, ok := c.m.historySessionOf(p.key)
	if !ok || msg.String() == "esc" {
		c.closePopup()
		return p, nil
	}
	var cmd string
	cmd, p.pending = popupKey(c.m, histSessionKeys, p.pending, msg)
	switch {
	case cmd == historySessionsKeys.Resume.name && !p.viewer:
		if p.resumable(s, hp) {
			c.closePopup()
		}
		return p, historyResume(c, s, hp)
	case cmd == transcriptKeys.Export.name && !p.viewer:
		c.closePopup()
		c.runNamed(cmd)
	case cmd == infoCopy.name:
		return p, copyText(c, historyOutwardID(s), "copied the session id")
	}
	return p, nil
}

func (p histSessionPopup) draw(c *ctx, scr uv.Screen, _ uv.Rectangle) {
	m := c.m
	s, hp, ok := m.historySessionOf(p.key)
	if !ok {
		return
	}
	area := m.mainRect()
	f := popupFrame{width: min(area.Dx(), maxCardWidth), title: "Session"}
	iw := f.innerWidth()
	var keys []binding
	if p.resumable(s, hp) {
		keys = append(keys, hint(m.keyTextOn(histInfoScreen, historySessionsKeys.Resume), "resume"))
	}
	if !p.viewer {
		keys = append(keys, hint(m.keyTextOn(histInfoScreen, transcriptKeys.Export), "export"))
	}
	f.help = m.hints(iw, append(keys, hint(m.keyTextOn("visual", infoCopy), "copy id"), hint("esc", "close"))...)

	head := m.historyHeaderBlock(s, hp, iw, false)
	rows := fieldRows(historySessionFields(s, hp), iw)
	body := append(head, "")
	// The first message takes the rows the rest of the popup leaves in the
	// pane.
	room := min(histFirstLines, area.Dy()-popupFrameH-2*f.lines()-len(head)-len(rows)-2)
	if first := historyHiddenFirst(s); first != "" && room > 0 {
		for _, l := range wrapLines("“"+first, iw, room) {
			body = append(body, dimStyle.Render(l))
		}
		body = append(body, "")
	}
	f.parts = append(body, rows...)
	c.hitRect(drawCenter(scr, area, f.render()))
}

// historyHiddenFirst is s's first message when its title hides it, else "".
func historyHiddenFirst(s session.HistorySession) string {
	if s.Title == "" || s.FirstMessage == s.Title {
		return ""
	}
	return s.FirstMessage
}

// historySessionFields are the Session popup's (label, value) rows; a row
// whose value is empty is left out. The dir is project p's.
func historySessionFields(s session.HistorySession, p session.HistoryProject) [][2]string {
	var at string
	if t, ok := sessionTime(s); ok {
		at = dayLabel(t, clockNow()) + " " + hhmm(t)
	}
	return nonEmptyFields([][2]string{{"last active", at}, {"dir", p.Cwd}, {"id", historyOutwardID(s)}})
}

// historyOutwardID is past session s's outward ID, as registry.SessionOutwardKey is
// a live session's: <agent>:<agent session id>, else the bare id when the node did
// not say which agent owns it.
func historyOutwardID(s session.HistorySession) string {
	if s.Agent == "" {
		return s.SessionID
	}
	return registry.AgentSessionKey(s.Agent, s.SessionID)
}

// histProjectPopup is past folder key's details; it reads the folder on each
// draw.
type histProjectPopup struct {
	key     histKey
	pending []tea.KeyPressMsg
}

func openHistProject(c *ctx, p session.HistoryProject) {
	c.openPopup(histProjectPopup{key: histKeyOf(session.HistorySession{}, p)})
}

func (p histProjectPopup) id() string                            { return "history-project" }
func (p histProjectPopup) keySection() string                    { return "" }
func (p histProjectPopup) spins(*ctx) bool                       { return false }
func (p histProjectPopup) update(*ctx, tea.Msg) (popup, tea.Cmd) { return p, nil }

func (p histProjectPopup) handleKey(c *ctx, msg tea.KeyPressMsg) (popup, tea.Cmd) {
	c.setFlash("")
	hp, ok := c.m.historyProjectOf(p.key)
	if !ok || msg.String() == "esc" {
		c.closePopup()
		return p, nil
	}
	var cmd string
	cmd, p.pending = popupKey(c.m, histProjectKeys, p.pending, msg)
	if cmd == infoCopy.name {
		return p, copyText(c, hp.Cwd, "copied the dir")
	}
	return p, nil
}

func (p histProjectPopup) draw(c *ctx, scr uv.Screen, _ uv.Rectangle) {
	m := c.m
	hp, ok := m.historyProjectOf(p.key)
	if !ok {
		return
	}
	area := m.mainRect()
	f := popupFrame{width: min(area.Dx(), maxCardWidth), title: "Project"}
	iw := f.innerWidth()
	f.help = m.hints(iw, hint(m.keyTextOn("visual", infoCopy), "copy dir"), hint("esc", "close"))
	node := dimStyle.Render(Icon.Node.Glyph + " " + nodeDisplayLabel(hp))
	f.parts = []string{
		cardHeaderLine(iw, "", nil, hp.Label, lipgloss.NewStyle().Bold(true), "", []string{node}),
		dimStyle.Render(cutText(historyProjectMeta(hp), iw)),
	}
	if rows := fieldRows([][2]string{{"dir", hp.Cwd}}, iw); hp.Cwd != "" {
		f.parts = append(append(f.parts, ""), rows...)
	}
	c.hitRect(drawCenter(scr, area, f.render()))
}

// historyProjectMeta is the Project popup's size line: the session count,
// how long ago it was active, and whether its folder is gone.
func historyProjectMeta(p session.HistoryProject) string {
	parts := []string{plural(p.SessionCount, "session")}
	switch ago := relTime(p.LastActivity); ago {
	case "":
	case "now":
		parts = append(parts, "active now")
	default:
		parts = append(parts, "active "+ago+" ago")
	}
	if p.Missing {
		parts = append(parts, "folder missing")
	}
	return strings.Join(parts, " · ")
}
