package keys

import (
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
)

// decode runs bytes through trex's input parser, which uses the decoder
// trex's input loop uses, and returns the single key press they encode.
func decode(t *testing.T, seq string) uv.Key {
	t.Helper()
	return press(t, seq)
}

// encodings are terminal byte sequences, legacy and kitty (disambiguate,
// which trex enables, and report-all-keys with alternates, which some
// terminals send anyway), with the canonical name each must get.
var encodings = []struct{ seq, name string }{
	// printable text, however shift is reported
	{"a", "a"}, {"d", "d"}, {"B", "B"}, {"%", "%"}, {"\"", "\""}, {"0", "0"}, {"9", "9"}, {"é", "é"},
	{"\x1b[97:65;2u", "A"}, {"\x1b[53:37;2u", "%"}, {"\x1b[39:34;2u", "\""}, {"\x1b[98;65u", "B"},
	{"\x1b[57399u", "0"}, {"\x1b[57408u", "9"}, // keypad digits type their digit
	// ctrl and alt
	{"\x02", "C-b"}, {"\x1b[98;5u", "C-b"}, {"\x1b[98;69u", "C-b"}, // 69: ctrl with caps lock
	{"\x1b[98;6u", "C-S-b"}, {"\x1b[98:66;6u", "C-S-b"},
	{"\x1bb", "M-b"}, {"\x1b[98;3u", "M-b"}, {"\x1b[98;33u", "M-b"}, // meta is M- too
	{"\x1bB", "M-S-b"}, {"\x1b[98;4u", "M-S-b"},
	{"\x1b\x02", "C-M-b"}, {"\x1b[98;7u", "C-M-b"},
	{"\x1b[98;9u", "Super-b"}, {"\x1b[98;17u", "Hyper-b"},
	{"\x1b[1080::98;5u", "C-b"}, // ctrl+и on a Russian layout, as uv names it
	{"\x1b[1073::98;5u", "C-b"}, {"\x1b[1080::98;69u", "C-b"}, {"\x1b[1080::98;6u", "C-S-b"},
	{"\x1b[1089:1057:99;6u", "C-S-c"}, {"\x1b[1080::98;3u", "M-и"}, {"\x1b[103:71:105;2u", "G"}, {"\x1b[246::59;5u", "C-ö"},
	// alternate keys (trex's kitty flags 1 and 4) leave names as they are
	{"\x1b[46:62;4u", "M-S-."}, {"\x1b[46;4u", "M-S-."}, {"\x1b[45:95;6u", "C-S--"}, {"\x1b[45;6u", "C-S--"},
	{"\x1b[50:64;6u", "C-S-2"}, {"\x1b[97:65;6u", "C-S-a"}, {"\x1b[97:65;8u", "C-M-S-a"}, {"\x1b[97:65;70u", "C-S-a"},
	{"\x1b[97:65;69u", "C-a"}, {"\x1b[55:47;4u", "M-S-7"}, {"\x1b[38:49;4u", "M-S-&"}, {"\x1b[122:90:121;6u", "C-S-z"},
	{"\x00", "C-Space"}, {"\x1b[32;5u", "C-Space"},
	{"\x1f", "C-_"}, {"\x1c", "C-\\"}, {"\x1b[47;5u", "C-/"},
	{"\x1b%", "M-%"}, {"\x1b[53:37;4u", "M-S-5"}, {"\x1b[53;6u", "C-S-5"}, {"\x1b[53:37;6u", "C-S-5"},
	{"\x08", "C-h"},
	// special keys
	{"\r", "Enter"}, {"\x1b[13u", "Enter"}, {"\x1b[13;2u", "S-Enter"}, {"\x1b\r", "M-Enter"},
	{"\t", "Tab"}, {"\x1b[9u", "Tab"}, {"\x1b[Z", "BTab"}, {"\x1b[9;2u", "BTab"}, {"\x1b[9;6u", "C-BTab"},
	{"\x7f", "BSpace"}, {"\x1b[127u", "BSpace"}, {"\x1b\x7f", "M-BSpace"},
	{"\x1b", "Escape"}, {"\x1b[27u", "Escape"},
	{" ", "Space"}, {"\x1b[32u", "Space"}, {"\x1b[32;2u", "S-Space"},
	{"\x1b[A", "Up"}, {"\x1bOA", "Up"}, {"\x1b[B", "Down"}, {"\x1b[C", "Right"}, {"\x1b[D", "Left"},
	{"\x1b[1;5A", "C-Up"}, {"\x1b[1;3D", "M-Left"}, {"\x1b[1;2A", "S-Up"}, {"\x1b[1;8C", "C-M-S-Right"},
	{"\x1b[57419u", "Up"}, {"\x1b[57420u", "Down"}, {"\x1b[57417u", "Left"}, {"\x1b[57418u", "Right"}, // keypad
	{"\x1b[5~", "PPage"}, {"\x1b[6~", "NPage"}, {"\x1b[5;5~", "C-PPage"}, {"\x1b[57421u", "PPage"},
	{"\x1b[H", "Home"}, {"\x1b[1~", "Home"}, {"\x1b[F", "End"}, {"\x1b[4~", "End"},
	{"\x1b[2~", "IC"}, {"\x1b[3~", "DC"}, {"\x1b[3;3~", "M-DC"},
	{"\x1bOP", "F1"}, {"\x1b[1;5P", "C-F1"}, {"\x1b[15~", "F5"}, {"\x1b[24~", "F12"}, {"\x1b[24;2~", "S-F12"},
	{"\x1b[57414u", "Enter"}, // keypad enter
	// the keypad in application mode (SS3), which sends no text
	{"\x1bOp", "0"}, {"\x1bOq", "1"}, {"\x1bOu", "5"}, {"\x1bOy", "9"}, {"\x1bOM", "Enter"},
	{"\x1bOj", "KP*"}, {"\x1bOk", "KP+"}, {"\x1bOl", "KP,"}, {"\x1bOm", "KP-"}, {"\x1bOn", "KP."},
	{"\x1bOo", "KP/"}, {"\x1bOX", "KP="}, {"\x1bO5p", "C-0"}, {"\x1b[57399;5u", "C-0"},
	{"\x1b[57411u", "*"}, {"\x1b[57409u", "."}, // with text, the keypad types its character
}

