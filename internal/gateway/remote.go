package gateway

import (
	"net/url"
	"sync/atomic"

	"github.com/MunifTanjim/argus/internal/api"
)

// RemoteSource is a node reached over the WebSocket uplink, adapted to Source.
type RemoteSource struct {
	id, label, version string
	identityPubKey     string
	signerPubKey       string
	lockDisabled       bool
	p2pEndpoints       atomic.Pointer[[]string] // replaced by node.update
	caps               api.NodeCapabilities
	peer               *api.Peer
}

func NewRemoteSource(id api.IdentifyResult, peer *api.Peer) *RemoteSource {
	r := &RemoteSource{
		id: id.ID, label: id.Label, version: id.Version,
		identityPubKey: id.IdentityPubKey, signerPubKey: id.SignerPubKey,
		lockDisabled: id.LockDisabled, caps: id.Capabilities, peer: peer,
	}
	urls := sanitizeEndpoints(id.P2PEndpoints)
	r.p2pEndpoints.Store(&urls)
	return r
}

func (r *RemoteSource) ID() string                         { return r.id }
func (r *RemoteSource) Label() string                      { return r.label }
func (r *RemoteSource) Version() string                    { return r.version }
func (r *RemoteSource) Capabilities() api.NodeCapabilities { return r.caps }
func (r *RemoteSource) IdentityPubKey() string             { return r.identityPubKey }
func (r *RemoteSource) SignerPubKey() string               { return r.signerPubKey }
func (r *RemoteSource) LockDisabled() bool                 { return r.lockDisabled }
func (r *RemoteSource) P2PEndpoints() []string             { return *r.p2pEndpoints.Load() }

func (r *RemoteSource) setP2PEndpoints(urls []string) {
	urls = sanitizeEndpoints(urls)
	r.p2pEndpoints.Store(&urls)
}

func (r *RemoteSource) Done() <-chan struct{} { return r.peer.Done() }

// Limits on the direct URLs a node announces, from node.identify or
// node.update.
const (
	maxP2PEndpoints   = 8
	maxP2PEndpointLen = 256
)

// sanitizeEndpoints keeps the first maxP2PEndpoints URLs that are ws or wss
// with a host and at most maxP2PEndpointLen bytes, and drops the rest.
func sanitizeEndpoints(in []string) []string {
	var out []string
	for _, raw := range in {
		if len(out) == maxP2PEndpoints {
			break
		}
		if len(raw) > maxP2PEndpointLen {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || u.Hostname() == "" {
			continue
		}
		out = append(out, raw)
	}
	return out
}
