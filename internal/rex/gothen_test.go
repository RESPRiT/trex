package rex

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// thenRecorder is a GoThen callback that records each call, with what
// LostCalls held then.
type thenRecorder struct {
	mu    sync.Mutex
	calls []thenCall
	c     *Conn
}

type thenCall struct {
	result json.RawMessage
	err    error
	lost   int  // len(LostCalls()) when then ran
	closed bool // Events was closed when then ran
	locked bool // then ran with the pending lock held (LostCalls would deadlock)
}

// unlocked reports whether c's pending lock is free, trying a few times
// in case another goroutine holds it for a moment, so that a then run
// under it fails the test instead of deadlocking it.
func unlocked(c *Conn) bool {
	for range 100 {
		if c.pmu.TryLock() {
			c.pmu.Unlock()
			return true
		}
		runtime.Gosched()
	}
	return false
}

func (r *thenRecorder) then(result json.RawMessage, err error) {
	lost, closed, locked := 0, false, false
	if r.c != nil && !unlocked(r.c) {
		locked = true
	} else if r.c != nil {
		lost = len(r.c.LostCalls())
		select {
		case _, ok := <-r.c.Events:
			closed = !ok
		default:
		}
	}
	r.mu.Lock()
	r.calls = append(r.calls, thenCall{result, err, lost, closed, locked})
	r.mu.Unlock()
}

func (r *thenRecorder) got() []thenCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]thenCall(nil), r.calls...)
}

// A GoThen the server answers calls then once with the result, before
// the read goroutine reads the next message: a Call made after it
// returns only once then has run.
func TestGoThenResult(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeServer(t, true)
		c := dialControl(t, f)
		r := &thenRecorder{}
		c.GoThen("x.revision", nil, r.then)
		var out struct{ Revision int }
		if err := c.Call(context.Background(), "x.revision", nil, &out); err != nil || out.Revision != 7 {
			t.Fatalf("Call: %v, %+v", err, out)
		}
		got := r.got()
		if len(got) != 1 || got[0].err != nil || string(got[0].result) != `{"revision":7}` {
			t.Errorf("then calls %+v, want one with the result, before the next response", got)
		}
		synctest.Wait()
		if n := len(r.got()); n != 1 {
			t.Errorf("then called %d times", n)
		}
		select {
		case err := <-c.AsyncErrs:
			t.Errorf("an answered call went to AsyncErrs: %v", err)
		default:
		}
	})
}

// A GoThen the server refuses calls then once with the *APIError, and
// the refusal reaches AsyncErrs exactly once, as for Go.
func TestGoThenRefusal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeServer(t, true)
		c := dialControl(t, f)
		r := &thenRecorder{}
		c.GoThen("x.unknown", nil, r.then)
		synctest.Wait()
		var apiErr *APIError
		got := r.got()
		if len(got) != 1 || !errors.As(got[0].err, &apiErr) || apiErr.Code != "method_not_found" || got[0].result != nil {
			t.Errorf("then calls %+v, want one with the refusal", got)
		}
		var ce *CallError
		n := 0
		for drained := false; !drained; {
			select {
			case err := <-c.AsyncErrs:
				n++
				if !errors.As(err, &ce) || ce.Method != "x.unknown" {
					t.Errorf("AsyncErrs: %v", err)
				}
			default:
				drained = true
			}
		}
		if n != 1 {
			t.Errorf("%d refusals on AsyncErrs, want 1", n)
		}
	})
}

