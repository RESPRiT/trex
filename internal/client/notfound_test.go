package client

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/RESPRiT/trex/internal/rex"
)

// The server's not_found for a block or a window shows as tmux's text,
// with the raw error logged; every other refusal shows as the server put
// it. The messages are a Rex server's, as observed.
func TestNotFoundText(t *testing.T) {
	const blk = "block:01a2223b-0000-7000-8000-000000000000"
	const win = "window:01a2223b-0000-7000-8000-000000000000"
	for _, tc := range []struct {
		method, code, msg, want string
	}{
		{"block.close", "not_found", "block not found: " + blk, "can't find pane"},
		{"session.focus_block", "not_found", "block " + blk + " not found in any window", "can't find pane"},
		{"session.zoom_block", "not_found", "block " + blk + " not found in any window", "can't find pane"},
		{"session.new_split", "not_found", "block " + blk + " not found in any window", "can't find pane"},
		{"session.focus_window", "not_found", "window " + win + " not found", "can't find window"},
		{"session.close_window", "not_found", "window " + win + " not found", "can't find window"},
		{"session.zoom_block", "not_found", "window " + win + " not found", "can't find window"},
		// Not a block's or a window's: as the server put it.
		{"session.new_window", "not_found", `block flavor not found: "no.such.flavor"`, `session.new_window: not_found: block flavor not found: "no.such.flavor"`},
		{"block.close", "bad_request", `netapi: decoding args for "block.close": block ID must start with "block:": "bogus"`,
			`block.close: bad_request: netapi: decoding args for "block.close": block ID must start with "block:": "bogus"`},
		{"session.focus_window", "conflict", "window " + win + " is busy", "session.focus_window: conflict: window " + win + " is busy"},
	} {
		logs := captureLog(t)
		c, _ := testClient(t, "ctrl+b")
		err := &rex.CallError{Method: tc.method, Err: &rex.APIError{Code: tc.code, Message: tc.msg, Status: 404}}
		c.handleAsyncErr(err)
		if c.message != tc.want {
			t.Errorf("%s %q: message %q, want %q", tc.method, tc.msg, c.message, tc.want)
		}
		if got := logs.matching(tc.method + ": " + tc.code); len(got) != 1 {
			t.Errorf("%s %q: logged %q, want the raw error once", tc.method, tc.msg, got)
		}
	}
}

// A not_found for trex's own resize (the block went away between the
// view and the call, as when a list's next command closes the pane the
// first left) is only logged; a user's kill-pane of a gone block still
// says so.
func TestBackgroundNotFoundLogged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		logs := captureLog(t)
		c, _, l := loopClient(t, paneCalls)
		startLoop(t, c)
		synctest.Wait()
		l.asyncErrs <- &rex.CallError{Method: "com.superlogical.terminal.resize",
			Err: &rex.APIError{Code: "not_found", Message: "block not found: block:01a2", Status: 404}}
		settle(time.Second)
		onLoop(t, c, func() {
			if c.message != "" {
				t.Errorf("message %q", c.message)
			}
		})
		if got := logs.matching("terminal.resize: not_found"); len(got) != 1 {
			t.Errorf("logged %q", got)
		}
		hold(l, "block.close")
		runOnLoop(t, c, SrcKey, "kill-pane")
		l.refuseHeld(&rex.APIError{Code: "not_found", Message: "block not found: block:01a2", Status: 404})
		settle(time.Second)
		onLoop(t, c, func() {
			if c.message != "can't find pane" {
				t.Errorf("kill-pane: message %q", c.message)
			}
		})
	})
}
