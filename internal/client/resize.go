package client

import (
	"encoding/json"
	"fmt"
	"math"
	"time"

	"github.com/RESPRiT/trex/internal/layout"
)

// splitResize is session.resize_pane for one split: the call out, if
// any, and the newest ratio asked for while it is out. Keyed by
// splitKey in sessionState.resizing.
//
// resize_pane is not one of the server's ordered methods: calls on one
// connection run concurrently, and a burst of them lands in any order
// (on rex 0.1.0-preview.25, 50 calls sent without waiting answered in a
// scrambled order and left the split at the 24th ratio, not the 50th).
// The ratio is absolute, so the call that lands last wins: to make that
// the newest one, a split has at most one call out, and what is asked
// meanwhile replaces next, which is sent when the call out is answered.
// A drag then sends one call per motion while the server keeps up (it
// answers one in about a third of a millisecond on a local socket), and
// coalesces motions to one per round trip when it doesn't.
type splitResize struct {
	gen  uint64  // the connection (Client.gen) the call went on
	busy bool    // a call is out
	sent float64 // the ratio of the last call sent
	want float64 // the newest ratio asked for: next's, or sent
	next *resizeNext
	// holds are the command lists waiting for the call out besides the
	// one goViewThen holds for it: those whose request it satisfies
	// (see setSplitRatio).
	holds []heldList
	rev   uint64 // the highest revision an answer named
}

// resizeNext is a resize asked for while the split's call is out, and
// the lists waiting for it, its own and those of the requests it
// replaced.
type resizeNext struct {
	x     *Ctx
	b     layout.Border
	ratio float64
	holds []heldList
}

// heldList is a list's command waiting for a call (holdFor), to be told
// how it ended (viewOutcome).
type heldList struct {
	r   *listRun
	cmd uint64
}

// resizeOutcome is what setSplitRatio and shiftSplit did.
type resizeOutcome int

const (
	// resizeNone: nothing to ask (no blocks, NaN, a split too small to
	// divide); no call, and no list waits.
	resizeNone resizeOutcome = iota
	// resizeThere: the line is in that cell, or will be once the call
	// out or the one kept lands; no call. A list waits for that call,
	// or for the view its answer named.
	resizeThere
	// resizeSent: a call went out.
	resizeSent
	// resizeKept: kept, to send once the split's call out is answered;
	// a list waits for the call that sends it, or a newer one.
	resizeKept
)

// splitKey names b's split in sessionState.resizing: its ID, or for a
// view without split IDs, the blocks that pick it.
func splitKey(b layout.Border) string {
	if b.SplitID != "" {
		return b.SplitID
	}
	return b.Direction + "\x00" + b.Before + "\x00" + b.After
}

// setSplitRatio asks the server to move border b's line so that its
// split's before side gets ratio of the split (session.resize_pane), as
// a command's view-changing call (goView): a key's or prompt's counts as
// use and claims the view it makes; a mouse motion's (SrcModeKey) is
// sent plainly; a refusal is flashed as any command's. It is for
// absolute positions, a drag's (layout's DragRatios gives b and ratio);
// a relative resize uses shiftSplit.
//
// b comes from the current layout (c.lay: Result.FindBorder, Border,
// BorderBetween, PaneBorder, or a DragRatios Target's), and ratio from
// it. The ratio is snapped to whole cells of b's split and clamped as
// layout.Border.RatioFor clamps (each side keeps its minimum), which
// also keeps it inside (0, 1), the only range the server accepts (it
// stores any ratio in it as sent, with no minimum pane size of its own).
//
// It sends nothing when the line would stay in the cell it is in: in
// the view's (b.Ratio), or, while a call for the split is out or the
// view hasn't caught up with its answer, in the cell asked for last.
// While a call for the split is out it sends nothing but keeps the
// ratio, to send once that call is answered (see splitResize), unless a
// newer one replaces it first.
//
// A list (resize ; split-window) waits for the call that puts the line
// where its command asked: the one it sends; for one kept, the call
// that sends it or the newer request that replaced it; for a request
// the call out already satisfies, that call; for one answered whose
// view hasn't come, that view. Every wait ends: with the call's answer,
// or its refusal or loss, which drop the list's rest as for any call.
//
// What is kept is dropped when the call out fails: refused (flashed),
// lost with the connection, or replaced by a new connection or session.
// A drag should therefore ask for its final position again on release:
// a request for the cell the line is in sends nothing.
func (x *Ctx) setSplitRatio(b layout.Border, ratio float64) resizeOutcome {
	c := x.c
	if b.Before == "" || b.After == "" || b.Before == b.After || math.IsNaN(ratio) {
		return resizeNone
	}
	cells := b.Cells(min(max(ratio, 0), 1))
	if cells == 0 {
		return resizeNone // too small to divide: Compute draws no line
	}
	ratio = b.RatioFor(cells)
	key := splitKey(b)
	c.settleResizes()
	st := c.resizing[key]
	known := b.Ratio
	if st != nil {
		known = st.want
	}
	if b.Cells(known) == cells {
		if st != nil {
			x.waitFor(st)
		}
		return resizeThere
	}
	if st != nil && st.busy {
		var holds []heldList
		if st.next != nil {
			holds = st.next.holds // the newest request satisfies them too
		}
		if h, ok := x.holdList(); ok {
			holds = append(holds, h)
		}
		if b.Cells(st.sent) == cells {
			st.holds = append(st.holds, holds...)
			st.next, st.want = nil, st.sent // back where the call out puts it
			return resizeThere
		}
		st.next, st.want = &resizeNext{x, b, ratio, holds}, ratio
		return resizeKept
	}
	x.sendSplitRatio(key, b, ratio, nil)
	return resizeSent
}

