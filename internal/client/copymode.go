package client

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"strconv"
	"time"

	"go.mitchellh.com/libghostty"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/copymode"
	"github.com/RESPRiT/trex/internal/keys"
	"github.com/RESPRiT/trex/internal/pane"
	"github.com/RESPRiT/trex/internal/render"
)

// Copy mode (tmux's window-copy.c): a frozen copy of a pane's terminal,
// history included, that the copy-mode-vi keys move through. The motion
// logic is internal/copymode; this file adapts a cloned libghostty
// terminal to it, draws it, and holds its commands and bindings.

func init() {
	commands.Register(command.Spec{Name: "copy-mode", Flags: "eHMut:", Usage: "[-eHMu] [-t target-pane]", TakesInput: true}, cmdCopyMode)

	bindDefault("prefix", "[", "copy-mode", "Enter copy mode")
	bindDefault("prefix", "PPage", "copy-mode -u", "Enter copy mode and scroll up")
	for _, b := range copyModeViKeys {
		bindDefault("copy-mode-vi", b.key, "send-keys -X "+b.cmd, b.note)
	}
	// The binding strings are tmux 3.8's key-bindings.c's, except that
	// tmux binds these with a {} block; the quoted template is parsed
	// again after substitution, which keeps a ' in the search intact.
	bindDefault("copy-mode-vi", "/", `command-prompt -P -T search -p'(search down)' "send -X search-forward -- '%%'"`, "Search down")
	bindDefault("copy-mode-vi", "?", `command-prompt -P -T search -p'(search up)' "send -X search-backward -- '%%'"`, "Search up")
	// The mouse, as tmux 3.8's key-bindings.c binds it, with quoted
	// commands for its {} blocks. The wheel up over a pane enters copy
	// mode, unless the program would take it or is on the alternate
	// screen; a drag selects, entering copy mode if need be. In copy mode
	// a click selects the pane and nothing more (the program doesn't get
	// it, and the mode stays), the wheel scrolls (leaving at the bottom
	// when the wheel entered it), and the release of a drag copies and
	// leaves.
	bindDefault("root", "WheelUpPane", `if-shell -F "#{||:#{alternate_on},#{pane_in_mode},#{mouse_any_flag}}" "send-keys -M" "copy-mode -e"`, "Enter copy mode, or pass the wheel on")
	bindDefault("root", "MouseDrag1Pane", `if-shell -F "#{||:#{pane_in_mode},#{mouse_any_flag}}" "send-keys -M" "copy-mode -M"`, "Select with the mouse, or pass the drag on")
	bindDefault("copy-mode-vi", "MouseDown1Pane", "select-pane", "Select the pane clicked")
	bindDefault("copy-mode-vi", "MouseDrag1Pane", "select-pane ; send-keys -X begin-selection", "Select with the mouse")
	bindDefault("copy-mode-vi", "MouseDragEnd1Pane", "send-keys -X copy-pipe-and-cancel", "Copy the selection and exit")
	bindDefault("copy-mode-vi", "WheelUpPane", "select-pane ; send-keys -X -N 5 scroll-up", "Scroll up")
	bindDefault("copy-mode-vi", "WheelDownPane", "select-pane ; send-keys -X -N 5 scroll-down", "Scroll down")
}

// copyModeViKeys are tmux 3.8's default copy-mode-vi bindings for the
// commands copy mode has so far, following its key-bindings.c (list-keys
// -T copy-mode-vi on a server started with -f /dev/null), and v and y as
// noted. The notes are trex's: tmux has none for this table.
var copyModeViKeys = []struct{ key, cmd, note string }{
	{"h", "cursor-left", "Cursor left"},
	{"Left", "cursor-left", "Cursor left"},
	{"BSpace", "cursor-left", "Cursor left"},
	{"C-h", "cursor-left", "Cursor left"},
	{"l", "cursor-right", "Cursor right"},
	{"Right", "cursor-right", "Cursor right"},
	{"k", "cursor-up", "Cursor up"},
	{"Up", "cursor-up", "Cursor up"},
	{"j", "cursor-down", "Cursor down"},
	{"Down", "cursor-down", "Cursor down"},
	{"0", "start-of-line", "Start of line"},
	{"Home", "start-of-line", "Start of line"},
	{"$", "end-of-line", "End of line"},
	{"End", "end-of-line", "End of line"},
	{"^", "back-to-indentation", "Back to indentation"},
	{"w", "next-word", "Next word"},
	{"b", "previous-word", "Previous word"},
	{"e", "next-word-end", "Next word end"},
	{"W", "next-space", "Next space-delimited word"},
	{"B", "previous-space", "Previous space-delimited word"},
	{"E", "next-space-end", "Next space-delimited word end"},
	{"H", "top-line", "Top of the screen"},
	{"M", "middle-line", "Middle of the screen"},
	{"L", "bottom-line", "Bottom of the screen"},
	{"g", "history-top", "Top of the history"},
	{"G", "history-bottom", "Bottom of the history"},
	{"C-b", "page-up", "Page up"},
	{"PPage", "page-up", "Page up"},
	{"C-f", "page-down", "Page down"},
	{"NPage", "page-down", "Page down"},
	{"C-u", "halfpage-up", "Half page up"},
	{"C-d", "halfpage-down", "Half page down"},
	{"C-y", "scroll-up", "Scroll up"},
	{"K", "scroll-up", "Scroll up"},
	{"C-Up", "scroll-up", "Scroll up"},
	{"C-e", "scroll-down", "Scroll down"},
	{"J", "scroll-down", "Scroll down"},
	{"C-Down", "scroll-down", "Scroll down"},
	{"z", "scroll-middle", "Scroll the cursor's line to the middle"},
	{"{", "previous-paragraph", "Previous paragraph"},
	{"}", "next-paragraph", "Next paragraph"},
	{"P", "toggle-position", "Show or hide the position"},
	{"n", "search-again", "Repeat the last search"},
	{"N", "search-reverse", "Repeat the last search the other way"},
	{"r", "refresh-now", "Refresh from the pane"},
	{"q", "cancel", "Exit copy mode"},
	{"C-c", "cancel", "Exit copy mode"},
	{"Space", "begin-selection", "Begin a selection"},
	{"V", "select-line", "Select the line"},
	{"C-v", "rectangle-toggle", "Toggle rectangle selection"},
	{"o", "other-end", "Go to the selection's other end"},
	{"Escape", "clear-selection", "Clear the selection"},
	{"C-[", "clear-selection", "Clear the selection"},
	// Two Escapes within input.EscTimeout on a terminal without the
	// kitty keyboard protocol arrive as alt+Escape.
	{"M-Escape", "clear-selection", "Clear the selection"},
	{"Enter", "copy-pipe-and-cancel", "Copy the selection and exit"},
	{"C-j", "copy-pipe-and-cancel", "Copy the selection and exit"},
	{"A", "append-selection-and-cancel", "Copy the selection and exit"},
	{"D", "copy-pipe-end-of-line-and-cancel", "Copy to the end of the line and exit"},
	// Not tmux's defaults (v is rectangle-toggle there, y unbound): the
	// usual vi-style tmux.conf lines, so v, V and C-v select and y copies.
	{"v", "begin-selection", "Begin a selection"},
	{"y", "copy-selection-and-cancel", "Copy the selection and exit"},
}

