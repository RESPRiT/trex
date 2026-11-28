// Package keys translates keys read from the outer terminal into the key
// events Rex's client.key method takes: a W3C physical key code, modifiers,
// and text. A terminal reports characters, not physical keys, so the
// physical key is inferred assuming a US layout.
package keys

import (
	"fmt"
	"strings"
	"unicode"

	uv "github.com/charmbracelet/ultraviolet"
)

// Event is a key event in Rex's client.key shape.
type Event struct {
	Key                string `json:"key"`
	Mods               string `json:"mods"`
	ConsumedMods       string `json:"consumed_mods"`
	Text               string `json:"text"`
	UnshiftedCodepoint int    `json:"unshifted_codepoint"`
	Composing          bool   `json:"composing"`
	Action             string `json:"action"`
}

var special = map[rune]string{
	uv.KeyUp: "arrow_up", uv.KeyDown: "arrow_down", uv.KeyLeft: "arrow_left", uv.KeyRight: "arrow_right",
	uv.KeyInsert: "insert", uv.KeyDelete: "delete", uv.KeyHome: "home", uv.KeyEnd: "end",
	uv.KeyPgUp: "page_up", uv.KeyPgDown: "page_down",
	uv.KeyEnter: "enter", uv.KeyTab: "tab", uv.KeyBackspace: "backspace", uv.KeyEscape: "escape",
	uv.KeySpace:   "space",
	uv.KeyKpEnter: "numpad_enter", uv.KeyKpEqual: "numpad_equal", uv.KeyKpMultiply: "numpad_multiply",
	uv.KeyKpPlus: "numpad_add", uv.KeyKpComma: "numpad_comma", uv.KeyKpMinus: "numpad_subtract",
	uv.KeyKpDecimal: "numpad_decimal", uv.KeyKpDivide: "numpad_divide",
	uv.KeyKp0: "numpad_0", uv.KeyKp1: "numpad_1", uv.KeyKp2: "numpad_2", uv.KeyKp3: "numpad_3",
	uv.KeyKp4: "numpad_4", uv.KeyKp5: "numpad_5", uv.KeyKp6: "numpad_6", uv.KeyKp7: "numpad_7",
	uv.KeyKp8: "numpad_8", uv.KeyKp9: "numpad_9",
	uv.KeyKpUp: "numpad_up", uv.KeyKpDown: "numpad_down", uv.KeyKpLeft: "numpad_left", uv.KeyKpRight: "numpad_right",
	uv.KeyKpPgUp: "numpad_page_up", uv.KeyKpPgDown: "numpad_page_down", uv.KeyKpHome: "numpad_home",
	uv.KeyKpEnd: "numpad_end", uv.KeyKpInsert: "numpad_insert", uv.KeyKpDelete: "numpad_delete",
	uv.KeyKpBegin:  "numpad_begin",
	uv.KeyCapsLock: "caps_lock", uv.KeyScrollLock: "scroll_lock", uv.KeyNumLock: "num_lock",
	uv.KeyPrintScreen: "print_screen", uv.KeyPause: "pause", uv.KeyMenu: "context_menu",
	uv.KeyLeftShift: "shift_left", uv.KeyRightShift: "shift_right", uv.KeyLeftCtrl: "control_left",
	uv.KeyRightCtrl: "control_right", uv.KeyLeftAlt: "alt_left", uv.KeyRightAlt: "alt_right",
	uv.KeyLeftSuper: "meta_left", uv.KeyRightSuper: "meta_right",
}

// usKey maps a printable ASCII character to its physical key on a US
// keyboard and whether shift produces it.
func usKey(r rune) (code string, unshifted rune, shift bool) {
	switch {
	case r >= 'a' && r <= 'z':
		return "key_" + string(r), r, false
	case r >= 'A' && r <= 'Z':
		lr := unicode.ToLower(r)
		return "key_" + string(lr), lr, true
	case r >= '0' && r <= '9':
		return "digit_" + string(r), r, false
	}
	const plain = "`-=[]\\;',./"
	const shifted = "~_+{}|:\"<>?"
	names := []string{"backquote", "minus", "equal", "bracket_left", "bracket_right", "backslash", "semicolon", "quote", "comma", "period", "slash"}
	if i := strings.IndexRune(plain, r); i >= 0 {
		return names[i], r, false
	}
	if i := strings.IndexRune(shifted, r); i >= 0 {
		return names[i], rune(plain[i]), true
	}
	if i := strings.IndexRune(")!@#$%^&*(", r); i >= 0 {
		return "digit_" + string(rune('0'+i)), rune('0' + i), true
	}
	if r == ' ' {
		return "space", ' ', false
	}
	return "", 0, false
}

