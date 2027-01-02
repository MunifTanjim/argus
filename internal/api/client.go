package api

import (
	"context"
	"encoding/json"
	"net"
)

// Notification is a remote-initiated message (no response expected).
// When Enc is CBOR, Params holds CBOR bytes.
type Notification struct {
	Method string
	Params json.RawMessage
	Enc    Encoding
	// Seq is the notification's sequence number; 0 when the sender does not number it.
	Seq uint64
}

// Decode unmarshals Params into v by Enc. Empty params leave v untouched.
func (n Notification) Decode(v any) error {
	if len(n.Params) == 0 {
		return nil
	}
	return n.Enc.Unmarshal(n.Params, v)
}

// Client is a JSON-RPC client over a stream connection. It is a thin consumer
// wrapper around a Peer that serves no inbound methods and surfaces
// notifications on a channel.
type Client struct {
	peer   *Peer
	events chan Notification
}

// Dial connects to a unix socket node.
func Dial(socket string) (*Client, error) {
	conn, err := net.Dial("unix", socket)
	if err != nil {
		return nil, err
	}
	return NewClient(conn), nil
}

// NewClient wraps an established connection and starts its read loop.
func NewClient(conn net.Conn) *Client {
	c := &Client{events: make(chan Notification, 64)}
	c.peer = NewPeer(conn, PeerOptions{
		OnNotify: func(n Notification) {
			select {
			case c.events <- n:
			default: // drop if the consumer is slow
			}
		},
	})
	// Close events once the connection ends; safe since no OnNotify fires after Done.
	go func() {
		<-c.peer.Done()
		close(c.events)
	}()
	return c
}

// Events returns the channel of remote notifications. Closed when the connection
// ends.
func (c *Client) Events() <-chan Notification { return c.events }

// States satisfies the same client interface as ReconnectingClient. A plain Client
// never reconnects, so it returns a nil channel (which never fires).
func (c *Client) States() <-chan bool { return nil }

// Reconnect is a no-op: a plain Client does not reconnect.
func (c *Client) Reconnect() {}

// Quarantined is always false: the plaintext client never enforces trust-log locking.
func (c *Client) Quarantined() bool { return false }

// Close terminates the connection.
func (c *Client) Close() error { return c.peer.Close() }

// Call sends a request and unmarshals the result into out (which may be nil).
func (c *Client) Call(method string, params, out any) error {
	return c.peer.Call(method, params, out)
}

// CallInline is Call with inline run in reply order (see Peer.CallInline).
func (c *Client) CallInline(method string, params, out any, inline func(error)) error {
	return c.peer.CallInline(method, params, out, inline)
}

// CallContext is Call bounded by ctx: on cancel or deadline it abandons the request
// and closes the connection so the peer does not serve a stale response.
func (c *Client) CallContext(ctx context.Context, method string, params, out any) error {
	return c.peer.CallContext(ctx, method, params, out)
}
