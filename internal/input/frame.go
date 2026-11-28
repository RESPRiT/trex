package input

import "unicode/utf8"

// status is what frame found at the start of the bytes.
type status int

const (
	complete status = iota // a whole frame, to decode
	partial                // the start of a frame: wait for more
	invalid                // bytes to drop
)

// frame finds the first frame in b (not empty): one escape sequence, one
// control character, or one UTF-8 character. It returns the frame's
// length, or for invalid the bytes to drop, or for partial where to go on
// looking once more bytes have come: from is that offset from the last
// call on the same frame (0 the first time), so a long frame arriving a
// byte at a time is scanned once.
//
// The rules follow ECMA-48 as terminals send input:
//
//   - CSI: ESC [, parameter bytes 0x30–0x3F, intermediate bytes
//     0x20–0x2F, a final byte 0x40–0x7E. ESC [ M with nothing between
//     is an X10 mouse report, three raw bytes more. urxvt's shifted keys
//     end at a $ after the key's number (ESC [ 2 $ is shift+Insert).
//   - SS3: ESC O, digits, one byte 0x21–0x7E.
//   - OSC: ESC ] up to BEL or ST (ESC \).
//   - DCS, APC, PM, SOS: ESC P, ESC _, ESC ^, ESC X up to ST.
//   - CAN or SUB inside a string aborts it, and so does an ESC that
//     doesn't begin ST, which begins the next frame. A byte that can't
//     continue a CSI or SS3 aborts it too, and begins the next frame.
//     Aborted bytes are invalid, but an introducer alone (ESC [, ESC O,
//     ESC ]…) is that key with alt, as the decoder has it.
//   - ESC and any other frame is that frame with alt (ESC ESC [ A is
//     alt+up), and ESC with an ASCII byte is that byte with alt.
//   - A byte from 0x80 up begins a UTF-8 character. Bytes that can't
//     (a continuation byte on its own, C0, C1, F5–FF) and characters
//     cut short are invalid: they are never decoded, since the decoder
//     would take 0x80–0x9F as 8-bit C1 controls.
func frame(b []byte, from int) (int, status) {
	c := b[0]
	switch {
	case c == esc:
		return frameEsc(b, from)
	case c < utf8.RuneSelf:
		return 1, complete
	}
	return frameUTF8(b)
}

func frameEsc(b []byte, from int) (int, status) {
	if len(b) == 1 {
		return 1, partial
	}
	switch c := b[1]; {
	case c == '[':
		return frameCSI(b, from)
	case c == 'O':
		return frameSS3(b, from)
	case isStringIntro(c):
		return frameString(b, from, c == ']')
	case c == esc:
		n, st := frameEsc(b[1:], max(from-1, 0))
		switch st {
		case complete, partial:
			return n + 1, st
		}
		return 1, complete // Escape; what follows is framed on its own
	case c < utf8.RuneSelf:
		return 2, complete
	default:
		n, st := frameUTF8(b[1:])
		switch st {
		case complete:
			return n + 1, complete
		case partial:
			return len(b), partial
		}
		return 1, complete
	}
}

func frameCSI(b []byte, from int) (int, status) {
	params := len(b) > 2 && isParam(b[2])
	i := max(2, from)
	inter := i > 2 && isInter(b[i-1])
	for ; i < len(b); i++ {
		c := b[i]
		switch {
		case !inter && isParam(c):
			continue
		case isInter(c):
			if c == '$' && !inter && i > 2 && digits(b[2:i]) {
				return i + 1, complete // urxvt: shift and a key
			}
			inter = true
			continue
		}
		break
	}
	if i == len(b) {
		return len(b), partial
	}
	if b[i] < 0x40 || b[i] > 0x7e {
		return abort(i)
	}
	if b[i] == 'M' && i == 2 && !params {
		// X10 mouse: button, column and row as raw bytes.
		if len(b) < i+4 {
			return i, partial
		}
		return i + 4, complete
	}
	return i + 1, complete
}

// digits reports whether b is all digits: urxvt's shifted keys have one
// parameter, the key. Its forms with a modifier as well (ESC [ 2 ; 5 $)
// aren't taken: they can't be told from a terminal's mode report
// (DECRPM, ESC [ 4 ; 2 $ y) cut short.
func digits(b []byte) bool {
	for _, c := range b {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func frameSS3(b []byte, from int) (int, status) {
	i := max(2, from)
	for i < len(b) && b[i] >= '0' && b[i] <= '9' {
		i++
	}
	if i == len(b) {
		return len(b), partial
	}
	if b[i] < 0x21 || b[i] > 0x7e {
		return abort(i)
	}
	return i + 1, complete
}

func frameString(b []byte, from int, osc bool) (int, status) {
	for i := max(2, from); i < len(b); i++ {
		switch b[i] {
		case bel:
			if osc {
				return i + 1, complete
			}
		case can, sub:
			return i + 1, invalid
		case esc:
			if i+1 == len(b) {
				return i, partial
			}
			if b[i+1] == '\\' {
				return i + 2, complete
			}
			return abort(i)
		}
	}
	return len(b), partial
}

// abort is the frame of a sequence cut off by an unexpected byte at i:
// nothing but its introducer is the introducer with alt (ESC [ is alt+[),
// as the decoder has it; more is invalid.
func abort(i int) (int, status) {
	if i == 2 {
		return 2, complete
	}
	return i, invalid
}

func frameUTF8(b []byte) (int, status) {
	var need int
	switch c := b[0]; {
	case c >= 0xc2 && c <= 0xdf:
		need = 2
	case c >= 0xe0 && c <= 0xef:
		need = 3
	case c >= 0xf0 && c <= 0xf4:
		need = 4
	default:
		return 1, invalid
	}
	for i := 1; i < need; i++ {
		if i == len(b) {
			return len(b), partial
		}
		if b[i] < 0x80 || b[i] > 0xbf {
			return i, invalid
		}
	}
	if r, size := utf8.DecodeRune(b[:need]); r == utf8.RuneError && size == 1 {
		return 1, invalid // an overlong form or a surrogate
	}
	return need, complete
}
