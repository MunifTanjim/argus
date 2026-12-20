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

// openInfo opens the session info popup for the live session.
func openInfo(c *ctx) {
	id := c.m.liveSessionID()
	if _, ok := c.m.sessions[id]; ok {
		c.openPopup(infoPopup{sessionID: id})
	}
}

// infoPopup shows session sessionID's details. It reads the session on each
// draw, so it follows the live session, and its keys are the session list's
// (as the home screen maps them): rename, kill, and copy as visual mode maps
// it, for the ID. pending holds the keys of a sequence such as dd; killing
// waits for the kill confirmation.
type infoPopup struct {
	sessionID string
	rename    renamePrompt
	pending   []tea.KeyPressMsg
	killing   bool
}

// infoScreen is the section whose mappings the popup's rename and kill keys
// follow; infoCopy is the binding whose keys copy the ID, on visual mode's
// section.
const infoScreen = "home"

var infoCopy = visualKeys.Copy

func (p infoPopup) id() string                            { return "info" }
func (p infoPopup) keySection() string                    { return "" }
func (p infoPopup) spins(*ctx) bool                       { return false }
func (p infoPopup) update(*ctx, tea.Msg) (popup, tea.Cmd) { return p, nil }

func (p infoPopup) handleKey(c *ctx, msg tea.KeyPressMsg) (popup, tea.Cmd) {
	m := c.m
	s, ok := m.sessions[p.sessionID]
	if !ok {
		c.closePopup()
		return p, nil
	}
	if p.killing {
		if msg.String() == "y" && !m.killReady(s.ID) {
			return p, nil
		}
		p.killing = false
		if msg.String() == "y" {
			return p, m.killCmd(s.ID)
		}
		return p, nil
	}
	if p.rename.on() {
		var cmd tea.Cmd
		var id, name string
		p.rename, cmd, id, name = p.rename.handleKey(msg)
		if name != "" {
			cmd = m.renameSessionCmd(id, name)
		}
		return p, cmd
	}
	c.setFlash("")
	if msg.String() == "esc" {
		c.closePopup()
		return p, nil
	}
	var cmd string
	cmd, p.pending = popupKey(m, infoKeys, p.pending, msg)
	switch cmd {
	case listKeys.Rename.name:
		var start tea.Cmd
		p.rename, start = p.rename.start(s.ID, s.Name)
		return p, start
	case listKeys.Kill.name:
		if refusal := killRefusal(s); refusal != "" {
			c.setFlash(refusal)
			return p, nil
		}
		p.killing = true
		return p, m.armKill(s.ID)
	case infoCopy.name:
		return p, copyText(c, registry.SessionOutwardKey(s), "copied the session id")
	}
	return p, nil
}

// infoKeys are the popup's commands: the rename and kill keys of infoScreen
// and the copy keys of visual mode.
var infoKeys = []popupKeys{{infoScreen, []string{listKeys.Rename.name, listKeys.Kill.name}}, {"visual", []string{infoCopy.name}}}

// popupKeys are commands of a keymap section that a popup reads.
type popupKeys struct {
	screen string
	names  []string
}

// popupKey resolves msg, after the pending keys of a sequence, against keys
// as the keymap does. cmd is the command the keys run, "" for none; rest
// holds the keys while they start a longer sequence. Pending keys that start
// no sequence with msg are dropped, and msg starts anew.
func popupKey(m *model, keys []popupKeys, pending []tea.KeyPressMsg, msg tea.KeyPressMsg) (cmd string, rest []tea.KeyPressMsg) {
	buf := slices.Concat(pending, []tea.KeyPressMsg{msg})
	cmd, longer := popupCommand(m, keys, buf)
	if cmd == "" && !longer && len(pending) > 0 {
		buf = []tea.KeyPressMsg{msg}
		cmd, longer = popupCommand(m, keys, buf)
	}
	if cmd == "" && longer {
		return "", buf
	}
	return cmd, nil
}

