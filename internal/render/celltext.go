package render

import (
	"strings"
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
// rLocal code points if dropLocalIgnorables is set, a variation
// selector not directly after a visible character, and a joiner not
// directly after one or after a variation selector kept there; it keeps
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
// final consonant, or anything else of no width. The Hangul ranges are
// the whole V and T jamo blocks, U+1160 to U+11FF and U+D7B0 to U+D7FF,
// unassigned code points included, all of no width to wcwidth. They
// differ from the V and T of hangulTypes (with the classes at the end of
// the joining code) only by the unassigned U+D7C7 to U+D7CA and U+D7FC
// to U+D7FF; they are not folded in, so the filter's rule doesn't change
// for those. TestJoinsLeftHangul checks every V and T is in them.
func joinsLeft(r rune) bool {
	return unicode.In(r, unicode.M, unicode.Cf) || runeClass(r) != rKeep || displaywidth.Rune(r) == 0 ||
		r >= 0x1160 && r <= 0x11ff || r >= 0xd7b0 && r <= 0xd7ff
}

// Joining. What follows matters for a pane with grapheme clustering
// (mode 2027) off, which stores a code point that extends a cluster (a
// skin tone, a flag's second letter, a Hangul part, a spacing vowel
// sign) in a cell of its own, shown on a terminal that clusters
// graphemes itself (Ghostty, kitty, WezTerm), which joins that cell to
// the one before it; a pane with clustering on, Rex's default, reaches
// it rarely (a modifier or spacing mark a program put in a cell of its
// own with a cursor move or in the pane's first column, or a sequence
// joined with a joiner that wraps at the pane's right edge, so that its
// next part or the border follows a cell ending in the joiner), and
// there it costs a few bytes or prevents the same shift. It guarantees
// that the cells after such a join stay in their columns, not that the
// join looks right: the joined code point shows in the cell on its left.
//
// Not handled: a cell ending in a Prepend code point (UAX #29 GB9b:
// U+0600 to U+0605, U+06DD, U+070F, U+0890, U+0891, U+08E2, U+0D4E,
// U+110BD, U+110CD, U+111C2, U+111C3 and a few more) makes such a
// terminal join the next cell to it, and before a wide character or
// another Prepend the row moves a column left (TestPrependShifts). The
// rules here key on the right cell; this one would need the left cell's
// last code point checked before every cell, ASCII included.

// extendsLeft reports whether a terminal that clusters graphemes itself
// may join right, a cell's text written after the cell whose text is
// left, into left's cluster under UAX #29, as it does when libghostty,
// with clustering off in the pane, stored the two as cells of their own.
// It is true if right starts with:
//
//   - an emoji modifier, whatever left is;
//   - a regional indicator, and left starts with one not followed by
//     another;
//   - a Hangul jamo or syllable that the end of left extends: after L,
//     L, V, LV or LVT; after LV or V, V or T; after LVT or T, T;
//   - a code point from U+2000 to U+3FFF or from U+10000, and left ends
//     in a joiner (see pictographic);
//   - a spacing mark (see spacingMark), whatever left is.
//
// Three rules are broader than libghostty's own clustering, on purpose.
// The modifier rule holds whatever left is: UAX #29 makes an emoji
// modifier Extend, which joins anything, and a terminal may follow it
// that literally. The joiner rule takes all of U+2000 to U+3FFF and
// from U+10000, where UAX #29 joins only an Extended_Pictographic code
// point, and only after a pictograph, Extend code points and the joiner:
// Go has no table of Extended_Pictographic, and a terminal may join
// more. And after a cell ending in an L jamo, any cell starting with
// U+A000 to U+D77F (Yi and the rest besides Hangul syllables and jamo)
// joins, and so does a T jamo, where GB6 joins only L, V, LV and LVT:
// the range is a test of the right cell's first bytes, cheaper than its
// Hangul type. When any of them catches a pair nothing joins, the cost
// is that cell written the long way round, some ten bytes more, on a
// pane with clustering on too; what shows is the same.
//
// Plain Korean, precomposed syllables one after another, joins nothing:
// a syllable never extends a syllable. Right must start with a byte
// mayExtend is true for.
func extendsLeft(left, right string) bool {
	b := right[0]
	if b >= 0xf0 {
		switch r := firstRune(right); {
		case emojiModifier(r):
			return true
		case isRI(r):
			// A lone regional indicator, if not followed by
			// another (the pane may have joined a code point of
			// no width to it).
			q, n := utf8.DecodeRuneInString(left)
			q2, _ := utf8.DecodeRuneInString(left[n:])
			return isRI(q) && !isRI(q2)
		case spacingMark(r):
			return true
		}
		return strings.HasSuffix(left, "\u200d") // pictographic(r): all from U+10000
	}
	if len(right) < 3 {
		return false
	}
	// U+0800 to U+FFFF, decoded by hand: this is every kana and Hangul
	// cell's cost.
	p := rune(b&0x0f)<<12 | rune(right[1]&0x3f)<<6 | rune(right[2]&0x3f)
	switch {
	case pictographic(p):
		return strings.HasSuffix(left, "\u200d") || spacingMark(p)
	case p >= 0xa000 && p < 0xd780:
		// Of what extends anything, syllables and L jamo, which
		// only an L jamo before them extends, and spacing marks.
		return endsInL(left) || spacingMark(p)
	case spacingMark(p):
		return true
	case p < hangulTypes[0].lo:
		// Below the first Hangul jamo: the Indic scripts, read a
		// cell at a time, cost no search of hangulTypes.
		return false
	}
	h := hangul(p)
	if h == 0 {
		return false
	}
	q, _ := utf8.DecodeLastRuneInString(left)
	switch hangul(q) {
	case hangulL:
		return true
	case hangulV, hangulLV:
		return h == hangulV || h == hangulT
	case hangulT, hangulLVT:
		return h == hangulT
	}
	return false
}

// firstRune returns the first code point of s.
func firstRune(s string) rune {
	r, _ := utf8.DecodeRuneInString(s)
	return r
}

// endsInL reports whether s ends in a Hangul leading consonant (see
// hangulTypes), reading its last three bytes: U+1100 to U+115F are E1
// 84 80 to E1 85 9F, U+A960 to U+A97C EA A5 A0 to EA A5 BC.
// TestHandWrittenClasses checks it against hangul.
func endsInL(s string) bool {
	n := len(s)
	if n < 3 {
		return false
	}
	a, b, c := s[n-3], s[n-2], s[n-1]
	return a == 0xe1 && (b == 0x84 || b == 0x85 && c < 0xa0) || a == 0xea && b == 0xa5 && c >= 0xa0 && c <= 0xbc
}

// mayJoin reports whether extendsLeft may be true for left and right,
// a test cheap enough to be inlined where it is called, so that most
// kana and Hangul cells cost no call: no rule joins a cell starting with
// U+3040 to U+3FFF unless left ends in a joiner (the spacing marks from
// U+3000 are U+302E and U+302F), and none a cell starting with U+B000 to
// U+CFFF, syllables, unless left ends in an L jamo (from U+1100 or
// U+A960, both of whose encodings start with 0xE1 or 0xEA). Its tests of
// left are true of more than that. TestMayExtend checks it against
// extendsLeft for every code point.
func mayJoin(left, right string) bool {
	n := len(left)
	if b := right[0]; b == 0xe3 {
		return len(right) < 3 || right[1] == 0x80 || n > 0 && left[n-1] == 0x8d // ZWJ is E2 80 8D
	} else if b == 0xeb || b == 0xec {
		return n >= 3 && (left[n-3] == 0xe1 || left[n-3] == 0xea)
	}
	return true
}

// mayExtend reports whether a text starting with byte b may be one
// extendsLeft is true for: whether it starts with U+0800 to U+3FFF
// (spacing marks, the Hangul jamo, pictographs), U+A000 to U+DFFF
// (Hangul syllables, the other jamo, spacing marks), U+F000 to U+FFFF
// (U+FF9E and U+FF9F), or a code point from U+10000 (emoji, regional
// indicators, spacing marks). CJK ideographs, U+4000 to U+9FFF, start
// with 0xE4 to 0xE9 and cost no more than this check; TestMayExtend
// checks every code point.
func mayExtend(b byte) bool {
	return b >= 0xe0 && b <= 0xe3 || b >= 0xea && b <= 0xed || b >= 0xef
}

// spacingMark reports whether r is a code point that libghostty with
// clustering off gives a column, and so a cell of its own after a wide
// character or a joiner, and that a terminal that clusters joins to
// whatever is before it: a Grapheme_Cluster_Break=SpacingMark code point
// (GB9a), as UAX #29 derives it, a spacing combining mark (Mc) that isn't
// Grapheme_Extend, with the additions and exceptions of spacingMarkAlso
// and spacingMarkNot; or an Extend code point (GB9) that isn't a mark of
// no width or a format character: the spacing combining marks that are
// Other_Grapheme_Extend (U+09BE, U+0CC0, U+1B3B and some 70 more, which
// Unicode 16 and 17 moved there from SpacingMark), and the halfwidth
// sound marks U+FF9E and U+FF9F. Together: every Mc but the exceptions,
// the additions, and the Other_Grapheme_Extend code points that aren't
// Mn, Me or Cf (spacingMarkSlow). Go's tables are Unicode 17's;
// libghostty's may be newer: a few code points unassigned in Go's still
// move the row after a wide character (scanMissed, in the tests).
func spacingMark(r rune) bool {
	if uint32(r) >= uint32(len(spacingMarkBlock))<<6 {
		return false
	}
	i := spacingMarkBlock[r>>6]
	return i != 0 && spacingMarkBits[i-1]&(1<<(r&63)) != 0
}

// spacingMarkBlock and spacingMarkBits are spacingMark's lookup, made
// from spacingMarkSlow, so that a code point costs two loads:
// spacingMarkBlock[r>>6] is 0 for a block of 64 code points below
// U+20000 without a spacing mark (kana, Hangul syllables, CJK: most
// blocks), and otherwise i+1 for spacingMarkBits[i], a bit for each code
// point of the block. TestMayExtend checks spacingMark against
// spacingMarkSlow for every code point, so also that there are none from
// U+20000.
var spacingMarkBlock, spacingMarkBits = func() (block [0x20000 >> 6]uint16, bits []uint64) {
	for _, t := range []*unicode.RangeTable{unicode.Mc, unicode.Other_Grapheme_Extend, spacingMarkAlso} {
		eachRune(t, func(r rune) {
			if r >= 0x20000 || block[r>>6] != 0 {
				return
			}
			var m uint64
			for i := range rune(64) {
				if spacingMarkSlow(r&^63 | i) {
					m |= 1 << i
				}
			}
			if m != 0 {
				bits = append(bits, m)
				block[r>>6] = uint16(len(bits))
			}
		})
	}
	return block, bits
}()

// eachRune calls f with each code point of t.
func eachRune(t *unicode.RangeTable, f func(rune)) {
	for _, g := range t.R16 {
		for r := rune(g.Lo); r <= rune(g.Hi); r += rune(g.Stride) {
			f(r)
		}
	}
	for _, g := range t.R32 {
		for r := rune(g.Lo); r <= rune(g.Hi); r += rune(g.Stride) {
			f(r)
		}
	}
}

// spacingMarkSlow is spacingMark's rule, asking Go's tables.
func spacingMarkSlow(r rune) bool {
	switch {
	case unicode.Is(spacingMarkAlso, r):
		return true
	case unicode.Is(spacingMarkNot, r):
		return false
	}
	return unicode.Is(unicode.Mc, r) ||
		unicode.Is(unicode.Other_Grapheme_Extend, r) && !unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf)
}

