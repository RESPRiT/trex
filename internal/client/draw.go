package client

import (
	"time"

	"github.com/RESPRiT/trex/internal/layout"
	"github.com/RESPRiT/trex/internal/pane"
	"github.com/RESPRiT/trex/internal/render"
	"github.com/RESPRiT/trex/internal/rex"
	"github.com/RESPRiT/trex/internal/status"
)

var (
	// styleBorder and styleBorderActive are trex's borders while
	// pane-border-style and pane-active-border-style are unset
	// (frameBorders); tmux's defaults differ (fg=themelightgrey, and a
	// format choosing among themegreen and others by the pane's state),
	// trex keeping its own look.
	styleBorder       = render.Style{Fg: render.Color{Kind: render.ColorPalette, V: 8}}
	styleBorderActive = render.Style{Fg: render.Color{Kind: render.ColorPalette, V: 2}}
	styleDim          = render.Style{Attrs: render.AttrFaint}
	// The fill outside a window smaller than trex's pane area
	// (drawOutside) is the inactive border's style. tmux 3.8's is
	// fill-character's default, #[fg=themelightgrey]#[acs]~, a middle
	// dot (U+00B7) in the colour of its default pane-border-style, which
	// trex keeps as a rule: the fill follows pane-border-style, and
	// unset, trex's palette 8. (tmux's stays themelightgrey whatever
	// pane-border-style is, measured.)
	//
	// TODO: fill-character is accepted by set-option but not applied: a
	// format with is_inside and is_outside, and #[acs], which trex's
	// formats don't expand.
)

// borderStyles are the styles of a frame's borders: inactive, and the
// active pane's; halves is set when the line between two tiled panes
// is split between them (pane-border-indicators colour or both: see
// layout.Result.ActiveBorder).
type borderStyles struct {
	normal, active render.Style
	halves         bool
	// status is where floating panes' boxes carry tmux's status line
	// (boxStatus: pane-border-status), boxStatusOff for trex's label.
	status int
}

// frameBorders are the borders' styles for a frame, from
// pane-border-style and pane-active-border-style as styleOpt has them
// (each expanded once a frame if it has a format, for the focused pane),
// trex's own while unset, and whether pane-border-indicators splits the
// line between two panes.
//
// TODO: tmux expands pane-border-style for each pane, so a format
// reading the pane's state (pane_in_mode) colours each pane's border
// its own way; trex expands both for the focused pane only.
//
// TODO: pane-border-indicators arrows and both draw arrows on the
// active pane's borders in tmux; trex takes only their colouring.
func (c *Client) frameBorders() borderStyles {
	if tr := c.tr; tr != nil {
		defer func(t0 time.Time) { tr.styleNs += time.Since(t0) }(time.Now())
	}
	c.liveStyleOpt(&c.borderOpt)
	c.liveStyleOpt(&c.activeOpt)
	ind := c.opt.String("pane-border-indicators")
	return borderStyles{c.borderOpt.or(styleBorder), c.activeOpt.or(styleBorderActive), ind == "colour" || ind == "both", c.boxStatus()}
}

// draw builds a frame, queues the title if it changed (queueTitle) and
// the outer terminal's 1003 if it should change (syncMotion), sends the
// out-of-band sequences due (flushOOB), and draws the frame.
func (c *Client) draw() error {
	f, err := c.frame()
	if err != nil {
		return err
	}
	// Rows left without their links get them in the next frame, paced
	// by the frame timer like any redraw.
	if c.pd != nil && c.pd.Pending() {
		c.dirty = true
	}
	c.raiseCoveredFocus() // after frame, which judged the focused pane (focusWarn)
	c.queueTitle()
	c.syncMotion()
	if tr := c.tr; tr != nil {
		t0 := time.Now()
		err := c.flushOOB(t0)
		tr.oobNs += time.Since(t0)
		if err != nil {
			return err
		}
		return c.r.Draw(f)
	}
	if err := c.flushOOB(time.Now()); err != nil {
		return err
	}
	return c.r.Draw(f)
}

