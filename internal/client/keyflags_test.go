package client

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/input"
	"github.com/RESPRiT/trex/internal/keys"
)

// parsed runs seq, a terminal's bytes for one key press, through trex's
// input parser.
func parsed(t *testing.T, seq string) uv.Key {
	t.Helper()
	var p input.Parser
	at := time.Unix(0, 0)
	evs := append(p.Feed([]byte(seq), at), p.Expire(at.Add(time.Second))...)
	if len(evs) != 1 {
		t.Fatalf("%q parsed as %v", seq, evs)
	}
	k, ok := evs[0].(uv.KeyPressEvent)
	if !ok {
		t.Fatalf("%q parsed as %T", seq, evs[0])
	}
	return uv.Key(k)
}

var legacySpecial = map[rune]string{
	uv.KeyUp: "\x1b[A", uv.KeyDown: "\x1b[B", uv.KeyRight: "\x1b[C", uv.KeyLeft: "\x1b[D",
	uv.KeyHome: "\x1b[H", uv.KeyEnd: "\x1b[F", uv.KeyPgUp: "\x1b[5~", uv.KeyPgDown: "\x1b[6~",
	uv.KeyEnter: "\r", uv.KeyBackspace: "\x7f", uv.KeyEscape: "\x1b", uv.KeyTab: "\t",
}

var csiFinal = map[rune]string{uv.KeyUp: "A", uv.KeyDown: "B", uv.KeyRight: "C", uv.KeyLeft: "D", uv.KeyHome: "H", uv.KeyEnd: "F"}

// usShifted maps a character shift types on a US keyboard to the key's
// own character.
var usUnshifted = map[rune]rune{
	'~': '`', '!': '1', '@': '2', '#': '3', '$': '4', '%': '5', '^': '6', '&': '7', '*': '8', '(': '9', ')': '0',
	'_': '-', '+': '=', '{': '[', '}': ']', '|': '\\', ':': ';', '"': '\'', '<': ',', '>': '.', '?': '/',
}

// otherBase is a base-layout key other than r, as a layout that has r's
// character on another key reports it.
func otherBase(r rune) rune {
	if r == 'q' {
		return 'w'
	}
	return 'q'
}

