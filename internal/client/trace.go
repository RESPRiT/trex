package client

// Trace mode: with TREX_TRACE=<path>, trex appends a line to that file
// (created 0600) for each step of an input's way to the server and of a
// frame's way to the terminal, so that key-to-echo time can be split up
// and its spread measured. Unset, c.tr is nil and every trace site is one
// nil check.
//
// The trace holds counts, durations, kinds and protocol method names,
// never the bytes typed or pasted, pane output, labels or titles.
//
// Format: one event per line, space-separated. The first field is the
// event's time in nanoseconds since the trace started (monotonic clock),
// the second its kind, then key=value fields, each value an integer
// (durations in nanoseconds, flags 0 or 1) or a word of [a-z0-9._-].
// Lines are written as events complete, so a line can come after one
// with a later time (an ev after the reqs it caused, a resp before its
// sent): sort by the first field. Kinds and their fields:
//
//	start   wall=<unix ns> pid=<n> v=1          the trace began
//	in      i=<input> n=<bytes> q=<ns>          bytes read from the terminal: q from the read to the loop taking them; eof=1 at the end
//	ev      i=<input> k=<kind> [a=<act>] [n=<bytes>] d=<ns> age=<ns>
//	                                            a decoded input, timed at the start of its handling:
//	                                            k key|keyup|mouse|paste|pastemark|focus|blur|other;
//	                                            a fwd (sent to the pane) | bind | prefix | mode (pane-mode binding) |
//	                                            overlay | rexact (Rex Lua action) | drop | detach;
//	                                            n a paste's byte count; d the loop's time handling it;
//	                                            age from its bytes' read to the start of its handling
//	req     id=<n> m=<method> i=<input> w=0|1   a request: i the input being handled (0 none; for w=1,
//	                                            made off the loop, only roughly); w=1 if the sender waits for its answer (Call)
//	sent    id=<n> d=<ns>                       a w=0 request's send returned: d the time the loop spent sending (encode and
//	                                            socket write, and the trace's own formatting of the req line)
//	resp    id=<n> m=<method> rtt=<ns> err=0|1  its answer reached trex (on the connection's read goroutine)
//	sev     t=<type>                            a server event reached the loop
//	out     k=data|restart|end n=<bytes> f=0|1 q=<ns>
//	                                            a pane stream message reached the loop: f the focused pane's;
//	                                            q from the stream read to the loop taking it
//	dirty   why=<cause>                         the loop first saw a frame needed; cause is what the loop last
//	                                            handled: start|input|out|out-f|sev|reply|timer|posted|opened|winch|asyncerr|reconnect|links
//	wait    why=gap d=<ns>                      a frame deferred by frame pacing (frameGap) for d; an echo
//	                                            can cut the wait short: its frame says echo=1
//	wait    why=hold f=0|1                      a pane's output held by its program (mode 2026): no frame for it
//	frame   lat=<ns> drain=<ns> dn=<n> cut=0|1 build=<ns> style=<ns> styles=<n> oob=<ns> write=<ns>
//	        bytes=<n> rows=<n> full=0|1 read=<n> gc=<n> alloc=<bytes> [echo=1]
//	                                            a frame, timed at its start: lat from dirty to the start; drain the time
//	                                            spent handling ready input once it was due, over dn items, cut=1 if drainMax
//	                                            ended that; build the time building it (draw minus oob and write);
//	                                            style the part of build in status-style and border-style expansion, styles
//	                                            the formats expanded; oob the out-of-band writes (title, bells, OSC 52);
//	                                            write the frame's write to the terminal, bytes its size; rows the rows
//	                                            the renderer compared as changed; full=1 for a full redraw; read the pane
//	                                            rows read from libghostty; gc the GC cycles and alloc the bytes allocated
//	                                            since the last frame; echo=1 if the pacing would have
//	                                            deferred it but an input's echo (echoState) drew it at once
//	end                                         the trace ended (detach or exit)

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"os"
	"runtime/metrics"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/input"
	"github.com/RESPRiT/trex/internal/render"
	"github.com/RESPRiT/trex/internal/rex"
)

// traceFlushEvery is how long a trace line waits in memory at most
// before it is written. A variable so tests can name it.
var traceFlushEvery = 100 * time.Millisecond

