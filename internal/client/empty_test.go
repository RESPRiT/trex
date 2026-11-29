package client

import (
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

// Tests of the client leaving a session emptied while attached
// (sessionEmptied, features.md #20).

// The session losing its last window while attached ends the client
// with [exited] (ErrExited), whatever closed it; the client destroys the
// empty session only if session.list_clients lists no client but itself
// and session.list_blocks then lists no block, and never if either
// can't be read. A destroy that fails is only logged: the client exits
// all the same.
func TestSessionEmptied(t *testing.T) {
	const rexApp = `{"client_id":"client:app","principal":{"kind":"peer","transport":"unix","display":"uid 1000"},"info":{"kind":"app","platform":"macos","name":"Rex.app"},"connected_at":"2026-01-01T00:00:00Z"}`
	const anon = `{"client_id":"client:anon","principal":{"kind":"anonymous","transport":"tcp","display":"anonymous"},"connected_at":"2026-01-01T00:00:00Z"}`
	const lost = `{"client_id":"client:lost","principal":{"kind":"peer","transport":"unix","display":"uid 1000"},"info":{"kind":"app","name":"trex","version":"0.0.1-dev"},"connected_at":"2026-01-01T00:00:00Z","connection_state":"lost","connection_lost_at":"2026-01-01T00:00:01Z"}`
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
		{"another trex attached", func(f *fakeRex, l *fakeLink) {
			f.mu.Lock()
			f.newLink(false, "other")
			f.mu.Unlock()
		}, closeAll, false, 0},
		{"Rex.app attached", func(f *fakeRex, l *fakeLink) { f.others = []string{rexApp} }, closeAll, false, 0},
		{"a client that says nothing", func(f *fakeRex, l *fakeLink) { f.others = []string{anon} }, closeAll, false, 0},
		{"a client whose connection is lost", func(f *fakeRex, l *fakeLink) { f.others = []string{lost} }, closeAll, false, 0},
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

// Two trex clients on the session see it emptied: each finds the other
// listed, so neither destroys it; both exit with [exited] and the empty
// session stays (the TODO at sessionEmptied).
func TestSessionEmptiedTwoClients(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c1, f, _ := loopClient(t, oneWindow)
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
		_, done1 := startLoop(t, c1)
		_, done2 := startLoop(t, c2)
		synctest.Wait()
		f.closeWindows()
		settle(time.Second)
		for i, done := range []func() (error, bool){done1, done2} {
			if err, ended := done(); !ended || err != ErrExited {
				t.Errorf("client %d: ended %v with %v", i+1, ended, err)
			}
		}
		if n := f.destroys(); n != 0 {
			t.Errorf("%d destroys", n)
		}
	})
}
