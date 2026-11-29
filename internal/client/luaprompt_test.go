package client

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/RESPRiT/trex/internal/render"
	"github.com/RESPRiT/trex/internal/rex"
)

// TODO: paths not tested, though read as correct: a held prompt ended
// before it shows; a second request while one is held; the connection
// lost while the other… text prompt is open; a pick with no items.

// The events below are as a Rex server sent them for test actions in
// init.lua (rex.ui.input and rex.ui.pick), with the call_id changed.
const (
	luaInputEvent = `{"call_id":"7","action":"lp_input","prompt":{"kind":"input","title":"Branch name","placeholder":"feature/x","value":"main","confirm":"Rename"},"timeout_ms":300000}`
	luaPickEvent  = `{"call_id":"8","action":"lp_pick","prompt":{"kind":"pick","title":"Pick a fruit","items":[{"id":"a","title":"apple","subtitle":"red","icon":"star","detail":"A"},{"id":"b","title":"banana"},{"id":"c","title":"cherry\u001b[31m\u202eevil","detail":"??"}]},"timeout_ms":300000}`
	luaMultiEvent = `{"call_id":"9","action":"lp_multi","prompt":{"kind":"pick","title":"Stage files","confirm":"Stage","multiple":true,"items":[{"id":"x.go","title":"x.go","selected":true},{"id":"y.go","title":"y.go"},{"id":"z.go","title":"z.go","selected":true}]},"timeout_ms":300000}`
	luaOtherEvent = `{"call_id":"10","action":"lp_other","prompt":{"kind":"pick","title":"Host","allow_other":true,"items":[{"id":"h1","title":"mini"},{"id":"h2","title":"lilly"}]},"timeout_ms":8000}`
)

func luaEvent(c *Client, typ, payload string) {
	c.handleEvent(rex.Event{Type: typ, Payload: json.RawMessage(payload)})
}

func luaRequest(c *Client, payload string) { luaEvent(c, "client_prompt_requested", payload) }

// checkReply checks that the only call sent is a client.reply with args.
func checkReply(t *testing.T, rec *fakeLink, what, args string) {
	t.Helper()
	checkCalls(t, what, rec.sent(), call{"client.reply", args})
}

func screenText(t *testing.T, c *Client) string {
	t.Helper()
	return strings.Join(helpRows(t, c), "\n")
}

// An input prompt is the status-line prompt, labelled with the action and
// the title and starting with the value; Enter answers the text.
func TestLuaInput(t *testing.T) {
	c, rec := testClient(t, "C-b")
	luaRequest(c, luaInputEvent)
	p, ok := c.overlay.(*Prompt)
	if !ok {
		t.Fatalf("overlay %#v, want the prompt", c.overlay)
	}
	if p.Text() != "main" || p.opts.Type != "" {
		t.Errorf("text %q, history %q", p.Text(), p.opts.Type)
	}
	if rows := helpRows(t, c); rows[len(rows)-1] != "(lp_input) Branch name main" {
		t.Errorf("status row %q", rows[len(rows)-1])
	}
	press(c, "BSpace", "BSpace", "BSpace", "BSpace")
	f, _ := c.frame()
	if got := promptRow(f, c.h-1, 0, f.W); got != "(lp_input) Branch name feature/x" {
		t.Errorf("empty input: row %q, want the placeholder", got)
	}
	if st := f.At(len("(lp_input) Branch name "), c.h-1).Style; st.Attrs&render.AttrFaint == 0 || st.Bg != stylePrompt.Bg {
		t.Errorf("placeholder style %+v", st)
	}
	typeText(c, "dev")
	f, _ = c.frame()
	if got := promptRow(f, c.h-1, 0, f.W); got != "(lp_input) Branch name dev" {
		t.Errorf("typed: row %q", got)
	}
	press(c, "Enter")
	checkReply(t, rec, "Enter", `{"call_id":"7","result":{"text":"dev"}}`)
	if c.overlay != nil || c.luaPrompt != nil {
		t.Errorf("still open: %#v %#v", c.overlay, c.luaPrompt)
	}
	// A later event for the answered prompt does nothing.
	luaEvent(c, "client_prompt_ended", `{"call_id":"7","reason":"answered"}`)
	checkCalls(t, "late ended", rec.sent())
}

// An input prompt's value comes back unchanged if it isn't edited: long,
// with a tab, a newline, or a bidirectional override in it.
func TestLuaInputValueUnchanged(t *testing.T) {
	c, rec := testClient(t, "C-b")
	for _, v := range []string{strings.Repeat("abcdefghij", 40), "a\tb", "a\nb\u202ec"} {
		raw, _ := json.Marshal(v)
		luaRequest(c, `{"call_id":"6","prompt":{"kind":"input","title":"V","value":`+string(raw)+`},"timeout_ms":1000}`)
		helpRows(t, c) // drawn safely
		press(c, "Enter")
		want, _ := json.Marshal(map[string]any{"call_id": "6", "result": map[string]any{"text": v}})
		checkReply(t, rec, fmt.Sprintf("%q", v), string(want))
	}
}