// frame composites panes (or their modes), borders, the status line, and
// the overlay, in that order; a message is drawn again over the overlay.
func (c *Client) frame() (*render.Frame, error) {
	var f *render.Frame
	if s, ok := c.r.(frameSpares); ok {
		f = s.Spare(c.w, c.h)
	} else {
		f = render.NewFrame(c.w, c.h)
	}
	win := c.activeWindow()
	var cursor render.Cursor
	c.focusWarn = focusShown
	c.mouse.ctls = c.mouse.ctls[:0] // drawFloat records those it draws
	if win != nil && c.lay != nil {
		fi, err := c.drawLayout(f, win)
		if err != nil {
			return nil, err
		}
		cursor = fi.cursor
		if c.layWin == win.WindowID {
			c.focusWarn = c.focusState(win, fi)
		}
	}
	// What the status line shows is what a click on it hits (hit). With
	// status off, a message, as in tmux, and the focus alert and a dropped
	// connection, by the same rule, take the row it would have, over the
	// panes, for as long as they show: the pane row under it is hidden,
	// its cursor too, and a click there is on the status line. The
	// pending prefix doesn't show.
	// TODO: with an overlay open, statusModel runs twice (below too),
	// expanding a formatted status-style twice.
	sm := c.statusModel()
	row := c.statusRow()
	over := row < 0 && (sm.Message != "" || len(sm.Alert) > 0 || c.rc.down)
	if over {
		row = c.barRow()
	}
	var lay status.Layout
	if row >= 0 {
		dm := sm
		switch {
		case over && dm.Message == "" && c.rc.down:
			dm.Message = "reconnecting…"
		case over && dm.Message == "":
			dm.Message = " " // the alert alone, on a row like a message's
		}
		lay = status.Draw(f, row, dm)
	}
	c.mouse.statusY, c.mouse.drawn = row, true
	c.mouse.spans, c.mouse.list, c.mouse.msgShown = lay.Windows, lay.List, sm.Message != ""
	if over && cursor.Y == row {
		cursor.Visible = false
	}
	f.Cursor = cursor
	if o := c.overlay; o != nil {
		if err := o.Draw(c, f); err != nil {
			return nil, err
		}
		// A message shows over a prompt on the status row, as in tmux;
		// the prompt's cursor there is hidden until the message clears.
		if m := c.statusModel(); m.Message != "" {
			row := c.barRow()
			status.Draw(f, row, m)
			c.mouse.statusY, c.mouse.spans, c.mouse.msgShown = row, nil, true
			if f.Cursor.Y == row {
				f.Cursor.Visible = false
			}
		}
	}
	// A pending key table hides the cursor, even over an overlay that let
	// the prefix through: the next key goes to trex.
	if c.table != "root" {
		f.Cursor.Visible = false
	}
	return f, nil
}

// frameSpares is a screen that hands back frames it no longer reads
// (render.Renderer.Spare), so a frame costs no allocation; with any
// other screen each frame is new.
type frameSpares interface {
	Spare(w, h int) *render.Frame
}

