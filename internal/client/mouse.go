package client

import (
	"encoding/json"
	"errors"
	"log"
	"slices"
	"strings"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"go.mitchellh.com/libghostty"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/keys"
	"github.com/RESPRiT/trex/internal/layout"
	"github.com/RESPRiT/trex/internal/render"
	"github.com/RESPRiT/trex/internal/rex"
	"github.com/RESPRiT/trex/internal/status"
)

// The mouse, while the mouse option is on (Options.Mouse at attach, then
// set -g mouse: setMouse), works as tmux's does with its mouse option
// on. Each event gets a name in tmux's spelling from its kind,
// button and place (keys.MouseName: MouseDown1Pane, MouseDrag1Border,
// WheelUpStatus…) and goes through the key tables like a key: a pending
// table, then the mode table of the pane it belongs to, then root. A
// binding runs with the event in its Ctx, so -t = names the pane or
// window it was on, and send-keys -M passes it to the pane's program.
// An event on a pane that no root binding takes is passed on the same
// way, as tmux passes unbound mouse keys to the pane. The rest of a
// gesture, once its first press has been handled, goes to that press's
// pane (see mouseState).
//
// trex decides what reaches a program, by asking the pane's mirror
// whether its terminal would report the event (wouldReport), and sends
// nothing the program hasn't asked for. The
// server can't be left to drop it: a left press sent to a terminal with
// no mouse mode on starts the server's own selection, and from then on
// it swallows every left press, release and drag sent to that terminal,
// even once a program there turns mouse reporting on (click a shell's
// pane, then start vim with mouse=a, and vim's left button is dead). A
// plain, alt or ctrl press does it, and so does a drag; a lone release,
// lone motion, the right and middle buttons and the wheel don't. A
// shift+left press does it even with a mouse mode on (see mousePayload).
// The mirror can only be as new as the output trex has read: a click in
// the moment a program turns reporting off (as it exits, say), before
// that output reaches trex, is still sent, and can still poison the pane
// (see applyQueuedOutput and mouseFresh for what trex does about it).
//
// The outer terminal reports presses, releases, the wheel and motion
// with a button held (render.Renderer.Mouse), and motion without one
// (1003) while a program in the window shown asks for every motion, as
// tmux 3.8 does (syncMotion). Such motion, hover, goes to the pane under
// the pointer if its program asks for it (forwardMouse), one call in
// flight at a time (sendHover).

// hitKind is what is under the pointer.
type hitKind int

const (
	hitNone   hitKind = iota
	hitPane           // a pane
	hitBorder         // a border between panes
	hitStatus         // the status line
)

// hit is where the pointer is, as the last frame showed it.
type hit struct {
	Kind hitKind
	// Block is the pane's block, or for a border the pane it borders:
	// the one on its left or above it, as tmux has it.
	Block string
	// Float is set for a border of a floating layer: its box or a border
	// between its panes. Block is then a pane of that layer. A tiled
	// border has it unset. A border drag (#10) on one of these drags the
	// floating pane's box or split instead (floatdrag.go, borderdrag.go).
	Float bool
	// Control is, on a floating pane's status line, the control range
	// under the pointer (7 to 9: floatctl.go), whose location
	// (Control7…) the event is named by instead of Border; Block is then
	// the pane the control is for. 0 for none: trex makes no Control0.
	Control int
	// Window is the position of the window whose name is under the
	// pointer on the status line, or -1.
	Window int
	// Place is, on the status line, the key tables' location there:
	// keys.LocStatus on a window's name, LocStatusLeft on the session,
	// LocStatusRight on the indicators, and LocStatusDefault elsewhere
	// (the window list's other columns: its spaces, cut marks and blank
	// end; or a message).
	Place string
}

// hit returns what is under the cell (x, y) of the outer terminal: what
// the layout shown has in front there (layout.Result.Top: a pane, a tiled
// border, or a floating layer's box or split border, which is a border
// with Float set), and the status line as the last frame drew it
// (mouseState.spans).
func (c *Client) hit(x, y int) hit {
	if x < 0 || x >= c.w || y < 0 || y >= c.h {
		return hit{Window: -1}
	}
	if y == c.statusHitRow() {
		h := hit{Kind: hitStatus, Window: -1, Place: keys.LocStatusDefault}
		for i, s := range c.mouse.spans {
			if x >= s.Start && x < s.End {
				h.Window, h.Place = i, keys.LocStatus
				break
			}
		}
		if l := c.mouse.list; h.Window < 0 && !c.mouse.msgShown {
			switch {
			case x < l.Start:
				h.Place = keys.LocStatusLeft
			case x >= l.End:
				h.Place = keys.LocStatusRight
			}
		}
		return h
	}
	if c.lay == nil {
		return hit{Window: -1}
	}
	switch t := c.lay.Top(x, y); t.Kind {
	case layout.TopPane:
		return hit{Kind: hitPane, Block: c.lay.Panes[t.Pane].BlockID, Window: -1}
	case layout.TopBorder:
		return hit{Kind: hitBorder, Block: borderPane(c.lay, x, y), Window: -1}
	case layout.TopFloatBox, layout.TopFloatSplit:
		if t.Kind == layout.TopFloatBox {
			if n, block := c.control(t.Float, x, y); n > 0 {
				return hit{Kind: hitBorder, Block: block, Window: -1, Float: true, Control: n}
			}
		}
		return hit{Kind: hitBorder, Block: borderPane(c.lay.Floats[t.Float].Lay, x, y), Window: -1, Float: true}
	}
	return hit{Window: -1}
}

// borderPane returns the pane a border cell belongs to: the pane whose
// right edge it is on, else the one whose bottom edge it is on (corners
// included), else any pane it touches.
//
// Floating panes don't count: a floating layer's borders are found in its
// own layout (Float.Lay), whose panes are all floating.
func borderPane(l *layout.Result, x, y int) string {
	fl := len(l.Panes) > 0 && l.Panes[0].Floating
	ok := func(lp layout.Pane) bool { return lp.Floating == fl }
	for _, lp := range l.Panes {
		r := lp.Rect
		if ok(lp) && x == r.X+r.W && y >= r.Y && y < r.Y+r.H {
			return lp.BlockID
		}
	}
	for _, lp := range l.Panes {
		r := lp.Rect
		if ok(lp) && y == r.Y+r.H && x >= r.X && x <= r.X+r.W {
			return lp.BlockID
		}
	}
	for _, lp := range l.Panes {
		if ok(lp) && layout.Adjacent(lp.Rect, x, y) {
			return lp.BlockID
		}
	}
	return ""
}

// paneRect returns where block is shown, if it is.
func (c *Client) paneRect(block string) (layout.Rect, bool) {
	if c.lay != nil {
		for _, lp := range c.lay.Panes {
			if lp.BlockID == block {
				return lp.Rect, true
			}
		}
	}
	return layout.Rect{}, false
}

