package rex

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"maps"
	"math/rand/v2"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"
)

// These tests run inside synctest bubbles on the in-memory network, so time
// is a fake clock: waits are exact and cost nothing, and a client that dials
// in a loop without waiting stops the clock (the fake server's tooMany
// channel lets such a test end).

var pacingSeeds = flag.Int("pacing.seeds", 100, "scripts for TestPacingProperty")

// maxDialsPerWindow bounds the data dials in any backoffMax-long window,
// once pacing applies: a dial each backoffMax, plus at most one free HELLO
// after a refused RESUME, plus the start of the doubling.
const maxDialsPerWindow = 6

// dialLog lists each data dial: when, relative to the first, its handshake
// and what the server did with it. It goes with every failure here.
func dialLog(f *fakeServer) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var b strings.Builder
	for i, at := range f.dialTimes {
		typ := map[byte]string{msgHello: "HELLO", msgResume: "RESUME"}[f.dialTypes[i]]
		if typ == "" {
			typ = "-"
		}
		fmt.Fprintf(&b, "\n  dial %3d %10v %-6s %v", i, at.Sub(f.dialTimes[0]), typ, f.dialSteps[i])
	}
	return b.String()
}

// checkPaced fails if any backoffMax-long window holds too many dials.
func checkPaced(t *testing.T, f *fakeServer, what fmt.Stringer) {
	t.Helper()
	f.mu.Lock()
	times := append([]time.Time(nil), f.dialTimes...)
	f.mu.Unlock()
	for i := range times {
		j := i
		for j < len(times) && times[j].Sub(times[i]) < backoffMax {
			j++
		}
		if j-i > maxDialsPerWindow {
			t.Fatalf("%d data dials within %v, from dial %d; %v%s", j-i, backoffMax, i, what, dialLog(f))
		}
	}
}

// reading is what a test has read from the stream so far.
type reading struct {
	got      []byte // since the last restart
	restarts int
}

// drain takes every Read result waiting, failing at once on a final error.
func (e *env) drain(t *testing.T, r *reading, what fmt.Stringer) {
	t.Helper()
	for {
		var rr readResult
		select {
		case rr = <-e.reads:
		default:
			return
		}
		var rs *RestartError
		switch {
		case errors.As(rr.err, &rs):
			r.restarts++
			r.got = nil
		case rr.err != nil:
			t.Fatalf("Read: %v; %v%s", rr.err, what, dialLog(e.f))
		default:
			r.got = append(r.got, rr.data...)
		}
	}
}

// settle waits until the client has used up the server's misbehaviour (when
// done says so) and is connected again, then checks the outcome: Read
// returns exactly the last stream's bytes, after one RestartError for each
// stream after the first. The caller must have read just the first
// snapshot. It fails if that takes more than 10 minutes of fake time beyond
// the time the script's steps hold connections.
func settle(t *testing.T, e *env, done func() bool, what fmt.Stringer, s script) {
	t.Helper()
	r := reading{got: []byte("SNAP1|")}
	within := 10 * time.Minute
	for _, st := range s {
		within += st.hold
	}
	for deadline := time.Now().Add(within); !done() || e.f.active.Load() == 0; {
		if time.Now().After(deadline) {
			t.Fatalf("not reconnected for good within %v; %v%s", within, what, dialLog(e.f))
		}
		time.Sleep(time.Second)
		synctest.Wait()
		e.drain(t, &r, what)
	}
	e.f.cmds <- cmdWrite("END")
	synctest.Wait()
	e.drain(t, &r, what)
	e.f.mu.Lock()
	last := len(e.f.streams)
	e.f.mu.Unlock()
	if want := e.f.stream(last); !bytes.Equal(r.got, want) || r.restarts != last-1 {
		at := 0
		for at < min(len(r.got), len(want)) && r.got[at] == want[at] {
			at++
		}
		t.Fatalf("read %d bytes after %d restarts; want stream %d's %d bytes after %d (first difference at byte %d); %v%s",
			len(r.got), r.restarts, last, len(want), last-1, at, what, dialLog(e.f))
	}
}

