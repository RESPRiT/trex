package hosts

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/RESPRiT/trex/internal/rex"
	"github.com/RESPRiT/trex/internal/tunnel"
)

// dialTimeout bounds a connection attempt, probeTimeout one where there
// are others to try. Variables so tests can shorten them.
var (
	dialTimeout  = 10 * time.Second
	probeTimeout = 5 * time.Second
)

// OpenTunnel forwards an ssh target's server, and returns the socket here
// and what closes it. It isn't held to dialTimeout: ssh has timeouts of
// its own, and may be waiting for the user.
type OpenTunnel func(ctx context.Context, target tunnel.Target) (socket string, close func(), err error)

// Connect connects to the first of the server's endpoints that answers.
// It closes the tunnel of one that doesn't; the tunnel of the one that
// does stays open, for the caller to close.
func (s Server) Connect(ctx context.Context, version string, open OpenTunnel) (*rex.Conn, error) {
	var errs []error
	for _, e := range s.Endpoints {
		conn, err := e.connect(ctx, version, open, len(s.Endpoints) > 1)
		if err == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		errs = append(errs, err)
	}
	err := errors.Join(errs...)
	if s.listErr != nil {
		err = fmt.Errorf("%w (and the host list can't be read: %v)", err, s.listErr)
	}
	return nil, err
}

func (e Endpoint) connect(ctx context.Context, version string, open OpenTunnel, others bool) (*rex.Conn, error) {
	if e.SSH != nil {
		socket, closeTunnel, err := open(ctx, *e.SSH)
		if err != nil {
			return nil, err
		}
		conn, err := dial(ctx, socket, version, dialTimeout)
		if err != nil {
			closeTunnel()
			// The tunnel's socket says nothing to the user.
			return nil, fmt.Errorf("the Rex server at %s: %w", e.Text, err)
		}
		return conn, nil
	}
	addrs := e.URLs
	if e.Socket != "" {
		addrs = []string{e.Socket}
	}
	timeout := dialTimeout
	if others || len(addrs) > 1 {
		timeout = probeTimeout
	}
	var errs []error
	for _, addr := range addrs {
		conn, err := dial(ctx, addr, version, timeout)
		if err == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		errs = append(errs, err)
	}
	return nil, errors.Join(errs...)
}

func dial(ctx context.Context, addr, version string, timeout time.Duration) (*rex.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return rex.Dial(ctx, addr, version)
}
