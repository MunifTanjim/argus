package tui

import (
	"testing"

	lipgloss "charm.land/lipgloss/v2"
)

func TestAgentLabel(t *testing.T) {
	cases := []struct {
		agent     string
		wantLabel string
	}{
		{"claude", "Claude"},
		{"codex", "Codex"},
		{"antigravity", "Antigravity"},
		{"opencode", "OpenCode"},
		{"pi", "Pi"},
		{"future-agent", "future-agent"}, // unknown: raw id
		{"", ""},                         // empty: no label
	}
	for _, tc := range cases {
		label, st := agentLabel(tc.agent)
		if label != tc.wantLabel {
			t.Errorf("agentLabel(%q) label = %q, want %q", tc.agent, label, tc.wantLabel)
		}
		_, none := st.GetForeground().(lipgloss.NoColor)
		colored := !none
		if tc.agent == "" && colored {
			t.Errorf("agentLabel(\"\") foreground = %v, want none", st.GetForeground())
		}
		if tc.agent != "" && !colored {
			t.Errorf("agentLabel(%q) has no foreground", tc.agent)
		}
	}
}