// terminalForms returns the bytes terminals send for the key named name:
// a legacy terminal's; the kitty keyboard protocol's with trex's flags (1
// and 4, alternate keys), with caps lock on, with a base-layout key (a
// layout that has the character on another key), with the shifted key,
// and as report-all-keys sends text keys; and, for ctrl and a letter, a
// non-Latin layout's key at that letter.
func terminalForms(t *testing.T, name string) []string {
	t.Helper()
	k, err := keys.Parse(name)
	if err != nil {
		t.Fatal(err)
	}
	ctrl, alt, shift := k.Mod&uv.ModCtrl != 0, k.Mod&uv.ModAlt != 0, k.Mod&uv.ModShift != 0
	if !ctrl && !alt {
		if k.Text == " " {
			return []string{" ", "\x1b[32u", "\x1b[32::113u"}
		}
		if k.Text != "" {
			// Text keys are text in both, and as report-all-keys sends them.
			r := []rune(k.Text)[0]
			if u, ok := usUnshifted[r]; ok {
				return []string{k.Text, fmt.Sprintf("\x1b[%d:%d;2u", u, r), fmt.Sprintf("\x1b[%d:%d:%d;2u", u, r, otherBase(u))}
			}
			if unicode.IsUpper(r) {
				l := unicode.ToLower(r)
				return []string{k.Text, fmt.Sprintf("\x1b[%d:%d;2u", l, r), fmt.Sprintf("\x1b[%d:%d:%d;2u", l, r, otherBase(l)), fmt.Sprintf("\x1b[%d:%d;66u", l, r)}
			}
			return []string{k.Text, fmt.Sprintf("\x1b[%du", r), fmt.Sprintf("\x1b[%d::%du", r, otherBase(r))}
		}
		seq, ok := legacySpecial[k.Code]
		if !ok || shift {
			t.Fatalf("%s: no encoding", name)
		}
		if k.Code == uv.KeyEscape {
			return []string{seq, "\x1b[27u", "\x1b[27;65u"}
		}
		return []string{seq}
	}
	m := 1
	if shift {
		m++
	}
	if alt {
		m += 2
	}
	if ctrl {
		m += 4
	}
	if f, ok := csiFinal[k.Code]; ok {
		seq := fmt.Sprintf("\x1b[1;%d%s", m, f)
		return []string{seq, seq}
	}
	var legacy, code string
	var base rune
	switch {
	case k.Code == uv.KeyEscape && alt && !ctrl:
		legacy, code = "\x1b\x1b", "27"
	case k.Code < 0x80 && unicode.IsLower(k.Code) && ctrl && !shift:
		legacy, code, base = string(rune(k.Code&0x1f)), fmt.Sprint(k.Code), otherBase(k.Code)
	case k.Code == '[' && ctrl && !shift:
		legacy, code, base = "\x1b", "91", 'q'
	case k.Code < 0x80 && unicode.IsDigit(k.Code) && alt && !ctrl && !shift:
		legacy, code = "\x1b"+string(k.Code), fmt.Sprint(k.Code)
	case k.Code < 0x80 && unicode.IsLower(k.Code) && alt && !ctrl:
		legacy, code, base = "\x1b"+string(k.Code), fmt.Sprint(k.Code)+":", otherBase(k.Code)
		if shift {
			legacy, code = "\x1b"+string(unicode.ToUpper(k.Code)), fmt.Sprintf("%d:%d", k.Code, unicode.ToUpper(k.Code))
		}
	default:
		t.Fatalf("%s: no encoding", name)
	}
	if alt && ctrl {
		legacy = "\x1b" + legacy
	}
	forms := []string{legacy, fmt.Sprintf("\x1b[%s;%du", strings.TrimSuffix(code, ":"), m), fmt.Sprintf("\x1b[%s;%du", strings.TrimSuffix(code, ":"), m+64)}
	if base != 0 {
		if !strings.Contains(code, ":") {
			code += ":"
		}
		forms = append(forms, fmt.Sprintf("\x1b[%s:%d;%du", code, base, m))
		if ctrl && unicode.IsLower(k.Code) {
			forms = append(forms, fmt.Sprintf("\x1b[%d::%d;%du", 'ж', k.Code, m)) // a Russian key at that letter
		}
	}
	return forms
}

// Every default key binding fires for each way a terminal sends its key,
// legacy or kitty, with or without caps lock, alternate keys or a base-
// layout key: the table lookup uses the press's name, which alternate
// keys don't change. A legacy encoding that sends another key's bytes
// (ctrl+[ is Escape) finds that key's binding, which must do the same.
// A Latin letter outside ASCII with a base-layout key, and super, fire
// none.
func TestDefaultBindingsAllForms(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	n := 0
	for _, table := range c.tables.Names() {
		for _, b := range c.tables.Find(table).List() {
			if _, mouse := keys.ParseMouse(b.Key); mouse {
				continue
			}
			for _, seq := range terminalForms(t, b.Key) {
				name := keys.Name(parsed(t, seq))
				got := c.binding(table, name)
				if got == nil || got.Cmds.String() != b.Cmds.String() {
					t.Errorf("%s %s: %q is %s, bound to %+v", table, b.Key, seq, name, got)
				}
				n++
			}
		}
		for _, seq := range []string{
			"\x1b[252::91;5u",   // German ctrl+ü, on the [ key: not C-[
			"\x1b[246::59;5u",   // German ctrl+ö, on the ; key
			"\x1b[233:50;6u",    // French ctrl+shift+é: not C-2
			"\x1b[241::59;5u",   // Spanish ctrl+ñ
			"\x1b[252::106;3u",  // alt+ü on the j key: not M-j
			"\x1b[1086::106;3u", // Russian alt+о on the j key: not M-j
			"\x1b[98;13u",       // ctrl+super+b
			"\x1b[106;11u",      // alt+super+j
			"\x1b[99;13u",       // ctrl+super+c
			"\x1b[98:66;14u",    // ctrl+shift+super+b
		} {
			name := keys.Name(parsed(t, seq))
			if got := c.binding(table, name); got != nil {
				t.Errorf("%s: %q is %s, bound to %+v", table, seq, name, got)
			}
		}
	}
	if n < 250 {
		t.Errorf("only %d forms checked", n)
	}
}

