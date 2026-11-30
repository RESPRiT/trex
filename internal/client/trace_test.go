package client

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/RESPRiT/trex/internal/render"
)

// traceBuf is a trace file in memory.
type traceBuf struct {
	mu     sync.Mutex
	b      bytes.Buffer
	err    error // Write fails with this, if set
	writes int
	closed bool
}

func (b *traceBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.writes++
	if b.err != nil {
		return 0, b.err
	}
	return b.b.Write(p)
}

func (b *traceBuf) Close() error {
	b.mu.Lock()
	b.closed = true
	b.mu.Unlock()
	return nil
}

// counts reports the writes made and whether the file is closed.
func (b *traceBuf) counts() (writes int, closed bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.writes, b.closed
}

func (b *traceBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// statScreen is a timedScreen that reports its renderer's LastDraw, as
// the real terminal does in trace mode.
type statScreen struct{ *timedScreen }

func (s statScreen) LastDraw() render.DrawStats { return s.r.LastDraw() }

// traceLoopClient is drawLoopClient with a trace on from the start.
func traceLoopClient(t *testing.T) (*Client, *fakeRex, *traceBuf, func() error) {
	t.Helper()
	c, err := newClient(Options{Prefix: "ctrl+b"})
	if err != nil {
		t.Fatal(err)
	}
	buf := &traceBuf{}
	c.tr = newTracer(buf)
	f := newFakeRex(t, c)
	f.start()
	f.mu.Lock()
	l := f.newLink(false, "me")
	v := f.view()
	f.mu.Unlock()
	c.setLink(l, "me")
	c.rc.last, c.rc.upSince = c.link, time.Now()
	c.setSession(newSessionState("sess", &v))
	addDrawer(t, c)
	scr := statScreen{newTimedScreen()}
	scr.r.Timed = true
	c.r = scr
	c.w, c.h = 40, 10
	stop, _ := startLoop(t, c)
	synctest.Wait()
	f.mustStream(t, "b0", 0).data <- snapshot(t, "$ ")
	f.mustStream(t, "b2", 0).data <- snapshot(t, "% ")
	settle(time.Second)
	return c, f, buf, stop
}

// traceLine is a parsed trace line.
type traceLine struct {
	at     int64
	kind   string
	fields map[string]string
}

var traceLineRE = regexp.MustCompile(`^[0-9]+ [a-z]+( [a-z]+=([0-9-]+|[a-z0-9._?-]+))*$`)

func parseTrace(t *testing.T, s string) []traceLine {
	t.Helper()
	var out []traceLine
	for _, ln := range strings.Split(strings.TrimSuffix(s, "\n"), "\n") {
		if !traceLineRE.MatchString(ln) {
			t.Errorf("malformed trace line %q", ln)
			continue
		}
		parts := strings.Split(ln, " ")
		tl := traceLine{kind: parts[1], fields: map[string]string{}}
		for _, p := range parts[2:] {
			k, v, _ := strings.Cut(p, "=")
			tl.fields[k] = v
		}
		for _, ch := range parts[0] {
			tl.at = tl.at*10 + int64(ch-'0')
		}
		out = append(out, tl)
	}
	return out
}

// Through the loop and the fake server: typed bytes, a forwarded key, its
// request and answer, the echo, the frame that draws it, and a paste each
// leave their lines, with no byte of what was typed, pasted or shown; a
// key typed after a window switch inside trex sends focus_window and
// then client.key, both for that key's input.
func TestTraceForwardedKey(t *testing.T) {
	// Lowercase, so that traceWord would let them through if they reached
	// a field: the check below would catch them.
	const typed, pasted, shown = "qzxv", "pastedsecret", "shownsecret"
	synctest.Test(t, func(t *testing.T) {
		c, f, buf, stop := traceLoopClient(t)
		c.inputCh <- rawInput{data: []byte(typed), at: time.Now()}
		settle(time.Millisecond)
		f.mustStream(t, "b0", 0).data <- []byte(typed + " " + shown)
		settle(time.Second)
		c.inputCh <- rawInput{data: []byte("\x1b[200~" + pasted + "\x1b[201~"), at: time.Now()}
		settle(time.Second)
		c.inputCh <- rawInput{data: []byte("\x021"), at: time.Now()} // prefix 1: trex's window w1
		settle(time.Second)
		c.inputCh <- rawInput{data: []byte("k"), at: time.Now()}
		settle(time.Second)
		stop()
		c.tr.close()
		got := buf.String()
		if testing.Verbose() {
			t.Logf("trace:\n%s", got)
		}
		for _, secret := range []string{typed, pasted, shown, "secret", "qz"} {
			if strings.Contains(got, secret) {
				t.Errorf("the trace holds %q:\n%s", secret, got)
			}
		}
		lines := parseTrace(t, got)
		kinds := map[string]int{}
		for _, l := range lines {
			kinds[l.kind]++
			for k, v := range l.fields {
				if v == "?" {
					t.Errorf("%s line: %s=? (a word traceWord refused)", l.kind, k)
				}
			}
		}
		for _, k := range []string{"start", "in", "ev", "req", "sent", "resp", "out", "dirty", "frame", "end"} {
			if kinds[k] == 0 {
				t.Errorf("no %s line in:\n%s", k, got)
			}
		}
		if t.Failed() {
			return
		}
		// The first typed bytes: one in, four keys forwarded, each with
		// one client.key, sent without waiting.
		in := lines[slices.IndexFunc(lines, func(l traceLine) bool { return l.kind == "in" })]
		if in.fields["n"] != "4" {
			t.Errorf("in %v, want n=4", in.fields)
		}
		id := in.fields["i"]
		var evs, keys []traceLine
		for _, l := range lines {
			switch {
			case l.kind == "ev" && l.fields["i"] == id:
				evs = append(evs, l)
			case l.kind == "req" && l.fields["i"] == id:
				keys = append(keys, l)
			}
		}
		if len(evs) != 4 || len(keys) != 4 {
			t.Fatalf("input %s: %d ev and %d req lines, want 4 and 4:\n%s", id, len(evs), len(keys), got)
		}
		for i := range 4 {
			if evs[i].fields["k"] != "key" || evs[i].fields["a"] != "fwd" {
				t.Errorf("ev %v, want a forwarded key", evs[i].fields)
			}
			if keys[i].fields["m"] != "client.key" || keys[i].fields["w"] != "0" {
				t.Errorf("req %v, want client.key unawaited", keys[i].fields)
			}
			rid := keys[i].fields["id"]
			if !slices.ContainsFunc(lines, func(l traceLine) bool { return l.kind == "resp" && l.fields["id"] == rid }) {
				t.Errorf("no resp for req %s", rid)
			}
			if !slices.ContainsFunc(lines, func(l traceLine) bool { return l.kind == "sent" && l.fields["id"] == rid }) {
				t.Errorf("no sent for req %s", rid)
			}
		}
		// The echo: an out line for the focused pane, a dirty line it
		// caused, and a frame that wrote its bytes.
		oi := slices.IndexFunc(lines, func(l traceLine) bool {
			return l.kind == "out" && l.fields["f"] == "1" && l.fields["n"] == "16"
		})
		if oi < 0 {
			t.Fatalf("no out line for the echo:\n%s", got)
		}
		di := slices.IndexFunc(lines[oi:], func(l traceLine) bool { return l.kind == "dirty" })
		fi := slices.IndexFunc(lines[oi:], func(l traceLine) bool { return l.kind == "frame" })
		if di < 0 || fi < di || lines[oi+di].fields["why"] != "out-f" {
			t.Fatalf("after the echo: dirty at %d, frame at %d:\n%s", di, fi, got)
		}
		fr := lines[oi+fi].fields
		if fr["bytes"] == "0" || fr["rows"] == "0" || fr["full"] != "0" || fr["read"] == "0" {
			t.Errorf("the echo's frame %v", fr)
		}
		// The paste: its byte count only, forwarded.
		if !slices.ContainsFunc(lines, func(l traceLine) bool {
			return l.kind == "ev" && l.fields["k"] == "paste" && l.fields["a"] == "fwd" && l.fields["n"] == "12"
		}) {
			t.Errorf("no ev line for the paste:\n%s", got)
		}
		if !slices.ContainsFunc(lines, func(l traceLine) bool {
			return l.kind == "req" && l.fields["m"] == "block.event"
		}) {
			t.Errorf("no block.event for the paste:\n%s", got)
		}
		// The key after the window switch: focus_window, then client.key.
		var lastIn traceLine
		for _, l := range lines {
			if l.kind == "in" {
				lastIn = l
			}
		}
		var ms []string
		for _, l := range lines {
			if l.kind == "req" && l.fields["i"] == lastIn.fields["i"] {
				ms = append(ms, l.fields["m"])
			}
		}
		if !slices.Equal(ms, []string{"session.focus_window", "client.key"}) {
			t.Errorf("the key after a window switch sent %v", ms)
		}
	})
}

// Without TREX_TRACE there is no tracer, and the trace sites on the
// paths of a key, a stream message and a frame are a nil check that
// allocates nothing.
//
// TODO: only the cause, act and chunk sites are measured; feedInput and
// drawFrame allocate by themselves (the parser's events, the frame), so
// measuring their trace sites needs a baseline without them.
func TestTraceOff(t *testing.T) {
	t.Setenv("TREX_TRACE", "")
	if tr := openTrace(""); tr != nil {
		t.Fatal("a tracer with no path")
	}
	var none *tracer
	none.close() // a nil tracer closes as nothing
	c, _ := testClient(t, "ctrl+b")
	if c.tr != nil {
		t.Fatal("a new client traces")
	}
	if _, traced := c.link.(traceLink); traced {
		t.Fatal("the link is traced with no tracer")
	}
	ch := chunk{block: "nowhere", data: []byte("x")}
	n := testing.AllocsPerRun(100, func() {
		c.traceCause("input")
		c.traceAct("fwd")
		c.handleChunk(ch) // no such pane: returns after the trace site
	})
	if n != 0 {
		t.Errorf("trace sites with tracing off allocate %v times", n)
	}
}

// Lines wait in memory and are written by the flush timer, all at once,
// never as they are made; close writes the rest.
func TestTraceBuffered(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		buf := &traceBuf{}
		tr := newTracer(buf)
		for range 1000 {
			tr.begin(time.Now(), "dirty").s("why", "input").end()
		}
		synctest.Wait()
		if w, _ := buf.counts(); w != 0 {
			t.Fatalf("%d writes before the flush interval", w)
		}
		time.Sleep(traceFlushEvery)
		synctest.Wait()
		if w, _ := buf.counts(); w != 1 || strings.Count(buf.String(), "\n") != 1001 {
			t.Fatalf("after the interval: %d writes, %d lines", w, strings.Count(buf.String(), "\n"))
		}
		tr.begin(time.Now(), "dirty").s("why", "out").end()
		tr.close()
		if w, closed := buf.counts(); !closed || !strings.HasSuffix(buf.String(), " end\n") || w != 2 {
			t.Errorf("close: closed %v, %d writes, trace %q", closed, w, buf.String())
		}
		tr.begin(time.Now(), "dirty").s("why", "late").end() // after close: dropped
		time.Sleep(time.Second)
		synctest.Wait()
		if strings.Contains(buf.String(), "late") {
			t.Error("a line after close was written")
		}
	})
}

