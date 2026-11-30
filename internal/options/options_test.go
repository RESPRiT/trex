package options

import (
	"fmt"
	"slices"
	"strconv"
	"testing"
	"time"
)

func TestLookup(t *testing.T) {
	tests := []struct{ name, want, err string }{
		{"mouse", "mouse", ""},
		{"status-po", "status-position", ""}, // a unique prefix, as tmux takes
		{"status-r", "", "ambiguous option: status-r"},
		{"nosuch", "", "invalid option: nosuch"},
		{"STATUS", "", "invalid option: STATUS"},
		{"", "", "invalid option: "},
		{"@any.thing", "@any.thing", ""},
		{"@", "@", ""},
	}
	for _, tt := range tests {
		d, err := Lookup(tt.name)
		switch {
		case tt.err != "":
			if err == nil || err.Error() != tt.err {
				t.Errorf("Lookup(%q) = %v, %v; want %q", tt.name, d, err, tt.err)
			}
		case err != nil || d.Name != tt.want:
			t.Errorf("Lookup(%q) = %v, %v; want %s", tt.name, d, err, tt.want)
		}
	}
}

// Each option's default is a value it takes, and the generated table has
// what the code relies on.
func TestDefs(t *testing.T) {
	if len(Defs()) < 150 {
		t.Fatalf("%d options", len(Defs()))
	}
	for _, d := range Defs() {
		if d.Array {
			continue
		}
		if got, err := check(d, d.Default); err != nil || d.Type != String && d.Type != Style && d.Type != Colour && got != d.Default {
			t.Errorf("%s: default %q: %q, %v", d.Name, d.Default, got, err)
		}
	}
	want := map[string]Type{"prefix": Key, "prefix2": Key, "mouse": Flag, "repeat-time": Number,
		"mode-keys": Choice, "set-clipboard": Choice, "word-separators": String, "status-style": Style}
	for name, typ := range want {
		if d, _ := Lookup(name); d.Type != typ {
			t.Errorf("%s: type %v, want %v", name, d.Type, typ)
		}
	}
	for _, d := range Defs() {
		_, trex := trexOptions[d.Name]
		if want := map[bool]Class{true: Supported, false: Accepted}[trex]; d.Class != want {
			t.Errorf("%s: class %v, want %v", d.Name, d.Class, want)
		}
	}
	if d, _ := Lookup("@x"); d.Class != User {
		t.Errorf("@x: class %v", d.Class)
	}
}

