package client

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/layout"
	"github.com/RESPRiT/trex/internal/rex"
)

// resizeArgs is a session.resize_pane payload.
type resizeArgs struct {
	SessionID string  `json:"session_id"`
	Direction string  `json:"direction"`
	Before    string  `json:"before_block_id"`
	After     string  `json:"after_block_id"`
	Ratio     float64 `json:"ratio"`
}

// resizes returns the resize_pane calls in calls, decoded.
func resizes(t *testing.T, calls []call) []resizeArgs {
	t.Helper()
	var out []resizeArgs
	for _, cl := range calls {
		if cl.Method != "session.resize_pane" {
			continue
		}
		var a resizeArgs
		if err := json.Unmarshal([]byte(cl.Payload), &a); err != nil {
			t.Fatal(err)
		}
		out = append(out, a)
	}
	return out
}

// testBorder is testView's b0 | b2 border in testClient's 40x9 layout:
// the line at column 20 of 0..39 (39 cells to share).
func testBorder(t *testing.T, c *Client) layout.Border {
	t.Helper()
	b, ok := c.lay.FindBorder(20, 0)
	if !ok || b.Before != "b0" || b.After != "b2" || b.Pos() != 20 {
		t.Fatalf("border %+v %v", b, ok)
	}
	return b
}

// setSplitRatio sends one resize_pane, through goView, with the ratio
// snapped to the cell and clamped to leave each side one; nothing when
// the line would stay where it is, or for nothing it can ask.
func TestSetSplitRatioPayload(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	b := testBorder(t, c)
	for _, tt := range []struct {
		name  string
		ratio float64
		want  float64 // 0: no call
	}{
		{"to column 25", b.RatioAt(25), 25.0 / 39},
		{"snapped", 25.3 / 39, 25.0 / 39},
		{"left edge", 0, 1.0 / 39},
		{"below 0", -3, 1.0 / 39},
		{"right edge", 1, 38.0 / 39},
		{"+Inf", math.Inf(1), 38.0 / 39},
		{"-Inf", math.Inf(-1), 1.0 / 39},
		{"where it is", b.RatioAt(20), 0},
		{"the view's ratio", 0.5, 0},
		{"same cell", 0.505, 0},
		{"NaN", math.NaN(), 0},
	} {
		rec.calls = nil
		out := c.newCtx(SrcKey).setSplitRatio(b, tt.ratio)
		pump(c)
		got := resizes(t, rec.calls)
		if tt.want == 0 {
			if out == resizeSent || out == resizeKept || len(rec.calls) != 0 {
				t.Errorf("%s: %v %v, want nothing", tt.name, out, rec.calls)
			}
			continue
		}
		want := resizeArgs{"sess", "horizontal", "b0", "b2", tt.want}
		if out != resizeSent || len(rec.calls) != 1 || len(got) != 1 || got[0] != want {
			t.Errorf("%s: %v %v, want %+v", tt.name, out, rec.calls, want)
		}
		if m := rec.thenMethods(); len(m) != 1 {
			t.Errorf("%s: %v through goView", tt.name, m)
		}
	}

	rec.calls = nil
	for _, nb := range []layout.Border{
		{Direction: b.Direction, Before: "", After: "b2", Ratio: 0.5, Line: b.Line, Split: b.Split},
		{Direction: b.Direction, Before: "b0", After: "b0", Ratio: 0.5, Line: b.Line, Split: b.Split},
		{Direction: b.Direction, Before: "b0", After: "b2", Ratio: 0.5, Line: rect(1, 0, 1, 9), Split: rect(0, 0, 2, 9)}, // can't divide
	} {
		if c.newCtx(SrcKey).setSplitRatio(nb, 0.3) != resizeNone {
			t.Errorf("%+v: sent", nb)
		}
	}
	if len(rec.calls) != 0 {
		t.Errorf("sent %v", rec.calls)
	}

	// a row
	v := layout.Border{Direction: "vertical", Before: "x", After: "y", Ratio: 0.5, Line: rect(0, 4, 40, 1), Split: rect(0, 0, 40, 9)}
	c.newCtx(SrcModeKey).setSplitRatio(v, v.Shift(2))
	pump(c)
	if got := resizes(t, rec.calls); len(got) != 1 || got[0] != (resizeArgs{"sess", "vertical", "x", "y", 6.0 / 8}) {
		t.Errorf("row: %+v", got)
	}
}

