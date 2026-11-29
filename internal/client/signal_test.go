package client

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"go.mitchellh.com/libghostty"
	"golang.org/x/term"

	"github.com/RESPRiT/trex/internal/render"
	"github.com/RESPRiT/trex/internal/rex"
)

// signalled reports whether err is a *SignalError for sig.
func signalled(err error, sig os.Signal) bool {
	var se *SignalError
	return errors.As(err, &se) && se.Signal == sig
}

// sendSignal delivers sig as signal.Notify does: without blocking, into
// a channel with room for one.
func sendSignal(t *testing.T, sigs chan os.Signal, sig os.Signal) {
	t.Helper()
	select {
	case sigs <- sig:
	default:
		t.Errorf("%v not delivered: the signal channel is full", sig)
	}
}

// Each stop signal, while connected, ends the loop through quit: Attach
// would return a *SignalError for it, cleanup closes the overlay, the
// pane modes and the streams once, and leave sends one close frame.
func TestStopSignalConnected(t *testing.T) {
	for _, sig := range stopSignals {
		t.Run(sig.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, f, l := loopClient(t)
				sigs := make(chan os.Signal, 1)
				_, finished := startLoopSignals(t, c, nil, sigs)
				synctest.Wait()
				o, m := &fakeOverlay{}, &fakePaneMode{table: "test-mode"}
				onLoop(t, c, func() {
					c.setOverlay(o)
					c.setPaneMode("b0", m)
				})
				b0, b2 := f.mustStream(t, "b0", 0), f.mustStream(t, "b2", 0)

				sendSignal(t, sigs, sig)
				synctest.Wait()
				err, ended := finished()
				if !ended {
					t.Fatalf("the loop is still running after %v", sig)
				}
				if !signalled(err, sig) || !signalled(outcome(err), sig) {
					t.Errorf("loop returned %v, Attach would return %v; want a SignalError for %v", err, outcome(err), sig)
				}
				if o.closes != 1 || m.closes != 1 || c.overlay != nil || len(c.paneModes) != 0 {
					t.Errorf("overlay closed %d times, mode %d times; overlay %v, modes %v", o.closes, m.closes, c.overlay, c.paneModes)
				}
				if !b0.isClosed() || !b2.isClosed() || len(c.panes) != 0 {
					t.Errorf("streams closed: b0 %v, b2 %v; %d panes left", b0.isClosed(), b2.isClosed(), len(c.panes))
				}
				if closes, abandons := l.closed(); closes != 1 || abandons != 0 {
					t.Errorf("connection: %d close frames, %d abandons; want 1 close frame", closes, abandons)
				}
			})
		})
	}
}

// A signal that comes during setup, before the loop runs, waits in its
// channel and ends the loop as soon as it starts, before any frame.
func TestStopSignalDuringSetup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t)
		sigs := make(chan os.Signal, 1)
		sendSignal(t, sigs, syscall.SIGTERM)
		_, finished := startLoopSignals(t, c, nil, sigs)
		synctest.Wait()
		err, ended := finished()
		if !ended || !signalled(err, syscall.SIGTERM) {
			t.Fatalf("ended %v with %v, want a SignalError for SIGTERM", ended, err)
		}
		if n := len(c.r.(*fakeScreen).frames); n != 0 {
			t.Errorf("%d frames drawn", n)
		}
		if closes, _ := l.closed(); closes != 1 {
			t.Errorf("%d close frames", closes)
		}
	})
}

// While down, a signal ends the loop at once, whether the next attempt is
// waiting for its time or is out: no attempt starts after it, and one
// that is out is canceled and closes its own connection.
func TestStopSignalWhileDown(t *testing.T) {
	t.Run("waiting", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c, f, l := loopClient(t)
			f.setPlan(dialStep{err: errRefused})
			sigs := make(chan os.Signal, 1)
			_, finished := startLoopSignals(t, c, nil, sigs)
			synctest.Wait()
			l.drop() // up 0s: a strike, so the attempt waits 250ms
			synctest.Wait()
			t0 := time.Now()
			sendSignal(t, sigs, syscall.SIGTERM)
			synctest.Wait()
			err, ended := finished()
			if !ended || !signalled(err, syscall.SIGTERM) {
				t.Fatalf("ended %v with %v", ended, err)
			}
			if d := time.Since(t0); d != 0 {
				t.Errorf("exit took %v", d)
			}
			settle(time.Minute)
			f.mu.Lock()
			dials := len(f.dials)
			f.mu.Unlock()
			if dials != 0 || c.rc.retry != nil {
				t.Errorf("%d dials, retry %v: the waiting attempt wasn't stopped", dials, c.rc.retry)
			}
			if closes, _ := l.closed(); closes != 0 {
				t.Errorf("the dropped connection got %d close frames", closes)
			}
		})
	})
	t.Run("attempt out", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c, f, l := loopClient(t)
			f.setPlan(dialStep{hangAttach: true})
			hold := make(chan struct{})
			f.closeBlock = hold // the attempt's connection closes only when let
			sigs := make(chan os.Signal, 1)
			_, finished := startLoopSignals(t, c, nil, sigs)
			synctest.Wait()
			l.drop()
			settle(time.Second) // the attempt waits on session.attach
			if !c.rc.attempting {
				t.Fatal("no attempt out")
			}
			t0 := time.Now()
			sendSignal(t, sigs, syscall.SIGINT)
			synctest.Wait()
			time.AfterFunc(300*time.Millisecond, func() { close(hold) })
			err, ended := finished() // leave waits for the attempt to close
			if !ended || !signalled(err, syscall.SIGINT) {
				t.Fatalf("ended %v with %v", ended, err)
			}
			if d := time.Since(t0); d != 300*time.Millisecond {
				t.Errorf("exit took %v, want 300ms: leave didn't wait for the attempt", d)
			}
			select {
			case <-c.rc.attemptDone:
			default:
				t.Error("the attempt goroutine hasn't finished")
			}
			if closes, _ := f.newest().closed(); closes != 1 {
				t.Errorf("the attempt's connection got %d close frames", closes)
			}
		})
	})
}

