package client

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/RESPRiT/trex/internal/render"
	"github.com/RESPRiT/trex/internal/rex"
)

const clipboardRead = "com.superlogical.terminal.clipboard_read"

// clipEvent is a clipboard_written block_event from block b0 of the
// terminal creator, with payload p.
func clipEvent(p map[string]any) rex.Event {
	return blockEventFrom(terminalCreator, "clipboard_written", p)
}

func blockEventFrom(creator, name string, p map[string]any) rex.Event {
	ev := map[string]any{"block_id": "b0", "name": name}
	if creator != "" {
		ev["creator_name"] = creator
	}
	if p != nil {
		ev["payload"] = p
	}
	b, _ := json.Marshal(ev)
	return rex.Event{Session: "sess", Type: "block_event", Payload: b}
}

// mustDraw draws a frame and fails the test if that fails.
func mustDraw(t *testing.T, c *Client) {
	t.Helper()
	if err := c.draw(); err != nil {
		t.Fatalf("draw: %v", err)
	}
}

// readArgs is a clipboard_read call's arguments, as the fake got them.
type readArgs struct {
	SessionID string `json:"session_id"`
	BlockID   string `json:"block_id"`
	Args      struct {
		ID       int64 `json:"id"`
		Offset   int   `json:"offset"`
		MaxBytes int   `json:"max_bytes"`
	} `json:"args"`
}

// clipServer answers clipboard_read for copy id from text, parts at most
// part bytes long, and records each call's arguments.
type clipServer struct {
	mu    sync.Mutex
	id    int64
	text  string
	part  int
	calls []readArgs
}

func (s *clipServer) serve(l *fakeLink) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.answerFn[clipboardRead] = func(b []byte) (string, error) {
		var a readArgs
		if err := json.Unmarshal(b, &a); err != nil {
			return "", err
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.calls = append(s.calls, a)
		end := min(a.Args.Offset+s.part, len(s.text))
		r, _ := json.Marshal(map[string]any{
			"id": s.id, "data": s.text[a.Args.Offset:end], "total": len(s.text), "eof": end == len(s.text),
		})
		return string(r), nil
	}
}

func (s *clipServer) reads() []readArgs {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]readArgs(nil), s.calls...)
}

// A copy whose event carries its text is sent as one OSC 52 at the next
// frame, and only then; the event makes the client draw.
func TestProgramClipboardText(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	c.dirty = false
	c.handleEvent(clipEvent(map[string]any{"text": "hello", "id": 1, "bytes": 5}))
	if !c.dirty || len(sent(c)) != 0 {
		t.Fatalf("after the event: dirty %v, sent %q", c.dirty, sent(c))
	}
	mustDraw(t, c)
	if got := sent(c); len(got) != 1 || got[0] != osc52("hello") {
		t.Errorf("sent %q, want one %q", got, osc52("hello"))
	}
	mustDraw(t, c)
	if len(sent(c)) != 1 || len(rec.requests) != 0 || c.message != "" {
		t.Errorf("sent %d, requests %v, message %q", len(sent(c)), rec.requests, c.message)
	}
}

// However many copies arrive between two frames, the next frame sends
// one OSC 52, the newest, and the outbox holds one sequence.
func TestProgramClipboardCoalesces(t *testing.T) {
	for _, n := range []int{3, 5000} {
		c, _ := testClient(t, "ctrl+b")
		for i := range n {
			c.handleEvent(clipEvent(map[string]any{"text": fmt.Sprintf("copy %d", i), "bytes": 8}))
		}
		mustDraw(t, c)
		want := osc52(fmt.Sprintf("copy %d", n-1))
		if got := sent(c); len(got) != 1 || got[0] != want {
			t.Errorf("%d copies: sent %q, want one %q", n, got, want)
		}
	}
}

// A copy within clipboardInterval of the last one sent waits for its
// timer, which makes a frame send it without further input. Frames
// before then don't arm more timers.
func TestProgramClipboardPacing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _ := testClient(t, "ctrl+b")
		c.handleEvent(clipEvent(map[string]any{"text": "one"}))
		mustDraw(t, c)
		time.Sleep(40 * time.Millisecond)
		c.handleEvent(clipEvent(map[string]any{"text": "two"}))
		mustDraw(t, c)
		tm := c.oob.timer
		if len(sent(c)) != 1 || tm == nil {
			t.Fatalf("within the interval: sent %q, timer %v", sent(c), tm)
		}
		time.Sleep(8 * time.Millisecond)
		c.handleEvent(clipEvent(map[string]any{"text": "three"}))
		mustDraw(t, c)
		if c.oob.timer != tm || len(sent(c)) != 1 {
			t.Fatalf("another frame: timer replaced %v, sent %q", c.oob.timer != tm, sent(c))
		}
		c.dirty = false
		time.Sleep(52*time.Millisecond - time.Nanosecond)
		synctest.Wait()
		pump(c)
		if c.dirty {
			t.Fatal("the timer fired early")
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		pump(c)
		if !c.dirty {
			t.Fatal("the timer didn't make a frame")
		}
		mustDraw(t, c)
		if got := sent(c); len(got) != 2 || got[1] != osc52("three") {
			t.Errorf("sent %q", got)
		}
		if c.oob.timer != nil {
			t.Errorf("timer still armed")
		}
	})
}

