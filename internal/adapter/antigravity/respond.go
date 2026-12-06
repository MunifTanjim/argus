package antigravity

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/MunifTanjim/argus/internal/adapter"
	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/session"
)

var _ adapter.Responder = agAdapter{}

// Respond answers an ask_question through agy server. A session that is not
// attached to the server shows a terminal card, which has no answer.
func (agAdapter) Respond(ctx context.Context, sess session.Session, p api.RespondParams) error {
	if sess.Interaction == nil || sess.Interaction.Kind != session.InteractionQuestion {
		return errors.New("antigravity: argus answers only ask_question, through agy server")
	}
	srv, ok := readServer()
	if !ok {
		return errors.New("antigravity: agy server is not running; answer in the terminal")
	}
	step, err := srv.waitingQuestion(ctx, sess.AgentSessionID)
	if err != nil {
		return err
	}
	switch p.QuestionAction {
	case "":
		return srv.answerQuestion(ctx, sess.AgentSessionID, step, askResponses(step.Questions, p.Answers), false)
	// agy has no "chat about this": both cancel ask_question, and the agent
	// reads "user cancelled ask_question".
	case "cancel", "chat":
		return srv.answerQuestion(ctx, sess.AgentSessionID, step, nil, true)
	}
	return fmt.Errorf("antigravity: unknown question action %q", p.QuestionAction)
}

// askResponses converts argus answers (question → label, []label, or text)
// into agy responses. A label selects its option; other text is the write-in
// answer. A question with no answer is skipped.
func askResponses(qs []askQuestion, answers map[string]any) []askResponse {
	out := make([]askResponse, 0, len(qs))
	for _, q := range qs {
		r := askResponse{askQuestion: q}
		var labels []string
		switch v := answers[q.Question].(type) {
		case string:
			labels = []string{v}
		case []any:
			for _, it := range v {
				if s, ok := it.(string); ok {
					labels = append(labels, s)
				}
			}
		case []string:
			labels = v
		}
		var writeIn []string
		for _, l := range labels {
			if l = strings.TrimSpace(l); l == "" {
				continue
			}
			if id, ok := optionID(q.Options, l); ok {
				r.SelectedOptionIDs = append(r.SelectedOptionIDs, id)
			} else {
				writeIn = append(writeIn, l)
			}
		}
		r.WriteInResponse = strings.Join(writeIn, ", ")
		r.Skipped = len(r.SelectedOptionIDs) == 0 && r.WriteInResponse == ""
		out = append(out, r)
	}
	return out
}

func optionID(opts []askOption, label string) (string, bool) {
	for _, o := range opts {
		if o.Text == label {
			return o.ID, true
		}
	}
	return "", false
}
