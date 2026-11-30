package client

import (
	"encoding/json"
	"io"
	"log"
	"time"
	"unicode/utf8"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/input"
	"github.com/RESPRiT/trex/internal/keys"
)

// rawInput is what readInput read from the terminal: bytes, or the end
// of the input. It goes to the loop on inputCh, in order with everything
// else there, and the loop's input.Parser turns it into events.
type rawInput struct {
	data []byte
	at   time.Time // when it was read; zero for now
	eof  bool
}

// inputState is the loop's parser of the terminal's bytes, and the timer
// that settles input waiting at its deadline (a lone ESC, say).
type inputState struct {
	p     input.Parser
	timer *timer
}

// readInput reads the terminal and hands the bytes to the loop as they
// come. It never blocks once the loop has quit.
func (c *Client) readInput() {
	buf := make([]byte, 4096)
	for {
		n, err := c.in.Read(buf)
		if n > 0 && !c.toLoop(rawInput{data: append([]byte(nil), buf[:n]...), at: time.Now()}) {
			return
		}
		if err != nil {
			if err != io.EOF {
				log.Printf("stdin: %v", err)
			}
			c.toLoop(rawInput{eof: true})
			return
		}
	}
}

// toLoop sends r to the loop, and reports false if the loop has quit.
func (c *Client) toLoop(r rawInput) bool {
	select {
	case c.inputCh <- r:
		return true
	case <-c.ctx.Done():
		return false
	}
}

// feedInput parses bytes from readInput and handles the events they
// complete. At the end of the input it settles what is waiting, handles
// that too, and then detaches.
func (c *Client) feedInput(r rawInput) {
	st := &c.input
	if st.p.Logf == nil {
		st.p.Logf = log.Printf
	}
	st.timer.Stop()
	st.timer = nil
	if r.eof {
		if tr := c.tr; tr != nil {
			// TODO: cur isn't set here, so the events Close settles are
			// numbered as inputs of their own (tracedInput), not this one.
			tr.inputs++
			tr.begin(time.Now(), "in").u("i", tr.inputs).i("n", 0).i("eof", 1).end()
		}
		c.handleEvents(st.p.Close())
		if c.quit == nil {
			c.quit = errDetached
		}
		return
	}
	at := r.at
	if at.IsZero() {
		at = time.Now()
	}
	if tr := c.tr; tr != nil {
		now := time.Now()
		tr.inputs++
		tr.cur.Store(tr.inputs)
		tr.readAt, tr.cause = at, "input"
		tr.begin(now, "in").u("i", tr.inputs).i("n", int64(len(r.data))).d("q", now.Sub(at)).end()
		defer tr.cur.Store(0)
	}
	c.handleEvents(st.p.Feed(r.data, at))
	c.armInput()
}

// armInput schedules the parser's deadline, if it has one, replacing
// any timer: after it, a timer is armed exactly when Deadline is set.
func (c *Client) armInput() {
	st := &c.input
	st.timer.Stop()
	st.timer = nil
	d := st.p.Deadline()
	if d.IsZero() || c.quit != nil {
		return
	}
	st.timer = c.after(max(time.Until(d), 0), c.expireInput)
}

// inputRetry is how soon expireInput looks again when it found input
// queued.
const inputRetry = time.Millisecond

// expireInput runs at the parser's deadline.
//
// The parser is only ever told the time by input, in arrival order,
// except when no input is waiting. So if anything is queued on inputCh,
// the callback returns at once: the loop takes that input next, Feed
// settles the deadlines its stamp has passed, and armInput re-arms. Only
// with the queue empty does it call Expire with the clock. (It also arms
// a retry, in case what is queued isn't bytes, so a deadline is never
// left without a timer.)
//
// The reader stamps a chunk just before it sends it, so a chunk can
// arrive stamped a few microseconds before a clock reading the loop
// already gave Expire. That is harmless: deadlines are tens of
// milliseconds, so it is as if the chunk had been read a moment later,
// and the parser takes such a stamp as the time already settled, so
// nothing is reordered or repeated.
func (c *Client) expireInput() {
	st := &c.input
	st.timer = nil
	if len(c.inputCh) > 0 {
		st.timer = c.after(inputRetry, c.expireInput)
		return
	}
	c.handleEvents(st.p.Expire(time.Now()))
	c.armInput()
}