// A program that copies without pause still gets a copy through every
// clipboardInterval, a frame late at most: the queued copy keeps being
// replaced, and is still sent when its time comes. (outbox.put's own
// rule is TestOutboxPut's.)
func TestProgramClipboardNeverStarves(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _ := testClient(t, "ctrl+b")
		var at []time.Time
		start := time.Now()
		for i := 0; time.Since(start) < time.Second; i++ {
			c.handleEvent(clipEvent(map[string]any{"text": fmt.Sprintf("copy %d", i)}))
			if i%4 == 3 { // a frame every 8 ms, a copy every 2 ms
				n := len(sent(c))
				mustDraw(t, c)
				if len(sent(c)) > n {
					at = append(at, time.Now())
				}
			}
			time.Sleep(2 * time.Millisecond)
		}
		if len(at) < 9 || len(at) > 11 {
			t.Errorf("%d copies sent in a second, want about 10", len(at))
		}
		for i := 1; i < len(at); i++ {
			if d := at[i].Sub(at[i-1]); d < clipboardInterval || d > clipboardInterval+8*time.Millisecond {
				t.Errorf("copies %d and %d sent %v apart", i-1, i, d)
			}
		}
	})
}

// A copy too large for an OSC 52 is never read, sent or shown.
func TestProgramClipboardTooLarge(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "ctrl+b")
		limit := clipboardLimit("")
		for _, p := range []map[string]any{
			{"id": 3, "bytes": limit + 1},
			{"id": 3, "bytes": -1},
			{"text": strings.Repeat("x", limit+1), "bytes": limit + 1},
		} {
			c.handleEvent(clipEvent(p))
			synctest.Wait()
			pump(c)
			mustDraw(t, c)
		}
		if len(rec.requests) != 0 || len(sent(c)) != 0 || c.message != "" {
			t.Errorf("requests %v, sent %d, message %q", rec.requests, len(sent(c)), c.message)
		}
	})
}

// A copy without text is read with clipboard_read, part by part from
// where the last ended, with the copy's ID, and sent once whole.
// max_bytes leaves room for the reply's envelope under the server's
// message limit, up to clipboard_read's own cap.
func TestProgramClipboardRead(t *testing.T) {
	for _, tc := range []struct{ maxMessage, maxBytes int }{
		{0, 61440},
		{100000, 95904},
		{1 << 20, 983040},
	} {
		synctest.Test(t, func(t *testing.T) {
			c, rec := testClient(t, "ctrl+b")
			rec.maxMessage = tc.maxMessage
			srv := &clipServer{id: 9, text: "aaabbbccc", part: 3}
			srv.serve(rec)
			c.handleEvent(clipEvent(map[string]any{"id": 9, "bytes": 9}))
			for range 3 {
				synctest.Wait()
				pump(c)
			}
			reads := srv.reads()
			if len(reads) != 3 {
				t.Fatalf("%d reads", len(reads))
			}
			for i, r := range reads {
				if r.SessionID != "sess" || r.BlockID != "b0" || r.Args.ID != 9 || r.Args.Offset != 3*i || r.Args.MaxBytes != tc.maxBytes {
					t.Errorf("read %d: %+v, want offset %d, max_bytes %d", i, r, 3*i, tc.maxBytes)
				}
			}
			if len(sent(c)) != 0 {
				t.Error("sent before a frame")
			}
			mustDraw(t, c)
			if got := sent(c); len(got) != 1 || got[0] != osc52("aaabbbccc") {
				t.Errorf("sent %q", got)
			}
			if c.message != "" {
				t.Errorf("message %q", c.message)
			}
		})
	}
}

// A copy with no ID reads the newest, and keeps to the copy the first
// reply named.
func TestProgramClipboardReadNewest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "ctrl+b")
		srv := &clipServer{id: 4, text: "abcd", part: 2}
		srv.serve(rec)
		c.handleEvent(clipEvent(map[string]any{"bytes": 4}))
		for range 2 {
			synctest.Wait()
			pump(c)
		}
		if r := srv.reads(); len(r) != 2 || r[0].Args.ID != 0 || r[1].Args.ID != 4 {
			t.Errorf("reads %+v", r)
		}
		mustDraw(t, c)
		if got := sent(c); len(got) != 1 || got[0] != osc52("abcd") {
			t.Errorf("sent %q", got)
		}
	})
}

