// Package keys translates keys read from the outer terminal into the key
// events Rex's client.key method takes: a W3C physical key code, modifiers,
// and text. A terminal reports characters, not physical keys, so the
// physical key is inferred assuming a US layout.
package keys

import (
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
	} else if k.Code > 0 && k.Code < 0x80 {
		code := k.Code
		if mods&uv.ModShift != 0 && k.ShiftedCode != 0 {
			code = k.ShiftedCode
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
		// modified key itself.
		if mods&(uv.ModCtrl|uv.ModAlt|uv.ModMeta|uv.ModSuper) != 0 {
			text = ""
		} else if text == "" {
			text = string(code)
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

// String renders a key as a short name like "ctrl+b", for matching trex's
// own bindings.
func String(k uv.Key) string { return k.String() }
