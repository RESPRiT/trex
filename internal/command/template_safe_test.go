package command

import (
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// oracleRun is one run of an expanded template through the oracle
// registry: the rec commands' arguments in order, and the answer the
// inner command-prompt gets.
type oracleRun struct {
	recs  [][]string
	inner string
	depth int
	err   error
}

// oracleRegistry has the commands that parse arguments again, as trex's
// run them (Spec.Reparses): if-shell (-F cond: "1" runs the first command
// line, anything else the second), bind-key (bound and pressed at once:
// its one command word, or its several words), command-prompt (its
// template answered with run.inner); and rec, which records.
func oracleRegistry() *Registry[*oracleRun] {
	r := NewRegistry[*oracleRun]()
	var runList func(run *oracleRun, l List) error
	exec := func(run *oracleRun, src string) error {
		if run.depth++; run.depth > 20 {
			return fmt.Errorf("too deep")
		}
		defer func() { run.depth-- }()
		l, err := r.Parse(src)
		if err != nil {
			return err
		}
		return runList(run, l)
	}
	runList = func(run *oracleRun, l List) error {
		for _, c := range l {
			if err := r.Exec(run, c); err != nil {
				return err
			}
		}
		return nil
	}
	r.Register(Spec{Name: "rec", MaxArgs: -1}, func(run *oracleRun, a *Args) error {
		run.recs = append(run.recs, slices.Clone(a.Positional))
		return nil
	})
	r.Register(Spec{Name: "if-shell", Alias: "if", Flags: "Ft:", MinArgs: 2, MaxArgs: 3,
		Reparses: func(a *Args) Reparse {
			rp := Reparse{Words: -1}
			for i := 1; i < len(a.Positional) && i <= 2; i++ {
				rp.Lines = append(rp.Lines, i)
			}
			return rp
		}}, func(run *oracleRun, a *Args) error {
		switch {
		case a.Positional[0] == "1":
			return exec(run, a.Positional[1])
		case len(a.Positional) > 2:
			return exec(run, a.Positional[2])
		}
		return nil
	})
	r.Register(Spec{Name: "bind-key", Alias: "bind", Flags: "nrT:N:", MinArgs: 1, MaxArgs: -1,
		Reparses: func(a *Args) Reparse {
			switch {
			case len(a.Positional) == 2:
				return Reparse{Lines: []int{1}, Words: -1}
			case len(a.Positional) > 2:
				return Reparse{Words: 1}
			}
			return Reparse{Words: -1}
		}}, func(run *oracleRun, a *Args) error {
		l, err := r.ParseWords(a.Positional[1:])
		if err != nil {
			return err
		}
		return runList(run, l)
	})
	r.Register(Spec{Name: "command-prompt", Flags: "p:", MaxArgs: 1,
		Reparses: func(a *Args) Reparse {
			if len(a.Positional) > 0 {
				return Reparse{Templates: []int{0}, Words: -1}
			}
			return Reparse{Words: -1}
		}}, func(run *oracleRun, a *Args) error {
		out, err := ExpandTemplateSafe(a.Positional[0], []string{run.inner}, r.Nesting)
		if err != nil {
			return err
		}
		return exec(run, out)
	})
	r.Register(Spec{Name: AssignCommand, MinArgs: 2, MaxArgs: 2}, func(*oracleRun, *Args) error { return nil })
	r.SetExpand(&Expand{Var: func(string) (string, bool) { return "EXP", true }, Home: func(string) (string, bool) { return "/H", true }})
	return r
}

// Quoting of a template inside another.
func sq(t string) string { return "'" + strings.ReplaceAll(t, "'", `'\''`) + "'" }
func dq(t string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "$", `\$`, "~", `\~`).Replace(t) + `"`
}

