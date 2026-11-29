package client

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/coder/websocket"
	"go.mitchellh.com/libghostty"

	"github.com/RESPRiT/trex/internal/rex"
)

var errRefused = errors.New("connection refused")

// settle lets virtual time pass, then waits for everything to block.
func settle(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

// send types keys, one at a time: each is handled, and what it started
// has finished or blocked, before the next. If the loop isn't taking
// input (it quit), it fails the test rather than block.
func send(t *testing.T, c *Client, names ...string) {
	t.Helper()
	for _, n := range names {
		select {
		case c.inputCh <- uv.KeyPressEvent(key(n)):
		default:
			t.Errorf("key %s not taken: the loop has stopped reading input", n)
			return
		}
		synctest.Wait()
	}
}

func repeat(s dialStep, n int) []dialStep {
	var p []dialStep
	for range n {
		p = append(p, s)
	}
	return p
}

func methods(calls []call) []string {
	var m []string
	for _, c := range calls {
		m = append(m, c.Method)
	}
	return m
}

func offsets(times []time.Time, t0 time.Time) []time.Duration {
	var d []time.Duration
	for _, t := range times {
		d = append(d, t.Sub(t0))
	}
	return d
}

func ms(v ...int) []time.Duration {
	var d []time.Duration
	for _, x := range v {
		d = append(d, time.Duration(x)*time.Millisecond)
	}
	return d
}

func take(blocks ...string) call { return ownCall("take", blocks) }

// ask is own_block with mode request.
func ask(blocks ...string) call { return ownCall("request", blocks) }

func ownCall(mode string, blocks []string) call {
	b, _ := json.Marshal(blocks)
	return call{"session.own_block", `{"block_ids":` + string(b) + `,"mode":"` + mode + `","session_id":"sess"}`}
}

func isResize(cl call, block string) bool {
	return cl.Method == "com.superlogical.terminal.resize" && strings.Contains(cl.Payload, `"block_id":"`+block+`"`)
}

// ownersView has window w0 split into b0 | (b2 / b3), owned as given.
func ownersView(b0, b2, b3 string) rex.View {
	return rex.View{Revision: 10, Label: "work", ActiveWindowID: "w0", Windows: []rex.Window{{
		WindowID: "w0", Label: "one", FocusedBlockID: "b0", Layers: []rex.Layer{{
			Kind: "tiled",
			Layout: &rex.Node{Split: &rex.Split{Direction: "horizontal", Ratio: 0.5,
				Before: rex.Node{BlockID: "b0"},
				After: rex.Node{Split: &rex.Split{Direction: "vertical", Ratio: 0.5,
					Before: rex.Node{BlockID: "b2"}, After: rex.Node{BlockID: "b3"}}}}},
			Blocks: []rex.Block{{BlockID: "b0", Owner: b0}, {BlockID: "b2", Owner: b2}, {BlockID: "b3", Owner: b3}},
		}},
	}}}
}

func withLayout(v rex.View) func(*fakeRex) {
	return func(f *fakeRex) { f.layout = v }
}

// snapshot is a terminal stream's start, as the server sends one: a 20x5
// snapshot showing lines, then its size, marked with the fake's nonce.
func snapshot(t *testing.T, lines ...string) []byte {
	t.Helper()
	src, err := libghostty.NewTerminal(libghostty.WithSize(20, 5), libghostty.WithMaxScrollbackBytes(1<<20))
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	src.VTWrite([]byte(strings.Join(lines, "\r\n")))
	snap, err := src.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	return append(snap, fmt.Sprintf(resizeMsg, 20, 5)...)
}

// frameRows returns the frame's rows, or nil and a test error. Safe on the
// loop.
func frameRows(t *testing.T, c *Client) []string {
	f, err := c.frame()
	if err != nil {
		t.Errorf("frame: %v", err)
		return nil
	}
	var rows []string
	for y := range f.H {
		rows = append(rows, rowText(f, y))
	}
	return rows
}

func screenHas(rows []string, s string) bool {
	for _, r := range rows {
		if strings.Contains(r, s) {
			return true
		}
	}
	return false
}

// While the server is down the status line says so, and attempts are
// paced: exact doubling waits from 250ms to the 5s cap. The fresh view is
// applied once back.
func TestReconnectPacing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t)
		f.setPlan(dialStep{}, repeat(dialStep{err: errRefused}, 8)...)
		startLoop(t, c)
		synctest.Wait()
		t0 := time.Now()
		l.drop() // within redialStable of connecting: the first attempt waits
		synctest.Wait()
		onLoop(t, c, func() {
			if m := c.statusModel(); !slices.Contains(m.Indicators, "reconnecting…") {
				t.Errorf("indicators %q while down", m.Indicators)
			}
		})
		settle(time.Minute)
		dials, _, _ := f.state()
		if got, want := offsets(dials, t0), ms(250, 750, 1750, 3750, 7750, 12750, 17750, 22750, 27750); !slices.Equal(got, want) {
			t.Errorf("dials at %v, want %v", got, want)
		}
		onLoop(t, c, func() {
			if m := c.statusModel(); c.rc.down || len(m.Indicators) != 0 || !c.online() {
				t.Errorf("after reconnecting: down %v, indicators %q, online %v", c.rc.down, m.Indicators, c.online())
			}
			// Revision 10 at attach, 11 when the drop left b0 and b2
			// without an owner, 12 when the resume gave them back.
			if c.view.Revision != 12 || c.view.Windows[0].Label != "one-12" || !c.link.Resumed() {
				t.Errorf("view revision %d, label %q, resumed %v; want the fresh view, resumed", c.view.Revision, c.view.Windows[0].Label, c.link.Resumed())
			}
		})
	})
}

// A server that stays down gets an attempt every 5s at most, for good.
func TestReconnectSteadyState(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t)
		f.setPlan(dialStep{err: errRefused})
		startLoop(t, c)
		synctest.Wait()
		l.drop()
		settle(10 * time.Minute)
		dials, _, _ := f.state()
		if n := len(dials); n < 115 || n > 600/5+8 {
			t.Errorf("%d dials in 10 minutes, want about %d", n, 600/5)
		}
		for i := 6; i < len(dials); i++ {
			if d := dials[i].Sub(dials[i-1]); d != redialMax {
				t.Fatalf("dials %d and %d %v apart, want %v", i-1, i, d, redialMax)
			}
		}
	})
}

// Losing a connection that stayed up reconnects at once; losing one that
// didn't waits. Each reconnects from the newest connection and continues
// the same client.
func TestReconnectFromNewest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t)
		startLoop(t, c)
		settle(redialStable)
		t0 := time.Now()
		l.drop()
		settle(time.Second)
		t1 := time.Now()
		f.newest().drop()
		settle(time.Second)
		dials, _, _ := f.state()
		if len(dials) != 2 {
			t.Fatalf("%d dials, want 2", len(dials))
		}
		if dials[0] != t0 || dials[1].Sub(t1) != redialMin {
			t.Errorf("dials %v after the first drop and %v after the second, want 0 and %v", dials[0].Sub(t0), dials[1].Sub(t1), redialMin)
		}
		onLoop(t, c, func() {
			if c.link != link(f.newest()) || !c.link.Resumed() || c.clientID != "me" {
				t.Errorf("link newest %v, resumed %v, client %q", c.link == link(f.newest()), c.link.Resumed(), c.clientID)
			}
		})
	})
}