// handleEvents handles events in order, stopping if one quits. Of
// consecutive mouse motion events alike, only the last is handled.
func (c *Client) handleEvents(evs []uv.Event) {
	for _, ev := range coalesceMotion(evs) {
		if c.quit != nil {
			return
		}
		c.handleInput(ev)
	}
}

func (c *Client) handleInput(ev uv.Event) {
	if c.tr != nil {
		c.tracedInput(ev)
		return
	}
	c.handleInputNow(ev)
}

// handleInputNow is handleInput, untraced.
func (c *Client) handleInputNow(ev uv.Event) {
	defer c.endHolds(c.mouse.freeze.on) // a release may end a gesture and a drag that held them
	if r, ok := ev.(rawInput); ok {
		c.feedInput(r)
		return
	}
	k, isKey := ev.(uv.KeyPressEvent)
	if isKey && k.Code == -1 {
		c.traceAct("detach")
		c.quit = errDetached
		return
	}
	if me, ok := ev.(uv.MouseEvent); ok {
		// With the mouse off, a report still on its way (sent before the
		// terminal took the change) is dropped: never typed, never a key.
		if c.mouseReporting {
			c.handleMouse(me)
		}
		return
	}
	if _, blur := ev.(uv.BlurEvent); blur && c.mouseReporting {
		c.endStaleGesture(ev) // focus out ends a gesture (mouseState)
	}
	if isKey && !modifierOnly(uv.Key(k)) && c.gestureHolds() {
		// A key during a gesture that holds the window's size or the
		// panes' sizes is taken as its release lost: the gesture ends
		// before the key is handled, so that what the key does (a take,
		// say) sees the window as it is. Keys during other gestures (a
		// copy-mode selection) leave them going, as in tmux.
		c.endStaleGesture(ev)
	}
	c.clearMessage(ev)
	// A key that doesn't repeat ends a repeat (repeat.go), and is then
	// handled as any key with nothing pending: by an overlay first.
	if isKey && c.repeating() && !c.repeatsKey(uv.Key(k)) {
		c.endRepeat()
		c.table = "root"
		c.dirty = true
	}
	// A pending key table takes the next key before the overlay, so the
	// prefix works over an overlay that lets the prefix key through.
	if o := c.overlay; o != nil && !(isKey && c.table != "root") && o.Event(c, ev) {
		c.traceAct("overlay")
		c.dirty = true
		return
	}
	switch e := ev.(type) {
	case uv.KeyPressEvent:
		c.handleKey(uv.Key(e))
	case uv.PasteEvent:
		// A paste never goes through the key tables, and a pending
		// table stays pending (trex's choice: tmux 3.8 cancels the
		// prefix). A pane mode drops it.
		if block := c.focused(); block != "" && c.paneModes[block] == nil {
			c.traceAct("fwd")
			c.use()
			c.sendPaste(block, e.Content)
		} else {
			c.traceAct("drop")
		}
	}
}

// sendPaste sends text to block as Rex paste events: one, or for a paste
// too large for one request several, in order (block.event calls run in
// order on a connection), each request at most the connection's
// MaxMessageBytes as sent: the server closes the connection on a larger
// one (at least 64 KiB on every server; the welcome may say more).
func (c *Client) sendPaste(block, text string) {
	budget := c.link.MaxMessageBytes() - pasteOverhead(c.session, block)
	if budget <= 0 {
		log.Printf("paste of %d bytes not sent: the session and block IDs leave no room for it", len(text))
		return
	}
	c.assertWin() // typing makes trex's window the session's
	for _, part := range pasteParts(text, budget) {
		c.link.Go("block.event", pastePayload(c.session, block, part))
	}
	c.forwarded(block)
}