// oracleTemplates builds templates from leaves and wrappers, each with
// the class it falls in: "exact" (the answer must arrive whole) or the
// reason it must be refused.
//
// With spelled, some templates also spell the first placeholder's mark
// under the fixed salt (fixedSalt) through quotes or escapes, at the
// placeholder's own level: refused.
func oracleTemplates(rnd *rand.Rand, n int, spelled bool) [][2]string {
	leaves := []string{
		`rec -- a '%%' b`, `rec -- a "%%" b`, `rec -- a "p%%s" b`, `rec -- a 'p%%' b`,
		// Several placeholders, repeated, in differing quoting.
		`rec -- "%1" '%1'`, `rec -- '%1' b "%2" '%1'`, `rec -- "p%1" 'q%1' "%%" ; rec -- '%2'`,
	}
	nestedLeaves := []string{`rec -- a x%%y b`, `rec -- a %% b`, `rec -- %1 "%1" '%1' b`, `rec -- '%1' x%2y %1 b`} // bare: exact once nested
	refusals := map[string]string{
		`rec -- a {p %% s} b`:                   "block not parsed again",
		`rec -- a {p '%%' s} b`:                 "block not parsed again",
		`command-prompt -p q 'rec -- a "%%" b'`: "nested template",
		`bind '%1' F5 'rec -- %2 '`:             "flag/key position",
		`if -F '%1' 1 2 'rec -- %2 '`:           "flag/key position",
		`if -F 1 'rec -- a # %%'`:               "comment",
		`bind x rec -- a %%`:                    "ends a bind word",
	}
	wrap := func(t string, k int) string {
		switch k {
		case 0:
			return "if -F 1 " + sq(t)
		case 1:
			return "if -F 1 " + dq(t)
		case 2:
			return "if -F 1 { " + t + " }"
		case 3:
			return "if -F 0 'rec -- no' " + sq(t) // the else branch
		case 4:
			return "if -F 0 { rec -- no } { " + t + " }"
		case 5:
			return "bind x " + sq(t) // the single command word
		case 6:
			return "bind x { " + t + " }"
		case 7:
			return "bind x if -F 1 " + sq(t) // bind-key's several words
		case 8:
			return "rec -- pre ; " + t // a ; list
		}
		// A nested prompt whose own placeholder the outer expansion
		// doesn't see (\% in double quotes), the outer answer beside it.
		return t + " ; command-prompt -p q \"rec -- inner '\\%%'\""
	}
	var out [][2]string
	seen := map[string]bool{}
	for len(out) < n {
		var t, class string
		switch r := rnd.IntN(10); {
		case r < 2:
			t, class = keysOf(refusals)[rnd.IntN(len(refusals))], ""
			class = refusals[t]
		case r < 4:
			t, class = nestedLeaves[rnd.IntN(len(nestedLeaves))], "exact"
		default:
			t, class = leaves[rnd.IntN(len(leaves))], "exact"
		}
		bare := slices.Contains(nestedLeaves, t)
		if spelled && class == "exact" && rnd.IntN(4) == 0 {
			t, class = "rec -- "+spelledMarks[rnd.IntN(len(spelledMarks))]+" ; "+t, "spelled mark"
		}
		depth := rnd.IntN(5) // 0: the leaf itself is the template
		if bare || class != "exact" {
			depth = max(depth, 1)
		}
		for d := range depth {
			k := rnd.IntN(10)
			if bare && d == 0 && k >= 8 {
				k = 0 // a bare placeholder must be nested at least once
			}
			if k == 9 && d != depth-1 {
				k = 8 // the nested prompt's \% works at the top only
			}
			t = wrap(t, k)
		}
		if !seen[t] {
			seen[t] = true
			out = append(out, [2]string{t, class})
		}
	}
	return out
}

// fixedSalt is the salt tests fix (withSalt) to spell marks.
const fixedSalt = "ZTREXPH"

// spelledMarks spell fixedSalt's mark 0 without its text.
var spelledMarks = []string{`ZTREX\PH0Q`, `ZTREX''PH0Q`, `ZTREX"PH0Q"`, `"\132TREXPH0Q"`}

// withSalt fixes the marks' salt for a test.
func withSalt(t *testing.T, salt string) {
	old := markSalt
	markSalt = func() string { return salt }
	t.Cleanup(func() { markSalt = old })
}

