// Package client is trex's attached-client loop: it mirrors one Rex session,
// draws its active window into the outer terminal, and forwards input.
//
// One goroutine (Run) owns all state. Network reads, stdin, and signals feed
// it through channels, like tmux's single libevent loop.
package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"golang.org/x/term"

	"github.com/RESPRiT/trex/internal/keys"
	"github.com/RESPRiT/trex/internal/layout"
	"github.com/RESPRiT/trex/internal/pane"
	"github.com/RESPRiT/trex/internal/render"
	"github.com/RESPRiT/trex/internal/rex"
)

// Options configure an attached client.
type Options struct {
	Prefix    string // trex's prefix key, like tmux's; "ctrl+b" by default
	Truecolor bool
}

type paneState struct {
	p      *pane.Pane
	stream *rex.Stream
	err    error
}

type opened struct {
	block  string
	p      *pane.Pane
	stream *rex.Stream
	err    error
}

type chunk struct {
	block string
	data  []byte
	err   error
}

type size struct{ w, h int }

// Client is an attached client.
type Client struct {
	opts    Options
	conn    *rex.Conn
	session string
	view    *rex.View

	in  *os.File
	out *os.File
	r   *render.Renderer
	pd  *render.PaneDrawer

	w, h    int
	lay     *layout.Result
	panes   map[string]*paneState
	opening map[string]bool
	sizes   map[string]size // sizes trex has requested
	claimed map[string]bool // blocks trex has claimed

	prefix   bool
	message  string
	msgUntil time.Time
	dirty    bool
	quit     error

	openedCh chan opened
	chunkCh  chan chunk
	inputCh  chan uv.Event
	viewCh   chan *rex.View
}

var errDetached = errors.New("detached")

// Attach attaches to session over conn and runs until detach. It takes over
// the terminal on in/out.
func Attach(conn *rex.Conn, session string, in, out *os.File, opts Options) error {
	if opts.Prefix == "" {
		opts.Prefix = "ctrl+b"
	}
	c := &Client{
		opts:     opts,
		conn:     conn,
		session:  session,
		in:       in,
		out:      out,
		panes:    map[string]*paneState{},
		opening:  map[string]bool{},
		sizes:    map[string]size{},
		claimed:  map[string]bool{},
		openedCh: make(chan opened, 16),
		chunkCh:  make(chan chunk, 256),
		inputCh:  make(chan uv.Event, 256),
		viewCh:   make(chan *rex.View, 4),
	}

	var att struct {
		ClientID string   `json:"client_id"`
		View     rex.View `json:"view"`
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := conn.Call(ctx, "session.attach", map[string]any{"session_id": session}, &att); err != nil {
		return err
	}
	if conn.ClientID == "" {
		conn.ClientID = att.ClientID
	}
	c.view = &att.View

	pd, err := render.NewPaneDrawer()
	if err != nil {
		return err
	}
	c.pd = pd
	defer pd.Close()

	state, err := term.MakeRaw(int(in.Fd()))
	if err != nil {
		return fmt.Errorf("raw mode: %w", err)
	}
	defer term.Restore(int(in.Fd()), state)

	c.r = render.New(out)
	c.r.Truecolor = opts.Truecolor
	if err := c.r.Enter(); err != nil {
		return err
	}
	defer c.r.Leave()

	err = c.run()
	c.cleanup()
	if errors.Is(err, errDetached) {
		return nil
	}
	return err
}

func (c *Client) cleanup() {
	for _, ps := range c.panes {
		if ps.stream != nil {
			ps.stream.Close()
		}
		if ps.p != nil {
			ps.p.Close()
		}
	}
}

func (c *Client) run() error {
	winch := make(chan os.Signal, 1)
	signal.Notify(winch, syscall.SIGWINCH)
	defer signal.Stop(winch)
	go c.readInput()

	c.resize()
	c.applyView()

	frame := time.NewTimer(time.Hour)
	frame.Stop()
	armed := false

	for c.quit == nil {
		if c.dirty && !armed {
			frame.Reset(8 * time.Millisecond)
			armed = true
		}
		select {
		case ev, ok := <-c.conn.Events:
			if !ok {
				return fmt.Errorf("lost connection to the Rex server: %v", c.conn.Err())
			}
			c.handleEvent(ev)
		case v := <-c.viewCh:
			if v.Revision >= c.view.Revision {
				c.view = v
				c.applyView()
			}
		case o := <-c.openedCh:
			c.handleOpened(o)
		case ch := <-c.chunkCh:
			c.handleChunk(ch)
		case ev := <-c.inputCh:
			c.handleInput(ev)
		case <-winch:
			c.resize()
			c.applyView()
		case err := <-c.conn.AsyncErrs:
			log.Printf("async: %v", err)
			c.flash(err.Error())
		case <-frame.C:
			armed = false
			c.dirty = false
			if err := c.draw(); err != nil {
				return err
			}
		}
	}
	return c.quit
}

func (c *Client) flash(msg string) {
	c.message = msg
	c.msgUntil = time.Now().Add(3 * time.Second)
	c.dirty = true
	time.AfterFunc(3100*time.Millisecond, func() {
		select {
		case c.inputCh <- nil: // wake the loop to clear the message
		default:
		}
	})
}

func (c *Client) resize() {
	w, h, err := term.GetSize(int(c.out.Fd()))
	if err != nil || w <= 0 || h <= 0 {
		w, h = 80, 24
	}
	c.w, c.h = w, h
	c.r.Invalidate()
	c.dirty = true
}

// ---- events from the server ----

func (c *Client) handleEvent(ev rex.Event) {
	if ev.Session != "" && ev.Session != c.session {
		return
	}
	switch ev.Type {
	case "session_view_changed":
		var p struct {
			Revision uint64 `json:"revision"`
		}
		if json.Unmarshal(ev.Payload, &p) == nil && p.Revision > c.view.Revision {
			c.fetchView()
		}
	case "session_destroyed":
		c.quit = fmt.Errorf("session %s was destroyed", c.view.Label)
	}
}

func (c *Client) fetchView() {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var v rex.View
		if err := c.conn.Call(ctx, "session.view", map[string]any{"session_id": c.session}, &v); err != nil {
			log.Printf("session.view: %v", err)
			return
		}
		c.viewCh <- &v
	}()
}