func TestNameDecoded(t *testing.T) {
	for _, e := range encodings {
		if got := Name(decode(t, e.seq)); got != e.name {
			t.Errorf("Name(%q) = %q, want %q", e.seq, got, e.name)
		}
	}
}

// TestBindingsMatchLegacy checks that, for every default binding and every
// key the decoder produces above, a binding keyed by the canonical name
// fires for exactly the keys whose uv string matched the old binding.
func TestBindingsMatchLegacy(t *testing.T) {
	bindings := []struct{ tmux, legacy string }{
		{"d", "d"}, {"c", "c"}, {"n", "n"}, {"p", "p"}, {"%", "%"}, {"\"", "\""}, {"o", "o"},
		{"Up", "up"}, {"Down", "down"}, {"Left", "left"}, {"Right", "right"},
		{"z", "z"}, {"x", "x"}, {"r", "r"}, {"C-b", "ctrl+b"}, {"C-a", "ctrl+a"},
		{"0", "0"}, {"1", "1"}, {"5", "5"}, {"9", "9"},
	}
	for _, b := range bindings {
		k, err := Parse(b.tmux)
		if err != nil {
			t.Fatalf("Parse(%q): %v", b.tmux, err)
		}
		canon := Name(k)
		if canon != b.tmux {
			t.Errorf("Name(Parse(%q)) = %q", b.tmux, canon)
		}
		if lk, err := Parse(b.legacy); err != nil || Name(lk) != canon {
			t.Errorf("legacy %q parses to %q, %v; want %q", b.legacy, Name(lk), err, canon)
		}
		if k.String() != b.legacy {
			t.Errorf("Parse(%q).String() = %q, want %q", b.tmux, k.String(), b.legacy)
		}
		for _, e := range encodings {
			dk := decode(t, e.seq)
			if old, now := dk.String() == b.legacy, Name(dk) == canon; old != now {
				t.Errorf("%q: old binding %q fired %v, new binding %q fires %v", e.seq, b.legacy, old, canon, now)
			}
		}
	}
}