type script []step

func (s script) String() string { return fmt.Sprintf("script %v", []step(s)) }

// planScript makes the server follow s for the data dials after the first
// reconnect starts, then behave.
func planScript(e *env, s script) {
	base := int(e.f.dataDials.Load())
	e.f.mu.Lock()
	e.f.plan = func(dial int, _ byte) step {
		if i := dial - base; i >= 0 && i < len(s) {
			return s[i]
		}
		return step{}
	}
	e.f.mu.Unlock()
}

// Round 2: a RESUME that succeeds and is dropped at once mustn't make the
// client dial in a loop.
func TestResumeThenDropPaced(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := vsetup(t)
		e.expect(t, "SNAP1|")
		e.f.mu.Lock()
		e.f.plan = func(_ int, typ byte) step {
			if typ == msgResume {
				return step{kind: stepDrop}
			}
			return step{}
		}
		e.f.mu.Unlock()
		start := time.Now()
		e.f.cmds <- cmdDrop{}
		select {
		case <-time.After(5 * time.Second):
		case <-e.f.tooMany: // unpaced: the clock can't move
		}
		// 10, 20, 40ms, then 50ms each: about 100 dials in 5s.
		if n := e.f.dataDials.Load(); n > 110 {
			t.Fatalf("%d data dials in %v", n, time.Since(start))
		}
		checkPaced(t, e.f, script(nil))
		if hellos, _, _ := e.f.counts(); hellos != 1 {
			t.Fatalf("%d hellos; want resumes only", hellos)
		}
	})
}

// Round 1: a server that ends every new stream at once mustn't make the
// client restart in a loop; the waits double up to backoffMax.
func TestRestartsArePaced(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := vsetup(t)
		e.f.closeAfterHello.Store(int32(websocket.StatusTryAgainLater))
		e.f.cmds <- cmdClose{websocket.StatusTryAgainLater, "data reconnect required", false}
		time.Sleep(time.Second)
		synctest.Wait()
		e.f.mu.Lock()
		times := append([]time.Time(nil), e.f.helloTimes...)
		e.f.mu.Unlock()
		var gaps []time.Duration
		for i := 2; i < 7; i++ {
			gaps = append(gaps, times[i].Sub(times[i-1]))
		}
		want := []time.Duration{20 * time.Millisecond, 40 * time.Millisecond, 50 * time.Millisecond, 50 * time.Millisecond, 50 * time.Millisecond}
		if fmt.Sprint(gaps) != fmt.Sprint(want) {
			t.Fatalf("waits between restarts %v; want %v", gaps, want)
		}
		// Close interrupts the wait.
		e.s.Close()
		for r := range e.reads {
			var rs *RestartError
			if r.err != nil && !errors.As(r.err, &rs) {
				if !errors.Is(r.err, ErrStreamClosed) {
					t.Fatalf("got %v; want ErrStreamClosed", r.err)
				}
				break
			}
		}
		waitNoGoroutines(t, e.f)
	})
}

