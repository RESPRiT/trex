package client

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/rex"
)

// Ownership tests: when trex claims blocks (claim) and sends sizes, on
// the fake server, which models ownership and sizes as rex does.

// othersTake has another client take block and size it w x h.
func othersTake(f *fakeRex, block string, w, h int) {
	f.setOwner(block, "rex-app")
	f.resize("rex-app", block, size{w, h})
}

// countOwn counts the own_block and resize calls in calls.
func countOwn(calls []call) (owns, resizes int) {
	for _, cl := range calls {
		switch cl.Method {
		case "session.own_block":
			owns++
		case "com.superlogical.terminal.resize":
			resizes++
		}
	}
	return owns, resizes
}

// A burst of keys typed while another client owns the panes sends one
// take, and no resize (the server applies trex's size on the take), until
// the view answers: the take is pending meanwhile. Once the server has
// it, the panes have trex's size and keys go straight through.
func TestKeyBurstTakesOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys)
		startLoop(t, c)
		synctest.Wait()
		othersTake(f, "b0", 50, 20)
		othersTake(f, "b2", 50, 20)
		settle(time.Second)
		l.sent()
		l.mu.Lock()
		l.holdOwn = true
		l.mu.Unlock()
		for range 20 {
			send(t, c, "a")
		}
		calls := l.sent()
		if owns, resizes := countOwn(calls); owns != 1 || resizes != 0 || calls[0] != take("b0", "b2") || len(calls) != 21 {
			t.Errorf("20 keys sent %d own_block and %d resize, first %v; want one take of b0 and b2, no resize, 20 keys", owns, resizes, calls[0])
		}
		l.releaseOwn()
		settle(time.Second)
		if s0, s2 := f.sizeOf("b0"), f.sizeOf("b2"); s0 != (size{20, 9}) || s2 != (size{19, 9}) {
			t.Errorf("after the take b0 is %v and b2 %v, want trex's 20x9 and 19x9", s0, s2)
		}
		send(t, c, "a")
		if calls := l.sent(); len(calls) != 1 || calls[0].Method != "client.key" {
			t.Errorf("a key once the view answered sent %v", calls)
		}
	})
}

// A key typed right after a take arrives at trex's size: the server
// applies the size trex sent before as it makes trex the owner, and the
// take goes ahead of the key.
func TestKeyAfterTakeAtOurSize(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys)
		startLoop(t, c)
		synctest.Wait()
		othersTake(f, "b0", 50, 20)
		settle(time.Second)
		l.sent()
		f.keysSeen()
		send(t, c, "a")
		if calls := l.sent(); len(calls) != 2 || calls[0] != take("b0") {
			t.Errorf("a key sent %v, want b0 taken, then the key", calls)
		}
		if keys := f.keysSeen(); len(keys) != 1 || keys[0] != (keyAt{"b0", size{20, 9}}) {
			t.Errorf("the server got keys %v, want one for b0 at 20x9", keys)
		}
	})
}

// Another client's split makes a pane that is that client's: trex
// doesn't take it, nor size it, and sizes only its own pane, which
// shrank. A typed key takes the new pane and sizes it, since trex never
// sent it a size.
func TestNoTakeOnOtherClientsSplit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		f.split("b0", "b5", "vertical", "rex-app")
		settle(time.Second)
		calls := l.sent()
		if len(calls) != 1 || !isResize(calls[0], "b0") {
			t.Errorf("another client's split sent %v, want only b0 resized", calls)
		}
		send(t, c, "a")
		calls = l.sent()
		if len(calls) != 3 || calls[0] != take("b5") || !isResize(calls[1], "b5") || calls[2].Method != "client.key" {
			t.Errorf("a key sent %v, want b5 taken and sized, then the key", calls)
		}
	})
}

// A split made here makes a pane trex owns, as the server makes the
// creator the owner: it is sized, with no take, even though the split
// counts as use.
func TestOwnSplitSizedWithoutTake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		send(t, c, "ctrl+b", `"`)
		settle(time.Second)
		calls := l.sent()
		if got := methods(calls); !slices.Equal(got, []string{"session.new_split", "com.superlogical.terminal.resize", "com.superlogical.terminal.resize"}) ||
			!isResize(calls[1], "b0") || !isResize(calls[2], "n1") {
			t.Errorf("split-window sent %v, want the split, then b0 and n1 sized", calls)
		}
		if s := f.sizeOf("n1"); s != (size{20, 4}) {
			t.Errorf("n1 is %v, want 20x4", s)
		}
	})
}

// A pane nobody owns that the view shows gets trex's size, which applies
// at once, but no claim, when another client that owned it leaves; when
// another client switches to a window whose pane has no owner, trex
// keeps its own window (ownwin.go), and sends nothing.
func TestUnownedSizedNotClaimed(t *testing.T) {
	for _, how := range []string{"owner leaves", "switch"} {
		t.Run(how, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, f, l := loopClient(t, switchKeys, func(f *fakeRex) {
					f.layout.Windows[1].Layers[0].Blocks[0].Owner = ""
				})
				startLoop(t, c)
				synctest.Wait()
				block, want := "b2", size{19, 9}
				if how == "owner leaves" {
					othersTake(f, "b2", 50, 20)
					settle(time.Second)
					l.sent()
					f.setOwner("b2", "")
				} else {
					block, want = "b1", size{40, 9}
					l.sent()
					f.setActive("w1")
				}
				settle(time.Second)
				if how == "switch" {
					if calls := l.sent(); len(calls) != 0 {
						t.Errorf("another client's switch: sent %v, want nothing", calls)
					}
					return
				}
				if calls := l.sent(); len(calls) != 1 || !isResize(calls[0], block) {
					t.Errorf("sent %v, want only %s sized", calls, block)
				}
				if s := f.sizeOf(block); s != want {
					t.Errorf("%s is %v, want %v", block, s, want)
				}
			})
		})
	}
}

