package client

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/RESPRiT/trex/internal/render"
)

// drawnFrame is a frame a timedScreen drew: when, the frame, and what
// the renderer wrote for it.
type drawnFrame struct {
	at    time.Time
	f     *render.Frame
	wrote []byte
}

// timedScreen draws through a real renderer and records every Draw, so
// tests see when frames came, what they showed, and what reached the
// terminal; a Draw that wrote nothing is recorded too. Read what it
// recorded with drawn, from any goroutine.
type timedScreen struct {
	r      *render.Renderer
	out    bytes.Buffer
	mu     sync.Mutex
	frames []drawnFrame
}

// drawn returns the frames drawn so far.
func (s *timedScreen) drawn() []drawnFrame {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.frames)
}

func newTimedScreen() *timedScreen {
	s := &timedScreen{}
	s.r = render.New(&s.out)
	return s
}

func (s *timedScreen) Draw(f *render.Frame) error {
	s.out.Reset()
	err := s.r.Draw(f)
	s.mu.Lock()
	s.frames = append(s.frames, drawnFrame{at: time.Now(), f: f, wrote: bytes.Clone(s.out.Bytes())})
	s.mu.Unlock()
	return err
}
func (s *timedScreen) Invalidate()           { s.r.Invalidate() }
func (s *timedScreen) Send(seq []byte) error { return nil }
func (s *timedScreen) Wrote() bool           { return s.r.Wrote() }
func (s *timedScreen) SetMouse(bool)         {}

// drawLoopClient is a looping client, with a pane drawer and a
// timedScreen, whose panes b0 and b2 (window w0, b0 focused) show a
// prompt; the first frames are drawn and a second has passed.
func drawLoopClient(t *testing.T) (*Client, *fakeRex, *fakeLink, *timedScreen) {
	t.Helper()
	c, f, l := loopClient(t)
	addDrawer(t, c)
	scr := newTimedScreen()
	c.r = scr
	startLoop(t, c)
	synctest.Wait()
	f.mustStream(t, "b0", 0).data <- snapshot(t, "$ ")
	f.mustStream(t, "b2", 0).data <- snapshot(t, "% ")
	settle(time.Second)
	return c, f, l, scr
}

// A key forwarded to the pane draws no frame and delays none: the echo
// the program writes back is drawn at once, without waiting, and is a
// single character, written where the cursor is.
func TestForwardedKeyNoFrame(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l, scr := drawLoopClient(t)
		n := len(scr.drawn())
		l.sent()
		send(t, c, "a")
		settle(time.Second)
		if len(scr.drawn()) != n {
			t.Errorf("a forwarded key drew %d frames", len(scr.drawn())-n)
		}
		if calls := l.sent(); len(calls) != 1 || calls[0].Method != "client.key" {
			t.Errorf("sent %v, want the key", calls)
		}
		at := time.Now()
		f.mustStream(t, "b0", 0).data <- []byte("a")
		synctest.Wait()
		if len(scr.drawn()) != n+1 {
			t.Fatalf("the echo drew %d frames", len(scr.drawn())-n)
		}
		d := scr.drawn()[n]
		if !d.at.Equal(at) {
			t.Errorf("the echo was drawn %v after it came", d.at.Sub(at))
		}
		if string(d.wrote) != "a" {
			t.Errorf("the echo wrote %q, want \"a\"", d.wrote)
		}
		if !strings.Contains(rowText(d.f, 0), "$ a") {
			t.Errorf("the frame shows %q", rowText(d.f, 0))
		}
	})
}

// A key's own frame (a message cleared, say) still comes; and a key that
// gives a failed stream another try draws its "connecting…".
func TestUseMarksDirtyOnlyForChanges(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	c.dirty = false
	press(c, "a")
	if c.dirty {
		t.Error("a forwarded key marked the frame dirty")
	}
	c.panes["b2"] = &paneState{err: errors.New("gone")}
	press(c, "b")
	if !c.dirty {
		t.Error("a key that retried a failed stream didn't mark the frame dirty")
	}
	c.dirty = false
	c.flash("hello")
	c.dirty = false
	press(c, "c")
	if !c.dirty || c.message != "" {
		t.Errorf("a key that cleared a message: dirty %v, message %q", c.dirty, c.message)
	}
}

