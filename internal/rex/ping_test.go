package rex

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// pingsSince returns when each control ping arrived, as offsets from t0.
func (f *fakeServer) pingsSince(t0 time.Time) []time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	var d []time.Duration
	for _, p := range f.pings {
		d = append(d, p.Sub(t0))
	}
	return d
}

func (f *fakeServer) closeFrames() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.controlFrames
}

func secs(v ...int) []time.Duration {
	var d []time.Duration
	for _, x := range v {
		d = append(d, time.Duration(x)*time.Second)
	}
	return d
}

// eventsEnd waits, for an hour of virtual time at most, for c's Events to
// close, and returns when it did.
func eventsEnd(t *testing.T, c *Conn) time.Time {
	t.Helper()
	timeout := time.After(time.Hour)
	for {
		select {
		case _, ok := <-c.Events:
			if !ok {
				return time.Now()
			}
		case <-timeout:
			t.Fatalf("Events still open after an hour")
		}
	}
}

// A server that stops answering pings is dropped after the first
// unanswered one: pinged at 120 seconds and given 60. The connection ends
// without a close frame, as any loss does: Err is the ping timeout, the
// pending Call fails with ErrConnLost, LostCalls lists the Go calls, and
// the server still has the client to resume.
func TestPingUnansweredEndsConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeServer(t, true)
		f.silentMethod.Store("x.held")
		f.deaf.Store(true)
		c := dialControl(t, f)
		t0 := time.Now()
		callErr := make(chan error, 1)
		go func() { callErr <- c.Call(context.Background(), "x.held", nil, nil) }()
		c.Go("x.held", nil)
		c.Go("x.held", nil)
		end := eventsEnd(t, c)
		if got := end.Sub(t0); got != 180*time.Second {
			t.Errorf("Events closed at %v, want 3m0s", got)
		}
		if got, want := f.pingsSince(t0), secs(120); !slices.Equal(got, want) {
			t.Errorf("pings at %v, want %v", got, want)
		}
		if !errors.Is(c.Err(), errPingTimeout) {
			t.Errorf("Err %v", c.Err())
		}
		if !strings.Contains(c.Err().Error(), "ping within 1m0s (pinging every 2m0s)") {
			t.Errorf("Err text %q", c.Err())
		}
		if got := c.LostCalls(); !slices.Equal(got, []string{"x.held", "x.held"}) {
			t.Errorf("LostCalls %v", got)
		}
		select {
		case err := <-callErr:
			if !errors.Is(err, ErrConnLost) {
				t.Errorf("pending Call: %v", err)
			}
		case <-time.After(time.Second):
			t.Errorf("pending Call still waiting")
		}
		synctest.Wait()
		if n := f.closeFrames(); n != 0 {
			t.Errorf("%d close frames", n)
		}
		f.deaf.Store(false)
		n, err := reconnect(t, c)
		if err != nil || !n.Resumed || n.ClientID != c.ClientID {
			t.Fatalf("reconnect: %v", err)
		}
	})
}

// A healthy server is pinged every 120 seconds and never dropped.
func TestPingHealthyServer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeServer(t, true)
		c := dialControl(t, f)
		t0 := time.Now()
		time.Sleep(time.Hour + time.Second)
		synctest.Wait()
		var want []time.Duration
		for i := 1; i <= 30; i++ {
			want = append(want, time.Duration(i)*pingInterval)
		}
		if got := f.pingsSince(t0); !slices.Equal(got, want) {
			t.Errorf("pings at %v, want %v", got, want)
		}
		if err := c.Err(); err != nil {
			t.Errorf("Err %v", err)
		}
		select {
		case _, ok := <-c.Events:
			if !ok {
				t.Errorf("Events closed")
			}
		default:
		}
	})
}

