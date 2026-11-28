package render

import (
	"fmt"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// setDropLocal sets dropLocalIgnorables for the rest of the test.
func setDropLocal(t testing.TB, drop bool) {
	old := dropLocalIgnorables
	dropLocalIgnorables = drop
	t.Cleanup(func() { dropLocalIgnorables = old })
}

// cellText is the text Draw writes for a cell holding s, but for an empty
// result, which Draw writes as blanks.
func cellText(s string) string {
	b, _ := appendCellText(nil, s)
	return string(b)
}

const (
	flagEngland = "\U0001F3F4\U000E0067\U000E0062\U000E0065\U000E006E\U000E0067\U000E007F"
	flagWales   = "\U0001F3F4\U000E0067\U000E0062\U000E0077\U000E006C\U000E0073\U000E007F"
)

// Legitimate text comes through byte for byte, under either setting.
func TestCellTextKeeps(t *testing.T) {
	for _, s := range []string{
		"a", " ", "~", "日", "각", "\ufffd",
		"\U0001F468\u200d\U0001F469\u200d\U0001F467", // family
		"❤\ufe0f\u200d\U0001F525",                    // heart on fire
		"1\ufe0f\u20e3", "#\ufe0f\u20e3",             // keycaps
		"\U0001F1EB\U0001F1F7", // a regional indicator flag
		flagEngland, flagScotland, flagWales,
		"\U0001F44D\U0001F3FD", "\U0001F469\U0001F3FD\u200d\U0001F4BB", // skin tones
		"می\u200cخواهم", "ی\u200c", // Persian with ZWNJ
		"ب\u200d",             // Arabic with ZWJ
		"क\u094d\u200dष",      // Devanagari conjunct with ZWJ
		"ᠠ\u180b", "ᠠ\u180bᠡ", // Mongolian FVS
		"e\u0301", "o\u0323\u0302", "a" + strings.Repeat("\u0301", 64), // combining marks
		"\u0301",                 // a mark alone
		"\u0600\u06dd\U00013430", // visible format characters
		"\U0001F3F4",             // a black flag alone
	} {
		for _, drop := range []bool{true, false} {
			setDropLocal(t, drop)
			got, all := appendCellText(nil, s)
			if string(got) != s || !all {
				t.Errorf("drop %v: %+q -> %+q, %v", drop, s, got, all)
			}
			if clean, runes, unsure := cleanCellText(s); !clean || runes != utf8.RuneCountInString(s) || unsure != strings.ContainsFunc(s, hieroglyphFormat) {
				t.Errorf("drop %v: cleanCellText(%+q) = %v, %d, %v", drop, s, clean, runes, unsure)
			}
		}
	}
}

func TestCellTextDrops(t *testing.T) {
	for _, tc := range []struct {
		in, drop, keep string // keep: with dropLocalIgnorables unset
	}{
		// always dropped
		{"evil\u202egpj.exe", "evilgpj.exe", "evilgpj.exe"},
		{"a\u2066b\u2069c\u2067d\u2068e", "abcde", "abcde"},
		{"\u202aa\u202cb\u202bc\u202dd\u202e", "abcd", "abcd"},
		{"a\u202e", "a", "a"},
		{"\u202e", "", ""},
		{"a\U000E0041", "a", "a"},
		{"\U000E0067\U000E007F", "", ""},
		{"\U0001F3F4\U000E0047\U000E007F", "\U0001F3F4", "\U0001F3F4"},
		{"a\u2028", "a", "a"}, {"a\u2029", "a", "a"},
		{"\x7f", "", ""}, {"a\x7f", "a", "a"},
		{"\x1b[31m", "[31m", "[31m"}, {"\x00\t\n\r", "", ""},
		{"\u0085", "", ""}, {"a\u009b31m", "a31m", "a31m"}, {"\u0080\u009f", "", ""},
		{"\xff", "", ""}, {"a\xc3", "a", "a"}, {"\xed\xa0\x80", "", ""}, {"\x9b", "", ""},
		{"a\ufff9b\ufffac\ufffb", "abc", "abc"},
		{"\u200d", "", ""}, {"\ufe0f", "", ""}, {"a\u200d\u200d", "a\u200d", "a\u200d"},
		{"a\u202e\u200d", "a\u200d", "a\u200d"},
		{"a\ufe0f\ufe0e", "a\ufe0f", "a\ufe0f"}, {"a\u200d\ufe0f", "a\u200d", "a\u200d"},
		// dropped only while dropLocalIgnorables is set
		{"a\u200e", "a", "a\u200e"}, {"a\u200f", "a", "a\u200f"}, {"a\u061c", "a", "a\u061c"},
		{"a\u200b", "a", "a\u200b"}, {"\u00ad", "", "\u00ad"}, {"a\ufeff", "a", "a\ufeff"},
		{"a\u3164", "a", "a\u3164"}, {"\u115f", "", "\u115f"}, {"a\u2060", "a", "a\u2060"},
		{"a\u034f", "a", "a\u034f"}, {"a\U000E0001", "a", "a"}, {"a\U000E0002", "a", "a\U000E0002"},
		// a local ignorable kept is transparent to the joiner rule
		{"a\u200b\u200d", "a\u200d", "a\u200b\u200d"},
		{"\u200b\u200d", "", "\u200b"},
		// and comes between a black flag and its tags
		{"\U0001F3F4\u200b\U000E0067\U000E0062\U000E007F", "\U0001F3F4", "\U0001F3F4\u200b"},
		{"\u202e\u200e", "", "\u200e"},
	} {
		for _, drop := range []bool{true, false} {
			setDropLocal(t, drop)
			want := tc.keep
			if drop {
				want = tc.drop
			}
			got, all := appendCellText(nil, tc.in)
			if string(got) != want || all != (want == tc.in) {
				t.Errorf("drop %v: %+q -> %+q, %v, want %+q", drop, tc.in, got, all, want)
			}
			if clean, _, _ := cleanCellText(tc.in); clean != (want == tc.in) {
				t.Errorf("drop %v: cleanCellText(%+q) = %v", drop, tc.in, clean)
			}
		}
	}
}

// plainRune is true only where runeClass is rKeep.
func TestPlainRune(t *testing.T) {
	n := 0
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if plainRune(r) {
			n++
			if runeClass(r) != rKeep {
				t.Errorf("plainRune(%U) but class %d", r, runeClass(r))
			}
		}
	}
	for r := rune(0x13430); r <= 0x1343f; r++ {
		if plainRune(r) {
			t.Errorf("plainRune(%U): a terminal may give it no width", r)
		}
	}
	if plainRune(blackFlag) {
		t.Error("plainRune(U+1F3F4): its tags would be taken for stray ones")
	}
	if n < 0xf000 {
		t.Errorf("plainRune covers only %d code points", n)
	}
}