// A signal with a prompt and a real copy mode open closes each once: the
// prompt is cancelled, and the copy's terminal and render state freed.
func TestStopSignalPromptAndCopyMode(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fr := countFrees(t)
		c, f, l := loopClient(t)
		addDrawer(t, c)
		sigs := make(chan os.Signal, 1)
		_, finished := startLoopSignals(t, c, nil, sigs)
		synctest.Wait()

		src, err := libghostty.NewTerminal(libghostty.WithSize(20, 5), libghostty.WithMaxScrollbackBytes(1<<20))
		if err != nil {
			t.Fatal(err)
		}
		defer src.Close()
		for i := range 12 {
			fmt.Fprintf(src, "line %03d\r\n", i)
		}
		snap, err := src.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		f.mustStream(t, "b0", 0).data <- append(snap, fmt.Sprintf(resizeMsg, 20, 5)...)
		synctest.Wait()

		var m *copyMode
		cancels := 0
		onLoop(t, c, func() {
			press(c, "ctrl+b", "[")
			m, _ = c.paneModes["b0"].(*copyMode)
			c.OpenPrompt(PromptOptions{Cancel: func(*Client) { cancels++ }})
		})
		if m == nil {
			t.Fatal("copy mode didn't open")
		}

		sendSignal(t, sigs, syscall.SIGTERM)
		synctest.Wait()
		if err, ended := finished(); !ended || !signalled(err, syscall.SIGTERM) {
			t.Fatalf("ended %v with %v", ended, err)
		}
		if cancels != 1 || c.overlay != nil {
			t.Errorf("prompt cancelled %d times, overlay %v", cancels, c.overlay)
		}
		if tf, rf := fr.freed(m); tf != 1 || rf != 1 || len(c.paneModes) != 0 {
			t.Errorf("copy mode freed its terminal %d and render state %d times; modes %v", tf, rf, c.paneModes)
		}
		if closes, _ := l.closed(); closes != 1 {
			t.Errorf("%d close frames", closes)
		}
	})
}

// failScreen is an outer terminal that has gone away: every write fails.
// beforeFail, if set, runs first in each Draw.
// err, if set, is what Draw and Send return instead of EIO.
type failScreen struct {
	draws      int
	sends      int
	beforeFail func()
	err        error
}

func (s *failScreen) Draw(*render.Frame) error {
	s.draws++
	if s.beforeFail != nil {
		s.beforeFail()
	}
	if s.err != nil {
		return s.err
	}
	return syscall.EIO
}
func (s *failScreen) Invalidate() {}
func (s *failScreen) Send([]byte) error {
	s.sends++
	if s.err != nil {
		return s.err
	}
	return syscall.EIO
}

// A SIGHUP when the terminal is gone ends the loop without drawing into
// it, alone or together with stdin's EOF: one exit, which Attach reports
// as a detach or a SIGHUP (both "[detached]"), cleanup once, one close
// frame.
func TestStopSignalHangup(t *testing.T) {
	for _, eof := range []bool{false, true} {
		t.Run(fmt.Sprintf("eof=%v", eof), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, _, l := loopClient(t)
				scr := &failScreen{}
				c.r = scr
				c.lastFrame = time.Now() // as if a frame was just drawn: the next waits frameGap
				sigs := make(chan os.Signal, 1)
				_, finished := startLoopSignals(t, c, nil, sigs)
				synctest.Wait()
				o := &fakeOverlay{}
				onLoop(t, c, func() { c.setOverlay(o) })
				if eof {
					c.inputCh <- uv.KeyPressEvent{Code: -1}
				}
				sendSignal(t, sigs, syscall.SIGHUP)
				synctest.Wait()
				err, ended := finished()
				if !ended {
					t.Fatal("the loop is still running")
				}
				if out := outcome(err); !signalled(out, syscall.SIGHUP) && !(eof && out == nil) {
					t.Errorf("Attach would return %v", out)
				}
				if scr.draws != 0 || o.closes != 1 {
					t.Errorf("%d draws, overlay closed %d times", scr.draws, o.closes)
				}
				if closes, _ := l.closed(); closes != 1 {
					t.Errorf("%d close frames", closes)
				}
			})
		})
	}
}

