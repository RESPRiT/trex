package client

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/input"
	"github.com/RESPRiT/trex/internal/keys"
	"github.com/RESPRiT/trex/internal/render"
	"github.com/RESPRiT/trex/internal/rex"
)

// feed hands bytes to the loop as readInput does.
func feed(c *Client, s string) { c.handleInput(rawInput{data: []byte(s)}) }

func textKeyJSON(t *testing.T, r rune) string {
	t.Helper()
	ev, ok := keys.Translate(uv.Key{Code: r, Text: string(r)}, "press")
	if !ok {
		t.Fatalf("%q doesn't translate", r)
	}
	b, _ := json.Marshal(map[string]any{"session_id": "sess", "key": ev})
	return string(b)
}

// The prefix as a kitty sequence split anywhere is still the prefix.
func TestSplitPrefix(t *testing.T) {
	for i := 1; i < len("\x1b[98;5u"); i++ {
		synctest.Test(t, func(t *testing.T) {
			c, rec := testClient(t, "ctrl+b")
			feed(c, "\x1b[98;5u"[:i])
			time.Sleep(input.EscTimeout / 2)
			synctest.Wait()
			pump(c)
			feed(c, "\x1b[98;5u"[i:]+"c")
			checkCalls(t, "split prefix", rec.calls, call{"session.new_window", `{"layout":` + shellJSON + `,"session_id":"sess"}`})
		})
	}
}

// A lone ESC is Escape once EscTimeout has passed, settled on the loop.
func TestLoneEscape(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "ctrl+b")
		feed(c, "\x1b")
		time.Sleep(input.EscTimeout - time.Millisecond)
		synctest.Wait()
		pump(c)
		checkCalls(t, "before the timeout", rec.calls)
		time.Sleep(time.Millisecond)
		synctest.Wait()
		pump(c)
		checkCalls(t, "at the timeout", rec.calls, call{"client.key", keyJSON(t, "Escape")})

		// More input in time makes it a sequence, and the timer never fires.
		rec.calls = nil
		feed(c, "\x1b")
		feed(c, "[A")
		time.Sleep(time.Second)
		synctest.Wait()
		pump(c)
		checkCalls(t, "a sequence", rec.calls, call{"client.key", keyJSON(t, "Up")})
	})
}

// A ZWJ emoji typed in one piece reaches the pane as its codepoints, in
// order, not dropped as an untranslatable key.
func TestZWJEmojiTyped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "ctrl+b")
		s := "👨‍👩‍👧"
		feed(c, s)
		var want []call
		for _, r := range s {
			want = append(want, call{"client.key", textKeyJSON(t, r)})
		}
		checkCalls(t, "zwj", rec.calls, want...)
	})
}

// busyLoop has the loop busy for d while queued waits on inputCh (read,
// not yet taken), then lets it run the input timer's callback first or
// last against taking the queue, as its select may, and settles.
func busyLoop(c *Client, d time.Duration, timerFirst bool, queued ...rawInput) {
	for _, r := range queued {
		c.inputCh <- r
	}
	time.Sleep(d)
	synctest.Wait()
	if timerFirst {
		pump(c)
	}
	for len(c.inputCh) > 0 {
		c.handleInput(<-c.inputCh)
	}
	pump(c)
	time.Sleep(10 * time.Second)
	synctest.Wait()
	pump(c)
}

