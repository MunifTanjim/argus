package opencode

import (
	"context"
	"errors"
	"fmt"

	"github.com/MunifTanjim/argus/internal/api"
	"github.com/MunifTanjim/argus/internal/session"
)

func mapResponse(p api.RespondParams) string {
	if p.Behavior == "deny" || p.OptionValue == "deny" {
		return "reject"
	}
	return "once"
}

// respond answers one prompt shown on sess (a root). A reply that names its
// request answers that one; one that does not (older clients) answers the
// oldest. The reply goes to the session that raised the prompt, which can be a
// child (subagent) session.
func (d *discoverer) respond(ctx context.Context, sess session.Session, p api.RespondParams) error {
	sid, reqID, err := d.claim(sess.AgentSessionID, p.RequestID)
	if err != nil {
		return err
	}

	// Check the claimed request is still the open one: it can be answered
	// elsewhere, and a newer prompt take its place, after claim.
	d.mu.Lock()
	pf := d.pendForm[sid]
	permID := d.pendPerm[sid]
	d.mu.Unlock()
	if pf != nil && (reqID == "" || reqID == pf.formID) {
		return d.replyForm(ctx, sid, p, pf)
	}
	if reqID != "" && reqID != permID {
		return errors.New("opencode: the request was already answered or withdrawn")
	}
	if permID == "" {
		return fmt.Errorf("opencode: no pending permission for session %s", sid)
	}
	c, err := d.liveClient()
	if err != nil {
		return err
	}
	decision := mapResponse(p)
	message := ""
	if decision == "reject" {
		message = p.Reason
	}
	if err := c.respondPermission(ctx, sid, permID, decision, message); err != nil {
		return err
	}
	d.clearPerm(sid, permID)
	return nil
}

// claim returns the session that raised the prompt a reply on root answers, and
// that prompt's request id ("" when only the legacy per-session record applies).
func (d *discoverer) claim(root, requestID string) (string, string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if requestID != "" {
		q, ok := d.prompts[requestID]
		if !ok || d.rootOfLocked(q.sessionID) != root {
			return "", "", errors.New("opencode: the request was already answered or withdrawn")
		}
		return q.sessionID, requestID, nil
	}
	if head := d.headLocked(root); head != nil {
		return head.sessionID, head.ix.RequestID, nil
	}
	return root, "", nil
}

func (d *discoverer) replyForm(ctx context.Context, sid string, p api.RespondParams, pf *pendingForm) error {
	c, err := d.liveClient()
	if err != nil {
		return err
	}
	answer := map[string]any{}
	for _, f := range pf.fields {
		raw, ok := p.Answers[f.question]
		if !ok {
			continue
		}
		switch v := raw.(type) {
		case string:
			answer[f.key] = f.translate(v)
		case []any:
			vals := make([]string, 0, len(v))
			for _, item := range v {
				if label, ok := item.(string); ok {
					vals = append(vals, f.translate(label))
				}
			}
			answer[f.key] = vals
		}
	}
	if err := c.replyForm(ctx, sid, pf.formID, answer); err != nil {
		return err
	}
	d.clearForm(sid, pf.formID)
	return nil
}

func (f pendingField) translate(label string) string {
	if v, ok := f.valueByLabel[label]; ok {
		return v
	}
	return label
}