func modString(m uv.KeyMod) string {
	var parts []string
	if m&uv.ModShift != 0 {
		parts = append(parts, "shift")
	}
	if m&uv.ModCtrl != 0 {
		parts = append(parts, "ctrl")
	}
	if m&(uv.ModAlt|uv.ModMeta) != 0 {
		parts = append(parts, "alt")
	}
	if m&uv.ModSuper != 0 {
		parts = append(parts, "super")
	}
	return strings.Join(parts, "+")
}

// shiftedAlternate is the character k's key types with shift, when the
// terminal reported it (the kitty keyboard protocol's alternate keys) and
// shift is held, and 0 otherwise. Caps lock alone never counts as shift,
// and with super, hyper or meta held the shifted character isn't taken
// (nor the base-layout key: baseKey), so those keys go as they do
// without alternates.
func shiftedAlternate(k uv.Key, mods uv.KeyMod) rune {
	if mods&uv.ModShift == 0 || mods&(uv.ModSuper|uv.ModHyper|uv.ModMeta) != 0 || k.ShiftedCode == 0 || k.ShiftedCode == k.Code {
		return 0
	}
	return k.ShiftedCode
}

// nonLatinLetter reports whether r is a letter of a script other than
// Latin, such as Cyrillic, Greek, Hebrew or Arabic: with ctrl, such a
// key acts as the key at its position on a US keyboard, which the
// terminal reports as the base-layout key. A Latin letter (ö, é, ñ)
// stays itself.
func nonLatinLetter(r rune) bool {
	return r > unicode.MaxASCII && r <= unicode.MaxRune && unicode.IsLetter(r) && !unicode.Is(unicode.Latin, r)
}

// baseKey is the base-layout key k stands for under ctrl (see
// nonLatinLetter), or 0. With super, hyper or meta held it stands for
// none, as without alternates.
func baseKey(k uv.Key, mods uv.KeyMod) rune {
	if mods&uv.ModCtrl == 0 || mods&(uv.ModSuper|uv.ModHyper|uv.ModMeta) != 0 || !nonLatinLetter(k.Code) || k.BaseCode <= ' ' || k.BaseCode >= 0x7f {
		return 0
	}
	return unicode.ToLower(k.BaseCode)
}

// Translate converts a key from the outer terminal. ok is false for keys
// that can't be expressed.
//
// When the terminal reports alternate keys (trex asks for them), a key
// with shift held goes as the key the terminal named, its own code point
// as the unshifted one, and the shifted character as text, whatever the
// layout: alt+shift+7 on a German layout (CSI 55:47;4u) is digit_7 with
// text /. Under ctrl, a key that types a non-Latin letter goes as the key
// at its position on a US keyboard, which the terminal reports as the
// base-layout key: ctrl+с on a Russian layout (CSI 1089::99;5u) is
// ctrl+c. Any other key goes as it did before trex asked for alternates.
func Translate(k uv.Key, action string) (ev Event, ok bool) {
	ev = Event{Action: action, Key: "unidentified"}
	mods := k.Mod &^ (uv.ModCapsLock | uv.ModNumLock | uv.ModScrollLock)
	text := k.Text
	shifted := shiftedAlternate(k, mods)
	code := k.Code
	if b := baseKey(k, mods); b != 0 {
		code = b
	}

	if name, isSpecial := special[code]; isSpecial {
		ev.Key = name
		if code == uv.KeySpace {
			ev.UnshiftedCodepoint = ' '
			if mods&^uv.ModShift == 0 {
				text = " "
			}
		} else {
			text = ""
		}
	} else if code >= uv.KeyF1 && code <= uv.KeyF25 {
		// Rex names F1 to F25 (f1...), as the W3C codes do.
		ev.Key = fmt.Sprintf("f%d", code-uv.KeyF1+1)
		text = ""
	} else if code > 0 && code < 0x80 && (shifted != 0 || code != k.Code) {
		// The terminal's alternate keys: see above.
		name, _, _ := usKey(code)
		if name == "" {
			return ev, false
		}
		ev.Key, ev.UnshiftedCodepoint = name, int(k.Code)
		switch {
		case shifted != 0:
			ev.ConsumedMods = "shift"
			if text == "" || mods&(uv.ModCtrl|uv.ModAlt|uv.ModMeta|uv.ModSuper) != 0 {
				text = string(shifted)
			}
		default:
			text = "" // under ctrl
		}
	} else if code > 0 && code < 0x80 {
		switch {
		case mods&uv.ModShift != 0 && mods&(uv.ModAlt|uv.ModMeta) != 0 && mods&uv.ModCtrl == 0 && code >= 'a' && code <= 'z':
			// alt and shift and a letter, with no shifted code: the kitty
			// protocol without its alternates (CSI 97;4u), or ESC O, ESC P
			// or ESC X, which the parser can't take as the capital. The
			// terminal would have typed the capital, so send that, as ESC
			// A does.
			code -= 'a' - 'A'
		}
		name, unshifted, shift := usKey(code)
		if name == "" {
			return ev, false
		}
		ev.Key, ev.UnshiftedCodepoint = name, int(unshifted)
		if shift {
			mods |= uv.ModShift
			ev.ConsumedMods = "shift"
		}
		// Text is what the key types without ctrl/alt; Rex encodes the
		// modified key itself. A character typed with shift keeps its
		// text under ctrl or alt too: without it Rex's legacy encoding
		// writes the unshifted key (alt+> as ESC .) or nothing at all
		// (ctrl+_ for 0x1f, ctrl+^ for 0x1e); with it, ESC > and 0x1f.
		// When the program asked for the kitty protocol, Rex reports the
		// text's character as the shifted key if the program asked for
		// alternates too, and otherwise doesn't use it.
		switch {
		case mods&(uv.ModCtrl|uv.ModAlt|uv.ModMeta|uv.ModSuper) == 0:
			if text == "" {
				text = string(code)
			}
		case shift:
			text = string(code)
		default:
			text = ""
		}
	} else if code >= 0x80 && code <= unicode.MaxRune {
		// Non-ASCII text, such as é or an emoji: no physical key to infer.
		if text == "" {
			text = string(code)
		}
		ev.UnshiftedCodepoint = int(code)
	} else {
		return ev, false
	}
	ev.Mods = modString(mods)
	ev.Text = text
	return ev, true
}

