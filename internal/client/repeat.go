package client

import (
	"time"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/command"
)

// bind-key -r: a repeatable binding, as tmux 3.8 runs one (measured
// through a pty):
//
//   - After a repeatable binding in a table other than root (the prefix
//     table, say) runs, the next key comes from that table again, without
//     the prefix, for repeat-time (initial-repeat-time for the first
//     repeat, if it isn't 0); the pending prefix shows meanwhile. Each
//     repeatable key run in that time starts the time again.
//   - A key that isn't repeatable there (bound without -r, or not bound)
//     ends the repeat and is handled as if nothing were pending: by an
//     open overlay (help, the prompt), a pane mode, the root table, the
//     pane, or as the prefix again. So prefix then the prefix sends it.
//   - repeat-time 0 means no repeat.
//
// The repeat ends when its time is up, and with any key; a binding that
// opens an overlay or detaches starts none. setOverlay resets the table,
// so the repeat is over then too.

// repeatState is the repeat in progress.
type repeatState struct {
	active bool   // a repeat started in table and hasn't ended
	table  string // the table it repeats
	timer  *timer
}

// repeating reports whether the next key is a repeat: a repeat started
// and the client is still in its table (an overlay may have reset it).
func (c *Client) repeating() bool {
	return c.rep.active && c.table == c.rep.table && c.table != "root"
}

// repeatsKey reports whether k, during a repeat, has a repeatable
// binding in the repeat's table.
func (c *Client) repeatsKey(k uv.Key) bool {
	t := c.rep.table
	b := c.binding(t, c.keyName(k, func(n string) bool { return c.binding(t, n) != nil }))
	return b != nil && b.Repeat
}

// endRepeat ends any repeat, leaving the table as it is.
func (c *Client) endRepeat() {
	c.rep.timer.Stop()
	c.rep = repeatState{}
}

// startRepeat stays in table for the repeat time after a repeatable
// binding there ran (initial-repeat-time's, if set, unless again, a key
// in a repeat), or ends the repeat if the time is 0.
func (c *Client) startRepeat(table string, again bool) {
	ms := c.opt.Number("repeat-time")
	if !again {
		if first := c.opt.Number("initial-repeat-time"); first > 0 {
			ms = first
		}
	}
	c.endRepeat()
	if ms <= 0 {
		return
	}
	c.table, c.dirty = table, true
	c.rep.active, c.rep.table = true, table
	c.rep.timer = c.after(time.Duration(ms)*time.Millisecond, func() {
		c.rep.timer = nil
		if !c.rep.active {
			return
		}
		c.rep.active = false
		if c.table == c.rep.table && c.quit == nil {
			c.table, c.dirty = "root", true
		}
	})
}

// runTableBinding runs b, bound in table (not root), for the key k, and
// starts a repeat, or another (again: k came in a repeat), if b is
// repeatable and nothing it did replaced the keys' destination (an
// overlay, a detach).
func (c *Client) runTableBinding(table string, b *command.Binding, k uv.Key, again bool) {
	overlay := c.overlay
	c.runBinding(SrcKey, b, k)
	if b.Repeat && c.quit == nil && c.overlay == overlay && c.table == "root" {
		c.startRepeat(table, again)
	}
}
