package rex

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// dialControl opens a control connection to f, closed at cleanup.
func dialControl(t *testing.T, f *fakeServer) *Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := dial(ctx, f.socket, "test", f.dialer(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// dropControl drops c's connection from the server's side, without a close
// frame, and waits until c has noticed.
func dropControl(t *testing.T, f *fakeServer, c *Conn) {
	t.Helper()
	f.killControl()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case _, ok := <-c.Events:
			if !ok {
				return
			}
		case <-timeout:
			t.Fatalf("connection still up 10s after the server dropped it")
		}
	}
}

func reconnect(t *testing.T, c *Conn) (*Conn, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	n, err := c.Reconnect(ctx)
	if n != nil {
		t.Cleanup(func() { n.Close() })
	}
	return n, err
}

// tokens returns the reconnect tokens of every hello and every welcome.
func (f *fakeServer) tokens() (hellos, issued []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.helloTokens...), append([]string(nil), f.issued...)
}

// Each reconnect sends the newest token, which the last welcome carried,
// and continues the same client.
func TestReconnectRotatesToken(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeServer(t, true)
		c := dialControl(t, f)
		if c.Resumed || c.ClientID != "client:1" || c.token == "" {
			t.Fatalf("first connection: resumed %v, client %q, token set %v", c.Resumed, c.ClientID, c.token != "")
		}
		for i := range 4 {
			dropControl(t, f, c)
			n, err := reconnect(t, c)
			if err != nil {
				t.Fatalf("reconnect %d: %v", i, err)
			}
			if !n.Resumed || n.ClientID != "client:1" {
				t.Errorf("reconnect %d: resumed %v, client %q", i, n.Resumed, n.ClientID)
			}
			if n.token == "" || n.token == c.token {
				t.Errorf("reconnect %d: the new Conn doesn't carry its welcome's new token", i)
			}
			c = n
		}
		hellos, issued := f.tokens()
		want := append([]string{""}, issued[:len(issued)-1]...)
		if strings.Join(hellos, ",") != strings.Join(want, ",") {
			t.Errorf("hellos sent tokens %q; want each welcome's token in the next hello %q", hellos, want)
		}
		if got := f.controlDials.Load(); got != 5 {
			t.Errorf("%d control dials, want 5", got)
		}
	})
}

// A reconnect that drops before its welcome leaves the Conn able to
// reconnect again with the token it had.
func TestReconnectBeforeWelcomeReusesToken(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeServer(t, true)
		c := dialControl(t, f)
		dropControl(t, f, c)
		f.dropBeforeWelcome.Store(2)
		for i := range 2 {
			if n, err := reconnect(t, c); err == nil || n != nil {
				t.Fatalf("reconnect %d with no welcome: %v, %v", i, n, err)
			}
		}
		n, err := reconnect(t, c)
		if err != nil {
			t.Fatal(err)
		}
		if !n.Resumed || n.ClientID != c.ClientID {
			t.Errorf("resumed %v, client %q; want the same client %q", n.Resumed, n.ClientID, c.ClientID)
		}
		hellos, issued := f.tokens()
		if len(hellos) != 4 || hellos[1] != issued[0] || hellos[2] != issued[0] || hellos[3] != issued[0] {
			t.Errorf("hellos sent %q; want %q three times after the first", hellos, issued[0])
		}
	})
}

// A server that doesn't accept the token starts a new client, and the new
// Conn's token continues that one.
func TestReconnectNotResumed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeServer(t, true)
		c := dialControl(t, f)
		dropControl(t, f, c)
		f.forgetClients()
		n, err := reconnect(t, c)
		if err != nil {
			t.Fatal(err)
		}
		if n.Resumed || n.ClientID == c.ClientID || n.ClientID == "" {
			t.Errorf("resumed %v, client %q (was %q); want a new client", n.Resumed, n.ClientID, c.ClientID)
		}
		// The welcome left resumed out, as the real server does for a new
		// client: that parses as not resumed (checked above).
		dropControl(t, f, n)
		m, err := reconnect(t, n)
		if err != nil {
			t.Fatal(err)
		}
		if !m.Resumed || m.ClientID != n.ClientID {
			t.Errorf("then: resumed %v, client %q; want %q resumed", m.Resumed, m.ClientID, n.ClientID)
		}
	})
}

