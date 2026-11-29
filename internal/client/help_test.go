package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/keys"
	"github.com/RESPRiT/trex/internal/lineedit"
	"github.com/RESPRiT/trex/internal/render"
	"github.com/RESPRiT/trex/internal/rex"
)

// testKeymap is a client.keymap result in the shape a Rex server gave
// for an init.lua with these bindings, plus a source with control
// characters in it.
const testKeymap = `{
	"bindings": [
		{"keys": ["cmd+k"], "action": "pane.split", "source": "init.lua:5"},
		{"keys": ["f26"], "action": "client.key.forward", "source": "init.lua:4"},
		{"keys": ["ctrl+b", "c"], "action": "client.key.forward", "source": "init.lua:3"},
		{"keys": ["ctrl+b"], "action": "client.key.forward", "source": "init.lua:2"},
		{"keys": ["ctrl+g"], "action": "client.key.forward", "source": "in\u001b[31mit.lua:1"}
	],
	"diagnostics": [
		{"severity": "warning", "source": "init.lua:2", "message": "\"ctrl+b\" (init.lua:2) cannot fire, because key sequence \"ctrl+b c\" is bound above it (init.lua:3)", "action": "client.key.forward", "key": "ctrl+b"}
	],
	"config": {"path": "/home/u/.config/rex/init.lua", "exists": true, "generation": 1, "instance_id": "i", "hash": "h1"}
}`

// helpRows returns the frame's rows, trailing blanks trimmed.
func helpRows(t *testing.T, c *Client) []string {
	t.Helper()
	f, err := c.frame()
	if err != nil {
		t.Fatal(err)
	}
	checkCellsSafe(t, f)
	var rows []string
	for y := range f.H {
		rows = append(rows, strings.TrimRight(rowText(f, y), " "))
	}
	return rows
}

// checkCellsSafe fails if any cell holds a control character.
func checkCellsSafe(t *testing.T, f *render.Frame) {
	t.Helper()
	for i, cell := range f.Cells {
		if strings.IndexFunc(cell.Text, lineedit.IsControl) >= 0 {
			t.Fatalf("cell %d,%d holds %q", i%f.W, i/f.W, cell.Text)
		}
	}
}

func openedHelp(t *testing.T, c *Client) *Help {
	t.Helper()
	h, ok := c.overlay.(*Help)
	if !ok {
		t.Fatalf("overlay %#v, want help", c.overlay)
	}
	return h
}

// hasLine reports whether help has a line for key with text.
func hasLine(h *Help, key, text string) bool {
	return slices.ContainsFunc(h.lines, func(l helpLine) bool { return l.key == key && l.text == text })
}

// fetchTestKeymap fetches testKeymap into c.
func fetchTestKeymap(t *testing.T, c *Client, rec *fakeLink) {
	t.Helper()
	synctest.Wait() // a fetch already out has read the replies
	rec.mu.Lock()
	rec.replies["client.keymap"] = testKeymap
	rec.mu.Unlock()
	c.fetchKeymap()
	for range 3 { // a fetch already out lands, then this one
		synctest.Wait()
		pump(c)
	}
	if !c.keymap.fetched {
		t.Fatal("keymap not fetched")
	}
}

// prefix ? opens help on the default bindings' notes: the prefix table,
// copy-mode-vi, then the mouse; the status line stays.
func TestPrefixQuestionHelp(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	c.w, c.h = 80, 24
	press(c, "C-b", "?")
	h := openedHelp(t, c)
	if !h.notes || h.table != "" {
		t.Errorf("help %+v", h)
	}
	rows := helpRows(t, c)
	if !strings.HasPrefix(rows[0], "prefix") || !strings.HasSuffix(rows[0], fmt.Sprintf("[%d/%d]", h.maxTop(c), h.maxTop(c))) {
		t.Errorf("row 0 %q", rows[0])
	}
	if !slices.Contains(rows, "C-b %       Split window horizontally") {
		t.Errorf("rows %q", rows)
	}
	if !strings.Contains(rows[23], "work") {
		t.Errorf("status row %q", rows[23])
	}
	var headings []string
	for _, l := range h.lines {
		if l.heading && l.text != "test-defaults" { // another test's
			headings = append(headings, l.text)
		}
	}
	if !slices.Equal(headings, []string{"prefix", "copy-mode-vi", "move", "Mouse"}) {
		t.Errorf("headings %q", headings)
	}
	if f, _ := c.frame(); f.Cursor.Visible {
		t.Error("cursor shown")
	}
}