// mouseState is the gesture in progress, and what the last frame showed
// on the status line.
//
// A gesture is the time from a press with no button held until every
// button is released. These are its rules:
//
//   - It belongs to the pane that got its first press, its owner ("" if
//     that press wasn't on a pane: then nothing of it reaches a program).
//   - Only its first press runs a binding of the press tables (a pending
//     table, the owner's mode table, root), so only a press can focus a
//     pane that way. Every later event of the gesture (further presses,
//     drags, releases), wherever the pointer is, on another pane, a
//     border or the status line, goes to the owner, and its Hit is the
//     first press's place, so -t = and send-keys -M agree: both mean the
//     owner, and its name is the owner's (MouseDrag1Pane, MouseDragEnd1Pane,
//     where tmux names a release by where it happens). A later press goes
//     to the owner's program if its terminal would report it
//     (wouldReport), never to a pane in a mode. Coordinates are from the
//     owner's top-left where it is shown (or was last shown), clamped to
//     its terminal's size.
//   - A drag (motion with a button held, off the last event's cell) runs
//     the owner's mode-table binding, else its root binding, else goes to
//     its program as above, as tmux runs MouseDrag keys; the event
//     carries the press's cell (DownX, DownY) besides the pointer's.
//     That binding may start a drag handler (mouseDrag, tmux's
//     mouse_drag_update and mouse_drag_release): copy-mode -M, or copy
//     mode's begin-selection, does. A gesture pressed on a border has no
//     owner; its drags run their root binding (MouseDrag1Border), whose
//     resize-pane -M starts a border drag (borderdrag.go). From then on every drag of the
//     gesture goes to the handler alone, and no binding runs; so the
//     MouseDrag binding runs once, at the first drag, when it starts one.
//     The release of the button whose drag started it ends the handler
//     (its release callback first); a release then runs the owner's
//     mode-table MouseDragEnd or MouseUp binding, unless it is owed to
//     the program. Whatever else ends the gesture or forgets it
//     (abandoning it, the connection dropping, the loop ending, the owner
//     leaving the view) calls the release callback too, so a mode is
//     never left mid-drag. Focus out mid-drag so leaves copy mode open
//     with its selection frozen and nothing copied; the user finishes
//     with a key. A mode that closes during the drag leaves an inert
//     handler: the rest of the gesture's drags and its release do
//     nothing, so the mode stays closed until every button is up.
//   - A press is recorded as forwarded only once it is sent: the
//     connection up, the terminal reporting it. A forwarded press is
//     owed its release, whatever the mode then or since (a mode 9 press
//     too; the server drops what the program wouldn't see), and
//     buttons, in what the owner is sent, names only buttons whose press
//     it got.
//   - The owed release goes to the owner while the owner's block is still
//     in the view, shown or not, in a mode or not, under a prompt or not.
//     If the block is gone, the state is cleared and nothing is sent.
//   - A press of a button the gesture already holds (its release was
//     lost) abandons the gesture, and so do focus out (the outer
//     terminal reports it: trex turns on 1004) and the loop ending, for
//     whatever reason, before the connection is left: the owner gets
//     the releases it is owed, and the state is cleared. The press then
//     begins a new gesture.
//   - When the connection drops, the state is cleared and nothing is
//     owed across it: nothing is sent while it is down, nor made up after
//     the reconnect.
//   - A drag or release whose press trex never saw is not forwarded; a
//     release that names no button (X10 style, from a terminal that
//     ignored 1006) releases every button held.
//   - A press that is swallowed (it dismissed a message, or an overlay
//     took it) swallows its own button's drags and release, nothing
//     else: another button's gesture goes on.
//   - Only a press cancels a pending key table; motion, releases and the
//     wheel leave it pending. The wheel isn't part of any gesture: it
//     goes to the pane under the pointer.
//
// So whenever no button is held, the state is empty.
type mouseState struct {
	held      uint16      // the buttons held, a bit each (buttonBit)
	down      hit         // where the gesture's first press was
	owner     string      // the pane that got it, which gets the rest of the gesture
	rect      layout.Rect // where the owner was last shown
	sent      uint16      // the buttons whose press the owner's program got: each is owed its release
	swallowed uint16      // the buttons whose press was swallowed
	dragging  bool        // the pointer moved with a button held: the release is a MouseDragEnd
	x, y      int         // where the last event was
	seen      bool        // there was one
	// pressX and pressY are the cell of the outer terminal where each
	// button held was last pressed, by button: a drag's selection starts
	// where its own button went down.
	pressX, pressY [uv.MouseButton11 + 1]int
	// drag is the drag handler a binding started, nil for none.
	drag *mouseDrag
	// freeze is the size another client gave the window when the
	// gesture began (see gestureFreeze).
	freeze gestureFreeze

	freshened bool // the gesture's first drag applied the queued output

	statusY  int           // the row the status line was drawn on, -1 for none (once drawn)
	drawn    bool          // a frame set statusY
	spans    []status.Span // where the windows' names were, nil while a message showed
	list     status.Span   // the window list's columns, between the session and the indicators
	msgShown bool          // a message covered the status line
	ctls     []ctlSpan     // the floating panes' controls drawn (floatctl.go)

	// exiting: the loop has ended (cleanup); what is sent now is kept in
	// exitCalls for leave to send within its bound, after the terminal
	// is restored, since a write to a server that has stopped reading
	// would block.
	exiting   bool
	exitCalls []any

	hover hoverOut // hover sent to the programs (sendHover)

	oracle     *mouseOracle    // wouldReport's encoder, made when first needed
	stale      map[string]bool // panes not yet heard from since a resumed reconnect (mouseFresh)
	staleSince time.Time
}

func buttonBit(b uv.MouseButton) uint16 {
	if b <= uv.MouseNone || b > uv.MouseButton11 || isWheel(b) {
		return 0
	}
	return 1 << b
}

func isWheel(b uv.MouseButton) bool {
	return b >= uv.MouseWheelUp && b <= uv.MouseWheelRight
}

// clear forgets the gesture, ending its drag handler (endDrag).
func (g *mouseState) clear() {
	g.endDrag(nil)
	g.held, g.down, g.owner, g.rect, g.sent, g.swallowed, g.dragging, g.freshened = 0, hit{Window: -1}, "", layout.Rect{}, 0, 0, false, false
	g.freeze = gestureFreeze{}
}

// gestureFreeze is the size another client gave a window (otherSize)
// when a gesture began on it: while the gesture lasts, trex lays the
// window out at that size, though a take (the press is use, and so is a
// drag) makes the panes trex's meanwhile. So the layout a drag measures
// in, the one drawn at the press, stays for the whole drag, and the box
// or line follows the pointer; at the release the window takes trex's
// size, its floating panes keeping their fractions of it. (Re-anchoring
// a drag in the new layout was the other way: the box would jump when
// the take lands, and a press that takes would find no box at its cell
// by the first motion.) It ends with the gesture: at its release, or
// when trex learns the release was lost (endStaleGesture), and then
// the window is laid out again. It has no time limit: a button held
// still is a gesture going on.
type gestureFreeze struct {
	on   bool
	win  string
	w, h int
}

// startFreeze freezes the window's size for the gesture beginning now,
// if another client sizes the active window.
func (c *Client) startFreeze() {
	win := c.activeWindow()
	if win == nil || c.lay == nil || !c.lay.Outside() || c.layWin != win.WindowID {
		return
	}
	if w, h, ok := c.otherSize(win); ok {
		c.mouse.freeze = gestureFreeze{on: true, win: win.WindowID, w: w, h: h}
	}
}