// tracer writes the trace. Lines are buffered and written by a timer
// (flush), never by the goroutine that made them. Events come from the
// loop and from the connection's goroutines, so the buffer is locked;
// the fields marked loop only are the loop's.
type tracer struct {
	t0 time.Time

	mu     sync.Mutex
	buf    []byte
	line   int // where the line being written starts in buf
	spare  []byte
	timer  *time.Timer
	armed  bool
	closed bool

	wmu    sync.Mutex // held while writing to f; taken before mu, never while mu is held
	f      io.WriteCloser
	shut   bool        // f is closed (wmu)
	failed atomic.Bool // a write failed: the trace stops

	seq atomic.Uint64 // request IDs
	cur atomic.Uint64 // the input being handled, 0 for none (the loop sets it)

	// Loop only.
	inputs  uint64    // inputs numbered so far
	readAt  time.Time // when the bytes being handled were read
	cause   string    // what the loop handled last (see dirty)
	act     string    // what the input being handled became (see ev)
	drained int       // items handled while a frame was due
	drain   time.Duration
	cut     bool
	echo    bool          // the frame is drawn at once for an echo (echoState)
	styleNs time.Duration // style expansion in this frame
	oobNs   time.Duration
	rows    uint64 // PaneDrawer rows read, as of the last frame
	expands int    // c.styleExpands as of the last frame
	gc      []metrics.Sample
	gcLast  [2]uint64
}

// openTrace opens the trace at path, or returns nil for "" or a file it
// can't open (logged: tracing must not keep trex from attaching).
//
// TODO: a FIFO at path blocks startup in the open until a reader comes;
// an existing file keeps its mode (0600 applies only to a new one), and
// a symlink at path is followed.
func openTrace(path string) *tracer {
	if path == "" {
		return nil
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		log.Printf("trace: %v", err)
		return nil
	}
	return newTracer(f)
}

func newTracer(f io.WriteCloser) *tracer {
	t := &tracer{t0: time.Now(), f: f, buf: make([]byte, 0, 64<<10), cause: "start"}
	t.gc = []metrics.Sample{{Name: "/gc/cycles/total:gc-cycles"}, {Name: "/gc/heap/allocs:bytes"}}
	metrics.Read(t.gc)
	t.gcLast = [2]uint64{gcValue(t.gc[0]), gcValue(t.gc[1])}
	t.begin(t.t0, "start").i("wall", t.t0.UnixNano()).i("pid", int64(os.Getpid())).i("v", 1).end()
	return t
}

func gcValue(s metrics.Sample) uint64 {
	if s.Value.Kind() == metrics.KindUint64 {
		return s.Value.Uint64()
	}
	return 0
}

// close writes what is buffered, ends the trace and closes the file.
// Events after it are dropped. A nil tracer does nothing.
//
// TODO: a stop signal that trex can't finish in time for (stopDeadline)
// exits the process without it, losing up to traceFlushEvery of lines.
func (t *tracer) close() {
	if t == nil {
		return
	}
	t.markEnd()
	t.flush()
	t.wmu.Lock()
	t.shut = true
	t.f.Close()
	t.wmu.Unlock()
}

// markEnd writes the end line and closes the buffer to further lines,
// in one hold of the lock, so no line lands after end.
func (t *tracer) markEnd() {
	t.begin(time.Now(), "end")
	t.buf = append(t.buf, '\n')
	t.closed = true
	if t.timer != nil {
		t.timer.Stop()
	}
	t.mu.Unlock()
}

// begin starts a line for an event at at, locking the buffer until end.
//
// TODO: the fields between begin and end must not panic (they don't: they
// only append), or the lock stays held and close deadlocks.
func (t *tracer) begin(at time.Time, kind string) *tracer {
	t.mu.Lock()
	t.line = len(t.buf)
	t.buf = strconv.AppendInt(t.buf, int64(at.Sub(t.t0)), 10)
	t.buf = append(t.buf, ' ')
	t.buf = append(t.buf, kind...)
	return t
}

func (t *tracer) key(k string) {
	t.buf = append(t.buf, ' ')
	t.buf = append(t.buf, k...)
	t.buf = append(t.buf, '=')
}

// i adds an integer field.
func (t *tracer) i(k string, v int64) *tracer {
	t.key(k)
	t.buf = strconv.AppendInt(t.buf, v, 10)
	return t
}

// u adds an unsigned integer field.
func (t *tracer) u(k string, v uint64) *tracer {
	t.key(k)
	t.buf = strconv.AppendUint(t.buf, v, 10)
	return t
}

// d adds a duration field, in nanoseconds.
func (t *tracer) d(k string, v time.Duration) *tracer { return t.i(k, int64(v)) }

