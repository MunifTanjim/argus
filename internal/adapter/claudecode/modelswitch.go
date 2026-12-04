package claudecode

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/MunifTanjim/argus/internal/adapter"
	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/session"
)

// modelSwitchEvent is the hook that runs before Claude Code applies a model
// switch. While the prompt cache is warm, Claude Code asks "Switch model?" in
// its terminal, and a hook can answer for it: allow skips the dialog, deny
// cancels the switch, ask leaves it to Claude.
const modelSwitchEvent = "PreModelSwitch"

// modelSwitchTool stands in for the tool name PermissionPayload returns for a
// model switch, so FormatDecision knows which hook's output to write.
const modelSwitchTool = modelSwitchEvent

// switchWindow is how long after argus sends "/model <name>" a PreModelSwitch
// from that session is taken to be that command's.
const switchWindow = time.Minute

// isModelCommand reports whether text is "/model <name>": a command that
// switches the model, not the bare "/model" that opens Claude's own picker.
func isModelCommand(text string) bool {
	rest, ok := strings.CutPrefix(strings.TrimSpace(text), "/model")
	return ok && strings.TrimSpace(rest) != "" && strings.HasPrefix(rest, " ")
}

// switchExpect remembers the sessions argus just sent "/model <name>" to. A
// PreModelSwitch is parked for an answer in argus only for those: from a switch
// typed in the terminal, no one is looking at argus, and the hook would hold
// Claude's own dialog back.
type switchExpect struct {
	mu sync.Mutex
	at map[string]time.Time // agent session id -> when argus sent the command
}

func (s *switchExpect) expect(agentSessionID string, now time.Time) {
	if s == nil || agentSessionID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.at == nil {
		s.at = map[string]time.Time{}
	}
	s.at[agentSessionID] = now
	slog.Info("expecting a model switch", "agent_session", agentSessionID)
}

// take reports whether agentSessionID has a fresh expectation, and spends it.
func (s *switchExpect) take(agentSessionID string, now time.Time) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	at, ok := s.at[agentSessionID]
	delete(s.at, agentSessionID)
	return ok && now.Sub(at) <= switchWindow
}

// parksSwitch reports whether a PreModelSwitch is parked for an answer in argus,
// and logs why it is or is not: a switch that never reaches the app is hard to
// tell from one that was never asked for. In a pane every switch is asked in
// argus too, since Claude's own dialog shows beside it (see AnswersByKeys);
// with no pane the hook holds Claude back, so only a switch argus asked for is.
func (a *ccAdapter) parksSwitch(p hookPayload, inPane bool) bool {
	if !p.PromptCacheWarm {
		slog.Info("model switch not parked", "agent_session", p.SessionID, "reason", "prompt cache cold")
		return false
	}
	asked := a.switches.take(p.SessionID, time.Now())
	if inPane {
		slog.Info("model switch parked", "agent_session", p.SessionID, "to", p.ToModel, "asked_by_argus", asked, "in_pane", true)
		return true
	}
	if !asked {
		slog.Info("model switch not parked", "agent_session", p.SessionID, "reason", "argus did not ask for it")
		return false
	}
	slog.Info("model switch parked", "agent_session", p.SessionID, "to", p.ToModel)
	return true
}

// switchInteraction is the "Switch model?" question for a PreModelSwitch,
// worded as Claude Code's own dialog is, with what the switch costs.
func switchInteraction(p hookPayload) *session.Interaction {
	to := modelDisplayName(p.ToModel)
	if strings.TrimSpace(p.ToModel) == "" {
		to = "the new model"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "This conversation is cached for the current model. Switching to **%s** means the full history gets re-read", to)
	if p.ContextTokens > 0 {
		fmt.Fprintf(&b, " (about %s tokens", compactCount(p.ContextTokens))
		if p.EstimatedCacheWriteUSD > 0 {
			fmt.Fprintf(&b, ", an estimated $%.2f to cache again", p.EstimatedCacheWriteUSD)
		}
		b.WriteString(")")
	}
	b.WriteString(".")
	return &session.Interaction{
		Kind:    session.InteractionPermission,
		Title:   "Switch model?",
		Message: b.String(),
		Options: []session.DecisionOption{
			{Label: "Yes, switch to " + to, Value: "allow"},
			{Label: "No, go back", Value: "deny"},
		},
	}
}

// compactCount writes n as "355.6k" or "1.2M".
func compactCount(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1_000)
	}
	return fmt.Sprintf("%d", n)
}

// AnswersByKeys reports that a model switch in a terminal pane is answered in
// Claude's own "Switch model?" dialog: the hook returns at once so the dialog
// shows, and an answer given in argus is typed into the pane. A session with no
// pane has no dialog to type into, so its hook waits for argus instead.
func (ccAdapter) AnswersByKeys(ev adapter.HookEvent) bool {
	return EventName(ev) == modelSwitchEvent && ev.TmuxPane != ""
}

// DialogKeys are the keys that answer Claude's "Switch model?" dialog the way
// output decides: Enter takes its first option, "Yes, switch to ...", and
// Escape cancels the switch. Anything else leaves the dialog to the person.
func (ccAdapter) DialogKeys(output string) []string {
	var out struct {
		HookSpecificOutput struct {
			PermissionDecision string `json:"permissionDecision"`
		} `json:"hookSpecificOutput"`
	}
	if json.Unmarshal([]byte(output), &out) != nil {
		return nil
	}
	switch out.HookSpecificOutput.PermissionDecision {
	case "allow":
		return []string{"Enter"}
	case "deny":
		return []string{"Escape"}
	}
	return nil
}

// DialogShown reports whether a captured pane shows Claude's "Switch model?"
// dialog: its title and its own key hint, so a transcript that only mentions
// the words does not count.
func (ccAdapter) DialogShown(screen string) bool {
	return strings.Contains(screen, "Switch model?") && strings.Contains(screen, "Esc to cancel")
}

// formatModelSwitch writes the PreModelSwitch hook's decision. Anything but an
// explicit allow or deny leaves the choice to Claude Code ("ask").
func formatModelSwitch(p api.RespondParams) string {
	var out struct {
		HookSpecificOutput struct {
			HookEventName            string `json:"hookEventName"`
			PermissionDecision       string `json:"permissionDecision"`
			PermissionDecisionReason string `json:"permissionDecisionReason,omitempty"`
		} `json:"hookSpecificOutput"`
	}
	h := &out.HookSpecificOutput
	h.HookEventName = modelSwitchEvent
	switch decision := firstNonEmpty(p.OptionValue, p.Behavior); decision {
	case "allow", "deny":
		h.PermissionDecision = decision
	default:
		h.PermissionDecision = "ask"
	}
	if h.PermissionDecision == "deny" {
		h.PermissionDecisionReason = firstNonEmpty(p.Reason, "Switch cancelled in argus")
	}
	b, _ := json.Marshal(out)
	return string(b)
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}