// drawLayout draws the window's layout (c.lay) into f: the tiled panes
// and their borders, then each floating layer in front, back to front,
// each over an opaque fill: its box, with a label in the top edge, its
// panes and the borders between them. It returns the focused pane's
// cursor, hidden unless that pane is in front at the cursor's cell.
func (c *Client) drawLayout(f *render.Frame, win *rex.Window) (focusInfo, error) {
	var cursor focusInfo
	var focusRect *layout.Rect
	bs := c.frameBorders()
	tiled := 0
	for i := range c.lay.Panes {
		lp := &c.lay.Panes[i]
		if lp.Floating && lp.Float >= 0 {
			continue // drawn with its layer
		}
		if lp.BlockID == win.FocusedBlockID && !lp.Floating {
			focusRect = &lp.Rect
		}
		if !lp.Floating {
			tiled++
		}
		if err := c.drawPane(f, lp, win, &cursor); err != nil {
			return cursor, err
		}
	}
	a := c.lay.Area
	for y := a.Y; y < a.Y+a.H; y++ {
		for x := a.X; x < a.X+a.W; x++ {
			if !c.lay.IsBorder(x, y) {
				continue
			}
			st := bs.normal
			if focusRect != nil && tiled > 1 && c.lay.ActiveBorder(*focusRect, x, y, bs.halves) {
				st = bs.active
			}
			f.Set(x, y, render.Cell{Text: string(c.lay.BorderRune(x, y)), Width: 1, Style: st})
		}
	}
	if c.lay.Outside() {
		c.drawOutside(f, focusRect, bs)
	}
	for fi := range c.lay.Floats {
		if err := c.drawFloat(f, win, fi, &cursor, bs); err != nil {
			return cursor, err
		}
	}
	if cursor.cursor.Visible && !c.inFront(win.FocusedBlockID, cursor.cursor.X, cursor.cursor.Y) {
		cursor.cursor.Visible = false // under something in front of it
	}
	return cursor, nil
}

// drawOutside draws, for a window smaller than the pane area (another
// client sized it: layout.Within), its outer border down its right edge
// and along its bottom edge, joined to the borders between its panes by
// BorderRune, and the fill outside it, as tmux 3.8 draws them. A cell of
// the border is in the active style where it is the focused tiled
// pane's (focusRect, layout.Result.ActiveBorder: where it touches the
// pane, even with one pane, and with two the line between them carried
// across it goes to the second, as tmux colours it); elsewhere in the
// border style; the fill in the border style too (bs).
//
// TODO: a floating pane's box flush with the window's right or bottom
// edge doesn't join the outer border (┐│ side by side, not one line).
func (c *Client) drawOutside(f *render.Frame, focusRect *layout.Rect, bs borderStyles) {
	right, below := c.lay.FillRects()
	dot := render.Cell{Text: "·", Width: 1, Style: bs.normal, Fill: true}
	f.Fill(right.X, right.Y, right.W, right.H, dot)
	f.Fill(below.X, below.Y, below.W, below.H, dot)
	a := c.lay.Area
	set := func(x, y int) {
		if !c.lay.OuterBorder(x, y) {
			return
		}
		st := bs.normal
		if focusRect != nil && c.lay.ActiveBorder(*focusRect, x, y, bs.halves) {
			st = bs.active
		}
		f.Set(x, y, render.Cell{Text: string(c.lay.BorderRune(x, y)), Width: 1, Style: st})
	}
	for y := a.Y; y <= a.Y+a.H; y++ {
		set(a.X+a.W, y)
	}
	for x := a.X; x < a.X+a.W; x++ {
		set(x, a.Y+a.H)
	}
}

// focusInfo is what drawing the focused pane found: the cursor to show,
// and where the pane's cursor is (at, if known) whether its program
// shows it or not; for a pane mode, its cursor if it shows one.
type focusInfo struct {
	cursor render.Cursor
	at     struct{ X, Y int }
	known  bool
}

// inFront reports whether block's pane is what c.lay has in front at
// the cell (x, y).
func (c *Client) inFront(block string, x, y int) bool {
	t := c.lay.Top(x, y)
	return t.Kind == layout.TopPane && c.lay.Panes[t.Pane].BlockID == block
}

// What the user can see of the focused pane, which gets what is typed.
const (
	focusShown        = iota // its cursor's cell is in front, or it has no cursor and some cell is
	focusPaneHidden          // no cell of it is in front, or it isn't laid out
	focusCursorHidden        // some cell of it is, but not its cursor's
)

// focusAlerts are the status line's warnings (status.Model.Alert) for
// focusPaneHidden and focusCursorHidden, longest first.
var focusAlerts = map[int][]string{
	focusPaneHidden:   {"focus: hidden pane", "hidden!", "!"},
	focusCursorHidden: {"focus: cursor hidden", "cursor!", "!"},
}