// A take lost with the connection isn't pending once trex is back: the
// resumed client claims nothing by itself, and the next key takes again,
// though the view still shows the other client and claimTimeout hasn't
// passed.
func TestClaimLostWithConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys)
		startLoop(t, c)
		synctest.Wait()
		othersTake(f, "b0", 50, 20)
		settle(time.Second)
		l.sent()
		l.mu.Lock()
		l.holdReplies = true
		l.mu.Unlock()
		send(t, c, "a")
		if calls := l.sent(); len(calls) != 2 || calls[0] != take("b0") {
			t.Fatalf("a key sent %v", calls)
		}
		l.drop()
		synctest.Wait()
		time.Sleep(500 * time.Millisecond) // the attempt goes at once; stay inside claimTimeout
		synctest.Wait()
		nl := f.newest()
		if nl == l || !nl.Resumed() {
			t.Fatalf("not resumed")
		}
		if calls := nl.sent(); len(calls) != 0 {
			t.Errorf("the resumed client sent %v, want nothing", calls)
		}
		send(t, c, "a")
		if calls := nl.sent(); len(calls) != 2 || calls[0] != take("b0") {
			t.Errorf("a key after the resume sent %v, want b0 taken again, then the key", calls)
		}
	})
}

// A take the server refuses (here because b2 closed meanwhile, which the
// view doesn't show yet) is logged, not shown, and isn't pending: the
// next key takes again.
func TestClaimRefused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys)
		startLoop(t, c)
		synctest.Wait()
		othersTake(f, "b0", 50, 20)
		othersTake(f, "b2", 50, 20)
		settle(time.Second)
		l.sent()
		f.mu.Lock()
		delete(f.owners, "b2")
		f.mu.Unlock()
		send(t, c, "a")
		if calls := l.sent(); len(calls) != 2 || calls[0] != take("b0", "b2") {
			t.Fatalf("a key sent %v", calls)
		}
		onLoop(t, c, func() {
			if c.message != "" || len(c.pending) != 0 {
				t.Errorf("after the refusal: message %q, pending %v", c.message, c.pending)
			}
		})
		send(t, c, "a")
		if calls := l.sent(); len(calls) != 2 || calls[0] != take("b0", "b2") {
			t.Errorf("a key after the refusal sent %v, want the take again", calls)
		}
	})
}

// A take nothing answers stays pending for claimTimeout, then the next
// key sends it again.
func TestClaimTimesOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys)
		startLoop(t, c)
		synctest.Wait()
		othersTake(f, "b0", 50, 20)
		settle(time.Second)
		l.sent()
		l.mu.Lock()
		l.holdOwn = true
		l.mu.Unlock()
		send(t, c, "a")
		settle(claimTimeout - time.Millisecond)
		send(t, c, "a")
		if owns, _ := countOwn(l.sent()); owns != 1 {
			t.Errorf("%d own_block within claimTimeout, want 1", owns)
		}
		settle(time.Millisecond)
		send(t, c, "a")
		if calls := l.sent(); len(calls) != 2 || calls[0] != take("b0") {
			t.Errorf("a key after claimTimeout sent %v, want the take again", calls)
		}
	})
}

// A pending take is answered by any owner change the view shows for the
// block, to trex or not: here a third client got it first, so the next
// key takes again at once.
func TestPendingClearedByOtherOwner(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys)
		startLoop(t, c)
		synctest.Wait()
		othersTake(f, "b0", 50, 20)
		settle(time.Second)
		l.sent()
		l.mu.Lock()
		l.holdOwn = true
		l.mu.Unlock()
		send(t, c, "a", "a")
		if owns, _ := countOwn(l.sent()); owns != 1 {
			t.Errorf("%d own_block while pending, want 1", owns)
		}
		f.setOwner("b0", "third")
		settle(10 * time.Millisecond)
		send(t, c, "a")
		if calls := l.sent(); len(calls) != 2 || calls[0] != take("b0") {
			t.Errorf("a key after another client got b0 sent %v, want the take again", calls)
		}
	})
}

// A paste forwarded to the pane is use: it takes the panes first.
func TestPasteTakes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys)
		startLoop(t, c)
		synctest.Wait()
		othersTake(f, "b0", 50, 20)
		settle(time.Second)
		l.sent()
		c.inputCh <- uv.PasteEvent{Content: "x"}
		synctest.Wait()
		if calls := l.sent(); len(calls) != 2 || calls[0] != take("b0") || calls[1].Method != "block.event" {
			t.Errorf("a paste sent %v, want b0 taken, then the paste", calls)
		}
	})
}

// Copy mode works on a pane another client owns without claiming or
// sizing it: entering it is a prefix command, but one that makes no call
// to the server, and its keys run from its own table, which isn't use,
// so a view change right after either claims nothing.
func TestCopyModeOnOthersPane(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys)
		addDrawer(t, c)
		startLoop(t, c)
		synctest.Wait()
		f.mustStream(t, "b0", 0).data <- historySnapshot(t, 30)
		synctest.Wait()
		othersTake(f, "b0", 50, 20)
		settle(time.Second)
		l.sent()
		send(t, c, "ctrl+b", "[")
		f.touch()
		settle(time.Second)
		if calls := l.sent(); len(calls) != 0 {
			t.Errorf("entering copy mode sent %v", calls)
		}
		var m *copyMode
		var before viewState
		onLoop(t, c, func() {
			if m, _ = c.paneModes["b0"].(*copyMode); m != nil {
				before = m.viewState()
			}
		})
		if m == nil {
			t.Fatal("not in copy mode")
		}
		send(t, c, "k", "k", "ctrl+u", "g")
		f.touch()
		settle(time.Second)
		onLoop(t, c, func() {
			if c.paneModes["b0"] != m || m.viewState() == before {
				t.Errorf("copy mode kept %v, moved %v", c.paneModes["b0"] == m, m.viewState() != before)
			}
		})
		send(t, c, "q")
		settle(time.Second)
		if owns, resizes := countOwn(l.sent()); owns != 0 || resizes != 0 {
			t.Errorf("copy mode sent %d own_block and %d resize, want none", owns, resizes)
		}
	})
}