// A frame that fails because the terminal has gone (EIO) ends the loop
// as a detach, at once and once, whether or not a SIGHUP is pending.
// Any other draw error is still the loop's error.
func TestDrawTerminalGone(t *testing.T) {
	for _, tc := range []struct {
		name    string
		pending bool
		err     error
	}{
		{"EIO", false, syscall.EIO},
		{"EIO with SIGHUP pending", true, syscall.EIO},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, _, l := loopClient(t)
				sigs := make(chan os.Signal, 1)
				scr := &failScreen{}
				if tc.pending {
					scr.beforeFail = func() { sigs <- syscall.SIGHUP }
				}
				c.r = scr
				c.lastFrame = time.Now() // as if a frame was just drawn: the next waits frameGap
				_, finished := startLoopSignals(t, c, nil, sigs)
				synctest.Wait()
				o := &fakeOverlay{}
				onLoop(t, c, func() { c.setOverlay(o) })
				settle(time.Second)
				err, ended := finished()
				if !ended || err != errDetached || outcome(err) != nil {
					t.Errorf("ended %v with %v; want a detach", ended, err)
				}
				if scr.draws != 1 || o.closes != 1 {
					t.Errorf("%d draws, overlay closed %d times", scr.draws, o.closes)
				}
				if closes, _ := l.closed(); closes != 1 {
					t.Errorf("%d close frames", closes)
				}
			})
		})
	}
	for _, err := range []error{syscall.ENXIO, syscall.EPIPE, fmt.Errorf("write /dev/stdout: %w", syscall.EIO)} {
		if !terminalGone(err) {
			t.Errorf("terminalGone(%v) = false", err)
		}
	}
	if terminalGone(syscall.ENOSPC) || terminalGone(errors.New("frame")) {
		t.Error("terminalGone takes any error")
	}
}

// eventLog records what happened, in order, from any goroutine.
type eventLog struct {
	mu sync.Mutex
	ev []string
	at map[string]time.Time // when each event first happened
}

func (l *eventLog) add(e string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ev = append(l.ev, e)
	if l.at == nil {
		l.at = map[string]time.Time{}
	}
	if _, ok := l.at[e]; !ok {
		l.at[e] = time.Now()
	}
}

// only returns the events among want, in order.
func (l *eventLog) only(want ...string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var got []string
	for _, e := range l.ev {
		if slices.Contains(want, e) {
			got = append(got, e)
		}
	}
	return got
}

func (l *eventLog) when(e string) (time.Time, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	at, ok := l.at[e]
	return at, ok
}

// fakeSignals stands in for os/signal (the signals seam). send delivers a
// signal as the OS would: to each channel watching it, or else by its
// default action, which it records instead.
type fakeSignals struct {
	mu        sync.Mutex
	log       *eventLog
	ignored   map[os.Signal]bool
	chans     map[os.Signal][]chan<- os.Signal
	stopChans map[chan<- os.Signal]bool // channels given a stop signal
	resets    []os.Signal
	resetAll  bool // Reset was called with no signals
	defaulted []os.Signal
}

func installFakeSignals(t *testing.T, log *eventLog) *fakeSignals {
	f := &fakeSignals{log: log, ignored: map[os.Signal]bool{}, chans: map[os.Signal][]chan<- os.Signal{}, stopChans: map[chan<- os.Signal]bool{}}
	old := signals
	signals = sigOS{Ignored: f.isIgnored, Notify: f.notify, Reset: f.reset, Stop: f.stop}
	t.Cleanup(func() { signals = old })
	return f
}

func (f *fakeSignals) isIgnored(sig os.Signal) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ignored[sig]
}

func (f *fakeSignals) notify(ch chan<- os.Signal, sigs ...os.Signal) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(sigs) == 0 {
		panic("Notify with no signals takes them all")
	}
	for _, sig := range sigs {
		f.chans[sig] = append(f.chans[sig], ch)
		if slices.Contains(stopSignals, sig) {
			f.stopChans[ch] = true
		}
	}
}

func (f *fakeSignals) reset(sigs ...os.Signal) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(sigs) == 0 {
		f.resetAll = true
		f.chans = map[os.Signal][]chan<- os.Signal{}
	}
	for _, sig := range sigs {
		delete(f.chans, sig)
		f.resets = append(f.resets, sig)
	}
}