// b adds a flag field, 0 or 1.
func (t *tracer) b(k string, v bool) *tracer {
	t.key(k)
	if v {
		t.buf = append(t.buf, '1')
	} else {
		t.buf = append(t.buf, '0')
	}
	return t
}

// s adds a word field. Only words trex itself names (kinds, causes,
// protocol method and event names) may go here, never anything typed or
// shown. traceWord only keeps the line format parseable (anything but
// [a-z0-9._-] becomes ?); it is not a privacy safety net: a lowercase
// word passes it whatever it came from.
func (t *tracer) s(k, v string) *tracer {
	t.key(k)
	t.buf = append(t.buf, traceWord(v)...)
	return t
}

// end ends the line, and arms the flush if it isn't armed. Once the
// trace is closed or has failed, it drops this line alone.
//
// TODO: if a write blocks (a trace file on a hung filesystem), the
// buffer grows without bound meanwhile.
func (t *tracer) end() {
	t.buf = append(t.buf, '\n')
	if t.closed || t.failed.Load() {
		t.buf = t.buf[:t.line]
	} else if !t.armed {
		t.armed = true
		if t.timer == nil {
			t.timer = time.AfterFunc(traceFlushEvery, t.flush)
		} else {
			t.timer.Reset(traceFlushEvery)
		}
	}
	t.mu.Unlock()
}

// flush writes the buffer, off the lock that events take. It holds wmu
// from taking the buffer to writing it, so flushes write in the order
// they took their buffers, and close's flush can't overtake one that
// has taken lines. A write error stops the trace, logged once; trex
// goes on.
func (t *tracer) flush() {
	t.wmu.Lock()
	defer t.wmu.Unlock()
	t.mu.Lock()
	b := t.buf
	t.buf, t.spare = t.spare[:0], nil
	t.armed = false
	t.mu.Unlock()
	if len(b) > 0 && !t.shut && !t.failed.Load() {
		if _, err := t.f.Write(b); err != nil {
			t.failed.Store(true)
			log.Printf("trace: %v: tracing stopped", err)
		}
	}
	t.mu.Lock()
	if t.spare == nil {
		t.spare = b[:0]
	}
	t.mu.Unlock()
}

// traceWord is w if it is a word of [a-z0-9._-] (at most 64 bytes),
// else "?".
func traceWord(w string) string {
	if len(w) == 0 || len(w) > 64 {
		return "?"
	}
	for i := 0; i < len(w); i++ {
		c := w[i]
		if !('a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '.' || c == '_' || c == '-') {
			return "?"
		}
	}
	return w
}

// traceCause notes what the loop is handling, for the next dirty line.
func (c *Client) traceCause(why string) {
	if c.tr != nil {
		c.tr.cause = why
	}
}

// traceAct notes what the input being handled became, for its ev line.
func (c *Client) traceAct(act string) {
	if c.tr != nil {
		c.tr.act = act
	}
}

// traceKind is an input event's kind, for its ev line.
func traceKind(ev uv.Event) string {
	switch ev.(type) {
	case uv.KeyPressEvent:
		return "key"
	case uv.KeyReleaseEvent:
		return "keyup"
	case uv.MouseEvent:
		return "mouse"
	case uv.PasteEvent:
		return "paste"
	case uv.PasteStartEvent, uv.PasteEndEvent, input.PasteEnd:
		return "pastemark"
	case uv.FocusEvent:
		return "focus"
	case uv.BlurEvent:
		return "blur"
	}
	return "other"
}

// TODO: a mouse event's ev line has no a= (what handleMouse made of it:
// a gesture, a forwarded event, a binding); its requests show in req.
//
// tracedInput is handleInput in trace mode: it handles ev, and writes
// its ev line (bytes from the terminal write theirs in feedInput). An
// event that comes with no bytes being handled (one the parser settled
// at its deadline, a lone Escape say) is numbered as an input of its own.
func (c *Client) tracedInput(ev uv.Event) {
	tr := c.tr
	if _, raw := ev.(rawInput); raw {
		c.handleInputNow(ev)
		return
	}
	own := tr.cur.Load() == 0
	if own {
		tr.inputs++
		tr.cur.Store(tr.inputs)
	}
	id := tr.cur.Load()
	tr.cause, tr.act = "input", ""
	t0 := time.Now()
	c.handleInputNow(ev)
	d := time.Since(t0)
	l := tr.begin(t0, "ev").u("i", id).s("k", traceKind(ev))
	if tr.act != "" {
		l.s("a", tr.act)
	}
	if p, ok := ev.(uv.PasteEvent); ok {
		l.i("n", int64(len(p.Content)))
	}
	l.d("d", d)
	if !tr.readAt.IsZero() {
		l.d("age", t0.Sub(tr.readAt))
	}
	l.end()
	if own {
		tr.cur.Store(0)
	}
}

