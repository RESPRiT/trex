package client

import (
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/RESPRiT/trex/internal/rex"
)

// Tests of the client leaving a session emptied while attached
// (sessionEmptied, features.md #20).

// The session losing its last window while attached ends the client
// with [exited] (ErrExited), whatever closed it; the client destroys the
// empty session only if session.list_clients lists no client but itself
// and other trex clients (connected or lost) and session.list_blocks
// then lists no block, and never if either can't be read: a client of
// any other name, or with no name, keeps the session, and so does a
// detached block whoever else is attached. A destroy that fails is only
// logged: the client exits all the same.
func TestSessionEmptied(t *testing.T) {
	const rexApp = `{"client_id":"client:app","principal":{"kind":"peer","transport":"unix","display":"uid 1000"},"info":{"kind":"app","platform":"macos","name":"Rex.app"},"connected_at":"2026-01-01T00:00:00Z"}`
	const anon = `{"client_id":"client:anon","principal":{"kind":"anonymous","transport":"tcp","display":"anonymous"},"connected_at":"2026-01-01T00:00:00Z"}`
	const lost = `{"client_id":"client:lost","principal":{"kind":"peer","transport":"unix","display":"uid 1000"},"info":{"kind":"app","name":"trex","version":"0.0.1-dev"},"connected_at":"2026-01-01T00:00:00Z","connection_state":"lost","connection_lost_at":"2026-01-01T00:00:01Z"}`
	const lostApp = `{"client_id":"client:lostapp","principal":{"kind":"peer","transport":"unix","display":"uid 1000"},"info":{"kind":"app","platform":"macos","name":"Rex.app"},"connected_at":"2026-01-01T00:00:00Z","connection_state":"lost","connection_lost_at":"2026-01-01T00:00:01Z"}`
	const cli = `{"client_id":"client:cli","principal":{"kind":"peer","transport":"unix","display":"uid 1000"},"info":{"kind":"cli","name":"rex","version":"0.1.0"},"connected_at":"2026-01-01T00:00:00Z","connection_state":"connected"}`
	const noName = `{"client_id":"client:noname","principal":{"kind":"peer","transport":"unix","display":"uid 1000"},"info":{"kind":"app"},"connected_at":"2026-01-01T00:00:00Z"}`
	otherTrex := func(f *fakeRex) {
		f.mu.Lock()
		f.newLink(false, "other")
		f.mu.Unlock()
	}
	closeAll := func(t *testing.T, c *Client, f *fakeRex) { f.closeWindows() }
	for _, tc := range []struct {
		name    string
		setup   func(f *fakeRex, l *fakeLink)
		empty   func(t *testing.T, c *Client, f *fakeRex)
		blocks  bool // session.list_blocks asked
		destroy int
	}{
		{"kill-window, alone", nil, func(t *testing.T, c *Client, f *fakeRex) { runOnLoop(t, c, SrcKey, "kill-window") }, true, 1},
		{"kill-pane, alone", nil, func(t *testing.T, c *Client, f *fakeRex) { runOnLoop(t, c, SrcKey, "kill-pane") }, true, 1},
		{"another client's close, alone", nil, closeAll, true, 1},
		{"the shell exiting, alone", nil, func(t *testing.T, c *Client, f *fakeRex) { f.removeBlock("b1") }, true, 1},
		{"alone with a detached block", func(f *fakeRex, l *fakeLink) { f.detached = []string{"b7"} }, closeAll, true, 0},
		{"another trex attached", func(f *fakeRex, l *fakeLink) { otherTrex(f) }, closeAll, true, 1},
		{"a trex whose connection is lost", func(f *fakeRex, l *fakeLink) { f.others = []string{lost} }, closeAll, true, 1},
		{"Rex.app attached", func(f *fakeRex, l *fakeLink) { f.others = []string{rexApp} }, closeAll, false, 0},
		{"a client that says nothing", func(f *fakeRex, l *fakeLink) { f.others = []string{anon} }, closeAll, false, 0},
		{"a client with no name", func(f *fakeRex, l *fakeLink) { f.others = []string{noName} }, closeAll, false, 0},
		{"a non-trex whose connection is lost", func(f *fakeRex, l *fakeLink) { f.others = []string{lostApp} }, closeAll, false, 0},
		{"another trex and Rex.app", func(f *fakeRex, l *fakeLink) { otherTrex(f); f.others = []string{rexApp} }, closeAll, false, 0},
		{"another trex and a rex command", func(f *fakeRex, l *fakeLink) { otherTrex(f); f.others = []string{cli} }, closeAll, false, 0},
		{"another trex and a client that says nothing", func(f *fakeRex, l *fakeLink) { otherTrex(f); f.others = []string{anon} }, closeAll, false, 0},
		{"another trex and a detached block", func(f *fakeRex, l *fakeLink) { otherTrex(f); f.detached = []string{"b7"} }, closeAll, true, 0},
		{"another trex, list_blocks fails", func(f *fakeRex, l *fakeLink) {
			otherTrex(f)
			l.errs["session.list_blocks"] = errors.New("refused")
		}, closeAll, true, 0},
		{"list_clients fails", func(f *fakeRex, l *fakeLink) { l.errs["session.list_clients"] = errors.New("refused") }, closeAll, false, 0},
		{"list_blocks fails", func(f *fakeRex, l *fakeLink) { l.errs["session.list_blocks"] = errors.New("refused") }, closeAll, true, 0},
		{"destroy fails", func(f *fakeRex, l *fakeLink) { l.errs["session.destroy"] = errors.New("refused") }, closeAll, true, 0},
	} {
		synctest.Test(t, func(t *testing.T) {
			c, f, l := loopClient(t, paneCalls, oneWindow)
			if tc.setup != nil {
				tc.setup(f, l)
			}
			_, finished := startLoop(t, c)
			synctest.Wait()
			tc.empty(t, c, f)
			settle(time.Second)
			err, ended := finished()
			if !ended || err != ErrExited {
				t.Errorf("%s: ended %v with %v", tc.name, ended, err)
			}
			if f.destroys() != tc.destroy {
				t.Errorf("%s: %d destroys, want %d", tc.name, f.destroys(), tc.destroy)
			}
			got := l.requested()
			if !slicesHave(got, "session.list_clients") || slicesHave(got, "session.list_blocks") != tc.blocks {
				t.Errorf("%s: requested %v", tc.name, got)
			}
			if i, j := slices.Index(got, "session.list_blocks"), slices.Index(got, "session.destroy"); j >= 0 && (i < 0 || i > j) {
				t.Errorf("%s: destroyed before the blocks were listed: %v", tc.name, got)
			}
		})
	}
	// Either list unanswered: the client exits once the request times
	// out, without destroying.
	for _, method := range []string{"session.list_clients", "session.list_blocks"} {
		synctest.Test(t, func(t *testing.T) {
			c, f, l := loopClient(t, oneWindow)
			l.hang[method] = true
			_, finished := startLoop(t, c)
			synctest.Wait()
			f.closeWindows()
			settle(time.Second)
			if _, ended := finished(); ended {
				t.Fatalf("%s: ended before the answer", method)
			}
			settle(15 * time.Second)
			if err, ended := finished(); !ended || err != ErrExited || f.destroys() != 0 {
				t.Errorf("%s hangs: ended %v with %v, %d destroys", method, ended, err, f.destroys())
			}
		})
	}
	// A window back by either answer: the session stays; the client exits.
	for _, method := range []string{"session.list_clients", "session.list_blocks"} {
		synctest.Test(t, func(t *testing.T) {
			c, f, l := loopClient(t, oneWindow)
			gate := make(chan struct{})
			l.answerFn[method] = func([]byte) (string, error) {
				<-gate
				if method == "session.list_blocks" {
					return `{"blocks":[]}`, nil
				}
				return f.listClients(), nil
			}
			_, finished := startLoop(t, c)
			synctest.Wait()
			f.closeWindows()
			settle(time.Second)
			f.addWindow("w9", "b9", "")
			settle(time.Second)
			close(gate)
			settle(time.Second)
			if err, ended := finished(); !ended || err != ErrExited || f.destroys() != 0 {
				t.Errorf("window back by %s: ended %v with %v, %d destroys", method, ended, err, f.destroys())
			}
		})
	}
}

