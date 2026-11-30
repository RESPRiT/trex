package client

// A fuzz of the panes' sizes (sendSize, sizesHeld): random gestures of
// every drag kind, outer resizes, other clients' layout and ownership
// changes, commands, keys, reconnects, and the server's answers to
// terminal.resize (and, in some runs, resize_layer and resize_pane) held
// and given in random order. Each run ends with every button up, the
// panes trex's or nobody's and every call answered, and checks that no
// block ever had two resizes out, nothing still holds the sizes, and
// every pane's terminal is at the size trex draws it. Seeds:
// TREX_SIZE_FUZZ_SEEDS (default 25 a variant).

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/layout"
	"github.com/RESPRiT/trex/internal/rex"
)

const rzMethod = "com.superlogical.terminal.resize"

// rvSetup: w0 has tiled b0 | b2 (split s0) and a floating layer b9 | b8
// (split fs); w1 has b1.
func rvSetup(f *fakeRex) {
	f.paneCalls = true
	splitIDs(f)
	w := &f.layout.Windows[0]
	w.Layers = append(w.Layers, rex.Layer{LayerID: "layer:f", Kind: "floating", Bounds: [4]float64{0.1, 0.1, 0.6, 0.6},
		Layout: &rex.Node{Split: &rex.Split{SplitID: "fs", Direction: "horizontal", Ratio: 0.5,
			Before: rex.Node{BlockID: "b9"}, After: rex.Node{BlockID: "b8"}}},
		Blocks: []rex.Block{{BlockID: "b9", Owner: "me"}, {BlockID: "b8", Owner: "me"}}})
}

// rvHarness drives a loop client with resize answers under its control.
type rvHarness struct {
	t       *testing.T
	c       *Client
	f       *fakeRex
	rng     *rand.Rand
	log     []string
	refuse  bool // allow refusals of terminal.resize
	holdLM  bool // also hold resize_layer / resize_pane answers
	refused map[string][]size
}

func (h *rvHarness) logf(format string, a ...any) { h.log = append(h.log, fmt.Sprintf(format, a...)) }

func (h *rvHarness) holdOn(l *fakeLink) {
	l.mu.Lock()
	l.holdView[rzMethod] = true
	if h.holdLM {
		l.holdView["session.resize_layer"] = true
		l.holdView["session.resize_pane"] = true
	}
	l.mu.Unlock()
}

func (h *rvHarness) ev(e uv.Event) {
	h.logf("ev %T %+v", e, e)
	onLoop(h.t, h.c, func() { h.c.handleInput(e) })
	settle(time.Millisecond)
}

func (h *rvHarness) cmd(line string) {
	h.logf("cmd %s", line)
	onLoop(h.t, h.c, func() { _ = runCmd(h.c, SrcPrompt, line) })
	settle(time.Millisecond)
}

// outstanding checks that no block has two terminal.resize calls out.
func (h *rvHarness) outstanding() {
	l := h.f.newest()
	l.mu.Lock()
	defer l.mu.Unlock()
	n := map[string]int{}
	for _, tc := range append(append([]thenCall{}, l.held...), l.applied...) {
		if tc.method != rzMethod {
			continue
		}
		var p struct {
			B string `json:"block_id"`
		}
		json.Unmarshal(tc.b, &p)
		n[p.B]++
		if n[p.B] > 1 {
			h.t.Errorf("two resize calls out for %s", p.B)
		}
	}
}

