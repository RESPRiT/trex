package client

import (
	"bytes"
	"errors"
	"io"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/input"
	"github.com/RESPRiT/trex/internal/render"
)

// set -g mouse off and on take effect at once: the outer terminal's
// mouse reporting goes off or on at the next frame, with the sequences
// Enter and Leave use and before anything else queued; meanwhile a
// report that still arrives is dropped, never typed.
func TestMouseRuntime(t *testing.T) {
	c, rec := mouseClient(t)
	mustRun(t, c, "set -g mouse on") // the option as the fields say
	mustDraw(t, c)
	c.r.(*fakeScreen).sent = nil

	mustRun(t, c, "set -g mouse off")
	if c.mouseReporting || c.message != "" {
		t.Errorf("off: reporting %v, message %q", c.mouseReporting, c.message)
	}
	mustDraw(t, c)
	if got := sent(c); len(got) != 1 || got[0] != string(render.MouseReporting(false)) {
		t.Errorf("off sent %q", got)
	}
	rec.calls = nil
	click(c, 25, 3, left, 0)
	wheel(c, 5, 2, true)
	if len(rec.calls) != 0 || c.paneModes["b0"] != nil {
		t.Errorf("mouse off: calls %v, mode %v", rec.calls, c.paneModes["b0"])
	}

	// The toggle, as the manual's examples write it.
	c.r.(*fakeScreen).sent = nil
	mustRun(t, c, "set -g mouse")
	mustDraw(t, c)
	if got := sent(c); !c.mouseReporting || len(got) != 1 || got[0] != string(render.MouseReporting(true)) {
		t.Errorf("toggled on: reporting %v, sent %q", c.mouseReporting, got)
	}
	click(c, 25, 3, left, 0)
	if len(blockEvents(rec.calls)) == 0 {
		t.Errorf("mouse on again: no event reached b2 (%v)", rec.calls)
	}

	// Off and on again before a frame: one sequence, the last.
	c.r.(*fakeScreen).sent = nil
	mustRun(t, c, "set -g mouse off", "set -g mouse on")
	mustDraw(t, c)
	if got := sent(c); len(got) != 1 || got[0] != string(render.MouseReporting(true)) {
		t.Errorf("off then on: sent %q", got)
	}
}

// Turning the mouse off mid-gesture ends the gesture as focus out does:
// a program that got the press gets its release, a copy-mode drag ends
// with its auto-scroll stopped, and nothing stays held.
func TestMouseOffMidDrag(t *testing.T) {
	c, rec := mouseClient(t)
	mustRun(t, c, "set -g mouse on")
	c.view.Windows[0].FocusedBlockID = "b2"
	c.handleInput(uv.MouseClickEvent{X: 25, Y: 3, Button: left})
	mdrag(c, 26, 3)
	rec.calls = nil
	mustRun(t, c, "set -g mouse off")
	checkCalls(t, "program's drag", blockEvents(rec.calls), mouseCall(t, "b2", "mouse", mrelease(5, 3, "left")))
	if c.mouse.held != 0 || c.mouse.owner != "" {
		t.Errorf("held %b owner %q", c.mouse.held, c.mouse.owner)
	}
	rec.calls = nil
	c.handleInput(uv.MouseReleaseEvent{X: 26, Y: 3, Button: left}) // the release, too late
	if len(rec.calls) != 0 {
		t.Errorf("late release: %v", rec.calls)
	}

	fire := manualDragTimers(t)
	c, _ = mouseCopyClient(t)
	mustRun(t, c, "set -g mouse on")
	// Beyond the bottom of a pane scrolled back: auto-scrolling.
	wheel(c, 5, 2, true)
	wheel(c, 5, 2, true)
	c.handleInput(uv.MouseClickEvent{X: 1, Y: 2, Button: left})
	mdrag(c, 1, 6)
	m := copyModeOf(t, c, "b0")
	if !m.v.Dragging || m.dragTimer == nil {
		t.Fatalf("no auto-scrolling drag: dragging %v, timer %v", m.v.Dragging, m.dragTimer)
	}
	mustRun(t, c, "set -g mouse off")
	if m.v.Dragging || m.dragTimer != nil || c.mouse.drag != nil || fire() != 0 {
		t.Errorf("copy-mode drag after off: dragging %v, timer %v, handler %v", m.v.Dragging, m.dragTimer, c.mouse.drag)
	}
}

// For mouseDrainTime after the mouse goes off, a report the terminal
// sent before it took the change, split right after ESC [ with a pause
// longer than EscTimeout, is still read whole and dropped; after it, ESC
// [ alone is alt+[ again (typed into the pane), as with the mouse off
// from the start. Without the drain the split report would be typed.
func TestMouseDrainSplitReport(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := mouseClient(t)
		mustRun(t, c, "set -g mouse on", "set -g mouse off")
		mustDraw(t, c) // the off goes out: the drain starts
		split := func() {
			c.handleInput(rawInput{data: []byte("\x1b["), at: time.Now()})
			time.Sleep(3 * input.EscTimeout)
			synctest.Wait()
			pump(c)
			c.handleInput(rawInput{data: []byte("<0;6;4M"), at: time.Now()})
			time.Sleep(input.SeqTimeout + time.Millisecond)
			synctest.Wait()
			pump(c)
		}
		rec.calls = nil
		split()
		if len(rec.calls) != 0 {
			t.Errorf("within the drain: %v", rec.calls)
		}
		time.Sleep(mouseDrainTime)
		synctest.Wait()
		pump(c)
		if c.input.p.Mouse || c.mouseDrain != nil {
			t.Fatalf("after the drain: parser mouse %v, timer %v", c.input.p.Mouse, c.mouseDrain)
		}
		split()
		if len(rec.calls) == 0 {
			t.Error("after the drain, ESC [ and a pause wasn't alt+[ and text")
		}
	})
}

