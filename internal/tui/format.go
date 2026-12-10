package tui

import (
	"fmt"
	"image/color"
	"math"
	"strings"
	"time"

	lipgloss "charm.land/lipgloss/v2"

	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/transcript"
)

func modelColorOf(hex string) color.Color {
	if hex == "" {
		return ColorTextSecondary
	}
	return lipgloss.Color(hex)
}

// formatTokens formats a token count: 1234 -> "1.2k", 1234567 -> "1.2M".
func formatTokens(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}

// formatDuration formats milliseconds: 71000 -> "1m 11s", 3500 -> "3.5s".
func formatDuration(ms int64) string {
	secs := float64(ms) / 1000
	switch {
	case secs >= 60:
		return fmt.Sprintf("%dm %ds", int(secs)/60, int(secs)%60)
	case secs >= 10:
		return fmt.Sprintf("%.0fs", secs)
	default:
		return fmt.Sprintf("%.1fs", secs)
	}
}

// contextUsageColor maps a window-usage percentage to the theme's three
// context-pressure colors (thresholds 50/80).
func contextUsageColor(pct float64) color.Color {
	switch {
	case pct >= 80:
		return ColorContextCrit
	case pct >= 50:
		return ColorContextWarn
	default:
		return ColorContextOk
	}
}

// contextLabel is a context-window usage percentage as "ctx 42%".
func contextLabel(pct float64) string { return "ctx " + formatPct(pct) }

// formatPct rounds half away from zero, as the app does.
func formatPct(pct float64) string { return fmt.Sprintf("%d%%", int(math.Round(pct))) }

func formatContext(e transcript.Entry) string {
	if !e.HasContext {
		return ""
	}
	st := lipgloss.NewStyle().Foreground(contextUsageColor(e.ContextPct))
	if e.ContextDeltaTokens == 0 && e.ContextFirstPct == e.ContextPct {
		return st.Render(contextLabel(e.ContextPct))
	}
	return st.Render(fmt.Sprintf("ctx %s → %s (+%s)",
		formatPct(e.ContextFirstPct), formatPct(e.ContextPct), formatTokens(e.ContextDeltaTokens)))
}

// paneTag is the bracket label shown for a session: its tmux pane id when it has
// one, else the frontend word (e.g. "vscode") so paneless sessions read clearly.
func paneTag(s session.Session) string {
	if s.Tmux.PaneID != "" {
		return s.Tmux.PaneID
	}
	if s.Frontend != "" {
		return string(s.Frontend)
	}
	return "?"
}

// statusWord is the display word for a session's status: the server-rendered
// StatusLabel when present, else the raw status value as a fallback.
func statusWord(s session.Session) string {
	if s.StatusLabel != "" {
		return s.StatusLabel
	}
	return string(s.Status)
}

// sessionColor is statusColor, with blocked sessions set apart.
func sessionColor(s session.Session) color.Color {
	if s.Status == session.StatusAwaitingInput {
		return awaitingColor(s.Blocked())
	}
	return statusColor(s.Status)
}

// awaitingColor colors an awaiting session: blocked on a prompt, or waiting
// for the next one.
func awaitingColor(blocked bool) color.Color {
	if blocked {
		return ColorBlocked
	}
	return statusColor(session.StatusAwaitingInput)
}

// awaitingBadge is the awaiting glyph and text in the awaiting color.
func awaitingBadge(blocked bool, text string) string {
	return lipgloss.NewStyle().Foreground(awaitingColor(blocked)).Render(statusGlyph(session.StatusAwaitingInput) + " " + text)
}

// cmpBlocked orders blocked sessions first.
func cmpBlocked(a, b session.Session) int {
	switch ba, bb := a.Blocked(), b.Blocked(); {
	case ba == bb:
		return 0
	case ba:
		return -1
	}
	return 1
}

func statusColor(s session.Status) color.Color {
	switch s {
	case session.StatusWorking:
		return ColorOngoing
	case session.StatusAwaitingInput:
		return ColorWaiting
	case session.StatusStarting:
		return ColorTextMuted
	case session.StatusIdle:
		return ColorTextDim
	default: // dead / discovered
		return ColorTextMuted
	}
}

// relTime formats an RFC3339 timestamp as a compact age relative to now ("now",
// "5m", "2h", "3d"). Returns "" for an empty or unparseable timestamp.
func relTime(iso string) string {
	if iso == "" {
		return ""
	}
	t, err := time.Parse(time.RFC3339, iso)
	if err != nil {
		return ""
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours())/24)
	}
}