// rect is a layout.Rect.
func rect(x, y, w, h int) layout.Rect { return layout.Rect{X: x, Y: y, W: w, H: h} }

// A split has one call out at a time: what is asked meanwhile is kept,
// the newest replacing older, and sent when the call is answered, since
// the server runs resize_pane calls in any order.
func TestSetSplitRatioOneAtATime(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	b := testBorder(t, c)
	hold(rec, "session.resize_pane")
	x := c.newCtx(SrcModeKey)
	for i, pos := range []int{25, 26, 27, 28} {
		want := resizeKept
		if i == 0 {
			want = resizeSent
		}
		if got := x.setSplitRatio(b, b.RatioAt(pos)); got != want {
			t.Errorf("%d: %v, want %v", pos, got, want)
		}
	}
	if got := resizes(t, rec.calls); len(got) != 1 || got[0].Ratio != 25.0/39 {
		t.Fatalf("held: %+v, want 25 alone", got)
	}
	if got := x.setSplitRatio(b, b.RatioAt(28)); got != resizeThere {
		t.Errorf("28 again: %v", got)
	}
	hold(rec, "session.resize_pane")
	rec.releaseOne()
	pump(c)
	if got := resizes(t, rec.calls); len(got) != 2 || got[1].Ratio != 28.0/39 {
		t.Fatalf("after the answer: %+v, want 25 then 28", got)
	}
	// back to the cell the call out asks for: nothing kept
	x.setSplitRatio(b, b.RatioAt(30))
	if got := x.setSplitRatio(b, b.RatioAt(28)); got != resizeThere {
		t.Errorf("back to 28: %v", got)
	}
	rec.releaseOne()
	pump(c)
	if got := resizes(t, rec.calls); len(got) != 2 {
		t.Errorf("back to 28: %+v, want no third call", got)
	}

	// another split's call goes out at once
	o := layout.Border{SplitID: "other", Direction: "vertical", Before: "x", After: "y", Ratio: 0.5, Line: rect(0, 4, 40, 1), Split: rect(0, 0, 40, 9)}
	hold(rec, "session.resize_pane")
	x.setSplitRatio(b, b.RatioAt(10))
	x.setSplitRatio(o, o.Shift(1))
	if got := resizes(t, rec.calls); len(got) != 4 {
		t.Errorf("two splits: %+v", got)
	}

	// a refused call starts the next from the view
	rec.refuseHeld(&rex.APIError{Code: "conflict", Message: "busy", Status: 409})
	pump(c)
	if len(c.resizing) != 0 {
		t.Errorf("left %d after the refusal", len(c.resizing))
	}
	rec.calls = nil
	x.setSplitRatio(b, b.RatioAt(10))
	if got := resizes(t, rec.calls); len(got) != 1 {
		t.Errorf("after the refusal: %+v", got)
	}
}

// A call the connection loses, or whose answer comes on a new session,
// leaves nothing behind.
func TestSetSplitRatioReplaced(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	b := testBorder(t, c)
	hold(rec, "session.resize_pane")
	x := c.newCtx(SrcModeKey)
	x.setSplitRatio(b, b.RatioAt(25))
	x.setSplitRatio(b, b.RatioAt(26))
	l2 := newFakeLink()
	c.setLink(l2, "me")
	rec.releaseHeld()
	pump(c)
	if len(c.resizing) != 0 || len(resizes(t, l2.calls)) != 0 {
		t.Errorf("replaced link: %d left, sent %v", len(c.resizing), l2.calls)
	}
	x.setSplitRatio(b, b.RatioAt(26))
	if got := resizes(t, l2.calls); len(got) != 1 || got[0].Ratio != 26.0/39 {
		t.Errorf("on the new link: %+v", got)
	}
}