// Turning the mouse on within mouseDrainTime cancels the drain: the
// parser keeps waiting for reports.
func TestMouseDrainCancelled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _ := mouseClient(t)
		mustRun(t, c, "set -g mouse on", "set -g mouse off")
		mustDraw(t, c)
		time.Sleep(mouseDrainTime / 2)
		synctest.Wait()
		pump(c)
		mustRun(t, c, "set -g mouse on")
		if c.mouseDrain != nil {
			t.Error("the drain timer is still armed")
		}
		time.Sleep(mouseDrainTime)
		synctest.Wait()
		pump(c)
		if !c.input.p.Mouse {
			t.Error("the parser stopped waiting for reports with the mouse on")
		}
	})
}

// flushOOB tells the screen (SetMouse) only once the sequence is sent; a
// failed Send is tried again after titleRetry, and told then.
func TestMouseSendRetried(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _ := mouseClient(t)
		mustRun(t, c, "set -g mouse on")
		s := c.r.(*fakeScreen)
		s.sendErr = errors.New("short write")
		mustRun(t, c, "set -g mouse off")
		mustDraw(t, c)
		if len(s.mouse) != 0 || c.oob.seq[outMouse] == nil {
			t.Fatalf("failed send: SetMouse %v, queued %q", s.mouse, c.oob.seq[outMouse])
		}
		s.sendErr = nil
		mustDraw(t, c)
		if len(s.mouse) != 0 {
			t.Errorf("sent again before titleRetry: %v", s.mouse)
		}
		time.Sleep(titleRetry)
		mustDraw(t, c)
		if !slices.Equal(s.mouse, []bool{false}) || c.oob.seq[outMouse] != nil || len(s.sent) != 1 || s.sent[0] == nil || string(s.sent[0]) != string(render.MouseReporting(false)) {
			t.Errorf("after titleRetry: SetMouse %v, queued %q, sent %q", s.mouse, c.oob.seq[outMouse], s.sent)
		}
	})
}

// -mouse=false wins over the config at startup; at runtime set -g mouse
// on turns it on, and set -gu mouse goes back to the startup value.
func TestMouseFlagAndUnset(t *testing.T) {
	home := configHome(t, map[string]string{".tmux.conf": "set -g mouse on\n"})
	c, _ := configClient(t, Options{Mouse: false, MouseGiven: true}, defaultPaths(home)...)
	if got := msgTexts(c, true); !slices.Equal(got, []string{"~/.tmux.conf:1: mouse: -mouse=false was given"}) {
		t.Errorf("skips %q", got)
	}
	c.r = &fakeScreen{}
	if c.mouseReporting || c.opt.Flag("mouse") {
		t.Fatalf("startup: reporting %v, option %v", c.mouseReporting, c.opt.Flag("mouse"))
	}
	mustRun(t, c, "set -g mouse on")
	if !c.mouseReporting {
		t.Error("set -g mouse on didn't turn it on")
	}
	mustRun(t, c, "set -gu mouse")
	if c.mouseReporting || c.opt.Flag("mouse") {
		t.Errorf("-u: reporting %v, option %v", c.mouseReporting, c.opt.Flag("mouse"))
	}
}

// The renderer's Leave turns the mouse off if it was ever on in this run.
func TestRendererSetMouse(t *testing.T) {
	var b bytes.Buffer
	r := render.New(&b)
	r.SetMouse(true)
	if err := r.Leave(); err != nil || !bytes.Contains(b.Bytes(), render.MouseReporting(false)) {
		t.Errorf("on: Leave wrote %q", b.String())
	}
	// Turned off since: Leave still turns it off, in case that didn't
	// arrive whole.
	b.Reset()
	r.SetMouse(false)
	if err := r.Leave(); err != nil || !bytes.Contains(b.Bytes(), render.MouseReporting(false)) {
		t.Errorf("off since: Leave wrote %q", b.String())
	}
	// Never on: Leave leaves it alone, as before.
	b.Reset()
	r = render.New(&b)
	r.SetMouse(false)
	if err := r.Leave(); err != nil || bytes.Contains(b.Bytes(), []byte("\x1b[?1000l")) {
		t.Errorf("never on: Leave wrote %q", b.String())
	}
}