// A welcome without a client, from a server that can't resume clients:
// not resumed, and a later Reconnect starts a new client without a token.
func TestWelcomeWithoutClient(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeServer(t, true)
		f.noClient.Store(true)
		c := dialControl(t, f)
		if c.Resumed || c.ClientID != "" || c.token != "" {
			t.Errorf("resumed %v, client %q, token set %v", c.Resumed, c.ClientID, c.token != "")
		}
		dropControl(t, f, c)
		n, err := reconnect(t, c)
		if err != nil {
			t.Fatal(err)
		}
		if n.Resumed {
			t.Error("resumed without a token")
		}
		if hellos, _ := f.tokens(); len(hellos) != 2 || hellos[1] != "" {
			t.Errorf("hellos sent tokens %q; want none", hellos)
		}
	})
}

// Reconnect on a live connection, or on one already reconnected from,
// fails without dialing.
func TestReconnectRefusals(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeServer(t, true)
		c := dialControl(t, f)
		if _, err := reconnect(t, c); !errors.Is(err, errConnAlive) {
			t.Errorf("live connection: %v", err)
		}
		dropControl(t, f, c)
		if _, err := reconnect(t, c); err != nil {
			t.Fatal(err)
		}
		if _, err := reconnect(t, c); !errors.Is(err, errSuperseded) {
			t.Errorf("superseded connection: %v", err)
		}
		if _, err := (&Conn{}).Reconnect(context.Background()); !errors.Is(err, errNotDialed) {
			t.Errorf("zero Conn: %v", err)
		}
		if got := f.controlDials.Load(); got != 2 {
			t.Errorf("%d control dials, want 2", got)
		}
	})
}

// Concurrent Reconnects on one Conn: one continues the client, the others
// fail as superseded, and the token is sent once.
func TestConcurrentReconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeServer(t, true)
		c := dialControl(t, f)
		dropControl(t, f, c)
		var wg sync.WaitGroup
		var mu sync.Mutex
		var won, superseded int
		for range 3 {
			wg.Go(func() {
				n, err := reconnect(t, c)
				mu.Lock()
				defer mu.Unlock()
				switch {
				case err == nil && n.Resumed:
					won++
				case errors.Is(err, errSuperseded):
					superseded++
				default:
					t.Errorf("Reconnect: %v, %v", n, err)
				}
			})
		}
		wg.Wait()
		if won != 1 || superseded != 2 {
			t.Errorf("%d resumed, %d superseded; want 1 and 2", won, superseded)
		}
		if got := f.controlDials.Load(); got != 2 {
			t.Errorf("%d control dials, want 2", got)
		}
	})
}

// No error carries a reconnect token, even a welcome the client refuses.
func TestTokenNotInErrors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeServer(t, true)
		c := dialControl(t, f)
		dropControl(t, f, c)
		var errs []error
		f.badWelcome.Store(true)
		_, err := reconnect(t, c)
		errs = append(errs, err)
		f.badWelcome.Store(false)
		f.dropBeforeWelcome.Store(1)
		_, err = reconnect(t, c)
		errs = append(errs, err)
		_, err = reconnect(t, c)
		if err != nil {
			t.Fatal(err)
		}
		_, issued := f.tokens()
		for _, err := range errs {
			if err == nil {
				t.Fatal("Reconnect succeeded; want an error")
			}
			for _, tk := range issued {
				if strings.Contains(err.Error(), tk) {
					t.Errorf("error %q holds a reconnect token", err)
				}
			}
		}
	})
}