// traceChunk writes a stream message's out line.
func (c *Client) traceChunk(ch chunk) {
	tr := c.tr
	now := time.Now()
	kind := "data"
	switch ch.err.(type) {
	case nil:
	case *rex.RestartError:
		kind = "restart"
	default:
		kind = "end"
	}
	f := ch.block == c.focusedBlock()
	l := tr.begin(now, "out").s("k", kind).i("n", int64(len(ch.data))).b("f", f)
	if !ch.at.IsZero() {
		l.d("q", now.Sub(ch.at))
	}
	l.end()
	tr.cause = "out"
	if f {
		tr.cause = "out-f"
	}
}

// drawStatser is a screen that reports its last Draw (render.Renderer).
type drawStatser interface{ LastDraw() render.DrawStats }

// traceFrame writes a frame's line: it started at start (the frame was
// marked dirty at dirtyAt) and ended at end.
func (c *Client) traceFrame(start, end, dirtyAt time.Time) {
	tr := c.tr
	var st render.DrawStats
	if s, ok := c.r.(drawStatser); ok {
		st = s.LastDraw()
	}
	var rows uint64
	if c.pd != nil {
		rows = c.pd.RowsRead()
	}
	metrics.Read(tr.gc)
	gc, alloc := gcValue(tr.gc[0]), gcValue(tr.gc[1])
	l := tr.begin(start, "frame")
	if !dirtyAt.IsZero() {
		l.d("lat", start.Sub(dirtyAt))
	}
	l.d("drain", tr.drain).i("dn", int64(tr.drained)).b("cut", tr.cut).
		d("build", end.Sub(start)-tr.oobNs-st.Write).d("style", tr.styleNs).i("styles", int64(c.styleExpands-tr.expands)).
		d("oob", tr.oobNs).d("write", st.Write).i("bytes", int64(st.Bytes)).i("rows", int64(st.Rows)).b("full", st.Full).
		u("read", rows-tr.rows).u("gc", gc-tr.gcLast[0]).u("alloc", alloc-tr.gcLast[1])
	if tr.echo {
		l.b("echo", true)
	}
	l.end()
	tr.rows, tr.expands, tr.gcLast = rows, c.styleExpands, [2]uint64{gc, alloc}
	tr.styleNs, tr.oobNs, tr.drain, tr.drained, tr.cut, tr.echo = 0, 0, 0, 0, false, false
}

// traceLink is a link that traces its requests (req, sent, resp). setLink
// installs it over every link while tracing.
type traceLink struct {
	link
	tr *tracer
}

func (l traceLink) Go(method string, payload any) { l.GoThen(method, payload, nil) }

// GoThen traces the request, the time its send took, and its answer;
// a Go is a GoThen with no then of its own, as on rex.Conn.
func (l traceLink) GoThen(method string, payload any, then func(json.RawMessage, error)) {
	tr := l.tr
	id := tr.seq.Add(1)
	start := time.Now()
	tr.begin(start, "req").u("id", id).s("m", method).u("i", tr.cur.Load()).i("w", 0).end()
	l.link.GoThen(method, payload, func(r json.RawMessage, err error) {
		tr.begin(time.Now(), "resp").u("id", id).s("m", method).d("rtt", time.Since(start)).b("err", err != nil).end()
		if then != nil {
			then(r, err)
		}
	})
	tr.begin(time.Now(), "sent").u("id", id).d("d", time.Since(start)).end()
}

// Call traces the request and its answer; the caller waits for it.
//
// TODO: request() makes its Call off the loop, so i= is whatever input
// the loop is handling when the goroutine gets there, not the one that
// asked; pass the input ID through request to fix it.
func (l traceLink) Call(ctx context.Context, method string, payload, out any) error {
	tr := l.tr
	id := tr.seq.Add(1)
	start := time.Now()
	tr.begin(start, "req").u("id", id).s("m", method).u("i", tr.cur.Load()).i("w", 1).end()
	err := l.link.Call(ctx, method, payload, out)
	tr.begin(time.Now(), "resp").u("id", id).s("m", method).d("rtt", time.Since(start)).b("err", err != nil).end()
	return err
}