// A resumed client keeps its streams, and the server gave back its blocks
// and kept their sizes: nothing to send. Keys typed while down go nowhere.
func TestReconnectResumed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t)
		startLoop(t, c)
		synctest.Wait()
		s0, s2 := f.mustStream(t, "b0", 0), f.mustStream(t, "b2", 0)
		l.sent()
		l.drop()
		synctest.Wait()
		send(t, c, "a", "b")
		if calls := l.sent(); len(calls) != 0 {
			t.Errorf("calls while down: %v", calls)
		}
		settle(time.Second)
		_, opens, _ := f.state()
		nl := f.newest()
		onLoop(t, c, func() {
			if c.link != link(nl) || !nl.resumed || c.panes["b0"].stream != s0 || c.panes["b2"].stream != s2 {
				t.Errorf("not resumed with the streams kept")
			}
		})
		if s0.isClosed() || s2.isClosed() || opens["b0"] != 1 || opens["b2"] != 1 {
			t.Errorf("streams closed %v %v, opens %v", s0.isClosed(), s2.isClosed(), opens)
		}
		if calls := nl.sent(); len(calls) != 0 {
			t.Errorf("after reattach sent %v, want nothing", calls)
		}
		if got := nl.requested(); !slices.Equal(got, []string{"server.status", "session.attach"}) {
			t.Errorf("requests %v", got)
		}
	})
}

// A new client closes and reopens its streams and requests and sizes its
// blocks, but keeps pane modes and the overlay; a pane that isn't ready
// still reads as nil.
func TestReconnectNewClient(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t)
		f.setPlan(dialStep{}, dialStep{forget: true})
		startLoop(t, c)
		synctest.Wait()
		s0 := f.mustStream(t, "b0", 0)
		m, o := &fakePaneMode{}, &fakeOverlay{}
		onLoop(t, c, func() {
			c.setPaneMode("b0", m)
			c.setOverlay(o)
		})
		l.drop()
		settle(time.Second)
		_, opens, _ := f.state()
		nl := f.newest()
		if !s0.isClosed() || opens["b0"] != 2 || opens["b2"] != 2 {
			t.Errorf("old stream closed %v, opens %v", s0.isClosed(), opens)
		}
		if calls := nl.sent(); len(calls) != 3 || calls[0] != ask("b0", "b2") {
			t.Errorf("after reattach sent %v", calls)
		}
		onLoop(t, c, func() {
			if c.clientID != "new1" || c.paneModes["b0"] != m || c.overlay != o || m.closes != 0 || o.closes != 0 {
				t.Errorf("client %q, mode kept %v (closes %d), overlay kept %v (closes %d)",
					c.clientID, c.paneModes["b0"] == m, m.closes, c.overlay == o, o.closes)
			}
			if s := f.stream("b0", -1); s == nil || c.panes["b0"].stream != s || c.pane("b0") != nil {
				t.Errorf("b0: on the new stream %v, pane %v", s != nil && c.panes["b0"].stream == s, c.pane("b0"))
			}
		})
	})
}

// Blocks taken at the first attach are requested by a new client, which
// takes nothing: it wasn't the user's doing.
func TestNewClientRequestsBlocks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, withLayout(ownersView("", "", "")))
		f.setPlan(dialStep{}, dialStep{forget: true})
		startLoop(t, c)
		synctest.Wait()
		if calls := l.sent(); len(calls) == 0 || calls[0] != take("b0", "b2", "b3") {
			t.Fatalf("first attach sent %v", calls)
		}
		l.drop()
		settle(time.Second)
		if calls := f.newest().sent(); len(calls) == 0 || calls[0] != ask("b0", "b2", "b3") {
			t.Errorf("after a new-client reconnect sent %v, want %v first", calls, ask("b0", "b2", "b3"))
		}
	})
}

// A client down longer than the server keeps it comes back as a new one:
// its panes are reopened once each and its blocks requested.
func TestReconnectAfterTokenExpired(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t)
		f.setPlan(dialStep{err: errRefused})
		startLoop(t, c)
		synctest.Wait()
		l.drop()
		settle(keepClient + 10*time.Second)
		f.setPlan(dialStep{})
		settle(10 * time.Second)
		_, opens, _ := f.state()
		if opens["b0"] != 2 || opens["b2"] != 2 {
			t.Errorf("opens %v, want each block reopened once", opens)
		}
		if calls := f.newest().sent(); len(calls) == 0 || calls[0] != ask("b0", "b2") {
			t.Errorf("sent %v, want the blocks requested", calls)
		}
		onLoop(t, c, func() {
			if c.clientID != "new1" || c.link.Resumed() {
				t.Errorf("client %q, resumed %v", c.clientID, c.link.Resumed())
			}
		})
	})
}

// After a resumed reconnect trex claims nothing: a block with no owner
// and one another client took both wait for the next typed key, which
// takes them with no resize, since the server kept trex's sizes. After a
// new-client reconnect to a restarted server it requests them all.
func TestReconnectOwnership(t *testing.T) {
	for _, newClient := range []bool{false, true} {
		t.Run(fmt.Sprintf("newClient=%v", newClient), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, f, l := loopClient(t, withLayout(ownersView("me", "me", "me")))
				f.setPlan(dialStep{}, dialStep{forget: newClient})
				startLoop(t, c)
				synctest.Wait()
				l.drop()
				synctest.Wait()
				f.setOwner("b3", "rex-app") // taken while trex is away
				f.setOwner("b2", "")        // given up while trex is away
				settle(time.Second)
				nl := f.newest()
				calls := nl.sent()
				if newClient {
					if len(calls) != 4 || calls[0] != ask("b0", "b2", "b3") {
						t.Errorf("new client sent %v", calls)
					}
					return
				}
				if len(calls) != 0 {
					t.Errorf("resumed client sent %v, want nothing", calls)
				}
				send(t, c, "a")
				calls = nl.sent()
				if len(calls) != 2 || calls[0] != take("b2", "b3") || calls[1] != (call{"client.key", keyJSON(t, "a")}) {
					t.Errorf("a typed key sent %v, want b2 and b3 taken, then the key", calls)
				}
			})
		})
	}
}