// A read is given up, sending nothing, on a reply for another copy, one
// that makes no progress short of the end, one past the clipboard limit,
// or a failed call.
func TestProgramClipboardReadDropped(t *testing.T) {
	limit := clipboardLimit("")
	for name, reply := range map[string]func(off int) (string, error){
		"other copy": func(off int) (string, error) {
			id := 9
			if off > 0 {
				id = 10
			}
			return fmt.Sprintf(`{"id":%d,"data":"ab","total":4,"eof":false}`, id), nil
		},
		"no progress": func(int) (string, error) { return `{"id":9,"data":"","total":4,"eof":false}`, nil },
		"total too large": func(int) (string, error) {
			return fmt.Sprintf(`{"id":9,"data":"ab","total":%d,"eof":false}`, limit+1), nil
		},
		"too long": func(int) (string, error) {
			return fmt.Sprintf(`{"id":9,"data":%q,"total":4,"eof":false}`, strings.Repeat("x", limit/2+1)), nil
		},
		"refused": func(int) (string, error) { return "", &rex.APIError{Code: "not_found", Message: "no such copy"} },
	} {
		synctest.Test(t, func(t *testing.T) {
			c, rec := testClient(t, "ctrl+b")
			var reads atomic.Int32
			rec.answerFn[clipboardRead] = func(b []byte) (string, error) {
				var a readArgs
				json.Unmarshal(b, &a)
				reads.Add(1)
				return reply(a.Args.Offset)
			}
			c.handleEvent(clipEvent(map[string]any{"id": 9, "bytes": 4}))
			for range 4 {
				synctest.Wait()
				pump(c)
			}
			mustDraw(t, c)
			if len(sent(c)) != 0 || c.message != "" || reads.Load() > 2 {
				t.Errorf("%s: sent %d, message %q, %d reads", name, len(sent(c)), c.message, reads.Load())
			}
		})
	}
}

// A newer copy supersedes a read in progress: the stale read's replies
// are dropped, and nothing more is read for it.
func TestProgramClipboardReadSuperseded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "ctrl+b")
		srv := &clipServer{id: 9, text: "aaabbbccc", part: 3}
		srv.serve(rec)
		c.handleEvent(clipEvent(map[string]any{"id": 9, "bytes": 9}))
		synctest.Wait() // the first reply is posted
		c.handleEvent(clipEvent(map[string]any{"text": "new"}))
		for range 3 {
			synctest.Wait()
			pump(c)
		}
		mustDraw(t, c)
		if got := sent(c); len(got) != 1 || got[0] != osc52("new") || len(srv.reads()) != 1 {
			t.Errorf("sent %q, %d reads", got, len(srv.reads()))
		}
	})
}

// A user's copy drops the program copy queued before it, and the one
// being read: only the user's reaches the terminal.
func TestUserCopyDropsProgramCopy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "ctrl+b")
		c.handleEvent(clipEvent(map[string]any{"text": "program"}))
		if err := c.setClipboard("", []byte("user")); err != nil {
			t.Fatal(err)
		}
		mustDraw(t, c)
		if got := sent(c); len(got) != 1 || got[0] != osc52("user") {
			t.Errorf("queued: sent %q", got)
		}

		srv := &clipServer{id: 9, text: "aaabbbccc", part: 3}
		srv.serve(rec)
		c.handleEvent(clipEvent(map[string]any{"id": 9, "bytes": 9}))
		synctest.Wait()
		if err := c.setClipboard("", []byte("user 2")); err != nil {
			t.Fatal(err)
		}
		for range 3 {
			synctest.Wait()
			pump(c)
		}
		mustDraw(t, c)
		if got := sent(c); len(got) != 2 || got[1] != osc52("user 2") || len(srv.reads()) != 1 {
			t.Errorf("being read: sent %q, %d reads", got, len(srv.reads()))
		}
	})
}