// A connection that lasted stableAfter clears the strikes, so the next
// reconnect doesn't wait; one that ended sooner doesn't, so it does.
func TestStrikesClearAfterStableConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := vsetup(t, func() { backoffMax = 400 * time.Millisecond })
		e.expect(t, "SNAP1|")
		// Build up strikes: restart, and end the first three new streams
		// at once.
		restart := step{kind: stepClose, code: websocket.StatusTryAgainLater, text: "data reconnect required"}
		planScript(e, script{restart, restart, restart})
		e.f.cmds <- cmdClose{websocket.StatusTryAgainLater, "data reconnect required", false}
		for h := 0; h < 5; h, _, _ = e.f.counts() {
			time.Sleep(time.Millisecond)
		}
		synctest.Wait()

		// dropAfter keeps the current connection up for d from its dial,
		// drops it, and returns how long the client waited before dialing
		// again.
		dropAfter := func(d time.Duration) time.Duration {
			e.f.mu.Lock()
			up := e.f.dialTimes[len(e.f.dialTimes)-1]
			e.f.mu.Unlock()
			time.Sleep(time.Until(up.Add(d)))
			synctest.Wait()
			before := e.f.dataDials.Load()
			e.f.cmds <- cmdDrop{}
			dropped := time.Now()
			for e.f.dataDials.Load() == before {
				time.Sleep(time.Millisecond)
			}
			e.f.mu.Lock()
			defer e.f.mu.Unlock()
			return e.f.dialTimes[len(e.f.dialTimes)-1].Sub(dropped)
		}
		// Strikes so far: the first drop, then a short stream for each of
		// the 3 restarts, so the next wait is 10ms·2^4 = 160ms.
		if w := dropAfter(stableAfter - time.Millisecond); w != 160*time.Millisecond {
			t.Fatalf("waited %v after a connection short of stableAfter; want 160ms", w)
		}
		if w := dropAfter(stableAfter); w != 0 {
			t.Fatalf("waited %v after a connection that lasted stableAfter; want 0", w)
		}
		// And a short one after that starts the doubling again.
		if w := dropAfter(time.Millisecond); w != backoffMin {
			t.Fatalf("waited %v after a short connection; want %v", w, backoffMin)
		}
	})
}

// Exemption: going from a refused RESUME to a HELLO doesn't wait. A server
// that refuses every RESUME, and drops every new stream at once, must still
// be paced, and the stream must recover once it behaves.
func TestRefusedResumeEveryTimePaced(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := vsetup(t)
		e.expect(t, "SNAP1|")
		var s script
		for range 40 {
			s = append(s, step{kind: stepReject, reason: 0x01}, step{kind: stepDrop})
		}
		planScript(e, s)
		e.f.cmds <- cmdDrop{}
		settle(t, e, func() bool { return int(e.f.dataDials.Load()) > 1+len(s) }, s, s)
		checkPaced(t, e.f, s)
		if h, _, _ := e.f.counts(); h != 1+40 {
			t.Fatalf("%d hellos; want one per refused RESUME, plus the first", h)
		}
	})
}

// Exemption: a resume that changes the nonce starts over without waiting. A
// server that does that every time, and drops every new stream at once,
// must still be paced, and the stream must recover once it behaves.
func TestNonceChangeEveryTimePaced(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := vsetup(t)
		e.expect(t, "SNAP1|")
		e.f.resumeWrongNonce.Store(true)
		var s script
		for range 40 {
			s = append(s, step{}, step{kind: stepDrop}) // the RESUME, the HELLO
		}
		planScript(e, s)
		e.f.cmds <- cmdDrop{}
		settle(t, e, func() bool {
			if int(e.f.dataDials.Load()) > len(s) {
				e.f.resumeWrongNonce.Store(false)
				return true
			}
			return false
		}, s, s)
		checkPaced(t, e.f, s)
	})
}

// hostile is what a server or network can do to one data connection,
// short of ending the stream for good.
var hostile = []step{
	{kind: stepHangup},
	{kind: stepStall},
	{kind: stepReject, reason: 0x01},
	{kind: stepReject, reason: 0x02},
	{kind: stepReject, reason: 0x06},
	{kind: stepDrop},
	{kind: stepClose, code: websocket.StatusTryAgainLater, text: "data reconnect required"},
	{kind: stepClose, code: websocket.StatusGoingAway, text: "data provider canceled"},
	{kind: stepClose, code: websocket.StatusGoingAway, text: "keepalive timeout", keep: true},
	{kind: stepClose, code: 4001, text: "other", keep: true},
}