// frozen is the size the gesture froze win at, if any (gestureFreeze).
func (c *Client) frozen(win *rex.Window) (w, h int, ok bool) {
	f := c.mouse.freeze
	if !f.on || f.win != win.WindowID {
		return 0, 0, false
	}
	return f.w, f.h, true
}

// mouseDrag is a drag handler, as tmux's mouse_drag_update and
// mouse_drag_release: started by a binding the gesture's first drag ran,
// for the pane block, it takes the gesture's later drags and is told of
// its end.
type mouseDrag struct {
	block string
	// button is the button whose drag started it: only its release ends
	// it.
	button uv.MouseButton
	// owner is what started it (a pane mode), so that it can drop it.
	owner any
	// inert is a handler whose mode closed during the gesture: it takes
	// the rest of the gesture's drags and its release, doing nothing.
	inert bool
	// update takes a drag; release is called once, with the release
	// that ended the drag, or nil when the gesture was abandoned or
	// forgotten.
	update  func(me *mouseEvent)
	release func(me *mouseEvent)
}

// startDrag makes d the gesture's drag handler, if a gesture owned by
// d.block is in progress, ending any other first; it reports whether it
// did.
func (c *Client) startDrag(d *mouseDrag) bool {
	g := &c.mouse
	if g.held&buttonBit(d.button) == 0 || g.owner != d.block || g.exiting {
		return false
	}
	g.endDrag(nil)
	g.drag = d
	return true
}

// endDrag ends the drag handler, if any: it is forgotten, then its
// release callback runs with me (nil if the gesture was abandoned).
func (g *mouseState) endDrag(me *mouseEvent) {
	if d := g.drag; d != nil {
		g.drag = nil
		d.release(me)
	}
}

// dropDrag makes the drag handler owner started inert, without calling
// it: for a mode that closes during the gesture. The mode stays closed
// for the rest of the gesture, as in tmux: its drags run no binding (the
// root one would enter copy mode again) and its release none either.
func (g *mouseState) dropDrag(owner any) {
	if d := g.drag; d != nil && d.owner == owner {
		g.drag = &mouseDrag{block: d.block, button: d.button, inert: true,
			update: func(*mouseEvent) {}, release: func(*mouseEvent) {}}
	}
}

// PanePoint is a cell of the outer terminal relative to a pane's
// top-left where the pane is shown (or, for the gesture's owner, was last
// shown), not clamped: it may be outside the pane during a drag. Inside
// says it is on the pane.
type PanePoint struct {
	X, Y   int
	Inside bool
}

// panePoint returns the outer terminal's cell (x, y) relative to block,
// and false if block has no place.
func (c *Client) panePoint(block string, x, y int) (PanePoint, bool) {
	rect, ok := c.paneRect(block)
	if g := &c.mouse; g.owner != "" && block == g.owner {
		if ok {
			g.rect = rect
		}
		rect, ok = g.rect, g.rect.W > 0 && g.rect.H > 0
	}
	if !ok {
		return PanePoint{}, false
	}
	p := PanePoint{X: x - rect.X, Y: y - rect.Y}
	p.Inside = p.X >= 0 && p.Y >= 0 && p.X < rect.W && p.Y < rect.H
	return p, true
}

// mouseOracle is libghostty's own mouse encoder, which trex asks
// whether a mirror's terminal would report an event to its program.
type mouseOracle struct {
	enc *libghostty.MouseEncoder
	ev  *libghostty.MouseEvent
}

func (o *mouseOracle) close() {
	if o != nil {
		o.enc.Close()
		o.ev.Close()
	}
}

// The cell size the oracle is told: any will do, since it is asked about
// the middle of the event's cell (eventCell), inside the terminal.
const oracleCellW, oracleCellH = 10, 20

// wouldReport reports whether block's terminal, as its mirror stands,
// would report me to its program: the encoder takes the terminal's mouse
// state (MouseEncoder.SetFromTerminal) and encodes the event at the cell
// it lands on (eventCell), and an empty result means the terminal
// reports nothing for it: not in its mode, or not in its encoding (X10's
// can't say a column past 222). That is the
// terminal's real state, the mode that was set last, not the mode bits,
// which can show a mode set after reporting was turned off (?1000h
// ?1002h ?1002l leaves 1000's bit set and reporting off). The server
// decides from the same state, so the answer is the server's too. Without
// a ready mirror, or if the encoder fails, the answer is no.
func (c *Client) wouldReport(block string, me *mouseEvent) bool {
	p := c.pane(block)
	if p == nil {
		return false
	}
	o := c.mouse.oracle
	if o == nil {
		enc, err := libghostty.NewMouseEncoder()
		if err != nil {
			log.Printf("mouse: no encoder to ask: %v", err)
			return false
		}
		ev, err := libghostty.NewMouseEvent()
		if err != nil {
			enc.Close()
			log.Printf("mouse: no encoder to ask: %v", err)
			return false
		}
		o = &mouseOracle{enc, ev}
		c.mouse.oracle = o
	}
	cols, rows := max(p.Cols, 1), max(p.Rows, 1)
	err := o.enc.SetFromTerminal(p.Term)
	if err == nil {
		err = o.enc.SetSize(libghostty.MouseEncoderSize{
			ScreenWidth: uint32(cols * oracleCellW), ScreenHeight: uint32(rows * oracleCellH),
			CellWidth: oracleCellW, CellHeight: oracleCellH,
		})
	}
	if err == nil {
		err = o.enc.SetAnyButtonPressed(me.Kind == keys.MouseDrag)
	}
	action, button := libghostty.MouseActionPress, ghosttyButton(me.Button)
	switch me.Kind {
	case keys.MouseUp, keys.MouseDragEnd:
		action = libghostty.MouseActionRelease
	case keys.MouseDrag, keys.MouseMove:
		action = libghostty.MouseActionMotion
	}
	if err == nil {
		err = o.ev.SetAction(action)
	}
	if err == nil {
		if button == libghostty.MouseButtonUnknown {
			err = o.ev.ClearButton()
		} else {
			err = o.ev.SetButton(button)
		}
	}
	cx, cy := 0, 0 // an event of no pane's: the first cell
	if me.Target == block {
		if x, y, ok := c.eventCell(me); ok {
			cx, cy = x, y
		}
	}
	if err == nil {
		err = o.ev.SetPosition(libghostty.MousePosition{
			X: float32(cx*oracleCellW + oracleCellW/2), Y: float32(cy*oracleCellH + oracleCellH/2),
		})
	}
	var out []byte
	if err == nil {
		out, err = o.enc.Encode(o.ev)
	}
	if err != nil {
		log.Printf("mouse: asking the encoder: %v", err)
		return false
	}
	return len(out) > 0
}

