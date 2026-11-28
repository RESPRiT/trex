package keys

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/input"
)

// press parses seq as the terminal's bytes for one key press.
func press(t *testing.T, seq string) uv.Key {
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

// What Translate sends Rex for presses, as the terminal sends them. A
// private Rex server writes each to a pane as the comment says (legacy
// keyboard mode).
func TestTranslate(t *testing.T) {
	tests := []struct {
		seq  string
		want Event
	}{
		{"\x1bOP", Event{Key: "f1"}},                                   // \x1bOP
		{"\x1b[15~", Event{Key: "f5"}},                                 // \x1b[15~
		{"\x1b[15;2~", Event{Key: "f5", Mods: "shift"}},                // \x1b[15;2~
		{"\x1b[1;5P", Event{Key: "f1", Mods: "ctrl"}},                  // \x1b[1;5P
		{"\x1b[24~", Event{Key: "f12"}},                                // \x1b[24~
		{"\x1b[57376u", Event{Key: "f13"}},                             // \x1b[25~
		{"\x1b[57388u", Event{Key: "f25"}},                             // \x1b[46~
		{"a", Event{Key: "key_a", Text: "a", UnshiftedCodepoint: 'a'}}, // a
		{"\x02", Event{Key: "key_b", Mods: "ctrl", UnshiftedCodepoint: 'b'}},
		{"\x1f", Event{Key: "minus", Mods: "shift+ctrl", ConsumedMods: "shift", Text: "_", UnshiftedCodepoint: '-'}},         // \x1f
		{"\x1e", Event{Key: "digit_6", Mods: "shift+ctrl", ConsumedMods: "shift", Text: "^", UnshiftedCodepoint: '6'}},       // \x1e
		{"\x1b>", Event{Key: "period", Mods: "shift+alt", ConsumedMods: "shift", Text: ">", UnshiftedCodepoint: '.'}},        // \x1b>
		{"\x1bA", Event{Key: "key_a", Mods: "shift+alt", ConsumedMods: "shift", Text: "A", UnshiftedCodepoint: 'a'}},         // \x1bA
		{"\x1b%", Event{Key: "digit_5", Mods: "shift+alt", ConsumedMods: "shift", Text: "%", UnshiftedCodepoint: '5'}},       // \x1b%
		{"\x1b[97:65;4u", Event{Key: "key_a", Mods: "shift+alt", ConsumedMods: "shift", Text: "A", UnshiftedCodepoint: 'a'}}, // \x1bA
		{"\x1ba", Event{Key: "key_a", Mods: "alt", UnshiftedCodepoint: 'a'}},                                                 // \x1ba
		{"\x1b[47;5u", Event{Key: "slash", Mods: "ctrl", UnshiftedCodepoint: '/'}},                                           // \x1f
		{"\x1bO", Event{Key: "key_o", Mods: "shift+alt", ConsumedMods: "shift", Text: "O", UnshiftedCodepoint: 'o'}},         // \x1bO
		{"\x1bP", Event{Key: "key_p", Mods: "shift+alt", ConsumedMods: "shift", Text: "P", UnshiftedCodepoint: 'p'}},         // \x1bP
		{"\x1bX", Event{Key: "key_x", Mods: "shift+alt", ConsumedMods: "shift", Text: "X", UnshiftedCodepoint: 'x'}},         // \x1bX
		{"\x1b[97;4u", Event{Key: "key_a", Mods: "shift+alt", ConsumedMods: "shift", Text: "A", UnshiftedCodepoint: 'a'}},    // \x1bA
		// Unchanged by alt's capitals: ctrl+shift+letter and shift+letter.
		{"\x1b[97;6u", Event{Key: "key_a", Mods: "shift+ctrl", UnshiftedCodepoint: 'a'}},
		{"\x1b[97;8u", Event{Key: "key_a", Mods: "shift+ctrl+alt", UnshiftedCodepoint: 'a'}},
		{"\x1b[97;2u", Event{Key: "key_a", Mods: "shift", Text: "A", UnshiftedCodepoint: 'a'}},
		{"A", Event{Key: "key_a", Mods: "shift", ConsumedMods: "shift", Text: "A", UnshiftedCodepoint: 'a'}},
		{"\x1b[65;5u", Event{Key: "key_a", Mods: "shift+ctrl", ConsumedMods: "shift", Text: "A", UnshiftedCodepoint: 'a'}},
	}
	for _, tc := range tests {
		tc.want.Action = "press"
		got, ok := Translate(press(t, tc.seq), "press")
		if !ok || got != tc.want {
			t.Errorf("%q: %+v, %v, want %+v", tc.seq, got, ok, tc.want)
		}
	}
	// F26 and up have no name in Rex.
	if ev, ok := Translate(uv.Key{Code: uv.KeyF26}, "press"); ok {
		t.Errorf("F26: %+v", ev)
	}
}

// ctrl+i, ctrl+m and ctrl+[, as a kitty-protocol terminal sends them,
// become Tab, Enter and Escape for a legacy program, and with alt
// alt+Tab, alt+Enter and alt+Escape; a private Rex server writes nothing
// for the ctrl forms in legacy mode, and \t, \r, \x1b, ESC \t, ESC \r and
// ESC ESC for these.
func TestLegacyControl(t *testing.T) {
	for seq, want := range map[string]Event{
		"\x1b[105;5u": {Key: "tab", Action: "press"},
		"\x1b[109;5u": {Key: "enter", Action: "press"},
		"\x1b[91;5u":  {Key: "escape", Action: "press"},
		"\x1b[105;7u": {Key: "tab", Mods: "alt", Action: "press"},
		"\x1b[109;7u": {Key: "enter", Mods: "alt", Action: "press"},
		"\x1b[91;7u":  {Key: "escape", Mods: "alt", Action: "press"},
	} {
		k := press(t, seq)
		ev, _ := Translate(k, "press")
		if got := LegacyControl(k, ev); got != want {
			t.Errorf("%q: %+v, want %+v", seq, got, want)
		}
	}
	for _, seq := range []string{"\x02", "\t", "a", "\x1b[104;5u", "\x1b[105;13u", "\x1b[105;3u"} {
		k := press(t, seq)
		ev, _ := Translate(k, "press")
		if got := LegacyControl(k, ev); got != ev {
			t.Errorf("%q changed: %+v to %+v", seq, ev, got)
		}
	}
}

// Presses as a terminal sends them with trex's kitty flags (1 and 4:
// alternate keys), with what trex sends Rex for a program that asked for
// the kitty protocol (kitty: WithBase of Translate, as forKitty sends it)
// and for one that didn't (legacy: LegacyControl). The comments are what a private Rex server writes for each to
// a legacy pane, a flags-1 pane and a flags-5 pane, and in parentheses
// what it writes to a legacy pane without the alternates (flag 1 alone).
func TestAlternates(t *testing.T) {
	ev := func(key, mods, consumed, text string, unshifted int) Event {
		return Event{Key: key, Mods: mods, ConsumedMods: consumed, Text: text, UnshiftedCodepoint: unshifted, Action: "press"}
	}
	tests := []struct {
		seq           string
		kitty, legacy Event
	}{
		// ESC >, CSI 46;4u, CSI 46:62;4u (ESC .)
		{"\x1b[46:62;4u", ev("period", "shift+alt", "shift", ">", '.'), ev("period", "shift+alt", "shift", ">", '.')},
		{"\x1b[46;4u", ev("period", "shift+alt", "", "", '.'), ev("period", "shift+alt", "", "", '.')},
		// ESC %, CSI 53;4u, CSI 53:37;4u (ESC 5)
		{"\x1b[53:37;4u", ev("digit_5", "shift+alt", "shift", "%", '5'), ev("digit_5", "shift+alt", "shift", "%", '5')},
		// 0x1f, CSI 45;6u, CSI 45:95;6u (nothing)
		{"\x1b[45:95;6u", ev("minus", "shift+ctrl", "shift", "_", '-'), ev("minus", "shift+ctrl", "shift", "_", '-')},
		{"\x1b[45;6u", ev("minus", "shift+ctrl", "", "", '-'), ev("minus", "shift+ctrl", "", "", '-')},
		// 0x1e, CSI 54;6u, CSI 54:94;6u (nothing)
		{"\x1b[54:94;6u", ev("digit_6", "shift+ctrl", "shift", "^", '6'), ev("digit_6", "shift+ctrl", "shift", "^", '6')},
		// 0x1e, CSI 96;6u, CSI 96:126;6u (nothing)
		{"\x1b[96:126;6u", ev("backquote", "shift+ctrl", "shift", "~", '`'), ev("digit_6", "shift+ctrl", "shift", "^", '6')},
		// 0x7f, CSI 47;6u, CSI 47:63;6u (nothing)
		{"\x1b[47:63;6u", ev("slash", "shift+ctrl", "shift", "?", '/'), ev("slash", "shift+ctrl", "shift", "?", '/')},
		// ESC 0x1f, CSI 45;8u, CSI 45:95;8u (ESC -)
		{"\x1b[45:95;8u", ev("minus", "shift+ctrl+alt", "shift", "_", '-'), ev("minus", "shift+ctrl+alt", "shift", "_", '-')},
		// NUL, CSI 50;6u, CSI 50:64;6u (nothing; ctrl and @ as it is: CSI 64;5u)
		{"\x1b[50:64;6u", ev("digit_2", "shift+ctrl", "shift", "@", '2'), ev("space", "ctrl", "", "", ' ')},
		{"\x1b[50:64;8u", ev("digit_2", "shift+ctrl+alt", "shift", "@", '2'), ev("space", "ctrl+alt", "", "", ' ')},
		// nothing, CSI 49;6u, CSI 49:33;6u (nothing; ctrl and ! as it is: CSI 33;5u)
		{"\x1b[49:33;6u", ev("digit_1", "shift+ctrl", "shift", "!", '1'), ev("digit_1", "shift+ctrl", "", "", '1')},
		{"\x1b[46:62;6u", ev("period", "shift+ctrl", "shift", ">", '.'), ev("period", "shift+ctrl", "", "", '.')},
		// ESC 1, CSI 49;8u, CSI 49:33;8u (ESC 1)
		{"\x1b[49:33;8u", ev("digit_1", "shift+ctrl+alt", "shift", "!", '1'), ev("digit_1", "shift+ctrl+alt", "", "", '1')},
		// 0x01, CSI 97;6u, CSI 97:65;6u (nothing)
		{"\x1b[97:65;6u", ev("key_a", "shift+ctrl", "shift", "A", 'a'), ev("key_a", "ctrl", "", "", 'a')},
		{"\x1b[97;6u", ev("key_a", "shift+ctrl", "", "", 'a'), ev("key_a", "ctrl", "", "", 'a')},
		// ESC 0x01, CSI 97;8u, CSI 97:65;8u (ESC a)
		{"\x1b[97:65;8u", ev("key_a", "shift+ctrl+alt", "shift", "A", 'a'), ev("key_a", "ctrl+alt", "", "", 'a')},
		// \t, \r and ESC for ctrl+shift+i, m and [; ESC \t, ESC \r, ESC ESC with alt
		{"\x1b[105:73;6u", ev("key_i", "shift+ctrl", "shift", "I", 'i'), Event{Key: "tab", Action: "press"}},
		{"\x1b[109;6u", ev("key_m", "shift+ctrl", "", "", 'm'), Event{Key: "enter", Action: "press"}},
		{"\x1b[91:123;6u", ev("bracket_left", "shift+ctrl", "shift", "{", '['), Event{Key: "escape", Action: "press"}},
		{"\x1b[105:73;8u", ev("key_i", "shift+ctrl+alt", "shift", "I", 'i'), Event{Key: "tab", Mods: "alt", Action: "press"}},
		{"\x1b[109:77;8u", ev("key_m", "shift+ctrl+alt", "shift", "M", 'm'), Event{Key: "enter", Mods: "alt", Action: "press"}},
		{"\x1b[91:123;8u", ev("bracket_left", "shift+ctrl+alt", "shift", "{", '['), Event{Key: "escape", Mods: "alt", Action: "press"}},
		// 0x1c and 0x1d for ctrl+shift+\ and ]
		{"\x1b[92:124;6u", ev("backslash", "shift+ctrl", "shift", "|", '\\'), ev("backslash", "ctrl", "", "", '\\')},
		{"\x1b[93:125;6u", ev("bracket_right", "shift+ctrl", "shift", "}", ']'), ev("bracket_right", "ctrl", "", "", ']')},
		// ESC A, CSI 97;4u, CSI 97:65;4u
		{"\x1b[97:65;4u", ev("key_a", "shift+alt", "shift", "A", 'a'), ev("key_a", "shift+alt", "shift", "A", 'a')},
		// with super, as without alternates: nothing, CSI 97;14u, CSI 97;14u
		{"\x1b[97:65;14u", ev("key_a", "shift+ctrl+super", "", "", 'a'), ev("key_a", "shift+ctrl+super", "", "", 'a')},
		{"\x1b[46:62;10u", ev("period", "shift+super", "", "", '.'), ev("period", "shift+super", "", "", '.')},
		// A German layout's shift+7 is /: ESC /, CSI 55;4u, CSI 55:47;4u (ESC 7)
		{"\x1b[55:47;4u", ev("digit_7", "shift+alt", "shift", "/", '7'), ev("digit_7", "shift+alt", "shift", "/", '7')},
		// / as the shifted character is 0x1f, as ctrl+/ in xterm: 0x1f, CSI 55;6u, CSI 55:47;6u (nothing)
		{"\x1b[55:47;6u", ev("digit_7", "shift+ctrl", "shift", "/", '7'), ev("minus", "shift+ctrl", "shift", "_", '-')},
		// German alt+shift+- on the / key: ESC _, CSI 45;4u, CSI 45:95:47;4u (ESC -)
		{"\x1b[45:95:47;4u", ev("slash", "shift+alt", "shift", "_", '-'), ev("minus", "shift+alt", "shift", "_", '-')},
		// Dvorak alt+shift+. on the e key: ESC >, CSI 46;4u, CSI 46:62:101;4u (ESC .)
		{"\x1b[46:62:101;4u", ev("key_e", "shift+alt", "shift", ">", '.'), ev("period", "shift+alt", "shift", ">", '.')},
		// French alt+shift+, on the m key: ESC ?, CSI 44;4u, CSI 44:63:109;4u (ESC ,)
		{"\x1b[44:63:109;4u", ev("key_m", "shift+alt", "shift", "?", ','), ev("comma", "shift+alt", "shift", "?", ',')},
		// A French layout's shift+& is 1: ESC 1, CSI 38;4u, CSI 38:49:55;4u
		// (the key is guessed from &, as the 7 key)
		{"\x1b[38:49;4u", ev("digit_7", "shift+alt", "shift", "1", '&'), ev("digit_7", "shift+alt", "shift", "1", '&')},
		{"\x1b[38:49:49;4u", ev("digit_1", "shift+alt", "shift", "1", '&'), ev("digit_7", "shift+alt", "shift", "1", '&')},
		// ctrl+с on a Russian layout, at the c key: 0x03, CSI 1089;5u,
		// CSI 1089::99;5u (CSI 1089;5u)
		{"\x1b[1089::99;5u", ev("key_c", "ctrl", "", "", 1089), ev("key_c", "ctrl", "", "", 1089)},
		// with shift as before (tmux sends С): CSI 1089;6u, CSI 1089;6u,
		// CSI 1089:1057:99;6u
		{"\x1b[1089:1057:99;6u", ev("key_c", "shift+ctrl", "shift", "С", 1089), ev("unidentified", "shift+ctrl", "", "с", 1089)},
		// ESC 0x03, CSI 1089;7u, CSI 1089::99;7u
		{"\x1b[1089::99;7u", ev("key_c", "ctrl+alt", "", "", 1089), ev("key_c", "ctrl+alt", "", "", 1089)},
		// alt alone keeps the character: ESC с, CSI 1089;3u
		{"\x1b[1089::99;3u", ev("unidentified", "alt", "", "с", 1089), ev("unidentified", "alt", "", "с", 1089)},
		// A German layout's Z key is at y: 0x1a, CSI 122;6u, CSI 122:90:121;6u
		{"\x1b[122:90:121;6u", ev("key_y", "shift+ctrl", "shift", "Z", 'z'), ev("key_z", "ctrl", "", "", 'z')},
		// shift+g on a layout whose g is elsewhere (Dvorak's i key): G
		{"\x1b[103:71:105;2u", ev("key_i", "shift", "shift", "G", 'g'), ev("key_g", "shift", "shift", "G", 'g')},
	}
	for _, tc := range tests {
		k := press(t, tc.seq)
		got, ok := Translate(k, "press")
		if kitty := WithBase(got, k); !ok || kitty != tc.kitty {
			t.Errorf("%q: %+v, %v, want %+v", tc.seq, kitty, ok, tc.kitty)
		}
		if l := LegacyControl(k, got); l != tc.legacy {
			t.Errorf("%q legacy: %+v, want %+v", tc.seq, l, tc.legacy)
		}
	}
}

// same checks that with and without its alternate keys a press has the
// same name and payloads.
func same(t *testing.T, with, without string) {
	t.Helper()
	k, k1 := press(t, with), press(t, without)
	if Name(k) != Name(k1) {
		t.Errorf("%q: named %s, %q %s", with, Name(k), without, Name(k1))
	}
	got, ok := Translate(k, "press")
	want, ok1 := Translate(k1, "press")
	if got != want || ok != ok1 || LegacyControl(k, got) != LegacyControl(k1, want) || WithBase(got, k) != WithBase(want, k1) {
		t.Errorf("%q: %+v, want %+v as for %q", with, got, want, without)
	}
}

// A key that types a Latin letter outside ASCII (ö, ü, ß, é, è, ñ) keeps
// its name and payloads under ctrl, alt and alt+shift whatever base-layout
// key or shifted key the terminal reports: the base-layout key counts only
// for a non-Latin letter under ctrl.
func TestLatinNotBase(t *testing.T) {
	for _, c := range []struct {
		code, shifted, base rune
	}{
		{'ö', 'Ö', ';'}, {'ü', 'Ü', '['}, {'ä', 'Ä', '\''}, {'ß', '?', '-'}, // German
		{'é', '2', 0}, {'è', '7', 0}, {'à', '0', 0}, {'ç', '9', 0}, // French: the shifted key is the US key's
		{'ñ', 'Ñ', ';'}, // Spanish
	} {
		alt := ""
		if c.base != 0 {
			alt = fmt.Sprint(int(c.base))
		}
		for _, m := range []int{5, 3, 4, 7, 6, 8} {
			sh := ""
			if m%2 == 0 {
				sh = fmt.Sprint(int(c.shifted))
			}
			with := fmt.Sprintf("\x1b[%d:%s:%s;%du", c.code, sh, alt, m)
			if alt == "" {
				with = fmt.Sprintf("\x1b[%d:%s;%du", c.code, sh, m)
			}
			same(t, with, fmt.Sprintf("\x1b[%d;%du", c.code, m))
		}
	}
	for seq, name := range map[string]string{
		"\x1b[246::59;5u": "C-ö", "\x1b[246::59;3u": "M-ö", "\x1b[246:214:59;4u": "M-S-ö", "\x1b[252::91;5u": "C-ü", "\x1b[233:50;6u": "C-S-é",
	} {
		if got := Name(press(t, seq)); got != name {
			t.Errorf("%q: %s, want %s", seq, got, name)
		}
	}
}

// With ctrl, a key that types a non-Latin letter is the key at its
// position on a US keyboard; with alt alone it is itself.
func TestNonLatinBase(t *testing.T) {
	for _, c := range []struct {
		code, base rune
	}{
		{'с', 'c'}, {'и', 'b'}, {'α', 'a'}, {'ψ', 'c'}, {'ש', 'a'}, {'ב', 'c'}, {'ش', 'a'}, {'ؤ', 'c'},
	} {
		k := press(t, fmt.Sprintf("\x1b[%d::%d;5u", c.code, c.base))
		ev, _ := Translate(k, "press")
		want := Event{Key: "key_" + string(c.base), Mods: "ctrl", UnshiftedCodepoint: int(c.code), Action: "press"}
		if Name(k) != "C-"+string(c.base) || ev != want {
			t.Errorf("ctrl+%c: %s, %+v, want C-%c, %+v", c.code, Name(k), ev, c.base, want)
		}
		same(t, fmt.Sprintf("\x1b[%d::%d;3u", c.code, c.base), fmt.Sprintf("\x1b[%d;3u", c.code))
		if got := Name(press(t, fmt.Sprintf("\x1b[%d::%d;3u", c.code, c.base))); got != "M-"+string(c.code) {
			t.Errorf("alt+%c: %s", c.code, got)
		}
	}
}

// For every set of modifiers with shift on a few keys, what a legacy
// program gets with the alternate keys is what trex sent before it asked
// for them (testdata/main_legacy.tsv, from main for the press without
// them), or a key a legacy terminal sends that Rex writes as a control
// character: ctrl and a letter, Tab, Enter, Escape, ctrl+space (NUL), the
// shifted controls (^ _ ?), or alt and the shifted character. It never
// carries text that makes Rex write a kitty-protocol sequence (under ctrl,
// any text but ^, _ and ?) when trex's didn't. With super, hyper or meta
// it is what trex sent before.
func TestModifierSubsets(t *testing.T) {
	data, err := os.ReadFile("testdata/main_legacy.tsv")
	if err != nil {
		t.Fatal(err)
	}
	csiU := func(e Event) bool {
		return strings.Contains(e.Mods, "ctrl") && e.Text != "" && e.Text != "^" && e.Text != "_" && e.Text != "?"
	}
	n := 0
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, "\t")
		text, err := strconv.Unquote(f[5])
		if err != nil {
			t.Fatal(err)
		}
		u, _ := strconv.Atoi(f[6])
		main := Event{Key: f[2], Mods: f[3], ConsumedMods: f[4], Text: text, UnshiftedCodepoint: u, Action: "press"}
		seq := "\x1b[" + f[0] + "u"
		var code, shifted, mods int
		fmt.Sscanf(f[0], "%d:%d;%d", &code, &shifted, &mods)
		k := press(t, seq)
		ev, ok := Translate(k, "press")
		if !ok || f[1] != "true" {
			continue
		}
		n++
		l := LegacyControl(k, ev)
		if (mods-1)&(8|16|32) != 0 {
			if l != main {
				t.Errorf("%q: %+v, before %+v", seq, l, main)
			}
			continue
		}
		if l == main {
			continue
		}
		if csiU(l) && !csiU(main) {
			t.Errorf("%q: %+v carries text; before %+v", seq, l, main)
		}
		control := l.Text == "" && (l.Mods == "ctrl" || l.Mods == "ctrl+alt") && strings.HasPrefix(l.Key, "key_") ||
			l.Text == "" && (l.Key == "tab" || l.Key == "enter" || l.Key == "escape") && (l.Mods == "" || l.Mods == "alt") ||
			l.Key == "space" && (l.Mods == "ctrl" || l.Mods == "ctrl+alt") ||
			(l.Text == "^" || l.Text == "_" || l.Text == "?") && strings.HasPrefix(l.Mods, "shift+ctrl") ||
			l.Key == "backslash" || l.Key == "bracket_right" ||
			!strings.Contains(l.Mods, "ctrl") && l.Text == string(rune(shifted))
		if !control {
			t.Errorf("%q: %+v, before %+v", seq, l, main)
		}
	}
	if n < 600 {
		t.Errorf("only %d presses", n)
	}
}

