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

// Translate converts a key from the outer terminal. ok is false for keys
// that can't be expressed.
func Translate(k uv.Key, action string) (ev Event, ok bool) {
	ev = Event{Action: action, Key: "unidentified"}
	mods := k.Mod &^ (uv.ModCapsLock | uv.ModNumLock | uv.ModScrollLock)
	text := k.Text

	if name, isSpecial := special[k.Code]; isSpecial {
		ev.Key = name
		if k.Code == uv.KeySpace {
			ev.UnshiftedCodepoint = ' '
			if mods&^uv.ModShift == 0 {
				text = " "
			}
		} else {
			text = ""
		}
	} else if k.Code >= uv.KeyF1 && k.Code <= uv.KeyF25 {
		// Rex names F1 to F25 (f1...), as the W3C codes do.
		ev.Key = fmt.Sprintf("f%d", k.Code-uv.KeyF1+1)
		text = ""
	} else if k.Code > 0 && k.Code < 0x80 {
		code := k.Code
		switch {
		case mods&uv.ModShift != 0 && k.ShiftedCode != 0:
			code = k.ShiftedCode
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
	} else if k.Code >= 0x80 && k.Code <= unicode.MaxRune {
		// Non-ASCII text, such as é or an emoji: no physical key to infer.
		if text == "" {
			text = string(k.Code)
		}
		ev.UnshiftedCodepoint = int(k.Code)
	} else {
		return ev, false
	}
	ev.Mods = modString(mods)
	ev.Text = text
	return ev, true
}

// legacyControls are the keys whose ctrl form a legacy terminal sends as
// another key's byte: ctrl+i is Tab, ctrl+m Enter, ctrl+[ Escape.
var legacyControls = map[string]string{"key_i": "tab", "key_m": "enter", "bracket_left": "escape"}

// LegacyControl is ev as a legacy terminal sends it, for a program that
// hasn't asked for the kitty keyboard protocol: ctrl+i, ctrl+m and ctrl+[
// become Tab, Enter and Escape. Rex's legacy encoding writes nothing for
// them (a kitty-protocol terminal sends them distinctly, so they reach
// trex as ctrl and the key), while a program that asked for the kitty
// protocol should get them as they are. Any other event is unchanged.
func LegacyControl(ev Event) Event {
	k, ok := legacyControls[ev.Key]
	if !ok || ev.Mods != "ctrl" {
		return ev
	}
	return Event{Key: k, Action: ev.Action}
}