func TestParseRoundTrip(t *testing.T) {
	names := []string{
		"a", "z", "A", "Z", "0", "%", "\"", "'", ";", "#", "-", "+", "~", "é", "日",
		"C-a", "C-b", "C-S-b", "M-b", "M-S-b", "C-M-b", "C-M-S-b", "Super-b", "Hyper-b", "C-Super-b",
		"C-Space", "M-Space", "S-Space", "Space", "C-%", "M-%", "C-S-5", "C-/", "C-_", "C-\\", "C-+", "M-+", "C--",
		"Up", "Down", "Left", "Right", "C-Up", "M-Left", "S-Up", "C-M-S-Right",
		"Home", "End", "PPage", "NPage", "C-PPage", "IC", "DC", "M-DC", "Begin", "Find", "Select",
		"Enter", "S-Enter", "M-Enter", "Tab", "BTab", "C-BTab", "M-Tab", "BSpace", "M-BSpace", "Escape", "M-Escape",
		"F1", "F12", "F13", "F63", "C-F1", "S-F12",
		"KP*", "KP+", "KP-", "KP/", "KP.", "KP=", "KP,", "KPSep", "C-KP*",
		"capslock", "mediaplay", "leftshift", "C-mute",
	}
	for _, s := range names {
		k, err := Parse(s)
		if err != nil {
			t.Errorf("Parse(%q): %v", s, err)
			continue
		}
		if got := Name(k); got != s {
			t.Errorf("Name(Parse(%q)) = %q (%+v)", s, got, k)
		}
	}
}

func TestParseAliases(t *testing.T) {
	aliases := map[string]string{
		// uv's spelling, which -prefix took before
		"ctrl+b": "C-b", "ctrl+a": "C-a", "alt+left": "M-Left", "ctrl+shift+b": "C-S-b", "alt+shift+b": "M-S-b",
		"meta+b": "M-b", "super+b": "Super-b", "shift+tab": "BTab", "ctrl+space": "C-Space", "ctrl++": "C-+",
		"up": "Up", "pgup": "PPage", "pgdown": "NPage", "space": "Space", "enter": "Enter", "esc": "Escape",
		"backspace": "BSpace", "tab": "Tab", "insert": "IC", "delete": "DC", "f1": "F1", "kp0": "0", "kp9": "9", "kpenter": "Enter",
		"CTRL+b": "C-b", "Ctrl+Shift+B": "C-S-b",
		// tmux's spellings and aliases
		"^b": "C-b", "^B": "C-S-b", "c-b": "C-b", "m-left": "M-Left", "s-up": "S-Up", "C-B": "C-S-b", "M-A": "M-S-a",
		"S-a": "A", "M-C-b": "C-M-b", "KP0": "0", "C-KP0": "C-0", "C-S-1": "C-S-1", "ctrl+shift+1": "C-S-1", "S-Tab": "BTab", "btab": "BTab",
		"PageUp": "PPage", "PgUp": "PPage", "PageDown": "NPage", "PgDn": "NPage", "pPaGe": "PPage",
		"Insert": "IC", "Delete": "DC", "ENTER": "Enter", "SPACE": "Space", " ": "Space", "f5": "F5",
		"+": "+", "KP+": "KP+", "kp+": "KP+",
	}
	for s, want := range aliases {
		k, err := Parse(s)
		if err != nil {
			t.Errorf("Parse(%q): %v", s, err)
			continue
		}
		if got := Name(k); got != want {
			t.Errorf("Name(Parse(%q)) = %q, want %q", s, got, want)
		}
	}
}