// Caps lock never counts as shift, and never changes what is sent, even
// when the terminal reports the key's shifted character with it.
func TestCapsLock(t *testing.T) {
	for with, without := range map[string]string{
		"\x1b[97;69u":           "\x1b[97;5u",           // ctrl+a
		"\x1b[97:65;69u":        "\x1b[97;5u",           // ctrl+a, a shifted code without shift
		"\x1b[97:65;70u":        "\x1b[97:65;6u",        // ctrl+shift+a
		"\x1b[97:65;67u":        "\x1b[97;3u",           // alt+a
		"\x1b[46:62;67u":        "\x1b[46;3u",           // alt+.
		"\x1b[46:62;68u":        "\x1b[46:62;4u",        // alt+shift+.
		"\x1b[45:95;70u":        "\x1b[45:95;6u",        // ctrl+shift+-
		"\x1b[105;69u":          "\x1b[105;5u",          // ctrl+i
		"\x1b[1089::99;69u":     "\x1b[1089::99;5u",     // ctrl+с
		"\x1b[1089:1057:99;70u": "\x1b[1089:1057:99;6u", // ctrl+shift+с
	} {
		k := press(t, with)
		if k.Mod&uv.ModCapsLock == 0 {
			t.Errorf("%q: no caps lock in %+v", with, k)
		}
		same(t, with, without)
	}
}