// A command accepted from a prompt is use: select-window typed into the
// command prompt takes the window it shows. Typing in the prompt isn't
// use. The prompt is opened from the config, which isn't use either, so
// only the accepted template can claim.
func TestPromptCommandIsUse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, switchKeys, func(f *fakeRex) {
			f.layout.Windows[1].Layers[0].Blocks[0].Owner = "rex-app"
		})
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		onLoop(t, c, func() {
			cmds, err := commands.Parse("command-prompt")
			if err == nil {
				err = c.runList(c.newCtx(SrcConfig), cmds)
			}
			if _, ok := c.overlay.(*Prompt); err != nil || !ok {
				t.Errorf("command-prompt: %v, overlay %T", err, c.overlay)
			}
		})
		for _, r := range "select-window -t 1" {
			k := string(r)
			if r == ' ' {
				k = "space"
			}
			send(t, c, k)
		}
		if calls := l.sent(); len(calls) != 0 {
			t.Errorf("typing in the prompt sent %v", calls)
		}
		send(t, c, "enter")
		settle(time.Second)
		calls := l.sent()
		if len(calls) != 2 || calls[0] != take("b1") || !isResize(calls[1], "b1") {
			t.Errorf("select-window from the prompt sent %v, want b1 taken and sized (the switch is trex's alone)", calls)
		}
	})
}

// A new client after a reconnect requests the visible blocks nobody owns,
// and leaves another client's alone: neither taken nor sized.
func TestNewClientRequestsUnowned(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys, withLayout(ownersView("me", "me", "rex-app")))
		f.setPlan(dialStep{err: errRefused})
		startLoop(t, c)
		synctest.Wait()
		if calls := l.sent(); len(calls) == 0 || calls[0] != take("b3") {
			t.Fatalf("attach sent %v, want b3 taken", calls)
		}
		f.setOwner("b3", "rex-app")
		synctest.Wait()
		l.drop()
		settle(keepClient + 10*time.Second)
		f.setPlan(dialStep{})
		settle(10 * time.Second)
		nl := f.newest()
		calls := nl.sent()
		if len(calls) == 0 || calls[0] != ask("b0", "b2") {
			t.Fatalf("the new client sent %v, want b0 and b2 requested first", calls)
		}
		for _, cl := range calls {
			if isResize(cl, "b3") {
				t.Errorf("the new client sized another client's b3: %v", calls)
			}
		}
		onLoop(t, c, func() {
			if c.clientID != "new1" {
				t.Errorf("client %q", c.clientID)
			}
		})
	})
}

// withWindow adds a window holding block, owned by owner, after the
// others.
func withWindow(window, block, owner string) func(*fakeRex) {
	return func(f *fakeRex) {
		f.layout.Windows = append(f.layout.Windows, rex.Window{WindowID: window, FocusedBlockID: block, Layers: []rex.Layer{{
			Kind: "tiled", Layout: &rex.Node{BlockID: block}, Blocks: []rex.Block{{BlockID: block, Owner: owner}},
		}}})
	}
}

// w1Others makes w1's block another client's.
func w1Others(f *fakeRex) { f.layout.Windows[1].Layers[0].Blocks[0].Owner = "rex-app" }

// hold makes l hold method's GoThen calls (see fakeLink.holdView).
func hold(l *fakeLink, method string) {
	l.mu.Lock()
	l.holdView[method] = true
	l.mu.Unlock()
}

// checkTakeOf checks calls are exactly a take of block and its resize.
func checkTakeOf(t *testing.T, what string, calls []call, block string) {
	t.Helper()
	if len(calls) != 2 || calls[0] != take(block) || !isResize(calls[1], block) {
		t.Errorf("%s sent %v, want %s taken and sized", what, calls, block)
	}
}

// A window switch made here claims the view its own reply names: while
// the call is unanswered, another client's change is fetched and claims
// nothing, not even the window being left; once the reply comes, only
// the new window's pane is taken.
func TestCommandClaimsItsOwnView(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys, w1Others)
		startLoop(t, c)
		synctest.Wait()
		othersTake(f, "b2", 50, 20)
		settle(time.Second)
		l.sent()
		hold(l, "session.focus_next_window")
		send(t, c, "ctrl+b", "n")
		f.touch()
		settle(time.Second)
		if calls := l.sent(); len(calls) != 1 || calls[0].Method != "session.focus_next_window" {
			t.Errorf("before the reply sent %v, want only the switch", calls)
		}
		l.releaseHeld()
		settle(time.Second)
		checkTakeOf(t, "the reply", l.sent(), "b1")
	})
}

// next-window twice in one list claims only the window it ends on, not
// the one in between: with the first call answered and its view in, the
// second is still out, so nothing is claimed until it is answered too.
func TestNextNextSkipsIntermediate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, switchKeys, w1Others, withWindow("w2", "b9", "rex-app"))
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		hold(l, "session.focus_next_window")
		onLoop(t, c, func() {
			if err := runCmd(c, SrcKey, "test-switch-next ; test-switch-next"); err != nil {
				t.Errorf("next-window: %v", err)
			}
		})
		l.releaseOne()
		settle(time.Second)
		onLoop(t, c, func() {
			if c.view.ActiveWindowID != "w1" {
				t.Errorf("the first switch's view isn't in: active %q", c.view.ActiveWindowID)
			}
		})
		if calls := l.sent(); len(calls) != 2 {
			t.Errorf("with the second switch out sent %v, want only the two switches", calls)
		}
		l.releaseOne()
		settle(time.Second)
		checkTakeOf(t, "the second reply", l.sent(), "b9")
	})
}

// A reply that takes longer than any timer would still claims, once it
// comes, the view it names.
func TestSlowReplyStillClaims(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, switchKeys, w1Others)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		hold(l, "session.focus_next_window")
		send(t, c, "ctrl+b", "n")
		l.applyHeld()
		settle(5 * time.Second)
		if calls := l.sent(); len(calls) != 1 {
			t.Errorf("before the reply sent %v, want only the switch", calls)
		}
		l.answerHeld()
		settle(time.Second)
		checkTakeOf(t, "the late reply", l.sent(), "b1")
	})
}