var (
	// stylePosition is tmux 3.8's default mode-style
	// (bg=themeyellow,fg=themeblack) in its terminal-palette form:
	// palette 3 and 0, the theme slots' terminal colours. tmux draws a
	// client's theme colours instead, RGB from its dark-theme-* or
	// light-theme-* options (184,134,11 on 13,13,13 when dark). The
	// position indicator uses it.
	stylePosition = render.Style{Fg: render.Color{Kind: render.ColorPalette, V: 0}, Bg: render.Color{Kind: render.ColorPalette, V: 3}}
	// styleMatch and styleCurrentMatch are tmux's default
	// copy-mode-match-style and copy-mode-current-match-style, in the
	// same terminal-palette form.
	styleMatch        = render.Style{Fg: render.Color{Kind: render.ColorPalette, V: 0}, Bg: render.Color{Kind: render.ColorPalette, V: 6}}
	styleCurrentMatch = render.Style{Fg: render.Color{Kind: render.ColorPalette, V: 0}, Bg: render.Color{Kind: render.ColorPalette, V: 5}}
	// styleSelection is tmux's default copy-mode-selection-style,
	// #{E:mode-style}, so stylePosition. Its noattr replaces a selected
	// cell's attributes.
	styleSelection = stylePosition
)

// cmdCopyMode puts a pane in copy mode, as tmux's copy-mode: -u pages up
// (also when already in copy mode), -e exits when scrolling reaches the
// bottom, -H hides the position. -M is for a mouse drag: the pane is the
// mouse's (and without one nothing happens), and entering the mode
// starts a selection at the press, dragged from then on.
func cmdCopyMode(x *Ctx, a *command.Args) error {
	var block string
	var err error
	if a.Has('M') {
		if block, err = x.mousePane(); err != nil {
			return nil
		}
	} else if block, err = x.Pane(a); err != nil || block == "" {
		return err
	}
	m, ok := x.c.paneModes[block].(*copyMode)
	if !ok {
		// Run by a mouse binding (a wheel notch, a drag), a pane that
		// can't enter copy mode is left alone, silently: a message on
		// every notch or motion would only be noise.
		p := x.c.pane(block)
		if p == nil {
			if x.Mouse != nil {
				return nil
			}
			return errors.New("copy-mode: pane not ready")
		}
		if m, err = newCopyMode(block, p); err != nil {
			if x.Mouse != nil {
				log.Printf("copy-mode %s: %v", block, err)
				return nil
			}
			return fmt.Errorf("copy-mode: %w", err)
		}
		m.c = x.c
		m.v.ExitAtBottom = a.Has('e')
		m.v.HidePosition = a.Has('H')
		m.v.Separators = x.c.wordSeparators()
		x.c.setPaneMode(block, m)
		if a.Has('M') {
			m.startDrag(x)
		}
	}
	if a.Has('u') {
		return m.Command(x, "page-up", nil, 1)
	}
	return nil
}

// Native frees, and the one terminal call made after a command (which may
// have exited the mode), as seams so tests can count them.
var (
	freeTerminal     = (*libghostty.Terminal).Close
	freeRenderState  = (*libghostty.RenderState).Close
	compressTerminal = (*libghostty.Terminal).Compress
)

// copyMode is the PaneMode. It owns a clone of the pane's terminal taken
// on entry, so it never changes with the program's output, survives the
// pane being rebuilt, and draws while the pane reconnects.
type copyMode struct {
	block  string
	term   *libghostty.Terminal
	rs     *libghostty.RenderState
	grid   *termGrid
	v      *copymode.View
	closed bool // after Close, nothing may touch term or rs
	// refused is the message of the last copy that couldn't be made, so
	// a copy that then works can take it off the status line.
	refused string
	// scratch is the frame a rect smaller than the copy is drawn through,
	// and drawOff the first of the view's rows drawn there (0 when it
	// all fits), for placing the pointer.
	scratch *render.Frame
	drawOff int
	drawn   bool // a frame has drawn the mode, so drawOff is what it showed
	// dragOff, while dragFixed, is drawOff held for a mouse drag: the
	// rows shown don't move under the pointer.
	dragOff   int
	dragFixed bool
	// dragTimer is a mouse drag's next auto-scroll step.
	dragTimer *timer

	// search is the search state, text the whole copy's text for it
	// (made on the first search, dropped when the copy changes), and
	// count the match count shown, -1 for none, made off the loop (see
	// startCount).
	c      *Client // the client, to post the count to
	search copymode.Search
	text   *copymode.Text
	// viewText is the text of just the rows in view (from viewTop of
	// viewGrid), for the highlights when there is no whole text.
	viewText *copymode.Text
	viewTop  int
	viewGrid *termGrid
	// recountTimer makes the count again a moment after the last resize.
	recountTimer *timer
	count        int
	partial      bool
	countGen     int
	countCancel  context.CancelFunc
}

