package client

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
)

// withEchoWindow runs fn with echoWindow set to d.
func withEchoWindow(t *testing.T, d time.Duration, fn func()) {
	t.Helper()
	old := echoWindow
	echoWindow = d
	defer func() { echoWindow = old }()
	fn()
}

// A key's echo that comes just after a frame for the other pane's
// output is drawn at once, where the pacing alone would wait frameGap.
func TestEchoAfterBackgroundFrame(t *testing.T) {
	for _, tc := range []struct {
		window time.Duration
		wait   time.Duration
	}{{echoWindow, 0}, {0, frameGap}} {
		withEchoWindow(t, tc.window, func() {
			synctest.Test(t, func(t *testing.T) {
				c, f, _, scr := drawLoopClient(t)
				f.mustStream(t, "b2", 0).data <- []byte("tick")
				synctest.Wait()
				n := len(scr.drawn())
				settle(time.Millisecond)
				send(t, c, "a")
				settle(time.Millisecond)
				at := time.Now()
				f.mustStream(t, "b0", 0).data <- []byte("a")
				settle(time.Second)
				d := scr.drawn()
				if len(d) != n+1 {
					t.Fatalf("echo window %v: the echo drew %d frames", tc.window, len(d)-n)
				}
				if got := d[n].at.Sub(at); got != tc.wait {
					t.Errorf("echo window %v: the echo was drawn %v after it came, want %v", tc.window, got, tc.wait)
				}
				if !strings.Contains(rowText(d[n].f, 0), "$ a") {
					t.Errorf("the frame shows %q", rowText(d[n].f, 0))
				}
			})
		})
	}
}

// The echo's frame shows the other pane's pending output too, and the
// pacing goes on from it: the other pane's next output waits frameGap.
func TestEchoFrameTakesPending(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, _, scr := drawLoopClient(t)
		b0, b2 := f.mustStream(t, "b0", 0), f.mustStream(t, "b2", 0)
		send(t, c, "a")
		b2.data <- []byte("one")
		synctest.Wait()
		n := len(scr.drawn())
		b2.data <- []byte(" two") // paced: due frameGap from now
		settle(2 * time.Millisecond)
		if len(scr.drawn()) != n {
			t.Fatal("paced output drew early")
		}
		at := time.Now()
		b0.data <- []byte("a")
		synctest.Wait()
		d := scr.drawn()
		if len(d) != n+1 || !d[n].at.Equal(at) {
			t.Fatalf("%d frames, want the echo's at once", len(d)-n)
		}
		if txt := frameText(d[n].f); !strings.Contains(txt, "$ a") || !strings.Contains(txt, "% one two") {
			t.Errorf("the echo's frame:\n%s", txt)
		}
		b2.data <- []byte(" three")
		at = time.Now()
		settle(time.Second)
		d = scr.drawn()
		if len(d) != n+2 || d[n+1].at.Sub(at) != frameGap {
			t.Errorf("after the echo's frame: %d frames, the next %v after the output", len(d)-n-1, d[len(d)-1].at.Sub(at))
		}
	})
}

// A flood in the focused pane that a key started is paced after its
// first frame, as any flood is.
func TestEchoFloodPaced(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, _, scr := drawLoopClient(t)
		s := f.mustStream(t, "b0", 0)
		send(t, c, "enter")
		n := len(scr.drawn())
		start := time.Now()
		const lines = 500
		for i := range lines {
			s.data <- fmt.Appendf(nil, "\r\nline %d", i)
			time.Sleep(time.Millisecond)
		}
		end := time.Now()
		settle(time.Second)
		got := scr.drawn()[n:]
		if len(got) == 0 || !got[0].at.Equal(start) {
			t.Fatal("the first output wasn't drawn at once")
		}
		if max := int(end.Sub(start)/frameGap) + 2; len(got) > max {
			t.Errorf("%d frames over %v of output, want at most %d", len(got), end.Sub(start), max)
		}
		for i := 1; i < len(got); i++ {
			if gap := got[i].at.Sub(got[i-1].at); gap < frameGap {
				t.Fatalf("frames %d and %d %v apart", i-1, i, gap)
			}
		}
		// Without a new key, the window stays shut.
		settle(time.Millisecond)
		n = len(scr.drawn())
		s.data <- []byte("x")
		synctest.Wait()
		s.data <- []byte("y")
		at := time.Now()
		settle(time.Second)
		if d := scr.drawn(); len(d) != n+2 || d[n+1].at.Sub(at) != frameGap {
			t.Errorf("output after the echo: %d frames", len(d)-n)
		}
	})
}

