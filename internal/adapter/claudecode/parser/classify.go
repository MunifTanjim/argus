package parser

import (
	"strings"
	"time"
)

// ClassifyAll maps a raw Entry to its classified messages: one, or one per
// teammate block when Claude Code delivers several teammate messages in one
// prompt. Returns nil for noise and sidechain entries.
func ClassifyAll(e Entry) []ClassifiedMsg {
	// Sidechain = off main thread; we only show the main thread.
	if e.IsSidechain {
		return nil
	}

	ts := parseTimestamp(e.Timestamp)

	if noiseEntryTypes[e.Type] {
		return nil
	}

	// Only nested_memory ("Loaded X") and queued user prompts surface; every
	// other attachment subtype (incl. queued task notifications) is
	// infrastructure. Enumerating tightly keeps the "unknown → drop" invariant.
	if e.Type == "attachment" {
		if e.Attachment.Type == "nested_memory" && e.Attachment.DisplayPath != "" {
			return one(MemoryLoadMsg{
				Timestamp:   ts,
				DisplayPath: e.Attachment.DisplayPath,
			})
		}
		if e.Attachment.Type == "queued_command" && e.Attachment.CommandMode == "prompt" &&
			strings.TrimSpace(e.Attachment.Prompt) != "" {
			if o := e.Attachment.Origin; o.Kind == "peer" {
				if text := peerText(o, e.Attachment.Prompt); text != "" {
					return one(TeammateMsg{Timestamp: ts, Text: text, TeammateID: peerName(o)})
				}
				return nil
			}
			return one(QueuedPromptMsg{Timestamp: ts, Text: e.Attachment.Prompt})
		}
		return nil
	}

	// System side-events: only away_summary (the session recap) surfaces as a system
	// card, and compact_boundary as a marker that draws nothing; every other
	// subtype is infrastructure. Mirrors the attachment handling.
	if e.Type == "system" {
		if e.Subtype == "compact_boundary" {
			return one(CompactBoundaryMsg{Timestamp: ts})
		}
		if e.Subtype == "away_summary" {
			if text := strings.TrimSpace(ExtractText(e.Content)); text != "" {
				return one(SystemMsg{Timestamp: ts, Output: text, Label: "Recap"})
			}
		}
		return nil
	}

	// Summary entries are compression boundaries; title is in e.Summary, not content.
	if e.Type == "summary" {
		return one(CompactMsg{
			Timestamp: ts,
			Text:      e.Summary,
		})
	}

	if e.Type == "assistant" && e.Message.Model == "<synthetic>" {
		return nil
	}

	content := decodeContent(e.Message.Content)
	contentStr := content.text()

	// The interruption marker folds into the AI turn as a flag (never rendered) so
	// IsOngoing can see a turn that ended by interrupt; the raw marker text is
	// otherwise dropped as noise.
	if e.Type == "user" && isInterruptMarker(content, strings.TrimSpace(contentStr)) {
		return one(AIMsg{Timestamp: ts, SessionID: e.SessionID, IsMeta: true, Interrupted: true})
	}

	if e.Type == "user" && isUserNoise(contentStr) {
		return nil
	}

	if e.Type == "user" {
		trimmed := strings.TrimSpace(contentStr)
		if teammateMessageRe.MatchString(trimmed) {
			return teammateMsgs(trimmed, ts)
		}
	}

	// System message: user entry wrapping command output.
	if e.Type == "user" {
		trimmed := strings.TrimSpace(contentStr)
		if strings.HasPrefix(trimmed, localCommandStdoutTag) || strings.HasPrefix(trimmed, localCommandStderrTag) {
			return one(SystemMsg{
				Timestamp: ts,
				Output:    ExtractCommandOutput(contentStr),
			})
		}

		// Inline !bash mode input.
		if strings.HasPrefix(trimmed, bashInputTag) {
			cmd := ""
			if m := reBashInput.FindStringSubmatch(contentStr); m != nil {
				cmd = strings.TrimSpace(m[1])
			}
			return one(ShellMsg{Timestamp: ts, Command: cmd})
		}

		// Inline !bash mode output.
		if strings.HasPrefix(trimmed, bashStdoutTag) || strings.HasPrefix(trimmed, bashStderrTag) {
			stderrContent := ""
			if m := reBashStderr.FindStringSubmatch(contentStr); m != nil {
				stderrContent = strings.TrimSpace(m[1])
			}
			return one(ShellOutputMsg{
				Timestamp: ts,
				Output:    extractBashOutput(contentStr),
				IsError:   stderrContent != "",
			})
		}

		// Background task notifications.
		if strings.HasPrefix(trimmed, taskNotificationTag) {
			status := ""
			if m := reTaskNotifyStatus.FindStringSubmatch(contentStr); m != nil {
				status = strings.TrimSpace(m[1])
			}
			return one(SystemMsg{
				Timestamp: ts,
				Output:    extractTaskNotification(contentStr),
				IsError:   status == "killed",
			})
		}
	}

	// Deferred tool-load responses: "Tool loaded." + a matches array. Caught
	// here so they don't become a UserMsg that starts a spurious user chunk.
	if e.Type == "user" && strings.TrimSpace(contentStr) == "Tool loaded." {
		if names := extractToolSearchMatches(e.ToolUseResult); len(names) > 0 {
			return one(SystemMsg{
				Timestamp: ts,
				Output:    "Loaded: " + strings.Join(names, ", "),
			})
		}
	}

	// A peer agent's message (a subagent's hand-back report, or another session
	// messaging this one) lands mid-turn like a teammate message.
	if e.Type == "user" && e.Origin.Kind == "peer" {
		if text := peerText(e.Origin, contentStr); text != "" {
			return one(TeammateMsg{Timestamp: ts, Text: text, TeammateID: peerName(e.Origin), AgentID: e.Origin.SenderTaskID})
		}
		return nil
	}

	// User message: type=user, not isMeta, real content, not system output.
	if e.Type == "user" && !e.IsMeta {
		trimmed := strings.TrimSpace(contentStr)

		excluded := false
		for _, tag := range systemOutputTags {
			if strings.HasPrefix(trimmed, tag) {
				excluded = true
				break
			}
		}

		if !excluded && hasUserContent(content, contentStr) {
			return one(UserMsg{
				Timestamp:      ts,
				SessionID:      e.SessionID,
				UUID:           e.UUID,
				Text:           SanitizeContent(contentStr),
				PermissionMode: e.PermissionMode,
			})
		}
	}

	// AI message: assistant responses.
	if e.Type == "assistant" {
		thinking, toolCalls, blocks := extractAssistantDetails(content)
		stopReason := ""
		if e.Message.StopReason != nil {
			stopReason = *e.Message.StopReason
		}
		return one(AIMsg{
			Timestamp:     ts,
			SessionID:     e.SessionID,
			Model:         e.Message.Model,
			Text:          SanitizeContent(contentStr),
			ThinkingCount: thinking,
			ThinkingMs:    e.ThinkingDurationMs,
			ToolCalls:     toolCalls,
			Blocks:        blocks,
			Usage: Usage{
				InputTokens:         e.Message.Usage.InputTokens,
				OutputTokens:        e.Message.Usage.OutputTokens,
				CacheReadTokens:     e.Message.Usage.CacheReadInputTokens,
				CacheCreationTokens: e.Message.Usage.CacheCreationInputTokens,
			},
			MessageID:  e.Message.ID,
			StopReason: stopReason,
		})
	}

	// Fallback for remaining user entries (isMeta slash commands, and
	// tool_result entries where isMeta is null). extractMetaBlocks returns
	// tool_result blocks if present, else a text fallback mergeAIBuffer ignores.
	blocks := extractMetaBlocks(content, contentStr)
	// One result line is one tool result; its gitOperation belongs to that block.
	if len(blocks) == 1 && blocks[0].Type == "tool_result" {
		blocks[0].GitOp = parseGitOp(e.ToolUseResult, blocks[0].Content)
	}
	return one(AIMsg{
		Timestamp: ts,
		SessionID: e.SessionID,
		Text:      contentStr,
		IsMeta:    true,
		Blocks:    blocks,
	})
}