// Output after a quiet spell is drawn at once, in one frame.
func TestOutputFrameAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, f, _, scr := drawLoopClient(t)
		n := len(scr.drawn())
		at := time.Now()
		f.mustStream(t, "b2", 0).data <- []byte("hello")
		synctest.Wait()
		if len(scr.drawn()) != n+1 || !scr.drawn()[n].at.Equal(at) {
			t.Fatalf("%d frames, want one at once", len(scr.drawn())-n)
		}
		if !strings.Contains(frameText(scr.drawn()[n].f), "% hello") {
			t.Errorf("frame:\n%s", frameText(scr.drawn()[n].f))
		}
	})
}

// While output floods, frames come at most every frameGap, each showing
// everything handled before it, and the last output gets a frame of its
// own once the gap has passed: no more frames than the old fixed delay
// drew, and none of the output left undrawn.
func TestFloodBatching(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, f, _, scr := drawLoopClient(t)
		n := len(scr.drawn())
		s := f.mustStream(t, "b2", 0)
		start := time.Now()
		const lines = 500
		for i := range lines {
			s.data <- fmt.Appendf(nil, "\r\nline %d", i)
			time.Sleep(time.Millisecond)
		}
		end := time.Now()
		settle(time.Second)
		got := scr.drawn()[n:]
		// A frame frameGap after the first line that follows the frame
		// before: one each frameGap + 1 ms.
		if max := int(end.Sub(start)/frameGap) + 2; len(got) > max || len(got) < int(end.Sub(start)/(frameGap+time.Millisecond))-2 {
			t.Errorf("%d frames over %v of output, want about %d", len(got), end.Sub(start), max)
		}
		for i := 1; i < len(got); i++ {
			if gap := got[i].at.Sub(got[i-1].at); gap < frameGap {
				t.Fatalf("frames %d and %d %v apart", i-1, i, gap)
			}
		}
		last := got[len(got)-1]
		if !strings.Contains(frameText(last.f), fmt.Sprintf("line %d", lines-1)) {
			t.Errorf("the last frame doesn't show the last line:\n%s", frameText(last.f))
		}
		if d := last.at.Sub(end); d > frameGap {
			t.Errorf("the trailing frame came %v after the output", d)
		}
	})
}

// Output that changes nothing shown draws frames that write nothing;
// they don't hold up the next frame, but while such output keeps coming
// they are paced like any other.
func TestEmptyFramesPaced(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, f, _, scr := drawLoopClient(t)
		n := len(scr.drawn())
		s := f.mustStream(t, "b2", 0)
		start := time.Now()
		for range 200 {
			s.data <- []byte("\x1b[?25h") // shown already
			time.Sleep(time.Millisecond)
		}
		got := scr.drawn()[n:]
		if max := int(time.Since(start)/frameGap) + 3; len(got) > max {
			t.Errorf("%d frames in %v, want at most %d", len(got), time.Since(start), max)
		}
		for _, d := range got {
			if len(d.wrote) != 0 {
				t.Errorf("a frame wrote %q", d.wrote)
			}
		}
		// Output that shows, after a quiet spell, is drawn at once.
		settle(time.Second)
		n = len(scr.drawn())
		at := time.Now()
		s.data <- []byte("x")
		synctest.Wait()
		if d := scr.drawn(); len(d) != n+1 || !d[n].at.Equal(at) || len(d[n].wrote) == 0 {
			t.Errorf("output after empty frames: %d frames", len(d)-n)
		}
	})
}