// answerStep applies, answers or refuses some held calls, in random order.
func (h *rvHarness) answerStep(n int) {
	h.outstanding()
	l := h.f.newest()
	for range n {
		l.mu.Lock()
		nh, na := len(l.held), len(l.applied)
		if nh+na == 0 {
			l.mu.Unlock()
			return
		}
		i := h.rng.Intn(nh + na)
		if i < nh {
			tc := l.held[i]
			l.held = append(l.held[:i:i], l.held[i+1:]...)
			l.mu.Unlock()
			if h.refuse && tc.method == rzMethod && h.rng.Intn(6) == 0 {
				h.logf("refuse %s %s", tc.method, tc.b)
				var p struct {
					B string             `json:"block_id"`
					A struct{ C, R int } `json:"args"`
				}
				json.Unmarshal(tc.b, &p)
				p.A.C, p.A.R = 0, 0
				var q struct {
					Args struct {
						Columns int `json:"columns"`
						Rows    int `json:"rows"`
					} `json:"args"`
				}
				json.Unmarshal(tc.b, &q)
				if h.refused == nil {
					h.refused = map[string][]size{}
				}
				h.refused[p.B] = append(h.refused[p.B], size{q.Args.Columns, q.Args.Rows})
				err := &rex.APIError{Code: "internal", Message: "nope", Status: 500}
				l.asyncErrs <- &rex.CallError{Method: tc.method, Err: err}
				tc.then(nil, err)
			} else {
				h.logf("apply %s %s", tc.method, tc.b)
				tc = l.apply(tc)
				if h.rng.Intn(2) == 0 {
					h.logf("  answer now")
					l.answer(tc)
				} else {
					l.mu.Lock()
					l.applied = append(l.applied, tc)
					l.mu.Unlock()
				}
			}
		} else {
			i -= nh
			tc := l.applied[i]
			l.applied = append(l.applied[:i:i], l.applied[i+1:]...)
			l.mu.Unlock()
			h.logf("answer %s %s", tc.method, tc.b)
			l.answer(tc)
		}
		if h.rng.Intn(3) == 0 {
			settle(time.Millisecond)
		}
	}
	settle(time.Millisecond)
}

// drain answers everything held, in order, until nothing is.
func (h *rvHarness) drain() {
	for range 200 {
		l := h.f.newest()
		l.mu.Lock()
		held, applied := l.held, l.applied
		l.held, l.applied = nil, nil
		l.mu.Unlock()
		if len(held)+len(applied) == 0 {
			settle(100 * time.Millisecond)
			l.mu.Lock()
			n := len(l.held) + len(l.applied)
			l.mu.Unlock()
			if n == 0 {
				return
			}
			continue
		}
		for _, tc := range applied {
			l.answer(tc)
		}
		for _, tc := range held {
			l.answer(l.apply(tc))
		}
		settle(10 * time.Millisecond)
	}
	h.t.Errorf("drain: calls keep coming")
}

type rvGeo struct {
	ok          bool
	outer       [4]int // x y w h of the float box
	b9, b8      [4]int
	s0x         int
	tiledY0     int
	tiledH      int
	w, h        int
	floatsShown bool
}

func (h *rvHarness) geo() rvGeo {
	var g rvGeo
	onLoop(h.t, h.c, func() {
		c := h.c
		g.w, g.h = c.w, c.h
		if c.lay == nil {
			return
		}
		g.ok = true
		if len(c.lay.Floats) > 0 {
			o := c.lay.Floats[0].Outer
			g.outer = [4]int{o.X, o.Y, o.W, o.H}
			g.floatsShown = true
		}
		if r, ok := c.paneRect("b9"); ok {
			g.b9 = [4]int{r.X, r.Y, r.W, r.H}
		}
		if r, ok := c.paneRect("b8"); ok {
			g.b8 = [4]int{r.X, r.Y, r.W, r.H}
		}
		g.s0x = -1
		if r, ok := c.paneRect("b0"); ok {
			if _, ok2 := c.paneRect("b2"); ok2 {
				g.s0x = r.X + r.W
				g.tiledY0, g.tiledH = r.Y, r.H
			}
		}
	})
	return g
}

func (h *rvHarness) pt() (int, int) {
	g := h.geo()
	// Mostly inside, sometimes out past the edges.
	x := h.rng.Intn(g.w+6) - 3
	y := h.rng.Intn(g.h+6) - 3
	return x, y
}

// midDragEvent runs something other than the drag, as can come mid-drag.
func (h *rvHarness) midDragEvent() {
	switch h.rng.Intn(9) {
	case 0:
		h.outerResize()
	case 1:
		h.otherLayout()
	case 2:
		h.answerStep(1 + h.rng.Intn(4))
	case 3:
		h.cmd("resize-pane -Z")
	case 4:
		h.logf("other client activates w1/w0")
		if h.rng.Intn(2) == 0 {
			h.f.setActive("w1")
		} else {
			h.f.setActive("w0")
		}
		settle(time.Millisecond)
	case 5:
		h.ev(uv.KeyPressEvent(key("a")))
	case 6:
		h.othersOwn()
	case 7:
		h.cmd([]string{"next-window", "previous-window", "select-window -t :0"}[h.rng.Intn(3)])
	case 8:
		h.answerStep(10)
	}
}