func newCopyMode(block string, p *pane.Pane) (*copyMode, error) {
	m := &copyMode{block: block, count: -1}
	rs, err := libghostty.NewRenderState()
	if err != nil {
		return nil, err
	}
	m.rs = rs
	if err := m.clone(p); err != nil {
		freeRenderState(rs)
		return nil, err
	}
	cx, _ := m.term.CursorX()
	cy, _ := m.term.CursorY()
	// At a pending wrap (the program printed to the last column) tmux
	// enters one past the last column.
	if wrap, _ := m.term.CursorPendingWrap(); wrap {
		cx = uint16(m.grid.sx)
	}
	m.v = copymode.New(m.grid, m.grid.sy, int(cx), int(cy))
	return m, nil
}

// clone replaces the mode's terminal with a fresh clone of p's, logging
// how much history it got and how long it took.
func (m *copyMode) clone(p *pane.Pane) error {
	start := time.Now()
	t, err := p.Clone()
	if err != nil {
		return err
	}
	took := time.Since(start)
	if m.term != nil {
		freeTerminal(m.term)
	}
	m.term = t
	m.grid = newTermGrid(t)
	sb, _ := t.ScrollbackRows()
	log.Printf("copy-mode %s: cloned %d history rows in %v", m.block, sb, took)
	return nil
}

// recompress compresses the clone's history again once a motion has read
// a lot of it: reading rows decompresses their pages for good. It does
// nothing once the mode is closed, as after a command that exited.
func (m *copyMode) recompress() {
	if m.closed || m.grid.touched < recompressAfter {
		return
	}
	m.grid.touched = 0
	if _, err := compressTerminal(m.term, libghostty.TerminalCompressionFull); err != nil {
		log.Printf("copy-mode %s: compress: %v", m.block, err)
	}
}

// recompressAfter is how many rows read since the last compression make
// another worth it: a full pass costs about 11 ms on 100,000 rows, so it
// is kept for commands that read more than a few screens (a screenful or
// two from a page motion stays decompressed until then).
const recompressAfter = 200

func (m *copyMode) Table() string { return "copy-mode-vi" }

// viewState is what a command can change that shows.
type viewState struct {
	cur    copymode.Pos
	top    int
	hidden bool
	sel    copymode.Region
	hasSel bool
}

func (m *copyMode) viewState() viewState {
	r, ok := m.v.Selection()
	return viewState{m.v.Cursor(), m.v.Top(), m.v.HidePosition, r, ok}
}

// Command runs a copy-mode command, redrawing if it changed anything.
// Nothing touches the terminal after a command that exited: recompress
// checks closed.
func (m *copyMode) Command(x *Ctx, cmd string, args []string, n int) error {
	if m.closed {
		return nil
	}
	defer m.recompress()
	// Run by a mouse binding (not the wheel's), a command first moves the
	// cursor to the pointer, if it is on the pane (window_copy_command);
	// begin-selection then starts a drag instead.
	if me := x.Mouse; me != nil && me.pane() == m.block && !me.wheel() && me.Kind != keys.MouseMove {
		if pt, ok := x.c.panePoint(m.block, me.X, me.Y); ok && pt.Inside {
			before := m.viewState()
			m.v.PointerTo(pt.X, pt.Y+m.pointerOff())
			if m.viewState() != before {
				x.c.dirty = true
			}
		}
		if cmd == "begin-selection" && m.startDrag(x) {
			if m.search.Marking {
				m.clearSearch()
			}
			x.c.dirty = true
			return nil
		}
	}
	// tmux parses a copy-mode command's arguments with getopt, where --
	// ends the flags. Only the copy commands have flags; copyArgs reads
	// theirs, and their --.
	isCopy, pipe := copymode.CopyCommand(cmd)
	if !isCopy && len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	if copymode.IsSearchCommand(cmd) {
		return m.searchCommand(x.c, cmd, args, n)
	}
	if cmd == "refresh-now" {
		p := x.c.pane(m.block)
		if p == nil {
			return errors.New("refresh-now: pane not ready")
		}
		if err := m.clone(p); err != nil {
			return fmt.Errorf("refresh-now: %w", err)
		}
		m.dropText()
		m.v.Refresh(m.grid, m.grid.sy)
		m.recount()
		x.c.dirty = true
		return nil
	}
	noClip := false
	if isCopy {
		var err error
		if noClip, err = copyArgs(m.block, cmd, args, pipe); err != nil {
			return err
		}
	}
	before := m.viewState()
	saved := m.v.Save()
	r, err := m.v.Do(cmd, n)
	if errors.Is(err, copymode.ErrUnknownCommand) {
		return fmt.Errorf("send-keys: unknown copy-mode command: %s", cmd)
	}
	if err != nil {
		return err
	}
	if r.Copied && !noClip {
		// Before the mode can exit, while the search is still marked. A
		// copy that couldn't be made changes nothing: the selection, the
		// view and the mode stay as they were, so nothing is lost.
		// The command fails, so the rest of a command list doesn't run
		// as if it had copied; its caller shows the error.
		if err := m.copy(x.c, r, saved); err != nil {
			m.v.Restore(saved)
			m.refused = printable(err.Error())
			return err
		}
		// A refusal still showing is out of date now.
		if m.refused != "" && x.c.message == m.refused {
			x.c.message = ""
			x.c.dirty = true
		}
		m.refused = ""
	}
	if r.Exit {
		x.c.exitPaneMode(m.block)
		return nil
	}
	if copymode.ClearsSearch(cmd) && m.search.Marking {
		m.clearSearch()
		x.c.dirty = true
	}
	if m.viewState() != before {
		x.c.dirty = true
	}
	return nil
}