// A block trex owns, from a resume or because trex created it, that
// another client then takes is taken back only by a typed key, not by
// the view change.
func TestOwnedBlocksNotStolenBack(t *testing.T) {
	for _, resumed := range []bool{false, true} {
		t.Run(fmt.Sprintf("resumed=%v", resumed), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				// Owned by "me" from the start, as blocks trex created are.
				c, f, l := loopClient(t)
				startLoop(t, c)
				synctest.Wait()
				if resumed {
					l.drop()
					settle(time.Second)
				}
				nl := f.newest()
				nl.sent()
				f.setOwner("b2", "rex-app")
				settle(time.Second)
				if calls := nl.sent(); len(calls) != 0 {
					t.Errorf("another client's take sent %v, want nothing", calls)
				}
				send(t, c, "a")
				if calls := nl.sent(); len(calls) != 2 || calls[0] != take("b2") || calls[1] != (call{"client.key", keyJSON(t, "a")}) {
					t.Errorf("a typed key sent %v, want b2 taken back, then the key", calls)
				}
			})
		})
	}
}

// A failed session.attach after a successful reconnect drops that
// connection without a close frame, so the client survives and the next
// attempt continues it from that connection's token.
func TestAttachFailureKeepsClient(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t)
		conflict := &rex.APIError{Code: "conflict", Message: "busy", Status: 409}
		f.setPlan(dialStep{}, dialStep{attachErr: conflict})
		startLoop(t, c)
		synctest.Wait()
		s0 := f.mustStream(t, "b0", 0)
		l.drop()
		settle(time.Second)
		_, _, links := f.state()
		if len(links) != 3 {
			t.Fatalf("%d connections, want 3", len(links))
		}
		if closes, abandons := links[1].closed(); closes != 0 || abandons != 1 {
			t.Errorf("failed attempt's connection: %d close frames, %d abandoned; want 0 and 1", closes, abandons)
		}
		onLoop(t, c, func() {
			if c.link != link(links[2]) || !c.link.Resumed() || c.clientID != "me" || c.panes["b0"].stream != s0 {
				t.Errorf("not resumed: link %v, resumed %v, client %q", c.link == link(links[2]), c.link.Resumed(), c.clientID)
			}
		})
	})
}

// A hung attempt, at the dial or at session.attach, times out after
// attemptTimeout, counts as a strike, and the next attempt goes out.
func TestHungAttempt(t *testing.T) {
	for _, step := range []dialStep{{hang: true}, {hangAttach: true}} {
		t.Run(fmt.Sprintf("hangAttach=%v", step.hangAttach), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, f, l := loopClient(t)
				f.setPlan(dialStep{}, step)
				startLoop(t, c)
				synctest.Wait()
				t0 := time.Now()
				l.drop()
				settle(time.Minute)
				dials, _, _ := f.state()
				if got, want := offsets(dials, t0), ms(250, 10750); !slices.Equal(got, want) {
					t.Errorf("dials at %v, want %v", got, want)
				}
				onLoop(t, c, func() {
					if c.rc.down || !c.link.Resumed() {
						t.Errorf("down %v, resumed %v", c.rc.down, c.link.Resumed())
					}
				})
			})
		})
	}
}

// logLines captures the log for the rest of the test.
type logLines struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (w *logLines) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func captureLog(t *testing.T) *logLines {
	w := &logLines{}
	out, flags := log.Writer(), log.Flags()
	log.SetOutput(w)
	log.SetFlags(0)
	t.Cleanup(func() { log.SetOutput(out); log.SetFlags(flags) })
	return w
}

// matching returns the captured lines that contain s.
func (w *logLines) matching(s string) []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var m []string
	for _, l := range strings.Split(w.buf.String(), "\n") {
		if strings.Contains(l, s) {
			m = append(m, l)
		}
	}
	return m
}

// A false positive: one pong missed on an otherwise healthy server. rex
// ends the link with its ping-timeout error (errPingTimeout's text) and
// no close frame; the client logs that once, makes exactly one attempt,
// at once after a stable connection, and the server resumes it. The
// streams and the copy mode are untouched, and typing works.
func TestPingFalsePositiveResumes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t)
		addDrawer(t, c)
		startLoop(t, c)
		synctest.Wait()
		s0, s2 := f.mustStream(t, "b0", 0), f.mustStream(t, "b2", 0)
		s0.data <- historySnapshot(t, 30)
		synctest.Wait()
		send(t, c, "ctrl+b", "[")
		var m *copyMode
		onLoop(t, c, func() { m, _ = c.paneModes["b0"].(*copyMode) })
		if m == nil {
			t.Fatal("not in copy mode")
		}
		settle(redialStable)
		logs := captureLog(t)
		pingErr := errors.New("no answer to a ping within 1m0s (pinging every 2m0s): treating the Rex server as gone")
		t0 := time.Now()
		l.dropWith(pingErr)
		settle(time.Minute)

		dials, opens, _ := f.state()
		if got := offsets(dials, t0); !slices.Equal(got, ms(0)) {
			t.Errorf("dials at %v, want [0s]", got)
		}
		if opens["b0"] != 1 || opens["b2"] != 1 {
			t.Errorf("opens %v: streams reopened", opens)
		}
		if closes, abandons := l.closed(); closes != 0 || abandons != 0 {
			t.Errorf("the old connection: %d close frames, %d abandoned", closes, abandons)
		}
		want := "lost connection to the Rex server: " + pingErr.Error()
		if got := logs.matching("ping"); len(got) != 1 || got[0] != want {
			t.Errorf("log lines about the ping: %q, want [%q]", got, want)
		}
		var before viewState
		onLoop(t, c, func() {
			if c.rc.down || c.link != f.newest() || !c.link.Resumed() || c.clientID != "me" {
				t.Errorf("down %v, resumed %v, client %q", c.rc.down, c.link.Resumed(), c.clientID)
			}
			if c.paneModes["b0"] != m {
				t.Errorf("copy mode replaced")
			}
			if c.panes["b0"].stream != s0 || c.panes["b2"].stream != s2 || s0.isClosed() || s2.isClosed() {
				t.Errorf("streams replaced or closed")
			}
			before = m.viewState()
		})
		send(t, c, "k")
		onLoop(t, c, func() {
			if m.viewState() == before {
				t.Errorf("copy mode didn't move")
			}
		})
		send(t, c, "q", "a")
		if got := methods(f.newest().sent()); !slices.Contains(got, "client.key") {
			t.Errorf("typing sent %v", got)
		}
	})
}

// sessionEnded checks how a client ended because its session did: the
// loop returned ErrExited, which Attach passes on (outcome), and cleanup
// and leave, which finished() ran once, closed the mode, the overlay, and
// every stream, and left left with a close frame.
func sessionEnded(t *testing.T, f *fakeRex, finished func() (error, bool), m *fakePaneMode, o *fakeOverlay, left *fakeLink) {
	t.Helper()
	err, ended := finished()
	if !ended || err != ErrExited || outcome(err) != ErrExited {
		t.Fatalf("ended %v with %v", ended, err)
	}
	if m.closes != 1 || o.closes != 1 {
		t.Errorf("closes: mode %d, overlay %d", m.closes, o.closes)
	}
	f.mu.Lock()
	for b, ss := range f.streams {
		for i, s := range ss {
			if !s.isClosed() {
				t.Errorf("stream %d of %s left open", i, b)
			}
		}
	}
	f.mu.Unlock()
	if closes, abandons := left.closed(); closes != 1 || abandons != 0 {
		t.Errorf("the connection left: %d close frames, %d abandoned", closes, abandons)
	}
}