// ghosttyButton is libghostty's name for b; the wheel's directions are
// buttons four to seven, as in X11.
func ghosttyButton(b uv.MouseButton) libghostty.MouseButton {
	switch b {
	case uv.MouseLeft:
		return libghostty.MouseButtonLeft
	case uv.MouseMiddle:
		return libghostty.MouseButtonMiddle
	case uv.MouseRight:
		return libghostty.MouseButtonRight
	case uv.MouseWheelUp:
		return libghostty.MouseButtonFour
	case uv.MouseWheelDown:
		return libghostty.MouseButtonFive
	case uv.MouseWheelLeft:
		return libghostty.MouseButtonSix
	case uv.MouseWheelRight:
		return libghostty.MouseButtonSeven
	case uv.MouseBackward:
		return libghostty.MouseButtonEight
	case uv.MouseForward:
		return libghostty.MouseButtonNine
	case uv.MouseButton10:
		return libghostty.MouseButtonTen
	case uv.MouseButton11:
		return libghostty.MouseButtonEleven
	}
	return libghostty.MouseButtonUnknown
}

// applyQueuedOutput applies the pane output already queued for the loop
// (what is queued now, no more), so that a decision about a press is
// made against the newest mirror trex has: a press read after the output
// that turned a program's reporting off is judged by that output. What
// is left is the output still on its way, written by the program but not
// yet read from its stream: a click landing in that window is judged by
// the older state.
func (c *Client) applyQueuedOutput() {
	for n := len(c.chunkCh); n > 0; n-- {
		c.handleChunk(<-c.chunkCh)
	}
}

// mouseSettle is how long after a resumed reconnect a pane whose stream
// has sent nothing since may still be judged stale (see mouseFresh).
var mouseSettle = time.Second

// mouseFresh reports whether block's mirror can be trusted to say what
// its program wants. After a reconnect that resumed, a mirror may be
// behind by whatever its program wrote during the outage, which its
// stream then delivers; so until the stream has delivered a chunk since
// the reattach, or mouseSettle has passed (a pane whose program was quiet
// sends nothing, and its mirror was right all along), nothing is
// forwarded to it. A reconnect that didn't resume reopens the streams,
// and a pane has no mirror until its new snapshot. A data stream that is
// recovering on its own (rex.Stream reconnecting) is invisible to the
// client today, so its mirror can lag unnoticed meanwhile: telling would
// need the stream to expose its state.
func (c *Client) mouseFresh(block string) bool {
	g := &c.mouse
	if !g.stale[block] {
		return true
	}
	if time.Since(g.staleSince) >= mouseSettle {
		g.stale = nil
		return true
	}
	return false
}

// mouseReconnected is the mouse's part of a reconnect: the gesture is
// over (it was cleared when the connection dropped, and nothing is owed
// across it), and after a resume every pane is stale until its stream
// speaks or mouseSettle passes.
func (c *Client) mouseReconnected(resumed bool) {
	g := &c.mouse
	g.clear()
	g.stale = nil
	if resumed {
		g.stale, g.staleSince = map[string]bool{}, time.Now()
		for b := range c.panes {
			g.stale[b] = true
		}
	}
}

// mouseEvent is a mouse event as the key tables and send-keys -M see it.
type mouseEvent struct {
	Ev   uv.Event // as received; for a release trex makes up, the event that caused it
	Kind string   // keys.MouseDown and so on; "" for the wheel sideways, which has no name
	// Button is the button pressed or released, the one held for a drag,
	// or the wheel's direction; none for motion without a button.
	Button uv.MouseButton
	Mod    uv.KeyMod
	X, Y   int // the outer terminal's cell
	// Hit is the place it counts as being at: the first press's, for an
	// event later in a gesture; else where it is.
	Hit hit
	// Target is the pane it goes to: the gesture's owner for a press, a
	// drag or a release; the pane under the pointer for the wheel and
	// motion without a button; "" for none.
	Target string
	Held   uint16 // the buttons held after it
	// DownX and DownY are the cell where the event's button was pressed,
	// for a press, a drag or a release (tmux's last position, where a
	// drag starts).
	DownX, DownY int
}

func (m *mouseEvent) wheel() bool { return isWheel(m.Button) }

// name is the event's key-table name, "" if it has none.
func (m *mouseEvent) name() string {
	var loc string
	switch m.Hit.Kind {
	case hitPane:
		loc = keys.LocPane
	case hitBorder:
		loc = keys.LocBorder
		if n := m.Hit.Control; n > 0 && n < len(ctlLocs) {
			loc = ctlLocs[n]
		}
	case hitStatus:
		loc = m.Hit.Place
	default:
		return ""
	}
	if m.Kind == "" {
		return ""
	}
	return keys.MouseName(m.Kind, int(m.Button), loc, m.Mod)
}

// pane is the pane the event's commands act on without -t: its target,
// or the pane beside a border.
func (m *mouseEvent) pane() string {
	if m.Target != "" {
		return m.Target
	}
	return m.Hit.Block
}

// handleMouse handles a mouse event from the outer terminal, by the
// rules on mouseState.
func (c *Client) handleMouse(ev uv.MouseEvent) {
	m := ev.Mouse()
	g := &c.mouse
	h := c.hit(m.X, m.Y)
	me := &mouseEvent{Ev: ev, Mod: m.Mod, X: m.X, Y: m.Y, Hit: h, Button: m.Button}
	defer func() { g.x, g.y, g.seen = m.X, m.Y, true }()
	switch ev.(type) {
	case uv.MouseClickEvent:
		bit := buttonBit(m.Button)
		if bit == 0 {
			return
		}
		if g.held&bit != 0 {
			// This button's release was lost. The layout the gesture
			// froze ends with it, and the press is placed in the layout
			// shown now.
			if c.endStaleGesture(ev) {
				h = c.hit(m.X, m.Y)
				me.Hit = h
			}
		}
		first := g.held == 0
		if first {
			g.clear()
			c.startFreeze()
			g.down = h
			if h.Kind == hitPane {
				g.owner = h.Block
				g.rect, _ = c.paneRect(h.Block)
			}
		} else {
			me.Hit = g.down
		}
		g.held |= bit
		g.pressX[m.Button], g.pressY[m.Button] = m.X, m.Y
		me.Kind, me.Target, me.Held = keys.MouseDown, g.owner, g.held
		me.DownX, me.DownY = m.X, m.Y
		c.pressMouse(me, bit, first)
	case uv.MouseReleaseEvent:
		bits := buttonBit(m.Button)
		if bits == 0 {
			bits = g.held // a release that doesn't say which: all of them
		}
		if bits&g.held == 0 {
			return // its press was never seen
		}
		for b := uv.MouseLeft; b <= uv.MouseButton11; b++ {
			if bit := buttonBit(b); bit != 0 && bits&g.held&bit != 0 {
				c.releaseMouse(ev, b, m.X, m.Y, m.Mod)
			}
		}
	case uv.MouseMotionEvent:
		if m.Button != uv.MouseNone {
			c.dragMouse(me)
			return
		}
		if g.held != 0 {
			// Motion reporting no button while trex counts some held:
			// the buttons were let go and the release was lost. The
			// gesture ends (its owed releases sent), and the motion is
			// hover, placed in the layout shown now.
			if c.endStaleGesture(ev) {
				h = c.hit(m.X, m.Y)
				me.Hit = h
			}
		}
		if g.seen && g.x == m.X && g.y == m.Y {
			return // on the cell of the last event: nothing moved for a program
		}
		me.Kind, me.Button = keys.MouseMove, uv.MouseNone
		if h.Kind == hitPane {
			me.Target = h.Block
		}
		if o := c.overlay; o != nil && o.Event(c, ev) {
			return
		}
		c.dispatchMouse(me)
	case uv.MouseWheelEvent:
		switch m.Button {
		case uv.MouseWheelUp:
			me.Kind = keys.WheelUp
		case uv.MouseWheelDown:
			me.Kind = keys.WheelDown
		case uv.MouseWheelLeft, uv.MouseWheelRight:
		default:
			return
		}
		if h.Kind == hitPane {
			me.Target = h.Block
		}
		me.Held = g.held
		if c.dismissMessage(me) {
			return
		}
		if o := c.overlay; o != nil && o.Event(c, ev) {
			c.dirty = true
			return
		}
		c.dispatchMouse(me)
	}
}