func (h *rvHarness) gesture() {
	g := h.geo()
	if !g.ok {
		return
	}
	var x, y int
	mod := uv.KeyMod(0)
	kind := h.rng.Intn(7)
	o := g.outer
	switch {
	case kind <= 2 && g.floatsShown: // a corner or edge of the box
		xs := []int{o[0], o[0] + o[2] - 1, o[0] + h.rng.Intn(max(o[2], 1))}
		ys := []int{o[1], o[1] + o[3] - 1, o[1] + h.rng.Intn(max(o[3], 1))}
		x, y = xs[h.rng.Intn(3)], ys[h.rng.Intn(3)]
	case kind == 3 && g.floatsShown: // alt-drag
		x, y, mod = o[0]+1+h.rng.Intn(max(o[2]-2, 1)), o[1]+1+h.rng.Intn(max(o[3]-2, 1)), uv.ModAlt
	case kind == 4 && g.b9[2] > 0 && g.b8[2] > 0: // the float's split
		x, y = g.b9[0]+g.b9[2], g.b9[1]+h.rng.Intn(max(g.b9[3], 1))
	case kind == 5 && g.s0x >= 0: // the tiled border
		x, y = g.s0x, g.tiledY0+h.rng.Intn(max(g.tiledH, 1))
	case kind == 6:
		x, y, mod = h.rng.Intn(g.w), h.rng.Intn(g.h), uv.ModCtrl
	default:
		x, y = h.rng.Intn(g.w), h.rng.Intn(g.h)
	}
	h.logf("gesture kind %d at %d,%d mod %v", kind, x, y, mod)
	h.ev(uv.MouseClickEvent{X: x, Y: y, Button: left, Mod: mod})
	n := 1 + h.rng.Intn(8)
	var lx, ly int
	for range n {
		lx, ly = h.pt()
		h.ev(uv.MouseMotionEvent{X: lx, Y: ly, Button: left, Mod: mod})
		if h.rng.Intn(4) == 0 {
			h.midDragEvent()
		}
	}
	switch h.rng.Intn(8) {
	case 0, 1, 2:
		h.ev(uv.MouseReleaseEvent{X: lx, Y: ly, Button: left, Mod: mod})
	case 3: // Escape, then the release
		h.ev(uv.KeyPressEvent(key("escape")))
		h.ev(uv.MouseReleaseEvent{X: lx, Y: ly, Button: left, Mod: mod})
	case 4: // a second button
		h.ev(uv.MouseClickEvent{X: lx, Y: ly, Button: uv.MouseRight})
		h.ev(uv.MouseReleaseEvent{X: lx, Y: ly, Button: uv.MouseRight})
		h.ev(uv.MouseReleaseEvent{X: lx, Y: ly, Button: left, Mod: mod})
	case 5: // focus out
		h.ev(uv.BlurEvent{})
	case 6: // the release lost: the next press of the button abandons it
		h.logf("release lost")
	case 7: // released outside
		h.ev(uv.MouseReleaseEvent{X: g.w + 3, Y: -2, Button: left, Mod: mod})
	}
}

func (h *rvHarness) outerResize() {
	w, hh := 20+h.rng.Intn(60), 8+h.rng.Intn(25)
	h.logf("outer resize %dx%d", w, hh)
	onLoop(h.t, h.c, func() {
		h.c.w, h.c.h = w, hh
		h.c.applyView()
	})
	settle(time.Millisecond)
}

func (h *rvHarness) otherLayout() {
	f := h.f
	f.mu.Lock()
	w := &f.layout.Windows[0]
	switch h.rng.Intn(3) {
	case 0:
		for li := range w.Layers {
			if w.Layers[li].Kind == "floating" {
				x, y := h.rng.Float64()*0.5, h.rng.Float64()*0.5
				ww, hh := 0.1+h.rng.Float64()*(1-x-0.1), 0.1+h.rng.Float64()*(1-y-0.1)
				w.Layers[li].Bounds = [4]float64{x, y, ww, hh}
				h.logf("other: layer bounds %v", w.Layers[li].Bounds)
			}
		}
	case 1:
		if s := w.Layers[0].Layout.Split; s != nil {
			s.Ratio = 0.1 + 0.8*h.rng.Float64()
			h.logf("other: s0 ratio %v", s.Ratio)
		}
	case 2:
		for li := range w.Layers {
			if s := w.Layers[li].Layout.Split; s != nil && w.Layers[li].Kind == "floating" {
				s.Ratio = 0.1 + 0.8*h.rng.Float64()
				h.logf("other: fs ratio %v", s.Ratio)
			}
		}
	}
	f.changed()
	f.mu.Unlock()
	settle(time.Millisecond)
}

