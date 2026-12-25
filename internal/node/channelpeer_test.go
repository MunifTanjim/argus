package node

// channelPeer returns the peer node cs serves, or "" for a client channel or
// one the link's peer check closed. A node-opened channel is checked on every
// request (linkPolicy.checkPeer).
func (r *relayResponder) channelPeer(cs *chanState) string {
	if cs.opener == "" {
		return ""
	}
	p, _ := r.link.checkPeer(cs)
	return p
}