// Help's keys scroll it, the wheel too, and q, Escape, C-c and Enter
// close it; other keys don't reach the pane.
func TestHelpKeys(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	c.opts.Mouse, c.mouseReporting = true, true
	press(c, "C-b", "?")
	h := openedHelp(t, c)
	rows := h.rows(c) // 9
	maxTop := h.maxTop(c)
	steps := []struct {
		key string
		top int
	}{
		{"j", 1}, {"Down", 2}, {"C-n", 3}, {"k", 2}, {"Up", 1}, {"C-p", 0}, {"k", 0},
		{"Space", rows}, {"PPage", 0}, {"NPage", rows}, {"C-u", rows - rows/2}, {"C-d", rows},
		{"G", maxTop}, {"j", maxTop}, {"g", 0}, {"End", maxTop}, {"Home", 0}, {"x", 0},
	}
	for _, s := range steps {
		press(c, s.key)
		if h.top != s.top {
			t.Errorf("%s: top %d, want %d", s.key, h.top, s.top)
		}
	}
	c.handleInput(uv.MouseWheelEvent{X: 1, Y: 1, Button: uv.MouseWheelDown})
	c.handleInput(uv.MouseWheelEvent{X: 1, Y: 1, Button: uv.MouseWheelDown})
	if h.top != 10 {
		t.Errorf("wheel down: top %d", h.top)
	}
	c.handleInput(uv.MouseWheelEvent{X: 1, Y: 1, Button: uv.MouseWheelUp})
	c.handleInput(uv.MouseClickEvent{X: 1, Y: 1, Button: uv.MouseLeft})
	c.handleInput(uv.MouseReleaseEvent{X: 1, Y: 1, Button: uv.MouseLeft})
	c.handleInput(uv.PasteEvent{Content: "pasted"})
	if h.top != 5 || c.overlay != h {
		t.Errorf("wheel up: top %d, overlay %v", h.top, c.overlay)
	}
	if len(rec.calls) != 0 {
		t.Errorf("reached Rex: %v", rec.calls)
	}
	for _, k := range []string{"q", "Escape", "C-c", "Enter"} {
		press(c, "C-b", "?")
		press(c, k)
		if c.overlay != nil {
			t.Errorf("%s left help open", k)
		}
	}
}

// The prefix goes through help: prefix : replaces it with the prompt,
// and prefix ? opens a new help.
func TestHelpPrefix(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	press(c, "C-b", "?")
	h := openedHelp(t, c)
	press(c, "C-b")
	if c.table != "prefix" || c.overlay != h {
		t.Fatalf("table %q, overlay %v", c.table, c.overlay)
	}
	press(c, "?")
	h2 := openedHelp(t, c)
	if h2 == h {
		t.Error("help not replaced")
	}
	press(c, "C-b", ":")
	if _, ok := c.overlay.(*Prompt); !ok {
		t.Fatalf("overlay %#v, want the prompt", c.overlay)
	}
	press(c, "Escape")
	if c.overlay != nil {
		t.Errorf("help came back: %#v", c.overlay)
	}

	// list-keys typed at the prompt opens help.
	press(c, "C-b", ":")
	typeText(c, "list-keys -T copy-mode-vi")
	press(c, "Enter")
	if h := openedHelp(t, c); h.table != "copy-mode-vi" || h.notes {
		t.Errorf("help %+v", h)
	}
}