func pasteCall(text string) call {
	return call{"block.event", `{"block_id":"b0","event":{"payload":{"text":` + jsonString(text) + `},"type":"paste"},"session_id":"sess"}`}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// The time each chunk was read decides, however late the loop takes it
// and whichever of the timer and the queue it serves first. The two
// cases review found: a paste the loop is too busy to see end isn't
// ended as lost with its rest typed (a), and an ESC read in time isn't
// separated from the rest of its sequence (b).
func TestStampsDecide(t *testing.T) {
	ms := time.Millisecond
	for _, tc := range []struct {
		name   string
		first  string
		busy   time.Duration
		queued []string
		at     []time.Duration
		want   func(t *testing.T) []call
	}{
		{"a: busy paste", "\x1b[200~abc", 6 * time.Second,
			[]string{"def", "ghi\rjk", "\x1b[201~"}, []time.Duration{600 * ms, 700 * ms, 800 * ms},
			func(t *testing.T) []call { return []call{pasteCall("abc"), pasteCall("defghi\rjk")} }},
		{"b: ESC then ESC [A", "\x1b", 100 * ms,
			[]string{"\x1b", "[A"}, []time.Duration{30 * ms, 31 * ms},
			func(t *testing.T) []call {
				return []call{{"client.key", keyJSON(t, "Escape")}, {"client.key", keyJSON(t, "Up")}}
			}},
		{"ESC, j late", "\x1b", time.Second, []string{"j"}, []time.Duration{100 * ms},
			func(t *testing.T) []call {
				return []call{{"client.key", keyJSON(t, "Escape")}, {"client.key", keyJSON(t, "j")}}
			}},
		{"ESC [, A late", "\x1b[", time.Second, []string{"A"}, []time.Duration{300 * ms},
			func(t *testing.T) []call {
				return []call{{"client.key", keyJSON(t, "M-[")}, {"client.key", keyJSON(t, "A")}}
			}},
		{"ESC [, A in time", "\x1b[", time.Second, []string{"A"}, []time.Duration{10 * ms},
			func(t *testing.T) []call { return []call{{"client.key", keyJSON(t, "Up")}} }},
	} {
		for _, timerFirst := range []bool{true, false} {
			synctest.Test(t, func(t *testing.T) {
				c, rec := testClient(t, "ctrl+b")
				start := time.Now()
				c.handleInput(rawInput{data: []byte(tc.first), at: start})
				var queued []rawInput
				for i, q := range tc.queued {
					queued = append(queued, rawInput{data: []byte(q), at: start.Add(tc.at[i])})
				}
				busyLoop(c, tc.busy, timerFirst, queued...)
				checkCalls(t, fmt.Sprintf("%s, timer first %v", tc.name, timerFirst), rec.calls, tc.want(t)...)
			})
		}
	}
}

// With input queued, the timer's callback takes none of it and returns
// at once, every time, so continuous input can't keep it from the loop;
// it stays armed, and whatever the loop takes next re-arms it.
func TestExpireLeavesQueuedInput(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "ctrl+b")
		start := time.Now()
		c.handleInput(rawInput{data: []byte("\x1b["), at: start})
		for i := range 5 {
			c.inputCh <- rawInput{data: []byte("1"), at: start.Add(time.Duration(i) * time.Millisecond)}
			time.Sleep(50 * time.Millisecond)
			synctest.Wait()
			other := false
			c.post(func() { other = true }) // another of the loop's arms
			pump(c)
			if len(c.inputCh) != i+1 || c.input.timer == nil || !other {
				t.Fatalf("round %d: %d queued, timer %v, other ran %v", i, len(c.inputCh), c.input.timer, other)
			}
		}
		for len(c.inputCh) > 0 {
			c.handleInput(<-c.inputCh)
		}
		checkCalls(t, "nothing yet", rec.calls)
		if (c.input.timer != nil) != !c.input.p.Deadline().IsZero() {
			t.Errorf("timer %v, deadline %v", c.input.timer, c.input.p.Deadline())
		}
	})
}

// Two Escapes in quick succession on a terminal without the kitty
// protocol are alt+Escape, which cancels a prompt as Escape does.
func TestAltEscapeCancelsPrompt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := promptClient(t)
		openPrompt(t, c, `command-prompt "test-prompt-record %%"`)
		feed(c, "\x1b\x1b")
		time.Sleep(input.EscTimeout)
		synctest.Wait()
		pump(c)
		if c.overlay != nil || len(promptRecord) != 0 {
			t.Errorf("overlay %v, ran %q", c.overlay, promptRecord)
		}
	})
}