func TestParseErrors(t *testing.T) {
	// Shift on a character other than a letter names a key no terminal
	// sends without ctrl or alt: it sends the shifted character.
	for _, s := range []string{"shift+1", "S-1", "S-%", "shift+%", "s-/"} {
		if k, err := Parse(s); err == nil {
			t.Errorf("Parse(%q) = %+v (%s), want error", s, k, Name(k))
		}
	}
	for _, s := range []string{"", "C-", "M-", "foo", "C-foo", "ctrl+foo", "bogus+b", "ctrl+", "+b", "F64", "\xff"} {
		if k, err := Parse(s); err == nil {
			t.Errorf("Parse(%q) = %+v, want error", s, k)
		}
	}
}

// The prefix is parsed and sent to Rex as a key event when it has no
// event to resend, so a parsed key must translate like the decoded one.
func TestParsedKeysTranslateLikeDecoded(t *testing.T) {
	for _, e := range []struct{ name, seq string }{
		{"C-b", "\x02"}, {"C-a", "\x01"}, {"a", "a"}, {"A", "A"}, {"%", "%"}, {"M-b", "\x1bb"}, {"Up", "\x1b[A"},
		{"Space", " "}, {"C-Space", "\x00"}, {"Enter", "\r"}, {"BTab", "\x1b[Z"}, {"F1", "\x1bOP"}, {"\"", "\""},
	} {
		pk, err := Parse(e.name)
		if err != nil {
			t.Fatal(err)
		}
		want, wok := Translate(decode(t, e.seq), "press")
		got, gok := Translate(pk, "press")
		if got != want || gok != wok {
			t.Errorf("%s: parsed translates to %+v %v, decoded to %+v %v", e.name, got, gok, want, wok)
		}
	}
}

// TestNameAgreesWithString checks, over every special key and printable
// ASCII character with and without text and under several modifiers, that
// keys uv.Key.String named alike get the same Name, so a binding matches
// at least the keys it matched by string before.
func TestNameAgreesWithString(t *testing.T) {
	var corpus []uv.Key
	mods := []uv.KeyMod{0, uv.ModCtrl, uv.ModAlt, uv.ModShift, uv.ModCtrl | uv.ModAlt, uv.ModCtrl | uv.ModShift, uv.ModAlt | uv.ModShift, uv.ModSuper}
	for _, m := range mods {
		for code := uv.KeyExtended + 1; code <= uv.KeyIsoLevel5Shift; code++ {
			corpus = append(corpus, uv.Key{Code: code, Mod: m})
		}
		for _, code := range []rune{uv.KeyEnter, uv.KeyTab, uv.KeyBackspace, uv.KeyEscape, uv.KeySpace} {
			corpus = append(corpus, uv.Key{Code: code, Mod: m})
		}
		for code := rune(0x21); code < 0x7f; code++ {
			corpus = append(corpus, uv.Key{Code: code, Mod: m})
			if m&^uv.ModShift == 0 {
				corpus = append(corpus, uv.Key{Code: code, Mod: m, Text: string(code)})
			}
		}
	}
	for code := uv.KeyKp0; code <= uv.KeyKp9; code++ { // the keypad with text
		corpus = append(corpus, uv.Key{Code: code, Text: string('0' + code - uv.KeyKp0)})
	}
	byString := map[string]uv.Key{}
	for _, k := range corpus {
		s := k.String()
		if prev, ok := byString[s]; ok && Name(prev) != Name(k) {
			t.Errorf("%q: %+v is %q but %+v is %q", s, prev, Name(prev), k, Name(k))
			continue
		}
		byString[s] = k
	}
}
