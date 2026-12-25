package tui

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/registry"
	"github.com/MunifTanjim/argus/internal/session"
)

func promptModel(ix *session.Interaction) model {
	m := testModel()
	m.sessions = map[string]session.Session{
		"s1": {
			ID:          "s1",
			Status:      session.StatusAwaitingInput,
			Tmux:        session.TmuxLocation{PaneID: "%1", Server: session.TmuxServerDefault},
			Frontend:    session.FrontendTmux,
			Input:       session.InputPane,
			Interaction: ix,
			CanPrompt:   ix == nil || ix.Kind == session.InteractionIdle,
		},
	}
	m = withLive(m, "s1")
	m = withFocus(m, sessionDock)
	m.dock.resetPromptState()
	m.dock.loadReplyDraft(&ctx{m: &m}, "s1")
	if ix != nil && ix.Kind == session.InteractionQuestion {
		m.dock.ensurePromptState(len(ix.Questions))
	}
	return m
}

// question builds a single-question interaction.
func question(q session.QuestionSpec) *session.Interaction {
	return &session.Interaction{Kind: session.InteractionQuestion, Questions: []session.QuestionSpec{q}}
}

func TestPromptPermissionComposeThenSubmit(t *testing.T) {
	m := promptModel(&session.Interaction{
		Kind: session.InteractionPermission, ToolName: "Bash",
		Options: []session.DecisionOption{
			{Label: "Allow", Value: "allow"},
			{Label: "Deny", Value: "deny", Reject: true},
		},
	})

	// Navigating to "Deny" only changes the local draft; nothing is sent.
	res, cmd := m.runKey(tea.KeyPressMsg{Code: tea.KeyDown})
	m = res.(model)
	if m.dock.decisionSel != 1 || cmd != nil {
		t.Fatalf("down: sel=%d cmd=%v (nothing should be sent yet)", m.dock.decisionSel, cmd)
	}
	// Typing fills the deny reason locally.
	res, _ = m.runKey(tea.KeyPressMsg{Text: "x", Code: 'x'})
	m = res.(model)
	if m.dock.reason.Value() != "x" || m.focused != sessionDock {
		t.Fatalf("typing reason: text=%q focus=%v", m.dock.reason.Value(), m.focused)
	}
	// Only Enter submits and returns to the history.
	res, cmd = m.runKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = res.(model)
	if m.focused != mainPane || cmd == nil {
		t.Errorf("submit: focus=%v cmd=%v", m.focused, cmd)
	}
}

func TestRejectInputShowsFullPlaceholder(t *testing.T) {
	ix := &session.Interaction{
		Kind: session.InteractionPermission, ToolName: "Bash",
		Options: []session.DecisionOption{
			{Label: "Allow", Value: "allow"},
			{Label: "Deny", Value: "deny", Reject: true, Placeholder: "Tell Claude why"},
		},
	}
	m := promptModel(ix)
	m.dock.decisionSel = 1 // Deny
	// The cursor covers the first char, so the tail is what the width bug used to drop.
	if out := m.dock.rejectInput(ix, 60); !strings.Contains(out, "ell Claude why") {
		t.Fatalf("deny reason should show the full placeholder, got %q", out)
	}
}

func TestIdleDockPanelessEnterIsSilent(t *testing.T) {
	m := promptModel(&session.Interaction{Kind: session.InteractionIdle})
	// Paneless vscode session: the idle dock is informational, not a composer.
	m.sessions["s1"] = session.Session{
		ID:          "s1",
		Status:      session.StatusAwaitingInput,
		Frontend:    session.FrontendVSCode,
		Interaction: &session.Interaction{Kind: session.InteractionIdle},
	}

	res, cmd := m.runKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = res.(model)
	if m.flash != "" {
		t.Errorf("enter on the informational idle dock must not flash, got %q", m.flash)
	}
	if cmd != nil {
		t.Errorf("enter on the informational idle dock must be a no-op, got cmd %v", cmd)
	}
}

func TestPromptQuestionSelect(t *testing.T) {
	m := promptModel(question(session.QuestionSpec{Question: "Pick", Options: []string{"A", "B"}}))
	res, _ := m.runKey(tea.KeyPressMsg{Code: tea.KeyDown})
	m = res.(model)
	if m.dock.qSel(0) != 1 {
		t.Fatalf("sel=%d want 1", m.dock.qSel(0))
	}
	// Single question → Enter submits directly.
	res, cmd := m.runKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = res.(model)
	if m.focused != mainPane || cmd == nil {
		t.Errorf("submit: focus=%v cmd=%v", m.focused, cmd)
	}
}

func TestPromptMultiSelectToggle(t *testing.T) {
	m := promptModel(question(session.QuestionSpec{
		Question: "Pick many", Options: []string{"A", "B", "C"}, MultiSelect: true,
	}))
	// space toggles the highlighted option without submitting.
	res, cmd := m.runKey(tea.KeyPressMsg{Code: ' '})
	m = res.(model)
	if !m.dock.qToggles(0)[0] || cmd != nil {
		t.Fatalf("toggle: toggles=%v cmd=%v", m.dock.qToggles(0), cmd)
	}
}

func TestPromptIdleTextComposeThenSubmit(t *testing.T) {
	m := promptModel(&session.Interaction{Kind: session.InteractionIdle})
	for _, r := range "hi" {
		res, _ := m.runKey(tea.KeyPressMsg{Text: string(r), Code: r})
		m = res.(model)
	}
	if m.dock.reply.Value() != "hi" {
		t.Fatalf("reply=%q want hi", m.dock.reply.Value())
	}
	res, cmd := m.runKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = res.(model)
	if cmd == nil || m.focused != sessionDock || m.dock.reply.Value() != "" {
		t.Errorf("idle submit: cmd=%v focus=%v text=%q", cmd, m.focused, m.dock.reply.Value())
	}
}

func TestPromptIdleEmptySubmitDoesNothing(t *testing.T) {
	m := promptModel(&session.Interaction{Kind: session.InteractionIdle})
	res, cmd := m.runKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = res.(model)
	if cmd != nil || m.focused != sessionDock || m.flash != "" {
		t.Errorf("empty submit: cmd=%v focus=%v flash=%q (want nothing)", cmd, m.focused, m.flash)
	}
}

func TestPromptIdleShiftEnterInsertsNewline(t *testing.T) {
	// Kitty disambiguation (always on in Bubble Tea v2) makes shift+enter
	// stringify distinctly; guards the key the composer matches on.
	if got := (tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift}).String(); got != "shift+enter" {
		t.Fatalf("shift+enter String() = %q, want shift+enter", got)
	}

	m := promptModel(&session.Interaction{Kind: session.InteractionIdle})
	type step struct {
		msg  tea.KeyPressMsg
		want string
	}
	for _, s := range []step{
		{tea.KeyPressMsg{Text: "a", Code: 'a'}, "a"},
		{tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift}, "a\n"},
		{tea.KeyPressMsg{Text: "b", Code: 'b'}, "a\nb"},
	} {
		res, _ := m.runKey(s.msg)
		m = res.(model)
		if m.focused != sessionDock {
			t.Fatalf("unexpected submit on %v", s.msg)
		}
		if m.dock.reply.Value() != s.want {
			t.Fatalf("reply=%q want %q", m.dock.reply.Value(), s.want)
		}
	}
	if m.focused != sessionDock {
		t.Errorf("focus moved off dock before submit: %v", m.focused)
	}

	// Plain Enter submits the whole multi-line buffer.
	res, cmd := m.runKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = res.(model)
	if cmd == nil || m.focused != sessionDock || m.dock.reply.Value() != "" {
		t.Errorf("multiline submit: cmd=%v focus=%v text=%q", cmd, m.focused, m.dock.reply.Value())
	}
}

