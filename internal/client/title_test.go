package client

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/RESPRiT/trex/internal/render"
	"github.com/RESPRiT/trex/internal/rex"
)

// titleClient is testClient with titles on, a pane drawer, and ready
// panes b0 and b2 (w0's) titled as given ("" for none).
func titleClient(t *testing.T, b0, b2 string) *Client {
	t.Helper()
	c, _ := testClient(t, "ctrl+b")
	c.opts.Titles = true
	addDrawer(t, c)
	for block, title := range map[string]string{"b0": b0, "b2": b2} {
		c.panes[block] = &paneState{p: sizedPane(t, block, 20, 9)}
		if title != "" {
			setPaneTitle(t, c, block, title)
		}
	}
	return c
}

// setPaneTitle is block's program setting its title with OSC 2.
func setPaneTitle(t *testing.T, c *Client, block, title string) {
	t.Helper()
	c.handleChunk(chunk{block: block, stream: c.panes[block].stream, data: []byte("\x1b]2;" + title + "\a")})
	if err := c.panes[block].err; err != nil {
		t.Fatal(err)
	}
}

func titleSeq(s string) string { return string(render.Title(s)) }

// sentOn is sent(c), read on c's running loop.
func sentOn(t *testing.T, c *Client) []string {
	t.Helper()
	var got []string
	onLoop(t, c, func() { got = sent(c) })
	return got
}

// With Options.Titles off, nothing is ever sent for a title.
func TestTitleOff(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	for range 3 {
		mustDraw(t, c)
	}
	c.view.ActiveWindowID = "w1"
	c.applyView()
	mustDraw(t, c)
	if got := sent(c); len(got) != 0 {
		t.Errorf("sent %q", got)
	}
	c.finish(errDetached)
	if got := sent(c); len(got) != 0 {
		t.Errorf("finish sent %q", got)
	}
}

// The first frame sends the push and the title, in one Send, and frames
// after send nothing while the title stays the same. Computing the title
// makes no frame.
func TestTitleFirstDraw(t *testing.T) {
	c := titleClient(t, "", "")
	c.dirty = false
	mustDraw(t, c)
	want := render.TitlePush + titleSeq("work:0:one")
	if got := sent(c); len(got) != 1 || got[0] != want {
		t.Fatalf("sent %q, want one %q", got, want)
	}
	for range 50 {
		mustDraw(t, c)
	}
	if got := sent(c); len(got) != 1 || c.dirty {
		t.Errorf("unchanged: sent %q, dirty %v", got, c.dirty)
	}
}

// Each change of what the title shows sends exactly one new title, with
// no second push: the pane's title, a focus change, a window switch, a
// window's rename, and the session's. Copy mode changes nothing.
func TestTitleFollows(t *testing.T) {
	synctest.Test(t, testTitleFollows)
}

func testTitleFollows(t *testing.T) {
	c := titleClient(t, "vim", "")
	mustDraw(t, c)
	if got := sent(c); len(got) != 1 || got[0] != render.TitlePush+titleSeq(`work:0:one - "vim"`) {
		t.Fatalf("first: sent %q", got)
	}
	steps := []struct {
		what   string
		change func()
		want   string
	}{
		{"pane title", func() { setPaneTitle(t, c, "b0", "make") }, `work:0:one - "make"`},
		{"focus to an untitled pane", func() {
			c.view.Windows[0].FocusedBlockID = "b2"
			c.applyView()
		}, "work:0:one"},
		{"copy mode", func() {
			if err := run(t, c, "copy-mode"); err != nil {
				t.Fatal(err)
			}
		}, ""},
		{"window switch", func() {
			c.view.ActiveWindowID = "w1"
			c.applyView()
		}, "work:1:zsh"},
		{"window rename", func() {
			c.view.Windows[1].Label = "logs"
			c.applyView()
		}, "work:1:logs"},
		{"session rename", func() {
			c.view.Label = "play"
			c.applyView()
		}, "play:1:logs"},
		{"back, the pane titled meanwhile", func() {
			setPaneTitle(t, c, "b2", "top")
			c.view.ActiveWindowID = "w0"
			c.applyView()
		}, `play:0:one - "top"`},
	}
	for _, s := range steps {
		time.Sleep(titleInterval) // apart, so none is paced
		n := len(sent(c))
		s.change()
		for range 3 {
			mustDraw(t, c)
		}
		got := sent(c)[n:]
		switch {
		case s.want == "" && len(got) != 0:
			t.Errorf("%s: sent %q, want nothing", s.what, got)
		case s.want != "" && (len(got) != 1 || got[0] != titleSeq(s.want)):
			t.Errorf("%s: sent %q, want one %q", s.what, got, titleSeq(s.want))
		}
	}
}

