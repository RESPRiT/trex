package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/RESPRiT/trex/internal/rex"
)

// fakeLink stands in for a control connection. It records Go calls and
// answers Call from canned replies. A link from a fakeRex is a connection
// to that fake server: it carries a reconnect token, its calls act on the
// server's state, it opens fake streams, and it reconnects through it.
// One from newFakeLink has no server behind it.
//
// A link that has ended (dropped, abandoned, or closed) refuses Go, Call,
// and OpenTerminal and fails the test: nothing should use a stale link.
type fakeLink struct {
	srv      *fakeRex // nil without a server
	t        *testing.T
	clientID string

	mu       sync.Mutex
	calls    []call
	requests []call
	replies  map[string]string // method -> JSON result
	errs     map[string]error
	hang     map[string]bool // Call never answers these, until its ctx ends
	// answerFn, if set for a method, answers its Calls from their payload,
	// off the link's lock: it may block.
	answerFn map[string]func(payload []byte) (string, error)
	err      error // why the connection ended
	resumed  bool
	// maxMessage is MaxMessageBytes, 0 for the floor (65536).
	maxMessage int
	token      string
	ended      bool // dropped, abandoned, or closed
	replaced   bool // a Reconnect from it succeeded
	closes     int  // closed with a close frame: the client left
	abandons   int  // dropped without one
	// holdReplies leaves Go calls unanswered, so that a drop loses them:
	// LostCalls lists them once Events is closed, as rex.Conn does.
	holdReplies bool
	unanswered  []string
	lost        []string
	// holdOwn holds own_block calls unapplied, as a server that hasn't
	// got to them yet, until releaseOwn.
	holdOwn bool
	heldOwn []string
	// GoThen calls: thens lists their methods; refuse refuses a method
	// (to AsyncErrs and its then); holdView holds a method's calls
	// unapplied and unanswered until applyHeld and answerHeld. Calls
	// held, applied but unanswered, or held by holdReplies are lost when
	// the link ends, their thens told then.
	thens  []string
	refuse map[string]error
	// noRevision answers a method's GoThen calls with no revision.
	noRevision map[string]bool
	// gateView holds each session.view's answer, as the view was when
	// the call was made, until the test closes its channel in viewGates.
	gateView  bool
	viewGates []chan struct{}
	holdView  map[string]bool
	held      []thenCall
	applied   []thenCall
	waiting   []thenCall
	// closeBlock, if set, holds Close until it is closed, like a wedged
	// server. onClose, if set, is called first.
	closeBlock chan struct{}
	onClose    func()

	events    chan rex.Event
	asyncErrs chan error
}

// thenCall is a GoThen call the fake hasn't answered yet, with the
// revision it made once applied.
type thenCall struct {
	method string
	b      []byte
	then   func(json.RawMessage, error)
	rev    uint64
	win    string // the window a session.new_window made, its answer's window_id
}

func newFakeLink() *fakeLink {
	return &fakeLink{
		refuse:     map[string]error{},
		noRevision: map[string]bool{},
		holdView:   map[string]bool{},
		replies:    map[string]string{},
		errs:       map[string]error{},
		hang:       map[string]bool{},
		answerFn:   map[string]func([]byte) (string, error){},
		events:     make(chan rex.Event, 256),
		asyncErrs:  make(chan error, 64),
	}
}

var errFakeEnded = errors.New("fake: call on an ended link")

// errNoKeymap is what client.keymap gets from a fake that wasn't told how
// to answer it.
var errNoKeymap = errors.New("fake: no client.keymap reply")

// keymapSet reports whether the test set how to answer client.keymap.
// Call with l.mu held.
func (l *fakeLink) keymapSet() bool {
	_, reply := l.replies["client.keymap"]
	return reply || l.errs["client.keymap"] != nil || l.answerFn["client.keymap"] != nil || l.hang["client.keymap"]
}

// stale reports a use of an ended link. Call with l.mu held.
func (l *fakeLink) stale(what string) bool {
	if !l.ended {
		return false
	}
	if l.t != nil {
		l.t.Errorf("%s on an ended link (%s)", what, l.clientID)
	}
	return true
}

func (l *fakeLink) Go(method string, payload any) {
	b, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	l.mu.Lock()
	if l.stale("Go " + method) {
		l.lost = append(l.lost, method) // as rex.Conn
		l.mu.Unlock()
		return
	}
	l.calls = append(l.calls, call{method, string(b)})
	held := l.holdReplies
	if held {
		l.unanswered = append(l.unanswered, method)
	}
	if !held && method == "session.own_block" && l.holdOwn {
		l.heldOwn = append(l.heldOwn, string(b))
		held = true
	}
	l.mu.Unlock()
	if l.srv != nil && !held {
		l.srv.handleGo(l, method, b)
	}
}

// GoThen is Go that answers then: refused (refuse), held (holdView,
// holdReplies), or applied at once and answered with the revision after
// it, as the server does. Without a server it answers {}.
func (l *fakeLink) GoThen(method string, payload any, then func(json.RawMessage, error)) {
	b, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	l.mu.Lock()
	if l.stale("GoThen " + method) {
		// As rex.Conn: a call on an ended link is lost, and told so.
		l.lost = append(l.lost, method)
		l.mu.Unlock()
		then(nil, rex.ErrConnLost)
		return
	}
	l.calls = append(l.calls, call{method, string(b)})
	if method != "com.superlogical.terminal.resize" { // sendSize's, not a view call
		l.thens = append(l.thens, method)
	}
	tc := thenCall{method: method, b: b, then: then}
	switch {
	case l.holdReplies:
		l.unanswered = append(l.unanswered, method)
		l.waiting = append(l.waiting, tc)
		l.mu.Unlock()
		return
	case l.holdView[method]:
		l.held = append(l.held, tc)
		l.mu.Unlock()
		return
	}
	refused := l.refuse[method]
	l.mu.Unlock()
	if refused == nil && l.srv != nil {
		refused = l.srv.refusal(method, b)
	}
	if refused != nil {
		l.asyncErrs <- &rex.CallError{Method: method, Err: refused}
		then(nil, refused)
		return
	}
	tc = l.apply(tc)
	l.answer(tc)
}

// apply applies a GoThen call on the server and notes the revision after.
func (l *fakeLink) apply(tc thenCall) thenCall {
	if l.srv != nil {
		l.srv.handleGo(l, tc.method, tc.b)
		tc.rev = l.srv.revision()
		if tc.method == "session.new_window" {
			l.srv.mu.Lock()
			tc.win = fmt.Sprintf("nw%d", l.srv.newBlocks)
			l.srv.mu.Unlock()
		}
	}
	return tc
}

// answer answers an applied GoThen call with its revision.
func (l *fakeLink) answer(tc thenCall) {
	l.mu.Lock()
	bare := l.noRevision[tc.method]
	l.mu.Unlock()
	if l.srv == nil || bare {
		tc.then(json.RawMessage(`{}`), nil)
		return
	}
	if tc.win != "" {
		tc.then(json.RawMessage(fmt.Sprintf(`{"revision":%d,"window_id":%q}`, tc.rev, tc.win)), nil)
		return
	}
	tc.then(json.RawMessage(fmt.Sprintf(`{"revision":%d}`, tc.rev)), nil)
}

// applyHeld applies the calls holdView held, without answering them, and
// stops holding.
func (l *fakeLink) applyHeld() {
	l.mu.Lock()
	held := l.held
	l.held, l.holdView = nil, map[string]bool{}
	l.mu.Unlock()
	for _, tc := range held {
		tc = l.apply(tc)
		l.mu.Lock()
		l.applied = append(l.applied, tc)
		l.mu.Unlock()
	}
}

// answerHeld answers the calls applyHeld applied.
func (l *fakeLink) answerHeld() {
	l.mu.Lock()
	applied := l.applied
	l.applied = nil
	l.mu.Unlock()
	for _, tc := range applied {
		l.answer(tc)
	}
}

// releaseOne applies and answers the first call holdView held, and keeps
// holding the rest.
func (l *fakeLink) releaseOne() {
	l.mu.Lock()
	if len(l.held) == 0 {
		l.mu.Unlock()
		l.t.Errorf("releaseOne: nothing held")
		return
	}
	tc := l.held[0]
	l.held = l.held[1:]
	l.mu.Unlock()
	l.answer(l.apply(tc))
}

// releaseHeld applies and answers the calls holdView held.
func (l *fakeLink) releaseHeld() {
	l.applyHeld()
	l.answerHeld()
}

// thenMethods returns the methods sent with GoThen so far and forgets
// them.
func (l *fakeLink) thenMethods() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	m := l.thens
	l.thens = nil
	return m
}