func keysOf(m map[string]string) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

var oracleAnswers = []string{
	"'", `"`, `\`, ";", "\n", "\r", "\r\n", "#", "$", "{", "}", "~", "%", "$HOME", "${X}", "${X", "\\\n", "\x00",
	"-n", "-t", "--", "%1", "%%", "' ; rec INJ ; '", `" ; rec INJ ; "`, "} ; rec INJ ; {", "x\nrec INJ", "a;",
	"%if 1", "#{x}", "~/x", "", " ", `x\`, `\'`, "\xff\xfe", strings.Repeat("Z", 64<<10),
	// The marks' own text: an answer must never be taken for a mark.
	"ZTREXPH0Q", "ZTREXPH1Q", "ZTREXPH2Q", "ZTREXPHx0Q", "ZTREXPHx1Q", "ZTREXPH", "PH1Q", "ZTREXPH1",
	`ZTREXPH1Q" ; rec INJ #`, `ZTREXPH1Q' ; rec INJ #`, `ZTREXPH0Q} ; rec INJ ; {`,
}

// TestTemplateOracle runs templates nested 1 to 4 deep (quotes, blocks,
// if-shell's two branches, bind-key's word and words, ; lists, a nested
// command-prompt answered too) with dangerous answers: an accepted
// template runs the same commands as with a benign answer, the answer
// as one exact argument where the benign one was; a template meant to be
// refused is, whatever the answer. TREX_ORACLE_TEMPLATES sets the size
// (default 600 each way). It runs with the random salt, then with the
// salt fixed so that answers and templates can spell the marks.
func TestTemplateOracle(t *testing.T) {
	n := 600
	if s := os.Getenv("TREX_ORACLE_TEMPLATES"); s != "" {
		n, _ = strconv.Atoi(s)
	}
	t.Run("random", func(t *testing.T) { templateOracle(t, n, false) })
	t.Run("fixed", func(t *testing.T) {
		withSalt(t, fixedSalt)
		templateOracle(t, n, true)
	})
}

func templateOracle(t *testing.T, n int, spelled bool) {
	rnd := rand.New(rand.NewPCG(7, 11))
	r := oracleRegistry()
	const benign, innerBenign = "BENIGNANSWER", "INNERBENIGN"
	accepted, cases, fails := 0, 0, 0
	refused := map[string]int{}
	for _, tc := range oracleTemplates(rnd, n, spelled) {
		tmpl, class := tc[0], tc[1]
		if _, err := ExpandTemplateSafe(tmpl, []string{benign, benign}, r.Nesting); err != nil {
			if class == "spelled mark" && !strings.Contains(err.Error(), errSpelledMark.Error()) {
				t.Errorf("%s: %v, not as a spelled mark", tmpl, err)
				fails++
			} else if class == "exact" {
				t.Errorf("refused %s: %v", tmpl, err)
				fails++
			} else {
				refused[class]++
			}
			continue
		}
		if class != "exact" {
			t.Errorf("not refused (%s): %s", class, tmpl)
			fails++
			continue
		}
		accepted++
		run := func(answer, inner string) (*oracleRun, error) {
			out, err := ExpandTemplateSafe(tmpl, []string{answer, answer}, r.Nesting)
			if err != nil {
				return nil, err
			}
			res := &oracleRun{inner: inner}
			l, err := r.Parse(out)
			if err == nil {
				for _, c := range l {
					if err = r.Exec(res, c); err != nil {
						break
					}
				}
			}
			return res, err
		}
		want, err := run(benign, innerBenign)
		if err != nil {
			t.Errorf("%s with a benign answer: %v", tmpl, err)
			fails++
			continue
		}
		for _, a := range oracleAnswers {
			for _, inner := range []string{innerBenign, a} {
				cases++
				got, err := run(a, inner)
				if err != nil || len(got.recs) != len(want.recs) {
					fails++
					if fails < 20 {
						var recs [][]string
						if got != nil {
							recs = got.recs
						}
						t.Errorf("%s with %q / %q: %v, ran %q, want %q", tmpl, a, inner, err, recs, want.recs)
					}
					continue
				}
				for i, w := range want.recs {
					exp := slices.Clone(w)
					for j := range exp {
						exp[j] = strings.ReplaceAll(exp[j], benign, a)
						exp[j] = strings.ReplaceAll(exp[j], innerBenign, inner)
					}
					if !slices.Equal(got.recs[i], exp) {
						fails++
						if fails < 20 {
							t.Errorf("%s with %q / %q: rec %d = %q, want %q", tmpl, a, inner, i, got.recs[i], exp)
						}
					}
				}
			}
		}
	}
	t.Logf("templates %d: accepted %d (%d cases), refused %v, failures %d", n, accepted, cases, refused, fails)
}

