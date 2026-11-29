package client

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/RESPRiT/trex/internal/rex"
)

// Tests of confirm-before, kill-window, kill-session, their bindings
// (prefix x, prefix &), and the client leaving an emptied session
// (features.md #20).

// confirmed opens confirm-before (flags and command as in line) with
// test-prompt-record after it in the list, answers with keys (each
// typed as text: Y is Y), and returns what ran, joined by |.
func confirmed(t *testing.T, line string, keys ...string) string {
	t.Helper()
	c := promptClient(t)
	openPrompt(t, c, line+" ; test-prompt-record after")
	if len(promptRecord) != 0 {
		t.Fatalf("%s: ran before the answer: %q", line, promptRecord)
	}
	for _, k := range keys {
		if len(k) == 1 {
			typeText(c, k)
		} else {
			press(c, k)
		}
	}
	pump(c)
	if c.overlay != nil {
		t.Errorf("%s %v: overlay still open", line, keys)
	}
	return strings.Join(promptRecord, "|")
}

// The confirm key, y or -c's, exactly (Y doesn't, as in tmux 3.4), runs
// the command, then the rest of the list; any other key (n, Escape,
// Enter without -y, another letter, C-c) runs only the rest, silently.
func TestConfirmBeforeKeys(t *testing.T) {
	yes := "yes|after"
	for _, tc := range []struct {
		line string
		keys []string
		want string
	}{
		{"confirm-before 'test-prompt-record yes'", []string{"y"}, yes},
		{"confirm 'test-prompt-record yes'", []string{"y"}, yes},
		{"confirm-before 'test-prompt-record yes'", []string{"Y"}, "after"},
		{"confirm-before 'test-prompt-record yes'", []string{"n"}, "after"},
		{"confirm-before 'test-prompt-record yes'", []string{"Escape"}, "after"},
		{"confirm-before 'test-prompt-record yes'", []string{"Enter"}, "after"},
		{"confirm-before 'test-prompt-record yes'", []string{"q"}, "after"},
		{"confirm-before 'test-prompt-record yes'", []string{"C-c"}, "after"},
		{"confirm-before -y 'test-prompt-record yes'", []string{"Enter"}, yes},
		{"confirm-before -y 'test-prompt-record yes'", []string{"y"}, yes},
		{"confirm-before -y 'test-prompt-record yes'", []string{"n"}, "after"},
		{"confirm-before -c z 'test-prompt-record yes'", []string{"z"}, yes},
		{"confirm-before -c z 'test-prompt-record yes'", []string{"y"}, "after"},
		{"confirm-before -c Z 'test-prompt-record yes'", []string{"z"}, "after"},
		{"confirm-before -c ' ' 'test-prompt-record yes'", []string{"Space"}, yes},
		{"confirm-before 'test-prompt-record one ; test-prompt-record two'", []string{"y"}, "one|two|after"},
	} {
		if got := confirmed(t, tc.line, tc.keys...); got != tc.want {
			t.Errorf("%s %v: ran %q, want %q", tc.line, tc.keys, got, tc.want)
		}
	}
	// -b: the rest runs at once; the command once confirmed.
	c := promptClient(t)
	openPrompt(t, c, "confirm-before -b 'test-prompt-record yes' ; test-prompt-record after")
	if got := strings.Join(promptRecord, "|"); got != "after" {
		t.Errorf("-b: ran %q before the answer", got)
	}
	typeText(c, "y")
	pump(c)
	if got := strings.Join(promptRecord, "|"); got != "after|yes" {
		t.Errorf("-b: ran %q", got)
	}
}

