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
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	uv "github.com/charmbracelet/ultraviolet"
	"golang.org/x/term"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/keys"
	"github.com/RESPRiT/trex/internal/layout"
	"github.com/RESPRiT/trex/internal/lineedit"
	"github.com/RESPRiT/trex/internal/pane"
	"github.com/RESPRiT/trex/internal/render"
	"github.com/RESPRiT/trex/internal/rex"
)

// Options configure an attached client.
type Options struct {
	Prefix    string // trex's prefix key, like tmux's; "ctrl+b" by default
	Truecolor bool
	// SignalStatus is the exit status for a stop signal, for when trex
	// can't end in time after one and exits by itself (stopDeadline).
	// If nil, that exit status is 1.
	SignalStatus func(os.Signal) int
}

// paneState is a block's mirror and its data stream. Every stream is
// either in its block's paneState or closed. A paneState with no stream
// failed for good (err says why) or is a placeholder; reattach clears
// them so the block gets another try.
type paneState struct {
	p      *pane.Pane
	stream stream
	gen    uint64 // the connection generation (Client.gen) the stream was opened on
	err    error
	// upSince is when the stream was installed, for paneFailed.
	upSince time.Time
}

// opened goes on an unbuffered channel. A stream's reader sends it before
// its first chunk, so the send completes only when the loop receives it, and
// the loop registers the pane (handleOpened) before it can select that chunk
// or a RestartError, which handleChunk would otherwise drop. gen and sess
// say what the open was for, so a late one can be told apart.
type opened struct {
	block  string
	p      *pane.Pane
	stream stream
	err    error
	gen    uint64
	sess   *sessionState
}

// chunk is what a stream's reader read. It applies only to the paneState
// that holds stream.
type chunk struct {
	block  string
	stream stream
	data   []byte
	err    error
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
	// retry paces reopening blocks whose streams failed (see paneFailed).
	retry map[string]*paneRetry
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
		retry:     map[string]*paneRetry{},
		paneModes: map[string]PaneMode{},
	}
}

// screen is the outer terminal as the loop draws to it. Send writes an
// out-of-band sequence (render.Renderer.Send), on the loop only.
type screen interface {
	Draw(f *render.Frame) error
	Invalidate()
	Send(seq []byte) error
}

// Client is an attached client.
type Client struct {
	*sessionState

	opts Options
	// link is the connection to the server (never nil), and clientID the
	// client ID the server gave it. setLink sets them, gen, and the
	// connection's channels that loop selects on (nil while there is
	// none). gen counts installs, so work started on an older connection
	// can tell.
	link      link
	clientID  string
	gen       uint64
	events    <-chan rex.Event
	asyncErrs <-chan error
	rc        reconnState
	attemptCh chan attempt // unbuffered: see redial

	// ctx is canceled when loop returns: the one way everything off the
	// loop learns to stop. A goroutine that can't hand over what it holds
	// (a stream, a pane, a connection) closes it itself.
	ctx    context.Context
	cancel context.CancelFunc

	in  io.Reader // stdin, read by readInput
	out *os.File
	r   screen
	pd  *render.PaneDrawer

	w, h int

	prefix     uv.Key // parsed from Options.Prefix
	prefixName string // keys.Name(prefix)
	tables     *command.Tables
	table      string // the key table for the next key: "root", or "prefix" after the prefix
	overlay    Overlay
	history    promptHistories // the prompt's, by type (prompt.go)

	message  string
	msgUntil time.Time
	msgTimer *timer
	dirty    bool
	quit     error
	// goodbye are the streams cleanup took, for leave to close.
	goodbye []stream

	postMu sync.Mutex
	posted []func()
	wake   chan struct{}

	openedCh chan opened
	chunkCh  chan chunk
	inputCh  chan uv.Event
}

var errDetached = errors.New("detached")

// ErrExited is what Attach returns when the session ended under the
// client: it was destroyed while attached, or was gone when the client
// reconnected. Attach has restored the terminal and left the connection,
// as on a detach; the caller says "[exited]", as tmux does when its last
// window closes.
var ErrExited = errors.New("session ended")

// SignalError is what Attach returns when a stop signal (SIGHUP,
// SIGTERM, or SIGINT; see stopWatch) ended the client. It ends the client
// the way a detach does, so Attach has cleaned up, restored the terminal
// and left the connection; the caller decides what to say and its exit
// status.
type SignalError struct {
	Signal os.Signal
}

