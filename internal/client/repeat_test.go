package client

import (
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

var (
	nextCall = call{"session.focus_next_window", `{"session_id":"sess","wrap":true}`}
	prevCall = call{"session.focus_previous_window", `{"session_id":"sess","wrap":true}`}
	newCall  = call{"session.new_window", `{"layout":` + shellJSON + `,"session_id":"sess"}`}
)

// repeatClient has a and b bound with -r in the prefix table, as
// resize-pane -L/-R usually are, and c (new-window) without.
func repeatClient(t *testing.T) (*Client, *fakeLink) {
	c, rec := testClient(t, "")
	mustRun(t, c, "bind -r a test-next-window", "bind -r b test-previous-window")
	return c, rec
}

// repeatWait lets d pass on the loop.
func repeatWait(c *Client, d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
	pump(c)
}

// bind-key -r as tmux 3.8 runs it, measured through a pty with
// repeat-time 500.
func TestRepeat(t *testing.T) {
	// Repeat keys within repeat-time of each other keep repeating: the
	// time starts again with each.
	synctest.Test(t, func(t *testing.T) {
		c, rec := repeatClient(t)
		press(c, "C-b", "a")
		for range 4 {
			if m := c.statusModel(); c.table != "prefix" || !slices.Equal(m.Indicators, []string{"C-b"}) {
				t.Fatalf("during the repeat: table %q, indicators %q", c.table, m.Indicators)
			}
			repeatWait(c, 400*time.Millisecond)
			press(c, "a")
		}
		press(c, "b")
		checkCalls(t, "repeats", rec.calls, nextCall, nextCall, nextCall, nextCall, nextCall, prevCall)
		// Once repeat-time passes, the next key is the pane's.
		repeatWait(c, 500*time.Millisecond)
		if c.table != "root" {
			t.Errorf("after repeat-time: table %q", c.table)
		}
		rec.calls = nil
		press(c, "a")
		checkCalls(t, "after repeat-time", rec.calls, call{"client.key", keyJSON(t, "a")})
	})
	// A key that doesn't repeat ends the repeat and goes to the root table:
	// bound without -r (c), or not bound (q), it reaches the pane.
	for _, k := range []string{"c", "q"} {
		synctest.Test(t, func(t *testing.T) {
			c, rec := repeatClient(t)
			press(c, "C-b", "a")
			repeatWait(c, 100*time.Millisecond)
			press(c, k)
			checkCalls(t, "non-repeat "+k, rec.calls, nextCall, call{"client.key", keyJSON(t, k)})
			if c.table != "root" {
				t.Errorf("table %q", c.table)
			}
		})
	}
	// The prefix during a repeat is the prefix: prefix then c makes a
	// window, and prefix twice sends it.
	synctest.Test(t, func(t *testing.T) {
		c, rec := repeatClient(t)
		press(c, "C-b", "a", "C-b", "c")
		press(c, "C-b", "a", "C-b", "C-b")
		checkCalls(t, "prefix during a repeat", rec.calls, nextCall, newCall, nextCall, call{"client.key", keyJSON(t, "C-b")})
		repeatWait(c, time.Second)
		if c.table != "root" || c.rep.active {
			t.Errorf("table %q, repeat %+v", c.table, c.rep)
		}
	})
	// A repeat key pressed after the prefix, not in a repeat, is just a
	// prefix key; the prefix itself never times out.
	synctest.Test(t, func(t *testing.T) {
		c, rec := repeatClient(t)
		press(c, "C-b")
		repeatWait(c, 2*time.Second)
		press(c, "a")
		checkCalls(t, "late first key", rec.calls, nextCall)
	})
}

func TestRepeatTimes(t *testing.T) {
	// repeat-time 0: no repeat.
	synctest.Test(t, func(t *testing.T) {
		c, rec := repeatClient(t)
		mustRun(t, c, "set -g repeat-time 0")
		press(c, "C-b", "a", "a")
		checkCalls(t, "repeat-time 0", rec.calls, nextCall, call{"client.key", keyJSON(t, "a")})
	})
	// repeat-time 200: 300 ms is too late.
	synctest.Test(t, func(t *testing.T) {
		c, rec := repeatClient(t)
		mustRun(t, c, "set -g repeat-time 200")
		press(c, "C-b", "a")
		repeatWait(c, 150*time.Millisecond)
		press(c, "a")
		repeatWait(c, 300*time.Millisecond)
		press(c, "a")
		checkCalls(t, "repeat-time 200", rec.calls, nextCall, nextCall, call{"client.key", keyJSON(t, "a")})
	})
	// initial-repeat-time sets the first repeat's time, repeat-time the
	// later ones'.
	synctest.Test(t, func(t *testing.T) {
		c, rec := repeatClient(t)
		mustRun(t, c, "set -g initial-repeat-time 1000", "set -g repeat-time 200")
		press(c, "C-b", "a")
		repeatWait(c, 900*time.Millisecond)
		press(c, "a")
		repeatWait(c, 300*time.Millisecond)
		press(c, "a")
		checkCalls(t, "initial-repeat-time", rec.calls, nextCall, nextCall, call{"client.key", keyJSON(t, "a")})
	})
}

// A repeat binding that opens an overlay starts no repeat, and an overlay
// opened during one ends it.
func TestRepeatOverlay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := repeatClient(t)
		mustRun(t, c, "bind -r h list-keys")
		press(c, "C-b", "h")
		if c.overlay == nil || c.table != "root" || c.repeating() {
			t.Fatalf("overlay %v, table %q, repeating %v", c.overlay, c.table, c.repeating())
		}
		c.setOverlay(nil)
		press(c, "C-b", "a")
		c.openHelp("", false) // as a mouse binding might
		if c.repeating() {
			t.Error("still repeating under an overlay")
		}
		c.setOverlay(nil)
		press(c, "C-b", "c") // a stale repeat mustn't send c to the pane
		checkCalls(t, "after an overlay", rec.calls, nextCall, newCall)
	})
}