func (c *Client) activeWindow() *rex.Window {
	return c.view.Window(c.view.ActiveWindowID)
}

// applyView recomputes the layout, opens streams for newly visible panes,
// and claims and sizes them.
func (c *Client) applyView() {
	c.dirty = true
	win := c.activeWindow()
	if win == nil {
		c.lay = nil
		return
	}
	c.lay = layout.Compute(win, layout.Rect{X: 0, Y: 0, W: c.w, H: c.h - 1})

	owners := map[string]string{}
	for _, l := range win.Layers {
		for _, b := range l.Blocks {
			owners[b.BlockID] = b.Owner
		}
	}
	var claim []string
	for _, lp := range c.lay.Panes {
		id := lp.BlockID
		if _, ok := c.panes[id]; !ok && !c.opening[id] {
			c.open(id)
		}
		if !c.claimed[id] && owners[id] != c.conn.ClientID {
			claim = append(claim, id)
		}
	}
	if len(claim) > 0 {
		c.conn.Go("session.own_block", map[string]any{"session_id": c.session, "block_ids": claim, "mode": "take"})
		for _, id := range claim {
			c.claimed[id] = true
			delete(c.sizes, id) // send the size again now that we own it
		}
	}
	for _, lp := range c.lay.Panes {
		want := size{lp.Rect.W, lp.Rect.H}
		if c.sizes[lp.BlockID] == want {
			continue
		}
		c.sizes[lp.BlockID] = want
		c.conn.Go("com.superlogical.terminal.resize", map[string]any{
			"session_id": c.session,
			"block_id":   lp.BlockID,
			"args":       map[string]any{"columns": want.w, "rows": want.h},
		})
	}
}

// reclaim takes back the visible panes if another client has taken them,
// such as the Rex app. It runs when the user types in trex, so the panes
// follow whichever client was used last, like tmux's window-size latest.
func (c *Client) reclaim() {
	win := c.activeWindow()
	if win == nil {
		return
	}
	for _, l := range win.Layers {
		for _, b := range l.Blocks {
			if b.Owner != "" && b.Owner != c.conn.ClientID && c.claimed[b.BlockID] {
				delete(c.claimed, b.BlockID)
			}
		}
	}
	c.applyView()
}

