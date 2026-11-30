package client

import (
	"encoding/json"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/rex"
)

// bellEvent is the terminal creator's bell from block.
func bellEvent(block string) rex.Event {
	b, _ := json.Marshal(map[string]any{"block_id": block, "creator_name": terminalCreator, "name": "bell"})
	return rex.Event{Session: "sess", Type: "block_event", Payload: b}
}

// bells counts the BELs sent.
func bells(c *Client) int {
	n := 0
	for _, s := range sent(c) {
		if s == "\a" {
			n++
		}
	}
	return n
}

// windowBells is the status line's bell marks, by window index.
func windowBells(c *Client) []bool {
	var out []bool
	for _, w := range c.statusModel().Windows {
		out = append(out, w.Bell)
	}
	return out
}

// A bell marks its window unless it is the active one, and rings the
// outer terminal once whichever pane of whichever window it comes from,
// as tmux's default bell-action any. Either way it claims, sizes and
// shows nothing.
func TestBell(t *testing.T) {
	for _, tc := range []struct {
		what  string
		block string
		marks []bool
	}{
		{"focused pane, active window", "b0", []bool{false, false}},
		{"other pane, active window", "b2", []bool{false, false}},
		{"inactive window", "b1", []bool{false, true}},
	} {
		c, rec := testClient(t, "ctrl+b")
		c.dirty = false
		c.handleEvent(bellEvent(tc.block))
		if got := windowBells(c); got[0] != tc.marks[0] || got[1] != tc.marks[1] {
			t.Errorf("%s: marks %v, want %v", tc.what, got, tc.marks)
		}
		if !c.dirty {
			t.Errorf("%s: no frame", tc.what)
		}
		mustDraw(t, c)
		if n := bells(c); n != 1 || len(sent(c)) != 1 {
			t.Errorf("%s: sent %q, want one BEL", tc.what, sent(c))
		}
		if len(rec.calls) != 0 || len(rec.requests) != 0 || c.message != "" {
			t.Errorf("%s: calls %v, requests %v, message %q", tc.what, rec.calls, rec.requests, c.message)
		}
	}
}

// Bells ring the outer terminal at most once per bellInterval: one
// sooner is dropped, not put off.
func TestBellRateLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _ := testClient(t, "ctrl+b")
		c.handleEvent(bellEvent("b0"))
		c.handleEvent(bellEvent("b0"))
		mustDraw(t, c)
		time.Sleep(100 * time.Millisecond)
		c.handleEvent(bellEvent("b0"))
		mustDraw(t, c)
		time.Sleep(bellInterval - 100*time.Millisecond - time.Nanosecond)
		c.handleEvent(bellEvent("b0"))
		mustDraw(t, c)
		if n := bells(c); n != 1 || c.oob.timer != nil || c.oob.seq[outBell] != nil {
			t.Fatalf("within the interval: %d BELs, timer %v, queued %q", n, c.oob.timer, c.oob.seq[outBell])
		}
		time.Sleep(time.Second)
		mustDraw(t, c)
		if n := bells(c); n != 1 {
			t.Fatalf("a dropped bell was sent later: %d BELs", n)
		}
		c.handleEvent(bellEvent("b0"))
		mustDraw(t, c)
		if n := bells(c); n != 2 {
			t.Errorf("after the interval: %d BELs", n)
		}
	})
}

// A window's mark is cleared when it becomes active, and pruned when it
// is gone. Ignored: a bell from a block in no window, one from another
// creator, one while down, and one after finish.
func TestBellMarks(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	c.handleEvent(bellEvent("b1"))
	setWin(c, "w1")
	c.applyView()
	if got := windowBells(c); got[0] || got[1] || len(c.bells) != 0 {
		t.Errorf("switched to it: marks %v, bells %v", got, c.bells)
	}
	setWin(c, "w0")
	c.applyView()
	if got := windowBells(c); got[1] {
		t.Errorf("switched back: marks %v", got)
	}

	c.handleEvent(bellEvent("b1"))
	c.view.Windows = c.view.Windows[:1]
	c.applyView()
	if len(c.bells) != 0 {
		t.Errorf("window gone: bells %v", c.bells)
	}

	c, _ = testClient(t, "ctrl+b")
	c.dirty = false
	c.handleEvent(bellEvent("b9"))
	other, _ := json.Marshal(map[string]any{"block_id": "b1", "creator_name": "other", "name": "bell"})
	c.handleEvent(rex.Event{Session: "sess", Type: "block_event", Payload: other})
	c.handleEvent(rex.Event{Session: "elsewhere", Type: "block_event", Payload: bellEvent("b1").Payload})
	if c.dirty || len(c.bells) != 0 {
		t.Errorf("ignored bells: dirty %v, bells %v", c.dirty, c.bells)
	}

	c.setLink(nil, "")
	c.handleEvent(bellEvent("b0"))
	c.handleEvent(bellEvent("b1"))
	mustDraw(t, c)
	if len(sent(c)) != 0 || len(c.bells) != 0 {
		t.Errorf("while down: sent %q, bells %v", sent(c), c.bells)
	}

	c, _ = testClient(t, "ctrl+b")
	c.finish(errDetached)
	c.handleEvent(bellEvent("b0"))
	if err := c.flushOOB(time.Now()); err != nil {
		t.Error(err)
	}
	if len(sent(c)) != 0 {
		t.Errorf("after finish: sent %q", sent(c))
	}
}

