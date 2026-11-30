package client

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/RESPRiT/trex/internal/rex"
)

// Reconnect tuning. Variables so tests can name them.
var (
	// redialMin and redialMax bound the wait before a reconnect attempt,
	// once attempts have started to fail (see strike). redialMax keeps
	// several attempts inside the 60 seconds the server keeps a client
	// whose connection dropped.
	redialMin = 250 * time.Millisecond
	redialMax = 5 * time.Second
	// redialStable is how long a connection must stay up for its loss to
	// clear the strikes, so that the first attempt goes ahead at once. A
	// connection that ends sooner is a strike, so a server that ends every
	// connection at once can't make the client dial in a loop.
	redialStable = 10 * time.Second
	// attemptTimeout bounds one attempt: dial, hello, and session.attach.
	attemptTimeout = 10 * time.Second
	// leaveTimeout bounds how long leaving waits for the server to answer
	// the close frame, so that a wedged server can't hold up exit.
	leaveTimeout = time.Second
	// streamGrace is how long leave waits for the streams to close before
	// it closes the connection anyway.
	streamGrace = leaveTimeout / 2
)

// reconnState is the client's reconnection state. Loop only.
//
// While down, the client has no connection (noLink): trex's own key
// tables, modes, and overlays keep working, keys that would go to Rex are
// dropped, and calls fail with errNoConn. One attempt at a time reconnects
// and attaches again, paced by notBefore; nothing else dials.
type reconnState struct {
	down       bool   // the connection was lost and isn't back yet
	attempting bool   // an attempt goroutine is out
	retry      *timer // the next attempt, waiting for notBefore

	// last is the newest connection that got a welcome, so the one whose
	// reconnect token is current: each attempt reconnects from it.
	last link

	// Pacing, as in rex.Stream. Every attempt waits until notBefore. A
	// strike, which is a failed attempt or a connection that ended within
	// redialStable, pushes notBefore out by a wait that doubles with each
	// strike; losing a connection that lasted redialStable clears them.
	upSince   time.Time
	strikes   int
	notBefore time.Time

	// attemptDone is closed when the attempt goroutine has finished,
	// including closing its connection if the loop had stopped.
	attemptDone chan struct{}

	// lost counts user commands whose replies were lost with the
	// connection; reattach tells the user once. lostResize is set if a
	// resize was lost: a resumed client then sends its sizes again.
	lost       int
	lostResize bool
}

// attempt is the outcome of one reconnect attempt.
type attempt struct {
	link     link // the new connection, if it got a welcome
	clientID string
	view     rex.View
	err      error
	gone     bool // the server is back but the session isn't
	final    bool // the server won't take this client: don't try again
}

// connLost handles the end of the installed connection: it goes down and
// schedules the first attempt.
func (c *Client) connLost(err error) {
	log.Printf("lost connection to the Rex server: %v", err)
	// Take what the connection reported before it ended, before its
	// channels go: the server's errors, and the user commands it lost.
	for drained := false; !drained; {
		select {
		case err := <-c.asyncErrs:
			c.handleAsyncErr(err)
		default:
			drained = true
		}
	}
	for _, m := range c.link.LostCalls() {
		if !quietMethods[m] {
			c.rc.lost++
		}
		if m == "com.superlogical.terminal.resize" {
			c.rc.lostResize = true
		}
	}
	c.forgetClipboardReads("the connection was lost")
	c.mouse.clear() // nothing of a gesture is owed across a drop
	c.mouse.hover = hoverOut{}
	c.dropLists("")  // nothing waiting runs on another connection (waitView)
	c.sw.queue = nil // switches waiting behind one in flight (switch.go)
	c.setLink(nil, "")
	c.rc.down = true
	c.dirty = true
	if now := time.Now(); now.Sub(c.rc.upSince) >= redialStable {
		c.rc.strikes, c.rc.notBefore = 0, time.Time{}
	} else {
		c.strike(now)
	}
	c.redial()
}

// strike pushes the next attempt out by redialMin, doubled for each
// strike since the last stable connection, up to redialMax.
func (c *Client) strike(now time.Time) {
	c.rc.strikes++
	d := redialMin
	for i := 1; i < c.rc.strikes && d < redialMax; i++ {
		d *= 2
	}
	c.rc.notBefore = now.Add(min(d, redialMax))
}

// redial schedules the next attempt for notBefore. It is the only thing
// that starts one, and does nothing while one is out or scheduled, or
// while the client is connected.
func (c *Client) redial() {
	if !c.rc.down || c.rc.attempting || c.rc.retry != nil {
		return
	}
	c.rc.retry = c.after(max(time.Until(c.rc.notBefore), 0), func() {
		c.rc.retry = nil
		c.rc.attempting = true
		c.rc.attemptDone = make(chan struct{})
		// Everything the goroutine needs, read on the loop.
		ctx, last, session, ch, done := c.ctx, c.rc.last, c.session, c.attemptCh, c.rc.attemptDone
		go func() {
			defer close(done)
			a := tryReconnect(ctx, last, session)
			select {
			case ch <- a:
			case <-ctx.Done():
				// The loop has stopped (detach or quit): leave, since
				// nobody else will close it.
				if a.link != nil {
					a.link.Close()
				}
			}
		}()
	})
}

