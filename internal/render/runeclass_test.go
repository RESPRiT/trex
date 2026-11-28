package render

import (
	"testing"
	"unicode"
)

// titleRune reports whether TitleText keeps r, tags aside: the rule
// TitleText had before it shared runeClass, derived from Unicode's
// properties, kept as the reference runeClass is checked against.
func titleRune(r rune) bool {
	switch {
	case r < 0x20, r >= 0x7f && r <= 0x9f:
		return false
	case r < 0xad:
		return true
	case r == '\u2028', r == '\u2029', r >= '\ufff9' && r <= '\ufffb':
		return false
	case r == '\u200c', r == '\u200d', unicode.Is(unicode.Variation_Selector, r):
		return true
	}
	return !defaultIgnorable(r)
}

// defaultIgnorable reports whether r is a Default_Ignorable_Code_Point,
// derived as Unicode's DerivedCoreProperties.txt derives it.
func defaultIgnorable(r rune) bool {
	if !unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r) && !unicode.Is(unicode.Cf, r) && !unicode.Is(unicode.Variation_Selector, r) {
		return false
	}
	return !unicode.Is(unicode.White_Space, r) && !(r >= 0xfff9 && r <= 0xfffb) &&
		!(r >= 0x13430 && r <= 0x13440) && !unicode.Is(unicode.Prepended_Concatenation_Mark, r)
}

// alwaysDropped reports whether r is one of the code points no title or
// cell ever carries, as listed by hand: C0, DEL, C1, U+2028, U+2029,
// U+FFF9 to U+FFFB, the bidirectional embeddings, overrides and
// isolates, and the language tag U+E0001.
func alwaysDropped(r rune) bool {
	return r < 0x20 || r >= 0x7f && r <= 0x9f || r == 0x2028 || r == 0x2029 ||
		r >= 0xfff9 && r <= 0xfffb || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 ||
		r == 0xe0001
}

// For every code point, runeClass agrees with the title rule as it was
// (so titles are unchanged), and its rDrop class is exactly the list of
// code points always dropped: the rest of what titles drop is rLocal.
func TestRuneClass(t *testing.T) {
	for r := rune(0); r <= unicode.MaxRune; r++ {
		var want uint8
		switch {
		case isTag(r):
			want = rTag
		case r == 0x200c, r == 0x200d:
			want = rJoiner
		case unicode.Is(unicode.Variation_Selector, r):
			want = rVS
		case alwaysDropped(r):
			want = rDrop
		case !titleRune(r):
			want = rLocal
		default:
			want = rKeep
		}
		if got := runeClass(r); got != want {
			t.Errorf("runeClass(%U) = %d, want %d", r, got, want)
		}
	}
}

// The invisible ignorables named one by one are rLocal; the bidirectional
// controls that reach beyond their text are rDrop.
func TestRuneClassNamed(t *testing.T) {
	local := [][2]rune{
		{0x200e, 0x200f}, {0x061c, 0x061c}, {0x00ad, 0x00ad}, {0x200b, 0x200b}, {0x2060, 0x2064},
		{0xfeff, 0xfeff}, {0x115f, 0x1160}, {0x3164, 0x3164}, {0xffa0, 0xffa0}, {0x034f, 0x034f},
		{0x17b4, 0x17b5}, {0x180e, 0x180e}, {0x206a, 0x206f}, {0x1bca0, 0x1bca3}, {0x1d173, 0x1d17a},
	}
	drop := [][2]rune{{0x202a, 0x202e}, {0x2066, 0x2069}, {0x2028, 0x2029}, {0xfff9, 0xfffb}, {0, 0x1f}, {0x7f, 0x9f}, {0xe0001, 0xe0001}}
	for _, c := range []struct {
		ranges [][2]rune
		class  uint8
	}{{local, rLocal}, {drop, rDrop}} {
		for _, rg := range c.ranges {
			for r := rg[0]; r <= rg[1]; r++ {
				if got := runeClass(r); got != c.class {
					t.Errorf("runeClass(%U) = %d, want %d", r, got, c.class)
				}
			}
		}
	}
}
