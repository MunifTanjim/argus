// Package rex is a client for the Rex server API: the JSON control connection
// over the server's Unix socket.
package rex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// minRevision is the oldest Rex API revision that this client speaks.
const minRevision = 37

const (
	controlPath     = "/api/control"
	controlProtocol = "rex.control.v1"
	readLimit       = 16 << 20
	handshakeWait   = 10 * time.Second
	pingEvery       = 30 * time.Second
	pingWait        = 60 * time.Second
	eventQueue      = 256
)

// errClosed is the error of a call on a connection that ended.
var errClosed = errors.New("rex: connection closed")

// Error is an error that the server returned for a call.
type Error struct {
	Method  string
	Code    string
	Message string
}

func (e *Error) Error() string {
	return fmt.Sprintf("rex %s: %s (%s)", e.Method, e.Message, e.Code)
}

// IsCode reports whether err is a server error with the given code, such as
// "not_found" or "bad_request".
func IsCode(err error, code string) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}

// Event is one server event. For a session event, Type and Payload are those of
// the inner event, such as block_event.
type Event struct {
	Type    string
	Payload json.RawMessage
}

// Control is a control connection to one Rex server.
type Control struct {
	ws   *websocket.Conn
	next atomic.Uint64

	mu      sync.Mutex
	pending map[string]chan envelope

	events chan Event
	done   chan struct{}
	once   sync.Once
}