func (e *SignalError) Error() string { return "ended by signal: " + e.Signal.String() }

// terminal is the outer terminal as Attach sets it up: a
// *render.Renderer, or a test's fake.
type terminal interface {
	screen
	Enter() error
	Leave() error
}

// sigOS is what the client uses of os/signal.
type sigOS struct {
	Ignored func(os.Signal) bool
	Notify  func(chan<- os.Signal, ...os.Signal)
	Reset   func(...os.Signal)
	Stop    func(chan<- os.Signal)
}

// Seams for tests, which have no terminal and send no real signals.
var (
	makeRaw     = term.MakeRaw
	restoreTerm = term.Restore
	newTerminal = func(out *os.File, truecolor bool) terminal {
		r := render.New(out)
		r.Truecolor = truecolor
		return r
	}
	inputOf     = func(in *os.File) io.Reader { return in }
	exitProcess = os.Exit
	signals     = sigOS{signal.Ignored, signal.Notify, signal.Reset, signal.Stop}
)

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
		attemptCh:  make(chan attempt),
	}
	c.ctx, c.cancel = context.WithCancel(context.Background())
	c.setLink(nil, "")
	return c, nil
}

// Attach attaches to session over conn and runs until detach. It takes over
// the terminal on in/out. If conn drops, it reconnects and attaches again,
// showing "reconnecting…" meanwhile. It returns nil on detach, ErrExited
// if the session ended, a *SignalError if SIGHUP, SIGTERM or SIGINT ended
// it, and otherwise the error that ended it.
//
// Once session.attach on conn has succeeded, Attach owns conn, and the
// caller must not close it: on every return after that, Attach has
// restored the terminal and then left the connection it ended on (conn
// or a successor) with a close frame, waiting at most leaveTimeout for
// the server (see leave). If it returns an error before that, conn is the
// caller's to close.
//
// From the start, SIGHUP, SIGTERM and SIGINT end the client (see
// stopWatch): if it hasn't returned stopDeadline after one, Attach
// restores the terminal's mode (only the mode) and exits the process
// with opts.SignalStatus, without leaving the connection. After the
// first, a SIGTERM or SIGINT takes its default action, while a further
// SIGHUP is swallowed. The first one removes every handler in the
// process for SIGTERM and SIGINT (signal.Reset).
func Attach(conn *rex.Conn, session string, in, out *os.File, opts Options) error {
	if conn == nil {
		return attach(nil, "", session, in, out, opts)
	}
	return attach(rexLink{conn}, conn.ClientID, session, in, out, opts)
}