// An SGR mouse report split anywhere is one event: with the mouse off,
// trex ignores it (no key reaches the pane); with it on, the pane's
// program gets one press, and with no key either. With the mouse on, a
// split right after ESC [ may wait up to SeqTimeout.
func TestMouseReportSplit(t *testing.T) {
	s := "\x1b[<0;12;5M"
	for _, mouse := range []bool{false, true} {
		for i := 1; i < len(s); i++ {
			gaps := []time.Duration{input.EscTimeout / 2}
			if mouse && i == 2 {
				gaps = append(gaps, input.SeqTimeout/2)
			}
			for _, gap := range gaps {
				synctest.Test(t, func(t *testing.T) {
					c, rec := testClient(t, "ctrl+b")
					if mouse {
						c, rec = mouseClient(t)
					}
					feed(c, s[:i])
					time.Sleep(gap)
					synctest.Wait()
					pump(c)
					feed(c, s[i:])
					time.Sleep(time.Second)
					synctest.Wait()
					pump(c)
					if !mouse {
						checkCalls(t, "mouse off", rec.calls)
						return
					}
					checkCalls(t, fmt.Sprintf("split at %d, gap %v", i, gap), rec.calls,
						mouseCall(t, "b0", "mouse", mpress(11, 4, "left", leftHeld)))
				})
			}
		}
	}
}

// At the end of the input, what is waiting is settled and handled, and
// then trex detaches.
func TestInputEOF(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "ctrl+b")
		feed(c, "a\x1b")
		c.handleInput(rawInput{eof: true})
		checkCalls(t, "eof", rec.calls, call{"client.key", keyJSON(t, "a")}, call{"client.key", keyJSON(t, "Escape")})
		if c.quit != errDetached {
			t.Errorf("quit %v", c.quit)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		pump(c)
	})
}

// A detach in the middle of the bytes read stops the rest.
func TestInputStopsAtQuit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "ctrl+b")
		feed(c, "\x02dab")
		checkCalls(t, "after detach", rec.calls)
		if c.quit != errDetached {
			t.Errorf("quit %v", c.quit)
		}
	})
}

// A bracketed paste is one paste event to the pane, never keys: the
// prefix byte in it doesn't start the prefix table, and a pending prefix
// stays pending (trex's choice; tmux 3.8 cancels it). It takes the visible panes first (use), as a typed key does.
func TestPasteInput(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "ctrl+b")
		c.view.Windows[0].Layers[0].Blocks[0].Owner = "rex-app"
		feed(c, "\x02")
		feed(c, "\x1b[200~ls\x02\"\r\x1b[2")
		feed(c, "01~")
		checkCalls(t, "paste", rec.calls,
			call{"session.own_block", `{"block_ids":["b0"],"mode":"take","session_id":"sess"}`},
			call{"block.event", `{"block_id":"b0","event":{"payload":{"text":"ls\u0002\"\r"},"type":"paste"},"session_id":"sess"}`},
		)
		if c.table != "prefix" {
			t.Errorf("table %q after a paste", c.table)
		}
	})
}

// readInput hands over what it reads, then the end; once the loop has
// quit, it returns rather than block.
func TestReadInput(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _ := testClient(t, "ctrl+b")
		c.in = strings.NewReader("abc")
		c.readInput()
		if r := (<-c.inputCh).(rawInput); string(r.data) != "abc" || r.eof {
			t.Errorf("read %+v", r)
		}
		if r := (<-c.inputCh).(rawInput); !r.eof {
			t.Errorf("then %+v", r)
		}

		c.inputCh = make(chan uv.Event) // nobody takes from it
		c.in = strings.NewReader("abc")
		done := make(chan struct{})
		go func() { c.readInput(); close(done) }()
		synctest.Wait()
		c.cancel()
		<-done
	})
}

