package client

import (
	"github.com/RESPRiT/trex/internal/layout"
	"github.com/RESPRiT/trex/internal/lineedit"
	"github.com/RESPRiT/trex/internal/render"
	"github.com/RESPRiT/trex/internal/rex"
)

// A floating pane's status line and its controls, as tmux 3.8 draws them
// with pane-border-status on (measured; the option is off by default in
// tmux and in trex, and then trex draws its own label instead: drawFloat).
// tmux's default pane-border-format is
//
//	#{?pane_active,#[reverse],}#{pane_index}#[default] "#{pane_title}"
//	#{?#{mouse},#[align=right][t or f][z or u][x] as control ranges 7 8 9,}
//
// which tmux draws on the box's top edge (top-floating, top) or bottom
// edge (bottom-floating, bottom) as
//
//	┌──1 "title"────────[t][z][x]┐
//
// the pane's number reversed while it is the active pane, everything in
// the box's border style. The text starts at the third cell after the
// corner and the controls end just before the other corner. In a box too
// narrow for both, the number and title come first, cut on the right
// (no ellipsis), and the controls keep what is left of their right end
// (┌──1 "title"[z][x]┐, ┌──1 "title"x]┐); each cell of a control shown,
// whole or cut, is that control. Floats in front covering the box's
// corner at the line's end end the line where they begin, the line laid
// out in what is left (covering only the left end or the middle, they
// leave it as it is). With the mouse off the controls aren't drawn. A press of button 1 on one runs MouseDown1Control7, 8 or 9:
// tmux binds them to tile the pane again (join-pane; on a tiled pane,
// break-pane -W), zoom it (resize-pane -Z) and ask whether to kill it (a
// menu "Kill pane N?" with Yes and No, which trex asks on the status line
// with confirm-before). The press runs no other binding: no select-pane,
// no drag of the box, nothing to the program; its drag and release do
// nothing either. Motion over a control without a button does nothing.
//
// trex draws one line per floating layer, for its focused pane or else
// its first (the label's pane: tmux's floating panes have no splits), and
// the controls act on that pane. The first control reads t: a box is only
// ever a floating pane's. The second reads z: trex never shows a box
// while its layer is zoomed (the zoom covers the window), and its zoom
// control zooms it even while a tiled pane is zoomed, which trex draws
// the floats over (tmux hides floating panes then).
//
// TODO: pane-border-status top and bottom give tiled panes a status line
// too in tmux (with [f] to float the pane), which needs the layout to
// keep a row for it; trex draws only the floats'. And a pane-border-format
// set to anything else is not drawn: trex draws tmux's default.
//
// TODO: minimize: tmux 3.8 has no command, binding or control to
// minimize or hide a floating pane, so the box has no control for trex's
// own minimize-pane (and a minimized float leaves nothing to click to
// bring it back); whether to add one is the owner's call.

func init() {
	bindDefault("root", "MouseDown1Control7", `if-shell -F -t = "#{pane_floating_flag}" "join-pane" "break-pane -W"`, "Tile or float the pane clicked")
	bindDefault("root", "MouseDown1Control8", "resize-pane -Z", "Zoom the pane clicked")
	bindDefault("root", "MouseDown1Control9", `confirm-before -p "Kill pane #P? (y/n)" kill-pane`, "Kill the pane clicked")
}

// Where pane-border-status puts a floating pane's status line.
const (
	boxStatusOff = iota
	boxStatusTop
	boxStatusBottom
)

// boxStatus is where pane-border-status puts floating panes' status
// lines.
func (c *Client) boxStatus() int {
	switch c.opt.String("pane-border-status") {
	case "top", "top-floating":
		return boxStatusTop
	case "bottom", "bottom-floating":
		return boxStatusBottom
	}
	return boxStatusOff
}

// boxControls is the controls' text, three cells each: control ranges 7,
// 8 and 9 (ctlSpan).
const boxControls = "[t][z][x]"

// ctlSpan is where a frame drew some of a floating layer's controls: on
// row y from column x, the n cells of boxControls from offset off, for
// the pane block of Floats[float].
type ctlSpan struct {
	float, y, x, off, n int
	block               string
}

// control is the control range under (x, y) on Floats[float]'s box as the
// last frame drew it, and the pane it is for: 7 to 9, or 0 for none.
//
// TODO: the controls are matched by float index against the newest
// layout; matching by block would keep a click right when another client
// reorders the floats between a frame and the click.
func (c *Client) control(float, x, y int) (int, string) {
	for _, s := range c.mouse.ctls {
		if s.float == float && s.y == y && x >= s.x && x < s.x+s.n {
			return 7 + (s.off+x-s.x)/3, s.block
		}
	}
	return 0, ""
}

// ctlLocs are the mouse locations of control ranges 0 to 9.
var ctlLocs = [10]string{"Control0", "Control1", "Control2", "Control3", "Control4",
	"Control5", "Control6", "Control7", "Control8", "Control9"}

// digits are the cells of a pane's number.
var digits = [10]string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9"}

// titleMemo is a label and its characters as a box draws them
// (render.TitleText, then lineedit's characters and widths), kept so a
// frame works them out only when the label changes.
type titleMemo struct {
	raw    string
	set    bool
	chars  []string
	widths []int
}

