package rex

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"
)

// lateCancelCtx is never Done, so a WebSocket read with it is never cut
// short, but its Err reports Canceled once dead is set: it stands for a
// caller's ctx that ends just after a read returned.
type lateCancelCtx struct {
	context.Context
	dead atomic.Bool
}

func (c *lateCancelCtx) Err() error {
	if c.dead.Load() {
		return context.Canceled
	}
	return nil
}

// A final close that races the caller's ctx ending is still final: Read
// returns the close, later Reads return it again, and nothing reconnects.
func TestFinalCloseRacingCancelIsFinal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := openRaw(t)
		e.s.Read(context.Background()) // the snapshot
		calls := e.f.calls.Load()
		e.f.cmds <- cmdClose{code: 4000, reason: "block closed"}
		synctest.Wait()
		ctx := &lateCancelCtx{Context: context.Background()}
		ctx.dead.Store(true)
		_, err := e.s.Read(ctx)
		if websocket.CloseStatus(err) != 4000 {
			t.Fatalf("got %v; want the 4000 close", err)
		}
		done := make(chan error)
		go func() {
			_, err := e.s.Read(context.Background())
			done <- err
		}()
		select {
		case err2 := <-done:
			if err2 != err {
				t.Fatalf("next Read: %v; want the same error", err2)
			}
		case <-time.After(time.Minute):
			t.Fatal("next Read didn't return")
		}
		if n := e.f.calls.Load() - calls; n != 0 {
			t.Fatalf("%d data dials and data.connect calls after the close; want none", n)
		}
	})
}

// A dial that the caller's ctx cuts short is a strike: Reads with short
// contexts against a server that never answers the handshake can't make the
// client dial in a loop.
func TestShortReadsAgainstSlowServerPaced(t *testing.T) {
	for _, hello := range []bool{false, true} {
		t.Run(map[bool]string{false: "RESUME", true: "HELLO"}[hello], func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := openRaw(t)
				e.s.Read(context.Background())
				if hello {
					e.f.resumeReject.Store(0x01)
					e.f.stallHello.Store(true)
				} else {
					e.f.stallResume.Store(true)
				}
				e.f.cmds <- cmdDrop{}
				start := time.Now()
				for range 200 {
					ctx, cancel := context.WithTimeout(context.Background(), 3700*time.Microsecond)
					_, err := e.s.Read(ctx)
					cancel()
					if !errors.Is(err, context.DeadlineExceeded) {
						t.Fatalf("got %v", err)
					}
				}
				// 740ms of Reads: 10, 20, 40ms, then a dial every 50ms at most.
				if n := e.f.calls.Load(); n > 2*20 {
					t.Fatalf("%d data dials and data.connect calls in %v; want them paced%s", n, time.Since(start), dialLog(e.f))
				}
			})
		})
	}
}

// Refused dials leave no connection behind: a data dial that isn't
// upgraded mustn't sit in an idle pool with its goroutines.
func TestRefusedDialsLeaveNoGoroutines(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := vsetup(t)
		e.expect(t, "SNAP1|")
		e.f.dataDown.Store(true)
		e.f.cmds <- cmdDrop{}
		for e.f.dataDials.Load() < 30 {
			time.Sleep(10 * time.Millisecond)
		}
		synctest.Wait()
		buf := make([]byte, 1<<20)
		stacks := string(buf[:runtime.Stack(buf, true)])
		if n := strings.Count(stacks, "net/http.(*persistConn)"); n > 0 {
			t.Fatalf("%d persistConn goroutines after %d refused dials", n, e.f.dataDials.Load()-1)
		}
	})
}

// After Close, Read returns ErrStreamClosed, even if the stream had already
// failed.
func TestCloseAfterFinalError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := openRaw(t)
		e.s.Read(context.Background())
		e.f.cmds <- cmdClose{code: 4000, reason: "block closed"}
		if _, err := e.s.Read(context.Background()); websocket.CloseStatus(err) != 4000 {
			t.Fatalf("got %v; want the 4000 close", err)
		}
		e.s.Close()
		if _, err := e.s.Read(context.Background()); !errors.Is(err, ErrStreamClosed) {
			t.Fatalf("Read after Close: %v; want ErrStreamClosed", err)
		}
	})
}

// A close code the spec doesn't name leaves the stream waiting for a
// resume: "Any other close ... leaves the stream waiting for a resume."
func TestUnknownCloseResumes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := vsetup(t)
		e.f.cmds <- cmdWrite("a")
		e.f.cmds <- cmdClose{4001, "other", true}
		e.f.cmds <- cmdWrite("b")
		e.expect(t, "SNAP1|ab")
		if hellos, resumes, _ := e.f.counts(); hellos != 1 || len(resumes) != 1 {
			t.Fatalf("hellos %d, resumes %v; want one RESUME and no HELLO", hellos, resumes)
		}
	})
}

// A resume that changes the nonce isn't a strike: the HELLO goes out at the
// same instant.
func TestNonceChangeNotAStrike(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := vsetup(t)
		e.expect(t, "SNAP1|")
		e.f.resumeWrongNonce.Store(true)
		e.f.cmds <- cmdDrop{}
		e.expect(t, "SNAP2|", 0)
		e.f.mu.Lock()
		ok := e.f.dialTypes[1] == msgResume && e.f.dialTypes[2] == msgHello && e.f.dialTimes[2].Equal(e.f.dialTimes[1])
		e.f.mu.Unlock()
		if !ok {
			t.Fatalf("want the HELLO at the instant of the RESUME;%s", dialLog(e.f))
		}
	})
}