// peerPreamble is the harness text ahead of a subagent's hand-back report; the
// report lines after it are indented by two spaces.
const peerPreamble = "The report follows:\n"

func peerText(o Origin, content string) string {
	body := o.Body
	if body == "" {
		body = strings.TrimPrefix(strings.TrimSpace(content), "Another Claude session sent a message:")
		if m := agentMessageRe.FindStringSubmatch(body); m != nil {
			body = m[1]
		}
	} else if o.Handback {
		if i := strings.Index(body, peerPreamble); i >= 0 {
			lines := strings.Split(body[i+len(peerPreamble):], "\n")
			for j, l := range lines {
				lines[j] = strings.TrimPrefix(l, "  ")
			}
			body = strings.Join(lines, "\n")
		}
	}
	return strings.TrimSpace(body)
}

func peerName(o Origin) string {
	switch {
	case o.Name != "":
		return o.Name
	case o.From != "" && o.From != "unknown":
		return o.From
	default:
		return "agent"
	}
}

// teammateMsgs maps each <teammate-message> block of a prompt to a
// TeammateMsg, in order. Team-coordination protocol JSON (idle, shutdown,
// assignments) is not human-readable output: an idle_notification becomes a
// "went idle / done" marker, and the rest (shutdown handshakes, task
// assignments) drop. A tag with no closing tag is one block that holds the
// whole text.
func teammateMsgs(text string, ts time.Time) []ClassifiedMsg {
	blocks := teammateBlockRe.FindAllStringSubmatch(text, -1)
	if len(blocks) == 0 {
		blocks = [][]string{{text, text, text}}
	}
	var out []ClassifiedMsg
	for _, b := range blocks {
		tag, inner := b[1], strings.TrimSpace(b[2])
		tm := TeammateMsg{Timestamp: ts, TeammateID: extractTeammateID(tag), Color: extractTeammateColor(tag)}
		if m := teammateProtocolRe.FindStringSubmatch(inner); m != nil {
			if m[1] != "idle_notification" {
				continue
			}
			tm.IsIdle = true
		} else {
			tm.Text = SanitizeContent(inner)
			tm.Summary = extractTeammateSummary(tag)
		}
		out = append(out, tm)
	}
	return out
}

func one(m ClassifiedMsg) []ClassifiedMsg { return []ClassifiedMsg{m} }