// Escape cancels an input prompt; a prompt without an action is labelled
// with its title alone.
func TestLuaInputCancel(t *testing.T) {
	c, rec := testClient(t, "C-b")
	luaRequest(c, `{"call_id":"3","prompt":{"kind":"input","title":"Name\u001b]0;x\u0007"},"timeout_ms":1000}`)
	if rows := helpRows(t, c); rows[len(rows)-1] != "Name]0;x" {
		t.Errorf("status row %q", rows[len(rows)-1])
	}
	press(c, "Escape")
	checkReply(t, rec, "Escape", `{"call_id":"3","result":{"cancelled":true}}`)
	if c.overlay != nil || c.luaPrompt != nil {
		t.Error("still open")
	}
}

// A pick prompt lists its items, safe to draw; the pager keys move the
// chosen row, Enter answers its id, and the prefix doesn't get past.
func TestLuaPick(t *testing.T) {
	c, rec := testClient(t, "C-b")
	luaRequest(c, luaPickEvent)
	if _, ok := c.overlay.(*Pick); !ok {
		t.Fatalf("overlay %#v, want the pick list", c.overlay)
	}
	s := screenText(t, c)
	for _, want := range []string{"(lp_pick) Pick a fruit", "apple red", "banana", "cherry[31mevil"} {
		if !strings.Contains(s, want) {
			t.Errorf("screen lacks %q:\n%s", want, s)
		}
	}
	f, _ := c.frame()
	if f.At(0, 1).Style.Attrs&render.AttrInverse == 0 || f.At(f.W-1, 1).Text != "A" {
		t.Errorf("first row: style %+v, last cell %q", f.At(0, 1).Style, f.At(f.W-1, 1).Text)
	}
	press(c, "C-b", "d")
	if _, ok := c.overlay.(*Pick); !ok || c.quit != nil {
		t.Fatal("the prefix got past the pick list")
	}
	press(c, "j", "j", "j", "k") // the last row, then back
	checkCalls(t, "moves", rec.sent())
	press(c, "Enter")
	checkReply(t, rec, "Enter", `{"call_id":"8","result":{"ids":["b"]}}`)
	if c.overlay != nil || c.luaPrompt != nil {
		t.Error("still open")
	}

	luaRequest(c, luaPickEvent)
	press(c, "q")
	checkReply(t, rec, "q", `{"call_id":"8","result":{"cancelled":true}}`)
}

// With multiple, Space ticks, the selected items start ticked, and Enter
// answers the ticked ids in the order listed, or none.
func TestLuaPickMultiple(t *testing.T) {
	c, rec := testClient(t, "C-b")
	luaRequest(c, luaMultiEvent)
	if s := screenText(t, c); !strings.Contains(s, "[x] x.go") || !strings.Contains(s, "[ ] y.go") {
		t.Errorf("boxes:\n%s", s)
	}
	press(c, "G", "Space", "g", "j", "Space", "Enter")
	checkReply(t, rec, "Enter", `{"call_id":"9","result":{"ids":["x.go","y.go"]}}`)

	luaRequest(c, luaMultiEvent)
	press(c, "Space", "G", "Space", "Enter")
	checkReply(t, rec, "none", `{"call_id":"9","result":{"ids":[]}}`)
}

// With allow_other, a last row opens the status-line prompt for the
// person's own text, which Enter answers and Escape cancels.
func TestLuaPickOther(t *testing.T) {
	c, rec := testClient(t, "C-b")
	luaRequest(c, luaOtherEvent)
	if s := screenText(t, c); !strings.Contains(s, "other…") {
		t.Errorf("no other row:\n%s", s)
	}
	press(c, "G", "Enter")
	if _, ok := c.overlay.(*Prompt); !ok {
		t.Fatalf("overlay %#v, want the prompt", c.overlay)
	}
	checkCalls(t, "hand over", rec.sent())
	typeText(c, "studio")
	press(c, "Enter")
	checkReply(t, rec, "Enter", `{"call_id":"10","result":{"text":"studio"}}`)

	luaRequest(c, luaOtherEvent)
	press(c, "End", "Enter", "Escape")
	checkReply(t, rec, "Escape", `{"call_id":"10","result":{"cancelled":true}}`)
}