// list-keys without -N lists commands, every binding, -T one table (its
// mouse bindings too), and -T rex Rex's.
func TestListKeys(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "ctrl+b")
		if err := run(t, c, "list-keys -T nope"); err == nil || err.Error() != "table nope doesn't exist" {
			t.Errorf("unknown table: %v", err)
		}
		if err := run(t, c, "list-keys"); err != nil {
			t.Fatal(err)
		}
		h := openedHelp(t, c)
		if !hasLine(h, "C-b %", "split-window -h") {
			t.Errorf("lines %+v", h.lines)
		}
		run(t, c, "lsk -T root")
		h = openedHelp(t, c)
		if h.lines[0].text != "root" || !hasLine(h, "WheelUpStatus", "previous-window") {
			t.Errorf("root lines %+v", h.lines)
		}
		run(t, c, "list-keys -T rex")
		h = openedHelp(t, c)
		if len(h.lines) != 1 || h.lines[0].text != "Rex's key bindings haven't been fetched" {
			t.Errorf("rex before the fetch: %+v", h.lines)
		}
		fetchTestKeymap(t, c, rec)
		if h.lines[0].text != "Rex (init.lua)" || len(h.lines) != 6 {
			t.Errorf("rex after the fetch: %+v", h.lines)
		}
	})
}

// The keymap is fetched with server_actions none, its shadowed bindings
// logged, its problems logged, nothing flashed; help marks each binding
// and shows nothing unsafe.
func TestKeymapFetch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "ctrl+b")
		c.w, c.h = 100, 7
		logs := captureLog(t)
		press(c, "C-b", "?")
		h := openedHelp(t, c)
		n := len(h.lines)
		fetchTestKeymap(t, c, rec)
		checkCalls(t, "fetch", rec.requests, call{"client.keymap", `{"server_actions":"none"}`})
		if got := logs.matching("prefix key"); len(got) != 1 || got[0] != "Rex binding ctrl+b (init.lua:2) is taken by trex's prefix key C-b: press it twice to send it to Rex" {
			t.Errorf("shadow log %q", got)
		}
		if got := logs.matching("Rex keymap warning"); len(got) != 1 {
			t.Errorf("diagnostics log %q", got)
		}
		if c.message != "" {
			t.Errorf("flashed %q", c.message)
		}
		if len(h.lines) != n+7 { // a blank, the heading, five bindings
			t.Fatalf("help not rebuilt: %d lines, was %d", len(h.lines), n)
		}
		want := []string{
			"Rex (init.lua)",
			"cmd+k    pane.split [client action: not in trex] (init.lua:5)",
			"f26      Lua function [trex can't send this key] (init.lua:4)",
			"ctrl+b c Lua function [key sequence: not in trex] (init.lua:3)",
			"ctrl+b   Lua function [trex's prefix: press it twice] (init.lua:2)",
			"ctrl+g   Lua function (in[31mit.lua:1)",
		}
		h.top = n + 1
		rows := helpRows(t, c)
		for i, w := range want {
			if rows[i] != w && !(i == 0 && strings.HasPrefix(rows[i], w)) {
				t.Errorf("row %d = %q, want %q", i, rows[i], w)
			}
		}

		// A root table binding shadows too.
		mustBind(t, c, "root", "C-g", "next-window")
		if got := c.rexStatus(rexBinding{Keys: []string{"ctrl+g"}, Action: keymapForward}); got != "shadowed by a trex root binding" {
			t.Errorf("root shadow: %q", got)
		}
		// ctrl+i is Tab in the legacy encoding: a root binding for Tab
		// takes it.
		mustBind(t, c, "root", "Tab", "next-window")
		if got := c.rexStatus(rexBinding{Keys: []string{"ctrl+i"}, Action: keymapForward}); got != "shadowed by a trex root binding" {
			t.Errorf("ctrl+i under Tab: %q", got)
		}
		c.fetchKeymap()
		synctest.Wait()
		pump(c)
		if got := logs.matching("ctrl+g"); len(got) != 1 || got[0] != "Rex binding ctrl+g (in[31mit.lua:1) is shadowed by trex's root table binding for C-g" {
			t.Errorf("root shadow log %q", got)
		}

		// An error is logged, not flashed, and the keymap kept.
		rec.errs["client.keymap"] = errors.New("boom")
		c.fetchKeymap()
		synctest.Wait()
		pump(c)
		if c.message != "" || len(logs.matching("client.keymap: boom")) != 1 || len(c.keymap.bindings) != 5 {
			t.Errorf("error: message %q, bindings %d", c.message, len(c.keymap.bindings))
		}
	})
}