// The Conn that Reconnect returns pings on its own schedule, from its
// own welcome, and the old one's pinger is gone: no ping goes out at 240
// seconds. (A pinger left running would also fail the bubble's check
// that every goroutine has ended.)
func TestReconnectedConnPings(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeServer(t, true)
		c := dialControl(t, f)
		t0 := time.Now()
		time.Sleep(130 * time.Second)
		dropControl(t, f, c)
		n, err := reconnect(t, c)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(270 * time.Second)
		synctest.Wait()
		if got, want := f.pingsSince(t0), secs(120, 250, 370); !slices.Equal(got, want) {
			t.Errorf("pings at %v, want %v", got, want)
		}
		if n.Err() != nil {
			t.Errorf("new Conn ended: %v", n.Err())
		}
	})
}

// A ping that can't be written misses within the library's 5-second
// limit on control writes, against a server that has stopped reading:
// whether the ping's own write is stuck (the library then closes the
// socket itself, so Err may be the read error) or a request's write
// holds the connection (Err is the ping timeout). Either way the
// connection ends at 125 seconds, and the stuck request fails with
// ErrConnLost.
func TestPingWriteBlocked(t *testing.T) {
	for _, held := range []bool{false, true} {
		t.Run(fmt.Sprintf("request write held=%v", held), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFakeServer(t, true)
				f.controlStall = make(chan struct{})
				defer close(f.controlStall)
				c := dialControl(t, f)
				t0 := time.Now()
				callErr := make(chan error, 1)
				if held {
					go func() { callErr <- c.Call(context.Background(), "x.stuck", nil, nil) }()
				}
				end := eventsEnd(t, c)
				if got := end.Sub(t0); got != 125*time.Second {
					t.Errorf("Events closed at %v, want 2m5s", got)
				}
				if c.Err() == nil || held && !errors.Is(c.Err(), errPingTimeout) {
					t.Errorf("Err %v", c.Err())
				}
				if !held {
					return
				}
				select {
				case err := <-callErr:
					if !errors.Is(err, ErrConnLost) {
						t.Errorf("stuck Call: %v", err)
					}
				case <-time.After(time.Second):
					t.Errorf("stuck Call still waiting")
				}
			})
		})
	}
}

// Close, Abandon, and the connection ending by itself stop the pinger,
// with or without a ping in flight: no more pings, no panic or second
// close, Err isn't the ping timeout, and nothing is left running when
// the bubble ends.
func TestPingStops(t *testing.T) {
	for _, how := range []string{"close", "abandon", "drop"} {
		for _, inFlight := range []bool{false, true} {
			name := how
			if inFlight {
				name += " in flight"
			}
			t.Run(name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					f := newFakeServer(t, true)
					f.deaf.Store(inFlight) // the ping at 120 waits until 180
					c := dialControl(t, f)
					t0 := time.Now()
					time.Sleep(150 * time.Second)
					switch how {
					case "close":
						c.Close()
					case "abandon":
						c.Abandon()
					case "drop":
						f.killControl()
					}
					eventsEnd(t, c)
					time.Sleep(time.Hour)
					synctest.Wait()
					if got := f.pingsSince(t0); !slices.Equal(got, secs(120)) {
						t.Errorf("pings at %v, want [2m0s]", got)
					}
					if errors.Is(c.Err(), errPingTimeout) {
						t.Errorf("Err %v", c.Err())
					}
					want := 0
					if how == "close" {
						want = 1
					}
					if n := f.closeFrames(); n != want {
						t.Errorf("%d close frames, want %d", n, want)
					}
				})
			})
		}
	}
}

// A connection that never got its welcome is never pinged.
func TestNoPingBeforeWelcome(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeServer(t, true)
		f.dropBeforeWelcome.Store(1)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if c, err := dial(ctx, f.socket, "test", f.dialer(), ""); err == nil {
			c.Close()
			t.Fatal("dial succeeded without a welcome")
		}
		time.Sleep(time.Hour)
		synctest.Wait()
		if got := f.pingsSince(time.Now()); len(got) != 0 {
			t.Errorf("%d pings", len(got))
		}
	})
}
