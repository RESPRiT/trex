package client

import (
	"context"
	"errors"
	"time"

	"github.com/RESPRiT/trex/internal/rex"
)

// caller is the part of *rex.Conn the loop uses, so tests can record and
// answer calls.
type caller interface {
	Go(method string, payload any)
	Call(ctx context.Context, method string, payload, out any) error
}

var (
	// errNoConn is what calls return while no connection is installed.
	errNoConn = errors.New("not connected to the Rex server")
	// errConnReplaced is what request's done gets when the connection was
	// replaced while the call was out.
	errConnReplaced = errors.New("connection replaced")
)

// noConn is the caller while there is no connection, so call is never nil.
type noConn struct{}

func (noConn) Go(string, any)                               {}
func (noConn) Call(context.Context, string, any, any) error { return errNoConn }

// setConn installs conn, or with nil, no connection: Go then does nothing
// and Call fails with errNoConn. run needs a real one for its event arms.
func (c *Client) setConn(conn *rex.Conn) {
	if conn == nil {
		c.setCaller(nil, nil, "")
		return
	}
	c.setCaller(conn, conn, conn.ClientID)
}

// setCaller is setConn with the caller and client ID given apart, so tests
// can install a fake. It is the only place conn, call, and clientID are
// set; a nil call means no connection.
func (c *Client) setCaller(conn *rex.Conn, call caller, clientID string) {
	if call == nil {
		call = noConn{}
	}
	c.conn, c.call, c.clientID = conn, call, clientID
}

// post runs fn on the loop. It is safe from any goroutine and never
// blocks.
func (c *Client) post(fn func()) {
	c.postMu.Lock()
	c.posted = append(c.posted, fn)
	c.postMu.Unlock()
	select {
	case c.wake <- struct{}{}:
	default: // already woken; the next drain takes fn too
	}
}

// runPosted runs the closures posted so far. Ones they post run on the
// next wake-up.
func (c *Client) runPosted() {
	c.postMu.Lock()
	fns := c.posted
	c.posted = nil
	c.postMu.Unlock()
	for _, fn := range fns {
		if c.quit != nil {
			return
		}
		fn()
	}
}

// timer is a callback scheduled on the loop with after.
type timer struct {
	t       *time.Timer
	stopped bool // loop only
}

// after runs fn on the loop after d. Loop only.
func (c *Client) after(d time.Duration, fn func()) *timer {
	t := &timer{}
	t.t = time.AfterFunc(d, func() {
		c.post(func() {
			if !t.stopped {
				t.stopped = true
				fn()
			}
		})
	})
	return t
}

// Stop cancels the timer. fn never runs after Stop, even if the timer has
// fired and its run is already posted. Loop only; a nil timer is fine.
func (t *timer) Stop() {
	if t == nil {
		return
	}
	t.stopped = true
	t.t.Stop()
}

// request calls method off the loop, with the usual 10s timeout, and runs
// done on the loop with the result. Call it on the loop. If the session
// state was replaced meanwhile, the reply belongs to another session and
// is dropped without calling done. If only the connection was replaced,
// done gets errConnReplaced, so a caller waiting on it (a suspended
// command, say) can give up. Delivering a reply redraws. done must look
// state up again by ID rather than use a *paneState or *rex.Window
// captured before the call: those may be gone.
func request[T any](c *Client, method string, payload any, done func(T, error)) {
	call, sess := c.call, c.sessionState
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out T
		err := call.Call(ctx, method, payload, &out)
		c.post(func() {
			if c.sessionState != sess {
				return
			}
			c.dirty = true // whatever done changes shows
			if c.call != call {
				var zero T
				done(zero, errConnReplaced)
				return
			}
			done(out, err)
		})
	}()
}
