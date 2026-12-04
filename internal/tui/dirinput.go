package tui

import (
	"path"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"github.com/MunifTanjim/argus/internal/api"
)

// dirInput is a path input that completes directories on nodeID through
// host.completeDir.
type dirInput struct {
	textinput.Model
	nodeID string
	seq    int // edits; only the latest one's completion request fires
}

func newDirInput() dirInput {
	ti := textinput.New()
	ti.Prompt = ""
	ti.ShowSuggestions = true
	return dirInput{Model: ti}
}

// dirInputHint is the footer of a step that takes a dirInput.
const dirInputHint = "type a path · tab complete · ↑/↓ cycle · enter confirm · esc cancel"

// dirsDebounce is how long the path must stay unchanged before its completions
// are asked for.
var dirsDebounce = 300 * time.Millisecond

// start asks with an empty path so the node's reply seeds the input with its
// home and offers the home's children.
func (d *dirInput) start(m *model, nodeID string) tea.Cmd {
	d.nodeID = nodeID
	d.SetValue("")
	d.SetSuggestions(nil)
	return tea.Batch(d.Focus(), m.fetchDirs(nodeID, ""))
}

// edit's request is superseded by a later edit's.
func (d *dirInput) edit(before string) tea.Cmd {
	if d.Value() == before {
		return nil
	}
	d.seq++
	seq := d.seq
	return tea.Tick(dirsDebounce, func(time.Time) tea.Msg { return dirsDueMsg{seq: seq} })
}

// due asks for the completions of the edit msg ends the debounce of, unless a
// later edit superseded it.
func (d dirInput) due(m *model, msg dirsDueMsg) tea.Cmd {
	if msg.seq != d.seq {
		return nil
	}
	return m.fetchDirs(d.nodeID, d.Value())
}

func (d *dirInput) apply(msg dirsMsg) {
	if msg.nodeID != d.nodeID || msg.err != nil {
		return
	}
	v := d.Value()
	switch {
	case msg.path == "" && v == "" && msg.res.Home != "":
		d.SetValue(strings.TrimSuffix(msg.res.Home, "/") + "/")
		d.CursorEnd()
		d.SetSuggestions(msg.res.Paths)
	case msg.path == v: // skip a stale reply: one for the current value is coming
		d.SetSuggestions(msg.res.Paths)
	}
}

func (d *dirInput) key(msg tea.KeyPressMsg) tea.Cmd {
	before := d.Value()
	var cmd tea.Cmd
	d.Model, cmd = d.Model.Update(msg)
	return tea.Batch(cmd, d.edit(before))
}

// paste strips line breaks: a path is one line, so a pasted CRLF or LF cannot
// submit or corrupt it.
func (d *dirInput) paste(content string) tea.Cmd {
	cleaned := strings.NewReplacer("\r", "", "\n", "").Replace(content)
	before := d.Value()
	d.SetValue(before + cleaned)
	return d.edit(before)
}

func (d dirInput) suggestionsView(w, rows int) string {
	matches := d.MatchedSuggestions()
	if len(matches) == 0 || rows < 2 {
		return ""
	}
	cur := d.CurrentSuggestionIndex()
	rows-- // the blank line
	start := 0
	if len(matches) > rows {
		start = min(max(0, cur-rows/2), len(matches)-rows)
	}
	var b strings.Builder
	b.WriteString("\n")
	for i := start; i < min(len(matches), start+rows); i++ {
		name := path.Base(matches[i]) + "/"
		if i == cur {
			b.WriteString("\n" + cursorStyle.Render(truncate("› "+name, w)))
		} else {
			b.WriteString("\n" + dimStyle.Render(truncate("  "+name, w)))
		}
	}
	return b.String()
}

// view is the input at width w with its suggestions under it in rows.
func (d dirInput) view(w, rows int) string {
	ti := d.Model
	ti.SetWidth(w - 1)
	return asstStyle.Render(ti.View()) + d.suggestionsView(w, rows)
}

func (m model) fetchDirs(nodeID, path string) tea.Cmd {
	client := m.client
	return func() tea.Msg {
		var res api.HostCompleteDirResult
		err := client.Call(api.MethodHostCompleteDir, api.HostCompleteDirParams{NodeID: nodeID, Path: path}, &res)
		return dirsMsg{nodeID: nodeID, path: path, res: res, err: err}
	}
}