// loseThens takes the GoThen calls the link hasn't answered as lost: in
// LostCalls, then their thens told, as rex.Conn does when the connection
// ends.
func (l *fakeLink) loseThens() {
	l.mu.Lock()
	var thens []thenCall
	for _, tc := range append(append(l.held, l.applied...), l.waiting...) {
		thens = append(thens, tc)
	}
	for _, tc := range append(l.held, l.applied...) {
		l.lost = append(l.lost, tc.method) // waiting ones are in unanswered
	}
	l.held, l.applied, l.waiting = nil, nil, nil
	l.mu.Unlock()
	for _, tc := range thens {
		tc.then(nil, rex.ErrConnLost)
	}
}

// releaseOwn applies the own_block calls holdOwn held, in order, and
// stops holding them.
func (l *fakeLink) releaseOwn() {
	l.mu.Lock()
	held := l.heldOwn
	l.heldOwn, l.holdOwn = nil, false
	ended := l.ended
	l.mu.Unlock()
	if ended {
		return
	}
	for _, b := range held {
		l.srv.handleGo(l, "session.own_block", []byte(b))
	}
}

func (l *fakeLink) Call(ctx context.Context, method string, payload, out any) error {
	b, _ := json.Marshal(payload)
	l.mu.Lock()
	if err := ctx.Err(); err != nil {
		// Done before the call was made, as a request's is once the loop
		// has ended (its context derives from the client's, canceled
		// before leave ends the link): rex.Conn fails it the same way.
		l.mu.Unlock()
		return err
	}
	if l.stale("Call " + method) {
		l.mu.Unlock()
		return errFakeEnded
	}
	if method == "client.keymap" && !l.keymapSet() {
		// The keymap fetch at loop start and reconnect is invisible to
		// tests that don't answer it: refused, and not recorded in
		// requests.
		l.mu.Unlock()
		return errNoKeymap
	}
	l.requests = append(l.requests, call{method, string(b)})
	if l.hang[method] {
		l.mu.Unlock()
		<-ctx.Done()
		return ctx.Err()
	}
	if err := l.errs[method]; err != nil {
		l.mu.Unlock()
		return err
	}
	if fn := l.answerFn[method]; fn != nil {
		l.mu.Unlock()
		reply, err := fn(b)
		if err != nil {
			return err
		}
		return json.Unmarshal([]byte(reply), out)
	}
	reply, ok := l.replies[method]
	l.mu.Unlock()
	if l.srv != nil {
		switch method {
		case "session.attach":
			var err error
			if reply, err = l.srv.attachReply(l.clientID, b); err != nil {
				return err
			}
			ok = true
		case "session.list":
			if reply, ok = l.srv.listReply(); !ok {
				return errors.New("fake: session.list not set")
			}
		case processMethod:
			return l.srv.process(b, out)
		// TODO: this decodes {} into leave's nil out and fails, so every
		// test exit with a focus logs "session.focus_window at exit:
		// json: Unmarshal(nil)" and no test can tell an answered exit
		// focus from a failed one (rex.Conn.Call accepts a nil out):
		// repro: TestOwnWindowLeaveDetach's log.
		case "session.focus_window": // at exit (leaveFocus)
			l.srv.handleGo(l, method, b)
			reply, ok = `{}`, true
		case "session.list_clients":
			reply, ok = l.srv.listClients(), true
		case "session.list_blocks":
			reply, ok = l.srv.listBlocks(), true
		case "session.destroy":
			if err := l.srv.destroy(); err != nil {
				return err
			}
			reply, ok = `{}`, true
		case "session.view":
			reply, ok = l.srv.viewReplyFor(b), true
			l.mu.Lock()
			var gate chan struct{}
			if l.gateView {
				gate = make(chan struct{})
				l.viewGates = append(l.viewGates, gate)
			}
			l.mu.Unlock()
			if gate != nil {
				select {
				case <-gate:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
		}
	}
	if !ok {
		return errors.New("no reply for " + method)
	}
	return json.Unmarshal([]byte(reply), out)
}

func (l *fakeLink) Events() <-chan rex.Event { return l.events }
func (l *fakeLink) AsyncErrs() <-chan error  { return l.asyncErrs }
func (l *fakeLink) Resumed() bool            { return l.resumed }

func (l *fakeLink) MaxMessageBytes() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return max(l.maxMessage, rex.MinMessageBytes)
}

func (l *fakeLink) LostCalls() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.lost...)
}

func (l *fakeLink) Err() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.err
}

// end marks the link ended; it reports false if it already was.
func (l *fakeLink) end() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	was := l.ended
	l.ended = true
	return !was
}

// Close leaves: the server ends the client.
func (l *fakeLink) Close() error {
	if l.onClose != nil {
		l.onClose()
	}
	if l.closeBlock != nil {
		<-l.closeBlock
	}
	l.mu.Lock()
	l.closes++
	l.mu.Unlock()
	if l.end() {
		l.loseThens()
		if l.srv != nil {
			l.srv.leave(l)
		}
	}
	return nil
}

// Abandon drops the connection; the server keeps the client.
func (l *fakeLink) Abandon() {
	l.mu.Lock()
	l.abandons++
	l.mu.Unlock()
	if l.end() {
		l.loseThens()
		if l.srv != nil {
			l.srv.lost(l)
		}
	}
}

func (l *fakeLink) OpenTerminal(ctx context.Context, session, block string) (stream, uint64, error) {
	// Checked under the lock, as the end is made, two opens that raced
	// an end are refused, as the real link would refuse them, and are no
	// failure (one may come after its test has completed, when failing
	// the test would panic): one whose ctx has ended, since the client's
	// context ends before leave ends the link; and one on a link the
	// test dropped (dropWith, which sets err), which the client can't
	// foresee and handleOpened sorts out. An open on a link the client
	// itself closed or abandoned, with a live ctx, is a use of a stale
	// link and fails the test. Only dropWith sets err, so a link the test
	// dropped stays exempt even if the client abandons it afterwards.
	l.mu.Lock()
	if err := ctx.Err(); err != nil {
		l.mu.Unlock()
		return nil, 0, err
	}
	if l.ended && l.err != nil {
		err := l.err
		l.mu.Unlock()
		return nil, 0, err
	}
	stale := l.stale("OpenTerminal " + block)
	l.mu.Unlock()
	if stale {
		return nil, 0, errFakeEnded
	}
	if l.srv == nil {
		return nil, 0, errors.New("fake link without a server")
	}
	return l.srv.open(ctx, block)
}

var (
	errFakeAlive      = errors.New("fake: Reconnect on a link that hasn't ended")
	errFakeSuperseded = errors.New("fake: Reconnect on a link already reconnected from")
)

// Reconnect is rex.Conn.Reconnect's contract: it fails on a link that
// hasn't ended or that was already reconnected from, and sends the link's
// token.
func (l *fakeLink) Reconnect(ctx context.Context) (link, error) {
	if l.srv == nil {
		return nil, errors.New("fake link without a server")
	}
	l.mu.Lock()
	ended, replaced, token := l.ended, l.replaced, l.token
	l.mu.Unlock()
	switch {
	case replaced:
		return nil, errFakeSuperseded
	case !ended:
		return nil, errFakeAlive
	}
	n, err := l.srv.dial(ctx, token)
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	l.replaced = true
	l.mu.Unlock()
	return n, nil
}

// drop ends the connection, as a dropped control connection does: Go
// calls still unanswered become LostCalls, then Events closes.
func (l *fakeLink) drop() { l.dropWith(errors.New("dropped")) }

// dropWith is drop with err as the reason.
func (l *fakeLink) dropWith(err error) {
	l.mu.Lock()
	if l.ended {
		l.mu.Unlock()
		panic("drop of an ended link")
	}
	l.ended = true
	l.err = err
	l.lost, l.unanswered = l.unanswered, nil
	l.mu.Unlock()
	l.loseThens()
	l.mu.Lock()
	close(l.events)
	l.mu.Unlock()
	if l.srv != nil {
		l.srv.lost(l)
	}
}

// emit sends an event, unless the link has ended.
func (l *fakeLink) emit(ev rex.Event) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ended {
		return
	}
	select {
	case l.events <- ev:
	default:
		if l.t != nil {
			l.t.Errorf("event buffer full on %s", l.clientID)
		}
	}
}

// isEnded reports whether the link has ended (dropped, abandoned, or
// closed).
func (l *fakeLink) isEnded() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.ended
}

// sent returns the Go calls so far and forgets them.
func (l *fakeLink) sent() []call {
	l.mu.Lock()
	defer l.mu.Unlock()
	calls := l.calls
	l.calls = nil
	return calls
}

func (l *fakeLink) closed() (closes, abandons int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.closes, l.abandons
}

func (l *fakeLink) requested() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var m []string
	for _, r := range l.requests {
		m = append(m, r.Method)
	}
	return m
}

// dialStep is how the fake server answers one reconnect. By default it
// continues the client if its token is live, like the real server.
type dialStep struct {
	err        error  // fail the dial with this
	hang       bool   // never answer: wait for the caller's ctx
	forget     bool   // forget every client and owner first, as a restarted server does
	gone       bool   // the session no longer exists
	attachErr  error  // fail session.attach with this
	hangAttach bool   // session.attach never answers
	revision   uint64 // jump the view's revision to this, as a restarted server does
}