// envelope is a paste request as rex.Conn writes it.
func envelope(t *testing.T, session, block, text string) int {
	t.Helper()
	b, err := json.Marshal(map[string]any{"type": "request", "id": "18446744073709551615", "method": "block.event", "payload": pastePayload(session, block, text)})
	if err != nil {
		t.Fatal(err)
	}
	return len(b)
}

// A large paste is cut into requests of at most the connection's
// MaxMessageBytes as sent (the 64 KiB floor, and a 1 MiB limit), between
// characters and never between CR and LF, which add up to the paste.
func TestPasteParts(t *testing.T) {
	for _, limit := range []int{rex.MinMessageBytes, 1 << 20} {
		session, block := "sess-"+strings.Repeat("s", 40), "block-"+strings.Repeat("b", 40)
		budget := limit - pasteOverhead(session, block)
		r := rand.New(rand.NewPCG(3, 4))
		atoms := []string{"a", "line\r\n", "<&>", "\x01", "\x1b[A", "\"\\", "é", "😀", " ", "\xff", "\t", "\r", "\n"}
		for _, size := range []int{10, budget - 1, budget, budget + 1, 3 * budget} {
			var b strings.Builder
			for b.Len() < size {
				b.WriteString(atoms[r.IntN(len(atoms))])
			}
			s := b.String()
			parts := pasteParts(s, budget)
			if strings.Join(parts, "") != s {
				t.Fatalf("limit %d, size %d: parts don't add up", limit, size)
			}
			largest := 0
			for i, p := range parts {
				n := envelope(t, session, block, p)
				largest = max(largest, n)
				if n > limit {
					t.Errorf("limit %d, size %d: part %d is a %d-byte request", limit, size, i, n)
				}
				if i > 0 && strings.HasSuffix(parts[i-1], "\r") && strings.HasPrefix(p, "\n") {
					t.Errorf("limit %d, size %d: CR LF cut at part %d", limit, size, i)
				}
				if i > 0 && !strings.HasSuffix(parts[i-1], "\xff") && !utf8Start(p) {
					t.Errorf("limit %d, size %d: part %d starts inside a character", limit, size, i)
				}
			}
			t.Logf("limit %d, paste of %d bytes: %d requests, largest %d bytes", limit, len(s), len(parts), largest)
		}
		// All ASCII and all expanding: the requests fill up to the limit.
		for _, s := range []string{strings.Repeat("x", 3*limit), strings.Repeat("\x01", limit), strings.Repeat("😀", limit/2)} {
			parts := pasteParts(s, budget)
			n := envelope(t, session, block, parts[0])
			if n > limit || n < limit-200 {
				t.Errorf("limit %d, %q…: first request %d bytes", limit, s[:4], n)
			}
		}
	}
}

// sendPaste sizes its requests by the connection's MaxMessageBytes.
func TestSendPasteLimit(t *testing.T) {
	for _, limit := range []int{0, 1 << 20} {
		c, rec := testClient(t, "ctrl+b")
		rec.maxMessage = limit
		want := max(limit, rex.MinMessageBytes)
		c.sendPaste("b0", strings.Repeat("x", 3*want))
		if len(rec.calls) < 3 || len(rec.calls) > 4 {
			t.Errorf("limit %d: %d requests for a paste of 3 times it", want, len(rec.calls))
		}
		for i, cl := range rec.calls {
			if n := len(cl.Payload); n > want {
				t.Errorf("limit %d: request %d has a %d-byte payload", want, i, n)
			}
		}
	}
}

// IDs too long to leave room for any text send nothing, rather than a
// request per character.
func TestPasteNoBudget(t *testing.T) {
	if parts := pasteParts("abc", 0); parts != nil {
		t.Errorf("parts %q", parts)
	}
	c, rec := testClient(t, "ctrl+b")
	c.session = strings.Repeat("s", rex.MinMessageBytes)
	c.sendPaste("b0", "abc")
	checkCalls(t, "no budget", rec.calls)
}

