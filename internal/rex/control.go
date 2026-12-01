// Package rex speaks the Rex server's wire protocol: the JSON control
// connection (rex.control.v1) and binary data connections
// (rex.data.terminal.v1). The protocol is described by the server itself at
// GET /llms.txt.
package rex

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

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
		ID             string `json:"id"`
		ReconnectToken string `json:"reconnect_token"`
		Resumed        bool   `json:"resumed"`
	} `json:"client,omitempty"`
	// Limits is decoded apart (see welcomeMaxMessage), so that one this
	// client can't read doesn't fail the welcome.
	Limits json.RawMessage `json:"limits,omitempty"`
}

// welcomeMaxMessage is limits.max_message_bytes from a welcome's limits,
// or 0, read as the floor, if it is missing or isn't an integer that fits.
func welcomeMaxMessage(limits json.RawMessage) int {
	var l struct {
		MaxMessageBytes int `json:"max_message_bytes"`
	}
	if len(limits) == 0 || json.Unmarshal(limits, &l) != nil {
		return 0
	}
	return l.MaxMessageBytes
}

type result struct {
	payload json.RawMessage
	err     error
}

// pendingCall is a request waiting for its response: a Call's, which
// waits on ch, or a Go's (ch nil), whose failure readLoop reports on
// AsyncErrs itself, and which a GoThen's then also hears about.
type pendingCall struct {
	ch     chan result
	method string
	then   func(json.RawMessage, error)
}

// ErrConnLost is the error a call gets when the connection ended, or
// failed to send it, before its response arrived. The server may have run
// the call anyway: "Check the state before you send one again."
var ErrConnLost = errors.New("connection closed")

// CallError is how a call made with Go reports its failure on AsyncErrs:
// the method, and why it failed (the server's *APIError).
type CallError struct {
	Method string
	Err    error
}

func (e *CallError) Error() string { return e.Method + ": " + e.Err.Error() }
func (e *CallError) Unwrap() error { return e.Err }

// Conn is a control connection.
type Conn struct {
	Addr     string // a unix socket's path, or an http:// or https:// URL
	ClientID string
	// Resumed reports whether this connection continued the client of the
	// connection it was reconnected from (see Reconnect): the same
	// ClientID, still attached to its sessions, and still owning its
	// blocks and data streams. It is false for a new client, including
	// when the server didn't accept the reconnect token.
	Resumed bool

	version string
	// maxMessage is limits.max_message_bytes from this connection's
	// welcome, 0 if it sent none. Set before dial returns, never after.
	maxMessage int
	// token is the reconnect_token from this connection's welcome, "" if
	// the server sent none. It is a secret: never log it or put it in an
	// error.
	token string
	// reconnecting is a one-slot lock that Reconnect holds while it dials.
	// superseded, guarded by it, is set once a Reconnect from this
	// connection has succeeded: the server has then retired token.
	reconnecting chan struct{}
	superseded   bool
	// abandoned is closed by Abandon. It ends the connection, and stops
	// readLoop waiting for room in Events that nobody will make.
	abandoned   chan struct{}
	abandonOnce sync.Once

	ws      *websocket.Conn
	wmu     sync.Mutex
	nextID  atomic.Uint64
	pmu     sync.Mutex
	pending map[string]pendingCall
	// ended is set, and lost filled, when the connection ends: lost holds
	// the method of every Go call the connection lost. Both under pmu.
	ended bool
	lost  []string

	// Events receives every event in order. It is closed when the
	// connection ends; Err then reports why.
	Events chan Event
	// AsyncErrs receives errors from calls made with Go. Errors are dropped
	// if nobody reads them.
	AsyncErrs chan error

	errMu sync.Mutex
	err   error

	// streams are the open data streams of this connection and of those it
	// was reconnected from.
	streams *streamSet

	// stopPing stops pingLoop. readLoop calls it when the connection
	// ends, however it ends.
	stopPing context.CancelFunc

	// dial opens a connection to the server, for the control connection
	// and every data connection. Tests use an in-memory network.
	dial dialFunc
}

type dialFunc func(ctx context.Context) (net.Conn, error)

// dialerOf is how to reach addr: nil, for net/http's own way, if it is a
// URL.
func dialerOf(addr string) dialFunc {
	if isURL(addr) {
		return nil
	}
	return unixDialer(addr)
}