func pastePayload(session, block, text string) map[string]any {
	return map[string]any{
		"session_id": session,
		"block_id":   block,
		"event":      map[string]any{"type": "paste", "payload": map[string]string{"text": text}},
	}
}

// pasteOverhead is the bytes of a paste request but its text: the
// payload, in the request rex.Conn writes with json.Marshal, with the
// longest ID and room to spare for a field more.
func pasteOverhead(session, block string) int {
	req := map[string]any{
		"type": "request", "id": "18446744073709551615", "method": "block.event",
		"payload": pastePayload(session, block, ""),
	}
	b, err := json.Marshal(req)
	if err != nil {
		panic(err) // strings and maps of strings always marshal
	}
	return len(b) + 64
}

// pasteParts cuts s into pieces whose JSON strings (without quotes) are
// at most budget bytes each, cutting only between characters and never
// between CR and LF. With no budget there are none.
func pasteParts(s string, budget int) []string {
	if budget <= 0 {
		return nil
	}
	var parts []string
	start, size := 0, 0
	for i := 0; i < len(s); {
		cost, n := jsonCost(s, i)
		if size+cost > budget && i > start {
			cut := i
			if s[i] == '\n' && s[i-1] == '\r' && i-1 > start {
				cut = i - 1
			}
			parts = append(parts, s[start:cut])
			start, size, i = cut, 0, cut
			continue
		}
		size += cost
		i += n
	}
	if start < len(s) {
		parts = append(parts, s[start:])
	}
	return parts
}

// jsonCost returns the bytes encoding/json writes for the character at
// s[i], and the bytes it takes in s. json.Marshal escapes quotes,
// backslashes and control characters, the HTML characters <, > and &,
// U+2028 and U+2029, and writes an invalid byte as U+FFFD.
func jsonCost(s string, i int) (cost, n int) {
	if c := s[i]; c < utf8.RuneSelf {
		switch {
		case c == '"', c == '\\', c == '\b', c == '\f', c == '\n', c == '\r', c == '\t':
			return 2, 1
		case c < 0x20, c == '<', c == '>', c == '&':
			return 6, 1
		}
		return 1, 1
	}
	r, n := utf8.DecodeRuneInString(s[i:])
	switch {
	case r == utf8.RuneError && n == 1:
		return len("\ufffd"), n
	case r == '\u2028', r == '\u2029':
		return 6, n
	}
	return n, n
}

// keyName is the name k is matched by in the key tables: keys.Name,
// unless nothing is bound to that name and something is to the name the
// key had before trex asked the terminal for base-layout keys
// (keys.OwnName): ctrl+и on a Russian layout is C-b, or C-и where only
// that is bound. bound says whether a name is bound where k is matched.
func (c *Client) keyName(k uv.Key, bound func(string) bool) string {
	name := keys.Name(k)
	if own := keys.OwnName(k); own != name && !bound(name) && bound(own) {
		return own
	}
	return name
}

// boundNow reports whether handleKey would find name bound now: in the
// pending table, in the focused pane's mode table, or in the root table.
func (c *Client) boundNow(name string) bool {
	switch {
	case c.table != "root":
		return c.binding(c.table, name) != nil
	case c.paneModes[c.focused()] != nil:
		return c.binding(c.paneModes[c.focused()].Table(), name) != nil
	}
	return c.binding("root", name) != nil
}

// isPrefix reports whether k is the prefix key, or prefix2, by either of
// its names (keys.Name or keys.OwnName): with -prefix C-и or -prefix C-b,
// ctrl+и on a Russian layout is the prefix, before any table.
func (c *Client) isPrefix(k uv.Key) bool { return c.prefixOf(k) != "" }