// clockTime renders an ISO timestamp as HH:MM:SS in the viewer's local zone.
func clockTime(ts string) string {
	if t, err := time.Parse(time.RFC3339, ts); err == nil {
		return t.Local().Format("15:04:05")
	}
	if i := strings.IndexByte(ts, 'T'); i >= 0 && len(ts) >= i+9 {
		return ts[i+1 : i+9] // unparseable: raw slice, server zone
	}
	return ts
}

func dateTime(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }

// isoDateTime is dateTime for an RFC3339 timestamp; "" for an unparseable one.
func isoDateTime(iso string) string {
	t, err := time.Parse(time.RFC3339, iso)
	if err != nil {
		return ""
	}
	return dateTime(t)
}

func shortSHA(sha string) string { return sha[:min(len(sha), 7)] }

func (m model) multiAgent() bool {
	seen := ""
	for _, s := range m.sessions {
		if s.Agent == "" || s.Agent == seen {
			continue
		}
		if seen != "" {
			return true
		}
		seen = s.Agent
	}
	return false
}

// cardChrome is a card's box-drawing glyph set: corners, horizontal, vertical.
type cardChrome struct{ tl, tr, bl, br, h, v string }

var (
	cardRounded = cardChrome{"╭", "╮", "╰", "╯", "─", "│"} // unfocused
	cardHeavy   = cardChrome{"┏", "┓", "┗", "┛", "━", "┃"} // focused
)

func cardTitled(titleLeft, titleRight string, body []string, cardW int, border color.Color, ch cardChrome, bottomLeft string, bottomColor color.Color) string {
	bs := lipgloss.NewStyle().Foreground(border)
	innerW := max(cardW-4, 10)
	lead, tail := ch.tl+ch.h+" ", " "+ch.h+ch.tr

	// Cap the title so the top edge keeps at least one rule dash and fits cardW.
	maxLeft := cardW - lipgloss.Width(lead) - lipgloss.Width(tail) - lipgloss.Width(titleRight) - 3
	if maxLeft < 1 {
		maxLeft = 1
	}
	titleLeft = truncateLine(titleLeft, maxLeft)

	dashN := cardW - lipgloss.Width(lead) - lipgloss.Width(titleLeft) - lipgloss.Width(titleRight) - lipgloss.Width(tail) - 2
	if dashN < 1 {
		dashN = 1
	}
	top := bs.Render(lead) + titleLeft + " " + bs.Render(strings.Repeat(ch.h, dashN)) + " " +
		titleRight + bs.Render(tail)

	rows := []string{top}
	for _, line := range body {
		content := truncateLine(line, innerW)
		pad := max(0, innerW-lipgloss.Width(content))
		rows = append(rows, bs.Render(ch.v+" ")+content+strings.Repeat(" ", pad)+bs.Render(" "+ch.v))
	}
	rows = append(rows, cardBottom(ch, bs, cardW, bottomLeft, bottomColor))
	return strings.Join(rows, "\n")
}

func cardBottom(ch cardChrome, bs lipgloss.Style, cardW int, label string, labelColor color.Color) string {
	if label == "" {
		return bs.Render(ch.bl + strings.Repeat(ch.h, cardW-2) + ch.br)
	}
	trail := " " + ch.h + ch.br // e.g. " ─╯"
	maxLabel := max(1, cardW-lipgloss.Width(ch.bl)-2-lipgloss.Width(trail))
	label = truncateLine(label, maxLabel)
	labeled := lipgloss.NewStyle().Foreground(labelColor).Render(label)
	dashN := cardW - lipgloss.Width(ch.bl) - lipgloss.Width(label) - 1 - lipgloss.Width(trail)
	if dashN < 1 {
		dashN = 1
	}
	return bs.Render(ch.bl+strings.Repeat(ch.h, dashN)+" ") + labeled + bs.Render(trail)
}

// detailGutter is the width of the cursor gutter (bar + space) every entry block
// starts with, used to align detail lines (breadcrumb, header) with entry text.
const detailGutter = 2

func teamColor(name string) color.Color {
	switch name {
	case "blue":
		return ColorTeamBlue
	case "green":
		return ColorTeamGreen
	case "red":
		return ColorTeamRed
	case "yellow":
		return ColorTeamYellow
	case "purple":
		return ColorTeamPurple
	case "cyan":
		return ColorTeamCyan
	case "orange":
		return ColorTeamOrange
	case "pink":
		return ColorTeamPink
	default:
		return ColorAccent
	}
}