// The command line's flags win over config files, at startup and on a
// reload (source-file): a file's set of the option is a skip; the prompt
// and a key binding set it as usual.
func TestFlagsOverConfigReload(t *testing.T) {
	home := configHome(t, map[string]string{
		".tmux.conf": "set -g mouse on\nset -g prefix C-a\nset -g set-titles on\n",
		"r.conf":     "set -g mouse on\nset -g prefix C-s\nset -g set-titles on\n",
	})
	c, _ := configClient(t, Options{Mouse: false, MouseGiven: true, Prefix: "C-x", Titles: false, TitleGiven: true}, defaultPaths(home)...)
	c.r = &fakeScreen{}
	want := []string{
		"~/.tmux.conf:1: mouse: -mouse=false was given",
		"~/.tmux.conf:2: prefix: -prefix was given",
		"~/.tmux.conf:3: set-titles: -title=false was given",
	}
	if got := msgTexts(c, true); !slices.Equal(got, want) {
		t.Errorf("startup skips %q", got)
	}
	check := func(what string, mouse bool, prefix string, titles bool) {
		t.Helper()
		if c.mouseReporting != mouse || c.prefixName != prefix || c.titles() != titles {
			t.Errorf("%s: mouse %v, prefix %s, titles %v; want %v %s %v", what, c.mouseReporting, c.prefixName, c.titles(), mouse, prefix, titles)
		}
	}
	check("startup", false, "C-x", false)
	t.Chdir(home)
	c.confMsgs = nil
	mustRun(t, c, "source r.conf")
	check("reload", false, "C-x", false)
	if got := msgTexts(c, true); len(got) != 3 || got[0] != "~/r.conf:1: mouse: -mouse=false was given" {
		t.Errorf("reload skips %q", got)
	}
	mustRun(t, c, "set -g mouse on", "set -g prefix C-a", "set -g set-titles on")
	check("prompt", true, "C-a", true)
	mustRun(t, c, "set -g mouse off", "bind M set -g mouse on")
	press(c, "C-a", "M")
	check("key", true, "C-a", true)

	// Without the flags, a reload sets them.
	c2, _ := configClient(t, Options{Mouse: true, Titles: true}, defaultPaths(home)...)
	c2.r = &fakeScreen{}
	mustRun(t, c2, "set -g mouse off", "source r.conf")
	if !c2.mouseReporting || c2.prefixName != "C-s" || !c2.titles() {
		t.Errorf("no flags: mouse %v prefix %s titles %v", c2.mouseReporting, c2.prefixName, c2.titles())
	}
}

// shortWriter takes limit bytes, then fails each write after what fits.
type shortWriter struct {
	buf   bytes.Buffer
	limit int
}

func (w *shortWriter) Write(p []byte) (int, error) {
	n := min(len(p), max(w.limit-w.buf.Len(), 0))
	w.buf.Write(p[:n])
	if n < len(p) {
		return n, io.ErrShortWrite
	}
	return n, nil
}

// A mouse-on cut short by a failed write may have reached the terminal
// in part: Leave turns the mouse off though no on ever went out whole.
func TestMouseOnShortWrite(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	w := &shortWriter{limit: 5}
	r := render.New(w)
	c.r = r
	mustRun(t, c, "set -g mouse on")
	if err := c.flushOOB(time.Now()); err != nil {
		t.Fatal(err)
	}
	if w.buf.Len() != 5 || c.oob.seq[outMouse] == nil {
		t.Fatalf("wrote %q, queued %q", w.buf.String(), c.oob.seq[outMouse])
	}
	w.buf.Reset()
	w.limit = 1 << 20
	if err := r.Leave(); err != nil || !bytes.Contains(w.buf.Bytes(), render.MouseReporting(false)) {
		t.Errorf("Leave wrote %q", w.buf.String())
	}
}

// The drain starts when the off goes out, not at the set: with the first
// Send failed and the retry after mouseDrainTime, a split report right
// after the retry is still read whole and dropped.
func TestMouseDrainAfterRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := mouseClient(t)
		mustRun(t, c, "set -g mouse on")
		s := c.r.(*fakeScreen)
		s.sendErr = errors.New("short write")
		mustRun(t, c, "set -g mouse off")
		mustDraw(t, c)
		time.Sleep(mouseDrainTime + titleRetry)
		synctest.Wait()
		pump(c)
		if !c.input.p.Mouse || c.mouseDrain != nil {
			t.Fatalf("before the off went out: parser mouse %v, timer %v", c.input.p.Mouse, c.mouseDrain)
		}
		s.sendErr = nil
		mustDraw(t, c)
		rec.calls = nil
		c.handleInput(rawInput{data: []byte("\x1b["), at: time.Now()})
		time.Sleep(3 * input.EscTimeout)
		synctest.Wait()
		pump(c)
		c.handleInput(rawInput{data: []byte("<0;6;4M"), at: time.Now()})
		time.Sleep(input.SeqTimeout + time.Millisecond)
		synctest.Wait()
		pump(c)
		if len(rec.calls) != 0 {
			t.Errorf("split report after the retry: %v", rec.calls)
		}
		time.Sleep(mouseDrainTime)
		synctest.Wait()
		pump(c)
		if c.input.p.Mouse {
			t.Error("no drain after the off went out")
		}
	})
}
