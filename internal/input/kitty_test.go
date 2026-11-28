package input

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"unicode"

	uv "github.com/charmbracelet/ultraviolet"
)

// uv's parseKittyKeyboard puts the base-layout key in ShiftedCode too, and
// derives the text from it (see kittyAlternates). When this fails, the
// decoder has been fixed: kittyAlternates' split can go (its tests below
// still say what the parser must give).
func TestDecoderBaseIntoShifted(t *testing.T) {
	for seq, want := range map[string]uv.Key{
		"\x1b[1089:1057:99;6u": {Code: 'с', ShiftedCode: 'c', BaseCode: 'c', Mod: uv.ModShift | uv.ModCtrl},
		"\x1b[1074::100;5u":    {Code: 'в', ShiftedCode: 'd', BaseCode: 'd', Mod: uv.ModCtrl},
		"\x1b[103:71:105;2u":   {Code: 'g', ShiftedCode: 'i', BaseCode: 'i', Mod: uv.ModShift, Text: "i"},
	} {
		var dec uv.EventDecoder
		_, ev := dec.Decode([]byte(seq))
		if k, ok := ev.(uv.KeyPressEvent); !ok || uv.Key(k) != want {
			t.Errorf("%q decodes to %#v, was %#v: the decoder changed; kittyAlternates may be unneeded", seq, ev, want)
		}
	}
}

// The parser takes the shifted and base-layout keys from the sequence's
// own fields, and the text the decoder derives from them; anything it
// can't read leaves the decoder's event, and nothing panics.
func TestKittyAlternates(t *testing.T) {
	press := func(k uv.Key) []uv.Event { return []uv.Event{uv.KeyPressEvent(k)} }
	var dec uv.EventDecoder
	decoded := func(seq string) []uv.Event {
		_, ev := dec.Decode([]byte(seq))
		return []uv.Event{ev}
	}
	for _, tc := range []struct {
		name, seq string
		want      []uv.Event
	}{
		{"all three fields", "\x1b[1089:1057:99;6u", press(uv.Key{Code: 'с', ShiftedCode: 'С', BaseCode: 'c', Mod: uv.ModShift | uv.ModCtrl})},
		{"Dvorak alt+shift+.", "\x1b[46:62:101;4u", press(uv.Key{Code: '.', ShiftedCode: '>', BaseCode: 'e', Mod: uv.ModShift | uv.ModAlt})},
		{"empty middle field", "\x1b[1074::100;5u", press(uv.Key{Code: 'в', BaseCode: 'd', Mod: uv.ModCtrl})},
		{"AZERTY &, base = shifted", "\x1b[38:49:49;4u", press(uv.Key{Code: '&', ShiftedCode: '1', BaseCode: '1', Mod: uv.ModShift | uv.ModAlt})},
		{"shift+g with base", "\x1b[103:71:105;2u", press(uv.Key{Code: 'g', ShiftedCode: 'G', BaseCode: 'i', Mod: uv.ModShift, Text: "G"})},
		{"Russian shift+с with base", "\x1b[1089:1057:99;2u", press(uv.Key{Code: 'с', ShiftedCode: 'С', BaseCode: 'c', Mod: uv.ModShift, Text: "С"})},
		{"Russian с with base, caps lock", "\x1b[1089::99;65u", press(uv.Key{Code: 'с', BaseCode: 'c', Mod: uv.ModCapsLock, Text: "С"})},
		{"text field kept", "\x1b[103:71:105;2;71u", press(uv.Key{Code: 'g', ShiftedCode: 'G', BaseCode: 'i', Mod: uv.ModShift, Text: "G"})},
		{"no base: the decoder's", "\x1b[46:62;4u", decoded("\x1b[46:62;4u")},
		{"no alternates: the decoder's", "\x1b[97;5u", decoded("\x1b[97;5u")},
		{"release", "\x1b[1089:1057:99;6:3u", []uv.Event{uv.KeyReleaseEvent{Code: 'с', ShiftedCode: 'С', BaseCode: 'c', Mod: uv.ModShift | uv.ModCtrl}}},
		{"empty first field", "\x1b[:65:97;2u", decoded("\x1b[:65:97;2u")},
		{"extra colons", "\x1b[97:65:97:1;4u", decoded("\x1b[97:65:97:1;4u")},
		{"non-numeric", "\x1b[97:6=:97;4u", decoded("\x1b[97:6=:97;4u")},
		{"huge", "\x1b[97:99999999999:97;4u", decoded("\x1b[97:99999999999:97;4u")},
		{"past the last code point", "\x1b[97:1114112:97;4u", decoded("\x1b[97:1114112:97;4u")},
		{"unprintable shifted", "\x1b[97:7:98;4u", press(uv.Key{Code: 'a', BaseCode: 'b', Mod: uv.ModShift | uv.ModAlt})},
		{"empty", "\x1b[u", decoded("\x1b[u")},
		{"only colons", "\x1b[::;u", decoded("\x1b[::;u")},
		{"private marker", "\x1b[?1u", decoded("\x1b[?1u")},
		{"alt: ESC before the sequence", "\x1b\x1b[103:71:105;2u", press(uv.Key{Code: 'g', ShiftedCode: 'G', BaseCode: 'i', Mod: uv.ModShift | uv.ModAlt})},
		{"Escape, then a release", "\x1b\x1b[1089:1057:99;6:3u", []uv.Event{uv.KeyPressEvent{Code: uv.KeyEscape}, uv.KeyReleaseEvent{Code: 'с', ShiftedCode: 'С', BaseCode: 'c', Mod: uv.ModShift | uv.ModCtrl}}},
		{"Escape, then an alt release", "\x1b\x1b[97:65;6:3u", []uv.Event{uv.KeyPressEvent{Code: uv.KeyEscape}, uv.KeyReleaseEvent{Code: 'a', ShiftedCode: 'A', Mod: uv.ModShift | uv.ModCtrl}}},
		{"text 0 is no text", "\x1b[103:71:105;2;0u", press(uv.Key{Code: 'g', ShiftedCode: 'G', BaseCode: 'i', Mod: uv.ModShift, Text: "G"})},
	} {
		got := run(&Parser{}, piece{0, tc.seq})
		if fmt.Sprintf("%#v", got) != fmt.Sprintf("%#v", tc.want) {
			t.Errorf("%s %q: %#v, want %#v", tc.name, tc.seq, got, tc.want)
		}
	}
}

