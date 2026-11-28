package render

import (
	"fmt"
	"slices"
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

func TestExtendsLeft(t *testing.T) {
	for _, tc := range []struct {
		left, right string
		want        bool
	}{
		{"\U0001F44D", "\U0001F3FD", true},
		{"a", "\U0001F3FD", true}, // whatever the left
		{"\U0001F1EB", "\U0001F1F7", true},
		{"\U0001F1EB\U0001F1F7", "\U0001F1E9", false},
		{"\U0001F1EBᆨ", "\U0001F1F7", true},
		{"a", "\U0001F1F7", false},
		{"ᄀ", "가", true}, {"ᄀ", "각", true}, {"ᄀ", "ᄀ", true}, {"ᄀ", "ᅡ", true},
		{"ꥠ", "가", true}, {"ꥼ", "가", true}, {"\u115f", "가", true},
		{"가", "각", false}, {"각", "가", false}, // plain Korean
		{"가", "ᆨ", true}, {"가", "ᅡ", true}, {"각", "ᆨ", true}, {"각", "ᅡ", false},
		{"ᅡ", "ᆨ", true}, {"ᆨ", "ᆨ", true}, {"ᆨ", "ᅡ", false},
		{"가", "ퟋ", true}, {"ᄀ", "ힰ", true}, {"ᅠ", "가", false},
		{"\U0001F468\u200d", "\U0001F469", true}, {"\U0001F468\u200d", "❤", true},
		{"\U0001F468\u200d", "日", false}, {"\U0001F468\u200d", "가", false},
		{"日", "日", false}, {"a", "\U0001F600", false}, {"\U0001F600", "\U0001F600", false},
		{"日", "\u09be", true}, {"日", "\u0cc0", true}, {"a", "\u302e", true}, {"ｶ", "\uff9e", true}, // Other_Grapheme_Extend
		{"日", "\u102b", false}, {"日", "\uff9d", false}, {"日", "\u302a", false},
	} {
		if got := mayExtend(tc.right[0]) && extendsLeft(tc.left, tc.right); got != tc.want {
			t.Errorf("extendsLeft(%+q, %+q) = %v", tc.left, tc.right, got)
		}
	}
}

// For every code point that extendsLeft can be true for at the start of
// a cell, after any of the kinds of cell its rules look at, mayExtend is
// true for its first byte and mayJoin for the two; mayJoin is, after a
// cell ending in any code point, for the kana and syllables it rules
// out; extendsLeft is true for every spacing mark; and spacingMark's
// lookup is spacingMarkSlow.
func TestMayExtend(t *testing.T) {
	lefts := []string{
		"", "a", "\u65e5", "\U0001F468\u200d", "a\u200d", "\U0001F1EB", "\U0001F1EB\U0001F1F7",
		"\u1100", "\ua960", "\u1161", "\ud7b0", "\u11a8", "\ud7cb", "\uac00", "\uac01",
		"\ub098", "\ub099", "\ud788", "\ud7a3", "\uac01\u11a8", "\uac00\u1161", // LV and LVT of other lead bytes, an LVT then a T, an LV then a V
	}
	n := 0
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if r >= 0xd800 && r <= 0xdfff {
			continue
		}
		s := string(r)
		acts := false
		for _, l := range lefts {
			acts = acts || extendsLeft(l, s)
		}
		if !acts {
			continue
		}
		n++
		if !mayExtend(s[0]) {
			t.Errorf("mayExtend(%#x) false for %U", s[0], r)
		}
		for _, l := range lefts {
			if extendsLeft(l, s) && !mayJoin(l, s) {
				t.Errorf("mayJoin(%+q, %U) false", l, r)
			}
		}
	}
	// mayJoin's tests of left, with every code point ending it.
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if r >= 0xd800 && r <= 0xdfff {
			continue
		}
		for _, l := range []string{string(r), "a" + string(r), string(r) + "\u200d"} {
			for _, s := range []string{"\u3042", "\u30a2", "\u302e", "\u3000", "\ub098", "\ucc28", "\uac00", "\ud7a3"} {
				if extendsLeft(l, s) && !mayJoin(l, s) {
					t.Errorf("mayJoin(%+q, %+q) false", l, s)
				}
			}
		}
	}
	if n < 100000 {
		t.Errorf("only %d code points", n)
	}
	count := 0
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if spacingMark(r) != spacingMarkSlow(r) {
			t.Errorf("spacingMark(%U) disagrees with spacingMarkSlow", r)
		}
		if !spacingMark(r) {
			continue
		}
		count++
		if !extendsLeft("\u65e5", string(r)) {
			t.Errorf("extendsLeft misses the spacing mark %U", r)
		}
	}
	if count < 430 || count > 460 {
		t.Errorf("%d spacing marks", count)
	}
	t.Logf("%d code points extendsLeft acts on, %d spacing marks in %d blocks", n, count, len(spacingMarkBits))
}