// genScript makes a random script: runs of one step repeated 1 to 15
// times, drawn from hostile, plus connections that last a while (some past
// stableAfter) and connections that carry stream bytes, some of them lost so
// that a RESUME must replay them.
func genScript(r *rand.Rand) script {
	var s script
	for range 5 + r.IntN(16) {
		var st step
		switch k := r.IntN(len(hostile) + 3); {
		case k < len(hostile):
			st = hostile[k]
		case k == len(hostile):
			st = step{kind: stepHold, hold: time.Duration(1+r.IntN(5000)) * time.Millisecond}
		case k == len(hostile)+1:
			st = step{kind: stepHold, hold: stableAfter + time.Second}
		default:
			st = step{kind: stepWrite, n: 1 + r.IntN(65536), lost: r.IntN(3000), fill: byte('a' + r.IntN(20))}
		}
		for range 1 + r.IntN(15) {
			s = append(s, st)
		}
	}
	return s
}

// checkDials replays the dial log from dial base against the spec and the
// pacing rule: each dial is the handshake the last one's outcome calls for
// (a RESUME while the stream is resumable, else a HELLO), and once 4
// strikes in a row have built up, dials that aren't exempt are at least
// backoffMax apart.
func checkDials(t *testing.T, f *fakeServer, base int, what fmt.Stringer) {
	t.Helper()
	f.mu.Lock()
	times := append([]time.Time(nil), f.dialTimes...)
	types := maps.Clone(f.dialTypes)
	steps := maps.Clone(f.dialSteps)
	serverRejects := f.serverRejects
	f.mu.Unlock()
	grace := time.Duration(f.grace.Load()) * time.Millisecond
	fail := func(format string, args ...any) {
		t.Helper()
		t.Fatalf(format+"; %v%s", append(args, what, dialLog(f))...)
	}
	if serverRejects != 0 {
		fail("the server refused %d handshakes of its own accord", serverRejects)
	}
	want := byte(msgResume)              // the first reconnect follows a drop
	graceEnd := times[base-1].Add(grace) // (roughly: the first connection dropped soon after)
	streak := 1                          // the first connection didn't last
	exempt := false
	for i := base; i < len(times); i++ {
		if want == msgResume && types[i] == msgHello && !times[i].Before(graceEnd.Add(-backoffMax)) {
			want = msgHello // the grace period was over by the time of the dial
		}
		if types[i] != want {
			fail("dial %d is type 0x%02x; want 0x%02x", i, types[i], want)
		}
		if gap := times[i].Sub(times[i-1]); !exempt && streak >= 4 && gap < backoffMax {
			fail("dial %d came %v after the last, after %d strikes; want at least %v", i, gap, streak, backoffMax)
		}
		exempt = false
		connEnd := times[i] // when a connection this dial opened ended
		switch st := steps[i]; st.kind {
		case stepNormal:
			return // past the script: the connection stays up
		case stepHangup, stepStall:
			streak++ // tried again the same way
		case stepReject:
			if want == msgResume {
				want, exempt = msgHello, true // refused: start over at once
			} else {
				streak++
			}
		case stepDrop, stepWrite, stepHold, stepClose:
			if st.kind == stepHold {
				connEnd = connEnd.Add(st.hold)
			}
			if connEnd.Sub(times[i]) >= stableAfter {
				streak = 0
			} else {
				streak++
			}
			want = msgResume
			if st.kind == stepClose && !st.keep {
				want = msgHello
			}
			graceEnd = connEnd.Add(grace)
		}
	}
}

type seeded struct {
	seed uint64
	s    script
}

func (s seeded) String() string { return fmt.Sprintf("seed %d, %v", s.seed, s.s) }

// Any run of misbehaviour is paced and handled as the spec says, and once
// the server behaves the stream is live with every byte exactly once and
// one RestartError per new stream. -pacing.seeds sets how many random
// scripts to try.
func TestPacingProperty(t *testing.T) {
	for seed := range uint64(*pacingSeeds) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := genScript(rand.New(rand.NewPCG(seed, 0)))
				what := seeded{seed, s}
				// A short handshake timeout keeps runs of stalls within
				// the grace period, mostly. Scripts can fail HELLOs for
				// longer than freshTimeout, which would rightly end the
				// stream: that has its own tests.
				e := vsetup(t, func() { handshakeTimeout, freshTimeout = time.Second, time.Hour })
				e.expect(t, "SNAP1|")
				planScript(e, s)
				e.f.cmds <- cmdDrop{}
				settle(t, e, func() bool { return int(e.f.dataDials.Load()) > 1+len(s) }, what, s)
				checkPaced(t, e.f, what)
				checkDials(t, e.f, 1, what)
			})
		})
	}
}

