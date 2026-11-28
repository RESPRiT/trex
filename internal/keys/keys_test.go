package keys

import (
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
// become Tab, Enter and Escape for a legacy program; a private Rex
// server writes nothing for the ctrl forms in legacy mode, and \t, \r and
// \x1b for these.
func TestLegacyControl(t *testing.T) {
	for seq, want := range map[string]Event{
		"\x1b[105;5u": {Key: "tab", Action: "press"},
		"\x1b[109;5u": {Key: "enter", Action: "press"},
		"\x1b[91;5u":  {Key: "escape", Action: "press"},
	} {
		ev, _ := Translate(press(t, seq), "press")
		if got := LegacyControl(ev); got != want {
			t.Errorf("%q: %+v, want %+v", seq, got, want)
		}
	}
	for _, seq := range []string{"\x02", "\x1b[105;6u", "\x1b[105;7u", "\t", "a", "\x1b[104;5u"} {
		ev, _ := Translate(press(t, seq), "press")
		if got := LegacyControl(ev); got != ev {
			t.Errorf("%q changed: %+v to %+v", seq, ev, got)
		}
	}
}
