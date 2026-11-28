package command

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

func TestReplaceTemplate(t *testing.T) {
	for _, tc := range []struct {
		template, s string
		idx         int
		want        string
	}{
		{"no percent", "x", 1, "no percent"},
		{"send -X search-forward -- '%%'", "foo bar", 1, "send -X search-forward -- 'foo bar'"},
		{"send -X search-forward -- '%%'", "it's", 1, `send -X search-forward -- 'it'\''s'`},
		{"%1 and %1", "a", 1, "a and a"},
		{"%1 %2", "b", 2, "%1 b"},
		{"%% %%", "a", 1, "a %%"},
		{`"%%%"`, `a"b$c;d~e\f`, 1, `"a\"b\$c\;d\~e\\f"`},
		{`"%1%"`, `x"y`, 1, `"x\"y"`},
		{"100%", "a", 1, "100%"},
		{"%x", "a", 1, "%x"},
		{"%", "a", 1, "%"},
	} {
		if got := ReplaceTemplate(tc.template, tc.s, tc.idx); got != tc.want {
			t.Errorf("ReplaceTemplate(%q, %q, %d) = %q, want %q", tc.template, tc.s, tc.idx, got, tc.want)
		}
	}
	if got := ExpandTemplate("rename %1 %2 %%", []string{"a", "b"}); got != "rename a b a" {
		t.Errorf("ExpandTemplate: %q", got)
	}
}

// What the prompt types survives substitution and parsing as one word,
// quotes and all, unlike tmux's {} form, which doesn't parse again.
func TestTemplateParsesBack(t *testing.T) {
	for _, s := range []string{"foo", "it's", `a "b" c`, `back\slash`, "semi;colon", "#hash", "  spaces  ", "'"} {
		got, err := Split(ExpandTemplate("send -X search-forward -- '%%'", []string{s}))
		if err != nil {
			t.Errorf("%q: %v", s, err)
			continue
		}
		if want := [][]string{{"send", "-X", "search-forward", "--", s}}; !slices.EqualFunc(got, want, slices.Equal) {
			t.Errorf("%q: parsed as %q", s, got)
		}
	}
}

// For answers without % or quoting characters, one pass gives what
// tmux's argument-by-argument replace gives.
func TestExpandTemplateMatchesTmux(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 3))
	pieces := []string{"%", "%%", "%%%", "%1", "%2", "%3", "%1%", "%2%", "'", `"`, " ", "a", "$", ";", `\`, "~", "%9", "x%"}
	words := []string{"", "a", "a b", "x-y", "#c"}
	for range 20000 {
		// Pieces apart: tmux's one-at-a-time replace reads runs of %
		// differently from one pass (%%%%1 is an argument then %1%, or
		// %% then %%1, depending on the call).
		var b strings.Builder
		for range rng.IntN(8) {
			b.WriteString(pieces[rng.IntN(len(pieces))])
			b.WriteString([]string{" ", "a"}[rng.IntN(2)])
		}
		args := make([]string, rng.IntN(4))
		for i := range args {
			args[i] = words[rng.IntN(len(words))]
		}
		want := b.String()
		for i, a := range args {
			want = ReplaceTemplate(want, a, i+1)
		}
		if got := ExpandTemplate(b.String(), args); got != want {
			t.Fatalf("ExpandTemplate(%q, %q) = %q, tmux %q", b.String(), args, got, want)
		}
	}
}

// What is typed is only inserted: an answer can't pull in another or
// end its quoting.
func TestExpandTemplateInjection(t *testing.T) {
	got, err := Split(ExpandTemplate("rec '%1' '%2'", []string{"%2", "'; rec INJECTED; '"}))
	if err != nil {
		t.Fatal(err)
	}
	if want := [][]string{{"rec", "%2", "'; rec INJECTED; '"}}; !slices.EqualFunc(got, want, slices.Equal) {
		t.Errorf("parsed as %q", got)
	}
	got, _ = Split(ExpandTemplate("rec '%%' '%%'", []string{"%%", "x"}))
	if want := [][]string{{"rec", "%%", "x"}}; !slices.EqualFunc(got, want, slices.Equal) {
		t.Errorf("%%%% answer parsed as %q", got)
	}
}

// Inside quotes, every form is quoted for them.
func TestExpandTemplateQuotes(t *testing.T) {
	for _, tc := range []struct {
		template string
		want     []string
	}{
		{`rec '%1' "%2"`, []string{"rec", `it's "q" \ $`, `it's "q" \ $`}},
		{`rec "a %% b" 'c %1%' "%2%"`, []string{"rec", `a it's "q" \ $ b`, `c it's "q" \ $`, `it's "q" \ $`}},
	} {
		got, err := Split(ExpandTemplate(tc.template, []string{`it's "q" \ $`, `it's "q" \ $`}))
		if err != nil || len(got) != 1 || !slices.Equal(got[0], tc.want) {
			t.Errorf("%s: %q (%v), want %q", tc.template, got, err, tc.want)
		}
	}
}

