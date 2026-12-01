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
	"maps"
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
	"github.com/RESPRiT/trex/internal/layout"
	"github.com/RESPRiT/trex/internal/lineedit"
	"github.com/RESPRiT/trex/internal/pane"
	"github.com/RESPRiT/trex/internal/render"
	"github.com/RESPRiT/trex/internal/rex"
)

// Options configure an attached client.
type Options struct {
	// Prefix is -prefix: if set, it is applied after the default
	// bindings as set -g prefix, bound to send-prefix (applyPrefixFlag).
	// Empty leaves the prefix option's, tmux's C-b.
	Prefix    string
	Truecolor bool
	// Mouse turns on the outer terminal's mouse reporting at attach, like
	// tmux's mouse option (mouse.go); set -g mouse turns it on or off
	// later (setMouse). Without it, trex reads no mouse.
	Mouse bool
	// SignalStatus is the exit status for a stop signal, for when trex
	// can't end in time after one and exits by itself (stopDeadline).
	// If nil, that exit status is 1.
	SignalStatus func(os.Signal) int
	// Titles sets the outer terminal's title to the session, window and
	// pane, like tmux's set-titles on (see queueTitle).
	Titles bool
	// MouseGiven and TitleGiven say -mouse and -title were given: they
	// then win over the config's mouse and set-titles.
	MouseGiven, TitleGiven bool
	// Config is the config files cmd/trex read (LoadConfig), run before
	// the first frame, over the default tables and before the flags.
	Config *Config
	// tty is the outer terminal's path (ttyPath), set by attach before
	// the config runs: formats' client_tty.
	tty string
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
	// motion says the program asks for every motion (1003), as the
	// mirror stood when its output was last applied (paneMotion).
	motion bool
	// lastOut and prevOut are when the pane's output last changed
	// something shown and left it not held, and the time before (echoed).
	lastOut, prevOut time.Time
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
	at     time.Time // when it was read, in trace mode only
}

type size struct{ w, h int }

// sessionState is the attached session as trex mirrors it. Client embeds
// it by pointer so its fields read as the client's; replacing it (to
// switch sessions) makes pending requests and suspended commands stale.
type sessionState struct {
	session string
	view    *rex.View
	lay     *layout.Result
	layWin  string // the window lay is of
	// dupsLogged is the view revision whose duplicate blocks (see
	// layout.Result.Dups) were logged last, so each view logs once.
	dupsLogged uint64
	// raiseAfter is the revision a focus change trex asked for was
	// answered at, until the first frame of a view at it or later has
	// decided whether to raise the pane focused (raiseCoveredFocus); 0
	// for none.
	raiseAfter uint64
	// boxTitles are the floating panes' titles as their status lines
	// draw them, by float (boxTitle).
	boxTitles []titleMemo
	panes     map[string]*paneState
	opening   map[string]bool
	// sizes is the size trex last sent each block, which the server
	// keeps as this client's for the block, applying it whenever the
	// client becomes the owner.
	sizes map[string]size
	// sizing is, per block, the terminal.resize call out (sendSize); and
	// sizesWaiting says a size settleView wanted to send waits for
	// sizesHeld to end (resumeSizes).
	sizing       map[string]*paneSize
	sizesWaiting bool
	// othersSize holds the blocks the view last showed another client
	// owning, whose size is in effect rather than trex's: if one is left
	// with no owner, the server applies nobody's, so trex sends its own.
	// It misses an owner that came and went between two views trex
	// fetched: such a block keeps that owner's size until trex next
	// sends its own.
	othersSize map[string]bool
	// pending holds the takes trex has sent and not seen answered (see
	// claim), and claimWhy what the next online applyView claims for.
	pending map[string]pendingTake
	// held is, per window, the size another client gave it (otherSize)
	// when trex sent a take of its panes: drawn while the take is
	// pending, whatever sizes the panes' mirrors take meanwhile.
	held     map[string]size
	claimWhy claimReason
	// viewCalls counts the view-changing calls of commands the user ran
	// here that are unanswered (see goView), the newest sent at viewSent;
	// past viewCallTimeout they are written off, and viewEpoch, which each
	// call carries, moves on so that their late replies count for
	// nothing. answeredAt is when the last one was answered, however.
	//
	// owed is set once one was accepted, and then trex claims at the first
	// view whose revision is at least owedRev, the highest revision the
	// replies named, and that a fetch sent at or after owedSeq brought
	// (for a reply that names no revision), once none is outstanding.
	// fetchSeq numbers the fetches sent, and viewSeq is the newest whose
	// answer the view shown is at least as new as. Once none is
	// outstanding, a debt older than owedTimeout since answeredAt is
	// dropped (expireUse).
	viewCalls  int
	viewSent   time.Time
	viewEpoch  uint64
	answeredAt time.Time
	owed       bool
	owedRev    uint64
	owedSeq    uint64
	fetchSeq   uint64
	viewSeq    uint64
	// viewRetry is the next try of a session.view that failed, and
	// viewFails how many have failed in a row (see fetchView).
	viewRetry *timer
	viewFails int
	// retry paces reopening blocks whose streams failed (see paneFailed).
	retry map[string]*paneRetry
	// paneModes are by block ID, apart from paneState, so a mode outlives
	// its block's stream being replaced.
	paneModes map[string]PaneMode
	// clip is the programs' copies being read (passthrough.go).
	clip clipState
	// bells holds the windows a bell rang in since they were last
	// active, by window ID (passthrough.go).
	bells map[string]bool
	// focusing is select-pane's focus call in flight (pendingFocus).
	focusing pendingFocus
	// track is the last window and panes (last.go).
	track focusTrack
	// resizing is the session.resize_pane calls out, by split
	// (splitResize, setSplitRatio).
	resizing map[string]*splitResize
	// layerMoves is the session.resize_layer calls out, by layer
	// (floatdrag.go).
	layerMoves map[string]*layerMove
	// holdAt is when a call that holds the panes' sizes (sizesHeld) was
	// last sent or answered.
	holdAt time.Time
	// lists are the command lists waiting for the view, or behind one
	// that is, in order (waitView), and listTimer the head's deadline
	// (armListWait).
	lists     []*listRun
	listTimer listTimer
	// procs holds the foreground processes' names, for automatic window
	// names (procs.go).
	procs procCache
	// emptied is set once the session has lost its last window while
	// attached, and trex is leaving it (sessionEmptied).
	emptied bool
	// ownWindow is trex's own current window (ownwin.go).
	ownWindow
}

