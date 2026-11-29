package command

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestSpecParse(t *testing.T) {
	s := &Spec{Name: "split-window", Flags: "hvt:l:", MaxArgs: 1, Usage: "[-hv] [-t target] [cmd]"}
	tests := []struct {
		args  []string
		has   string
		vals  map[byte]string
		posit []string
	}{
		{nil, "", nil, nil},
		{[]string{"-h"}, "h", nil, nil},
		{[]string{"-hv"}, "hv", nil, nil},
		{[]string{"-t", "3"}, "t", map[byte]string{'t': "3"}, nil},
		{[]string{"-t3"}, "t", map[byte]string{'t': "3"}, nil},
		{[]string{"-ht", "3"}, "ht", map[byte]string{'t': "3"}, nil},
		{[]string{"-ht3"}, "ht", map[byte]string{'t': "3"}, nil},
		{[]string{"-t", "1", "-t", "2"}, "t", map[byte]string{'t': "2"}, nil},
		{[]string{"-t", "-h"}, "t", map[byte]string{'t': "-h"}, nil},
		{[]string{"-h", "top"}, "h", nil, []string{"top"}},
		{[]string{"--", "-h"}, "", nil, []string{"-h"}},
		{[]string{"-"}, "", nil, []string{"-"}},
	}
	for _, tt := range tests {
		a, err := s.Parse(tt.args)
		if err != nil {
			t.Errorf("Parse(%q): %v", tt.args, err)
			continue
		}
		for _, f := range []byte("hvtl") {
			if want := strings.IndexByte(tt.has, f) >= 0; a.Has(f) != want {
				t.Errorf("Parse(%q).Has(%c) = %v", tt.args, f, !want)
			}
		}
		for f, want := range tt.vals {
			if got, ok := a.Get(f); !ok || got != want {
				t.Errorf("Parse(%q).Get(%c) = %q, %v; want %q", tt.args, f, got, ok, want)
			}
		}
		if len(a.Positional) != len(tt.posit) || (len(tt.posit) > 0 && !reflect.DeepEqual(a.Positional, tt.posit)) {
			t.Errorf("Parse(%q).Positional = %q, want %q", tt.args, a.Positional, tt.posit)
		}
	}
	if v, ok := (&Args{}).Get('x'); ok || v != "" {
		t.Errorf("Get on empty Args = %q, %v", v, ok)
	}
	var nilArgs *Args
	if v, ok := nilArgs.Get('t'); ok || v != "" || nilArgs.Has('t') {
		t.Errorf("nil Args: Get = %q, %v; Has = %v", v, ok, nilArgs.Has('t'))
	}
}

func TestSpecParseErrors(t *testing.T) {
	s := &Spec{Name: "select-window", Flags: "t:", MinArgs: 0, MaxArgs: 0, Usage: "[-t target-window]"}
	two := &Spec{Name: "swap", MinArgs: 2, MaxArgs: 2}
	tests := []struct {
		spec *Spec
		args []string
		err  string
	}{
		{s, []string{"-x"}, "command select-window: unknown flag -x (usage: select-window [-t target-window])"},
		{s, []string{"-é"}, "unknown flag -é"},
		{s, []string{"-:"}, "unknown flag -:"},
		{s, []string{"-t"}, "-t expects an argument"},
		{s, []string{"3"}, "too many arguments (need at most 0)"},
		{two, []string{"a"}, "command swap: too few arguments (need at least 2) (usage: swap)"},
		{two, []string{"a", "b", "c"}, "too many arguments (need at most 2)"},
	}
	for _, tt := range tests {
		_, err := tt.spec.Parse(tt.args)
		if err == nil || !strings.Contains(err.Error(), tt.err) {
			t.Errorf("%s.Parse(%q) error = %v, want %q", tt.spec.Name, tt.args, err, tt.err)
		}
	}
	unlimited := &Spec{Name: "display", MaxArgs: -1}
	if a, err := unlimited.Parse([]string{"a", "b", "c"}); err != nil || len(a.Positional) != 3 {
		t.Errorf("unlimited args: %v, %v", a, err)
	}
}

type fakeClient struct{ ran []string }

