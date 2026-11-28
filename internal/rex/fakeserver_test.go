package rex

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// fakeServer is an in-process Rex server on a unix socket: just enough of
// the control connection for data.connect, and a data endpoint that keeps
// each stream's output so it can replay it on RESUME. It follows llms.txt
// ("Data Connections") where the spec is specific.
type fakeServer struct {
	t      *testing.T
	socket string
	pipe   *pipeListener // set when the server is on an in-memory network

	// cmds drive the live data connection; see the cmd* types.
	cmds chan any

	grace atomic.Uint32 // GraceMs sent in WELCOMEs
	// holdMs, if set, is how long the server really keeps a dropped stream
	// for a resume, in place of the grace period it advertises.
	holdMs    atomic.Uint32
	dataDown  atomic.Bool  // refuse data connections with HTTP 503
	refuse    atomic.Int32 // refuse this many data connections with HTTP 503
	dataDials atomic.Int32 // data connection attempts
	active    atomic.Int32 // data handlers running
	stalled   atomic.Int32 // handshakes left unanswered

	resumeReject     atomic.Uint32 // if set, REJECT every RESUME with this reason
	resumeWrongNonce atomic.Bool   // WELCOME a RESUME with a different nonce
	stallResume      atomic.Bool   // never answer a RESUME
	stallHello       atomic.Bool   // never answer a HELLO
	connectErr       atomic.Bool   // data.connect fails with not_found
	connectConflicts atomic.Int32  // fail this many data.connects with conflict
	closeAfterHello  atomic.Int32  // if set, close every new stream with this status right after its snapshot

	// Control connections ("Reconnecting"). Each welcome carries a new
	// reconnect token and retires the one the hello sent.
	controlDials      atomic.Int32 // control connection attempts
	noClient          atomic.Bool  // welcome without a client, like a server that can't resume clients
	badWelcome        atomic.Bool  // answer the hello with a welcome for the wrong protocol
	maxMessage        atomic.Int64 // limits.max_message_bytes for the next welcomes; 0 leaves limits out
	rawLimits         atomic.Value // limits for the next welcomes as raw JSON (a string), over maxMessage
	dropBeforeWelcome atomic.Int32 // drop this many control connections after their hello
	silentMethod      atomic.Value // a method (string) the server never answers
	deaf              atomic.Bool  // take control pings but never answer them, keeping the connection

	// plan, if set, picks how to treat each data connection once its
	// handshake arrives: dial is the 0-based count of data dials, typ the
	// handshake's message type. See step.
	plan func(dial int, typ byte) step
	// The dial budget (see budget): calls counts data dials and
	// data.connect calls; over is set, tooMany closed, and onOver run
	// once it is spent.
	calls   atomic.Int32
	over    atomic.Bool
	tooMany chan struct{}
	onOver  func() // set by open: closes the stream
	ln      net.Listener

	mu        sync.Mutex
	tickets   map[[16]byte]string // ticket -> block
	dialTimes []time.Time         // when each data dial arrived, up to dialBudget
	dialTypes map[int]byte        // each data dial's handshake message type, by dial
	dialSteps map[int]step        // what plan chose for each data dial
	// serverRejects counts REJECTs the server chose itself, not ones a plan
	// asked for.
	serverRejects  int
	streams        []*fakeStream
	byToken        map[[16]byte]*fakeStream
	hellos         int // accepted HELLOs
	helloTimes     []time.Time
	helloRejects   []byte // REJECT the next HELLOs with these reasons, in order
	rejectedHellos int
	resumes        []uint64 // the byte count of every accepted RESUME
	rejects        []byte   // every REJECT reason sent
	normal         int      // data connections the client closed with status 1000
	controlNormal  int      // control connections the client closed with status 1000
	conns          []*websocket.Conn
	controls       []*websocket.Conn
	clients        map[string]string // live reconnect token -> client ID
	helloTokens    []string          // the reconnect_token of every hello, "" if none
	issued         []string          // every reconnect token a welcome carried
	nextClient     int

	pings         []time.Time // when each control ping arrived
	controlFrames int         // control connections the client closed with any close frame
	// controlStall, if set before the dial, stops the server reading a
	// control connection after its welcome until it is closed, so the
	// client's writes block on the in-memory network.
	controlStall chan struct{}
}

