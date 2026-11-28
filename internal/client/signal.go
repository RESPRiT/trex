package client

import (
	"errors"
	"log"
	"os"
	"slices"
	"syscall"
	"time"

	"golang.org/x/term"
)

// stopSignals end the client (SignalError). SIGINT arrives only from
// outside: in raw mode, ctrl+c is a key. SIGQUIT is left alone, so its
// goroutine dump still works.
var stopSignals = []os.Signal{syscall.SIGHUP, syscall.SIGTERM, syscall.SIGINT}

// stopDeadline is how long trex may take to end after a stop signal
// before it restores the terminal's mode and exits by itself: the loop
// may be stuck writing to a terminal that stopped reading. A variable so
// tests can name it.
var stopDeadline = 2 * time.Second

// stopWatch turns the stop signals into the loop's C. Its goroutine
// passes the first one on, then gives SIGTERM and SIGINT back their
// default action, so that a second one, sent because trex is stuck, ends
// the process at once, and then, if trex is still attached after
// stopDeadline, exits by itself (expire). A signal ignored when trex
// started (nohup) stays ignored.
//
// SIGHUP stays caught until unwatch, and any further one is swallowed:
// a hangup comes twice when trex is a job of an interactive shell (bash
// and zsh pass it on to their jobs, and the kernel sends it again to the
// foreground process group when the shell, the session leader, exits),
// and the terminal going away while trex is leaving is no reason to end
// without saying goodbye. The deadline still bounds the exit.
//
// The reset is signal.Reset, which is process-wide: after the first stop
// signal, any other handler in the process for SIGTERM or SIGINT is gone
// too. That is fine for the trex binary, but a caveat for anyone
// embedding Attach.
//
// Only a stop signal starts the deadline. A detach, or the session
// ending, has none: with a terminal that has stopped reading, Attach
// waits on the terminal, until a stop signal applies the deadline (and a
// second one kills).
type stopWatch struct {
	C chan os.Signal // the first stop signal, for the loop

	sigs     chan os.Signal // signal.Notify's
	watched  []os.Signal
	status   func(os.Signal) int
	quit     chan struct{} // closed by unwatch
	finished chan struct{} // closed when the goroutine returns

	// mu guards stopped and restore: a channel with room for one, held
	// by whoever has put a value in it. A channel rather than a
	// sync.Mutex so that a goroutine waiting on it counts as blocked in a
	// synctest bubble, and the tests' virtual clock can run meanwhile.
	mu      chan struct{}
	stopped bool   // unwatch has run: never exit
	restore func() // restores the terminal's mode; nil before raw mode
}

func (w *stopWatch) lock()   { w.mu <- struct{}{} }
func (w *stopWatch) unlock() { <-w.mu }

// killSignals are the stop signals whose second one kills (see
// stopWatch).
var killSignals = []os.Signal{syscall.SIGTERM, syscall.SIGINT}

// watchStop starts watching for the stop signals. status gives the exit
// status for one (nil: 1).
func watchStop(status func(os.Signal) int) *stopWatch {
	w := &stopWatch{
		C:        make(chan os.Signal, 1),
		sigs:     make(chan os.Signal, 1),
		status:   status,
		quit:     make(chan struct{}),
		finished: make(chan struct{}),
		mu:       make(chan struct{}, 1),
	}
	for _, sig := range stopSignals {
		if !signals.Ignored(sig) {
			w.watched = append(w.watched, sig)
		}
	}
	if len(w.watched) > 0 { // Notify with no signals would take them all
		signals.Notify(w.sigs, w.watched...)
	}
	go w.run()
	return w
}

func (w *stopWatch) run() {
	defer close(w.finished)
	var sig os.Signal
	select {
	case sig = <-w.sigs:
	case <-w.quit:
		return
	}
	var kill []os.Signal
	for _, s := range w.watched {
		if slices.Contains(killSignals, s) {
			kill = append(kill, s)
		}
	}
	if len(kill) > 0 { // Reset with no signals would reset them all
		signals.Reset(kill...)
	}
	w.C <- sig // room for one, and only one is sent
	t := time.NewTimer(stopDeadline)
	defer t.Stop()
	for {
		select {
		case s := <-w.sigs:
			// A repeated SIGHUP, or a signal that came just before the
			// reset.
			log.Printf("%v: already leaving", s)
		case <-t.C:
			w.expire(sig)
			return
		case <-w.quit:
			return
		}
	}
}

// expire ends the process for sig, which trex hasn't ended by itself in
// time, unless unwatch has run. It restores only the terminal's mode (an
// ioctl, which doesn't wait for output to drain; it writes no escape
// sequences, so the alternate screen may stay on, the cursor hidden, and
// mouse reporting on, so that clicks in the shell type mouse reports
// until something such as reset turns it off; a write could block on
// the terminal that stopped reading, and land inside a sequence the
// stuck loop is writing),
// and it says no goodbye to the server, which keeps the client for its
// grace period (60 seconds). Writing nothing, a forced exit also leaves
// trex's title on the outer terminal (the title it replaced isn't
// popped), and possibly a hyperlink open. It holds mu until the process exits, so
// unwatch can't return meanwhile and Attach's caller can't exit first.
func (w *stopWatch) expire(sig os.Signal) {
	w.lock()
	defer w.unlock()
	if w.stopped {
		return
	}
	log.Printf("%v: still attached after %v: exiting", sig, stopDeadline)
	if w.restore != nil {
		w.restore()
	}
	status := 1
	if w.status != nil {
		status = w.status(sig)
	}
	exitProcess(status)
}

// makeRaw puts fd in raw mode and gives expire what restores it, under
// mu, so that expire never finds the terminal raw without its restore.
func (w *stopWatch) makeRaw(fd int) (*term.State, error) {
	w.lock()
	defer w.unlock()
	state, err := makeRaw(fd)
	if err != nil {
		return nil, err
	}
	w.restore = func() { restoreTerm(fd, state) }
	return state, nil
}

// unwatch stops watching: no forced exit can happen after it returns, and
// the signals still caught (SIGHUP, or all of them if none came) get
// their default action back.
func (w *stopWatch) unwatch() {
	w.lock()
	w.stopped = true
	w.unlock()
	close(w.quit)
	signals.Stop(w.sigs)
	<-w.finished
}

// terminalGone reports whether a write to the outer terminal failed
// because it has gone away: EIO from a pty whose other side closed (Linux,
// macOS), ENXIO from a revoked terminal (macOS), EPIPE from a closed pipe.
func terminalGone(err error) bool {
	return errors.Is(err, syscall.EIO) || errors.Is(err, syscall.ENXIO) || errors.Is(err, syscall.EPIPE)
}