// attach is Attach over a link; clientID is the welcome's, if any.
func attach(l link, clientID, session string, in, out *os.File, opts Options) (err error) {
	// Logged as well as returned: the caller says it on stderr, which may
	// be the terminal that went away.
	defer func() {
		if se := (*SignalError)(nil); err != nil && !errors.Is(err, ErrExited) && !errors.As(err, &se) {
			log.Printf("attach: %v", err)
		}
	}()
	c, err := newClient(opts)
	if err != nil {
		return err
	}
	c.in, c.out = inputOf(in), out
	// Before session.attach, so that no signal after it succeeds can end
	// trex without leaving: one during it waits for the loop (or for
	// stopDeadline, if the server doesn't answer). Stopped last: after
	// leave.
	w := watchStop(opts.SignalStatus)
	defer w.unwatch()

	var att struct {
		ClientID string   `json:"client_id"`
		View     rex.View `json:"view"`
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := l.Call(ctx, "session.attach", map[string]any{"session_id": session}, &att); err != nil {
		return err
	}
	if att.ClientID != "" {
		clientID = att.ClientID
	}
	c.setLink(l, clientID)
	c.rc.last, c.rc.upSince = c.link, time.Now()
	// Deferred before the terminal's restore, so it runs after it: the
	// terminal never waits on the server.
	defer c.leave()
	c.setSession(newSessionState(session, &att.View))

	pd, err := render.NewPaneDrawer()
	if err != nil {
		return err
	}
	c.pd = pd
	defer pd.Close()

	fd := int(in.Fd())
	state, err := w.makeRaw(fd)
	if err != nil {
		return fmt.Errorf("raw mode: %w", err)
	}
	defer restoreTerm(fd, state)

	t := newTerminal(out, opts.Truecolor)
	if err := t.Enter(); err != nil {
		return err
	}
	defer t.Leave()
	c.r = t

	// A stop signal during setup waits in w.C for the loop.
	return c.finish(c.run(w.C))
}

// finish is what Attach does when the loop has returned err, before its
// defers restore the terminal and leave: it cleans up, and returns what
// Attach returns. It closes nothing that waits on the server: leave
// closes the streams, after the terminal is restored.
func (c *Client) finish(err error) error {
	c.cleanup()
	return outcome(err)
}

// outcome is what Attach returns for the error the loop ended with: nil
// for a detach, or the error (ErrExited when the session ended, a
// *SignalError for a stop signal).
func outcome(err error) error {
	if errors.Is(err, errDetached) {
		return nil
	}
	return err
}

// cleanup closes the overlay and everything the session holds, once,
// whichever way the loop ended. The streams it only takes out of the
// session, for leave to close (a stream's close waits on the server), and
// the connection is left by leave.
func (c *Client) cleanup() {
	c.clearOverlay(c.overlay)
	if c.sessionState != nil {
		for _, ps := range c.panes {
			if ps.stream != nil {
				c.goodbye = append(c.goodbye, ps.stream)
				ps.stream = nil
			}
		}
		closeSession(c.sessionState)
	}
}

// leave says goodbye to the server: it closes the streams cleanup took
// (all at once) with a normal close, which ends each on the server, and
// then the connection with a close frame, so that the server ends the
// client at once. It waits at most leaveTimeout in all for the server to
// answer, so that a wedged server can't hold up exit: what hasn't closed
// by then is abandoned. The connection's close starts once every stream
// has closed, or after streamGrace if some haven't, so that a healthy
// server ends the streams before the client.
//
// Two things it can't do. If the client is down (detached while
// reconnecting), there is no connection to close, so the server keeps the
// client attached until its grace period ends, up to 60 seconds. And if
// an attempt is out, the attempt closes its own connection once the loop
// has stopped; leave waits for that within the same leaveTimeout, so a
// close past it may be cut short by the process exiting.
func (c *Client) leave() {
	t := time.NewTimer(leaveTimeout)
	defer t.Stop()
	streams := closeStreams(c.goodbye)
	c.goodbye = nil
	grace := time.NewTimer(streamGrace)
	defer grace.Stop()
	select {
	case <-streams:
	case <-grace.C:
	}
	if c.rc.attempting {
		select {
		case <-c.rc.attemptDone:
		case <-t.C:
			return
		}
	}
	l := c.link
	c.setLink(nil, "")
	done := make(chan struct{})
	go func() {
		l.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-t.C:
	}
}

// closeStreams closes ss concurrently, off the caller's goroutine, and
// returns a channel closed once every Close has returned.
func closeStreams(ss []stream) <-chan struct{} {
	done := make(chan struct{})
	var wg sync.WaitGroup
	for _, s := range ss {
		wg.Go(func() { s.Close() })
	}
	go func() {
		wg.Wait()
		close(done)
	}()
	return done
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
	closeModes(s)
	closePanes(s)
}

// closeModes closes s's pane modes.
func closeModes(s *sessionState) {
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
}

// closePanes closes s's streams and panes, leaving its pane modes.
func closePanes(s *sessionState) {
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

// run sets up and runs the loop; stop delivers stop signals.
func (c *Client) run(stop <-chan os.Signal) error {
	winch := make(chan os.Signal, 1)
	signals.Notify(winch, syscall.SIGWINCH)
	defer signals.Stop(winch)
	go c.readInput()

	c.resize()
	c.applyView()
	return c.loop(winch, stop)
}

// loop runs the client until it quits. When it returns, everything off the
// loop is told to stop (stopReconnect); cleanup then closes what the
// client holds. winch delivers SIGWINCH, and stop the stop signals, which
// quit like a detach does, in any state.
func (c *Client) loop(winch, stop <-chan os.Signal) error {
	defer c.stopReconnect()
	frame := time.NewTimer(time.Hour)
	frame.Stop()
	armed := false

	for c.quit == nil {
		if c.dirty && !armed {
			frame.Reset(8 * time.Millisecond)
			armed = true
		}
		select {
		case ev, ok := <-c.events:
			if !ok {
				c.connLost(c.link.Err())
				break
			}
			c.handleEvent(ev)
		case a := <-c.attemptCh:
			c.handleAttempt(a)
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
			c.retryFailed()
			c.applyView()
		case sig := <-stop:
			log.Printf("%v: leaving", sig)
			c.quit = &SignalError{Signal: sig}
		case err := <-c.asyncErrs:
			c.handleAsyncErr(err)
		case <-frame.C:
			armed = false
			c.dirty = false
			if err := c.draw(); err != nil {
				if !terminalGone(err) {
					return err
				}
				// As for EOF on stdin: the outer terminal hung up.
				log.Printf("draw: %v: detaching", err)
				c.quit = errDetached
			}
		}
	}
	return c.quit
}

// flashErr shows a command's error in the status line, except errNoConn,
// which a command gets while down: the status line says "reconnecting…",
// and a message would hide that.
func (c *Client) flashErr(err error) {
	if errors.Is(err, errNoConn) {
		log.Printf("%v", err)
		return
	}
	c.flash(err.Error())
}

// handleAsyncErr shows the server's refusal of a call made with Go.
// Calls the connection lost don't come here: connLost counts them.
//
// While the session has no windows (the server keeps a session whose
// last window closed), the server refuses the focus and navigation calls
// with conflict ("the session has no windows"): those refusals show as
// one short hint instead (msgNoWindows). Every other refusal shows as
// the server put it, including a conflict for session.new_window, which
// means a limit was reached.
func (c *Client) handleAsyncErr(err error) {
	var ce *rex.CallError
	var apiErr *rex.APIError
	if len(c.view.Windows) == 0 && errors.As(err, &ce) && noWindowMethods[ce.Method] &&
		errors.As(err, &apiErr) && apiErr.Code == "conflict" {
		log.Printf("async: %v", err) // flash logs only the hint
		c.flash(c.msgNoWindows())
		return
	}
	c.flash(err.Error())
}

// noWindowMethods are the calls trex sends that the server refuses with
// conflict when the session has no windows (llms.txt, each method's
// notes).
var noWindowMethods = map[string]bool{
	"session.focus_direction":       true,
	"session.focus_next_pane":       true,
	"session.focus_previous_pane":   true,
	"session.focus_next_window":     true,
	"session.focus_previous_window": true,
}

// msgNoWindows tells the user the session has no windows, and how to
// make one: the prefix key bound to new-window, if there is one.
func (c *Client) msgNoWindows() string {
	if t := c.tables.Find("prefix"); t != nil {
		for _, b := range t.List() {
			if len(b.Cmds) == 1 && b.Cmds[0].Spec.Name == "new-window" {
				return "no windows: " + c.opts.Prefix + " " + b.Key + " creates one"
			}
		}
	}
	return "no windows: new-window creates one"
}

// quietMethods are the methods trex sends for keys, pastes, sizes, and
// claims: when the connection loses one, nobody is told. Any other lost
// call was a user's command, and reattach says once that a command may
// not have run.
var quietMethods = map[string]bool{
	"client.key":                       true,
	"block.event":                      true,
	"com.superlogical.terminal.resize": true,
	"session.own_block":                true,
}

// messageTime is how long a message shows unless a key clears it first.
// tmux's display-time defaults to 750 ms; trex keeps its messages longer.
const messageTime = 3 * time.Second

// maxMessage is the most runes of a message flash keeps, once printable:
// more than any status row shows, and a bound on the work of drawing it.
const maxMessage = 512

// flash shows msg in the status line for messageTime, or until a key is
// pressed, and logs it, since a message too long for the row is cut.
func (c *Client) flash(msg string) {
	c.message = capMessage(msg)
	log.Printf("message: %q", c.message)
	c.msgUntil = time.Now().Add(messageTime)
	c.dirty = true
	c.msgTimer.Stop()
	c.msgTimer = c.after(messageTime+100*time.Millisecond, func() { c.dirty = true })
}

// capMessage is msg with each control character shown as ^X, cut on a
// character boundary to at most maxMessage runes. It splits no more of
// msg into characters than it keeps.
func capMessage(msg string) string {
	var b strings.Builder
	n := 0
	for ch := range lineedit.Chars(msg) {
		p := lineedit.Picture(ch)
		if n += utf8.RuneCountInString(p); n > maxMessage {
			break
		}
		b.WriteString(p)
	}
	return b.String()
}

// clearMessage clears a showing message when input that clears it, as in
// tmux, arrives: a key press or a paste. (A mouse event belongs here too
// once trex reads the mouse.) The input is then handled as usual.
func (c *Client) clearMessage(ev uv.Event) {
	switch ev.(type) {
	case uv.KeyPressEvent, uv.PasteEvent:
		if c.message != "" {
			c.message = ""
			c.dirty = true
		}
	}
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
		var p struct {
			SessionID string `json:"session_id"`
		}
		if json.Unmarshal(ev.Payload, &p) == nil && p.SessionID == c.session {
			c.sessionGone()
		}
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
			c.retryFailed()
			c.applyView()
		}
	})
}