// The server back without the session ends the client like a destroyed
// session; an unreachable server doesn't. The attempt's connection is
// installed for leave to close: leave waits for its Close (held here by
// a gate) and returns once it is done, with a close frame.
func TestReconnectSessionGone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := make(chan struct{})
		c, f, l := loopClient(t, func(f *fakeRex) { f.closeBlock = gate })
		f.setPlan(dialStep{gone: true}, dialStep{err: errRefused}, dialStep{err: errRefused})
		_, finished := startLoop(t, c)
		m, o := &fakePaneMode{}, &fakeOverlay{}
		onLoop(t, c, func() {
			c.setPaneMode("b0", m)
			c.setOverlay(o)
		})
		synctest.Wait()
		l.drop()
		settle(time.Second)
		if _, ended := finished(); ended {
			close(gate)
			t.Fatal("quit while the server was unreachable")
		}
		settle(5 * time.Second)
		if dials, _, _ := f.state(); len(dials) != 3 {
			t.Errorf("%d dials, want 3", len(dials))
		}
		// The loop has returned; finished runs cleanup and leave.
		t0 := time.Now()
		left := make(chan struct{})
		go func() { finished(); close(left) }()
		synctest.Wait()
		select {
		case <-left:
			t.Errorf("leave returned without waiting for the attempt's connection to close")
		default:
		}
		if closes, _ := f.newest().closed(); closes != 0 {
			t.Errorf("the attempt's connection closed %d times before leave", closes)
		}
		close(gate)
		synctest.Wait()
		select {
		case <-left:
		default:
			t.Fatal("leave still waiting after the close finished")
		}
		if d := time.Since(t0); d != 0 {
			t.Errorf("leave took %v", d)
		}
		sessionEnded(t, f, finished, m, o, f.newest())
		if closes, _ := l.closed(); closes != 0 {
			t.Errorf("the dropped connection closed %d times", closes)
		}
	})
}

// session_destroyed for another session is ignored; for this one it
// leaves through quit, and cleanup and leave close the overlay, the
// modes, the streams, and the connection once.
func TestSessionDestroyedEvent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t)
		_, finished := startLoop(t, c)
		m, o := &fakePaneMode{}, &fakeOverlay{}
		onLoop(t, c, func() {
			c.setPaneMode("b0", m)
			c.setOverlay(o)
		})
		l.events <- rex.Event{Type: "session_destroyed", Payload: json.RawMessage(`{"session_id":"other"}`)}
		synctest.Wait()
		if _, ended := finished(); ended {
			t.Fatal("quit for another session's session_destroyed")
		}
		if _, opens, _ := f.state(); opens["b0"] != 1 || opens["b2"] != 1 {
			t.Fatalf("opens %v", opens)
		}
		l.events <- rex.Event{Type: "session_destroyed", Payload: json.RawMessage(`{"session_id":"sess"}`)}
		synctest.Wait()
		sessionEnded(t, f, finished, m, o, l)
		if dials, _, _ := f.state(); len(dials) != 0 {
			t.Errorf("%d dials after the session ended", len(dials))
		}
	})
}

// noWindows empties the fake's session before the client attaches.
func noWindows(f *fakeRex) { f.layout.Windows, f.layout.ActiveWindowID = nil, "" }

// Attached to a session that is already empty (Rex keeps one), the
// client stays, showing only the status line, and keys and detach still
// work: only losing the last window while attached ends it
// (TestSessionEmptied). Nothing asks for the clients or destroys.
func TestEmptySessionAttached(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, noWindows)
		_, finished := startLoop(t, c)
		synctest.Wait()
		settle(time.Second)
		if _, ended := finished(); ended {
			t.Fatal("quit attached to an empty session")
		}
		if got := l.requested(); slices.Contains(got, "session.list_clients") || f.destroys() != 0 {
			t.Errorf("requested %v, %d destroys", got, f.destroys())
		}
		onLoop(t, c, func() {
			if len(c.view.Windows) != 0 || c.lay != nil {
				t.Errorf("windows %v, layout %v", c.view.Windows, c.lay)
			}
			fr, err := c.frame()
			if err != nil {
				t.Errorf("frame: %v", err)
				return
			}
			for y := range c.h - 1 {
				if got := strings.TrimSpace(rowText(fr, y)); got != "" {
					t.Errorf("row %d: %q", y, got)
				}
			}
			if got := strings.TrimSpace(rowText(fr, c.h-1)); got != "[work]" {
				t.Errorf("status line %q", got)
			}
		})
		send(t, c, "a", "ctrl+b", "d")
		err, ended := finished()
		if !ended || err != errDetached || outcome(err) != nil {
			t.Fatalf("ended %v with %v", ended, err)
		}
		if closes, abandons := l.closed(); closes != 1 || abandons != 0 {
			t.Errorf("the connection: %d close frames, %d abandoned", closes, abandons)
		}
	})
}