// Budgets: more dials and opens than any test needs from a client that
// paces them, and few enough that one that doesn't fails at once.
const (
	testDialBudget = 200
	testOpenBudget = 100
)

// keepClient is how long the fake server keeps a client whose connection
// dropped, as the real one does.
const keepClient = 60 * time.Second

var errOverBudget = errors.New("fake server: budget spent")

// fakeRex is a fake Rex server behind fakeLinks. It keeps clients by
// reconnect token for keepClient after their connection drops, and
// ownership as the real server does (checked on rex 0.1.0-preview.25):
//
//   - own_block "take" makes the caller the owner; "request" only of
//     blocks with none; an ID that isn't a block fails it with
//     bad_request, changing nothing. Either puts the caller in line. A
//     call that changes no owner emits nothing.
//   - A client that creates a block (new_split, new_window) owns it.
//   - A block whose owner drops or leaves passes to the connected client
//     in line that claimed it most recently, takes ahead of requests, or
//     to nobody. A dropped owner that resumes gets it back, even from the
//     client it passed to, unless someone claimed it since.
//   - resize applies at once if the caller owns the block or nobody
//     does, and is kept as the caller's size; a client that becomes the
//     owner gets its kept size applied.
//
// Clients other than links (setOwner's) count as connected. Each change
// emits session_view_changed with the next revision to every live link,
// and the first window's label names the revision. It answers reconnects from a
// script, opens fake streams, and enforces dial and open budgets: the call
// that spends one fails the test and quits the client, so a client that
// loops ends at once, with bounded memory, even on the fake clock.
type fakeRex struct {
	t *testing.T
	c *Client

	mu       sync.Mutex
	plan     []dialStep // the next dials, in order; then dflt
	dflt     dialStep
	dials    []time.Time
	canceled int // dials that hung until their ctx ended
	links    []*fakeLink
	clients  map[string]string    // live token -> client ID
	lostAt   map[string]time.Time // client -> when its connection dropped
	tokens   int
	newIDs   int

	layout rex.View          // windows and blocks; Revision is the first revision
	owners map[string]string // block -> owner, "" for none
	lostBy map[string]string // block -> the client whose drop lost it, until someone claims it
	line   map[string][]lineEntry
	rev    uint64

	size      map[string]size            // block -> its terminal's size
	desired   map[string]map[string]size // block -> client -> the size it last requested
	keys      []keyAt                    // client.key calls, with the focused block's size then
	newBlocks int
	// paneCalls models block.close, session.focus_block and
	// session.zoom_block, and the not_found for a block not in the view
	// (refusal); without it they change nothing.
	paneCalls bool
	// holdEvents holds session_view_changed until releaseEvents, so a
	// reply can arrive before the event for its change.
	holdEvents bool

	opens     map[string]int
	openTimes map[string][]time.Time
	openErr   map[string]error         // fail every open of a block
	openHold  map[string]chan struct{} // hold the next open of a block until closed
	streams   map[string][]*fakeStream // every stream opened, by block
	spent     bool
	// closeBlock, if set, holds Close on the connections dials make.
	closeBlock chan struct{}
	// streamHold and onStreamClose go to the streams opened from now on
	// (fakeStream).
	streamHold    chan struct{}
	onStreamClose func()
	// procs is each terminal block's foreground process name, as the
	// process method answers it ("" for none: foreground null); a block
	// not in it is refused. procCalls lists the blocks asked, in order.
	procs     map[string]string
	procCalls []string
	procGen   uint64
	// labeled is the windows set_window_label gave a label, which the
	// first window's revision label doesn't replace (view).
	labeled map[string]bool
	// others are the clients session.list_clients lists after the live
	// links' (each a trex, as a server lists them: client_id and info),
	// as JSON objects: another kind of client, say. destroyed counts
	// session.destroy calls, each of which ends the session for every
	// link (session_destroyed); gone is set once one has.
	others    []string
	destroyed int
	gone      bool
	// detached is the blocks in the session but in no window
	// (session.detach_block, or session.new_block not yet placed), which
	// session.list_blocks lists and the view doesn't.
	detached []string
	// sessions is session.list's answer (nil: refused); otherSessions are the
	// views of the sessions other than "sess", by ID, which session.attach
	// gives (an ID in neither is session_not_found, once otherSessions is set);
	// attaches lists the session.attach calls' sessions, in order. The
	// layout, owners and the rest are "sess"'s alone.
	sessions      []rex.SessionInfo
	otherSessions map[string]rex.View
	attaches      []string
}

func newFakeRex(t *testing.T, c *Client) *fakeRex {
	l := *testView()
	l.Revision = 10
	return &fakeRex{
		t:         t,
		c:         c,
		clients:   map[string]string{},
		lostAt:    map[string]time.Time{},
		layout:    l,
		owners:    map[string]string{},
		lostBy:    map[string]string{},
		line:      map[string][]lineEntry{},
		size:      map[string]size{},
		desired:   map[string]map[string]size{},
		opens:     map[string]int{},
		openTimes: map[string][]time.Time{},
		openErr:   map[string]error{},
		openHold:  map[string]chan struct{}{},
		streams:   map[string][]*fakeStream{},
	}
}

// start takes the owners and revision from the layout. loopClient calls
// it after the test's setup.
func (f *fakeRex) start() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rev = f.layout.Revision
	for _, w := range f.layout.Windows {
		for _, l := range w.Layers {
			for _, b := range l.Blocks {
				f.owners[b.BlockID] = b.Owner
				if b.Owner != "" {
					f.joinLine(b.BlockID, b.Owner, true)
				}
			}
		}
	}
}

// budget counts one dial or open against max, and reports whether it is
// within it. Call with f.mu held.
func (f *fakeRex) budget(n, max int, what string) bool {
	if n <= max {
		return true
	}
	if !f.spent {
		f.spent = true
		f.t.Errorf("the client made more than %d %s: it isn't pacing them", max, what)
		f.c.post(func() { f.c.quit = errOverBudget })
	}
	return false
}

func (f *fakeRex) setPlan(dflt dialStep, plan ...dialStep) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dflt, f.plan = dflt, plan
}

// view returns the view as session.view shows it now. Call with f.mu held.
func (f *fakeRex) view() rex.View {
	var v rex.View
	b, _ := json.Marshal(f.layout)
	json.Unmarshal(b, &v)
	v.Revision = f.rev
	if len(v.Windows) > 0 && !f.labeled[v.Windows[0].WindowID] {
		v.Windows[0].Label = fmt.Sprintf("one-%d", f.rev)
	}
	for wi := range v.Windows {
		for li := range v.Windows[wi].Layers {
			bs := v.Windows[wi].Layers[li].Blocks
			for bi := range bs {
				bs[bi].Owner = f.owners[bs[bi].BlockID]
			}
		}
	}
	return v
}

// changed bumps the revision and tells every live link, unless events
// are held (holdEvents). Call with f.mu held.
func (f *fakeRex) changed() {
	f.rev++
	if f.holdEvents {
		return
	}
	f.emitChanged()
}

// emitChanged sends session_view_changed with the revision to every live
// link. Call with f.mu held.
func (f *fakeRex) emitChanged() {
	p, _ := json.Marshal(map[string]any{"revision": f.rev})
	ev := rex.Event{Session: "sess", Type: "session_view_changed", Payload: p}
	for _, l := range f.links {
		l.emit(ev)
	}
}

// viewReplyFor is session.view's answer for the session the payload
// names: one of otherSessions as set, else "sess"'s.
func (f *fakeRex) viewReplyFor(payload []byte) string {
	var a struct {
		SessionID string `json:"session_id"`
	}
	json.Unmarshal(payload, &a)
	f.mu.Lock()
	o, ok := f.otherSessions[a.SessionID]
	f.mu.Unlock()
	if ok {
		b, _ := json.Marshal(o)
		return string(b)
	}
	return f.viewReply()
}

// requestsOf returns the payloads of the Calls of method so far.
func (l *fakeLink) requestsOf(method string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, r := range l.requests {
		if r.Method == method {
			out = append(out, r.Payload)
		}
	}
	return out
}

func (f *fakeRex) viewReply() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, _ := json.Marshal(f.view())
	return string(b)
}

func (f *fakeRex) attachReply(clientID string, payload []byte) (string, error) {
	var a struct {
		SessionID string `json:"session_id"`
	}
	json.Unmarshal(payload, &a)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.attaches = append(f.attaches, a.SessionID)
	v := f.view()
	if a.SessionID != "sess" && f.otherSessions != nil {
		o, ok := f.otherSessions[a.SessionID]
		if !ok {
			return "", &rex.APIError{Code: "session_not_found", Message: "session not found", Status: 404}
		}
		v = o
	}
	b, _ := json.Marshal(v)
	return fmt.Sprintf(`{"client_id":%q,"view":%s}`, clientID, b), nil
}

