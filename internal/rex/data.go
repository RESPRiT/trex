package rex

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// TerminalSubprotocol is the data subprotocol for terminal blocks.
const TerminalSubprotocol = "rex.data.terminal.v1"

// Handshake message types (llms.txt, "Handshake Messages").
const (
	msgHello   = 0x01
	msgResume  = 0x02
	msgWelcome = 0x81
	msgReject  = 0x82
)

// Reconnect tuning. Variables so tests can shorten them.
var (
	// handshakeTimeout bounds one dial plus handshake. The server drops a
	// connection whose handshake hasn't arrived within 5 seconds.
	handshakeTimeout = 5 * time.Second
	// backoffMin and backoffMax bound the wait before a data dial, once
	// recovering has started to fail (see Stream.strike).
	backoffMin = 50 * time.Millisecond
	backoffMax = 2 * time.Second
	// freshTimeout is how long one Read keeps trying to start over with a
	// new ticket before it gives up.
	freshTimeout = 30 * time.Second
	// stableAfter is how long a data connection must stay up for its end
	// to clear the strikes, so that reconnecting goes ahead without a
	// wait. A connection that ends sooner is a strike, so a server that
	// ends every connection at once doesn't make the client loop.
	stableAfter = 10 * time.Second
)

// RejectError is a REJECT from the data handshake.
type RejectError struct{ Reason byte }

func (e *RejectError) Error() string {
	reasons := map[byte]string{
		0x01: "unknown, expired, or used ticket",
		0x02: "already connected to this data source",
		0x03: "stream unavailable",
		0x04: "limit reached",
		0x05: "malformed handshake",
		0x06: "server failure",
		0x07: "subprotocol mismatch",
	}
	if s, ok := reasons[e.Reason]; ok {
		return "data handshake rejected: " + s
	}
	return fmt.Sprintf("data handshake rejected: reason 0x%02x", e.Reason)
}

// RestartError is returned by Stream.Read when the stream could not be
// resumed and was started over with a new ticket. It is not fatal: the next
// Read returns the first bytes of the new stream, which begins with a fresh
// snapshot and marks its Rex messages with Nonce. Discard everything decoded
// from the old stream and rebuild from the new one.
//
// Read returns exactly one RestartError per restart, after the last byte of
// the old stream and before the first byte of the new one.
type RestartError struct {
	Nonce uint64 // the new stream's channel nonce
	Cause error  // why resuming wasn't possible
}

func (e *RestartError) Error() string {
	return fmt.Sprintf("data stream restarted: %v", e.Cause)
}

// ErrStreamClosed is returned by Read after Close.
var ErrStreamClosed = fmt.Errorf("data stream closed: %w", net.ErrClosed)

// Stream is one block's byte stream. It survives dropped data connections:
// Read resumes the stream on a new connection within the server's grace
// period, without losing or repeating bytes, and otherwise starts it over
// with a new ticket (see RestartError).
//
// Read must be called from one goroutine at a time. Close may be called from
// any goroutine, including while Read is reconnecting.
type Stream struct {
	// Nonce marks Rex's own in-band messages in a terminal stream. It
	// changes when Read returns a RestartError; only the goroutine calling
	// Read may read it after Read has started.
	Nonce uint64
	// GraceMs is how long the server keeps the stream for a resume, from the
	// latest WELCOME. Like Nonce, Read updates it.
	GraceMs uint32

	conn           *Conn
	session, block string

	// Owned by the Read goroutine.
	token    [16]byte
	received uint64 // stream bytes Read has returned, across connections
	fatal    error  // set once the stream can't continue

	// What recovering from the last lost connection needs. Meaningful
	// while ws is nil, and kept when the caller's ctx cancels a Read, so
	// that the next Read carries on where it stopped.
	pending  recovery  // the next dial is a RESUME or a HELLO
	cause    error     // why the stream can't be resumed (RestartError.Cause)
	graceEnd time.Time // when the server stops keeping the stream for a resume

	// Pacing. Every data dial waits until notBefore. A strike, which is a
	// failed dial or a connection that ended within stableAfter, pushes
	// notBefore out by a wait that doubles with each strike; a connection
	// that lasted stableAfter clears them. So a first drop after a healthy
	// connection reconnects at once, and nothing can make the client dial
	// in a loop.
	upSince   time.Time // when the current connection was installed
	strikes   int
	notBefore time.Time

	ctx    context.Context // canceled by Close
	cancel context.CancelFunc

	mu     sync.Mutex
	ws     *websocket.Conn // nil while reconnecting
	closed bool
}

// streamSet is a set of streams.
type streamSet struct {
	mu sync.Mutex
	m  map[*Stream]struct{}
}