var rvBlocks = []string{"b0", "b2", "b9", "b8", "b1"}

func (h *rvHarness) othersOwn() {
	b := rvBlocks[h.rng.Intn(len(rvBlocks))]
	switch h.rng.Intn(3) {
	case 0:
		w, hh := 5+h.rng.Intn(40), 3+h.rng.Intn(15)
		h.logf("other takes %s %dx%d", b, w, hh)
		othersTake(h.f, b, w, hh)
	case 1:
		h.logf("owner of %s: none", b)
		h.f.setOwner(b, "")
	case 2:
		h.logf("owner of %s: me (passed down)", b)
		h.f.setOwner(b, "me")
	}
	settle(time.Millisecond)
}

func (h *rvHarness) reconnect() {
	h.logf("drop")
	old := h.f.newest()
	old.mu.Lock()
	old.t = nil // a call on the dead link is what rex.Conn takes as lost
	old.mu.Unlock()
	old.drop()
	settle(5 * time.Second)
	h.holdOn(h.f.newest())
}

func (h *rvHarness) step(allowReconnect bool) {
	switch r := h.rng.Intn(100); {
	case r < 32:
		h.gesture()
	case r < 55:
		h.answerStep(1 + h.rng.Intn(6))
	case r < 62:
		h.outerResize()
	case r < 70:
		h.cmd(fmt.Sprintf("resize-pane -%s %d", []string{"L", "R", "U", "D"}[h.rng.Intn(4)], 1+h.rng.Intn(4)))
	case r < 74:
		h.cmd("resize-pane -Z")
	case r < 82:
		h.otherLayout()
	case r < 87:
		h.othersOwn()
	case r < 91:
		h.ev(uv.KeyPressEvent(key("a")))
	case r < 94:
		h.cmd([]string{"next-window", "previous-window", "select-window -t :0", "select-pane -t b9", "select-pane -t b0"}[h.rng.Intn(5)])
	case r < 98:
		d := time.Duration(h.rng.Intn(3000)) * time.Millisecond
		h.logf("settle %v", d)
		settle(d)
	default:
		if allowReconnect {
			h.reconnect()
		}
	}
}

// rvCheck returns the mismatches: a pane trex owns, drawn at trex's own
// size, whose terminal is at another size; and a hold left on.
func (h *rvHarness) check() []string {
	var bad []string
	type drawn struct {
		id   string
		want size
	}
	var ps []drawn
	var held, waiting, outside bool
	var sizing []string
	var sizes map[string]size
	onLoop(h.t, h.c, func() {
		c := h.c
		held, waiting = c.sizesHeld(), c.sizesWaiting
		for b, p := range c.sizing {
			if p.gen == c.gen {
				sizing = append(sizing, fmt.Sprintf("%s:%v", b, p.sent))
			}
		}
		sizes = map[string]size{}
		for k, v := range c.sizes {
			sizes[k] = v
		}
		if c.lay == nil {
			return
		}
		outside = c.lay.Outside()
		for _, lp := range c.lay.Panes {
			ps = append(ps, drawn{lp.BlockID, size{lp.Rect.W, lp.Rect.H}})
		}
		if c.mouse.drag != nil {
			bad = append(bad, fmt.Sprintf("drag still in progress: %T", c.mouse.drag.owner))
		}
	})
	if held {
		bad = append(bad, "sizesHeld still true")
	}
	if waiting {
		bad = append(bad, "sizesWaiting still true")
	}
	if len(sizing) > 0 {
		bad = append(bad, fmt.Sprintf("calls out: %v", sizing))
	}
	if outside {
		bad = append(bad, "window still laid out at another client's size")
	}
	for _, p := range ps {
		h.f.mu.Lock()
		owner := h.f.owners[p.id]
		got := h.f.size[p.id]
		desired := h.f.desired[p.id]["me"]
		h.f.mu.Unlock()
		if owner != "me" && owner != "" {
			bad = append(bad, fmt.Sprintf("%s owned by %q", p.id, owner))
			continue
		}
		if got != p.want && slices.Contains(h.refused[p.id], sizes[p.id]) {
			bad = append(bad, fmt.Sprintf("REFUSED-ONLY %s", p.id))
			continue
		}
		if got != p.want {
			bad = append(bad, fmt.Sprintf("%s drawn %v, terminal %v (trex believes %v, server keeps %v for me)", p.id, p.want, got, sizes[p.id], desired))
		}
	}
	return bad
}

