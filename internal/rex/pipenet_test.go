package rex

import (
	"context"
	"net"
	"sync"
	"syscall"
)

// pipeListener is an in-memory listener whose connections are net.Pipes. A
// fake server on one can run inside a testing/synctest bubble: a goroutine
// blocked on a real socket isn't durably blocked, so the bubble's fake clock
// would never move, but one blocked on a net.Pipe is.
type pipeListener struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once

	mu   sync.Mutex
	open []net.Conn // both ends of every connection, closed by Close
}

func newPipeListener() *pipeListener {
	return &pipeListener{conns: make(chan net.Conn), done: make(chan struct{})}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

// stop stops accepting connections, leaving open ones be.
func (l *pipeListener) stop() { l.once.Do(func() { close(l.done) }) }

// Close stops accepting and closes every connection, so that no goroutine
// is left blocked on one when the bubble ends.
func (l *pipeListener) Close() error {
	l.stop()
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, c := range l.open {
		c.Close()
	}
	return nil
}

func (l *pipeListener) Addr() net.Addr { return pipeAddr{} }

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "pipe" }

// dial connects to the listener, refusing like a unix socket once it is
// closed.
func (l *pipeListener) dial(ctx context.Context) (net.Conn, error) {
	select {
	case <-l.done:
		return nil, &net.OpError{Op: "dial", Net: "pipe", Err: syscall.ECONNREFUSED}
	default:
	}
	client, server := net.Pipe()
	l.mu.Lock()
	l.open = append(l.open, client, server)
	l.mu.Unlock()
	select {
	case l.conns <- server:
		return client, nil
	case <-l.done:
	case <-ctx.Done():
	}
	client.Close()
	server.Close()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return nil, &net.OpError{Op: "dial", Net: "pipe", Err: syscall.ECONNREFUSED}
}