// A command that makes no call to the server claims nothing, so another
// client's switch right after it takes nothing: refresh-client,
// copy-mode, and select-window for a window there isn't.
func TestNoCallNoClaim(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys, w1Others)
		addDrawer(t, c)
		startLoop(t, c)
		synctest.Wait()
		f.mustStream(t, "b0", 0).data <- historySnapshot(t, 30)
		synctest.Wait()
		l.sent()
		send(t, c, "ctrl+b", "r", "ctrl+b", "[", "q", "ctrl+b", "9")
		f.setActive("w1")
		settle(time.Second)
		if calls := l.sent(); len(calls) != 0 {
			t.Errorf("sent %v, want nothing", calls)
		}
	})
}

// The case found live: a client runs a prefix command that changes
// nothing in the view, and another client takes the pane within the
// next second. The first client sends nothing.
func TestOthersTakeAfterNoViewCommand(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		send(t, c, "ctrl+b", "r")
		settle(200 * time.Millisecond)
		othersTake(f, "b0", 50, 20)
		settle(time.Second)
		if calls := l.sent(); len(calls) != 0 {
			t.Errorf("sent %v, want nothing", calls)
		}
	})
}

// A call the server accepts that changes nothing (a focus on the window
// shown) takes the panes shown, as a typed key does.
func TestNoopCallTakesCurrent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys)
		startLoop(t, c)
		synctest.Wait()
		othersTake(f, "b2", 50, 20)
		settle(time.Second)
		l.sent()
		rev := f.revision()
		// select-window for the window shown made this call before trex
		// kept its own window; any accepted call that changes nothing
		// does the same.
		onLoop(t, c, func() {
			c.newCtx(SrcKey).goView("session.focus_window", map[string]any{"session_id": "sess", "window_id": "w0"})
		})
		settle(time.Second)
		calls := l.sent()
		if len(calls) != 2 || calls[0].Method != "session.focus_window" || calls[1] != take("b2") {
			t.Errorf("sent %v, want the switch, then b2 taken", calls)
		}
		if f.revision() != rev+1 {
			t.Errorf("revision went from %d to %d: want only the take's change", rev, f.revision())
		}
	})
}

// send-prefix, run by the user here, is a key forwarded to the pane: it
// takes the panes before the key goes.
func TestSendPrefixTakesFirst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys)
		startLoop(t, c)
		synctest.Wait()
		othersTake(f, "b0", 50, 20)
		settle(time.Second)
		l.sent()
		f.keysSeen()
		send(t, c, "ctrl+b", "ctrl+b")
		calls := l.sent()
		if len(calls) != 2 || calls[0] != take("b0") || calls[1].Method != "client.key" {
			t.Errorf("send-prefix sent %v, want b0 taken, then the key", calls)
		}
		if keys := f.keysSeen(); len(keys) != 1 || keys[0] != (keyAt{"b0", size{20, 9}}) {
			t.Errorf("the server got keys %v, want one for b0 at 20x9", keys)
		}
	})
}

// srcSeen records the source of each test-src run.
var srcSeen []Source

func init() {
	commands.Register(command.Spec{Name: "test-src"}, func(x *Ctx, _ *command.Args) error {
		srcSeen = append(srcSeen, x.Src)
		return nil
	})
}

// A prompt's template runs with the source of what opened the prompt: a
// pane mode's key (as copy mode's search) keeps SrcModeKey, which isn't
// use; a prefix key gives SrcPrompt, which is.
func TestModePromptNotUse(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	cmds, err := commands.Parse(`command-prompt "test-src"`)
	if err != nil {
		t.Fatal(err)
	}
	c.tables.Table("test-mode").Bind(command.Binding{Key: "X", Cmds: cmds})
	c.tables.Table("prefix").Bind(command.Binding{Key: "X", Cmds: cmds})
	c.setPaneMode("b0", &fakePaneMode{table: "test-mode"})
	srcSeen = nil
	press(c, "X", "enter")
	c.setPaneMode("b0", nil)
	press(c, "ctrl+b", "X", "enter")
	if !slices.Equal(srcSeen, []Source{SrcModeKey, SrcPrompt}) {
		t.Errorf("template sources %v, want [SrcModeKey SrcPrompt]", srcSeen)
	}
}

// A command's call answered by no reply, because the connection dropped
// after the server applied it, claims once at the resumed attach view,
// which shows the switch; nothing is owed after that.
func TestReplyLostResumedTakes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys, w1Others)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		hold(l, "session.focus_next_window")
		send(t, c, "ctrl+b", "n")
		l.applyHeld()
		settle(time.Second)
		l.sent()
		l.drop()
		settle(time.Second)
		nl := f.newest()
		if !nl.Resumed() {
			t.Fatal("not resumed")
		}
		checkTakeOf(t, "the resumed attach", nl.sent(), "b1")
		onLoop(t, c, func() {
			if c.viewCalls != 0 || c.owed {
				t.Errorf("after the resume: %d calls out, owed %v", c.viewCalls, c.owed)
			}
		})
		othersTake(f, "b1", 50, 20)
		settle(time.Second)
		if calls := nl.sent(); len(calls) != 0 {
			t.Errorf("another client's take after the resume sent %v", calls)
		}
	})
}

// The same, back as a new client: it requests what nobody owns, as any
// new client does, and takes nothing.
func TestReplyLostNewClientRequests(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys, w1Others)
		f.setPlan(dialStep{}, dialStep{forget: true})
		startLoop(t, c)
		synctest.Wait()
		hold(l, "session.focus_next_window")
		send(t, c, "ctrl+b", "n")
		l.applyHeld()
		settle(time.Second)
		l.drop()
		settle(time.Second)
		nl := f.newest()
		calls := nl.sent()
		if nl.Resumed() || len(calls) != 2 || calls[0] != ask("b1") || !isResize(calls[1], "b1") {
			t.Errorf("the new client (resumed %v) sent %v, want b1 requested and sized", nl.Resumed(), calls)
		}
	})
}

