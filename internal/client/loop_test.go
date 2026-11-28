package client

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestPostFromOtherGoroutines(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	const n = 100
	ran := 0
	var wg sync.WaitGroup
	for range n {
		wg.Go(func() { c.post(func() { ran++ }) }) // ran is only touched on the loop
	}
	wg.Wait()
	<-c.wake // one wake-up covers all of them
	c.runPosted()
	if ran != n {
		t.Errorf("ran %d of %d", ran, n)
	}
	select {
	case <-c.wake:
		t.Error("woken with nothing posted")
	default:
	}

	// A closure posted while draining runs on the next wake-up.
	order := ""
	c.post(func() {
		order += "a"
		c.post(func() { order += "c" })
	})
	c.post(func() { order += "b" })
	<-c.wake
	c.runPosted()
	if order != "ab" {
		t.Errorf("first drain ran %q", order)
	}
	pump(c)
	if order != "abc" {
		t.Errorf("second drain ran %q", order)
	}

	// Nothing runs once the client is quitting.
	c.quit = errDetached
	c.post(func() { t.Error("ran after quit") })
	pump(c)
}

func TestAfter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _ := testClient(t, "ctrl+b")
		fired := 0
		c.after(time.Second, func() { fired++ })
		time.Sleep(999 * time.Millisecond)
		synctest.Wait()
		pump(c)
		if fired != 0 {
			t.Fatal("fired early")
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		if fired != 0 {
			t.Fatal("fired off the loop")
		}
		pump(c)
		if fired != 1 {
			t.Fatalf("fired %d times", fired)
		}

		// Stop after the timer fired but before the loop ran it.
		tm := c.after(time.Second, func() { t.Error("ran after Stop") })
		time.Sleep(time.Second)
		synctest.Wait()
		tm.Stop()
		pump(c)

		// Stop before it fires, and on a nil timer.
		tm = c.after(time.Second, func() { t.Error("ran after Stop") })
		tm.Stop()
		time.Sleep(2 * time.Second)
		synctest.Wait()
		pump(c)
		var none *timer
		none.Stop()
	})
}

func TestFlash(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _ := testClient(t, "ctrl+b")
		c.flash("hello")
		if m := c.statusModel(); m.Message != "hello" || !c.dirty {
			t.Fatalf("message %q, dirty %v", m.Message, c.dirty)
		}
		c.dirty = false
		time.Sleep(3 * time.Second)
		if m := c.statusModel(); m.Message != "" {
			t.Errorf("message still shown after 3s: %q", m.Message)
		}
		time.Sleep(99 * time.Millisecond)
		synctest.Wait()
		pump(c)
		if c.dirty {
			t.Error("redrawn before 3.1s")
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		pump(c)
		if !c.dirty {
			t.Error("not redrawn at 3.1s to clear the message")
		}

		// A newer message replaces the old one and its timer.
		c.flash("one")
		time.Sleep(2 * time.Second)
		c.flash("two")
		time.Sleep(1500 * time.Millisecond)
		synctest.Wait()
		c.dirty = false
		pump(c)
		if m := c.statusModel(); m.Message != "two" || c.dirty {
			t.Errorf("message %q, dirty %v", m.Message, c.dirty)
		}
	})
}

func TestRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "ctrl+b")
		rec.replies["session.view"] = `{"revision": 5, "label": "renamed", "active_window_id": "w1",
			"windows": [{"window_id": "w1", "focused_block_id": "b1", "layers": [{"kind": "tiled", "layout": {"block_id": "b1"}, "blocks": [{"block_id": "b1", "owner": "me"}]}]}]}`
		c.fetchView()
		synctest.Wait()
		if c.view.Label != "work" {
			t.Fatal("reply applied off the loop")
		}
		pump(c)
		checkCalls(t, "request", rec.requests, call{"session.view", `{"session_id":"sess"}`})
		if c.view.Label != "renamed" || c.view.Revision != 5 || c.lay == nil || len(c.lay.Panes) != 1 {
			t.Fatalf("view %+v, layout %+v", c.view, c.lay)
		}
		// applyView ran: b1 is sized for the new layout.
		checkCalls(t, "applyView", rec.calls, call{"com.superlogical.terminal.resize", `{"args":{"columns":40,"rows":9},"block_id":"b1","session_id":"sess"}`})

		// An older revision is ignored.
		rec.replies["session.view"] = `{"revision": 4, "label": "old"}`
		c.fetchView()
		synctest.Wait()
		pump(c)
		if c.view.Label != "renamed" {
			t.Errorf("applied an older revision: %q", c.view.Label)
		}

		// An error leaves the view alone.
		rec.errs["session.view"] = errors.New("boom")
		c.fetchView()
		synctest.Wait()
		pump(c)
		if c.view.Label != "renamed" {
			t.Errorf("applied a failed request: %q", c.view.Label)
		}

		// Generic replies and errors reach done on the loop.
		rec.errs = map[string]error{"x.fail": errors.New("nope")}
		rec.replies["x.ok"] = `{"n": 7}`
		var got []string
		request(c, "x.ok", nil, func(v struct{ N int }, err error) { got = append(got, "ok", string(rune('0'+v.N))) })
		synctest.Wait()
		pump(c)
		request(c, "x.fail", nil, func(_ struct{}, err error) { got = append(got, err.Error()) })
		synctest.Wait()
		pump(c)
		if len(got) != 3 || got[0] != "ok" || got[1] != "7" || got[2] != "nope" {
			t.Errorf("done got %q", got)
		}
	})
}