// isRI reports whether r is a regional indicator.
func isRI(r rune) bool { return r >= riFirst && r <= riLast }

// riFirst and riLast are the first and last regional indicators, from
// Go's table, a single range (TestHandWrittenClasses checks it is).
var riFirst, riLast = rune(unicode.Regional_Indicator.R32[0].Lo), rune(unicode.Regional_Indicator.R32[0].Hi)

// emojiModifier reports whether r is an emoji modifier, a skin tone.
func emojiModifier(r rune) bool { return r >= emojiModifierFirst && r <= emojiModifierLast }

// pictographic reports whether r is in extendsLeft's stand-in for
// Extended_Pictographic.
func pictographic(r rune) bool {
	return r >= pictographicFirst && r <= pictographicLast || r >= pictographicFrom
}

// The Hangul syllable types of UAX #29.
const (
	hangulL = 1 + iota
	hangulV
	hangulT
	hangulLV
	hangulLVT
)

// hangul returns r's Hangul syllable type, or 0.
func hangul(r rune) int {
	for _, g := range hangulTypes {
		if r >= g.lo && r <= g.hi {
			if g.t == hangulLV && (r-g.lo)%28 != 0 {
				return hangulLVT
			}
			return g.t
		}
	}
	return 0
}

// The code point classes the joining code needs that Go's unicode
// package has no table for, written out here and nowhere else, each with
// the Unicode property and version it was taken from; everything else
// it asks Go's tables (Unicode 17.0). TestHandWrittenClasses fails if
// Go's tables contradict one, TestClassesAgainstOracle if libghostty
// with clustering on does, and TestUnicodeVersion when Go's tables are
// another version, with what to re-check. Staleness hurts one way: a
// class too broad costs bytes, one too narrow lets a row shift again on
// a clustering terminal. After changing these or upgrading Go, run the
// checks TestUnicodeVersion names, with TREX_SCAN_ALL=1. (mayExtend,
// mayJoin and endsInL test UTF-8 bytes for these and the tables'
// classes; TestMayExtend and TestHandWrittenClasses check them against
// the classes for every code point.)
const (
	// Emoji_Modifier (emoji-data.txt, Unicode 17.0): the five skin
	// tones, General_Category Sk.
	emojiModifierFirst, emojiModifierLast = 0x1f3fb, 0x1f3ff

	// Extended_Pictographic (emoji-data.txt, Unicode 17.0), broadly:
	// every such code point from U+2000 is from U+2000 to U+3FFF or
	// from U+10000, which hold much else besides; the two below,
	// U+00A9 and U+00AE (So), are left out.
	pictographicFirst, pictographicLast, pictographicFrom = 0x2000, 0x3fff, 0x10000
)