// listReply is session.list's answer from sessions, false if unset.
func (f *fakeRex) listReply() (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sessions == nil {
		return "", false
	}
	b, _ := json.Marshal(map[string]any{"sessions": f.sessions})
	return string(b), true
}

// listClients answers session.list_clients as a Rex server does
// (checked on rex 0.1.0-preview.25): each live link, which is a trex,
// in the order it connected, then others. Each trex's info is what its
// hello said.
func (f *fakeRex) listClients() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var cs []string
	for _, l := range f.links {
		if !l.isEnded() {
			cs = append(cs, fmt.Sprintf(`{"client_id":%q,"principal":{"kind":"peer","transport":"unix","display":"uid 1000"},"info":{"kind":"app","name":"trex","version":"0.0.1-dev"},"connected_at":"2026-01-01T00:00:00Z","connection_state":"connected"}`, l.clientID))
		}
	}
	cs = append(cs, f.others...)
	return `{"clients":[` + strings.Join(cs, ",") + `]}`
}

// listBlocks answers session.list_blocks in the shape of rex's protocol
// reference (llms.txt): every block in a window, placed, and every
// detached one, sorted by block_id.
func (f *fakeRex) listBlocks() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	type entry struct {
		BlockID   string `json:"block_id"`
		Label     string `json:"label"`
		Placement string `json:"placement"`
		WindowID  string `json:"window_id,omitempty"`
		Owner     string `json:"owner,omitempty"`
	}
	bs := []entry{}
	for _, w := range f.layout.Windows {
		for _, l := range w.Layers {
			for _, b := range l.Blocks {
				bs = append(bs, entry{b.BlockID, "shell", "placed", w.WindowID, f.owners[b.BlockID]})
			}
		}
	}
	for _, b := range f.detached {
		bs = append(bs, entry{b, "shell", "detached", "", f.owners[b]})
	}
	slices.SortFunc(bs, func(a, b entry) int { return strings.Compare(a.BlockID, b.BlockID) })
	out, _ := json.Marshal(map[string]any{"blocks": bs})
	return string(out)
}

// destroy is session.destroy: the session ends, every link told
// (session_destroyed); a second fails with session_not_found.
func (f *fakeRex) destroy() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.destroyed++
	if f.gone {
		return &rex.APIError{Code: "session_not_found", Message: "session not found", Status: 404}
	}
	f.gone = true
	f.layout.Windows, f.layout.ActiveWindowID = nil, ""
	f.detached = nil
	ev := rex.Event{Session: "sess", Type: "session_destroyed", Payload: json.RawMessage(`{"session_id":"sess"}`)}
	for _, l := range f.links {
		l.emit(ev)
	}
	return nil
}

// destroys reports how many session.destroy calls the server had.
func (f *fakeRex) destroys() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.destroyed
}

// process answers a process call: the block's foreground process from
// procs, or a refusal for a block not in it.
func (f *fakeRex) process(payload []byte, out any) error {
	var a struct {
		BlockID string `json:"block_id"`
	}
	json.Unmarshal(payload, &a)
	f.mu.Lock()
	f.procCalls = append(f.procCalls, a.BlockID)
	name, ok := f.procs[a.BlockID]
	f.mu.Unlock()
	if !ok {
		return &rex.APIError{Code: "not_found", Message: "not a terminal"}
	}
	return json.Unmarshal([]byte(processJSON(name)), out)
}

// processJSON is a process reply whose foreground is called name (null
// for "").
func processJSON(name string) string {
	if name == "" {
		return `{"last_exit":null,"foreground":null}`
	}
	b, _ := json.Marshal(map[string]any{"last_exit": nil, "foreground": map[string]any{
		"pid": 1, "user_id": 1000, "name": name, "argv0": "-" + name}})
	return string(b)
}

// setProc makes name block's foreground process and sends process_changed
// to every live link, as the terminal does.
func (f *fakeRex) setProc(block, name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.procs == nil {
		f.procs = map[string]string{}
	}
	f.procs[block] = name
	f.procGen++
	ev := procEvent(block, f.procGen, name)
	for _, l := range f.links {
		l.emit(ev)
	}
}

// procCallsSeen returns the blocks asked with process so far.
func (f *fakeRex) procCallsSeen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.procCalls...)
}

// procEvent is the terminal's process_changed for block: generation gen,
// its foreground process called name (null for "").
func procEvent(block string, gen uint64, name string) rex.Event {
	var fg any
	if name != "" {
		fg = map[string]any{"pid": 1, "user_id": 1000, "name": name, "argv0": "-" + name}
	}
	b, _ := json.Marshal(map[string]any{"block_id": block, "creator_name": terminalCreator, "name": "process_changed",
		"payload": map[string]any{"generation": gen, "foreground": fg}})
	return rex.Event{Session: "sess", Type: "block_event", Payload: b}
}

// lineEntry is a client in line for a block, and how it claimed it.
type lineEntry struct {
	client string
	take   bool
}

// resizeLayer sets a floating layer's bounds, as session.resize_layer
// does: a new revision unless they are the bounds it has.
func (f *fakeRex) resizeLayer(b []byte) {
	var p struct {
		LayerID string     `json:"layer_id"`
		Bounds  [4]float64 `json:"bounds"`
	}
	json.Unmarshal(b, &p)
	f.mu.Lock()
	defer f.mu.Unlock()
	for wi := range f.layout.Windows {
		for li := range f.layout.Windows[wi].Layers {
			if l := &f.layout.Windows[wi].Layers[li]; l.LayerID == p.LayerID && l.Bounds != p.Bounds {
				l.Bounds = p.Bounds
				f.changed()
			}
		}
	}
}

// keyAt is a client.key the server got: the focused block then, and its
// size.
type keyAt struct {
	block string
	size  size
}

// handleGo acts on a Go call from l that changes the server's state.
func (f *fakeRex) handleGo(l *fakeLink, method string, b []byte) {
	var p struct {
		BlockID   string   `json:"block_id"`
		BlockIDs  []string `json:"block_ids"`
		Mode      string   `json:"mode"`
		AnchorID  string   `json:"anchor_id"`
		Anchor    string   `json:"anchor_block_id"`
		Side      string   `json:"side"`
		Ratio     *float64 `json:"ratio"`
		Direction string   `json:"direction"`
		WindowID  string   `json:"window_id"`
		Before    string   `json:"before_window_id"`
		Wrap      bool     `json:"wrap"`
		Label     string   `json:"label"`
		Args      struct {
			Columns int `json:"columns"`
			Rows    int `json:"rows"`
		} `json:"args"`
	}
	json.Unmarshal(b, &p)
	switch method {
	case "session.own_block":
		if err := f.own(l.clientID, p.BlockIDs, p.Mode); err != nil {
			l.asyncErrs <- &rex.CallError{Method: method, Err: err}
		}
	case "com.superlogical.terminal.resize":
		f.resize(l.clientID, p.BlockID, size{p.Args.Columns, p.Args.Rows})
	case "client.key":
		f.key()
	case "session.new_split":
		f.mu.Lock()
		f.newBlocks++
		block := fmt.Sprintf("n%d", f.newBlocks)
		f.mu.Unlock()
		f.split(p.AnchorID, block, p.Direction, l.clientID)
	case "session.focus_next_window", "session.focus_previous_window", "session.focus_window":
		f.mu.Lock()
		ws := f.layout.Windows
		i := slices.IndexFunc(ws, func(w rex.Window) bool { return w.WindowID == f.layout.ActiveWindowID })
		var to string
		switch step := map[string]int{"session.focus_next_window": 1, "session.focus_previous_window": -1}[method]; {
		case step == 0:
			to = p.WindowID
		case len(ws) == 0:
		case i+step >= 0 && i+step < len(ws):
			to = ws[i+step].WindowID
		case p.Wrap:
			to = ws[(i+step+len(ws))%len(ws)].WindowID
		}
		f.mu.Unlock()
		if to != "" {
			f.setActive(to)
		}
	case "session.set_window_label", "session.set_label":
		f.setLabel(p.WindowID, p.Label)
	case "session.move_window":
		f.moveWindow(p.WindowID, p.Before)
	case "session.new_window":
		f.mu.Lock()
		f.newBlocks++
		n := f.newBlocks
		f.mu.Unlock()
		f.addWindow(fmt.Sprintf("nw%d", n), fmt.Sprintf("n%d", n), l.clientID)
	case "session.resize_pane":
		if err := f.resizePane(b, true); err != nil {
			l.asyncErrs <- &rex.CallError{Method: method, Err: err}
		}
	case "session.resize_layer":
		f.resizeLayer(b)
	case "session.close_window":
		f.closeWindow(p.WindowID)
	}
	f.mu.Lock()
	panes := f.paneCalls
	f.mu.Unlock()
	if !panes {
		return
	}
	switch method {
	case "block.close":
		f.removeBlock(p.BlockID)
	case "session.focus_block":
		f.focusBlock(p.BlockID)
	case "session.zoom_block":
		f.zoom(p.BlockID, p.WindowID)
	case "session.move_block":
		ratio := 0.5
		if p.Ratio != nil {
			ratio = *p.Ratio
		}
		f.move(p.BlockID, p.Anchor, p.Direction, p.Side, ratio)
	case "session.swap_blocks":
		var q struct {
			Other string `json:"other_block_id"`
		}
		json.Unmarshal(b, &q)
		f.swap(p.BlockID, q.Other)
	}
}