type fakeStream struct {
	n     int // 1-based stream number
	block string
	conn  *websocket.Conn // the connection the stream is on, or last was
	nonce uint64
	out   []byte // everything the stream has produced
	// sent counts the bytes of out that the server has sent, that is,
	// written to a connection. A RESUME must count exactly this many.
	sent      uint64
	droppedAt time.Time
	ended     bool
}

type (
	cmdWrite []byte // send as one binary message
	cmdText  string // send a text message, which isn't part of the stream
	// cmdLose adds to the stream's output but drops the connection before
	// sending it, so a RESUME replays it.
	cmdLose []byte
	// cmdSentLost counts bytes as sent but loses them in flight, so the
	// client's RESUME counts fewer bytes than the server sent.
	cmdSentLost []byte
	cmdDrop     struct{} // drop the connection without a close frame
	cmdClose    struct { // close with a close frame
		code   websocket.StatusCode
		reason string
		keep   bool // the stream stays waiting for a resume
	}
)

// newFakeServer starts a fake server on a unix socket, or with pipe on an
// in-memory network for a test inside a testing/synctest bubble.
func newFakeServer(t *testing.T, pipe bool) *fakeServer {
	t.Helper()
	f := &fakeServer{
		t:         t,
		cmds:      make(chan any, 256),
		tooMany:   make(chan struct{}),
		tickets:   map[[16]byte]string{},
		byToken:   map[[16]byte]*fakeStream{},
		dialTypes: map[int]byte{},
		dialSteps: map[int]step{},
		clients:   map[string]string{},
	}
	f.grace.Store(60000)
	t.Cleanup(func() {
		if f.over.Load() {
			t.Errorf("the client made %d dials and data.connect calls: it isn't pacing them", dialBudget)
		}
	})
	var ln net.Listener
	if pipe {
		f.pipe = newPipeListener()
		f.socket = "pipe"
		ln = f.pipe
	} else {
		dir, err := os.MkdirTemp("", "rex")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(dir) })
		f.socket = filepath.Join(dir, "s.sock")
		if ln, err = net.Listen("unix", f.socket); err != nil {
			t.Fatal(err)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/control", f.control)
	mux.HandleFunc("/api/data", f.data)
	srv := &http.Server{Handler: mux}
	f.ln = ln
	go srv.Serve(ln)
	t.Cleanup(func() {
		srv.Close()
		f.mu.Lock()
		for _, c := range f.conns {
			c.CloseNow()
		}
		f.mu.Unlock()
	})
	return f
}

// dialer is how a client reaches the server.
func (f *fakeServer) dialer() dialFunc {
	if f.pipe != nil {
		return f.pipe.dial
	}
	return unixDialer(f.socket)
}

func (f *fakeServer) track(c *websocket.Conn) {
	f.mu.Lock()
	f.conns = append(f.conns, c)
	f.mu.Unlock()
}

// killControl drops every control connection.
func (f *fakeServer) killControl() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.controls {
		c.CloseNow()
	}
}

// dialBudget is more dials and data.connect calls than any test needs
// from a pacing client, and few enough that one that isn't pacing fails in
// a moment, without running away with memory or the fake clock.
const dialBudget = 1000

// budget counts a dial or data.connect call and reports whether it is
// within the budget. The call that spends it records the failure, stops
// the server taking connections, and closes the stream, so that the test
// ends even on the fake clock, which an unpaced client stops.
func (f *fakeServer) budget() bool {
	n := f.calls.Add(1)
	if n == dialBudget {
		f.over.Store(true)
		close(f.tooMany)
		if f.pipe != nil {
			f.pipe.stop() // the control connection stays up
		} else {
			f.ln.Close()
		}
		f.mu.Lock()
		onOver := f.onOver
		f.mu.Unlock()
		if onOver != nil {
			go onOver()
		}
	}
	return n < dialBudget
}

