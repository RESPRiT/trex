package client

import (
	"encoding/json"
	"errors"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/keys"
	"github.com/RESPRiT/trex/internal/rex"
)

// Test-only commands.
var (
	lastResume func()
	seen       []*Ctx
)

func init() {
	commands.Register(command.Spec{Name: "test-suspend"}, func(x *Ctx, _ *command.Args) error {
		lastResume = x.Suspend()
		return nil
	})
	commands.Register(command.Spec{Name: "test-record"}, func(x *Ctx, _ *command.Args) error {
		seen = append(seen, x)
		return nil
	})
	commands.Register(command.Spec{Name: "test-fail"}, func(*Ctx, *command.Args) error {
		return errors.New("failed")
	})
	// Runs a list of its own on the same Ctx, as a prompt or if-shell would.
	commands.Register(command.Spec{Name: "test-sublist", MinArgs: 1, MaxArgs: 1}, func(x *Ctx, a *command.Args) error {
		l, err := commands.Parse(a.Positional[0])
		if err != nil {
			return err
		}
		return x.c.runList(x, l)
	})
	// Suspends twice in one command.
	commands.Register(command.Spec{Name: "test-suspend2"}, func(x *Ctx, _ *command.Args) error {
		first := x.Suspend()
		lastResume = x.Suspend()
		spareResume = first
		return nil
	})
}

var spareResume func()

func TestCtxTargets(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	x := c.newCtx(SrcPrompt)
	spec := &command.Spec{Name: "t", Flags: "t:s:"}
	none, _ := spec.Parse(nil)
	one, _ := spec.Parse([]string{"-t", "1"})
	src, _ := spec.Parse([]string{"-s", ":1", "-t", "0"})

	if b, err := x.Pane(none); err != nil || b != "b0" {
		t.Errorf("Pane() = %q, %v", b, err)
	}
	// Bare 1 is pane 1 of the current window, w0: b0 | b2.
	if b, err := x.Pane(one); err != nil || b != "b2" {
		t.Errorf("Pane(-t 1) = %q, %v", b, err)
	}
	if w, err := x.Window(none); err != nil || w.WindowID != "w0" {
		t.Errorf("Window() = %v, %v", w, err)
	}
	if w, err := x.Window(one); err != nil || w.WindowID != "w1" {
		t.Errorf("Window(-t 1) = %v, %v", w, err)
	}
	// Another flag, and its absence.
	if b, err := x.PaneArg(src, 's'); err != nil || b != "b1" {
		t.Errorf("PaneArg(-s :1) = %q, %v", b, err)
	}
	if w, err := x.WindowArg(src, 's'); err != nil || w.WindowID != "w1" {
		t.Errorf("WindowArg(-s :1) = %v, %v", w, err)
	}
	if b, err := x.PaneArg(one, 's'); err != nil || b != "b0" {
		t.Errorf("PaneArg(no -s) = %q, %v", b, err)
	}
	if w, err := x.WindowArg(one, 's'); err != nil || w.WindowID != "w0" {
		t.Errorf("WindowArg(no -s) = %v, %v", w, err)
	}
	setWin(c, "")
	if b, err := x.Pane(nil); err != nil || b != "" {
		t.Errorf("Pane() with no window = %q, %v", b, err)
	}
	if w, err := x.Window(nil); err != nil || w != nil {
		t.Errorf("Window() with no window = %v, %v", w, err)
	}
	if b, err := x.Pane(one); err != nil || b != "b1" {
		t.Errorf("Pane(-t 1) with no window = %q, %v", b, err)
	}
}

