package rex

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"
)

// readResult is one Read.
type readResult struct {
	data []byte
	err  error
}

type env struct {
	f     *fakeServer
	conn  *Conn
	s     *Stream
	reads chan readResult
}

// setup starts a fake server on a unix socket, opens a stream to it, and
// reads the stream on a goroutine into reads until Read returns a final
// error. opts run before the stream opens, to change the reconnect tuning
// without a data race.
func setup(t *testing.T, opts ...func()) *env {
	t.Helper()
	e := open(t, false, opts...)
	e.startReader(t)
	return e
}

// vsetup is setup on an in-memory network, for a test inside
// synctest.Test: time is the bubble's fake clock.
func vsetup(t *testing.T, opts ...func()) *env {
	t.Helper()
	e := open(t, true, opts...)
	e.startReader(t)
	return e
}

// open starts a fake server and opens a stream to it, with no reader.
func open(t *testing.T, pipe bool, opts ...func()) *env {
	t.Helper()
	saved := []time.Duration{backoffMin, backoffMax, stableAfter, freshTimeout, handshakeTimeout}
	t.Cleanup(func() {
		backoffMin, backoffMax, stableAfter, freshTimeout, handshakeTimeout = saved[0], saved[1], saved[2], saved[3], saved[4]
	})
	backoffMin, backoffMax = 10*time.Millisecond, 50*time.Millisecond
	for _, o := range opts {
		o()
	}
	f := newFakeServer(t, pipe)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := dial(ctx, f.socket, "test", f.dialer(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	s, err := conn.OpenTerminal(ctx, "session:s", "block:b")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	f.mu.Lock()
	f.onOver = func() { s.Close() }
	f.mu.Unlock()
	return &env{f: f, conn: conn, s: s}
}

func (e *env) startReader(t *testing.T) {
	s := e.s
	e.reads = make(chan readResult, 1024)
	done := make(chan struct{})
	stop := make(chan struct{}) // so a failed test can't leave it blocked
	go func() {
		defer close(done)
		defer close(e.reads)
		for {
			data, err := s.Read(context.Background())
			select {
			case e.reads <- readResult{data, err}:
			case <-stop:
				return
			}
			var rs *RestartError
			if err != nil && !errors.As(err, &rs) {
				return
			}
		}
	}()
	t.Cleanup(func() {
		s.Close()
		close(stop)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("reader goroutine didn't finish after Close")
		}
	})
}

// collect reads until it has n stream bytes, recording each restart by its
// position in the bytes.
func (e *env) collect(t *testing.T, n int) (got []byte, restarts []int, errs []*RestartError) {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for len(got) < n {
		select {
		case r := <-e.reads:
			var rs *RestartError
			switch {
			case errors.As(r.err, &rs):
				restarts = append(restarts, len(got))
				errs = append(errs, rs)
			case r.err != nil:
				t.Fatalf("read after %q: %v", got, r.err)
			default:
				got = append(got, r.data...)
			}
		case <-timeout:
			t.Fatalf("timed out with %q", got)
		}
	}
	return got, restarts, errs
}

// expect reads exactly want, with restarts at the given byte positions.
func (e *env) expect(t *testing.T, want string, restarts ...int) []*RestartError {
	t.Helper()
	got, at, errs := e.collect(t, len(want))
	if string(got) != want || fmt.Sprint(at) != fmt.Sprint(restarts) {
		t.Fatalf("got %q with restarts at %v; want %q with restarts at %v", got, at, want, restarts)
	}
	return errs
}

// final waits for Read's final error, skipping data, and fails on a
// restart.
func (e *env) final(t *testing.T, within time.Duration) error {
	t.Helper()
	timeout := time.After(within)
	for {
		select {
		case r := <-e.reads:
			var rs *RestartError
			if errors.As(r.err, &rs) {
				t.Fatalf("restarted (%v); want a final error", rs)
			}
			if r.err != nil {
				return r.err
			}
		case <-timeout:
			t.Fatalf("no final error within %v", within)
		}
	}
}

func (f *fakeServer) counts() (hellos int, resumes []uint64, rejects []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hellos, append([]uint64(nil), f.resumes...), append([]byte(nil), f.rejects...)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !cond(); {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// waitNoGoroutines waits until no goroutine is running Stream code or a
// fake data handler: nothing leaked and no half-open data connection.
func waitNoGoroutines(t *testing.T, f *fakeServer) {
	t.Helper()
	var stacks string
	for deadline := time.Now().Add(5 * time.Second); ; {
		buf := make([]byte, 1<<20)
		stacks = string(buf[:runtime.Stack(buf, true)])
		if f.active.Load() == 0 && !strings.Contains(stacks, "rex.(*Stream)") && !strings.Contains(stacks, "rex.(*fakeServer).data") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("goroutines left (active handlers %d):\n%s", f.active.Load(), stacks)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestResumeMidStream(t *testing.T) {
	e := setup(t)
	nonce := e.s.Nonce
	e.f.cmds <- cmdWrite("one ")
	e.f.cmds <- cmdWrite("two ")
	// "three " joins the stream, but the connection drops before it is
	// sent: the resume must replay it.
	e.f.cmds <- cmdLose("three ")
	e.f.cmds <- cmdWrite("four ")
	e.f.cmds <- cmdDrop{}
	// The second resume must use the token from the first resume's WELCOME.
	e.f.cmds <- cmdWrite("five")

	e.expect(t, "SNAP1|one two three four five")
	if e.s.Nonce != nonce {
		t.Fatalf("nonce changed")
	}
	hellos, resumes, _ := e.f.counts()
	if hellos != 1 {
		t.Fatalf("hellos = %d, want 1", hellos)
	}
	// The counts are exactly what the client had used at each drop.
	if fmt.Sprint(resumes) != fmt.Sprint([]uint64{uint64(len("SNAP1|one two ")), uint64(len("SNAP1|one two three four "))}) {
		t.Fatalf("resume counts %v", resumes)
	}
}

func TestResumeRefusedStartsOver(t *testing.T) {
	e := setup(t)
	e.f.resumeReject.Store(0x01)
	e.f.cmds <- cmdWrite("old")
	e.f.cmds <- cmdDrop{}
	e.f.cmds <- cmdWrite("new")

	// One restart, after the old stream's last byte and before the new
	// snapshot's first, carrying the new stream's nonce.
	errs := e.expect(t, "SNAP1|oldSNAP2|new", len("SNAP1|old"))
	e.f.mu.Lock()
	defer e.f.mu.Unlock()
	if errs[0].Nonce != e.f.streams[1].nonce {
		t.Errorf("restart nonce %d, want %d", errs[0].Nonce, e.f.streams[1].nonce)
	}
	var rej *RejectError
	if !errors.As(errs[0].Cause, &rej) || rej.Reason != 0x01 {
		t.Errorf("restart cause %v, want REJECT 0x01", errs[0].Cause)
	}
	if e.f.hellos != 2 {
		t.Errorf("hellos = %d, want 2", e.f.hellos)
	}
}

// A RESUME that counts fewer bytes than the server sent gets REJECT 0x03,
// and the client starts over.
func TestResumeCountShortStartsOver(t *testing.T) {
	e := setup(t)
	e.f.cmds <- cmdWrite("a")
	e.f.cmds <- cmdSentLost("b")
	e.f.cmds <- cmdWrite("c")
	errs := e.expect(t, "SNAP1|aSNAP2|c", len("SNAP1|a"))
	var rej *RejectError
	if !errors.As(errs[0].Cause, &rej) || rej.Reason != 0x03 {
		t.Fatalf("restart cause %v, want REJECT 0x03", errs[0].Cause)
	}
	if hellos, resumes, _ := e.f.counts(); hellos != 2 || len(resumes) != 0 {
		t.Fatalf("hellos %d, resumes %v", hellos, resumes)
	}
}

func TestResumeNonceChangeStartsOver(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := vsetup(t)
		e.f.resumeWrongNonce.Store(true)
		e.f.cmds <- cmdWrite("a")
		e.f.cmds <- cmdDrop{}
		e.expect(t, "SNAP1|aSNAP2|", len("SNAP1|a"))
		// Only once the handler of the abandoned resumed connection has
		// gone, or it could take the command.
		synctest.Wait()
		e.f.cmds <- cmdWrite("b")
		e.expect(t, "b")
		if hellos, _, _ := e.f.counts(); hellos != 2 {
			t.Fatalf("hellos = %d, want 2", hellos)
		}
	})
}

// After a restart, Read counts only the new stream's bytes: a RESUME of the
// new stream counts from its snapshot.
func TestRestartResetsResumeCount(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := vsetup(t)
		e.f.cmds <- cmdWrite("old")
		e.f.cmds <- cmdClose{websocket.StatusTryAgainLater, "data reconnect required", false}
		e.expect(t, "SNAP1|oldSNAP2|", len("SNAP1|old"))
		synctest.Wait()
		e.f.cmds <- cmdWrite("ab")
		e.f.cmds <- cmdDrop{}
		e.f.cmds <- cmdWrite("c")
		e.expect(t, "abc")
		if hellos, resumes, _ := e.f.counts(); hellos != 2 || fmt.Sprint(resumes) != fmt.Sprint([]uint64{uint64(len("SNAP2|ab"))}) {
			t.Fatalf("hellos %d, resume counts %v; want 2 and [%d]", hellos, resumes, len("SNAP2|ab"))
		}
	})
}

// A text message isn't part of the stream, so it isn't counted.
func TestTextMessageNotCounted(t *testing.T) {
	e := setup(t)
	e.f.cmds <- cmdText("not stream")
	e.f.cmds <- cmdWrite("x")
	e.f.cmds <- cmdDrop{}
	e.f.cmds <- cmdWrite("y")
	e.expect(t, "SNAP1|xy")
	if _, resumes, _ := e.f.counts(); fmt.Sprint(resumes) != fmt.Sprint([]uint64{uint64(len("SNAP1|x"))}) {
		t.Fatalf("resume counts %v", resumes)
	}
}

// The client stops resuming when the grace period from the latest WELCOME
// is over, and starts over, even though this server would still take the
// RESUME: the deadline is the client's own.
func TestGraceExpiredStartsOver(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := vsetup(t)
		e.f.grace.Store(200)
		e.f.holdMs.Store(60000)
		// A WELCOME carries the grace period, so get one with the short
		// period: drop once and let it resume.
		e.f.cmds <- cmdDrop{}
		e.f.cmds <- cmdWrite("a")
		e.expect(t, "SNAP1|a")

		e.f.dataDown.Store(true)
		e.f.cmds <- cmdDrop{}
		time.Sleep(400 * time.Millisecond) // past the grace period
		synctest.Wait()
		dials := e.f.dataDials.Load()
		e.f.dataDown.Store(false)
		e.f.cmds <- cmdWrite("b")

		e.expect(t, "SNAP2|b", 0)
		if dials < 4 {
			t.Errorf("only %d data dials: the client didn't retry the resume", dials)
		}
		// One resume (the first drop); none after the grace period.
		if hellos, resumes, _ := e.f.counts(); len(resumes) != 1 || hellos != 2 {
			t.Fatalf("resumes %v, hellos %d", resumes, hellos)
		}
	})
}

