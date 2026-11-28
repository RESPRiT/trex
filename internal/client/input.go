package client

import (
	"io"
	"log"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/keys"
)

func (c *Client) readInput() {
	var dec uv.EventDecoder
	buf := make([]byte, 4096)
	var pending []byte
	for {
		n, err := c.in.Read(buf)
		if err != nil {
			if err != io.EOF {
				log.Printf("stdin: %v", err)
			}
			c.inputCh <- uv.KeyPressEvent{Code: -1}
			return
		}
		pending = append(pending, buf[:n]...)
		for len(pending) > 0 {
			k, ev := dec.Decode(pending)
			if k == 0 {
				break
			}
			pending = pending[k:]
			if multi, ok := ev.(uv.MultiEvent); ok {
				for _, e := range multi {
					c.inputCh <- e
				}
			} else if ev != nil {
				c.inputCh <- ev
			}
		}
		pending = nil
	}
}

func (c *Client) handleInput(ev uv.Event) {
	k, isKey := ev.(uv.KeyPressEvent)
	if isKey && k.Code == -1 {
		c.quit = errDetached
		return
	}
	c.clearMessage(ev)
	// A pending key table takes the next key before the overlay, so the
	// prefix works over an overlay that lets the prefix key through.
	if o := c.overlay; o != nil && !(isKey && c.table != "root") && o.Event(c, ev) {
		c.dirty = true
		return
	}
	switch e := ev.(type) {
	case uv.KeyPressEvent:
		c.handleKey(uv.Key(e))
	case uv.PasteEvent:
		if block := c.focused(); block != "" && c.paneModes[block] == nil {
			c.use()
			c.link.Go("block.event", map[string]any{
				"session_id": c.session,
				"block_id":   block,
				"event":      map[string]any{"type": "paste", "payload": map[string]string{"text": e.Content}},
			})
		}
	}
}

// handleKey dispatches a key like tmux's server_client_key_callback. A
// pending table (after the prefix) gets the key; otherwise the prefix
// switches to the prefix table, and the key goes to the focused pane's
// mode table if it has a mode, else the root table. Only the root table
// forwards unbound keys to the pane.
func (c *Client) handleKey(k uv.Key) {
	name := keys.Name(k)
	if c.table != "root" {
		b := c.binding(c.table, name)
		c.table = "root"
		c.dirty = true
		if b == nil {
			c.flash("unknown command: " + k.String())
			return
		}
		c.runBinding(SrcKey, b, k)
		return
	}
	if name == c.prefixName {
		c.table = "prefix"
		c.dirty = true
		return
	}
	if m := c.paneModes[c.focused()]; m != nil {
		if b := c.binding(m.Table(), name); b != nil {
			c.runBinding(SrcModeKey, b, k)
		}
		return
	}
	if b := c.binding("root", name); b != nil {
		c.runBinding(SrcKey, b, k)
		return
	}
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
		return
	}
	c.link.Go("client.key", map[string]any{"session_id": c.session, "key": ev})
}