func isURL(addr string) bool {
	return strings.HasPrefix(addr, "http://") || strings.HasPrefix(addr, "https://")
}

// apiURL is the URL of path on the server at addr.
func apiURL(addr, path string) string {
	if isURL(addr) {
		return strings.TrimRight(addr, "/") + path
	}
	return "http://localhost" + path // over a socket, any host works
}

func unixDialer(socket string) dialFunc {
	return func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", socket)
	}
}

// httpClient connects with dial, or as net/http does if it is nil.
func httpClient(dial dialFunc) *http.Client {
	t := &http.Transport{
		// Each dial makes a new Transport, so keeping a connection for
		// reuse would leak it: a refused upgrade (not 101) would leave it,
		// and its goroutines, in an idle pool nothing uses again.
		DisableKeepAlives: true,
		// A WebSocket needs HTTP/1.1: never negotiate HTTP/2.
		TLSNextProto: map[string]func(string, *tls.Conn) http.RoundTripper{},
	}
	if dial == nil {
		t.Proxy = http.ProxyFromEnvironment
	} else {
		t.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dial(ctx)
		}
	}
	return &http.Client{
		Transport: t,
		// The hello carries the reconnect token, for this server only.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// Dial opens a control connection to the server at addr: a unix socket's
// path, or an http:// or https:// URL.
func Dial(ctx context.Context, addr, version string) (*Conn, error) {
	return dial(ctx, addr, version, dialerOf(addr), "")
}

var (
	errConnAlive  = errors.New("rex: Reconnect on a connection that hasn't ended or been abandoned")
	errSuperseded = errors.New("rex: Reconnect on a connection already reconnected from: reconnect from the newest one")
	errNotDialed  = errors.New("rex: Reconnect on a Conn that Dial didn't open")
)

// Reconnect opens a new control connection to the same server, after c has
// ended, and continues c's client if the server still keeps it (llms.txt,
// "Reconnecting"): it sends the reconnect token from c's welcome, and the
// new Conn's Resumed reports whether the server accepted it. The new Conn
// carries the token from its own welcome, so reconnect from the newest
// Conn each time.
//
// If Reconnect fails, c is unchanged and can Reconnect again with the same
// token, as the spec asks when a connection drops before its welcome. If it
// succeeds, c is superseded: the server has retired c's token, so a later
// Reconnect on c fails without dialing.
//
// Reconnect on a connection that hasn't ended (Err is nil) and wasn't
// abandoned fails without dialing: a client has one connection at a time.
// Abandon a live connection first to replace it; Close would end the
// client.
// Concurrent calls on one Conn run one at a time, so at most one of them
// can succeed; the others then fail as superseded. A Conn whose server
// sent no reconnect token (a server that can't resume clients) reconnects
// as a new client, with Resumed false.
func (c *Conn) Reconnect(ctx context.Context) (*Conn, error) {
	if c.reconnecting == nil {
		return nil, errNotDialed
	}
	select {
	case c.reconnecting <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-c.reconnecting }()
	if c.superseded {
		return nil, errSuperseded
	}
	if c.Err() == nil && !c.isAbandoned() {
		return nil, errConnAlive
	}
	n, err := dial(ctx, c.Addr, c.version, c.dial, c.token)
	if err != nil {
		return nil, err
	}
	c.superseded = true
	n.streams = c.streams
	if isURL(c.Addr) {
		n.streams.drop()
	}
	return n, nil
}

// ClientName is the name trex gives the server for itself in its hello,
// which session.list_clients reports as the client's info.name.
const ClientName = "trex"

// dial opens a control connection, continuing the client that token names
// if it isn't "".
func dial(ctx context.Context, addr, version string, d dialFunc, token string) (*Conn, error) {
	ws, _, err := websocket.Dial(ctx, apiURL(addr, "/api/control"), &websocket.DialOptions{
		HTTPClient:      httpClient(d),
		Subprotocols:    []string{"rex.control.v1"},
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		return nil, fmt.Errorf("connecting to %s: %w", addr, err)
	}
	ws.SetReadLimit(64 << 20)

	h := map[string]any{
		"type":         "hello",
		"api_revision": APIRevision,
		"client":       map[string]string{"kind": "app", "name": ClientName, "version": version},
	}
	if token != "" {
		h["reconnect_token"] = token
	}
	hello, _ := json.Marshal(h)
	if err := ws.Write(ctx, websocket.MessageText, hello); err != nil {
		ws.CloseNow()
		return nil, fmt.Errorf("sending hello: %w", err)
	}
	_, data, err := ws.Read(ctx)
	if err != nil {
		ws.CloseNow()
		return nil, fmt.Errorf("reading welcome: %w", err)
	}
	var w message
	if err := json.Unmarshal(data, &w); err != nil {
		ws.CloseNow()
		return nil, fmt.Errorf("unexpected first message: not JSON (%d bytes)", len(data))
	} else if w.Type != "welcome" || w.Protocol != "rex.control.v1" {
		// Never echo the message: a welcome carries a reconnect token.
		ws.CloseNow()
		return nil, fmt.Errorf("unexpected first message: type %.40q, protocol %.40q", w.Type, w.Protocol)
	}
	c := &Conn{
		Addr:         addr,
		dial:         d,
		ws:           ws,
		version:      version,
		reconnecting: make(chan struct{}, 1),
		abandoned:    make(chan struct{}),
		streams:      &streamSet{},
		pending:      map[string]pendingCall{},
		Events:       make(chan Event, 1024),
		AsyncErrs:    make(chan error, 64),
	}
	if w.Client != nil {
		c.ClientID, c.token, c.Resumed = w.Client.ID, w.Client.ReconnectToken, w.Client.Resumed
	}
	c.maxMessage = welcomeMaxMessage(w.Limits)
	pctx, stop := context.WithCancel(context.Background())
	c.stopPing = stop
	go c.readLoop()
	go c.pingLoop(pctx)
	return c, nil
}

// MinMessageBytes is the spec's floor for limits.max_message_bytes: every
// server accepts and may send messages of this size.
const MinMessageBytes = 65536

// MaxMessageBytes is limits.max_message_bytes from the welcome: the
// largest message the server sends or accepts. A value that is missing,
// not an integer that fits, or below the spec's floor reads as 65536,
// which every server allows. It never changes: a Reconnect returns a new
// Conn, which carries its own welcome's value.
func (c *Conn) MaxMessageBytes() int {
	return max(c.maxMessage, MinMessageBytes)
}

// Keepalive. The server pings the client every 120 seconds and waits up
// to 60 seconds for each answer (it drops the client after 3 unanswered
// in a row); a client should "ping the server on the same schedule, so
// that your client notices when the server is gone too" (llms.txt,
// "Staying Connected"). trex pings as often and waits as long, but drops
// the connection after one unanswered ping, so that a hung server is
// noticed within three minutes.
const (
	pingInterval = 120 * time.Second
	pingTimeout  = 60 * time.Second
)

// Over a network, whose connections can die without a word, trex notices
// within 45 seconds, as ssh does with the tunnel's options.
const (
	urlPingInterval = 15 * time.Second
	urlPingTimeout  = 30 * time.Second
)

var errURLPingTimeout = fmt.Errorf("no answer to a ping within %v (pinging every %v): treating the Rex server as gone", urlPingTimeout, urlPingInterval)

// errPingTimeout is Err for a connection that pingLoop ended. Its text is
// what the client logs as the reason it lost the connection.
var errPingTimeout = fmt.Errorf("no answer to a ping within %v (pinging every %v): treating the Rex server as gone", pingTimeout, pingInterval)

// pingLoop pings the server every pingInterval until ctx ends, which
// readLoop does when the connection ends however it ends. A ping that
// misses ends the connection without a close frame, so the server keeps
// the client and Reconnect can continue it; readLoop then fails the
// pending calls and closes Events as for any loss.
//
// A ping misses when Ping fails with context.DeadlineExceeded and the
// connection hasn't ended meanwhile. That happens when no pong arrives
// within pingTimeout, and also when the ping frame can't be written
// within the library's 5-second limit on control writes (another write
// holds the connection, or the write itself is stuck against a hung
// server). In the second case, if the write itself was stuck, the
// library closes the socket itself, and Err may then be a read error
// rather than errPingTimeout, depending on which goroutine sees the end
// first. Any other Ping error means the connection is already ending.
//
// Pongs are processed only while readLoop is reading. Events is
// buffered (1024 events), so readLoop blocks only once a client that has
// stopped draining it lets it fill; from then on pongs go unread, and the
// next ping misses: the client is dropped as if the server were gone, at
// that ping plus pingTimeout, up to pingInterval + pingTimeout after
// readLoop blocked. Its pending Calls then fail only once readLoop gets
// past the blocked event, when Events drains (or the Conn is abandoned).
func (c *Conn) pingLoop(ctx context.Context) {
	interval, timeout, gone := pingInterval, pingTimeout, errPingTimeout
	if isURL(c.Addr) {
		interval, timeout, gone = urlPingInterval, urlPingTimeout, errURLPingTimeout
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-t.C:
		case <-ctx.Done():
			return
		}
		pctx, cancel := context.WithTimeout(ctx, timeout)
		err := c.ws.Ping(pctx)
		cancel()
		if ctx.Err() != nil {
			return // the connection ended meanwhile
		}
		if errors.Is(err, context.DeadlineExceeded) {
			c.setErr(gone)
			c.ws.CloseNow()
			return
		}
	}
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
		c.stopPing()
		// Release the socket. CloseNow sends nothing, so a client whose
		// connection dropped stays resumable; the library doesn't close
		// the socket by itself when a read fails.
		c.ws.CloseNow()
		c.pmu.Lock()
		c.ended = true
		var thens []func(json.RawMessage, error)
		for id, p := range c.pending {
			if p.ch != nil {
				p.ch <- result{err: ErrConnLost}
			} else {
				c.lost = append(c.lost, p.method)
				if p.then != nil {
					thens = append(thens, p.then)
				}
			}
			delete(c.pending, id)
		}
		c.pmu.Unlock()
		// Once LostCalls holds them, and before Events closes.
		for _, then := range thens {
			then(nil, ErrConnLost)
		}
		// Last, so that once Events is closed, Err is set, Reconnect
		// works, and LostCalls is complete.
		c.closeEvents()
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
			p, ok := c.pending[m.ID]
			delete(c.pending, m.ID)
			c.pmu.Unlock()
			if ok {
				if m.Error != nil {
					c.answer(p, result{err: m.Error})
				} else {
					c.answer(p, result{payload: m.Payload})
				}
			}
		case "event":
			select {
			case c.Events <- unwrapEvent(m.Seq, m.Payload):
			case <-c.abandoned:
				c.setErr(errAbandoned)
				return
			}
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

// closeEvents closes Events. eventsClosed lets a test stop there.
func (c *Conn) closeEvents() {
	close(c.Events)
	eventsClosed(c)
}

var eventsClosed = func(*Conn) {}

// LostCalls returns the method of every call made with Go that the
// connection lost: unanswered when it ended, or made after. Once Events is
// closed it holds each such call exactly once, in no particular order; a
// Go after that adds its call. The server may have run them anyway.
func (c *Conn) LostCalls() []string {
	c.pmu.Lock()
	defer c.pmu.Unlock()
	return append([]string(nil), c.lost...)
}

// answer delivers a response: to the Call waiting on it, or for a Go
// call, its failure to AsyncErrs, and then the response to a GoThen's
// then.
func (c *Conn) answer(p pendingCall, r result) {
	switch {
	case p.ch != nil:
		p.ch <- r
		return
	case r.err != nil:
		c.asyncErr(&CallError{Method: p.method, Err: r.err})
	}
	if p.then != nil {
		p.then(r.payload, r.err)
	}
}

// send writes a request. A Call passes wait, and gets the channel its
// response comes on; a GoThen passes then. A call lost here, before it
// was written, is the caller's to report to then: send returns
// ErrConnLost for it.
func (c *Conn) send(method string, payload any, wait bool, then func(json.RawMessage, error)) (chan result, error) {
	id := strconv.FormatUint(c.nextID.Add(1), 10)
	req := map[string]any{"type": "request", "id": id, "method": method}
	if payload != nil {
		req["payload"] = payload
	}
	data, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	var ch chan result
	if wait {
		ch = make(chan result, 1)
	}
	c.pmu.Lock()
	if c.ended {
		if !wait {
			c.lost = append(c.lost, method)
		}
		c.pmu.Unlock()
		return nil, ErrConnLost
	}
	c.pending[id] = pendingCall{ch: ch, method: method, then: then}
	c.pmu.Unlock()
	// Writes are serialized so ordered methods (keys, focus, layout) reach
	// the server in the order they were issued.
	c.wmu.Lock()
	err = c.ws.Write(context.Background(), websocket.MessageText, data)
	c.wmu.Unlock()
	if err != nil {
		// Unless readLoop has already taken the call as lost, it is
		// lost now: once, either way. If readLoop took it, it reported
		// it (to ch, LostCalls, and then), so this is no error here.
		c.pmu.Lock()
		_, ok := c.pending[id]
		if ok {
			delete(c.pending, id)
			if !wait {
				c.lost = append(c.lost, method)
			}
		}
		c.pmu.Unlock()
		if ok {
			return nil, fmt.Errorf("%w: %w", ErrConnLost, err)
		}
	}
	return ch, nil
}

// Call invokes a method and waits for its result. If out is non-nil the
// result is decoded into it.
func (c *Conn) Call(ctx context.Context, method string, payload, out any) error {
	ch, err := c.send(method, payload, true, nil)
	if err != nil {
		return fmt.Errorf("%s: %w", method, err)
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
// returns, so ordering relative to other calls is preserved. If the server
// refuses it, the *APIError arrives on AsyncErrs as a *CallError, unless
// AsyncErrs is full. A call the connection loses, unanswered when the
// connection ends or made after, isn't reported there: LostCalls lists it,
// exactly once, by the time Events is closed.
func (c *Conn) Go(method string, payload any) {
	c.GoThen(method, payload, nil)
}

// GoThen is Go, and also calls then exactly once with the outcome:
//
//   - with the result, or the server's *APIError (which also goes to
//     AsyncErrs, as for Go), on the read goroutine before it reads the
//     next message;
//   - with ErrConnLost, on the read goroutine, for a call still unanswered
//     when the connection ends (whether the server went away, the pinger
//     gave up on it, or Abandon or Close ended it), once LostCalls holds
//     the call and before Events is closed;
//   - with ErrConnLost, on the caller before GoThen returns, for a call
//     made after the connection ended, or whose write failed before the
//     read goroutine took it as lost; LostCalls holds it, and Events may
//     already be closed; or with the error, there too, for one that
//     couldn't be encoded (which also goes to AsyncErrs).
//
// then must not block. It may call LostCalls and Err, but nothing else on
// the Conn: it runs on the read goroutine, holding up every response and
// event behind it. A nil then makes GoThen exactly Go.
func (c *Conn) GoThen(method string, payload any, then func(result json.RawMessage, err error)) {
	_, err := c.send(method, payload, false, then)
	if err == nil {
		return
	}
	if !errors.Is(err, ErrConnLost) {
		c.asyncErr(&CallError{Method: method, Err: err})
	}
	if then != nil {
		then(nil, err)
	}
}

func (c *Conn) asyncErr(err error) {
	select {
	case c.AsyncErrs <- err:
	default:
	}
}

var errAbandoned = errors.New("connection abandoned")

func (c *Conn) isAbandoned() bool {
	if c.abandoned == nil {
		return false
	}
	select {
	case <-c.abandoned:
		return true
	default:
		return false
	}
}

// Abandon drops the connection without a close frame, so the server keeps
// the client for its grace period (60 seconds), attached and owning its
// blocks and data streams, and a Reconnect from this Conn can continue it.
// Use it to give up on a connection while keeping the client, such as one
// whose session.attach failed after a resumed Reconnect. Use Close to
// leave. It doesn't wait for the server, but if a Close is in progress it
// waits for that to finish (up to the WebSocket library's close timeout).
// It is safe more than once and after Close.
func (c *Conn) Abandon() {
	if c.abandoned == nil {
		return // not opened by Dial
	}
	c.abandonOnce.Do(func() { close(c.abandoned) })
	c.ws.CloseNow()
}

// Close closes the connection with a normal close frame, which ends the
// client on the server right away.
func (c *Conn) Close() error {
	return c.ws.Close(websocket.StatusNormalClosure, "")
}
