package client

import (
	"strings"
	"testing"
	"testing/synctest"

	"github.com/RESPRiT/trex/internal/rex"
)

// luaKeymap binds keys to named Lua actions, in the shape a Rex server
// gave for init.lua's rex.bind("f6", "lp_pick"): on each key, the first
// binding is the one tried first.
const luaKeymap = `{
	"bindings": [
		{"keys": ["f6"], "action": "lp_pick", "source": "init.lua:3"},
		{"keys": ["f7"], "action": "lp_input", "args": {"n": 1}, "source": "init.lua:4"},
		{"keys": ["f8"], "action": "pane.split", "source": "init.lua:5"},
		{"keys": ["f9"], "action": "client.key.forward", "source": "init.lua:7"},
		{"keys": ["f9"], "action": "lp_pick", "source": "init.lua:6"},
		{"keys": ["f10"], "action": "pane.split", "source": "init.lua:9"},
		{"keys": ["f10"], "action": "lp_input", "source": "init.lua:8"},
		{"keys": ["f11"], "action": "lp_pick", "mode": "resize", "source": "init.lua:10"},
		{"keys": ["f12"], "action": "com.superlogical.terminal.reset", "source": "init.lua:11"},
		{"keys": ["ctrl+t", "x"], "action": "lp_pick", "source": "init.lua:12"},
		{"keys": ["ctrl+t"], "action": "lp_input", "source": "init.lua:13"},
		{"keys": ["ctrl+g"], "action": "lp_input", "source": "init.lua:14"},
		{"keys": ["f4"], "action": "com.superlogical.terminal.reset", "source": "init.lua:16"},
		{"keys": ["f4"], "action": "lp_pick", "source": "init.lua:15"}
	],
	"diagnostics": [],
	"actions": [
		{"name": "lp_pick", "kind": "lua", "title": "Pick"},
		{"name": "lp_input", "kind": "lua", "title": "Input"},
		{"name": "com.superlogical.terminal.reset", "kind": "block", "title": "Reset"}
	],
	"config": {"hash": "lua"}
}`

func actionJSON(action, args string) string {
	if args != "" {
		return `{"action":"` + action + `","args":` + args + `,"origin":"key","session_id":"sess"}`
	}
	return `{"action":"` + action + `","origin":"key","session_id":"sess"}`
}

// A key Rex binds alone to a named Lua action runs it with client.action;
// one bound to a Lua function, a client or block action, in a mode, or
// as part of a sequence goes to client.key as before. On each key the
// first binding trex can perform wins.
func TestRexLuaActionKey(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "ctrl+b")
		setKeymapNow(t, c, rec, luaKeymap)
		if got := rec.requestsOf("client.keymap"); len(got) == 0 || got[0] != `{"server_actions":"all"}` {
			t.Errorf("fetch %q", got)
		}
		for _, tc := range []struct {
			key  string
			want call
		}{
			{"F6", call{"client.action", actionJSON("lp_pick", "")}},
			{"F7", call{"client.action", actionJSON("lp_input", `{"n":1}`)}},
			{"F8", call{"client.key", keyJSON(t, "F8")}},
			{"F9", call{"client.key", keyJSON(t, "F9")}},
			{"F10", call{"client.action", actionJSON("lp_input", "")}},
			{"F11", call{"client.key", keyJSON(t, "F11")}},
			{"F12", call{"client.key", keyJSON(t, "F12")}},
			{"C-t", call{"client.key", keyJSON(t, "C-t")}},
			{"C-g", call{"client.action", actionJSON("lp_input", "")}},
			{"F4", call{"client.key", keyJSON(t, "F4")}}, // a block action above hides lp_pick
		} {
			rec.calls = nil
			press(c, tc.key)
			pump(c)
			checkCalls(t, tc.key, rec.calls, tc.want)
		}
		if c.viewCalls != 0 {
			t.Errorf("%d view calls still counted", c.viewCalls)
		}

		// Help marks the Lua actions that fire as it does Lua functions.
		for i, want := range map[int]string{0: "", 2: "client action: not in trex", 4: "hidden by a binding above",
			7: "mode resize: not in trex", 9: "key sequence: not in trex", 10: "hidden by a binding above",
			13: "hidden by a binding above"} {
			if got := c.rexStatus(c.keymap.bindings[i]); got != want {
				t.Errorf("binding %d marked %q, want %q", i, got, want)
			}
		}

		// The server refusing it, or the action failing, is flashed.
		rec.refuse["client.action"] = &rex.APIError{Code: "internal", Message: "init.lua:3: boom"}
		press(c, "F6")
		pump(c)
		c.handleAsyncErr(<-rec.asyncErrs)
		if !strings.Contains(c.message, "boom") {
			t.Errorf("message %q", c.message)
		}
		delete(rec.refuse, "client.action")

		// A keymap without the action runs nothing.
		setKeymapNow(t, c, rec, `{"bindings": [{"keys": ["f6"], "action": "lp_pick"}], "config": {"hash": "h2"}}`)
		rec.calls = nil
		press(c, "F6")
		checkCalls(t, "action not listed", rec.calls, call{"client.key", keyJSON(t, "F6")})
	})
}

// trex's own keys come first: a root binding, the prefix table, a pane
// mode, and an overlay take the key; send-prefix on a prefix Rex binds
// to a Lua action runs it.
func TestRexLuaActionKeyPriority(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := copyClient(t)
		logs := captureLog(t)
		mustBind(t, c, "root", "F6", "test-next-window")
		setKeymapNow(t, c, rec, luaKeymap)
		if got := c.rexStatus(c.keymap.bindings[0]); got != "shadowed by a trex root binding" {
			t.Errorf("root shadow mark %q", got)
		}
		if got := logs.matching("Rex binding f6"); len(got) != 1 || !strings.Contains(got[0], "root table binding for F6") {
			t.Errorf("shadow log %q", got)
		}
		for _, seq := range [][]string{{"F6"}, {"C-b", "F7"}, {"C-b", "?", "F7"}} {
			rec.calls = nil
			press(c, seq...)
			pump(c)
			for _, cl := range rec.calls {
				if cl.Method == "client.action" || cl.Method == "client.key" {
					t.Errorf("%q sent %v", seq, cl)
				}
			}
			if c.overlay != nil {
				c.clearOverlay(c.overlay)
			}
		}
		rec.calls = nil
		press(c, "C-b", "[", "F7")
		if c.paneModes["b0"] == nil {
			t.Error("not in copy mode")
		}
		for _, cl := range rec.calls {
			if cl.Method == "client.action" || cl.Method == "client.key" {
				t.Errorf("copy mode sent %v", cl)
			}
		}
	})
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "C-g")
		setKeymapNow(t, c, rec, luaKeymap)
		rec.calls = nil
		press(c, "C-g", "C-g")
		pump(c)
		checkCalls(t, "prefix twice", rec.calls, call{"client.action", actionJSON("lp_input", "")})
		if got := c.rexStatus(c.keymap.bindings[11]); got != "trex's prefix: press it twice" {
			t.Errorf("prefix mark %q", got)
		}
	})
}
