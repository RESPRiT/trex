package render

import (
	"unicode"
	"unicode/utf8"

	"github.com/clipperhouse/displaywidth"
)

// TitlePush and TitlePop save and restore the outer terminal's window
// title on its title stack (XTWINOPS 22;2 and 23;2). Both are writes; a
// terminal without a title stack ignores them.
const (
	TitlePush = "\x1b[22;2t"
	TitlePop  = "\x1b[23;2t"
)

// MaxTitle is the most bytes of text TitleText keeps.
const MaxTitle = 256

// TitleText is s made safe to put in a title. It drops:
//
//   - each byte that isn't valid UTF-8;
//   - every control character: C0, DEL and C1, so the OSC terminators
//     BEL, ESC and ST, 8-bit or as ESC \, can never end the sequence
//     early;
//   - the line and paragraph separators U+2028 and U+2029, which may
//     break a title into lines;
//   - the interlinear annotation characters U+FFF9 to U+FFFB, which hide
//     text;
//   - every Default_Ignorable_Code_Point but the zero-width joiner and
//     non-joiner (U+200D, U+200C) and the variation selectors (U+180B to
//     U+180D, U+180F, U+FE00 to U+FE0F, U+E0100 to U+E01EF), which emoji
//     and some scripts need. The ignorables are invisible: among them the
//     bidirectional controls (U+061C, U+200E, U+200F, U+202A to U+202E,
//     U+2066 to U+2069), which can make a title read as something else
//     and spill into whatever the terminal draws beside it, U+00AD,
//     U+200B, U+2060 to U+2064, U+FEFF, the Hangul fillers and the tags;
//   - except that the tags of a subdivision flag are kept: U+1F3F4
//     directly followed (nothing between, not even a character dropped)
//     by 1 to 6 tags for digits and small letters (U+E0030 to U+E0039,
//     U+E0061 to U+E007A) and the cancel tag U+E007F. Every other tag is
//     dropped, so is the whole of any other run of tags after U+1F3F4;
//   - a joiner (U+200C, U+200D) or variation selector anywhere but
//     directly after a visible character: after each code point kept
//     that is none of these nor a tag, at most one variation selector
//     and then at most one joiner are kept. Emoji ZWJ sequences (a
//     joiner between pictographs, or a selector and then a joiner, as in
//     U+2764 U+FE0F U+200D U+1F525), keycaps (a selector, then U+20E3,
//     which is visible) and Mongolian free variation selectors survive;
//     a run of them collapses to at most a selector and a joiner, and
//     one at the start goes. Unlike the flag's tags, characters dropped
//     in between don't count: "a", U+202E, U+200D keeps the joiner.
//
// The result is cut to at most MaxTitle bytes, before the first
// character (grapheme cluster) that would not fit, so a flag's tags are
// kept whole or not at all; a single character longer than MaxTitle is
// cut at a code point, and then before any tags that end the cut. TitleText stops reading s once it has more than MaxTitle bytes to
// keep. TitleText(TitleText(s)) == TitleText(s).
func TitleText(s string) string {
	b := make([]byte, 0, min(len(s), MaxTitle+utf8.UTFMax))
	clean := true // b is s so far
	after := 2    // since the last visible code point kept: 0 nothing, 1 a selector, 2 a joiner, or none yet
	for i := 0; i < len(s); {
		if len(b) > MaxTitle {
			clean = false
			break // b goes a code point past the cut
		}
		r, n := utf8.DecodeRuneInString(s[i:])
		i += n
		keep := titleRune(r) && !(r == utf8.RuneError && n == 1)
		switch {
		case !keep, isTag(r):
			keep = false
		case unicode.Is(unicode.Variation_Selector, r):
			if keep = after == 0; keep {
				after = 1
			}
		case r == '\u200c', r == '\u200d':
			if keep = after <= 1; keep {
				after = 2
			}
		default:
			after = 0
		}
		if !keep {
			clean = false
			continue
		}
		b = utf8.AppendRune(b, r)
		if r == blackFlag {
			if t := flagTags(s[i:]); t > 0 {
				b = append(b, s[i:i+t]...)
				i += t
				after = 2
			}
		}
	}
	if len(b) <= MaxTitle {
		if clean {
			return s
		}
		return string(b)
	}
	// Grapheme boundaries depend only on what comes before them and the
	// code point after, so b's boundaries up to MaxTitle are those of
	// the whole text.
	cut := 0
	for g := displaywidth.StringGraphemes(string(b)); g.Next(); {
		n := cut + len(g.Value())
		if n > MaxTitle {
			break
		}
		cut = n
	}
	if cut == 0 {
		for i := range string(b) {
			if i > MaxTitle {
				break
			}
			cut = i
		}
		for cut > 0 {
			r, n := utf8.DecodeLastRune(b[:cut])
			if !isTag(r) {
				break
			}
			cut -= n
		}
	}
	return string(b[:cut])
}

const (
	blackFlag = '\U0001F3F4'
	cancelTag = '\U000E007F'
)

// flagTags returns the length of the subdivision flag tags s starts
// with: 1 to 6 tags for digits and small letters, then the cancel tag; or
// 0 if s doesn't start with them.
func flagTags(s string) int {
	for i, n := 0, 0; i < len(s); n++ {
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		switch {
		case r == cancelTag:
			if n == 0 {
				return 0
			}
			return i
		case n == 6, !(r >= 0xe0030 && r <= 0xe0039 || r >= 0xe0061 && r <= 0xe007a):
			return 0
		}
	}
	return 0
}

// isTag reports whether r is a tag character.
func isTag(r rune) bool { return r >= 0xe0020 && r <= cancelTag }

// titleRune reports whether TitleText keeps r, tags aside.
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

// Title returns the sequence that sets the outer terminal's window title
// to TitleText(s): ESC ] 2 ; text BEL. Write it with Send.
func Title(s string) []byte {
	t := TitleText(s)
	b := make([]byte, 0, len("\x1b]2;\a")+len(t))
	b = append(b, "\x1b]2;"...)
	b = append(b, t...)
	return append(b, '\a')
}
