package command

import (
	"fmt"
	"testing"
)

func tmuxRegistry() *Registry[int] {
	r := NewRegistry[int]()
	nop := func(int, *Args) error { return nil }
	r.Register(Spec{Name: "new-window", Alias: "neww"}, nop)
	r.Register(Spec{Name: "split-window", Alias: "splitw", Flags: "hv"}, nop)
	r.Register(Spec{Name: "select-pane", Alias: "selectp"}, nop)
	r.Register(Spec{Name: "display-message", Alias: "display", MaxArgs: 1}, nop)
	r.Register(Spec{Name: "trex-only-thing"}, nop)
	r.UseTmuxNames()
	return r
}

// With tmux's names, a tmux command trex lacks is never taken for one of
// trex's, by its alias or by a prefix.
func TestTmuxNames(t *testing.T) {
	r := tmuxRegistry()
	tests := []struct{ name, want, err string }{
		{"neww", "new-window", ""},
		{"new", "", "not supported in trex: new-session"}, // tmux's alias, not a prefix of new-window
		{"new-session", "", "not supported in trex: new-session"},
		{"rename", "", "not supported in trex: rename-session"},
		{"display", "display-message", ""},
		{"displayp", "", "not supported in trex: display-panes"},
		{"display-p", "", "ambiguous command: display-p, could be: display-panes, display-popup"},
		{"split", "split-window", ""},
		{"spl", "split-window", ""},
		{"new-w", "new-window", ""},
		{"sel", "", "ambiguous command: sel, could be: select-layout, select-pane, select-window"},
		{"select-w", "", "not supported in trex: select-window"},
		{"trex-only", "trex-only-thing", ""},
		{"trex-only-thing", "trex-only-thing", ""},
		{"nope", "", "unknown command: nope"},
		{"", "", "unknown command: "},
	}
	for _, tt := range tests {
		s, err := r.Lookup(tt.name)
		switch {
		case tt.err != "":
			if err == nil || err.Error() != tt.err {
				t.Errorf("Lookup(%q) = %v, %v; want %q", tt.name, s, err, tt.err)
			}
		case err != nil || s.Name != tt.want:
			t.Errorf("Lookup(%q) = %v, %v; want %s", tt.name, s, err, tt.want)
		}
	}
	if full, ok := IsTmuxCommand("setw"); !ok || full != "set-window-option" {
		t.Errorf("IsTmuxCommand(setw) = %q, %v", full, ok)
	}
	if _, ok := IsTmuxCommand("trex-only-thing"); ok {
		t.Error("trex-only-thing is a tmux command")
	}
	// Without UseTmuxNames, prefixes are the registry's alone, as before.
	plain := NewRegistry[int]()
	plain.Register(Spec{Name: "new-window"}, func(int, *Args) error { return nil })
	if s, err := plain.Lookup("new"); err != nil || s.Name != "new-window" {
		t.Errorf("plain Lookup(new) = %v, %v", s, err)
	}
}

func TestParseWords(t *testing.T) {
	r := tmuxRegistry()
	tests := []struct {
		words []string
		want  string
		err   string
	}{
		{[]string{"split-window", "-h"}, "split-window -h", ""},
		{[]string{"split-window", "-h", ";", "select-pane"}, "split-window -h ; select-pane", ""},
		{[]string{"split-window", ";", ";", "select-pane", ";"}, "split-window ; select-pane", ""},
		{[]string{"split-window -h ; select-pane"}, "split-window -h ; select-pane", ""}, // one word: a command line
		{[]string{"display", "x;y"}, "display x;y", ""},
		{[]string{"display", "a", "b"}, "", "command display-message: too many arguments (need at most 1) (usage: display-message)"},
		{[]string{"new", "-s", "x"}, "", "not supported in trex: new-session"},
		{[]string{"split-window", "-l", "1"}, "", "command split-window: unknown flag -l (usage: split-window)"},
		{nil, "", ""},
	}
	for _, tt := range tests {
		l, err := r.ParseWords(tt.words)
		if got := fmt.Sprint(err); tt.err != "" && got != tt.err || tt.err == "" && err != nil {
			t.Errorf("ParseWords(%q) error %v, want %q", tt.words, err, tt.err)
			continue
		}
		if err == nil && l.String() != tt.want && fmt.Sprint(argvs(l)) != tt.want {
			t.Errorf("ParseWords(%q) = %q, want %q", tt.words, l.String(), tt.want)
		}
	}
}

