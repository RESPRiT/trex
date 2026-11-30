package client

import (
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/layout"
	"github.com/RESPRiT/trex/internal/pane"
	"github.com/RESPRiT/trex/internal/render"
)

// Overlay is a client-wide mode that takes raw input and draws over
// everything: the prompt, help, display-panes. There is at most one. Like
// tmux's overlay_key, it sees input before the prefix and key tables, so
// one that consumes every key also blocks the prefix. The exception is a
// key press while a key table is pending (the overlay let the prefix
// through): that goes to the table.
//
// Overlays are compared by identity, so implement them on pointer types.
type Overlay interface {
	// Event offers every event the input parser produces: key presses,
	// pastes (one or more PasteEvent pieces per bracketed paste, then an
	// input.PasteEnd), focus, unknown sequences, and mouse events (but a
	// release a pane is owed, which goes to it: see mouseState). Return
	// false to let it fall through to the key tables. A
	// consumed event redraws the screen.
	Event(c *Client, ev uv.Event) bool
	// Draw draws over f after the panes, borders, and status line. f.Cursor
	// holds the cursor so far; it may move or hide it.
	Draw(c *Client, f *render.Frame) error
	// Close is called exactly once, when the overlay is cleared or
	// replaced, so a prompt can cancel what it was for.
	Close(c *Client)
}

// PaneMode belongs to one block, like tmux's window modes (copy mode).
// While its block is focused, keys go through its key table instead of to
// the program; unbound keys and pastes are dropped. It is kept by block ID
// and is never given a stale pane: each Draw gets the current one.
type PaneMode interface {
	Table() string // its key table, such as "copy-mode-vi"
	// Draw draws in place of the pane and returns the cursor to use when
	// the pane is focused.
	Draw(d PaneDraw) (render.Cursor, error)
	// Close is called exactly once: on exit, replacement, or when the
	// block leaves the view.
	Close()
}

// ModeCommander is a PaneMode that runs commands sent to it with
// send-keys -X, like tmux's window_mode command callback (copy mode's
// cursor-up, page-down…). n is the repeat count from -N, at least 1. The
// mode may exit itself with exitPaneMode. It marks the frame dirty itself
// when it changes what shows, since a prompt or the mouse may call it as
// well as a key binding.
type ModeCommander interface {
	PaneMode
	Command(x *Ctx, cmd string, args []string, n int) error
}

// PaneDraw is what a pane mode draws with.
type PaneDraw struct {
	F     *render.Frame
	Block string
	Rect  layout.Rect
	// Pane is the block's mirror (c.pane), nil while it connects or
	// reconnects. It may be a new one after a reconnect: compare it to
	// notice. The mode calls Pane.Render.Update itself if it draws the
	// pane's contents.
	Pane    *pane.Pane
	PD      *render.PaneDrawer
	Focused bool
}

// setOverlay makes o the overlay, closing the current one, and resets the
// key table so no prefix is pending under it. A nil o just clears.
func (c *Client) setOverlay(o Overlay) {
	old := c.overlay
	if o == old {
		return
	}
	c.overlay = o       // first, so old.Close sees itself already gone
	c.checkBorderDrag() // an overlay ends a border drag
	c.table = "root"
	c.dirty = true
	if old != nil {
		old.Close(c)
	}
	if c.overlay == nil {
		c.overlayClosed()
	}
}

// clearOverlay removes o if it is the current overlay. It is safe to call
// from o's own Event or Draw.
func (c *Client) clearOverlay(o Overlay) {
	if o == nil || c.overlay != o {
		return
	}
	c.overlay = nil
	c.dirty = true
	o.Close(c)
	if c.overlay == nil {
		c.overlayClosed()
	}
}

// setPaneMode puts block in mode m, closing any mode it had. A nil m
// exits the mode.
func (c *Client) setPaneMode(block string, m PaneMode) {
	if m == nil {
		c.exitPaneMode(block)
		return
	}
	old := c.paneModes[block]
	if old == m {
		return
	}
	c.paneModes[block] = m
	c.dirty = true
	c.motionChanged()
	if old != nil {
		old.Close()
	}
}

// exitPaneMode closes block's mode, if it has one. It is safe to call from
// the mode's own Draw or commands.
func (c *Client) exitPaneMode(block string) {
	m := c.paneModes[block]
	if m == nil {
		return
	}
	delete(c.paneModes, block)
	c.dirty = true
	c.motionChanged()
	m.Close()
}

// closeGoneModes closes the modes of blocks that are in no window of the
// view. It collects the blocks before closing any, so a Close that changes
// paneModes can't upset the walk.
func (c *Client) closeGoneModes() {
	if len(c.paneModes) == 0 {
		return
	}
	inView := map[string]bool{}
	for _, w := range c.view.Windows {
		for _, l := range w.Layers {
			for _, b := range l.Blocks {
				inView[b.BlockID] = true
			}
		}
	}
	var gone []string
	for block := range c.paneModes {
		if !inView[block] {
			gone = append(gone, block)
		}
	}
	for _, block := range gone {
		c.exitPaneMode(block)
	}
}