// popupCommand is the command of keys whose key sequence buf is, "" for
// none, and whether buf starts a longer one.
func popupCommand(m *model, keys []popupKeys, buf []tea.KeyPressMsg) (cmd string, longer bool) {
	var seqs []screenSeq
	for _, e := range keys {
		for _, ss := range m.keymap().screenKeys(e.screen).seqs {
			if slices.Contains(e.names, ss.cmd) {
				seqs = append(seqs, ss)
			}
		}
	}
	_, exact, longer := resolveSeqs(seqs, buf, keyTexts(buf))
	if exact == "" {
		return "", longer
	}
	for _, ss := range seqs {
		if ss.id == exact {
			return ss.cmd, longer
		}
	}
	return "", longer
}

// nonEmptyFields is fields without the rows whose value is empty.
func nonEmptyFields(fields [][2]string) [][2]string {
	var out [][2]string
	for _, f := range fields {
		if f[1] != "" {
			out = append(out, f)
		}
	}
	return out
}

// fieldRows lays out a popup's (label, value) fields in w cells: the dim
// labels in a column, each value cut to the room left.
func fieldRows(fields [][2]string, w int) []string {
	labelW := 0
	for _, fl := range fields {
		labelW = max(labelW, lipgloss.Width(fl[0]))
	}
	rows := make([]string, 0, len(fields))
	for _, fl := range fields {
		label := fl[0] + strings.Repeat(" ", labelW-lipgloss.Width(fl[0])+1)
		rows = append(rows, dimStyle.Render(label)+cutText(fl[1], w-labelW-1))
	}
	return rows
}

func (p infoPopup) draw(c *ctx, scr uv.Screen, _ uv.Rectangle) {
	s, ok := c.m.sessions[p.sessionID]
	if !ok {
		return
	}
	area := c.m.mainRect()
	f := popupFrame{width: min(area.Dx(), maxCardWidth), title: "Session"}
	iw := f.innerWidth()
	switch {
	case p.killing:
		f.help = asstStyle.Render(killPrompt(c.m.killCounts, s))
	case p.rename.on():
		f.help = p.rename.view()
	default:
		m := c.m
		f.help = m.hints(iw, hint(m.keyTextOn(infoScreen, listKeys.Rename), "rename"), hint(m.keyTextOn(infoScreen, listKeys.Kill), "kill"),
			hint(m.keyTextOn("visual", infoCopy), "copy id"), hint("esc", "close"))
	}

	head := c.m.sessionHeaderBlock(s, iw)
	rows := fieldRows(infoFields(s), iw)

	body := append(head, "")
	// The task takes the rows the rest of the popup leaves in the pane.
	room := area.Dy() - popupFrameH - 2*f.lines() - len(head) - len(rows) - 2
	if task := infoTask(s); task != "" && room > 0 {
		for _, l := range wrapLines(task, iw, room) {
			body = append(body, dimStyle.Render(l))
		}
		body = append(body, "")
	}
	f.parts = append(body, rows...)
	c.hitRect(drawCenter(scr, area, f.render()))
}

// infoTask is the task the session card shows: the latest prompt, else the
// pending interaction's message.
func infoTask(s session.Session) string {
	if s.Summary != nil && s.Summary.Task != "" {
		return s.Summary.Task
	}
	if s.Interaction != nil {
		return s.Interaction.Message
	}
	return ""
}

// infoFields are the info popup's (label, value) rows; a row whose value is
// empty is left out.
func infoFields(s session.Session) [][2]string {
	status := statusWord(s)
	if s.Offline {
		status += ", offline"
	}
	if s.Summary != nil {
		if t := relTime(s.Summary.LastActivity); t != "" {
			status += " · " + t
		}
	}
	agent, _ := agentLabel(s.Agent)
	var tmux string
	if t := s.Tmux; t.PaneID != "" {
		var parts []string
		for _, v := range []string{t.SessionName, t.PaneID, string(t.Server)} {
			if v != "" {
				parts = append(parts, v)
			}
		}
		tmux = strings.Join(parts, " · ")
	}
	return nonEmptyFields([][2]string{{"status", status}, {"agent", agent}, {"dir", s.Cwd}, {"tmux", tmux}, {"id", registry.SessionOutwardKey(s)}})
}

// syncInfo closes every info popup whose session is gone.
func (m *model) syncInfo() {
	m.popups = slices.DeleteFunc(slices.Clone(m.popups), func(p popup) bool {
		ip, ok := p.(infoPopup)
		if !ok {
			return false
		}
		_, live := m.sessions[ip.sessionID]
		return !live
	})
}