func argvs(l List) string {
	s := ""
	for i, c := range l {
		if i > 0 {
			s += " ; "
		}
		for j, w := range c.Argv {
			if j > 0 {
				s += " "
			}
			s += w
		}
	}
	return s
}

func TestBindingRepeat(t *testing.T) {
	ts := NewTables()
	ts.Table("prefix").Bind(Binding{Key: "H", Repeat: true})
	if b := ts.Find("prefix").Lookup("H"); b == nil || !b.Repeat {
		t.Errorf("binding %+v", b)
	}
}

// Spec.Check runs at Resolve (so Parse and ParseWords refuse) and again
// at Exec, with the same error.
func TestSpecCheck(t *testing.T) {
	r := NewRegistry[int]()
	ran := 0
	r.Register(Spec{Name: "picky", Flags: "x", MaxArgs: 1, Check: func(a *Args) error {
		if !a.Has('x') {
			return fmt.Errorf("picky: needs -x")
		}
		return nil
	}}, func(int, *Args) error { ran++; return nil })
	for _, f := range []func() error{
		func() error { _, err := r.Parse("picky"); return err },
		func() error { _, err := r.ParseWords([]string{"picky", "a"}); return err },
	} {
		if err := f(); err == nil || err.Error() != "picky: needs -x" {
			t.Errorf("resolve: %v", err)
		}
	}
	l, err := r.Parse("picky -x")
	if err != nil {
		t.Fatal(err)
	}
	l[0].Args, _ = l[0].Spec.Parse(nil)
	if err := r.Exec(0, l[0]); err == nil || err.Error() != "picky: needs -x" || ran != 0 {
		t.Errorf("exec: %v, ran %d", err, ran)
	}
	l, _ = r.Parse("picky -x")
	if err := r.Exec(0, l[0]); err != nil || ran != 1 {
		t.Errorf("exec good: %v, ran %d", err, ran)
	}
}

// bind-key's words as tmux 3.8 takes them (measured).
func TestParseWordsSemicolons(t *testing.T) {
	r := tmuxRegistry()
	for _, tc := range []struct {
		words []string
		want  string
	}{
		{[]string{"display", "a;", "display", "b"}, "display a ; display b"},
		{[]string{"display", "a;"}, "display a"},
		{[]string{"display", "a;;", "display", "b"}, "display 'a;' ; display b"},
		{[]string{"display", "a ;", "display", "b"}, "display 'a ' ; display b"},
		{[]string{"display", "a;b"}, "display 'a;b'"},
		{[]string{"display", "a;", ";", "display", "b"}, "display a ; display b"},
		{[]string{"# a ; b"}, ""},
		{[]string{"#;"}, ""},
		{[]string{"display a ; ; display b"}, "display a ; display b"},
		{[]string{"display a ;;"}, "display a"},
	} {
		l, err := r.ParseWords(tc.words)
		if err != nil || l.String() != tc.want {
			t.Errorf("ParseWords(%q) = %q, %v; want %q", tc.words, l.String(), err, tc.want)
		}
	}
	for _, words := range [][]string{{";"}, {" ; "}, {"; display a"}, {";;"}} {
		if _, err := r.ParseWords(words); err == nil || err.Error() != "syntax error" {
			t.Errorf("ParseWords(%q): %v", words, err)
		}
	}
}
