package client

import (
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/RESPRiT/trex/internal/options"
)

// window-size tests (#40): latest takes on attach and use; manual only
// requests unowned panes on attach and claims nothing on use.

// claimMode under each window-size trex takes, for each reason.
func TestClaimModePolicy(t *testing.T) {
	for _, tc := range []struct {
		why        claimReason
		windowSize string
		want       string
	}{
		{claimAttach, "latest", "take"},
		{claimUse, "latest", "take"},
		{claimReconnect, "latest", "request"},
		{claimNone, "latest", ""},
		{claimAttach, "manual", "request"},
		{claimUse, "manual", ""},
		{claimReconnect, "manual", "request"},
		{claimNone, "manual", ""},
	} {
		if got := claimMode(tc.why, tc.windowSize); got != tc.want {
			t.Errorf("claimMode(%d, %s) = %q, want %q", tc.why, tc.windowSize, got, tc.want)
		}
	}
}

// Under manual, attach requests the pane nobody owns and leaves another
// client's alone, neither taken nor sized; a typed key takes nothing.
// Back to latest, the next key takes the other client's pane.
func TestManualAttachAndUse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, withLayout(ownersView("", "me", "rex-app")))
		if _, err := c.opt.Set("window-size", "manual", true, options.Flags{}); err != nil {
			t.Fatal(err)
		}
		f.resize("rex-app", "b3", size{50, 20})
		startLoop(t, c)
		synctest.Wait()
		settle(time.Second)
		calls := l.sent()
		if len(calls) == 0 || calls[0] != ask("b0") {
			t.Fatalf("attach sent %v, want b0 requested first", calls)
		}
		for _, cl := range calls {
			if cl.Method == "session.own_block" && cl != ask("b0") || isResize(cl, "b3") {
				t.Errorf("attach under manual sent %v; b3 is another client's", calls)
			}
		}
		if s := f.sizeOf("b3"); s != (size{50, 20}) {
			t.Errorf("b3 is %v, want the other client's 50x20", s)
		}
		send(t, c, "a")
		if calls := l.sent(); len(calls) != 1 || calls[0].Method != "client.key" {
			t.Errorf("a key under manual sent %v, want only the key", calls)
		}
		onLoop(t, c, func() {
			if err := runCmd(c, SrcPrompt, "set -g window-size latest"); err != nil {
				t.Errorf("set latest: %v", err)
			}
		})
		settle(time.Second)
		l.sent()
		send(t, c, "a")
		calls = l.sent()
		if len(calls) < 2 || calls[0] != take("b3") || calls[len(calls)-1].Method != "client.key" {
			t.Errorf("a key back under latest sent %v, want b3 taken, then the key", calls)
		}
	})
}

// Under latest the same attach takes the other client's pane too.
func TestLatestAttachTakes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, withLayout(ownersView("", "me", "rex-app")))
		startLoop(t, c)
		synctest.Wait()
		if calls := l.sent(); len(calls) == 0 || calls[0] != take("b0", "b3") {
			t.Errorf("attach sent %v, want b0 and b3 taken first", calls)
		}
	})
}

// A new client after a reconnect under manual requests, as under latest.
func TestManualReconnectRequests(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, withLayout(ownersView("", "", "")))
		if _, err := c.opt.Set("window-size", "manual", true, options.Flags{}); err != nil {
			t.Fatal(err)
		}
		f.setPlan(dialStep{}, dialStep{forget: true})
		startLoop(t, c)
		synctest.Wait()
		if calls := l.sent(); len(calls) == 0 || calls[0] != ask("b0", "b2", "b3") {
			t.Fatalf("first attach sent %v", calls)
		}
		l.drop()
		settle(time.Second)
		if calls := f.newest().sent(); len(calls) == 0 || calls[0] != ask("b0", "b2", "b3") {
			t.Errorf("after a new-client reconnect sent %v, want %v first", calls, ask("b0", "b2", "b3"))
		}
	})
}

// largest and smallest are refused: at the prompt with a message, from a
// config file as a skip; the option keeps its value.
func TestWindowSizeRefused(t *testing.T) {
	c, _ := testClient(t, "")
	mustRun(t, c, "set -g window-size manual")
	for _, v := range []string{"smallest", "largest"} {
		mustRun(t, c, "set -g window-size "+v)
		if want := "window-size: " + v + " is not supported in trex"; c.message != want {
			t.Errorf("message %q, want %q", c.message, want)
		}
		if got := c.opt.String("window-size"); got != "manual" {
			t.Errorf("after %s window-size is %q", v, got)
		}
	}

	home := configHome(t, map[string]string{".tmux.conf": "set -g window-size smallest\nset -g window-size manual\n"})
	c, _ = configClient(t, Options{}, defaultPaths(home)...)
	if errs := msgTexts(c, false); len(errs) != 0 {
		t.Errorf("errors %q", errs)
	}
	want := []string{"~/.tmux.conf:1: window-size: smallest is not supported in trex"}
	if got := msgTexts(c, true); !slices.Equal(got, want) {
		t.Errorf("skips\n%s", strings.Join(got, "\n"))
	}
	if got := c.opt.String("window-size"); got != "manual" {
		t.Errorf("window-size from the file is %q, want manual", got)
	}
}
