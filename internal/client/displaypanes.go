package client

import (
	"errors"
	"slices"
	"strconv"
	"time"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/input"
	"github.com/RESPRiT/trex/internal/keys"
	"github.com/RESPRiT/trex/internal/layout"
	"github.com/RESPRiT/trex/internal/render"
)

func init() {
	commands.Register(command.Spec{Name: "display-panes", Alias: "displayp", Flags: "d:kNs:t:Z", MaxArgs: 1,
		Usage: "[-kNZ] [-d duration] [-s source-window] [-t target-pane] [template]", TakesInput: true,
		Check: checkDisplayPanes}, cmdDisplayPanes)
	bindDefault("prefix", "q", "display-panes", "Display pane numbers")
}

// DisplayPanes is display-panes' overlay (#25): each pane of the active
// window shows its number (paneNumbers, so pane-base-index counts) in
// display-panes-active-colour for the focused pane and
// display-panes-colour for the others, and its size, as tmux 3.8 draws
// them (measured): the size (WxH) on the pane's top row at its right
// edge, unless the pane is one row high; the number centred, in tmux's
// big 5-row digits (digitGlyphs, one column apart) drawn in the colour as
// a background where the pane is at least 7 rows high and wide enough,
// else as plain text. A number from 10 to 35 also shows the letter that
// chooses it (a for 10): under the last column of big digits, or after a
// space. A floating pane gets its number like a tiled one; only the cells
// where a pane is in front are drawn, so a covered pane shows what of its
// number isn't covered, and a pane with no visible cell shows none.
//
// Keys, as in tmux: 0 to 9, or a to z for 10 to 35, focus the pane with
// that number (selectBlock, which raises a floating pane whose cursor is
// covered) if it shows; any other key just closes the overlay, swallowed.
// The prefix key goes through and leaves the overlay showing, as tmux's
// prefix works over display-panes, but a command that may change the view
// (a new window, another pane: Spec.ViewChanging) closes it
// (viewCommandRan), as does a change of the active window or session
// from anywhere, so the numbers never sit over another window and the
// next key goes where it would. A click on a pane focuses and raises it,
// as a click does without the overlay; any click closes the overlay and
// is swallowed. A paste closes it once the paste ends, swallowed whole,
// however many pieces it comes in. It closes by itself after
// display-panes-time, or -d's milliseconds (0: until a key). With -N,
// keys and clicks do nothing and only the time closes it.
type DisplayPanes struct {
	noKeys bool
	timer  *timer
	// win and sess are the window and session it shows: once either
	// isn't current it closes.
	win  string
	sess *sessionState
	// pasting is set from a paste's first piece to its end, which closes
	// the overlay; expired is set when the time ran out meanwhile.
	pasting, expired bool
}

// digitGlyphs are the big digits display-panes draws, 5 columns by 5
// rows, read off tmux 3.8's screen: '#' is a cell in the colour.
var digitGlyphs = [10][5]string{
	{"#####", "#   #", "#   #", "#   #", "#####"},
	{"    #", "    #", "    #", "    #", "    #"},
	{"#####", "    #", "#####", "#    ", "#####"},
	{"#####", "    #", "#####", "    #", "#####"},
	{"#   #", "#   #", "#####", "    #", "    #"},
	{"#####", "#    ", "#####", "    #", "#####"},
	{"#####", "#    ", "#####", "#   #", "#####"},
	{"#####", "    #", "    #", "    #", "    #"},
	{"#####", "#   #", "#####", "#   #", "#####"},
	{"#####", "#   #", "#####", "    #", "#####"},
}

// Display-panes' default colours (tmux's themered and themeblue), for a
// colour option trex can't draw.
var (
	displayPanesActive = render.Color{Kind: render.ColorPalette, V: 1}
	displayPanesOther  = render.Color{Kind: render.ColorPalette, V: 4}
)

// maxDisplayPanesDelay is the largest -d tmux 3.8 takes, as far as
// measured: a larger one is "delay too large".
const maxDisplayPanesDelay = 2147483647

