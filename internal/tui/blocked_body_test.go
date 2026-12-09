package tui

import (
	"encoding/json"
	"image/color"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/session"
)

func blockedSession(ix *session.Interaction) session.Session {
	return session.Session{
		ID: "n1:s1", Agent: "claude", Status: session.StatusAwaitingInput, Repo: "argus", Name: "refactor-store",
		Interaction: ix,
	}
}

func blockedLines(m model, s session.Session, w int) []string {
	ls := plainLines(m.blockedBody(s, w, false))
	for i, l := range ls {
		ls[i] = strings.TrimRight(l, " ")
	}
	return ls
}

func TestBlockedBodyPermission(t *testing.T) {
	m := cardModel(styleStripe)
	s := blockedSession(&session.Interaction{
		Kind: session.InteractionPermission, ToolName: "Bash",
		ToolInput: `{"command":"rm -rf build && make"}`, Message: "Run the build again",
	})
	got := blockedLines(m, s, 46)
	if len(got) != 5 {
		t.Fatalf("body = %q, want 5 lines", got)
	}
	if !strings.Contains(got[0], "argus") {
		t.Errorf("header = %q", got[0])
	}
	if got[1] != "refactor-store" {
		t.Errorf("name = %q", got[1])
	}
	if !strings.HasSuffix(got[2], "Permission: Bash") {
		t.Errorf("kind line = %q", got[2])
	}
	if got[3] != "Run the build again" {
		t.Errorf("message = %q", got[3])
	}
	if got[4] != " rm -rf build && make" {
		t.Errorf("preview = %q", got[4])
	}
}

func TestBlockedBodyQuestionOptions(t *testing.T) {
	m := cardModel(styleStripe)
	s := blockedSession(&session.Interaction{
		Kind: session.InteractionQuestion,
		Questions: []session.QuestionSpec{
			{Question: "Which one?", Options: []string{"A", "B", "C", "D", "E"}},
			{Question: "And then?"},
		},
	})
	got := blockedLines(m, s, 46)
	if !strings.HasSuffix(got[2], "Question · 1 of 2") {
		t.Errorf("kind line = %q", got[2])
	}
	if got[3] != "Which one?" {
		t.Errorf("question = %q", got[3])
	}
	if got[4] != "A  B  C  +2" {
		t.Errorf("options = %q", got[4])
	}
}

func TestBlockedBodyMessageRepeatsLabel(t *testing.T) {
	m := cardModel(styleStripe)
	s := blockedSession(&session.Interaction{
		Kind: session.InteractionQuestion, Message: "Questions",
		Questions: []session.QuestionSpec{{Question: "Which one?"}},
	})
	got := blockedLines(m, s, 46)
	if len(got) != 4 || got[3] != "Which one?" {
		t.Errorf("body = %q, want no message line", got)
	}
}

func TestBlockedBodyPlan(t *testing.T) {
	m := cardModel(styleStripe)
	s := blockedSession(&session.Interaction{Kind: session.InteractionPlan, Plan: "# Plan\n\n- one\n- two\n- three"})
	got := blockedLines(m, s, 46)
	if want := []string{" # Plan", " - one", " - two"}; strings.Join(got[3:], "|") != strings.Join(want, "|") {
		t.Errorf("preview = %q, want %q", got[3:], want)
	}
	if !strings.HasSuffix(got[2], "Plan review") {
		t.Errorf("kind line = %q", got[2])
	}
}

func TestBlockedBodyPreviewClipped(t *testing.T) {
	var cmd []string
	for i := 0; i < 10; i++ {
		cmd = append(cmd, strings.Repeat("x", 200))
	}
	for _, style := range []statusStyle{styleStripe, styleFilled} {
		m := cardModel(style)
		s := blockedSession(&session.Interaction{
			Kind: session.InteractionPermission, ToolInput: `{"command":"` + strings.Join(cmd, `\n`) + `"}`,
		})
		got := plainLines(m.blockedBody(s, 40, false))
		prev := got[3:]
		if len(prev) != 3 {
			t.Fatalf("style %v: preview lines = %d, want 3: %q", style, len(prev), got)
		}
		for _, l := range prev {
			if lipgloss.Width(l) > 40 {
				t.Errorf("preview width %d > 40: %q", lipgloss.Width(l), l)
			}
		}
	}
}

func TestBlockedPreviewPlainInput(t *testing.T) {
	ix := &session.Interaction{Kind: session.InteractionPermission, ToolInput: `{"file_path":"/a"}`}
	if got := blockedPreview(ix); len(got) != 1 || got[0] != `{"file_path":"/a"}` {
		t.Errorf("preview = %q", got)
	}
}