func (c *Client) open(block string) {
	c.opening[block] = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		s, err := c.conn.OpenTerminal(ctx, c.session, block)
		if err != nil {
			c.openedCh <- opened{block: block, err: err}
			return
		}
		p, err := pane.New(block, s.Nonce)
		if err != nil {
			s.Close()
			c.openedCh <- opened{block: block, err: err}
			return
		}
		c.openedCh <- opened{block: block, p: p, stream: s}
		for {
			data, err := s.Read(context.Background())
			c.chunkCh <- chunk{block: block, data: data, err: err}
			if err != nil {
				return
			}
		}
	}()
}

func (c *Client) handleOpened(o opened) {
	delete(c.opening, o.block)
	if o.err != nil {
		log.Printf("open %s: %v", o.block, o.err)
		c.panes[o.block] = &paneState{err: o.err}
		c.dirty = true
		return
	}
	c.panes[o.block] = &paneState{p: o.p, stream: o.stream}
}

func (c *Client) handleChunk(ch chunk) {
	ps := c.panes[ch.block]
	if ps == nil || ps.p == nil {
		return
	}
	if ch.err != nil {
		log.Printf("stream %s ended: %v", ch.block, ch.err)
		ps.p.Close()
		delete(c.panes, ch.block)
		c.dirty = true
		return
	}
	if err := ps.p.Feed(ch.data); err != nil {
		log.Printf("feed %s: %v", ch.block, err)
		ps.err = err
	}
	c.dirty = true
}

// ---- drawing ----

var (
	styleBorder       = render.Style{Fg: render.Color{Kind: render.ColorPalette, V: 8}}
	styleBorderActive = render.Style{Fg: render.Color{Kind: render.ColorPalette, V: 2}}
	styleStatus       = render.Style{Fg: render.Color{Kind: render.ColorPalette, V: 0}, Bg: render.Color{Kind: render.ColorPalette, V: 2}}
	styleStatusActive = render.Style{Fg: render.Color{Kind: render.ColorPalette, V: 0}, Bg: render.Color{Kind: render.ColorPalette, V: 2}, Attrs: render.AttrBold}
	styleMessage      = render.Style{Fg: render.Color{Kind: render.ColorPalette, V: 0}, Bg: render.Color{Kind: render.ColorPalette, V: 3}}
	styleDim          = render.Style{Attrs: render.AttrFaint}
)

