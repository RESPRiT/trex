package command

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

var testExpand = &Expand{
	Var: func(n string) (string, bool) {
		v, ok := map[string]string{"HOME": "/home/u", "X": "x y", "EMPTY": ""}[n]
		return v, ok
	},
	Home: func(u string) (string, bool) {
		v, ok := map[string]string{"": "/home/u", "bob": "/home/bob"}[u]
		return v, ok
	},
}

// One row per syntax tmux 3.8 reads (measured), as SplitExpand reads it.
func TestSplitExpand(t *testing.T) {
	tests := []struct {
		in   string
		want [][]string
	}{
		// { } blocks: one word of their source; multi-line; nested; glued.
		{"bind x { display a ; display b }", [][]string{{"bind", "x", "display a ; display b"}}},
		{"bind x {\n  display a\n  display b\n}\nnext", [][]string{{"bind", "x", "display a\n  display b"}, {"next"}}},
		{"bind x { if -F 1 { display c } }", [][]string{{"bind", "x", "if -F 1 { display c }"}}},
		{"bind x {display a}", [][]string{{"bind", "x", "display a"}}},
		{"if -F 1 { display a } { display b }", [][]string{{"if", "-F", "1", "display a", "display b"}}},
		{`bind x { display "}" }`, [][]string{{"bind", "x", `display "}"`}}},
		{"bind x { # c\ndisplay a }", [][]string{{"bind", "x", "# c\ndisplay a"}}},
		{"bind x { display $HOME }", [][]string{{"bind", "x", "display $HOME"}}}, // expanded when parsed
		{"display '{' \\{ a{b", [][]string{{"display", "{", "{", "a{b"}}},
		// {name} targets stay words.
		{"select-window -t {end}", [][]string{{"select-window", "-t", "{end}"}}},
		{"select-pane -t {left-of}", [][]string{{"select-pane", "-t", "{left-of}"}}},
		// $VAR bare and in double quotes, never in single quotes.
		{"display $HOME/x ${HOME}y", [][]string{{"display", "/home/u/x", "/home/uy"}}},
		{`display "$X" '$X' "${X}"`, [][]string{{"display", "x y", "$X", "x y"}}},
		{"display $NOPE. $EMPTY.", [][]string{{"display", ".", "."}}},
		{"display $ $1 a$ $-", [][]string{{"display", "$", "$1", "a$", "$-"}}},
		{`display \$HOME "\$HOME"`, [][]string{{"display", "$HOME", "$HOME"}}},
		// ~ at a word's start, or a double-quoted word's.
		{"display ~ ~/a ~bob/c a~b ~'x'", [][]string{{"display", "/home/u", "/home/u/a", "/home/bob/c", "a~b", "~x"}}},
		{`display "~/q" '~/q' "a~/q" \~/q`, [][]string{{"display", "/home/u/q", "~/q", "a~/q", "~/q"}}},
		// Continuation in single quotes too.
		{"display 'a\\\nb' 'c\\\r\nd'", [][]string{{"display", "ab", "cd"}}},
		// CR LF.
		{"next\r\nprev\r\n", [][]string{{"next"}, {"prev"}}},
	}
	for _, tt := range tests {
		got, err := SplitExpand(tt.in, testExpand)
		if err != nil {
			t.Errorf("SplitExpand(%q): %v", tt.in, err)
			continue
		}
		if !reflect.DeepEqual(got, tt.want) {
			t.Errorf("SplitExpand(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
	// Without an Expand nothing is expanded, as before.
	if got, _ := Split("display $HOME ~/a"); !reflect.DeepEqual(got, [][]string{{"display", "$HOME", "~/a"}}) {
		t.Errorf("Split expanded: %q", got)
	}
}

func TestSplitStructuralErrors(t *testing.T) {
	for in, want := range map[string]string{
		"set -g @b }":           "syntax error (an unquoted } outside a block)",
		"set -g @c a}x":         "syntax error (an unquoted } outside a block)",
		"display ~nobody/x":     "syntax error (no user nobody)",
		"display ${X":           "invalid environment variable",
		`display "${X"`:         "invalid environment variable",
		"display ${1}":          "invalid environment variable",
		`display "\7x"`:         "invalid octal escape",
		"bind x {":              "syntax error (an unterminated {)",
		"bind x { display a":    "syntax error (an unterminated {)",
		"bind x { display 'a }": "unterminated single quote",
		strings.Repeat("{ ", 70) + "x" + strings.Repeat(" }", 70): "syntax error (blocks nested more than 64 deep)",
	} {
		if _, err := SplitExpand(in, testExpand); err == nil || err.Error() != want {
			t.Errorf("SplitExpand(%q): %v, want %q", in, err, want)
		}
	}
}

type confRec struct {
	vars  map[string]string
	skips []string
}

func (r *confRec) opts() ConfOptions {
	return ConfOptions{
		Expand: &Expand{Var: func(n string) (string, bool) { v, ok := r.vars[n]; return v, ok }, Home: testExpand.Home},
		Cond: func(f string) (bool, error) {
			switch f {
			case "1", "#{yes}":
				return true, nil
			case "0", "", "#{no}":
				return false, nil
			}
			return false, fmt.Errorf("unsupported format: %s", f)
		},
		Skip: func(line int, msg string) { r.skips = append(r.skips, fmt.Sprintf("%d: %s", line, msg)) },
	}
}

func TestParseConfig(t *testing.T) {
	src := "\uFEFF" + `# a config
set -g @a one ; set -g @b two
X=hello
%hidden H="hid den"
set -g @x $X "$H"
bind x {
  display a
}
%if "#{yes}"
set -g @if1 yes
%elif 1
set -g @if1 elif
%else
set -g @if1 else
%endif
%if #{no}
set -g @if2 no
  %if 1
  set -g @inner never
  %endif
%elif #{yes}
set -g @if2 elif
%endif
%if "#{version}"
set -g @if3 never
%else
set -g @if3 never-else
%endif
Y=$X/y
set -g @y $Y` + "\r\nlast\r\n"
	r := &confRec{vars: map[string]string{}}
	cmds, err := ParseConfig(src, r.opts())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range cmds {
		got = append(got, fmt.Sprintf("%d:%q", c.Line, c.Argv))
	}
	want := []string{
		`2:["set" "-g" "@a" "one"]`,
		`2:["set" "-g" "@b" "two"]`,
		`3:["=" "X" "hello"]`,
		`4:["=" "H" "hid den"]`,
		`5:["set" "-g" "@x" "hello" "hid den"]`,
		`6:["bind" "x" "display a"]`,
		`10:["set" "-g" "@if1" "yes"]`,
		`22:["set" "-g" "@if2" "elif"]`,
		`29:["=" "Y" "hello/y"]`,
		`30:["set" "-g" "@y" "hello/y"]`,
		`31:["last"]`,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("commands\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if !reflect.DeepEqual(r.skips, []string{"24: %if #{version}: unsupported format: #{version}: no branch run"}) {
		t.Errorf("skips %q", r.skips)
	}
}

func TestParseConfigErrors(t *testing.T) {
	for src, want := range map[string]string{
		"next\n%foo bar\nprev":          "2: syntax error (unknown directive %foo)",
		"next\n%if 1\nprev\n":           "4: syntax error (a %if without %endif)",
		"%endif":                        "1: syntax error (%endif without %if)",
		"%if 1\n%else\n%else\n%endif":   "3: syntax error (%else without %if)",
		"%if 1\n%else\n%elif 0\n%endif": "3: syntax error (%elif without %if)",
		"next\nbind x {\nprev":          "3: syntax error (an unterminated {)",
		"next\nset -g @a 'b\nprev":      "2: unterminated single quote",
		"next\nset -g @a }":             "2: syntax error (an unquoted } outside a block)",
		"%if":                           "1: syntax error (%if takes a format)",
		"%hidden novalue":               "1: syntax error (%hidden takes NAME=value)",
		"next\ndisplay \\uzz":           `2: invalid \u escape`,
	} {
		r := &confRec{vars: map[string]string{}}
		cmds, err := ParseConfig(src, r.opts())
		se, ok := err.(*SyntaxError)
		if !ok || fmt.Sprintf("%d: %s", se.Line, se.Msg) != want || cmds != nil {
			t.Errorf("ParseConfig(%q) = %v, %v; want %q", src, cmds, err, want)
		}
	}
}

// The splitter never panics and takes time in proportion to its input,
// whatever the input.
func FuzzSplitExpand(f *testing.F) {
	for _, s := range []string{"bind x { display a ; display b }", "display \"$HOME\" '~' ~/a ${X}", "%if 1\nnext\n%endif",
		"{ { { } } }", "'a\\\nb'", "a\\", "}", "\"\\u12", "X=1\n%hidden Y=2"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		SplitExpand(s, testExpand)
		r := &confRec{vars: map[string]string{}}
		ParseConfig(s, r.opts())
		scanStates(s)
	})
}

func TestSplitLinear(t *testing.T) {
	for _, unit := range []string{"{ ", "$X ", "\"$", "~/a ", "'a\\\n", "x\\\n", "# c\n", "%if 1\n"} {
		elapsed := func(n int) time.Duration {
			s := strings.Repeat(unit, n)
			start := time.Now()
			SplitExpand(s, testExpand)
			r := &confRec{vars: map[string]string{}}
			ParseConfig(s, r.opts())
			return time.Since(start)
		}
		small, big := elapsed(20000), elapsed(160000)
		if big > 40*small+50*time.Millisecond {
			t.Errorf("%q: %v for 20000, %v for 160000", unit, small, big)
		}
	}
}

// {name} is a word only for tmux's target tokens; a { that isn't at a
// word's start is literal with its } in the same word, as before blocks
// (every target form of target_test.go and the README parses as it did).
func TestBraceWords(t *testing.T) {
	for _, w := range []string{
		"{start}", "{end}", "{last}", "{next}", "{previous}", "{mouse}", "{marked}", "{up-of}", "{left-of}",
		":{end}", ".{next}", "work:{last}", "-t{up-of}", "{end}.0", "{end}#c", "={last}", ":{last}",
		"=edit", ":.+", "sess:$", "a{b}c", "x{", "{end}x{y}",
	} {
		got, err := Split("select-window -t " + w)
		if err != nil || len(got) != 1 || len(got[0]) != 3 || got[0][2] != w {
			t.Errorf("%q: %q, %v", w, got, err)
		}
	}
	for in, want := range map[string]string{
		"bind x {kill-pane}":       "kill-pane",
		"bind x {detach}":          "detach",
		"bind x { kill-pane }":     "kill-pane",
		"bind x {end-of-line foo}": "end-of-line foo",
	} {
		got, err := Split(in)
		if err != nil || len(got) != 1 || got[0][2] != want {
			t.Errorf("%q: %q, %v", in, got, err)
		}
	}
	if got, err := Split("if -F 1 {detach}"); err != nil || got[0][3] != "detach" {
		t.Errorf("if -F 1 {detach}: %q, %v", got, err)
	}
}

// Directives are words, as tmux reads them: anywhere a word starts, one
// line or several; %1 and %% start ordinary words.
func TestDirectiveTokens(t *testing.T) {
	r := &confRec{vars: map[string]string{}}
	cmds, err := ParseConfig("%if 1 set -g @one yes %endif\n%if 0 a %else b %endif\n%1 hello\n%% x\nset -g @q '%endif'\n", r.opts())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range cmds {
		got = append(got, strings.Join(c.Argv, " "))
	}
	want := []string{"set -g @one yes", "b", "%1 hello", "%% x", "set -g @q %endif"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q", got)
	}
	for src, msg := range map[string]string{"set -g @w %endif": "syntax error (%endif without %if)", "display %foo": "syntax error (unknown directive %foo)"} {
		if _, err := ParseConfig(src, r.opts()); err == nil || err.Error() != msg {
			t.Errorf("%q: %v", src, err)
		}
	}
	// $VAR in a %if's format, a comment after it.
	r.vars["V"] = "1"
	cmds, err = ParseConfig("%if \"$V\" # comment\nyes\n%endif\n%if $V\nyes2\n%endif\n", r.opts())
	if err != nil || len(cmds) != 2 {
		t.Errorf("%%if $V: %v, %v", cmds, err)
	}
}

// An assignment is a command, seen by the lines after it as they are
// parsed: a source with a structural error yields none.
func TestAssignmentsAsCommands(t *testing.T) {
	r := &confRec{vars: map[string]string{}}
	if cmds, err := ParseConfig("HOME=/assigned\nset -g @x ~/a $HOME/b\n", r.opts()); err != nil || !reflect.DeepEqual(cmds[1].Argv[3:], []string{"/assigned/a", "/assigned/b"}) {
		t.Errorf("~ and $HOME after HOME=: %v, %v", cmds, err)
	}
	if cmds, err := ParseConfig("A=1\nset -g @x $A\nbind x {\n", r.opts()); err == nil || cmds != nil {
		t.Errorf("%v, %v", cmds, err)
	}
	cmds, err := ParseConfig("A=1\nset -g @x $A\n", r.opts())
	if err != nil || !reflect.DeepEqual(cmds[0].Argv, []string{AssignCommand, "A", "1"}) || cmds[1].Argv[3] != "1" || len(r.vars) != 0 {
		t.Errorf("%v, %v, vars %v", cmds, err, r.vars)
	}
}

// An unterminated ${ ends the scan, so many of them take linear time; a
// word too long fails its command only.
func TestDollarBraceLinear(t *testing.T) {
	s := strings.Repeat("${", 300000)
	start := time.Now()
	if _, err := SplitExpand(s, testExpand); err == nil {
		t.Error("no error")
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("took %v", d)
	}
	big := &Expand{Var: func(string) (string, bool) { return strings.Repeat("x", 700<<10), true }}
	r := &confRec{vars: map[string]string{}}
	o := r.opts()
	o.Expand = big
	cmds, err := ParseConfig("set -g @a $X$X\nset -g @b ok\n", o)
	if err != nil || len(cmds) != 2 || cmds[0].Err == nil || cmds[1].Err != nil {
		t.Errorf("%v, %v", cmds, err)
	}
	limit := 1000
	o.Expand = &Expand{Var: func(string) (string, bool) { return strings.Repeat("x", 600), true }, Limit: &limit}
	cmds, err = ParseConfig("set -g @a $X\nset -g @b $X\n", o)
	if err != nil || cmds[0].Err != nil || cmds[1].Err == nil {
		t.Errorf("limit: %v, %v", cmds, err)
	}
}