// trackedConn is the client's end of a connection, recording Close.
type trackedConn struct {
	net.Conn
	closed atomic.Bool
}

func (c *trackedConn) Close() error {
	c.closed.Store(true)
	return c.Conn.Close()
}

// tracker wraps a dialer to keep every connection it makes.
type tracker struct {
	mu    sync.Mutex
	conns []*trackedConn
}

func (tr *tracker) wrap(d dialFunc) dialFunc {
	return func(ctx context.Context) (net.Conn, error) {
		nc, err := d(ctx)
		if err != nil {
			return nil, err
		}
		tc := &trackedConn{Conn: nc}
		tr.mu.Lock()
		tr.conns = append(tr.conns, tc)
		tr.mu.Unlock()
		return tc, nil
	}
}

func (tr *tracker) open() int {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	n := 0
	for _, c := range tr.conns {
		if !c.closed.Load() {
			n++
		}
	}
	return n
}

// A dropped connection releases its socket, reconnect after reconnect,
// so only the live connection's stays open.
func TestDroppedConnectionReleasesSocket(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeServer(t, true)
		var tr tracker
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c, err := dial(ctx, f.socket, "test", tr.wrap(f.dialer()), "")
		if err != nil {
			t.Fatal(err)
		}
		for i := range 4 {
			dropControl(t, f, c)
			synctest.Wait()
			if n := tr.open(); n != 0 {
				t.Fatalf("drop %d: %d sockets still open", i, n)
			}
			if c, err = reconnect(t, c); err != nil {
				t.Fatal(err)
			}
			if n := tr.open(); n != 1 {
				t.Fatalf("reconnect %d: %d sockets open, want 1", i, n)
			}
		}
	})
}

// Once Events is closed, Reconnect works: no window in which the ended
// connection still counts as alive.
func TestReconnectAsSoonAsEventsClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeServer(t, true)
		c := dialControl(t, f)
		for i := range 5 {
			f.killControl()
			for range c.Events {
			}
			n, err := reconnect(t, c)
			if err != nil {
				t.Fatalf("reconnect %d right after Events closed: %v", i, err)
			}
			c = n
		}
	})
}

// Abandon drops the connection without a close frame: the client is kept,
// and a Reconnect from the abandoned Conn continues it.
func TestAbandon(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeServer(t, true)
		c := dialControl(t, f)
		c.Abandon()
		c.Abandon()
		n, err := reconnect(t, c)
		if err != nil {
			t.Fatal(err)
		}
		if !n.Resumed || n.ClientID != c.ClientID {
			t.Errorf("after Abandon: resumed %v, client %q; want %q resumed", n.Resumed, n.ClientID, c.ClientID)
		}
		f.mu.Lock()
		normal := f.controlNormal
		f.mu.Unlock()
		if normal != 0 {
			t.Errorf("%d control connections ended with a close frame", normal)
		}
		(&Conn{}).Abandon() // not opened by Dial: nothing to do
	})
}

// A Go call the server refuses arrives on AsyncErrs as a *CallError
// naming the method.
func TestGoErrors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeServer(t, true)
		c := dialControl(t, f)
		c.Go("x.unknown", nil)
		var ce *CallError
		var apiErr *APIError
		select {
		case err := <-c.AsyncErrs:
			if !errors.As(err, &ce) || ce.Method != "x.unknown" || !errors.As(err, &apiErr) || apiErr.Code != "method_not_found" {
				t.Errorf("refused call: %v", err)
			}
		case <-time.After(time.Second):
			t.Fatal("no error for a refused call")
		}
	})
}