func (c *Client) activeWindow() *rex.Window {
	return c.view.Window(c.view.ActiveWindowID)
}

// applyView recomputes the layout, opens streams for newly visible panes,
// and claims and sizes them. It claims only a visible block trex has
// never claimed and doesn't own: one the view says trex owns is marked
// claimed, so that once another client takes it, only a typed key takes
// it back (reclaim), never a view change. Without a connection it only
// lays out: reattach claims and sizes again what needs it.
func (c *Client) applyView() {
	c.dirty = true
	c.closeGoneModes()
	win := c.activeWindow()
	if win == nil {
		c.lay = nil
		return
	}
	c.lay = layout.Compute(win, layout.Rect{X: 0, Y: 0, W: c.w, H: c.h - 1})
	if !c.online() {
		return
	}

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
		switch {
		case owners[id] == c.clientID:
			c.claimed[id] = true
		case !c.claimed[id]:
			claim = append(claim, id)
		}
	}
	if len(claim) > 0 {
		c.link.Go("session.own_block", map[string]any{"session_id": c.session, "block_ids": claim, "mode": "take"})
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
		c.link.Go("com.superlogical.terminal.resize", map[string]any{
			"session_id": c.session,
			"block_id":   lp.BlockID,
			"args":       map[string]any{"columns": want.w, "rows": want.h},
		})
	}
}