// A trace that can't be written stops, and trex goes on.
func TestTraceWriteError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		buf := &traceBuf{err: errors.New("disk full")}
		tr := newTracer(buf)
		time.Sleep(traceFlushEvery)
		synctest.Wait()
		if !tr.failed.Load() {
			t.Fatal("a failed write didn't stop the trace")
		}
		w, _ := buf.counts()
		for range 10 {
			tr.begin(time.Now(), "dirty").s("why", "input").end()
		}
		time.Sleep(time.Second)
		synctest.Wait()
		tr.close()
		if w2, _ := buf.counts(); w2 != w {
			t.Errorf("%d more writes after the trace stopped", w2-w)
		}
	})
}

// Only words of trex's own vocabulary reach the trace.
func TestTraceWord(t *testing.T) {
	for in, want := range map[string]string{
		"client.key":            "client.key",
		"session_view_changed":  "session_view_changed",
		"out-f":                 "out-f",
		"Hello":                 "?",
		"a b":                   "?",
		"x=1":                   "?",
		"":                      "?",
		strings.Repeat("a", 65): "?",
	} {
		if got := traceWord(in); got != want {
			t.Errorf("traceWord(%q) = %q, want %q", in, got, want)
		}
	}
}

// A line made after close (a late answer on the connection's read
// goroutine) is dropped alone: the lines before it and end survive.
func TestTraceLateLine(t *testing.T) {
	buf := &traceBuf{}
	tr := newTracer(buf)
	tr.begin(time.Now(), "dirty").s("why", "input").end()
	tr.markEnd()
	tr.begin(time.Now(), "resp").u("id", 7).s("m", "client.key").end()
	tr.flush()
	got := buf.String()
	lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
	if len(lines) != 3 || !strings.Contains(lines[0], " start ") ||
		!strings.HasSuffix(lines[1], " dirty why=input") || !strings.HasSuffix(lines[2], " end") {
		t.Errorf("trace %q, want start, dirty and end", got)
	}
}