// A pane whose program holds its output (mode 2026) keeps showing what
// it showed, cursor and all, while the other pane and the status line
// still update; the end of the update shows it; and a hold that isn't
// ended is given up on after syncHoldMax, with no further input.
func TestSyncOutputHold(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, _, scr := drawLoopClient(t)
		b0, b2 := f.mustStream(t, "b0", 0), f.mustStream(t, "b2", 0)
		last := func() *render.Frame { return scr.drawn()[len(scr.drawn())-1].f }
		before := last()
		cursor := before.Cursor
		if !cursor.Visible || cursor.X != 2 || cursor.Y != 0 {
			t.Fatalf("cursor %+v before", cursor)
		}

		// Output before the hold shows; output in it doesn't.
		b0.data <- []byte("A\x1b[?2026hHELD")
		synctest.Wait()
		if txt := frameText(last()); !strings.Contains(txt, "$ A") || strings.Contains(txt, "HELD") {
			t.Errorf("at the hold's start:\n%s", txt)
		}
		cursor = last().Cursor
		n := len(scr.drawn())
		b0.data <- []byte(" MORE")
		settle(10 * time.Millisecond) // past frameGap
		for _, d := range scr.drawn()[n:] {
			if len(d.wrote) != 0 {
				t.Errorf("output during the hold wrote %q", d.wrote)
			}
		}

		// The other pane and the status line aren't held.
		b2.data <- []byte("other")
		settle(10 * time.Millisecond)
		txt := frameText(last())
		if !strings.Contains(txt, "% other") || strings.Contains(txt, "HELD") {
			t.Errorf("the other pane during the hold:\n%s", txt)
		}
		if last().Cursor != cursor {
			t.Errorf("the held pane's cursor moved: %+v, was %+v", last().Cursor, cursor)
		}
		onLoop(t, c, func() { c.flash("note") })
		settle(10 * time.Millisecond)
		if txt := frameText(last()); !strings.Contains(txt, "note") || strings.Contains(txt, "HELD") {
			t.Errorf("a message during the hold:\n%s", txt)
		}

		// The end of the update shows all of it at once.
		b0.data <- []byte("\x1b[?2026l")
		settle(10 * time.Millisecond)
		if txt := frameText(last()); !strings.Contains(txt, "$ AHELD MORE") {
			t.Errorf("after the hold:\n%s", txt)
		}

		// A hold never ended is shown after syncHoldMax.
		settle(time.Second)
		b0.data <- []byte("\x1b[?2026hSTUCK")
		synctest.Wait()
		if strings.Contains(frameText(last()), "STUCK") {
			t.Error("a hold's output showed at once")
		}
		settle(syncHoldMax - 10*time.Millisecond)
		if strings.Contains(frameText(last()), "STUCK") {
			t.Error("a hold's output showed before syncHoldMax")
		}
		settle(20 * time.Millisecond)
		if !strings.Contains(frameText(last()), "STUCK") {
			t.Errorf("a stuck hold still holds after syncHoldMax:\n%s", frameText(last()))
		}
		// Given up on, the pane shows its output as it comes.
		b0.data <- []byte(" ON")
		settle(10 * time.Millisecond)
		if !strings.Contains(frameText(last()), "STUCK ON") {
			t.Errorf("after giving up:\n%s", frameText(last()))
		}
	})
}

// A stream restart, mid-hold, rebuilds the pane: the new one isn't held.
func TestSyncOutputHoldRestart(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	addDrawer(t, c)
	p := modePane(t, "b0", "$ ")
	c.panes["b0"] = &paneState{p: p}
	if err := p.Feed([]byte("\x1b[?2026hX")); err != nil {
		t.Fatal(err)
	}
	if !held(p, time.Now()) {
		t.Fatal("not held")
	}
	q := modePane(t, "b0", "$ fresh")
	c.panes["b0"] = &paneState{p: q}
	f, err := c.frame()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rowText(f, 0), "$ fresh") {
		t.Errorf("row 0: %q", rowText(f, 0))
	}
}