// A kitty-protocol program gets the physical key the terminal reported as
// the base-layout key; with none reported, or for a key that isn't ASCII,
// Translate's.
func TestWithBase(t *testing.T) {
	for seq, want := range map[string]string{
		"\x1b[122::121;5u":  "key_y",        // German ctrl+z
		"\x1b[38:49:49;4u":  "digit_1",      // French alt+shift+&
		"\x1b[38:49;4u":     "digit_7",      // without the base key, guessed from &
		"\x1b[46:62:101;4u": "key_e",        // Dvorak alt+shift+.
		"\x1b[1089::99;5u":  "key_c",        // Russian ctrl+с
		"\x1b[1089::99;3u":  "unidentified", // Russian alt+с
		"\x1b[246::59;5u":   "unidentified", // German ctrl+ö
		"\x1b[97;5u":        "key_a",
	} {
		k := press(t, seq)
		ev, _ := Translate(k, "press")
		if got := WithBase(ev, k); got.Key != want || got.UnshiftedCodepoint != ev.UnshiftedCodepoint || got.Text != ev.Text || got.Mods != ev.Mods {
			t.Errorf("%q: %+v, want key %s", seq, got, want)
		}
	}
}

// The live review's findings, as a real kitty encoder sends the presses
// (flags 1 and 4), with what a legacy program gets; the comments are
// what a private Rex server writes for it there, and before trex asked
// for alternate keys.
func TestReviewFindings(t *testing.T) {
	ev := func(key, mods, consumed, text string, unshifted int) Event {
		return Event{Key: key, Mods: mods, ConsumedMods: consumed, Text: text, UnshiftedCodepoint: unshifted, Action: "press"}
	}
	for _, tc := range []struct {
		name, seq string
		legacy    Event
	}{
		// 1: ctrl on a character unshifted on the layout but shifted on a
		// US keyboard, with no shift held: as before (CSI 43;5u), and with
		// alt ESC and the character, as tmux sends it (before: CSI 43;7u).
		{"German ctrl++", "\x1b[43::93;5u", ev("equal", "shift+ctrl", "shift", "+", '=')},
		{"German ctrl+alt++", "\x1b[43::93;7u", ev("equal", "shift+alt", "shift", "+", '=')},
		{"German ctrl+#", "\x1b[35::92;5u", ev("digit_3", "shift+ctrl", "shift", "#", '3')},
		{"German ctrl+<", "\x1b[60;5u", ev("comma", "shift+ctrl", "shift", "<", ',')},
		{"French ctrl+&", "\x1b[38::49;5u", ev("digit_7", "shift+ctrl", "shift", "&", '7')},
		{"French ctrl+alt+!", "\x1b[33::47;7u", ev("digit_1", "shift+alt", "shift", "!", '1')},
		// 2: / as the shifted character is 0x1f, as tmux and Rex itself
		// send it, never 0x1c (before: nothing).
		{"Russian ctrl+shift+\\ (/)", "\x1b[92:47;6u", ev("minus", "shift+ctrl", "shift", "_", '-')},
		{"Russian ctrl+alt+shift+\\ (/)", "\x1b[92:47;8u", ev("minus", "shift+ctrl+alt", "shift", "_", '-')},
		{"French ctrl+shift+: (/)", "\x1b[58:47:46;6u", ev("minus", "shift+ctrl", "shift", "_", '-')},
		{"Dvorak ctrl+shift+[ ({)", "\x1b[91:123:45;6u", Event{Key: "escape", Action: "press"}},
		{"UK ctrl+shift+# (~)", "\x1b[35:126:92;6u", ev("digit_6", "shift+ctrl", "shift", "^", '6')},
		// 4: a shifted character with no control character: as before,
		// 0x1f and 0x1e.
		{"French ctrl+shift+_ (8)", "\x1b[95:56;6u", ev("minus", "shift+ctrl", "shift", "_", '-')},
		{"German ctrl+shift+^ (°)", "\x1b[94:176:96;6u", ev("digit_6", "shift+ctrl", "shift", "^", '6')},
		{"French ctrl+shift+^ (¨)", "\x1b[94:168:91;6u", ev("digit_6", "shift+ctrl", "shift", "^", '6')},
		// 5: with super, no base-layout key: as before, CSI 1089;5u and 6u.
		{"Russian ctrl+super+с", "\x1b[1089::99;13u", ev("unidentified", "ctrl+super", "", "с", 1089)},
		{"Russian ctrl+shift+super+с", "\x1b[1089:1057:99;14u", ev("unidentified", "shift+ctrl+super", "", "с", 1089)},
	} {
		k := press(t, tc.seq)
		got, ok := Translate(k, "press")
		if l := LegacyControl(k, got); !ok || l != tc.legacy {
			t.Errorf("%s %q: %+v, want %+v", tc.name, tc.seq, l, tc.legacy)
		}
	}
	for seq, name := range map[string]string{"\x1b[1089::99;13u": "C-Super-с", "\x1b[1089:1057:99;14u": "C-S-Super-с"} {
		if got := Name(press(t, seq)); got != name {
			t.Errorf("%q: %s, want %s", seq, got, name)
		}
	}
}

