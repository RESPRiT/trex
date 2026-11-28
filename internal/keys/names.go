package keys

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	uv "github.com/charmbracelet/ultraviolet"
)

// tmuxNames are tmux's names for special keys. Where uv.Key.String gives
// two keys the same name, so does Name, so bindings fire for the keys they
// did when they were matched by that string: the keypad's digits,
// navigation keys, and Enter share the main keys' names, even without
// text (application keypad mode). The keypad's operators have names of
// their own in both.
var tmuxNames = map[rune]string{
	uv.KeyUp: "Up", uv.KeyDown: "Down", uv.KeyLeft: "Left", uv.KeyRight: "Right",
	uv.KeyHome: "Home", uv.KeyEnd: "End", uv.KeyPgUp: "PPage", uv.KeyPgDown: "NPage",
	uv.KeyInsert: "IC", uv.KeyDelete: "DC", uv.KeyBegin: "Begin", uv.KeyFind: "Find", uv.KeySelect: "Select",
	uv.KeyEnter: "Enter", uv.KeyTab: "Tab", uv.KeyBackspace: "BSpace", uv.KeyEscape: "Escape", uv.KeySpace: "Space",

	uv.KeyKpUp: "Up", uv.KeyKpDown: "Down", uv.KeyKpLeft: "Left", uv.KeyKpRight: "Right",
	uv.KeyKpHome: "Home", uv.KeyKpEnd: "End", uv.KeyKpPgUp: "PPage", uv.KeyKpPgDown: "NPage",
	uv.KeyKpInsert: "IC", uv.KeyKpDelete: "DC", uv.KeyKpBegin: "Begin", uv.KeyKpEnter: "Enter",

	uv.KeyKpEqual: "KP=", uv.KeyKpMultiply: "KP*", uv.KeyKpPlus: "KP+", uv.KeyKpComma: "KP,",
	uv.KeyKpMinus: "KP-", uv.KeyKpDecimal: "KP.", uv.KeyKpDivide: "KP/", uv.KeyKpSep: "KPSep",
}

// byName maps lowercased names to keys for Parse: tmux's names and
// aliases, and uv's names (the legacy -prefix spelling).
var byName = map[string]rune{
	"pageup": uv.KeyPgUp, "pgup": uv.KeyPgUp, "pagedown": uv.KeyPgDown, "pgdn": uv.KeyPgDown, "pgdown": uv.KeyPgDown,
	"insert": uv.KeyInsert, "delete": uv.KeyDelete, "esc": uv.KeyEscape, "backspace": uv.KeyBackspace,
	"return": uv.KeyEnter, "kpenter": uv.KeyKpEnter,
	"kpmul": uv.KeyKpMultiply, "kpplus": uv.KeyKpPlus, "kpminus": uv.KeyKpMinus, "kpdiv": uv.KeyKpDivide,
	"kpperiod": uv.KeyKpDecimal, "kpequal": uv.KeyKpEqual, "kpcomma": uv.KeyKpComma,
}

func init() {
	for code, name := range tmuxNames {
		if code >= uv.KeyKpUp && code <= uv.KeyKpBegin || code == uv.KeyKpEnter {
			continue // the main key owns the name
		}
		byName[strings.ToLower(name)] = code
	}
	for i := range 10 {
		code := uv.KeyKp0 + rune(i)
		tmuxNames[code] = strconv.Itoa(i)
		byName["kp"+strconv.Itoa(i)] = code
	}
	for i := range 63 {
		code := uv.KeyF1 + rune(i)
		tmuxNames[code] = "F" + strconv.Itoa(i+1)
		byName["f"+strconv.Itoa(i+1)] = code
	}
	// Keys tmux has no name for keep uv's: capslock, mediaplay, leftshift...
	for code := uv.KeyCapsLock; code <= uv.KeyIsoLevel5Shift; code++ {
		name := uv.Key{Code: code}.Keystroke()
		tmuxNames[code] = name
		byName[name] = code
	}
}