// Draw draws the frozen view in place of the pane, the position at its top
// right, and returns the copy-mode cursor.
func (m *copyMode) Draw(d PaneDraw) (render.Cursor, error) {
	if m.closed {
		return render.Cursor{}, nil
	}
	defer m.recompress() // after the highlights read rows
	if d.Pane != nil {
		m.follow(d.Pane.Cols, d.Pane.Rows)
	}
	r := d.Rect
	if err := m.term.ScrollViewportRow(uint(m.v.Top())); err != nil {
		return render.Cursor{}, err
	}
	if err := m.rs.Update(m.term); err != nil {
		return render.Cursor{}, err
	}
	cur := m.v.Cursor()
	x, y := cur.X, cur.Y-m.v.Top()
	if r.W >= m.grid.sx && r.H >= m.grid.sy {
		if _, err := d.PD.Draw(d.F, m.rs, r.X, r.Y, r.W, r.H, false, render.Links{Term: m.term, Scope: d.Block}); err != nil {
			return render.Cursor{}, err
		}
		m.drawOff, m.drawn = 0, true
		m.paint(d.F, r.X, r.Y)
	} else {
		// The rect is smaller than the copy (another client has the
		// size, or a resize hasn't arrived yet): draw the part of the
		// view whose rows hold the cursor, or during a mouse drag the
		// rows it started with.
		off := max(0, y-(r.H-1))
		if m.dragFixed {
			off = min(max(m.dragOff, 0), max(m.grid.sy-r.H, 0))
		}
		if err := m.drawWindow(d, off); err != nil {
			return render.Cursor{}, err
		}
		m.drawOff, m.drawn = off, true
		y -= off
	}
	if !m.v.HidePosition {
		oy, hsize := m.v.Position()
		// The count goes if it doesn't fit, then the position.
		s := "[" + strconv.Itoa(oy) + "/" + strconv.Itoa(hsize) + "]"
		if full := s + m.searchStatus(); len(full) <= r.W {
			s = full
		}
		if x0 := r.X + r.W - len(s); len(s) <= r.W {
			// Don't leave half a wide character left of it.
			if x0 > r.X {
				if c := d.F.At(x0-1, r.Y); c.Width == 2 {
					d.F.Set(x0-1, r.Y, render.Cell{Text: " ", Width: 1, Style: c.Style, Link: c.Link})
				}
			}
			d.F.Text(x0, r.Y, s, stylePosition)
		}
	}
	// A cursor beyond the rect (or past the last column) is hidden rather
	// than drawn on another character.
	if y < 0 || y >= r.H || x < 0 || x >= r.W {
		return render.Cursor{}, nil
	}
	return render.Cursor{X: r.X + x, Y: r.Y + y, Visible: true}, nil
}

// drawWindow draws the view's rows from off down into d.Rect, clipped to
// its width.
func (m *copyMode) drawWindow(d PaneDraw, off int) error {
	if m.scratch == nil || m.scratch.W != m.grid.sx || m.scratch.H != m.grid.sy {
		m.scratch = render.NewFrame(m.grid.sx, m.grid.sy)
	}
	tmp := m.scratch // PD.Draw blanks it first
	if _, err := d.PD.Draw(tmp, m.rs, 0, 0, tmp.W, tmp.H, false, render.Links{Term: m.term, Scope: d.Block}); err != nil {
		return err
	}
	m.paint(tmp, 0, 0)
	r := d.Rect
	d.F.Fill(r.X, r.Y, r.W, r.H, render.Cell{Text: " ", Width: 1})
	for y := 0; y < r.H && y+off < tmp.H; y++ {
		for x := 0; x < r.W && x < tmp.W; x++ {
			c := tmp.At(x, y+off)
			switch {
			case c.Width == 0:
				continue // the right half of a wide character, set with it
			case c.Width == 2 && x+1 >= r.W:
				c = render.Cell{Text: " ", Width: 1, Style: c.Style, Link: c.Link}
			}
			d.F.Set(r.X+x, r.Y+y, c)
		}
	}
	return nil
}

// follow resizes the copy to the pane's new size, reflowing it as the
// pane reflowed. The cursor stays on its character and the view on its top
// row (see copymode.View.Resize).
func (m *copyMode) follow(cols, rows int) {
	if cols <= 0 || rows <= 0 || (cols == m.grid.sx && rows == m.grid.sy) {
		return
	}
	cur, top := m.v.Cursor(), m.v.Top()
	curRef := m.trackPos(cur)
	topRef := m.track(0, top)
	defer curRef.close()
	defer topRef.Close()
	// The selection's positions go through the reflow as the cursor's
	// does (tmux clears the selection instead: see
	// copymode.View.SetSelectionPoints).
	selPts := m.v.SelectionPoints()
	selRefs := make([]posRef, len(selPts))
	for i, p := range selPts {
		selRefs[i] = m.trackPos(p)
		defer selRefs[i].close()
	}
	if err := m.term.Resize(uint16(cols), uint16(rows), 0, 0); err != nil {
		log.Printf("copy-mode %s: resize: %v", m.block, err)
		return
	}
	m.grid = newTermGrid(m.term)
	m.dropText()
	cur = curRef.pos(cur, m.grid)
	if p, ok := trackedPoint(topRef); ok {
		top = int(p.Y)
	}
	m.v.Resize(m.grid, m.grid.sy, cur, top)
	if selPts != nil {
		for i, ref := range selRefs {
			selPts[i] = ref.pos(selPts[i], m.grid)
		}
		m.v.SetSelectionPoints(selPts)
	}
	m.recountLater()
	m.grid.touched = recompressAfter // a reflow rewrites every page
	m.recompress()
}

// posRef is a position carried through a reflow: a tracked character and
// how far past its first cell the position is. A position past its row's
// text (the cursor at the end of a line, a selection's end there, one
// past a full row; see copymode.View.TextEnd) is attached to the last
// character, so it stays just past the same text rather than landing on
// a blank that the reflow moves elsewhere or a character it didn't mean.
// A position on a wide character's right half is attached to the
// character.
type posRef struct {
	ref *libghostty.TrackedGridRef
	off int
}

// trackPos tracks p (see posRef).
func (m *copyMode) trackPos(p copymode.Pos) posRef {
	x, off := p.X, 0
	if end := m.v.TextEnd(p.Y); x >= end {
		x, off = max(end-1, 0), x-max(end-1, 0)
	}
	x = min(x, m.grid.sx-1)
	// Off a wide character's right half, onto the character: each step
	// goes a column left, so at most sx of them.
	for cl := m.grid.Line(p.Y).Cells; x > 0 && x < len(cl) && cl[x].Width == 0; x-- {
		off++
	}
	return posRef{ref: m.track(x, p.Y), off: off}
}