func testRegistry() *Registry[*fakeClient] {
	r := NewRegistry[*fakeClient]()
	h := func(name string) Handler[*fakeClient] {
		return func(c *fakeClient, a *Args) error {
			c.ran = append(c.ran, name+" "+strings.Join(a.Positional, " "))
			return nil
		}
	}
	r.Register(Spec{Name: "select-pane", Alias: "selectp", Flags: "UDLRt:"}, h("select-pane"))
	r.Register(Spec{Name: "select-window", Alias: "selectw", Flags: "t:"}, h("select-window"))
	r.Register(Spec{Name: "split-window", Alias: "splitw", Flags: "hv"}, h("split-window"))
	r.Register(Spec{Name: "kill-pane", Alias: "killp"}, h("kill-pane"))
	r.Register(Spec{Name: "kill", MaxArgs: -1}, h("kill"))
	r.Register(Spec{Name: "fail"}, func(*fakeClient, *Args) error { return errors.New("boom") })
	return r
}

func TestRegistryLookup(t *testing.T) {
	r := testRegistry()
	tests := []struct{ name, want, err string }{
		{"split-window", "split-window", ""},
		{"splitw", "split-window", ""},
		{"selectp", "select-pane", ""},
		{"spl", "split-window", ""},
		{"select-w", "select-window", ""},
		{"kill", "kill", ""}, // exact name beats being a prefix of kill-pane
		{"kill-", "kill-pane", ""},
		{"select", "", "ambiguous command: select, could be: select-pane, select-window"},
		{"s", "", "ambiguous command: s, could be: select-pane, select-window, split-window"},
		{"nope", "", "unknown command: nope"},
		{"", "", "unknown command: "},
	}
	for _, tt := range tests {
		s, err := r.Lookup(tt.name)
		switch {
		case tt.err != "":
			if err == nil || err.Error() != tt.err {
				t.Errorf("Lookup(%q) = %v, %v; want error %q", tt.name, s, err, tt.err)
			}
		case err != nil || s.Name != tt.want:
			t.Errorf("Lookup(%q) = %v, %v; want %s", tt.name, s, err, tt.want)
		}
	}
	var names []string
	for _, s := range r.Specs() {
		names = append(names, s.Name)
	}
	want := []string{"fail", "kill", "kill-pane", "select-pane", "select-window", "split-window"}
	if !reflect.DeepEqual(names, want) {
		t.Errorf("Specs() = %q, want %q", names, want)
	}
}

func TestRegisterPanics(t *testing.T) {
	for _, s := range []Spec{
		{Name: "kill-pane"},
		{Name: "other", Alias: "killp"},
		{Name: "killp"},
		{Name: ""},
		{Name: "bad", Flags: ":h"},
		{Name: "bad", Flags: "h::"},
		{Name: "bad", Flags: "-"},
		{Name: "bad", MinArgs: 2, MaxArgs: 1},
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("Register(%+v) didn't panic", s)
				}
			}()
			testRegistry().Register(s, nil)
		}()
	}
}

func TestParseAndRun(t *testing.T) {
	r := testRegistry()
	l, err := r.Parse("splitw -h; kill a 'b c' ; selectp -t :.+")
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 3 || l[0].Spec.Name != "split-window" || !l[0].Args.Has('h') || l[2].Spec.Name != "select-pane" {
		t.Fatalf("Parse = %+v", l)
	}
	if got := l.String(); got != "splitw -h ; kill a 'b c' ; selectp -t :.+" {
		t.Errorf("String() = %q", got)
	}
	c := &fakeClient{}
	if err := runAll(r, c, l); err != nil {
		t.Fatal(err)
	}
	if want := []string{"split-window ", "kill a b c", "select-pane "}; !reflect.DeepEqual(c.ran, want) {
		t.Errorf("ran %q, want %q", c.ran, want)
	}

	// runAll, like the client's runList, stops at the first error.
	l, _ = r.Parse("kill-pane; fail; kill-pane")
	c = &fakeClient{}
	if err := runAll(r, c, l); err == nil || err.Error() != "boom" || len(c.ran) != 1 {
		t.Errorf("Run = %v, ran %q", err, c.ran)
	}

	// A command resolved by another registry doesn't run here.
	other := NewRegistry[*fakeClient]()
	other.Register(Spec{Name: "kill-pane"}, func(*fakeClient, *Args) error { return nil })
	ol, _ := other.Parse("kill-pane")
	if err := runAll(r, &fakeClient{}, ol); err == nil {
		t.Error("Run accepted a foreign command")
	}

	// Hand-built commands don't panic.
	if err := r.Exec(&fakeClient{}, Command{Argv: []string{"kill-pane"}}); err == nil || err.Error() != "unresolved command: kill-pane" {
		t.Errorf("Exec(nil Spec) = %v", err)
	}
	spec, _ := r.Lookup("kill-pane")
	c = &fakeClient{}
	if err := r.Exec(c, Command{Spec: spec}); err != nil || len(c.ran) != 1 {
		t.Errorf("Exec(nil Args) = %v, ran %q", err, c.ran)
	}
	if err := r.Exec(c, Command{Spec: &Spec{Name: "kill-pane"}}); err == nil {
		t.Error("Exec accepted a look-alike spec")
	}

	for _, src := range []string{"nope", "splitw -x", "splitw 'oops", "kill-pane extra"} {
		if l, err := r.Parse(src); err == nil {
			t.Errorf("Parse(%q) = %+v, want error", src, l)
		}
	}
	if _, err := r.Resolve(nil); err == nil {
		t.Error("Resolve(nil) succeeded")
	}
	if l, err := r.Parse("# nothing"); err != nil || len(l) != 0 {
		t.Errorf("Parse(comment) = %+v, %v", l, err)
	}
}