// A clear, an unknown event, and an event from another creator send and
// read nothing; one with no creator named counts as the terminal's.
func TestProgramClipboardIgnored(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	for _, ev := range []rex.Event{
		clipEvent(map[string]any{"id": 2, "bytes": 0}),
		clipEvent(nil),
		blockEventFrom(terminalCreator, "clipboard_cleared", map[string]any{"text": "x"}),
		blockEventFrom("com.example.other", "clipboard_written", map[string]any{"text": "x"}),
		{Session: "other", Type: "block_event", Payload: clipEvent(map[string]any{"text": "x"}).Payload},
		{Session: "sess", Type: "block_event", Payload: json.RawMessage(`{"name":"clipboard_written","payload":7}`)},
	} {
		c.handleEvent(ev)
	}
	mustDraw(t, c)
	if len(sent(c)) != 0 || len(rec.requests) != 0 || c.message != "" {
		t.Errorf("sent %q, requests %v, message %q", sent(c), rec.requests, c.message)
	}
	c.handleEvent(blockEventFrom("", "clipboard_written", map[string]any{"text": "x"}))
	mustDraw(t, c)
	if got := sent(c); len(got) != 1 || got[0] != osc52("x") {
		t.Errorf("no creator: sent %q", got)
	}
}

// opScreen records the order of what is done to the screen.
type opScreen struct {
	ops     []string
	sendErr error
}

func (s *opScreen) Draw(f *render.Frame) error { s.ops = append(s.ops, "draw"); return nil }
func (s *opScreen) Invalidate()                { s.ops = append(s.ops, "invalidate") }
func (s *opScreen) Send(seq []byte) error {
	s.ops = append(s.ops, "send")
	return s.sendErr
}

// A failed Send makes the same frame a full repaint, and shows nothing;
// the next copy is sent as usual.
func TestProgramClipboardSendError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _ := testClient(t, "ctrl+b")
		scr := &opScreen{sendErr: errors.New("odd failure")}
		c.r = scr
		c.handleEvent(clipEvent(map[string]any{"text": "x"}))
		mustDraw(t, c)
		if got := strings.Join(scr.ops, ","); got != "send,invalidate,draw" || c.message != "" {
			t.Errorf("ops %s, message %q", got, c.message)
		}
		scr.ops, scr.sendErr = nil, nil
		time.Sleep(clipboardInterval)
		c.handleEvent(clipEvent(map[string]any{"text": "y"}))
		mustDraw(t, c)
		if got := strings.Join(scr.ops, ","); got != "send,draw" {
			t.Errorf("next copy: ops %s", got)
		}
	})
}

// A Send that finds the terminal gone detaches, as a failed draw does.
func TestProgramClipboardTerminalGone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t)
		_, finished := startLoop(t, c)
		synctest.Wait()
		c.r.(*fakeScreen).sendErr = syscall.EIO
		l.emit(clipEvent(map[string]any{"text": "x"}))
		settle(time.Second)
		if err, done := finished(); !done || !errors.Is(err, errDetached) {
			t.Errorf("finished %v, error %v", done, err)
		}
	})
}

// Nothing reaches the terminal once finish has begun: whatever is
// queued, or arrives, is dropped, and a read still out comes to nothing.
func TestNothingSentAfterFinish(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t)
		stop, _ := startLoop(t, c)
		synctest.Wait()
		// One sent, so the next waits for its timer.
		l.emit(clipEvent(map[string]any{"text": "one"}))
		settle(20 * time.Millisecond)
		l.emit(clipEvent(map[string]any{"text": "two"}))
		settle(20 * time.Millisecond)
		if got := sent(c); len(got) != 1 {
			t.Fatalf("before the end: sent %q", got)
		}
		stop()
		c.oob.put(outClipboard, []byte("late"), time.Time{})
		c.queueClipboard("b0", []byte("late"))
		settle(time.Second)
		if err := c.flushOOB(time.Now()); err != nil {
			t.Error(err)
		}
		if got := sent(c); len(got) != 1 || c.oob.seq[outClipboard] != nil {
			t.Errorf("after the end: sent %q, queued %q", got, c.oob.seq[outClipboard])
		}
	})
}

// A read the connection loses is dropped, and isn't one of the user's
// commands that "may not have run".
func TestProgramClipboardReadLost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t)
		f.setPlan(dialStep{})
		startLoop(t, c)
		synctest.Wait()
		gone := make(chan struct{})
		l.mu.Lock()
		l.answerFn[clipboardRead] = func([]byte) (string, error) {
			<-gone
			return "", rex.ErrConnLost
		}
		l.mu.Unlock()
		l.emit(clipEvent(map[string]any{"id": 9, "bytes": 9}))
		synctest.Wait()
		l.drop()
		close(gone)
		settle(time.Second)
		onLoop(t, c, func() {
			if m := c.statusModel(); c.rc.down || m.Message != "" || c.rc.lost != 0 {
				t.Errorf("after reconnecting: down %v, message %q, lost %d", c.rc.down, m.Message, c.rc.lost)
			}
		})
		if got := sent(c); len(got) != 0 {
			t.Errorf("sent %q", got)
		}
		if n := f.newest(); n == l {
			t.Error("didn't reconnect")
		}
	})
}

