package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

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
	err      error           // why the connection ended
	resumed  bool
	token    string
	ended    bool // dropped, abandoned, or closed
	replaced bool // a Reconnect from it succeeded
	closes   int  // closed with a close frame: the client left
	abandons int  // dropped without one
	// holdReplies leaves Go calls unanswered, so that a drop loses them:
	// LostCalls lists them once Events is closed, as rex.Conn does.
	holdReplies bool
	unanswered  []string
	lost        []string
	// closeBlock, if set, holds Close until it is closed, like a wedged
	// server. onClose, if set, is called first.
	closeBlock chan struct{}
	onClose    func()

	events    chan rex.Event
	asyncErrs chan error
}

func newFakeLink() *fakeLink {
	return &fakeLink{
		replies:   map[string]string{},
		errs:      map[string]error{},
		hang:      map[string]bool{},
		events:    make(chan rex.Event, 256),
		asyncErrs: make(chan error, 64),
	}
}

var errFakeEnded = errors.New("fake: call on an ended link")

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
		l.mu.Unlock()
		return
	}
	l.calls = append(l.calls, call{method, string(b)})
	held := l.holdReplies
	if held {
		l.unanswered = append(l.unanswered, method)
	}
	l.mu.Unlock()
	if l.srv != nil && !held && method == "session.own_block" {
		var p struct {
			BlockIDs []string `json:"block_ids"`
		}
		json.Unmarshal(b, &p)
		l.srv.own(l.clientID, p.BlockIDs)
	}
}

func (l *fakeLink) Call(ctx context.Context, method string, payload, out any) error {
	b, _ := json.Marshal(payload)
	l.mu.Lock()
	if l.stale("Call " + method) {
		l.mu.Unlock()
		return errFakeEnded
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
	reply, ok := l.replies[method]
	l.mu.Unlock()
	if l.srv != nil {
		switch method {
		case "session.attach":
			reply, ok = l.srv.attachReply(l.clientID), true
		case "session.view":
			reply, ok = l.srv.viewReply(), true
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
	if l.end() && l.srv != nil {
		l.srv.leave(l)
	}
	return nil
}

// Abandon drops the connection; the server keeps the client.
func (l *fakeLink) Abandon() {
	l.mu.Lock()
	l.abandons++
	l.mu.Unlock()
	if l.end() && l.srv != nil {
		l.srv.lost(l)
	}
}

func (l *fakeLink) OpenTerminal(ctx context.Context, session, block string) (stream, uint64, error) {
	if err := ctx.Err(); err != nil {
		// An open started just before the loop stopped: the client's
		// context ends before leave ends the link, so this isn't a use of
		// a stale link.
		return nil, 0, err
	}
	l.mu.Lock()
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
// reconnect token for keepClient after their connection drops, and the
// owner of each block: own_block takes blocks; a client whose connection
// drops loses its blocks, and gets back on resume those nobody took
// meanwhile; one that leaves loses them for good. Each change emits
// session_view_changed with the next revision to every live link, and the
// first window's label names the revision. It answers reconnects from a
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
	lostBy map[string]string // block -> the client whose drop left it with no owner
	rev    uint64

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
	if len(v.Windows) > 0 {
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

// changed bumps the revision and tells every live link. Call with f.mu
// held.
func (f *fakeRex) changed() {
	f.rev++
	p, _ := json.Marshal(map[string]any{"revision": f.rev})
	ev := rex.Event{Session: "sess", Type: "session_view_changed", Payload: p}
	for _, l := range f.links {
		l.emit(ev)
	}
}

func (f *fakeRex) viewReply() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, _ := json.Marshal(f.view())
	return string(b)
}

func (f *fakeRex) attachReply(clientID string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, _ := json.Marshal(f.view())
	return fmt.Sprintf(`{"client_id":%q,"view":%s}`, clientID, b)
}

// own is session.own_block with mode take.
func (f *fakeRex) own(clientID string, blocks []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, b := range blocks {
		f.owners[b] = clientID
		delete(f.lostBy, b)
	}
	f.changed()
}

// setOwner makes owner (a client ID, or "" for none) own block, as
// another client taking or giving it up would.
func (f *fakeRex) setOwner(block, owner string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.owners[block] = owner
	delete(f.lostBy, block)
	f.changed()
}

// setActive makes window the session's active one.
func (f *fakeRex) setActive(window string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.layout.ActiveWindowID = window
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

// addWindow adds a window holding one new block, and makes it active, as
// new-window does, from this client or another.
func (f *fakeRex) addWindow(window, block string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.layout.Windows = append(f.layout.Windows, rex.Window{WindowID: window, FocusedBlockID: block, Layers: []rex.Layer{{
		Kind: "tiled", Layout: &rex.Node{BlockID: block}, Blocks: []rex.Block{{BlockID: block}},
	}}})
	f.layout.ActiveWindowID = window
	f.changed()
}

// touch makes some other change to the view.
func (f *fakeRex) touch() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.changed()
}

// lost is l's connection dropping: its client keeps its token for
// keepClient, and its blocks have no owner meanwhile.
func (f *fakeRex) lost(l *fakeLink) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lostAt[l.clientID] = time.Now()
	n := 0
	for b, o := range f.owners {
		if o == l.clientID {
			f.owners[b], f.lostBy[b] = "", l.clientID
			n++
		}
	}
	if n > 0 {
		f.changed()
	}
}

// leave is l's client leaving: its token stops working and its blocks
// have no owner.
func (f *fakeRex) leave(l *fakeLink) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.clients, l.token)
	delete(f.lostAt, l.clientID)
	for b, o := range f.owners {
		if o == l.clientID {
			f.owners[b] = ""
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
		}
		delete(f.lostAt, id)
	}
	if resumed {
		n := 0
		for b, by := range f.lostBy {
			if by == id && f.owners[b] == "" {
				f.owners[b] = id
				n++
			}
			if by == id {
				delete(f.lostBy, b)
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