// A GoThen the connection loses calls then once with ErrConnLost, once
// LostCalls holds it and before Events closes, however the connection
// ends: the server drops it, the pinger gives up on it, Abandon, Close.
func TestGoThenLost(t *testing.T) {
	for _, how := range []string{"drop", "ping", "abandon", "close"} {
		t.Run(how, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFakeServer(t, true)
				f.silentMethod.Store("x.held")
				if how == "ping" {
					f.deaf.Store(true)
				}
				c := dialControl(t, f)
				r := &thenRecorder{c: c}
				c.Go("x.held", nil)
				c.GoThen("x.held", nil, r.then)
				synctest.Wait()
				if n := len(r.got()); n != 0 {
					t.Fatalf("then called %d times before the end", n)
				}
				switch how {
				case "drop":
					f.killControl()
				case "abandon":
					c.Abandon()
				case "close":
					go c.Close()
				}
				eventsEnd(t, c)
				got := r.got()
				if len(got) != 1 || !errors.Is(got[0].err, ErrConnLost) || got[0].lost != 2 || got[0].closed || got[0].locked {
					t.Errorf("then calls %+v, want one with ErrConnLost, after LostCalls held both calls and before Events closed", got)
				}
				if lost := c.LostCalls(); !slices.Equal(lost, []string{"x.held", "x.held"}) {
					t.Errorf("LostCalls %v", lost)
				}
				select {
				case err := <-c.AsyncErrs:
					t.Errorf("a lost call went to AsyncErrs: %v", err)
				default:
				}
				synctest.Wait()
				if n := len(r.got()); n != 1 {
					t.Errorf("then called %d times", n)
				}
			})
		})
	}
}

// A GoThen made after the connection ended calls then once, with
// ErrConnLost, before it returns, and is in LostCalls.
func TestGoThenAfterEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeServer(t, true)
		c := dialControl(t, f)
		dropControl(t, f, c)
		r := &thenRecorder{c: c}
		c.GoThen("x.revision", nil, r.then)
		got := r.got()
		if len(got) != 1 || !errors.Is(got[0].err, ErrConnLost) || got[0].lost != 1 || got[0].locked {
			t.Errorf("then calls %+v, want one with ErrConnLost on return, with the call in LostCalls", got)
		}
		synctest.Wait()
		time.Sleep(time.Second)
		if n := len(r.got()); n != 1 {
			t.Errorf("then called %d times", n)
		}
	})
}

// Calls racing the end each get exactly one then, whichever side takes
// them as lost.
func TestGoThenRacingEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeServer(t, true)
		f.silentMethod.Store("x.held")
		c := dialControl(t, f)
		r := &thenRecorder{}
		var wg sync.WaitGroup
		wg.Go(func() {
			for range 50 {
				c.GoThen("x.held", nil, r.then)
			}
		})
		dropControl(t, f, c)
		wg.Wait()
		synctest.Wait()
		got := r.got()
		if len(got) != 50 || len(c.LostCalls()) != 50 {
			t.Errorf("%d thens and %d lost calls for 50 calls", len(got), len(c.LostCalls()))
		}
		for _, g := range got {
			if !errors.Is(g.err, ErrConnLost) {
				t.Errorf("then with %v", g.err)
			}
		}
	})
}

// then may call LostCalls and Err, as its doc allows, on every path: a
// then run under one of the Conn's locks would deadlock there. On the
// real clock, so that such a deadlock fails the test in seconds rather
// than at the global timeout.
func TestGoThenMayReadConn(t *testing.T) {
	for _, path := range []string{"result", "refusal", "lost", "after end"} {
		t.Run(path, func(t *testing.T) {
			f := newFakeServer(t, true)
			f.silentMethod.Store("x.held")
			c := dialControl(t, f)
			done := make(chan struct{}, 1)
			then := func(json.RawMessage, error) {
				c.LostCalls()
				c.Err()
				done <- struct{}{}
			}
			switch path {
			case "result":
				c.GoThen("x.revision", nil, then)
			case "refusal":
				c.GoThen("x.unknown", nil, then)
			case "lost":
				c.GoThen("x.held", nil, then)
				f.killControl()
			case "after end":
				dropControl(t, f, c)
				go c.GoThen("x.held", nil, then) // on the caller: a deadlock there mustn't hang the test
			}
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("then calling LostCalls and Err didn't return within 5s: is it run under a lock?")
			}
		})
	}
}