// dismissMessage dismisses a message for a press or the wheel, as a key
// does, and reports whether the event was on the message itself, which
// it does nothing else.
func (c *Client) dismissMessage(me *mouseEvent) bool {
	if c.mouse.msgShown && me.Y == c.statusHitRow() {
		c.message, c.dirty = "", true
		return true
	}
	if c.message != "" {
		c.message, c.dirty = "", true
	}
	return false
}

// pressMouse handles a press of the button bit: the gesture's first, or
// a later one, which runs no binding in any table and goes to the owner.
func (c *Client) pressMouse(me *mouseEvent, bit uint16, first bool) {
	g := &c.mouse
	if c.dismissMessage(me) {
		g.swallowed |= bit
		return
	}
	if o := c.overlay; o != nil && o.Event(c, me.Ev) {
		c.dirty = true
		g.swallowed |= bit
		return
	}
	if c.table != "root" {
		b := c.binding(c.table, me.name())
		c.table, c.dirty = "root", true
		if b != nil && first {
			c.runMouseBinding(b, me)
			return
		}
	}
	if first {
		c.dispatchMouse(me)
		return
	}
	c.forwardMouse(me) // a later press runs no binding: it is the owner's, if anything
}

// dragMouse handles motion with a button held: a drag of the gesture,
// to its owner: to its drag handler if it has one, else to the binding
// of the owner's mode table or root, else to its program (see
// mouseState). Motion with a button when trex counts none held belongs
// to a press it never saw, and is dropped; so is a drag that hasn't left
// the cell of the last event. tmux 3.8 drops such a drag only once a
// drag is under way (server_client_check_mouse compares it with the last
// position); a first drag still on the press's cell starts its drag
// there. trex starts a drag only on motion off that cell.
func (c *Client) dragMouse(me *mouseEvent) {
	g := &c.mouse
	if g.held == 0 || g.seen && g.x == me.X && g.y == me.Y {
		return
	}
	if g.held&buttonBit(me.Button) == 0 {
		return // a button whose press trex never saw (after focus out, say)
	}
	g.dragging = true
	me.Kind, me.Hit, me.Target, me.Held = keys.MouseDrag, g.down, g.owner, g.held
	me.DownX, me.DownY = g.pressX[me.Button], g.pressY[me.Button]
	if g.swallowed&buttonBit(me.Button) != 0 {
		return
	}
	if me.Target == "" {
		c.dragBorder(me)
		return
	}
	if c.windowOf(me.Target) == nil {
		g.clear() // the owner is gone
		return
	}
	if o := c.overlay; o != nil && o.Event(c, me.Ev) {
		return
	}
	if d := g.drag; d != nil {
		d.update(me)
		return
	}
	if m := c.paneModes[me.Target]; m != nil {
		if b := c.binding(m.Table(), me.name()); b != nil {
			c.runMouseBinding(b, me)
		}
		return
	}
	if b := c.binding("root", me.name()); b != nil {
		c.runMouseBinding(b, me)
		return
	}
	c.forwardMouse(me)
}

// dragBorder handles a drag of a gesture no pane owns: one pressed on a
// border goes to its drag handler, else to its root binding
// (MouseDrag1Border: resize-pane -M starts a border drag); any other
// does nothing.
func (c *Client) dragBorder(me *mouseEvent) {
	if me.Hit.Kind != hitBorder {
		return
	}
	if o := c.overlay; o != nil && o.Event(c, me.Ev) {
		return
	}
	if d := c.mouse.drag; d != nil {
		d.update(me)
		return
	}
	if b := c.binding("root", me.name()); b != nil {
		c.runMouseBinding(b, me)
	}
}

// releaseMouse releases button b of the gesture, at (x, y) with mod: a
// drag handler ends first; then the owner gets it if it is owed (its
// press was forwarded), wherever it is; otherwise a mode the owner is in
// may have a binding for it. When the last button is up, the gesture is
// over.
func (c *Client) releaseMouse(ev uv.Event, b uv.MouseButton, x, y int, mod uv.KeyMod) {
	g := &c.mouse
	bit := buttonBit(b)
	g.held &^= bit
	me := &mouseEvent{Ev: ev, Kind: keys.MouseUp, Button: b, Mod: mod, X: x, Y: y, Hit: g.down, Target: g.owner, Held: g.held,
		DownX: g.pressX[b], DownY: g.pressY[b]}
	if g.dragging {
		me.Kind = keys.MouseDragEnd
	}
	inert := g.drag != nil && g.drag.inert
	if g.drag != nil && !inert && g.drag.button == b {
		g.endDrag(me) // an inert one stays until every button is up (clear)
	}
	defer func() {
		if g.held == 0 {
			g.clear()
		}
	}()
	switch {
	case g.swallowed&bit != 0:
		g.swallowed &^= bit
	case g.sent&bit != 0:
		c.sendOwed(me)
	case me.Target != "" && c.paneModes[me.Target] != nil && c.overlay == nil && !inert:
		if mb := c.binding(c.paneModes[me.Target].Table(), me.name()); mb != nil {
			c.runMouseBinding(mb, me)
		}
	}
}

// sendOwed sends the owner the release of a button whose press it got,
// if its block is still in the view; if it isn't, the gesture is over.
func (c *Client) sendOwed(me *mouseEvent) {
	g := &c.mouse
	g.sent &^= buttonBit(me.Button)
	if c.windowOf(me.Target) == nil {
		g.clear()
		return
	}
	me.Held = g.sent
	c.sendMouse(me)
}

// abandonGesture ends the gesture in progress, for ev (focus out, or a
// press of a button it holds): the owner gets a release for each button
// whose press it got, where the pointer was last, and the state is
// cleared.
func (c *Client) abandonGesture(ev uv.Event) {
	g := &c.mouse
	for b := uv.MouseLeft; b <= uv.MouseButton11; b++ {
		if bit := buttonBit(b); bit != 0 && g.held&bit != 0 {
			g.held &^= bit
			if g.sent&bit != 0 {
				c.sendOwed(&mouseEvent{Ev: ev, Kind: keys.MouseUp, Button: b, X: g.x, Y: g.y, Hit: g.down, Target: g.owner, Held: g.held})
			}
		}
	}
	g.clear()
}