// tryReconnect reconnects from last and attaches to session again. Off the
// loop.
func tryReconnect(ctx context.Context, last link, session string) attempt {
	ctx, cancel := context.WithTimeout(ctx, attemptTimeout)
	defer cancel()
	l, err := last.Reconnect(ctx)
	if err != nil {
		return attempt{err: err, final: permanent(err)}
	}
	// Logged so that a live test can tell whether a restarted server
	// answers session_not_found for a session it hasn't restored yet.
	var st struct {
		InstanceID string `json:"instance_id"`
	}
	if err := l.Call(ctx, "server.status", nil, &st); err != nil {
		st.InstanceID = "unknown (" + err.Error() + ")"
	}
	log.Printf("reconnected: resumed %v, server instance %s", l.Resumed(), st.InstanceID)
	var att struct {
		ClientID string   `json:"client_id"`
		View     rex.View `json:"view"`
	}
	if err := l.Call(ctx, "session.attach", map[string]any{"session_id": session}, &att); err != nil {
		var apiErr *rex.APIError
		gone := errors.As(err, &apiErr) && apiErr.Code == "session_not_found"
		return attempt{link: l, err: err, gone: gone}
	}
	return attempt{link: l, clientID: att.ClientID, view: att.View}
}

// permanent reports whether a failed reconnect means the server won't ever
// take this client: it closed the handshake because the two share no API
// revision, or because trex broke the protocol (llms.txt, "When the Server
// Closes the Connection"). Anything else is worth trying again.
func permanent(err error) bool {
	var ce websocket.CloseError
	if !errors.As(err, &ce) {
		return false
	}
	switch ce.Code {
	case websocket.StatusProtocolError, websocket.StatusUnsupportedData, websocket.StatusInvalidFramePayloadData:
		return true
	case websocket.StatusPolicyViolation:
		return strings.HasPrefix(ce.Reason, "no common API revision")
	}
	return false
}

// handleAttempt takes an attempt's outcome on the loop.
func (c *Client) handleAttempt(a attempt) {
	c.traceCause("reconnect")
	c.rc.attempting = false
	if a.link != nil {
		// Its welcome retired the token the attempt sent: reconnect from
		// it next time, even if it is dropped below.
		c.rc.last = a.link
	}
	switch {
	case a.err == nil:
		c.reattach(a)
	case a.gone:
		// Installed only so that leave closes it, with a close frame:
		// there is nothing to come back to.
		c.setLink(a.link, "")
		c.sessionGone()
	case a.final:
		c.quit = fmt.Errorf("lost connection to the Rex server: %v", a.err)
	default:
		log.Printf("reconnecting: %v", a.err)
		if a.link != nil {
			// Without a close frame: a close frame would end the client
			// this attempt may just have continued, and the next attempt
			// reconnects from this link's token.
			a.link.Abandon()
		}
		c.strike(time.Now())
		c.redial()
	}
}

// reattach installs a reconnected, attached connection and brings the view
// back. Takes and goView calls pending on the old connection are
// forgotten: their answers went with it.
//
// A resumed client keeps its streams, which the server kept for it, and
// its sizes, which the server kept as its own, unless a resize was lost:
// then it forgets them all, so each is sent again when next due. The
// server has given back its blocks, unless another client took one
// meanwhile. It is the same client, still attached, so it claims only
// for use (see claim): if a command's view-changing call was unanswered
// or its claim still owed, it claims once now, at the attach view, which
// shows what the call did.
//
// A new client starts as a fresh attach does, except that it wasn't the
// user's doing: its streams belong to the old client, which the server
// ends, so they are closed and reopened, the server has none of its
// sizes, and it requests the visible blocks nobody owns
// (claimReconnect), taking none from another client.
//
// Either way pane modes and the overlay stay, and closeGoneModes, from
// the fresh view, decides which modes go.
func (c *Client) reattach(a attempt) {
	c.setLink(a.link, a.clientID)
	c.pd.Invalidate() // when unsure, read the panes again: a reconnect is rare
	c.rc.down = false
	c.rc.upSince = time.Now()
	v := a.view
	c.installView(&v)
	clear(c.pending)
	clear(c.held)
	c.expireUse()
	used := c.viewCalls > 0 || c.owed
	c.viewCalls, c.owed, c.owedRev, c.owedSeq = 0, false, 0, 0
	c.viewRetry.Stop() // the attach brought a view
	c.viewRetry, c.viewFails = nil, 0
	lostResize := c.rc.lostResize
	c.rc.lostResize = false
	if !a.link.Resumed() {
		closePanes(c.sessionState)
		clear(c.sizes)
		clear(c.othersSize)
		c.claimWhy = claimReconnect
	} else {
		if lostResize {
			clear(c.sizes)
		}
		if used {
			c.claimWhy = claimUse
		}
	}
	if c.rc.lost > 0 {
		c.rc.lost = 0
		c.flash(msgLost)
	}
	clear(c.retry) // a new connection: failed panes get a try at once
	c.mouseReconnected(a.link.Resumed())
	c.retryFailed()
	c.applyView()
	c.fetchKeymap()
}

// msgLost tells the user that a command's reply was lost with the
// connection: the server may or may not have run it.
const msgLost = "command may not have run (connection was lost)"

// sessionGone ends the client because its session no longer exists: it
// was destroyed while attached, or wasn't there after a reconnect. It
// leaves like detach does, through quit, and Attach returns ErrExited.
func (c *Client) sessionGone() {
	log.Printf("session %s (%s) ended", c.view.Label, c.session)
	c.quit = ErrExited
}

// stopReconnect runs when the loop returns: it cancels everything off the
// loop (the one cancel path) and the scheduled attempt.
func (c *Client) stopReconnect() {
	c.cancel()
	c.rc.retry.Stop()
	c.rc.retry = nil
}