func newSessionState(session string, view *rex.View) *sessionState {
	return &sessionState{
		session:    session,
		view:       view,
		panes:      map[string]*paneState{},
		opening:    map[string]bool{},
		sizes:      map[string]size{},
		sizing:     map[string]*paneSize{},
		othersSize: map[string]bool{},
		pending:    map[string]pendingTake{},
		held:       map[string]size{},
		claimWhy:   claimAttach,
		retry:      map[string]*paneRetry{},
		paneModes:  map[string]PaneMode{},
		bells:      map[string]bool{},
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
	// sizeHoldTimer, if set, runs holdCheck: the bound on what holds
	// the panes' sizes and the window's size (sizesHeld, gestureFreeze).
	sizeHoldTimer *timer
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

	prefix     uv.Key // parsed from the prefix option (zero for None)
	prefixName string // keys.Name(prefix), "" for None
	optState          // the options, prefix2 and repeats (options.go)
	tables     *command.Tables
	table      string // the key table for the next key: "root", or "prefix" after the prefix
	overlay    Overlay
	luaPrompt  *luaPrompt      // the Rex Lua prompt shown or held (luaprompt.go)
	history    promptHistories // the prompt's, by type (prompt.go)
	keymap     keymapState     // Rex's key bindings (keymap.go)
	sw         switchState     // switching sessions (switch.go)

	// oob holds what programs asked of the outer terminal until the next
	// frame (passthrough.go).
	oob outbox
	// mouseReporting says the outer terminal reports the mouse, or will
	// once the outbox's mouse sequence goes (setMouse); mouseDrain turns
	// the parser's Mouse off a while after it stops (mouseDrainTime).
	mouseReporting bool
	mouseDrain     *timer
	// mouseMotion says the outer terminal reports motion without a
	// button too (1003), or will once the outbox's motion sequence goes
	// (syncMotion). motionStale says the answer may have changed: a
	// pane's motion, the panes or window shown, a pane mode, the mouse
	// option or the connection did (motionChanged).
	mouseMotion bool
	motionStale bool
	// statusStyle is the status line's style from status-style, status-bg
	// and status-fg (statusopts.go), nil for the default; statusOpt is
	// status-style's state, borderOpt pane-border-style's and activeOpt
	// pane-active-border-style's (draw.go, frameBorders).
	statusStyle *render.Style
	statusOpt   styleOpt
	borderOpt   styleOpt
	activeOpt   styleOpt
	// styleExpands counts the style values with a format expanded
	// (expandStyle), for tests of the work a frame does.
	styleExpands int
	// title is the outer terminal's title as trex set it (passthrough.go).
	title titleState
	// focusWarn is what the last frame found the user can see of the
	// focused pane (focusState), for the status line's alert.
	focusWarn int

	message  string
	msgUntil time.Time
	msgTimer *timer
	// dirty says something shown may have changed: the loop draws a
	// frame once it has handled what is ready (see loop). lastFrame is
	// when the last frame that wrote anything ended, and holdTimer
	// redraws when a pane's held output is given up on (armHoldTimer).
	dirty     bool
	lastFrame time.Time
	dirtyAt   time.Time // when the loop first saw dirty set since the last frame
	emptyRun  int       // frames in a row that wrote nothing
	holdTimer *timer
	quit      error
	// goodbye are the streams cleanup took, for leave to close.
	goodbye []stream
	// exitFocus is the session.focus_window finish owes at a clean exit,
	// for leave to send first (leaveFocus), or nil.
	exitFocus map[string]any
	// echo is the input whose echo the loop draws at once (see loop).
	echo echoState

	postMu sync.Mutex
	posted []func()
	wake   chan struct{}

	openedCh chan opened
	chunkCh  chan chunk
	inputCh  chan uv.Event
	input    inputState // parses inputCh's raw bytes (input.go)
	mouse    mouseState // the mouse's gesture, and the status line's last frame (mouse.go)
	// holding is the list, and its command, that the call whose then is
	// running holds (goViewThen): a call the then sends holds it too.
	holding struct {
		r   *listRun
		cmd uint64
	}
	// tr is the trace (trace.go), nil unless TREX_TRACE is set.
	tr *tracer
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
	newTerminal = func(out *os.File, truecolor, mouse bool) terminal {
		r := render.New(out)
		r.Truecolor, r.Mouse = truecolor, mouse
		return r
	}
	inputOf     = func(in *os.File) io.Reader { return in }
	exitProcess = os.Exit
	signals     = sigOS{signal.Ignored, signal.Notify, signal.Reset, signal.Stop}
)

// newClient returns a client with no session, connection, or terminal.
func newClient(opts Options) (*Client, error) {
	tables, err := defaultTables("C-b")
	if err != nil {
		return nil, err
	}
	c := &Client{
		opts:      opts,
		tables:    tables,
		table:     "root",
		wake:      make(chan struct{}, 1),
		openedCh:  make(chan opened), // must stay unbuffered: see opened
		chunkCh:   make(chan chunk, 256),
		inputCh:   make(chan uv.Event, 256),
		attemptCh: make(chan attempt),
		statusOpt: styleOpt{name: "status-style"},
		borderOpt: styleOpt{name: "pane-border-style"},
		activeOpt: styleOpt{name: "pane-active-border-style"},
	}
	// -prefix (Options.Prefix), -mouse and -title, over the defaults.
	if err := c.initOptions(); err != nil {
		return nil, err
	}
	c.mouseReporting = c.opts.Mouse // as the config and -mouse left it
	c.input.p.Mouse = c.opts.Mouse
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
	opts.tty = ttyPath(in)
	c, err := newClient(opts)
	if err != nil {
		return err
	}
	// Deferred first, so it runs last: after leave.
	c.tr = openTrace(os.Getenv("TREX_TRACE"))
	defer c.tr.close()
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

	t := newTerminal(out, opts.Truecolor, c.mouseReporting)
	if r, ok := t.(*render.Renderer); ok && c.tr != nil {
		r.Timed = true
	}
	if err := t.Enter(); err != nil {
		return err
	}
	defer t.Leave()
	c.r = t
	// Deferred after the terminal's leave, so it runs before it: if the
	// loop panics, finish doesn't run, and this still puts the title
	// back before the terminal is restored. After finish it does nothing.
	defer c.popTitle()

	// A stop signal during setup waits in w.C for the loop.
	return c.finish(c.run(w.C))
}

// finish is what Attach does when the loop has returned err, before its
// defers restore the terminal and leave: it cleans up, and returns what
// Attach returns. It closes nothing that waits on the server: leave
// closes the streams, after the terminal is restored. It first puts back
// the title trex replaced (popTitle) and closes the outbox, so nothing
// queued for the terminal reaches it after.
func (c *Client) finish(err error) error {
	var sig *SignalError
	if c.online() && (errors.Is(err, errDetached) || errors.As(err, &sig)) && c.sessionState != nil {
		c.exitFocus = c.leaveFocus()
	}
	c.popTitle()
	c.closeOutbox()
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
	// The releases a gesture in progress owes, kept for leave to send
	// within its bound (mouseState.exiting).
	c.mouse.exiting = true
	c.abandonGesture(nil)
	c.mouse.oracle.close()
	c.mouse.oracle = nil
	if c.luaPrompt != nil {
		c.dropLuaPrompt(c.luaPrompt, "") // unanswered: it stays open on other devices
	}
	c.clearOverlay(c.overlay)
	if c.sessionState != nil {
		for _, ps := range c.panes {
			if ps.stream != nil {
				c.goodbye = append(c.goodbye, ps.stream)
				ps.stream = nil
			}
		}
		c.dropLists("") // nothing waiting runs, and no deadline is left (waitView)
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
	deadline := time.Now().Add(leaveTimeout)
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
	owed := c.mouse.exitCalls // releases a gesture owed (cleanup)
	c.mouse.exitCalls = nil
	focus := c.exitFocus // trex's window made the session's (leaveFocus)
	c.exitFocus = nil
	done := make(chan struct{})
	go func() {
		// Each owed release is a Call, answered before the close frame
		// goes (a server ending the connection may drop a request it
		// hasn't answered), within the same bound as the rest.
		ctx, cancel := context.WithDeadline(context.Background(), deadline)
		if focus != nil {
			// Half of what is left, so the close frame still goes in time
			// if the server doesn't answer.
			fctx, fcancel := context.WithTimeout(ctx, time.Until(deadline)/2)
			if err := l.Call(fctx, "session.focus_window", focus, nil); err != nil {
				log.Printf("session.focus_window at exit: %v", err)
			}
			fcancel()
		}
		for _, p := range owed {
			if err := l.Call(ctx, "block.event", p, nil); err != nil {
				log.Printf("mouse: a release owed at exit: %v", err)
			}
		}
		cancel()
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
	c.installView(s.view)
	c.dirty = true
	c.pd.Invalidate() // another session's panes: nothing kept of the old ones is shown
	if old != nil {
		closeSession(old)
	}
}

// closeSession closes s's pane modes, streams, and panes, removing each as
// it goes so nothing is closed twice, and stops its lists' deadline. It
// collects the modes first so a Close that changes the map can't upset
// the walk.
func closeSession(s *sessionState) {
	s.listTimer.t.Stop()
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
	c.fetchKeymap()
	return c.loop(winch, stop)
}

// Frame pacing (see loop). Variables so tests can name them.
var (
	// frameGap paces frames while output floods: a change that comes
	// less than frameGap after the end of a frame that wrote something
	// is drawn frameGap after it came, with everything handled
	// meanwhile, as every change was before (one frame of a 120 Hz
	// display), so a flood costs no more frames, bytes or CPU than it
	// did, and its last change still gets its frame; a change after a
	// quiet spell at least that long, such as a typed key's echo, is
	// drawn at once. (Waiting only until frameGap after the frame drew
	// about a quarter more frames in a flood, and bytes with them.)
	frameGap = 8 * time.Millisecond
	// drainMax bounds how long the loop goes on handling what is ready
	// before it draws a frame that is due: what arrives together is drawn
	// together, but a stream that never pauses still gets its frames.
	drainMax = 2 * time.Millisecond
	// echoWindow is how long after a key, paste or mouse press is
	// forwarded to a block its output may be the echo, drawn without
	// pacing (see echoState). Zero gives the pacing without echoes.
	echoWindow = time.Second
	// echoOwedMax caps the echoes owed (echoState.owed): a run of keys
	// that print nothing, a password say, banks at most this many
	// frames drawn without pacing.
	echoOwedMax = 4
)

// echoState is the input whose echo the loop draws at once, without
// pacing (see loop). block got owed forwarded keys, pastes or mouse
// presses (at most echoOwedMax) that no echo frame has answered yet, the
// last of them less than echoWindow before until. Output from block is
// an echo if, in that window, it changes something shown and leaves the
// pane not held (mode 2026), and the pane isn't printing continuously:
// its last two such outputs before it came less than frameGap apart and
// the later less than frameGap ago (echoed). One output within the gap,
// a spinner's tick or the last key's echo, doesn't make it continuous.
// dirty says an echo waits for its frame. Keys
// typed faster than the round trip are each owed their echo. The frame
// that shows it, if it counts for the pacing (drawFrame), pays one
// owed echo, and sets lastFrame like any frame, so what comes after it
// is paced from it.
//
// So each forwarded input draws at most one frame without pacing, at
// most echoOwedMax are banked, and none is drawn while the block prints
// continuously (its own flood, or a run of synchronized updates, is
// paced as before: its output there is no echo), nor for a chunk that
// starts a synchronized update (the update's end is the echo). Another pane's output never makes an echo wait; an
// echo's frame shows whatever else is pending.
//
// Wheel events don't open the window: a trackpad sends dozens a second,
// and a pager scrolled by them would draw a frame for each notch where
// the pacing coalesces them; a key's echo is what typing feels.
//
// TODO: an echo the server splits across stream messages that don't
// arrive together draws its first piece at once and the rest frameGap
// later (the first piece's frame paid the owed echo, so the second is
// paced). With another pane printing, main's pacing usually drew both
// together: on the fake server at a 0.5 ms split, the half-drawn line
// showed for 49 of 49 keys against 3 of 49 before echoes, in review's
// workload (a key every 100 ms, a pane printing every 10 ms). A paste
// echoed in many chunks shows the same: in a 64 KB paste the mark
// waited 5.75 ms every time, against a p50 of 3.8 ms and a max of 7.4 ms
// before echoes. tmux draws on arrival, so it shows the half line too.
// A refinement: wait up to drainMax for more from block after an echo
// that leaves a line partly redrawn.
//
// TODO: in a tight bunch of echoes (each less than frameGap after the
// last), the third and later are paced: the pane is then continuous.
//
// TODO: output of the target that comes between a key and its echo (a
// spinner's tick, say) is taken for the echo and pays for it, so the
// echo after it is paced if no other key is owed.
//
// TODO: an echo chunk that changes nothing visible (a cursor already
// shown) draws an empty frame, which doesn't count, so the echo stays
// owed and the window open.
type echoState struct {
	block string
	until time.Time
	owed  int
	dirty bool
}

// forwarded notes that input went to block: its echo is drawn at once.
//
// TODO: input to another block discards the echoes owed to the first,
// whose echoes are then paced (typing in one pane, clicking another).
//
// TODO: echoes banked in a window that ran out come back with the next
// key; resetting owed here once until has passed would tighten the
// bound to the keys of one window.
func (c *Client) forwarded(block string) {
	if block != c.echo.block {
		c.echo = echoState{block: block}
	}
	c.echo.owed = min(c.echo.owed+1, echoOwedMax)
	c.echo.until = time.Now().Add(echoWindow)
}

// echoed notes that ps, block's pane, changed something shown at now
// and isn't held: an echo unless the pane prints continuously
// (echoState).
func (c *Client) echoed(block string, ps *paneState, now time.Time) {
	continuous := ps.lastOut.Sub(ps.prevOut) < frameGap && now.Sub(ps.lastOut) < frameGap
	ps.prevOut, ps.lastOut = ps.lastOut, now
	if !continuous && block == c.echo.block && c.echo.owed > 0 && now.Before(c.echo.until) {
		c.echo.dirty = true
	}
}

// loop runs the client until it quits. When it returns, everything off the
// loop is told to stop (stopReconnect); cleanup then closes what the
// client holds. winch delivers SIGWINCH, and stop the stop signals, which
// quit like a detach does, in any state.
//
// Once something marks the frame dirty, the loop handles whatever else
// is ready (for at most drainMax), then draws, unless the last frame
// that wrote anything ended less than frameGap before the change: then
// it draws frameGap after the change (see frameGap). The echo of input
// is the exception (echoState): it is drawn at once (after the drain),
// whenever the last frame was. A frame that writes nothing (nothing shown
// changed) doesn't count, so it delays no frame after it (a pane's
// synchronized update starts with one), unless the frame before wrote
// nothing too: output that keeps changing nothing shown is paced like
// any other.
//
// TODO: a program write the server splits across stream messages, after
// a quiet spell and without synchronized output, draws its first piece
// at once and the rest frameGap later, where a fixed delay drew both
// together (`ESC[2J ESC[H`, then the content 200 µs later); tmux draws
// on arrival too. A refinement: wait briefly for more output when a
// chunk cleared the screen or dirtied many rows, and draw at once for a
// one-row change.
func (c *Client) loop(winch, stop <-chan os.Signal) error {
	defer c.stopReconnect()
	frame := time.NewTimer(time.Hour)
	frame.Stop()
	armed := false
	var drainFrom time.Time // when the frame became due, while draining

	for c.quit == nil {
		if c.dirty {
			now := time.Now()
			if c.dirtyAt.IsZero() {
				c.dirtyAt = now
				if tr := c.tr; tr != nil {
					tr.begin(now, "dirty").s("why", tr.cause).end()
				}
			}
			due := c.dirtyAt
			if c.dirtyAt.Sub(c.lastFrame) < frameGap {
				if !c.echo.dirty {
					due = c.dirtyAt.Add(frameGap)
				} else if c.tr != nil {
					// TODO: a key to another block during the drain
					// clears echo.dirty (forwarded), so the frame is
					// paced yet its trace line says echo=1.
					c.tr.echo = true
				}
			}
			if wait := due.Sub(now); wait > 0 {
				if !armed {
					frame.Reset(wait)
					armed = true
					if tr := c.tr; tr != nil {
						tr.begin(now, "wait").s("why", "gap").d("d", wait).end()
					}
				}
			} else {
				if drainFrom.IsZero() {
					drainFrom = now
				}
				if now.Sub(drainFrom) < drainMax && c.handleReady(winch, stop) {
					if c.tr != nil {
						c.tr.drained++
					}
					continue
				}
				if tr := c.tr; tr != nil {
					tr.drain, tr.cut = now.Sub(drainFrom), now.Sub(drainFrom) >= drainMax
				}
				drainFrom = time.Time{}
				if armed {
					frame.Stop()
					armed = false
				}
				if err := c.drawFrame(); err != nil {
					return err
				}
				continue
			}
		}
		select {
		case ev, ok := <-c.events:
			c.onEvent(ev, ok)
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
			c.onWinch()
		case sig := <-stop:
			c.onStop(sig)
		case err := <-c.asyncErrs:
			c.handleAsyncErr(err)
		case <-frame.C:
			armed = false
		}
	}
	return c.quit
}

// handleReady handles one of the loop's inputs if one is ready, without
// waiting, and reports whether it did.
func (c *Client) handleReady(winch, stop <-chan os.Signal) bool {
	select {
	case ev, ok := <-c.events:
		c.onEvent(ev, ok)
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
		c.onWinch()
	case sig := <-stop:
		c.onStop(sig)
	case err := <-c.asyncErrs:
		c.handleAsyncErr(err)
	default:
		return false
	}
	return true
}

// onEvent handles what the connection's event channel gave.
func (c *Client) onEvent(ev rex.Event, ok bool) {
	if tr := c.tr; tr != nil {
		tr.cause = "sev"
		if ok {
			tr.begin(time.Now(), "sev").s("t", ev.Type).end()
		}
	}
	if !ok {
		c.connLost(c.link.Err())
		return
	}
	c.handleEvent(ev)
}

// onWinch handles SIGWINCH.
func (c *Client) onWinch() {
	c.traceCause("winch")
	c.resize()
	c.retryFailed()
	c.applyView()
}

// onStop handles a stop signal: trex leaves as on a detach.
func (c *Client) onStop(sig os.Signal) {
	log.Printf("%v: leaving", sig)
	c.quit = &SignalError{Signal: sig}
}

// wroteReporter is a screen that says whether its last Draw wrote
// anything (render.Renderer); a screen that doesn't is taken to have.
type wroteReporter interface{ Wrote() bool }

// drawFrame draws a frame for the loop, and notes when it ended if it
// wrote anything, left the frame dirty (links still to look up), or
// is the second in a row to write nothing, so that frames that keep
// coming are paced (see loop). An outer terminal that hung up
// detaches the client.
func (c *Client) drawFrame() error {
	var start, dirtyAt time.Time
	if c.tr != nil {
		start, dirtyAt = time.Now(), c.dirtyAt
	}
	c.dirty = false
	c.dirtyAt = time.Time{}
	echo := c.echo.dirty
	c.echo.dirty = false
	if err := c.draw(); err != nil {
		if !terminalGone(err) {
			return err
		}
		// As for EOF on stdin: the outer terminal hung up.
		log.Printf("draw: %v: detaching", err)
		c.quit = errDetached
		return nil
	}
	now := time.Now()
	w, ok := c.r.(wroteReporter)
	wrote := !ok || w.Wrote() || c.dirty
	if wrote {
		c.emptyRun = 0
	} else {
		c.emptyRun++
	}
	if wrote || c.emptyRun >= 2 {
		c.lastFrame = now
		if echo {
			if c.echo.owed--; c.echo.owed <= 0 {
				c.echo = echoState{}
			}
		}
	}
	if c.tr != nil {
		c.traceFrame(start, now, dirtyAt)
		if c.dirty {
			c.tr.cause = "links"
		}
	}
	return nil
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
// one short hint instead (msgNoWindows). A not_found for a call trex
// made on its own account (backgroundMethods) is only logged. A
// not_found for a block or a window that has gone shows as tmux puts
// it, "can't find pane" or "can't find window" (notFoundText), as when
// kill-pane closes a pane already closing; the raw error, with its ID,
// is logged. A refused label shows as the command that sent it and the
// server's reason, for a name (labelRefusalText). Every other
// refusal shows as the server put it, including a conflict for
// session.new_window, which means a limit was reached.
//
// A refused own_block is only logged: the claim was trex's, not the
// user's, and a refusal (a block that closed meanwhile, say) leaves
// nothing to do but forget the pending takes, so the next use claims
// again from the view as it is then.
//
// A refusal that came with the connection's end (connLost drains them,
// and the loop may take one just before it sees the end) is only logged
// too, so that the status line shows "reconnecting…" rather than an
// error about a call made on the connection that is gone.
func (c *Client) handleAsyncErr(err error) {
	c.traceCause("asyncerr")
	var ce *rex.CallError
	if errors.As(err, &ce) && ce.Method == "session.own_block" {
		log.Printf("async: %v", err)
		clear(c.pending)
		c.takeEnded()
		return
	}
	if c.hoverAsyncErr(err) {
		return // a hover's refusal is logged, never shown
	}
	if c.link.Err() != nil {
		log.Printf("async, with the connection lost: %v", err)
		return
	}
	var apiErr *rex.APIError
	if len(c.view.Windows) == 0 && errors.As(err, &ce) && noWindowMethods[ce.Method] &&
		errors.As(err, &apiErr) && apiErr.Code == "conflict" {
		log.Printf("async: %v", err) // flash logs only the hint
		c.flash(c.msgNoWindows())
		return
	}
	if errors.As(err, &ce) && backgroundMethods[ce.Method] && errors.As(err, &apiErr) && apiErr.Code == "not_found" {
		log.Printf("async, for a block gone: %v", err)
		return
	}
	if msg := notFoundText(err); msg != "" {
		log.Printf("async: %v", err) // flash logs only tmux's text
		c.flash(msg)
		return
	}
	if msg := labelRefusalText(err); msg != "" {
		log.Printf("async: %v", err)
		c.flash(msg)
		return
	}
	c.flash(err.Error())
}

// labelRefusalText is the server's reason for refusing a label
// (bad_request for set_window_label or set_label: a label past 128
// characters, or one holding a control character) as the command that
// sent it, for a name: the server's "input: validating: label must be
// at most 128 characters" is "rename-window: name must be at most 128
// characters". A reason that doesn't start with "label " follows the
// command's name as the server put it. It is "" for any other error.
func labelRefusalText(err error) string {
	var ce *rex.CallError
	var apiErr *rex.APIError
	if !errors.As(err, &ce) || !errors.As(err, &apiErr) || apiErr.Code != "bad_request" || apiErr.Message == "" {
		return ""
	}
	cmd, ok := labelCommands[ce.Method]
	if !ok {
		return ""
	}
	msg := strings.TrimPrefix(apiErr.Message, "input: validating: ")
	if rest, ok := strings.CutPrefix(msg, "label "); ok {
		msg = "name " + rest
	}
	return cmd + ": " + msg
}

// labelCommands are the commands that send the label methods, by method.
var labelCommands = map[string]string{
	"session.set_window_label": "rename-window",
	"session.set_label":        "rename-session",
}

// notFoundText is tmux's text for the server's not_found for a block or
// a window, "" for any other error. The message says which: the server
// names the missing block's or window's ID in it ("block not found:
// block:…", "block block:… not found in any window", "window window:…
// not found"), whichever method refused, while a not_found for anything
// else (a block flavor, a layer) names no such ID.
func notFoundText(err error) string {
	var apiErr *rex.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "not_found" {
		return ""
	}
	switch {
	case strings.Contains(apiErr.Message, "block:"):
		return "can't find pane"
	case strings.Contains(apiErr.Message, "window:"):
		return "can't find window"
	}
	return ""
}

// backgroundMethods are the calls trex sends on its own account, not for
// a user's command or input: a not_found for one is only logged
// (handleAsyncErr), since the block went away between the view and the
// call and nothing the user did failed, as when a view makes trex size
// the pane left after a close and the next command closes that one
// too. (session.own_block, trex's claim, is the other such call, and
// any refusal of it is only logged, before this is consulted.) So is
// client.reply's: the Lua prompt it answers ended just before.
var backgroundMethods = map[string]bool{
	"com.superlogical.terminal.resize": true,
	"client.reply":                     true,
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
				if p := c.prefixHelpName(); p != "" {
					return "no windows: " + p + " " + b.Key + " creates one"
				}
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

// messageTime is how long a message shows unless a key clears it first,
// by default: the display-time option (displayTime) sets it. tmux's
// display-time defaults to 750 ms; trex keeps its messages longer.
const messageTime = 3 * time.Second

// messageForever is how long a message shows with display-time 0: until
// a key clears it.
const messageForever = 100 * 365 * 24 * time.Hour

// maxMessage is the most runes of a message flash keeps, once printable:
// more than any status row shows, and a bound on the work of drawing it.
const maxMessage = 512

// flash shows msg in the status line for display-time (messageTime by
// default), or until a key is pressed, and logs it, since a message too
// long for the row is cut.
func (c *Client) flash(msg string) { c.flashFor(msg, c.displayTime()) }

// joinConfigFlash puts a config load's summary waiting (flashConfig) before
// msg, or stands for it when msg is empty.
func (c *Client) joinConfigFlash(msg string) string {
	if c.confFlash == "" {
		return msg
	}
	// The notice first: a long message is cut at its end, not the notice.
	if msg != "" {
		msg = c.confFlash + "; " + msg
	} else {
		msg = c.confFlash
	}
	c.confFlash = ""
	return msg
}

// flashFor is flash for d rather than display-time; 0 until a key.
func (c *Client) flashFor(msg string, d time.Duration) {
	if msg = c.joinConfigFlash(msg); msg == "" {
		return
	}
	c.message = capMessage(msg)
	log.Printf("message: %q", c.message)
	c.dirty = true
	c.msgTimer.Stop()
	c.msgTimer = nil
	if d <= 0 {
		c.msgUntil = time.Now().Add(messageForever)
		return
	}
	c.msgUntil = time.Now().Add(d)
	c.msgTimer = c.after(d+100*time.Millisecond, func() { c.dirty = true })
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
// tmux, arrives: a key press or a paste. (A mouse press or the wheel
// clears it too: see handleMouse.) The input is then handled as usual.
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
	c.invalidate()
	c.dirty = true
}

// invalidate makes the next frame redraw everything: the renderer writes
// every cell (its idea of the outer terminal may be wrong), and the pane
// drawer reads every row again.
func (c *Client) invalidate() {
	c.r.Invalidate()
	c.pd.Invalidate()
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
			c.viewFails = 0 // a new change: its fetch gets every retry
			c.fetchView()
		}
	case "session_destroyed":
		var p struct {
			SessionID string `json:"session_id"`
		}
		if json.Unmarshal(ev.Payload, &p) == nil && p.SessionID == c.session {
			c.sessionGone()
		}
	case "block_event":
		c.handleBlockEvent(ev.Payload)
	case "event_dropped":
		c.handleEventDropped(ev)
	case "keymap_changed":
		c.keymapChanged(ev.Payload)
	case "client_prompt_requested":
		c.handlePromptRequested(ev.Payload)
	case "client_prompt_ended":
		c.handlePromptEnded(ev.Payload)
	}
}

// Retrying a session.view that failed. Variables so tests can name them.
var (
	// viewRetryMin is the wait before the first retry, doubling for each
	// failure after, for at most viewRetries retries. With request's 10s
	// timeout, a fetch and its retries take at most 4 x 10s + 7s.
	viewRetryMin = time.Second
	viewRetries  = 3
)

// fetchView fetches the view, to install it if it is newer than the one
// shown. A fetch that fails is tried again, through the loop, paced
// (viewRetryMin, doubling) and at most viewRetries times in a row, one
// retry at a time; a new change resets the count (handleEvent). A retry
// does nothing once the connection or the session state was replaced:
// reattach and setSession bring their own view. Without the retries, a
// failed fetch would leave the view stale until the next change.
//
// Fetches are numbered (fetchSeq): once one has answered, the view shown
// is at least as new as its answer, whether it installed it or had a
// newer one (viewSeq).
func (c *Client) fetchView() {
	c.fetchSeq++
	seq := c.fetchSeq
	request(c, "session.view", map[string]any{"session_id": c.session}, func(v rex.View, err error) {
		if err != nil {
			log.Printf("session.view: %v", err)
			var apiErr *rex.APIError
			if errors.As(err, &apiErr) && apiErr.Code == "session_not_found" {
				// The session shown is gone: its session_destroyed may have
				// been missed (one for a session switched to, handled
				// before the switch).
				c.sessionGone()
				return
			}
			if errors.Is(err, errConnReplaced) || c.viewRetry != nil {
				return
			}
			if c.viewFails >= viewRetries {
				c.viewGivenUp(seq)
				return
			}
			d := viewRetryMin << c.viewFails
			c.viewFails++
			gen, sess := c.gen, c.sessionState
			c.viewRetry = c.after(d, func() {
				if c.gen != gen || c.sessionState != sess {
					return
				}
				c.viewRetry = nil
				c.fetchView()
			})
			return
		}
		c.viewFails = 0
		c.viewRetry.Stop()
		c.viewRetry = nil
		c.viewSeq = max(c.viewSeq, seq)
		installed := v.Revision >= c.view.Revision
		if installed {
			c.installView(&v)
		}
		moved := c.actionFollowed()
		c.settleLists() // before the claim: see waitView
		due := c.takeOwed()
		if due {
			c.claimWhy = claimUse
		}
		if installed || due || moved {
			c.retryFailed()
			c.applyView()
		}
	})
}

// installView makes v the view shown, lays it out (relayout), and
// updates the last window and panes from it (trackFocus). Every view is
// installed here (attach, fetch, reattach), so the layout and the
// tracking are up to date before anything can run against the new
// view: the rest of a waiting list (settleLists), applyView, a key.
//
// A view with no window replacing one with windows is the session
// emptied while attached (sessionEmptied); the view a client attaches
// with is no such change, however empty, and neither is the first view
// of a session switched to: setSession installs the new state's own
// view, so c.view is already v and both are of the same session.
func (c *Client) installView(v *rex.View) {
	had := c.view != nil && len(c.view.Windows) > 0
	old := c.view
	c.view = v
	c.settleWin(old)
	c.relayout()
	c.trackFocus()
	if had && len(v.Windows) == 0 {
		c.sessionEmptied()
	}
}

// sessionEmptied ends the client because its session has lost its last
// window while attached (a kill-window, a kill-pane of the last pane, a
// shell exiting, another client): trex exits with [exited], as tmux does
// when its last window closes.
//
// The rule: trex destroys the empty session, which Rex keeps, only if
// every client session.list_clients lists is this one or another trex
// (info.name rex.ClientName, connected or lost), and then
// session.list_blocks lists no block. Another trex saw the same empty
// view and is leaving too, so it doesn't keep the session: two trex
// clients emptied together don't each leave it to the other, and both
// may send session.destroy (the second's session_not_found, or the
// session_destroyed before it, is only logged; sessionGone exits the
// same way). A client of any other name, or with no info or no name
// (Rex.app, rex attach, a rex command attached for the moment), keeps
// the session, and so does a detached block, which runs in no window.
//
// The name is self-reported: any client can call itself trex. So the
// name check only waives other clients, and the blocks check, made
// after it whatever it found, still gates the destroy: a client named
// trex can only ever cause the destroy of a session that is already
// empty of windows and of blocks.
//
// If either call fails or times out, or the session has a window again
// by an answer, the session stays; if session.destroy fails, it is only
// logged. Either way trex exits, once the answers are in, or at once
// without a connection: request's timeout bounds each, and the loop
// ending (a detach meanwhile, the session destroyed under it) ends them.
//
// TODO: a trex without this rule (an older build), or one that attached
// or switched to the already-empty session before the list answered,
// stays attached and has the session destroyed under it, showing
// [exited]; one that switched in doesn't go back to the session it came
// from (repro: an older trex and this one on a one-window session,
// prefix & y in this one).
//
// TODO: no test fails when one switched() check below is removed alone:
// request already drops an answer once the session state is replaced,
// and the check just before session.destroy repeats the one above it.
//
// TODO: a window created after the answers and before session.destroy
// is destroyed with the session: one an unattached client creates
// (repro: a script calling session.new_window in that gap), or the
// user's own, since keys still run while the answers are awaited (repro:
// prefix c right after the last window closes, against a slow server).
//
// TODO: no test drops the connection while an answer is awaited (the
// callback gets errConnReplaced and must still set quit). Repro: hold
// session.list_clients, close the windows, drop the link; expect
// ErrExited and no destroy.
func (c *Client) sessionEmptied() {
	if c.emptied {
		return
	}
	c.emptied = true
	log.Printf("session %s (%s) has no windows left", c.view.Label, c.session)
	if !c.online() {
		c.quit = ErrExited
		return
	}
	stay := func(why string, args ...any) {
		log.Printf(why+": the session stays", args...)
		c.quit = ErrExited
	}
	// The session emptied, and its state: once trex has switched to
	// another session (switch.go), an answer is for a session trex has
	// left, and the chain ends there, exiting for nothing and destroying
	// nothing. (request drops such answers too; this doesn't rely on it.)
	sess, id := c.sessionState, c.session
	switched := func() bool {
		if c.sessionState != sess || c.session != id {
			log.Printf("session %s: switched away while it emptied: not ended", id)
			return true
		}
		return false
	}
	request(c, "session.list_clients", map[string]any{"session_id": id}, func(r clientList, err error) {
		switch {
		case switched():
			return
		case err != nil:
			stay("session.list_clients: %v", err)
			return
		case len(c.view.Windows) > 0:
			stay("the session has a window again")
			return
		case !r.othersLeaving(c.clientID):
			stay("a client other than trex is attached")
			return
		}
		request(c, "session.list_blocks", map[string]any{"session_id": id}, func(r blockList, err error) {
			switch {
			case switched():
				return
			case err != nil:
				stay("session.list_blocks: %v", err)
				return
			case len(c.view.Windows) > 0:
				stay("the session has a window again")
				return
			case len(r.Blocks) > 0:
				stay("the session holds %d blocks", len(r.Blocks))
				return
			}
			if switched() {
				return
			}
			request(c, "session.destroy", map[string]any{"session_id": id}, func(_ struct{}, err error) {
				if switched() {
					return
				}
				if err != nil {
					log.Printf("session.destroy: %v", err)
				}
				c.quit = ErrExited
			})
		})
	})
}

// clientList is session.list_clients' answer, as much as trex reads.
type clientList struct {
	Clients []struct {
		ClientID string `json:"client_id"`
		Info     struct {
			Name string `json:"name"`
		} `json:"info"`
	} `json:"clients"`
}

// othersLeaving reports whether every client listed is self or names
// itself trex (rex.ClientName), so is leaving the emptied session too
// (sessionEmptied). A client with no info or no name is not a trex.
func (l clientList) othersLeaving(self string) bool {
	for _, cl := range l.Clients {
		if cl.ClientID != self && cl.Info.Name != rex.ClientName {
			return false
		}
	}
	return true
}

// blockList is session.list_blocks' answer, as much as trex reads: every
// block in the session, detached ones included.
type blockList struct {
	Blocks []struct {
		BlockID string `json:"block_id"`
	} `json:"blocks"`
}

// relayout lays out the active window of the view for the client's size
// (c.lay, ComputeWindow: its tiled and floating layers), in the pane
// area (paneArea: all but the status line's row), and notes the window it is of (c.layWin); without a view or an
// active window there is no layout, and without a size an empty one
// (ComputeWindow gives an empty Result for an area with no cells). It
// logs, once per revision, blocks the view places more than once. It is
// the one place c.lay and c.layWin are derived: installView, and
// applyView, which also runs after the size changes.
func (c *Client) relayout() {
	c.motionChanged() // the window or the panes shown may have changed
	c.lay, c.layWin = nil, ""
	if c.view == nil {
		return
	}
	win := c.activeWindow()
	if win == nil {
		return
	}
	c.lay = c.layoutFor(win)
	c.layWin = win.WindowID
	if len(c.lay.Dups) > 0 && c.dupsLogged != c.view.Revision {
		c.dupsLogged = c.view.Revision
		log.Printf("view %d places blocks more than once; shown at their first place only: %v", c.view.Revision, c.lay.Dups)
	}
}

// layoutFor lays out win in the pane area (paneArea), or, while another
// client sizes it (otherSize), at that client's size in the pane area's
// top-left, with an outer border and a fill outside it as tmux draws a
// window smaller than its client (layout.Within). Where that size is
// larger than the pane area, the window is laid out by its ratios in the
// pane area, as before.
func (c *Client) layoutFor(win *rex.Window) *layout.Result {
	a := c.paneArea()
	if w, h, ok := c.otherSize(win); ok {
		return layout.Within(win, a, w, h)
	}
	return layout.ComputeWindow(win, a)
}

// otherSize is the size another client gave win, if every pane laid out
// in it (its tiled layout's, or its zoomed pane) is another client's: the
// size of the window as that client lays it out (layout.Extent), from the
// sizes of the panes' mirrors, which are that client's. ok is false while
// any of those mirrors isn't ready. A pane trex owns, or nobody does, has
// trex's size, so a window with one is trex's size.
//
// A take of the panes (a use of trex under window-size latest) doesn't
// end it: the view saying they are trex's does. While the take is
// pending the size is held at what it was when the take was sent (held),
// though the server may resize some of the panes' mirrors before its
// view comes, so the layout drawn, and what a click in it hits, stay as
// they were for the rest of the event and the gesture, and a pane whose
// mirror has grown meanwhile is cut to its place. The take's sizes come
// from trex's own layout (settleView). A take the server refuses, or
// that times out, ends the hold (takeEnded): the size is found again
// from the mirrors as they are.
func (c *Client) otherSize(win *rex.Window) (cols, rows int, ok bool) {
	if w, h, ok := c.frozen(win); ok {
		return w, h, true // a gesture's (gestureFreeze)
	}
	held, holding := c.held[win.WindowID]
	holding = holding && c.takingIn(win)
	w, h, ok := layout.Extent(win, func(id string) (int, int, bool) {
		o := blockOwner(win, id)
		if o == "" || o == c.clientID {
			return 0, 0, false
		}
		if holding {
			return 1, 1, true // the held size counts, not the mirrors'
		}
		ps := c.panes[id]
		if !ready(ps) || ps.p.Cols <= 0 || ps.p.Rows <= 0 {
			return 0, 0, false
		}
		return ps.p.Cols, ps.p.Rows, true
	})
	if ok && holding {
		return held.w, held.h, true
	}
	return w, h, ok
}

// takingIn reports whether trex has a take pending of a block of win.
func (c *Client) takingIn(win *rex.Window) bool {
	for _, l := range win.Layers {
		for _, b := range l.Blocks {
			if c.taking(b.BlockID) {
				return true
			}
		}
	}
	return false
}

// takeEnded settles the view again if the layout is no longer the one
// drawn, as when a take that held another client's size of the window
// (otherSize) has been refused or has timed out.
func (c *Client) takeEnded() {
	if c.view == nil || c.lay == nil {
		return
	}
	if win := c.activeWindow(); win != nil && win.WindowID == c.layWin && !c.layoutFor(win).Equal(c.lay) {
		c.applyView()
	}
}

// blockOwner is block's owner in win's layers, "" for none.
func blockOwner(win *rex.Window, block string) string {
	for _, l := range win.Layers {
		for _, b := range l.Blocks {
			if b.BlockID == block {
				return b.Owner
			}
		}
	}
	return ""
}

// activeWindow is trex's own current window (ownwin.go), which may not
// be the session's active one; nil if there is none.
func (c *Client) activeWindow() *rex.Window {
	return c.view.Window(c.win)
}

// applyView recomputes the layout, clears the bells of the active window
// and of windows gone (settleBells), asks for the foreground processes
// that name windows (settleProcs), opens streams for newly visible panes,
// claims for claimWhy (see claim), and sizes them. It sends a pane its
// size only when trex owns it, nobody does, or trex's take of it is
// pending, and only when that size changed: a pane another client owns
// keeps that client's size, and the server applies trex's size by
// itself when trex becomes its owner (by a take, a restore, or passing
// down the line). A pane another client owned, left with no owner,
// counts as changed (othersSize). Without a connection it only lays
// out: reattach claims and sizes again what needs it.
func (c *Client) applyView() {
	c.dirty = true
	c.settleView()
}

// settleView is applyView without marking the frame dirty itself: what
// it changes that shows marks it (an exited mode, say), and use, which
// calls it, compares the layout and the panes.
func (c *Client) settleView() {
	c.closeGoneModes()
	c.settleBells()
	c.settleProcs()
	c.focusShown()
	c.settleResizes()
	c.settleLayerMoves()
	c.relayout()
	c.mouseLayoutChanged()
	if !c.online() {
		return
	}
	why := c.claimWhy
	c.claimWhy = claimNone
	owners := blockOwners(c.view)
	c.settleTakes(owners)
	for id, o := range owners {
		if o != "" && o != c.clientID {
			c.othersSize[id] = true
			continue
		}
		if o == "" && c.othersSize[id] {
			delete(c.sizes, id) // the other client's size stayed: send ours
		}
		delete(c.othersSize, id)
	}
	if c.lay == nil { // no active window
		return
	}
	// The panes are opened, claimed and sized as trex lays the window
	// out at its own size: while another client sizes it (c.lay has an
	// outside area), that is another layout than the one drawn, which
	// stays the other client's until the view says the panes are
	// trex's (otherSize). So a take sizes them for trex, and claims a
	// pane too small to show at the other client's size too.
	own := c.ownLayout()
	for _, lp := range own.Panes {
		if _, ok := c.panes[lp.BlockID]; !ok && !c.opening[lp.BlockID] {
			c.open(lp.BlockID)
		}
	}
	c.claim(why, owners, own)
	c.sizePanes(owners, own)
}

// ownLayout is the active window laid out at trex's own size: c.lay,
// or while another client sizes the window (c.lay has an outside area),
// the window laid out in the pane area. c.lay must not be nil.
func (c *Client) ownLayout() *layout.Result {
	if c.lay.Outside() {
		return layout.ComputeWindow(c.activeWindow(), c.paneArea())
	}
	return c.lay
}

// sizePanes sends each pane of own (ownLayout) its size if it changed
// (see applyView), unless sizesHeld: then the sizes wait, and
// resumeSizes sends them once the hold ends.
//
// TODO: a pane trex owns in a window another client sizes (a float
// trex made there) is sized for trex's layout but drawn in the other
// client's.
func (c *Client) sizePanes(owners map[string]string, own *layout.Result) {
	held := c.sizesHeld()
	c.sizesWaiting = false
	for _, lp := range own.Panes {
		id, want := lp.BlockID, size{lp.Rect.W, lp.Rect.H}
		if o := owners[id]; o != "" && o != c.clientID && !c.taking(id) {
			continue // another client's: it keeps that client's size
		}
		if c.sizes[id] == want {
			continue
		}
		if held {
			c.sizesWaiting = true
			c.armHoldCheck()
			continue
		}
		c.sizes[id] = want
		c.sendSize(id)
	}
}

// Sizing a pane: a burst of resizes of one terminal garbles what a shell
// shows in it. Each resize makes the shell (zsh, say) redraw its prompt
// for the size it reads then, and the server's terminal, which reflows
// its lines at each resize, applies that output at whatever size it has
// reached by the time it arrives: the cursor moves the shell computed
// for one width land in a grid of another, and fragments of every
// redraw are left over one another (seen live on rex 0.1.0-preview.25,
// dragging a floating pane's corner around with zsh in it; the server's
// own screen, `rex capture`, is garbled the same, so trex's mirror only
// shows it faithfully, and a fresh snapshot would bring back the same).
// So trex doesn't resize a pane's terminal while the user drags a box or
// a border (sizesHeld): the pane is drawn cut or padded meanwhile, and
// gets its final size once, when the drag is over and the server has
// answered the calls it made.
//
// And terminal.resize is not one of the server's ordered methods: two
// calls for one block out at once may land in either order, leaving the
// terminal at the older size while trex believes it sent the newer
// (sizes). So a block has at most one call out (paneSize), and the
// newest size asked for meanwhile is sent when it is answered.

// paneSize is the terminal.resize call out for a block (Client.sizing),
// on connection gen, with the size it sent; again says trex asked for a
// size while it was out, to send once it is answered even if that size
// is the one sent (another client may have taken and left the pane
// meanwhile, and the server applies nobody's size to a pane left with
// no owner).
type paneSize struct {
	gen   uint64
	sent  size
	again bool
}

// sendSize sends block its size, sizes[block], unless a call for it is
// out: then the call's answer sends the newest size.
//
// TODO: a call the server never answers, on a live connection, keeps
// block's later sizes waiting until the connection is replaced; a bound
// (as callsHold has) would send the newest anyway.
func (c *Client) sendSize(block string) {
	if ps := c.sizing[block]; ps != nil && ps.gen == c.gen {
		ps.again = true
		return
	}
	ps := &paneSize{gen: c.gen, sent: c.sizes[block]}
	c.sizing[block] = ps
	sess := c.sessionState
	c.link.GoThen("com.superlogical.terminal.resize", map[string]any{
		"session_id": c.session,
		"block_id":   block,
		"args":       map[string]any{"columns": ps.sent.w, "rows": ps.sent.h},
	}, func(json.RawMessage, error) {
		// A refusal reaches handleAsyncErr; a lost call, reattach
		// (lostResize).
		c.post(func() {
			if c.sessionState != sess || c.sizing[block] != ps {
				return
			}
			delete(c.sizing, block)
			want, ok := c.sizes[block]
			if !ok || want == ps.sent && !ps.again {
				return
			}
			if ps.gen != c.gen || !c.online() {
				// The connection went before the answer came: the size
				// waiting was never sent. Forget it, so the next
				// settleView (a resumed reattach's) sends it.
				delete(c.sizes, block)
				c.sizesWaiting = true
				return
			}
			c.sendSize(block)
		})
	})
}

// sizesHeld reports whether panes' sizes wait (see sendSize's note):
// while a drag of a floating pane's box or of a border is in progress,
// and until the calls such drags sent are answered and their views
// shown (layerMove, splitResize), so that only the final size is sent.
//
// TODO: other bursts aren't held: the outer terminal being resized by
// dragging its window, or a resize-pane key held down, still resize the
// panes' terminals at each step (repro: zsh in a pane, drag the outer
// terminal's corner back and forth while typing).
func (c *Client) sizesHeld() bool {
	if d := c.mouse.drag; d != nil {
		switch d.owner.(type) {
		case *floatDrag, *borderDrag:
			return true
		}
	}
	return c.callsHold()
}

// callsHold reports whether calls a drag made hold the panes' sizes
// (sizesHeld): a resize_layer or resize_pane out, or answered with a
// revision the view hasn't reached, until claimTimeout after the last
// was sent or answered (an answer, or the view it names, may never
// come).
func (c *Client) callsHold() bool {
	if c.sessionState == nil || time.Since(c.holdAt) >= claimTimeout {
		return false
	}
	rev := uint64(0)
	if c.view != nil {
		rev = c.view.Revision
	}
	for _, m := range c.layerMoves {
		if m.gen == c.gen && (m.busy || rev < m.rev) {
			return true
		}
	}
	for _, st := range c.resizing {
		if st.gen == c.gen && (st.busy || rev < st.rev) {
			return true
		}
	}
	return false
}

// A drag holds the sizes, and a gesture the window's size, with no time
// limit: a button held still is a gesture going on, and a lost release
// shows itself (endStaleGesture). Only the calls' hold has a bound:
// holdCheck runs when it is up and sends what waited.

// armHoldCheck runs holdCheck when the calls' hold (callsHold) runs
// out, if it holds and holdCheck isn't due already.
func (c *Client) armHoldCheck() {
	if c.sizeHoldTimer == nil && c.callsHold() {
		c.sizeHoldTimer = c.after(claimTimeout-time.Since(c.holdAt), c.holdCheck)
	}
}

// holdCheck sends the sizes that waited, if nothing holds them now, and
// otherwise runs again when the calls' hold, if it holds, is up (a call
// sent or answered since moved it on).
func (c *Client) holdCheck() {
	c.sizeHoldTimer = nil
	c.resumeSizes()
	if c.sessionState != nil && c.sizesWaiting {
		c.armHoldCheck()
	}
}

// endHolds, after an input event, lays the window out again if the
// event ended the gesture that froze its size (gestureFreeze), and sends
// the sizes a drag it ended held.
func (c *Client) endHolds(wasFrozen bool) {
	if wasFrozen && !c.mouse.freeze.on {
		c.takeEnded()
	}
	c.resumeSizes()
}

// resumeSizes sends the sizes that waited for sizesHeld, once it has
// ended. The input handler and the loop's posted functions (answers)
// call it, which covers every way a hold ends: a release, a gesture
// abandoned, a drag dropped, an answer; a view that ends it sizes the
// panes itself (settleView).
func (c *Client) resumeSizes() {
	if c.sessionState == nil || !c.sizesWaiting || c.sizesHeld() || c.view == nil || c.lay == nil || !c.online() {
		return
	}
	c.sizePanes(blockOwners(c.view), c.ownLayout())
}

// blockOwners maps each block in v's windows to its owner, "" for none.
func blockOwners(v *rex.View) map[string]string {
	owners := map[string]string{}
	for _, w := range v.Windows {
		for _, l := range w.Layers {
			for _, b := range l.Blocks {
				owners[b.BlockID] = b.Owner
			}
		}
	}
	return owners
}

// claimReason is why trex claims the visible panes (see claim).
type claimReason int

const (
	claimNone      claimReason = iota
	claimAttach                // the user attached
	claimReconnect             // a new client after a reconnect
	claimUse                   // the user used this client (see use)
)

// claimMode is how trex claims for why under the window-size option
// windowSize: own_block's mode, or "" for no claim. It is the one place
// the size policy decides.
//
//   - latest (the default, as in tmux): attach and use take the visible
//     panes, so they follow the client used last.
//   - manual: nothing takes. Attach only requests the panes nobody owns,
//     so a lone client still gets sized panes; use claims nothing, and
//     panes another client owns stay at its size. Setting latest again
//     takes them at the next use.
//
// Either way a new client after a reconnect only requests. trex refuses
// the other values (internal/options, trexOptions), so windowSize is
// one of the two.
func claimMode(why claimReason, windowSize string) string {
	manual := windowSize == "manual"
	switch why {
	case claimAttach:
		if manual {
			return "request"
		}
		return "take"
	case claimUse:
		if manual {
			return ""
		}
		return "take"
	case claimReconnect:
		return "request"
	}
	return ""
}

// claimTimeout is how long a take stays pending at most (see claim).
// A variable so tests can name it.
var claimTimeout = 3 * time.Second

// pendingTake is a take trex sent: the owner the view showed for the
// block then, and when.
type pendingTake struct {
	owner string
	at    time.Time
}

// claim claims the visible panes for why, with claimMode's mode for the
// window-size option.
//
// trex claims blocks (session.own_block) only when the user attaches, or
// uses this client (see use); then, under window-size latest, it takes
// the visible panes. A new
// client after a reconnect only requests what nobody owns. A view change
// never claims: a block trex created is already its own, since the
// server makes the creator the owner. A take still pending is not sent
// again until the view shows the block's owner changed, the server
// refuses it, the connection is replaced, or claimTimeout passes.
//
// A pane trex owns is never claimed, nor one whose take is pending;
// "request" asks only for panes nobody owns, and isn't pending, since
// nothing sends it again.
func (c *Client) claim(why claimReason, owners map[string]string, lay *layout.Result) {
	mode := claimMode(why, c.opt.String("window-size"))
	if mode == "" {
		return
	}
	var ids []string
	for _, lp := range lay.Panes {
		id, o := lp.BlockID, owners[lp.BlockID]
		if o == c.clientID || c.taking(id) || mode == "request" && o != "" {
			continue
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return
	}
	if win := c.activeWindow(); mode == "take" && win != nil && c.lay != nil && c.lay.Outside() && c.layWin == win.WindowID {
		// Hold the size drawn while the take is pending (otherSize).
		if w, h, ok := c.otherSize(win); ok {
			c.held[win.WindowID] = size{w, h}
			c.after(claimTimeout, c.takeEnded)
		}
	}
	c.link.Go("session.own_block", map[string]any{"session_id": c.session, "block_ids": ids, "mode": mode})
	if mode == "take" {
		for _, id := range ids {
			c.pending[id] = pendingTake{owner: owners[id], at: time.Now()}
		}
	}
}

// taking reports whether trex's take of block is pending.
func (c *Client) taking(block string) bool {
	p, ok := c.pending[block]
	return ok && time.Since(p.at) < claimTimeout
}

// settleTakes forgets the pending takes the view has answered: the
// block's owner changed since the take was sent (to trex or to another
// client), or the block is gone; and those past claimTimeout.
func (c *Client) settleTakes(owners map[string]string) {
	for id, p := range c.pending {
		if o, ok := owners[id]; !ok || o != p.owner || !c.taking(id) {
			delete(c.pending, id)
		}
	}
	if len(c.pending) == 0 {
		clear(c.held)
	}
}

// Bounds on use's debts (see expireUse). Variables so tests can name
// them.
var (
	// owedTimeout is how long after the last reply a claim waits for its
	// view: longer than a fetch with all its retries takes (fetchView),
	// so it is dropped only when the view isn't coming.
	owedTimeout = time.Minute
	// viewCallTimeout is how long goView calls may stay unanswered on a
	// live connection before they are written off. The server holds a
	// call behind an ordered one still running, such as an action from
	// the configuration waiting on a prompt, which "can be minutes"
	// (llms.txt); this is generously longer.
	viewCallTimeout = 10 * time.Minute
)

// expireUse writes off goView calls unanswered past viewCallTimeout, and
// drops a claim owed whose view hasn't come within owedTimeout of the
// last answer (a result or a refusal) once no call is outstanding, so
// its clock runs only while it waits for the view alone; while a call is
// outstanding, the write-off bounds it. It logs each. It only ever
// cancels a claim, never makes one: the user's next use claims anyway.
func (c *Client) expireUse() {
	now := time.Now()
	if c.viewCalls > 0 && now.Sub(c.viewSent) >= viewCallTimeout {
		log.Printf("ownership: %d view-changing calls unanswered for %v: written off", c.viewCalls, viewCallTimeout)
		c.viewCalls = 0
		c.viewEpoch++
	}
	if c.owed && c.viewCalls == 0 && now.Sub(c.answeredAt) >= owedTimeout {
		log.Printf("ownership: the view a command made didn't come within %v of its last answer: claim dropped", owedTimeout)
		c.owed, c.owedRev, c.owedSeq = false, 0, 0
	}
}

// use is the user using this client, which makes trex take the panes it
// shows, so that they follow the client used last, like tmux's
// window-size latest (under window-size manual use takes nothing: see
// claimMode). These are use, and nothing else:
//
//   - a key forwarded to the pane, a paste forwarded to the pane, and
//     send-prefix run by the user here (Source.isUse): use takes the
//     panes shown now, before the input is sent, so that it arrives at
//     trex's size;
//   - a view-changing call (goView) of a command the user ran here, from
//     a root or prefix key binding (SrcKey) or a prompt's accepted
//     template (SrcPrompt): once the server has answered every such
//     call, trex takes the panes of the first view at or past the
//     revision the replies named, or for a reply naming none, of a view
//     fetched after it (viewAnswered, fetchView), so a window switch made
//     here takes the window it shows. A call the server
//     accepts that changes nothing takes the panes shown, as a key does;
//     a refused one takes nothing, and one lost with the connection
//     claims once at a resumed attach view. A command that makes no such
//     call (copy-mode, refresh-client, opening a prompt, one that fails
//     here) takes nothing;
//   - a wheel notch over a pane, whatever it does there (goes to the
//     program, enters or scrolls copy mode, or nothing): use takes the
//     panes shown before it is handled. One a message or an overlay
//     takes isn't;
//   - a mouse press forwarded to a pane's program
//     (send-keys -M, or an event on a pane that no root binding takes):
//     use takes the panes shown before it is sent, as for a key; and a
//     click that focuses a pane (select-pane -t =) or selects a window,
//     which is a view-changing call of a binding run by a press
//     (SrcKey, from any table). A click on a pane another client owns
//     takes it exactly as a typed key does. Mouse motion and releases
//     never are;
//   - a click on a floating pane, even one already focused and in
//     front, which sends nothing (select-pane);
//   - a drag of a border or of a floating pane: its box moved or
//     resized, its split moved, an Alt-drag that moves it, a Ctrl-drag
//     that makes one (floatdrag.go, borderdrag.go): use takes the panes
//     shown when the drag starts, though its calls are a motion's. The
//     window keeps the size drawn at the press until the release
//     (gestureFreeze);
//
// A known limit: a key forwarded to the pane goes first to the user's Rex
// configuration, whose Lua bindings may act on it, such as by switching
// windows on the server. trex took the panes it showed when the key was
// typed, and doesn't claim the window that key leads to until the next
// use.
//
// Not use: keys a pane mode or an overlay consumes (copy-mode motion,
// typing in a prompt); commands run from a pane mode's key table by a
// key, or from a prompt such a key opened (SrcModeKey); mouse motion and
// releases, and the bindings they run (SrcModeKey); a click on a pane in
// copy mode that is already focused; and the config (SrcConfig). Without a connection use does nothing: the input is
// dropped, and a reconnect claims as it does.
//
// use also gives blocks whose streams failed another try (retryFailed).
//
// use marks the frame dirty only if it changed something shown: the
// layout, the panes (a failed stream given another try shows
// "connecting…"), or whatever settleView marks itself. What
// its claims change comes back as a view, which redraws. So a key that
// is only forwarded draws no frame and delays none: its echo, when the
// program writes it, is drawn at once (see loop).
func (c *Client) use() {
	if !c.online() {
		return
	}
	// The view and the size don't change here, so neither do the bells
	// (settleBells clears only the active window's, which never rings,
	// and those of windows gone).
	dirty, lay, panes := c.dirty, c.lay, maps.Clone(c.panes)
	c.dirty = false
	c.retryFailed()
	c.claimWhy = claimUse
	c.settleView()
	if !maps.Equal(panes, c.panes) || !lay.Equal(c.lay) {
		c.dirty = true
	}
	c.dirty = c.dirty || dirty
}

// goView sends a command's call that may change the view. It is the one
// way commands send one. For a command the user ran here (Source.isUse),
// it counts the call until its reply (GoThen), which makes trex claim the
// view the call made (see use); otherwise, and without a connection, it
// is a plain Go.
func (x *Ctx) goView(method string, payload any) { x.goViewThen(method, payload, nil) }

// goViewThen is goView, and then, if not nil, is told how the call
// ended, once, on the loop, whatever the Source: its result or the
// server's refusal (an *rex.APIError, which handleAsyncErr also shows);
// rex.ErrConnLost for a call the connection lost; errNoConn for one
// made with no connection; or errViewReplaced, without the result, once
// the connection or the session state is not the one the call was sent
// on, so that nothing acts on a stale answer believing it fresh. A lost
// call is told rex.ErrConnLost whether or not the connection has been
// replaced since.
//
// then runs before the call is uncounted (viewAnswered): a counted call
// then sends keeps a call out, so a chain of calls, which is one
// command, claims once, at the view its last reply names (see use). A
// call then sends also holds the list this call holds (Client.holding),
// so the rest of the list waits for the whole chain (waitView), which
// is told of this call's end next.
//
// It reports whether the call is counted (see use).
func (x *Ctx) goViewThen(method string, payload any, then func(result json.RawMessage, err error)) bool {
	c := x.c
	c.focusing.block = "" // any view-changing call may move focus (pendingFocus)
	counted := x.Src.isUse() && c.online()
	hold := x.holdFor() // the list this call holds (waitView), if any
	if !counted && then == nil && hold == nil {
		c.link.Go(method, payload)
		return false
	}
	if counted {
		c.expireUse()
		c.viewCalls++
		c.viewSent = time.Now()
	}
	gen, sess, epoch := c.gen, c.sessionState, c.viewEpoch
	var cmd uint64
	if hold != nil {
		cmd = hold.cmd
	}
	c.link.GoThen(method, payload, func(result json.RawMessage, err error) {
		c.post(func() {
			c.traceCause("reply")
			r, e := result, err
			if !errors.Is(err, rex.ErrConnLost) && (c.gen != gen || c.sessionState != sess) {
				r, e = nil, errViewReplaced
			}
			if then != nil {
				prev := c.holding
				c.holding.r, c.holding.cmd = hold, cmd // a call then sends holds the list too
				then(r, e)
				c.holding = prev
			}
			if hold != nil {
				c.viewOutcome(hold, cmd, r, e)
			}
			if counted {
				c.viewAnswered(gen, sess, epoch, result, err)
			}
		})
	})
	return counted
}

// errViewReplaced is what goViewThen's then is told for a call whose
// connection or session state was replaced before its answer reached
// the loop.
var errViewReplaced = errors.New("connection or session replaced")

// viewAnswered takes the reply to a goView call made on connection gen
// for session state sess in epoch; a reply for an older one is dropped,
// since reattach or setSession started over, or expireUse wrote it off.
// An accepted call owes a claim at the revision its reply names, or, for
// a reply that names none (as client.action's), at the view a fetch sent
// after the reply brings, since the reply shows the call's effect is in:
// it sends that fetch, and one already out doesn't count. A refused call
// owes nothing. Every answer moves answeredAt. A lost one stays
// counted: the connection has ended, and its loss may reach the loop
// before connLost does, so reattach settles it, claiming once at a
// resumed attach view (see reattach).
func (c *Client) viewAnswered(gen uint64, sess *sessionState, epoch uint64, result json.RawMessage, err error) {
	if c.gen != gen || c.sessionState != sess || c.viewEpoch != epoch || c.viewCalls == 0 || errors.Is(err, rex.ErrConnLost) {
		return
	}
	c.viewCalls--
	c.answeredAt = time.Now()
	if err == nil {
		var r struct {
			Revision *uint64 `json:"revision"`
		}
		if json.Unmarshal(result, &r) == nil && r.Revision != nil {
			c.owed, c.owedRev = true, max(c.owedRev, *r.Revision)
		} else {
			c.owed, c.owedSeq = true, c.fetchSeq+1
			c.fetchView()
		}
	}
	if c.takeOwed() {
		c.claimWhy = claimUse
		c.applyView()
	}
}

// takeOwed reports whether the claim owed is due: no goView call is
// outstanding and the view has reached the revision owed and the fetch
// owed (owedSeq), within the bounds (expireUse). It clears the debt if so.
func (c *Client) takeOwed() bool {
	c.expireUse()
	if !c.owed || c.viewCalls > 0 || c.view.Revision < c.owedRev || c.viewSeq < c.owedSeq {
		return false
	}
	c.owed, c.owedRev, c.owedSeq = false, 0, 0
	return true
}

// open opens block's stream off the loop, on the current connection, and
// reads it until it ends. Everything the goroutine uses is read here, on
// the loop.
func (c *Client) open(block string) {
	c.opening[block] = true
	l, session, sess, gen, ctx := c.link, c.session, c.sessionState, c.gen, c.ctx
	openedCh, chunkCh, tr := c.openedCh, c.chunkCh, c.tr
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
			var at time.Time
			if tr != nil {
				at = time.Now()
			}
			select {
			case chunkCh <- chunk{block: block, stream: s, data: data, err: err, at: at}:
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
	c.traceCause("opened")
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
	c.motionChanged()
}

// handleChunk feeds a chunk to its pane. A stream that ends for good
// leaves a paneState with the error, shown in the pane. The failure never
// reopens it by itself: retryFailed does, on the next forwarded input, view
// change, resize, or reconnect, so a block that keeps failing is opened
// once per such event. But a stream opened on an older connection is
// opened again on the current one at once, since it may have failed only
// because its connection was gone; that happens once per connection.
func (c *Client) handleChunk(ch chunk) {
	if c.tr != nil {
		c.traceChunk(ch)
	}
	ps := c.panes[ch.block]
	if ps == nil || ps.p == nil || ps.stream != ch.stream {
		return
	}
	if rs, ok := ch.err.(*rex.RestartError); ok {
		// The stream started over with a new snapshot: rebuild the pane.
		log.Printf("stream %s: %v", ch.block, rs)
		ps.p.Close()
		c.dirty = true
		ps.motion = false
		c.motionChanged()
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
		c.motionChanged()
		if ps.gen != c.gen {
			delete(c.panes, ch.block)
			c.applyView()
			return
		}
		c.panes[ch.block] = &paneState{err: ch.err, gen: ps.gen}
		c.paneFailed(ch.block, ps.upSince)
		return
	}
	now := time.Now()
	was := held(ps.p, now)
	cols, rows := ps.p.Cols, ps.p.Rows
	if err := ps.p.Feed(ch.data); err != nil {
		log.Printf("feed %s: %v", ch.block, err)
		ps.err = err
	}
	// TODO: only a pane the layout shows counts, so a size change of one
	// the other client's small layout hides waits for the next view.
	if (ps.p.Cols != cols || ps.p.Rows != rows) && c.lay != nil && c.lay.Shown(ch.block) {
		// Another client's size of the window comes from its panes'
		// sizes (otherSize): settle the view again if this one changes
		// the layout, so trex sizes what it owns there for it.
		if win := c.activeWindow(); win != nil && !c.layoutFor(win).Equal(c.lay) {
			c.applyView()
		}
	}
	delete(c.mouse.stale, ch.block) // its mirror has news (mouseFresh)
	c.paneMotion(ch.block, ps)
	if ps.p.Captured {
		c.armHoldTimer()
	}
	if ps.err == nil && was && held(ps.p, now) && !ps.p.Captured {
		// Its program holds its output, and the pane shows the frame
		// it held before this chunk: nothing shown changed.
		// TODO: nor is the terminal title (set-titles) or a format
		// reading the mirror redrawn, until the hold ends or something
		// else draws. Repro: a program that sets its title inside a
		// long synchronized update.
		if tr := c.tr; tr != nil {
			tr.begin(now, "wait").s("why", "hold").b("f", ch.block == c.focusedBlock()).end()
		}
		return
	}
	c.dirty = true
	if !held(ps.p, now) {
		c.echoed(ch.block, ps, now)
	}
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
// the applyView that follows opens them again: on a forwarded key or
// paste (use), a view change, a resize, or a reconnect, never because of a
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