// keymap_changed fetches again only for a new hash; a reply to an older
// fetch is dropped; a reconnect fetches again.
func TestKeymapChanged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "ctrl+b")
		fetchTestKeymap(t, c, rec)
		count := func(l *fakeLink) int {
			n := 0
			for _, m := range l.requested() {
				if m == "client.keymap" {
					n++
				}
			}
			return n
		}
		changed := func(hash string) {
			c.handleEvent(rex.Event{Type: "keymap_changed", Payload: json.RawMessage(`{"generation": 2, "hash": "` + hash + `"}`)})
			synctest.Wait()
			pump(c)
		}
		changed("h1")
		if n := count(rec); n != 1 {
			t.Errorf("same hash: %d fetches", n)
		}
		rec.replies["client.keymap"] = `{"bindings": [{"keys": ["ctrl+x"], "action": "client.key.forward"}], "config": {"hash": "h2"}}`
		changed("h2")
		if n := count(rec); n != 2 || c.keymap.hash != "h2" || len(c.keymap.bindings) != 1 {
			t.Errorf("new hash: %d fetches, hash %q, %d bindings", n, c.keymap.hash, len(c.keymap.bindings))
		}

		// While a fetch is out, any number of changes ask for one more,
		// made when it lands, and no more than that.
		gate := make(chan struct{})
		calls := 0
		rec.answerFn["client.keymap"] = func([]byte) (string, error) {
			calls++
			if calls == 1 {
				<-gate
				return `{"bindings": [], "config": {"hash": "first"}}`, nil
			}
			return `{"bindings": [], "config": {"hash": "second"}}`, nil
		}
		for i := range 1000 {
			changed(fmt.Sprintf("x%d", i))
		}
		if calls != 1 {
			t.Errorf("%d calls out at once", calls)
		}
		close(gate)
		synctest.Wait()
		pump(c)
		synctest.Wait()
		pump(c)
		if calls != 2 || c.keymap.hash != "second" {
			t.Errorf("after the reply: %d calls, hash %q", calls, c.keymap.hash)
		}
		delete(rec.answerFn, "client.keymap")

		// A reconnect fetches on the new connection.
		l2 := newFakeLink()
		l2.resumed = true
		l2.replies["client.keymap"] = `{"bindings": [], "config": {"hash": "h3"}}`
		c.reattach(attempt{link: l2, clientID: "me", view: *testView()})
		synctest.Wait()
		pump(c)
		if count(l2) != 1 || c.keymap.hash != "h3" {
			t.Errorf("reconnect: %d fetches, hash %q", count(l2), c.keymap.hash)
		}
	})
}

// Help copes with thousands of bindings and with the smallest screens.
func TestHelpLongAndSmall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "ctrl+b")
		var bs []string
		for i := range 5000 {
			bs = append(bs, fmt.Sprintf(`{"keys": ["ctrl+[F%d]"], "action": "a.%d\u0007", "source": "%s"}`, i%60+1, i, strings.Repeat("长", 50)))
		}
		rec.replies["client.keymap"] = `{"bindings": [` + strings.Join(bs, ",") + `], "config": {"hash": "big"}}`
		c.fetchKeymap()
		synctest.Wait()
		pump(c)
		run(t, c, "list-keys -N")
		h := openedHelp(t, c)
		if len(h.lines) < 5000 {
			t.Fatalf("%d lines", len(h.lines))
		}
		for _, size := range [][2]int{{80, 24}, {1, 1}, {1, 24}, {80, 1}, {2, 2}, {3, 5}, {0, 0}, {300, 100}} {
			c.w, c.h = size[0], size[1]
			press(c, "G")
			if c.w == 0 {
				h.Draw(c, render.NewFrame(0, 0)) // never a frame this small; just no panic
				continue
			}
			rows := helpRows(t, c)
			if h.top != h.maxTop(c) {
				t.Errorf("%v: top %d, max %d", size, h.top, h.maxTop(c))
			}
			if size == [2]int{80, 24} {
				if !strings.HasSuffix(rows[0], "[0/"+fmt.Sprint(h.maxTop(c))+"]") || !strings.HasSuffix(rows[1], "…") {
					t.Errorf("80x24: %q", rows[:2])
				}
			}
			if size == [2]int{80, 1} && !strings.HasSuffix(rows[0], "]") {
				t.Errorf("one row: %q", rows)
			}
			press(c, "g")
			if rows := helpRows(t, c); h.top != 0 || c.w > 6 && !strings.HasPrefix(rows[0], "prefix") {
				t.Errorf("%v: top %d, rows %q", size, h.top, rows)
			}
		}
	})
}