// However often a program changes its title between two frames, the
// next frame sends one title, the newest.
func TestTitleCoalesces(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := titleClient(t, "", "")
		mustDraw(t, c)
		time.Sleep(titleInterval)
		for i := range 1000 {
			setPaneTitle(t, c, "b0", fmt.Sprintf("t%d", i))
		}
		mustDraw(t, c)
		want := titleSeq(`work:0:one - "t999"`)
		if got := sent(c); len(got) != 2 || got[1] != want {
			t.Errorf("sent %q, want a second %q", got, want)
		}
	})
}

// A program that changes its title without pause has a title sent at
// most once per titleInterval, a frame late at most, and its last title
// is sent once the interval has passed, without further input. A single
// change long after the last title is sent at once.
func TestTitlePacing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, _ := loopClient(t)
		c.opts.Titles = true
		startLoop(t, c)
		settle(time.Second)
		start := time.Now()
		var i int
		for ; time.Since(start) < time.Second; i++ {
			onLoop(t, c, func() {
				c.view.Label = fmt.Sprintf("s%d", i)
				c.dirty = true
			})
			settle(2 * time.Millisecond)
		}
		n := len(sentOn(t, c)) - 1
		if n < 9 || n > 11 {
			t.Errorf("%d titles sent in a second, want about 10", n)
		}
		settle(titleInterval + 10*time.Millisecond)
		got := sentOn(t, c)
		if want := titleSeq(fmt.Sprintf("s%d:0:one-10", i-1)); got[len(got)-1] != want {
			t.Errorf("last sent %q, want %q", got[len(got)-1], want)
		}
		settle(time.Second)
		n = len(sentOn(t, c))
		onLoop(t, c, func() {
			c.view.Label = "late"
			c.dirty = true
		})
		settle(9 * time.Millisecond) // a frame
		if got := sentOn(t, c); len(got) != n+1 || got[n] != titleSeq("late:0:one-10") {
			t.Errorf("a single change: sent %q", got[n:])
		}
	})
}

// Sent A, then B queued (paced), then back to A before B went: B is
// dropped, and nothing more is written.
func TestTitleQueuedThenReplaced(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := titleClient(t, "a", "")
		mustDraw(t, c)
		setPaneTitle(t, c, "b0", "b")
		mustDraw(t, c)
		if c.oob.seq[outTitle] == nil {
			t.Fatal("b not queued")
		}
		setPaneTitle(t, c, "b0", "a")
		mustDraw(t, c)
		time.Sleep(time.Second)
		mustDraw(t, c)
		if got := sent(c); len(got) != 1 || c.oob.seq[outTitle] != nil {
			t.Errorf("sent %q, queued %q: want the first title alone", got, c.oob.seq[outTitle])
		}
		// Back to b later: sent.
		setPaneTitle(t, c, "b0", "b")
		mustDraw(t, c)
		if got := sent(c); len(got) != 2 || got[1] != titleSeq(`work:0:one - "b"`) {
			t.Errorf("then b: sent %q", got)
		}
	})
}