// Through the loop: a bell in another window rings once and marks it,
// and one from the focused pane at the same moment is dropped by the
// rate limit, with no request to the server; another client's switch to
// the marked window clears its mark.
func TestBellLoop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t)
		startLoop(t, c)
		settle(time.Second)
		l.sent()
		n := len(l.requested())
		l.emit(bellEvent("b1"))
		settle(100 * time.Millisecond)
		if got := sent(c); strings.Join(got, "") != "\a" {
			t.Errorf("a bell in a background window sent %q, want one BEL", got)
		}
		l.emit(bellEvent("b0"))
		settle(time.Second)
		if got := sent(c); strings.Join(got, "") != "\a" {
			t.Errorf("sent %q, want one BEL", got)
		}
		onLoop(t, c, func() {
			if got := windowBells(c); !got[1] {
				t.Errorf("marks %v", got)
			}
		})
		if calls, reqs := l.sent(), l.requested()[n:]; len(calls) != 0 || len(reqs) != 0 {
			t.Errorf("calls %v, requests %v", calls, reqs)
		}
		f.setActive("w1") // another client: trex still shows w0
		settle(time.Second)
		onLoop(t, c, func() {
			if !c.bells["w1"] {
				t.Errorf("switched by another client: bells %v, want w1's kept", c.bells)
			}
		})
		send(t, c, "ctrl+b", "1")
		settle(time.Second)
		onLoop(t, c, func() {
			if len(c.bells) != 0 {
				t.Errorf("switched in trex: bells %v", c.bells)
			}
		})
	})
}

// A click on a window marked with a bell, on its "!" too, selects it,
// and the view that shows it active clears the mark.
func TestBellClickStatus(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t)
		c.opts.Mouse, c.mouseReporting, c.input.p.Mouse = true, true, true
		startLoop(t, c)
		settle(time.Second)
		l.emit(bellEvent("b1"))
		settle(time.Second)
		var x int
		onLoop(t, c, func() {
			if got := windowBells(c); !got[1] {
				t.Errorf("marks %v", got)
			}
			if len(c.mouse.spans) < 2 {
				t.Errorf("spans %v", c.mouse.spans)
				return
			}
			// w1 is zoomed too: its flags are "!Z".
			x = c.mouse.spans[1].End - 2
			frames := c.r.(*fakeScreen).frames
			if cell := frames[len(frames)-1].At(x, c.h-1); cell.Text != "!" {
				t.Errorf("column %d holds %q, want the mark", x, cell.Text)
			}
		})
		c.inputCh <- uv.MouseClickEvent{X: x, Y: c.h - 1, Button: uv.MouseLeft}
		c.inputCh <- uv.MouseReleaseEvent{X: x, Y: c.h - 1, Button: uv.MouseLeft}
		settle(time.Second)
		onLoop(t, c, func() {
			if c.win != "w1" || len(c.bells) != 0 {
				t.Errorf("after the click: active %s, bells %v", c.win, c.bells)
			}
		})
	})
}

// bell-action decides which bells ring, as in tmux: any, none, current
// (the active window's, any pane) or other (the other windows'); set at
// the prompt, it applies to the next bell. The mark is set whatever it
// says, as tmux sets its bell flag.
func TestBellAction(t *testing.T) {
	for _, tc := range []struct {
		action                     string
		focused, other, background bool
	}{
		{"any", true, true, true},
		{"none", false, false, false},
		{"current", true, true, false},
		{"other", false, false, true},
	} {
		for _, b := range []struct {
			block string
			rings bool
		}{{"b0", tc.focused}, {"b2", tc.other}, {"b1", tc.background}} {
			c, _ := testClient(t, "ctrl+b")
			if err := runCmd(c, SrcPrompt, "set -g bell-action "+tc.action); err != nil {
				t.Fatal(err)
			}
			mustDraw(t, c)
			before := len(sent(c))
			c.handleEvent(bellEvent(b.block))
			mustDraw(t, c)
			want := 0
			if b.rings {
				want = 1
			}
			if n := bells(c); n != want || len(sent(c))-before != want {
				t.Errorf("bell-action %s, bell from %s: sent %q, want %d BEL", tc.action, b.block, sent(c)[before:], want)
			}
			if got := windowBells(c); got[1] != (b.block == "b1") {
				t.Errorf("bell-action %s, bell from %s: marks %v", tc.action, b.block, got)
			}
		}
	}
}