const (
	lockMods  = uv.ModCapsLock | uv.ModNumLock | uv.ModScrollLock
	chordMods = uv.ModCtrl | uv.ModAlt | uv.ModMeta | uv.ModSuper | uv.ModHyper
)

// ownMod is the modifier a modifier key sets by being pressed, which uv
// leaves out of its name.
var ownMod = map[rune]uv.KeyMod{
	uv.KeyLeftShift: uv.ModShift, uv.KeyRightShift: uv.ModShift,
	uv.KeyLeftCtrl: uv.ModCtrl, uv.KeyRightCtrl: uv.ModCtrl,
	uv.KeyLeftAlt: uv.ModAlt, uv.KeyRightAlt: uv.ModAlt,
	uv.KeyLeftMeta: uv.ModMeta, uv.KeyRightMeta: uv.ModMeta,
	uv.KeyLeftHyper: uv.ModHyper, uv.KeyRightHyper: uv.ModHyper,
	uv.KeyLeftSuper: uv.ModSuper, uv.KeyRightSuper: uv.ModSuper,
}

// Name returns a key's canonical tmux name, such as "C-b", "M-Left",
// "PPage", "BTab", "%", "A", or "Space". Key tables are keyed by it.
//
// Unmodified printable text is named by the text itself, so "%" and "A"
// are the same key however the terminal reports shift. With ctrl or alt a
// letter is lowercase and shift is S-; other characters keep the key the
// terminal reported, so ctrl+shift+5 is C-S-5, as uv names it. Modifiers come in tmux's order C-,
// M- (alt or meta), S-, then Super- and Hyper-, which tmux lacks.
func Name(k uv.Key) string {
	mods := k.Mod &^ (lockMods | ownMod[k.Code])
	if mods&chordMods == 0 && k.Text != "" && k.Text != " " {
		return k.Text
	}
	shift := mods&uv.ModShift != 0
	var name string
	if n, ok := tmuxNames[k.Code]; ok {
		name = n
		if k.Code == uv.KeyTab && shift {
			name, shift = "BTab", false
		}
	} else if k.Code == uv.KeyExtended {
		name = k.Text
	} else {
		r := k.Code
		if b := baseKey(k, mods); b != 0 {
			r = b // ctrl and a non-Latin letter: ctrl+и is C-b
		} else if k.BaseCode != 0 && !unicode.IsPrint(r) {
			r = k.BaseCode
		}
		switch {
		case r < unicode.MaxASCII && unicode.IsLetter(r):
			if unicode.IsUpper(r) {
				shift = true
			}
			r = unicode.ToLower(r)
			if mods&chordMods == 0 && shift {
				return string(unicode.ToUpper(r))
			}
		}
		if mods&chordMods == 0 && !shift {
			return string(r)
		}
		name = string(r)
	}
	var b strings.Builder
	if mods&uv.ModCtrl != 0 {
		b.WriteString("C-")
	}
	if mods&(uv.ModAlt|uv.ModMeta) != 0 {
		b.WriteString("M-")
	}
	if shift {
		b.WriteString("S-")
	}
	if mods&uv.ModSuper != 0 {
		b.WriteString("Super-")
	}
	if mods&uv.ModHyper != 0 {
		b.WriteString("Hyper-")
	}
	b.WriteString(name)
	return b.String()
}

// OwnName is k's name without the base-layout rule (see Name): ctrl+и is
// C-и, as trex named it before it asked the terminal for base-layout
// keys. For any other key it is Name(k).
func OwnName(k uv.Key) string {
	k.BaseCode = 0
	return Name(k)
}

var tmuxPrefixes = []struct {
	prefix string
	mod    uv.KeyMod
}{{"c-", uv.ModCtrl}, {"m-", uv.ModAlt}, {"s-", uv.ModShift}, {"super-", uv.ModSuper}, {"hyper-", uv.ModHyper}}

var legacyMods = map[string]uv.KeyMod{
	"ctrl": uv.ModCtrl, "alt": uv.ModAlt, "shift": uv.ModShift, "meta": uv.ModMeta, "super": uv.ModSuper, "hyper": uv.ModHyper,
}