func (f *fakeSignals) stop(ch chan<- os.Signal) {
	f.mu.Lock()
	for sig, cs := range f.chans {
		f.chans[sig] = slices.DeleteFunc(cs, func(c chan<- os.Signal) bool { return c == ch })
	}
	unwatch := f.stopChans[ch]
	f.mu.Unlock()
	if unwatch {
		f.log.add("unwatch")
	}
}

func (f *fakeSignals) send(sig os.Signal) (caught bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cs := f.chans[sig]
	if len(cs) == 0 {
		f.defaulted = append(f.defaulted, sig)
		return false
	}
	for _, c := range cs {
		select {
		case c <- sig:
		default:
		}
	}
	return true
}

// testStatus is the exit status tests give for a signal: easy to tell
// apart from any real one.
func testStatus(sig os.Signal) int { return 200 + int(sig.(syscall.Signal)) }

// The watch passes the first signal on and then gives SIGTERM and SIGINT
// their default action back, so a second one ends the process. SIGHUP
// stays caught, and a further one is swallowed, whatever came first: a
// hangup comes twice under an interactive shell.
func TestStopWatchSecondSignal(t *testing.T) {
	hup, term, intr := syscall.SIGHUP, syscall.SIGTERM, syscall.SIGINT
	for _, tc := range []struct {
		first, second os.Signal
		kills         bool
	}{
		{hup, hup, false},
		{term, hup, false},
		{intr, hup, false},
		{hup, term, true},
		{hup, intr, true},
		{term, term, true},
		{intr, intr, true},
		{term, intr, true},
	} {
		t.Run(fmt.Sprintf("%v then %v", tc.first, tc.second), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				fs := installFakeSignals(t, nil)
				w := watchStop(testStatus)
				defer w.unwatch()
				if !fs.send(tc.first) {
					t.Fatalf("%v not watched", tc.first)
				}
				synctest.Wait()
				select {
				case sig := <-w.C:
					if sig != tc.first {
						t.Errorf("passed on %v", sig)
					}
				default:
					t.Fatal("the signal wasn't passed on")
				}
				if !slices.Equal(fs.resets, killSignals) {
					t.Errorf("reset %v, want %v", fs.resets, killSignals)
				}
				if caught := fs.send(tc.second); caught == tc.kills {
					t.Errorf("second signal %v caught %v, want %v", tc.second, caught, !tc.kills)
				}
				synctest.Wait()
				if len(w.C) != 0 {
					t.Errorf("the second signal was passed on too")
				}
			})
		})
	}
}

// A stop signal ignored when trex started (nohup) is neither watched nor
// reset, so it stays ignored; the others are watched.
func TestStopWatchIgnored(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fs := installFakeSignals(t, nil)
		fs.ignored[syscall.SIGHUP] = true
		w := watchStop(testStatus)
		if len(fs.chans[syscall.SIGHUP]) != 0 {
			t.Error("an ignored SIGHUP is watched")
		}
		fs.send(syscall.SIGTERM)
		synctest.Wait()
		if len(w.C) != 1 || !slices.Equal(fs.resets, killSignals) {
			t.Errorf("%d signals passed on; reset %v", len(w.C), fs.resets)
		}
		w.unwatch()

		// With SIGTERM and SIGINT ignored, nothing is reset: Reset with
		// no signals would reset them all.
		fs = installFakeSignals(t, nil)
		fs.ignored[syscall.SIGTERM], fs.ignored[syscall.SIGINT] = true, true
		w = watchStop(testStatus)
		for _, sig := range killSignals {
			if len(fs.chans[sig]) != 0 {
				t.Errorf("an ignored %v is watched", sig)
			}
		}
		fs.send(syscall.SIGHUP)
		synctest.Wait()
		if len(w.C) != 1 || len(fs.resets) != 0 || fs.resetAll {
			t.Errorf("%d signals passed on; reset %v, all %v", len(w.C), fs.resets, fs.resetAll)
		}
		w.unwatch()
	})
}