var (
	// Hangul_Syllable_Type (HangulSyllableType.txt, Unicode 17.0): L,
	// V and T, Hangul jamo, General_Category Lo; LV and LVT, the
	// precomposed syllables U+AC00 to U+D7A3, every 28th from U+AC00
	// (Unicode chapter 3.12) LV, the rest LVT.
	// The first entry is the lowest (extendsLeft relies on it).
	hangulTypes = [...]struct {
		lo, hi rune
		t      int
	}{
		{0x1100, 0x115f, hangulL}, {0xa960, 0xa97c, hangulL},
		{0x1160, 0x11a7, hangulV}, {0xd7b0, 0xd7c6, hangulV},
		{0x11a8, 0x11ff, hangulT}, {0xd7cb, 0xd7fb, hangulT},
		{0xac00, 0xd7a3, hangulLV},
	}

	// Grapheme_Cluster_Break=SpacingMark (UAX #29, revision for
	// Unicode 17.0, table 2): besides the Mc that aren't Extend, also
	// U+0E33 and U+0EB3 (Lo), but not these Mc.
	spacingMarkAlso = &unicode.RangeTable{R16: []unicode.Range16{{0x0e33, 0x0eb3, 0x80}}}
	spacingMarkNot  = &unicode.RangeTable{
		R16: []unicode.Range16{
			{0x102b, 0x102c, 1}, {0x1038, 0x1038, 1}, {0x1062, 0x1064, 1}, {0x1067, 0x106d, 1},
			{0x1083, 0x1083, 1}, {0x1087, 0x108c, 1}, {0x108f, 0x108f, 1}, {0x109a, 0x109c, 1},
			{0x1a61, 0x1a61, 1}, {0x1a63, 0x1a64, 1}, {0xaa7b, 0xaa7d, 2},
		},
		R32: []unicode.Range32{{0x11720, 0x11721, 1}},
	}
)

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