// Output from another pane than the one the key went to isn't its echo.
func TestEchoOnlyFromTarget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, _, scr := drawLoopClient(t)
		b2 := f.mustStream(t, "b2", 0)
		b2.data <- []byte("one")
		synctest.Wait()
		send(t, c, "a")
		n := len(scr.drawn())
		at := time.Now()
		b2.data <- []byte("two")
		settle(time.Second)
		if d := scr.drawn(); len(d) != n+1 || d[n].at.Sub(at) != frameGap {
			t.Errorf("the other pane's output: %d frames", len(d)-n)
		}
	})
}

// A synchronized update in the focused pane (mode 2026) that answers a
// key still shows at its end, at once: the frame that showed the other
// pane's output while the update was held doesn't use up the echo.
func TestEchoSyncHold(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, _, scr := drawLoopClient(t)
		b0, b2 := f.mustStream(t, "b0", 0), f.mustStream(t, "b2", 0)
		send(t, c, "a")
		b2.data <- []byte("tick")
		b0.data <- []byte("\x1b[?2026hHELD")
		synctest.Wait()
		last := func() drawnFrame { return scr.drawn()[len(scr.drawn())-1] }
		if txt := frameText(last().f); !strings.Contains(txt, "% tick") || strings.Contains(txt, "HELD") {
			t.Fatalf("during the hold:\n%s", txt)
		}
		n := len(scr.drawn())
		settle(time.Millisecond)
		at := time.Now()
		b0.data <- []byte("\x1b[?2026l")
		synctest.Wait()
		if d := scr.drawn(); len(d) != n+1 || !d[n].at.Equal(at) || !strings.Contains(frameText(d[n].f), "$ HELD") {
			t.Errorf("the update's end: %d frames", len(d)-n)
		}
	})
}

// A forwarded key, paste or mouse press opens the echo window for its
// block; a release, a drag or the wheel doesn't.
func TestEchoInputs(t *testing.T) {
	c, rec := mouseClient(t)
	opened := func(what, want string) {
		t.Helper()
		if c.echo.block != want || (want != "" && !c.echo.until.After(time.Now())) {
			t.Errorf("%s: echo window for %q until %v, want %q", what, c.echo.block, c.echo.until, want)
		}
		c.echo = echoState{}
	}
	press(c, "a")
	opened("key", "b0")
	c.handleInput(uv.PasteEvent{Content: "pasted"})
	opened("paste", "b0")
	c.handleInput(uv.MouseClickEvent{X: 25, Y: 3, Button: uv.MouseLeft})
	opened("press", "b2")
	c.handleInput(uv.MouseMotionEvent{X: 26, Y: 3, Button: uv.MouseLeft})
	c.handleInput(uv.MouseReleaseEvent{X: 26, Y: 3, Button: uv.MouseLeft})
	c.handleInput(uv.MouseWheelEvent{X: 25, Y: 1, Button: uv.MouseWheelUp})
	opened("drag, release and wheel", "")
	if len(rec.calls) < 6 {
		t.Errorf("forwarded only %v", rec.calls)
	}
}

// pacingLoad is a synthetic workload for runPacingLoad.
type pacingLoad struct {
	bgTick    time.Duration // b2 prints a new count every bgTick (0: never)
	focusTick time.Duration // b0 prints a new count on its row 4 every focusTick (0: never)
	keyMin    time.Duration // keys go to b0 every keyMin plus up to keySpread
	keySpread time.Duration
	rtt       time.Duration // each key's echo comes rtt plus up to rttSpread later
	rttSpread time.Duration
	split     time.Duration // >0: the echo comes in two pieces this far apart
	sync      bool          // the echo is a synchronized update (mode 2026), begun in its first piece
	noEcho    bool
}

// pacingRun is what runPacingLoad saw.
type pacingRun struct {
	frames, wrote int
	keys          int
	unpaced       int             // frames less than frameGap after the last frame that wrote
	missed        int             // echoes the next one replaced before a frame showed them
	lat           []time.Duration // each echo's wait from its last piece to its frame, sorted
}