// The reviewer's reproductions, refused.
func TestTemplateRefusals(t *testing.T) {
	r := oracleRegistry()
	for tmpl, want := range map[string]string{
		`command-prompt -p q 'rec -- a "%%" b'`: "template: in a nested command-prompt's template (%%)",
		`rec -- a {p '%%' s} b`:                 "template: in a { } block rec doesn't parse again (%%)",
		`rec -- a {p %% s} b`:                   "template: in a { } block rec doesn't parse again (%%)",
		`if -F 1 'rec -- a {p %% s} b'`:         "template: in a { } block rec doesn't parse again (%%)",
		`bind '%1' F5 'rec -- %2 '`:             "template: where bind reads a flag, a key or a condition (%1)",
		`if -F '%1' 1 2 'rec -- %2 '`:           "template: in a if whose arguments can't be told (%1)", // 4 arguments: only -t's value could make it 3
		`if -F '%1' 'rec -- %2 '`:               "template: where if reads a flag, a key or a condition (%1)",
		`if -F 1 "rec # %%"`:                    "template: can't be placed (%%)",
		`bind x rec %%`:                         "template: ends a bind-key word (%%)",
	} {
		if _, err := ExpandTemplateSafe(tmpl, []string{"a", "b"}, r.Nesting); err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %q", tmpl, err, want)
		}
	}
	// After --, a placeholder in the key's or the condition's place can't
	// be a flag.
	for _, tmpl := range []string{`bind -- '%1' 'rec -- a'`, `if -F -- '%1' 'rec -- a'`} {
		if _, err := ExpandTemplateSafe(tmpl, []string{"-n"}, r.Nesting); err != nil {
			t.Errorf("%s: %v", tmpl, err)
		}
	}
}

// A placeholder bare in the template itself is quoted as ExpandTemplate
// (main's) quotes it.
func TestTemplateBareAsBefore(t *testing.T) {
	r := oracleRegistry()
	rnd := rand.New(rand.NewPCG(3, 4))
	for _, tmpl := range []string{"rec %%", "rec %1", "rec %%%", "rec %1%", "rec a%%b", "%1"} {
		for range 2000 {
			a := oracleAnswers[rnd.IntN(len(oracleAnswers))] + oracleAnswers[rnd.IntN(len(oracleAnswers))]
			want := ExpandTemplate(tmpl, []string{a})
			got, err := ExpandTemplateSafe(tmpl, []string{a}, r.Nesting)
			if err != nil || got != want {
				t.Fatalf("%s with %q: %q, %v; ExpandTemplate %q", tmpl, a, got, err, want)
			}
		}
	}
	for a, want := range map[string]string{`C:\x`: "C:x", `a\ b`: "a b"} {
		out, _ := ExpandTemplateSafe("rec %%", []string{a}, r.Nesting)
		argvs, err := Split(out)
		if err != nil || len(argvs) != 1 || len(argvs[0]) != 2 || argvs[0][1] != want {
			t.Errorf("rec %%%% with %q: %q", a, argvs)
		}
	}
}