// Every Go call the connection loses is in LostCalls exactly once by the
// time Events is closed, however many there are, including calls racing
// the end and calls made after it; none of them goes to AsyncErrs.
func TestLostCalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeServer(t, true)
		f.silentMethod.Store("x.held")
		c := dialControl(t, f)
		for range 100 {
			c.Go("x.held", nil)
		}
		synctest.Wait()
		var wg sync.WaitGroup
		wg.Go(func() { // racing the end
			for range 50 {
				c.Go("x.held", nil)
			}
		})
		dropControl(t, f, c)
		wg.Wait()
		c.Go("x.held", nil) // after the end
		lost := c.LostCalls()
		if len(lost) != 151 {
			t.Errorf("%d lost calls, want 151", len(lost))
		}
		for _, m := range lost {
			if m != "x.held" {
				t.Errorf("lost call %q", m)
			}
		}
		select {
		case err := <-c.AsyncErrs:
			t.Errorf("a lost call went to AsyncErrs: %v", err)
		default:
		}
		if err := c.Call(context.Background(), "x.after", nil, nil); !errors.Is(err, ErrConnLost) {
			t.Errorf("Call after the end: %v", err)
		}
	})
}

// closedHooks holds per-Conn hooks for eventsClosed, which is set once,
// before any test runs: a test setting eventsClosed itself would race
// with read loops that earlier tests left running.
var closedHooks sync.Map // *Conn -> func()

func init() {
	eventsClosed = func(c *Conn) {
		if h, ok := closedHooks.Load(c); ok {
			h.(func())()
		}
	}
}

// LostCalls is complete when Events closes, not just soon after: the
// test stops the reader right as it closes Events and looks then.
func TestLostCallsCompleteWhenEventsClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeServer(t, true)
		f.silentMethod.Store("x.held")
		c := dialControl(t, f)
		release := make(chan struct{})
		got := make(chan []string, 1)
		closedHooks.Store(c, func() {
			got <- c.LostCalls()
			<-release
		})
		defer closedHooks.Delete(c)
		for range 10 {
			c.Go("x.held", nil)
		}
		synctest.Wait()
		f.killControl()
		for range c.Events {
		}
		atClose := <-got
		close(release)
		if len(atClose) != 10 {
			t.Errorf("%d lost calls when Events closed, want 10", len(atClose))
		}
	})
}

// MaxMessageBytes is the welcome's limits.max_message_bytes, read as the
// spec's floor of 65536 when it is missing or lower; a reconnected Conn
// has its own welcome's value.
func TestMaxMessageBytes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeServer(t, true)
		c := dialControl(t, f)
		if got := c.MaxMessageBytes(); got != 65536 {
			t.Errorf("no limits: %d, want 65536", got)
		}
		for i, tc := range []struct{ sent, want int64 }{
			{1 << 20, 1 << 20},
			{1000, 65536}, // below the floor
			{65536, 65536},
			{65537, 65537},
		} {
			f.maxMessage.Store(tc.sent)
			dropControl(t, f, c)
			n, err := reconnect(t, c)
			if err != nil {
				t.Fatalf("reconnect %d: %v", i, err)
			}
			if got := n.MaxMessageBytes(); got != int(tc.want) {
				t.Errorf("max_message_bytes %d: %d, want %d", tc.sent, got, tc.want)
			}
			c = n
		}
		if got := c.MaxMessageBytes(); got != 65537 {
			t.Errorf("after the last reconnect: %d", got)
		}
	})
}

// A welcome whose limits this client can't read still connects, with the
// floor: a value that isn't an integer, one too large for an int, or
// limits that aren't an object.
func TestMaxMessageBytesMalformed(t *testing.T) {
	for _, raw := range []string{
		`{"max_message_bytes":1.048576e6}`,
		`{"max_message_bytes":99999999999999999999}`,
		`"big"`,
		`{"max_message_bytes":"1048576"}`,
	} {
		synctest.Test(t, func(t *testing.T) {
			f := newFakeServer(t, true)
			f.rawLimits.Store(raw)
			c := dialControl(t, f)
			if got := c.MaxMessageBytes(); got != 65536 {
				t.Errorf("limits %s: %d, want 65536", raw, got)
			}
		})
	}
}