// pos is where the position went in g, no further right than one past
// the last column, or old if the character wasn't tracked. A character
// that the reflow moved to the next row (a wide one that no longer fit)
// can leave the tracked cell on the spacer it left behind: the position
// is then the next row's first cell, where the character went, so it
// never rests on a spacer.
func (r posRef) pos(old copymode.Pos, g *termGrid) copymode.Pos {
	p, ok := trackedPoint(r.ref)
	if !ok {
		return old
	}
	y, x := int(p.Y), int(p.X)
	cl := g.Line(y).Cells
	if x < len(cl) && cl[x].Spacer && y+1 < g.rows {
		y, x = y+1, 0
	}
	// Off a right half, onto its character (at most sx steps).
	for cl = g.Line(y).Cells; x > 0 && x < len(cl) && cl[x].Width == 0; x-- {
	}
	return copymode.Pos{Y: y, X: min(x+r.off, g.sx)}
}

func (r posRef) close() { r.ref.Close() }

// track returns a tracked reference to (x, y) of the clone's screen, or
// nil.
func (m *copyMode) track(x, y int) *libghostty.TrackedGridRef {
	ref, err := m.term.TrackGridRef(libghostty.Point{Tag: libghostty.PointTagScreen, X: uint16(max(0, x)), Y: uint32(max(0, y))})
	if err != nil {
		return nil
	}
	return ref
}

func trackedPoint(ref *libghostty.TrackedGridRef) (libghostty.Point, bool) {
	if ref == nil || !ref.HasValue() {
		return libghostty.Point{}, false
	}
	p, err := ref.Point(libghostty.PointTagScreen)
	return p, err == nil
}

func (m *copyMode) Close() {
	if m.closed {
		return
	}
	m.closed = true
	m.recountTimer.Stop()
	m.dragTimer.Stop()
	if m.c != nil {
		m.c.mouse.dropDrag(m)
	}
	m.dropText()
	freeTerminal(m.term)
	freeRenderState(m.rs)
}

// termGrid is a copymode.Grid over a terminal's active screen, history
// included. The terminal must not change while it is in use.
//
// Reading a row cell by cell costs a few cgo calls per cell, so a motion
// across many rows would block the loop for seconds. Once scanAfter rows
// have been read that way (or RowText is asked), one plain-text pass over
// the whole screen (tens of milliseconds for 100,000 rows) gives every
// row's text: rows of printable ASCII, and blank rows, are then built from
// it, and only the rest read cell by cell. A row with grapheme clusters
// (a combining mark or joiner, even on a space) is always read by cells:
// the plain text drops what a space carries, so it can't be trusted there.
type termGrid struct {
	term   *libghostty.Terminal
	sx, sy int // columns and viewport rows
	rows   int // with the history
	cache  map[int]copymode.Line

	// text holds every row's text, trailing blanks trimmed, row y at
	// text[starts[y]:ends[y]]; starts is nil until scanned.
	text         []byte
	starts, ends []int32
	scanFailed   bool // the text pass failed: rows come from cells only
	scans        int  // text passes made, for tests (at most one)
	// read counts rows read cell by cell, toward scanAfter.
	read int
	// touched counts rows read (by cells, by text, or by the text pass)
	// since the clone was last compressed, toward recompressAfter.
	touched int
}

// scanAfter is how many rows read cell by cell make the text pass worth
// it: 64 rows (a few screens, about 1.5 ms of cell reads at 80 columns)
// is what a short motion reads, and the pass costs about 20 ms on 100,000
// rows, so a motion past that point is one that may go on far.
const scanAfter = 64

// formatScreen is the text pass's formatter call, a seam for tests: the
// screen's plain text, one line per row (wrapped rows are not joined),
// trailing blanks trimmed.
var formatScreen = func(t *libghostty.Terminal) ([]byte, error) {
	f, err := libghostty.NewFormatter(t, libghostty.WithFormatterTrim(true), libghostty.WithFormatterUnwrap(false))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Format()
}

func newTermGrid(t *libghostty.Terminal) *termGrid {
	cols, _ := t.Cols()
	rows, _ := t.Rows()
	total, _ := t.TotalRows()
	return &termGrid{term: t, sx: int(cols), sy: int(rows), rows: int(total), cache: map[int]copymode.Line{}}
}

func (g *termGrid) Size() (int, int) { return g.sx, g.rows }

// RowText implements copymode.RowTexter from the text pass. A row whose
// text is empty but that holds grapheme clusters the text dropped (a space
// with a combining mark) isn't known: its cells decide. Nothing is known
// once the text pass has failed.
func (g *termGrid) RowText(y int) ([]byte, bool) {
	if y < 0 || y >= g.rows {
		return nil, true
	}
	if g.scan(); g.scanFailed {
		return nil, false
	}
	text := g.rowText(y)
	if len(text) == 0 && g.graphemes(y) {
		return nil, false
	}
	return text, true
}

// RowTail implements copymode.RowTexter: the blank cells that end row y,
// read from the end, so a row that wraps (it ends with a character)
// costs a cell or two.
func (g *termGrid) RowTail(y int) int {
	if y < 0 || y >= g.rows {
		return 0
	}
	n := 0
	for x := g.sx - 1; x >= 0; x-- {
		ref, err := g.term.GridRef(libghostty.Point{Tag: libghostty.PointTagScreen, X: uint16(x), Y: uint32(y)})
		if err != nil {
			break
		}
		if c := cellAt(ref); c.Width != 1 || c.Text != "" && c.Text != " " {
			break
		}
		n++
	}
	return n
}

// ASCIIRow implements copymode.ASCIIRower from the text pass: the row's
// text, when it is printable ASCII and the row has no grapheme clusters
// (whose cells the text can't be trusted for).
func (g *termGrid) ASCIIRow(y int) ([]byte, bool) {
	if y < 0 || y >= g.rows {
		return nil, false
	}
	if g.scan(); g.starts == nil || g.graphemes(y) {
		return nil, false
	}
	return g.simpleText(y)
}

// RowWrapped implements copymode.RowTexter.
func (g *termGrid) RowWrapped(y int) bool {
	if y < 0 || y >= g.rows {
		return false
	}
	if l, ok := g.cache[y]; ok {
		return l.Wrapped
	}
	g.touched++
	ref, err := g.term.GridRef(libghostty.Point{Tag: libghostty.PointTagScreen, Y: uint32(y)})
	if err != nil {
		return false
	}
	row, err := ref.Row()
	if err != nil {
		return false
	}
	w, _ := row.Wrap()
	return w
}