// A failed title Send makes the frame a full repaint and shows nothing;
// the title, with the push, which didn't count as sent, is tried again
// titleRetry later, with no further input, and once per titleRetry while
// it keeps failing. A title change meanwhile is sent paced only.
func TestTitleSendError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, _ := loopClient(t)
		c.opts.Titles = true
		scr := c.r.(*fakeScreen)
		scr.sendErr = errors.New("odd failure")
		invalidated := scr.invalidated
		startLoop(t, c)
		settle(10 * time.Millisecond)
		onLoop(t, c, func() {
			if len(scr.sent) != 0 || scr.invalidated == invalidated || c.message != "" || c.title.pushed || c.title.shownOK {
				t.Errorf("failed: sent %q, message %q, title %+v", sent(c), c.message, c.title)
			}
			if c.oob.seq[outTitle] == nil || c.oob.timer == nil {
				t.Errorf("no retry queued: timer %v", c.oob.timer)
			}
		})
		// Failing for 3 more seconds: an attempt a second.
		attempts := func() int {
			n := 0
			onLoop(t, c, func() { n = scr.invalidated - invalidated })
			return n
		}
		settle(3*time.Second - 20*time.Millisecond)
		if n := attempts(); n != 3 { // at 0, 1 and 2 s, each frame at once
			t.Errorf("%d attempts in 3 s, want 3", n)
		}
		onLoop(t, c, func() { scr.sendErr = nil })
		settle(time.Second + 10*time.Millisecond)
		onLoop(t, c, func() {
			if got := sent(c); len(got) != 1 || got[0] != render.TitlePush+titleSeq("work:0:one-10") {
				t.Errorf("recovered: sent %q", got)
			}
			if !c.title.pushed || !c.title.shownOK || c.title.shown != "work:0:one-10" || c.oob.seq[outTitle] != nil {
				t.Errorf("recovered: title %+v, queued %q", c.title, c.oob.seq[outTitle])
			}
		})

		// A later failure retries without the push; a change meanwhile
		// replaces the retry and isn't held up by it.
		onLoop(t, c, func() {
			scr.sendErr = errors.New("odd failure")
			c.view.Label = "x"
			c.dirty = true
		})
		settle(10 * time.Millisecond)
		onLoop(t, c, func() {
			scr.sendErr = nil
			c.view.Label = "y"
			c.dirty = true
		})
		settle(titleInterval + 10*time.Millisecond)
		onLoop(t, c, func() {
			if got := sent(c); len(got) != 2 || got[1] != titleSeq("y:0:one-10") {
				t.Errorf("a change after a failure: sent %q", got)
			}
		})

		// Shown y, z fails, then back to y: the terminal may not show y
		// any more (z may be partly written), so y is sent again.
		onLoop(t, c, func() {
			scr.sendErr = errors.New("odd failure")
			c.view.Label = "z"
			c.dirty = true
		})
		settle(titleInterval + 10*time.Millisecond) // z is tried
		onLoop(t, c, func() {
			if c.title.shownOK {
				t.Error("z failed, yet a title counts as shown")
			}
			scr.sendErr = nil
			c.view.Label = "y"
			c.dirty = true
		})
		settle(titleInterval + 10*time.Millisecond)
		onLoop(t, c, func() {
			if got := sent(c); len(got) != 3 || got[2] != titleSeq("y:0:one-10") {
				t.Errorf("back to the title shown before a failure: sent %q", got)
			}
		})
	})
}

// With two kinds queued for different times, the earliest sets the
// timer: a program copy due in clipboardInterval is sent then, though a
// title retry due later is queued too, and the retry still comes at
// titleRetry. Neither needs other input.
func TestOutboxEarliestArms(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t)
		c.opts.Titles = true
		scr := c.r.(*fakeScreen)
		scr.sendErr = errors.New("odd failure")
		l.emit(clipEvent(map[string]any{"text": "one"}))
		start := time.Now()
		startLoop(t, c)
		settle(10 * time.Millisecond) // the title and "one" fail: the retry is due at 1 s
		onLoop(t, c, func() { scr.sendErr = nil })
		l.emit(clipEvent(map[string]any{"text": "two"})) // due clipboardInterval after "one"
		settle(clipboardInterval + 10*time.Millisecond)
		if got := sentOn(t, c); len(got) != 1 || got[0] != osc52("two") {
			t.Fatalf("by %v: sent %q, want the copy alone", time.Since(start), got)
		}
		// The retry is due titleRetry after the first frame's failure, and
		// its frame comes at once.
		settle(titleRetry - 10*time.Millisecond - time.Since(start))
		if got := sentOn(t, c); len(got) != 1 {
			t.Fatalf("by %v: sent %q, want the retry not yet", time.Since(start), got)
		}
		settle(20 * time.Millisecond)
		if got := sentOn(t, c); len(got) != 2 || got[1] != render.TitlePush+titleSeq("work:0:one-10") {
			t.Errorf("by %v: sent %q, want the title retried", time.Since(start), got)
		}
	})
}