// cmdDisplayPanes opens the display-panes overlay on the active window,
// replacing any overlay. With no window it does nothing.
func cmdDisplayPanes(x *Ctx, a *command.Args) error {
	c := x.c
	d := time.Duration(c.opt.Number("display-panes-time")) * time.Millisecond
	if v, ok := a.Get('d'); ok {
		ms, err := displayPanesDelay(v)
		if err != nil {
			return err
		}
		d = time.Duration(ms) * time.Millisecond
	}
	if c.activeWindow() == nil {
		return nil
	}
	// TODO: with -N -d 0 every key is swallowed until a prefix command
	// replaces or closes it; whether tmux lets the next key through
	// isn't measured.
	o := &DisplayPanes{noKeys: a.Has('N'), win: c.activeWindow().WindowID, sess: c.sessionState}
	c.setOverlay(o)
	if d > 0 {
		o.timer = c.after(d, func() {
			if o.pasting {
				o.expired = true // the paste's end closes it
				return
			}
			c.clearOverlay(o)
		})
	}
	return nil
}

// stale reports whether the window or session o shows isn't current.
func (o *DisplayPanes) stale(c *Client) bool {
	w := c.activeWindow()
	return c.sessionState != o.sess || w == nil || w.WindowID != o.win
}

// viewCommandRan closes display-panes, if it shows, after a command that
// may change the view ran: the window it shows may not be current by the
// time the next key arrives, before the view says so.
func (c *Client) viewCommandRan() {
	if o, ok := c.overlay.(*DisplayPanes); ok && !o.pasting {
		c.clearOverlay(o)
	}
}

// displayPanesDelay reads -d's milliseconds, failing with tmux's errors.
func displayPanesDelay(v string) (int64, error) {
	ms, err := strconv.ParseInt(v, 10, 64)
	switch {
	case err != nil && errors.Is(err, strconv.ErrRange) && v != "" && v[0] != '-':
		return 0, errors.New("delay too large")
	case err != nil && errors.Is(err, strconv.ErrRange):
		return 0, errors.New("delay too small")
	case err != nil:
		return 0, errors.New("delay invalid")
	case ms < 0:
		return 0, errors.New("delay too small")
	case ms > maxDisplayPanesDelay:
		return 0, errors.New("delay too large")
	}
	return ms, nil
}

// checkDisplayPanes refuses what trex doesn't do: another window's panes
// (-s, -t), killing a pane (-k), and a template other than tmux's
// default (select-pane), which trex always runs. -Z, unzoomed, is how
// trex always shows them.
func checkDisplayPanes(a *command.Args) error {
	for _, f := range []byte{'k', 's', 't'} {
		if a.Has(f) {
			return unsupportedf("display-panes -%c: %v", f, command.ErrUnsupported)
		}
	}
	if len(a.Positional) > 0 {
		return unsupportedf("display-panes template: %v", command.ErrUnsupported)
	}
	if v, ok := a.Get('d'); ok {
		if _, err := displayPanesDelay(v); err != nil {
			return err
		}
	}
	return nil
}

// Event implements Overlay.
func (o *DisplayPanes) Event(c *Client, ev uv.Event) bool {
	if !o.pasting && o.stale(c) {
		c.clearOverlay(o)
		return false // as if it had closed before
	}
	switch e := ev.(type) {
	case uv.KeyPressEvent:
		k := uv.Key(e)
		if c.isPrefix(k) {
			return false
		}
		if o.noKeys {
			return true
		}
		c.clearOverlay(o)
		if n, ok := displayPanesKey(keys.Name(k)); ok {
			win := c.activeWindow()
			if win == nil {
				return true
			}
			order := paneOrder(win)
			if p, ok := c.paneNumbers().pos(n, len(order)); ok {
				o.choose(c, order[p], false)
			}
		}
		return true
	case uv.MouseClickEvent:
		if o.noKeys {
			return true
		}
		c.clearOverlay(o)
		m := e.Mouse()
		if win := c.activeWindow(); win != nil && c.lay != nil && c.layWin == win.WindowID {
			if t := c.lay.Top(m.X, m.Y); t.Kind == layout.TopPane {
				o.choose(c, c.lay.Panes[t.Pane].BlockID, true)
			}
		}
		return true
	case uv.MouseReleaseEvent, uv.MouseWheelEvent:
		return true
	case uv.MouseMotionEvent:
		// Hover reaches no program while the numbers show, as in tmux
		// 3.8 (measured). A drag goes on to its gesture.
		return e.Mouse().Button == uv.MouseNone
	case uv.PasteEvent:
		o.pasting = true
		return true
	case input.PasteEnd:
		if o.pasting {
			o.pasting = false
			if !o.noKeys || o.expired {
				c.clearOverlay(o)
			}
		}
		return true
	}
	return false
}

