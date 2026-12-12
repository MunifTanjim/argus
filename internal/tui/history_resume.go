package tui

import (
	"strings"

	lipgloss "charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/MunifTanjim/argus/internal/session"
)

// resumeBarRows is the rows the resume bar takes: a blank row, as above the
// dock, then a rule, its line, and a rule.
const resumeBarRows = 4

// historyResumeBlock is why past session s cannot be resumed, as historyResume
// flashes it; "" when it can.
func historyResumeBlock(s session.HistorySession, p session.HistoryProject) string {
	switch {
	case !s.Resumable:
		return "resume not supported for this session"
	case p.Cwd == "":
		return "resume unavailable: unknown working directory"
	case p.Missing:
		return "resume unavailable: directory no longer exists"
	}
	return ""
}

// historyResumable reports whether past session s can be resumed (see
// historyResumeBlock).
func historyResumable(s session.HistorySession, p session.HistoryProject) bool {
	return historyResumeBlock(s, p) == ""
}

// historyNodeLabel names the node past session s of project p ran on.
func historyNodeLabel(s session.HistorySession, p session.HistoryProject) string {
	if s.NodeLabel != "" {
		return s.NodeLabel
	}
	return nodeDisplayLabel(p)
}

// resumeBarShown reports whether the open past transcript draws the resume
// bar, where a live session's dock sits. The offline viewer has no node, and
// the redact list replaces the transcript and its bar.
func (m tview) resumeBarShown() bool {
	h := m.history
	return !m.live && !m.c.m.viewer && !m.redactListActive() && historyResumable(h.openSession, h.project)
}

// resumeBar is the resume bar in w cells, in the dock's rule style: a rule,
// "▶ Resume" with the node and the folder it reopens in and the resume key
// dim at the right end, and a rule. at is the index of the "▶ Resume" line.
func (m tview) resumeBar(w int) (bar []string, at int) {
	s, p := m.history.openSession, m.history.project
	where := dimStyle.Render(Icon.Node.Glyph + " " + historyNodeLabel(s, p) + " · " + shortenPath(p.Cwd))
	key := dimStyle.Render(m.c.m.keyText(transcriptKeys.Resume))
	line := spaceBetween(cutText("▶ Resume  "+where, max(1, w-2)), key, w)
	rule := dockRule("", "", w, ColorBorder)
	return []string{rule, line, rule}, 1
}

// resumeBarBelow puts the resume bar, when shown, under body at the bottom of
// the viewport, after a blank row; the bar's line is a zone that resumes.
func (m tview) resumeBarBelow(body string) string {
	if !m.resumeBarShown() {
		return body
	}
	h := m.viewportHeight()
	if pad := h - lipgloss.Height(body); pad > 0 {
		body += strings.Repeat("\n", pad)
	}
	w := m.c.m.textColumnWidth()
	rows, at := m.resumeBar(w)
	bar := []string{""}
	m.c.hitZone(uv.Rect(m.c.m.transcriptTextX(), h+len(bar)+at, w, 1), hitTarget{kind: hitResume})
	bar = append(bar, m.c.m.textColumn(rows)...)
	return body + "\n" + strings.Join(bar, "\n")
}
