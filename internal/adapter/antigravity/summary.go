package antigravity

import (
	"strings"

	"github.com/MunifTanjim/argus/internal/session"
	"github.com/MunifTanjim/argus/internal/transcript"
)

// summarizeEntries reads the model and prompt tokens from the latest turn
// footer that has them (agy 1.0 transcripts have neither). Returns nil when
// empty.
func summarizeEntries(entries []transcript.Entry) *session.Summary {
	s := &session.Summary{}
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		if e.Kind == transcript.EntryTurnEnd {
			if s.ModelName == "" && e.ModelName != "" {
				s.ModelName, s.ModelColor = e.ModelName, e.ModelColor
			}
			if s.Tokens == 0 && e.Usage.Context() > 0 {
				s.Tokens = e.Usage.Context()
			}
		}
		if s.LastActivity == "" && e.Timestamp != "" {
			s.LastActivity = e.Timestamp
		}
		if s.Task == "" && e.Kind == transcript.EntryUser && strings.TrimSpace(e.Text) != "" {
			if line, ok := transcript.ArgusTaskLine(e.Text); ok {
				s.Task = line
			} else {
				s.Task = firstLine(e.Text)
			}
		}
		if s.Task != "" && s.LastActivity != "" && s.ModelName != "" && s.Tokens > 0 {
			break
		}
	}
	if *s == (session.Summary{}) {
		return nil
	}
	return s
}

// buildSummary assembles a session card. The model comes from the transcript,
// else the conversation db (agy 1.0), else hookModel.
func buildSummary(convID, transcriptPath, hookModel string) *session.Summary {
	var s *session.Summary
	if transcriptPath != "" {
		if entries, err := parseTranscript(transcriptPath, false); err == nil {
			s = summarizeEntries(entries)
		}
	}
	if s != nil && s.ModelName != "" {
		return s
	}
	name, color := conversationModel(convID) // agy-legacy: agy 1.0.x transcripts carry no model
	if name == "" && hookModel != "" {
		name, color = modelNameColor(hookModel)
	}
	if name != "" {
		if s == nil {
			s = &session.Summary{}
		}
		s.ModelName, s.ModelColor = name, color
	}
	return s
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return strings.TrimSpace(s)
}

// refreshesSummary reports whether a hook event should re-fold the transcript. Only
// PreInvocation: Stop is too slow (agy tears the hook down before delivery reaches argusd).
func refreshesSummary(event string) bool {
	return event == "PreInvocation"
}