// The view a command made can arrive before its reply: the claim waits
// for the reply, then takes that view.
func TestViewBeforeReply(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, switchKeys, w1Others)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		hold(l, "session.focus_next_window")
		send(t, c, "ctrl+b", "n")
		l.applyHeld()
		settle(time.Second)
		onLoop(t, c, func() {
			if c.win != "w1" {
				t.Errorf("the switch's view isn't in: active %q", c.win)
			}
		})
		if calls := l.sent(); len(calls) != 1 {
			t.Errorf("before the reply sent %v, want only the switch", calls)
		}
		l.answerHeld()
		settle(time.Second)
		checkTakeOf(t, "the reply", l.sent(), "b1")
	})
}

// The reply can arrive before the view: the claim waits for a view at
// the reply's revision.
func TestReplyBeforeView(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys, w1Others)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		f.setHoldEvents(true)
		send(t, c, "ctrl+b", "n")
		settle(time.Second)
		if calls := l.sent(); len(calls) != 1 {
			t.Errorf("before the view sent %v, want only the switch", calls)
		}
		f.setHoldEvents(false)
		settle(time.Second)
		checkTakeOf(t, "the view", l.sent(), "b1")
	})
}

// Every way a goView call ends brings the count of calls out back to
// zero, owing nothing more, and the next typed key still takes: a
// reply, a refusal, the connection lost (resumed or as a new client),
// and the session state replaced while the call was out.
func TestViewCallCountSettles(t *testing.T) {
	for _, how := range []string{"reply", "refusal", "lost resumed", "lost new client", "session replaced"} {
		t.Run(how, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, f, l := loopClient(t, switchKeys, w1Others)
				if how == "lost new client" {
					f.setPlan(dialStep{}, dialStep{forget: true})
				}
				startLoop(t, c)
				synctest.Wait()
				switch how {
				case "refusal":
					l.mu.Lock()
					l.refuse["session.focus_next_window"] = &rex.APIError{Code: "conflict", Message: "no", Status: 409}
					l.mu.Unlock()
				case "lost resumed", "lost new client", "session replaced":
					hold(l, "session.focus_next_window")
				}
				send(t, c, "ctrl+b", "n")
				onLoop(t, c, func() {
					if want := map[bool]int{true: 1, false: 0}[how != "reply" && how != "refusal"]; c.viewCalls != want {
						t.Errorf("%d calls out after the command, want %d", c.viewCalls, want)
					}
				})
				switch how {
				case "lost resumed", "lost new client":
					l.drop()
				case "session replaced":
					onLoop(t, c, func() {
						c.setSession(newSessionState("sess", c.view))
						c.applyView()
					})
					l.releaseHeld()
				}
				settle(time.Second)
				onLoop(t, c, func() {
					if c.viewCalls != 0 || c.owed {
						t.Errorf("%d calls out, owed %v; want none", c.viewCalls, c.owed)
					}
				})
				var visible []string
				onLoop(t, c, func() {
					for _, lp := range c.lay.Panes {
						visible = append(visible, lp.BlockID)
					}
				})
				for _, b := range visible {
					othersTake(f, b, 50, 20)
				}
				settle(time.Second)
				nl := f.newest()
				nl.sent()
				send(t, c, "a")
				if calls := nl.sent(); len(calls) == 0 || calls[0] != take(visible...) {
					t.Errorf("a key after it sent %v, want %v first", calls, take(visible...))
				}
			})
		})
	}
}

// Every registered command marked ViewChanging sends its view-changing
// calls through goView (GoThen, for a command the user ran), and no
// other command sends one at all. A command added later that changes the
// view without goView, or without the mark, fails here.
func TestViewCommandsUseGoView(t *testing.T) {
	// Every method that changes what session.view shows (llms.txt, API
	// revision 24), whether trex sends it today or not. Not here:
	// client.key, which is the pane's input, not a command's call (a Lua
	// binding may still act on it: see use); own_block and disown_block,
	// which claim sends; and methods that change no session's view
	// (session.create, new_block, move, destroy, detach).
	viewMethods := map[string]bool{
		"session.new_window": true, "session.new_split": true, "session.new_layer": true,
		"session.close_window": true, "session.close_layer": true, "block.close": true,
		"session.focus_window": true, "session.focus_next_window": true, "session.focus_previous_window": true,
		"session.focus_block": true, "session.focus_next_pane": true, "session.focus_previous_pane": true,
		"session.focus_direction": true, "focus_history.reverse": true,
		"session.zoom_block": true, "session.resize_pane": true, "session.swap_blocks": true,
		"session.move_block": true, "session.move_window": true, "session.float_block": true,
		"session.detach_block": true, "session.transfer_window": true,
		"session.raise_layer": true, "session.lower_layer": true, "session.resize_layer": true,
		"session.set_layer_state": true, "session.set_window_label": true, "session.set_block_label": true,
		"session.set_label": true, "client.undo_close": true, "client.action": true,
	}
	// Commands whose window change is trex's own, with no call
	// (ownwin.go): marked ViewChanging all the same, they count as
	// reaching it when they change trex's window.
	localView := map[string]bool{
		"select-window": true, "next-window": true, "previous-window": true,
		"last-window": true, "switch-client": true,
	}
	// Arguments that make a command send its call; a command not listed
	// runs bare.
	variants := map[string][]string{
		"select-window":  {"select-window -t 1", "select-window -l", "select-window -T"},
		"select-pane":    {"select-pane -D", "select-pane -t :.+", "select-pane -l"},
		"last-pane":      {"last-pane", "last-pane -Z"},
		"resize-pane":    {"resize-pane -Z", "resize-pane -R"},
		"join-pane":      {"join-pane -s :1"},
		"swap-pane":      {"swap-pane -D"},
		"swap-window":    {"swap-window -t 1"},
		"break-pane":     {"break-pane -W"},
		"move-pane":      {"move-pane -X 1"},
		"rename-window":  {"rename-window x"},
		"rename-session": {"rename-session x"},
		"switch-client":  {"switch-client -t :1"},
	}
	marked := 0
	for _, spec := range commands.Specs() {
		reached := false
		lines := variants[spec.Name]
		if lines == nil {
			lines = []string{spec.Name}
		}
		for _, line := range lines {
			c, rec := testClient(t, "ctrl+b")
			withLast(c) // for last-window, last-pane and -l
			if floatCommands[spec.Name] {
				addFloat(c)
			}
			rec.calls = nil
			before := c.win
			runCmd(c, SrcKey, line)
			if localView[spec.Name] && c.win != before {
				reached = true // a window change, trex's alone (ownwin.go)
			}
			var sent []string
			for _, cl := range rec.calls {
				if viewMethods[cl.Method] {
					sent = append(sent, cl.Method)
				}
			}
			reached = reached || len(sent) > 0
			switch {
			case spec.ViewChanging && !slices.Equal(sent, rec.thenMethods()):
				t.Errorf("%s: sent %v, but not all through goView", line, sent)
			case !spec.ViewChanging && len(sent) != 0:
				t.Errorf("%s: not marked ViewChanging but sent %v", line, sent)
			}
		}
		if spec.ViewChanging {
			marked++
			if !reached {
				t.Errorf("%s: marked ViewChanging but no run sent a view-changing call: add arguments that reach it to variants", spec.Name)
			}
		}
	}
	if marked < 8 {
		t.Errorf("%d commands marked ViewChanging, want at least 8", marked)
	}
}

