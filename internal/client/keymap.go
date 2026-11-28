package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"

	"github.com/RESPRiT/trex/internal/keys"
)

// Rex's own key bindings (#27): the keymap client.keymap returns, kept to
// list in help (help.go) and to log the ones trex shadows.
//
// trex sends Rex every key that isn't its prefix, a binding in its root
// table, or a key for a pane mode, with client.key, where a Lua function
// bound to that one key sees it first. Nothing else in the keymap runs
// in trex: trex never sends a key sequence (client.key's prefix), and it
// performs none of a client's actions (pane.split and the like). So a
// binding trex shadows is a single key bound to a Lua function (the
// keymap's client.key.forward) that is trex's prefix or a root table key.
//
// The keymap is fetched when the loop starts, again after every
// reconnect (the server may have restarted), and when the server says it
// changed (keymap_changed, sent after server.config_reload) with a hash
// other than the one kept.

// keymapForward is the action of a key bound to a Lua function.
const keymapForward = "client.key.forward"

// rexBinding is one binding of a client.keymap result.
type rexBinding struct {
	Keys   []string `json:"keys"`
	Action string   `json:"action"`
	Source string   `json:"source"`
	Mode   string   `json:"mode"`
}

// keymapReply is the part of a client.keymap result trex uses.
type keymapReply struct {
	Bindings    []rexBinding `json:"bindings"`
	Diagnostics []struct {
		Severity string `json:"severity"`
		Source   string `json:"source"`
		Message  string `json:"message"`
	} `json:"diagnostics"`
	Config struct {
		Path string `json:"path"`
		Hash string `json:"hash"`
	} `json:"config"`
}

// keymapState is the keymap trex last fetched. Loop only.
type keymapState struct {
	fetched  bool // a fetch has succeeded
	bindings []rexBinding
	hash     string // the config file's, as the result gave it
	path     string // the config file's
	// inflight is set while a fetch is out, for the session state it
	// was made in (request drops a reply that comes after the state is
	// replaced, so a fetch from an older state no longer counts); again
	// asks for another fetch once it lands. There is at most one fetch
	// out, so replies can't arrive out of order.
	inflight *sessionState
	again    bool
	// failed is set when the last fetch failed: list-keys tries again.
	failed bool
	// forwards are the names (keys.FromRex's first, the kitty
	// protocol's) of the keys bound alone to a Lua function, which must
	// reach Rex as they are (forKitty).
	forwards map[string]bool
	// logged is what the last fetch logged, so a fetch that finds the
	// same logs nothing.
	logged []string
	// diag are the last fetch's diagnostics, as logged.
	diag []string
}

// fetchKeymap asks the server for this client's keymap, or, if a fetch
// is already out, for one more once it lands. It is not the user using
// the client (it claims nothing), and its errors are only logged: a
// failed fetch leaves the keymap kept as it was, and is tried again when
// list-keys next opens help.
func (c *Client) fetchKeymap() {
	km := &c.keymap
	if km.inflight != nil && km.inflight == c.sessionState {
		km.again = true
		return
	}
	km.inflight, km.again = c.sessionState, false
	request(c, "client.keymap", map[string]any{"server_actions": "none"}, func(r keymapReply, err error) {
		km.inflight = nil
		switch {
		case err == nil:
			km.failed = false
			c.setKeymap(r)
		case errors.Is(err, errConnReplaced), c.ctx.Err() != nil:
			// reattach asks again; an ended loop needs nothing
		default:
			km.failed = true
			log.Printf("client.keymap: %v", err)
		}
		if km.again {
			c.fetchKeymap()
		}
	})
}

// setKeymap keeps r, logs its problems and what trex shadows if they
// differ from the last fetch's, and refreshes help if it is open.
func (c *Client) setKeymap(r keymapReply) {
	km := &c.keymap
	km.fetched, km.bindings, km.hash, km.path = true, r.Bindings, r.Config.Hash, r.Config.Path
	km.forwards = map[string]bool{}
	for _, b := range r.Bindings {
		if len(b.Keys) == 1 && b.Action == keymapForward && b.Mode == "" {
			if names, ok := keys.FromRex(b.Keys[0]); ok {
				km.forwards[names[0]] = true
			}
		}
	}
	km.diag = nil
	for _, d := range r.Diagnostics {
		where := ""
		if d.Source != "" {
			where = rexText(d.Source) + ": "
		}
		km.diag = append(km.diag, fmt.Sprintf("Rex keymap %s: %s%s", rexText(d.Severity), where, rexText(d.Message)))
	}
	c.logKeymap()
	if h, ok := c.overlay.(*Help); ok {
		h.build(c)
	}
}