// The session emptied, given a window and emptied again before the
// first session.list_clients answers is still one leaving: one list,
// at most one destroy.
func TestSessionEmptiedOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, oneWindow)
		gate := make(chan struct{})
		l.answerFn["session.list_clients"] = func([]byte) (string, error) {
			<-gate
			return f.listClients(), nil
		}
		_, finished := startLoop(t, c)
		synctest.Wait()
		f.closeWindows()
		settle(time.Second)
		f.addWindow("w9", "b9", "")
		settle(time.Second)
		f.closeWindows()
		settle(time.Second)
		close(gate)
		settle(time.Second)
		lists := 0
		for _, m := range l.requested() {
			if m == "session.list_clients" {
				lists++
			}
		}
		if err, ended := finished(); !ended || err != ErrExited || lists != 1 || f.destroys() > 1 {
			t.Errorf("ended %v with %v, %d list_clients, %d destroys", ended, err, lists, f.destroys())
		}
	})
}

// secondClient is another trex attached to f's session on its own link,
// ready for startLoop.
func secondClient(t *testing.T, f *fakeRex) (*Client, *fakeLink) {
	t.Helper()
	c2, err := newClient(Options{Prefix: "ctrl+b"})
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	l2 := f.newLink(false, "two")
	v := f.view()
	f.mu.Unlock()
	c2.setLink(l2, "two")
	c2.setSession(newSessionState("sess", &v))
	c2.r = &fakeScreen{}
	c2.w, c2.h = 40, 10
	return c2, l2
}