// A title failing when the client finishes: nothing was pushed, so
// nothing is popped, and nothing is written after.
func TestTitleSendErrorFinish(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := titleClient(t, "", "")
		scr := c.r.(*fakeScreen)
		scr.sendErr = errors.New("odd failure")
		mustDraw(t, c)
		scr.sendErr = nil
		c.finish(errDetached)
		time.Sleep(2 * time.Second)
		synctest.Wait()
		pump(c)
		if err := c.flushOOB(time.Now()); err != nil {
			t.Error(err)
		}
		if got := sent(c); len(got) != 0 {
			t.Errorf("sent %q", got)
		}
	})
}

// A title is filtered: whatever the session, window and pane titles hold,
// the bytes written are one OSC 2, its body render.TitleText's.
func TestTitleHostile(t *testing.T) {
	c := titleClient(t, "a\x1b[31mb\x07c\u009b\u009c‮evil\U000E0041\x1b\\d", "")
	c.view.Label = "s\x1b]2;owned\a"
	c.view.Windows[0].Label = "w‮\x00"
	c.applyView()
	mustDraw(t, c)
	got := sent(c)
	if len(got) != 1 {
		t.Fatalf("sent %q", got)
	}
	b := []byte(strings.TrimPrefix(got[0], render.TitlePush))
	body, ok := bytes.CutPrefix(b, []byte("\x1b]2;"))
	if !ok || !bytes.HasSuffix(body, []byte("\a")) {
		t.Fatalf("not an OSC 2: %q", b)
	}
	body = body[:len(body)-1]
	if bytes.ContainsAny(body, "\x1b\a\u009b\u009c‮\U000E0041") || bytes.ContainsRune(body, 0) {
		t.Errorf("body %q keeps a control or invisible character", body)
	}
	if want := render.TitleText(c.titleString()); string(body) != want {
		t.Errorf("body %q, want %q", body, want)
	}
}

// finish pops the title that the push saved, once, as its last Send:
// only when titles are on and the push succeeded.
func TestTitlePopOnFinish(t *testing.T) {
	c := titleClient(t, "", "")
	mustDraw(t, c)
	c.finish(errDetached)
	got := sent(c)
	if len(got) != 2 || got[1] != render.TitlePop {
		t.Errorf("sent %q, want the title then a pop", got)
	}

	// The push failed: nothing to pop.
	c = titleClient(t, "", "")
	c.r.(*fakeScreen).sendErr = errors.New("odd failure")
	mustDraw(t, c)
	c.r.(*fakeScreen).sendErr = nil
	c.finish(errDetached)
	if got := sent(c); len(got) != 0 {
		t.Errorf("push failed: sent %q", got)
	}

	// No frame yet: nothing was pushed.
	c = titleClient(t, "", "")
	c.finish(errDetached)
	if got := sent(c); len(got) != 0 {
		t.Errorf("no frame: sent %q", got)
	}

	// A failed pop is only logged.
	c = titleClient(t, "", "")
	mustDraw(t, c)
	c.r.(*fakeScreen).sendErr = syscall.EIO
	if err := c.finish(errDetached); err != nil || c.message != "" {
		t.Errorf("failed pop: finish %v, message %q", err, c.message)
	}
}

