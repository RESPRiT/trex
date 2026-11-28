package render

import (
	"unicode"
	"unicode/utf8"

	"github.com/clipperhouse/displaywidth"
)

// dropLocalIgnorables decides whether cells are written without the
// invisible Default_Ignorable_Code_Points whose effect is local to the
// text around them (class rLocal): the bidirectional marks LRM U+200E,
// RLM U+200F and ALM U+061C; the soft hyphen U+00AD; ZWSP U+200B; WJ
// U+2060 and U+2061 to U+2064; U+FEFF (a BOM, here never at the start of
// text); the Hangul fillers U+115F, U+1160, U+3164, U+FFA0; U+034F;
// U+17B4, U+17B5; U+180E; U+206A to U+206F; U+1BCA0 to U+1BCA3; U+1D173
// to U+1D17A; and the rest of Default_Ignorable_Code_Point but the
// joiners, variation selectors and tags (U+2065, U+FFF0 to U+FFF8,
// U+E0000, U+E0002 to U+E001F, U+E0080 to U+E00FF, U+E01F0 to U+E0FFF). Set, they
// are dropped; unset, they are written as they are. It governs nothing
// else: what appendCellText always drops it always drops, and titles
// drop all of these either way. It is a variable only so tests can cover
// both settings.
var dropLocalIgnorables = true

// appendCellText appends to dst the text Draw writes for a cell whose
// text is s, and reports whether that is all of s. It is appendFiltered's
// rule with no limit: it drops invalid UTF-8, the control characters,
// the bidirectional embeddings, overrides and isolates, U+2028, U+2029,
// U+FFF9 to U+FFFB, U+E0001 and every tag not in a subdivision flag, the
// rLocal code points if dropLocalIgnorables is set, and joiners and
// variation selectors not directly after a visible character; it keeps
// everything else, emoji sequences and combining marks among them. Those
// it drops would let a pane's text reorder, hide or break up what the
// terminal shows of other panes, the status line or its own other cells,
// or move the cursor. The filter is the last word on what a cell writes,
// whatever made the cell: a pane's terminal, the text trex draws, or a
// snapshot from the server whose cells carry control code points no
// terminal would have stored. Rex panes have grapheme clustering (mode
// 2027) on by default, and then libghostty itself discards most of these
// code points before any cell holds them, so the filter mostly bites for
// panes with it off, snapshots, names, DEL, the soft hyphen, the
// interlinear annotation characters U+FFF9 to U+FFFB, and tags.
func appendCellText(dst []byte, s string) ([]byte, bool) {
	return appendFiltered(dst, s, !dropLocalIgnorables, -1)
}

// cleanCellText reports whether appendCellText keeps all of s, how many
// code points s has, and whether s holds one a terminal may give a width
// other than libghostty's (unsure): a local ignorable kept, or an
// Egyptian hieroglyph format control U+13430 to U+1343F (kept: format
// characters, but not ignorable), all of which libghostty gives a column
// and a terminal may not advance over. It reads s once and writes
// nothing.
func cleanCellText(s string) (clean bool, runes int, unsure bool) {
	after := 2 // as in appendFiltered
	for i := 0; i < len(s); runes++ {
		if c := s[i]; c < utf8.RuneSelf {
			if c < 0x20 || c == 0x7f {
				return false, 0, false
			}
			i++
			after = 0
			continue
		}
		r, n := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && n == 1 {
			return false, 0, false
		}
		i += n
		if plainRune(r) {
			after = 0
			continue
		}
		switch runeClass(r) {
		case rKeep:
			after = 0
			if hieroglyphFormat(r) {
				unsure = true
			}
			if r == blackFlag {
				if t := flagTags(s[i:]); t > 0 {
					i += t
					runes += t / 4 // a tag is 4 bytes
					after = 2
				}
			}
		case rLocal:
			if dropLocalIgnorables {
				return false, 0, false
			}
			unsure = true
		case rVS:
			if after != 0 {
				return false, 0, false
			}
			after = 1
		case rJoiner:
			if after > 1 {
				return false, 0, false
			}
			after = 2
		default:
			return false, 0, false
		}
	}
	return true, runes, unsure
}

// joinsLeft reports whether a terminal could join r, written first, to
// the character before the cursor, or give it no width: a mark, a
// format character, an invisible ignorable, a Hangul medial vowel or
// final consonant (U+1160 to U+11FF, U+D7B0 to U+D7FF, of no width to
// wcwidth), or anything else of no width.
func joinsLeft(r rune) bool {
	return unicode.In(r, unicode.M, unicode.Cf) || runeClass(r) != rKeep || displaywidth.Rune(r) == 0 ||
		r >= 0x1160 && r <= 0x11ff || r >= 0xd7b0 && r <= 0xd7ff
}

// plainRune reports whether r is in one of the ranges where every code
// point is rKeep: most alphabets, CJK, Hangul and emoji. It is cheaper
// than runeClass, and false for some rKeep code points, U+1F3F4 among
// them (tags may follow it) and the hieroglyph format controls (see
// cleanCellText).
func plainRune(r rune) bool {
	return r >= 0xa0 && r < 0x2000 && r != 0xad && r != 0x34f && r != 0x61c &&
		r != 0x115f && r != 0x1160 && (r < 0x17b4 || r > 0x180f) ||
		r >= 0x2070 && r < 0xfe00 && r != 0x3164 ||
		r >= 0x10000 && r < 0x13430 || r > 0x1343f && r < 0x1bca0 ||
		r > 0x1d17a && r < 0xe0000 && r != blackFlag
}

// hieroglyphFormat reports whether r is an Egyptian hieroglyph format
// control, U+13430 to U+1343F.
func hieroglyphFormat(r rune) bool { return r >= 0x13430 && r <= 0x1343f }