// swap is session.swap_blocks as a Rex server does it (checked on rex
// 0.1.0-preview.25): the two blocks trade places, in their layouts and
// their layers' block lists; splits stay. In one window the focus stays
// on its block. Across windows a window's focus on either stays in its
// place (the block that arrived), but the active window's focused block
// is followed: its new window becomes active, focused on it. A zoom
// follows its block within its window and ends across windows.
func (f *fakeRex) swap(a, b string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	wa, la := f.findBlock(a)
	wb, lb := f.findBlock(b)
	if wa < 0 || wb < 0 || a == b {
		return
	}
	other := map[string]string{a: b, b: a}
	var walk func(n *rex.Node)
	walk = func(n *rex.Node) {
		if n == nil {
			return
		}
		if n.Split != nil {
			walk(&n.Split.Before)
			walk(&n.Split.After)
		} else if o, ok := other[n.BlockID]; ok {
			n.BlockID = o
		}
	}
	for _, wi := range []int{wa, wb} {
		for li := range f.layout.Windows[wi].Layers {
			walk(f.layout.Windows[wi].Layers[li].Layout)
		}
		if wa == wb {
			break
		}
	}
	ba := &f.layout.Windows[wa].Layers[la].Blocks
	bb := &f.layout.Windows[wb].Layers[lb].Blocks
	ia := slices.IndexFunc(*ba, func(x rex.Block) bool { return x.BlockID == a })
	ib := slices.IndexFunc(*bb, func(x rex.Block) bool { return x.BlockID == b })
	(*ba)[ia], (*bb)[ib] = (*bb)[ib], (*ba)[ia]
	if wa != wb {
		var followed string
		for wi := range f.layout.Windows {
			w := &f.layout.Windows[wi]
			o, ok := other[w.FocusedBlockID]
			if !ok || wi != wa && wi != wb {
				continue
			}
			if w.WindowID == f.layout.ActiveWindowID {
				followed = w.FocusedBlockID
			}
			w.FocusedBlockID = o
			if _, z := other[w.TiledZoomedBlockID]; z {
				w.TiledZoomedBlockID, w.ZoomedBlockID = "", ""
			}
		}
		if followed != "" {
			wi, _ := f.findBlock(followed)
			f.layout.Windows[wi].FocusedBlockID = followed
			f.layout.ActiveWindowID = f.layout.Windows[wi].WindowID
		}
	}
	f.changed()
}

// move moves block next to anchor, both in a window's layout, as
// session.move_block does (as probed on a Rex server): a new split
// replaces the anchor, block before it if side is "before"; the block's
// sibling takes its old place, a floating layer it empties goes, and a
// window it empties closes. The focus moves with the block, its new
// window becoming active, only if it was its window's focused block;
// else its old window's focus, if it was there, goes to another of its
// blocks. A zoom of the block ends if it leaves its window, and the
// destination's ends if the focus moves in.
func (f *fakeRex) move(block, anchor, direction, side string, ratio float64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	swi, sli := f.findBlock(block)
	if swi < 0 {
		return
	}
	dstID := f.layout.Windows[f.mustWindowOf(anchor)].WindowID
	sw := &f.layout.Windows[swi]
	srcID, focused := sw.WindowID, sw.FocusedBlockID == block
	bl := sw.Layers[sli].Blocks[slices.IndexFunc(sw.Layers[sli].Blocks, func(b rex.Block) bool { return b.BlockID == block })]
	cutNode(sw.Layers[sli].Layout, block)
	sw.Layers[sli].Blocks = slices.DeleteFunc(sw.Layers[sli].Blocks, func(b rex.Block) bool { return b.BlockID == block })
	if srcID != dstID && sw.TiledZoomedBlockID == block {
		sw.TiledZoomedBlockID, sw.ZoomedBlockID = "", ""
	}
	switch {
	case len(sw.Layers[sli].Blocks) == 0 && &sw.Layers[sli] != sw.Tiled():
		// An emptied floating layer goes, not its window.
		sw.Layers = slices.Delete(sw.Layers, sli, sli+1)
		if focused && srcID != dstID {
			if t := sw.Tiled(); t != nil && len(t.Blocks) > 0 {
				sw.FocusedBlockID = t.Blocks[0].BlockID
			}
		}
	case len(sw.Layers[sli].Blocks) == 0:
		f.layout.Windows = slices.Delete(f.layout.Windows, swi, swi+1)
	case focused && srcID != dstID:
		sw.FocusedBlockID = sw.Layers[sli].Blocks[0].BlockID
	}
	dw := f.layout.Window(dstID)
	l := dw.Tiled()
	var place func(n *rex.Node) bool
	place = func(n *rex.Node) bool {
		if n.Split != nil {
			return place(&n.Split.Before) || place(&n.Split.After)
		}
		if n.BlockID != anchor {
			return false
		}
		sp := &rex.Split{Direction: direction, Ratio: ratio, Before: rex.Node{BlockID: anchor}, After: rex.Node{BlockID: block}}
		if side == "before" {
			sp.Before, sp.After = sp.After, sp.Before
		}
		*n = rex.Node{Split: sp}
		return true
	}
	place(l.Layout)
	l.Blocks = append(l.Blocks, bl)
	if focused {
		dw.FocusedBlockID = block
		f.layout.ActiveWindowID = dstID
		if dw.TiledZoomedBlockID != "" && dw.TiledZoomedBlockID != block {
			dw.TiledZoomedBlockID, dw.ZoomedBlockID = "", ""
		}
	}
	f.changed()
}

// moveWindow moves window just before the window before, or to the end
// for "", as session.move_window does (as probed on a Rex server): the
// active window, the focus and the blocks stay; a window already in
// place changes nothing, revision included. Refusals are
// moveWindowRefusal's.
func (f *fakeRex) moveWindow(window, before string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ws := f.layout.Windows
	i := windowIndex(ws, window)
	if i < 0 || before == window || before != "" && windowIndex(ws, before) < 0 {
		return
	}
	w := ws[i]
	moved := slices.Delete(slices.Clone(ws), i, i+1)
	j := len(moved)
	if before != "" {
		j = windowIndex(moved, before)
	}
	moved = slices.Insert(moved, j, w)
	if slices.EqualFunc(moved, ws, func(a, b rex.Window) bool { return a.WindowID == b.WindowID }) {
		return
	}
	f.layout.Windows = moved
	f.changed()
}

// moveWindowRefusal is the server's refusal of a session.move_window
// call, in its words, or nil.
func (f *fakeRex) moveWindowRefusal(b []byte) error {
	var p struct {
		WindowID string `json:"window_id"`
		Before   string `json:"before_window_id"`
	}
	json.Unmarshal(b, &p)
	f.mu.Lock()
	defer f.mu.Unlock()
	// TODO: the real server words a missing before_window_id "before
	// window X not found": repro: move_window with an unknown before_window_id.
	for _, id := range []string{p.WindowID, p.Before} {
		if id != "" && windowIndex(f.layout.Windows, id) < 0 {
			return &rex.APIError{Code: "not_found", Message: "window " + id + " not found", Status: 404}
		}
	}
	if p.Before == p.WindowID {
		return &rex.APIError{Code: "bad_request", Message: "input: validating: before_window_id must identify a different window", Status: 400}
	}
	return nil
}

// mustWindowOf is the index of the window holding block. Call with f.mu
// held.
func (f *fakeRex) mustWindowOf(block string) int {
	wi, _ := f.findBlock(block)
	if wi < 0 {
		f.t.Errorf("no block %s", block)
	}
	return wi
}

// cutNode takes block's leaf out of the tree at n, its sibling taking
// the split's place.
func cutNode(n *rex.Node, block string) bool {
	if n == nil || n.Split == nil {
		return false
	}
	switch {
	case n.Split.Before.BlockID == block:
		*n = n.Split.After
		return true
	case n.Split.After.BlockID == block:
		*n = n.Split.Before
		return true
	}
	return cutNode(&n.Split.Before, block) || cutNode(&n.Split.After, block)
}