func TestKeepaliveTimeoutResumes(t *testing.T) {
	e := setup(t)
	e.f.cmds <- cmdWrite("a")
	e.f.cmds <- cmdClose{websocket.StatusGoingAway, "keepalive timeout", true}
	e.f.cmds <- cmdWrite("b")
	e.expect(t, "SNAP1|ab")
	if hellos, resumes, _ := e.f.counts(); hellos != 1 || len(resumes) != 1 {
		t.Fatalf("hellos %d, resumes %v", hellos, resumes)
	}
}

// Closes that call for a new stream start over without trying to resume.
func TestStartOverCloses(t *testing.T) {
	for _, c := range []cmdClose{
		{websocket.StatusTryAgainLater, "data reconnect required", false},
		{websocket.StatusGoingAway, "data provider canceled", false},
	} {
		t.Run(fmt.Sprintf("%d %s", c.code, c.reason), func(t *testing.T) {
			e := setup(t)
			e.f.cmds <- cmdWrite("x")
			e.f.cmds <- c
			e.f.cmds <- cmdWrite("y")
			e.expect(t, "SNAP1|xSNAP2|y", len("SNAP1|x"))
			if hellos, resumes, _ := e.f.counts(); hellos != 2 || len(resumes) != 0 || e.f.dataDials.Load() != 2 {
				t.Fatalf("hellos %d, resumes %v, dials %d", hellos, resumes, e.f.dataDials.Load())
			}
		})
	}
}