func (r pacingRun) pct(p int) time.Duration {
	if len(r.lat) == 0 {
		return -1
	}
	return r.lat[(len(r.lat)-1)*p/100]
}

func (r pacingRun) String() string {
	return fmt.Sprintf("%d frames (%d wrote), %d unpaced, echo p50 %v p90 %v p99 %v max %v, %d never shown",
		r.frames, r.wrote, r.unpaced, r.pct(50), r.pct(90), r.pct(99), r.pct(100), r.missed)
}

// runPacingLoad drives a looping client through w for 10s of fake time,
// with keys timed by a fixed seed, and returns what was drawn. Each echo
// redraws b0's first row with a mark of its own.
func runPacingLoad(t *testing.T, w pacingLoad) pacingRun {
	var r pacingRun
	synctest.Test(t, func(t *testing.T) {
		c, f, _, scr := drawLoopClient(t)
		b0, b2 := f.mustStream(t, "b0", 0), f.mustStream(t, "b2", 0)
		rng := rand.New(rand.NewPCG(7, 1))
		n := len(scr.drawn())
		end := time.Now().Add(10 * time.Second)
		ticker := func(s *fakeStream, tick time.Duration, format string) chan struct{} {
			done := make(chan struct{})
			go func() {
				defer close(done)
				for i := 0; tick > 0 && time.Now().Before(end); i++ {
					s.data <- fmt.Appendf(nil, format, i) // a new count each time: every frame writes
					time.Sleep(tick)
				}
			}()
			return done
		}
		bg := ticker(b2, w.bgTick, "\r\x1b[K%d")
		fg := ticker(b0, w.focusTick, "\x1b7\x1b[4;1H%d\x1b8")
		type echo struct {
			at   time.Time
			mark string
		}
		var mu sync.Mutex
		var echoes []echo
		var pending sync.WaitGroup
		for {
			time.Sleep(w.keyMin + time.Duration(rng.Int64N(int64(w.keySpread)+1)))
			if !time.Now().Before(end) {
				break
			}
			synctest.Wait()
			send(t, c, "a")
			if w.noEcho {
				continue
			}
			mark := fmt.Sprintf("k%04d", r.keys)
			r.keys++
			first, second := "\r\x1b[K"+mark[:3], mark[3:]
			if w.sync {
				first, second = "\x1b[?2026h"+first, second+"\x1b[?2026l"
			}
			pending.Add(1)
			time.AfterFunc(w.rtt+time.Duration(rng.Int64N(int64(w.rttSpread)+1)), func() {
				defer pending.Done()
				if w.split > 0 {
					b0.data <- []byte(first)
					time.Sleep(w.split)
					b0.data <- []byte(second)
				} else {
					b0.data <- []byte(first + second)
				}
				mu.Lock()
				echoes = append(echoes, echo{time.Now(), mark})
				mu.Unlock()
			})
		}
		pending.Wait()
		<-bg
		<-fg
		settle(time.Second)
		got := scr.drawn()[n:]
		r.frames = len(got)
		var lastWrote time.Time
		for _, d := range got {
			if d.at.Sub(lastWrote) < frameGap {
				r.unpaced++
			}
			if len(d.wrote) > 0 {
				r.wrote++
				lastWrote = d.at
			}
		}
		for _, e := range echoes {
			i := slices.IndexFunc(got, func(d drawnFrame) bool {
				return !d.at.Before(e.at) && strings.HasPrefix(rowText(d.f, 0), e.mark)
			})
			if i < 0 { // the next echo replaced it before a frame showed it
				r.missed++
				continue
			}
			r.lat = append(r.lat, got[i].at.Sub(e.at))
		}
		slices.Sort(r.lat)
	})
	return r
}