func (f *fakeServer) control(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols: []string{"rex.control.v1"},
		OnPingReceived: func(context.Context, []byte) bool {
			f.mu.Lock()
			f.pings = append(f.pings, time.Now())
			f.mu.Unlock()
			return !f.deaf.Load()
		},
	})
	if err != nil {
		return
	}
	f.track(c)
	f.mu.Lock()
	f.controls = append(f.controls, c)
	f.mu.Unlock()
	defer c.CloseNow()
	ctx := context.Background()
	f.controlDials.Add(1)
	if !f.budget() {
		return
	}
	_, data, err := c.Read(ctx)
	if err != nil {
		return
	}
	welcome, ok := f.hello(data)
	if !ok {
		return
	}
	c.Write(ctx, websocket.MessageText, welcome)
	if f.controlStall != nil {
		<-f.controlStall
	}
	for {
		_, data, err := c.Read(ctx)
		if err != nil {
			f.mu.Lock()
			switch websocket.CloseStatus(err) {
			case -1: // no close frame
			case websocket.StatusNormalClosure:
				f.controlNormal++
				f.controlFrames++
			default:
				f.controlFrames++
			}
			f.mu.Unlock()
			return
		}
		var req struct {
			ID      string `json:"id"`
			Method  string `json:"method"`
			Payload struct {
				Session     string  `json:"session_id"`
				Block       string  `json:"block_id"`
				DataRef     string  `json:"data_ref_id"`
				Subprotocol *string `json:"subprotocol"`
			} `json:"payload"`
		}
		json.Unmarshal(data, &req)
		a := req.Payload
		fail := func(code string, status int) []byte {
			b, _ := json.Marshal(map[string]any{"type": "response", "id": req.ID, "error": map[string]any{
				"code": code, "message": code, "status": status,
			}})
			return b
		}
		var resp []byte
		if m, _ := f.silentMethod.Load().(string); m != "" && req.Method == m {
			continue
		}
		switch {
		case req.Method == "x.revision": // answers as a view-changing call does
			resp, _ = json.Marshal(map[string]any{"type": "response", "id": req.ID, "payload": map[string]any{"revision": 7}})
		case req.Method != "data.connect":
			resp = fail("method_not_found", 404)
		case !f.budget():
			resp = fail("internal", 500)
		case a.Session == "" || a.Block == "" || a.DataRef != "terminal" ||
			(a.Subprotocol != nil && *a.Subprotocol != TerminalSubprotocol):
			// The client must name the session and block, and asks for
			// the terminal with its subprotocol ("Data Connections").
			f.t.Errorf("data.connect with arguments %s", data)
			resp = fail("bad_request", 400)
		case f.connectConflicts.Load() > 0:
			f.connectConflicts.Add(-1)
			resp = fail("conflict", 409)
		case f.connectErr.Load():
			resp = fail("not_found", 404)
		default:
			var tk [16]byte
			rand.Read(tk[:])
			f.mu.Lock()
			f.tickets[tk] = a.Block
			f.mu.Unlock()
			resp, _ = json.Marshal(map[string]any{"type": "response", "id": req.ID, "payload": map[string]any{
				"ticket": base64.RawURLEncoding.EncodeToString(tk[:]), "expires_in_ms": 60000,
			}})
		}
		c.Write(ctx, websocket.MessageText, resp)
	}
}

