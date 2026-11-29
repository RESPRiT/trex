package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/keys"
)

// Rex's own key bindings (#27): the keymap client.keymap returns, kept to
// list in help (help.go) and to log the ones trex shadows.
//
// trex sends Rex every key that isn't its prefix, a binding in its root
// table, or a key for a pane mode, with client.key, where a Lua function
// bound to that one key sees it first. A key bound alone to a named Lua
// action (rex.bind("f6", "name") for a rex.action) doesn't reach the
// action that way: client.key gives it to the block and answers
// handled false, as for an unbound key. Running the action is the
// client's job, so trex runs it with client.action instead of sending
// the key (runRexAction); its prompts then come to trex (luaprompt.go).
// Nothing else in the keymap runs in trex: trex never sends a key
// sequence (client.key's prefix), and it performs none of a client's
// actions (pane.split and the like) or a block's (com.superlogical....).
// So a binding trex shadows is a single key bound to a Lua function (the
// keymap's client.key.forward) or a Lua action that is trex's prefix or
// a root table key.
//
// TODO: a key bound to a block action could run with client.action the
// same way; only Lua actions do.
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
	// Args are the action's arguments, as the binding gives them.
	Args json.RawMessage `json:"args"`
}

// keymapReply is the part of a client.keymap result trex uses.
type keymapReply struct {
	Bindings    []rexBinding `json:"bindings"`
	Diagnostics []struct {
		Severity string `json:"severity"`
		Source   string `json:"source"`
		Message  string `json:"message"`
	} `json:"diagnostics"`
	// Actions are the server's (server_actions all): those of kind lua
	// are the named Lua actions trex runs for a key; those of kind block
	// are blocks' actions and methods, which trex doesn't run but which
	// decide their key (setKeymap).
	Actions []struct {
		Name string `json:"name"`
		Kind string `json:"kind"`
	} `json:"actions"`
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
	// actions are the bindings, by the same names, of keys bound alone
	// to a named Lua action, which trex runs with client.action.
	actions map[string]rexBinding
	// lua are the names of the configuration file's Lua actions, block
	// those of blocks' actions and methods.
	lua, block map[string]bool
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
	request(c, "client.keymap", map[string]any{"server_actions": "all"}, func(r keymapReply, err error) {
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
	km.lua, km.block = map[string]bool{}, map[string]bool{}
	for _, a := range r.Actions {
		switch a.Kind {
		case "lua":
			km.lua[a.Name] = true
		case "block":
			km.block[a.Name] = true
		}
	}
	// The bindings come in the order to try them: on each key, the
	// first that trex can perform (a Lua function or action) is the one.
	// A block's action is available too, though trex doesn't run it: one
	// above decides the key, which goes to client.key as before. A
	// client action (pane.split), which trex doesn't offer, is skipped.
	// A sequence above a key's own binding hides an action's (Rex warns
	// of it), as trex sends no sequences; a Lua function's still gets
	// the key alone from client.key.
	km.forwards, km.actions = map[string]bool{}, map[string]rexBinding{}
	decided, seq := map[string]bool{}, map[string]bool{}
	for _, b := range r.Bindings {
		if b.Mode != "" || len(b.Keys) == 0 {
			continue
		}
		names, ok := keys.FromRex(b.Keys[0])
		if !ok {
			continue
		}
		n := names[0]
		switch {
		case len(b.Keys) > 1:
			// TODO: a sequence trex can't perform still hides a single-key action below it.
			// TODO: with a sequence, an action and a function stacked on one key, the function loses its unchanged passthrough (forKitty).
			seq[n] = true
		case decided[n]:
		case len(b.Keys) == 1 && km.block[b.Action]:
			decided[n] = true
		case !c.rexRuns(b):
		case b.Action == keymapForward:
			decided[n], km.forwards[n] = true, true
		default:
			decided[n] = true
			if !seq[n] {
				km.actions[n] = b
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

// rexRuns reports whether b can fire in trex, unless trex takes its key:
// a single key outside every mode, bound to a Lua function or action.
func (c *Client) rexRuns(b rexBinding) bool {
	return len(b.Keys) == 1 && b.Mode == "" && (b.Action == keymapForward || c.keymap.lua[b.Action])
}

// rexAction returns the binding of the named Lua action Rex binds k
// alone to, if it does: trex runs it rather than send k.
func (c *Client) rexAction(k uv.Key) (rexBinding, bool) {
	b, ok := c.keymap.actions[keys.Name(k)]
	return b, ok
}

// runRexAction runs b's Lua action with client.action, as Rex.app does
// for its key: on the session's focused block, as client.key would send
// the key, once trex's window is the session's (assertWin); a window
// the action switches the session to becomes trex's (followAction). A
// view-changing call (goView), since the action may change the layout. It has no timeout of trex's: the server ends an action
// after 30 s, and one may wait that long on its prompt. The server's
// refusal or the action's error is flashed (handleAsyncErr).
//
// TODO: the client actions the action asks for (rex.client.queue) are
// only logged; trex performs none of a client's actions.
func (x *Ctx) runRexAction(b rexBinding) {
	p := map[string]any{"action": b.Action, "origin": "key", "session_id": x.c.session}
	if len(b.Args) > 0 && string(b.Args) != "null" {
		p["args"] = b.Args
	}
	from := x.c.win
	x.goViewAsserted("client.action", p, func(result json.RawMessage, err error) {
		if err != nil {
			return
		}
		x.c.followAction(from)
		var r struct {
			ClientActions []struct {
				Action string `json:"action"`
			} `json:"client_actions"`
		}
		if json.Unmarshal(result, &r) == nil {
			for _, a := range r.ClientActions {
				log.Printf("Rex action %s asked for client action %s: not in trex", rexText(b.Action), rexText(a.Action))
			}
		}
	})
}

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
// bound to a Lua function or action (rexRuns): shadowPrefix or
// shadowRoot, and the key's name. It is shadowNone for any other
// binding, which can't fire in trex anyway.
func (c *Client) rexShadow(b rexBinding) (shadow, string) {
	if !c.rexRuns(b) {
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
//
// TODO: a Lua function's binding is shown as firing when an action above it on its key is what runs.
// TODO: the prefix check precedes the hidden check, so an action hidden by a sequence shows "press it twice".
// TODO: an action on a key trex can't name is shown as "hidden by a binding above".
// TODO: "client action: not in trex" also labels block actions and unknown names.
// TODO: the shadow log's "press it twice to send it to Rex" reads oddly for an action, which trex runs.
func (c *Client) rexStatus(b rexBinding) string {
	switch {
	case b.Mode != "":
		return "mode " + rexText(b.Mode) + ": not in trex"
	case len(b.Keys) != 1:
		return "key sequence: not in trex"
	case !c.rexRuns(b):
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
	if b.Action != keymapForward {
		if ab, ok := c.keymap.actions[name]; !ok || ab.Source != b.Source || ab.Action != b.Action {
			return "hidden by a binding above"
		}
		return ""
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