// The bound on frames drawn without pacing, on synthetic workloads, each
// run as before echoes (echoWindow 0) and with them. Timings are off the
// millisecond grid where they would otherwise land output at the instant
// a frame is due. Before, no frame comes less than frameGap after one
// that wrote; with echoes, at most one per key does (echoState), so the
// frames grow by at most the keys. Each case adds its own check.
func TestPacingBound(t *testing.T) {
	const µs = time.Microsecond
	for _, tc := range []struct {
		name  string
		w     pacingLoad
		check func(t *testing.T, before, after pacingRun)
	}{{
		name: "spinner in the other pane every 30 ms, keys at random",
		w:    pacingLoad{bgTick: 30 * time.Millisecond, keyMin: 40 * time.Millisecond, keySpread: 200 * time.Millisecond, rtt: time.Millisecond, rttSpread: 2 * time.Millisecond},
		check: func(t *testing.T, before, after pacingRun) {
			if after.frames != before.frames || after.pct(100) != 0 {
				t.Error("want as many frames, every echo at once")
			}
		},
	}, {
		name: "flood in the other pane every 700 µs, keys at random",
		w:    pacingLoad{bgTick: 700 * µs, keyMin: 40 * time.Millisecond, keySpread: 200 * time.Millisecond, rtt: time.Millisecond, rttSpread: 2 * time.Millisecond},
		check: func(t *testing.T, before, after pacingRun) {
			if after.pct(100) != 0 {
				t.Error("want every echo at once")
			}
		},
	}, {
		name: "fast typing: keys 10-50 ms apart, round trip 45 ms, other pane every 10.3 ms",
		w:    pacingLoad{bgTick: 10300 * µs, keyMin: 10 * time.Millisecond, keySpread: 40 * time.Millisecond, rtt: 45 * time.Millisecond},
		check: func(t *testing.T, before, after pacingRun) {
			if after.pct(100) != 0 {
				t.Error("want every echo at once, with several keys owed")
			}
		},
	}, {
		name: "key held every 30 ms in a pane printing every 700 µs",
		w:    pacingLoad{focusTick: 700 * µs, keyMin: 30 * time.Millisecond, rtt: 2 * time.Millisecond},
		check: func(t *testing.T, before, after pacingRun) {
			if after.unpaced != 0 || after.frames != before.frames {
				t.Error("want the pacing before echoes: the pane's output is never an echo")
			}
		},
	}, {
		name: "synchronized echoes split 500 µs apart, keys every 40 ms, other pane every 10.3 ms",
		w:    pacingLoad{bgTick: 10300 * µs, keyMin: 40 * time.Millisecond, rtt: 2 * time.Millisecond, split: 500 * µs, sync: true},
		check: func(t *testing.T, before, after pacingRun) {
			if after.pct(100) != 0 {
				t.Error("want every update's end at once")
			}
		},
	}, {
		name: "spinner in the focused pane every 30.1 ms, keys at random",
		w:    pacingLoad{focusTick: 30100 * µs, keyMin: 40 * time.Millisecond, keySpread: 200 * time.Millisecond, rtt: time.Millisecond, rttSpread: 2 * time.Millisecond},
		check: func(t *testing.T, before, after pacingRun) {
			if after.pct(90) != 0 {
				t.Error("want echoes at once: one tick within the gap isn't printing continuously")
			}
		},
	}, {
		name: "spinner in the focused pane every 100.1 ms, keys at random",
		w:    pacingLoad{focusTick: 100100 * µs, keyMin: 40 * time.Millisecond, keySpread: 200 * time.Millisecond, rtt: time.Millisecond, rttSpread: 2 * time.Millisecond},
		check: func(t *testing.T, before, after pacingRun) {
			if after.pct(90) != 0 {
				t.Error("want echoes at once")
			}
		},
	}, {
		name: "focused pane printing every 5.1 ms, keys at random",
		w:    pacingLoad{focusTick: 5100 * µs, keyMin: 40 * time.Millisecond, keySpread: 200 * time.Millisecond, rtt: time.Millisecond, rttSpread: 2 * time.Millisecond},
		check: func(t *testing.T, before, after pacingRun) {
			if after.unpaced != 0 || after.frames != before.frames {
				t.Error("want the pacing before echoes: the pane prints continuously")
			}
		},
	}, {
		name: "focused pane printing every 700 µs, keys at random",
		w:    pacingLoad{focusTick: 700 * µs, keyMin: 40 * time.Millisecond, keySpread: 200 * time.Millisecond, rtt: time.Millisecond, rttSpread: 2 * time.Millisecond},
		check: func(t *testing.T, before, after pacingRun) {
			if after.unpaced != 0 || after.frames != before.frames {
				t.Error("want the pacing before echoes: the pane prints continuously")
			}
		},
	}, {
		name:  "typing every 5 ms, other pane every 10.3 ms",
		w:     pacingLoad{bgTick: 10300 * µs, keyMin: 5 * time.Millisecond, rtt: time.Millisecond, rttSpread: 2 * time.Millisecond},
		check: func(t *testing.T, before, after pacingRun) {},
	}, {
		name: "keys that print nothing, every 40 ms, other pane every 10.3 ms",
		w:    pacingLoad{bgTick: 10300 * µs, keyMin: 40 * time.Millisecond, noEcho: true},
		check: func(t *testing.T, before, after pacingRun) {
			if after.unpaced != 0 || after.frames != before.frames {
				t.Error("want the pacing before echoes")
			}
		},
	}} {
		t.Run(tc.name, func(t *testing.T) {
			var before pacingRun
			withEchoWindow(t, 0, func() { before = runPacingLoad(t, tc.w) })
			after := runPacingLoad(t, tc.w)
			t.Logf("%d keys; before: %v; after: %v", after.keys, before, after)
			if before.unpaced != 0 {
				t.Errorf("before echoes, %d frames unpaced", before.unpaced)
			}
			if after.unpaced > after.keys || after.frames > before.frames+after.keys {
				t.Errorf("more than one frame per key: %d keys, %d unpaced, %d frames (%d before)", after.keys, after.unpaced, after.frames, before.frames)
			}
			tc.check(t, before, after)
		})
	}
}