// openRaw is vsetup with no reader goroutine, for tests that call Read
// themselves.
func openRaw(t *testing.T) *env {
	return open(t, true)
}

// Close during the wait between HELLOs ends Read with ErrStreamClosed.
func TestCloseDuringHelloRetryWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := vsetup(t)
		e.expect(t, "SNAP1|")
		e.f.resumeReject.Store(0x01)
		e.f.mu.Lock()
		e.f.helloRejects = []byte{6, 6, 6, 6, 6, 6, 6, 6, 6, 6}
		e.f.mu.Unlock()
		e.f.cmds <- cmdDrop{}
		time.Sleep(25 * time.Millisecond)
		synctest.Wait()
		if e.f.rejectedHellos == 0 {
			t.Fatal("not retrying HELLOs yet")
		}
		e.closeAndCheck(t)
	})
}

// The caller's ctx ending during the wait between HELLOs isn't final: the
// next Read starts over.
func TestCallerCancelDuringHelloRetryWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := openRaw(t)
		e.s.Read(context.Background()) // the snapshot
		e.f.resumeReject.Store(0x01)
		e.f.mu.Lock()
		e.f.helloRejects = []byte{6, 6, 6}
		e.f.mu.Unlock()
		e.f.cmds <- cmdDrop{}
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
		_, err := e.s.Read(ctx)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("got %v; want DeadlineExceeded", err)
		}
		_, err = e.s.Read(context.Background())
		var rs *RestartError
		if !errors.As(err, &rs) {
			t.Fatalf("next Read: %v; want a RestartError", err)
		}
	})
}

// A restart that was pending when the caller's ctx ended stays a restart:
// the next Read sends a HELLO, not a RESUME with a dead token, and the
// RestartError gives the real cause.
func TestCanceledRestartStaysFresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := openRaw(t)
		e.s.Read(context.Background())
		e.f.cmds <- cmdClose{websocket.StatusTryAgainLater, "data reconnect required", false}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
		_, err := e.s.Read(ctx) // waits backoffMin: the connection was short
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("got %v; want DeadlineExceeded", err)
		}
		_, err = e.s.Read(context.Background())
		var rs *RestartError
		if !errors.As(err, &rs) || websocket.CloseStatus(rs.Cause) != websocket.StatusTryAgainLater {
			t.Fatalf("got %v; want a RestartError caused by 1013", err)
		}
		if _, resumes, rejects := e.f.counts(); len(resumes) != 0 || len(rejects) != 0 || e.f.dataDials.Load() != 2 {
			t.Fatalf("resumes %v, rejects %v, %d dials; want one HELLO", resumes, rejects, e.f.dataDials.Load())
		}
	})
}

// A caller that keeps canceling Read still gets through: the wait is until
// an instant, so canceled waits add up.
func TestShortReadsStillReconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := openRaw(t)
		e.s.Read(context.Background())
		e.f.mu.Lock()
		e.f.helloRejects = []byte{6, 6, 6, 6, 6}
		e.f.mu.Unlock()
		e.f.cmds <- cmdClose{websocket.StatusTryAgainLater, "data reconnect required", false}
		for range 100 {
			// Not a whole number of ms: on the fake clock, a Read that ends
			// at the very instant its wait does would cut every dial short.
			ctx, cancel := context.WithTimeout(context.Background(), 3700*time.Microsecond)
			_, err := e.s.Read(ctx)
			cancel()
			var rs *RestartError
			if errors.As(err, &rs) {
				return
			}
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("got %v", err)
			}
		}
		t.Fatal("no restart after 100 short Reads")
	})
}