// Random parameters of a CSI u never panic. A key event's shifted and
// base-layout keys are the first parameter's second and third fields
// (0 when empty or not printable) when it reads as one to three code
// points, the first not empty; anything else is the decoder's event.
func TestKittyAlternatesRandom(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	const chars = "0123456789:;::;;9"
	field := func(s string) (rune, bool) {
		if len(s) > 7 {
			return 0, false
		}
		var n rune
		for _, c := range s {
			if c < '0' || c > '9' {
				return 0, false
			}
			n = n*10 + c - '0'
		}
		return n, n <= unicode.MaxRune
	}
	keys := 0
	for range 5000 {
		b := []byte("\x1b[")
		for range r.IntN(24) {
			b = append(b, chars[r.IntN(len(chars))])
		}
		b = append(b, 'u')
		var dec uv.EventDecoder
		_, d := dec.Decode(b)
		got := run(&Parser{}, piece{0, string(b)})
		if len(got) != 1 {
			if show(got) != show([]uv.Event{d}) {
				t.Errorf("%q: %s, decoder %s", b, show(got), show([]uv.Event{d}))
			}
			continue
		}
		var k uv.Key
		switch e := got[0].(type) {
		case uv.KeyPressEvent:
			k = uv.Key(e)
		case uv.KeyReleaseEvent:
			k = uv.Key(e)
		default:
			if show(got) != show([]uv.Event{d}) {
				t.Errorf("%q: %s, decoder %s", b, show(got), show([]uv.Event{d}))
			}
			continue
		}
		keys++
		first, _, _ := strings.Cut(string(b[2:len(b)-1]), ";")
		fields := strings.Split(first, ":")
		var codes [3]rune
		ok := len(fields) >= 2 && len(fields) <= 3 && fields[0] != ""
		for i, f := range fields {
			if !ok {
				break
			}
			codes[i], ok = field(f)
			if i > 0 && !unicode.IsPrint(codes[i]) {
				codes[i] = 0
			}
		}
		if !ok {
			if show(got) != show([]uv.Event{d}) {
				t.Errorf("%q: %s, decoder %s", b, show(got), show([]uv.Event{d}))
			}
			continue
		}
		if k.ShiftedCode != codes[1] || k.BaseCode != codes[2] {
			t.Errorf("%q: shifted %q base %q, want %q %q", b, k.ShiftedCode, k.BaseCode, codes[1], codes[2])
		}
	}
	if keys < 1000 {
		t.Errorf("only %d key events", keys)
	}
}
