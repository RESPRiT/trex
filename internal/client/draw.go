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
	styleBorder       = render.Style{Fg: render.Color{Kind: render.ColorPalette, V: 8}}
	styleBorderActive = render.Style{Fg: render.Color{Kind: render.ColorPalette, V: 2}}
	styleDim          = render.Style{Attrs: render.AttrFaint}
)

// draw builds a frame, queues the title if it changed (queueTitle), sends
// the out-of-band sequences due (flushOOB), and draws the frame.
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
	c.queueTitle()
	if err := c.flushOOB(time.Now()); err != nil {
		return err
	}
	return c.r.Draw(f)
}

// frame composites panes (or their modes), borders, the status line, and
// the overlay, in that order; a message is drawn again over the overlay.
func (c *Client) frame() (*render.Frame, error) {
	f := render.NewFrame(c.w, c.h)
	win := c.activeWindow()
	var cursor render.Cursor
	if win != nil && c.lay != nil {
		var focusRect *layout.Rect
		for i := range c.lay.Panes {
			lp := &c.lay.Panes[i]
			focused := lp.BlockID == win.FocusedBlockID
			if focused {
				focusRect = &lp.Rect
			}
			r := lp.Rect
			ps := c.panes[lp.BlockID]
			if m := c.paneModes[lp.BlockID]; m != nil {
				d := PaneDraw{F: f, Block: lp.BlockID, Rect: r, Pane: c.pane(lp.BlockID), PD: c.pd, Focused: focused}
				cur, err := m.Draw(d)
				if err != nil {
					return nil, err
				}
				if focused {
					cursor = cur
				}
				continue
			}
			switch {
			case ps == nil || (ps.p == nil && ps.err == nil) || (ps.p != nil && !ready(ps)):
				f.Text(r.X, r.Y, "connecting…", styleDim)
			case ps.err != nil:
				f.Text(r.X, r.Y, "error: "+ps.err.Error(), styleDim)
			default:
				if err := ps.p.Render.Update(ps.p.Term); err != nil {
					return nil, err
				}
				cur, err := c.pd.Draw(f, ps.p.Render, r.X, r.Y, r.W, r.H, focused, render.Links{Term: ps.p.Term, Scope: lp.BlockID})
				if err != nil {
					return nil, err
				}
				if focused {
					cursor = cur
				}
			}
		}
		a := c.lay.Area
		for y := a.Y; y < a.Y+a.H; y++ {
			for x := a.X; x < a.X+a.W; x++ {
				if !c.lay.IsBorder(x, y) {
					continue
				}
				st := styleBorder
				if focusRect != nil && len(c.lay.Panes) > 1 && layout.Adjacent(*focusRect, x, y) {
					st = styleBorderActive
				}
				f.Set(x, y, render.Cell{Text: string(c.lay.BorderRune(x, y)), Width: 1, Style: st})
			}
		}
	}
	// What the status line shows is what a click on it hits (hit).
	sm := c.statusModel()
	c.mouse.spans, c.mouse.msgShown = status.Draw(f, c.h-1, sm), sm.Message != ""
	f.Cursor = cursor
	if o := c.overlay; o != nil {
		if err := o.Draw(c, f); err != nil {
			return nil, err
		}
		// A message shows over a prompt on the status row, as in tmux;
		// the prompt's cursor there is hidden until the message clears.
		if m := c.statusModel(); m.Message != "" {
			status.Draw(f, c.h-1, m)
			c.mouse.spans, c.mouse.msgShown = nil, true
			if f.Cursor.Y == c.h-1 {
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
	m := status.Model{Session: c.view.Label}
	for _, w := range c.view.Windows {
		m.Windows = append(m.Windows, status.Window{
			Label:  windowLabel(&w),
			Active: w.WindowID == c.view.ActiveWindowID,
			Bell:   c.bells[w.WindowID],
		})
	}
	if c.message != "" && time.Now().Before(c.msgUntil) {
		m.Message = c.message
	}
	if c.rc.down {
		m.Indicators = append(m.Indicators, "reconnecting…")
	}
	if c.table != "root" {
		m.Indicators = append(m.Indicators, c.opts.Prefix)
	}
	return m
}

// windowLabel is what the status line and the title call w: its label,
// or else its name (windowName).
func windowLabel(w *rex.Window) string {
	if w.Label != "" {
		return w.Label
	}
	return windowName(w)
}

func windowName(w *rex.Window) string {
	for _, l := range w.Layers {
		for _, b := range l.Blocks {
			if b.BlockID == w.FocusedBlockID && b.Label != "" {
				return b.Label
			}
		}
	}
	return "window"
}