// refusal is the server's not_found for a block call naming a block
// that isn't in the view, as a Rex server words it, or nil (always nil
// without paneCalls). GoThen calls only.
func (f *fakeRex) refusal(method string, b []byte) error {
	var p struct {
		BlockID  string `json:"block_id"`
		AnchorID string `json:"anchor_id"`
	}
	json.Unmarshal(b, &p)
	if method == "session.set_window_label" || method == "session.set_label" {
		return f.labelRefusal(b)
	}
	if method == "session.resize_pane" {
		return f.resizePane(b, false)
	}
	if method == "session.swap_blocks" {
		var q struct {
			Block string `json:"block_id"`
			Other string `json:"other_block_id"`
		}
		json.Unmarshal(b, &q)
		if q.Block == q.Other {
			return &rex.APIError{Code: "bad_request", Message: "input: validating: block_id and other_block_id must differ", Status: 400}
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, id := range []string{q.Block, q.Other} {
			if wi, _ := f.findBlock(id); wi < 0 && f.paneCalls {
				return &rex.APIError{Code: "not_found", Message: "block " + id + " not found in any window", Status: 404}
			}
		}
		return nil
	}
	if method == "session.move_window" {
		return f.moveWindowRefusal(b)
	}
	block := p.BlockID
	if method == "session.new_split" {
		block = p.AnchorID
	}
	if block == "" {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if wi, _ := f.findBlock(block); wi >= 0 || !f.paneCalls {
		return nil
	}
	if method == "block.close" {
		return &rex.APIError{Code: "not_found", Message: "block not found: " + block, Status: 404}
	}
	return &rex.APIError{Code: "not_found", Message: "block " + block + " not found in any window", Status: 404}
}

// resizePane is session.resize_pane as a Rex server does it (checked on
// rex 0.1.0-preview.25), applied if apply is set: the split between the
// two blocks, the innermost with before_block_id on its before side and
// after_block_id on its after side, in direction, takes ratio as sent,
// any value in (0, 1) with no minimum size. A ratio it has already
// changes nothing and keeps the revision (the reference says it always
// bumps it; the server doesn't). The refusals are the server's, in its
// order and words.
func (f *fakeRex) resizePane(b []byte, apply bool) error {
	var p struct {
		Direction string   `json:"direction"`
		Before    string   `json:"before_block_id"`
		After     string   `json:"after_block_id"`
		Ratio     *float64 `json:"ratio"`
	}
	json.Unmarshal(b, &p)
	bad := func(msg string) error { return &rex.APIError{Code: "bad_request", Message: msg, Status: 400} }
	switch {
	case p.Ratio == nil:
		return bad(`validating input: validating root: required: missing properties: ["ratio"]`)
	case p.Direction != "horizontal" && p.Direction != "vertical":
		return bad(fmt.Sprintf("decoding input: unknown split direction %q", p.Direction))
	case !(*p.Ratio > 0 && *p.Ratio < 1):
		return bad("input: validating: ratio must be finite, greater than 0, and less than 1")
	case p.Before == p.After:
		return bad("input: validating: before_block_id and after_block_id must differ")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	wb, lb := f.findBlock(p.Before)
	wa, la := f.findBlock(p.After)
	for _, id := range []string{p.Before, p.After} {
		if wi, _ := f.findBlock(id); wi < 0 {
			return &rex.APIError{Code: "not_found", Message: "block " + id + " not found in any window", Status: 404}
		}
	}
	if wb != wa || lb != la {
		return bad(fmt.Sprintf("blocks %s and %s are not in the same layer", p.Before, p.After))
	}
	var has func(n *rex.Node, id string) bool
	has = func(n *rex.Node, id string) bool {
		if n.Split == nil {
			return n.BlockID == id
		}
		return has(&n.Split.Before, id) || has(&n.Split.After, id)
	}
	n := f.layout.Windows[wb].Layers[lb].Layout
	for n != nil && n.Split != nil {
		s := n.Split
		switch bb, ab := has(&s.Before, p.Before), has(&s.Before, p.After); {
		case bb && ab:
			n = &s.Before
			continue
		case !bb && !ab:
			n = &s.After
			continue
		case bb && s.Direction == p.Direction:
			if apply && s.Ratio != *p.Ratio {
				s.Ratio = *p.Ratio
				f.changed()
			}
			return nil
		}
		break
	}
	return bad(fmt.Sprintf("no %s split has block %s before it and block %s after it", p.Direction, p.Before, p.After))
}

// fakeSessionLabel is the label the fake server gives back to a session
// whose label is set to "", as the one it chose when it made it.
const fakeSessionLabel = "quiet-meadow"

// setLabel sets window's label, or the session's if window is "", as
// set_window_label and set_label do: trimmed, and "" restores the
// default ("Window " and the last 8 of the window's ID, or
// fakeSessionLabel). A change bumps the revision; the label it has
// already, or a window not in the layout, changes nothing.
func (f *fakeRex) setLabel(window, label string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	label = strings.TrimSpace(label)
	if window == "" {
		if label == "" {
			label = fakeSessionLabel
		}
		if f.layout.Label != label {
			f.layout.Label = label
			f.changed()
		}
		return
	}
	i := slices.IndexFunc(f.layout.Windows, func(w rex.Window) bool { return w.WindowID == window })
	if i < 0 {
		return
	}
	if label == "" {
		label = "Window " + window[max(len(window)-8, 0):]
	}
	if old := f.view().Windows[i].Label; old == label {
		return
	}
	if f.labeled == nil {
		f.labeled = map[string]bool{}
	}
	f.labeled[window] = true
	f.layout.Windows[i].Label = label
	f.changed()
}

// labelRefusal is the server's refusal of a set_window_label or
// set_label call, as a Rex server words it (checked on rex
// 0.1.0-preview.25), or nil: a label more than 128 characters long once
// trimmed, or holding a control character, is a bad_request, and a
// window not in the session not_found.
func (f *fakeRex) labelRefusal(b []byte) error {
	var p struct {
		WindowID *string `json:"window_id"`
		Label    string  `json:"label"`
	}
	json.Unmarshal(b, &p)
	label := strings.TrimSpace(p.Label)
	if utf8.RuneCountInString(label) > 128 {
		return &rex.APIError{Code: "bad_request", Message: "input: validating: label must be at most 128 characters", Status: 400}
	}
	for _, r := range label {
		if unicode.IsControl(r) {
			return &rex.APIError{Code: "bad_request", Message: fmt.Sprintf("input: validating: label contains control character U+%04X", r), Status: 400}
		}
	}
	if p.WindowID == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !slices.ContainsFunc(f.layout.Windows, func(w rex.Window) bool { return w.WindowID == *p.WindowID }) {
		return &rex.APIError{Code: "not_found", Message: "window " + *p.WindowID + " not found", Status: 404}
	}
	return nil
}

// findBlock returns the window and layer indexes of block, -1 if it is
// in none. Call with f.mu held.
func (f *fakeRex) findBlock(block string) (wi, li int) {
	for wi, w := range f.layout.Windows {
		for li, l := range w.Layers {
			if slices.ContainsFunc(l.Blocks, func(b rex.Block) bool { return b.BlockID == block }) {
				return wi, li
			}
		}
	}
	return -1, -1
}

// removeBlock closes block, as block.close does: its sibling takes its
// place and, if it was focused, the focus; a window left empty closes,
// and the next one (or the one before) becomes active if it was.
func (f *fakeRex) removeBlock(block string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	wi, li := f.findBlock(block)
	if wi < 0 {
		return
	}
	w := &f.layout.Windows[wi]
	l := &w.Layers[li]
	var cut func(n *rex.Node) bool
	cut = func(n *rex.Node) bool {
		if n == nil || n.Split == nil {
			return false
		}
		switch {
		case n.Split.Before.BlockID == block:
			*n = n.Split.After
			return true
		case n.Split.After.BlockID == block:
			*n = n.Split.Before
			return true
		}
		return cut(&n.Split.Before) || cut(&n.Split.After)
	}
	cut(l.Layout)
	l.Blocks = slices.DeleteFunc(l.Blocks, func(b rex.Block) bool { return b.BlockID == block })
	if w.TiledZoomedBlockID == block {
		w.TiledZoomedBlockID, w.ZoomedBlockID = "", ""
	}
	if len(l.Blocks) == 0 {
		id := w.WindowID
		f.layout.Windows = slices.Delete(f.layout.Windows, wi, wi+1)
		if f.layout.ActiveWindowID == id {
			f.layout.ActiveWindowID = ""
			if n := len(f.layout.Windows); n > 0 {
				f.layout.ActiveWindowID = f.layout.Windows[min(wi, n-1)].WindowID
			}
		}
	} else if w.FocusedBlockID == block {
		w.FocusedBlockID = l.Blocks[0].BlockID
	}
	f.changed()
}

// focusBlock focuses block and makes its window active.
func (f *fakeRex) focusBlock(block string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	wi, _ := f.findBlock(block)
	if wi < 0 {
		return
	}
	f.layout.Windows[wi].FocusedBlockID = block
	f.layout.ActiveWindowID = f.layout.Windows[wi].WindowID
	f.changed()
}

// zoom toggles the zoom of window's focused block, or zooms block,
// focusing it, as session.zoom_block does for the tiled layer.
func (f *fakeRex) zoom(block, window string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for wi := range f.layout.Windows {
		w := &f.layout.Windows[wi]
		if window != "" && w.WindowID == window {
			if w.TiledZoomedBlockID != "" {
				w.TiledZoomedBlockID, w.ZoomedBlockID = "", ""
			} else {
				w.TiledZoomedBlockID, w.ZoomedBlockID = w.FocusedBlockID, w.FocusedBlockID
			}
			f.changed()
			return
		}
	}
	if wi, _ := f.findBlock(block); wi >= 0 {
		w := &f.layout.Windows[wi]
		w.FocusedBlockID = block
		w.TiledZoomedBlockID, w.ZoomedBlockID = block, block
		f.layout.ActiveWindowID = w.WindowID
		f.changed()
	}
}

// own is session.own_block with mode "take" or "request".
func (f *fakeRex) own(clientID string, blocks []string, mode string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, b := range blocks {
		if _, ok := f.owners[b]; !ok {
			return &rex.APIError{Code: "bad_request", Message: "no block " + b, Status: 400}
		}
	}
	n := 0
	for _, b := range blocks {
		take := mode != "request"
		f.joinLine(b, clientID, take)
		if f.owners[b] == clientID || !take && f.owners[b] != "" {
			continue
		}
		f.setOwnerLocked(b, clientID)
		delete(f.lostBy, b)
		n++
	}
	if n > 0 {
		f.changed()
	}
	return nil
}

// joinLine puts client last in block's line. Call with f.mu held.
func (f *fakeRex) joinLine(block, client string, take bool) {
	f.line[block] = append(slices.DeleteFunc(f.line[block], func(e lineEntry) bool { return e.client == client }), lineEntry{client, take})
}

// setOwnerLocked makes owner own block, applying its kept size. Call
// with f.mu held.
func (f *fakeRex) setOwnerLocked(block, owner string) {
	f.owners[block] = owner
	if d, ok := f.desired[block][owner]; ok && owner != "" {
		f.size[block] = d
	}
}

// next is who block passes to when its owner, gone, gives it up: the
// connected client in line that claimed it most recently, takes first,
// or "" for nobody. Call with f.mu held.
func (f *fakeRex) next(block, gone string) string {
	for _, take := range []bool{true, false} {
		ln := f.line[block]
		for i := len(ln) - 1; i >= 0; i-- {
			e := ln[i]
			if _, away := f.lostAt[e.client]; e.take == take && e.client != gone && !away {
				return e.client
			}
		}
	}
	return ""
}

// dropFromLines takes client out of every line. Call with f.mu held.
func (f *fakeRex) dropFromLines(client string) {
	for b, ln := range f.line {
		f.line[b] = slices.DeleteFunc(ln, func(e lineEntry) bool { return e.client == client })
	}
}

// resize is a client's terminal resize.
func (f *fakeRex) resize(clientID, block string, s size) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.desired[block] == nil {
		f.desired[block] = map[string]size{}
	}
	f.desired[block][clientID] = s
	if o := f.owners[block]; o == clientID || o == "" {
		f.size[block] = s
	}
}

// key records a client.key with the focused block's size then.
func (f *fakeRex) key() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if w := f.layout.Window(f.layout.ActiveWindowID); w != nil {
		f.keys = append(f.keys, keyAt{w.FocusedBlockID, f.size[w.FocusedBlockID]})
	}
}

// sizeOf returns block's terminal size.
func (f *fakeRex) sizeOf(block string) size {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.size[block]
}

// keysSeen returns the client.key calls so far and forgets them.
func (f *fakeRex) keysSeen() []keyAt {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := f.keys
	f.keys = nil
	return k
}

// split puts a new block, owned by owner, beside anchor, focused, as
// new_split does.
func (f *fakeRex) split(anchor, block, direction, owner string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var place func(n *rex.Node) bool
	place = func(n *rex.Node) bool {
		if n == nil {
			return false
		}
		if n.Split != nil {
			return place(&n.Split.Before) || place(&n.Split.After)
		}
		if n.BlockID != anchor {
			return false
		}
		*n = rex.Node{Split: &rex.Split{Direction: direction, Ratio: 0.5, Before: rex.Node{BlockID: anchor}, After: rex.Node{BlockID: block}}}
		return true
	}
	for wi := range f.layout.Windows {
		w := &f.layout.Windows[wi]
		for li := range w.Layers {
			if place(w.Layers[li].Layout) {
				w.Layers[li].Blocks = append(w.Layers[li].Blocks, rex.Block{BlockID: block})
				w.FocusedBlockID = block
				f.created(block, owner)
				f.changed()
				return
			}
		}
	}
	f.t.Errorf("split: no block %s", anchor)
}

// created records a new block owned by owner, its creator. Call with
// f.mu held.
func (f *fakeRex) created(block, owner string) {
	f.owners[block] = owner
	if owner != "" {
		f.joinLine(block, owner, true)
	}
}

// setOwner makes owner (a client ID, or "" for none) own block, as
// another client taking or giving it up would.
//
// Giving it up ("") takes nobody from the line: use it for a block whose
// owner left with nobody in line.
func (f *fakeRex) setOwner(block, owner string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if owner != "" {
		f.joinLine(block, owner, true)
	}
	f.setOwnerLocked(block, owner)
	delete(f.lostBy, block)
	f.changed()
}

// setActive makes window the session's active one. Already active, it
// changes nothing.
func (f *fakeRex) setActive(window string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.layout.ActiveWindowID == window {
		return
	}
	f.layout.ActiveWindowID = window
	f.changed()
}

// closeWindow is session.close_window: the window and its blocks go;
// if it was active, the window after it becomes active, or the one
// before if it was last.
func (f *fakeRex) closeWindow(window string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	wi := slices.IndexFunc(f.layout.Windows, func(w rex.Window) bool { return w.WindowID == window })
	if wi < 0 {
		return
	}
	f.layout.Windows = slices.Delete(f.layout.Windows, wi, wi+1)
	if f.layout.ActiveWindowID == window {
		f.layout.ActiveWindowID = ""
		if n := len(f.layout.Windows); n > 0 {
			f.layout.ActiveWindowID = f.layout.Windows[min(wi, n-1)].WindowID
		}
	}
	f.changed()
}

// closeWindows closes every window, as closing the last pane of each
// does: the session stays, empty.
func (f *fakeRex) closeWindows() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.layout.Windows, f.layout.ActiveWindowID = nil, ""
	f.changed()
}