// boxTitle is label's characters and their widths as a box draws them,
// remembered in slot i (a float's index), so that drawing them again
// allocates nothing.
func (c *Client) boxTitle(i int, label string) ([]string, []int) {
	for len(c.boxTitles) <= i {
		c.boxTitles = append(c.boxTitles, titleMemo{})
	}
	m := &c.boxTitles[i]
	if !m.set || m.raw != label {
		m.raw, m.set, m.chars, m.widths = label, true, m.chars[:0], m.widths[:0]
		for ch := range lineedit.Chars(render.TitleText(label)) {
			if pic := lineedit.Picture(ch); pic != ch {
				m.chars, m.widths = append(m.chars, pic[:1], pic[1:]), append(m.widths, 1, 1)
				continue
			}
			m.chars, m.widths = append(m.chars, ch), append(m.widths, lineedit.CellWidth(ch))
		}
	}
	return m.chars, m.widths
}

// drawBoxStatus draws Floats[fi]'s status line on row y of its box o:
// the number and title of block, the label's pane (reversed number if
// it is win's focused one), and with the mouse on its controls, which
// it records for hit (ctlSpan); in st, the box's style.
func (c *Client) drawBoxStatus(f *render.Frame, fi int, o layout.Rect, y int, win *rex.Window, block, label string, st render.Style) {
	start, end := o.X+3, o.X+o.W-1
	// Floats in front covering the right corner end the line where the
	// covered stretch of the row reaching the corner begins, as in tmux
	// (measured): it lays the line out in what shows left of them. A
	// cover over the left end or the middle leaves it where it is.
	for end >= o.X && !c.boxCell(fi, end, y) {
		end--
	}
	if end < o.X+o.W-1 {
		end++ // the first covered cell
	}
	pos := panePos(win, block)
	if end <= start || pos < 0 {
		return
	}
	x := start
	// put draws one cell of width w, reporting false if it doesn't fit.
	put := func(text string, w int, st render.Style) bool {
		if x+w > end {
			return false
		}
		f.Set(x, y, render.Cell{Text: text, Width: uint8(w), Style: st})
		x += w
		return true
	}
	num := st
	if block == win.FocusedBlockID {
		num.Attrs |= render.AttrInverse
	}
	n := c.paneNumbers().shown(pos)
	div := 1
	for n/div >= 10 {
		div *= 10
	}
	for ; div > 0; div /= 10 {
		if !put(digits[n/div%10], 1, num) {
			return
		}
	}
	if !put(" ", 1, st) || !put(`"`, 1, st) {
		return
	}
	chars, widths := c.boxTitle(fi, label)
	for i, ch := range chars {
		if !put(ch, widths[i], st) {
			return
		}
	}
	if !put(`"`, 1, st) || !c.mouseReporting {
		return
	}
	space := end - x
	if space <= 0 {
		return
	}
	off := max(len(boxControls)-space, 0)
	at := end - (len(boxControls) - off)
	for i := off; i < len(boxControls); i++ {
		f.Set(at+i-off, y, render.Cell{Text: boxControls[i : i+1], Width: 1, Style: st})
	}
	c.mouse.ctls = append(c.mouse.ctls, ctlSpan{float: fi, y: y, x: at, off: off, n: len(boxControls) - off, block: block})
}

// boxCell reports whether Floats[fi]'s box is in front at (x, y).
func (c *Client) boxCell(fi, x, y int) bool {
	t := c.lay.Top(x, y)
	return t.Kind == layout.TopFloatBox && t.Float == fi
}

// panePos is block's place in win's pane order (paneOrder's index), or
// -1, found without making the list: the frame draws it for each float.
func panePos(win *rex.Window, block string) int {
	tiled := win.Tiled()
	var mine *rex.Layer
	mi := -1
	for i := range win.Layers {
		if l := &win.Layers[i]; layerPos(l, block) >= 0 {
			mine, mi = l, i
			break
		}
	}
	if mine == nil {
		return -1
	}
	if mine == tiled {
		return layerPos(tiled, block)
	}
	n := 0
	if tiled != nil {
		n = layerCount(tiled)
	}
	// The floating layers made before it: by layer ID, as paneOrder's
	// stable sort orders them.
	for i := range win.Layers {
		l := &win.Layers[i]
		if l != tiled && i != mi && (l.LayerID < mine.LayerID || l.LayerID == mine.LayerID && i < mi) {
			n += layerCount(l)
		}
	}
	return n + layerPos(mine, block)
}

// layerPos is block's place among l's panes in paneOrder's order (its
// layout's tree in order, else its blocks as listed), or -1.
func layerPos(l *rex.Layer, block string) int {
	if l.Layout == nil {
		for i, b := range l.Blocks {
			if b.BlockID == block {
				return i
			}
		}
		return -1
	}
	i, found := nodePos(l.Layout, block)
	if !found {
		return -1
	}
	return i
}

// layerCount is how many panes paneOrder lists for l.
func layerCount(l *rex.Layer) int {
	if l.Layout == nil {
		return len(l.Blocks)
	}
	n, _ := nodePos(l.Layout, "")
	return n
}

// nodePos counts the leaves of n before block's, in order, and reports
// whether it found it; with block "" it counts them all.
func nodePos(n *rex.Node, block string) (int, bool) {
	if n.Split != nil {
		i, found := nodePos(&n.Split.Before, block)
		if found {
			return i, true
		}
		j, found := nodePos(&n.Split.After, block)
		return i + j, found
	}
	if n.BlockID == "" {
		return 0, false
	}
	if block != "" && n.BlockID == block {
		return 0, true
	}
	return 1, false
}