// The prefix fires for a non-Latin layout's key at its position (the
// base-layout key, which trex's kitty flags ask for): ctrl+и or ctrl+б
// with B as the base key. So does -prefix C-и, the key's own name, which
// was the only spelling on such a layout before: a name bound nowhere
// falls back to it. Pressed twice, either prefix sends the press on.
func TestPrefixNonLatin(t *testing.T) {
	for _, tc := range []struct{ prefix, seq string }{
		{"C-b", "\x1b[1080::98;5u"}, {"C-b", "\x1b[1073::98;5u"}, {"C-b", "\x1b[1080::98;69u"},
		{"C-и", "\x1b[1080::98;5u"}, {"C-и", "\x1b[1080;5u"}, {"C-и", "\x1b[1080::98;69u"},
	} {
		c, rec := testClient(t, tc.prefix)
		c.handleInput(uv.KeyPressEvent(parsed(t, tc.seq)))
		if c.table != "prefix" || len(rec.calls) != 0 {
			t.Fatalf("%s %q: table %q, calls %v", tc.prefix, tc.seq, c.table, rec.calls)
		}
		c.handleInput(uv.KeyPressEvent(parsed(t, "c")))
		checkCalls(t, fmt.Sprintf("%s %q c", tc.prefix, tc.seq), rec.calls, call{"session.new_window", `{"layout":` + shellJSON + `,"session_id":"sess"}`})
		rec.calls = nil
		c.handleInput(uv.KeyPressEvent(parsed(t, tc.seq)))
		c.handleInput(uv.KeyPressEvent(parsed(t, tc.seq)))
		if c.table != "root" || len(rec.calls) != 1 || rec.calls[0].Method != "client.key" {
			t.Errorf("%s %q twice: table %q, calls %v", tc.prefix, tc.seq, c.table, rec.calls)
		}
	}
	// The prefix, by either name, wins before any table: in copy mode,
	// ctrl+и with -prefix C-и is the prefix, not copy mode's C-b (page
	// up), as ctrl+b is with -prefix C-b; and before a root binding on C-b.
	for _, prefix := range []string{"C-и", "C-b"} {
		c := copyClientPrefix(t, prefix)
		c.handleKey(parsed(t, "\x1b[1080::98;5u"))
		c.handleKey(parsed(t, "["))
		m := copyModeOf(t, c, "b0")
		press(c, "C-f")
		oy, _ := m.v.Position()
		c.handleKey(parsed(t, "\x1b[1080::98;5u"))
		if c.table != "prefix" {
			t.Errorf("prefix %s in copy mode: table %q", prefix, c.table)
		}
		if now, _ := m.v.Position(); now != oy {
			t.Errorf("prefix %s in copy mode: paged from %d to %d", prefix, oy, now)
		}
	}
	c, rec := testClient(t, "C-и")
	if err := bindKey(c.tables, "root", "C-b", "next-window", ""); err != nil {
		t.Fatal(err)
	}
	c.handleKey(parsed(t, "\x1b[1080::98;5u"))
	if c.table != "prefix" || len(rec.calls) != 0 {
		t.Errorf("root C-b with prefix C-и: table %q, calls %v", c.table, rec.calls)
	}
	if !c.isPrefix(parsed(t, "\x1b[1080::98;5u")) || !c.isPrefix(parsed(t, "\x1b[1080;5u")) || c.isPrefix(parsed(t, "\x1b[98;5u")) {
		t.Error("isPrefix")
	}
	// Without a prefix on either name, copy mode's C-b gets ctrl+и.
	c2 := copyClientPrefix(t, "C-a")
	press(c2, "C-a", "[")
	if got := c2.keyName(parsed(t, "\x1b[1080::98;5u"), c2.boundNow); got != "C-b" {
		t.Errorf("copy mode: %s", got)
	}
}