// Against the fake server, which applies resize_pane as Rex does: the
// line lands where asked; a burst of motions within one turn sends the
// first and the last; a refused call is flashed; a ratio the split has
// already makes no revision.
func TestSetSplitRatioServer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, func(f *fakeRex) {
			f.layout.Windows[0].Layers[0].Layout.Split.SplitID = "s0"
		})
		startLoop(t, c)
		synctest.Wait()
		rev := f.revision()
		l.calls = nil
		onLoop(t, c, func() {
			b, _ := c.lay.Border("s0")
			x := c.newCtx(SrcModeKey)
			for pos := 21; pos <= 35; pos++ {
				x.setSplitRatio(b, b.RatioAt(pos))
			}
		})
		settle(time.Second)
		if got := resizes(t, l.calls); len(got) != 2 || got[0].Ratio != 21.0/39 || got[1].Ratio != 35.0/39 {
			t.Errorf("burst: %+v, want 21 then 35", got)
		}
		if got := f.revision(); got != rev+2 {
			t.Errorf("revision %d, want %d", got, rev+2)
		}
		onLoop(t, c, func() {
			b, ok := c.lay.Border("s0")
			if !ok || b.Pos() != 35 || b.Ratio != 35.0/39 || c.view.Revision != rev+2 {
				t.Errorf("after: %+v %v rev %d", b, ok, c.view.Revision)
			}
			if len(c.resizing) != 0 {
				t.Errorf("%d resizes left", len(c.resizing))
			}
		})

		// the server's own check: the same ratio again keeps the revision
		err := f.resizePane([]byte(`{"direction":"horizontal","before_block_id":"b0","after_block_id":"b2","ratio":0.8974358974358975}`), true)
		if err != nil || f.revision() != rev+2 {
			t.Errorf("same ratio: %v, revision %d", err, f.revision())
		}

		// the blocks the wrong way round: refused, flashed
		l.calls = nil
		onLoop(t, c, func() {
			b, _ := c.lay.Border("s0")
			b.Before, b.After = b.After, b.Before
			c.newCtx(SrcKey).setSplitRatio(b, b.RatioAt(10))
		})
		settle(time.Second)
		onLoop(t, c, func() {
			want := "session.resize_pane: bad_request: no horizontal split has block b2 before it and block b0 after it"
			if c.message != want {
				t.Errorf("message %q, want %q", c.message, want)
			}
			if len(c.resizing) != 0 {
				t.Errorf("%d resizes left", len(c.resizing))
			}
		})
		if f.revision() != rev+2 {
			t.Errorf("refused call changed the revision")
		}
	})
}

// splitIDs gives testView's split the ID s0.
func splitIDs(f *fakeRex) { f.layout.Windows[0].Layers[0].Layout.Split.SplitID = "s0" }

// linePos is where the layout draws split id's line, -1 if nowhere.
func linePos(c *Client, id string) int {
	if b, ok := c.lay.Border(id); ok {
		return b.Pos()
	}
	return -1
}

// Repeated shifts add up, from the newest request, though the view
// hasn't caught up; opposite ones cancel; the clamp holds with shifts
// pending.
func TestShiftSplit(t *testing.T) {
	for _, tt := range []struct {
		name    string
		shifts  []int
		oneTurn bool // all in one loop turn: the first call is still out
		want    []resizeOutcome
		pos     int
		calls   int
	}{
		{"three in a turn", []int{1, 1, 1}, true, []resizeOutcome{resizeSent, resizeKept, resizeKept}, 23, 2},
		{"three, views held", []int{1, 1, 1}, false, []resizeOutcome{resizeSent, resizeSent, resizeSent}, 23, 3},
		{"opposite", []int{2, -2}, true, []resizeOutcome{resizeSent, resizeKept}, 20, 2},
		{"opposite, views held", []int{2, -2}, false, []resizeOutcome{resizeSent, resizeSent}, 20, 2},
		{"clamped", []int{100, 1, 5}, true, []resizeOutcome{resizeSent, resizeThere, resizeThere}, 38, 1},
		{"clamped, views held", []int{-100, -1}, false, []resizeOutcome{resizeSent, resizeThere}, 1, 1},
	} {
		synctest.Test(t, func(t *testing.T) {
			c, f, l := loopClient(t, splitIDs)
			startLoop(t, c)
			synctest.Wait()
			f.setHoldEvents(true)
			l.calls = nil
			var got []resizeOutcome
			shift := func(n int) {
				b, _ := c.lay.Border("s0")
				got = append(got, c.newCtx(SrcKey).shiftSplit(b, n))
			}
			if tt.oneTurn {
				onLoop(t, c, func() {
					for _, n := range tt.shifts {
						shift(n)
					}
				})
			} else {
				for _, n := range tt.shifts {
					onLoop(t, c, func() { shift(n) })
					settle(time.Second)
				}
			}
			settle(time.Second)
			f.setHoldEvents(false)
			settle(time.Second)
			onLoop(t, c, func() {
				if p := linePos(c, "s0"); p != tt.pos || len(c.resizing) != 0 {
					t.Errorf("%s: line at %d, want %d; %d left", tt.name, p, tt.pos, len(c.resizing))
				}
			})
			if fmt.Sprint(got) != fmt.Sprint(tt.want) || len(resizes(t, l.calls)) != tt.calls {
				t.Errorf("%s: %v with %d calls, want %v with %d", tt.name, got, len(resizes(t, l.calls)), tt.want, tt.calls)
			}
		})
	}
}