// handleKey dispatches a key like tmux's server_client_key_callback. A
// pending table (after the prefix) gets the key; otherwise the prefix
// switches to the prefix table, and the key goes to the focused pane's
// mode table if it has a mode, then the root table. Only the root table
// forwards unbound keys to the pane, or runs the named Lua action Rex
// binds one to. During a repeat (repeat.go) only a
// repeatable key comes here with the table pending: handleInput ends the
// repeat for any other key first. A key the pending table doesn't bind
// keeps the prefix pending if it is a prefix key (tmux 3.8, measured:
// unbind C-b, then C-b C-b c makes a window), else runs the root table's
// binding if there is one (bind -n F7 ..., then C-b F7), else is
// swallowed.
func (c *Client) handleKey(k uv.Key) {
	if c.table == "root" && c.isPrefix(k) {
		c.traceAct("prefix")
		c.enterPrefix(k)
		return
	}
	name := c.keyName(k, c.boundNow)
	if c.table != "root" {
		table, again := c.table, c.repeating()
		b := c.binding(table, name)
		if b == nil && c.isPrefix(k) {
			c.traceAct("prefix")
			c.enterPrefix(k)
			return
		}
		c.endRepeat()
		c.table = "root"
		c.dirty = true
		if b == nil {
			// tmux 3.8: a key the pending table doesn't bind runs the
			// root table's binding, in a pane mode or not; one neither
			// binds is swallowed, with no message.
			c.traceAct("drop")
			if rb := c.binding("root", c.keyName(k, func(n string) bool { return c.binding("root", n) != nil })); rb != nil {
				c.traceAct("bind")
				c.runBinding(SrcKey, rb, k)
			}
			return
		}
		c.traceAct("bind")
		c.runTableBinding(table, b, k, again)
		return
	}
	if m := c.paneModes[c.focused()]; m != nil {
		if b := c.binding(m.Table(), name); b != nil {
			c.traceAct("mode")
			c.runBinding(SrcModeKey, b, k)
			return
		}
		// tmux 3.8 (measured): a key the mode's table doesn't bind runs
		// the root table's binding (bind -n M-Left select-pane -L works
		// in copy mode); one neither binds is swallowed, never sent.
		c.traceAct("drop")
		rootName := c.keyName(k, func(n string) bool { return c.binding("root", n) != nil })
		if b := c.binding("root", rootName); b != nil {
			c.traceAct("bind")
			c.runBinding(SrcKey, b, k)
		}
		return
	}
	if b := c.binding("root", name); b != nil {
		c.traceAct("bind")
		c.runBinding(SrcKey, b, k)
		return
	}
	if b, ok := c.rexAction(k); ok {
		// Rex binds the key to a named Lua action, which client.key
		// wouldn't run (keymap.go).
		// TODO: holding the key runs the action once per auto-repeat; the keymap's repeats flag is unused.
		c.traceAct("rexact")
		c.dirty = true
		c.newCtx(SrcKey).runRexAction(b)
		return
	}
	c.traceAct("fwd")
	c.use()
	c.sendKey(k)
}

// runBinding runs a key binding's commands, from src (SrcKey, or
// SrcModeKey for a pane mode's table), showing an error in the status
// line. It always redraws, so a command that changes only its own state (a
// pane mode's) needn't remember to.
func (c *Client) runBinding(src Source, b *command.Binding, k uv.Key) {
	x := c.newCtx(src)
	x.Key, x.Event = b.Key, uv.KeyPressEvent(k)
	c.dirty = true
	if err := c.runList(x, b.Cmds); err != nil {
		x.onErr(err)
	}
}

func (c *Client) sendKey(k uv.Key) {
	ev, ok := keys.Translate(k, "press")
	if !ok {
		log.Printf("untranslatable key %q", k.String())
		c.traceAct("drop")
		return
	}
	ev = c.forKitty(c.focused(), k, ev)
	// client.key goes to the session's focused block.
	// TODO: a Lua function the key reaches in the user's Rex config that
	// switches the session's window doesn't move trex's (the call says only
	// whether a function took the key): repro: an init.lua binding ctrl+t
	// to a function calling rex.session focus_window, typed in trex.
	c.assertWin()
	c.link.Go("client.key", map[string]any{"session_id": c.session, "key": ev})
	// TODO: with no focused block this opens a window for block "",
	// which no output matches: harmless, but it drops the echoes owed.
	c.forwarded(c.focused())
}