// One key, then the pane floods synchronized updates, each chunk ending
// one and beginning the next: none of it is an echo, so the flood is
// paced as any flood is.
func TestEchoSyncFloodPaced(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, _, scr := drawLoopClient(t)
		b0 := f.mustStream(t, "b0", 0)
		b0.data <- []byte("\x1b[?2026h")
		synctest.Wait()
		send(t, c, "a")
		n := len(scr.drawn())
		start := time.Now()
		for i := range 400 {
			b0.data <- fmt.Appendf(nil, "\r\x1b[K%d\x1b[?2026l\x1b[?2026h", i)
			time.Sleep(time.Millisecond)
		}
		end := time.Now()
		settle(2 * time.Second)
		got := scr.drawn()[n:]
		if max := int(end.Sub(start)/frameGap) + 2; len(got) > max {
			t.Errorf("%d frames over %v, want at most %d", len(got), end.Sub(start), max)
		}
		for i := 1; i < len(got); i++ {
			if gap := got[i].at.Sub(got[i-1].at); gap < frameGap {
				t.Errorf("frames %d and %d %v apart", i-1, i, gap)
			}
		}
	})
}

// Keys that print nothing bank at most echoOwedMax echoes: after ten,
// four outputs of the pane, each just after a frame for the other's,
// are drawn at once, and the next is paced.
func TestEchoOwedCapped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, _, scr := drawLoopClient(t)
		b0, b2 := f.mustStream(t, "b0", 0), f.mustStream(t, "b2", 0)
		for range 10 {
			send(t, c, "a")
		}
		for i := range echoOwedMax + 1 {
			settle(20 * time.Millisecond)
			b2.data <- fmt.Appendf(nil, "%d", i)
			settle(time.Millisecond)
			n := len(scr.drawn())
			at := time.Now()
			b0.data <- fmt.Appendf(nil, "%d", i)
			settle(10 * time.Millisecond)
			d := scr.drawn()
			want := time.Duration(0)
			if i == echoOwedMax {
				want = frameGap
			}
			if len(d) != n+1 || d[n].at.Sub(at) != want {
				t.Errorf("output %d: %d frames, the first %v after it, want one %v after", i, len(d)-n, d[len(d)-1].at.Sub(at), want)
			}
		}
	})
}

// An echo that changes nothing shown draws a frame that writes nothing;
// that frame doesn't count, so the echo stays owed and the next output
// is still drawn at once.
func TestEchoEmptyFrameKeepsOwed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, _, scr := drawLoopClient(t)
		b0, b2 := f.mustStream(t, "b0", 0), f.mustStream(t, "b2", 0)
		send(t, c, "a")
		n := len(scr.drawn())
		b0.data <- []byte("\x1b[?25h") // the cursor is shown already
		settle(10 * time.Millisecond)
		if d := scr.drawn(); len(d) != n+1 || len(d[n].wrote) != 0 {
			t.Fatalf("the empty echo: %d frames", len(d)-n)
		}
		b2.data <- []byte("tick")
		settle(time.Millisecond)
		n = len(scr.drawn())
		at := time.Now()
		b0.data <- []byte("a")
		synctest.Wait()
		if d := scr.drawn(); len(d) != n+1 || !d[n].at.Equal(at) {
			t.Errorf("the echo after an empty frame: %d frames", len(d)-n)
		}
	})
}