// A list waits for the call that puts the line where its command asked:
// kept behind a call out, replaced by a newer request, already out; a
// lost call drops it; a drag's motions hold nothing.
func TestSetSplitRatioList(t *testing.T) {
	for _, tt := range []struct {
		name    string
		listPos int // the list's resize
		first   int // a motion after the call out and before the list, 0 for none
		then    int // a motion after the list, 0 for none
		lose    bool
		outcome resizeOutcome
		final   int
	}{
		{"kept", 30, 0, 0, false, resizeKept, 30},
		{"replaced", 30, 0, 33, false, resizeKept, 33},
		{"already out", 25, 0, 0, false, resizeThere, 25},
		{"back to the call out", 25, 27, 0, false, resizeThere, 25},
		{"lost", 30, 0, 0, true, resizeKept, -1},
	} {
		synctest.Test(t, func(t *testing.T) {
			var out resizeOutcome
			resizePaneHook = func(x *Ctx, _ *command.Args) error {
				b, _ := x.c.lay.Border("s0")
				out = x.setSplitRatio(b, b.RatioAt(tt.listPos))
				return nil
			}
			t.Cleanup(func() { resizePaneHook = nil })
			c, _, l := loopClient(t, splitIDs, paneCalls)
			startLoop(t, c)
			synctest.Wait()
			hold(l, "session.resize_pane")
			l.calls = nil
			motion := func(pos int) {
				onLoop(t, c, func() {
					b, _ := c.lay.Border("s0")
					c.newCtx(SrcModeKey).setSplitRatio(b, b.RatioAt(pos))
				})
			}
			motion(25)
			if tt.first != 0 {
				motion(tt.first)
			}
			runOnLoop(t, c, SrcKey, "resize-pane ; rename-window marker")
			if tt.then != 0 {
				motion(tt.then)
			}
			settle(time.Second)
			labelled := func() int {
				for i, cl := range l.recorded() {
					if cl.Method == "session.set_window_label" {
						return i
					}
				}
				return -1
			}
			if out != tt.outcome || labelled() >= 0 {
				t.Fatalf("%s: %v, label at %d; want %v and no label yet", tt.name, out, labelled(), tt.outcome)
			}
			if tt.lose {
				l.loseThens()
				settle(time.Second)
				onLoop(t, c, func() {
					if len(c.lists) != 0 || len(c.resizing) != 0 {
						t.Errorf("lost: %d lists, %d resizes left", len(c.lists), len(c.resizing))
					}
				})
				if labelled() >= 0 {
					t.Errorf("lost: the rest of the list ran")
				}
				return
			}
			for range 3 {
				if l.heldCount() > 0 {
					l.releaseOne()
				}
				settle(time.Second)
			}
			calls := l.recorded()
			i := labelled()
			last := -1
			for j, cl := range calls {
				if cl.Method == "session.resize_pane" {
					last = j
				}
			}
			if i < 0 || i < last {
				t.Errorf("%s: label at %d, last resize at %d: %v", tt.name, i, last, methods(calls))
			}
			onLoop(t, c, func() {
				if p := linePos(c, "s0"); p != tt.final || len(c.lists) != 0 {
					t.Errorf("%s: line at %d, want %d; %d lists", tt.name, p, tt.final, len(c.lists))
				}
			})
		})
	}

	// motions alone: nothing waits
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, splitIDs)
		startLoop(t, c)
		synctest.Wait()
		hold(l, "session.resize_pane")
		onLoop(t, c, func() {
			b, _ := c.lay.Border("s0")
			x := c.newCtx(SrcModeKey)
			x.setSplitRatio(b, b.RatioAt(25))
			x.setSplitRatio(b, b.RatioAt(26))
			x.setSplitRatio(b, b.RatioAt(25))
			if len(c.lists) != 0 || len(c.resizing["s0"].holds) != 0 {
				t.Errorf("motions hold %d lists, %d holds", len(c.lists), len(c.resizing["s0"].holds))
			}
		})
	})
}