func rvRun(t *testing.T, seed int64, steps int, refuse, holdLM, reconnect bool) (bad []string, log []string) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, rvSetup)
		c.w, c.h = 60, 20
		c.opts.Mouse, c.mouseReporting, c.input.p.Mouse = true, true, true
		addDrawer(t, c)
		h := &rvHarness{t: t, c: c, f: f, rng: rand.New(rand.NewSource(seed)), refuse: refuse, holdLM: holdLM}
		startLoop(t, c)
		synctest.Wait()
		settle(time.Second)
		h.holdOn(l)
		for range steps {
			h.step(reconnect)
		}
		// End: buttons up, ownership back to trex, every call answered.
		h.ev(uv.MouseReleaseEvent{X: 0, Y: 0, Button: left})
		h.ev(uv.MouseReleaseEvent{X: 0, Y: 0, Button: uv.MouseRight})
		h.logf("restore owners")
		for i, b := range rvBlocks {
			f.mu.Lock()
			o := f.owners[b]
			f.mu.Unlock()
			if o != "me" {
				if i%2 == 0 {
					f.setOwner(b, "")
				} else {
					f.setOwner(b, "me")
				}
				settle(time.Millisecond)
			}
		}
		h.drain()
		settle(2 * time.Second)
		h.drain()
		bad, log = h.check(), h.log
	})
	return bad, log
}

func rvSeeds() int {
	if s := os.Getenv("TREX_SIZE_FUZZ_SEEDS"); s != "" {
		n, _ := strconv.Atoi(s)
		return n
	}
	return 25
}

func rvFuzz(t *testing.T, refuse, holdLM, reconnect bool) {
	n := rvSeeds()
	fails := 0
	kinds := map[string]int{}
	for seed := int64(1); seed <= int64(n); seed++ {
		bad, log := rvRun(t, seed, 40, refuse, holdLM, reconnect)
		// A refused size with none newer waiting is believed sent, as
		// on main (docs/untested.md).
		bad = slices.DeleteFunc(bad, func(b string) bool { return strings.HasPrefix(b, "REFUSED-ONLY") })
		if len(bad) == 0 {
			continue
		}
		fails++
		for _, b := range bad {
			k := b
			if i := strings.IndexAny(k, " "); i > 0 {
				k = k[i:]
			}
			kinds[strings.SplitN(k, "(", 2)[0]]++
		}
		if fails <= 3 {
			t.Errorf("seed %d: %v\nlog:\n  %s", seed, bad, strings.Join(log, "\n  "))
		} else if fails <= 30 {
			t.Errorf("seed %d: %v", seed, bad)
		}
	}
	t.Logf("%d/%d seeds failed; kinds %v", fails, n, kinds)
}

func TestSizeFuzz(t *testing.T)          { rvFuzz(t, false, false, false) }
func TestSizeFuzzHoldLM(t *testing.T)    { rvFuzz(t, false, true, false) }
func TestSizeFuzzReconnect(t *testing.T) { rvFuzz(t, false, true, true) }
func TestSizeFuzzRefuse(t *testing.T)    { rvFuzz(t, true, true, false) }

// Another client takes b0 and leaves it (no owner) while trex's resize
// of b0 is applied but not yet answered: the server keeps the other's
// size (nobody's applies), and trex's size, the one out, is sent again
// once that call is answered (paneSize.again).
func TestSizeOthersLeaveWhileCallOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t)
		startLoop(t, c)
		synctest.Wait()
		settle(time.Second)
		hold(l, rzMethod)
		onLoop(t, c, func() { c.w = 50; c.applyView() })
		settle(time.Millisecond)
		var want size
		onLoop(t, c, func() { want = c.sizes["b0"] })
		l.applyHeld() // the server resizes b0; the answer is on its way
		othersTake(f, "b0", 20, 5)
		settle(time.Millisecond)
		f.setOwner("b0", "")
		settle(time.Millisecond)
		l.answerHeld()
		settle(time.Second)
		if got := f.sizeOf("b0"); got != want {
			t.Errorf("b0's terminal is %v, trex draws and believes %v; resizes sent after the take: %v", got, want, paneResizes(t, l.sent(), "b0"))
		}
	})
}