// A program's request to read the clipboard (OSC 52 with "?") is never
// answered: the pane mirror has no effects, so it sends nothing to the
// outer terminal and nothing to the server.
func TestPaneClipboardQueryUnanswered(t *testing.T) {
	c, rec := copyClient(t)
	c.handleChunk(chunk{block: "b0", data: []byte("\x1b]52;c;?\a\x1b]52;;?\x1b\\")})
	if err := c.panes["b0"].err; err != nil {
		t.Fatal(err)
	}
	mustDraw(t, c)
	if len(sent(c)) != 0 || len(rec.calls) != 0 || len(rec.requests) != 0 {
		t.Errorf("sent %q, calls %v, requests %v", sent(c), rec.calls, rec.requests)
	}
}

// put replaces the queued sequence but never moves its time later: an
// earlier time stays, and an earlier one replaces a later. Once the slot
// is empty, a put takes its own time.
func TestOutboxPut(t *testing.T) {
	var o outbox
	t0 := time.Unix(1000, 0)
	o.put(outClipboard, []byte("a"), t0)
	o.put(outClipboard, []byte("b"), t0.Add(time.Second))
	if string(o.seq[outClipboard]) != "b" || !o.notBefore[outClipboard].Equal(t0) {
		t.Errorf("later put: %q at %v, want b at %v", o.seq[outClipboard], o.notBefore[outClipboard], t0)
	}
	o.put(outClipboard, []byte("c"), t0.Add(-time.Second))
	if string(o.seq[outClipboard]) != "c" || !o.notBefore[outClipboard].Equal(t0.Add(-time.Second)) {
		t.Errorf("earlier put: %q at %v", o.seq[outClipboard], o.notBefore[outClipboard])
	}
	o.drop(outClipboard)
	o.put(outClipboard, []byte("d"), t0.Add(time.Hour))
	if !o.notBefore[outClipboard].Equal(t0.Add(time.Hour)) || o.seq[outTitle] != nil {
		t.Errorf("after drop: at %v", o.notBefore[outClipboard])
	}
}

// Every copy settled at once supersedes an older copy queued for pacing:
// a refused size, a clear, a copy clipboardSeq refuses, a bad size, and
// an event that doesn't decode. The older copy is never sent.
func TestSettledCopySupersedesQueued(t *testing.T) {
	limit := clipboardLimit("")
	for name, p := range map[string]any{
		"too large":  map[string]any{"id": 3, "bytes": limit + 1},
		"clear":      map[string]any{"id": 3},
		"refused":    map[string]any{"text": strings.Repeat("x", limit+1), "bytes": limit + 1},
		"bad size":   map[string]any{"id": 3, "bytes": -5},
		"bad event":  "not an object",
		"bad fields": map[string]any{"text": 7},
	} {
		synctest.Test(t, func(t *testing.T) {
			c, rec := testClient(t, "ctrl+b")
			c.handleEvent(clipEvent(map[string]any{"text": "A"}))
			mustDraw(t, c)
			c.handleEvent(clipEvent(map[string]any{"text": "B"})) // waits for pacing
			mustDraw(t, c)
			b, _ := json.Marshal(map[string]any{"block_id": "b0", "creator_name": terminalCreator, "name": "clipboard_written", "payload": p})
			c.handleEvent(rex.Event{Session: "sess", Type: "block_event", Payload: b})
			time.Sleep(time.Second)
			synctest.Wait()
			pump(c)
			mustDraw(t, c)
			if got := sent(c); len(got) != 1 || got[0] != osc52("A") || len(rec.requests) != 0 || c.message != "" {
				t.Errorf("%s: sent %q, requests %v, message %q", name, got, rec.requests, c.message)
			}
		})
	}
}

// gatedClipServer answers clipboard_read for copies by ID ("copy <id>",
// or texts[id]), parts at most part bytes long, holding each reply until
// the test sends on release (when gated) and recording each call.
type gatedClipServer struct {
	mu      sync.Mutex
	texts   map[int64]string
	part    int
	gated   bool
	release chan struct{}
	calls   []readArgs
	delay   time.Duration
}

func (s *gatedClipServer) text(id int64) string {
	if t, ok := s.texts[id]; ok {
		return t
	}
	return fmt.Sprintf("copy %03d", id)
}