// focusState is what the user can see of win's focused block, given
// what drawing it found (fi). Keys go to the focused block wherever it
// is (see sendKey): this is how the status line tells the user when they
// go somewhere they can't see. It hides when the block has no cell in
// front: it is in a minimized layer, one too small to draw, or none, or
// behind a zoom, or wholly under a floating layer (Rex doesn't raise a
// layer that takes focus), or the window has no rows for panes. Its
// cursor hides when the cell at the cursor's position is under something
// in front, whether the program shows its cursor or not.
func (c *Client) focusState(win *rex.Window, fi focusInfo) int {
	b := win.FocusedBlockID
	switch {
	case b == "":
		return focusShown
	case c.lay.Area.W <= 0 || c.lay.Area.H <= 0 || !c.lay.Visible(b):
		return focusPaneHidden
	case fi.known && !c.inFront(b, fi.at.X, fi.at.Y):
		return focusCursorHidden
	}
	return focusShown
}

// drawFloat draws floating layer fl of win (see drawLayout). Its box is
// in the active border style while the layer holds the window's focused
// block, and its top edge carries the label of that block, or else of
// the layer's first, as far as it fits, or with pane-border-status on,
// tmux's status line for that block on its top or bottom edge
// (drawBoxStatus); bs are the frame's border styles.
func (c *Client) drawFloat(f *render.Frame, win *rex.Window, fi int, cursor *focusInfo, bs borderStyles) error {
	fl := &c.lay.Floats[fi]
	o := fl.Outer
	f.Fill(o.X, o.Y, o.W, o.H, render.Cell{Text: " ", Width: 1})
	var l *rex.Layer
	if fl.Layer >= 0 && fl.Layer < len(win.Layers) {
		l = &win.Layers[fl.Layer]
	}
	label, labelled, holds := "", "", false
	if l != nil {
		for i, b := range l.Blocks {
			if b.BlockID == win.FocusedBlockID {
				label, labelled, holds = b.Label, b.BlockID, true
				break
			}
			if i == 0 {
				label, labelled = b.Label, b.BlockID
			}
		}
	}
	st := bs.normal
	if holds {
		st = bs.active
	}
	in := fl.Lay
	if fl.Box {
		r, b := o.X+o.W-1, o.Y+o.H-1
		for x := o.X + 1; x < r; x++ {
			top, bottom := '─', '─'
			if in.IsBorder(x, o.Y+1) {
				top = '┬'
			}
			if in.IsBorder(x, b-1) {
				bottom = '┴'
			}
			f.Set(x, o.Y, render.Cell{Text: string(top), Width: 1, Style: st})
			f.Set(x, b, render.Cell{Text: string(bottom), Width: 1, Style: st})
		}
		for y := o.Y + 1; y < b; y++ {
			left, right := '│', '│'
			if in.IsBorder(o.X+1, y) {
				left = '├'
			}
			if in.IsBorder(r-1, y) {
				right = '┤'
			}
			f.Set(o.X, y, render.Cell{Text: string(left), Width: 1, Style: st})
			f.Set(r, y, render.Cell{Text: string(right), Width: 1, Style: st})
		}
		f.Set(o.X, o.Y, render.Cell{Text: "┌", Width: 1, Style: st})
		f.Set(r, o.Y, render.Cell{Text: "┐", Width: 1, Style: st})
		f.Set(o.X, b, render.Cell{Text: "└", Width: 1, Style: st})
		f.Set(r, b, render.Cell{Text: "┘", Width: 1, Style: st})
		// "┌─ label ─┐": a dash and the corner stay on each side.
		// TODO: the label takes the border style's attributes too, so a
		// style with reverse, underscore or hidden draws the label so.
		switch {
		case bs.status == boxStatusTop:
			c.drawBoxStatus(f, fi, o, o.Y, win, labelled, label, st)
		case bs.status == boxStatusBottom:
			c.drawBoxStatus(f, fi, o, b, win, labelled, label, st)
		case label != "" && o.W >= 7:
			drawCut(f, o.X+2, o.Y, r-1, " "+render.TitleText(label)+" ", st)
		}
	}
	var focusRect *layout.Rect
	for i := range in.Panes {
		lp := &in.Panes[i]
		if lp.BlockID == win.FocusedBlockID {
			focusRect = &lp.Rect
		}
		if err := c.drawPane(f, lp, win, cursor); err != nil {
			return err
		}
	}
	a := in.Area
	for y := a.Y; y < a.Y+a.H; y++ {
		for x := a.X; x < a.X+a.W; x++ {
			if !in.IsBorder(x, y) {
				continue
			}
			// tmux 3.8 has no splits inside a floating pane (its
			// split-window beside a float makes another float, boxed on
			// its own, measured), so these keep trex's rule: a cell
			// touching the focused pane, diagonals included, the line
			// between two panes not split in halves.
			bst := bs.normal
			if focusRect != nil && len(in.Panes) > 1 && layout.Adjacent(*focusRect, x, y) {
				bst = bs.active
			}
			f.Set(x, y, render.Cell{Text: string(in.BorderRune(x, y)), Width: 1, Style: bst})
		}
	}
	return nil
}

