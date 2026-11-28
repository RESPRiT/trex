package keys

import (
	"slices"
	"strings"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/input"
)

// The spellings are what a Rex server's client.keymap returned for
// bindings in its config file, and spellings it refused or never writes.
func TestFromRex(t *testing.T) {
	tests := []struct {
		rex, want string // the names, space-separated; "" for a refused key
	}{
		{"ctrl+b", "C-b"},
		{"ctrl+g", "C-g"},
		{"ctrl+a", "C-a"},
		{"ctrl+shift+a", "C-S-a"},
		{"shift+a", "A"},
		{"shift+[KeyA]", "A"},
		{"a", "a"},
		{"alt+[KeyX]", "M-x"},
		{"ctrl+[KeyQ]", "C-q"},
		{"ctrl+[Digit1]", "C-1"},
		{"ctrl+i", "C-i Tab"},
		{"ctrl+m", "C-m Enter"},
		{"ctrl+2", "C-2 C-Space"},
		{"ctrl+6", "C-6 C-^"},
		{"ctrl+backspace", "C-BSpace C-h"},
		{"ctrl+alt+i", "C-M-i M-Tab"},
		{"ctrl+shift+5", "C-S-5 C-%"},
		{"cmd+i", "Super-i"},
		{"ctrl+1", "C-1"},
		{"shift+5", "%"},
		{"alt+shift+1", "M-S-1 M-!"},
		{"ctrl+alt+shift+cmd+x", "C-M-S-Super-x"},
		{"cmd+k", "Super-k"},
		{"cmd+x", "Super-x"},
		{"alt+z", "M-z"},
		{"alt+left", "M-Left"},
		{"alt+shift+left", "M-S-Left"},
		{"alt+enter", "M-Enter"},
		{"f5", "F5"},
		{"f12", "F12"},
		{"ctrl+[F1]", "C-F1"},
		{"esc", "Escape"},
		{"ctrl+[Escape]", "C-Escape"},
		{"pageup", "PPage"},
		{"pagedown", "NPage"},
		{"up", "Up"}, {"down", "Down"}, {"left", "Left"}, {"right", "Right"},
		{"ctrl+[ArrowUp]", "C-Up"},
		{"home", "Home"}, {"end", "End"}, {"insert", "IC"}, {"delete", "DC"},
		{"enter", "Enter"}, {"tab", "Tab"}, {"space", "Space"}, {"backspace", "BSpace"},
		{"shift+tab", "BTab"},
		{"ctrl+space", "C-Space"},
		{"ctrl+[Space]", "C-Space"},
		{"ctrl+/", "C-/ C-_"}, {"ctrl+-", "C-- C-_"}, {"ctrl+[Minus]", "C-- C-_"}, {"ctrl+[", "C-[ Escape"}, {"ctrl+]", "C-]"},
		{"ctrl+;", "C-;"}, {"ctrl+[Semicolon]", "C-;"}, {"ctrl+'", "C-'"}, {"ctrl+,", "C-,"}, {"ctrl+.", "C-."},
		{"ctrl+`", "C-` C-Space"}, {`ctrl+\`, `C-\`}, {"ctrl+=", "C-="},
		{"[BracketLeft]", "["},
		{"+", "+"},
		{"ctrl++", "C-+"},

		// Refused: Rex can't read these, or never writes them this way.
		{"", ""},
		{"%", ""},
		{"ctrl+%", ""},
		{"C-q", ""},
		{"Return", ""},
		{"ArrowUp", ""},
		{"numpad_0", ""},
		{"kp_0", ""},
		{"é", ""},
		{"hyper+x", ""},
		{"fn+x", ""},
		{"ctrl+b>c", ""},
		{"ctrl+b c", ""},
		{"A", ""},
		{"ctrl+ctrl+a", ""},
		{"shift+shift+a", ""},
		{"ctrl+", ""},
		{"[KeyA", ""},
		{"[Numpad1]", ""},
		{"ctrl+[F0]", ""},
		{"f64", ""},
		{"f05", ""},
		{"ctrl+\x1b", ""},
	}
	for _, tc := range tests {
		got, ok := FromRex(tc.rex)
		if tc.want == "" {
			if ok {
				t.Errorf("FromRex(%q) = %q, want refused", tc.rex, got)
			}
			continue
		}
		if !ok || strings.Join(got, " ") != tc.want {
			t.Errorf("FromRex(%q) = %q, %v, want %q", tc.rex, got, ok, tc.want)
		}
	}
}

// A real press of the key, in each encoding a terminal may send it in
// (the legacy one, and the kitty keyboard protocol with its disambiguate
// flag), is named, once through the input parser, by one of the names
// FromRex gives.
func TestFromRexPresses(t *testing.T) {
	presses := map[string][]string{
		"ctrl+b":         {"\x02", "\x1b[98;5u"},
		"ctrl+g":         {"\x07", "\x1b[103;5u"},
		"ctrl+i":         {"\t", "\x1b[105;5u"},
		"ctrl+m":         {"\r", "\x1b[109;5u"},
		"ctrl+[":         {"\x1b", "\x1b[91;5u"},
		"ctrl+/":         {"\x1f", "\x1b[47;5u"},
		"ctrl+-":         {"\x1f", "\x1b[45;5u"},
		"ctrl+2":         {"\x00", "\x1b[50;5u"},
		"ctrl+space":     {"\x00", "\x1b[32;5u"},
		"ctrl+6":         {"\x1e", "\x1b[54;5u"},
		`ctrl+\`:         {"\x1c", "\x1b[92;5u"},
		"ctrl+]":         {"\x1d", "\x1b[93;5u"},
		"ctrl+backspace": {"\x08", "\x1b[127;5u"},
		"ctrl+alt+i":     {"\x1b\t", "\x1b[105;7u"},
		"alt+shift+1":    {"\x1b!", "\x1b[49;4u", "\x1b[49:33;4u"},
		"alt+x":          {"\x1bx", "\x1b[120;3u"},
		"alt+[KeyX]":     {"\x1bx", "\x1b[120;3u"},
		"shift+a":        {"A", "\x1b[97;2u"},
		"shift+5":        {"%"},
		"ctrl+shift+a":   {"\x1b[97;6u"},
		"cmd+k":          {"\x1b[107;9u"},
		"f5":             {"\x1b[15~"},
		"shift+f5":       {"\x1b[15;2~"},
		"ctrl+[F1]":      {"\x1b[1;5P"},
		"f1":             {"\x1bOP", "\x1b[P"},
		"f13":            {"\x1b[57376u"},
		"alt+left":       {"\x1b[1;3D"},
		"shift+tab":      {"\x1b[Z", "\x1b[9;2u"},
		"esc":            {"\x1b", "\x1b[27u"},
		"enter":          {"\r", "\x1b[13u"},
		"tab":            {"\t"},
		"pageup":         {"\x1b[5~"},
		"ctrl+enter":     {"\x1b[13;5u"},
	}
	for rex, seqs := range presses {
		names, ok := FromRex(rex)
		if !ok {
			t.Errorf("FromRex(%q) refused", rex)
			continue
		}
		for _, seq := range seqs {
			var p input.Parser
			at := time.Unix(0, 0)
			evs := append(p.Feed([]byte(seq), at), p.Expire(at.Add(time.Second))...)
			if len(evs) != 1 {
				t.Errorf("%s: %q parsed as %v", rex, seq, evs)
				continue
			}
			k, isKey := evs[0].(uv.KeyPressEvent)
			if !isKey {
				t.Errorf("%s: %q parsed as %T", rex, seq, evs[0])
				continue
			}
			if n := Name(uv.Key(k)); !slices.Contains(names, n) {
				t.Errorf("%s: %q is named %s, not one of %q", rex, seq, n, names)
			}
		}
	}
}