func (s *gatedClipServer) serve(l *fakeLink) {
	s.release = make(chan struct{})
	l.mu.Lock()
	defer l.mu.Unlock()
	l.answerFn[clipboardRead] = func(b []byte) (string, error) {
		var a readArgs
		json.Unmarshal(b, &a)
		s.mu.Lock()
		s.calls = append(s.calls, a)
		gated, delay := s.gated, s.delay
		s.mu.Unlock()
		if gated {
			<-s.release
		}
		time.Sleep(delay)
		id := a.Args.ID
		if id == 0 {
			id = 99
		}
		text := s.text(id)
		end := min(a.Args.Offset+s.part, len(text))
		r, _ := json.Marshal(map[string]any{"id": id, "data": text[a.Args.Offset:end], "total": len(text), "eof": end == len(text)})
		return string(r), nil
	}
}

func (s *gatedClipServer) reads() []readArgs {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]readArgs(nil), s.calls...)
}

// sentTexts decodes the OSC 52 sequences sent so far.
func sentTexts(t *testing.T, c *Client) []string {
	t.Helper()
	var out []string
	for _, seq := range sent(c) {
		b64, ok := strings.CutPrefix(seq, "\x1b]52;;")
		b64, ok2 := strings.CutSuffix(b64, "\a")
		text, err := base64.StdEncoding.DecodeString(b64)
		if !ok || !ok2 || err != nil {
			t.Fatalf("sent %q", seq)
		}
		out = append(out, string(text))
	}
	return out
}

// A steady stream of copies that each take several reads still gets
// copies through: a read that has started finishes, and the newest copy
// waiting is read next. Once the stream stops, the newest lands last.
// Copies arrive in order, never an older after a newer.
func TestProgramClipboardReadsDontStarve(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t)
		srv := &gatedClipServer{part: 3, delay: 30 * time.Millisecond}
		srv.serve(l)
		startLoop(t, c)
		synctest.Wait()
		const n = 40
		for id := 1; id <= n; id++ {
			l.emit(clipEvent(map[string]any{"id": id, "bytes": 8}))
			settle(50 * time.Millisecond)
		}
		settle(time.Second)
		got := sentTexts(t, c)
		if len(got) < 10 || got[len(got)-1] != fmt.Sprintf("copy %03d", n) {
			t.Fatalf("sent %d copies, the last %q: %q", len(got), got[len(got)-1:], got)
		}
		for i := 1; i < len(got); i++ {
			if got[i] <= got[i-1] {
				t.Errorf("copy %q sent after %q", got[i], got[i-1])
			}
		}
		// Every read that started finished: three parts each.
		if r := len(srv.reads()); r > 3*n || r%3 != 0 {
			t.Errorf("%d reads for %d copies", r, n)
		}
	})
}

// startChain has b0's copy 1 being read, held at its first reply, with
// copy 2 pending behind it.
func startChain(t *testing.T, c *Client, l *fakeLink) *gatedClipServer {
	t.Helper()
	srv := &gatedClipServer{part: 3, gated: true}
	srv.serve(l)
	c.handleEvent(clipEvent(map[string]any{"id": 1, "bytes": 8}))
	c.handleEvent(clipEvent(map[string]any{"id": 2, "bytes": 8}))
	synctest.Wait()
	if r := srv.reads(); len(r) != 1 || r[0].Args.ID != 1 || c.clip.reading == nil || c.clip.next == nil || c.clip.next.id != 2 {
		t.Fatalf("reads %+v, reading %v, next %+v", r, c.clip.reading, c.clip.next)
	}
	return srv
}

// releaseAll lets every held reply through, for d.
func releaseAll(c *Client, srv *gatedClipServer, d time.Duration) {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		select {
		case srv.release <- struct{}{}:
		default:
		}
		synctest.Wait()
		pump(c)
		time.Sleep(time.Millisecond)
	}
}

// A read finishes though a newer copy to read came meanwhile; then the
// newer one is read, and both are sent in order.
func TestProgramClipboardReadThenPending(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "ctrl+b")
		srv := startChain(t, c, rec)
		for range 300 { // a frame each millisecond
			select {
			case srv.release <- struct{}{}:
			default:
			}
			synctest.Wait()
			pump(c)
			mustDraw(t, c)
			time.Sleep(time.Millisecond)
		}
		if got := sentTexts(t, c); strings.Join(got, ",") != "copy 001,copy 002" || len(srv.reads()) != 6 {
			t.Errorf("sent %q, %d reads", got, len(srv.reads()))
		}
	})
}