func TestTrexDefaults(t *testing.T) {
	v := New()
	for name, want := range map[string]string{
		"display-time": "3000", "set-clipboard": "on", "mode-keys": "vi", "renumber-windows": "on",
		"set-titles": "on", "prefix": "C-b", "prefix2": "None", "repeat-time": "500", "mouse": "on",
		"escape-time": "10", "automatic-rename": "on",
	} {
		if got := v.String(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	var nilValues *Values
	if nilValues.String("display-time") != "3000" || nilValues.Flag("mouse") != true || nilValues.String("@x") != "" || nilValues.IsSet("mouse") {
		t.Error("a nil Values doesn't read the defaults")
	}
}

// set-option's errors, in tmux 3.8's words (measured).
func TestSetErrors(t *testing.T) {
	tests := []struct {
		name, value string
		hasValue    bool
		f           Flags
		err         string
	}{
		{"nosuch", "1", true, Flags{}, "invalid option: nosuch"},
		{"status-r", "x", true, Flags{}, "ambiguous option: status-r"},
		{"mouse", "maybe", true, Flags{}, "bad value: maybe"},
		{"mouse", "true", true, Flags{}, "bad value: true"},
		{"escape-time", "abc", true, Flags{}, "value is invalid: abc"},
		{"escape-time", "1.5", true, Flags{}, "value is invalid: 1.5"},
		{"escape-time", "", true, Flags{}, "value is invalid: "},
		{"base-index", "-1", true, Flags{}, "value is too small: -1"},
		{"base-index", "99999999999", true, Flags{}, "value is too large: 99999999999"},
		{"base-index", "-99999999999999999999", true, Flags{}, "value is too small: -99999999999999999999"},
		{"repeat-time", "2000001", true, Flags{}, "value is too large: 2000001"},
		{"mode-keys", "VI", true, Flags{}, "unknown value: VI"},
		{"status-position", "Top", true, Flags{}, "unknown value: Top"},
		{"prefix", "Nope", true, Flags{}, "bad key: Nope"},
		{"prefix", "C-a C-b", true, Flags{}, "bad key: C-a C-b"},
		{"prefix", "", false, Flags{}, "empty value"},
		{"escape-time", "", false, Flags{}, "empty value"},
		{"status-left", "", false, Flags{}, "empty value"},
		{"@q", "", false, Flags{}, "empty value"},
		{"base-index", "1", true, Flags{OnlyIfUnset: true}, "already set: base-index"}, // set first below
		{"nosuch", "", true, Flags{Unset: true}, "invalid option: nosuch"},
		{"mouse", "maybe", true, Flags{Quiet: true}, "bad value: maybe"}, // -q hides only unknown options
		{"mouse[0]", "on", true, Flags{}, "not an array: mouse[0]"},
		{"command-alias[4294967296]", "x", true, Flags{}, "ambiguous option: command-alias[4294967296]"},
		{"command-alias[x]", "x", true, Flags{}, "ambiguous option: command-alias[x]"},
		{"nosuch[1]", "x", true, Flags{}, "invalid option: nosuch[1]"},
		{"user-keys", "", false, Flags{}, "empty value"},
	}
	for _, tt := range tests {
		v := New()
		v.Set("base-index", "1", true, Flags{})
		if _, err := v.Set(tt.name, tt.value, tt.hasValue, tt.f); err == nil || err.Error() != tt.err {
			t.Errorf("Set(%q, %q, %v, %+v) = %v, want %q", tt.name, tt.value, tt.hasValue, tt.f, err, tt.err)
		}
	}
	for _, name := range []string{"nosuch", "status-r"} {
		if r, err := New().Set(name, "1", true, Flags{Quiet: true}); err != nil || !r.Ignored {
			t.Errorf("-q %s: %+v, %v", name, r, err)
		}
	}
}

func mustSet(t *testing.T, v *Values, name, value string, f Flags) Result {
	t.Helper()
	r, err := v.Set(name, value, true, f)
	if err != nil {
		t.Fatalf("Set(%s, %q): %v", name, value, err)
	}
	return r
}

func TestSet(t *testing.T) {
	v := New()
	// Flags: tmux's spellings, and no value toggles.
	for in, want := range map[string]string{"ON": "on", "yes": "on", "1": "on", "Off": "off", "NO": "off", "0": "off"} {
		mustSet(t, v, "mouse", in, Flags{})
		if got := v.String("mouse"); got != want {
			t.Errorf("mouse %s = %q", in, got)
		}
	}
	mustSet(t, v, "mouse", "off", Flags{})
	if r, err := v.Set("mouse", "", false, Flags{}); err != nil || !r.Changed || !v.Flag("mouse") {
		t.Errorf("toggle: %+v, %v, %v", r, err, v.Flag("mouse"))
	}
	v.Set("mouse", "", false, Flags{})
	if v.Flag("mouse") {
		t.Error("toggle twice: on")
	}
	// A choice toggles between its first two (status on is off).
	v.Set("status", "", false, Flags{})
	if got := v.String("status"); got != "off" {
		t.Errorf("status toggled = %q", got)
	}
	// Numbers, with leading blanks; -a on a number just sets it.
	mustSet(t, v, "escape-time", " 5", Flags{})
	mustSet(t, v, "escape-time", "7", Flags{Append: true})
	if v.Number("escape-time") != 7 {
		t.Errorf("escape-time = %d", v.Number("escape-time"))
	}
	// Strings append; -u resets.
	mustSet(t, v, "status-left", "x", Flags{Append: true})
	if got := v.String("status-left"); got != "[#{session_name}] x" {
		t.Errorf("status-left = %q", got)
	}
	if r := mustSet(t, v, "status-left", "", Flags{Unset: true}); !r.Changed || v.IsSet("status-left") {
		t.Errorf("-u: %+v", r)
	}
	// Styles append after a comma, as tmux 3.8 joins them (measured).
	mustSet(t, v, "status-style", "bold", Flags{Append: true})
	mustSet(t, v, "window-status-style", "fg=red", Flags{})
	mustSet(t, v, "window-status-style", "bg=green", Flags{Append: true})
	if a, b := v.String("status-style"), v.String("window-status-style"); a != "bg=themegreen,fg=themeblack,bold" || b != "fg=red,bg=green" {
		t.Errorf("styles appended: %q, %q", a, b)
	}
	// Keys: any spelling, a code point, None.
	for in, want := range map[string]string{"c-A": "C-S-a", "ctrl+a": "C-a", "0x41": "A", "none": "None", "NONE": "None", "M-Up": "M-Up"} {
		mustSet(t, v, "prefix", in, Flags{})
		if got := v.String("prefix"); got != want {
			t.Errorf("prefix %s = %q, want %q", in, got, want)
		}
	}
	// Arrays: set replaces, -a appends, [N] sets one element.
	mustSet(t, v, "terminal-features", "x:y", Flags{})
	mustSet(t, v, "terminal-features", "z", Flags{Append: true})
	mustSet(t, v, "terminal-features[3]", "w", Flags{})
	if got := v.Array("terminal-features"); !slices.Equal(got, []string{"x:y", "z", "w"}) {
		t.Errorf("terminal-features = %q", got)
	}
	mustSet(t, v, "update-environment", "Y", Flags{Append: true})
	if got := v.Array("update-environment"); len(got) < 2 || got[len(got)-1] != "Y" {
		t.Errorf("update-environment = %q", got)
	}
	// User options: any name, -o once, -a appends, -u removes.
	if r := mustSet(t, v, "@o", "a", Flags{OnlyIfUnset: true}); !r.Changed || r.Def.Class != User {
		t.Errorf("@o: %+v", r)
	}
	if _, err := v.Set("@o", "b", true, Flags{OnlyIfUnset: true}); err == nil || err.Error() != "already set: @o" {
		t.Errorf("@o again: %v", err)
	}
	mustSet(t, v, "@o", "c", Flags{Append: true})
	mustSet(t, v, "@O", "other", Flags{})
	if v.String("@o") != "ac" || v.String("@O") != "other" {
		t.Errorf("@o = %q, @O = %q", v.String("@o"), v.String("@O"))
	}
	mustSet(t, v, "@o", "", Flags{Unset: true})
	if v.String("@o") != "" || v.IsSet("@o") {
		t.Error("@o still set")
	}
	if r := mustSet(t, v, "@never", "", Flags{Unset: true}); r.Changed {
		t.Error("unsetting an unset user option changed something")
	}
	// The same value again changes nothing.
	mustSet(t, v, "display-time", "500", Flags{})
	if r := mustSet(t, v, "display-time", "500", Flags{}); r.Changed {
		t.Error("the same value: Changed")
	}
}

// Arrays are sparse: a huge index costs nothing, -u name[N] removes that
// element only, an empty default array (user-keys) is an array.
func TestSparseArrays(t *testing.T) {
	v := New()
	mustSet(t, v, "command-alias[4294967295]", "last=next-window", Flags{})
	mustSet(t, v, "command-alias[2000000000]", "x=y", Flags{})
	got := v.Array("command-alias")
	if len(got) != len(mustDefFor(t, "command-alias").Defaults)+2 || got[len(got)-1] != "last=next-window" || got[len(got)-2] != "x=y" {
		t.Errorf("command-alias = %q", got)
	}
	if r := mustSet(t, v, "command-alias[1]", "", Flags{Unset: true}); !r.Changed {
		t.Error("-u [1] changed nothing")
	}
	if got2 := v.Array("command-alias"); len(got2) != len(got)-1 || got2[0] != got[0] || got2[1] != got[2] {
		t.Errorf("after -u [1]: %q", got2)
	}
	if r := mustSet(t, v, "command-alias[77]", "", Flags{Unset: true}); r.Changed {
		t.Error("-u of a missing element changed something")
	}
	mustSet(t, v, "command-alias", "a=b", Flags{Unset: true})
	if !slices.Equal(v.Array("command-alias"), mustDefFor(t, "command-alias").Defaults) || v.IsSet("command-alias") {
		t.Errorf("-u: %q", v.Array("command-alias"))
	}
	for _, name := range []string{"user-keys", "pane-colours", "codepoint-widths"} {
		if d := mustDefFor(t, name); !d.Array {
			t.Errorf("%s isn't an array", name)
		}
	}
	mustSet(t, v, "user-keys[5]", "\\033[1~", Flags{})
	mustSet(t, v, "user-keys", "\\033[2~", Flags{Append: true})
	// -a takes the first free index, as tmux 3.8 does (measured).
	if got := v.Array("user-keys"); !slices.Equal(got, []string{"\\033[2~", "\\033[1~"}) {
		t.Errorf("user-keys = %q", got)
	}
}

func mustDefFor(t *testing.T, name string) *Def {
	t.Helper()
	d, err := Lookup(name)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// -o fails only once the option has been set; a choice with no value
// toggles its first two values and leaves a later one, as tmux 3.8 does.
func TestOnlyIfUnsetAndToggle(t *testing.T) {
	v := New()
	mustSet(t, v, "mouse", "off", Flags{OnlyIfUnset: true})
	if _, err := v.Set("mouse", "on", true, Flags{OnlyIfUnset: true}); err == nil || err.Error() != "already set: mouse" {
		t.Errorf("-o again: %v", err)
	}
	for _, tc := range []struct{ name, from, want string }{
		{"visual-bell", "off", "on"}, {"visual-bell", "on", "off"}, {"visual-bell", "both", "both"},
		{"status-justify", "left", "centre"}, {"status-justify", "right", "right"}, {"status", "3", "3"}, {"status", "on", "off"},
	} {
		mustSet(t, v, tc.name, tc.from, Flags{})
		if _, err := v.Set(tc.name, "", false, Flags{}); err != nil || v.String(tc.name) != tc.want {
			t.Errorf("%s %s toggled: %q, %v; want %q", tc.name, tc.from, v.String(tc.name), err, tc.want)
		}
	}
}

// A supported option trex can't take some values of keeps its value and
// says why; tmux's other options are kept, with no effect.
func TestClasses(t *testing.T) {
	v := New()
	for _, tc := range []struct{ name, value string }{{"mode-keys", "emacs"}, {"renumber-windows", "off"}, {"window-size", "smallest"}, {"window-size", "largest"}} {
		r := mustSet(t, v, tc.name, tc.value, Flags{})
		if r.Refused == "" || r.Changed || v.String(tc.name) == tc.value {
			t.Errorf("%s %s: %+v, now %q", tc.name, tc.value, r, v.String(tc.name))
		}
	}
	if r := mustSet(t, v, "mode-keys", "vi", Flags{}); r.Refused != "" || r.Def.Class != Supported {
		t.Errorf("mode-keys vi: %+v", r)
	}
	if r := mustSet(t, v, "window-size", "manual", Flags{}); r.Refused != "" || !r.Changed || v.String("window-size") != "manual" {
		t.Errorf("window-size manual: %+v", r)
	}
	if r := mustSet(t, v, "history-limit", "50000", Flags{}); r.Def.Class != Accepted || !r.Changed || v.Number("history-limit") != 50000 {
		t.Errorf("history-limit: %+v", r)
	}
}

func TestKeyName(t *testing.T) {
	for in, want := range map[string]string{"C-b": "C-b", "^a": "C-a", "^A": "C-a", "C-A": "C-S-a", "0xa0": "\u00a0", "0x263a": "☺", "None": "None", "F12": "F12"} {
		if got, ok := KeyName(in); !ok || got != want {
			t.Errorf("KeyName(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{"Nope", "", "0x", "0xd800", "0x110000", "0x1f", "0xzz", "0x7f", "0x85", "0x9f", "\u0085", "\x7f"} {
		if got, ok := KeyName(in); ok {
			t.Errorf("KeyName(%q) = %q", in, got)
		}
	}
}

// Arrays as tmux 3.8 does them (measured): element values are checked
// for the option's type, -a name[N] appends to a string element, -a
// takes the first free index, and setting elements is O(1) each.
func TestArrayElements(t *testing.T) {
	v := New()
	if _, err := v.Set("pane-colours[0]", "#xyz", true, Flags{}); err == nil || err.Error() != "bad colour: #xyz" {
		t.Errorf("pane-colours[0] #xyz: %v", err)
	}
	if _, err := v.Set("pane-colours[0]", "", true, Flags{}); err == nil || err.Error() != "bad colour: " {
		t.Errorf("pane-colours[0] '': %v", err)
	}
	mustSet(t, v, "pane-colours[0]", "red", Flags{})
	mustSet(t, v, "pane-colours[0]", "blue", Flags{Append: true}) // a colour is replaced
	mustSet(t, v, "user-keys[0]", "ab", Flags{})
	mustSet(t, v, "user-keys[0]", "cd", Flags{Append: true})
	mustSet(t, v, "user-keys[1]", "b", Flags{})
	mustSet(t, v, "user-keys[5]", "c", Flags{})
	mustSet(t, v, "user-keys", "d", Flags{Append: true})
	mustSet(t, v, "user-keys", "e", Flags{Append: true})
	mustSet(t, v, "user-keys[1]", "", Flags{Unset: true})
	mustSet(t, v, "user-keys", "f", Flags{Append: true})
	if got := v.Array("user-keys"); !slices.Equal(got, []string{"abcd", "f", "d", "e", "c"}) {
		t.Errorf("user-keys = %q", got)
	}
	if got := v.Array("pane-colours"); !slices.Equal(got, []string{"blue"}) {
		t.Errorf("pane-colours = %q", got)
	}
	start := time.Now()
	for i := range 40000 {
		mustSet(t, v, "user-keys["+strconv.Itoa(i)+"]", "x", Flags{})
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("40000 elements took %v", d)
	}
	if n := len(v.Array("user-keys")); n != 40000 {
		t.Errorf("%d elements", n)
	}
}

func TestColours(t *testing.T) {
	// The man page's forms, and names of letters, digits and spaces,
	// which aren't verified.
	for _, s := range []string{"#ff0000", "#FF0000", "colour255", "Colour1", "red", "RED", "brightRed",
		"default", "terminal", "orange", "light grey", "aliceblue", "notacolour"} {
		if !IsColour(s) {
			t.Errorf("%q isn't a colour", s)
		}
	}
	for _, s := range []string{"#fff", "#ff00001", "bright-red", "-1", "x!", ""} {
		if IsColour(s) {
			t.Errorf("%q is a colour", s)
		}
	}
	v := New()
	if _, err := v.Set("display-panes-colour", "bright-red", true, Flags{}); err == nil || err.Error() != "invalid colour: bright-red" {
		t.Errorf("display-panes-colour bright-red: %v", err)
	}
	mustSet(t, v, "display-panes-colour", "", Flags{})
	mustSet(t, v, "display-panes-colour", "#{?client_colours,red,blue}", Flags{})
	if _, err := v.Set("pane-colours[0]", "", true, Flags{}); err == nil || err.Error() != "bad colour: " {
		t.Errorf("pane-colours[0] '': %v", err)
	}
	// The "bad colour" options refuse a format (tmux 3.8, measured).
	for _, name := range []string{"status-bg", "status-fg", "pane-colours[0]"} {
		f := "#{?#{==:a,a},colour114,colour117}"
		if _, err := v.Set(name, f, true, Flags{}); err == nil || err.Error() != "bad colour: "+f {
			t.Errorf("%s %s: %v", name, f, err)
		}
	}
}

// Values trex sets at startup don't count for -o.
func TestBaseline(t *testing.T) {
	v := New()
	mustSet(t, v, "mouse", "off", Flags{})
	mustSet(t, v, "prefix", "C-a", Flags{})
	v.Baseline()
	mustSet(t, v, "mouse", "on", Flags{OnlyIfUnset: true})
	if _, err := v.Set("mouse", "off", true, Flags{OnlyIfUnset: true}); err == nil {
		t.Error("-o after the user set it")
	}
	if !v.IsSet("prefix") || v.String("prefix") != "C-a" {
		t.Error("Baseline lost a value")
	}
	mustSet(t, v, "prefix", "C-s", Flags{OnlyIfUnset: true})
}

// set-clipboard and get-clipboard toggle as tmux 3.8 does (measured):
// on stays, off and external swap.
func TestClipboardToggle(t *testing.T) {
	v := New()
	for _, tc := range []struct{ from, want string }{{"on", "on"}, {"off", "external"}, {"external", "off"}} {
		mustSet(t, v, "set-clipboard", tc.from, Flags{})
		v.Set("set-clipboard", "", false, Flags{})
		if got := v.String("set-clipboard"); got != tc.want {
			t.Errorf("set-clipboard %s toggled: %s, want %s", tc.from, got, tc.want)
		}
	}
}

// CheckSet judges a set-option without values.
func TestCheckSet(t *testing.T) {
	for _, tc := range []struct {
		name, value string
		has         bool
		f           Flags
		err         string
	}{
		{"nosuchoption", "1", true, Flags{}, "invalid option: nosuchoption"},
		{"nosuchoption", "1", true, Flags{Quiet: true}, ""},
		{"status-r", "x", true, Flags{}, "ambiguous option: status-r"},
		{"prefix", "bogus", true, Flags{}, "bad key: bogus"},
		{"mouse", "maybe", true, Flags{}, "bad value: maybe"},
		{"mouse", "", false, Flags{}, ""},
		{"escape-time", "x", true, Flags{Unset: true}, ""},
		{"status-left", "x", true, Flags{Append: true}, ""},
		{"pane-colours[2]", "x!", true, Flags{}, "bad colour: x!"},
		{"mode-keys", "emacs", true, Flags{}, ""}, // refused when set, not a bad value
	} {
		err := CheckSet(tc.name, tc.value, tc.has, tc.f)
		if got := fmt.Sprint(err); tc.err == "" && err != nil || tc.err != "" && got != tc.err {
			t.Errorf("CheckSet(%s %q): %v, want %q", tc.name, tc.value, err, tc.err)
		}
	}
}

// tmux 3.8 (measured): "" is a value for a user option and a string; -a
// on an array adds each comma-separated part.
func TestEmptyAndCommaAppend(t *testing.T) {
	v := New()
	mustSet(t, v, "@e", "", Flags{})
	mustSet(t, v, "status-left", "", Flags{})
	if !v.IsSet("@e") || v.String("@e") != "" || v.String("status-left") != "" {
		t.Errorf("@e %v %q, status-left %q", v.IsSet("@e"), v.String("@e"), v.String("status-left"))
	}
	mustSet(t, v, "terminal-overrides", ",x:Tc", Flags{Append: true})
	mustSet(t, v, "terminal-overrides", ",a:b,c:d", Flags{Append: true})
	if got := v.Array("terminal-overrides"); !slices.Equal(got, []string{"linux*:AX@", "x:Tc", "a:b", "c:d"}) {
		t.Errorf("terminal-overrides %q", got)
	}
	mustSet(t, v, "status-left", ",z", Flags{Append: true}) // a string: as it is
	if got := v.String("status-left"); got != ",z" {
		t.Errorf("status-left %q", got)
	}
}
