package hosts

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/RESPRiT/trex/internal/rex"
	"github.com/RESPRiT/trex/internal/tunnel"
)

// dialTimeout bounds a connection attempt, probeTimeout one where there
// are others to try.
const (
	dialTimeout  = 10 * time.Second
	probeTimeout = 5 * time.Second
)

// OpenTunnel forwards an ssh target's server, and returns the socket here
// and what closes it. It isn't held to dialTimeout: ssh has timeouts of
// its own, and may be waiting for the user.
type OpenTunnel func(ctx context.Context, target tunnel.Target) (socket string, close func(), err error)

// Connect connects to the first of the server's endpoints that answers.
// closeTunnel, never nil, closes its tunnel, if it has one, once the
// connection isn't needed. The others' are closed already.
func (s Server) Connect(ctx context.Context, version string, open OpenTunnel) (conn *rex.Conn, closeTunnel func(), err error) {
	var errs []error
	for _, e := range s.Endpoints {
		conn, closeTunnel, err := e.connect(ctx, version, open, len(s.Endpoints) > 1)
		if err == nil {
			return conn, closeTunnel, nil
		}
		if ctx.Err() != nil {
			return nil, func() {}, ctx.Err()
		}
		errs = append(errs, err)
	}
	err = join(errs)
	switch {
	case s.listErr != nil:
		err = fmt.Errorf("can't read the host list (%v), and no server answers: %w", s.listErr, err)
	case s.unlisted:
		err = fmt.Errorf("no host is called %q, and no server answers: %w", s.Name, err)
	}
	return nil, func() {}, err
}

func (e Endpoint) connect(ctx context.Context, version string, open OpenTunnel, others bool) (*rex.Conn, func(), error) {
	if e.SSH != nil {
		socket, closeTunnel, err := open(ctx, *e.SSH)
		if err != nil {
			return nil, nil, err
		}
		conn, err := dial(ctx, socket, version, dialTimeout)
		if err != nil {
			closeTunnel()
			// The tunnel's socket says nothing to the user.
			return nil, nil, fmt.Errorf("the Rex server at %s: %w", e.Text, err)
		}
		return conn, closeTunnel, nil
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
			return conn, func() {}, nil
		}
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		errs = append(errs, err)
	}
	return nil, nil, join(errs)
}

func dial(ctx context.Context, addr, version string, timeout time.Duration) (*rex.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, err := rex.Dial(ctx, addr, version)
	// The URL's request and the steps to it say nothing more to the user.
	if ue := (*url.Error)(nil); errors.As(err, &ue) {
		err = fmt.Errorf("%s: %w", addr, ue.Err)
	}
	return conn, err
}

// join is errs as one error, on one line.
func join(errs []error) error {
	if len(errs) == 1 {
		return errs[0]
	}
	var texts []string
	for _, err := range errs {
		texts = append(texts, err.Error())
	}
	return errors.New(strings.Join(texts, "; "))
}