// hello reads a control hello and returns the welcome, or false to drop
// the connection without one.
func (f *fakeServer) hello(data []byte) ([]byte, bool) {
	var h struct {
		Type           string  `json:"type"`
		ReconnectToken *string `json:"reconnect_token"`
	}
	if err := json.Unmarshal(data, &h); err != nil || h.Type != "hello" {
		f.t.Errorf("first control message %s", data)
		return nil, false
	}
	if len(data) >= 512 {
		f.t.Errorf("hello is %d bytes; keep it under 512", len(data))
	}
	if h.ReconnectToken != nil && *h.ReconnectToken == "" {
		f.t.Errorf("hello with an empty reconnect_token: leave it out to start a new client")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	token := ""
	if h.ReconnectToken != nil {
		token = *h.ReconnectToken
	}
	f.helloTokens = append(f.helloTokens, token)
	if f.dropBeforeWelcome.Add(-1) >= 0 {
		return nil, false // the token stays valid
	}
	f.dropBeforeWelcome.Store(0)
	w := map[string]any{"type": "welcome", "protocol": "rex.control.v1", "api_revision": 24}
	if n := f.maxMessage.Load(); n != 0 {
		w["limits"] = map[string]any{"max_message_bytes": n}
	}
	if raw, _ := f.rawLimits.Load().(string); raw != "" {
		w["limits"] = json.RawMessage(raw)
	}
	if f.noClient.Load() {
		b, _ := json.Marshal(w)
		return b, true
	}
	id, resumed := f.clients[token]
	if resumed {
		delete(f.clients, token) // "the old token stops working"
	} else {
		f.nextClient++
		id = fmt.Sprintf("client:%d", f.nextClient)
	}
	var tk [16]byte
	rand.Read(tk[:])
	next := base64.RawURLEncoding.EncodeToString(tk[:])
	f.clients[next] = id
	f.issued = append(f.issued, next)
	cl := map[string]any{"id": id, "reconnect_token": next}
	if resumed {
		cl["resumed"] = true // like the real server, which leaves it out for a new client
	}
	w["client"] = cl
	if f.badWelcome.Load() {
		w["protocol"] = "rex.control.v0"
	}
	b, _ := json.Marshal(w)
	return b, true
}

// forgetClients makes the server forget every client, as a restarted one
// would, so that no reconnect token is accepted.
func (f *fakeServer) forgetClients() {
	f.mu.Lock()
	defer f.mu.Unlock()
	clear(f.clients)
}

func (f *fakeServer) data(w http.ResponseWriter, r *http.Request) {
	if !f.budget() {
		http.Error(w, "over budget", http.StatusServiceUnavailable)
		return
	}
	dial := f.dataDials.Add(1) - 1
	f.mu.Lock()
	f.dialTimes = append(f.dialTimes, time.Now())
	f.mu.Unlock()
	if f.dataDown.Load() || f.refuse.Add(-1) >= 0 {
		http.Error(w, "down", http.StatusServiceUnavailable)
		return
	}
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{TerminalSubprotocol}})
	if err != nil {
		return
	}
	f.active.Add(1)
	defer f.active.Add(-1)
	f.track(c)
	defer c.CloseNow()
	ctx := context.Background()
	_, msg, err := c.Read(ctx)
	if err != nil || len(msg) < 17 {
		return
	}
	var key [16]byte
	copy(key[:], msg[1:17])
	var plan step
	f.mu.Lock()
	f.dialTypes[int(dial)] = msg[0]
	// "A HELLO uses up its ticket even when the server refuses it", or the
	// handshake fails any other way.
	block, ticketOK := f.tickets[key]
	if msg[0] == msgHello {
		delete(f.tickets, key)
	}
	if f.plan != nil {
		plan = f.plan(int(dial), msg[0])
	}
	f.dialSteps[int(dial)] = plan
	f.mu.Unlock()
	switch plan.kind {
	case stepHangup:
		return
	case stepReject:
		f.mu.Lock()
		f.rejects = append(f.rejects, plan.reason)
		f.mu.Unlock()
		c.Write(ctx, websocket.MessageBinary, []byte{msgReject, plan.reason})
		c.Close(websocket.StatusPolicyViolation, "data handshake rejected")
		return
	}
	if plan.kind == stepStall || (msg[0] == msgResume && f.stallResume.Load()) || (msg[0] == msgHello && f.stallHello.Load()) {
		// Accept the WebSocket and never answer, until the client goes.
		f.stalled.Add(1)
		for {
			if _, _, err := c.Read(ctx); err != nil {
				return
			}
		}
	}
	// reject must be called with f.mu held; it unlocks it.
	reject := func(reason byte) {
		f.rejects = append(f.rejects, reason)
		f.serverRejects++
		f.mu.Unlock()
		c.Write(ctx, websocket.MessageBinary, []byte{msgReject, reason})
		c.Close(websocket.StatusPolicyViolation, "data handshake rejected")
	}

	f.mu.Lock()
	var st *fakeStream
	var from uint64
	var closeCode int32
	switch msg[0] {
	case msgHello:
		if !ticketOK {
			reject(0x01)
			return
		}
		if len(f.helloRejects) > 0 {
			reason := f.helloRejects[0]
			f.helloRejects = f.helloRejects[1:]
			f.rejectedHellos++
			reject(reason)
			return
		}
		for _, old := range f.streams {
			if old.block == block {
				old.ended = true // "The server ends the waiting stream and starts a new one."
			}
		}
		f.hellos++
		f.helloTimes = append(f.helloTimes, time.Now())
		st = &fakeStream{n: len(f.streams) + 1, block: block}
		binary.Read(rand.Reader, binary.LittleEndian, &st.nonce)
		st.nonce |= 1
		// "A terminal's stream starts with a snapshot."
		st.out = fmt.Appendf(nil, "SNAP%d|", st.n)
		f.streams = append(f.streams, st)
		if closeCode = f.closeAfterHello.Load(); closeCode != 0 {
			st.ended = true
		}
	case msgResume:
		if len(msg) < 25 {
			reject(0x05)
			return
		}
		st = f.byToken[key]
		from = binary.LittleEndian.Uint64(msg[17:25])
		switch {
		case st == nil, // unknown or rotated-out token
			!st.droppedAt.IsZero() && time.Since(st.droppedAt) > f.hold():
			reject(0x01)
			return
		case st.ended:
			reject(0x03)
			return
		case f.resumeReject.Load() != 0:
			reject(byte(f.resumeReject.Load()))
			return
		case from < st.sent:
			// "0x03 ... or a RESUME counted fewer bytes than the server
			// sent." "The count must be exact, or the server refuses the
			// resume and ends the stream."
			st.ended = true
			reject(0x03)
			return
		case from > st.sent:
			// "0x05 ... or a RESUME counted more bytes than the server sent."
			st.ended = true
			reject(0x05)
			return
		}
		f.resumes = append(f.resumes, from)
	default:
		reject(0x05)
		return
	}
	// "Each welcome has a new token"; the old one stops working.
	for k, v := range f.byToken {
		if v == st {
			delete(f.byToken, k)
		}
	}
	var tok [16]byte
	rand.Read(tok[:])
	f.byToken[tok] = st
	st.droppedAt = time.Time{}
	st.conn = c
	nonce := st.nonce
	if msg[0] == msgResume && f.resumeWrongNonce.Load() {
		nonce++
	}
	// Continue "from the first byte you haven't received".
	replay := append([]byte(nil), st.out[from:]...)
	st.sent = uint64(len(st.out))
	f.mu.Unlock()
	// However the connection ends, the stream waits for a resume from then
	// on, unless it ended or moved to a newer connection.
	defer func() {
		f.mu.Lock()
		if st.conn == c && st.droppedAt.IsZero() {
			st.droppedAt = time.Now()
		}
		f.mu.Unlock()
	}()

	wel := make([]byte, 32)
	wel[0] = msgWelcome
	copy(wel[1:17], tok[:])
	binary.LittleEndian.PutUint32(wel[20:24], f.grace.Load())
	binary.LittleEndian.PutUint64(wel[24:32], nonce)
	if c.Write(ctx, websocket.MessageBinary, wel) != nil {
		return
	}
	if len(replay) > 0 && c.Write(ctx, websocket.MessageBinary, replay) != nil {
		return
	}
	if closeCode != 0 {
		c.Close(websocket.StatusCode(closeCode), "data reconnect required")
		return
	}
	switch plan.kind {
	case stepDrop:
		return
	case stepHold:
		// Until the hold is over or the connection ends, so that nothing
		// is left sleeping when a test ends early.
		gone := make(chan struct{})
		go func() {
			defer close(gone)
			c.Read(ctx)
		}()
		select {
		case <-time.After(plan.hold):
		case <-gone:
		}
		return
	case stepWrite:
		data := bytes.Repeat([]byte{plan.fill}, plan.n)
		f.mu.Lock()
		st.out = append(st.out, data...)
		st.sent = uint64(len(st.out))
		f.mu.Unlock()
		if c.Write(ctx, websocket.MessageBinary, data) != nil {
			return
		}
		f.mu.Lock()
		st.out = append(st.out, bytes.Repeat([]byte{plan.fill + 1}, plan.lost)...)
		f.mu.Unlock()
		return
	case stepClose:
		if !plan.keep {
			f.mu.Lock()
			st.ended = true
			f.mu.Unlock()
		}
		c.Close(plan.code, plan.text)
		return
	}

	// Watch for the client closing the connection.
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		_, _, err := c.Read(ctx)
		if websocket.CloseStatus(err) == websocket.StatusNormalClosure {
			f.mu.Lock()
			f.normal++
			st.ended = true
			f.mu.Unlock()
		}
	}()
	dropped := func() {
		f.mu.Lock()
		st.droppedAt = time.Now()
		f.mu.Unlock()
		c.CloseNow()
	}
	for {
		var cmd any
		select {
		case cmd = <-f.cmds:
		case <-gone:
			return
		}
		switch cmd := cmd.(type) {
		case cmdWrite:
			f.mu.Lock()
			st.out = append(st.out, cmd...)
			st.sent = uint64(len(st.out))
			f.mu.Unlock()
			if c.Write(ctx, websocket.MessageBinary, cmd) != nil {
				return
			}
		case cmdText:
			if c.Write(ctx, websocket.MessageText, []byte(cmd)) != nil {
				return
			}
		case cmdLose:
			f.mu.Lock()
			st.out = append(st.out, cmd...)
			f.mu.Unlock()
			dropped()
			return
		case cmdSentLost:
			f.mu.Lock()
			st.out = append(st.out, cmd...)
			st.sent = uint64(len(st.out))
			f.mu.Unlock()
			dropped()
			return
		case cmdDrop:
			dropped()
			return
		case cmdClose:
			f.mu.Lock()
			if cmd.keep {
				st.droppedAt = time.Now()
			} else {
				st.ended = true
			}
			f.mu.Unlock()
			c.Close(cmd.code, cmd.reason)
			return
		}
	}
}