// copyClientPrefix is copyClient with prefix as the prefix.
func copyClientPrefix(t *testing.T, prefix string) *Client {
	t.Helper()
	c, _ := testClient(t, prefix)
	addDrawer(t, c)
	c.panes["b0"] = &paneState{p: historyPane(t, "b0", "line", 30)}
	return c
}

// sentKey is the key event of the last client.key sent.
func sentKey(t *testing.T, rec *fakeLink) keys.Event {
	t.Helper()
	for i := len(rec.calls) - 1; i >= 0; i-- {
		if rec.calls[i].Method == "client.key" {
			var p struct {
				Key keys.Event `json:"key"`
			}
			json.Unmarshal([]byte(rec.calls[i].Payload), &p)
			return p.Key
		}
	}
	t.Fatal("no client.key sent")
	return keys.Event{}
}

// A shifted key under ctrl, reported with its alternates, reaches a legacy
// program as a legacy terminal sends it and a kitty-protocol program as
// the terminal reported it; a key Rex binds goes as reported to both.
func TestForKittyAlternates(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := testClient(t, "ctrl+b")
		p := sizedPane(t, "b0", 20, 5, "x")
		c.panes["b0"].p = p
		type want struct{ key, mods, text string }
		check := func(what, seq string, w want) {
			t.Helper()
			c.handleInput(uv.KeyPressEvent(parsed(t, seq)))
			if ev := sentKey(t, rec); ev.Key != w.key || ev.Mods != w.mods || ev.Text != w.text {
				t.Errorf("%s %q: %+v, want %+v", what, seq, ev, w)
			}
		}
		legacy := map[string]want{
			"\x1b[97:65;6u":    {"key_a", "ctrl", ""},
			"\x1b[50:64;6u":    {"space", "ctrl", ""},
			"\x1b[49:33;6u":    {"digit_1", "shift+ctrl", ""},
			"\x1b[45:95;6u":    {"minus", "shift+ctrl", "_"},
			"\x1b[46:62;4u":    {"period", "shift+alt", ">"},
			"\x1b[105:73;6u":   {"tab", "", ""},
			"\x1b[105;7u":      {"tab", "alt", ""},
			"\x1b[97:65;14u":   {"key_a", "shift+ctrl+super", ""},
			"\x1b[122::121;5u": {"key_z", "ctrl", ""},
			"\x1b[1089::99;5u": {"key_c", "ctrl", ""},
			"\x1b[246::59;5u":  {"unidentified", "ctrl", "ö"},
		}
		for seq, w := range legacy {
			check("legacy", seq, w)
		}
		p.Term.VTWrite([]byte("\x1b[>5u")) // the program asks for the kitty protocol
		kitty := map[string]want{
			"\x1b[97:65;6u":     {"key_a", "shift+ctrl", "A"},
			"\x1b[50:64;6u":     {"digit_2", "shift+ctrl", "@"},
			"\x1b[49:33;6u":     {"digit_1", "shift+ctrl", "!"},
			"\x1b[105:73;6u":    {"key_i", "shift+ctrl", "I"},
			"\x1b[122::121;5u":  {"key_y", "ctrl", ""}, // the base-layout key
			"\x1b[46:62:101;4u": {"key_e", "shift+alt", ">"},
		}
		for seq, w := range kitty {
			check("kitty", seq, w)
		}
		p.Term.VTWrite([]byte("\x1b[<u")) // legacy again
		setKeymapNow(t, c, rec, `{"bindings": [{"keys": ["ctrl+shift+a"], "action": "client.key.forward"},
			{"keys": ["ctrl+shift+2"], "action": "client.key.forward"}], "config": {"hash": "h"}}`)
		check("Rex-bound", "\x1b[97:65;6u", want{"key_a", "shift+ctrl", "A"})
		check("Rex-bound", "\x1b[50:64;6u", want{"digit_2", "shift+ctrl", "@"})
		check("unbound", "\x1b[101:69;6u", want{"key_e", "ctrl", ""})
	})
}