// The fuzz with another client: mirrors follow the fake server's
// terminal sizes (so a window another client sized is drawn at that size
// and gestures freeze), the other client takes the whole window at random
// sizes, hover comes, the button is held still for seconds, and
// releases are lost (ended at once or by what trex sees next). Each run
// ends with no freeze, the layout drawn the one the state gives, and, when
// trex acted last, every pane at the size drawn.
type r2fz struct {
	*rvHarness
	fed      map[*fakeStream]size
	freezes  int // gestures that froze
	outsides int // steps seen with the window at another's size
}

// sync feeds each newest stream a snapshot at its terminal's size, then a
// resize message whenever the server's size of it changes.
func (h *r2fz) sync() {
	f := h.f
	f.mu.Lock()
	type feed struct {
		s     *fakeStream
		sz    size
		first bool
	}
	var fs []feed
	for b, ss := range f.streams {
		if len(ss) == 0 {
			continue
		}
		s := ss[len(ss)-1]
		sz, ok := f.size[b]
		if !ok || sz.w <= 0 || sz.h <= 0 {
			sz = size{30, 10}
			f.size[b] = sz
		}
		old, seen := h.fed[s]
		if seen && old == sz {
			continue
		}
		fs = append(fs, feed{s, sz, !seen})
	}
	f.mu.Unlock()
	for _, x := range fs {
		var msg []byte
		if x.first {
			msg = otherSnapshot(h.t, x.sz.w, x.sz.h, "x")
		} else {
			msg = fmt.Appendf(nil, resizeMsg, x.sz.w, x.sz.h)
		}
		select {
		case x.s.data <- msg:
			h.fed[x.s] = x.sz
		default:
		}
	}
	settle(time.Millisecond)
}

// otherTakesWindow: another client takes every pane of w0 at the sizes
// its layout of w0 at a random size gives them.
func (h *r2fz) otherTakesWindow() {
	W, H := 15+h.rng.Intn(60), 5+h.rng.Intn(20)
	h.f.mu.Lock()
	win := h.f.layout.Windows[0]
	res := layout.ComputeWindow(&win, layout.Rect{W: W, H: H})
	h.f.mu.Unlock()
	h.logf("other takes w0 at %dx%d", W, H)
	for _, p := range res.Panes {
		othersTake(h.f, p.BlockID, p.Rect.W, p.Rect.H)
	}
	settle(time.Millisecond)
	h.sync()
}

func (h *r2fz) hover() {
	x, y := h.pt()
	h.ev(uv.MouseMotionEvent{X: x, Y: y})
}