// drawPane draws pane lp (or its mode) into f, and fills in cursor if it
// is win's focused pane.
func (c *Client) drawPane(f *render.Frame, lp *layout.Pane, win *rex.Window, cursor *focusInfo) error {
	focused := lp.BlockID == win.FocusedBlockID
	r := lp.Rect
	if m := c.paneModes[lp.BlockID]; m != nil {
		d := PaneDraw{F: f, Block: lp.BlockID, Rect: r, Pane: c.pane(lp.BlockID), PD: c.pd, Focused: focused}
		cur, err := m.Draw(d)
		if err != nil {
			return err
		}
		if focused {
			cursor.cursor = cur
			// TODO: a mode that hides its cursor leaves it unknown, and
			// then only the no-visible-cell rule can raise an alert.
			if cur.Visible {
				cursor.at.X, cursor.at.Y, cursor.known = cur.X, cur.Y, true
			}
		}
		return nil
	}
	ps := c.panes[lp.BlockID]
	switch {
	case ps == nil || (ps.p == nil && ps.err == nil) || (ps.p != nil && !ready(ps)):
		f.Text(r.X, r.Y, cutText("connecting…", r.W), styleDim)
	case ps.err != nil:
		f.Text(r.X, r.Y, cutText("error: "+ps.err.Error(), r.W), styleDim)
	default:
		// While the program holds its output, Render keeps the frame it
		// held (pane.Pane.HoldSince), and so does the cursor read from it.
		hold := held(ps.p, time.Now())
		if !hold {
			if err := ps.p.Render.Update(ps.p.Term); err != nil {
				return err
			}
		}
		// TODO: a mirror larger than its pane (another client sized it,
		// window-size manual) is cut to its top-left, so its cursor row
		// can be out of sight, where tmux would follow the cursor. Repro:
		// a 60x20 client under manual views a pane a 100x30 client sized,
		// after `seq 40` there: the prompt is below the last row shown.
		cur, err := c.pd.Draw(f, ps.p.Render, r.X, r.Y, r.W, r.H, focused, render.Links{Term: ps.p.Term, Scope: lp.BlockID, Held: hold})
		if err != nil {
			return err
		}
		if focused {
			cursor.cursor = cur
			// TODO: on a mirror larger than its pane the cursor is clamped
			// to the pane's last column or row, so a cursor beyond them
			// raises no alert; and a pane not ready has no known cursor.
			if rc, err := ps.p.Render.Cursor(); err == nil && rc.ViewportHasValue && r.W > 0 && r.H > 0 {
				cursor.at.X = r.X + min(int(rc.ViewportX), r.W-1)
				cursor.at.Y = r.Y + min(int(rc.ViewportY), r.H-1)
				cursor.known = true
			}
		}
	}
	return nil
}

// cutText is s cut to its first n runes, so a pane's placeholder stays
// in its pane.
func cutText(s string, n int) string {
	i := 0
	for j := range s {
		if i == n {
			return s[:j]
		}
		i++
	}
	return s
}