func utf8Start(s string) bool { return s == "" || s[0] < 0x80 || s[0] >= 0xc0 }

// jsonCost agrees with encoding/json.
func TestJSONCost(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	for range 2000 {
		b := make([]byte, r.IntN(16))
		for i := range b {
			b[i] = byte(r.IntN(256))
		}
		s := string(b)
		if r.IntN(2) == 0 {
			s = string([]rune{rune(r.IntN(0x80)), rune(r.IntN(0x3000)), ' ', rune(r.IntN(0x10ffff))})
		}
		want, _ := json.Marshal(s)
		got := 0
		for i := 0; i < len(s); {
			c, n := jsonCost(s, i)
			got += c
			i += n
		}
		if got != len(want)-2 {
			t.Fatalf("%q: cost %d, encoded %d", s, got, len(want)-2)
		}
	}
}

// eventRecorder is an overlay that records every event it is offered and
// lets each through, so a test can compare the events a client handled.
type eventRecorder struct{ evs []string }

func (o *eventRecorder) Event(_ *Client, ev uv.Event) bool {
	o.evs = append(o.evs, fmt.Sprintf("%T%+v", ev, ev))
	return false
}
func (o *eventRecorder) Draw(*Client, *render.Frame) error { return nil }
func (o *eventRecorder) Close(*Client)                     {}