// If trex is still attached stopDeadline after a signal, the watch
// restores the terminal's mode and exits with the signal's status, once.
// After unwatch it never does.
func TestStopWatchDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		installFakeSignals(t, nil)
		log := &eventLog{}
		old := exitProcess
		t.Cleanup(func() { exitProcess = old })
		exitProcess = func(code int) { log.add(fmt.Sprintf("exit %d", code)) }

		w := watchStop(testStatus)
		w.lock()
		w.restore = func() { log.add("restore") }
		w.unlock()
		t0 := time.Now()
		w.sigs <- syscall.SIGINT
		settle(time.Minute)
		if got := log.only("restore", "exit 202"); !slices.Equal(got, []string{"restore", "exit 202"}) {
			t.Errorf("events %v", got)
		}
		if at, _ := log.when("exit 202"); at.Sub(t0) != stopDeadline {
			t.Errorf("exited after %v, want %v", at.Sub(t0), stopDeadline)
		}
		w.unwatch()

		// After a SIGHUP, a second one doesn't stop the deadline: exit
		// with SIGHUP's status stopDeadline after the first.
		log = &eventLog{}
		w = watchStop(testStatus)
		w.lock()
		w.restore = func() { log.add("restore") }
		w.unlock()
		t0 = time.Now()
		w.sigs <- syscall.SIGHUP
		settle(time.Second)
		w.sigs <- syscall.SIGHUP
		settle(time.Minute)
		if got := log.only("restore", "exit 201"); !slices.Equal(got, []string{"restore", "exit 201"}) {
			t.Errorf("after SIGHUP: events %v", got)
		}
		if at, _ := log.when("exit 201"); at.Sub(t0) != stopDeadline {
			t.Errorf("after SIGHUP: exited after %v, want %v", at.Sub(t0), stopDeadline)
		}
		w.unwatch()

		// Unwatched before the deadline: no exit.
		log = &eventLog{}
		w = watchStop(testStatus)
		w.sigs <- syscall.SIGTERM
		settle(time.Second)
		w.unwatch()
		settle(time.Minute)
		if got := log.only("restore", "exit 215"); len(got) != 0 {
			t.Errorf("after unwatch: %v", got)
		}
	})
}

// fakeTerm is the outer terminal for attach tests. Draw and Leave block
// while drawHold and leaveHold are open, like a terminal that stopped
// reading.
type fakeTerm struct {
	log       *eventLog
	drawHold  chan struct{}
	leaveHold chan struct{}
	drawErr   error // what Draw returns
	drawPanic bool  // Draw panics, as a bug in the loop would
	sent      [][]byte
}

func (s *fakeTerm) Enter() error { return nil }
func (s *fakeTerm) Leave() error {
	s.log.add("terminal leave")
	if s.leaveHold != nil {
		<-s.leaveHold
	}
	return nil
}
func (s *fakeTerm) Draw(*render.Frame) error {
	s.log.add("draw")
	if s.drawPanic {
		panic("draw")
	}
	if s.drawHold != nil {
		<-s.drawHold
	}
	return s.drawErr
}
func (s *fakeTerm) Invalidate() {}
func (s *fakeTerm) Send(seq []byte) error {
	s.log.add("send")
	s.sent = append(s.sent, seq)
	return nil
}

// attachEnv runs attach itself, in a synctest bubble, over a fakeRex
// link, with every seam faked: no terminal, no real signals, no exit.
type attachEnv struct {
	t     *testing.T
	log   *eventLog
	sigs  *fakeSignals
	term  *fakeTerm
	f     *fakeRex
	l     *fakeLink
	null  *os.File
	gates []func() // releases every gate
	opts  Options  // attach's, with SignalStatus set by start
}

func newAttachEnv(t *testing.T, setup ...func(*fakeRex)) *attachEnv {
	t.Helper()
	e := &attachEnv{t: t, log: &eventLog{}}
	e.sigs = installFakeSignals(t, e.log)
	e.term = &fakeTerm{log: e.log}
	oldRaw, oldRestore, oldTerm, oldInput, oldExit := makeRaw, restoreTerm, newTerminal, inputOf, exitProcess
	t.Cleanup(func() {
		makeRaw, restoreTerm, newTerminal, inputOf, exitProcess = oldRaw, oldRestore, oldTerm, oldInput, oldExit
	})
	makeRaw = func(int) (*term.State, error) { e.log.add("raw"); return &term.State{}, nil }
	restoreTerm = func(int, *term.State) error { e.log.add("restore"); return nil }
	newTerminal = func(*os.File, bool, bool) terminal { return e.term }
	pr, pw := io.Pipe()
	t.Cleanup(func() { pw.Close() }) // ends the input reader
	inputOf = func(*os.File) io.Reader { return pr }
	exitProcess = func(code int) { e.log.add(fmt.Sprintf("exit %d", code)) }
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { null.Close() })
	e.null = null

	e.f = newFakeRex(t, nil)
	for _, s := range setup {
		s(e.f)
	}
	e.f.start()
	e.f.mu.Lock()
	e.l = e.f.newLink(false, "me")
	e.f.mu.Unlock()
	return e
}

// gate returns a channel that holds whatever waits on it until release,
// which the test's cleanup also calls, so a failing test never leaves a
// goroutine blocked on it.
func (e *attachEnv) gate() (hold chan struct{}, release func()) {
	hold = make(chan struct{})
	release = sync.OnceFunc(func() { close(hold) })
	e.gates = append(e.gates, release)
	return hold, release
}

// start runs attach and returns where its result goes. The test's
// cleanup releases every gate and waits for attach to return, before the
// seams are put back.
func (e *attachEnv) start() <-chan error {
	done := make(chan error, 1)
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		defer func() {
			if r := recover(); r != nil {
				done <- fmt.Errorf("panic: %v", r)
			}
		}()
		opts := e.opts
		opts.SignalStatus = testStatus
		done <- attach(e.l, "", "sess", e.null, e.null, opts)
	}()
	e.t.Cleanup(func() {
		for _, release := range e.gates {
			release()
		}
		select {
		case <-returned:
		case <-time.After(time.Hour):
			e.t.Error("attach still running at the end of the test")
		}
	})
	return done
}

