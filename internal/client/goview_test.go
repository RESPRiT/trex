package client

import (
	"encoding/json"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/RESPRiT/trex/internal/rex"
)

// outcome is what a goViewThen's then was told.
type thenOutcome struct {
	result string
	err    error
}

// recordThen returns a then that appends what it is told to *got.
func recordThen(got *[]thenOutcome) func(json.RawMessage, error) {
	return func(r json.RawMessage, err error) { *got = append(*got, thenOutcome{string(r), err}) }
}

// then is told every call's outcome, whatever the Source, on the loop:
// the result, a refusal, or errNoConn with no connection.
func TestGoViewThenEverySource(t *testing.T) {
	for _, src := range []Source{SrcKey, SrcPrompt, SrcConfig, SrcModeKey} {
		c, rec := testClient(t, "ctrl+b")
		var got []thenOutcome
		x := c.newCtx(src)
		x.goViewThen("session.focus_next_window", nil, recordThen(&got))
		if len(got) != 0 {
			t.Errorf("src %d: then ran off the loop's turn: %v", src, got)
		}
		pump(c)
		if len(got) != 1 || got[0].result != "{}" || got[0].err != nil {
			t.Errorf("src %d: told %v, want the result", src, got)
		}

		refused := &rex.APIError{Code: "not_found", Message: "block not found"}
		rec.refuse["block.close"] = refused
		got = nil
		x.goViewThen("block.close", nil, recordThen(&got))
		pump(c)
		if len(got) != 1 || !errors.Is(got[0].err, refused) {
			t.Errorf("src %d: told %v, want the refusal", src, got)
		}

		c.setLink(nil, "")
		got = nil
		x.goViewThen("session.focus_next_window", nil, recordThen(&got))
		pump(c)
		if len(got) != 1 || !errors.Is(got[0].err, errNoConn) {
			t.Errorf("src %d: offline, told %v, want errNoConn", src, got)
		}
		if c.viewCalls != 0 {
			t.Errorf("src %d: %d calls counted", src, c.viewCalls)
		}
	}
}

// An answer that reaches the loop once the session state or the
// connection was replaced is told errViewReplaced, without its result.
func TestGoViewThenReplaced(t *testing.T) {
	for _, what := range []string{"session", "connection"} {
		c, rec := testClient(t, "ctrl+b")
		hold(rec, "session.focus_next_window")
		var got []thenOutcome
		c.newCtx(SrcKey).goViewThen("session.focus_next_window", nil, recordThen(&got))
		if what == "session" {
			c.setSession(newSessionState("sess", testView()))
		} else {
			c.setLink(newFakeLink(), "me")
		}
		rec.releaseHeld()
		pump(c)
		if len(got) != 1 || got[0].result != "" || !errors.Is(got[0].err, errViewReplaced) {
			t.Errorf("%s replaced: told %v, want errViewReplaced", what, got)
		}
	}
}

// A call the connection loses is told rex.ErrConnLost, through the real
// drop and redial, and the count of calls out still settles.
func TestGoViewThenLost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, switchKeys, w1Others)
		startLoop(t, c)
		synctest.Wait()
		hold(l, "session.focus_next_window")
		var got []thenOutcome
		onLoop(t, c, func() {
			c.newCtx(SrcKey).goViewThen("session.focus_next_window", map[string]any{"session_id": "sess"}, recordThen(&got))
		})
		l.drop()
		settle(time.Second)
		onLoop(t, c, func() {
			if len(got) != 1 || !errors.Is(got[0].err, rex.ErrConnLost) {
				t.Errorf("told %v, want rex.ErrConnLost", got)
			}
			if c.viewCalls != 0 {
				t.Errorf("%d calls out after the reattach", c.viewCalls)
			}
		})
	})
}

// then runs before its call is uncounted, so a call it sends keeps the
// count up: a chain of two calls claims once, at the view of its last
// reply, even when the first reply finds its own view already in.
func TestGoViewThenChainClaimsOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, switchKeys, w1Others, withWindow("w2", "b9", "rex-app"))
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		hold(l, "session.focus_next_window")
		p := map[string]any{"session_id": "sess", "wrap": true}
		onLoop(t, c, func() {
			x := c.newCtx(SrcKey)
			x.followWindow("w1") // as a command switching through the server does
			x.goViewThen("session.focus_next_window", p, func(_ json.RawMessage, err error) {
				if err == nil {
					x.followWindow("w2")
					x.goView("session.focus_next_window", p)
				}
			})
		})
		l.applyHeld() // the first switch's view comes in before its reply
		settle(time.Second)
		onLoop(t, c, func() {
			if c.win != "w1" {
				t.Errorf("the first switch's view isn't in: active %q", c.win)
			}
		})
		l.answerHeld()
		settle(time.Second)
		var owns []call
		for _, cl := range l.sent() {
			if cl.Method == "session.own_block" {
				owns = append(owns, cl)
			}
		}
		if len(owns) != 1 || owns[0] != take("b9") {
			t.Errorf("own_block calls %v, want one take of b9", owns)
		}
	})
}
