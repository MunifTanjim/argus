package tui

import (
	"testing"

	"github.com/charmbracelet/colorprofile"

	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/transcript"
)

// dimMarks draws marks, labels and icons in the dim and muted colors: an idle
// card's mark, an unknown agent's label, an idle status section icon, and dim
// icons.
func dimMarks(t *testing.T) map[string][2]string {
	t.Helper()
	m := cardModel(styleStripe)
	label, labelStyle := agentLabel("future-agent")
	m.groupBy = groupByStatus
	idle := m.sessionSection(bodySession()).icon
	return map[string][2]string{
		"idle card mark":      {m.sessionCard(bodySession(), false, 60, false, false), "○"},
		"unknown agent label": {labelStyle.Render(label), "future-agent"},
		"idle section icon":   {idle.Render(), idle.Glyph},
		"thinking icon":       {Icon.Thinking.Render(), Icon.Thinking.Glyph},
		"muted dot icon":      {Icon.Dot.Render(), Icon.Dot.Glyph},
		"misc tool icon":      {Icon.Tool.Misc.Render(), Icon.Tool.Misc.Glyph},
		"other section icon":  {otherSection(Icon.Repo).icon.Render(), Icon.Repo.Glyph},
		"turn ended icon":     {argusHeading(transcript.ArgusMessage{Kind: "turn_ended", ID: "m1"}, "", "", true, 60), Icon.Teammate.Glyph},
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
	for name, ic := range map[string]StyledIcon{"node": Icon.Node, "user": Icon.User} {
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
