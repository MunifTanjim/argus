package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
	xansi "github.com/charmbracelet/x/ansi"
)

// configProblemsPopup lists every problem found when the user config loaded,
// in full: the errors first, then the warnings. It is read only.
type configProblemsPopup struct {
	problems configProblems
	cursor   int
}

func (p configProblemsPopup) count() int {
	return len(p.problems.errors) + len(p.problems.warnings)
}

func (p configProblemsPopup) id() string                            { return "config-problems" }
func (p configProblemsPopup) keySection() string                    { return "" }
func (p configProblemsPopup) spins(*ctx) bool                       { return false }
func (p configProblemsPopup) update(*ctx, tea.Msg) (popup, tea.Cmd) { return p, nil }

func (p configProblemsPopup) handleKey(c *ctx, msg tea.KeyPressMsg) (popup, tea.Cmd) {
	if k := msg.String(); k == "enter" || k == "q" {
		c.closePopup()
		return p, nil
	}
	p.cursor = listKey(c, msg.String(), p.cursor, p.count())
	return p, nil
}

func (p configProblemsPopup) click(_ *ctx, t hitTarget) (popup, tea.Cmd) {
	p.cursor = max(0, min(t.index, p.count()-1))
	return p, nil
}

func (p configProblemsPopup) wheel(_ *ctx, d int) (popup, tea.Cmd) {
	p.cursor = cursorBy(p.cursor, d, p.count())
	return p, nil
}

func (p configProblemsPopup) titleInfo() string {
	var parts []string
	if n := len(p.problems.errors); n > 0 {
		parts = append(parts, plural(n, "error"))
	}
	if n := len(p.problems.warnings); n > 0 {
		parts = append(parts, plural(n, "warning"))
	}
	return strings.Join(parts, " · ")
}

func (p configProblemsPopup) draw(c *ctx, scr uv.Screen, _ uv.Rectangle) {
	area := c.m.mainRect()
	f := popupFrame{width: min(area.Dx(), maxCardWidth), title: "Config problems", titleInfo: p.titleInfo()}
	f.help = c.m.hints(f.innerWidth(), hint("j/k", "move"), hint("esc", "close"))
	iw := f.innerWidth()
	cursor := min(p.cursor, p.count()-1)
	l := itemLines{key: p.id()}
	i := 0
	section := func(title string, st lipgloss.Style, items []string) {
		if len(items) == 0 {
			return
		}
		if len(l.lines) > 0 {
			l.text("")
		}
		l.text(st.Render(title))
		for _, item := range items {
			wrapped := strings.Split(xansi.Wrap(item, max(1, iw-2), ""), "\n")
			rows := make([]string, len(wrapped))
			for j, w := range wrapped {
				lead := "  "
				if j == 0 {
					lead = "• "
				}
				rows[j] = listRow(lead+w, iw, i == cursor)
			}
			l.add(i, strings.Join(rows, "\n"))
			i++
		}
	}
	section("Errors", StyleErrorBold, p.problems.errors)
	section("Warnings", StyleSecondaryBold, p.problems.warnings)
	avail := max(1, min(len(l.lines), area.Dy()-popupFrameH-2*f.lines()))
	f.parts = l.window(f.bodyCtx(c), cursor, avail)
	c.hitRect(drawCenter(scr, area, f.render()))
}
