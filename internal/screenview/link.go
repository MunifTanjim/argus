package screenview

import "github.com/MunifTanjim/argus/internal/api"

// Link reports the client's link to the node: whether it is direct, and an
// identity that changes when the link is replaced. An empty id means the
// client does not report one.
type Link func() (direct bool, id string)

// viaSource is a client that reports the link each node uses.
type viaSource interface {
	NodeVias() map[string]string
}

// linkIDSource is a client that reports an identity for each node's link.
type linkIDSource interface {
	LinkID(nodeID string) (string, bool)
}

// Direct reports whether client c's link to nodeID is direct. A client
// without NodeVias, or with a nil map, is on the local socket, which is
// direct. Otherwise the link must be one api.ViaDirect accepts. An empty
// nodeID names the only node.
func Direct(c any, nodeID string) bool {
	vs, ok := c.(viaSource)
	if !ok {
		return true
	}
	vias := vs.NodeVias()
	if vias == nil {
		return true
	}
	via, found := vias[nodeID]
	if !found && nodeID == "" && len(vias) == 1 {
		for _, v := range vias {
			via = v
		}
	}
	return api.ViaDirect(via)
}

// LinkOf returns the Link of client c to nodeID. The link is direct by the
// rule of Direct, and only while c reports a link to the node.
func LinkOf(c any, nodeID string) Link {
	return func() (bool, string) {
		if !Direct(c, nodeID) {
			return false, ""
		}
		ls, ok := c.(linkIDSource)
		if !ok {
			return true, ""
		}
		id, ok := ls.LinkID(nodeID)
		if !ok {
			return false, ""
		}
		return true, id
	}
}