// The prompt closes without an answer when the server ends it, when its
// timeout passes, and when the connection changes.
func TestLuaPromptCloses(t *testing.T) {
	c, rec := testClient(t, "C-b")
	luaRequest(c, luaPickEvent)
	luaEvent(c, "client_prompt_ended", `{"call_id":"99","reason":"answered"}`)
	if c.overlay == nil {
		t.Error("another prompt's end closed it")
	}
	luaEvent(c, "client_prompt_ended", `{"call_id":"8","reason":"answered"}`)
	if c.overlay != nil || c.luaPrompt != nil {
		t.Error("ended: still open")
	}
	if c.message != "(lp_pick) Pick a fruit: answered elsewhere" {
		t.Errorf("ended: message %q", c.message)
	}
	checkCalls(t, "ended", rec.sent())

	luaRequest(c, luaInputEvent)
	rec2 := newFakeLink()
	c.setLink(rec2, "me")
	if c.overlay != nil || c.luaPrompt != nil {
		t.Error("new connection: still open")
	}
	if c.message != "" {
		t.Errorf("new connection: message %q", c.message)
	}
	checkCalls(t, "new connection, old link", rec.sent())
	press(c, "Enter", "Escape") // nothing left to answer
	for _, cl := range rec2.sent() {
		if cl.Method == "client.reply" {
			t.Errorf("new connection: the new link got %v", cl)
		}
	}

	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "C-b")
		luaRequest(c, luaOtherEvent) // 8 seconds
		time.Sleep(7 * time.Second)
		synctest.Wait()
		pump(c)
		if c.overlay == nil {
			t.Fatal("closed before its timeout")
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		pump(c)
		if c.overlay != nil || c.luaPrompt != nil {
			t.Error("timed out: still open")
		}
		if c.message != "(lp_other) Host: timed out" {
			t.Errorf("timed out: message %q", c.message)
		}
		checkCalls(t, "timeout", rec.sent())
	})
}

// A prompt that comes while another overlay is open waits for it to
// close; a trex overlay that replaces a Lua prompt, opened by a command
// run outside the key path (as from a hook or another client's command:
// keys can't reach past the prompt), cancels it; a kind trex doesn't
// know is answered not_supported.
func TestLuaPromptOverlays(t *testing.T) {
	c, rec := testClient(t, "C-b")
	press(c, "C-b", "?")
	luaRequest(c, luaInputEvent)
	openedHelp(t, c)
	press(c, "q")
	pump(c)
	if _, ok := c.overlay.(*Prompt); !ok {
		t.Fatalf("after help: overlay %#v, want the prompt", c.overlay)
	}
	checkCalls(t, "held", rec.sent())

	if err := run(t, c, "list-keys -N"); err != nil {
		t.Fatal(err)
	}
	openedHelp(t, c)
	checkReply(t, rec, "replaced", `{"call_id":"7","result":{"cancelled":true}}`)
	press(c, "q")
	pump(c)
	if c.overlay != nil {
		t.Errorf("overlay %#v after help", c.overlay)
	}

	luaRequest(c, `{"call_id":"4","prompt":{"kind":"confirm","title":"Sure?"},"timeout_ms":1000}`)
	checkReply(t, rec, "unknown kind", `{"call_id":"4","error":{"code":"not_supported","message":"trex can't show a prompt of kind confirm"}}`)
	if c.overlay != nil || c.luaPrompt != nil {
		t.Error("an unknown kind opened something")
	}
}

// Leaving closes the prompt without an answer, so other devices keep it.
func TestLuaPromptCleanup(t *testing.T) {
	c, rec := testClient(t, "C-b")
	luaRequest(c, luaPickEvent)
	c.cleanup()
	if c.overlay != nil || c.luaPrompt != nil {
		t.Error("still open")
	}
	for _, cl := range rec.sent() {
		if cl.Method == "client.reply" {
			t.Errorf("cleanup sent %v", cl)
		}
	}
}

// A list longer than the screen scrolls to keep the chosen row in view.
func TestLuaPickScrolls(t *testing.T) {
	c, rec := testClient(t, "C-b")
	var items []string
	for i := range 30 {
		items = append(items, fmt.Sprintf(`{"id":"i%d","title":"item %d"}`, i, i))
	}
	luaRequest(c, `{"call_id":"5","prompt":{"kind":"pick","title":"Long","items":[`+strings.Join(items, ",")+`]},"timeout_ms":1000}`)
	press(c, "G")
	if s := screenText(t, c); !strings.Contains(s, "item 29") || strings.Contains(s, "item 0\n") {
		t.Errorf("at the bottom:\n%s", s)
	}
	press(c, "C-u", "Enter")
	checkReply(t, rec, "Enter", `{"call_id":"5","result":{"ids":["i25"]}}`)
}
