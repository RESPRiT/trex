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
// connection isn't needed. The others' are closed already. If ctx has a
// deadline, each attempt gets no more than its share of the time left, so
// that a slow address leaves the rest time to be tried.
func (s Server) Connect(ctx context.Context, version string, open OpenTunnel) (conn *rex.Conn, closeTunnel func(), err error) {
	left := 0
	for _, e := range s.Endpoints {
		left += e.attempts()
	}
	base := dialTimeout
	if left > 1 {
		base = probeTimeout
	}
	var errs []error
	for _, e := range s.Endpoints {
		conn, closeTunnel, err := e.connect(ctx, version, open, base, &left)
		if err == nil {
			return conn, closeTunnel, nil
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil, func() {}, ctx.Err()
		}
		errs = append(errs, err)
		if ctx.Err() != nil {
			break
		}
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

// sshWeight is how many addresses' time an ssh endpoint gets: ssh, its
// script and the forward take longer than one request.
const sshWeight = 2

// attempts is how many addresses' time connect may take.
func (e Endpoint) attempts() int {
	switch {
	case len(e.URLs) > 0:
		return len(e.URLs)
	case e.SSH != nil:
		return sshWeight
	}
	return 1
}

// share is how long the next attempt, of weight w out of left, may take:
// base (0 for no limit), but no more than its share of the time left
// before ctx's deadline. It counts the attempt off left.
func share(ctx context.Context, base time.Duration, w int, left *int) time.Duration {
	n := max(*left, w, 1)
	*left = n - w
	if d, ok := ctx.Deadline(); ok {
		if s := time.Until(d) * time.Duration(w) / time.Duration(n); base == 0 || s < base {
			return max(s, time.Millisecond)
		}
	}
	return base
}

func (e Endpoint) connect(ctx context.Context, version string, open OpenTunnel, base time.Duration, left *int) (*rex.Conn, func(), error) {
	if e.SSH != nil {
		openCtx, cancel := ctx, context.CancelFunc(func() {})
		if d := share(ctx, 0, sshWeight, left); d > 0 {
			openCtx, cancel = context.WithTimeout(ctx, d)
		}
		socket, closeTunnel, err := open(openCtx, *e.SSH)
		cancel()
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, nil, fmt.Errorf("%s: %w", e.Text, errNoAnswer)
		}
		if err != nil {
			return nil, nil, err
		}
		conn, err := dial(ctx, socket, version, dialTimeout)
		if err != nil {
			closeTunnel()
			// The tunnel's socket says nothing to the user.
			if errors.Is(err, errNoAnswer) {
				err = errNoAnswer
			}
			return nil, nil, fmt.Errorf("the Rex server at %s: %w", e.Text, err)
		}
		return conn, closeTunnel, nil
	}
	addrs := e.URLs
	if e.Socket != "" {
		addrs = []string{e.Socket}
	}
	var errs []error
	for _, addr := range addrs {
		conn, err := dial(ctx, addr, version, share(ctx, base, 1, left))
		if err == nil {
			return conn, func() {}, nil
		}
		errs = append(errs, err)
		if ctx.Err() != nil {
			break
		}
	}
	return nil, nil, join(errs)
}

// errNoAnswer is an attempt that ran out of time.
var errNoAnswer = errors.New("no answer")

func dial(ctx context.Context, addr, version string, timeout time.Duration) (*rex.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, err := rex.Dial(ctx, addr, version)
	switch ue := (*url.Error)(nil); {
	case errors.Is(err, context.DeadlineExceeded):
		err = fmt.Errorf("%s: %w", addr, errNoAnswer)
	case errors.As(err, &ue):
		// The URL's request and the steps to it say nothing more to the user.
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