func TestRequestStale(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "ctrl+b")
		rec.replies["x"] = `{}`
		ran := false
		done := func(struct{}, error) { ran = true }

		// The session state was replaced while the request was out.
		request(c, "x", nil, done)
		synctest.Wait()
		c.setSession(newSessionState("other", testView()))
		pump(c)
		if ran {
			t.Error("reply for a replaced session state ran")
		}

		// Only the connection was replaced: done hears about it.
		var gotErr error
		rec.replies["y"] = `{"n": 1}`
		request(c, "y", nil, func(v struct{ N int }, err error) {
			ran, gotErr = v.N != 0, err
		})
		synctest.Wait()
		c.setLink(newFakeLink(), "me")
		pump(c)
		if ran || gotErr != errConnReplaced {
			t.Errorf("connection replaced: ran with a reply %v, err %v", ran, gotErr)
		}
	})
}

func TestSetLink(t *testing.T) {
	c, err := newClient(Options{})
	if err != nil {
		t.Fatal(err)
	}
	// No connection yet: calls fail rather than panic, and there are no
	// channels to select.
	if err := c.link.Call(context.Background(), "x", nil, nil); err != errNoConn {
		t.Errorf("new client: Call = %v", err)
	}
	c.link.Go("x", nil)
	if c.online() || c.events != nil || c.asyncErrs != nil {
		t.Errorf("new client: online %v, events %v, asyncErrs %v", c.online(), c.events, c.asyncErrs)
	}

	l := newFakeLink()
	gen := c.gen
	c.setLink(l, "abc")
	if c.link != link(l) || c.clientID != "abc" || !c.online() || c.events != l.events || c.asyncErrs != l.asyncErrs || c.gen != gen+1 {
		t.Errorf("setLink: link %v, clientID %q, online %v, gen %d (was %d)", c.link, c.clientID, c.online(), c.gen, gen)
	}
	c.setLink(nil, "ignored")
	if c.online() || c.clientID != "" || c.events != nil || c.gen != gen+2 {
		t.Errorf("setLink(nil): online %v, clientID %q, events %v, gen %d", c.online(), c.clientID, c.events, c.gen)
	}
	if err := c.link.Call(context.Background(), "x", nil, nil); err != errNoConn {
		t.Errorf("setLink(nil): Call = %v", err)
	}
}

func TestRefreshInvalidates(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	scr := c.r.(*fakeScreen)
	c.dirty = false
	press(c, "ctrl+b", "r")
	if scr.invalidated != 1 || !c.dirty || len(rec.calls) != 0 {
		t.Errorf("invalidated %d, dirty %v, calls %v", scr.invalidated, c.dirty, rec.calls)
	}
	if err := c.draw(); err != nil || len(scr.frames) != 1 {
		t.Errorf("draw: %v, %d frames", err, len(scr.frames))
	}
}

// Delivering a reply redraws, whatever done does.
func TestRequestRedraws(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "ctrl+b")
		rec.replies["x"] = `{}`
		for _, replace := range []bool{false, true} {
			request(c, "x", nil, func(struct{}, error) {})
			synctest.Wait()
			if replace {
				c.setLink(newFakeLink(), "me")
			}
			c.dirty = false
			pump(c)
			if !c.dirty {
				t.Errorf("reply (connection replaced: %v) didn't redraw", replace)
			}
		}
	})
}