// endStaleGesture ends the gesture in progress, if any, as
// abandonGesture does, for evidence its release was lost (a press of a
// button it holds, motion reporting no button, a key) or another end
// (focus out, the mouse turned off), and lays the window out again if
// the gesture froze its size (gestureFreeze). It reports whether it did
// that, so a caller places its event in the layout now shown.
func (c *Client) endStaleGesture(ev uv.Event) bool {
	g := &c.mouse
	if g.held == 0 && !g.freeze.on {
		return false
	}
	frozen := g.freeze.on
	c.abandonGesture(ev)
	if frozen {
		c.takeEnded()
	}
	return frozen
}

// gestureHolds reports whether the gesture in progress holds the
// window's size (gestureFreeze) or the panes' sizes (a box or border
// drag: sizesHeld), which a lost release would leave held.
func (c *Client) gestureHolds() bool {
	if c.mouse.freeze.on {
		return true
	}
	if d := c.mouse.drag; d != nil {
		switch d.owner.(type) {
		case *floatDrag, *borderDrag:
			return true
		}
	}
	return false
}

// modifierOnly reports whether k is a modifier key alone (a terminal
// with the kitty keyboard protocol reports their presses), which says
// nothing about a mouse button: Alt pressed during a drag is no sign its
// release was lost.
func modifierOnly(k uv.Key) bool {
	return k.Code >= uv.KeyLeftShift && k.Code <= uv.KeyIsoLevel5Shift
}

// dispatchMouse runs the binding for an event that isn't the rest of a
// gesture (a first press, the wheel, motion without a button), as
// handleKey does for a key and tmux's server_client_key_callback for a
// mouse key: in the mode table of the pane it goes to (an unbound event
// there is dropped), else in root; an event no root binding takes goes
// to its pane's program, if the program wants it.
func (c *Client) dispatchMouse(me *mouseEvent) {
	name := me.name()
	if m := c.paneModes[me.Target]; me.Target != "" && m != nil {
		if b := c.binding(m.Table(), name); name != "" && b != nil {
			c.runMouseBinding(b, me)
		}
		return
	}
	if b := c.binding("root", name); name != "" && b != nil {
		c.runMouseBinding(b, me)
		return
	}
	c.forwardMouse(me)
}

// runMouseBinding runs b's commands for me, against me's pane when they
// have no -t (for a floating pane's control, the pane it is for). A
// press or the wheel is use (SrcKey), from any table, so
// a click that focuses a pane takes the panes shown, as a key that
// does would; motion and releases never are (SrcModeKey). Unlike a key
// binding it doesn't redraw by itself: what its commands change marks
// the frame (a mode's commands do, as ModeCommander requires), so a
// notch or a drag that only goes to the program draws nothing.
func (c *Client) runMouseBinding(b *command.Binding, me *mouseEvent) {
	src := SrcModeKey
	if me.Kind == keys.MouseDown || me.wheel() {
		src = SrcKey
	}
	var opts []ctxOption
	if p := me.pane(); p != "" {
		opts = append(opts, withPane(p))
	}
	if src == SrcKey && me.Hit.Control > 0 {
		// A press on a floating pane's control takes the window, as a
		// click on its box does, even when its command sends nothing yet
		// (the kill control's confirm-before).
		c.use()
	}
	x := c.newCtx(src, opts...)
	x.Key, x.Event, x.Mouse = b.Key, me.Ev, me
	if err := c.runList(x, b.Cmds); err != nil {
		x.onErr(err)
	}
}

// forwardMouse sends me to its target pane's program, as tmux's
// send-keys -M does, if the program's terminal would report it
// (wouldReport): a press after the queued output is applied
// (applyQueuedOutput), and only to a fresh mirror (mouseFresh); a drag
// only in a gesture with a press forwarded (the first drag applying the
// queued output too); motion without a button and the wheel by
// themselves. A release goes if it is owed, whatever the mode: its press
// was sent. Nothing goes while the connection is down, and a pane in a
// mode gets nothing, as tmux's send-keys -M gives copy mode nothing. A press or the
// wheel forwarded is use, so it takes the panes shown first, as a key
// forwarded does; so is motion without a button, when there is
// something to take (hoverUse); drags and releases never are. Motion
// without a button goes through sendHover, never asserts trex's window,
// and draws nothing.
func (c *Client) forwardMouse(me *mouseEvent) {
	block := me.Target
	if block == "" || !c.online() || c.paneModes[block] != nil || c.windowOf(block) == nil {
		return
	}
	g := &c.mouse
	// A press or the wheel is use, which may change the layout; the
	// cell is where the user pointed, in the layout they saw. (A take
	// holds the layout drawn until it is answered (otherSize), so this
	// is redundant today; it stays in case use ever relays out.)
	var at struct{ x, y int }
	atOK := false
	switch me.Kind {
	case keys.MouseDown:
		if block != g.owner {
			return
		}
		c.applyQueuedOutput()
		if !c.mouseFresh(block) || !c.wouldReport(block, me) {
			return
		}
		g.sent |= buttonBit(me.Button)
		at.x, at.y, atOK = c.eventCell(me)
		c.use()
		c.assertWin() // a click makes trex's window the session's
	case keys.MouseUp, keys.MouseDragEnd:
		if block != g.owner || g.sent&buttonBit(me.Button) == 0 {
			return
		}
		g.sent &^= buttonBit(me.Button)
	case keys.MouseDrag:
		if block != g.owner || g.sent == 0 {
			return
		}
		if !g.freshened {
			g.freshened = true
			c.applyQueuedOutput()
		}
		if !c.wouldReport(block, me) {
			return
		}
	case keys.MouseMove:
		if !c.mouseFresh(block) || !c.wouldReport(block, me) {
			return
		}
		x, y, ok := c.eventCell(me)
		if !ok {
			return
		}
		c.hoverUse()
		c.sendHover(block, mousePayload(c.session, block, x, y, me))
		return
	default: // the wheel
		if !c.mouseFresh(block) || !c.wouldReport(block, me) {
			return
		}
		// use marks the frame dirty only if it changed something
		// shown, so a notch the program gets draws nothing, unless use
		// changed the layout or the panes (it gives failed streams
		// another try, say).
		at.x, at.y, atOK = c.eventCell(me)
		c.use()
		if atOK {
			c.sendMouseAt(me, at.x, at.y)
		}
		return
	}
	if me.Kind == keys.MouseDown {
		if atOK {
			c.sendMouseAt(me, at.x, at.y)
		}
		return
	}
	c.sendMouse(me)
}

// sendMouse sends me to its target as a block.event: from the top-left
// of where the target is shown, or for the gesture's owner where it was
// last shown, clamped to the terminal's size as its mirror has it (else
// to that rect). For the owner, buttons names only those whose press it
// got.
func (c *Client) sendMouse(me *mouseEvent) {
	if x, y, ok := c.eventCell(me); ok {
		c.sendMouseAt(me, x, y)
	}
}

