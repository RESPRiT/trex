package command

import (
	"reflect"
	"strings"
	"testing"
)

func TestSplit(t *testing.T) {
	tests := []struct {
		in   string
		want [][]string
	}{
		{"", nil},
		{"   \t ", nil},
		{"split-window -h", [][]string{{"split-window", "-h"}}},
		{"  select-window   -t 3  ", [][]string{{"select-window", "-t", "3"}}},
		{`rename-window "my win"`, [][]string{{"rename-window", "my win"}}},
		{`rename-window 'my "win"'`, [][]string{{"rename-window", `my "win"`}}},
		{`rename-window 'a\nb'`, [][]string{{"rename-window", `a\nb`}}},
		{`rename-window "a\"b\\c"`, [][]string{{"rename-window", `a"b\c`}}},
		{`rename-window "tab\there"`, [][]string{{"rename-window", "tab\there"}}},
		{`rename-window my\ win`, [][]string{{"rename-window", "my win"}}},
		{`rename-window a"b c"'d e'`, [][]string{{"rename-window", "ab cd e"}}},
		{`rename-window ""`, [][]string{{"rename-window", ""}}},
		{`send-keys "\u00e9\U0001F600" \e`, [][]string{{"send-keys", "é😀", "\x1b"}}},
		{"new-window; split-window -h", [][]string{{"new-window"}, {"split-window", "-h"}}},
		{"new-window ; split-window", [][]string{{"new-window"}, {"split-window"}}},
		{`bind x kill-pane \; new-window`, [][]string{{"bind", "x", "kill-pane", ";", "new-window"}}},
		{`display "a;b"`, [][]string{{"display", "a;b"}}},
		{";; new-window ;", [][]string{{"new-window"}}},
		{"# a comment", nil},
		{"new-window # trailing comment", [][]string{{"new-window"}}},
		{"new-window #c ; still comment\nkill-pane", [][]string{{"new-window"}, {"kill-pane"}}},
		{"display a#b", [][]string{{"display", "a#b"}}},
		{`display "#b"`, [][]string{{"display", "#b"}}},
		{`display \#b`, [][]string{{"display", "#b"}}},
		{"new-window\nkill-pane\n", [][]string{{"new-window"}, {"kill-pane"}}},
		{"split-window \\\n  -h", [][]string{{"split-window", "-h"}}},
		{"display \"a\\\nb\"", [][]string{{"display", "ab"}}},
		{"display 'a\nb'", [][]string{{"display", "a\nb"}}},
		{"split-window \\\r\n  -h", [][]string{{"split-window", "-h"}}},
		{"display \"a\\\r\nb\"", [][]string{{"display", "ab"}}},
		{"new-window\r\nkill-pane", [][]string{{"new-window"}, {"kill-pane"}}},
	}
	for _, tt := range tests {
		got, err := Split(tt.in)
		if err != nil {
			t.Errorf("Split(%q): %v", tt.in, err)
			continue
		}
		if !reflect.DeepEqual(got, tt.want) {
			t.Errorf("Split(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestSplitErrors(t *testing.T) {
	tests := []struct{ in, err string }{
		{`display 'abc`, "unterminated single quote"},
		{`display "abc`, "unterminated double quote"},
		{`display "abc\"`, "unterminated double quote"},
		{`display abc\`, "trailing backslash"},
		{`display "abc\`, "trailing backslash"},
		{`display \u12`, `invalid \u escape`},
		{`display \uzzzz`, `invalid \u escape`},
		{`display \UFFFFFFFF`, `invalid \U escape`},
		{`display \ud800`, `invalid \u escape`},
		{`display "\uDFFF"`, `invalid \u escape`},
		{`display \U0000D912`, `invalid \U escape`},
	}
	for _, tt := range tests {
		got, err := Split(tt.in)
		if err == nil || !strings.Contains(err.Error(), tt.err) {
			t.Errorf("Split(%q) = %q, %v; want error %q", tt.in, got, err, tt.err)
		}
	}
}

func TestQuoteRoundTrip(t *testing.T) {
	for _, w := range []string{"plain", "", "a b", "a;b", "#x", `it's`, `say "hi"`, `back\slash`, "line\nbreak", "-t"} {
		got, err := Split("cmd " + quote(w))
		if err != nil || len(got) != 1 || len(got[0]) != 2 || got[0][1] != w {
			t.Errorf("quote(%q) = %s, splits to %q, %v", w, quote(w), got, err)
		}
	}
}