// The hand-written classes of the joining code, against what Go's
// tables say of the same code points: each fails loudly if an upgrade
// of Go's Unicode tables moves a code point out of what its comment
// claims.
func TestHandWrittenClasses(t *testing.T) {
	is := func(r rune, cat string) bool { return unicode.Is(unicode.Categories[cat], r) }
	assigned := func(r rune) bool {
		return unicode.In(r, unicode.L, unicode.M, unicode.N, unicode.P, unicode.S, unicode.Z, unicode.Cc, unicode.Cf)
	}

	// Emoji_Modifier: the five skin tones are Sk, and are all the Sk
	// of their block.
	for r := rune(0x1f300); r <= 0x1f3ff; r++ {
		if is(r, "Sk") != emojiModifier(r) {
			t.Errorf("%U: Sk %v, emoji modifier %v", r, is(r, "Sk"), emojiModifier(r))
		}
	}

	// Regional_Indicator: isRI reads its bounds from Go's table, which
	// must still be one range, of So.
	ri := unicode.Regional_Indicator
	if len(ri.R16) != 0 || len(ri.R32) != 1 || ri.R32[0].Stride != 1 {
		t.Errorf("Regional_Indicator is no longer one range: %v %v", ri.R16, ri.R32)
	}
	for r := riFirst; r <= riLast; r++ {
		if !is(r, "So") {
			t.Errorf("%U, a regional indicator, is not So", r)
		}
	}

	// Hangul_Syllable_Type: every range is Hangul letters (Lo), and
	// covers every Hangul letter of the jamo and syllable blocks, which
	// end with code points that aren't assigned. Where in a block L
	// ends and V starts, or V and T, Go's tables don't say.
	for _, g := range hangulTypes {
		if g.lo < hangulTypes[0].lo {
			t.Errorf("hangulTypes starts at %U, not its lowest, %U", hangulTypes[0].lo, g.lo)
		}
		for r := g.lo; r <= g.hi; r++ {
			if !is(r, "Lo") || !unicode.Is(unicode.Hangul, r) {
				t.Errorf("%U, Hangul type %d, is not a Hangul letter", r, hangul(r))
			}
		}
	}
	for _, block := range [][2]rune{{0x1100, 0x11ff}, {0xa960, 0xa97f}, {0xac00, 0xd7af}, {0xd7b0, 0xd7ff}} {
		for r := block[0]; r <= block[1]; r++ {
			if lo := is(r, "Lo") && unicode.Is(unicode.Hangul, r); lo != (hangul(r) != 0) {
				t.Errorf("%U: Hangul letter %v, Hangul type %d", r, lo, hangul(r))
			}
			if hangul(r) == 0 && assigned(r) {
				t.Errorf("%U is assigned but has no Hangul type", r)
			}
		}
	}
	if n := 0xd7a3 - 0xac00 + 1; n != 19*21*28 {
		t.Errorf("%d syllables", n)
	}
	// endsInL is hangulL in UTF-8, after any code point.
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if r >= 0xd800 && r <= 0xdfff {
			continue
		}
		if endsInL(string(r)) != (hangul(r) == hangulL) || endsInL("\u65e5"+string(r)) != (hangul(r) == hangulL) {
			t.Errorf("endsInL(%U) = %v", r, endsInL(string(r)))
		}
	}

	// SpacingMark, UAX #29's list: what it adds isn't Mc already (Lo),
	// what it takes out is Mc and not Extend (were it
	// Other_Grapheme_Extend, it would join as Extend).
	eachRune(spacingMarkAlso, func(r rune) {
		if !is(r, "Lo") || unicode.Is(unicode.Other_Grapheme_Extend, r) {
			t.Errorf("%U, added to SpacingMark, is not Lo or is Extend", r)
		}
	})
	eachRune(spacingMarkNot, func(r rune) {
		if !is(r, "Mc") || unicode.Is(unicode.Other_Grapheme_Extend, r) {
			t.Errorf("%U, taken out of SpacingMark, is not Mc or is Extend", r)
		}
	})

	// Extended_Pictographic: Go has no table, so only the two left out
	// can be checked, still symbols below U+2000, which mayExtend
	// doesn't pass.
	for _, r := range []rune{0xa9, 0xae} {
		if !is(r, "So") || mayExtend(string(r)[0]) {
			t.Errorf("%U", r)
		}
	}
	// SpacingMark's list and the Hangul types against what a
	// clustering terminal does: TestClassesAgainstOracle.
}