// With a pane (withPane), the Ctx's window is the pane's, not the active
// one, and relative targets count from it; once the pane has left the
// view, Window and relative targets fail, absolute ones still work.
func TestCtxPaneTargets(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	x := c.newCtx(SrcPrompt, withPane("b2")) // in w0, which is active; b0 is focused
	spec := &command.Spec{Name: "t", Flags: "t:"}
	arg := func(target string) *command.Args {
		a, err := spec.Parse([]string{"-t", target})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	check := func(what string, target string, wantWin, wantPane string) {
		t.Helper()
		a := arg(target)
		if target == "-" {
			a = nil
		}
		w, err := x.Window(a)
		if got := winOrErr(w, err); got != wantWin {
			t.Errorf("%s: Window(%q) = %q, want %q", what, target, got, wantWin)
		}
		b, err := x.Pane(a)
		got := b
		if err != nil {
			got = err.Error()
		}
		if got != wantPane {
			t.Errorf("%s: Pane(%q) = %q, want %q", what, target, got, wantPane)
		}
	}
	check("pane in the active window", "-", "w0", "b2")
	check("pane in the active window", "", "w0", "b2")
	check("pane in the active window", ".+", "can't find window: .+", "b0")

	setWin(c, "w1") // trex's window changed since
	check("after a switch", "-", "w0", "b2")
	check("after a switch", "+", "w1", "b0")
	check("after a switch", ":", "w0", "b2")
	check("after a switch", "1", "w1", "b2")

	c.view.Windows[0].Layers[0].Layout = &rex.Node{BlockID: "b0"}
	c.view.Windows[0].Layers[0].Blocks = c.view.Windows[0].Layers[0].Blocks[:1]
	check("pane gone", "-", "the pane this was for has closed", "the pane this was for has closed")
	check("pane gone", "+", "the pane this was for has closed", "the pane this was for has closed")
	check("pane gone", "", "the pane this was for has closed", "the pane this was for has closed")
	check("pane gone", ":", "the pane this was for has closed", "the pane this was for has closed")
	check("pane gone", ":.+", "can't find window: .+", "the pane this was for has closed")
	check("pane gone", ".", "can't find window: .", "the pane this was for has closed")
	check("pane gone", "-1", "the pane this was for has closed", "the pane this was for has closed")
	check("pane gone", "logs", "can't find window: logs", "can't find pane: logs")
	check("pane gone", "zsh", "w1", "b1")
	check("pane gone", ":1.0", "can't find window: 1.0", "b1")
	check("pane gone", "1", "w1", "the pane this was for has closed") // pane 1 of the closed pane's window, not window 1
	check("pane gone", "0", "w0", "the pane this was for has closed")
	check("pane gone", "12", "can't find window: 12", "the pane this was for has closed")
	check("pane gone", ":1", "w1", "b1")
	check("pane gone", "1.0", "can't find window: 1.0", "b1")
	check("pane gone", "^", "w0", "b0")
	check("pane gone", "!", "can't find window: !", "the pane this was for has closed")
	check("pane gone", "{last}", "can't find window: !", "the pane this was for has closed")
	check("pane gone", "{next}", "the pane this was for has closed", "the pane this was for has closed")
	check("pane gone", "0.0", "can't find window: 0.0", "b0")
}

func TestBindingCtx(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	mustBind(t, c, "prefix", "alt+left", "test-record")
	seen = nil
	ev := key("alt+left")
	press(c, "ctrl+b")
	c.handleKey(ev)
	if len(seen) != 1 {
		t.Fatalf("ran %d times", len(seen))
	}
	if x := seen[0]; x.Src != SrcKey || x.Key != "M-Left" || x.Event != uv.KeyPressEvent(ev) || x.c != c || x.onErr == nil {
		t.Errorf("ctx %+v", x)
	}
}

// A list stops at its first error: one before the list waits for a
// view (waitView) is returned, and one after it is shown, as an error
// from a key's list is.
func TestRunListStops(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	err := runCmd(c, SrcConfig, "test-fail; test-next-window")
	if err == nil || err.Error() != "failed" {
		t.Errorf("error %v", err)
	}
	checkCalls(t, "stop at error", rec.calls)

	err = runCmd(c, SrcConfig, "test-next-window; test-fail; test-previous-window")
	pump(c)
	if err != nil || c.message != "failed" {
		t.Errorf("after a wait: error %v, message %q", err, c.message)
	}
	checkCalls(t, "stop at error after a wait", rec.calls, call{"session.focus_next_window", `{"session_id":"sess","wrap":true}`})

	// The key path reports the error.
	c.message = ""
	mustBind(t, c, "prefix", "f1", "test-fail")
	press(c, "C-b", "F1")
	if c.message != "failed" {
		t.Errorf("message %q", c.message)
	}

	rec.calls = nil
	if err := runCmd(c, SrcConfig, "detach-client; test-next-window"); err != nil {
		t.Fatal(err)
	}
	if c.quit != errDetached || len(rec.calls) != 0 {
		t.Errorf("after detach: quit %v, calls %v", c.quit, rec.calls)
	}
}

func TestSuspend(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	x := c.newCtx(SrcPrompt)
	l, _ := commands.Parse("test-next-window; test-suspend; test-previous-window; test-suspend; new-window")
	if err := c.runList(x, l); err != nil {
		t.Fatal(err)
	}
	pump(c) // test-next-window's view (waitView)
	checkCalls(t, "before resume", rec.calls, call{"session.focus_next_window", `{"session_id":"sess","wrap":true}`})

	// resume runs the rest on the loop, up to the next suspension.
	resume := lastResume
	resume()
	if len(rec.calls) != 1 {
		t.Fatal("resume ran the rest synchronously")
	}
	pump(c)
	checkCalls(t, "after resume", rec.calls,
		call{"session.focus_next_window", `{"session_id":"sess","wrap":true}`},
		call{"session.focus_previous_window", `{"session_id":"sess","wrap":true}`})

	// Only the first call of a resume counts.
	resume()
	pump(c)
	if len(rec.calls) != 2 {
		t.Errorf("a second resume ran again: %v", rec.calls)
	}
	lastResume()
	pump(c)
	pump(c) // test-previous-window's view (waitView)
	if len(rec.calls) != 3 || rec.calls[2].Method != "session.new_window" {
		t.Errorf("after second resume: %v", rec.calls)
	}

	// An error in the resumed rest goes to the source's reporter.
	var reported error
	x = c.newCtx(SrcKey)
	x.onErr = func(err error) { reported = err }
	l, _ = commands.Parse("test-suspend; test-fail")
	c.runList(x, l)
	lastResume()
	pump(c)
	if reported == nil || reported.Error() != "failed" {
		t.Errorf("reported %v", reported)
	}

	// After the session state is replaced, the rest is dropped.
	rec.calls = nil
	l, _ = commands.Parse("test-suspend; test-next-window")
	c.runList(c.newCtx(SrcPrompt), l)
	c.setSession(newSessionState("sess", testView()))
	lastResume()
	pump(c)
	checkCalls(t, "after session replaced", rec.calls)

	// After quit, resume does nothing, even if its closure runs.
	c.runList(c.newCtx(SrcPrompt), l)
	c.quit = errDetached
	lastResume()
	c.postMu.Lock()
	fns := c.posted
	c.posted = nil
	c.postMu.Unlock()
	for _, fn := range fns {
		fn()
	}
	checkCalls(t, "after quit", rec.calls)
}

// send-prefix compares the event's canonical name and resends the event
// itself: ctrl+и on a Russian layout is C-b, but reaches the pane as и.
func TestSendPrefixResendsEvent(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	ev := uv.Key{Code: 'и', BaseCode: 'b', Mod: uv.ModCtrl}
	if keys.Name(ev) != "C-b" {
		t.Fatalf("Name = %q", keys.Name(ev))
	}
	c.handleKey(ev)
	c.handleKey(ev)
	tr, _ := keys.Translate(ev, "press")
	b, _ := json.Marshal(map[string]any{"session_id": "sess", "key": tr})
	if string(b) == keyJSON(t, "C-b") {
		t.Fatal("test can't tell the event from the parsed prefix")
	}
	checkCalls(t, "resend", rec.calls, call{"client.key", string(b)})
}

// Errors from a resumed list go to the status line by default.
func TestResumeErrorFlashes(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	l, _ := commands.Parse("test-suspend; test-fail")
	c.runList(c.newCtx(SrcConfig), l)
	lastResume()
	pump(c)
	if c.message != "failed" {
		t.Errorf("message %q", c.message)
	}
}

// A command that runs a list on its own Ctx: each list keeps its own
// remainder, and the outer one carries on.
func TestSuspendInSubList(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	l, _ := commands.Parse(`test-sublist "test-next-window; test-suspend; new-window"; test-previous-window`)
	if err := c.runList(c.newCtx(SrcPrompt), l); err != nil {
		t.Fatal(err)
	}
	pump(c) // test-next-window's view (waitView)
	checkCalls(t, "before resume", rec.calls,
		call{"session.focus_next_window", `{"session_id":"sess","wrap":true}`},
		call{"session.focus_previous_window", `{"session_id":"sess","wrap":true}`})
	lastResume()
	pump(c)
	if len(rec.calls) != 3 || rec.calls[2].Method != "session.new_window" {
		t.Errorf("after resume: %v", rec.calls)
	}
}

// The prompt case: a list suspends while the user types, another list runs
// on the same Ctx when they accept, then the first resumes.
func TestListWhileSuspended(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	x := c.newCtx(SrcKey)
	l, _ := commands.Parse("test-suspend; test-previous-window")
	c.runList(x, l)
	resume := lastResume
	accepted, _ := commands.Parse("test-next-window; new-window")
	if err := c.runList(x, accepted); err != nil {
		t.Fatal(err)
	}
	pump(c) // test-next-window's view (waitView)
	checkCalls(t, "accepted", rec.calls,
		call{"session.focus_next_window", `{"session_id":"sess","wrap":true}`},
		call{"session.new_window", `{"layout":` + shellJSON + `,"session_id":"sess"}`})
	resume()
	pump(c)
	if len(rec.calls) != 3 || rec.calls[2].Method != "session.focus_previous_window" {
		t.Errorf("after resume: %v", rec.calls)
	}
}

// Suspending twice in one command gives one resume: the spare doesn't
// resume a later suspension of the same list.
func TestSuspendTwice(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	l, _ := commands.Parse("test-suspend2; test-next-window; test-suspend; new-window")
	c.runList(c.newCtx(SrcPrompt), l)
	spare, first := spareResume, lastResume
	first()
	pump(c)
	checkCalls(t, "first resume", rec.calls, call{"session.focus_next_window", `{"session_id":"sess","wrap":true}`})
	later := lastResume
	spare()
	pump(c)
	checkCalls(t, "spare resume", rec.calls, call{"session.focus_next_window", `{"session_id":"sess","wrap":true}`})
	later()
	pump(c)
	if len(rec.calls) != 2 || rec.calls[1].Method != "session.new_window" {
		t.Errorf("after the later resume: %v", rec.calls)
	}

	// Outside a list, Suspend's resume does nothing.
	c.newCtx(SrcPrompt).Suspend()()
	pump(c)
	if len(rec.calls) != 2 {
		t.Errorf("calls %v", rec.calls)
	}
}

// Ctx.Event can be any event (mouse bindings will set one); send-prefix
// resends only a key press, and only the prefix.
func TestSendPrefixEventTypes(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	l, _ := commands.Parse("send-prefix")
	for _, ev := range []uv.Event{uv.PasteEvent{Content: "x"}, uv.KeyPressEvent(key("a")), nil} {
		rec.calls = nil
		x := c.newCtx(SrcKey)
		x.Event = ev
		if err := c.runList(x, l); err != nil {
			t.Fatal(err)
		}
		checkCalls(t, "send-prefix", rec.calls, call{"client.key", keyJSON(t, "C-b")})
	}
}
