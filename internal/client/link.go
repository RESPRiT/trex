package client

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/RESPRiT/trex/internal/rex"
)

// link is the client's connection to the Rex server: rexLink over a
// *rex.Conn, noLink while there is none, or a test's fake. setLink is the
// only place one is installed.
type link interface {
	// Go, GoThen, and Call are *rex.Conn's: Go sends without waiting,
	// GoThen also hears the outcome, exactly once, and Call waits.
	Go(method string, payload any)
	GoThen(method string, payload any, then func(json.RawMessage, error))
	Call(ctx context.Context, method string, payload, out any) error
	// Events and AsyncErrs are *rex.Conn's channels, nil for noLink. Events
	// is closed when the connection ends; Err then says why.
	Events() <-chan rex.Event
	AsyncErrs() <-chan error
	Err() error
	// LostCalls lists the method of every Go call the connection lost,
	// each once, complete once Events is closed (rex.Conn.LostCalls).
	LostCalls() []string
	// Resumed reports whether the connection continued the client of the
	// one it was reconnected from (rex.Conn.Resumed).
	Resumed() bool
	// MaxMessageBytes is the largest message the server sends or accepts
	// on this connection (rex.Conn.MaxMessageBytes), never below 65536.
	MaxMessageBytes() int
	// OpenTerminal opens block's terminal data stream and returns it with
	// its channel nonce.
	OpenTerminal(ctx context.Context, session, block string) (stream, uint64, error)
	// Reconnect opens a new connection after this one has ended,
	// continuing its client if the server still keeps it
	// (rex.Conn.Reconnect).
	Reconnect(ctx context.Context) (link, error)
	// Close ends the connection with a close frame, which ends the client
	// on the server at once: use it to leave. It may block for a while
	// against a wedged server.
	Close() error
	// Abandon drops the connection without a close frame, so the server
	// keeps the client for its grace period and a Reconnect from this
	// link can continue it (rex.Conn.Abandon). It never blocks.
	Abandon()
}

// stream is a block's data stream: *rex.Stream, or a test's fake. Read
// returns a *rex.RestartError when the stream starts over.
type stream interface {
	Read(ctx context.Context) ([]byte, error)
	Close() error
}

// errNoConn is what calls return while no connection is installed.
var errNoConn = errors.New("not connected to the Rex server")

// noLink is the link while there is none, so c.link is never nil: Go does
// nothing and everything else fails with errNoConn.
type noLink struct{}

func (noLink) Go(string, any) {}
func (noLink) GoThen(_ string, _ any, then func(json.RawMessage, error)) {
	then(nil, errNoConn)
}
func (noLink) Call(context.Context, string, any, any) error { return errNoConn }
func (noLink) Events() <-chan rex.Event                     { return nil }
func (noLink) AsyncErrs() <-chan error                      { return nil }
func (noLink) Err() error                                   { return errNoConn }
func (noLink) LostCalls() []string                          { return nil }
func (noLink) Resumed() bool                                { return false }
func (noLink) MaxMessageBytes() int                         { return rex.MinMessageBytes }
func (noLink) Close() error                                 { return nil }
func (noLink) Abandon()                                     {}
func (noLink) Reconnect(context.Context) (link, error)      { return nil, errNoConn }
func (noLink) OpenTerminal(context.Context, string, string) (stream, uint64, error) {
	return nil, 0, errNoConn
}

// rexLink is a link over a real control connection.
type rexLink struct{ *rex.Conn }

func (l rexLink) Events() <-chan rex.Event { return l.Conn.Events }
func (l rexLink) AsyncErrs() <-chan error  { return l.Conn.AsyncErrs }
func (l rexLink) Resumed() bool            { return l.Conn.Resumed }

func (l rexLink) OpenTerminal(ctx context.Context, session, block string) (stream, uint64, error) {
	s, err := l.Conn.OpenTerminal(ctx, session, block)
	if err != nil {
		return nil, 0, err
	}
	return s, s.Nonce, nil
}

func (l rexLink) Reconnect(ctx context.Context) (link, error) {
	n, err := l.Conn.Reconnect(ctx)
	if err != nil {
		return nil, err
	}
	return rexLink{n}, nil
}