// reclaim takes back the visible panes if another client has taken them,
// such as the Rex app. It runs when the user types in trex, so the panes
// follow whichever client was used last, like tmux's window-size latest.
//
// It also gives blocks whose streams failed another try (retryFailed).
func (c *Client) reclaim() {
	win := c.activeWindow()
	if win == nil {
		return
	}
	c.retryFailed()
	for _, l := range win.Layers {
		for _, b := range l.Blocks {
			if b.Owner != "" && b.Owner != c.clientID && c.claimed[b.BlockID] {
				delete(c.claimed, b.BlockID)
			}
		}
	}
	c.applyView()
}

// open opens block's stream off the loop, on the current connection, and
// reads it until it ends. Everything the goroutine uses is read here, on
// the loop.
func (c *Client) open(block string) {
	c.opening[block] = true
	l, session, sess, gen, ctx := c.link, c.session, c.sessionState, c.gen, c.ctx
	openedCh, chunkCh := c.openedCh, c.chunkCh
	go func() {
		send := func(o opened) bool {
			o.block, o.gen, o.sess = block, gen, sess
			select {
			case openedCh <- o:
				return true
			case <-ctx.Done():
				return false
			}
		}
		octx, cancel := context.WithTimeout(ctx, 10*time.Second)
		s, nonce, err := l.OpenTerminal(octx, session, block)
		cancel()
		if err != nil {
			send(opened{err: err})
			return
		}
		p, err := pane.New(block, nonce)
		if err != nil {
			s.Close()
			send(opened{err: err})
			return
		}
		if !send(opened{p: p, stream: s}) {
			s.Close()
			p.Close()
			return
		}
		// The loop has the stream now, and closes it.
		for {
			data, err := s.Read(context.Background())
			select {
			case chunkCh <- chunk{block: block, stream: s, data: data, err: err}:
			case <-ctx.Done():
				return
			}
			if _, restart := err.(*rex.RestartError); err != nil && !restart {
				return
			}
		}
	}()
}