// Rendering shares the textarea viewport by pointer, so a render between
// keystrokes must not scroll earlier lines out of the composer.
func TestIdleReplyKeepsEarlierLinesAcrossRenders(t *testing.T) {
	m := promptModel(&session.Interaction{Kind: session.InteractionIdle})
	feed := func(msg tea.KeyPressMsg) {
		res, _ := m.runKey(msg)
		m = res.(model)
		_ = m.dock.dockBody(&ctx{m: &m}, 6) // force a render that touches the shared viewport
	}
	for _, r := range "one" {
		feed(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	feed(tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift})
	for _, r := range "two" {
		feed(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if out := m.dock.dockBody(&ctx{m: &m}, 6); !strings.Contains(out, "one") || !strings.Contains(out, "two") {
		t.Fatalf("composer dropped a line across renders: %q", out)
	}
}

func TestPromptIdlePasteAppendsMultiline(t *testing.T) {
	m := promptModel(&session.Interaction{Kind: session.InteractionIdle})
	res, _ := m.Update(tea.PasteMsg{Content: "x\ny"})
	m = res.(model)
	if m.dock.reply.Value() != "x\ny" {
		t.Fatalf("after paste reply=%q want %q", m.dock.reply.Value(), "x\ny")
	}
}

func TestQuestionCustomAnswerPaste(t *testing.T) {
	ix := question(session.QuestionSpec{Question: "Q", Options: []string{"A"}})
	q := &ix.Questions[0]
	m := promptModel(ix)
	m.dock.sel[0] = otherIndex(q) // activate the custom field
	res, _ := m.Update(tea.PasteMsg{Content: "pasted"})
	m = res.(model)
	if m.dock.qText(0) != "pasted" {
		t.Fatalf("paste into custom answer = %q, want pasted", m.dock.qText(0))
	}
}

func TestDenyReasonPaste(t *testing.T) {
	ix := &session.Interaction{
		Kind: session.InteractionPermission, ToolName: "Bash",
		Options: []session.DecisionOption{
			{Label: "Allow", Value: "allow"},
			{Label: "Deny", Value: "deny", Reject: true},
		},
	}
	m := promptModel(ix)
	m.dock.decisionSel = 1 // Deny (reject) → reason field active
	res, _ := m.Update(tea.PasteMsg{Content: "because"})
	m = res.(model)
	if m.dock.reason.Value() != "because" {
		t.Fatalf("paste into deny reason = %q, want because", m.dock.reason.Value())
	}
}

func TestPromptPasteIgnoredWhenComposerInactive(t *testing.T) {
	m := promptModel(&session.Interaction{Kind: session.InteractionIdle})
	m = withFocus(m, mainPane) // dock not focused → composer inactive
	res, _ := m.Update(tea.PasteMsg{Content: "x\ny"})
	m = res.(model)
	if m.dock.reply.Value() != "" {
		t.Fatalf("paste leaked into inactive composer: %q", m.dock.reply.Value())
	}
}

func TestPromptViewRenders(t *testing.T) {
	m := promptModel(question(session.QuestionSpec{Question: "Pick one", Options: []string{"Alpha", "Beta"}}))
	out := m.dock.promptBody(&ctx{m: &m})
	for _, want := range []string{"Pick one", "Alpha", "Beta"} {
		if !strings.Contains(out, want) {
			t.Errorf("promptBody missing %q in:\n%s", want, out)
		}
	}
}

func TestSingleQuestionHeaderChip(t *testing.T) {
	m := promptModel(question(session.QuestionSpec{
		Header: "Database", Question: "Pick one", Options: []string{"A", "B"},
	}))
	if out := m.dock.promptBody(&ctx{m: &m}); !strings.Contains(out, "Database") {
		t.Errorf("single-question heading should show the header chip:\n%s", out)
	}
}

func TestPreviewBoxClips(t *testing.T) {
	content := "line1\nline2\nline3\nline4\nline5"
	// height 5 → 3 inner rows; the 5-line content must clip with a "more" marker.
	out := previewBox(content, 20, 5)
	if !strings.Contains(out, "line1") {
		t.Errorf("previewBox dropped the first line:\n%s", out)
	}
	if !strings.Contains(out, "more") {
		t.Errorf("previewBox should mark clipped content:\n%s", out)
	}
	if strings.Contains(out, "line5") {
		t.Errorf("previewBox should not render clipped lines:\n%s", out)
	}
	if got := strings.Count(out, "\n") + 1; got > 5 {
		t.Errorf("previewBox rendered %d rows > height 5", got)
	}
	wide := previewBox(strings.Repeat("x", 100), 20, 4)
	for _, line := range strings.Split(wide, "\n") {
		if lipgloss.Width(line) > 20 {
			t.Errorf("previewBox line wider than 20: %q (%d)", line, lipgloss.Width(line))
		}
	}
}

func TestQuestionOptionDescriptionsRender(t *testing.T) {
	m := promptModel(question(session.QuestionSpec{
		Question:           "Pick one",
		Options:            []string{"Alpha", "Beta"},
		OptionDescriptions: []string{"the first one", "the second one"},
	}))
	out := m.dock.promptBody(&ctx{m: &m})
	for _, want := range []string{"Alpha", "the first one", "Beta", "the second one"} {
		if !strings.Contains(out, want) {
			t.Errorf("promptBody missing %q in:\n%s", want, out)
		}
	}
}

func TestQuestionCustomAnswerInlineRender(t *testing.T) {
	ix := question(session.QuestionSpec{Question: "Q", Options: []string{"A", "B"}})
	q := &ix.Questions[0]

	// Other row selected with typed text: the row itself shows the text inline.
	m := promptModel(ix)
	m.dock.sel[0] = otherIndex(q)
	m.dock.text[0].SetValue("mydb")
	out := m.dock.promptBody(&ctx{m: &m})
	if !strings.Contains(out, "mydb") {
		t.Errorf("inline custom: missing typed text in:\n%s", out)
	}
	if strings.Contains(out, "type your own…") {
		t.Errorf("inline custom: stale placeholder still shown in:\n%s", out)
	}

	// Other row selected with empty text: the field replaces the placeholder label.
	m = promptModel(ix)
	m.dock.sel[0] = otherIndex(q)
	m.dock.text[0].SetValue("")
	if out := m.dock.promptBody(&ctx{m: &m}); strings.Contains(out, "type your own…") {
		t.Errorf("inline custom (empty active): placeholder should be replaced by the field in:\n%s", out)
	}
}

func TestQuestionAnswers(t *testing.T) {
	ix := question(session.QuestionSpec{Question: "Q", Options: []string{"A", "B"}})
	q := &ix.Questions[0]

	// Committed "type your own" + typed text → custom answer value.
	m := promptModel(ix)
	m.dock.chosen[0] = otherIndex(q)
	m.dock.text[0].SetValue("my custom")
	if p := m.dock.questionAnswers(ix); p.Answers["Q"] != "my custom" {
		t.Fatalf("custom: answers=%v", p.Answers)
	}

	// Committed custom with no text → omitted (unanswered).
	m = promptModel(ix)
	m.dock.chosen[0] = otherIndex(q)
	m.dock.text[0].SetValue("   ")
	if p := m.dock.questionAnswers(ix); len(p.Answers) != 0 {
		t.Errorf("empty custom should be omitted: %v", p.Answers)
	}

	// Committed predefined option.
	m = promptModel(ix)
	m.dock.chosen[0] = 1
	if p := m.dock.questionAnswers(ix); p.Answers["Q"] != "B" {
		t.Fatalf("predefined: answers=%v", p.Answers)
	}
}

func TestQuestionMultiSelectWithCustom(t *testing.T) {
	ix := question(session.QuestionSpec{Question: "Q", Options: []string{"A", "B"}, MultiSelect: true})
	q := &ix.Questions[0]
	m := promptModel(ix)
	m.dock.toggles[0][0] = true             // "A"
	m.dock.toggles[0][otherIndex(q)] = true // custom
	m.dock.text[0].SetValue("extra")
	p := m.dock.questionAnswers(ix)
	got, _ := p.Answers["Q"].([]string)
	has := func(s string) bool {
		for _, v := range got {
			if v == s {
				return true
			}
		}
		return false
	}
	if !has("A") || !has("extra") {
		t.Fatalf("multi custom answers = %v, want A + extra", got)
	}
}

// -- Multi-question tabbed panel ----------------------------------------------

func multiQuestion() *session.Interaction {
	return &session.Interaction{Kind: session.InteractionQuestion, Questions: []session.QuestionSpec{
		{Header: "Database", Question: "Which DB?", Options: []string{"Postgres", "SQLite"}},
		{Header: "Cache", Question: "Which cache?", Options: []string{"Redis", "Memory"}},
	}}
}

func TestMultiQuestionTabBarRenders(t *testing.T) {
	m := promptModel(multiQuestion())
	out := m.dock.promptBody(&ctx{m: &m})
	for _, want := range []string{"Database", "Cache", "Submit"} {
		if !strings.Contains(out, want) {
			t.Errorf("tab bar missing %q in:\n%s", want, out)
		}
	}
}

func TestMultiQuestionFooterLabelsBothTabKeys(t *testing.T) {
	m := promptModel(multiQuestion())
	if h := m.helpBinding(promptKeys.TabPrev).Help(); h.Key != "←/→" || h.Desc != "tabs" {
		t.Errorf("question tabs label = %q %q, want ←/→ tabs", h.Key, h.Desc)
	}
}

func TestMultiQuestionTabNavigation(t *testing.T) {
	m := promptModel(multiQuestion())
	// right advances the tab, left goes back, both clamp.
	res, _ := m.runKey(tea.KeyPressMsg{Code: tea.KeyRight})
	m = res.(model)
	if m.dock.tab != 1 {
		t.Fatalf("right: tab=%d want 1", m.dock.tab)
	}
	res, _ = m.runKey(tea.KeyPressMsg{Code: tea.KeyLeft})
	m = res.(model)
	if m.dock.tab != 0 {
		t.Fatalf("left: tab=%d want 0", m.dock.tab)
	}
}

func TestMultiQuestionEnterAdvancesThenSubmit(t *testing.T) {
	m := promptModel(multiQuestion())

	// Enter on Q0 commits it and focuses the next tab (does not submit).
	res, cmd := m.runKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = res.(model)
	if m.dock.tab != 1 || cmd != nil || !m.dock.qAnswered(&ctx{m: &m}, 0) {
		t.Fatalf("after Q0 enter: tab=%d cmd=%v answered0=%v", m.dock.tab, cmd, m.dock.qAnswered(&ctx{m: &m}, 0))
	}

	// Pick the second option on Q1, then Enter lands on the Submit tab.
	res, _ = m.runKey(tea.KeyPressMsg{Code: tea.KeyDown})
	m = res.(model)
	res, cmd = m.runKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = res.(model)
	if !m.dock.onSubmitTab(&ctx{m: &m}) || cmd != nil {
		t.Fatalf("after Q1 enter: tab=%d onSubmit=%v cmd=%v", m.dock.tab, m.dock.onSubmitTab(&ctx{m: &m}), cmd)
	}

	// The review lists both headers; Enter on Submit sends all answers.
	out := m.dock.promptBody(&ctx{m: &m})
	if !strings.Contains(out, "Submit") || !strings.Contains(out, "Postgres") || !strings.Contains(out, "Memory") {
		t.Errorf("submit review missing answers:\n%s", out)
	}
	res, cmd = m.runKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = res.(model)
	if cmd == nil || m.focused != mainPane {
		t.Errorf("submit all: cmd=%v focus=%v", cmd, m.focused)
	}
}

func TestMultiQuestionAnswersIndependent(t *testing.T) {
	ix := multiQuestion()
	m := promptModel(ix)
	m.dock.chosen[0] = 0 // Postgres
	m.dock.chosen[1] = 1 // Memory
	p := m.dock.questionAnswers(ix)
	if p.Answers["Which DB?"] != "Postgres" || p.Answers["Which cache?"] != "Memory" {
		t.Fatalf("independent answers: %v", p.Answers)
	}
}

// TestNavigationDoesNotSelect verifies arrows only move the highlight; Enter commits.
func TestNavigationDoesNotSelect(t *testing.T) {
	ix := multiQuestion()
	m := promptModel(ix)

	// Move the highlight on Q0 with ↓; do NOT press Enter.
	res, _ := m.runKey(tea.KeyPressMsg{Code: tea.KeyDown})
	m = res.(model)
	if m.dock.qSel(0) != 1 {
		t.Fatalf("highlight should move: qSel=%d", m.dock.qSel(0))
	}
	if m.dock.qAnswered(&ctx{m: &m}, 0) {
		t.Error("navigating must not answer the question")
	}
	if p := m.dock.questionAnswers(ix); len(p.Answers) != 0 {
		t.Errorf("navigation produced an answer: %v", p.Answers)
	}
	if got := m.dock.answerSummary(&ix.Questions[0], 0); !strings.Contains(got, "not answered") {
		t.Errorf("review should show (not answered), got %q", got)
	}

	// Enter commits the highlighted option.
	res, _ = m.runKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = res.(model)
	if !m.dock.qAnswered(&ctx{m: &m}, 0) || m.dock.qChosen(0) != 1 {
		t.Fatalf("Enter should select: answered=%v chosen=%d", m.dock.qAnswered(&ctx{m: &m}, 0), m.dock.qChosen(0))
	}
	if p := m.dock.questionAnswers(ix); p.Answers["Which DB?"] != "SQLite" {
		t.Errorf("committed answer: %v", p.Answers)
	}
}

// TestSubmitOmitsUnanswered verifies only confirmed questions are sent.
func TestSubmitOmitsUnanswered(t *testing.T) {
	ix := multiQuestion()
	m := promptModel(ix)
	m.dock.chosen[0] = 0 // Q0 answered; Q1 left unanswered
	p := m.dock.questionAnswers(ix)
	if _, ok := p.Answers["Which DB?"]; !ok {
		t.Error("answered question missing")
	}
	if _, ok := p.Answers["Which cache?"]; ok {
		t.Error("unanswered question should be omitted")
	}
}

// TestSingleSelectRadioRender verifies the filled radio shows only after commit.
func TestSingleSelectRadioRender(t *testing.T) {
	ix := question(session.QuestionSpec{Question: "Q", Options: []string{"A", "B"}})
	m := promptModel(ix)
	if out := m.dock.promptBody(&ctx{m: &m}); !strings.Contains(out, "○") {
		t.Errorf("single-select should render empty radios:\n%s", out)
	}
	if strings.Contains(m.dock.promptBody(&ctx{m: &m}), "◉") {
		t.Errorf("no option should be filled before selection")
	}
	m.dock.chosen[0] = 1
	if out := m.dock.promptBody(&ctx{m: &m}); !strings.Contains(out, "◉") {
		t.Errorf("committed option should render a filled radio:\n%s", out)
	}
}

func TestPermissionBodyFormatsPerTool(t *testing.T) {
	m := testModel()

	// Bash: shows "$ command" + description, not raw JSON.
	bash := &session.Interaction{
		Kind: session.InteractionPermission, ToolName: "Bash",
		ToolInput: `{"command":"ls -la","description":"list files"}`,
	}
	out := interactionBody(m, "", bash, 60)
	if !strings.Contains(out, "$ ls -la") || !strings.Contains(out, "list files") {
		t.Errorf("bash permission should show a formatted command:\n%s", out)
	}
	if strings.Contains(out, `"command"`) {
		t.Errorf("bash permission should not show raw JSON:\n%s", out)
	}

	// Edit: shows the old/new strings (diff), not raw JSON.
	edit := &session.Interaction{
		Kind: session.InteractionPermission, ToolName: "Edit",
		ToolInput: `{"file_path":"a.go","old_string":"foo","new_string":"bar"}`,
	}
	out = interactionBody(m, "", edit, 60)
	if !strings.Contains(out, "foo") || !strings.Contains(out, "bar") {
		t.Errorf("edit permission should show a diff:\n%s", out)
	}

	// Unknown/MCP tool: generic fallback, no panic.
	other := &session.Interaction{
		Kind: session.InteractionPermission, ToolName: "mcp__x__do",
		ToolInput: `{"k":"v"}`,
	}
	if out := interactionBody(m, "", other, 60); !strings.Contains(out, "v") {
		t.Errorf("unknown tool should still render its input:\n%s", out)
	}
}

func TestInteractionKey(t *testing.T) {
	if interactionKey(nil) != "" {
		t.Error("nil interaction should have empty key")
	}
	a := &session.Interaction{Kind: session.InteractionPermission, ToolName: "Bash", ToolInput: `{"command":"ls"}`}
	b := &session.Interaction{Kind: session.InteractionPermission, ToolName: "Bash", ToolInput: `{"command":"rm -rf x"}`}
	aSame := &session.Interaction{Kind: session.InteractionPermission, ToolName: "Bash", ToolInput: `{"command":"ls"}`}
	if interactionKey(a) == interactionKey(b) {
		t.Error("different tool input should yield different keys")
	}
	if interactionKey(a) != interactionKey(aSame) {
		t.Error("identical content should yield equal keys")
	}
}

func TestSyncPromptDraftResetsOnChange(t *testing.T) {
	a := &session.Interaction{Kind: session.InteractionPermission, ToolName: "Bash", ToolInput: `{"command":"ls"}`}
	m := promptModel(a)
	m.dock.key = interactionKey(a)
	m.dock.decisionSel = 1
	m.dock.reason.SetValue("use rg")

	// Same interaction re-published → draft preserved.
	m.syncPromptDraft()
	if m.dock.reason.Value() != "use rg" {
		t.Errorf("same-interaction sync should preserve draft, got %q", m.dock.reason.Value())
	}

	// A different prompt → draft reset and key updated.
	b := &session.Interaction{Kind: session.InteractionPermission, ToolName: "Bash", ToolInput: `{"command":"rm x"}`}
	m.sessions["s1"] = session.Session{ID: "s1", Status: session.StatusAwaitingInput, Interaction: b}
	m.syncPromptDraft()
	if m.dock.reason.Value() != "" || m.dock.decisionSel != 0 {
		t.Errorf("changed prompt should reset draft: reason=%q sel=%d", m.dock.reason.Value(), m.dock.decisionSel)
	}
	if m.dock.key != interactionKey(b) {
		t.Error("promptKey should track the new interaction")
	}

	// Dismissal (interaction → nil) also resets.
	m.dock.reason.SetValue("typing")
	m.sessions["s1"] = session.Session{ID: "s1", Status: session.StatusWorking, Interaction: nil}
	m.syncPromptDraft()
	if m.dock.reason.Value() != "" || m.dock.key != "" {
		t.Errorf("dismissal should reset draft: reason=%q key=%q", m.dock.reason.Value(), m.dock.key)
	}
}

func TestIdleReplyDraftSurvivesInteractionChange(t *testing.T) {
	m := promptModel(&session.Interaction{Kind: session.InteractionIdle})
	m.dock.key = interactionKey(m.sessions["s1"].Interaction)
	m.dock.reply.SetValue("half-written")

	// A different interaction arrives for the same session; the idle composer
	// draft must survive (it belongs to the session, not the interaction).
	b := &session.Interaction{Kind: session.InteractionPermission, ToolName: "Bash"}
	m.sessions["s1"] = session.Session{ID: "s1", Status: session.StatusAwaitingInput, Interaction: b}
	m.syncPromptDraft()

	if m.dock.reply.Value() != "half-written" {
		t.Errorf("idle reply draft should survive interaction change, got %q", m.dock.reply.Value())
	}
}

func TestIdleReplyDraftPerSession(t *testing.T) {
	m := promptModel(&session.Interaction{Kind: session.InteractionIdle})
	m.sessions["s2"] = session.Session{
		ID:          "s2",
		Status:      session.StatusAwaitingInput,
		Tmux:        session.TmuxLocation{PaneID: "%2", Server: session.TmuxServerDefault},
		Frontend:    session.FrontendTmux,
		Input:       session.InputPane,
		Interaction: &session.Interaction{Kind: session.InteractionIdle},
	}
	m.dock.reply.SetValue("draft for s1")

	m, _ = m.enterSession("s2")
	if m.dock.reply.Value() != "" {
		t.Fatalf("s2 composer should start empty, got %q", m.dock.reply.Value())
	}
	m.dock.reply.SetValue("draft for s2")

	m, _ = m.enterSession("s1")
	if m.dock.reply.Value() != "draft for s1" {
		t.Errorf("s1 draft should be restored, got %q", m.dock.reply.Value())
	}

	m, _ = m.enterSession("s2")
	if m.dock.reply.Value() != "draft for s2" {
		t.Errorf("s2 draft should be restored, got %q", m.dock.reply.Value())
	}
}

func TestSubmitIdleReplyClearsPerSessionDraft(t *testing.T) {
	m := promptModel(&session.Interaction{Kind: session.InteractionIdle})
	m.dock.reply.SetValue("send me")

	res, cmd := m.runKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = res.(model)
	if cmd == nil {
		t.Fatal("idle submit should return a send command")
	}
	if m.dock.reply.Value() != "" {
		t.Errorf("composer should clear after submit, got %q", m.dock.reply.Value())
	}

	// Re-entering the session must not restore the sent draft.
	m, _ = m.enterSession("s1")
	if m.dock.reply.Value() != "" {
		t.Errorf("sent draft must not resurface on re-entry, got %q", m.dock.reply.Value())
	}
}

func TestReplyDraftPrunedOnRemove(t *testing.T) {
	m := promptModel(&session.Interaction{Kind: session.InteractionIdle})
	m.dock.drafts["s1"] = draft{text: "unsent"}

	params, _ := json.Marshal(registry.Event{
		Type:    registry.EventRemoved,
		Session: session.Session{ID: "s1"},
	})
	m.applyEvent(api.Notification{Method: api.MethodSessionEvent, Params: params})

	if _, ok := m.dock.drafts["s1"]; ok {
		t.Errorf("draft for a removed session should be pruned, drafts=%v", m.dock.drafts)
	}
}

func TestReplyDraftPrunedOnSnapshotReplace(t *testing.T) {
	m := promptModel(&session.Interaction{Kind: session.InteractionIdle})
	m.dock.drafts["s1"] = draft{text: "keep"}
	m.dock.drafts["gone"] = draft{text: "drop"}

	res, _ := m.Update(sessionsReplacedMsg([]session.Session{{ID: "s1"}}))
	m = res.(model)

	if m.dock.drafts["s1"].text != "keep" {
		t.Errorf("draft for a live session should survive a snapshot, got %q", m.dock.drafts["s1"].text)
	}
	if _, ok := m.dock.drafts["gone"]; ok {
		t.Errorf("draft for an absent session should be pruned, drafts=%v", m.dock.drafts)
	}
}

func TestSubmitDecisionClearsDraft(t *testing.T) {
	m := promptModel(&session.Interaction{
		Kind: session.InteractionPermission, ToolName: "Bash",
		Options: []session.DecisionOption{
			{Label: "Allow", Value: "allow"},
			{Label: "Deny", Value: "deny", Reject: true},
		},
	})
	m.dock.decisionSel = 1 // Deny
	m.dock.reason.SetValue("use rg instead")

	m.dock, _ = m.dock.submitDecision(&ctx{m: &m}, m.sessions["s1"].Interaction)
	if m.dock.reason.Value() != "" {
		t.Errorf("deny reason should be cleared after submit, got %q", m.dock.reason.Value())
	}
	if m.dock.decisionSel != 0 {
		t.Errorf("decisionSel should reset to 0, got %d", m.dock.decisionSel)
	}
}

func TestSubmitAllClearsDraft(t *testing.T) {
	ix := question(session.QuestionSpec{Question: "Q", Options: []string{"A", "B"}})
	m := promptModel(ix)
	m.dock.chosen[0] = 1 // committed "B"

	m.dock, _ = m.dock.submitAll(&ctx{m: &m}, ix)
	if m.dock.chosen != nil || m.dock.qChosen(0) != -1 {
		t.Errorf("question draft should be reset after submit: chosen=%v", m.dock.chosen)
	}
}

func TestQuestionJKNavigation(t *testing.T) {
	ix := question(session.QuestionSpec{Question: "Q", Options: []string{"A", "B", "C"}})
	m := promptModel(ix)

	// j moves the highlight down, k moves it up (like the arrows).
	res, _ := m.runKey(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m = res.(model)
	if m.dock.qSel(0) != 1 {
		t.Fatalf("j: qSel=%d want 1", m.dock.qSel(0))
	}
	res, _ = m.runKey(tea.KeyPressMsg{Code: 'k', Text: "k"})
	m = res.(model)
	if m.dock.qSel(0) != 0 {
		t.Fatalf("k: qSel=%d want 0", m.dock.qSel(0))
	}
}

func TestQuestionJKTypesIntoCustomAnswer(t *testing.T) {
	ix := question(session.QuestionSpec{Question: "Q", Options: []string{"A", "B"}})
	q := &ix.Questions[0]
	m := promptModel(ix)
	m.dock.sel[0] = otherIndex(q) // highlight the "type your own" row → accepts text

	res, _ := m.runKey(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m = res.(model)
	if m.dock.qText(0) != "j" {
		t.Errorf("j should type into the custom field: text=%q", m.dock.qText(0))
	}
	if m.dock.qSel(0) != otherIndex(q) {
		t.Errorf("j should not move the highlight while editing custom: qSel=%d", m.dock.qSel(0))
	}
}

// In a multi-select question, Space on the custom row types a space, and the
// row is checked exactly while it has text. Space still toggles other rows.
func TestQuestionMultiSelectCustomTypesSpace(t *testing.T) {
	ix := question(session.QuestionSpec{Question: "Q", Options: []string{"A", "B"}, MultiSelect: true})
	q := &ix.Questions[0]
	m := promptModel(ix)
	key := func(code rune, text string) {
		res, _ := m.runKey(tea.KeyPressMsg{Code: code, Text: text})
		m = res.(model)
	}
	key(tea.KeySpace, " ") // on "A": toggles
	if !m.dock.qToggles(0)[0] {
		t.Fatal("space on an option must toggle it")
	}
	m.dock.sel[0] = otherIndex(q)
	key(tea.KeySpace, " ")
	if m.dock.qText(0) != " " || m.dock.questionToggles(q, 0)[otherIndex(q)] {
		t.Fatalf("a lone space: text=%q checked=%v; want typed and unchecked", m.dock.qText(0), m.dock.questionToggles(q, 0)[otherIndex(q)])
	}
	for _, r := range "my idea" {
		key(r, string(r))
	}
	if m.dock.qText(0) != " my idea" || !m.dock.questionToggles(q, 0)[otherIndex(q)] {
		t.Fatalf("text=%q checked=%v; want the text typed and the row checked", m.dock.qText(0), m.dock.questionToggles(q, 0)[otherIndex(q)])
	}
	got, _ := m.dock.questionAnswers(ix).Answers["Q"].([]string)
	if len(got) != 2 || got[0] != "A" || got[1] != "my idea" {
		t.Fatalf("answers = %v, want A and my idea", got)
	}
	for range " my idea" {
		key(tea.KeyBackspace, "")
	}
	if m.dock.qText(0) != "" || m.dock.questionToggles(q, 0)[otherIndex(q)] {
		t.Fatalf("cleared: text=%q checked=%v; want unchecked", m.dock.qText(0), m.dock.questionToggles(q, 0)[otherIndex(q)])
	}
}

// A paste into a multi-select custom row checks it.
func TestQuestionMultiSelectCustomPasteChecks(t *testing.T) {
	ix := question(session.QuestionSpec{Question: "Q", Options: []string{"A"}, MultiSelect: true})
	q := &ix.Questions[0]
	m := promptModel(ix)
	m.dock.sel[0] = otherIndex(q)
	res, _ := m.Update(tea.PasteMsg{Content: "pasted idea"})
	m = res.(model)
	if m.dock.qText(0) != "pasted idea" || !m.dock.questionToggles(q, 0)[otherIndex(q)] {
		t.Fatalf("text=%q checked=%v; want pasted and checked", m.dock.qText(0), m.dock.questionToggles(q, 0)[otherIndex(q)])
	}
	if got, _ := m.dock.questionAnswers(ix).Answers["Q"].([]string); len(got) != 1 || got[0] != "pasted idea" {
		t.Fatalf("answers = %v, want the pasted text", got)
	}
}

func TestQuestionCustomAnswerCursorMotion(t *testing.T) {
	ix := question(session.QuestionSpec{Question: "Q", Options: []string{"A"}})
	q := &ix.Questions[0]
	m := promptModel(ix)
	m.dock.sel[0] = otherIndex(q) // activate the custom field
	feed := func(msg tea.KeyPressMsg) {
		res, _ := m.runKey(msg)
		m = res.(model)
	}
	for _, r := range "helo" {
		feed(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	feed(tea.KeyPressMsg{Code: tea.KeyLeft})    // cursor before the final 'o'
	feed(tea.KeyPressMsg{Code: 'l', Text: "l"}) // insert 'l' mid-word
	if m.dock.qText(0) != "hello" {
		t.Fatalf("left then insert should give hello, got %q", m.dock.qText(0))
	}
}

func TestMultiSelectCustomToggledStillSwitchesTab(t *testing.T) {
	ix := &session.Interaction{Kind: session.InteractionQuestion, Questions: []session.QuestionSpec{
		{Question: "Q1", Options: []string{"A"}, MultiSelect: true},
		{Question: "Q2", Options: []string{"B"}, MultiSelect: true},
	}}
	m := promptModel(ix)
	q0 := &ix.Questions[0]
	m.dock.toggles[0][otherIndex(q0)] = true // custom answer included
	m.dock.sel[0] = 0                        // but the highlight is on option A, not custom
	res, _ := m.runKey(tea.KeyPressMsg{Code: tea.KeyRight})
	m = res.(model)
	if m.dock.tab != 1 {
		t.Fatalf("right should switch tab when the custom row is not highlighted, tab=%d", m.dock.tab)
	}
}

func TestSubmitTabJKMovesSelection(t *testing.T) {
	m := promptModel(multiQuestion())
	m.dock.tab = m.numQuestions() // Submit tab
	res, _ := m.runKey(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m = res.(model)
	if m.dock.submitSel != 1 {
		t.Fatalf("j on submit tab: submitSel=%d want 1", m.dock.submitSel)
	}
	res, _ = m.runKey(tea.KeyPressMsg{Code: 'k', Text: "k"})
	m = res.(model)
	if m.dock.submitSel != 0 {
		t.Fatalf("k on submit tab: submitSel=%d want 0", m.dock.submitSel)
	}
}

func TestSubmitTabCancelDeclines(t *testing.T) {
	m := promptModel(multiQuestion())
	m.dock.tab = m.numQuestions() // Submit tab
	m.dock.submitSel = 1          // Cancel
	res, cmd := m.runKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = res.(model)
	// Cancel rejects the tool (like native Claude): it sends a response and returns to history.
	if cmd == nil || m.focused != mainPane {
		t.Errorf("cancel: cmd=%v focus=%v (should decline and return to history)", cmd, m.focused)
	}
}

func TestPromptQuestionChatAboutThis(t *testing.T) {
	// Pressing "c" on an unanswered question still sends (chat is valid empty).
	m := promptModel(question(session.QuestionSpec{Question: "Pick", Options: []string{"A", "B"}}))
	res, cmd := m.runKey(tea.KeyPressMsg{Text: "c", Code: 'c'})
	m = res.(model)
	if m.focused != mainPane || cmd == nil {
		t.Fatalf("chat: focus=%v cmd=%v (want history + sent)", m.focused, cmd)
	}
}

func TestPromptQuestionCInterruptsWithoutChat(t *testing.T) {
	// Codex questions have no chat: "c" interrupts the turn instead.
	ix := question(session.QuestionSpec{Question: "Pick", Options: []string{"A", "B"}, AllowNotes: true})
	ix.CancelInterrupts = true
	m := promptModel(ix)
	body := ansi.Strip(m.dock.promptBody(&ctx{m: &m}))
	if strings.Contains(body, "chat about this") || !strings.Contains(body, "c · interrupt") {
		t.Fatalf("hint should offer interrupt, not chat:\n%s", body)
	}
	res, cmd := m.runKey(tea.KeyPressMsg{Text: "c", Code: 'c'})
	m = res.(model)
	if m.focused != mainPane || cmd == nil {
		t.Fatalf("'c' must interrupt: focus=%v cmd=%v", m.focused, cmd)
	}
}

func TestSubmitTabInterruptForCancelInterrupts(t *testing.T) {
	ix := multiQuestion()
	ix.CancelInterrupts = true
	m := promptModel(ix)
	m.dock.tab = m.numQuestions() // Submit tab
	body := ansi.Strip(m.dock.promptBody(&ctx{m: &m}))
	if !strings.Contains(body, "Interrupt") || strings.Contains(body, "Cancel") {
		t.Fatalf("submit tab for a no-chat question should offer Interrupt:\n%s", body)
	}
}

func codexQuestion(qs ...session.QuestionSpec) *session.Interaction {
	return &session.Interaction{Kind: session.InteractionQuestion, Questions: qs, CancelInterrupts: true, AllowUnanswered: true}
}

func TestEscLeavesCancelInterruptsQuestion(t *testing.T) {
	// Esc keeps its usual meaning: back, nothing sent.
	m := promptModel(codexQuestion(session.QuestionSpec{Question: "Pick", Options: []string{"A", "B"}}))
	res, cmd := m.runKey(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = res.(model)
	if cmd != nil || m.focused != mainPane {
		t.Fatalf("esc: cmd=%v focus=%v (want back, nothing sent)", cmd, m.focused)
	}
}

func TestEmptyAnswerConfirmsBeforeSubmit(t *testing.T) {
	m := promptModel(codexQuestion(session.QuestionSpec{Question: "Share details"}))
	res, cmd := m.runKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = res.(model)
	if cmd != nil || !m.dock.confirming {
		t.Fatalf("empty enter: cmd=%v confirming=%v (want confirmation)", cmd, m.dock.confirming)
	}
	if body := ansi.Strip(m.dock.promptBody(&ctx{m: &m})); !strings.Contains(body, "Submit with unanswered questions?") {
		t.Fatalf("confirmation not shown:\n%s", body)
	}
	// Esc goes back to the question instead of interrupting.
	res, cmd = m.runKey(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = res.(model)
	if cmd != nil || m.dock.confirming || m.focused != sessionDock {
		t.Fatalf("esc in confirmation: cmd=%v confirming=%v focus=%v", cmd, m.dock.confirming, m.focused)
	}
	res, _ = m.runKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = res.(model)
	res, cmd = m.runKey(tea.KeyPressMsg{Code: tea.KeyEnter}) // Proceed
	m = res.(model)
	if cmd == nil || m.focused != mainPane {
		t.Fatalf("proceed: cmd=%v focus=%v (want empty answers sent)", cmd, m.focused)
	}
}

func TestSubmitTabConfirmsUnansweredWhenAllowed(t *testing.T) {
	ix := multiQuestion()
	ix.AllowUnanswered = true
	m := promptModel(ix)
	m.dock.tab = m.numQuestions() // Submit tab, nothing answered
	res, cmd := m.runKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = res.(model)
	if cmd != nil || !m.dock.confirming {
		t.Fatalf("submit: cmd=%v confirming=%v (want a confirmation first)", cmd, m.dock.confirming)
	}
	lines, _, _ := m.dock.questionLines(&ctx{m: &m}, m.interaction(), 80)
	assertContains(t, ansi.Strip(strings.Join(lines, "\n")), fmt.Sprintf("%d unanswered questions", len(ix.Questions)))
	res, cmd = m.runKey(tea.KeyPressMsg{Code: tea.KeyEnter}) // Proceed
	m = res.(model)
	if cmd == nil || m.focused != mainPane {
		t.Fatalf("proceed: cmd=%v focus=%v (want sent with no answers)", cmd, m.focused)
	}
}

func TestSubmitTabSendsPartialAnswersWithoutConfirmWhenNotAllowed(t *testing.T) {
	m := promptModel(multiQuestion())
	m.dock.tab = 0
	res, _ := m.runKey(tea.KeyPressMsg{Code: tea.KeyEnter}) // answer Q1, move on
	m = res.(model)
	m.dock.tab = m.numQuestions()
	res, cmd := m.runKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = res.(model)
	if cmd == nil || m.dock.confirming {
		t.Fatalf("submit: cmd=%v confirming=%v (want sent without confirmation)", cmd, m.dock.confirming)
	}
}

func TestPromptQuestionCTypesIntoCustomAnswer(t *testing.T) {
	// While editing a custom answer, "c" must type, not trigger chat.
	q := session.QuestionSpec{Question: "Pick", Options: []string{"A"}}
	m := promptModel(question(q))
	// With one option the "type your own" row is index 1; arrow-down lands on it,
	// activating the free-text field.
	res, _ := m.runKey(tea.KeyPressMsg{Code: tea.KeyDown})
	m = res.(model)
	if m.dock.qSel(0) != otherIndex(&q) {
		t.Fatalf("expected cursor on custom row, sel=%d", m.dock.qSel(0))
	}
	// Now "c" must append to the custom text, not send a chat request.
	res, _ = m.runKey(tea.KeyPressMsg{Text: "c", Code: 'c'})
	m = res.(model)
	if m.focused != sessionDock {
		t.Fatalf("editing custom: 'c' must not send, focus=%v", m.focused)
	}
	if m.dock.qText(0) != "c" {
		t.Fatalf("editing custom: 'c' should type, text=%q", m.dock.qText(0))
	}
}

func TestSubmitDecisionOptionlessIsNoOp(t *testing.T) {
	m := promptModel(&session.Interaction{Kind: session.InteractionPermission})
	// No Options must be a defensive no-op, never a silent allow.
	ix := &session.Interaction{Kind: session.InteractionPermission}
	m.dock.decisionSel = 0
	_, cmd := m.dock.submitDecision(&ctx{m: &m}, ix)
	if cmd != nil {
		t.Fatalf("optionless submitDecision should be a no-op, got a command")
	}
}

func TestDecisionOptionsUsesServerOptionsOnly(t *testing.T) {
	ix := &session.Interaction{
		Kind: session.InteractionPermission,
		Options: []session.DecisionOption{
			{Label: "Allow", Value: "allow"},
			{Label: "Deny", Value: "deny", Reject: true},
		},
	}
	got := decisionOptions(ix)
	if len(got) != 2 || got[0] != "Allow" || got[1] != "Deny" {
		t.Fatalf("got %v", got)
	}

	// With no server options there is no hardcoded fallback anymore.
	if l := decisionOptions(&session.Interaction{Kind: session.InteractionPermission}); l != nil {
		t.Fatalf("want nil for optionless interaction, got %v", l)
	}
}

func TestRespondElsewhereLabel(t *testing.T) {
	if got := respondElsewhereLabel(session.FrontendVSCode); got != "Respond in VSCode" {
		t.Errorf("vscode label = %q", got)
	}
	if got := respondElsewhereLabel(session.FrontendExternal); got != "Respond in your terminal" {
		t.Errorf("external label = %q", got)
	}
}

func TestIdleDockInformationalForPaneless(t *testing.T) {
	m := promptModel(&session.Interaction{Kind: session.InteractionIdle})
	// Make the selected session a paneless vscode session.
	m.sessions["s1"] = session.Session{
		ID:          "s1",
		Status:      session.StatusAwaitingInput,
		Frontend:    session.FrontendVSCode, // no Tmux pane → not controllable
		Interaction: &session.Interaction{Kind: session.InteractionIdle},
	}

	lines, _, _ := m.dock.promptLinesWidth(&ctx{m: &m}, 80)
	out := strings.Join(lines, "\n")
	if !strings.Contains(out, "Respond in VSCode") {
		t.Errorf("paneless idle dock should show the indicator, got:\n%s", out)
	}
	if !strings.Contains(out, "argus can't send input to this session") {
		t.Errorf("paneless idle dock should show the sub-line, got:\n%s", out)
	}
	if strings.Contains(out, promptGlyph) {
		t.Errorf("paneless idle dock must NOT show the editable composer, got:\n%s", out)
	}
}

func TestIdleDockComposerForControllable(t *testing.T) {
	// Default promptModel session is tmux/controllable with a pane.
	m := promptModel(&session.Interaction{Kind: session.InteractionIdle})
	lines, _, _ := m.dock.promptLinesWidth(&ctx{m: &m}, 80)
	out := strings.Join(lines, "\n")
	if strings.Contains(out, "Respond in VSCode") {
		t.Errorf("controllable idle dock must not show the indicator, got:\n%s", out)
	}
	if !strings.Contains(out, promptGlyph) {
		t.Errorf("controllable idle dock should show the composer, got:\n%s", out)
	}
}

func TestIdleDockComposerForInputAPI(t *testing.T) {
	m := promptModel(&session.Interaction{Kind: session.InteractionIdle})
	m.sessions["s1"] = session.Session{
		ID:          "s1",
		Status:      session.StatusAwaitingInput,
		Frontend:    session.FrontendExternal, // no Tmux pane → not controllable
		Input:       session.InputAPI,
		Interaction: &session.Interaction{Kind: session.InteractionIdle},
	}

	lines, _, _ := m.dock.promptLinesWidth(&ctx{m: &m}, 80)
	out := strings.Join(lines, "\n")
	if strings.Contains(out, "argus can't send input to this session") {
		t.Errorf("InputAPI idle dock must NOT show respond-elsewhere, got:\n%s", out)
	}
	if !strings.Contains(out, promptGlyph) {
		t.Errorf("InputAPI idle dock should show the composer, got:\n%s", out)
	}
}

// TestDockScrollBodyPinsControls exercises the dock body windowing directly with
// synthetic lines: the control block pins to the bottom while the body scrolls.
func TestDockScrollBodyPinsControls(t *testing.T) {
	m := testModel()
	var lines []string
	for i := 0; i < 20; i++ {
		lines = append(lines, fmt.Sprintf("body-%02d", i))
	}
	lines = append(lines, "▸ Allow", "  Deny")
	ctrlStart := 20 // options start
	anchor := 20
	height := 10 // bodyRegion=8 → ch=7 (one row reserved for the hint)
	width := 40

	// scroll=0: top of body + pinned controls; bottom of body hidden.
	m.dock.scroll = 0
	out := m.dock.dockScrollBody(lines, height, anchor, ctrlStart, width)
	if got := len(strings.Split(out, "\n")); got != height {
		t.Fatalf("rendered %d rows, want height %d:\n%s", got, height, out)
	}
	for _, want := range []string{"body-00", "Allow", "Deny"} {
		if !strings.Contains(out, want) {
			t.Errorf("scroll=0 output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "body-19") {
		t.Errorf("scroll=0 should hide the bottom of the body:\n%s", out)
	}

	// Max scroll: bottom of body visible, controls still pinned.
	m.dock.scroll = 13 // maxScroll = len(body)-ch = 20-7
	out = m.dock.dockScrollBody(lines, height, anchor, ctrlStart, width)
	for _, want := range []string{"body-19", "Allow", "Deny"} {
		if !strings.Contains(out, want) {
			t.Errorf("max scroll output missing %q:\n%s", want, out)
		}
	}

	// Over-scroll clamps to the bottom (still shows the last body line).
	m.dock.scroll = 999
	out = m.dock.dockScrollBody(lines, height, anchor, ctrlStart, width)
	if !strings.Contains(out, "body-19") || !strings.Contains(out, "Deny") {
		t.Errorf("over-scroll should clamp to the bottom:\n%s", out)
	}
	if got := len(strings.Split(out, "\n")); got != height {
		t.Errorf("over-scroll rendered %d rows, want %d:\n%s", got, height, out)
	}

	// When everything fits, no scrolling/hint: all lines returned verbatim.
	out = m.dock.dockScrollBody(lines, 40, anchor, ctrlStart, width)
	if out != strings.Join(lines, "\n") {
		t.Errorf("fitting content should render whole:\n%s", out)
	}
}

// TestDockScrollKeysRevealTallBody drives the real render + key path: ctrl+d/ctrl+u
// scroll a too-tall prompt body while Allow/Deny stay pinned and reachable, and
// up/down still move the selection.
func TestDockScrollKeysRevealTallBody(t *testing.T) {
	var msg []string
	for i := 0; i < 40; i++ {
		msg = append(msg, fmt.Sprintf("MK%02d", i))
	}
	m := promptModel(&session.Interaction{
		Kind: session.InteractionPermission, ToolName: "Bash",
		Message: strings.Join(msg, "\n"),
		Options: []session.DecisionOption{
			{Label: "Allow", Value: "allow"},
			{Label: "Deny", Value: "deny", Reject: true},
		},
	})

	dockH := func() int { _, h := m.sessionLayout(); return h - dockChrome }
	render := func() string { return m.dock.dockBody(&ctx{m: &m}, dockH()) }

	out := render()
	for _, want := range []string{"Allow", "Deny", "MK00"} {
		if !strings.Contains(out, want) {
			t.Fatalf("initial dock missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "MK39") {
		t.Fatalf("bottom of a tall body should be hidden initially:\n%s", out)
	}

	// Scroll down until the bottom is revealed.
	for i := 0; i < 20; i++ {
		res, _ := m.runKey(tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl})
		m = res.(model)
	}
	out = render()
	if !strings.Contains(out, "MK39") {
		t.Errorf("bottom should be visible after scrolling down:\n%s", out)
	}
	if !strings.Contains(out, "Allow") || !strings.Contains(out, "Deny") {
		t.Errorf("controls must stay pinned while scrolled:\n%s", out)
	}
	maxScroll, _ := m.dock.dockScrollGeom(&ctx{m: &m}, dockH())
	if maxScroll == 0 {
		t.Fatal("expected the tall body to be scrollable")
	}
	if m.dock.scroll != maxScroll {
		t.Errorf("scroll = %d, want clamped max %d", m.dock.scroll, maxScroll)
	}

	// Scroll back up past the top clamps to 0.
	for i := 0; i < 30; i++ {
		res, _ := m.runKey(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
		m = res.(model)
	}
	if m.dock.scroll != 0 {
		t.Errorf("scroll = %d, want 0 after scrolling up past the top", m.dock.scroll)
	}

	// Up/down still moves the decision selection (not the scroll).
	res, _ := m.runKey(tea.KeyPressMsg{Code: tea.KeyDown})
	m = res.(model)
	if m.dock.decisionSel != 1 {
		t.Errorf("down should select Deny; decisionSel=%d", m.dock.decisionSel)
	}
	if m.dock.scroll != 0 {
		t.Errorf("selection should not change scroll; scroll=%d", m.dock.scroll)
	}
}

func inputAPISession() session.Session {
	return session.Session{
		ID:          "s1",
		Status:      session.StatusAwaitingInput,
		Frontend:    session.FrontendExternal,
		Input:       session.InputAPI,
		Interaction: &session.Interaction{Kind: session.InteractionIdle},
		CanPrompt:   true,
	}
}

func TestIdleKeyInputAPIRoutesInput(t *testing.T) {
	m := promptModel(&session.Interaction{Kind: session.InteractionIdle})
	m.sessions["s1"] = inputAPISession()

	res, _ := m.runKey(tea.KeyPressMsg{Text: "x", Code: 'x'})
	m = res.(model)
	if m.dock.reply.Value() != "x" {
		t.Errorf("InputAPI idle: reply = %q, want x", m.dock.reply.Value())
	}

	res, cmd := m.runKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = res.(model)
	if cmd == nil || m.focused != sessionDock {
		t.Errorf("InputAPI idle Enter: cmd=%v focus=%v (want cmd + dock)", cmd, m.focused)
	}
}

func TestIdleKeyNoInputChannelSwallows(t *testing.T) {
	m := promptModel(&session.Interaction{Kind: session.InteractionIdle})
	m.sessions["s1"] = session.Session{
		ID:          "s1",
		Status:      session.StatusAwaitingInput,
		Frontend:    session.FrontendExternal,
		Interaction: &session.Interaction{Kind: session.InteractionIdle},
	}

	res, cmd := m.runKey(tea.KeyPressMsg{Text: "x", Code: 'x'})
	m = res.(model)
	if m.dock.reply.Value() != "" || cmd != nil {
		t.Errorf("no input channel should swallow: reply=%q cmd=%v", m.dock.reply.Value(), cmd)
	}
}

func notesQuestion() *session.Interaction {
	return question(session.QuestionSpec{Question: "Pick a size", Options: []string{"Small", "Large", "None of the above"}, AllowNotes: true})
}

func typeRunes(m model, s string) model {
	for _, r := range s {
		res, _ := m.runKey(tea.KeyPressMsg{Text: string(r), Code: r})
		m = res.(model)
	}
	return m
}

func TestQuestionNotesHideOtherRow(t *testing.T) {
	m := promptModel(notesQuestion())
	q := &m.interaction().Questions[0]
	if got := questionOptions(q); len(got) != 3 {
		t.Fatalf("allow_notes options = %v, want no type-your-own row", got)
	}
	if strings.Contains(m.dock.promptBody(&ctx{m: &m}), otherLabel) {
		t.Error("allow_notes question must not render the type-your-own row")
	}
}

func TestQuestionNoteTypesLetters(t *testing.T) {
	m := promptModel(notesQuestion())
	res, _ := m.runKey(tea.KeyPressMsg{Code: tea.KeyDown})
	m = res.(model)
	res, _ = m.runKey(tea.KeyPressMsg{Text: "n", Code: 'n'})
	m = res.(model)
	if !m.dock.qNoteOpen(0) {
		t.Fatal("n must open the note editor")
	}
	m = typeRunes(m, "no jk c")
	if m.dock.qNote(0) != "no jk c" {
		t.Fatalf("note = %q, want every key typed", m.dock.qNote(0))
	}
	if m.focused != sessionDock || m.dock.qSel(0) != 1 {
		t.Fatalf("typing must not chat or move: focus=%v sel=%d", m.focused, m.dock.qSel(0))
	}
	// Up/Down still move the highlight while the note is open (Codex does the same).
	res, _ = m.runKey(tea.KeyPressMsg{Code: tea.KeyDown})
	m = res.(model)
	if m.dock.qSel(0) != 2 {
		t.Errorf("down with note open: sel=%d want 2", m.dock.qSel(0))
	}
	if !strings.Contains(m.dock.promptBody(&ctx{m: &m}), "note:") {
		t.Error("open note editor must render a note: line")
	}
}

func TestQuestionNoteEscClears(t *testing.T) {
	m := promptModel(notesQuestion())
	res, _ := m.runKey(tea.KeyPressMsg{Text: "n", Code: 'n'})
	m = typeRunes(res.(model), "hello")
	res, _ = m.runKey(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = res.(model)
	if m.dock.qNoteOpen(0) || m.dock.qNote(0) != "" {
		t.Fatalf("esc must clear and close: open=%v note=%q", m.dock.qNoteOpen(0), m.dock.qNote(0))
	}
	if m.focused != sessionDock {
		t.Fatalf("esc on an open note must stay in the dock, focus=%v", m.focused)
	}
}

func TestQuestionNotePaste(t *testing.T) {
	m := promptModel(notesQuestion())
	res, _ := m.runKey(tea.KeyPressMsg{Text: "n", Code: 'n'})
	m = res.(model)
	c := &ctx{m: &m}
	comp, _ := m.dock.update(c, tea.PasteMsg{Content: "pasted note"})
	m.dock = comp.(dockComp)
	if m.dock.qNote(0) != "pasted note" {
		t.Fatalf("paste with note open: note=%q", m.dock.qNote(0))
	}
}

func TestQuestionNoteSubmitsWithAnswer(t *testing.T) {
	ix := notesQuestion()
	m := promptModel(ix)
	res, _ := m.runKey(tea.KeyPressMsg{Code: tea.KeyDown})
	m = res.(model)
	res, _ = m.runKey(tea.KeyPressMsg{Text: "n", Code: 'n'})
	m = typeRunes(res.(model), "  extra large ")
	// Snapshot before Enter: a single question submits and resets the draft.
	if got := m.dock.questionNotes(ix); !reflect.DeepEqual(got, map[string]string{"Pick a size": "extra large"}) {
		t.Fatalf("questionNotes = %v", got)
	}
	m.dock.chosen[0] = 1
	if p := m.dock.questionAnswers(ix); p.Answers["Pick a size"] != "Large" {
		t.Fatalf("answers = %v", p.Answers)
	}
	res, cmd := m.runKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = res.(model)
	if m.focused != mainPane || cmd == nil {
		t.Fatalf("enter with note open must submit: focus=%v cmd=%v", m.focused, cmd)
	}
}

func TestQuestionNotesPerTab(t *testing.T) {
	ix := &session.Interaction{Kind: session.InteractionQuestion, Questions: []session.QuestionSpec{
		{Header: "Size", Question: "Pick a size", Options: []string{"S", "L"}, AllowNotes: true},
		{Header: "Color", Question: "Pick a color", Options: []string{"R", "B"}, AllowNotes: true},
	}}
	m := promptModel(ix)
	res, _ := m.runKey(tea.KeyPressMsg{Text: "n", Code: 'n'})
	m = typeRunes(res.(model), "big")
	res, _ = m.runKey(tea.KeyPressMsg{Code: tea.KeyEnter}) // commit Size, advance to Color
	m = res.(model)
	if m.dock.tab != 1 || m.dock.qNoteOpen(1) {
		t.Fatalf("after commit: tab=%d noteOpen(1)=%v", m.dock.tab, m.dock.qNoteOpen(1))
	}
	if got := m.dock.questionNotes(ix); !reflect.DeepEqual(got, map[string]string{"Pick a size": "big"}) {
		t.Fatalf("notes = %v, want only the first question's note", got)
	}
	if m.dock.qNote(0) != "big" || m.dock.qNoteOpen(0) {
		t.Errorf("committed note kept and closed: note=%q open=%v", m.dock.qNote(0), m.dock.qNoteOpen(0))
	}
	// The review tab shows the note.
	m.dock.tab = 2
	if out := m.dock.promptBody(&ctx{m: &m}); !strings.Contains(out, "note: big") {
		t.Errorf("review tab must show the note:\n%s", out)
	}
}

func TestQuestionWithoutNotesUnchanged(t *testing.T) {
	ix := question(session.QuestionSpec{Question: "Pick", Options: []string{"A", "B"}})
	m := promptModel(ix)
	if got := questionOptions(&ix.Questions[0]); got[len(got)-1] != otherLabel {
		t.Fatalf("non-notes question must keep the type-your-own row: %v", got)
	}
	res, _ := m.runKey(tea.KeyPressMsg{Text: "n", Code: 'n'})
	m = res.(model)
	if m.dock.qNoteOpen(0) {
		t.Fatal("n must not open a note on a question without allow_notes")
	}
	m.dock.chosen[0] = 0
	if got := m.dock.questionNotes(ix); got != nil {
		t.Errorf("questionNotes = %v, want nil", got)
	}
}

func TestQuestionNoteFooter(t *testing.T) {
	m := promptModel(notesQuestion())
	if !slices.ContainsFunc(m.dock.footer(&ctx{m: &m}), func(b binding) bool { return b.name == promptKeys.Note.name }) {
		t.Error("footer must offer the note key on allow_notes questions")
	}
	m = promptModel(question(session.QuestionSpec{Question: "Pick", Options: []string{"A"}}))
	if slices.ContainsFunc(m.dock.footer(&ctx{m: &m}), func(b binding) bool { return b.name == promptKeys.Note.name }) {
		t.Error("footer must not offer the note key without allow_notes")
	}
}

func TestQuestionClosedNoteWraps(t *testing.T) {
	m := promptModel(notesQuestion())
	res, _ := m.runKey(tea.KeyPressMsg{Text: "n", Code: 'n'})
	m = typeRunes(res.(model), strings.Repeat("long note ", 40))
	m.dock.notes[0].Blur() // closed note with text renders as a dimmed line
	width := 60
	lines, _, _ := m.dock.questionLines(&ctx{m: &m}, m.interaction(), width)
	for _, l := range lines {
		if w := lipgloss.Width(l); w > width {
			t.Fatalf("closed note line width %d exceeds %d: %q", w, width, l)
		}
	}
}

func TestQuestionAnswersEchoRequestID(t *testing.T) {
	ix := multiQuestion()
	ix.RequestID = "7"
	m := promptModel(ix)
	if got := m.dock.questionAnswers(ix).RequestID; got != "7" {
		t.Fatalf("request id = %q; want 7", got)
	}
}

func TestQuestionHeadingNamesAgent(t *testing.T) {
	q := session.QuestionSpec{Question: "Pick", Options: []string{"A"}}
	m := promptModel(&session.Interaction{Kind: session.InteractionQuestion, Questions: []session.QuestionSpec{q}})
	s := m.sessions["s1"]
	s.Agent = "codex"
	m.sessions["s1"] = s
	assertContains(t, ansi.Strip(m.questionHeading(&q)), "Codex is asking")
}

type failingRespondClient struct {
	recordingClient
	err error
}

func (c *failingRespondClient) Call(method string, params, out any) error {
	_ = c.recordingClient.Call(method, params, out)
	return c.err
}

func TestRespondCmdCarriesCallError(t *testing.T) {
	m := testModel()
	want := errors.New("boom")
	c := &failingRespondClient{err: want}
	m.client = c
	msg := m.respondCmd("s1", api.RespondParams{RequestID: "r1"})()
	got, ok := msg.(respondResultMsg)
	if !ok || !errors.Is(got.err, want) {
		t.Fatalf("msg = %#v, want respondResultMsg carrying %v", msg, want)
	}
	if len(c.calls) != 1 || c.calls[0] != api.MethodSessionRespond {
		t.Fatalf("calls = %v, want one %s", c.calls, api.MethodSessionRespond)
	}
	if p := c.params[0].(api.RespondParams); p.SessionID != "s1" || p.RequestID != "r1" {
		t.Errorf("params = %+v, want session s1 request r1", p)
	}
}

func TestRespondFailureFlashes(t *testing.T) {
	m := testModel()
	next, _ := m.update(respondResultMsg{err: errors.New("the request was already answered or withdrawn")})
	if got := next.(model).flash; got != "respond failed: the request was already answered or withdrawn" {
		t.Errorf("flash = %q", got)
	}

	m.flash = "keep"
	next, _ = m.update(respondResultMsg{})
	if got := next.(model).flash; got != "keep" {
		t.Errorf("nil error changed flash to %q", got)
	}
}

func TestTerminalPromptHeadingUsesTitle(t *testing.T) {
	ix := &session.Interaction{Kind: session.InteractionTerminal, Title: "Switch model?",
		Message: "Claude Code is waiting for an answer in its terminal."}
	h := promptHeading("claude", ix)
	if !strings.Contains(h, "Switch model?") || strings.Contains(h, "Plan approval") {
		t.Errorf("heading = %q", h)
	}
	if body := interactionBody(testModel(), "claude", ix, 80); !strings.Contains(body, "waiting for an answer in its terminal") {
		t.Errorf("body = %q", body)
	}
	if got := interactionKindLabel(session.InteractionTerminal); got != "Terminal" {
		t.Errorf("label = %q", got)
	}
}

func TestTerminalPromptHasNoAnswerKeys(t *testing.T) {
	ix := &session.Interaction{Kind: session.InteractionTerminal, Title: "Switch model?"}
	m := promptModel(ix)
	m.dock.decisionSel = 0
	if _, cmd := m.dock.submitDecision(&ctx{m: &m}, ix); cmd != nil {
		t.Fatal("a terminal dialog card sent an answer")
	}
}

// A permission with its own title (Claude's "Switch model?") shows that title,
// and its markdown message is drawn, not printed raw.
func TestTitledPermissionUsesTitleAndMarkdown(t *testing.T) {
	ix := &session.Interaction{Kind: session.InteractionPermission, ToolName: "PreModelSwitch",
		Title: "Switch model?", Message: "Switching to **Opus 5.5** means the full history gets re-read."}
	if h := promptHeading("claude", ix); !strings.Contains(h, "Switch model?") || strings.Contains(h, "Permission requested") {
		t.Errorf("heading = %q", h)
	}
	if body := interactionBody(testModel(), "claude", ix, 80); strings.Contains(body, "**") || !strings.Contains(body, "Opus 5.5") {
		t.Errorf("body = %q", body)
	}
	if got := dockSummary("claude", ix); got != "Switch model?" {
		t.Errorf("summary = %q", got)
	}
}

func TestTerminalPromptHeadingFallsBack(t *testing.T) {
	if h := promptHeading("claude", &session.Interaction{Kind: session.InteractionTerminal}); !strings.Contains(h, "Terminal dialog") {
		t.Errorf("heading = %q", h)
	}
}