// No split is left with a call marked out: a call made with no
// connection, or answered after the session changed.
func TestSetSplitRatioNeverStuck(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	b := testBorder(t, c)
	c.setLink(nil, "")
	if got := c.newCtx(SrcKey).setSplitRatio(b, b.RatioAt(25)); got != resizeSent {
		t.Errorf("offline: %v", got)
	}
	pump(c)
	if len(c.resizing) != 0 {
		t.Errorf("offline: %d left", len(c.resizing))
	}

	c, rec := testClient(t, "ctrl+b")
	b = testBorder(t, c)
	hold(rec, "session.resize_pane")
	c.newCtx(SrcKey).setSplitRatio(b, b.RatioAt(25))
	c.newCtx(SrcKey).setSplitRatio(b, b.RatioAt(27))
	st := c.resizing[splitKey(b)]
	c.setSession(newSessionState("sess", testView()))
	rec.releaseHeld()
	pump(c)
	if st.busy || st.next != nil || len(c.resizing) != 0 {
		t.Errorf("session changed: busy %v next %v, %d left", st.busy, st.next, len(c.resizing))
	}
}

// Once a call is answered and until its view comes, the cell it asked
// for is the one compared: asking for it again sends nothing, asking
// for the view's cell sends. After a new connection, whatever the
// view's revision (a restarted server's may be lower), the view's.
func TestSetSplitRatioAnsweredNotShown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, _ := loopClient(t, splitIDs)
		startLoop(t, c)
		synctest.Wait()
		f.setHoldEvents(true)
		ask := func(pos int) (out resizeOutcome) {
			onLoop(t, c, func() {
				b, _ := c.lay.Border("s0")
				out = c.newCtx(SrcModeKey).setSplitRatio(b, b.RatioAt(pos))
			})
			settle(time.Second)
			return out
		}
		if got := ask(25); got != resizeSent {
			t.Fatalf("25: %v", got)
		}
		if got := ask(25); got != resizeThere {
			t.Errorf("25 again, view not in: %v", got)
		}
		if got := ask(20); got != resizeSent {
			t.Errorf("back to the view's 20: %v", got)
		}
		f.setHoldEvents(false)
		settle(time.Second)
	})

	c, _ := testClient(t, "ctrl+b")
	b := testBorder(t, c)
	c.newCtx(SrcModeKey).setSplitRatio(b, b.RatioAt(25))
	pump(c)
	st := c.resizing[splitKey(b)]
	if st == nil {
		t.Fatal("no entry")
	}
	st.rev = 100 // answered at 100; the view (1) not there yet
	if got := c.newCtx(SrcModeKey).setSplitRatio(b, b.RatioAt(25)); got != resizeThere {
		t.Errorf("same link: %v", got)
	}
	c.setLink(newFakeLink(), "me")
	if got := c.newCtx(SrcModeKey).setSplitRatio(b, b.RatioAt(25)); got != resizeSent {
		t.Errorf("new link, lower revision: %v, want the view's cell compared", got)
	}
}

// releaseAt applies and answers the i'th call holdView holds.
func (l *fakeLink) releaseAt(i int) {
	l.mu.Lock()
	tc := l.held[i]
	l.held = slices.Delete(l.held, i, i+1)
	l.mu.Unlock()
	l.answer(l.apply(tc))
}

// heldCount is how many calls holdView holds.
func (l *fakeLink) heldCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.held)
}

// heldSplits counts the held resize_pane calls by the block before the
// line, which names the split here.
func (l *fakeLink) heldSplits() map[string]int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := map[string]int{}
	for _, tc := range l.held {
		var a resizeArgs
		json.Unmarshal(tc.b, &a)
		n[a.Before]++
	}
	return n
}

// recorded returns the calls the link has recorded so far.
func (l *fakeLink) recorded() []call {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.calls)
}