// handleOpened registers an opened stream. One opened for another session
// state is closed. One opened on an older connection is closed too, and
// the block opened again on the current one, if there is one.
//
// A failed open leaves a paneState with the error, like a stream that
// ended for good (see handleChunk).
func (c *Client) handleOpened(o opened) {
	stale := o.sess != c.sessionState || o.gen != c.gen
	if stale {
		if o.stream != nil {
			o.stream.Close()
		}
		if o.p != nil {
			o.p.Close()
		}
		if o.sess != c.sessionState {
			return // its opening entry belongs to the old state
		}
	}
	delete(c.opening, o.block)
	if stale {
		c.applyView()
		return
	}
	if o.err != nil {
		log.Printf("open %s: %v", o.block, o.err)
		c.panes[o.block] = &paneState{err: o.err, gen: o.gen}
		c.paneFailed(o.block, time.Time{})
		c.dirty = true
		return
	}
	c.panes[o.block] = &paneState{p: o.p, stream: o.stream, gen: o.gen, upSince: time.Now()}
}

// handleChunk feeds a chunk to its pane. A stream that ends for good
// leaves a paneState with the error, shown in the pane. The failure never
// reopens it by itself: retryFailed does, on the next forwarded key, view
// change, resize, or reconnect, so a block that keeps failing is opened
// once per such event. But a stream opened on an older connection is
// opened again on the current one at once, since it may have failed only
// because its connection was gone; that happens once per connection.
func (c *Client) handleChunk(ch chunk) {
	ps := c.panes[ch.block]
	if ps == nil || ps.p == nil || ps.stream != ch.stream {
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
			c.panes[ch.block] = &paneState{err: ps.err, gen: ps.gen}
			c.paneFailed(ch.block, ps.upSince)
		}
		return
	}
	if ch.err != nil {
		log.Printf("stream %s ended: %v", ch.block, ch.err)
		ps.p.Close()
		ps.stream.Close()
		c.dirty = true
		if ps.gen != c.gen {
			delete(c.panes, ch.block)
			c.applyView()
			return
		}
		c.panes[ch.block] = &paneState{err: ch.err, gen: ps.gen}
		c.paneFailed(ch.block, ps.upSince)
		return
	}
	if err := ps.p.Feed(ch.data); err != nil {
		log.Printf("feed %s: %v", ch.block, err)
		ps.err = err
	}
	c.dirty = true
}

// Pacing for reopening failed blocks. Variables so tests can name them.
var (
	// paneRetryMin and paneRetryMax bound the wait after a block fails
	// before a trigger may reopen it, doubling with each failure.
	paneRetryMin = 250 * time.Millisecond
	paneRetryMax = 5 * time.Second
	// paneStable is how long a stream must have stayed up for its failure
	// to start the doubling over.
	paneStable = 10 * time.Second
)

// paneRetry is a block's reopen pacing, as in rex.Stream: no reopen
// before notBefore, which each failure pushes out by a wait that doubles
// from paneRetryMin to paneRetryMax.
type paneRetry struct {
	strikes   int
	notBefore time.Time
}

// paneFailed records that block's open failed, or its stream (installed
// at upSince, zero if none) ended for good.
func (c *Client) paneFailed(block string, upSince time.Time) {
	now := time.Now()
	r := c.retry[block]
	if r == nil {
		r = &paneRetry{}
		c.retry[block] = r
	}
	if !upSince.IsZero() && now.Sub(upSince) >= paneStable {
		r.strikes = 0
	}
	r.strikes++
	d := paneRetryMin
	for i := 1; i < r.strikes && d < paneRetryMax; i++ {
		d *= 2
	}
	r.notBefore = now.Add(min(d, paneRetryMax))
}

// retryFailed forgets the panes whose streams failed for good, so that
// the applyView that follows opens them again: on a forwarded key
// (reclaim), a view change, a resize, or a reconnect, never because of a
// failure. A block is retried only once its pacing allows (paneFailed);
// before that it keeps showing its error. And while its open is out
// (c.opening), it isn't in c.panes, so nothing opens it again. Without a
// connection it does nothing, so the error stays shown.
func (c *Client) retryFailed() {
	if !c.online() {
		return
	}
	now := time.Now()
	for id, ps := range c.panes {
		if ps.stream != nil || ps.err == nil {
			continue
		}
		if r := c.retry[id]; r != nil && now.Before(r.notBefore) {
			continue
		}
		if ps.p != nil {
			ps.p.Close()
		}
		delete(c.panes, id)
	}
}