// addWindow adds a window holding one new block, owned by owner (its
// creator, or "" for none), and makes it active, as new-window does,
// from this client or another.
func (f *fakeRex) addWindow(window, block, owner string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.created(block, owner)
	f.layout.Windows = append(f.layout.Windows, rex.Window{WindowID: window, FocusedBlockID: block, Layers: []rex.Layer{{
		Kind: "tiled", Layout: &rex.Node{BlockID: block}, Blocks: []rex.Block{{BlockID: block}},
	}}})
	f.layout.ActiveWindowID = window
	f.changed()
}

// revision returns the session's revision.
func (f *fakeRex) revision() uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rev
}

// setHoldEvents holds session_view_changed events, or with false sends
// one for the revision now and stops holding.
func (f *fakeRex) setHoldEvents(hold bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.holdEvents = hold
	if !hold {
		f.emitChanged()
	}
}

// touch makes some other change to the view.
func (f *fakeRex) touch() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.changed()
}

// lost is l's connection dropping: its client keeps its token for
// keepClient, and its blocks pass to the next in line, or to nobody,
// meanwhile.
func (f *fakeRex) lost(l *fakeLink) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lostAt[l.clientID] = time.Now()
	n := 0
	for b, o := range f.owners {
		if o == l.clientID {
			f.setOwnerLocked(b, f.next(b, l.clientID))
			f.lostBy[b] = l.clientID
			n++
		}
	}
	if n > 0 {
		f.changed()
	}
}

// leave is l's client leaving: its token stops working, it leaves every
// line, and its blocks pass to the next in line, or to nobody.
func (f *fakeRex) leave(l *fakeLink) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.clients, l.token)
	delete(f.lostAt, l.clientID)
	f.dropFromLines(l.clientID)
	for b, o := range f.owners {
		if o == l.clientID {
			f.setOwnerLocked(b, f.next(b, l.clientID))
		}
		if f.lostBy[b] == l.clientID {
			delete(f.lostBy, b)
		}
	}
	f.changed()
}

// newLink makes a connection the way a welcome would, with a new token for
// the client. Call with f.mu held.
func (f *fakeRex) newLink(resumed bool, clientID string) *fakeLink {
	l := newFakeLink()
	l.srv, l.t, l.resumed, l.clientID = f, f.t, resumed, clientID
	f.tokens++
	l.token = fmt.Sprintf("token-%d", f.tokens)
	f.clients[l.token] = clientID
	l.replies["server.status"] = `{"instance_id":"fake"}`
	f.links = append(f.links, l)
	return l
}