// hold is how long a dropped stream stays resumable.
func (f *fakeServer) hold() time.Duration {
	ms := f.holdMs.Load()
	if ms == 0 {
		ms = f.grace.Load()
	}
	return time.Duration(ms) * time.Millisecond
}

// step is how the fake server treats one data connection (see plan).
type step struct {
	kind   stepKind
	reason byte                 // stepReject
	code   websocket.StatusCode // stepClose
	text   string               // stepClose
	keep   bool                 // stepClose: the stream stays waiting for a resume
	hold   time.Duration        // stepHold
	n      int                  // stepWrite: bytes sent
	lost   int                  // stepWrite: bytes added to the stream but not sent
	fill   byte                 // stepWrite: the bytes sent; the lost ones are fill+1
}

type stepKind int

const (
	stepNormal stepKind = iota // serve as usual
	stepHangup                 // drop the connection without answering the handshake
	stepStall                  // never answer the handshake
	stepReject                 // REJECT with reason
	stepDrop                   // WELCOME and replay, then drop
	stepClose                  // WELCOME and replay, then close with code
	stepHold                   // WELCOME and replay, wait hold, then drop
	stepWrite                  // WELCOME and replay, send n bytes, lose lost more, then drop
)

func (s step) String() string {
	switch s.kind {
	case stepHangup:
		return "hangup"
	case stepStall:
		return "stall"
	case stepReject:
		return fmt.Sprintf("reject 0x%02x", s.reason)
	case stepDrop:
		return "drop"
	case stepClose:
		return fmt.Sprintf("close %d %q", s.code, s.text)
	case stepHold:
		return fmt.Sprintf("hold %v", s.hold)
	case stepWrite:
		return fmt.Sprintf("write %d lose %d", s.n, s.lost)
	}
	return "normal"
}

func (f *fakeServer) stream(n int) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]byte(nil), f.streams[n-1].out...)
}