func (c *Client) draw() error {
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
			switch {
			case ps == nil || (ps.p == nil && ps.err == nil) || (ps.p != nil && !ps.p.Ready()):
				f.Text(r.X, r.Y, "connecting…", styleDim)
			case ps.err != nil:
				f.Text(r.X, r.Y, "error: "+ps.err.Error(), styleDim)
			default:
				if err := ps.p.Render.Update(ps.p.Term); err != nil {
					return err
				}
				cur, err := c.pd.Draw(f, ps.p.Render, r.X, r.Y, r.W, r.H, focused)
				if err != nil {
					return err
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
	c.drawStatus(f)
	if c.prefix {
		cursor.Visible = false
	}
	f.Cursor = cursor
	return c.r.Draw(f)
}

func (c *Client) drawStatus(f *render.Frame) {
	y := c.h - 1
	f.Fill(0, y, c.w, 1, render.Cell{Text: " ", Width: 1, Style: styleStatus})
	x := f.Text(0, y, "["+c.view.Label+"] ", styleStatus)
	for i, w := range c.view.Windows {
		label := w.Label
		if label == "" {
			label = windowName(&w)
		}
		s := strconv.Itoa(i) + ":" + label
		st := styleStatus
		if w.WindowID == c.view.ActiveWindowID {
			s += "*"
			st = styleStatusActive
		}
		x = f.Text(x, y, s+" ", st)
	}
	right := ""
	st := styleStatus
	if c.message != "" && time.Now().Before(c.msgUntil) {
		right, st = " "+c.message+" ", styleMessage
	} else if c.prefix {
		right = " " + c.opts.Prefix + " "
		st = styleMessage
	}
	if right != "" {
		f.Text(max(c.w-len([]rune(right)), x), y, right, st)
	}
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

// ---- input ----

func (c *Client) readInput() {
	var dec uv.EventDecoder
	buf := make([]byte, 4096)
	var pending []byte
	for {
		n, err := c.in.Read(buf)
		if err != nil {
			if err != io.EOF {
				log.Printf("stdin: %v", err)
			}
			c.inputCh <- uv.KeyPressEvent{Code: -1}
			return
		}
		pending = append(pending, buf[:n]...)
		for len(pending) > 0 {
			k, ev := dec.Decode(pending)
			if k == 0 {
				break
			}
			pending = pending[k:]
			if multi, ok := ev.(uv.MultiEvent); ok {
				for _, e := range multi {
					c.inputCh <- e
				}
			} else if ev != nil {
				c.inputCh <- ev
			}
		}
		pending = nil
	}
}

func (c *Client) handleInput(ev uv.Event) {
	if ev == nil {
		c.dirty = true // timer wake-up, e.g. to clear a message
		return
	}
	switch e := ev.(type) {
	case uv.KeyPressEvent:
		if e.Code == -1 {
			c.quit = errDetached
			return
		}
		c.handleKey(uv.Key(e))
	case uv.PasteEvent:
		if win := c.activeWindow(); win != nil && win.FocusedBlockID != "" {
			c.conn.Go("block.event", map[string]any{
				"session_id": c.session,
				"block_id":   win.FocusedBlockID,
				"event":      map[string]any{"type": "paste", "payload": map[string]string{"text": e.Content}},
			})
		}
	}
}

func (c *Client) handleKey(k uv.Key) {
	name := k.String()
	if c.prefix {
		c.prefix = false
		c.dirty = true
		if name == c.opts.Prefix {
			c.sendKey(k) // prefix twice sends it through
			return
		}
		c.command(k)
		return
	}
	if name == c.opts.Prefix {
		c.prefix = true
		c.dirty = true
		return
	}
	c.reclaim()
	c.sendKey(k)
}

func (c *Client) sendKey(k uv.Key) {
	ev, ok := keys.Translate(k, "press")
	if !ok {
		log.Printf("untranslatable key %q", k.String())
		return
	}
	c.conn.Go("client.key", map[string]any{"session_id": c.session, "key": ev})
}

// command runs a prefix command, with tmux's default keys.
func (c *Client) command(k uv.Key) {
	win := c.activeWindow()
	focused := ""
	if win != nil {
		focused = win.FocusedBlockID
	}
	shell := map[string]any{"block": map[string]any{"flavor": "com.superlogical.terminal.shell"}}
	sid := c.session
	switch name := k.String(); name {
	case "d":
		c.quit = errDetached
	case "c":
		c.conn.Go("session.new_window", map[string]any{"session_id": sid, "layout": shell})
	case "n":
		c.conn.Go("session.focus_next_window", map[string]any{"session_id": sid})
	case "p":
		c.conn.Go("session.focus_previous_window", map[string]any{"session_id": sid})
	case "o":
		c.conn.Go("session.focus_next_pane", map[string]any{"session_id": sid})
	case "%", "\"":
		if focused == "" {
			return
		}
		dir := "horizontal"
		if name == "\"" {
			dir = "vertical"
		}
		c.conn.Go("session.new_split", map[string]any{
			"session_id": sid, "anchor_id": focused, "direction": dir, "side": "after", "layout": shell, "focus": true,
		})
	case "up", "down", "left", "right":
		c.conn.Go("session.focus_direction", map[string]any{"session_id": sid, "direction": name, "wrap": true})
	case "z":
		if focused != "" {
			c.conn.Go("session.zoom_block", map[string]any{"session_id": sid, "block_id": focused, "zoom": win.TiledZoomedBlockID == ""})
		}
	case "x":
		if focused != "" {
			c.conn.Go("block.close", map[string]any{"session_id": sid, "block_id": focused, "undoable": true})
		}
	case "r":
		c.r.Invalidate()
		c.dirty = true
	default:
		if len(name) == 1 && name[0] >= '0' && name[0] <= '9' {
			i := int(name[0] - '0')
			if i < len(c.view.Windows) {
				c.conn.Go("session.focus_window", map[string]any{"session_id": sid, "window_id": c.view.Windows[i].WindowID})
			}
			return
		}
		c.flash("unknown command: " + name)
	}
}