// A resize lost with the connection is sent again after a resume when
// next due: here for a pane another client took meanwhile, once a key
// takes it back, so it ends at trex's new size, not the size the server
// last heard from trex.
func TestLostResizeResent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		l.mu.Lock()
		l.holdReplies = true
		l.mu.Unlock()
		onLoop(t, c, func() {
			c.w = 50
			c.applyView()
		})
		if calls := l.sent(); len(calls) != 2 {
			t.Fatalf("the wider terminal sent %v, want two resizes", calls)
		}
		l.drop()
		synctest.Wait()
		othersTake(f, "b0", 30, 20) // taken while trex is away
		settle(time.Second)
		nl := f.newest()
		if !nl.Resumed() {
			t.Fatal("not resumed")
		}
		if calls := nl.sent(); len(calls) != 1 || !isResize(calls[0], "b2") {
			t.Errorf("the resumed client sent %v, want b2 sized again", calls)
		}
		send(t, c, "a")
		var want size
		onLoop(t, c, func() {
			for _, lp := range c.lay.Panes {
				if lp.BlockID == "b0" {
					want = size{lp.Rect.W, lp.Rect.H}
				}
			}
		})
		if calls := nl.sent(); len(calls) != 3 || calls[0] != take("b0") || !isResize(calls[1], "b0") {
			t.Errorf("a key sent %v, want b0 taken and sized, then the key", calls)
		}
		if got := f.sizeOf("b0"); got != want {
			t.Errorf("b0 is %v, want trex's %v", got, want)
		}
	})
}

// setErr makes l's Calls of method fail with err, or succeed with nil.
func setErr(l *fakeLink, method string, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err == nil {
		delete(l.errs, method)
	} else {
		l.errs[method] = err
	}
}

var errViewTimeout = errors.New("session.view: context deadline exceeded")

// A session.view that fails is tried again, after viewRetryMin, so the
// claim a window switch owes fires at the view it made.
func TestViewFetchRetried(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, switchKeys, w1Others)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		setErr(l, "session.view", errViewTimeout)
		send(t, c, "ctrl+b", "n")
		settle(viewRetryMin / 2)
		if calls := l.sent(); len(calls) != 1 {
			t.Errorf("with the view's fetch failed sent %v, want only the switch", calls)
		}
		setErr(l, "session.view", nil)
		settle(viewRetryMin)
		checkTakeOf(t, "the retried fetch", l.sent(), "b1")
	})
}

// When the view a command made never comes (every fetch fails, retries
// included), its claim is dropped after owedTimeout: a later view change
// from another client claims nothing, nor does a later resumed
// reconnect.
func TestOwedDroppedWhenViewNeverComes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys, w1Others)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		setErr(l, "session.view", errViewTimeout)
		send(t, c, "ctrl+b", "n")
		settle(owedTimeout)
		if n := slices.Index(l.requested(), "session.view"); n < 0 || len(l.requested())-n != 1+viewRetries {
			t.Errorf("requests %v, want the fetch and %d retries", l.requested(), viewRetries)
		}
		setErr(l, "session.view", nil)
		f.touch()
		settle(time.Second)
		if calls := l.sent(); len(calls) != 1 {
			t.Errorf("a later view change sent %v, want only the switch from before", calls)
		}
		l.drop()
		settle(time.Second)
		nl := f.newest()
		if calls := nl.sent(); !nl.Resumed() || len(calls) != 0 {
			t.Errorf("the resumed client (resumed %v) sent %v, want nothing", nl.Resumed(), calls)
		}
	})
}

// Calls a server never answers on a live connection are written off after
// viewCallTimeout, so a later command claims again; the written-off
// call's late reply then counts for nothing.
func TestViewCallsWrittenOff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys, w1Others)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		hold(l, "session.focus_next_window")
		send(t, c, "ctrl+b", "n")
		settle(viewCallTimeout)
		send(t, c, "ctrl+b", "z") // on w1, which the first switch showed
		settle(time.Second)
		calls := l.sent()
		if len(calls) != 4 || calls[1].Method != "session.zoom_block" || calls[2] != take("b1") {
			t.Errorf("a command after the write-off sent %v, want the switches, then b1 taken and sized", calls)
		}
		othersTake(f, "b0", 50, 20)
		l.releaseHeld() // the late reply switches to w0, owing nothing
		settle(time.Second)
		if calls := l.sent(); len(calls) != 0 {
			t.Errorf("the written-off call's late reply sent %v", calls)
		}
	})
}