// graphemes reports whether row y has cells with grapheme clusters.
func (g *termGrid) graphemes(y int) bool {
	ref, err := g.term.GridRef(libghostty.Point{Tag: libghostty.PointTagScreen, Y: uint32(y)})
	if err != nil {
		return false
	}
	row, err := ref.Row()
	if err != nil {
		return false
	}
	has, _ := row.Grapheme()
	return has
}

// rowText returns row y's text from the scan.
func (g *termGrid) rowText(y int) []byte {
	if y < 0 || y >= len(g.starts) {
		return nil
	}
	return g.text[g.starts[y]:g.ends[y]]
}

// scan makes the text pass, once; if it fails, it isn't tried again. Rows
// past the text are blank: the formatter drops trailing blank lines.
func (g *termGrid) scan() {
	if g.starts != nil || g.scanFailed {
		return
	}
	g.scans++
	g.touched += g.rows
	text, err := formatScreen(g.term)
	if err != nil || len(text) > math.MaxInt32 {
		log.Printf("copy-mode: text pass failed, reading cells: %v (%d bytes)", err, len(text))
		g.scanFailed = true
		return
	}
	g.text = text
	g.starts, g.ends = make([]int32, g.rows), make([]int32, g.rows)
	pos := 0
	for y := range g.rows {
		end := len(text)
		if i := bytes.IndexByte(text[pos:], '\n'); i >= 0 {
			end = pos + i
		}
		g.starts[y], g.ends[y] = int32(pos), int32(end)
		pos = min(end+1, len(text))
	}
}

// maxCachedLines bounds the cache; past it, it starts over.
const maxCachedLines = 1024

func (g *termGrid) Line(y int) copymode.Line {
	if l, ok := g.cache[y]; ok {
		return l
	}
	if len(g.cache) >= maxCachedLines {
		clear(g.cache)
	}
	l := g.readLine(y)
	g.cache[y] = l
	return l
}

func (g *termGrid) readLine(y int) copymode.Line {
	var l copymode.Line
	if y < 0 || y >= g.rows {
		return l
	}
	g.touched++
	ref, err := g.term.GridRef(libghostty.Point{Tag: libghostty.PointTagScreen, Y: uint32(y)})
	if err != nil {
		return l
	}
	graphemes := false
	if row, err := ref.Row(); err == nil {
		l.Wrapped, _ = row.Wrap()
		graphemes, _ = row.Grapheme()
	}
	if g.read >= scanAfter {
		g.scan()
	}
	if g.starts != nil && !graphemes {
		// A wrapped row's text doesn't say whether its blank end is a
		// spacer (Cell.Spacer): its cells do.
		if text, ok := g.simpleText(y); ok && (!l.Wrapped || len(text) == g.sx) {
			l.Cells = make([]copymode.Cell, len(text))
			for i, b := range text {
				l.Cells[i] = copymode.Cell{Text: asciiCells[b], Width: 1}
			}
			return l
		}
	}
	g.read++
	l.Cells = make([]copymode.Cell, 0, g.sx)
	for x := range g.sx {
		ref, err := g.term.GridRef(libghostty.Point{Tag: libghostty.PointTagScreen, X: uint16(x), Y: uint32(y)})
		if err != nil {
			break
		}
		l.Cells = append(l.Cells, cellAt(ref))
	}
	return l
}

// simpleText returns row y's text if it is all printable ASCII, so each
// byte is one cell; a blank row is simple too.
func (g *termGrid) simpleText(y int) ([]byte, bool) {
	text := g.rowText(y)
	if len(text) > g.sx {
		return nil, false
	}
	for _, b := range text {
		if b < 0x20 || b > 0x7e {
			return nil, false
		}
	}
	return text, true
}

// asciiCells are the cell texts of the printable ASCII bytes.
var asciiCells = func() (t [256]string) {
	for b := 0x20; b <= 0x7e; b++ {
		t[b] = string(rune(b))
	}
	return
}()

func cellAt(ref *libghostty.GridRef) copymode.Cell {
	c := copymode.Cell{Width: 1}
	cell, err := ref.Cell()
	if err != nil {
		return c
	}
	switch w, _ := cell.Wide(); w {
	case libghostty.CellWideWide:
		c.Width = 2
	case libghostty.CellWideSpacerTail:
		return copymode.Cell{Width: 0}
	case libghostty.CellWideSpacerHead:
		c.Spacer = true
		return c
	}
	if has, _ := cell.HasText(); !has {
		return c
	}
	g, _ := ref.Graphemes()
	rs := make([]rune, len(g))
	for i, cp := range g {
		rs[i] = rune(cp)
	}
	c.Text = string(rs)
	return c
}

// countBudget is how long counting the matches may take before the count
// is partial, as tmux's WINDOW_COPY_SEARCH_ALL_TIMEOUT.
var countBudget = 200 * time.Millisecond

// Seams for tests: countMatches counts, on the count's goroutine, and
// countDelivered, if set, is called on the loop as each count arrives,
// whether it is shown or dropped.
var (
	countMatches = func(q *copymode.Query, ctx context.Context, t *copymode.Text, budget time.Duration) (int, bool) {
		return q.Count(ctx, t, budget)
	}
	countDelivered func()
)

// searchCommand runs a search command (copymode.Search.Do) and starts a
// new match count when the search is new.
func (m *copyMode) searchCommand(c *Client, cmd string, args []string, n int) error {
	m.c = c
	recount, err := m.search.Do(m.v, m.fullText, cmd, args, n)
	c.dirty = true
	if !m.search.Marking {
		m.stopCount()
		m.count = -1
	}
	if recount {
		m.startCount(c)
	}
	return err
}

// fullText returns the whole copy's text for searching, made on first
// use, giving up past deadline. Making it reads every row (the text pass,
// and each row's wrap flag), which decompresses the copy; the command's
// recompress compresses it again.
func (m *copyMode) fullText(deadline time.Time) (*copymode.Text, error) {
	if m.text == nil {
		start := time.Now()
		t, err := copymode.NewTextUntil(m.grid, 0, m.grid.rows, deadline)
		if err != nil {
			log.Printf("copy-mode %s: search text: %v after %v", m.block, err, time.Since(start))
			return nil, err
		}
		m.text = t
		log.Printf("copy-mode %s: search text of %d rows (%d bytes) in %v", m.block, m.grid.rows, m.text.Size(), time.Since(start))
	}
	return m.text, nil
}