func (ss *streamSet) add(s *Stream) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.m == nil {
		ss.m = map[*Stream]struct{}{}
	}
	ss.m[s] = struct{}{}
}

func (ss *streamSet) remove(s *Stream) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	delete(ss.m, s)
}

// drop drops every stream's connection, so that its Read resumes it on a
// new one. Data connections aren't pinged: when the network loses the
// control connection, it has likely lost them too, and a Read would wait
// on a dead one for as long as TCP does.
func (ss *streamSet) drop() {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	for s := range ss.m {
		s.mu.Lock()
		ws := s.ws
		s.mu.Unlock()
		if ws != nil {
			go ws.CloseNow()
		}
	}
}

type welcome struct {
	token   [16]byte
	graceMs uint32
	nonce   uint64
}

// OpenTerminal asks for a ticket on the control connection and opens a
// terminal data stream for block. The control connection must be attached to
// session, and stays in use: the stream asks it for a new ticket if it has
// to start over.
func (c *Conn) OpenTerminal(ctx context.Context, session, block string) (*Stream, error) {
	s := &Stream{conn: c, session: session, block: block}
	ws, w, err := s.hello(ctx)
	if err != nil {
		return nil, err
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	s.ws = ws
	s.adopt(w)
	s.upSince = time.Now()
	c.streams.add(s)
	return s, nil
}

// adopt starts using the stream that a HELLO's WELCOME opened.
func (s *Stream) adopt(w welcome) {
	s.token, s.GraceMs, s.Nonce = w.token, w.graceMs, w.nonce
	s.received = 0
}

// hello gets a ticket and opens a new stream with a HELLO.
func (s *Stream) hello(ctx context.Context) (*websocket.Conn, welcome, error) {
	var tk struct {
		Ticket string `json:"ticket"`
	}
	err := s.conn.Call(ctx, "data.connect", map[string]any{
		"session_id":  s.session,
		"block_id":    s.block,
		"data_ref_id": "terminal",
		"subprotocol": TerminalSubprotocol,
	}, &tk)
	if err != nil {
		return nil, welcome{}, err
	}
	ticket, err := base64.RawURLEncoding.DecodeString(tk.Ticket)
	if err != nil || len(ticket) != 16 {
		return nil, welcome{}, fmt.Errorf("bad ticket %q", tk.Ticket)
	}
	return s.handshake(ctx, append([]byte{msgHello}, ticket...))
}

// resume continues the stream on a new connection with a RESUME.
func (s *Stream) resume(ctx context.Context) (*websocket.Conn, welcome, error) {
	msg := make([]byte, 25)
	msg[0] = msgResume
	copy(msg[1:17], s.token[:])
	binary.LittleEndian.PutUint64(msg[17:25], s.received)
	return s.handshake(ctx, msg)
}

// handshake opens a data connection, sends msg, and reads the WELCOME.
func (s *Stream) handshake(ctx context.Context, msg []byte) (*websocket.Conn, welcome, error) {
	ctx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, apiURL(s.conn.Addr, "/api/data"), &websocket.DialOptions{
		HTTPClient:      httpClient(s.conn.dial),
		Subprotocols:    []string{TerminalSubprotocol},
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		return nil, welcome{}, fmt.Errorf("opening data connection: %w", err)
	}
	ws.SetReadLimit(1 << 20)
	if err := ws.Write(ctx, websocket.MessageBinary, msg); err != nil {
		ws.CloseNow()
		return nil, welcome{}, fmt.Errorf("data handshake: %w", err)
	}
	_, reply, err := ws.Read(ctx)
	if err != nil {
		ws.CloseNow()
		return nil, welcome{}, fmt.Errorf("data handshake: %w", err)
	}
	switch {
	case len(reply) == 2 && reply[0] == msgReject:
		ws.CloseNow()
		return nil, welcome{}, &RejectError{Reason: reply[1]}
	case len(reply) != 32 || reply[0] != msgWelcome:
		ws.CloseNow()
		return nil, welcome{}, fmt.Errorf("data handshake: unexpected %d-byte reply", len(reply))
	}
	var w welcome
	copy(w.token[:], reply[1:17])
	w.graceMs = binary.LittleEndian.Uint32(reply[20:24])
	w.nonce = binary.LittleEndian.Uint64(reply[24:32])
	return ws, w, nil
}

// Read returns the next chunk of the stream. Chunk boundaries carry no
// meaning.
//
// If the data connection drops, Read reconnects before returning: it
// resumes the stream if it can, and otherwise starts it over and returns a
// *RestartError. Any other error is final, and later calls return it again.
// After Close, Read returns ErrStreamClosed.
//
// Canceling ctx while Read waits for data drops the connection (the
// WebSocket library closes it), and the next Read resumes the stream on a
// new one. So don't poll with short contexts: each one costs a reconnect.
func (s *Stream) Read(ctx context.Context) ([]byte, error) {
	for {
		s.mu.Lock()
		ws, closed := s.ws, s.closed
		s.mu.Unlock()
		if closed {
			return nil, ErrStreamClosed
		}
		if s.fatal != nil {
			return nil, s.fatal
		}
		if ws == nil {
			if err := s.recover(ctx); err != nil {
				return nil, err
			}
			continue
		}
		typ, msg, err := ws.Read(ctx)
		if err == nil {
			if typ != websocket.MessageBinary {
				continue // not part of the stream
			}
			// Count exactly the bytes handed to the caller: the resume
			// count must equal what our code has used.
			s.received += uint64(len(msg))
			return msg, nil
		}
		if s.isClosed() {
			return nil, ErrStreamClosed
		}
		s.lost(ws, err)
		if s.pending == recoverNone {
			return nil, s.fail(err) // even if ctx ended too: the close came first
		}
		if ctx.Err() != nil {
			// The library dropped the connection without a close frame, so
			// the next Read resumes it.
			return nil, ctx.Err()
		}
	}
}

func (s *Stream) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

type recovery int

const (
	recoverResume recovery = iota
	recoverFresh
	recoverNone
)

// classify decides how to recover from the error that ended a data
// connection (llms.txt, "When a Data Connection Closes").
func classify(err error) recovery {
	var ce websocket.CloseError
	if !errors.As(err, &ce) {
		return recoverResume // dropped without a close frame
	}
	switch ce.Code {
	case websocket.StatusNormalClosure, // the stream ended
		4000,                            // block closed: don't reconnect
		websocket.StatusPolicyViolation, // 1008 data provider unavailable
		websocket.StatusInternalError:   // 1011 data provider failed
		return recoverNone
	case websocket.StatusTryAgainLater: // 1013 data reconnect required
		return recoverFresh
	case websocket.StatusGoingAway:
		if ce.Reason == "data provider canceled" {
			return recoverFresh // the server ended the stream
		}
		return recoverResume // keepalive timeout
	}
	// "Any other close, or a connection that drops, leaves the stream
	// waiting for a resume."
	return recoverResume
}

// lost records that the connection ws ended with err: whether that is a
// strike, and how to recover.
//
// A connection that a canceled Read ended counts like any other: the caller
// ended it, but it didn't last, and counting it keeps one rule for every
// connection. A dial that the caller's ctx cuts short is a strike too (see
// recover), so Reads with short contexts can't make the client dial in a
// loop. The wait is until an instant, so a canceled wait isn't lost: the
// next Read waits only for the rest. But a caller whose ctx is shorter than
// a handshake never gets reconnected.
func (s *Stream) lost(ws *websocket.Conn, err error) {
	// Stop using it, without a close frame: a normal close would end the
	// stream on the server.
	ws.CloseNow()
	s.mu.Lock()
	if s.ws == ws {
		s.ws = nil
	}
	s.mu.Unlock()
	now := time.Now()
	if now.Sub(s.upSince) >= stableAfter {
		s.strikes, s.notBefore = 0, time.Time{}
	} else {
		s.strike(now)
	}
	s.pending, s.cause = classify(err), err
	// The server keeps the stream for GraceMs after it notices the drop,
	// which is no earlier than the drop itself.
	s.graceEnd = now.Add(time.Duration(s.GraceMs) * time.Millisecond)
}

// strike pushes the next dial out by backoffMin, doubled for each strike
// since the last stable connection, up to backoffMax.
func (s *Stream) strike(now time.Time) {
	s.strikes++
	d := backoffMin
	for i := 1; i < s.strikes && d < backoffMax; i++ {
		d *= 2
	}
	s.notBefore = now.Add(min(d, backoffMax))
}

// recover connects again as s.pending says: a RESUME within the grace
// period, else a HELLO with a new ticket. Every dial waits for the pacing
// first. It returns nil after a resume and a *RestartError after starting
// over. If Close or the caller's ctx cancels it, it returns ErrStreamClosed
// or the ctx's error and leaves the recovery state for the next Read. Any
// other error is final, and recorded in s.fatal.
func (s *Stream) recover(ctx context.Context) error {
	// Close cancels s.ctx; the caller's ctx can cancel too.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(s.ctx, cancel)()

	var freshEnd time.Time // when this Read stops trying HELLOs
	var freshErr error     // why the last HELLO failed
	for {
		if s.pending == recoverNone {
			return s.fail(s.cause) // Read records a final close itself; never dial for one
		}
		wait := max(time.Until(s.notBefore), 0)
		if s.pending == recoverResume && !time.Now().Add(wait).Before(s.graceEnd) {
			s.pending = recoverFresh // the grace period ends before the next dial
		}
		if s.pending == recoverFresh {
			if freshEnd.IsZero() {
				freshEnd = time.Now().Add(freshTimeout)
			} else if !time.Now().Add(wait).Before(freshEnd) {
				return s.fail(fmt.Errorf("restarting data stream: %w", freshErr))
			}
		}
		if !sleep(ctx, wait) || ctx.Err() != nil {
			return s.canceled(ctx) // no dial, so no strike
		}

		var ws *websocket.Conn
		var w welcome
		var err error
		if s.pending == recoverResume {
			dctx, dcancel := context.WithDeadline(ctx, s.graceEnd)
			ws, w, err = s.resume(dctx)
			dcancel()
		} else {
			// Starting over also ends the old stream on the server if it
			// is still waiting for a resume.
			fctx, fcancel := context.WithDeadline(ctx, freshEnd)
			ws, w, err = s.hello(fctx)
			fcancel()
		}
		if err != nil && ctx.Err() != nil {
			if !s.isClosed() {
				// The caller's ctx cut the dial short. It counts, or a
				// caller with short contexts could make the client dial
				// in a loop.
				s.strike(time.Now())
			}
			return s.canceled(ctx)
		}

		// A dial that will be tried again the same way is a strike. Going
		// from a RESUME to a HELLO isn't: it happens at most once per
		// connection lost, and a connection that didn't last is a strike.
		var rej *RejectError
		switch {
		case err == nil && s.pending == recoverResume && w.nonce != s.Nonce:
			// A resumed stream keeps its nonce; anything else can't be
			// continued safely.
			ws.CloseNow()
			s.pending, s.cause = recoverFresh, errors.New("resume changed the channel nonce")
		case err == nil:
			restarted := s.pending == recoverFresh
			if restarted {
				s.adopt(w)
			} else {
				s.token, s.GraceMs = w.token, w.graceMs
			}
			if err := s.install(ws); err != nil {
				return err
			}
			if restarted {
				return &RestartError{Nonce: w.nonce, Cause: s.cause}
			}
			return nil
		case s.pending == recoverResume && errors.As(err, &rej):
			s.pending, s.cause = recoverFresh, err // refused: start over now
		case s.pending == recoverResume:
			s.cause = err
			s.strike(time.Now())
		case !retryFresh(s.conn, err):
			return s.fail(fmt.Errorf("restarting data stream: %w", err))
		default:
			freshErr = err
			s.strike(time.Now())
		}
	}
}

// retryFresh reports whether a failed HELLO is worth retrying.
func retryFresh(c *Conn, err error) bool {
	if c.Err() != nil {
		return false // the control connection is gone
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		// data.connect refused. "conflict": "The request can succeed once
		// the state changes", such as a limit that was reached. Anything
		// else, such as not_found for a closed block, won't change.
		return apiErr.Code == "conflict"
	}
	var rej *RejectError
	if errors.As(err, &rej) {
		// "Treat a reason you don't know as a failure."
		switch rej.Reason {
		case 0x01, 0x02, 0x04, 0x06: // ticket, already connected, limit, server failure
			return true
		}
		return false
	}
	return true // the connection or handshake failed
}

// install makes ws the stream's connection, unless Close got there first.
func (s *Stream) install(ws *websocket.Conn) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		ws.Close(websocket.StatusNormalClosure, "")
		return ErrStreamClosed
	}
	s.ws = ws
	s.mu.Unlock()
	s.upSince = time.Now()
	return nil
}

func (s *Stream) canceled(ctx context.Context) error {
	if s.isClosed() {
		return ErrStreamClosed
	}
	// The caller canceled. There is no connection now; the next Read
	// tries again.
	return ctx.Err()
}

func (s *Stream) fail(err error) error {
	s.fatal = err
	return err
}

// sleep waits for d, or returns false if ctx ends first.
func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// Close ends the stream. A normal close tells the server the stream is done.
// It is safe to call while Read is reconnecting, and more than once.
func (s *Stream) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	ws := s.ws
	s.ws = nil
	s.mu.Unlock()
	s.conn.streams.remove(s) // not under s.mu, which drop takes under its own
	s.cancel()
	if ws == nil {
		return nil
	}
	return ws.Close(websocket.StatusNormalClosure, "")
}