// A copy with text, a clear, or a user's copy during a read with one
// pending supersedes both: the read's replies are thrown away, the
// pending one is never read, and only the newer copy is sent.
func TestSettledCopyDuringRead(t *testing.T) {
	for _, what := range []string{"text", "clear", "user"} {
		synctest.Test(t, func(t *testing.T) {
			c, rec := testClient(t, "ctrl+b")
			srv := startChain(t, c, rec)
			want := ""
			switch what {
			case "text":
				c.handleEvent(clipEvent(map[string]any{"text": "new"}))
				want = "new"
			case "clear":
				c.handleEvent(clipEvent(map[string]any{"id": 3}))
			case "user":
				if err := c.setClipboard("", []byte("user")); err != nil {
					t.Fatal(err)
				}
				want = "user"
			}
			releaseAll(c, srv, 50*time.Millisecond)
			time.Sleep(time.Second)
			mustDraw(t, c)
			if got := strings.Join(sentTexts(t, c), ","); got != want || len(srv.reads()) != 1 {
				t.Errorf("%s: sent %q, want %q; %d reads", what, got, want, len(srv.reads()))
			}
		})
	}
}

// A session switch takes the reads with it: their replies are dropped,
// the pending one is never read, nothing is sent.
func TestProgramClipboardReadSessionSwitch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "ctrl+b")
		srv := startChain(t, c, rec)
		c.setSession(newSessionState("sess", testView()))
		releaseAll(c, srv, 50*time.Millisecond)
		time.Sleep(time.Second)
		mustDraw(t, c)
		if len(sent(c)) != 0 || len(srv.reads()) != 1 || c.clip.reading != nil || c.clip.next != nil {
			t.Errorf("sent %q, %d reads, reading %v", sent(c), len(srv.reads()), c.clip.reading)
		}
	})
}

// A lost connection forgets the program reads, running and pending,
// whether the running read's failure reaches the loop before the loss or
// after: no clipboard_read goes out on the dead link, while down, or on
// the new link for those copies; nothing is shown. A copy made after the
// reconnect is read and sent as usual, for a resumed client and a new
// one.
func TestProgramClipboardReadConnLost(t *testing.T) {
	reads := func(l *fakeLink) int {
		n := 0
		for _, m := range l.requested() {
			if m == clipboardRead {
				n++
			}
		}
		return n
	}
	for _, newClient := range []bool{false, true} {
		for _, failFirst := range []bool{false, true} {
			synctest.Test(t, func(t *testing.T) {
				what := fmt.Sprintf("new client %v, failure first %v", newClient, failFirst)
				c, f, l := loopClient(t)
				f.setPlan(dialStep{}, dialStep{forget: newClient})
				lost := make(chan struct{})
				l.mu.Lock()
				l.answerFn[clipboardRead] = func([]byte) (string, error) {
					<-lost
					return "", fmt.Errorf("%s: %w", clipboardRead, rex.ErrConnLost)
				}
				l.mu.Unlock()
				startLoop(t, c)
				synctest.Wait()
				l.emit(clipEvent(map[string]any{"id": 9, "bytes": 8}))
				l.emit(clipEvent(map[string]any{"id": 10, "bytes": 8}))
				synctest.Wait()
				forgotten := func() {
					onLoop(t, c, func() {
						if c.clip.reading != nil || c.clip.next != nil {
							t.Errorf("%s: while down, reading %v, next %v", what, c.clip.reading, c.clip.next)
						}
					})
				}
				if failFirst {
					close(lost)
					synctest.Wait()
					l.drop()
					synctest.Wait()
					forgotten()
				} else {
					l.drop()
					synctest.Wait()
					forgotten() // by connLost, the read's failure still out
					close(lost)
				}
				synctest.Wait()
				settle(time.Second)
				n := f.newest()
				if n == l || n.Resumed() == newClient {
					t.Fatalf("%s: didn't reconnect as expected (resumed %v)", what, n.Resumed())
				}
				srv := &gatedClipServer{part: 3}
				srv.serve(n)
				settle(time.Second)
				if r := reads(l); r != 1 || len(srv.reads()) != 0 || len(sent(c)) != 0 {
					t.Errorf("%s: %d reads on the old link, %+v on the new, sent %q", what, r, srv.reads(), sent(c))
				}
				onLoop(t, c, func() {
					if m := c.statusModel(); m.Message != "" || c.rc.lost != 0 || c.rc.down {
						t.Errorf("%s: message %q, %d lost, down %v", what, m.Message, c.rc.lost, c.rc.down)
					}
				})
				n.emit(clipEvent(map[string]any{"id": 11, "bytes": 8}))
				settle(time.Second)
				if got := strings.Join(sentTexts(t, c), ","); got != "copy 011" {
					t.Errorf("%s: after the reconnect, sent %q", what, got)
				}
			})
		}
	}
}

// Without a connection no read starts: a copy to read is forgotten.
func TestProgramClipboardReadOffline(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	c.setLink(nil, "")
	c.wantClipboard(clipTarget{block: "b0", id: 3})
	if c.clip.reading != nil || c.clip.next != nil {
		t.Errorf("reading %v, next %v", c.clip.reading, c.clip.next)
	}
}