// With no windows, the commands that act on a pane do nothing and send
// nothing, and a typed key is sent as usual (the server answers it with
// handled false, never an error). The server's conflict for a focus or
// navigation call shows as one short hint; any other refusal shows as
// it is: another error for those calls, and a conflict for new-window
// (a limit). With a window, the navigation conflict shows as it is too.
// new-window still works, and the client is usable again once the view
// has a window, whichever client made it.
func TestNoWindows(t *testing.T) {
	for _, ours := range []bool{true, false} {
		t.Run(fmt.Sprintf("new-window from us=%v", ours), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, f, l := loopClient(t, noWindows)
				startLoop(t, c)
				synctest.Wait()
				settle(time.Second)
				l.sent()
				send(t, c, "ctrl+b", "x", "y", "ctrl+b", "%", "ctrl+b", `"`, "ctrl+b", "z", "ctrl+b", "[")
				if got := l.sent(); len(got) != 0 {
					t.Errorf("pane commands sent %v", got)
				}
				onLoop(t, c, func() {
					if c.message != "" || len(c.paneModes) != 0 {
						t.Errorf("message %q, modes %v", c.message, c.paneModes)
					}
				})
				refuseWith := func(method, code string) string {
					onLoop(t, c, func() { c.message = "" })
					l.asyncErrs <- &rex.CallError{Method: method, Err: &rex.APIError{Code: code, Message: "no", Status: 409}}
					synctest.Wait()
					var msg string
					onLoop(t, c, func() { msg = c.message })
					return msg
				}
				refuse := func(method string) string { return refuseWith(method, "conflict") }
				// next-window and previous-window are trex's alone: they
				// say so themselves.
				for _, k := range []string{"n", "p"} {
					onLoop(t, c, func() { c.message = "" })
					send(t, c, "ctrl+b", k)
					var msg string
					onLoop(t, c, func() { msg = c.message })
					if got := l.sent(); len(got) != 0 || msg != "no windows: C-b c creates one" {
						t.Errorf("prefix %s sent %v, message %q", k, got, msg)
					}
				}
				for _, k := range []struct{ key, method string }{
					{"o", "session.focus_next_pane"},
					{"Up", "session.focus_direction"},
				} {
					send(t, c, "ctrl+b", k.key)
					if got := methods(l.sent()); !slices.Equal(got, []string{k.method}) {
						t.Errorf("prefix %s sent %v", k.key, got)
					}
					if msg := refuse(k.method); msg != "no windows: C-b c creates one" {
						t.Errorf("prefix %s: message %q", k.key, msg)
					}
				}
				if msg := refuseWith("session.focus_next_pane", "internal"); msg != "session.focus_next_pane: internal: no" {
					t.Errorf("another error: message %q", msg)
				}
				if msg := refuse("session.new_window"); msg != "session.new_window: conflict: no" {
					t.Errorf("new-window at a limit: message %q", msg)
				}
				send(t, c, "a")
				// The new window's block is its creator's: ours (the fake
				// makes it on new-window), or another client's.
				block := "n1"
				if ours {
					send(t, c, "ctrl+b", "c")
				} else {
					l.sent()
					block = "b9"
					f.addWindow("w9", block, "rex-app")
				}
				settle(time.Second)
				_, opens, _ := f.state()
				if opens[block] != 1 {
					t.Errorf("opens %v", opens)
				}
				// Ours is sized; another client's is left alone. Neither
				// is claimed.
				got := l.sent()
				if ours && !slices.Equal(methods(got), []string{"client.key", "session.new_window", "com.superlogical.terminal.resize"}) ||
					!ours && len(got) != 0 {
					t.Errorf("sent %v", got)
				}
				onLoop(t, c, func() {
					if c.lay == nil || c.focused() != block {
						t.Errorf("layout %v, focused %q", c.lay, c.focused())
					}
				})
				if msg := refuse("session.focus_next_pane"); msg != "session.focus_next_pane: conflict: no" {
					t.Errorf("with a window: message %q", msg)
				}
				// Typing takes another client's block, then sends the key.
				send(t, c, "a")
				want := []string{"client.key"}
				if !ours {
					want = []string{"session.own_block", "com.superlogical.terminal.resize", "client.key"}
				}
				if got := methods(l.sent()); !slices.Equal(got, want) {
					t.Errorf("typing sent %v, want %v", got, want)
				}
			})
		})
	}
}

// The hint names the prefix key bound to new-window, wherever it is,
// and only the command when no prefix key is.
func TestMsgNoWindows(t *testing.T) {
	c, _ := testClient(t, "ctrl+a")
	if got := c.msgNoWindows(); got != "no windows: C-a c creates one" {
		t.Errorf("default: %q", got)
	}
	pt := c.tables.Table("prefix")
	b := *pt.Lookup("c")
	pt.Unbind("c")
	b.Key = "w"
	pt.Bind(b)
	if got := c.msgNoWindows(); got != "no windows: C-a w creates one" {
		t.Errorf("rebound: %q", got)
	}
	pt.Unbind("w")
	if got := c.msgNoWindows(); got != "no windows: new-window creates one" {
		t.Errorf("unbound: %q", got)
	}
}

// Attach tells its caller how the client ended: nil for a detach,
// ErrExited when the session ended, and any other error as it is.
func TestOutcome(t *testing.T) {
	other := errors.New("lost connection to the Rex server: x")
	for _, tc := range []struct{ loop, want error }{
		{errDetached, nil},
		{ErrExited, ErrExited},
		{other, other},
	} {
		if got := outcome(tc.loop); got != tc.want {
			t.Errorf("outcome(%v) = %v, want %v", tc.loop, got, tc.want)
		}
	}
}

// A server that refuses the handshake for good ends the client; one that
// closes it for a passing reason doesn't.
func TestReconnectPermanentFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t)
		backlog := fmt.Errorf("reading welcome: %w", websocket.CloseError{Code: websocket.StatusPolicyViolation, Reason: "event backlog exceeded"})
		revision := fmt.Errorf("reading welcome: %w", websocket.CloseError{Code: websocket.StatusPolicyViolation, Reason: "no common API revision: update the client"})
		f.setPlan(dialStep{}, dialStep{err: backlog}, dialStep{err: revision})
		_, finished := startLoop(t, c)
		synctest.Wait()
		l.drop()
		settle(time.Minute)
		err, ended := finished()
		if dials, _, _ := f.state(); len(dials) != 2 {
			t.Errorf("%d dials, want 2", len(dials))
		}
		if !ended || err == nil || !strings.HasPrefix(err.Error(), "lost connection to the Rex server: ") {
			t.Errorf("ended %v with %v", ended, err)
		}
	})
}

// Detach works while down: while waiting for an attempt, while a dial is
// out, and while session.attach is out. Leaving waits for the attempt's
// own connection to close (with a close frame), and nothing is left
// running: the bubble ends only once every goroutine has.
func TestDetachWhileDown(t *testing.T) {
	for _, tc := range []struct {
		name string
		step dialStep
		wait time.Duration
	}{
		{"waiting", dialStep{err: errRefused}, 0},
		{"dial out", dialStep{hang: true}, redialMin},
		{"attach out", dialStep{hangAttach: true}, redialMin},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, f, l := loopClient(t)
				f.setPlan(dialStep{err: errRefused}, tc.step)
				_, finished := startLoop(t, c)
				synctest.Wait()
				l.drop()
				synctest.Wait()
				settle(tc.wait)
				send(t, c, "ctrl+b", "d")
				err, ended := finished()
				if !ended || err != errDetached {
					t.Fatalf("ended %v with %v", ended, err)
				}
				dials, _, links := f.state()
				if tc.step.hangAttach {
					if closes, _ := links[len(links)-1].closed(); closes != 1 {
						t.Errorf("the attempt's connection closed %d times when leave returned", closes)
					}
				}
				settle(time.Minute)
				if tc.wait == 0 && len(dials) != 0 || tc.wait != 0 && len(dials) != 1 {
					t.Errorf("%d dials", len(dials))
				}
				f.mu.Lock()
				canceled := f.canceled
				f.mu.Unlock()
				if tc.step.hang && canceled != 1 {
					t.Errorf("hung dial not canceled")
				}
			})
		})
	}
}

