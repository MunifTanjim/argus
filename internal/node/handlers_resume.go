package node

import (
	"context"
	"encoding/json"

	"github.com/MunifTanjim/argus/internal/api"
)

// errResumeRefused is every channel.resume failure: the reason would help a
// caller guess tokens.
var errResumeRefused = &api.RPCError{Code: api.CodeInvalidRequest, Message: "resume refused"}

// handleChannelResume moves the session named by the token onto the calling
// link. The link's own session ends and the link holds the resumed one; the
// link that held it keeps answering its calls in flight but gets none of its
// notifications. The ring after last_seq follows the reply.
func (d *Node) handleChannelResume(ctx context.Context, params json.RawMessage) (api.ChannelResumeResult, error) {
	p, err := api.Decode[api.ChannelResumeParams](params)
	if err != nil || p.Token == "" {
		return api.ChannelResumeResult{}, errResumeRefused
	}
	h, ok := holdFrom(ctx)
	after, hasAfter := afterReplyFrom(ctx)
	if !ok || !hasAfter {
		return api.ChannelResumeResult{}, errResumeRefused
	}
	who, ok := resumePrincipal(ctx)
	if !ok {
		return api.ChannelResumeResult{}, errResumeRefused
	}
	h.resumeMu.Lock()
	defer h.resumeMu.Unlock()
	own := h.sess.Load()
	s, token, err := d.sessions.resume(p.Token, p.LastSeq, who, h.sink)
	if err != nil {
		return api.ChannelResumeResult{}, errResumeRefused
	}
	h.sess.Store(s)
	s.addLink(h)
	if own != s {
		// own may be a session a resume elsewhere took from h.
		d.sessions.endIfHeld(own, h.sink)
	}
	if h.ctx.Err() != nil {
		// The link closed during the resume and may have released own
		// instead of s: end s if it closed for an admission reason, else
		// park s for another resume.
		if h.admissionClosed.Load() {
			d.sessions.endIfHeld(s, h.sink)
		} else {
			d.sessions.detach(s, h.sink)
		}
		return api.ChannelResumeResult{}, errResumeRefused
	}
	after.afterFn = func() { s.replay(h.sink) }
	return api.ChannelResumeResult{Token: token}, nil
}

// linkReq is what a request carries about the link it arrived on, in one
// context value.
type linkReq struct {
	cs   *chanState   // the channel; nil on a local socket connection
	hold *sessionHold // the link's session hold; nil off a link
	sess *linkSession // the session hold carried when the request was read
	// afterFn is work a handler leaves for after the reply, once
	// withAfterReply set hasAfter.
	afterFn  func()
	hasAfter bool
	// ticket is the request's number in hold.reading while it is held
	// there, an input method read but not yet in its session's input order;
	// 0 otherwise.
	ticket uint64
	// readNo is the request's number in hold.reading; 0 for a request that
	// took none.
	readNo uint64
	// wakeHold is set when the ticket was dropped (see wakeHoldSession).
	wakeHold bool
}

// newLinkReq returns the linkReq of a request for method, read on hold
// (cs's, if cs is set) while it carried sess.
func newLinkReq(cs *chanState, hold *sessionHold, sess *linkSession, method string) *linkReq {
	r := &linkReq{cs: cs, hold: hold, sess: sess}
	if api.InputMethods[method] && sess != nil {
		r.ticket = hold.reading.take()
		r.readNo = r.ticket
	}
	return r
}

// ctx returns ctx carrying r, with r's session as notifier, for handlers
// that may leave work for after the reply (see done).
func (r *linkReq) ctx(ctx context.Context) context.Context {
	r.hasAfter = true
	return api.WithNotifier(withLinkReq(ctx, r), r.sess)
}

// dropTicketLocked ends r's hold in hold.reading. The caller holds
// r.sess.inputs.mu, and calls wakeHoldSession once it has released it.
func (r *linkReq) dropTicketLocked() {
	if r.ticket == 0 {
		return
	}
	r.hold.reading.drop(r.ticket)
	r.ticket = 0
	r.sess.inputs.broadcastLocked()
	r.wakeHold = true
}

// wakeHoldSession wakes the waiters of the session r's link holds now, when
// that is not the session r was read with and dropTicketLocked dropped r's
// ticket: their wait counts the link's reading too.
func (r *linkReq) wakeHoldSession() {
	if !r.wakeHold {
		return
	}
	r.wakeHold = false
	if cur := r.hold.sess.Load(); cur != nil && cur != r.sess {
		cur.inputs.mu.Lock()
		cur.inputs.broadcastLocked()
		cur.inputs.mu.Unlock()
	}
}

// done ends the request once its reply is written: it runs the work its
// handler left for then.
func (r *linkReq) done() {
	if r.ticket != 0 {
		r.sess.inputs.mu.Lock()
		r.dropTicketLocked()
		r.sess.inputs.mu.Unlock()
		r.wakeHoldSession()
	}
	if r.afterFn != nil {
		r.afterFn()
	}
}

type linkReqKey struct{}

func withLinkReq(ctx context.Context, r *linkReq) context.Context {
	return context.WithValue(ctx, linkReqKey{}, r)
}

func linkReqFrom(ctx context.Context) *linkReq {
	r, _ := ctx.Value(linkReqKey{}).(*linkReq)
	return r
}

// holdFrom returns the session hold of the link a request arrived on: a
// relay or direct channel, or a local socket connection.
func holdFrom(ctx context.Context) (*sessionHold, bool) {
	r := linkReqFrom(ctx)
	if r == nil || r.hold == nil {
		return nil, false
	}
	return r.hold, true
}

// resumePrincipal is who the calling link speaks for in a resume: a local
// socket connection is the owner; a channel speaks for its verified peer
// node, else its client. A node-opened channel served as a client channel
// (its key does not match the roster) speaks for no one. The caller has found
// the link's hold with holdFrom, so a request off a channel came over a socket.
func resumePrincipal(ctx context.Context) (principal, bool) {
	cs, ok := chanFrom(ctx)
	if !ok {
		return principal{owner: true}, true
	}
	if peer, ok := peerNodeFrom(ctx); ok {
		return principal{peer: peer}, true
	}
	if cs.opener != "" {
		return principal{}, false
	}
	return chanPrincipal(cs), true
}

// handleChannelEnd ends the calling link's session now: its terminals and
// transcript subscriptions go at once, not after a grace period. A session a
// resume moved to another link is left alone.
func (d *Node) handleChannelEnd(ctx context.Context, _ json.RawMessage) (any, error) {
	h, ok := holdFrom(ctx)
	if !ok {
		return nil, nil
	}
	s := h.sess.Load()
	if !d.sessions.endIfHeld(s, h.sink) {
		return nil, nil
	}
	d.dropConnTerms(s)
	d.dropConn(s)
	return nil, nil
}

// withAfterReply lets handlers of a request on ctx leave work for after its
// reply, which the caller runs with done.
func withAfterReply(ctx context.Context) (context.Context, *linkReq) {
	r := linkReqFrom(ctx)
	if r == nil {
		r = &linkReq{}
		ctx = withLinkReq(ctx, r)
	}
	r.hasAfter = true
	return ctx, r
}

// afterReplyFrom returns the request in ctx, if its handler may leave work
// for after the reply in afterFn.
func afterReplyFrom(ctx context.Context) (*linkReq, bool) {
	r := linkReqFrom(ctx)
	if r == nil || !r.hasAfter {
		return nil, false
	}
	return r, true
}
