package tui

import lipgloss "charm.land/lipgloss/v2"

// agentLabel returns a display label and its style, in the accent color, for
// a session's agent. Unknown agents fall back to the raw id in the dim color.
func agentLabel(agent string) (string, lipgloss.Style) {
	accent := lipgloss.NewStyle().Foreground
	switch agent {
	case "":
		return "", lipgloss.NewStyle()
	case "claude":
		return "Claude", accent(ColorAgentClaude)
	case "codex":
		return "Codex", accent(ColorAgentCodex)
	case "antigravity":
		return "Antigravity", accent(ColorAgentAntigravity)
	case "opencode":
		return "OpenCode", accent(ColorAgentOpenCode)
	case "pi":
		return "Pi", accent(ColorAgentPi)
	default:
		return agent, fgStyle(ColorTextDim)
	}
}
