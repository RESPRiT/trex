// Package rex speaks the Rex server's wire protocol: the JSON control
// connection (rex.control.v1) and binary data connections
// (rex.data.terminal.v1). The protocol is described by the server itself at
// GET /llms.txt.
package rex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/coder/websocket"
)

// APIRevision is the control API revision trex is written against.
const APIRevision = 24

// APIError is an error returned by a control API method.
type APIError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Status  int    `json:"status"`
}

func (e *APIError) Error() string { return fmt.Sprintf("%s: %s", e.Code, e.Message) }

// Event is one event from the control connection. Session events are
// unwrapped: Type is the inner event's type and Session names its session.
type Event struct {
	Seq     uint64
	Session string
	Type    string
	Payload json.RawMessage
}

type message struct {
	Type    string          `json:"type"`
	ID      string          `json:"id,omitempty"`
	Seq     uint64          `json:"seq,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
	Error   *APIError       `json:"error,omitempty"`

	// welcome fields
	Protocol    string `json:"protocol,omitempty"`
	APIRevision int    `json:"api_revision,omitempty"`
	Client      *struct {
		ID string `json:"id"`
	} `json:"client,omitempty"`
}

type result struct {
	payload json.RawMessage
	err     error
}

// Conn is a control connection.
type Conn struct {
	Socket   string // unix socket path
	ClientID string

	ws      *websocket.Conn
	wmu     sync.Mutex
	nextID  atomic.Uint64
	pmu     sync.Mutex
	pending map[string]chan result

	// Events receives every event in order. It is closed when the
	// connection ends; Err then reports why.
	Events chan Event
	// AsyncErrs receives errors from calls made with Go. Errors are dropped
	// if nobody reads them.
	AsyncErrs chan error

	errMu sync.Mutex
	err   error

	// dial opens a connection to the server, for the control connection
	// and every data connection. Tests use an in-memory network.
	dial dialFunc
}

type dialFunc func(ctx context.Context) (net.Conn, error)

func unixDialer(socket string) dialFunc {
	return func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", socket)
	}
}

func httpClient(dial dialFunc) *http.Client {
	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dial(ctx)
		},
		// Each dial makes a new Transport, so keeping a connection for
		// reuse would leak it: a refused upgrade (not 101) would leave it,
		// and its goroutines, in an idle pool nothing uses again.
		DisableKeepAlives: true,
	}}
}

// Dial opens a control connection over the server's unix socket.
func Dial(ctx context.Context, socket, version string) (*Conn, error) {
	return dial(ctx, socket, version, unixDialer(socket))
}

func dial(ctx context.Context, socket, version string, d dialFunc) (*Conn, error) {
	ws, _, err := websocket.Dial(ctx, "ws://localhost/api/control", &websocket.DialOptions{
		HTTPClient:      httpClient(d),
		Subprotocols:    []string{"rex.control.v1"},
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		return nil, fmt.Errorf("connecting to %s: %w", socket, err)
	}
	ws.SetReadLimit(64 << 20)

	hello, _ := json.Marshal(map[string]any{
		"type":         "hello",
		"api_revision": APIRevision,
		"client":       map[string]string{"kind": "app", "name": "trex", "version": version},
	})
	if err := ws.Write(ctx, websocket.MessageText, hello); err != nil {
		return nil, err
	}
	_, data, err := ws.Read(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading welcome: %w", err)
	}
	var w message
	if err := json.Unmarshal(data, &w); err != nil || w.Type != "welcome" || w.Protocol != "rex.control.v1" {
		return nil, fmt.Errorf("unexpected first message: %.200s", data)
	}
	c := &Conn{
		Socket:    socket,
		dial:      d,
		ws:        ws,
		pending:   map[string]chan result{},
		Events:    make(chan Event, 1024),
		AsyncErrs: make(chan error, 64),
	}
	if w.Client != nil {
		c.ClientID = w.Client.ID
	}
	go c.readLoop()
	return c, nil
}

func (c *Conn) setErr(err error) {
	c.errMu.Lock()
	if c.err == nil {
		c.err = err
	}
	c.errMu.Unlock()
}

// Err reports why the connection ended.
func (c *Conn) Err() error {
	c.errMu.Lock()
	defer c.errMu.Unlock()
	return c.err
}

func (c *Conn) readLoop() {
	defer func() {
		close(c.Events)
		c.pmu.Lock()
		for id, ch := range c.pending {
			ch <- result{err: errors.New("connection closed")}
			delete(c.pending, id)
		}
		c.pmu.Unlock()
	}()
	for {
		_, data, err := c.ws.Read(context.Background())
		if err != nil {
			c.setErr(err)
			return
		}
		var m message
		if err := json.Unmarshal(data, &m); err != nil {
			continue
		}
		switch m.Type {
		case "response":
			c.pmu.Lock()
			ch := c.pending[m.ID]
			delete(c.pending, m.ID)
			c.pmu.Unlock()
			if ch != nil {
				if m.Error != nil {
					ch <- result{err: m.Error}
				} else {
					ch <- result{payload: m.Payload}
				}
			}
		case "event":
			c.Events <- unwrapEvent(m.Seq, m.Payload)
		}
	}
}

func unwrapEvent(seq uint64, raw json.RawMessage) Event {
	var outer struct {
		Type    string          `json:"type"`
		Payload json.RawMessage `json:"payload"`
	}
	_ = json.Unmarshal(raw, &outer)
	ev := Event{Seq: seq, Type: outer.Type, Payload: outer.Payload}
	if outer.Type == "session_event" {
		var se struct {
			SessionID string `json:"session_id"`
			Event     struct {
				Type    string          `json:"type"`
				Payload json.RawMessage `json:"payload"`
			} `json:"event"`
		}
		if json.Unmarshal(outer.Payload, &se) == nil {
			ev.Session, ev.Type, ev.Payload = se.SessionID, se.Event.Type, se.Event.Payload
		}
	}
	return ev
}

func (c *Conn) send(method string, payload any) (chan result, error) {
	id := strconv.FormatUint(c.nextID.Add(1), 10)
	req := map[string]any{"type": "request", "id": id, "method": method}
	if payload != nil {
		req["payload"] = payload
	}
	data, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	ch := make(chan result, 1)
	c.pmu.Lock()
	c.pending[id] = ch
	c.pmu.Unlock()
	// Writes are serialized so ordered methods (keys, focus, layout) reach
	// the server in the order they were issued.
	c.wmu.Lock()
	err = c.ws.Write(context.Background(), websocket.MessageText, data)
	c.wmu.Unlock()
	if err != nil {
		c.pmu.Lock()
		delete(c.pending, id)
		c.pmu.Unlock()
		return nil, err
	}
	return ch, nil
}

// Call invokes a method and waits for its result. If out is non-nil the
// result is decoded into it.
func (c *Conn) Call(ctx context.Context, method string, payload, out any) error {
	ch, err := c.send(method, payload)
	if err != nil {
		return err
	}
	select {
	case r := <-ch:
		if r.err != nil {
			return fmt.Errorf("%s: %w", method, r.err)
		}
		if out != nil {
			return json.Unmarshal(r.payload, out)
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Go invokes a method without waiting. The request is written before Go
// returns, so ordering relative to other calls is preserved. Failures are
// reported on AsyncErrs.
func (c *Conn) Go(method string, payload any) {
	ch, err := c.send(method, payload)
	if err != nil {
		c.asyncErr(fmt.Errorf("%s: %w", method, err))
		return
	}
	go func() {
		if r := <-ch; r.err != nil {
			c.asyncErr(fmt.Errorf("%s: %w", method, r.err))
		}
	}()
}

func (c *Conn) asyncErr(err error) {
	select {
	case c.AsyncErrs <- err:
	default:
	}
}

// Close closes the connection with a normal close frame, which ends the
// client on the server right away.
func (c *Conn) Close() error {
	return c.ws.Close(websocket.StatusNormalClosure, "")
}