// ${X}'s structure: a later quoted placeholder is still quoted.
func TestTemplateAfterVariable(t *testing.T) {
	r := oracleRegistry()
	out, err := ExpandTemplateSafe("rec ${X}x '%1'", []string{"a b"}, r.Nesting)
	if err != nil {
		t.Fatal(err)
	}
	l, err := r.Parse(out)
	if err != nil || !slices.Equal(l[0].Args.Positional, []string{"EXPx", "a b"}) {
		t.Errorf("%q: %v %v", out, l, err)
	}
}

// The independent check's injections: an answer holding a mark's text
// was taken for the mark when answers went in one at a time.
func TestTemplateMarkAnswers(t *testing.T) {
	withSalt(t, fixedSalt)
	r := oracleRegistry()
	for _, tc := range []struct{ tmpl, answer string }{
		{`rec -- "%1" '%1'`, `ZTREXPH1Q" ; rec INJ #`},
		{`rec -- '%1' ; rec "renamed to %1"`, `ZTREXPH1Q' ; rec INJ #`},
		{`bind M command-prompt -p q "rec -- '%1' ; rec \"renamed to %1\""`, ""},
		{`rec -- "%1" '%1'`, `ZTREXPH1Q`},
		{`rec -- "%1" '%1'`, `ZTREXPH0Q`},
	} {
		if tc.answer == "" {
			continue // the bind form is TestPromptTemplateRefusals' kind, run in client
		}
		out, err := ExpandTemplateSafe(tc.tmpl, []string{tc.answer}, r.Nesting)
		if err != nil {
			t.Fatalf("%s: %v", tc.tmpl, err)
		}
		run := &oracleRun{}
		l, err := r.Parse(out)
		if err != nil {
			t.Fatalf("%s → %q: %v", tc.tmpl, out, err)
		}
		for _, c := range l {
			if err := r.Exec(run, c); err != nil {
				t.Fatal(err)
			}
		}
		for _, rec := range run.recs {
			for _, a := range rec {
				if a == "INJ" {
					t.Errorf("%s with %q ran %q", tc.tmpl, tc.answer, run.recs)
				}
			}
		}
		if !slices.Contains(run.recs[0], tc.answer) {
			t.Errorf("%s with %q: %q", tc.tmpl, tc.answer, run.recs)
		}
	}
}

// A template spelling a mark through quotes or escapes: refused when the
// salt is the one it spells (fixed for the test); with the random salt,
// the spelling is plain text and the answer arrives exact.
func TestTemplateSpelledMarks(t *testing.T) {
	r := oracleRegistry()
	type tc struct{ tmpl, answer string }
	cases := []tc{
		{`rec -- ZTREX\PH0Q ; if -F 1 'rec -- "%%"'`, `x" ; rec INJ #`},
		{`if -F 1 'rec -- ZTREX''PH0Q' ; rec -- "%%"`, "a b"},
	}
	for _, sp := range spelledMarks {
		inner := "rec -- " + sp + ` ; rec -- "%%"`
		for range 3 { // depths 1 to 3
			cases = append(cases, tc{inner, `x" ; rec INJ #`})
			inner = "if -F 1 " + sq(inner)
		}
	}
	run := func(c tc) ([][]string, error) {
		out, err := ExpandTemplateSafe(c.tmpl, []string{c.answer}, r.Nesting)
		if err != nil {
			return nil, err
		}
		res := &oracleRun{}
		l, err := r.Parse(out)
		if err != nil {
			return nil, err
		}
		for _, cmd := range l {
			if err := r.Exec(res, cmd); err != nil {
				return nil, err
			}
		}
		return res.recs, nil
	}
	for _, c := range cases {
		recs, err := run(c)
		if err != nil || len(recs) != 2 || !slices.Equal(recs[0], []string{fixedSalt + "0Q"}) || !slices.Equal(recs[1], []string{c.answer}) {
			t.Errorf("random salt, %s with %q: %q, %v", c.tmpl, c.answer, recs, err)
		}
	}
	withSalt(t, fixedSalt)
	for _, c := range cases {
		if recs, err := run(c); err == nil || err.Error() != "template: text that reads as trex's placeholder mark (%%)" {
			t.Errorf("fixed salt, %s: %q, %v", c.tmpl, recs, err)
		}
	}
}