// A failed first fetch leaves no keymap, and is tried again when
// list-keys opens help, which shows it when it lands. A diagnostic
// without a source is logged without one.
func TestKeymapRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "ctrl+b")
		logs := captureLog(t)
		rec.errs["client.keymap"] = errors.New("boom")
		c.fetchKeymap()
		synctest.Wait()
		pump(c)
		if c.keymap.fetched || len(logs.matching("client.keymap: boom")) != 1 {
			t.Fatalf("fetched %v after an error", c.keymap.fetched)
		}
		delete(rec.errs, "client.keymap")
		rec.replies["client.keymap"] = `{"bindings": [{"keys": ["ctrl+g"], "action": "client.key.forward"}],
			"diagnostics": [{"severity": "error", "message": "cannot read /tmp/x/init.lua"}], "config": {"hash": "h"}}`
		run(t, c, "list-keys -N")
		synctest.Wait()
		pump(c)
		h := openedHelp(t, c)
		if !c.keymap.fetched || !hasLine(h, "ctrl+g", "Lua function") {
			t.Errorf("help after the retry: %+v", h.lines)
		}
		if got := logs.matching("Rex keymap"); len(got) != 1 || got[0] != "Rex keymap error: cannot read /tmp/x/init.lua" {
			t.Errorf("diagnostic %q", got)
		}
		// Once fetched, list-keys doesn't fetch again.
		n := len(rec.requested())
		run(t, c, "list-keys")
		synctest.Wait()
		if len(rec.requested()) != n {
			t.Errorf("fetched again: %v", rec.requested())
		}
	})
}

// Strings from Rex lose bidirectional controls and invisible characters
// and are cut short as the lines are built, however long; every wide
// character drawn is whole, the indicator included.
func TestHelpRexStrings(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "ctrl+b")
		huge := strings.Repeat("x", 6<<20)
		b, _ := json.Marshal(map[string]any{
			"bindings": []map[string]any{
				{"keys": []string{"ctrl+\u202ex"}, "action": "a\u2066b\u2069c", "source": huge, "mode": "m\u202e"},
				{"keys": []string{"长长长长长长长长长长长长长长长长长长长长"}, "action": "长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长长"},
			},
			"config": map[string]any{"path": "/x/\u202eevil.lua", "hash": "h"},
		})
		rec.replies["client.keymap"] = string(b)
		c.fetchKeymap()
		synctest.Wait()
		pump(c)
		run(t, c, "list-keys -T rex")
		h := openedHelp(t, c)
		for _, l := range h.lines {
			if strings.ContainsAny(l.key+l.text, "\u202e\u2066\u2069") || len(l.text) > 2*render.MaxTitle+64 {
				t.Errorf("line %q / %.80q (%d bytes)", l.key, l.text, len(l.text))
			}
		}
		if h.lines[0].text != "Rex (evil.lua)" || h.lines[1].key != "m/ctrl+x" || !strings.HasPrefix(h.lines[1].text, "abc [mode m: not in trex] (xxx") {
			t.Errorf("lines %.300v", fmt.Sprint(h.lines[:2]))
		}
		for w := 1; w <= 60; w++ {
			for _, ht := range []int{2, 3} {
				c.w, c.h = w, ht
				for _, top := range []int{0, 1} {
					h.top = top
					f, err := c.frame()
					if err != nil {
						t.Fatal(err)
					}
					checkCellsSafe(t, f)
					for y := range f.H {
						for x := range f.W {
							cell := f.At(x, y)
							if cell.Width == 2 && (x+1 >= f.W || f.At(x+1, y).Width != 0) {
								t.Fatalf("%dx%d top %d: wide %q at %d,%d without its spacer", w, ht, top, cell.Text, x, y)
							}
							if cell.Width == 0 && (x == 0 || f.At(x-1, y).Width != 2) {
								t.Fatalf("%dx%d top %d: spacer at %d,%d after %q", w, ht, top, x, y, f.At(max(x-1, 0), y).Text)
							}
						}
					}
				}
			}
		}
		// The indicator ends row 0, and row 0's text stops before it.
		c.w, c.h, h.top = 30, 3, 1
		f, _ := c.frame()
		if row := rowText(f, 0); !strings.HasSuffix(row, "…[0/1]") {
			t.Errorf("row 0 %q", row)
		}
	})
}