func (h *r2fz) gesture2() {
	g := h.geo()
	if !g.ok {
		return
	}
	var x, y int
	mod := uv.KeyMod(0)
	kind := h.rng.Intn(8)
	o := g.outer
	switch {
	case kind <= 2 && g.floatsShown:
		xs := []int{o[0], o[0] + o[2] - 1, o[0] + h.rng.Intn(max(o[2], 1))}
		ys := []int{o[1], o[1] + o[3] - 1, o[1] + h.rng.Intn(max(o[3], 1))}
		x, y = xs[h.rng.Intn(3)], ys[h.rng.Intn(3)]
	case kind == 3 && g.floatsShown:
		x, y, mod = o[0]+1+h.rng.Intn(max(o[2]-2, 1)), o[1]+1+h.rng.Intn(max(o[3]-2, 1)), uv.ModAlt
	case kind == 4 && g.b9[2] > 0 && g.b8[2] > 0:
		x, y = g.b9[0]+g.b9[2], g.b9[1]+h.rng.Intn(max(g.b9[3], 1))
	case kind == 5 && g.s0x >= 0:
		x, y = g.s0x, g.tiledY0+h.rng.Intn(max(g.tiledH, 1))
	case kind == 6:
		x, y, mod = h.rng.Intn(g.w), h.rng.Intn(g.h), uv.ModCtrl
	default:
		x, y = h.rng.Intn(g.w), h.rng.Intn(g.h)
	}
	h.logf("gesture kind %d at %d,%d mod %v", kind, x, y, mod)
	h.ev(uv.MouseClickEvent{X: x, Y: y, Button: left, Mod: mod})
	var fr bool
	onLoop(h.t, h.c, func() { fr = h.c.mouse.freeze.on })
	if fr {
		h.freezes++
	}
	n := h.rng.Intn(8) // 0: a click
	lx, ly := x, y
	for range n {
		lx, ly = h.pt()
		h.ev(uv.MouseMotionEvent{X: lx, Y: ly, Button: left, Mod: mod})
		switch h.rng.Intn(10) {
		case 0, 1:
			h.midDragEvent()
			h.sync()
		case 2:
			h.otherTakesWindow()
		case 3:
			d := time.Duration(2500+h.rng.Intn(2000)) * time.Millisecond
			h.logf("still %v", d)
			settle(d)
		case 4:
			h.hover() // dropped while a button is held
		case 5:
			h.answerStep(1 + h.rng.Intn(4))
			h.sync()
		}
	}
	switch h.rng.Intn(9) {
	case 0, 1, 2:
		h.ev(uv.MouseReleaseEvent{X: lx, Y: ly, Button: left, Mod: mod})
	case 3:
		h.ev(uv.KeyPressEvent(key("escape")))
		h.ev(uv.MouseReleaseEvent{X: lx, Y: ly, Button: left, Mod: mod})
	case 4:
		h.ev(uv.MouseClickEvent{X: lx, Y: ly, Button: uv.MouseRight})
		h.ev(uv.MouseReleaseEvent{X: lx, Y: ly, Button: uv.MouseRight})
		h.ev(uv.MouseReleaseEvent{X: lx, Y: ly, Button: left, Mod: mod})
	case 5:
		h.ev(uv.BlurEvent{})
	case 6, 7:
		h.logf("release lost")
	case 8:
		h.ev(uv.MouseReleaseEvent{X: g.w + 3, Y: -2, Button: left, Mod: mod})
	}
}

func (h *r2fz) step(allowReconnect bool) {
	switch r := h.rng.Intn(100); {
	case r < 30:
		h.gesture2()
	case r < 45:
		h.answerStep(1 + h.rng.Intn(6))
	case r < 50:
		h.outerResize()
	case r < 55:
		h.cmd(fmt.Sprintf("resize-pane -%s %d", []string{"L", "R", "U", "D"}[h.rng.Intn(4)], 1+h.rng.Intn(4)))
	case r < 57:
		h.cmd("resize-pane -Z")
	case r < 62:
		h.otherLayout()
	case r < 65:
		h.othersOwn()
	case r < 75:
		h.otherTakesWindow()
	case r < 80:
		h.hover()
	case r < 84:
		h.ev(uv.KeyPressEvent(key("a")))
	case r < 87:
		h.cmd([]string{"next-window", "previous-window", "select-window -t :0", "select-pane -t b9", "select-pane -t b0"}[h.rng.Intn(5)])
	case r < 97:
		d := time.Duration(h.rng.Intn(4500)) * time.Millisecond
		h.logf("settle %v", d)
		settle(d)
	default:
		if allowReconnect {
			h.reconnect()
			h.fed = map[*fakeStream]size{}
		}
	}
	h.sync()
	if h.geo().ok {
		var o bool
		onLoop(h.t, h.c, func() { o = h.c.lay != nil && h.c.lay.Outside() })
		if o {
			h.outsides++
		}
	}
}

// consistent: no freeze in effect, and the layout drawn is the one the
// window's state gives now.
func (h *r2fz) consistent() []string {
	var bad []string
	onLoop(h.t, h.c, func() {
		c := h.c
		if c.mouse.freeze.on {
			bad = append(bad, "freeze still on")
		}
		if win := c.activeWindow(); win != nil && c.lay != nil && !c.layoutFor(win).Equal(c.lay) {
			bad = append(bad, "layout drawn is stale")
		}
		if c.sizeHoldTimer != nil && !c.mouse.freeze.on && !c.sizesWaiting {
			bad = append(bad, "hold timer armed with nothing held")
		}
	})
	return bad
}