// A model of setSplitRatio and shiftSplit against the fake server, with
// two splits, requests from keys and motions, absolute and relative,
// answers in any order and views held back: never more than one call
// out per split; once everything is answered and shown, each line is
// in the last cell asked for, nothing is left behind, and there were no
// more calls than requests.
func TestSetSplitRatioModel(t *testing.T) {
	threePanes := func(f *fakeRex) {
		w := &f.layout.Windows[0]
		w.Layers[0].Layout = &rex.Node{Split: &rex.Split{SplitID: "s0", Direction: "horizontal", Ratio: 0.5,
			Before: rex.Node{BlockID: "b0"},
			After: rex.Node{Split: &rex.Split{SplitID: "s1", Direction: "vertical", Ratio: 0.5,
				Before: rex.Node{BlockID: "b2"}, After: rex.Node{BlockID: "b3"}}}}}
		w.Layers[0].Blocks = append(w.Layers[0].Blocks, rex.Block{BlockID: "b3", Owner: "me"})
	}
	// the cells each line may take in the 40x9 layout: s0's column in
	// [1, 38], s1's row in [1, 7]
	lo, hi := map[string]int{"s0": 1, "s1": 1}, map[string]int{"s0": 38, "s1": 7}
	for seed := int64(1); seed <= 12; seed++ {
		synctest.Test(t, func(t *testing.T) {
			r := rand.New(rand.NewSource(seed))
			c, f, l := loopClient(t, threePanes)
			startLoop(t, c)
			synctest.Wait()
			hold(l, "session.resize_pane")
			l.calls = nil
			exp := map[string]int{}
			onLoop(t, c, func() { exp["s0"], exp["s1"] = linePos(c, "s0"), linePos(c, "s1") })
			requests, viewsHeld := 0, false
			for op := range 40 {
				switch k := r.Intn(10); {
				case k < 5:
					id := []string{"s0", "s1"}[r.Intn(2)]
					src := []Source{SrcKey, SrcModeKey}[r.Intn(2)]
					rel := r.Intn(2) == 0
					amt := r.Intn(7) - 3
					pos := r.Intn(hi[id]+6) - 2
					onLoop(t, c, func() {
						b, ok := c.lay.Border(id)
						if !ok {
							t.Errorf("seed %d op %d: %s not drawn", seed, op, id)
							return
						}
						if rel {
							c.newCtx(src).shiftSplit(b, amt)
						} else {
							c.newCtx(src).setSplitRatio(b, b.RatioAt(pos))
						}
					})
					if rel {
						pos = exp[id] + amt
					}
					exp[id] = min(max(pos, lo[id]), hi[id])
					requests++
				case k < 8:
					if n := l.heldCount(); n > 0 {
						l.releaseAt(r.Intn(n))
					}
				default:
					viewsHeld = !viewsHeld
					f.setHoldEvents(viewsHeld)
				}
				settle(time.Second)
				for blk, n := range l.heldSplits() {
					if n > 1 {
						t.Fatalf("seed %d op %d: %d calls out for the split after %s", seed, op, n, blk)
					}
				}
			}
			f.setHoldEvents(false)
			for range 10 {
				if l.heldCount() == 0 {
					break
				}
				l.releaseAt(0)
				settle(time.Second)
			}
			settle(time.Second)
			onLoop(t, c, func() {
				for _, id := range []string{"s0", "s1"} {
					if p := linePos(c, id); p != exp[id] {
						t.Errorf("seed %d: %s at %d, want %d", seed, id, p, exp[id])
					}
				}
				if len(c.resizing) != 0 {
					t.Errorf("seed %d: %d entries left", seed, len(c.resizing))
				}
			})
			if n := len(resizes(t, l.recorded())); n > requests {
				t.Errorf("seed %d: %d calls for %d requests", seed, n, requests)
			}
		})
	}
}

// hookActions makes resize-pane without -Z act on its -t value through
// the test-only hook: "a30" asks for split s0's line at column 30, "s+5"
// shifts it 5 cells, anything else calls other (if not nil) with the
// value. Each action reads the border from c.lay as the command runs.
func hookActions(t *testing.T, other func(x *Ctx, v string)) {
	t.Helper()
	resizePaneHook = func(x *Ctx, a *command.Args) error {
		v, _ := a.Get('t')
		b, ok := x.c.lay.Border("s0")
		switch {
		case !ok:
			t.Errorf("hook %q: no border", v)
		case strings.HasPrefix(v, "a"):
			pos, _ := strconv.Atoi(v[1:])
			x.setSplitRatio(b, b.RatioAt(pos))
		case strings.HasPrefix(v, "s"):
			n, _ := strconv.Atoi(v[1:])
			x.shiftSplit(b, n)
		case other != nil:
			other(x, v)
		}
		return nil
	}
	t.Cleanup(func() { resizePaneHook = nil })
}