func TestSessionCardPicksBlockedBody(t *testing.T) {
	m := cardModel(styleStripe)
	s := blockedSession(&session.Interaction{Kind: session.InteractionPermission, ToolName: "Bash"})
	if out := ansi.Strip(m.sessionCard(s, false, 60, false, false)); !strings.Contains(out, "Permission") {
		t.Errorf("blocked card lacks the kind line:\n%s", out)
	}
	s.Interaction = nil
	if out := ansi.Strip(m.sessionCard(s, false, 60, false, false)); strings.Contains(out, "Permission") {
		t.Errorf("awaiting card without an interaction shows the blocked body:\n%s", out)
	}
}

func fgParams(c color.Color) string {
	s := lipgloss.NewStyle().Foreground(c).Render("x")
	return strings.TrimSuffix(strings.TrimPrefix(s[:strings.Index(s, "x")], "\x1b["), "m")
}

func blockedPerm() session.Session {
	s := blockedSession(&session.Interaction{
		Kind: session.InteractionPermission, ToolName: "Bash", ToolInput: `{"command":"make"}`,
	})
	s.NodeLabel = "devbox"
	s.Summary = &session.Summary{LastActivity: agoISO(2 * time.Minute)}
	return s
}

func TestBlockedQuietPreviewIsInset(t *testing.T) {
	for _, selected := range []bool{false, true} {
		m := cardModel(styleStripe)
		card := m.sessionCard(blockedPerm(), selected, 50, false, false)
		if !painted(card, "▗", ColorBlocked) {
			t.Errorf("selected=%v: stripe is not painted ColorBlocked", selected)
		}
		inner := m.cardInnerWidth(50)
		bg := ColorSurface
		if selected {
			bg = ColorSurfaceRaised
		}
		surface := bgPrefix(bg)
		var prev, body string
		for _, r := range strings.Split(card, "\n") {
			switch {
			case strings.Contains(ansi.Strip(r), "make"):
				prev = r
			case strings.Contains(ansi.Strip(r), "Permission"):
				body = r
			}
		}
		if !strings.Contains(body, surface) {
			t.Fatalf("selected=%v: a body row carries no surface background: %q", selected, body)
		}
		i := strings.Index(prev, "\x1b[49m")
		if i < 0 {
			t.Fatalf("selected=%v: preview row does not set the default background: %q", selected, prev)
		}
		span := prev[i+len("\x1b[49m"):]
		j := strings.Index(span, surface)
		if j < 0 {
			t.Fatalf("selected=%v: surface is not restored after the preview: %q", selected, prev)
		}
		if w := lipgloss.Width(span[:j]); w != inner {
			t.Errorf("selected=%v: inset span is %d cells, want %d (surface leaked inside): %q", selected, w, inner, span[:j])
		}
	}
}

// The filled blocked card uses the plain surface, so its preview is inset
// with the default background, as in the other styles.
func TestBlockedFilledPreviewIsInset(t *testing.T) {
	m := cardModel(styleFilled)
	card := m.sessionCard(blockedPerm(), false, 50, false, false)
	if !hasBg(card, ColorSurface) {
		t.Error("filled blocked card lacks the card surface")
	}
	var prev string
	for _, r := range strings.Split(card, "\n") {
		if strings.Contains(ansi.Strip(r), "make") {
			prev = r
		}
	}
	if !strings.Contains(prev, "\x1b[49m") {
		t.Errorf("filled preview row is not inset: %q", prev)
	}
}

func TestBlockedCardFrame(t *testing.T) {
	m := cardModel(styleFilled)
	card := m.sessionCard(blockedPerm(), false, 50, false, false)
	if !strings.Contains(card, fgParams(ColorBlocked)) {
		t.Error("mark is not painted ColorBlocked")
	}
	s := blockedPerm()
	if head := m.blockedBody(s, 46, false)[0]; !painted(head, statusGlyph(s.Status), ColorBlocked) {
		t.Errorf("header mark is not painted ColorBlocked: %q", head)
	}
	if !strings.Contains(card, fgParams(ColorBlockedBorder)) {
		t.Error("filled card border is not ColorBlockedBorder")
	}
	if !hasBg(card, ColorSurface) {
		t.Error("blocked card should use the card surface")
	}

	off := blockedPerm()
	off.Offline = true
	card = m.sessionCard(off, false, 50, false, false)
	if !strings.Contains(ansi.Strip(card), "○") {
		t.Error("offline blocked card lacks the ○ mark")
	}
	if strings.Contains(card, fgParams(ColorBlocked)) {
		t.Error("offline blocked card still paints ColorBlocked")
	}
}