// Output after the window has run out is paced; just before, it isn't.
func TestEchoWindowRunsOut(t *testing.T) {
	for _, tc := range []struct {
		after time.Duration
		wait  time.Duration
	}{{echoWindow - 2*time.Millisecond, 0}, {echoWindow, frameGap}} {
		synctest.Test(t, func(t *testing.T) {
			c, f, _, scr := drawLoopClient(t)
			b0, b2 := f.mustStream(t, "b0", 0), f.mustStream(t, "b2", 0)
			send(t, c, "a")
			settle(tc.after - time.Millisecond)
			b2.data <- []byte("tick")
			settle(time.Millisecond)
			n := len(scr.drawn())
			at := time.Now()
			b0.data <- []byte("a")
			settle(time.Second)
			if d := scr.drawn(); len(d) != n+1 || d[n].at.Sub(at) != tc.wait {
				t.Errorf("output %v after the key: %d frames, want one %v after it", tc.after, len(d)-n, tc.wait)
			}
		})
	}
}

// In trace mode, a frame an echo draws before the pacing would have
// says echo=1; frames the pacing let through at once don't.
func TestTraceEchoFrame(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, buf, stop := traceLoopClient(t)
		b0, b2 := f.mustStream(t, "b0", 0), f.mustStream(t, "b2", 0)
		c.inputCh <- rawInput{data: []byte("a"), at: time.Now()}
		settle(time.Millisecond)
		b0.data <- []byte("a") // after a quiet spell: at once anyway
		settle(time.Second)
		c.inputCh <- rawInput{data: []byte("b"), at: time.Now()}
		settle(time.Millisecond)
		b2.data <- []byte("tick")
		settle(time.Millisecond)
		b0.data <- []byte("b") // just after the other pane's frame
		settle(time.Second)
		stop()
		c.tr.close()
		var echo []string
		for _, l := range parseTrace(t, buf.String()) {
			if l.kind == "frame" {
				echo = append(echo, l.fields["echo"])
			}
		}
		if want := []string{"", "", "", "1"}; !slices.Equal(echo[len(echo)-4:], want) {
			t.Errorf("frames' echo fields %q, want the last %q", echo, want)
		}
	})
}

// Typing into a pane whose own spinner ticks every 30 ms: an echo that
// comes just after a tick (and its frame) is drawn at once, since one
// output within the gap isn't printing continuously.
func TestEchoAfterOwnSpinnerTick(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, _, scr := drawLoopClient(t)
		b0 := f.mustStream(t, "b0", 0)
		for i := range 3 {
			b0.data <- fmt.Appendf(nil, "\x1b7\x1b[4;1H%d\x1b8", i) // the spinner's tick
			settle(time.Millisecond)
			send(t, c, "a")
			settle(time.Millisecond)
			n := len(scr.drawn())
			at := time.Now()
			b0.data <- []byte("a")
			synctest.Wait()
			if d := scr.drawn(); len(d) != n+1 || !d[n].at.Equal(at) {
				t.Errorf("echo %d, 2 ms after the tick: %d frames at once", i, len(d)-n)
			}
			settle(28 * time.Millisecond)
		}
	})
}

// In a tight bunch of echoes, the second is drawn at once and the third,
// with the pane now printing continuously, is paced.
func TestEchoBunch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, _, scr := drawLoopClient(t)
		b0 := f.mustStream(t, "b0", 0)
		send(t, c, "a", "b", "c")
		for i, want := range []time.Duration{0, 0, frameGap} {
			n := len(scr.drawn())
			at := time.Now()
			b0.data <- []byte{"abc"[i]}
			settle(3 * time.Millisecond)
			if i == 2 {
				settle(time.Second)
			}
			if d := scr.drawn(); len(d) != n+1 || d[n].at.Sub(at) != want {
				t.Errorf("echo %d: %d frames, want one %v after it", i, len(d)-n, want)
			}
		}
	})
}
