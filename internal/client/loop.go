package client

import (
	"context"
	"errors"
	"time"
)

// errConnReplaced is what request's done gets when the connection was
// replaced while the call was out.
var errConnReplaced = errors.New("connection replaced")

// setLink installs l with the client ID the server gave it, or with nil,
// no connection (noLink). It is the only place link, clientID, gen, and
// the event channels run selects on are set. Every call bumps gen, so
// anything started on the old connection can tell it is stale.
func (c *Client) setLink(l link, clientID string) {
	if l == nil {
		l, clientID = noLink{}, ""
	} else if _, traced := l.(traceLink); c.tr != nil && !traced {
		l = traceLink{l, c.tr}
	}
	c.link, c.clientID = l, clientID
	c.gen++
	c.motionChanged()
	c.events, c.asyncErrs = l.Events(), l.AsyncErrs()
	c.luaPromptConnChanged() // the server took trex out of a prompt on the old one
}

// online reports whether a connection is installed.
func (c *Client) online() bool {
	_, none := c.link.(noLink)
	return !none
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
		c.traceCause("posted")
		fn()
	}
	c.resumeSizes() // an answer may end what held them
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
				c.traceCause("timer")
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
	call, gen, sess := c.link, c.gen, c.sessionState
	go func() {
		// The call ends with the loop: c.ctx is canceled when the loop
		// returns, before leave closes the connection, so a call still
		// out (or not yet made) then fails with the context's error.
		ctx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
		defer cancel()
		var out T
		err := call.Call(ctx, method, payload, &out)
		c.post(func() {
			if c.sessionState != sess {
				return
			}
			c.traceCause("reply")
			c.dirty = true // whatever done changes shows
			if c.gen != gen {
				var zero T
				done(zero, errConnReplaced)
				return
			}
			done(out, err)
		})
	}()
}