// An empty listing says so.
func TestHelpEmpty(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "ctrl+b")
		c.tables.Table("empty")
		run(t, c, "list-keys -T empty")
		if h := openedHelp(t, c); len(h.lines) != 1 || h.lines[0].text != "no key bindings" {
			t.Errorf("empty table: %+v", h.lines)
		}
		run(t, c, "list-keys -N -T empty")
		rec.mu.Lock() // fetches list-keys started may still be out
		rec.replies["client.keymap"] = `{"bindings": [], "config": {"hash": "h"}}`
		rec.mu.Unlock()
		c.fetchKeymap()
		for range 3 {
			synctest.Wait()
			pump(c)
		}
		run(t, c, "list-keys -T rex")
		if h := openedHelp(t, c); len(h.lines) != 1 || h.lines[0].text != "Rex has no key bindings" {
			t.Errorf("empty keymap: %+v", h.lines)
		}
		if rows := helpRows(t, c); !strings.HasPrefix(rows[0], "    Rex has no key bindings") && !strings.Contains(rows[0], "Rex has no key bindings") {
			t.Errorf("rows %q", rows)
		}
	})
}

// Keys sort as tmux 3.8's list-keys lists them.
func TestHelpKeyOrder(t *testing.T) {
	// From tmux 3.8: list-keys -T copy-mode-vi, a table of assorted keys,
	// and list-keys -T root (mouse events), each in its order.
	for _, want := range [][]string{
		strings.Fields(`Enter Escape Space # $ % * , / 0 1 2 3 4 5 6 7 8 9 : ; ? A B D E F G H J K L M N P T V W X ^ b e f g h j k l n o q r t v w z { } BSpace Home End NPage PPage Up Down Left Right MouseDown1Pane MouseDrag1Pane MouseDragEnd1Pane WheelDownPane WheelUpPane DoubleClick1Pane TripleClick1Pane M-x C-[ C-b C-c C-d C-e C-f C-h C-j C-u C-v C-y C-Up C-Down`),
		strings.Fields(`Enter Escape ~ BSpace F5 Home C-Space C-M-a M-S-Up C-S-a`),
		strings.Fields(`Tab Space ! " # $ % & ' ( ) * , - . / 0 1 2 3 4 5 6 7 8 9 : ; < = > ? @ C D E L M T [ ] c d f g i l m n o p q r s t w x z { } ~ DC PPage BTab Up Down Left Right M-1 M-n M-Up C-b C-o C-z C-Up S-Up`),
		strings.Fields(`MouseDown1Pane MouseDown1Status MouseDown1Border MouseDown1ScrollbarUp MouseDown1ScrollbarDown MouseDown2Pane MouseDown3Pane MouseDown3Status MouseDown3StatusLeft MouseDown3Empty MouseDrag1Pane MouseDrag1Border MouseDrag1ScrollbarSlider WheelDownStatus WheelUpPane WheelUpStatus DoubleClick1Pane TripleClick1Pane M-MouseDown3Pane M-MouseDrag1Border C-MouseDown1Status C-MouseDrag1Pane C-MouseDrag1Empty`),
	} {
		got := slices.Clone(want)
		slices.Reverse(got)
		slices.SortStableFunc(got, helpKeyCompare)
		if !slices.Equal(got, want) {
			t.Errorf("order\n got %q\nwant %q", got, want)
		}
	}
}