// A list resumed by a view acts on that view's layout: from column 20,
// resize to 30 then back to 20 ends at 20; two shifts of 5 end at 30.
func TestSetSplitRatioListResumesOnNewLayout(t *testing.T) {
	for _, tt := range []struct {
		list  string
		final int
		calls int
	}{
		{"resize-pane -t a30 ; resize-pane -t a20 ; rename-window marker", 20, 2},
		{"resize-pane -t s+5 ; resize-pane -t s+5 ; rename-window marker", 30, 2},
	} {
		synctest.Test(t, func(t *testing.T) {
			hookActions(t, nil)
			c, _, l := loopClient(t, splitIDs, paneCalls)
			startLoop(t, c)
			synctest.Wait()
			l.calls = nil
			runOnLoop(t, c, SrcKey, tt.list)
			settle(time.Second)
			calls := l.recorded()
			onLoop(t, c, func() {
				if p := linePos(c, "s0"); p != tt.final || len(resizes(t, calls)) != tt.calls {
					t.Errorf("%s: line at %d with %d calls, want %d with %d", tt.list, p, len(resizes(t, calls)), tt.final, tt.calls)
				}
			})
			m := methods(calls)
			lastResize := -1
			for j, name := range m {
				if name == "session.resize_pane" {
					lastResize = j
				}
			}
			if i := slices.Index(m, "session.set_window_label"); i < 0 || i < lastResize {
				t.Errorf("%s: the marker didn't run after the resizes: %v", tt.list, m)
			}
		})
	}
}

// outPerSplit counts the resize_pane calls out, held or applied but not
// answered, by the block before the line.
func (l *fakeLink) outPerSplit() map[string]int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := map[string]int{}
	for _, tc := range append(slices.Clone(l.held), l.applied...) {
		if tc.method != "session.resize_pane" {
			continue
		}
		var a resizeArgs
		json.Unmarshal(tc.b, &a)
		n[a.Before]++
	}
	return n
}

// A list released by an answer whose view is already in runs its rest
// behind the next call the answer sends, never beside it: a motion sends
// 25; the list's resize to 25 waits for it; a motion to 27 is kept; the
// view comes, then the answer: 27 goes out, the list's 30 is kept
// behind it, and the line ends at 30.
func TestSetSplitRatioListAfterNext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hookActions(t, nil)
		c, _, l := loopClient(t, splitIDs, paneCalls)
		startLoop(t, c)
		synctest.Wait()
		hold(l, "session.resize_pane")
		motion := func(pos int) {
			onLoop(t, c, func() {
				b, _ := c.lay.Border("s0")
				c.newCtx(SrcModeKey).setSplitRatio(b, b.RatioAt(pos))
			})
		}
		motion(25)
		runOnLoop(t, c, SrcKey, "resize-pane -t a25 ; resize-pane -t a30 ; rename-window marker")
		motion(27)
		settle(time.Second)
		l.applyHeld() // 25 lands and its view comes, unanswered
		hold(l, "session.resize_pane")
		settle(time.Second)
		l.answerHeld()
		settle(time.Second)
		for blk, n := range l.outPerSplit() {
			if n > 1 {
				t.Errorf("%d calls out for the split after %s", n, blk)
			}
		}
		for range 4 {
			if l.heldCount() > 0 {
				l.releaseOne()
			}
			settle(time.Second)
		}
		onLoop(t, c, func() {
			if p := linePos(c, "s0"); p != 30 || len(c.lists) != 0 {
				t.Errorf("line at %d, want 30; %d lists", p, len(c.lists))
			}
		})
	})
}