// logKeymap logs the keymap's problems and the bindings trex shadows, if
// they differ from what was logged last: after a fetch, and when the
// prefix or the root table changes (relogKeymap).
func (c *Client) logKeymap() {
	km := &c.keymap
	lines := slices.Clone(km.diag)
	for _, b := range km.bindings {
		var what string
		switch sh, name := c.rexShadow(b); sh {
		case shadowPrefix:
			// send-prefix sends it on with client.key, so the binding
			// fires when the prefix is pressed twice.
			what = "is taken by trex's prefix key " + name + ": press it twice to send it to Rex"
		case shadowPrefixAlias:
			what = "is taken by trex's prefix key " + name
		case shadowRoot:
			what = "is shadowed by trex's root table binding for " + name
		default:
			continue
		}
		lines = append(lines, fmt.Sprintf("Rex binding %s (%s) %s", rexText(b.Keys[0]), rexText(b.Source), what))
	}
	if !slices.Equal(lines, km.logged) {
		for _, l := range lines {
			log.Print(l)
		}
		km.logged = lines
	}
}

// rexForwards reports whether Rex binds the key named name (keys.Name)
// alone to a Lua function.
func (c *Client) rexForwards(name string) bool { return c.keymap.forwards[name] }

// keymapChanged handles keymap_changed: a new hash means a new keymap.
func (c *Client) keymapChanged(payload json.RawMessage) {
	var p struct {
		Hash string `json:"hash"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		log.Printf("keymap_changed: %v", err)
		return
	}
	if !c.keymap.fetched || p.Hash != c.keymap.hash {
		c.fetchKeymap()
	}
}

// rexShadow reports what of trex's takes b's key, if b is a single key
// bound to a Lua function: shadowPrefix or shadowRoot, and the key's
// name. It is shadowNone for any other binding, which can't fire in trex
// anyway.
func (c *Client) rexShadow(b rexBinding) (shadow, string) {
	if len(b.Keys) != 1 || b.Action != keymapForward || b.Mode != "" {
		return shadowNone, ""
	}
	names, ok := keys.FromRex(b.Keys[0])
	if !ok {
		return shadowNone, ""
	}
	// A press may have any of the names, depending on how the terminal
	// encodes it: trex shadows the binding if it takes any of them.
	for i, name := range names {
		if name != c.prefixName && name == c.prefix2Name {
			return shadowPrefixAlias, name // pressed twice, prefix2 isn't sent on
		}
		if name == c.prefixName {
			// send-prefix sends the prefix's own key, which reaches the
			// binding only if it is the key the binding is on, not a key
			// the legacy encoding gives the same byte.
			if i == 0 {
				return shadowPrefix, name
			}
			return shadowPrefixAlias, name
		}
	}
	for _, name := range names {
		if c.binding("root", name) != nil {
			return shadowRoot, name
		}
	}
	return shadowNone, names[0]
}

// shadow is what of trex's takes a key Rex binds.
type shadow int

const (
	shadowNone        shadow = iota
	shadowPrefix             // trex's prefix key, which pressed twice reaches the binding
	shadowPrefixAlias        // trex's prefix key, by another name for the press: pressed twice it doesn't
	shadowRoot               // a binding in trex's root table
)

// rexStatus is what help says of b: why it doesn't fire in trex, or "".
func (c *Client) rexStatus(b rexBinding) string {
	switch {
	case b.Mode != "":
		return "mode " + rexText(b.Mode) + ": not in trex"
	case len(b.Keys) != 1:
		return "key sequence: not in trex"
	case b.Action != keymapForward:
		return "client action: not in trex"
	}
	sh, name := c.rexShadow(b)
	switch sh {
	case shadowPrefix:
		return "trex's prefix: press it twice"
	case shadowPrefixAlias:
		return "taken by trex's prefix"
	case shadowRoot:
		return "shadowed by a trex root binding"
	}
	if name != "" {
		if k, err := keys.Parse(name); err == nil {
			if _, ok := keys.Translate(k, "press"); !ok {
				return "trex can't send this key"
			}
		}
	}
	return ""
}