// TestFrameDifferential drives a client through random program output
// (held updates and stuck holds among it), mirror resizes, client
// resizes, window switches, zooms, focus and split changes, copy mode,
// stream restarts, session switches and invalidations, and builds each
// frame twice: with the client's pane drawer, which keeps rows from
// frame to frame, and with a new drawer, which reads every row. The
// frames must be identical.
func TestFrameDifferential(t *testing.T) {
	words := []string{"x", "yy", "日本", "é", " ", "zzzz", "👍🏽", "\x1b[31mred\x1b[m", "\x1b]8;;https://a\x1b\\L\x1b]8;;\x1b\\", "\x1b[44m\x1b[K\x1b[m"}
	ctrls := []string{"\r\n", "\x1b[H", "\x1b[2J", "\x1b[K", "\x1b[L", "\x1b[M", "\x1b[3;1H", "\x1b[?1049h", "\x1b[?1049l", "\x1bc", "\x1b[2;4r", "\x1b[r", "\x1bM", "\x1b[S", "\x1b[T", "\x1b[5 q", "\x1b[0 q", "\x1b[?25l", "\x1b[?25h"}
	for seq := range 12 {
		rng := rand.New(rand.NewPCG(uint64(seq), 5))
		c, _ := testClient(t, "ctrl+b")
		addDrawer(t, c)
		blocks := []string{"b0", "b1", "b2"}
		fill := func() {
			for _, b := range blocks {
				c.panes[b] = &paneState{p: modePane(t, b, "start "+b+"\r\n$ ")}
			}
		}
		fill()
		for step := range 200 {
			ctx := fmt.Sprintf("seq %d step %d", seq, step)
			for range 1 + rng.IntN(3) {
				ps := c.panes[blocks[rng.IntN(3)]]
				if ps == nil || ps.p == nil {
					continue
				}
				var b strings.Builder
				for range 1 + rng.IntN(5) {
					if rng.IntN(3) == 0 {
						b.WriteString(ctrls[rng.IntN(len(ctrls))])
					} else {
						b.WriteString(words[rng.IntN(len(words))])
					}
				}
				switch rng.IntN(12) {
				case 0:
					b.WriteString("\x1b[?2026h")
				case 1:
					b.WriteString("\x1b[?2026l")
				case 2:
					fmt.Fprintf(&b, resizeMsg, 5+rng.IntN(40), 2+rng.IntN(12))
				}
				if err := ps.p.Feed([]byte(b.String())); err != nil {
					t.Fatal(err)
				}
			}
			switch rng.IntN(16) {
			case 0:
				c.w, c.h = 10+rng.IntN(60), 4+rng.IntN(20)
				c.invalidate()
				c.applyView()
			case 1:
				c.view.ActiveWindowID = []string{"w0", "w1"}[rng.IntN(2)]
				c.applyView()
			case 2:
				c.view.Windows[0].FocusedBlockID = []string{"b0", "b2"}[rng.IntN(2)]
				c.applyView()
			case 3:
				c.view.Windows[0].TiledZoomedBlockID = []string{"", "b0", "b2"}[rng.IntN(3)]
				c.applyView()
			case 4:
				c.view.Windows[0].Layers[0].Layout.Split.Ratio = 0.2 + 0.6*rng.Float64()
				c.applyView()
			case 5:
				if err := runCmd(c, SrcKey, "copy-mode"); err != nil {
					t.Fatal(err)
				}
			case 6:
				for _, b := range blocks {
					if c.paneModes[b] != nil {
						c.exitPaneMode(b)
					}
				}
			case 7: // a stream restart: the pane is rebuilt from a new snapshot
				b := blocks[rng.IntN(3)]
				if ps := c.panes[b]; ps != nil && ps.p != nil {
					ps.p.Close()
					ps.p = modePane(t, b, "restarted "+b)
				}
			case 8: // a session switch, to panes of the same IDs
				c.setSession(newSessionState("sess2", testView()))
				fill()
				c.applyView()
			case 9:
				c.invalidate()
			case 10: // a hold runs out
				for _, ps := range c.panes {
					if ps.p != nil && !ps.p.HoldSince.IsZero() {
						ps.p.HoldSince = ps.p.HoldSince.Add(-2 * syncHoldMax)
					}
				}
			}
			kept, err := c.frame()
			if err != nil {
				t.Fatal(err)
			}
			pd := c.pd
			fresh, err := render.NewPaneDrawer()
			if err != nil {
				t.Fatal(err)
			}
			c.pd = fresh
			g, err := c.frame()
			c.pd = pd
			fresh.Close()
			if err != nil {
				t.Fatal(err)
			}
			anyHeld := false
			for _, ps := range c.panes {
				anyHeld = anyHeld || held(ps.p, time.Now())
			}
			sameClientFrame(t, ctx, kept, g, anyHeld)
			c.pd.Pending()
		}
		c.setSession(newSessionState("end", testView()))
	}
}

// sameClientFrame fails unless f and g hold the same cells, links by
// URI unless ignoreLinks (a held pane's rows a new drawer reads have
// none), and the same cursor.
func sameClientFrame(t *testing.T, ctx string, f, g *render.Frame, ignoreLinks bool) {
	t.Helper()
	if f.W != g.W || f.H != g.H {
		t.Fatalf("%s: %dx%d, read afresh %dx%d", ctx, f.W, f.H, g.W, g.H)
	}
	for i := range f.Cells {
		a, b := f.Cells[i], g.Cells[i]
		la, lb := a.Link != nil, b.Link != nil
		a.Link, b.Link = nil, nil
		if a != b || !ignoreLinks && la != lb {
			t.Fatalf("%s: cell %d,%d: %+v (link %v), read afresh %+v (link %v)\n%s\n--\n%s", ctx, i%f.W, i/f.W, a, la, b, lb, frameText(f), frameText(g))
		}
	}
	if f.Cursor != g.Cursor {
		t.Fatalf("%s: cursor %+v, read afresh %+v", ctx, f.Cursor, g.Cursor)
	}
}