// ctrl+i, ctrl+m and ctrl+[ reach a legacy program as Tab, Enter and
// Escape, and a program that asked for the kitty keyboard protocol as
// they are, by what trex's mirror of the focused pane says.
func TestForKitty(t *testing.T) {
	c, rec := testClient(t, "ctrl+b")
	sent := func() string {
		t.Helper()
		if len(rec.calls) == 0 {
			t.Fatal("nothing sent")
		}
		var p struct {
			Key keys.Event `json:"key"`
		}
		json.Unmarshal([]byte(rec.calls[len(rec.calls)-1].Payload), &p)
		return p.Key.Key + "/" + p.Key.Mods
	}
	press(c, "C-i")
	if got := sent(); got != "tab/" {
		t.Errorf("no mirror: %s", got)
	}
	p := sizedPane(t, "b0", 20, 5, "x")
	c.panes["b0"].p = p
	for k, want := range map[string]string{"C-i": "tab/", "C-m": "enter/", "C-[": "escape/", "C-h": "key_h/ctrl"} {
		press(c, k)
		if got := sent(); got != want {
			t.Errorf("legacy %s: %s, want %s", k, got, want)
		}
	}
	p.Term.VTWrite([]byte("\x1b[>1u")) // the program asks for the kitty protocol
	for k, want := range map[string]string{"C-i": "key_i/ctrl", "C-m": "key_m/ctrl", "C-[": "bracket_left/ctrl"} {
		press(c, k)
		if got := sent(); got != want {
			t.Errorf("kitty %s: %s, want %s", k, got, want)
		}
	}
}

// setKeymapNow fetches reply as the keymap.
func setKeymapNow(t *testing.T, c *Client, rec *fakeLink, reply string) {
	t.Helper()
	synctest.Wait()
	rec.mu.Lock()
	rec.replies["client.keymap"] = reply
	delete(rec.errs, "client.keymap")
	rec.mu.Unlock()
	c.fetchKeymap()
	for range 3 {
		synctest.Wait()
		pump(c)
	}
}

// lastKey is the key event of the last client.key sent, as key/mods.
func lastKey(t *testing.T, rec *fakeLink) string {
	t.Helper()
	for i := len(rec.calls) - 1; i >= 0; i-- {
		if rec.calls[i].Method == "client.key" {
			var p struct {
				Key keys.Event `json:"key"`
			}
			json.Unmarshal([]byte(rec.calls[i].Payload), &p)
			return p.Key.Key + "/" + p.Key.Mods
		}
	}
	t.Fatal("no client.key sent")
	return ""
}

// A key Rex binds alone to a Lua function reaches Rex as it came, even
// for a legacy program, so the binding fires; send-prefix follows the
// same rule.
func TestForKittyRexBound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "ctrl+b")
		c.panes["b0"].p = sizedPane(t, "b0", 20, 5, "x") // a legacy program
		setKeymapNow(t, c, rec, `{"bindings": [{"keys": ["ctrl+i"], "action": "client.key.forward"},
			{"keys": ["ctrl+["], "action": "client.key.forward"}, {"keys": ["ctrl+m", "x"], "action": "client.key.forward"},
			{"keys": ["ctrl+m"], "action": "pane.split"}], "config": {"hash": "h"}}`)
		for k, want := range map[string]string{"C-i": "key_i/ctrl", "C-[": "bracket_left/ctrl", "C-m": "enter/"} {
			press(c, k)
			if got := lastKey(t, rec); got != want {
				t.Errorf("%s: %s, want %s", k, got, want)
			}
		}
		setKeymapNow(t, c, rec, `{"bindings": [], "config": {"hash": "h2"}}`)
		press(c, "C-i")
		if got := lastKey(t, rec); got != "tab/" {
			t.Errorf("unbound C-i: %s", got)
		}
	})
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "C-i")
		c.panes["b0"].p = sizedPane(t, "b0", 20, 5, "x")
		press(c, "C-i", "C-i")
		if got := lastKey(t, rec); got != "tab/" {
			t.Errorf("prefix C-i twice, unbound: %s", got)
		}
		setKeymapNow(t, c, rec, `{"bindings": [{"keys": ["ctrl+i"], "action": "client.key.forward"}], "config": {"hash": "h"}}`)
		press(c, "C-i", "C-i")
		if got := lastKey(t, rec); got != "key_i/ctrl" {
			t.Errorf("prefix C-i twice, bound: %s", got)
		}
		if got := c.rexStatus(c.keymap.bindings[0]); got != "trex's prefix: press it twice" {
			t.Errorf("mark %q", got)
		}
	})
}