// The prompt is tmux's: "Confirm 'NAME'? (y/n) ", NAME the first
// command's full name, the confirm key in place of y; or -p's, its
// formats expanded for the pane.
func TestConfirmBeforePrompt(t *testing.T) {
	for _, tc := range []struct{ line, want string }{
		{"confirm-before kill-window", "Confirm 'kill-window'? (y/n) "},
		{"confirm-before killw", "Confirm 'kill-window'? (y/n) "},
		{"confirm-before 'killp ; new-window'", "Confirm 'kill-pane'? (y/n) "},
		{"confirm-before -c z kill-window", "Confirm 'kill-window'? (z/n) "},
		{`confirm-before -p "kill-window #W? (y/n)" kill-window`, "kill-window one? (y/n) "},
		{`confirm-before -p "kill-pane #P? (y/n)" kill-pane`, "kill-pane 0? (y/n) "},
		{`confirm-before -p "a,b #S:#I ##" kill-pane`, "a,b work:0 # "},
	} {
		c := promptClient(t)
		p := openPrompt(t, c, tc.line)
		if len(p.opts.Fields) != 1 || p.opts.Fields[0].Label != tc.want || !p.opts.Single || p.opts.Type != "" {
			t.Errorf("%s: fields %+v, single %v, type %q", tc.line, p.opts.Fields, p.opts.Single, p.opts.Type)
		}
	}
	// For the focused pane: the second in w0 is 1.
	c := promptClient(t)
	c.view.Windows[0].FocusedBlockID = "b2"
	if p := openPrompt(t, c, `confirm-before -p "kill-pane #P?" kill-pane`); p.opts.Fields[0].Label != "kill-pane 1? " {
		t.Errorf("b2: %q", p.opts.Fields[0].Label)
	}
}

// A command that can't run, a bad confirm key or no command is refused
// when parsed, so a binding holding one is refused when bound (tmux
// finds out when the key is answered).
func TestConfirmBeforeRefused(t *testing.T) {
	for line, want := range map[string]string{
		"bind X confirm-before nosuch":                    "confirm-before: unknown command: nosuch",
		"bind X confirm-before 'kill-window -a'":          "confirm-before: command kill-window: unknown flag -a (usage: kill-window [-t target-window])",
		"bind X confirm-before 'if-shell true kill-pane'": errIfShellNoF.Error(),
		"bind X confirm-before ''":                        "confirm-before: no command",
		"bind X confirm-before -c ab kill-pane":           "invalid confirm key",
		"bind X confirm-before -c '' kill-pane":           "invalid confirm key",
		"bind X confirm-before -c '\x7f' kill-pane":       "invalid confirm key",
		"bind X confirm-before -c 'é' kill-pane":          "invalid confirm key",
	} {
		c, _ := testClient(t, "ctrl+b")
		if err := runCmd(c, SrcPrompt, line); err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %q", line, err, want)
		}
		if c.binding("prefix", "X") != nil {
			t.Errorf("%s: bound", line)
		}
	}
}

// An answer to command-prompt substituted into confirm-before's command
// reaches kill-window as one argument, exactly: confirmed, it closes the
// one window it names, or nothing, and adds no command.
func TestConfirmBeforeInjection(t *testing.T) {
	for _, tc := range []struct {
		answer string
		want   []string // the windows closed
	}{
		{"1", []string{"w1"}},
		{":=0", []string{"w0"}},
		{`1' ; kill-session ; '`, nil},
		{`1" ; kill-window -t 0 ; "`, nil},
		{`1 ; kill-window -t 0`, nil},
		{`1}; kill-window -t 0; {`, nil},
		{`$(kill-window) ~ $HOME`, nil},
		{"-a", nil},
	} {
		c, rec := testClient(t, "ctrl+b")
		openPrompt(t, c, `command-prompt "confirm-before 'kill-window -t %%'"`)
		typeText(c, tc.answer)
		press(c, "Enter")
		pump(c)
		if _, ok := c.overlay.(*Prompt); !ok {
			t.Fatalf("%q: no confirmation (overlay %v, message %q)", tc.answer, c.overlay, c.message)
		}
		typeText(c, "y")
		pump(c)
		var closed []string
		for _, cl := range rec.calls {
			switch cl.Method {
			case "session.close_window":
				closed = append(closed, viewCallsOf([]call{cl})[0][len("session.close_window "):])
			default:
				t.Errorf("%q: sent %v", tc.answer, cl)
			}
		}
		if strings.Join(closed, ",") != strings.Join(tc.want, ",") {
			t.Errorf("%q: closed %v, want %v", tc.answer, closed, tc.want)
		}
		if got := rec.requested(); len(got) != 0 {
			t.Errorf("%q: requested %v", tc.answer, got)
		}
	}
}