// Parse reads a key in tmux's spelling (C-b, M-Left, S-Up, ^b or ^B, PPage;
// modifiers and key names are case-insensitive, single characters are
// not) or uv's (ctrl+b, alt+left, pgup), which -prefix used before. A lone
// "+" is the plus key. With a modifier, an uppercase letter means shift:
// M-A is M-S-a.
func Parse(s string) (uv.Key, error) {
	if s == "" {
		return uv.Key{}, errors.New("empty key")
	}
	var mod uv.KeyMod
	rest := s
	if len(rest) == 2 && rest[0] == '^' {
		// Caret notation names a control character, whose letter has no
		// case: ^A is C-a, as tmux reads it (C-A is ctrl+shift+a).
		mod, rest = uv.ModCtrl, strings.ToLower(rest[1:])
	}
outer:
	for {
		for _, p := range tmuxPrefixes {
			if len(rest) > len(p.prefix) && strings.EqualFold(rest[:len(p.prefix)], p.prefix) {
				mod |= p.mod
				rest = rest[len(p.prefix):]
				continue outer
			}
		}
		break
	}
	code, ok := lookup(rest)
	if !ok && len(rest) > 1 && strings.Contains(rest, "+") {
		// uv's form: mods joined by +, the key last ("ctrl++" is ctrl and +).
		i := strings.LastIndexByte(rest[:len(rest)-1], '+')
		if strings.HasSuffix(rest, "++") {
			i = len(rest) - 2
		}
		if i < 0 {
			return uv.Key{}, fmt.Errorf("unknown key: %s", s)
		}
		for _, m := range strings.Split(rest[:i], "+") {
			lm, ok := legacyMods[strings.ToLower(m)]
			if !ok {
				return uv.Key{}, fmt.Errorf("unknown key: %s", s)
			}
			mod |= lm
		}
		rest = rest[i+1:]
		code, ok = lookup(rest)
	}
	if !ok {
		return uv.Key{}, fmt.Errorf("unknown key: %s", s)
	}
	return build(s, code, mod)
}

// lookup returns the key named s: a special key name or one character.
func lookup(s string) (rune, bool) {
	if r, n := utf8.DecodeRuneInString(s); n == len(s) && r != utf8.RuneError {
		return r, true
	}
	if code, ok := byName[strings.ToLower(s)]; ok {
		return code, true
	}
	if strings.EqualFold(s, "btab") {
		return -1, true
	}
	return 0, false
}

// build makes the key the decoder would report for code with mod. Shift
// on a character other than a letter, without ctrl or alt, is an error:
// the terminal sends the shifted character, which depends on the layout,
// so S-1 must be written as ! (or whatever the layout gives).
func build(s string, code rune, mod uv.KeyMod) (uv.Key, error) {
	if code == -1 { // BTab
		return uv.Key{Code: uv.KeyTab, Mod: mod | uv.ModShift}, nil
	}
	if code == uv.KeySpace {
		k := uv.Key{Code: code, Mod: mod}
		if mod&chordMods == 0 {
			k.Text = " "
		}
		return k, nil
	}
	if code > unicode.MaxRune || !unicode.IsPrint(code) {
		return uv.Key{Code: code, Mod: mod}, nil
	}
	letter := code < unicode.MaxASCII && unicode.IsLetter(code)
	if letter && (unicode.IsUpper(code) || mod&uv.ModShift != 0) {
		lower, upper := unicode.ToLower(code), unicode.ToUpper(code)
		k := uv.Key{Code: lower, ShiftedCode: upper, Mod: mod | uv.ModShift}
		if mod&chordMods == 0 {
			k.Text = string(upper)
		}
		return k, nil
	}
	if mod&chordMods == 0 && mod&uv.ModShift != 0 {
		return uv.Key{}, fmt.Errorf("%s: write the shifted character instead of shift", s)
	}
	k := uv.Key{Code: code, Mod: mod}
	if mod&chordMods == 0 {
		k.Text = string(code)
	}
	return k, nil
}