// Two trex clients on the session see it emptied: each finds only the
// other, a trex, listed, so the session is destroyed (by one or both);
// both exit with [exited], showing no error.
func TestSessionEmptiedTwoClients(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c1, f, _ := loopClient(t, oneWindow)
		c2, _ := secondClient(t, f)
		_, done1 := startLoop(t, c1)
		_, done2 := startLoop(t, c2)
		synctest.Wait()
		f.closeWindows()
		settle(time.Second)
		for i, c := range []*Client{c1, c2} {
			done := []func() (error, bool){done1, done2}[i]
			if err, ended := done(); !ended || err != ErrExited || c.message != "" {
				t.Errorf("client %d: ended %v with %v, message %q", i+1, ended, err, c.message)
			}
		}
		f.mu.Lock()
		gone := f.gone
		f.mu.Unlock()
		if n := f.destroys(); !gone || n < 1 || n > 2 {
			t.Errorf("gone %v after %d destroys", gone, n)
		}
	})
}

// Of two trex clients destroying the emptied session, the one whose
// session.destroy answers session_not_found (the other's came first)
// still exits with [exited] and shows nothing: the error is only
// logged.
func TestSessionEmptiedSecondDestroy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c1, f, l1 := loopClient(t, oneWindow)
		c2, l2 := secondClient(t, f)
		asked := make(chan struct{})
		l2.answerFn["session.destroy"] = func([]byte) (string, error) {
			close(asked)
			return "", &rex.APIError{Code: "session_not_found", Message: "session not found", Status: 404}
		}
		l1.answerFn["session.destroy"] = func([]byte) (string, error) {
			<-asked
			if err := f.destroy(); err != nil {
				return "", err
			}
			return `{}`, nil
		}
		_, done1 := startLoop(t, c1)
		_, done2 := startLoop(t, c2)
		synctest.Wait()
		f.closeWindows()
		settle(time.Second)
		for i, c := range []*Client{c1, c2} {
			done := []func() (error, bool){done1, done2}[i]
			if err, ended := done(); !ended || err != ErrExited || c.message != "" {
				t.Errorf("client %d: ended %v with %v, message %q", i+1, ended, err, c.message)
			}
		}
		if !slicesHave(l2.requested(), "session.destroy") || f.destroys() != 1 {
			t.Errorf("second client requested %v; %d destroys", l2.requested(), f.destroys())
		}
	})
}