// kill-window closes the window -t names, the current one without it,
// with one undoable session.close_window through goView; with no window
// it does nothing.
func TestKillWindowCommand(t *testing.T) {
	for _, tc := range []struct{ line, want, err string }{
		{"kill-window", "w0", ""},
		{"killw -t 1", "w1", ""},
		{"kill-window -t :=1", "w1", ""},
		{"kill-window -t work:0", "w0", ""},
		{"kill-window -t nope", "", "can't find window: nope"},
		{"kill-window -t other:1", "", "can't find session: other"},
	} {
		c, rec := testClient(t, "ctrl+b")
		err := runCmd(c, SrcKey, tc.line)
		if msg := ""; err != nil || tc.err != "" {
			if err != nil {
				msg = err.Error()
			}
			if msg != tc.err {
				t.Errorf("%s: error %q, want %q", tc.line, msg, tc.err)
			}
		}
		var want []call
		if tc.want != "" {
			want = []call{{"session.close_window", `{"session_id":"sess","undoable":true,"window_id":"` + tc.want + `"}`}}
		}
		checkCalls(t, tc.line, rec.calls, want...)
		if tc.want != "" && len(rec.thenMethods()) != 1 {
			t.Errorf("%s: not sent through goView", tc.line)
		}
	}
	c, rec := testClient(t, "ctrl+b")
	c.view.Windows = nil
	setWin(c, "")
	if err := runCmd(c, SrcKey, "kill-window"); err != nil || len(rec.calls) != 0 {
		t.Errorf("no window: error %v, sent %v", err, rec.calls)
	}
}

// kill-session's -t must name the attached session, as rename-session's.
func TestKillSessionTarget(t *testing.T) {
	for line, want := range map[string]string{
		"kill-session -t other":  "can't find session: other",
		"kill-session -t wor":    "can't find session: wor",
		"kill-session -t nope:1": "can't find session: nope",
	} {
		c, rec := testClient(t, "ctrl+b")
		if err := runCmd(c, SrcKey, line); err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %q", line, err, want)
		}
		pump(c)
		if got := rec.requested(); len(got) != 0 {
			t.Errorf("%s: requested %v", line, got)
		}
	}
	for _, line := range []string{"kill-session -a", "kill-session -C"} {
		if _, err := commands.Parse(line); err == nil {
			t.Errorf("%s: accepted", line)
		}
	}
}

// oneWindow leaves the fake's session with one window, w1, of one pane.
func oneWindow(f *fakeRex) {
	f.layout.Windows = f.layout.Windows[1:]
	f.layout.ActiveWindowID = "w1"
}

// kill-session destroys the session, and the client exits with
// [exited] (ErrExited); -t naming it does the same.
func TestKillSession(t *testing.T) {
	for _, line := range []string{"kill-session", "kill-session -t work"} {
		synctest.Test(t, func(t *testing.T) {
			c, f, l := loopClient(t)
			_, finished := startLoop(t, c)
			synctest.Wait()
			if err := runOnLoop(t, c, SrcKey, line); err != nil {
				t.Fatal(err)
			}
			settle(time.Second)
			if err, ended := finished(); !ended || err != ErrExited || f.destroys() != 1 {
				t.Errorf("%s: ended %v with %v, %d destroys", line, ended, err, f.destroys())
			}
			if got := l.requested(); !slicesHave(got, "session.destroy") || slicesHave(got, "session.list_clients") {
				t.Errorf("%s: requested %v", line, got)
			}
		})
	}
	// Refused: the message shows, and the client stays.
	synctest.Test(t, func(t *testing.T) {
		c, _, l := loopClient(t)
		_, finished := startLoop(t, c)
		synctest.Wait()
		l.mu.Lock()
		l.errs["session.destroy"] = &rex.APIError{Code: "conflict", Message: "no", Status: 409}
		l.mu.Unlock()
		runOnLoop(t, c, SrcKey, "kill-session")
		settle(time.Second)
		if _, ended := finished(); ended {
			t.Fatal("quit on a refusal")
		}
		if s := shownOf(t, c); !strings.HasPrefix(s.message, "kill-session: ") {
			t.Errorf("message %q", s.message)
		}
	})
}