// wait returns attach's result, failing the test if it doesn't come
// within a minute.
func wait(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(time.Minute):
		t.Fatal("attach didn't return within a minute")
		return nil
	}
}

// fourPanes gives window w0 four panes, b0, b2, b3 and b4.
func fourPanes(f *fakeRex) {
	w := &f.layout.Windows[0]
	w.Layers[0].Layout = &rex.Node{Split: &rex.Split{Direction: "horizontal", Ratio: 0.5,
		Before: rex.Node{Split: &rex.Split{Direction: "vertical", Ratio: 0.5, Before: rex.Node{BlockID: "b0"}, After: rex.Node{BlockID: "b2"}}},
		After:  rex.Node{Split: &rex.Split{Direction: "vertical", Ratio: 0.5, Before: rex.Node{BlockID: "b3"}, After: rex.Node{BlockID: "b4"}}}}}
	w.Layers[0].Blocks = []rex.Block{{BlockID: "b0"}, {BlockID: "b2"}, {BlockID: "b3"}, {BlockID: "b4"}}
}

// Attach watches from the start: a signal before session.attach is
// answered waits for the loop. Leaving, it restores the terminal first,
// then says goodbye (each stream, then the connection, one normal close
// each), and stops watching last.
func TestAttachExitOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newAttachEnv(t)
		e.f.onStreamClose = func() { e.log.add("close stream") }
		e.l.onClose = func() { e.log.add("close link") }
		done := e.start()
		settle(time.Second)
		if !e.sigs.send(syscall.SIGTERM) {
			t.Fatal("SIGTERM not watched")
		}
		if err := wait(t, done); !signalled(err, syscall.SIGTERM) {
			t.Errorf("attach = %v", err)
		}
		want := []string{"terminal leave", "restore", "close stream", "close stream", "close link", "unwatch"}
		if got := e.log.only(want...); !slices.Equal(got, want) {
			t.Errorf("exit steps %v, want %v", got, want)
		}
		for _, b := range []string{"b0", "b2"} {
			if n := e.f.mustStream(t, b, 0).closeCount(); n != 1 {
				t.Errorf("%s closed %d times", b, n)
			}
		}
		if closes, abandons := e.l.closed(); closes != 1 || abandons != 0 {
			t.Errorf("connection: %d close frames, %d abandons", closes, abandons)
		}
		if got := e.log.only("exit 215"); len(got) != 0 {
			t.Errorf("forced exit: %v", got)
		}

		// Watched before session.attach: a server that doesn't answer it
		// gets stopDeadline, and then trex exits, with no terminal to
		// restore yet.
		e = newAttachEnv(t)
		e.l.hang["session.attach"] = true
		done = e.start()
		synctest.Wait()
		t0 := time.Now()
		if !e.sigs.send(syscall.SIGHUP) {
			t.Error("SIGHUP not watched during session.attach")
		}
		if err := wait(t, done); err == nil || errors.Is(err, ErrExited) {
			t.Errorf("attach = %v, want session.attach's error", err)
		}
		if got := e.log.only("restore", "exit 201"); !slices.Equal(got, []string{"exit 201"}) {
			t.Errorf("events %v, want exit 201 alone", got)
		}
		if at, _ := e.log.when("exit 201"); at.Sub(t0) != stopDeadline {
			t.Errorf("exited after %v, want %v", at.Sub(t0), stopDeadline)
		}
	})
}

// With a server that answers no close, exit still takes leaveTimeout at
// most: the terminal is restored before any close is waited on, every
// stream's close starts at once, and the connection's after streamGrace.
func TestAttachWedgedServer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newAttachEnv(t, fourPanes)
		hold, release := e.gate()
		var mu sync.Mutex
		var starts []time.Time // when each stream's close started
		e.f.streamHold = hold
		e.f.onStreamClose = func() {
			mu.Lock()
			starts = append(starts, time.Now())
			mu.Unlock()
			e.log.add("close stream")
		}
		e.l.closeBlock = hold
		e.l.onClose = func() { e.log.add("close link") }
		done := e.start()
		settle(time.Second)
		t0 := time.Now()
		e.sigs.send(syscall.SIGTERM)
		synctest.Wait()
		mu.Lock()
		if len(starts) != 4 || slices.ContainsFunc(starts, func(at time.Time) bool { return at != t0 }) {
			t.Errorf("stream closes started at %v; want all four at the signal, %v", starts, t0)
		}
		mu.Unlock()
		err := wait(t, done)
		if !signalled(err, syscall.SIGTERM) {
			t.Errorf("attach = %v", err)
		}
		if d := time.Since(t0); d != leaveTimeout {
			t.Errorf("exit took %v, want %v", d, leaveTimeout)
		}
		want := []string{"restore", "close stream", "close stream", "close stream", "close stream", "close link"}
		if got := e.log.only("restore", "close stream", "close link"); !slices.Equal(got, want) {
			t.Errorf("exit steps %v, want %v", got, want)
		}
		if at, _ := e.log.when("close stream"); at != t0 {
			t.Errorf("streams closed from %v", at.Sub(t0))
		}
		if at, _ := e.log.when("close link"); at.Sub(t0) != streamGrace {
			t.Errorf("connection closed from %v, want %v", at.Sub(t0), streamGrace)
		}
		release()
		synctest.Wait()
		for _, b := range []string{"b0", "b2", "b3", "b4"} {
			if n := e.f.mustStream(t, b, 0).closeCount(); n != 1 {
				t.Errorf("%s closed %d times", b, n)
			}
		}
		if closes, _ := e.l.closed(); closes != 1 {
			t.Errorf("%d close frames", closes)
		}
	})
}