// ready reports whether ps has a pane that can be drawn: its snapshot is
// decoded.
func ready(ps *paneState) bool {
	return ps != nil && ps.p != nil && ps.p.Ready()
}

// pane returns block's mirror, or nil unless it is ready to draw.
func (c *Client) pane(block string) *pane.Pane {
	if ps := c.panes[block]; ready(ps) {
		return ps.p
	}
	return nil
}

func (c *Client) statusModel() status.Model {
	m := status.Model{Session: statusSession(c.view.Label), Base: c.windowNumbers().shown(0), Style: c.liveStatusStyle()}
	last := c.lastWindow()
	for i := range c.view.Windows {
		w := &c.view.Windows[i]
		m.Windows = append(m.Windows, status.Window{
			Label:  c.windowLabel(w),
			Active: w.WindowID == c.win,
			Bell:   c.bells[w.WindowID],
			Last:   last != nil && w.WindowID == last.WindowID,
			// A tiled zoom, or a floating pane's covering the window
			// (see layout.ComputeWindow): either way a pane is zoomed.
			Zoomed: w.ZoomedBlockID != "" || w.TiledZoomedBlockID != "",
		})
	}
	if c.message != "" && time.Now().Before(c.msgUntil) {
		m.Message = c.message
	}
	if c.rc.down {
		m.Indicators = append(m.Indicators, "reconnecting…")
	}
	m.Alert = focusAlerts[c.focusWarn]
	if c.table != "root" {
		m.Indicators = append(m.Indicators, c.prefixShown())
	}
	return m
}

// syncHoldMax is how long, at most, a pane keeps showing the frame its
// program held when it began synchronized output (mode 2026, a render
// hold: see pane.Pane.HoldSince), so a program that dies in the middle
// of an update can't freeze its pane: after it the pane shows its output
// as it comes, until the program starts another hold. libghostty sets no
// limit and asks for one. 1 s is Ghostty's, the terminal libghostty
// comes from: it resets the mode a second after the program set it
// (sync_reset_ms in src/termio/Thread.zig, at the commit the Makefile
// pins). The synchronized output spec (contour-terminal/vt-extensions)
// sets none, saying there is no consensus. A variable so tests can name
// it.
//
// TODO: the limit runs from the hold's start, a transition; Ghostty
// restarts its timer at every 2026h, a repeated one included, so a
// program that repeats 2026h within one update is held longer there.
var syncHoldMax = time.Second

// held reports whether p's program holds its output and p keeps showing
// the frame it held, at now: since less than syncHoldMax.
func held(p *pane.Pane, now time.Time) bool {
	return p != nil && !p.HoldSince.IsZero() && now.Sub(p.HoldSince) < syncHoldMax
}

// TODO: the timer isn't stopped at exit or at a session switch (firing
// then only marks the frame dirty), and a hold given up on leaves
// HoldSince set until the program ends the hold, so each later firing
// counts it as run out again and redraws once more.
//
// armHoldTimer arms the timer that redraws when the first hold still
// honoured passes syncHoldMax, unless it is armed already. When it fires
// it redraws if some hold has run out (a hold that ended by itself drew
// its frame then), and arms itself for the next.
func (c *Client) armHoldTimer() {
	if c.holdTimer != nil {
		return
	}
	now := time.Now()
	var first time.Time
	for _, ps := range c.panes {
		if held(ps.p, now) {
			if end := ps.p.HoldSince.Add(syncHoldMax); first.IsZero() || end.Before(first) {
				first = end
			}
		}
	}
	if first.IsZero() {
		return
	}
	c.holdTimer = c.after(first.Sub(now), func() {
		c.holdTimer = nil
		now := time.Now()
		for _, ps := range c.panes {
			if ps.p != nil && !ps.p.HoldSince.IsZero() && !held(ps.p, now) {
				c.dirty = true
				break
			}
		}
		c.armHoldTimer()
	})
}