// displayPanesKey is the number a key chooses: 0 to 9, or a to z for 10
// to 35.
func displayPanesKey(name string) (int, bool) {
	if len(name) != 1 {
		return 0, false
	}
	switch ch := name[0]; {
	case ch >= '0' && ch <= '9':
		return int(ch - '0'), true
	case ch >= 'a' && ch <= 'z':
		return int(ch-'a') + 10, true
	}
	return 0, false
}

// choose focuses block, if it shows in the active window's layout, as
// select-pane does: by a key, raising a floating pane only if it lands
// covered; by a click, raising it if it isn't in front.
func (o *DisplayPanes) choose(c *Client, block string, click bool) {
	win := c.activeWindow()
	if win == nil || c.lay == nil || c.layWin != win.WindowID || !c.lay.Visible(block) {
		return
	}
	x := c.newCtx(SrcKey)
	x.selectBlock(block, !click)
	if click {
		x.raiseIfFloating(block)
	}
}

// Close implements Overlay.
func (o *DisplayPanes) Close(*Client) { o.timer.Stop() }

// Draw implements Overlay: every pane's number and size (see
// DisplayPanes). The cursor stays.
func (o *DisplayPanes) Draw(c *Client, f *render.Frame) error {
	if o.pasting {
		return nil
	}
	if o.stale(c) {
		c.clearOverlay(o)
		return nil
	}
	win := c.activeWindow()
	if c.lay == nil || c.layWin != win.WindowID {
		return nil
	}
	// TODO: tmux 3.8 also draws the borders in
	// display-panes-border-style, and every pane of a zoomed window.
	order := paneOrder(win)
	nums := c.paneNumbers()
	active := optColour(c, "display-panes-active-colour", displayPanesActive)
	other := optColour(c, "display-panes-colour", displayPanesOther)
	for i := range c.lay.Panes {
		lp := &c.lay.Panes[i]
		pos := slices.Index(order, lp.BlockID)
		if pos < 0 {
			continue
		}
		col := other
		if lp.BlockID == win.FocusedBlockID {
			col = active
		}
		drawPaneNumber(f, c.lay, i, nums.shown(pos), col)
	}
	return nil
}

// optColour is a colour option's colour, or dflt for one trex can't draw
// (a format, an X11 name, empty).
func optColour(c *Client, name string, dflt render.Color) render.Color {
	if col, ok := parseColour(c.opt.String(name)); ok {
		return col
	}
	return dflt
}

// drawPaneNumber draws pane i of lay's number n and size in col (see
// DisplayPanes), only on the cells where that pane is in front.
func drawPaneNumber(f *render.Frame, lay *layout.Result, i, n int, col render.Color) {
	r := lay.Panes[i].Rect
	set := func(x, y int, text string, st render.Style) {
		if t := lay.Top(x, y); r.Contains(x, y) && t.Kind == layout.TopPane && t.Pane == i {
			f.Set(x, y, render.Cell{Text: text, Width: 1, Style: st})
		}
	}
	text := func(x, y int, s string, st render.Style) {
		for j := range len(s) {
			set(x+j, y, s[j:j+1], st)
		}
	}
	fg := render.Style{Fg: col}
	// TODO: display-panes-format isn't expanded: the label is always
	// its default, the size.
	if r.H > 1 {
		size := strconv.Itoa(r.W) + "x" + strconv.Itoa(r.H)
		text(r.X+r.W-len(size), r.Y, size, fg)
	}
	num, letter := strconv.Itoa(n), ""
	if n >= 10 && n <= 35 {
		letter = string(rune('a' + n - 10))
	}
	bigW := 6*len(num) - 1
	if r.W >= bigW && r.H >= 7 {
		x0, y0 := r.X+(r.W-bigW)/2, r.Y+(r.H-5)/2
		bg := render.Style{Bg: col}
		for d := range len(num) {
			g := &digitGlyphs[num[d]-'0']
			for row := range 5 {
				for cx := range 5 {
					if g[row][cx] == '#' {
						set(x0+6*d+cx, y0+row, " ", bg)
					}
				}
			}
		}
		if letter != "" {
			text(x0+bigW-1, y0+5, letter, fg)
		}
		return
	}
	if letter != "" {
		num += " " + letter
	}
	text(r.X+(r.W-len(num))/2, r.Y+r.H/2, num, fg)
}