// sendMouseAt is sendMouse with the cell already found (eventCell).
func (c *Client) sendMouseAt(me *mouseEvent, x, y int) {
	g := &c.mouse
	if me.Target == g.owner && !me.wheel() && me.Kind != keys.MouseMove {
		me.Held = g.sent
	}
	if !c.online() {
		return
	}
	// The target's hover not yet sent is older than this event: sent
	// after it, it would put the pointer back where it was (sendHover).
	c.dropHover(me.Target)
	p := mousePayload(c.session, me.Target, x, y, me)
	switch {
	case p == nil:
	case g.exiting:
		g.exitCalls = append(g.exitCalls, p) // for leave to send, bounded
	default:
		c.link.Go("block.event", p)
		if me.Kind == keys.MouseDown && !me.wheel() {
			c.forwarded(me.Target)
		}
	}
}

// eventCell is the cell of its target's terminal where me lands: from
// the top-left of where the target is shown, or for the gesture's owner
// where it was last shown (mouseLayoutChanged keeps that), clamped to
// the terminal's size as its mirror has it (else to that rect). ok is
// false if the target has no place.
func (c *Client) eventCell(me *mouseEvent) (x, y int, ok bool) {
	g := &c.mouse
	rect, ok := c.paneRect(me.Target)
	if g.owner != "" && me.Target == g.owner {
		if ok {
			g.rect = rect
		}
		rect, ok = g.rect, g.rect.W > 0 && g.rect.H > 0
	}
	if !ok {
		return 0, 0, false
	}
	w, h := rect.W, rect.H
	if p := c.pane(me.Target); p != nil && p.Cols > 0 && p.Rows > 0 {
		w, h = p.Cols, p.Rows
	}
	return min(max(me.X-rect.X, 0), w-1), min(max(me.Y-rect.Y, 0), h-1), true
}

// mouseLayoutChanged records where a gesture's owner is now shown, when
// the layout changes, so that once it is hidden its events are placed
// as it was last shown (eventCell).
func (c *Client) mouseLayoutChanged() {
	g := &c.mouse
	if g.owner != "" {
		if r, ok := c.paneRect(g.owner); ok {
			g.rect = r
		}
	}
	c.checkBorderDrag()
}

// rexButtons are the names block.event gives the buttons. Four to seven
// are the wheel's, never sent as buttons (the server would encode a
// press of "four" as the wheel).
var rexButtons = map[uv.MouseButton]string{
	uv.MouseLeft: "left", uv.MouseMiddle: "middle", uv.MouseRight: "right",
	uv.MouseBackward: "eight", uv.MouseForward: "nine", uv.MouseButton10: "ten", uv.MouseButton11: "eleven",
}

// mousePayload is the block.event request for me sent to block at its
// cell (x, y) (eventCell), or nil if it has nothing to send (a button
// block.event can't name). pixel is never sent: the server would take it over x and y.
//
// A press: {"type":"mouse","payload":{"action":"press","button":"left",
// "buttons":{"left":true},"x":3,"y":1}}, and "mods" ("shift", "ctrl",
// "alt", joined by + in that order) when there are any. A release has
// "action":"release" and the buttons still held, if any; motion has
// "action":"motion", no button, and the buttons held. The wheel:
// {"type":"wheel","payload":{"x":3,"y":1,"delta_y":-1,"delta_mode":"line"}},
// one event a notch: delta_y -1 up and 1 down, delta_x -1 left and 1
// right.
func mousePayload(session, block string, x, y int, me *mouseEvent) map[string]any {
	p := map[string]any{"x": x, "y": y}
	mod := me.Mod
	if me.Button == uv.MouseLeft || me.Kind == keys.MouseDrag && me.Held&buttonBit(uv.MouseLeft) != 0 {
		// The Rex server swallows a shift+left press (it starts a
		// selection of its own, as Ghostty's shift-click does), and every
		// later plain left press, release and drag sent to that
		// terminal with it, until the terminal is gone. So button 1 goes
		// without shift.
		mod &^= uv.ModShift
	}
	if s := rexMods(mod); s != "" {
		p["mods"] = s
	}
	typ := "mouse"
	switch {
	case me.wheel():
		typ, p["delta_mode"] = "wheel", "line"
		switch me.Button {
		case uv.MouseWheelUp:
			p["delta_y"] = -1
		case uv.MouseWheelDown:
			p["delta_y"] = 1
		case uv.MouseWheelLeft:
			p["delta_x"] = -1
		default:
			p["delta_x"] = 1
		}
	default:
		switch me.Kind {
		case keys.MouseDown, keys.MouseUp, keys.MouseDragEnd:
			name, ok := rexButtons[me.Button]
			if !ok {
				return nil
			}
			p["action"], p["button"] = "release", name
			if me.Kind == keys.MouseDown {
				p["action"] = "press"
			}
		default:
			p["action"] = "motion"
		}
		held := map[string]bool{}
		for b, name := range rexButtons {
			if me.Held&buttonBit(b) != 0 {
				held[name] = true
			}
		}
		if len(held) > 0 {
			p["buttons"] = held
		}
	}
	return map[string]any{
		"session_id": session,
		"block_id":   block,
		"event":      map[string]any{"type": typ, "payload": p},
	}
}

// rexMods writes mod as block.event's mods: shift, ctrl and alt (or
// meta), joined by + in that order. A mouse report carries no others.
func rexMods(mod uv.KeyMod) string {
	var parts []string
	if mod&uv.ModShift != 0 {
		parts = append(parts, "shift")
	}
	if mod&uv.ModCtrl != 0 {
		parts = append(parts, "ctrl")
	}
	if mod&(uv.ModAlt|uv.ModMeta) != 0 {
		parts = append(parts, "alt")
	}
	return strings.Join(parts, "+")
}

// coalesceMotion drops each motion event that another with the same
// button and modifiers follows at once, so a burst of motion read in one
// go costs one event.
func coalesceMotion(evs []uv.Event) []uv.Event {
	out := evs[:0:0]
	for i, ev := range evs {
		if m, ok := ev.(uv.MouseMotionEvent); ok && i+1 < len(evs) {
			if n, ok := evs[i+1].(uv.MouseMotionEvent); ok && n.Button == m.Button && n.Mod == m.Mod {
				continue
			}
		}
		out = append(out, ev)
	}
	return out
}

// statusHitRow is the row a click hits the status line on: where the
// last frame drew it (-1 if it drew none), or before any frame where it
// goes.
func (c *Client) statusHitRow() int {
	if c.mouse.drawn {
		return c.mouse.statusY
	}
	return c.statusRow()
}

// ---- Motion without a button (hover) ----

// paneMotion records whether block's program asks for every motion,
// after its output was applied: asked of its mirror (wouldReport, so the
// mode set last, not the mode bits), once a chunk, so that a frame only
// reads the answer (wantsMotion).
func (c *Client) paneMotion(block string, ps *paneState) {
	m := c.wouldReport(block, &mouseEvent{Kind: keys.MouseMove})
	if m != ps.motion {
		ps.motion = m
		c.motionChanged()
	}
}

// motionChanged says what wantsMotion answers may have changed, for the
// next syncMotion to ask again.
func (c *Client) motionChanged() { c.motionStale = true }

