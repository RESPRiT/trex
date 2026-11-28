package render

import (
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
// That is the rule cells are written by (appendFiltered), with every
// rLocal code point dropped whatever dropLocalIgnorables says.
//
// The result is cut to at most MaxTitle bytes, before the first
// character (grapheme cluster) that would not fit, so a flag's tags are
// kept whole or not at all; a single character longer than MaxTitle is
// cut at a code point, and then before any tags that end the cut. TitleText stops reading s once it has more than MaxTitle bytes to
// keep. TitleText(TitleText(s)) == TitleText(s).
func TitleText(s string) string {
	b, clean := appendFiltered(make([]byte, 0, min(len(s), MaxTitle+utf8.UTFMax)), s, false, MaxTitle)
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

// Title returns the sequence that sets the outer terminal's window title
// to TitleText(s): ESC ] 2 ; text BEL. Write it with Send.
func Title(s string) []byte {
	t := TitleText(s)
	b := make([]byte, 0, len("\x1b]2;\a")+len(t))
	b = append(b, "\x1b]2;"...)
	b = append(b, t...)
	return append(b, '\a')
}