// Nothing is sent once finish has begun, though a read and a pending
// read were out.
func TestProgramClipboardReadFinish(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t)
		srv := &gatedClipServer{part: 3, gated: true}
		srv.serve(l)
		stop, _ := startLoop(t, c)
		synctest.Wait()
		l.emit(clipEvent(map[string]any{"id": 1, "bytes": 8}))
		l.emit(clipEvent(map[string]any{"id": 2, "bytes": 8}))
		synctest.Wait()
		stop()
		for range 10 {
			select {
			case srv.release <- struct{}{}:
			default:
			}
			settle(10 * time.Millisecond)
		}
		if len(sent(c)) != 0 || len(srv.reads()) != 1 {
			t.Errorf("sent %q, %d reads", sent(c), len(srv.reads()))
		}
	})
}

// A server that sends tiny parts can't drag a read out: it stops after
// maxClipboardParts, sending nothing, and the pending read goes on.
func TestProgramClipboardReadPartCap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "ctrl+b")
		long := strings.Repeat("x", 100)
		srv := &gatedClipServer{part: 1, texts: map[int64]string{1: long}}
		srv.serve(rec)
		c.handleEvent(clipEvent(map[string]any{"id": 1, "bytes": 100}))
		for range 30 {
			synctest.Wait()
			pump(c)
		}
		want := maxClipboardParts(100, clipboardReadSize(65536))
		if r := len(srv.reads()); r != want || want != 14 || c.clip.reading != nil {
			t.Errorf("%d reads, want %d", r, want)
		}
		mustDraw(t, c)
		if len(sent(c)) != 0 {
			t.Errorf("sent %q", sent(c))
		}
		// 1-byte parts of a short copy are fine.
		srv.texts[2] = "abcdefghi"
		c.handleEvent(clipEvent(map[string]any{"id": 2, "bytes": 9}))
		for range 30 {
			synctest.Wait()
			pump(c)
		}
		mustDraw(t, c)
		if got := strings.Join(sentTexts(t, c), ","); got != "abcdefghi" {
			t.Errorf("short copy: sent %q", got)
		}
	})
}

// A dropped clipboard_written of this session's terminal block reads the
// block's newest copy, behind a running read like any copy to read;
// other dropped events are skipped.
func TestEventDroppedClipboard(t *testing.T) {
	dropped := func(p map[string]any) rex.Event {
		b, _ := json.Marshal(p)
		return rex.Event{Type: "event_dropped", Payload: b}
	}
	clip := func(over map[string]any) map[string]any {
		p := map[string]any{"event_type": "block_event", "session_id": "sess", "block_id": "b2",
			"creator_name": terminalCreator, "block_event_name": "clipboard_written", "size": 2000000}
		for k, v := range over {
			p[k] = v
		}
		return p
	}
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "ctrl+b")
		srv := &gatedClipServer{part: 4, gated: true}
		srv.serve(rec)
		c.handleEvent(clipEvent(map[string]any{"id": 1, "bytes": 8}))
		synctest.Wait()
		for _, p := range []map[string]any{
			clip(map[string]any{"session_id": "other"}),
			clip(map[string]any{"block_event_name": "bell"}),
			clip(map[string]any{"event_type": "session_view_changed"}),
			clip(map[string]any{"creator_name": "com.example.other"}),
			clip(map[string]any{"block_id": ""}),
		} {
			c.handleEvent(dropped(p))
		}
		if c.clip.next != nil || len(srv.reads()) != 1 {
			t.Fatalf("skipped events: next %+v, reads %+v", c.clip.next, srv.reads())
		}
		c.handleEvent(dropped(clip(nil)))
		synctest.Wait()
		if n := c.clip.next; n == nil || *n != (clipTarget{block: "b2"}) || len(srv.reads()) != 1 {
			t.Fatalf("next %+v, reads %+v", n, srv.reads())
		}
		for range 300 { // a frame each millisecond
			select {
			case srv.release <- struct{}{}:
			default:
			}
			synctest.Wait()
			pump(c)
			mustDraw(t, c)
			time.Sleep(time.Millisecond)
		}
		var got []string
		for _, r := range srv.reads() {
			got = append(got, fmt.Sprintf("%s:%d@%d", r.BlockID, r.Args.ID, r.Args.Offset))
		}
		if strings.Join(got, " ") != "b0:1@0 b0:1@4 b2:0@0 b2:99@4" {
			t.Errorf("reads %q", got)
		}
		if got := strings.Join(sentTexts(t, c), ","); got != "copy 001,copy 099" {
			t.Errorf("sent %q", got)
		}
	})
}
