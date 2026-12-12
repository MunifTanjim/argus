package tui

import (
	"slices"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"
)

// Text inputs and text areas take their styles from the theme, not from the
// bubbles defaults, which use 256-color indices: text in the terminal's
// foreground, the placeholder dim, and the cursor in the text color.

func inputStyles() textinput.Styles {
	text, dim := lipgloss.NewStyle(), fgStyle(ColorTextDim)
	st := textinput.StyleState{Text: text, Placeholder: dim, Suggestion: dim, Prompt: text}
	return textinput.Styles{
		Focused: st,
		Blurred: st,
		Cursor:  textinput.CursorStyle{Color: ColorTextPrimary, Shape: tea.CursorBlock, Blink: true},
	}
}

func areaStyles() textarea.Styles {
	text, dim := lipgloss.NewStyle(), fgStyle(ColorTextDim)
	// No current-line highlight: the whole box reads as one input.
	st := textarea.StyleState{
		Base: text, Text: text, CursorLine: text, Prompt: text,
		LineNumber: dim, CursorLineNumber: dim, EndOfBuffer: dim, Placeholder: dim,
	}
	return textarea.Styles{
		Focused: st,
		Blurred: st,
		Cursor:  textarea.CursorStyle{Color: ColorTextPrimary, Shape: tea.CursorBlock, Blink: true},
	}
}

// newTextInput is a text input with no prompt, in the theme's styles.
func newTextInput() textinput.Model {
	ti := textinput.New()
	ti.Prompt = ""
	ti.SetStyles(inputStyles())
	return ti
}

// newTextArea is a text area with no prompt or line numbers, in the theme's
// styles.
func newTextArea() textarea.Model {
	ta := textarea.New()
	ta.Prompt = ""
	ta.ShowLineNumbers = false
	ta.SetStyles(areaStyles())
	return ta
}

func restyleInput(ti *textinput.Model) { ti.SetStyles(inputStyles()) }
func restyleArea(ta *textarea.Model)   { ta.SetStyles(areaStyles()) }

func (f *filterPrompt) restyle()    { restyleInput(&f.input) }
func (b *branchPicker) restyle()    { restyleInput(&b.filter) }
func (d *dirInput) restyle()        { restyleInput(&d.Model) }
func (s *spawnState) restyle()      { s.filter.restyle(); s.cwd.restyle(); restyleArea(&s.prompt) }
func (r *renamePrompt) restyle()    { restyleInput(&r.input) }
func (r *redactState) restyle()     { restyleInput(&r.input) }
func (t *projectTreeComp) restyle() { restyleInput(&t.input) }

func (d *dockComp) restyle() {
	for i := range d.text {
		restyleInput(&d.text[i])
	}
	for i := range d.notes {
		restyleInput(&d.notes[i])
	}
	restyleInput(&d.reason)
	restyleArea(&d.reply)
}

// restyleInputs gives the inputs the model holds the theme's styles again,
// after a theme change.
func (m *model) restyleInputs() {
	m.dock.restyle()
	m.left.tree.restyle()
	m.left.sessions.filter.restyle()
	m.left.sessions.rename.restyle()
	m.memory.home.home.filter.restyle()
	m.memory.home.home.rename.restyle()
	for i, comp := range m.main {
		m.main = m.main.replaceAt(i, restyledComponent(comp))
	}
	ps := slices.Clone(m.popups)
	for i, p := range ps {
		ps[i] = restyledPopup(p)
	}
	m.popups = ps
}

func restyledComponent(c component) component {
	switch c := c.(type) {
	case homeComp:
		c.filter.restyle()
		c.rename.restyle()
		return c
	case workspaceComp:
		c.filter.restyle()
		c.rename.restyle()
		return c
	case terminalsComp:
		c.rename.restyle()
		return c
	case historyComp:
		c.filter.restyle()
		return c
	case sidebarSessionsComp:
		c.filter.restyle()
		c.rename.restyle()
		return c
	case spawnComp:
		c.spawnState.restyle()
		return c
	case addProjectComp:
		c.path.restyle()
		return c
	case transcriptComp:
		c.redact.restyle()
		return c
	case projectTreeComp:
		c.restyle()
		return c
	}
	return c
}

func restyledPopup(p popup) popup {
	switch p := p.(type) {
	case infoPopup:
		p.rename.restyle()
		return p
	case cmdLinePopup:
		restyleInput(&p.input)
		return p
	case palettePopup:
		restyleInput(&p.input)
		return p
	case retargetPicker:
		p.pick.restyle()
		return p
	case createPicker:
		restyleInput(&p.name)
		restyleInput(&p.filter)
		p.branches.restyle()
		p.targetPick.restyle()
		return p
	}
	return p
}