// wantsMotion reports whether the outer terminal should report motion
// without a button (1003): while the mouse is on and the connection up,
// when a program in a pane of the window shown asks for every motion
// (paneState.motion). That is tmux 3.8's rule, measured: any pane of the
// client's window counts, the active one or not, tiled or floating, and
// one hidden by another's zoom too; a pane in a mode (copy mode) doesn't,
// nor a pane of another window. trex knows only the panes it has a
// mirror of.
func (c *Client) wantsMotion() bool {
	if !c.mouseReporting || !c.online() {
		return false
	}
	win := c.activeWindow()
	if win == nil {
		return false
	}
	for _, l := range win.Layers {
		for _, b := range l.Blocks {
			if ps := c.panes[b.BlockID]; ps != nil && ps.motion && ps.p != nil && c.paneModes[b.BlockID] == nil {
				return true
			}
		}
	}
	return false
}

// syncMotion queues the sequence that turns the outer terminal's 1003 on
// or off, if wantsMotion changed. draw calls it before flushOOB, so it
// goes out between frames, after any mouse reporting sequence (outMouse:
// see flushOOB), and costs no frame of its own: what changes it (a
// program's output, a mode, the window shown, the mouse option, the
// connection) marks the frame already. It asks wantsMotion only after
// motionChanged: otherwise it reads a bool.
func (c *Client) syncMotion() {
	if !c.motionStale {
		return
	}
	c.motionStale = false
	want := c.wantsMotion()
	if want == c.mouseMotion {
		return
	}
	c.mouseMotion = want
	c.oob.put(outMotion, render.MouseMotion(want), time.Time{})
}

// motionFlushed is told how flushOOB's Send of seq, a MouseMotion
// sequence, went: a failed one is queued again after titleRetry, unless
// another has been queued since.
func (c *Client) motionFlushed(seq []byte, err error, now time.Time) {
	if err != nil && c.oob.seq[outMotion] == nil {
		c.oob.put(outMotion, seq, now.Add(titleRetry))
	}
}

// hoverOut is the hover sent to programs: at most one block.event of
// hover is out at a time, and while it is, each pane keeps its newest
// hover waiting, replacing its older one; when the answer comes, the
// pane that has waited longest goes next. So however fast the pointer
// moves, the server gets one hover per round trip, and each pane still
// gets the pointer's last place in it. (Bursts read together are merged
// before that: coalesceMotion.)
//
// A refused hover is logged, never shown (hoverAsyncErr): its refusal
// also comes as an async error, which is told apart from another
// block.event's by the hover's own answer.
type hoverOut struct {
	inFlight bool
	gen      uint64      // the connection the one out was sent on
	waiting  []hoverWait // one a pane, the longest waiting first
	// deferred holds block.event refusals that came while a hover was
	// out, until its answer says whether the last is the hover's;
	// swallow counts hover refusals whose async error hasn't come yet.
	deferred []error
	swallow  int
}

// hoverWait is a pane's newest hover, not yet sent.
type hoverWait struct {
	block string
	p     map[string]any
}

// sendHover sends p, a hover for block, or keeps it as block's waiting
// one while another is out (hoverOut). Nothing goes without a
// connection, nor once the loop has ended: a hover is owed to nobody.
//
// TODO: mousePayload builds a map for each hover, also for one a newer
// hover replaces while it waits.
func (c *Client) sendHover(block string, p map[string]any) {
	h := &c.mouse.hover
	if p == nil || !c.online() || c.mouse.exiting {
		return
	}
	if h.inFlight && h.gen == c.gen {
		for i := range h.waiting {
			if h.waiting[i].block == block {
				h.waiting[i].p = p
				return
			}
		}
		h.waiting = append(h.waiting, hoverWait{block, p})
		return
	}
	gen := c.gen
	h.inFlight, h.gen = true, gen
	c.link.GoThen("block.event", p, func(_ json.RawMessage, err error) {
		c.post(func() { c.hoverAnswered(gen, err) })
	})
}

// dropHover forgets block's waiting hover, if any: an event sent to
// block after it (a press, the wheel) makes it stale, and sent after
// that event it would put the pointer back where it was.
func (c *Client) dropHover(block string) {
	h := &c.mouse.hover
	h.waiting = slices.DeleteFunc(h.waiting, func(w hoverWait) bool { return w.block == block })
}

// hoverAnswered takes the answer to the hover sent on connection gen:
// a refusal is the hover's own (hoverAsyncErr), and the pane that has
// waited longest goes next, if it can still have it: shown, in no mode,
// and still asking for every motion. It draws nothing.
//
// TODO: a waiting hover keeps the cell it had when the pointer moved,
// even if the layout changed before it goes.
func (c *Client) hoverAnswered(gen uint64, err error) {
	h := &c.mouse.hover
	if !h.inFlight || h.gen != gen {
		return
	}
	h.inFlight = false
	var apiErr *rex.APIError
	refused := errors.As(err, &apiErr)
	deferred := h.deferred
	h.deferred = nil
	if refused {
		if n := len(deferred); n > 0 {
			log.Printf("hover refused: %v", deferred[n-1])
			deferred = deferred[:n-1]
		} else {
			h.swallow++ // its async error is still to come
		}
	}
	for _, e := range deferred {
		c.handleAsyncErr(e) // another block.event's
	}
	for len(h.waiting) > 0 && !h.inFlight {
		w := h.waiting[0]
		h.waiting = h.waiting[1:]
		if c.hoverWanted(w.block) {
			c.sendHover(w.block, w.p)
		}
	}
}

// hoverWanted reports whether block can have a hover now: shown in the
// layout, in no mode, its program asking for every motion.
func (c *Client) hoverWanted(block string) bool {
	_, shown := c.paneRect(block)
	ps := c.panes[block]
	return shown && ps != nil && ps.p != nil && ps.motion && c.paneModes[block] == nil
}

// hoverAsyncErr takes a block.event refusal while hover is about: it
// reports whether the error is a hover's (logged, or kept until the
// hover's answer says), so that handleAsyncErr shows only the others.
func (c *Client) hoverAsyncErr(err error) bool {
	var ce *rex.CallError
	if !errors.As(err, &ce) || ce.Method != "block.event" {
		return false
	}
	h := &c.mouse.hover
	switch {
	case h.swallow > 0:
		h.swallow--
		log.Printf("hover refused: %v", err)
		return true
	case h.inFlight && h.gen == c.gen:
		h.deferred = append(h.deferred, err)
		return true
	}
	return false
}

// hoverUse is what a hover reaching a program counts for: use, as tmux
// 3.8 counts any motion as the client's activity (measured: under
// window-size latest, a hover from the smaller client resizes the window
// to it). Only when a shown pane is another client's and trex's take
// of it isn't pending, so a hover costs nothing when there is nothing
// to take: no relayout, no call, no frame.
func (c *Client) hoverUse() {
	if c.lay == nil || claimMode(claimUse, c.opt.String("window-size")) != "take" {
		return
	}
	for _, lp := range c.lay.Panes {
		if c.othersSize[lp.BlockID] && !c.taking(lp.BlockID) {
			c.use()
			return
		}
	}
}