// While down, key tables, pane modes, and overlays still work; only keys
// for Rex are dropped, and "not connected" doesn't hide "reconnecting…".
func TestLocalKeysWhileDown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t)
		f.setPlan(dialStep{hang: true})
		mustBind(t, c, "test-mode", "j", "test-record")
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		l.drop()
		synctest.Wait()
		onLoop(t, c, func() {
			seen = nil
			c.setPaneMode("b0", &fakePaneMode{table: "test-mode"})
		})
		send(t, c, "j")
		onLoop(t, c, func() {
			if len(seen) != 1 {
				t.Errorf("a pane mode's binding ran %d times while down", len(seen))
			}
			c.exitPaneMode("b0")
		})
		send(t, c, "a", "ctrl+b", "c")
		onLoop(t, c, func() {
			c.newCtx(SrcKey).onErr(fmt.Errorf("select-window: %w", errNoConn))
			if m := c.statusModel(); m.Message != "" || !slices.Equal(m.Indicators, []string{"reconnecting…"}) {
				t.Errorf("message %q, indicators %q", m.Message, m.Indicators)
			}
		})
	})
}

// A command whose reply the connection lost says, once, after the
// reconnect, that it may not have run; nothing shows while down. A key
// lost the same way says nothing. LostCalls makes it deterministic.
func TestLostCommand(t *testing.T) {
	var many []string
	for range 200 {
		many = append(many, "a")
	}
	for _, tc := range []struct {
		name string
		keys []string
		lost int // user commands lost
	}{
		{"split-window", []string{"ctrl+b", "%"}, 1},
		{"key", []string{"a"}, 0},
		// More lost calls than AsyncErrs could hold: the command still
		// counts, once.
		{"200 keys and a split-window", append(append([]string(nil), many...), "ctrl+b", "%"), 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, f, l := loopClient(t)
				f.setPlan(dialStep{}, dialStep{err: errRefused})
				startLoop(t, c)
				synctest.Wait()
				l.mu.Lock()
				l.holdReplies = true
				l.mu.Unlock()
				send(t, c, tc.keys...)
				l.drop()
				synctest.Wait()
				onLoop(t, c, func() {
					if m := c.statusModel(); c.rc.lost != tc.lost || m.Message != "" || !slices.Equal(m.Indicators, []string{"reconnecting…"}) {
						t.Errorf("while down: %d lost commands (want %d), message %q, indicators %q", c.rc.lost, tc.lost, m.Message, m.Indicators)
					}
				})
				settle(time.Second)
				onLoop(t, c, func() {
					want := ""
					if tc.lost > 0 {
						want = msgLost
					}
					if m := c.statusModel(); c.rc.down || m.Message != want || c.rc.lost != 0 {
						t.Errorf("after reconnecting: down %v, message %q, want %q", c.rc.down, m.Message, want)
					}
				})
			})
		})
	}
}

// An error from the server that arrived just before the drop is logged,
// not shown, whichever the loop takes first, so the status line says
// "reconnecting…".
func TestAPIErrorBeforeDrop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t)
		f.setPlan(dialStep{hang: true})
		startLoop(t, c)
		synctest.Wait()
		logs := captureLog(t)
		refused := &rex.CallError{Method: "session.new_split", Err: &rex.APIError{Code: "conflict", Message: "no room", Status: 409}}
		onLoop(t, c, func() { // both ready when the loop next selects
			l.asyncErrs <- refused
			l.drop()
		})
		synctest.Wait()
		onLoop(t, c, func() {
			if m := c.statusModel(); m.Message != "" || !slices.Contains(m.Indicators, "reconnecting…") {
				t.Errorf("message %q, indicators %q; want no message and reconnecting…", m.Message, m.Indicators)
			}
		})
		if got := logs.matching(refused.Error()); len(got) != 1 {
			t.Errorf("log lines with the error: %q, want one", got)
		}
	})
}

// A size change while down is sent once reconnected.
func TestResizeWhileDown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t)
		f.setPlan(dialStep{}, dialStep{err: errRefused})
		startLoop(t, c)
		synctest.Wait()
		l.drop()
		synctest.Wait()
		onLoop(t, c, func() {
			c.w = 60
			c.applyView()
		})
		settle(time.Second)
		cols := 0
		for _, cl := range f.newest().sent() {
			var p struct {
				Args struct{ Columns int } `json:"args"`
			}
			json.Unmarshal([]byte(cl.Payload), &p)
			cols += p.Args.Columns
		}
		if cols != 59 {
			t.Errorf("sizes sent add up to %d columns, want 59 for a 60-column split", cols)
		}
	})
}

// A restarted server's view jumps to a revision around 2e9: it is applied,
// and later changes aren't taken for old ones.
func TestRestartRevisionJump(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t)
		f.setPlan(dialStep{}, dialStep{forget: true, revision: 2_000_000_000})
		startLoop(t, c)
		synctest.Wait()
		l.drop()
		settle(time.Second)
		f.touch()
		settle(time.Second)
		f.mu.Lock()
		rev := f.rev
		f.mu.Unlock()
		onLoop(t, c, func() {
			if rev <= 2_000_000_000 || c.view.Revision != rev {
				t.Errorf("revision %d, server at %d: a change after the restart was dropped", c.view.Revision, rev)
			}
		})
	})
}

// An open that finishes after the connection changed is closed, and the
// block opened again on the current connection.
func TestStaleOpen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t)
		f.setPlan(dialStep{}, dialStep{forget: true})
		startLoop(t, c)
		synctest.Wait()
		hold := make(chan struct{})
		f.mu.Lock()
		f.openHold["b0"] = hold
		f.mu.Unlock()
		l.drop() // a new client: b0 reopens, and its open is held
		settle(time.Second)
		f.newest().drop() // resumed: b0 is still opening
		settle(time.Second)
		if _, opens, _ := f.state(); opens["b0"] != 2 {
			t.Fatalf("opens %v before the held open finished", opens)
		}
		close(hold)
		synctest.Wait()
		stale := f.mustStream(t, "b0", 1)
		_, opens, _ := f.state()
		if !stale.isClosed() || opens["b0"] != 3 {
			t.Errorf("stale stream closed %v, opens %v", stale.isClosed(), opens)
		}
		onLoop(t, c, func() {
			if s := f.stream("b0", 2); s == nil || c.panes["b0"] == nil || c.panes["b0"].stream != s || c.opening["b0"] {
				t.Errorf("b0 not on its new stream: %+v, opening %v", c.panes["b0"], c.opening["b0"])
			}
		})
	})
}

// A stream that ends for good shows its error and isn't reopened by the
// failure; a typed key reopens it, but only once its pacing allows: 250ms
// after the first failure, doubling after each, and starting over once a
// stream has stayed up 10s.
func TestFailedPaneRecovers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, _ := loopClient(t)
		startLoop(t, c)
		synctest.Wait()
		t0 := time.Now()
		settle(time.Second)
		f.mustStream(t, "b0", 0).end <- errors.New("boom") // up 1s
		synctest.Wait()
		settle(100 * time.Millisecond)
		send(t, c, "a") // too soon
		onLoop(t, c, func() {
			if rows := frameRows(t, c); !strings.Contains(rows[0], "error: boom") {
				t.Errorf("pane shows %q, want the error", rows[0])
			}
		})
		settle(150 * time.Millisecond)
		send(t, c, "a") // reopens: this stream works
		settle(paneStable)
		f.mustStream(t, "b0", 1).end <- errors.New("boom") // up 10s: pacing starts over
		synctest.Wait()
		settle(249 * time.Millisecond)
		send(t, c, "a")
		settle(time.Millisecond)
		send(t, c, "a")                                    // reopens at 250ms, not 500ms
		f.mustStream(t, "b0", 2).end <- errors.New("boom") // up 0s: 500ms now
		synctest.Wait()
		settle(250 * time.Millisecond)
		send(t, c, "a")
		settle(250 * time.Millisecond)
		send(t, c, "a")
		if got, want := offsets(f.opened("b0"), t0), ms(0, 1250, 11500, 12000); !slices.Equal(got, want) {
			t.Errorf("b0 opened at %v, want %v", got, want)
		}
	})
}