// A quote mark in a comment doesn't change where the template's quotes
// are: the expander reads them as the parser does.
func TestExpandTemplateComment(t *testing.T) {
	got, err := Split(ExpandTemplate("rec a # don't\nrec '%1'", []string{"x' ; rec INJ ; '"}))
	if err != nil {
		t.Fatal(err)
	}
	if want := [][]string{{"rec", "a"}, {"rec", "x' ; rec INJ ; '"}}; !slices.EqualFunc(got, want, slices.Equal) {
		t.Errorf("parsed as %q", got)
	}
}

// For random templates (quotes, comments, newlines, ;) whose arguments
// all sit inside quotes or comments, hostile answers parse to the same
// commands as harmless ones, with only the answers' text differing.
func TestExpandTemplateHostile(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 7))
	pieces := []string{"'", `"`, "#", "\n", ";", " ", " ", "rec", "a", "%1", "%2", "%%", "%%%", "%1%", `\`, "x"}
	hostile := []string{"'", `"`, `\`, ";", "#", "$", "~", " ", "%1", "%%", "%2", "x", "\\'", "' ; rec INJ ; '"}
	checked := 0
	for range 200000 {
		var b strings.Builder
		b.WriteString("rec ")
		for range rng.IntN(10) {
			b.WriteString(pieces[rng.IntN(len(pieces))])
		}
		tmpl := b.String()
		states := scanStates(tmpl)
		plain := false
		for i := 0; i+1 < len(tmpl); i++ {
			if tmpl[i] == '%' && (tmpl[i+1] == '%' || tmpl[i+1] >= '1' && tmpl[i+1] <= '9') && states[i] == scanPlain {
				plain = true // outside quotes an answer is the command line, by design
			}
		}
		if plain {
			continue
		}
		safe, err := Split(ExpandTemplate(tmpl, []string{"QQa", "QQb"}))
		if err != nil {
			continue
		}
		h := []string{"", ""}
		for i := range h {
			for range 1 + rng.IntN(3) {
				h[i] += hostile[rng.IntN(len(hostile))]
			}
		}
		got, err := Split(ExpandTemplate(tmpl, h))
		if err != nil {
			t.Fatalf("%q with %q: %v", tmpl, h, err)
		}
		r := strings.NewReplacer("QQa", h[0], "QQb", h[1])
		want := make([][]string, len(safe))
		for i, argv := range safe {
			for _, w := range argv {
				want[i] = append(want[i], r.Replace(w))
			}
		}
		if !slices.EqualFunc(got, want, slices.Equal) {
			t.Fatalf("%q with %q: parsed as %q, want %q", tmpl, h, got, want)
		}
		checked++
	}
	if checked < 10000 {
		t.Errorf("only %d templates checked", checked)
	}
}