// Two panes holding, the second starting later: each is given up on at
// its own limit, with no further input.
func TestHoldsRunOutSeparately(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, f, _, scr := drawLoopClient(t)
		b0, b2 := f.mustStream(t, "b0", 0), f.mustStream(t, "b2", 0)
		last := func() string { return frameText(scr.drawn()[len(scr.drawn())-1].f) }
		b0.data <- []byte("\x1b[?2026hAAA")
		synctest.Wait()
		settle(500 * time.Millisecond)
		b2.data <- []byte("\x1b[?2026hBBB")
		synctest.Wait()
		settle(510 * time.Millisecond)
		if txt := last(); !strings.Contains(txt, "AAA") || strings.Contains(txt, "BBB") {
			t.Errorf("at 1.01 s:\n%s", txt)
		}
		settle(500 * time.Millisecond)
		if txt := last(); !strings.Contains(txt, "BBB") {
			t.Errorf("at 1.51 s:\n%s", txt)
		}
	})
}

// A hold that ends and starts again before the timer fires: the timer
// re-arms for the new hold, which is given up on at its own limit.
func TestHoldRestartRearmsTimer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, f, _, scr := drawLoopClient(t)
		b0 := f.mustStream(t, "b0", 0)
		last := func() string { return frameText(scr.drawn()[len(scr.drawn())-1].f) }
		b0.data <- []byte("\x1b[?2026hAAA")
		synctest.Wait()
		settle(300 * time.Millisecond)
		b0.data <- []byte("\x1b[?2026l\x1b[?2026hBBB")
		synctest.Wait()
		if txt := last(); !strings.Contains(txt, "AAA") || strings.Contains(txt, "BBB") {
			t.Errorf("after the restart:\n%s", txt)
		}
		settle(800 * time.Millisecond) // 1.1 s after the first hold, 0.8 s after the second
		if txt := last(); strings.Contains(txt, "BBB") {
			t.Errorf("the second hold given up early:\n%s", txt)
		}
		settle(250 * time.Millisecond)
		if txt := last(); !strings.Contains(txt, "BBB") {
			t.Errorf("the second hold never given up:\n%s", txt)
		}
	})
}

// Changes before a hold's start (taken by the capture's Update) and in
// the hold, in one chunk, with no Draw between the two Updates: both
// show, on any screen: after a screen switch or a scroll too.
func TestCaptureAndHoldInOneChunk(t *testing.T) {
	for _, pre := range []string{"\x1b[3;1HPRE", "\x1b[?1049h\x1b[3;1HPRE", "\x1b[?1049l\x1b[3;1HPRE", "\r\n\r\n\r\n\r\n\r\n\r\n\r\n\r\n\r\n\x1b[3;1HPRE"} {
		synctest.Test(t, func(t *testing.T) {
			_, f, _, scr := drawLoopClient(t)
			b0 := f.mustStream(t, "b0", 0)
			b0.data <- []byte("\x1b[1;1Hfirst\x1b[2;1Hsecond")
			synctest.Wait()
			settle(time.Second)
			b0.data <- []byte(pre + "\x1b[?2026h\x1b[1;1HIN\x1b[?2026l")
			synctest.Wait()
			settle(time.Second)
			txt := frameText(scr.drawn()[len(scr.drawn())-1].f)
			if !strings.Contains(txt, "PRE") || !strings.Contains(txt, "IN") {
				t.Errorf("%q:\n%s", pre, txt)
			}
		})
	}
}

// A held pane gets no link from output written after its hold began:
// its cells keep the link they had, or none, never the newer one, which
// they get when the hold ends.
func TestHeldPaneLinks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, f, _, scr := drawLoopClient(t)
		b0 := f.mustStream(t, "b0", 0)
		last := func() *render.Frame { return scr.drawn()[len(scr.drawn())-1].f }
		b0.data <- []byte("\x1b]8;;https://a.example\x1b\\LINK\x1b]8;;\x1b\\\x1b[?2026h\x1b[1;3H\x1b]8;;https://b.example\x1b\\LINK\x1b]8;;\x1b\\")
		synctest.Wait()
		heldLink := last().At(2, 0).Link
		settle(time.Second - 10*time.Millisecond)
		b0.data <- []byte("\x1b[?2026l")
		settle(10 * time.Millisecond)
		after := last().At(2, 0).Link
		if after == nil {
			t.Fatal("no link after the hold")
		}
		if heldLink == after {
			t.Error("the held pane showed the link written in the hold")
		}
	})
}