// A block whose opens always fail is reopened only by a typed key, view
// change, resize, or reconnect, and no sooner than its pacing allows:
// waits doubling from 250ms to 5s from each failure. A reconnect clears
// the pacing. Nothing else opens it.
func TestFailingBlockOpensBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, _ := loopClient(t)
		f.openErr["b2"] = &rex.APIError{Code: "not_found", Message: "no such block", Status: 404}
		devnull, err := os.Open(os.DevNull)
		if err != nil {
			t.Fatal(err)
		}
		defer devnull.Close()
		c.out = devnull
		winch := make(chan os.Signal, 1)
		startLoopWinch(t, c, winch)
		synctest.Wait()
		t0 := time.Now()

		// 50 view changes in 1s, 20ms apart: opens at the first change
		// at or after 250ms and then 500ms later.
		for range 50 {
			time.Sleep(20 * time.Millisecond)
			f.touch()
			synctest.Wait()
		}
		// A key held down for 10s, 30ms apart, from 1s: opens 1s, 2s, and
		// 4s after each failure.
		for range 333 {
			time.Sleep(30 * time.Millisecond)
			send(t, c, "a")
		}
		// Past the 5s wait: a resize opens it; a view change at once
		// doesn't; a reconnect does.
		settle(t0.Add(20 * time.Second).Sub(time.Now()))
		winch <- syscall.SIGWINCH
		synctest.Wait()
		f.touch()
		synctest.Wait()
		f.newest().drop() // up since t0, so reconnected at once
		settle(time.Minute)

		want := ms(0, 260, 760, 1780, 3790, 7810, 20000, 20000)
		if got := offsets(f.opened("b2"), t0); !slices.Equal(got, want) {
			t.Errorf("b2 opened at %v, want %v", got, want)
		}
		if n := len(f.opened("b0")); n != 1 {
			t.Errorf("b0 opened %d times", n)
		}
	})
}

// A stream from an older connection that ends is opened once on the
// current one, at once.
func TestOldStreamEndReopens(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t)
		startLoop(t, c)
		synctest.Wait()
		l.drop() // resumed: b0 keeps its first stream
		settle(time.Second)
		f.mustStream(t, "b0", 0).end <- errors.New("restarting data stream: connection closed")
		settle(time.Minute)
		if _, opens, _ := f.state(); opens["b0"] != 2 {
			t.Fatalf("opens %v after an old stream ended", opens)
		}
		onLoop(t, c, func() {
			if s := f.stream("b0", 1); s == nil || c.panes["b0"].stream != s {
				t.Errorf("b0 not on its new stream")
			}
		})
	})
}

// Chunks reach the pane of the stream that sent them: before a resume,
// after it on the kept stream, and after a new client reopens the pane on
// a new stream. A late chunk from the old stream is dropped.
func TestStreamDataAcrossReconnects(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t)
		addDrawer(t, c)
		f.setPlan(dialStep{}, dialStep{}, dialStep{forget: true})
		startLoop(t, c)
		synctest.Wait()
		s0 := f.mustStream(t, "b0", 0)
		s0.data <- snapshot(t, "hello")
		synctest.Wait()
		check := func(when string, has, hasnt []string) {
			t.Helper()
			onLoop(t, c, func() {
				rows := frameRows(t, c)
				for _, s := range has {
					if !screenHas(rows, s) {
						t.Errorf("%s: %q not shown: %q", when, s, rows)
					}
				}
				for _, s := range hasnt {
					if screenHas(rows, s) {
						t.Errorf("%s: %q shown: %q", when, s, rows)
					}
				}
			})
		}
		check("before", []string{"hello"}, nil)

		l.drop()
		settle(time.Second)
		s0.data <- []byte("\r\nworld")
		synctest.Wait()
		check("resumed", []string{"hello", "world"}, nil)

		f.newest().drop()
		settle(time.Second)
		if !s0.isClosed() {
			t.Fatal("the old stream wasn't closed for the new client")
		}
		c.chunkCh <- chunk{block: "b0", stream: s0, data: []byte("STALE")}
		f.mustStream(t, "b0", 1).data <- snapshot(t, "fresh")
		synctest.Wait()
		check("new client", []string{"fresh"}, []string{"hello", "STALE"})
	})
}

// historySnapshot is a stream's start whose terminal printed n lines.
func historySnapshot(t *testing.T, n int) []byte {
	t.Helper()
	var lines []string
	for i := range n {
		lines = append(lines, fmt.Sprintf("line %03d", i))
	}
	return snapshot(t, append(lines, "$ ")...)
}

// A copy mode survives reconnects: it keeps drawing its clone while the
// pane is reopened, its keys work while down, and its terminal and render
// state are freed exactly once, at the end.
func TestCopyModeAcrossReconnects(t *testing.T) {
	for _, newClient := range []bool{false, true} {
		t.Run(fmt.Sprintf("newClient=%v", newClient), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				fr := countFrees(t)
				c, f, l := loopClient(t)
				addDrawer(t, c)
				f.setPlan(dialStep{}, dialStep{err: errRefused}, dialStep{forget: newClient})
				stop, _ := startLoop(t, c)
				synctest.Wait()
				f.mustStream(t, "b0", 0).data <- historySnapshot(t, 30)
				synctest.Wait()
				send(t, c, "ctrl+b", "[")
				var m *copyMode
				var before viewState
				onLoop(t, c, func() {
					m, _ = c.paneModes["b0"].(*copyMode)
					if m != nil {
						before = m.viewState()
					}
				})
				if m == nil {
					t.Fatal("not in copy mode")
				}

				l.drop()
				synctest.Wait()
				send(t, c, "k", "k")
				onLoop(t, c, func() {
					if c.paneModes["b0"] != m || m.viewState() == before {
						t.Errorf("copy-mode keys while down: mode kept %v, moved %v", c.paneModes["b0"] == m, m.viewState() != before)
					}
				})
				settle(time.Second)
				onLoop(t, c, func() {
					if c.rc.down || c.paneModes["b0"] != m {
						t.Errorf("down %v, mode kept %v", c.rc.down, c.paneModes["b0"] == m)
					}
					if newClient && c.pane("b0") != nil {
						t.Error("the reopened pane is ready before its snapshot")
					}
					if rows := frameRows(t, c); !screenHas(rows, "line 0") {
						t.Errorf("copy mode not drawn: %q", rows)
					}
				})
				if tf, rf := fr.freed(m); tf != 0 || rf != 0 {
					t.Errorf("freed %d and %d while open", tf, rf)
				}
				stop()
				if tf, rf := fr.freed(m); tf != 1 || rf != 1 {
					t.Errorf("freed %d and %d at the end, want 1 and 1", tf, rf)
				}
			})
		})
	}
}