func r2Run(t *testing.T, seed int64, steps int, refuse, holdLM, reconnect bool) (bad []string, log []string, freezes, outsides int) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, rvSetup)
		c.w, c.h = 60, 20
		c.opts.Mouse, c.mouseReporting, c.input.p.Mouse = true, true, true
		addDrawer(t, c)
		rh := &rvHarness{t: t, c: c, f: f, rng: rand.New(rand.NewSource(seed)), refuse: refuse, holdLM: holdLM}
		h := &r2fz{rvHarness: rh, fed: map[*fakeStream]size{}}
		startLoop(t, c)
		synctest.Wait()
		settle(time.Second)
		h.sync()
		h.holdOn(l)
		for range steps {
			h.step(reconnect)
		}
		// The end: buttons up, or a release still lost, shown up by what
		// trex sees next (motion with no button, a key, a press).
		lost := h.rng.Intn(3) == 0
		keyEnd := false
		if lost {
			switch h.rng.Intn(3) {
			case 0:
				h.logf("end: release lost, then hover")
				h.hover()
			case 1:
				h.logf("end: release lost, then a key")
				h.ev(uv.KeyPressEvent(key("a")))
				keyEnd = true
			case 2:
				h.logf("end: release lost, then a click")
				h.ev(uv.MouseClickEvent{X: 0, Y: 0, Button: left})
				h.ev(uv.MouseReleaseEvent{X: 0, Y: 0, Button: left})
			}
		} else {
			h.ev(uv.MouseReleaseEvent{X: 0, Y: 0, Button: left})
			h.ev(uv.MouseReleaseEvent{X: 0, Y: 0, Button: uv.MouseRight})
		}
		otherLast := h.rng.Intn(4) == 0
		h.drain()
		h.sync()
		if otherLast {
			h.otherTakesWindow()
		} else {
			// trex acts last: a key, which takes the panes shown.
			h.logf("end: trex used")
			onLoop(t, c, func() { c.use() })
			settle(time.Millisecond)
		}
		for range 3 {
			h.drain()
			h.sync()
			settle(4 * time.Second)
		}
		h.drain()
		h.sync()
		settle(time.Second)
		bad = h.consistent()
		if !otherLast {
			cb := h.check()
			if keyEnd {
				// A key ends only a gesture that holds sizes; another's
				// (a copy-mode selection, keys working in it, or a drag
				// already dropped, inert) goes on.
				cb = slices.DeleteFunc(cb, func(s string) bool {
					return s == "drag still in progress: *client.copyMode" || s == "drag still in progress: <nil>"
				})
			}
			bad = append(bad, cb...)
		}
		log, freezes, outsides = h.log, h.freezes, h.outsides
	})
	return
}

func r2Fuzz(t *testing.T, refuse, holdLM, reconnect bool) {
	n := rvSeeds()
	fails, freezes, outsides := 0, 0, 0
	kinds := map[string]int{}
	for seed := int64(1); seed <= int64(n); seed++ {
		bad, log, fz, os := r2Run(t, seed, 40, refuse, holdLM, reconnect)
		freezes += fz
		outsides += os
		bad = slices.DeleteFunc(bad, func(b string) bool { return strings.HasPrefix(b, "REFUSED-ONLY") })
		if len(bad) == 0 {
			continue
		}
		fails++
		for _, b := range bad {
			k := b
			if i := strings.IndexAny(k, " "); i > 0 && strings.HasPrefix(k, "b") {
				k = k[i:]
			}
			kinds[strings.SplitN(k, "(", 2)[0]]++
		}
		if fails <= 2 {
			t.Errorf("seed %d: %v\nlog:\n  %s", seed, bad, strings.Join(log, "\n  "))
		} else if fails <= 20 {
			t.Errorf("seed %d: %v", seed, bad)
		}
	}
	t.Logf("%d/%d seeds failed; kinds %v; gestures frozen %d; steps outside %d", fails, n, kinds, freezes, outsides)
}

func TestSizeFuzzOthers(t *testing.T)          { r2Fuzz(t, false, false, false) }
func TestSizeFuzzOthersHoldLM(t *testing.T)    { r2Fuzz(t, false, true, false) }
func TestSizeFuzzOthersReconnect(t *testing.T) { r2Fuzz(t, false, true, true) }
func TestSizeFuzzOthersRefuse(t *testing.T)    { r2Fuzz(t, true, true, false) }