func runAll(r *Registry[*fakeClient], c *fakeClient, l List) error {
	for _, cmd := range l {
		if err := r.Exec(c, cmd); err != nil {
			return err
		}
	}
	return nil
}

func TestKeyTables(t *testing.T) {
	r := testRegistry()
	ts := NewTables()
	if ts.Find("prefix") != nil {
		t.Fatal("Find created a table")
	}
	p := ts.Table("prefix")
	if ts.Table("prefix") != p || ts.Find("prefix") != p || p.Name != "prefix" {
		t.Fatal("Table didn't return the same table")
	}
	ts.Table("root")
	if got := ts.Names(); !reflect.DeepEqual(got, []string{"prefix", "root"}) {
		t.Errorf("Names() = %q", got)
	}

	split, _ := r.Parse("split-window -h")
	kill, _ := r.Parse("kill-pane")
	p.Bind(Binding{Key: "%", Cmds: split, Note: "Split window horizontally"})
	p.Bind(Binding{Key: "x", Cmds: kill, Note: "Kill the active pane"})
	if b := p.Lookup("%"); b == nil || b.Key != "%" || b.Cmds[0].Spec.Name != "split-window" || b.Note != "Split window horizontally" {
		t.Errorf("Lookup(%%) = %+v", b)
	}
	if p.Lookup("q") != nil || ts.Table("root").Lookup("%") != nil {
		t.Error("Lookup found an unbound key")
	}
	p.Bind(Binding{Key: "x", Cmds: split, Note: "rebound"})
	if b := p.Lookup("x"); b.Cmds[0].Spec.Name != "split-window" || b.Note != "rebound" {
		t.Errorf("rebind: %+v", b)
	}
	var keys []string
	for _, b := range p.List() {
		keys = append(keys, b.Key)
	}
	if !reflect.DeepEqual(keys, []string{"%", "x"}) {
		t.Errorf("List() keys = %q", keys)
	}
	if !p.Unbind("x") || p.Unbind("x") || p.Lookup("x") != nil {
		t.Error("Unbind")
	}
}

// A flag with an optional value ("U?") takes the rest of its word, or the
// next word unless that is a flag; a negative number is a value.
func TestOptionalFlagValue(t *testing.T) {
	s := &Spec{Name: "move-pane", Flags: "U?D?L?R?t:", MaxArgs: 1}
	for _, tc := range []struct {
		args       []string
		u, r       string
		hasU, hasR bool
		pos        []string
	}{
		{[]string{"-U"}, "", "", true, false, nil},
		{[]string{"-U", "3"}, "3", "", true, false, nil},
		{[]string{"-U3"}, "3", "", true, false, nil},
		{[]string{"-U", "-R"}, "", "", true, true, nil},
		{[]string{"-U", "-2"}, "-2", "", true, false, nil},
		{[]string{"-U", "x"}, "x", "", true, false, nil},
		{[]string{"-U", "--", "x"}, "", "", true, false, []string{"x"}},
		{[]string{"-U", "-t", "1"}, "", "", true, false, nil},
	} {
		a, err := s.Parse(tc.args)
		if err != nil {
			t.Fatalf("%q: %v", tc.args, err)
		}
		u, _ := a.Get('U')
		r, _ := a.Get('R')
		if a.Has('U') != tc.hasU || a.Has('R') != tc.hasR || u != tc.u || r != tc.r || len(a.Positional) != len(tc.pos) {
			t.Errorf("%q: U %v %q, R %v %q, positional %q", tc.args, a.Has('U'), u, a.Has('R'), r, a.Positional)
		}
	}
	if err := (&Spec{Name: "x", Flags: "U??"}).validate(); err == nil {
		t.Error(`"U??" validated`)
	}
	if err := (&Spec{Name: "x", Flags: "U?t:"}).validate(); err != nil {
		t.Error(err)
	}
}