// Closes that end the stream for good are final, with no reconnect.
func TestFinalCloses(t *testing.T) {
	for _, code := range []websocket.StatusCode{
		websocket.StatusNormalClosure,   // the stream ended
		websocket.StatusPolicyViolation, // data provider unavailable
		websocket.StatusInternalError,   // data provider failed
		4000,                            // block closed
	} {
		t.Run(fmt.Sprint(int(code)), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := vsetup(t)
				e.f.cmds <- cmdClose{code: code}
				err := e.final(t, 5*time.Second)
				if websocket.CloseStatus(err) != code {
					t.Fatalf("got %v; want close %d", err, code)
				}
				time.Sleep(time.Minute)
				if d := e.f.dataDials.Load(); d != 1 {
					t.Fatalf("%d data dials; want no reconnect", d)
				}
				// Later Reads return the same error.
				if _, err2 := e.s.Read(context.Background()); err2 != err {
					t.Fatalf("second Read: %v", err2)
				}
			})
		})
	}
}

func TestHelloRejectRetried(t *testing.T) {
	e := setup(t)
	e.f.resumeReject.Store(0x01)
	e.f.mu.Lock()
	e.f.helloRejects = []byte{0x04, 0x02, 0x06, 0x01}
	e.f.mu.Unlock()
	e.f.cmds <- cmdDrop{}
	e.f.cmds <- cmdWrite("y")
	e.expect(t, "SNAP1|SNAP2|y", len("SNAP1|"))
	e.f.mu.Lock()
	defer e.f.mu.Unlock()
	if e.f.rejectedHellos != 4 || e.f.hellos != 2 {
		t.Fatalf("rejected hellos %d, hellos %d", e.f.rejectedHellos, e.f.hellos)
	}
}