// The client, with its timer and a loop that may be busy, gives exactly
// what the parser gives fed the same stamped chunks in order: the same
// events, and the same calls. Chunks, gaps and stalls are random, with
// the timer served first or last when the loop catches up, and among the
// chunks are empty ones, events queued that aren't bytes (handled at
// once, or waiting in the queue), and timers that come due while input
// waits in the queue, which makes the client retry. Some runs end with
// the end of the input, right behind a chunk still queued. Half the runs
// have the mouse on (the parser's Mouse rule, and mouse reports, motion
// among them, handled and forwarded; the reference coalesces motion as
// handleEvents does). After each chunk the loop takes, a timer is armed
// exactly when the parser has a deadline.
func TestClientMatchesParser(t *testing.T) {
	ms := time.Millisecond
	atoms := []string{"a", "b", "\r", "\t", "1", ";", "[", "A", "\x1b", "\x1b[", "\x1b[A", "\x1b[1;2A", "\x1bO",
		"\x1b[200~", "\x1b[201~", "\x1b[20", "1~", "\x1b]2;x", "\a", "\x1b\\", "é", "\xc3", "\xa9", "\x1b[<0;3;4M",
		"\x1b[<", "0;3;4M", "\x1b[<0;3;4m", "\x1b[<32;5;6M", "\x1b[<32;7;6M", "\x1b[<35;2;2M", "\x1b[<64;3;3M"}
	gaps := []time.Duration{0, ms, 5 * ms, 15 * ms, 19 * ms, 25 * ms, 150 * ms, 210 * ms, 450 * ms, 600 * ms, 5100 * ms}
	injected := uv.KeyPressEvent{Code: 'z', Text: "z"}
	r := rand.New(rand.NewPCG(7, 8))
	retries, injects, eofs, empties, mouseCalls := 0, 0, 0, 0, 0
	for iter := range 10000 {
		mouse := iter%2 == 1
		type step struct {
			data       string
			inject     bool // an event that isn't bytes, instead of data
			gap        time.Duration
			stall      bool          // the loop is busy: the chunk waits on inputCh
			due        bool          // and the timer comes due meanwhile
			busy       time.Duration // or it catches up, after being busy this long
			timerFirst bool          // serving the timer before the queue
		}
		var steps []step
		for range 1 + r.IntN(12) {
			var b strings.Builder
			if r.IntN(10) > 0 {
				for range 1 + r.IntN(3) {
					b.WriteString(atoms[r.IntN(len(atoms))])
				}
			}
			busy := time.Duration(0)
			if r.IntN(2) == 0 {
				busy = gaps[r.IntN(len(gaps))]
			}
			steps = append(steps, step{b.String(), r.IntN(8) == 0, gaps[r.IntN(len(gaps))], r.IntN(3) == 0, r.IntN(2) == 0, busy, r.IntN(2) == 0})
		}
		eof := r.IntN(4) == 0
		if eof {
			last := &steps[len(steps)-1]
			last.inject, last.stall = false, true
		}
		synctest.Test(t, func(t *testing.T) {
			c, rec := testClient(t, "ctrl+b")
			ref, refRec := testClient(t, "ctrl+b")
			if mouse {
				// The mouse on, and programs that take all of it, so
				// what the clients make of mouse reports shows in calls.
				for _, cl := range []*Client{c, ref} {
					cl.opts.Mouse, cl.mouseReporting, cl.input.p.Mouse = true, true, true
					for _, b := range []string{"b0", "b1", "b2"} {
						ps := &paneState{p: modePane(t, b, modeAny)}
						cl.panes[b] = ps
						cl.paneMotion(b, ps) // as its output was applied: it asks for every motion
					}
				}
			}
			got, wantLog := &eventRecorder{}, &eventRecorder{}
			c.setOverlay(got)
			ref.setOverlay(wantLog)
			p := input.Parser{Mouse: mouse}
			var want []uv.Event
			catchUp := func(timerFirst bool) {
				if timerFirst {
					pump(c)
				}
				for len(c.inputCh) > 0 {
					c.handleInput(<-c.inputCh)
				}
				pump(c)
			}
			// settle lets the client serve every timer due, a retry
			// included, and tells the parser the time as the client's
			// timers did, so that an event that isn't bytes comes after
			// the same expiries in both.
			settle := func() {
				synctest.Wait() // a timer armed for a deadline already past
				pump(c)
				time.Sleep(inputRetry)
				synctest.Wait()
				pump(c)
				want = append(want, coalesceMotion(p.Expire(time.Now()))...)
			}
			for i, st := range steps {
				time.Sleep(st.gap)
				synctest.Wait()
				now := time.Now()
				switch {
				case st.inject && st.stall:
					// Queued: the parser isn't told the time.
					injects++
					want = append(want, injected)
					c.inputCh <- injected
				case st.inject:
					// Handled at once, after the timers due.
					injects++
					catchUp(false)
					settle()
					want = append(want, injected)
					c.handleInput(injected)
				default:
					if st.data == "" {
						empties++
					}
					want = append(want, coalesceMotion(p.Feed([]byte(st.data), now))...)
					c.inputCh <- rawInput{data: []byte(st.data), at: now}
				}
				if eof && i == len(steps)-1 {
					break
				}
				if st.stall && st.due {
					if d := c.input.p.Deadline(); !d.IsZero() && c.input.timer != nil {
						time.Sleep(max(time.Until(d), 0) + ms)
						synctest.Wait()
						pump(c)
						if len(c.inputCh) == 0 || c.input.timer == nil {
							t.Fatalf("iter %d step %d: the timer came due with input queued, and no retry is armed", iter, i)
						}
						retries++
					}
				}
				if !st.stall {
					time.Sleep(st.busy)
					synctest.Wait()
					catchUp(st.timerFirst)
					settle()
					if armed, d := c.input.timer != nil, c.input.p.Deadline(); armed != !d.IsZero() {
						t.Fatalf("iter %d step %d: timer armed %v, deadline %v", iter, i, armed, d)
					}
				}
			}
			if eof {
				// The end of the input right behind the last chunk, with
				// no timer between them: the parser closes.
				eofs++
				c.inputCh <- rawInput{eof: true}
				catchUp(r.IntN(2) == 0)
				want = append(want, coalesceMotion(p.Close())...)
				if c.quit != errDetached {
					t.Fatalf("iter %d: quit %v at the end of the input", iter, c.quit)
				}
			} else {
				catchUp(r.IntN(2) == 0)
				time.Sleep(10 * time.Second)
				synctest.Wait()
				pump(c)
				want = append(want, coalesceMotion(p.Expire(time.Now()))...)
			}
			for _, ev := range want {
				ref.handleInput(ev)
				pump(ref) // each hover answered at once: the reference sends them all
			}
			pump(c) // the client's waiting hovers settle
			if fmt.Sprint(got.evs) != fmt.Sprint(wantLog.evs) {
				t.Fatalf("iter %d, steps %+v:\nclient events %v\nparser events %v", iter, steps, got.evs, wantLog.evs)
			}
			// Which hovers go depends on when the one out is answered
			// (sendHover), which the loop's timing decides: the rest must
			// be the same, and the hovers the client sent must be the
			// reference's, less some (checkHovers).
			if fmt.Sprint(withoutHover(rec.calls)) != fmt.Sprint(withoutHover(refRec.calls)) {
				t.Fatalf("iter %d, steps %+v:\nclient %v\nparser %v", iter, steps, withoutHover(rec.calls), withoutHover(refRec.calls))
			}
			// A client that has quit (the end of its input) never sends a
			// hover left waiting: only one still running must end on the
			// reference's last.
			if err := checkHovers(rec.calls, refRec.calls, c.quit == nil); err != nil {
				t.Fatalf("iter %d, steps %+v: %v\nclient %v\nparser %v", iter, steps, err, rec.calls, refRec.calls)
			}
			mouseCalls += len(blockEvents(rec.calls))
		})
	}
	// Every path was taken.
	if retries == 0 || injects == 0 || eofs == 0 || empties == 0 || mouseCalls == 0 {
		t.Errorf("retries %d, injected events %d, ends of input %d, empty chunks %d, mouse events forwarded %d", retries, injects, eofs, empties, mouseCalls)
	}
}