// Attach pops the title before the terminal is restored, and nothing is
// sent after.
func TestAttachTitleOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, titles := range []bool{true, false} {
			e := newAttachEnv(t)
			e.opts.Titles = titles
			done := e.start()
			settle(time.Second)
			if !e.sigs.send(syscall.SIGTERM) {
				t.Fatal("SIGTERM not watched")
			}
			if err := wait(t, done); !signalled(err, syscall.SIGTERM) {
				t.Errorf("attach = %v", err)
			}
			steps := e.log.only("send", "terminal leave")
			if i := slices.Index(steps, "terminal leave"); i < 0 || i != len(steps)-1 {
				t.Errorf("titles %v: steps %v: a send after the terminal's leave", titles, steps)
			}
			var pushes, pops int
			for _, s := range e.term.sent {
				pushes += strings.Count(string(s), render.TitlePush)
				pops += strings.Count(string(s), render.TitlePop)
			}
			last := ""
			if n := len(e.term.sent); n > 0 {
				last = string(e.term.sent[n-1])
			}
			switch {
			case titles && (pushes != 1 || pops != 1 || last != render.TitlePop):
				t.Errorf("titles on: %d pushes, %d pops, last send %q", pushes, pops, last)
			case !titles && len(e.term.sent) != 0:
				t.Errorf("titles off: sent %q", e.term.sent)
			}
		}
	})
}

// A loop that panics skips finish, but Attach still pops the title
// before the terminal's leave, once, and sends nothing after.
func TestAttachTitlePanic(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newAttachEnv(t)
		e.opts.Titles = true
		e.term.drawPanic = true
		done := e.start()
		if err := wait(t, done); err == nil || !strings.HasPrefix(err.Error(), "panic") {
			t.Errorf("attach = %v, want the panic", err)
		}
		// Without finish, the streams' readers are left; end them.
		e.f.mu.Lock()
		for _, ss := range e.f.streams {
			for _, st := range ss {
				st.once.Do(func() { close(st.closed) })
			}
		}
		e.f.mu.Unlock()
		if got, want := e.log.only("send", "draw", "terminal leave"), []string{"send", "draw", "send", "terminal leave"}; !slices.Equal(got, want) {
			t.Errorf("steps %v, want %v", got, want)
		}
		if n := len(e.term.sent); n != 2 || !strings.HasPrefix(string(e.term.sent[0]), render.TitlePush) || string(e.term.sent[1]) != render.TitlePop {
			t.Errorf("sent %q, want the title then the pop", e.term.sent)
		}
	})
}

// The title follows the view through a loop, a reconnect, and the
// session's end, with one push and one pop.
func TestTitleLoop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t)
		c.opts.Titles = true
		f.setPlan(dialStep{})
		stop, _ := startLoop(t, c)
		settle(time.Second)
		if got := sentOn(t, c); len(got) != 1 || got[0] != render.TitlePush+titleSeq("work:0:one-10") {
			t.Fatalf("attached: sent %q", got)
		}
		f.mu.Lock()
		f.changed()
		f.mu.Unlock()
		settle(time.Second)
		if got := sentOn(t, c); len(got) != 2 || got[1] != titleSeq("work:0:one-11") {
			t.Fatalf("renamed: sent %q", got)
		}
		l.drop()
		settle(time.Second)
		if n := f.newest(); n == l {
			t.Fatal("didn't reconnect")
		}
		f.mu.Lock()
		f.changed()
		rev := f.rev
		f.mu.Unlock()
		settle(time.Second)
		got := sentOn(t, c)
		if want := titleSeq(fmt.Sprintf("work:0:one-%d", rev)); got[len(got)-1] != want {
			t.Fatalf("after reconnecting: sent %q, want %q last", got, want)
		}
		if n := strings.Count(strings.Join(got, ""), render.TitlePush); n != 1 {
			t.Errorf("%d pushes", n)
		}
		n := len(got)
		f.newest().emit(rex.Event{Type: "session_destroyed", Payload: json.RawMessage(`{"session_id":"sess"}`)})
		settle(time.Second)
		if err := stop(); !errors.Is(err, ErrExited) {
			t.Errorf("loop = %v", err)
		}
		if got := sent(c); len(got) != n+1 || got[n] != render.TitlePop { // the loop has returned
			t.Errorf("ended: sent %q", got)
		}
	})
}