func slicesHave(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// prefix x and prefix & ask first, with tmux's prompts; y kills the pane
// or the window, n does nothing.
func TestPrefixXAndAmpersand(t *testing.T) {
	for _, tc := range []struct {
		key, label string
		want       call
	}{
		{"x", "kill-pane 0? (y/n) ", call{"block.close", `{"block_id":"b0","session_id":"sess","undoable":true}`}},
		{"&", "kill-window one? (y/n) ", call{"session.close_window", `{"session_id":"sess","undoable":true,"window_id":"w0"}`}},
	} {
		c, rec := testClient(t, "ctrl+b")
		press(c, "C-b", tc.key)
		p, ok := c.overlay.(*Prompt)
		if !ok || p.opts.Fields[0].Label != tc.label {
			t.Fatalf("prefix %s: overlay %#v", tc.key, c.overlay)
		}
		typeText(c, "n")
		pump(c)
		checkCalls(t, "prefix "+tc.key+" n", rec.calls)
		press(c, "C-b", tc.key)
		typeText(c, "y")
		pump(c)
		checkCalls(t, "prefix "+tc.key+" y", rec.calls, tc.want)
		if c.overlay != nil || c.message != "" {
			t.Errorf("prefix %s: overlay %v, message %q", tc.key, c.overlay, c.message)
		}
	}
	// Help lists them with tmux's notes, and list-keys their commands.
	c, _ := testClient(t, "ctrl+b")
	c.w, c.h = 100, 40
	press(c, "C-b", "?")
	h := openedHelp(t, c)
	if !hasLine(h, "C-b x", "Kill the active pane") || !hasLine(h, "C-b &", "Kill current window") {
		t.Errorf("lines %+v", h.lines)
	}
	press(c, "q")
	if err := run(t, c, "list-keys -T prefix"); err != nil {
		t.Fatal(err)
	}
	h = openedHelp(t, c)
	if !hasLine(h, "C-b x", `confirm-before -p 'kill-pane #P? (y/n)' kill-pane`) ||
		!hasLine(h, "C-b &", `confirm-before -p 'kill-window #W? (y/n)' kill-window`) {
		t.Errorf("lines %+v", h.lines)
	}
}

// prefix &, then another client switches windows, then y: the window
// the prompt named closes, which is still the one trex shows: another
// client's switch doesn't move it (ownwin.go).
func TestConfirmBeforePinned(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, f, l := loopClient(t)
		startLoop(t, c)
		synctest.Wait()
		l.sent()
		send(t, c, "ctrl+b", "&")
		f.setActive("w1")
		settle(time.Second)
		if s := shownOf(t, c); !strings.HasPrefix(s.title, "work:0:") {
			t.Fatalf("another client's switch moved trex: %+v", s)
		}
		send(t, c, "y")
		settle(time.Second)
		if got := viewCallsOf(l.sent()); strings.Join(got, ",") != "session.close_window w0" {
			t.Errorf("sent %v", got)
		}
	})
}

// In a list, the rest waits for the answer, and runs after the command
// once its view is in, or at once after a cancel, as in tmux.
func TestConfirmBeforeInList(t *testing.T) {
	for _, tc := range []struct{ key, want string }{
		{"y", "session.close_window w0,session.new_window"},
		{"n", "session.new_window"},
	} {
		synctest.Test(t, func(t *testing.T) {
			c, _, l := loopClient(t, paneCalls)
			startLoop(t, c)
			synctest.Wait()
			l.sent()
			runOnLoop(t, c, SrcKey, "confirm-before kill-window ; new-window")
			settle(time.Second)
			if got := viewCallsOf(l.sent()); len(got) != 0 {
				t.Errorf("%s: sent %v before the answer", tc.key, got)
			}
			send(t, c, tc.key)
			settle(time.Second)
			if got := viewCallsOf(l.sent()); strings.Join(got, ",") != tc.want {
				t.Errorf("%s: sent %v, want %s", tc.key, got, tc.want)
			}
		})
	}
}

// prefix x on a floating pane names its stable number (#P) and closes
// it with y.
func TestPrefixXFloating(t *testing.T) {
	c, rec := floatClient(t, 80, 24, func(v *rex.View) {
		for i := range v.Windows {
			if v.Windows[i].WindowID == v.ActiveWindowID {
				v.Windows[i].FocusedBlockID = blkA
			}
		}
	}, "")
	n := c.expandFormats("#P", blkA)
	if n == "" || n == "0" {
		t.Fatalf("#P of the float: %q", n)
	}
	press(c, "C-b", "x")
	p, ok := c.overlay.(*Prompt)
	if !ok || p.opts.Fields[0].Label != "kill-pane "+n+"? (y/n) " {
		t.Fatalf("overlay %#v", c.overlay)
	}
	typeText(c, "y")
	pump(c)
	if len(rec.calls) != 1 || rec.calls[0].Method != "block.close" || !strings.Contains(rec.calls[0].Payload, `"block_id":"`+blkA+`"`) {
		t.Errorf("sent %v", rec.calls)
	}
}