func TestHelloRejectFinal(t *testing.T) {
	for _, reason := range []byte{0x03, 0x05, 0x07, 0x42} {
		t.Run(fmt.Sprintf("0x%02x", reason), func(t *testing.T) {
			e := setup(t)
			e.f.resumeReject.Store(0x01)
			e.f.mu.Lock()
			e.f.helloRejects = []byte{reason}
			e.f.mu.Unlock()
			e.f.cmds <- cmdDrop{}
			err := e.final(t, time.Second)
			var rej *RejectError
			if !errors.As(err, &rej) || rej.Reason != reason {
				t.Fatalf("got %v; want REJECT 0x%02x", err, reason)
			}
			// It stays final: a later Read returns it again, without dialing.
			dials := e.f.calls.Load()
			if _, err2 := e.s.Read(context.Background()); err2 != err {
				t.Fatalf("next Read: %v; want the same error", err2)
			}
			e.f.mu.Lock()
			defer e.f.mu.Unlock()
			if e.f.rejectedHellos != 1 || e.f.calls.Load() != dials {
				t.Fatalf("%d rejected hellos, %d more dials; want no retry", e.f.rejectedHellos, e.f.calls.Load()-dials)
			}
		})
	}
}

func TestRetryFresh(t *testing.T) {
	c := &Conn{}
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{&RejectError{0x01}, true},
		{&RejectError{0x02}, true},
		{&RejectError{0x04}, true},
		{&RejectError{0x06}, true},
		{&RejectError{0x03}, false},
		{&RejectError{0x05}, false},
		{&RejectError{0x07}, false},
		{&RejectError{0x00}, false},
		{&RejectError{0x08}, false},
		{&RejectError{0xff}, false},
		{fmt.Errorf("data.connect: %w", &APIError{Code: "not_found"}), false},
		{fmt.Errorf("data.connect: %w", &APIError{Code: "session_not_found"}), false},
		{fmt.Errorf("data.connect: %w", &APIError{Code: "bad_request"}), false},
		{fmt.Errorf("data.connect: %w", &APIError{Code: "internal"}), false},
		{fmt.Errorf("data.connect: %w", &APIError{Code: "conflict"}), true},
		{errors.New("opening data connection: refused"), true},
	} {
		if got := retryFresh(c, tc.err); got != tc.want {
			t.Errorf("retryFresh(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
	c.setErr(errors.New("gone"))
	if retryFresh(c, errors.New("connection closed")) {
		t.Error("retried with the control connection gone")
	}
}

// data.connect failing (here not_found, as when the block closed while the
// stream was down) is final, at once.
func TestDataConnectErrorFinal(t *testing.T) {
	e := setup(t)
	e.f.resumeReject.Store(0x01)
	e.f.connectErr.Store(true)
	e.f.cmds <- cmdDrop{}
	err := e.final(t, time.Second)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "not_found" {
		t.Fatalf("got %v; want not_found", err)
	}
}

// data.connect failing with conflict can succeed later, so it is retried.
func TestDataConnectConflictRetried(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := vsetup(t)
		e.f.resumeReject.Store(0x01)
		e.f.connectConflicts.Store(3)
		e.f.cmds <- cmdDrop{}
		e.f.cmds <- cmdWrite("y")
		e.expect(t, "SNAP1|SNAP2|y", len("SNAP1|"))
		if n := e.f.connectConflicts.Load(); n != 0 {
			t.Fatalf("%d conflicts left", n)
		}
		// Paced: the HELLO goes out at once after the refused RESUME, then
		// each conflict is a strike: 20+40+50ms (the drop was the first).
		e.f.mu.Lock()
		gap := e.f.helloTimes[1].Sub(e.f.dialTimes[1])
		e.f.mu.Unlock()
		if gap != 110*time.Millisecond {
			t.Fatalf("HELLO %v after the RESUME; want 110ms", gap)
		}
	})
}

