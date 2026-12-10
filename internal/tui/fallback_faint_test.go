package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/colorprofile"

	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/transcript"
)

// dimMarks draws marks, labels and icons in the dim and muted colors: an idle
// card's mark, a history card's mark, an unknown agent's label, an idle
// status section icon, and dim icons.
func dimMarks(t *testing.T) map[string][2]string {
	t.Helper()
	m := cardModel(styleStripe)
	hs := session.HistorySession{SessionID: "s1", Agent: "future-agent", LastActivity: "2026-01-01T00:00:00Z"}
	hist := m.historySessionCard(hs, false, 60, true)
	// The filled style puts the agent label on the title line.
	label := cardModel(styleFilled).historySessionCard(hs, false, 60, true)
	m.groupBy = groupByStatus
	idle := m.sessionSection(bodySession()).icon
	return map[string][2]string{
		"idle card mark":      {m.sessionCard(bodySession(), false, 60, false, false), "○"},
		"history card mark":   {hist, "○"},
		"unknown agent label": {strings.Split(label, "\n")[1], "future-agent"},
		"idle section icon":   {idle.Render(), idle.Glyph},
		"clock icon":          {Icon.Clock.Render(), Icon.Clock.Glyph},
		"muted dot icon":      {Icon.Dot.Render(), Icon.Dot.Glyph},
		"misc tool icon":      {Icon.Tool.Misc.Render(), Icon.Tool.Misc.Glyph},
		"other section icon":  {otherSection(Icon.Repo).icon.Render(), Icon.Repo.Glyph},
		"turn ended label":    {argusHeading(transcript.ArgusMessage{Kind: "turn_ended", ID: "m1"}, "", 60), "turn ended"},
		"settings tone dot":   {statusRow("Label", ToneDim, "text", 40), "●"},
	}
}

// The fallback has no dim colors, so marks, labels and icons in them are
// faint, as dim text is.
func TestFallbackDimMarksAreFaint(t *testing.T) {
	defer setTestTheme()
	initTheme(deriveTokens(termPalette{}, colorprofile.TrueColor))
	initIcons()
	initStyles()
	for name, c := range dimMarks(t) {
		if !faintAt(c[0], c[1]) {
			t.Errorf("%s is not faint: %q", name, c[0])
		}
	}
	// Icons in the primary and secondary text colors stay as they are.
	for name, ic := range map[string]StyledIcon{"expanded": Icon.Expanded, "node": Icon.Node, "user": Icon.User} {
		if s := ic.Render(); faintAt(s, ic.Glyph) {
			t.Errorf("%s icon is faint: %q", name, s)
		}
	}
	m := cardModel(styleStripe)
	if card := m.sessionCard(bodySession(), false, 60, false, false); !faintAt(card, "fix-login") {
		t.Errorf("the idle card title is not faint: %q", card)
	}
	active := bodySession()
	active.Status = session.StatusWorking
	if card := m.sessionCard(active, false, 60, false, false); faintAt(card, "fix-login") {
		t.Errorf("the working card title is faint: %q", card)
	}
	if _, st := agentLabel("opencode"); st.GetFaint() {
		t.Error("the OpenCode label is faint")
	}
}

func TestFullDimMarksAreNotFaint(t *testing.T) {
	for name, c := range dimMarks(t) {
		if faintAt(c[0], c[1]) {
			t.Errorf("%s is faint: %q", name, c[0])
		}
	}
}
