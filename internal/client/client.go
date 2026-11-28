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
	"log"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"golang.org/x/term"

	"github.com/RESPRiT/trex/internal/command"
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

// opened goes on an unbuffered channel. A stream's reader sends it before
// its first chunk, so the send completes only when the loop receives it, and
// the loop registers the pane (handleOpened) before it can select that chunk
// or a RestartError, which handleChunk would otherwise drop.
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

// sessionState is the attached session as trex mirrors it. Client embeds
// it by pointer so its fields read as the client's; replacing it (to
// switch sessions) makes pending requests and suspended commands stale.
type sessionState struct {
	session string
	view    *rex.View
	lay     *layout.Result
	panes   map[string]*paneState
	opening map[string]bool
	sizes   map[string]size // sizes trex has requested
	claimed map[string]bool // blocks trex has claimed
	// paneModes are by block ID, apart from paneState, so a mode outlives
	// its block's stream being replaced.
	paneModes map[string]PaneMode
}

func newSessionState(session string, view *rex.View) *sessionState {
	return &sessionState{
		session:   session,
		view:      view,
		panes:     map[string]*paneState{},
		opening:   map[string]bool{},
		sizes:     map[string]size{},
		claimed:   map[string]bool{},
		paneModes: map[string]PaneMode{},
	}
}

// screen is the outer terminal as the loop draws to it.
type screen interface {
	Draw(f *render.Frame) error
	Invalidate()
}

// Client is an attached client.
type Client struct {
	*sessionState

	opts Options
	// conn is used only by Attach, run's Events and AsyncErrs arms,
	// setConn, and open; everything else goes through call and clientID.
	conn     *rex.Conn
	call     caller
	clientID string

	in  *os.File
	out *os.File
	r   screen
	pd  *render.PaneDrawer

	w, h int

	prefix     uv.Key // parsed from Options.Prefix
	prefixName string // keys.Name(prefix)
	tables     *command.Tables
	table      string // the key table for the next key: "root", or "prefix" after the prefix
	overlay    Overlay

	message  string
	msgUntil time.Time
	msgTimer *timer
	dirty    bool
	quit     error

	postMu sync.Mutex
	posted []func()
	wake   chan struct{}

	openedCh chan opened
	chunkCh  chan chunk
	inputCh  chan uv.Event
}

var errDetached = errors.New("detached")

// newClient returns a client with no session, connection, or terminal.
func newClient(opts Options) (*Client, error) {
	if opts.Prefix == "" {
		opts.Prefix = "ctrl+b"
	}
	prefix, err := keys.Parse(opts.Prefix)
	if err != nil {
		return nil, fmt.Errorf("prefix: %w", err)
	}
	tables, err := defaultTables(opts.Prefix)
	if err != nil {
		return nil, err
	}
	c := &Client{
		opts:       opts,
		prefix:     prefix,
		prefixName: keys.Name(prefix),
		tables:     tables,
		table:      "root",
		wake:       make(chan struct{}, 1),
		openedCh:   make(chan opened), // must stay unbuffered: see opened
		chunkCh:    make(chan chunk, 256),
		inputCh:    make(chan uv.Event, 256),
	}
	c.setConn(nil)
	return c, nil
}

// Attach attaches to session over conn and runs until detach. It takes over
// the terminal on in/out.
func Attach(conn *rex.Conn, session string, in, out *os.File, opts Options) error {
	c, err := newClient(opts)
	if err != nil {
		return err
	}
	c.in, c.out = in, out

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
	c.setConn(conn)
	c.setSession(newSessionState(session, &att.View))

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

	r := render.New(out)
	r.Truecolor = opts.Truecolor
	if err := r.Enter(); err != nil {
		return err
	}
	defer r.Leave()
	c.r = r

	err = c.run()
	c.cleanup()
	if errors.Is(err, errDetached) {
		return nil
	}
	return err
}

// cleanup closes the overlay and everything the session holds, once,
// whichever way the loop ended.
func (c *Client) cleanup() {
	c.clearOverlay(c.overlay)
	if c.sessionState != nil {
		closeSession(c.sessionState)
	}
}

// setSession installs s, closing the state it replaces: its pane modes,
// streams, and panes.
func (c *Client) setSession(s *sessionState) {
	old := c.sessionState
	if s == old {
		return
	}
	c.sessionState = s
	c.dirty = true
	if old != nil {
		closeSession(old)
	}
}

// closeSession closes s's pane modes, streams, and panes, removing each as
// it goes so nothing is closed twice. It collects the modes first so a
// Close that changes the map can't upset the walk.
func closeSession(s *sessionState) {
	var blocks []string
	for block := range s.paneModes {
		blocks = append(blocks, block)
	}
	for _, block := range blocks {
		if m := s.paneModes[block]; m != nil {
			delete(s.paneModes, block)
			m.Close()
		}
	}
	for id, ps := range s.panes {
		delete(s.panes, id)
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
		case <-c.wake:
			c.runPosted()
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

// flash shows msg in the status line for three seconds.
func (c *Client) flash(msg string) {
	c.message = msg
	c.msgUntil = time.Now().Add(3 * time.Second)
	c.dirty = true
	c.msgTimer.Stop()
	c.msgTimer = c.after(3100*time.Millisecond, func() { c.dirty = true })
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
	request(c, "session.view", map[string]any{"session_id": c.session}, func(v rex.View, err error) {
		if err != nil {
			log.Printf("session.view: %v", err)
			return
		}
		if v.Revision >= c.view.Revision {
			c.view = &v
			c.applyView()
		}
	})
}

func (c *Client) activeWindow() *rex.Window {
	return c.view.Window(c.view.ActiveWindowID)
}

// applyView recomputes the layout, opens streams for newly visible panes,
// and claims and sizes them.
func (c *Client) applyView() {
	c.dirty = true
	c.closeGoneModes()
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
		if !c.claimed[id] && owners[id] != c.clientID {
			claim = append(claim, id)
		}
	}
	if len(claim) > 0 {
		c.call.Go("session.own_block", map[string]any{"session_id": c.session, "block_ids": claim, "mode": "take"})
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
		c.call.Go("com.superlogical.terminal.resize", map[string]any{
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
			if b.Owner != "" && b.Owner != c.clientID && c.claimed[b.BlockID] {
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
			if _, restart := err.(*rex.RestartError); err != nil && !restart {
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
	if rs, ok := ch.err.(*rex.RestartError); ok {
		// The stream started over with a new snapshot: rebuild the pane.
		log.Printf("stream %s: %v", ch.block, rs)
		ps.p.Close()
		c.dirty = true
		if ps.p, ps.err = pane.New(ch.block, rs.Nonce); ps.err != nil {
			log.Printf("open %s: %v", ch.block, ps.err)
			ps.stream.Close()
			c.panes[ch.block] = &paneState{err: ps.err}
		}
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