// WithBase is ev, translated from k, with the physical key the terminal
// reported as the base-layout key instead of the one Translate guessed
// from a US layout, for a program that asked for the kitty protocol: Rex
// reports the key as the base-layout key to a program that asked for
// alternates. ctrl+z on a German layout (CSI 122::121;5u) is key_y. A
// legacy program's bytes don't depend on it, but LegacyControl reads the
// key, so this is for kitty-protocol programs only.
func WithBase(ev Event, k uv.Key) Event {
	if k.BaseCode <= ' ' || k.BaseCode >= 0x7f || k.Code <= ' ' || k.Code >= 0x7f {
		return ev
	}
	if name, _, _ := usKey(unicode.ToLower(k.BaseCode)); name != "" {
		ev.Key = name
	}
	return ev
}

// legacyControls are the keys whose ctrl form a legacy terminal sends as
// another key's byte: ctrl+i is Tab, ctrl+m Enter, ctrl+[ Escape.
var legacyControls = map[string]string{"key_i": "tab", "key_m": "enter", "bracket_left": "escape"}

// ctrlShiftDrop are the keys other than letters whose ctrl+shift form a
// legacy terminal sends as their ctrl form, as tmux does, with the
// character shift types on them on a US keyboard: ctrl+shift+[ is ESC,
// ctrl+shift+\ 0x1c, ctrl+shift+] 0x1d.
var ctrlShiftDrop = map[string][2]rune{"bracket_left": {'[', '{'}, "backslash": {'\\', '|'}, "bracket_right": {']', '}'}}

// shiftedControls are the characters shift types that have a control
// character, as the key Rex writes it for: ctrl and @ is NUL (ctrl+space),
// ^ and ~ 0x1e, _ and / 0x1f, ? 0x7f.
var shiftedControls = map[rune]Event{
	'@': {Key: "space", UnshiftedCodepoint: ' '},
	'^': {Key: "digit_6", ConsumedMods: "shift", Text: "^", UnshiftedCodepoint: '6'},
	'~': {Key: "digit_6", ConsumedMods: "shift", Text: "^", UnshiftedCodepoint: '6'},
	'_': {Key: "minus", ConsumedMods: "shift", Text: "_", UnshiftedCodepoint: '-'},
	'/': {Key: "minus", ConsumedMods: "shift", Text: "_", UnshiftedCodepoint: '-'},
	'?': {Key: "slash", ConsumedMods: "shift", Text: "?", UnshiftedCodepoint: '/'},
}

// escShifted is the punctuation shift types on a US keyboard that has no
// control character, other than { | } (ctrl+[, \ and ] have one): ctrl+alt
// and one of these, without shift held, is ESC and the character.
const escShifted = "!#$%&*()+:\"<>"