func TestBlockedTrailing(t *testing.T) {
	node := Icon.Node.Glyph
	quiet := cardModel(styleStripe)
	s := blockedPerm()
	if h := plainLines(quiet.blockedBody(s, 46, true))[0]; !strings.Contains(h, "2m") || !strings.Contains(h, node) {
		t.Errorf("quiet header = %q, want time and node", h)
	}
	if h := plainLines(quiet.blockedBody(s, 46, false))[0]; !strings.Contains(h, "2m") || strings.Contains(h, node) {
		t.Errorf("quiet header without node = %q", h)
	}
	filled := cardModel(styleFilled)
	if h := plainLines(filled.blockedBody(s, 46, true))[0]; !strings.Contains(h, "2m") || !strings.Contains(h, node) {
		t.Errorf("filled header = %q, want time and node", h)
	}
}

func TestBlockedBodyEdges(t *testing.T) {
	m := cardModel(styleStripe)
	cases := map[string]*session.Interaction{
		"question without questions": {Kind: session.InteractionQuestion},
		"question without options":   {Kind: session.InteractionQuestion, Questions: []session.QuestionSpec{{Question: "Which?"}}},
		"empty plan":                 {Kind: session.InteractionPlan},
		"permission without input":   {Kind: session.InteractionPermission},
	}
	for name, ix := range cases {
		got := blockedLines(m, blockedSession(ix), 46)
		if len(got) == 0 {
			t.Errorf("%s: empty body", name)
		}
		for _, l := range got {
			if strings.TrimSpace(l) == "" {
				t.Errorf("%s: blank row in %q", name, got)
			}
			if w := lipgloss.Width(l); w > 46 {
				t.Errorf("%s: row %q is %d wide, want <= 46", name, l, w)
			}
		}
	}
	long := blockedSession(&session.Interaction{
		Kind: session.InteractionPermission, Message: "a b c d e f g",
		ToolInput: `{"command":"echo hi"}`,
	})
	for _, w := range []int{-1, 0, 1, 2, 3} {
		m.blockedBody(long, w, true) // must not panic
	}
	for _, cardW := range []int{0, 1, 2, 3, 5, 8} {
		for _, l := range strings.Split(m.sessionCard(long, false, cardW, false, true), "\n") {
			if lipgloss.Width(l) > cardW {
				t.Errorf("cardW=%d: row %q is %d wide", cardW, ansi.Strip(l), lipgloss.Width(l))
			}
		}
	}
}

func TestBlockedPreviewHugeInput(t *testing.T) {
	in := `{"command":"` + strings.Repeat("x", 2*maxParsedInput) + `"}`
	got := blockedPreview(&session.Interaction{Kind: session.InteractionPermission, ToolInput: in})
	if len(got) != 1 || len(got[0]) > 1000 {
		t.Errorf("preview = %d lines", len(got))
	}
	plan := blockedPreview(&session.Interaction{Kind: session.InteractionPlan, Plan: strings.Repeat("é", 2000)})
	if len(plan) != 1 || len(plan[0]) > 1000 || !utf8.ValidString(plan[0]) {
		t.Errorf("plan preview bad: %d lines", len(plan))
	}
}

func TestBlockedPreviewStripsControls(t *testing.T) {
	cmd := "echo \x1b[2J\x1b]0;title\x07 a\ab\bc"
	in, _ := json.Marshal(map[string]string{"command": cmd})
	s := blockedSession(&session.Interaction{
		Kind: session.InteractionPermission, ToolName: "Bash", ToolInput: string(in),
	})
	for _, style := range []statusStyle{styleStripe, styleFilled} {
		m := cardModel(style)
		lines := m.blockedBody(s, 40, false)
		last := lines[len(lines)-1]
		if strings.Contains(last, "\x1b[2J") || strings.Contains(last, "\x1b]") || strings.ContainsAny(last, "\a\b") {
			t.Errorf("preview keeps control characters: %q", last)
		}
		if w := lipgloss.Width(last); w != 40 {
			t.Errorf("preview is %d wide, want 40: %q", w, last)
		}
		if !strings.Contains(plainLines([]string{last})[0], "echo") {
			t.Errorf("preview lost its text: %q", last)
		}
	}
}