type envelope struct {
	Type    string          `json:"type"`
	ID      string          `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
	Error   *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type hello struct {
	Type           string     `json:"type"`
	APIRevision    int        `json:"api_revision"`
	APIMinRevision int        `json:"api_min_revision"`
	Client         clientInfo `json:"client"`
}

type clientInfo struct {
	Kind     string `json:"kind"`
	Platform string `json:"platform"`
	Name     string `json:"name"`
	Label    string `json:"label"`
}

type welcome struct {
	Type        string `json:"type"`
	APIRevision int    `json:"api_revision"`
}

// Dial opens a control connection to the server at the Unix socket path, and
// says hello as name.
func Dial(ctx context.Context, socketPath, name string) (*Control, error) {
	hctx, cancel := context.WithTimeout(ctx, handshakeWait)
	defer cancel()
	ws, _, err := websocket.Dial(hctx, "ws://localhost"+controlPath, &websocket.DialOptions{
		HTTPClient:   unixClient(socketPath),
		Subprotocols: []string{controlProtocol},
	})
	if err != nil {
		return nil, fmt.Errorf("rex: dial %s: %w", socketPath, err)
	}
	ws.SetReadLimit(readLimit)
	if err := handshake(hctx, ws, name); err != nil {
		_ = ws.CloseNow()
		return nil, err
	}
	c := &Control{
		ws:      ws,
		pending: map[string]chan envelope{},
		events:  make(chan Event, eventQueue),
		done:    make(chan struct{}),
	}
	go c.readLoop()
	go c.pingLoop()
	return c, nil
}

func unixClient(socketPath string) *http.Client {
	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socketPath)
		},
	}}
}

func handshake(ctx context.Context, ws *websocket.Conn, name string) error {
	b, _ := json.Marshal(hello{
		Type:           "hello",
		APIRevision:    minRevision,
		APIMinRevision: minRevision,
		Client:         clientInfo{Kind: "other", Platform: runtime.GOOS, Name: name, Label: name},
	})
	if err := ws.Write(ctx, websocket.MessageText, b); err != nil {
		return fmt.Errorf("rex: hello: %w", err)
	}
	_, msg, err := ws.Read(ctx)
	if err != nil {
		return fmt.Errorf("rex: hello: %w", err)
	}
	var w welcome
	if json.Unmarshal(msg, &w) != nil || w.Type != "welcome" {
		return fmt.Errorf("rex: server refused hello: %.200s", msg)
	}
	if w.APIRevision < minRevision {
		return fmt.Errorf("rex: server API revision %d is older than %d; upgrade Rex", w.APIRevision, minRevision)
	}
	return nil
}

// Events delivers server events. When the queue is full, new events are
// dropped, so a reader must treat events as hints and read the state again.
func (c *Control) Events() <-chan Event { return c.events }

// Done is closed when the connection ends.
func (c *Control) Done() <-chan struct{} { return c.done }

// Close ends the connection.
func (c *Control) Close() error {
	err := c.ws.Close(websocket.StatusNormalClosure, "")
	c.shutdown()
	return err
}

func (c *Control) shutdown() {
	c.once.Do(func() {
		close(c.done)
		_ = c.ws.CloseNow()
		c.mu.Lock()
		for id, ch := range c.pending {
			close(ch)
			delete(c.pending, id)
		}
		c.mu.Unlock()
	})
}

func (c *Control) readLoop() {
	defer c.shutdown()
	for {
		_, msg, err := c.ws.Read(context.Background())
		if err != nil {
			return
		}
		var env envelope
		if json.Unmarshal(msg, &env) != nil {
			continue
		}
		if env.Type == "event" {
			c.deliver(env)
			continue
		}
		if env.ID == "" {
			continue
		}
		c.mu.Lock()
		ch := c.pending[env.ID]
		delete(c.pending, env.ID)
		c.mu.Unlock()
		if ch != nil {
			ch <- env
		}
	}
}

func (c *Control) deliver(env envelope) {
	var outer struct {
		Type    string          `json:"type"`
		Payload json.RawMessage `json:"payload"`
	}
	if json.Unmarshal(env.Payload, &outer) != nil {
		return
	}
	ev := Event{Type: outer.Type, Payload: outer.Payload}
	if outer.Type == "session_event" {
		var inner struct {
			Event struct {
				Type    string          `json:"type"`
				Payload json.RawMessage `json:"payload"`
			} `json:"event"`
		}
		if json.Unmarshal(outer.Payload, &inner) != nil {
			return
		}
		ev = Event{Type: inner.Event.Type, Payload: inner.Event.Payload}
	}
	select {
	case c.events <- ev:
	default:
	}
}

func (c *Control) pingLoop() {
	t := time.NewTicker(pingEvery)
	defer t.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-t.C:
			ctx, cancel := context.WithTimeout(context.Background(), pingWait)
			err := c.ws.Ping(ctx)
			cancel()
			if err != nil {
				c.shutdown()
				return
			}
		}
	}
}

// Call sends a request and decodes the response payload into result, unless
// result is nil.
func (c *Control) Call(ctx context.Context, method string, args, result any) error {
	if args == nil {
		args = struct{}{}
	}
	id := strconv.FormatUint(c.next.Add(1), 10)
	b, err := json.Marshal(struct {
		Type    string `json:"type"`
		ID      string `json:"id"`
		Method  string `json:"method"`
		Payload any    `json:"payload"`
	}{"request", id, method, args})
	if err != nil {
		return fmt.Errorf("rex %s: %w", method, err)
	}
	ch := make(chan envelope, 1)
	c.mu.Lock()
	select {
	case <-c.done:
		c.mu.Unlock()
		return errClosed
	default:
	}
	c.pending[id] = ch
	c.mu.Unlock()
	if err := c.ws.Write(ctx, websocket.MessageText, b); err != nil {
		c.forget(id)
		return fmt.Errorf("rex %s: %w", method, err)
	}
	select {
	case env, ok := <-ch:
		if !ok {
			return errClosed
		}
		if env.Error != nil {
			return &Error{Method: method, Code: env.Error.Code, Message: env.Error.Message}
		}
		if result == nil || len(env.Payload) == 0 {
			return nil
		}
		if err := json.Unmarshal(env.Payload, result); err != nil {
			return fmt.Errorf("rex %s: decode result: %w", method, err)
		}
		return nil
	case <-ctx.Done():
		c.forget(id)
		return ctx.Err()
	}
}

func (c *Control) forget(id string) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}