// Writers racing close, with a flush interval short enough that timer
// flushes race it too: every line written before close began is in the
// file, each writer's lines are a gap-free prefix of what it wrote, and
// end is the last line.
func TestTraceCloseRace(t *testing.T) {
	old := traceFlushEvery
	traceFlushEvery = time.Microsecond
	defer func() { traceFlushEvery = old }()
	for range 20 {
		buf := &traceBuf{}
		tr := newTracer(buf)
		const writers, each = 8, 2000
		var done [writers]atomic.Int64 // lines each writer has finished
		var wg sync.WaitGroup
		for w := range writers {
			wg.Go(func() {
				for n := range each {
					tr.begin(time.Now(), "out").i("w", int64(w)).i("n", int64(n)).end()
					done[w].Store(int64(n + 1))
				}
			})
		}
		time.Sleep(200 * time.Microsecond)
		var before [writers]int64
		for w := range writers {
			before[w] = done[w].Load()
		}
		tr.close()
		wg.Wait()
		lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
		if !strings.HasSuffix(lines[len(lines)-1], " end") {
			t.Fatalf("last line %q, want end", lines[len(lines)-1])
		}
		next := make([]int64, writers)
		for _, l := range lines[1 : len(lines)-1] {
			var w, n int64
			if _, err := fmt.Sscanf(strings.SplitN(l, " ", 3)[2], "w=%d n=%d", &w, &n); err != nil {
				t.Fatalf("line %q: %v", l, err)
			}
			if n != next[w] {
				t.Fatalf("writer %d: line %d after %d: a line lost", w, n, next[w]-1)
			}
			next[w]++
		}
		for w := range writers {
			if next[w] < before[w] {
				t.Fatalf("writer %d: %d lines in the file, %d written before close", w, next[w], before[w])
			}
		}
	}
}