// A chunk from a stream that isn't its pane's goes nowhere.
func TestChunkFromOtherStream(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	s1, s2 := newFakeStream(), newFakeStream()
	p := readyPane(t, "b0")
	c.panes["b0"] = &paneState{p: p, stream: s1, gen: c.gen}
	c.handleChunk(chunk{block: "b0", stream: s2, err: errors.New("ended")})
	c.handleChunk(chunk{block: "b0", stream: s2, err: &rex.RestartError{Nonce: 9}})
	if ps := c.panes["b0"]; ps.stream != s1 || ps.p != p || ps.err != nil || s1.isClosed() {
		t.Errorf("pane changed by another stream's chunk: %+v", ps)
	}
}

// Leaving waits at most leaveTimeout for a wedged server.
func TestLeaveBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _ := testClient(t, "ctrl+b")
		l := newFakeLink()
		l.closeBlock = make(chan struct{})
		c.setLink(l, "me")
		t0 := time.Now()
		done := make(chan struct{})
		go func() {
			c.leave()
			close(done)
		}()
		select {
		case <-done:
			if d := time.Since(t0); d != leaveTimeout {
				t.Errorf("leave took %v, want %v", d, leaveTimeout)
			}
		case <-time.After(time.Minute):
			t.Error("leave still waiting after a minute")
		}
		close(l.closeBlock)
		<-done
		synctest.Wait()
		if closes, _ := l.closed(); closes != 1 {
			t.Errorf("%d close frames", closes)
		}
	})
}

// Attach leaves the connection on a return after session.attach, even
// one that fails setting up the terminal. (A normal return needs a real
// terminal for raw mode, so it isn't reachable here.)
func TestAttachLeavesOnReturn(t *testing.T) {
	devnull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer devnull.Close()
	l := newFakeLink()
	v, _ := json.Marshal(testView())
	l.replies["session.attach"] = fmt.Sprintf(`{"client_id":"me","view":%s}`, v)
	err = attach(l, "", "sess", devnull, devnull, Options{})
	if err == nil || !strings.HasPrefix(err.Error(), "raw mode: ") {
		t.Errorf("attach = %v, want a raw mode error", err)
	}
	if closes, _ := l.closed(); closes != 1 {
		t.Errorf("connection closed %d times, want 1", closes)
	}

	// session.attach fails: the connection is the caller's.
	l = newFakeLink()
	if err := attach(l, "", "sess", devnull, devnull, Options{}); err == nil {
		t.Error("attach without a session.attach reply succeeded")
	}
	if closes, _ := l.closed(); closes != 0 {
		t.Errorf("connection closed %d times before Attach owned it", closes)
	}
}

// Switching to a window whose block another client owns takes it only
// if the switch was made here, by a prefix command: exactly one take,
// for the panes shown after the switch, and a resize, since trex never
// sized b1. A switch another client made takes nothing, nor sizes b1,
// nor moves trex: a key typed then takes trex's panes and makes its
// window the session's again before it lands there. The same after a
// resume.
func TestWindowSwitchTakes(t *testing.T) {
	for _, here := range []bool{false, true} {
		for _, reconnect := range []bool{false, true} {
			t.Run(fmt.Sprintf("here=%v/reconnect=%v", here, reconnect), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c, f, l := loopClient(t, func(f *fakeRex) {
						f.layout.Windows[1].Layers[0].Blocks[0].Owner = "rex-app"
					})
					startLoop(t, c)
					synctest.Wait()
					if reconnect {
						l.drop()
						settle(time.Second)
					}
					// The window switched from has another client's pane
					// too: the switch takes only the panes it shows.
					othersTake(f, "b2", 50, 20)
					settle(time.Second)
					nl := f.newest()
					nl.sent()
					if here {
						send(t, c, "ctrl+b", "n")
					} else {
						othersTake(f, "b0", 50, 20) // so the key must take it to land at trex's size
						settle(time.Second)
						nl.sent()
						f.setActive("w1")
					}
					settle(time.Second)
					calls := nl.sent()
					if here {
						if len(calls) != 2 || calls[0] != take("b1") || !isResize(calls[1], "b1") {
							t.Errorf("prefix n sent %v, want b1 taken and sized (the switch is trex's alone)", calls)
						}
						return
					}
					if len(calls) != 0 {
						t.Errorf("another client's switch sent %v, want nothing", calls)
					}
					// trex still shows w0: a key takes its panes, makes w0
					// the session's window again, and lands in b0.
					f.keysSeen()
					send(t, c, "a")
					calls = nl.sent()
					if len(calls) < 3 || calls[0] != take("b0", "b2") ||
						calls[len(calls)-2] != (call{"session.focus_window", `{"session_id":"sess","window_id":"w0"}`}) || calls[len(calls)-1].Method != "client.key" {
						t.Errorf("a typed key sent %v, want b0 and b2 taken (and sized), w0 asserted, then the key", calls)
					}
					var want size
					onLoop(t, c, func() { want = c.sizes["b0"] })
					if keys := f.keysSeen(); len(keys) != 1 || keys[0] != (keyAt{"b0", want}) || want == (size{}) {
						t.Errorf("the server got keys %v, want one for b0 at trex's size %v", keys, want)
					}
				})
			})
		}
	}
}

// Leaving waits for an attempt that is out to close its connection: until
// it has, or for leaveTimeout at most.
func TestLeaveWaitsForAttempt(t *testing.T) {
	for _, release := range []time.Duration{300 * time.Millisecond, 0} {
		t.Run(fmt.Sprintf("release=%v", release), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, f, l := loopClient(t)
				hold := make(chan struct{})
				f.closeBlock = hold
				f.setPlan(dialStep{hangAttach: true})
				_, finished := startLoop(t, c)
				synctest.Wait()
				l.drop()
				settle(time.Second) // the attempt waits on session.attach
				send(t, c, "ctrl+b", "d")
				if release > 0 {
					time.AfterFunc(release, func() { close(hold) })
				}
				t0 := time.Now()
				if _, ended := finished(); !ended {
					t.Fatal("not ended")
				}
				want := release
				if release == 0 {
					want = leaveTimeout
					close(hold)
				}
				if d := time.Since(t0); d != want {
					t.Errorf("leave returned after %v, want %v", d, want)
				}
				settle(time.Second) // past the release, whatever leave did
				if closes, _ := f.newest().closed(); closes != 1 {
					t.Errorf("the attempt's connection closed %d times", closes)
				}
			})
		})
	}
}
