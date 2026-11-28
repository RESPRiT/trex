package render

import "unicode/utf8"

// The classes of code point in text trex writes to the outer terminal,
// shared by TitleText and the cell filter (appendCellText). runeClass
// decides them with ranges, so a cell needs no Unicode tables; the tests
// check every code point against the derivation from Unicode's
// properties.
const (
	// rKeep: everything not below, visible characters and marks among
	// them. Always written.
	rKeep uint8 = iota

	// rDrop: never written, in a title or a cell, since each can make
	// the terminal show something other than the text, beyond the cell
	// or title it is in: C0, DEL and C1; the line and paragraph
	// separators U+2028, U+2029; the interlinear annotation characters
	// U+FFF9 to U+FFFB; the bidirectional embeddings, overrides and
	// isolates U+202A to U+202E and U+2066 to U+2069; and the deprecated
	// language tag U+E0001, which has no use left.
	rDrop

	// rLocal: the other Default_Ignorable_Code_Points but the joiners,
	// the variation selectors and the tags, whose effect is local to
	// the text around them: the bidirectional marks U+200E, U+200F,
	// U+061C, the soft hyphen, U+200B, U+2060 to U+2065, U+FEFF, the
	// Hangul fillers, U+034F, U+17B4, U+17B5, U+180E, U+206A to U+206F,
	// U+1BCA0 to U+1BCA3, U+1D173 to U+1D17A, and the unassigned ones.
	// Titles drop them; cells drop them when dropLocalIgnorables is set.
	rLocal

	// rVS: a variation selector (U+180B to U+180D, U+180F, U+FE00 to
	// U+FE0F, U+E0100 to U+E01EF).
	rVS

	// rJoiner: the zero-width non-joiner and joiner, U+200C, U+200D.
	rJoiner

	// rTag: a tag character, U+E0020 to U+E007F, kept only as part of a
	// subdivision flag (see flagTags).
	rTag
)

// runeClass returns r's class.
func runeClass(r rune) uint8 {
	switch {
	case r < 0xa0:
		if r < 0x20 || r >= 0x7f {
			return rDrop
		}
		return rKeep
	case r < 0x2000:
		switch {
		case r == 0xad, r == 0x34f, r == 0x61c, r == 0x115f, r == 0x1160, r == 0x17b4, r == 0x17b5, r == 0x180e:
			return rLocal
		case r >= 0x180b && r <= 0x180f:
			return rVS
		}
		return rKeep
	case r <= 0x206f:
		switch {
		case r == 0x200c, r == 0x200d:
			return rJoiner
		case r == 0x2028, r == 0x2029, r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069:
			return rDrop
		case r >= 0x200b && r <= 0x200f, r >= 0x2060:
			return rLocal
		}
		return rKeep
	case r == 0x3164:
		return rLocal
	case r < 0xfe00:
		return rKeep
	case r <= 0xfe0f:
		return rVS
	case r == 0xfeff, r == 0xffa0, r >= 0xfff0 && r <= 0xfff8:
		return rLocal
	case r >= 0xfff9 && r <= 0xfffb:
		return rDrop
	case r < 0x1bca0:
		return rKeep
	case r <= 0x1bca3, r >= 0x1d173 && r <= 0x1d17a:
		return rLocal
	case r < 0xe0000:
		return rKeep
	case r == 0xe0001:
		return rDrop
	case r >= 0xe0020 && r <= 0xe007f:
		return rTag
	case r >= 0xe0100 && r <= 0xe01ef:
		return rVS
	case r <= 0xe0fff:
		return rLocal
	}
	return rKeep
}

// appendFiltered appends s to dst without what the rule shared by titles
// and cells drops, and reports whether it appended all of s. It drops
// each byte that isn't valid UTF-8 and every code point of class rDrop,
// rLocal unless keepLocal, rTag but a subdivision flag's, and a joiner or
// variation selector anywhere but directly after a visible character:
// after each code point kept that is rKeep, at most one variation
// selector and then at most one joiner are kept. A code point dropped in
// between, or an rLocal one kept, doesn't count: "a", U+202E, U+200D
// keeps the joiner. A flag's tags must follow U+1F3F4 directly, with
// nothing between, not even a code point dropped or an rLocal one kept.
//
// It stops before the next code point once it has appended more than
// limit bytes, if limit >= 0.
func appendFiltered(dst []byte, s string, keepLocal bool, limit int) ([]byte, bool) {
	start := len(dst)
	all := true
	after := 2 // since the last rKeep code point kept: 0 nothing, 1 a selector, 2 a joiner, or none yet
	for i := 0; i < len(s); {
		if limit >= 0 && len(dst)-start > limit {
			all = false
			break
		}
		r, n := utf8.DecodeRuneInString(s[i:])
		i += n
		keep := false
		if r != utf8.RuneError || n > 1 {
			switch runeClass(r) {
			case rKeep:
				keep, after = true, 0
			case rLocal:
				keep = keepLocal
			case rVS:
				if keep = after == 0; keep {
					after = 1
				}
			case rJoiner:
				if keep = after <= 1; keep {
					after = 2
				}
			}
		}
		if !keep {
			all = false
			continue
		}
		dst = utf8.AppendRune(dst, r)
		if r == blackFlag {
			if t := flagTags(s[i:]); t > 0 {
				dst = append(dst, s[i:i+t]...)
				i += t
				after = 2
			}
		}
	}
	return dst, all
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