// A loop stuck writing a frame (or Attach stuck writing the terminal's
// restore sequences) can't take the signal: stopDeadline after it, the
// watch restores the terminal's mode and exits with its status.
func TestAttachStuckDeadline(t *testing.T) {
	for _, stuck := range []string{"draw", "leave"} {
		t.Run(stuck, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newAttachEnv(t)
				hold, release := e.gate()
				if stuck == "draw" {
					e.term.drawHold = hold
				} else {
					e.term.leaveHold = hold
				}
				done := e.start()
				settle(time.Second) // the first frame is drawn (or stuck)
				t0 := time.Now()
				e.sigs.send(syscall.SIGTERM)
				settle(time.Minute)
				if got := e.log.only("restore", "exit 215"); !slices.Equal(got, []string{"restore", "exit 215"}) {
					t.Errorf("events %v, want the mode restored and then exit 215", got)
				}
				if at, _ := e.log.when("exit 215"); at.Sub(t0) != stopDeadline {
					t.Errorf("exited after %v, want %v", at.Sub(t0), stopDeadline)
				}
				select {
				case err := <-done:
					t.Errorf("attach returned %v while stuck", err)
				default:
				}
				release() // the exit seam returned: let attach finish
				if err := wait(t, done); !signalled(err, syscall.SIGTERM) {
					t.Errorf("attach = %v", err)
				}
				if got := e.log.only("exit 215"); len(got) != 1 {
					t.Errorf("exits %v", got)
				}
			})
		})
	}
}

// The real watch: once unwatched, a SIGHUP no longer reaches it. A
// second channel watches SIGHUP throughout, so the signal can't end the
// test binary.
func TestRealStopWatch(t *testing.T) {
	old := exitProcess
	t.Cleanup(func() { exitProcess = old })
	exitProcess = func(code int) { t.Errorf("forced exit %d", code) }
	safety := make(chan os.Signal, 1)
	signal.Notify(safety, syscall.SIGHUP)
	defer signal.Stop(safety)

	hup := func() {
		t.Helper()
		if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
			t.Fatal(err)
		}
		select {
		case <-safety:
		case <-time.After(10 * time.Second):
			t.Fatal("SIGHUP not delivered within 10s")
		}
	}

	w := watchStop(testStatus)
	w.unwatch()
	hup()
	select {
	case sig := <-w.C:
		t.Errorf("%v reached the watch after unwatch", sig)
	default:
	}

	// While watching, a second SIGHUP is caught too: it neither reaches
	// the loop nor kills the process (which the safety net couldn't stop
	// had the first reset SIGHUP: Reset removes every handler). Unwatched
	// well within stopDeadline.
	w = watchStop(testStatus)
	defer w.unwatch()
	hup()
	select {
	case <-w.C:
	case <-time.After(10 * time.Second):
		t.Fatal("the first SIGHUP didn't reach the watch")
	}
	hup()
	select {
	case sig := <-w.C:
		t.Errorf("a second %v reached the watch", sig)
	default:
	}
}

// expire does nothing once unwatch has run. While it runs, unwatch waits:
// it doesn't return while a forced exit is under way.
func TestStopWatchExpire(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		installFakeSignals(t, nil)
		log := &eventLog{}
		old := exitProcess
		t.Cleanup(func() { exitProcess = old })
		exitProcess = func(code int) { log.add(fmt.Sprintf("exit %d", code)) }
		setRestore := func(w *stopWatch) {
			w.lock()
			w.restore = func() { log.add("restore") }
			w.unlock()
		}

		w := watchStop(testStatus)
		setRestore(w)
		w.unwatch()
		w.expire(syscall.SIGTERM)
		if got := log.only("restore", "exit 215"); len(got) != 0 {
			t.Errorf("expire after unwatch: %v", got)
		}

		hold := make(chan struct{})
		release := sync.OnceFunc(func() { close(hold) })
		t.Cleanup(release)
		exitProcess = func(code int) {
			log.add(fmt.Sprintf("exit %d", code))
			<-hold // the process is exiting
		}
		w = watchStop(testStatus)
		setRestore(w)
		expired, unwatched := make(chan struct{}), make(chan struct{})
		go func() { w.expire(syscall.SIGTERM); close(expired) }()
		synctest.Wait()
		go func() { w.unwatch(); close(unwatched) }()
		synctest.Wait()
		select {
		case <-unwatched:
			t.Error("unwatch returned during a forced exit")
		default:
		}
		if got := log.only("restore", "exit 215"); !slices.Equal(got, []string{"restore", "exit 215"}) {
			t.Errorf("events %v", got)
		}
		release()
		synctest.Wait()
		select {
		case <-unwatched:
		default:
			t.Error("unwatch didn't return after the exit")
		}
		<-expired
	})
}