// "press it twice" only when pressing the prefix twice sends the key the
// binding is on: a prefix that matches only by the legacy encoding's
// name for the press is just taken.
func TestPrefixMarkAlias(t *testing.T) {
	for _, tc := range []struct{ prefix, rex, want string }{
		{"C-Space", "ctrl+2", "taken by trex's prefix"},
		{"C-Space", "ctrl+space", "trex's prefix: press it twice"},
		{"Tab", "ctrl+i", "taken by trex's prefix"},
		{"C-i", "ctrl+i", "trex's prefix: press it twice"},
		{"Enter", "ctrl+m", "taken by trex's prefix"},
		{"C-b", "ctrl+b", "trex's prefix: press it twice"},
	} {
		c, _ := testClient(t, tc.prefix)
		if got := c.rexStatus(rexBinding{Keys: []string{tc.rex}, Action: keymapForward}); got != tc.want {
			t.Errorf("prefix %s, Rex %s: %q, want %q", tc.prefix, tc.rex, got, tc.want)
		}
	}
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "C-Space")
		logs := captureLog(t)
		setKeymapNow(t, c, rec, `{"bindings": [{"keys": ["ctrl+2"], "action": "client.key.forward", "source": "init.lua:1"}], "config": {"hash": "h"}}`)
		if got := logs.matching("Rex binding"); len(got) != 1 || got[0] != "Rex binding ctrl+2 (init.lua:1) is taken by trex's prefix key C-Space" {
			t.Errorf("log %q", got)
		}
	})
}

// A failed refetch is tried again when list-keys opens help; a fetch
// that finds the same problems and shadows logs nothing.
func TestKeymapRefetch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "ctrl+b")
		logs := captureLog(t)
		fetchTestKeymap(t, c, rec)
		for range 3 {
			c.handleEvent(rex.Event{Type: "keymap_changed", Payload: json.RawMessage(`{"hash": "other"}`)})
			synctest.Wait()
			pump(c)
		}
		if n := len(logs.matching("Rex ")); n != 2 { // one warning, one shadow
			t.Errorf("%d lines logged for 4 fetches of the same keymap", n)
		}
		setKeymapNow(t, c, rec, `{"bindings": [], "config": {"hash": "x"}}`)
		setKeymapNow(t, c, rec, testKeymap)
		if n := len(logs.matching("Rex ")); n != 4 {
			t.Errorf("%d lines logged after a change and back", n)
		}

		rec.mu.Lock()
		rec.errs["client.keymap"] = errors.New("boom")
		rec.mu.Unlock()
		c.handleEvent(rex.Event{Type: "keymap_changed", Payload: json.RawMessage(`{"hash": "new"}`)})
		synctest.Wait()
		pump(c)
		if !c.keymap.failed || c.keymap.hash != "h1" {
			t.Fatalf("failed %v, hash %q", c.keymap.failed, c.keymap.hash)
		}
		rec.mu.Lock()
		delete(rec.errs, "client.keymap")
		rec.replies["client.keymap"] = `{"bindings": [], "config": {"hash": "new"}}`
		rec.mu.Unlock()
		run(t, c, "list-keys")
		synctest.Wait()
		pump(c)
		if c.keymap.failed || c.keymap.hash != "new" {
			t.Errorf("after list-keys: failed %v, hash %q", c.keymap.failed, c.keymap.hash)
		}
	})
}

// The wheel's notes in prefix ? tell the window list's two places apart,
// and fit an 80-column row whole.
func TestHelpWheelNotes(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	c.w, c.h = 80, 400
	press(c, "ctrl+b", "?")
	f, err := c.frame()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"WheelUpStatus":          "Select the previous window",
		"WheelDownStatus":        "Select the next window",
		"WheelUpStatusDefault":   "Select the previous window (elsewhere on the list)",
		"WheelDownStatusDefault": "Select the next window (elsewhere on the list)",
	}
	found := 0
	for y := 0; y < c.h; y++ {
		fields := strings.Fields(rowText(f, y))
		if len(fields) < 2 {
			continue
		}
		if note, ok := want[fields[0]]; ok {
			found++
			if got := strings.Join(fields[1:], " "); got != note {
				t.Errorf("%s: %q, want %q", fields[0], got, note)
			}
		}
	}
	if found != len(want) {
		t.Errorf("found %d of the wheel's lines", found)
	}
}