// shiftSplit moves border b's line by cells (negative: left or up) from
// where the newest request for its split puts it, or from the view's
// position if none is pending: so repeated presses of resize-pane add
// up, though the view hasn't caught up with the first. Otherwise it is
// setSplitRatio, with the same clamp, waits and drops.
//
// TODO: in a split already too small for its minimums, with a request
// pending, RatioFor widens its range from the view's line, not from
// st.want: repro: shrink the window below MinBefore+MinAfter+1, shift
// twice before the first answer's view.
func (x *Ctx) shiftSplit(b layout.Border, cells int) resizeOutcome {
	c := x.c
	c.settleResizes()
	base := b.Ratio
	if st := c.resizing[splitKey(b)]; st != nil {
		base = st.want
	}
	from := b.Cells(base)
	if from == 0 {
		return resizeNone
	}
	start, n := b.Split.X, b.Split.W
	if !b.Vertical() {
		start, n = b.Split.Y, b.Split.H
	}
	cells = min(max(cells, -n), n) // RatioAt clamps the rest; no overflow
	pos := start + from + cells
	return x.setSplitRatio(b, b.RatioAt(pos))
}

// holdList takes x's list's hold, if a list waits on x's command
// (holdFor).
func (x *Ctx) holdList() (heldList, bool) {
	r := x.holdFor()
	if r == nil {
		return heldList{}, false
	}
	return heldList{r, r.cmd}, true
}

// waitFor makes x's list, if any, wait for what puts st's split where it
// was last asked to be: the request kept, the call out, or the view the
// last answer named.
func (x *Ctx) waitFor(st *splitResize) {
	h, ok := x.holdList()
	if !ok {
		return
	}
	c := x.c
	switch {
	case st.next != nil:
		st.next.holds = append(st.next.holds, h)
	case st.busy:
		st.holds = append(st.holds, h)
	default:
		// Answered, not shown yet: wait for its revision. Posted, so
		// that the command ends with the call counted and the list
		// waits (runRest).
		res := json.RawMessage(fmt.Sprintf(`{"revision":%d}`, st.rev))
		c.post(func() { c.viewOutcome(h.r, h.cmd, res, nil) })
	}
}

// releaseHolds tells the lists in hs how the call they waited for ended.
func (c *Client) releaseHolds(hs []heldList, result json.RawMessage, err error) {
	for _, h := range hs {
		c.viewOutcome(h.r, h.cmd, result, err)
	}
}

// settleResizes forgets the splits whose last call is answered and
// shown: no call out, and the view at or past the revision its answer
// named (or on a later connection), so the view's ratio is the one to
// compare with again.
func (c *Client) settleResizes() {
	for key, st := range c.resizing {
		if !st.busy && (st.gen != c.gen || c.view.Revision >= st.rev) {
			delete(c.resizing, key)
		}
	}
}

// sendSplitRatio sends the resize_pane call for b's split, keyed key,
// with holds waiting for it besides the list goViewThen holds, and sends
// the next ratio asked for meanwhile once it is answered.
func (x *Ctx) sendSplitRatio(key string, b layout.Border, ratio float64, holds []heldList) {
	c := x.c
	if c.resizing == nil {
		c.resizing = map[string]*splitResize{}
	}
	st := c.resizing[key]
	if st == nil {
		st = &splitResize{}
		c.resizing[key] = st
	}
	st.gen, st.busy, st.sent, st.want, st.next, st.holds = c.gen, true, ratio, ratio, nil, holds
	c.holdAt = time.Now()
	dir := "horizontal"
	if !b.Vertical() {
		dir = "vertical"
	}
	payload := map[string]any{
		"session_id": c.session, "direction": dir,
		"before_block_id": b.Before, "after_block_id": b.After, "ratio": ratio,
	}
	sess := c.sessionState
	x.goViewThen("session.resize_pane", payload, func(result json.RawMessage, err error) {
		held, next := st.holds, st.next
		st.busy, st.holds, st.next = false, nil, nil
		c.holdAt = time.Now()
		if err == nil && (c.sessionState != sess || c.resizing[key] != st) {
			err = errViewReplaced // another session's, or written off
		}
		if err != nil {
			// Refused (flashed), lost or replaced: what is kept is
			// dropped, and what is asked next starts from the view.
			if c.resizing[key] == st {
				delete(c.resizing, key)
			}
			c.releaseHolds(held, nil, err)
			if next != nil {
				c.releaseHolds(next.holds, nil, err)
			}
			return
		}
		var r struct {
			Revision uint64 `json:"revision"`
		}
		if json.Unmarshal(result, &r) == nil {
			st.rev = max(st.rev, r.Revision)
		}
		if next != nil {
			// The next call holds the lists next carries, not the list
			// this call holds (Client.holding), which this answer ends.
			// TODO: no test pins this clear; removing it survives the
			// suite (defensive): repro: a list's resize is the call out
			// and the same Ctx's kept request goes out from its answer.
			prev := c.holding
			c.holding.r, c.holding.cmd = nil, 0
			next.x.sendSplitRatio(key, next.b, next.ratio, next.holds)
			c.holding = prev
		}
		// Last: a list this releases may run its rest at once, and a
		// resize of this split there must find the call out (next's) and
		// be kept behind it, never sent beside it.
		c.releaseHolds(held, result, nil)
	})
}