// badOutput returns a complaint about the text a cell filter wrote if it
// holds something the filter drops: a code point always dropped, a tag
// outside a subdivision flag, an rLocal code point if dropLocal, or
// joiners and selectors not directly after a visible character.
func badOutput(s string, dropLocal bool) string {
	if !utf8.ValidString(s) {
		return "invalid UTF-8"
	}
	run, prev := 0, rune(-1)
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		i += n
		switch {
		case alwaysDropped(r):
			return fmt.Sprintf("always-dropped %U", r)
		case isTag(r):
			return "a tag outside a flag"
		case dropLocal && !titleRune(r):
			return "a local ignorable"
		}
		if r == 0x200c || r == 0x200d || unicode.Is(unicode.Variation_Selector, r) {
			if run++; run > 2 || prev < 0 || run == 2 && (r != 0x200c && r != 0x200d || prev == 0x200c || prev == 0x200d) {
				return "joiners or selectors out of place"
			}
		} else if titleRune(r) {
			run = 0
		}
		if titleRune(r) || r == 0x200c || r == 0x200d {
			prev = r
		}
		if r == blackFlag {
			if t := flagTags(s[i:]); t > 0 {
				i += t
				run = 2 // nothing may join on to the flag's tags
			}
		}
	}
	return ""
}

// The cell filter is TitleText's rule without the cut: with the local
// ignorables dropped, its text is TitleText's for any input TitleText
// doesn't cut; with them kept, it is that text with the local ignorables
// still in it. Both outputs hold nothing the filter drops, and filtering
// either again changes nothing. cleanCellText says whether the filter
// changes anything, and counts code points.
func FuzzCellText(f *testing.F) {
	for _, s := range []string{
		"", "a", "evil\u202egpj.exe", flagScotland, "\U0001F3F4\u200b\U000E0067\U000E007F", "1\ufe0f\u20e3",
		"\x1b[31m", "a\u200d\u200d", "a\u200b\u200d", "\u00ad", "\xff\xfe", "\U0001F468\u200d\U0001F469",
		"می\u200c", "a" + strings.Repeat("\u0301", 64), "❤\ufe0f\u200d\U0001F525",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		old := dropLocalIgnorables
		defer func() { dropLocalIgnorables = old }()
		var out [2]string
		for i, drop := range []bool{true, false} {
			dropLocalIgnorables = drop
			b, all := appendCellText(nil, s)
			got := string(b)
			out[i] = got
			if bad := badOutput(got, drop); bad != "" {
				t.Fatalf("drop %v: %+q -> %+q: %s", drop, s, got, bad)
			}
			if again := cellText(got); again != got {
				t.Fatalf("drop %v: not idempotent: %+q, then %+q", drop, got, again)
			}
			if all != (got == s) {
				t.Fatalf("drop %v: %+q -> %+q, all %v", drop, s, got, all)
			}
			clean, runes, unsure := cleanCellText(s)
			if clean != all {
				t.Fatalf("drop %v: cleanCellText(%+q) = %v, filter keeps all: %v", drop, s, clean, all)
			}
			if clean && runes != utf8.RuneCountInString(s) {
				t.Fatalf("drop %v: cleanCellText(%+q) counts %d", drop, s, runes)
			}
			kept := false
			for _, r := range s {
				kept = kept || runeClass(r) == rLocal || r >= 0x13430 && r <= 0x1343f
			}
			if clean && unsure != kept {
				t.Fatalf("drop %v: cleanCellText(%+q) unsure %v", drop, s, unsure)
			}
		}
		if len(s) <= MaxTitle {
			if title := TitleText(s); out[0] != title {
				t.Fatalf("%+q: cell %+q, title %+q", s, out[0], title)
			}
		}
		var stripped strings.Builder
		for _, r := range out[1] {
			if runeClass(r) != rLocal {
				stripped.WriteRune(r)
			}
		}
		if stripped.String() != out[0] {
			t.Fatalf("%+q: kept %+q, without its ignorables %+q, dropped %+q", s, out[1], stripped.String(), out[0])
		}
	})
}