// A conflict that doesn't go away is final after freshTimeout.
func TestDataConnectConflictGivesUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := vsetup(t)
		e.f.resumeReject.Store(0x01)
		e.f.connectConflicts.Store(1 << 30)
		e.f.cmds <- cmdDrop{}
		start := time.Now()
		err := e.final(t, time.Minute)
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Code != "conflict" {
			t.Fatalf("got %v; want conflict", err)
		}
		// It gives up rather than wait past the deadline.
		if d := time.Since(start); d <= freshTimeout-backoffMax || d > freshTimeout {
			t.Fatalf("gave up after %v; want just under %v", d, freshTimeout)
		}
	})
}

func TestControlDeathFinal(t *testing.T) {
	e := setup(t)
	e.f.resumeReject.Store(0x01)
	e.f.killControl()
	waitFor(t, "the control connection to end", func() bool { return e.conn.Err() != nil })
	e.f.cmds <- cmdDrop{}
	e.final(t, time.Second)
}

func TestCloseDuringReconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := vsetup(t)
		e.expect(t, "SNAP1|")
		e.f.dataDown.Store(true)
		e.f.cmds <- cmdDrop{}
		waitFor(t, "the client to retry", func() bool { return e.f.dataDials.Load() >= 3 })
		e.closeAndCheck(t)
		// The stream stops dialing.
		synctest.Wait()
		dials := e.f.dataDials.Load()
		time.Sleep(time.Minute)
		if e.f.dataDials.Load() != dials {
			t.Fatal("still dialing after Close")
		}
	})
}

func TestCloseDuringStalledResume(t *testing.T) {
	e := setup(t)
	e.expect(t, "SNAP1|")
	e.f.stallResume.Store(true)
	e.f.cmds <- cmdDrop{}
	waitFor(t, "a stalled RESUME", func() bool { return e.f.stalled.Load() >= 1 })
	e.closeAndCheck(t)
}

func TestCloseDuringStalledHello(t *testing.T) {
	e := setup(t)
	e.expect(t, "SNAP1|")
	e.f.resumeReject.Store(0x01)
	e.f.stallHello.Store(true)
	e.f.cmds <- cmdDrop{}
	waitFor(t, "a stalled HELLO", func() bool { return e.f.stalled.Load() >= 1 })
	e.closeAndCheck(t)
}

// closeAndCheck closes the stream mid-reconnect and checks that Read ends
// promptly with ErrStreamClosed and that nothing is left running.
func (e *env) closeAndCheck(t *testing.T) {
	t.Helper()
	start := time.Now()
	if err := e.s.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-e.reads:
		if !errors.Is(r.err, ErrStreamClosed) {
			t.Fatalf("got %q, %v; want ErrStreamClosed", r.data, r.err)
		}
	case <-time.After(time.Second):
		t.Fatal("Read didn't return after Close")
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("Close took %v", d)
	}
	if _, ok := <-e.reads; ok {
		t.Fatal("Read returned again after its final error")
	}
	waitNoGoroutines(t, e.f)
}

func TestCloseEndsStreamOnServer(t *testing.T) {
	e := setup(t)
	e.expect(t, "SNAP1|")
	if err := e.s.Close(); err != nil {
		t.Fatal(err)
	}
	if r := <-e.reads; !errors.Is(r.err, ErrStreamClosed) {
		t.Fatalf("got %v, want ErrStreamClosed", r.err)
	}
	waitFor(t, "a normal close on the server", func() bool {
		e.f.mu.Lock()
		defer e.f.mu.Unlock()
		return e.f.normal == 1
	})
	waitNoGoroutines(t, e.f)
}

// TestByteAccountingLarge resumes repeatedly in a stream of many messages
// of varied sizes, checking the stream arrives intact.
func TestByteAccountingLarge(t *testing.T) {
	e := setup(t)
	var want bytes.Buffer
	want.WriteString("SNAP1|")
	for i := range 200 {
		msg := bytes.Repeat([]byte{byte('a' + i%26)}, 1+(i*37)%5000)
		want.Write(msg)
		if i%41 == 40 {
			e.f.cmds <- cmdLose(msg)
		} else {
			e.f.cmds <- cmdWrite(msg)
		}
		if i%29 == 28 {
			e.f.cmds <- cmdDrop{}
		}
	}
	got, restarts, _ := e.collect(t, want.Len())
	if !bytes.Equal(got, want.Bytes()) || len(restarts) != 0 {
		t.Fatalf("stream differs (%d vs %d bytes), restarts %v", len(got), want.Len(), restarts)
	}
	if !bytes.Equal(e.f.stream(1), want.Bytes()) {
		t.Fatal("server output differs")
	}
}