// isHover reports whether c is the block.event of motion with no button
// held.
func isHover(c call) bool {
	return c.Method == "block.event" && strings.Contains(c.Payload, `"action":"motion"`) && !strings.Contains(c.Payload, `"buttons"`)
}

// callBlock is a call's block_id, "" for none.
func callBlock(c call) string {
	var r struct {
		BlockID string `json:"block_id"`
	}
	_ = json.Unmarshal([]byte(c.Payload), &r)
	return r.BlockID
}

// checkHovers checks the client's calls got against the reference's,
// which answered every hover at once: got must be ref with some hovers
// left out (so in the same order, none moved past another call, none
// made up, no drag sent as one), and each pane's last hover in ref,
// when nothing else was sent to that pane after it, must be got's last
// for that pane too (unless !lastToo): a program ends up with the
// pointer's last place.
func checkHovers(got, ref []call, lastToo bool) error {
	i := 0
	for _, g := range got {
		for i < len(ref) && ref[i] != g {
			if !isHover(ref[i]) {
				return fmt.Errorf("call %v sent out of order (reference has %v first)", g, ref[i])
			}
			i++
		}
		if i == len(ref) {
			return fmt.Errorf("call %v isn't in the reference's, in order", g)
		}
		i++
	}
	last := func(calls []call) map[string]call {
		m := map[string]call{}
		for _, c := range calls {
			if b := callBlock(c); b != "" && c.Method == "block.event" {
				m[b] = c
			}
		}
		return m
	}
	if !lastToo {
		return nil
	}
	gl := last(got)
	for b, c := range last(ref) {
		if isHover(c) && gl[b] != c {
			return fmt.Errorf("%s's last hover is %v, the reference's %v", b, gl[b], c)
		}
	}
	return nil
}

// withoutHover is calls without the block.events of motion with no
// button held.
func withoutHover(calls []call) []call {
	var out []call
	for _, c := range calls {
		if isHover(c) {
			continue
		}
		out = append(out, c)
	}
	return out
}