// mainEvent is what trex sent for k before it asked for alternate keys,
// for a legacy program: Translate without the shifted key (which came
// only with shift alone) and the base-layout key, then ctrl+i, ctrl+m and
// ctrl+[ as Tab, Enter and Escape. ok is false if it sent nothing.
func mainEvent(k uv.Key, action string) (Event, bool) {
	k.BaseCode = 0
	if k.Mod&chordMods != 0 {
		k.ShiftedCode = 0
	}
	ev, ok := Translate(k, action)
	if c, found := legacyControls[ev.Key]; found && ev.Mods == "ctrl" {
		ev = Event{Key: c, Action: ev.Action}
	}
	return ev, ok
}

// controlKey is ctrl (mods: ctrl or ctrl+alt) and the key named key, whose
// unshifted character is r, as a legacy terminal sends it: ctrl+i, ctrl+m
// and ctrl+[ as Tab, Enter and Escape (alt+Tab and so on with alt).
func controlKey(key, mods string, r rune, action string) Event {
	if c, ok := legacyControls[key]; ok {
		e := Event{Key: c, Action: action}
		if mods == "ctrl+alt" {
			e.Mods = "alt"
		}
		return e
	}
	return Event{Key: key, Mods: mods, UnshiftedCodepoint: int(r), Action: action}
}

// LegacyControl is what a program that hasn't asked for the kitty keyboard
// protocol gets for k, which Translate made ev. That is what trex sent
// before it asked the terminal for alternate keys (mainEvent), except:
//
//   - alt (without ctrl) and a shifted key: the character shift typed, as
//     ev has it (alt+> is ESC >).
//   - ctrl, or ctrl and alt, and a key that types a non-Latin letter, with
//     no shift: the key at its position on a US keyboard (ctrl+с is 0x03).
//   - ctrl+alt+i, m and [: ESC Tab, ESC CR and ESC ESC.
//   - ctrl+alt, no shift held, and punctuation that shift types on a US
//     keyboard and that has no control character (escShifted: + on a
//     German keyboard): ESC and the character, as tmux sends it. Letters,
//     { | } and the characters with a control character go as before.
//   - With shift held (on the keyboard, not as Translate infers it from a
//     US layout): ctrl+shift and a letter is ctrl and the letter (0x01 for
//     a, Tab, Enter for i and m), with alt too (ESC 0x01); ctrl+shift+[, \
//     and ] are ESC, 0x1c and 0x1d when shift types the US character on
//     them ({, |, }) or the terminal didn't say; and a shifted character
//     with a control character (shiftedControls: @ ^ ~ _ / ?) is that.
//
// With super, hyper or meta held it is what trex sent before.
func LegacyControl(k uv.Key, ev Event) Event {
	mods := k.Mod &^ lockMods
	main, ok := mainEvent(k, ev.Action)
	if !ok {
		main = ev
		main.Text, main.ConsumedMods = "", ""
	}
	if mods&(uv.ModSuper|uv.ModHyper|uv.ModMeta) != 0 {
		return main
	}
	if mods&uv.ModCtrl == 0 {
		return ev
	}
	cmods := "ctrl"
	if mods&uv.ModAlt != 0 {
		cmods = "ctrl+alt"
	}
	letter := len(ev.Key) == len("key_a") && strings.HasPrefix(ev.Key, "key_")
	shift := mods&uv.ModShift != 0
	if shift && (ev.Key == "unidentified" || baseKey(k, mods) != 0) {
		// A key with no US key (ß), or a non-Latin letter with shift,
		// which tmux sends as the letter: as before.
		return main
	}
	if shift {
		shifted := shiftedAlternate(k, mods)
		if letter {
			return controlKey(ev.Key, cmods, rune(ev.Key[4]), ev.Action)
		}
		if d, ok := ctrlShiftDrop[ev.Key]; ok && (shifted == 0 || shifted == d[1]) {
			return controlKey(ev.Key, cmods, d[0], ev.Action)
		}
		if c, ok := shiftedControls[shifted]; ok {
			c.Mods, c.Action = cmods, ev.Action
			if c.ConsumedMods != "" {
				c.Mods = "shift+" + cmods
			}
			return c
		}
		return main
	}
	if baseKey(k, mods) != 0 || ev.Mods == "ctrl+alt" && legacyControls[ev.Key] != "" {
		return controlKey(ev.Key, cmods, rune(ev.UnshiftedCodepoint), ev.Action)
	}
	if cmods == "ctrl+alt" && len(ev.Text) == 1 && strings.Contains(escShifted, ev.Text) {
		return Event{Key: ev.Key, Mods: "shift+alt", ConsumedMods: "shift", Text: ev.Text, UnshiftedCodepoint: ev.UnshiftedCodepoint, Action: ev.Action}
	}
	return main
}