// dropText drops the search text, after the copy changed or closed, and
// stops counting in it. The search itself is kept.
func (m *copyMode) dropText() {
	m.stopCount()
	m.text, m.viewText = nil, nil
}

// resizeRecountDelay is how long after the last resize the count is made
// again: a drag resizes many times, and each count needs the whole text.
const resizeRecountDelay = 100 * time.Millisecond

// recountLater makes the count again once resizing has settled; until
// then there is none, and the highlights use the text of the view.
func (m *copyMode) recountLater() {
	m.count = -1
	if m.c == nil || !m.search.Marking {
		return
	}
	m.recountTimer.Stop()
	m.recountTimer = m.c.after(resizeRecountDelay, func() {
		if !m.closed {
			m.recount()
			m.c.dirty = true
		}
	})
}

// recount makes the count again after the copy changed (refresh-now, a
// resize), as tmux does, if matches are highlighted.
func (m *copyMode) recount() {
	m.count = -1
	if !m.search.Marking || m.search.Query == nil || m.c == nil || m.closed {
		return
	}
	if _, err := m.fullText(time.Now().Add(copymode.SearchBudget)); err != nil {
		return
	}
	m.startCount(m.c)
}

// clearSearch removes the highlights and the count, as tmux's
// window_copy_clear_marks.
func (m *copyMode) clearSearch() {
	m.search.Clear()
	m.stopCount()
	m.count = -1
}

// startCount counts the matches of the current search off the loop and
// shows the count when done. The goroutine reads only the text, never
// the copy, and stops early when the count is no longer wanted (its
// context is cancelled). A count overtaken by a newer one, or arriving
// after the highlights cleared or the mode closed, is dropped when it
// arrives: nothing but the indicator depends on it.
func (m *copyMode) startCount(c *Client) {
	m.stopCount()
	m.count = -1
	q, t := m.search.Query, m.text
	if q == nil || t == nil {
		return
	}
	m.countGen++
	gen := m.countGen
	ctx, cancel := context.WithCancel(context.Background())
	m.countCancel = cancel
	budget := countBudget
	go func() {
		n, partial := countMatches(q, ctx, t, budget)
		c.post(func() {
			if countDelivered != nil {
				countDelivered()
			}
			if m.closed || gen != m.countGen || !m.search.Marking {
				return
			}
			m.count, m.partial = n, partial
			c.dirty = true
		})
	}()
}

// stopCount stops a count in progress; its result is dropped.
func (m *copyMode) stopCount() {
	m.countGen++
	if m.countCancel != nil {
		m.countCancel()
		m.countCancel = nil
	}
}

// searchStatus is what the position indicator adds for the search: the
// match count, or that the search timed out, following the default
// copy-mode-position-format in tmux 3.8's options-table.c.
func (m *copyMode) searchStatus() string {
	switch {
	case m.search.TimedOut:
		return " (timed out)"
	case m.count > 0 && m.partial:
		return " (" + strconv.Itoa(m.count) + "+ results)"
	case m.count > 0:
		return " (" + strconv.Itoa(m.count) + " results)"
	}
	return ""
}

// paint restyles the cells drawn for the view, with its top left at (x0,
// y0) of f: the search matches, then the selection over them, as tmux
// applies the selection's style last.
func (m *copyMode) paint(f *render.Frame, x0, y0 int) {
	m.paintMatches(f, x0, y0)
	m.paintSelection(f, x0, y0)
}

// paintSelection restyles the selected cells in view
// (copy-mode-selection-style). It is geometry only: it reads no rows.
func (m *copyMode) paintSelection(f *render.Frame, x0, y0 int) {
	r, ok := m.v.Selection()
	if !ok {
		return
	}
	for y := min(r.SY, r.EY); y <= max(r.SY, r.EY); y++ {
		for x := range m.grid.sx {
			if !r.Contains(x, y) {
				continue
			}
			if fx, fy := x0+x, y0+y; fx >= 0 && fy >= 0 && fx < f.W && fy < f.H {
				f.Cells[fy*f.W+fx].Style = styleSelection
			}
		}
	}
}

// highlightText is the text the highlights are made from: the whole
// copy's, or if there is none (making it ran out of time), just the rows
// in view, kept while the view stays.
func (m *copyMode) highlightText() *copymode.Text {
	if m.text != nil {
		return m.text
	}
	if m.viewText == nil || m.viewTop != m.v.Top() || m.viewGrid != m.grid {
		m.viewText = copymode.NewText(m.grid, m.v.Top(), m.v.Top()+m.grid.sy)
		m.viewTop, m.viewGrid = m.v.Top(), m.grid
	}
	return m.viewText
}

// copy sends what a copy command copied to the outer terminal's
// clipboard: the selection's text or, with no selection, the highlighted
// search match under the cursor, found in the view before the command
// (before saved), as tmux finds it before clearing. Nothing to copy sends
// nothing.
func (m *copyMode) copy(c *Client, r copymode.Result, before copymode.Saved) error {
	text := r.Text
	if r.AtCursor && m.search.Marking {
		after := m.v.Save()
		m.v.Restore(before)
		text = m.search.MatchAtCursor(m.v, m.highlightText())
		m.v.Restore(after)
	}
	return c.setClipboard("", text)
}