// A command the server refuses owes no claim, so nothing is taken, though
// a pane shown is another client's.
func TestRefusedCommandTakesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys, w1Others)
		startLoop(t, c)
		synctest.Wait()
		othersTake(f, "b2", 50, 20)
		settle(time.Second)
		l.sent()
		l.mu.Lock()
		l.refuse["session.focus_next_window"] = &rex.APIError{Code: "conflict", Message: "no", Status: 409}
		l.mu.Unlock()
		send(t, c, "ctrl+b", "n")
		settle(time.Second)
		if calls := l.sent(); len(calls) != 1 {
			t.Errorf("a refused switch sent %v, want only the switch", calls)
		}
	})
}

// A reply to a call made on the old connection, whose post runs after
// the resume and after a new command, doesn't count for the new command:
// the new one's claim still waits for its own reply, and then fires.
func TestOldReplyAfterReattachIgnored(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys, w1Others)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		hold(l, "session.focus_next_window")
		send(t, c, "ctrl+b", "n")
		l.mu.Lock()
		old := l.held[0]
		l.held = nil // answered by the test, below, as if it raced the drop
		l.mu.Unlock()
		l.drop()
		settle(time.Second)
		nl := f.newest()
		if !nl.Resumed() {
			t.Fatal("not resumed")
		}
		// The resumed attach claimed w1, which the first switch showed;
		// another client takes b1 back.
		othersTake(f, "b1", 50, 20)
		settle(time.Second)
		nl.sent()
		hold(nl, "session.zoom_block")
		send(t, c, "ctrl+b", "z") // on w1
		old.then(json.RawMessage(`{"revision":1000}`), nil)
		synctest.Wait()
		onLoop(t, c, func() {
			if c.viewCalls != 1 {
				t.Errorf("%d calls out after the old reply, want the new command's 1", c.viewCalls)
			}
		})
		nl.releaseHeld()
		settle(time.Second)
		// (b1 has trex's size kept from the resumed attach's claim: the take
		// applies it, so no resize need follow.)
		if calls := nl.sent(); len(calls) < 2 || calls[0].Method != "session.zoom_block" || calls[1] != take("b1") {
			t.Errorf("the new command sent %v, want the zoom, then b1 taken", calls)
		}
	})
}

// A reply that names no revision shows the call's effect is in, so trex
// claims at the view a fetch sent after the reply brings. A fetch already
// out when the reply came doesn't count: its view may predate the effect
// (here it shows w0, with another client's pane, which mustn't be taken).
func TestNoRevisionClaimsFetchedView(t *testing.T) {
	for _, inFlight := range []bool{false, true} {
		t.Run(map[bool]string{false: "plain", true: "fetch in flight"}[inFlight], func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, f, l := loopClient(t, switchKeys, w1Others)
				startLoop(t, c)
				synctest.Wait()
				othersTake(f, "b2", 50, 20)
				settle(time.Second)
				l.sent()
				l.mu.Lock()
				l.noRevision["session.focus_next_window"] = true
				l.mu.Unlock()
				if !inFlight {
					send(t, c, "ctrl+b", "n")
					settle(time.Second)
					calls := l.sent()
					if len(calls) != 3 || calls[1] != take("b1") || !isResize(calls[2], "b1") {
						t.Errorf("sent %v, want the switch, then b1 taken and sized", calls)
					}
					return
				}
				hold(l, "session.focus_next_window")
				send(t, c, "ctrl+b", "n")
				l.mu.Lock()
				l.gateView = true
				l.mu.Unlock()
				f.touch() // its fetch is out, with the view from before the switch
				synctest.Wait()
				f.setHoldEvents(true)
				l.releaseHeld() // the switch, answered with no revision: trex fetches again
				synctest.Wait()
				l.mu.Lock()
				gates := l.viewGates
				l.gateView = false
				l.mu.Unlock()
				if len(gates) != 2 {
					t.Fatalf("%d fetches out, want the one from before the reply and one after", len(gates))
				}
				close(gates[0])
				settle(time.Second)
				if calls := l.sent(); len(calls) != 1 {
					t.Errorf("the fetch from before the reply sent %v, want only the switch", calls)
				}
				close(gates[1])
				settle(time.Second)
				checkTakeOf(t, "the fetch after the reply", l.sent(), "b1")
			})
		})
	}
}

// refusedLater runs "test-switch-next ; rename-window x": the switch is
// answered at once and its view (w1, another client's pane) arrives;
// rename-window is held, then refused after delay, with an unrelated view
// change just before (which consults the debt while the call is out). It
// returns what trex sent.
func refusedLater(t *testing.T, delay time.Duration) []call {
	var out []call
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys, w1Others)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		hold(l, "session.set_window_label")
		onLoop(t, c, func() {
			if err := runCmd(c, SrcKey, "test-switch-next ; rename-window x"); err != nil {
				t.Errorf("run: %v", err)
			}
		})
		settle(delay)
		f.touch()
		settle(time.Second)
		onLoop(t, c, func() {
			if c.win != "w1" {
				t.Errorf("active %q, want w1", c.win)
			}
		})
		l.mu.Lock()
		if len(l.held) != 1 {
			l.mu.Unlock()
			t.Fatalf("held %d", len(l.held))
		}
		tc := l.held[0]
		l.held = nil
		l.mu.Unlock()
		apiErr := &rex.APIError{Code: "not_found", Message: "gone", Status: 404}
		l.asyncErrs <- &rex.CallError{Method: tc.method, Err: apiErr}
		tc.then(nil, apiErr)
		settle(time.Second)
		out = l.sent()
	})
	return out
}

// A claim whose view has come waits for the command's other calls, and
// isn't dropped while one is out, however long: when the last is
// refused, quickly or after owedTimeout, the view the first made is
// taken.
func TestRefusedLaterCallStillTakes(t *testing.T) {
	for _, delay := range []time.Duration{time.Second, owedTimeout + 10*time.Second} {
		t.Run(delay.String(), func(t *testing.T) {
			if calls := refusedLater(t, delay); len(calls) < 3 || calls[2] != take("b1") {
				t.Errorf("refusal after %v: sent %v, want b1 taken after the two calls", delay, calls)
			}
		})
	}
}

