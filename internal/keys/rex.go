package keys

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// Rex writes a key in its keymap (client.keymap) as modifiers and a key
// joined by +, in the order ctrl, alt, shift, cmd: ctrl+b, alt+shift+left,
// ctrl++. The key is a character (b, 1, /), a name (enter, esc, pageup,
// f5, up), or a physical key in brackets by its W3C code ([KeyA],
// [Digit1], [Minus]). A character key follows the keyboard layout and
// matches on the character the key types without shift, so shift+5 is
// the key that types % on a US keyboard.

// rexMods are Rex's modifier names, with the aliases its config file
// accepts, as tmux prefixes.
var rexMods = map[string]string{
	"ctrl": "C-", "alt": "M-", "opt": "M-", "shift": "S-", "cmd": "Super-", "super": "Super-", "meta": "Super-",
}

// rexNames are Rex's key names that keys.Parse doesn't read as the same
// key.
var rexNames = map[string]string{
	"pageup": "PPage", "pagedown": "NPage", "esc": "Escape",
}

// rexCodes are the W3C codes of physical keys, other than KeyA-KeyZ,
// Digit0-Digit9 and F1-F63, that a US keyboard has, as the character or
// key name they stand for.
var rexCodes = map[string]string{
	"Backquote": "`", "Minus": "-", "Equal": "=", "BracketLeft": "[", "BracketRight": "]",
	"Backslash": `\`, "Semicolon": ";", "Quote": "'", "Comma": ",", "Period": ".", "Slash": "/",
	"Space": "Space", "Enter": "Enter", "Tab": "Tab", "Escape": "Escape", "Backspace": "BSpace",
	"Delete": "DC", "Insert": "IC", "Home": "Home", "End": "End", "PageUp": "PPage", "PageDown": "NPage",
	"ArrowUp": "Up", "ArrowDown": "Down", "ArrowLeft": "Left", "ArrowRight": "Right",
}

// usShifted maps an unshifted US character to the one shift gives.
var usShifted = map[byte]byte{
	'`': '~', '1': '!', '2': '@', '3': '#', '4': '$', '5': '%', '6': '^', '7': '&', '8': '*', '9': '(', '0': ')',
	'-': '_', '=': '+', '[': '{', ']': '}', '\\': '|', ';': ':', '\'': '"', ',': '<', '.': '>', '/': '?',
}

// FromRex returns every name (Name) a press of the key Rex writes as s,
// one element of a binding's keys, can have, assuming a US layout as
// Translate does: the name of the press in the kitty keyboard protocol
// first, then any other name the legacy encodings give it. ctrl+i is C-i
// in the kitty protocol but Tab in the legacy encoding, which sends the
// same byte for both; alt+shift+1 is M-S-1 in the kitty protocol and M-!
// in the legacy one, which sends the shifted character. ok is false for a
// key it can't name: an unknown modifier or key, or a character Rex
// wouldn't write, such as % (Rex writes shift+5) or an uppercase letter.
func FromRex(s string) (names []string, ok bool) {
	parts := strings.Split(s, "+")
	if strings.HasSuffix(s, "++") || s == "+" {
		// The plus key: the last part is empty, and so is the one
		// before it for a modified plus.
		parts = append(parts[:len(parts)-2], "+")
	}
	k := parts[len(parts)-1]
	seen := map[string]bool{}
	for _, m := range parts[:len(parts)-1] {
		p, ok := rexMods[m]
		if !ok || seen[p] {
			return nil, false
		}
		seen[p] = true
	}
	key, ok := rexKey(k)
	if !ok {
		return nil, false
	}
	var mods strings.Builder // in Parse's order: shift goes in by key
	for _, p := range []string{"C-", "M-", "Super-"} {
		if seen[p] {
			mods.WriteString(p)
		}
	}
	chord := mods.Len() > 0
	add := func(spelling string) {
		if parsed, err := Parse(spelling); err == nil {
			if n := Name(parsed); !slices.Contains(names, n) {
				names = append(names, n)
			}
		}
	}
	shifted := usShifted[key[0]]
	switch {
	case seen["S-"] && len(key) == 1 && shifted != 0 && !chord:
		// Without ctrl or alt, both encodings send the character shift
		// types (Translate sends it back to Rex as shift and the key).
		add(string(shifted))
	case seen["S-"] && len(key) == 1 && shifted != 0:
		add(mods.String() + "S-" + key)      // the kitty protocol: the key and shift
		add(mods.String() + string(shifted)) // legacy: the shifted character
	case seen["S-"]:
		add(mods.String() + "S-" + key)
	default:
		add(mods.String() + key)
		if seen["C-"] && !seen["Super-"] {
			// The legacy encoding sends ctrl and a key as one control
			// character, which several keys share; alt puts ESC before it.
			base := key
			if k, err := Parse(key); err == nil {
				base = Name(k) // space is Space, backspace BSpace
			}
			if alias, ok := legacyCtrl[base]; ok {
				alt := ""
				if seen["M-"] {
					alt = "M-"
				}
				add(alt + alias)
			}
		}
	}
	if len(names) == 0 {
		return nil, false
	}
	return names, true
}

// legacyCtrl is what the legacy encoding sends for ctrl and a key, by
// the key, as the input parser names it: the control character's name
// where that isn't C- and the key. These follow xterm's.
var legacyCtrl = map[string]string{
	"i": "Tab", "m": "Enter", "[": "Escape", "3": "Escape",
	"2": "C-Space", "Space": "C-Space", "`": "C-Space",
	"4": `C-\`, "5": "C-]", "6": "C-^",
	"7": "C-_", "/": "C-_", "-": "C-_",
	"8": "BSpace", "BSpace": "C-h",
}

// rexKey returns the key Rex calls k, in Parse's spelling.
func rexKey(k string) (string, bool) {
	if code, found := strings.CutPrefix(k, "["); found && len(k) > 1 {
		code, found = strings.CutSuffix(code, "]")
		if !found {
			return "", false
		}
		if l, found := strings.CutPrefix(code, "Key"); found && len(l) == 1 && l[0] >= 'A' && l[0] <= 'Z' {
			return strings.ToLower(l), true
		}
		if d, found := strings.CutPrefix(code, "Digit"); found && len(d) == 1 && d[0] >= '0' && d[0] <= '9' {
			return d, true
		}
		if f, found := strings.CutPrefix(code, "F"); found && isFKey(f) {
			return "F" + f, true
		}
		n, ok := rexCodes[code]
		return n, ok
	}
	if r, n := utf8.DecodeRuneInString(k); n == len(k) && n > 0 {
		// One character: unshifted ASCII only, as Rex reads them.
		if r > ' ' && r < 0x7f && !(r >= 'A' && r <= 'Z') && !strings.ContainsRune(`~!@#$%^&*()_{}|:"<>?`, r) {
			return k, true
		}
		return "", false
	}
	if n, ok := rexNames[k]; ok {
		return n, true
	}
	switch k {
	case "enter", "tab", "space", "backspace", "delete", "insert", "home", "end", "up", "down", "left", "right":
		return k, true
	}
	if f, found := strings.CutPrefix(k, "f"); found && isFKey(f) {
		return "F" + f, true
	}
	return "", false
}

// isFKey reports whether s is the number of a function key, 1 to 63.
func isFKey(s string) bool {
	if s == "" || len(s) > 2 || s[0] == '0' {
		return false
	}
	n := 0
	for _, c := range []byte(s) {
		if c < '0' || c > '9' {
			return false
		}
		n = n*10 + int(c-'0')
	}
	return n >= 1 && n <= 63
}