// copyArgs checks a copy command's arguments as tmux's command table
// does: the flags -C (don't set the clipboard; with no paste buffers,
// copy nothing) and -P (no paste buffer: there are none), then for
// copy-pipe a command and a prefix, for the others a prefix. The prefix
// names paste buffers, which trex doesn't have; the command is ignored
// and logged: the copy still goes to the clipboard.
func copyArgs(block, cmd string, args []string, pipe bool) (noClip bool, err error) {
	for len(args) > 0 && len(args[0]) > 1 && args[0][0] == '-' { // at most len(args) times
		if args[0] == "--" {
			args = args[1:]
			break
		}
		for _, f := range args[0][1:] {
			switch f {
			case 'C':
				noClip = true
			case 'P':
			default:
				return false, fmt.Errorf("send-keys: %s: unknown flag -%c", cmd, f)
			}
		}
		args = args[1:]
	}
	most := 1
	if pipe {
		most = 2
	}
	if len(args) > most {
		return false, fmt.Errorf("send-keys: %s: too many arguments", cmd)
	}
	if pipe && len(args) > 0 && args[0] != "" {
		log.Printf("copy-mode %s: %s: ignoring the command %q: trex copies to the clipboard only", block, cmd, args[0])
	}
	return noClip, nil
}

// paintMatches restyles the cells of the matches in view, drawn with the
// view's top left at (x0, y0) of f: the match under the cursor in
// copy-mode-current-match-style, the others in copy-mode-match-style.
func (m *copyMode) paintMatches(f *render.Frame, x0, y0 int) {
	if !m.search.Marking {
		return
	}
	marks, cur := m.search.Highlights(m.v, m.highlightText())
	for i, g := range marks {
		if g == 0 {
			continue
		}
		x, y := x0+i%m.grid.sx, y0+i/m.grid.sx
		if x < 0 || y < 0 || x >= f.W || y >= f.H {
			continue
		}
		st := styleMatch
		if i >= cur[0] && i <= cur[1] {
			st = styleCurrentMatch
		}
		f.Cells[y*f.W+x].Style = st
	}
}

// The mouse drag's auto-scroll: a step every dragRepeat while the pointer
// is beyond the pane's top or bottom edge (on the edge row, DragTo does as
// tmux, and no timer runs) (tmux's
// WINDOW_COPY_DRAG_REPEAT_TIME). dragAfter schedules a step, a seam so
// tests run the steps themselves.
var (
	dragRepeat = 50 * time.Millisecond
	dragAfter  = func(c *Client, d time.Duration, fn func()) *timer { return c.after(d, fn) }
)

// startDrag starts a mouse selection for the mouse event that ran x's
// command, a press or a drag of the gesture this pane owns, at the
// gesture's press, dragged to the pointer (window_copy_start_drag), and
// makes the mode the gesture's drag handler. It reports whether it did:
// without such an event, or once the gesture is over, it does nothing.
func (m *copyMode) startDrag(x *Ctx) bool {
	me := x.Mouse
	if m.closed || m.c == nil || me == nil || me.Kind != keys.MouseDown && me.Kind != keys.MouseDrag {
		return false
	}
	c := m.c
	press, ok := c.panePoint(m.block, me.DownX, me.DownY)
	at, ok2 := c.panePoint(m.block, me.X, me.Y)
	if !ok || !ok2 || !c.startDrag(&mouseDrag{block: m.block, button: me.Button, owner: m, update: m.dragUpdate, release: m.dragRelease}) {
		return false
	}
	off := m.pointerOff()
	m.dragOff, m.dragFixed = off, true
	edge := m.v.StartDrag(press.X, press.Y+off, at.X, m.dragRow(at))
	m.dragScroll(at.X, edge)
	m.recompress()
	c.dirty = true
	return true
}

// pointerOff is the first of the view's rows shown at the top of the
// pane's rect: the last frame's (drawOff), or before any frame has drawn
// the mode, what Draw would show, the rows around the cursor when the
// rect is smaller than the copy (as when another client holds the pane
// at a larger size).
func (m *copyMode) pointerOff() int {
	if m.drawn {
		return m.drawOff
	}
	r, ok := m.c.paneRect(m.block)
	if !ok || r.W >= m.grid.sx && r.H >= m.grid.sy {
		return 0
	}
	return max(0, m.v.Cursor().Y-m.v.Top()-(r.H-1))
}

// dragRow is the view's row under the pointer during a drag, with the
// rows shown held (dragOff). When the rect is smaller than the copy, a
// pointer beyond the rect is beyond the view only where the rows shown
// reach the view's edge; elsewhere it is on the rows shown's first or
// last row, since the rows shown don't move during the drag.
func (m *copyMode) dragRow(at PanePoint) int {
	off := m.dragOff
	r, ok := m.c.paneRect(m.block)
	if !ok || r.H >= m.grid.sy {
		return at.Y + off
	}
	switch {
	case at.Y < 0 && off > 0:
		return off
	case at.Y >= r.H && off+r.H < m.grid.sy:
		return off + r.H - 1
	}
	return at.Y + off
}

// dragUpdate takes a drag of the gesture (window_copy_drag_update).
func (m *copyMode) dragUpdate(me *mouseEvent) {
	if m.closed {
		return
	}
	at, ok := m.c.panePoint(m.block, me.X, me.Y)
	if !ok {
		return
	}
	edge := m.v.DragTo(at.X, m.dragRow(at))
	m.dragScroll(at.X, edge)
	m.recompress()
	m.c.dirty = true
}

// dragRelease ends the drag: the selection stays, frozen
// (window_copy_drag_release). me is nil when the gesture was abandoned.
func (m *copyMode) dragRelease(*mouseEvent) {
	m.dragTimer.Stop()
	m.dragTimer = nil
	m.dragFixed = false
	if m.closed {
		return
	}
	m.v.EndDrag()
	m.c.dirty = true
}

// dragScroll schedules the auto-scroll's next step toward edge (-1 the
// top, 1 the bottom) with the pointer at column x, or with edge 0 (the
// pointer back inside) stops it. A step that can't scroll further stops
// it; the next drag beyond the edge starts it again.
func (m *copyMode) dragScroll(x, edge int) {
	m.dragTimer.Stop()
	m.dragTimer = nil
	if edge == 0 {
		return
	}
	m.dragTimer = dragAfter(m.c, dragRepeat, func() {
		m.dragTimer = nil
		if m.closed || !m.v.Dragging {
			return
		}
		before := m.viewState()
		moved := m.v.DragScroll(x, edge)
		// The cursor and the selection may move even when the view can't
		// (at the end of the history, after a key moved the cursor).
		if m.viewState() != before {
			m.recompress()
			m.c.dirty = true
		}
		if moved {
			m.dragScroll(x, edge)
		}
	})
}