func (f *fakeRex) dial(ctx context.Context, token string) (link, error) {
	f.mu.Lock()
	f.dials = append(f.dials, time.Now())
	if !f.budget(len(f.dials), testDialBudget, "dials") {
		f.mu.Unlock()
		return nil, errOverBudget
	}
	step := f.dflt
	if len(f.plan) > 0 {
		step, f.plan = f.plan[0], f.plan[1:]
	}
	f.mu.Unlock()
	switch {
	case step.hang:
		<-ctx.Done()
		f.mu.Lock()
		f.canceled++
		f.mu.Unlock()
		return nil, ctx.Err()
	case step.err != nil:
		return nil, step.err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if step.forget {
		clear(f.clients)
		clear(f.lostAt)
		clear(f.lostBy)
		clear(f.line)
		clear(f.desired)
		for b := range f.owners {
			f.owners[b] = ""
		}
	}
	if step.revision != 0 {
		f.rev = step.revision
	}
	id, resumed := f.clients[token]
	if resumed {
		delete(f.clients, token) // the old token stops working
		if at, ok := f.lostAt[id]; ok && time.Since(at) >= keepClient {
			resumed = false // the server let the client go
			for b, by := range f.lostBy {
				if by == id {
					delete(f.lostBy, b)
				}
			}
			f.dropFromLines(id)
		}
		delete(f.lostAt, id)
	}
	if resumed {
		n := 0
		for b, by := range f.lostBy {
			if by == id {
				f.setOwnerLocked(b, id)
				delete(f.lostBy, b)
				n++
			}
		}
		if n > 0 {
			f.changed()
		}
	} else {
		f.newIDs++
		id = fmt.Sprintf("new%d", f.newIDs)
	}
	l := f.newLink(resumed, id)
	l.closeBlock = f.closeBlock
	switch {
	case step.gone:
		l.errs["session.attach"] = &rex.APIError{Code: "session_not_found", Message: "session not found", Status: 404}
	case step.attachErr != nil:
		l.errs["session.attach"] = step.attachErr
	case step.hangAttach:
		l.hang["session.attach"] = true
	}
	return l, nil
}

func (f *fakeRex) open(ctx context.Context, block string) (stream, uint64, error) {
	f.mu.Lock()
	f.opens[block]++
	f.openTimes[block] = append(f.openTimes[block], time.Now())
	total := 0
	for _, n := range f.opens {
		total += n
	}
	if !f.budget(total, testOpenBudget, "opens") {
		f.mu.Unlock()
		return nil, 0, errOverBudget
	}
	hold := f.openHold[block]
	delete(f.openHold, block)
	err := f.openErr[block]
	f.mu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return nil, 0, ctx.Err()
		}
	}
	if err != nil {
		return nil, 0, err
	}
	s := newFakeStream()
	f.mu.Lock()
	s.hold, s.onClose = f.streamHold, f.onStreamClose
	f.streams[block] = append(f.streams[block], s)
	f.mu.Unlock()
	return s, 7, nil
}

func (f *fakeRex) state() (dials []time.Time, opens map[string]int, links []*fakeLink) {
	f.mu.Lock()
	defer f.mu.Unlock()
	opens = map[string]int{}
	for b, n := range f.opens {
		opens[b] = n
	}
	return append([]time.Time(nil), f.dials...), opens, append([]*fakeLink(nil), f.links...)
}

func (f *fakeRex) opened(block string) []time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]time.Time(nil), f.openTimes[block]...)
}

// newest returns the newest connection the server made.
func (f *fakeRex) newest() *fakeLink {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.links[len(f.links)-1]
}

// stream returns block's ith stream (from the end if i < 0), or nil and
// a test error. It never stops the goroutine it runs on, so it is safe in
// onLoop closures.
func (f *fakeRex) stream(block string, i int) *fakeStream {
	f.mu.Lock()
	defer f.mu.Unlock()
	if i < 0 {
		i += len(f.streams[block])
	}
	if i < 0 || i >= len(f.streams[block]) {
		f.t.Errorf("no stream %d for %s: %d opened", i, block, len(f.streams[block]))
		return nil
	}
	return f.streams[block][i]
}

// mustStream is stream for the test's own goroutine: it stops the test if
// there is no such stream.
func (f *fakeRex) mustStream(t *testing.T, block string, i int) *fakeStream {
	t.Helper()
	s := f.stream(block, i)
	if s == nil {
		t.FailNow()
	}
	return s
}

// fakeStream is a data stream the test feeds.
type fakeStream struct {
	data   chan []byte
	end    chan error // a final error for Read
	closed chan struct{}
	once   sync.Once
	// Close ends Read at once, like rex.Stream's cancel, and then calls
	// onClose and waits for hold, if set, like a close handshake with a
	// server that doesn't answer.
	hold    chan struct{}
	onClose func()
	mu      sync.Mutex
	closes  int
}

func newFakeStream() *fakeStream {
	return &fakeStream{data: make(chan []byte, 16), end: make(chan error, 1), closed: make(chan struct{})}
}

func (s *fakeStream) Read(context.Context) ([]byte, error) {
	select {
	case b := <-s.data:
		return b, nil
	case err := <-s.end:
		return nil, err
	case <-s.closed:
		return nil, rex.ErrStreamClosed
	}
}

func (s *fakeStream) Close() error {
	s.once.Do(func() { close(s.closed) })
	if s.onClose != nil {
		s.onClose()
	}
	if s.hold != nil {
		<-s.hold
	}
	s.mu.Lock()
	s.closes++
	s.mu.Unlock()
	return nil
}

// closeCount is how many Closes have returned.
func (s *fakeStream) closeCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closes
}

func (s *fakeStream) isClosed() bool {
	select {
	case <-s.closed:
		return true
	default:
		return false
	}
}

// loopClient returns a client attached as "me" over a link from a
// fakeRex, with a fake terminal. setup changes the fakeRex first (its
// layout gives the windows, blocks, and first owners); run the client
// with startLoop, which opens its streams.
func loopClient(t *testing.T, setup ...func(*fakeRex)) (*Client, *fakeRex, *fakeLink) {
	t.Helper()
	c, err := newClient(Options{Prefix: "ctrl+b"})
	if err != nil {
		t.Fatal(err)
	}
	f := newFakeRex(t, c)
	for _, s := range setup {
		s(f)
	}
	f.start()
	f.mu.Lock()
	l := f.newLink(false, "me")
	v := f.view()
	f.mu.Unlock()
	c.setLink(l, "me")
	c.rc.last, c.rc.upSince = l, time.Now()
	c.setSession(newSessionState("sess", &v))
	c.r = &fakeScreen{}
	c.w, c.h = 40, 10
	return c, f, l
}

// startLoop runs c's loop. stop detaches if the loop is still running,
// waits for it, and cleans up (finish) and leaves as Attach does; it
// returns what the loop returned. finished reports whether the loop has
// returned, without waiting.
func startLoop(t *testing.T, c *Client) (stop func() error, finished func() (error, bool)) {
	t.Helper()
	return startLoopWinch(t, c, nil)
}

// startLoopWinch is startLoop with a channel standing in for SIGWINCH.
// c.out must be set for the loop's resize: /dev/null gives 80x24.
func startLoopWinch(t *testing.T, c *Client, winch chan os.Signal) (stop func() error, finished func() (error, bool)) {
	t.Helper()
	return startLoopSignals(t, c, winch, nil)
}

// startLoopSignals is startLoop with channels standing in for SIGWINCH
// and for the stop signals (SIGHUP, SIGTERM, SIGINT).
func startLoopSignals(t *testing.T, c *Client, winch, sigs chan os.Signal) (stop func() error, finished func() (error, bool)) {
	t.Helper()
	done := make(chan error, 1)
	c.post(c.applyView) // as run does before the loop
	go func() { done <- c.loop(winch, sigs) }()
	var result error
	ended := false
	end := func(err error) {
		result, ended = err, true
		c.finish(err)
		c.leave()
	}
	finished = func() (error, bool) {
		if !ended {
			select {
			case err := <-done:
				end(err)
			default:
			}
		}
		return result, ended
	}
	stop = func() error {
		if !ended {
			c.post(func() {
				if c.quit == nil {
					c.quit = errDetached
				}
			})
			select {
			case err := <-done:
				end(err)
			case <-time.After(time.Hour):
				t.Errorf("the loop didn't stop within an hour")
			}
		}
		return result
	}
	t.Cleanup(func() { stop() })
	return stop, finished
}

// onLoop runs fn on the loop and waits for it, for a minute at most. fn
// runs on the loop's goroutine, so it must report with t.Errorf, never
// t.Fatal.
func onLoop(t *testing.T, c *Client, fn func()) {
	t.Helper()
	done := make(chan struct{})
	c.post(func() { fn(); close(done) })
	select {
	case <-done:
	case <-time.After(time.Minute):
		t.Fatalf("the loop didn't run a probe within a minute (it may have quit)")
	}
}