// A model of lists of resizes (absolute and shifts) and a marker, mixed
// with motions, answers in any order, views before answers and views
// held back, with the list deadline far out: every list finishes, its
// marker runs once, with the line at its last request's cell or a later
// request's; never two calls out; the line ends at the newest request.
func TestSetSplitRatioListModel(t *testing.T) {
	old := listWait
	listWait = 1000 * time.Hour
	t.Cleanup(func() { listWait = old })
	const lo, hi = 1, 38 // s0's column in the 40-wide layout
	for seed := int64(1); seed <= 20; seed++ {
		synctest.Test(t, func(t *testing.T) {
			r := rand.New(rand.NewSource(seed))
			var c *Client
			var targets []int        // every request's cell, in the order they ran
			last := map[string]int{} // a list's last request, by its marker
			markers := map[string]int{}
			exp := 20
			ask := func(cell int) {
				exp = min(max(cell, lo), hi)
				targets = append(targets, exp)
			}
			// -t is "a<col>" or "s<cells>", with ":<marker>" on a list's
			// last request, or "m<n>", the marker
			resizePaneHook = func(x *Ctx, a *command.Args) error {
				v, _ := a.Get('t')
				if strings.HasPrefix(v, "m") {
					markers[v]++
					p, ok := linePos(c, "s0"), false
					for _, cell := range targets[last[v]:] {
						ok = ok || cell == p
					}
					if !ok {
						t.Errorf("seed %d: marker %s with the line at %d, not at %v", seed, v, p, targets[last[v]:])
					}
					return nil
				}
				v, marker, _ := strings.Cut(v, ":")
				n, _ := strconv.Atoi(v[1:])
				b, _ := x.c.lay.Border("s0")
				if v[0] == 'a' {
					ask(n)
					x.setSplitRatio(b, b.RatioAt(n))
				} else {
					ask(exp + n)
					x.shiftSplit(b, n)
				}
				if marker != "" {
					last[marker] = len(targets) - 1
				}
				return nil
			}
			t.Cleanup(func() { resizePaneHook = nil })
			var f *fakeRex
			var l *fakeLink
			c, f, l = loopClient(t, splitIDs, paneCalls)
			startLoop(t, c)
			synctest.Wait()
			hold(l, "session.resize_pane")
			lists, viewsHeld := 0, false
			request := func(suffix string) string {
				if r.Intn(2) == 0 {
					return fmt.Sprintf("resize-pane -t a%d%s ; ", r.Intn(44)-2, suffix)
				}
				return fmt.Sprintf("resize-pane -t s%+d%s ; ", r.Intn(9)-4, suffix)
			}
			for op := range 50 {
				switch k := r.Intn(12); {
				case k < 3:
					var waiting int
					onLoop(t, c, func() { waiting = len(c.lists) })
					if waiting >= 6 {
						break
					}
					lists++
					m := fmt.Sprintf("m%d", lists)
					line := ""
					if r.Intn(2) == 0 {
						line = request("")
					}
					line += request(":"+m) + "resize-pane -t " + m
					runOnLoop(t, c, SrcKey, line)
				case k < 5:
					pos := r.Intn(44) - 2
					onLoop(t, c, func() {
						b, _ := c.lay.Border("s0")
						ask(pos)
						c.newCtx(SrcModeKey).setSplitRatio(b, b.RatioAt(pos))
					})
				case k < 8:
					if n := l.heldCount(); n > 0 {
						l.releaseAt(r.Intn(n))
					}
				case k < 9:
					l.applyHeld() // land, views come, answers later
					hold(l, "session.resize_pane")
				case k < 10:
					l.answerHeld()
				default:
					viewsHeld = !viewsHeld
					f.setHoldEvents(viewsHeld)
				}
				settle(time.Second)
				for blk, n := range l.outPerSplit() {
					if n > 1 {
						t.Fatalf("seed %d op %d: %d calls out for the split after %s", seed, op, n, blk)
					}
				}
			}
			f.setHoldEvents(false)
			for range 20 {
				l.answerHeld()
				if l.heldCount() > 0 {
					l.releaseAt(0)
				}
				settle(time.Second)
			}
			onLoop(t, c, func() {
				if p := linePos(c, "s0"); p != exp {
					t.Errorf("seed %d: line at %d, want %d", seed, p, exp)
				}
				if len(c.lists) != 0 || len(c.resizing) != 0 {
					t.Errorf("seed %d: %d lists, %d resizes left", seed, len(c.lists), len(c.resizing))
				}
			})
			for i := 1; i <= lists; i++ {
				if n := markers[fmt.Sprintf("m%d", i)]; n != 1 {
					t.Errorf("seed %d: marker m%d ran %d times", seed, i, n)
				}
			}
		})
	}
}