// The debt's clock runs from the command's last answer: with the view
// fetch failing meanwhile, a view that comes 70s after the first answer
// but 20s after the last is still claimed. The two switches are two
// presses of prefix n, two single-command lists that don't wait for
// each other: a `;` list would wait for the first command's view
// before sending the second (waitView), which never comes here.
func TestOwedClockFromLastAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys, w1Others, withWindow("w2", "b9", "rex-app"))
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		setErr(l, "session.view", errViewTimeout)
		hold(l, "session.focus_next_window")
		send(t, c, "ctrl+b", "n", "ctrl+b", "n")
		l.releaseOne()
		settle(50 * time.Second)
		l.releaseOne()
		settle(20 * time.Second)
		setErr(l, "session.view", nil)
		f.touch()
		settle(time.Second)
		calls := l.sent()
		if len(calls) != 4 || calls[2] != take("b9") {
			t.Errorf("sent %v, want two switches, then b9 taken and sized", calls)
		}
	})
}

// A written-off call's late reply, arriving while a new call is out,
// doesn't use up the new call's count, nor claim at its own view.
func TestWrittenOffReplyWhileNewOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t, switchKeys, w1Others)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		hold(l, "session.focus_next_window")
		hold(l, "session.focus_previous_window")
		send(t, c, "ctrl+b", "n")
		settle(viewCallTimeout)
		send(t, c, "ctrl+b", "p")
		settle(time.Second)
		l.sent()
		l.releaseOne() // the written-off next-window, late: switches to w1
		settle(time.Second)
		if calls := l.sent(); len(calls) != 0 {
			t.Errorf("the written-off call's late reply, with another out, sent %v, want nothing", calls)
		}
		onLoop(t, c, func() {
			if c.viewCalls != 1 {
				t.Errorf("%d calls out, want previous-window's 1", c.viewCalls)
			}
		})
	})
}

// A retry pending at a resumed reconnect is stopped and the retry state
// reset: nothing fires on the new connection, and a later failed fetch
// is retried as usual.
func TestRetryStoppedAtReattach(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys, w1Others)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		setErr(l, "session.view", errViewTimeout)
		f.touch()
		settle(viewRetryMin / 4)
		l.drop()
		settle(viewRetryMin / 4)
		nl := f.newest()
		if !nl.Resumed() {
			t.Fatal("not resumed")
		}
		before := len(nl.requested())
		settle(10 * viewRetryMin)
		if r := nl.requested()[before:]; len(r) != 0 {
			t.Errorf("after reattach requested %v, want nothing", r)
		}
		onLoop(t, c, func() {
			if c.viewRetry != nil || c.viewFails != 0 {
				t.Errorf("retry %v, fails %d after reattach", c.viewRetry, c.viewFails)
			}
		})
		setErr(nl, "session.view", errViewTimeout)
		before = len(nl.requested())
		f.touch()
		settle(viewRetryMin + viewRetryMin/2)
		if r := nl.requested()[before:]; len(r) != 2 {
			t.Errorf("a later failed fetch: requested %v, want it and its retry", r)
		}
	})
}

// countViews counts the session.view requests l has made since n.
func countViews(l *fakeLink, n int) int {
	k := 0
	for _, m := range l.requested()[n:] {
		if m == "session.view" {
			k++
		}
	}
	return k
}

// After a fetch's retries are spent, a new view change gets them all
// again: its failed fetch is retried.
func TestNewChangeResetsRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t, switchKeys, w1Others)
		startLoop(t, c)
		synctest.Wait()
		setErr(l, "session.view", errViewTimeout)
		n := len(l.requested())
		f.touch()
		settle(time.Minute)
		if k := countViews(l, n); k != 1+viewRetries {
			t.Errorf("%d fetches for the first change, want 1 and %d retries", k, viewRetries)
		}
		n = len(l.requested())
		f.touch()
		settle(viewRetryMin + viewRetryMin/2)
		if k := countViews(l, n); k != 2 {
			t.Errorf("%d fetches for a later change, want it and its first retry", k)
		}
	})
}

// A view change while a retry is pending has its fetch go out at once,
// without starting a second chain of retries: if it fails too, one retry
// follows, not two; once a fetch succeeds, the pending retry is stopped.
func TestOneRetryChain(t *testing.T) {
	for _, secondFails := range []bool{false, true} {
		t.Run(map[bool]string{false: "newer fetch succeeds", true: "newer fetch fails"}[secondFails], func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, f, l := loopClient(t, switchKeys, w1Others)
				startLoop(t, c)
				synctest.Wait()
				l.sent()
				setErr(l, "session.view", errViewTimeout)
				f.touch()
				settle(viewRetryMin / 4)
				if !secondFails {
					setErr(l, "session.view", nil)
				}
				n0 := len(l.requested())
				f.touch()
				synctest.Wait()
				if k := countViews(l, n0); k != 1 {
					t.Errorf("the newer change made %d fetches at once, want 1", k)
				}
				n1 := len(l.requested())
				settle(viewRetryMin)
				want := 0
				if secondFails {
					want = 1 // the one chain's retry
				}
				if k := countViews(l, n1); k != want {
					t.Errorf("%d fetches in the next %v, want %d", k, viewRetryMin, want)
				}
				if !secondFails {
					onLoop(t, c, func() {
						if c.view.Revision != f.revision() {
							t.Errorf("view %d, server %d", c.view.Revision, f.revision())
						}
					})
				}
			})
		})
	}
}

// floatCommands act on a floating pane: TestViewCommandsUseGoView runs
// them with one focused (addFloat).
var floatCommands = map[string]bool{"move-pane": true, "minimize-pane": true, "resize-pane": true}

// addFloat adds a floating layer holding b9 to window w0 and focuses it.
func addFloat(c *Client) {
	w := &c.view.Windows[0]
	w.Layers = append(w.Layers, rex.Layer{LayerID: "layer:f", Kind: "floating", Bounds: [4]float64{0.1, 0.1, 0.5, 0.5},
		Layout: &rex.Node{BlockID: "b9"}, Blocks: []rex.Block{{BlockID: "b9", Owner: "me"}}})
	w.FocusedBlockID = "b9"
	c.panes["b9"] = &paneState{}
	c.applyView()
}