// joinsLeft's own Hangul ranges hold every V and T of hangulTypes, and
// besides them only the eight unassigned code points its comment names.
func TestJoinsLeftHangul(t *testing.T) {
	var extra []rune
	for r := rune(0x1100); r <= 0xd7ff; r++ {
		h := hangul(r)
		in := r >= 0x1160 && r <= 0x11ff || r >= 0xd7b0 && r <= 0xd7ff
		if (h == hangulV || h == hangulT) && !joinsLeft(r) {
			t.Errorf("%U, Hangul type %d, isn't joinsLeft", r, h)
		}
		if in && h != hangulV && h != hangulT {
			extra = append(extra, r)
		}
	}
	if want := []rune{0xd7c7, 0xd7c8, 0xd7c9, 0xd7ca, 0xd7fc, 0xd7fd, 0xd7fe, 0xd7ff}; !slices.Equal(extra, want) {
		t.Errorf("joinsLeft's Hangul ranges hold %U besides V and T, not %U", extra, want)
	}
}

// The hand-written classes were taken from Unicode 17.0, Go's tables'
// version: after a Go upgrade moves them on, this fails with what to do.
func TestUnicodeVersion(t *testing.T) {
	if unicode.Version != "17.0.0" {
		t.Errorf(`Go's Unicode tables are %s; the hand-written classes in celltext.go are from 17.0.0.
Re-read, in the new version's Unicode Character Database:
  - UAX #29 (tr29), table 2, and auxiliary/GraphemeBreakProperty.txt: SpacingMark's
    additions and exceptions (spacingMarkAlso, spacingMarkNot), and Prepend (the list
    in the comment above extendsLeft, and TestPrependShifts);
  - emoji/emoji-data.txt: Emoji_Modifier (emojiModifierFirst, emojiModifierLast) and
    Extended_Pictographic (pictographicFirst, pictographicLast, pictographicFrom);
  - HangulSyllableType.txt: hangulTypes (and joinsLeft's and endsInL's ranges);
and update scanMissed in renderer_test.go, and the version named in celltext.go's
comments and here. Then run every check of the classes, the scan of every code point included:
  TREX_SCAN_ALL=1 go test ./internal/render -run 'TestOuterScan|TestClassesAgainstOracle|TestHandWrittenClasses|TestMayExtend|TestJoinsLeftHangul|TestExtendsLeft|TestPrependShifts'
(with PKG_CONFIG and PKG_CONFIG_PATH set for libghostty-vt, as make test sets them).`, unicode.Version)
	}
}