// A draw error that doesn't mean the terminal is gone is the loop's
// error: Attach returns it, not a detach, and logs it once.
func TestDrawError(t *testing.T) {
	for _, drawErr := range []error{syscall.EINVAL, errors.New("frame broke")} {
		t.Run(drawErr.Error(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, _, _ := loopClient(t)
				c.r = &failScreen{err: drawErr}
				_, finished := startLoopSignals(t, c, nil, make(chan os.Signal, 1))
				settle(time.Second)
				err, ended := finished()
				if !ended || err != drawErr || outcome(err) != drawErr {
					t.Errorf("ended %v with %v (Attach: %v), want %v", ended, err, outcome(err), drawErr)
				}

				logs := captureLog(t)
				e := newAttachEnv(t)
				e.term.drawErr = drawErr
				if err := wait(t, e.start()); err != drawErr {
					t.Errorf("attach = %v, want %v", err, drawErr)
				}
				if got := logs.matching("attach: " + drawErr.Error()); len(got) != 1 {
					t.Errorf("logged %q, want it once", got)
				}
			})
		})
	}
}

// A deadline that comes while Attach is making the terminal raw waits
// for the restore to be in place: the mode is restored before the exit.
func TestAttachRawDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newAttachEnv(t)
		var t0 time.Time
		makeRaw = func(int) (*term.State, error) {
			t0 = time.Now()
			e.sigs.send(syscall.SIGTERM) // a signal before raw mode...
			synctest.Wait()
			e.log.add("raw")
			time.Sleep(stopDeadline + time.Millisecond) // ...whose deadline comes once raw
			return &term.State{}, nil
		}
		done := e.start()
		if err := wait(t, done); !signalled(err, syscall.SIGTERM) {
			t.Errorf("attach = %v", err)
		}
		// Attach's own restore may come before the exit too, once the
		// deadline has let it go on: what matters is a restore first.
		got := e.log.only("raw", "restore", "exit 215")
		if exit := slices.Index(got, "exit 215"); len(got) < 3 || got[0] != "raw" || got[1] != "restore" || exit < 0 {
			t.Errorf("events %v, want raw, then restore, before exit 215", got)
		}
		if at, _ := e.log.when("exit 215"); at.Sub(t0) != stopDeadline+time.Millisecond {
			t.Errorf("exited %v after the signal, want %v", at.Sub(t0), stopDeadline+time.Millisecond)
		}
	})
}

// A hangup under an interactive shell comes twice; a SIGHUP after a
// SIGTERM too is no reason to die: either way the second, arriving while
// Attach is leaving, is swallowed, and Attach says goodbye (each stream
// and the connection closed once) and returns the first signal.
func TestAttachRepeatedHangup(t *testing.T) {
	for _, first := range []os.Signal{syscall.SIGHUP, syscall.SIGTERM} {
		t.Run(first.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newAttachEnv(t)
				hold, release := e.gate()
				e.l.closeBlock = hold // leave is still under way when the second comes
				done := e.start()
				settle(time.Second)
				if !e.sigs.send(first) {
					t.Fatalf("%v not watched", first)
				}
				synctest.Wait()
				if !e.sigs.send(syscall.SIGHUP) {
					t.Error("the second SIGHUP took its default action")
				}
				release()
				if err := wait(t, done); !signalled(err, first) {
					t.Errorf("attach = %v, want a SignalError for %v", err, first)
				}
				for _, b := range []string{"b0", "b2"} {
					if n := e.f.mustStream(t, b, 0).closeCount(); n != 1 {
						t.Errorf("%s closed %d times", b, n)
					}
				}
				if closes, abandons := e.l.closed(); closes != 1 || abandons != 0 {
					t.Errorf("connection: %d close frames, %d abandons", closes, abandons)
				}
				if got := e.log.only(fmt.Sprintf("exit %d", testStatus(first))); len(got) != 0 || len(e.sigs.defaulted) != 0 {
					t.Errorf("forced exit %v; default actions %v", got, e.sigs.defaulted)
				}
			})
		})
	}
}