// ctrl+alt without shift held: punctuation shift types on a US keyboard
// that has no control character is ESC and the character; anything else
// (a capital, { | }, @ ^ _ ? ~) is what trex sent before.
func TestCtrlAltShifted(t *testing.T) {
	for _, seq := range []string{"\x1b[43;7u", "\x1b[33;7u", "\x1b[35;7u", "\x1b[60;7u", "\x1b[34;7u", "\x1b[43::93;7u"} {
		k := press(t, seq)
		ev, _ := Translate(k, "press")
		l := LegacyControl(k, ev)
		if l.Mods != "shift+alt" || l.Text != ev.Text || l.Key != ev.Key {
			t.Errorf("%q: %+v, want ESC %s", seq, l, ev.Text)
		}
	}
	for _, seq := range []string{
		"\x1b[65;7u", "\x1b[27;7;65~", // ctrl+alt+A without shift
		"\x1b[123;7u", "\x1b[124;7u", "\x1b[125;7u", // { | }
		"\x1b[64;7u", "\x1b[94;7u", "\x1b[95;7u", "\x1b[63;7u", "\x1b[126;7u", // @ ^ _ ? ~
	} {
		k := press(t, seq)
		ev, _ := Translate(k, "press")
		main, _ := mainEvent(k, "press")
		if l := LegacyControl(k, ev); l != main || l.Mods == "shift+alt" {
			t.Errorf("%q: %+v, want %+v as before", seq, l, main)
		}
	}
}