// A RESUME that fails without a REJECT is tried again as a RESUME after a
// strike's wait, and the stream resumes with no restart.
func TestResumeRetriedAfterHandshakeFailure(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(f *fakeServer)
	}{
		{"503", func(f *fakeServer) { f.refuse.Store(1) }},
		{"hangup", func(f *fakeServer) { planScript(&env{f: f}, script{{kind: stepHangup}}) }},
		{"stall", func(f *fakeServer) { planScript(&env{f: f}, script{{kind: stepStall}}) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := vsetup(t, func() { handshakeTimeout = time.Second })
				e.expect(t, "SNAP1|")
				tc.set(e.f)
				e.f.cmds <- cmdWrite("a")
				e.f.cmds <- cmdDrop{}
				e.f.cmds <- cmdWrite("b")
				e.expect(t, "ab")
				hellos, resumes, _ := e.f.counts()
				if hellos != 1 || fmt.Sprint(resumes) != fmt.Sprint([]uint64{uint64(len("SNAP1|a"))}) {
					t.Fatalf("hellos %d, resumes %v; want one resume and no restart%s", hellos, resumes, dialLog(e.f))
				}
				e.f.mu.Lock()
				ok := len(e.f.dialTimes) == 3 && e.f.dialTimes[2].After(e.f.dialTimes[1])
				e.f.mu.Unlock()
				if !ok {
					t.Fatalf("want the RESUME tried again after a wait%s", dialLog(e.f))
				}
			})
		})
	}
}

// getGrace drops the connection once so that the RESUME's WELCOME carries
// a grace period of ms.
func getGrace(t *testing.T, e *env, ms uint32) {
	e.f.grace.Store(ms)
	e.f.cmds <- cmdDrop{}
	e.f.cmds <- cmdWrite("a")
	e.expect(t, "SNAP1|a")
	synctest.Wait()
}

// A RESUME that stalls is cut off at the end of the grace period, not after
// the handshake timeout, and the client starts over.
func TestResumeDialBoundedByGrace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := vsetup(t)
		getGrace(t, e, 200)
		e.f.stallResume.Store(true)
		e.f.cmds <- cmdDrop{}
		dropped := time.Now()
		e.expect(t, "SNAP2|", 0)
		e.f.mu.Lock()
		gap := e.f.helloTimes[1].Sub(dropped)
		e.f.mu.Unlock()
		if gap < 200*time.Millisecond || gap > 200*time.Millisecond+backoffMax {
			t.Fatalf("HELLO %v after the drop; want just after the 200ms grace period%s", gap, dialLog(e.f))
		}
	})
}

// A HELLO that stalls is cut off at freshTimeout: the stream fails by then,
// not a handshake timeout later.
func TestHelloDialBoundedByFreshTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Not a divisor of freshTimeout, so the last HELLO would run past it.
		e := vsetup(t, func() { handshakeTimeout = 7 * time.Second })
		e.f.resumeReject.Store(0x01)
		e.f.stallHello.Store(true)
		e.f.cmds <- cmdDrop{}
		start := time.Now()
		e.final(t, time.Minute)
		if d := time.Since(start); d > freshTimeout+backoffMax {
			t.Fatalf("failed %v after the drop; want by freshTimeout (%v)", d, freshTimeout)
		}
	})
}

// Canceling Read while the connection is idle drops the connection; the
// next Read resumes it, without a restart, an error, or ending the stream on
// the server.
func TestCancelWhileIdleResumes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := openRaw(t)
		e.s.Read(context.Background())
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
		_, err := e.s.Read(ctx)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("got %v; want DeadlineExceeded", err)
		}
		synctest.Wait()
		e.f.cmds <- cmdWrite("x")
		data, err := e.s.Read(context.Background())
		if err != nil || string(data) != "x" {
			t.Fatalf("got %q, %v; want \"x\"", data, err)
		}
		hellos, resumes, _ := e.f.counts()
		e.f.mu.Lock()
		normal := e.f.normal
		e.f.mu.Unlock()
		if hellos != 1 || fmt.Sprint(resumes) != fmt.Sprint([]uint64{uint64(len("SNAP1|"))}) || normal != 0 {
			t.Fatalf("hellos %d, resumes %v, normal closes %d; want one resume", hellos, resumes, normal)
		}
	})
}

// A message of the largest size the spec allows, 64 KiB, arrives whole.
func TestLargestMessage(t *testing.T) {
	e := setup(t)
	msg := bytes.Repeat([]byte("x"), 65536)
	e.f.cmds <- cmdWrite(msg)
	e.expect(t, "SNAP1|"+string(msg))
}

// The grace period runs from the drop, not from the WELCOME: a connection
// that stayed up longer than GraceMs still resumes.
func TestGraceMeasuredFromDrop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := vsetup(t)
		getGrace(t, e, 200)
		time.Sleep(time.Second)
		e.f.cmds <- cmdDrop{}
		e.f.cmds <- cmdWrite("b")
		e.expect(t, "b")
		if hellos, resumes, _ := e.f.counts(); hellos != 1 || len(resumes) != 2 {
			t.Fatalf("hellos %d, resumes %v; want two resumes and no restart", hellos, resumes)
		}
	})
}
