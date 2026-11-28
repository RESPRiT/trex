package input

import (
	"bytes"
	"unicode"

	uv "github.com/charmbracelet/ultraviolet"
)

// kittyAlternates corrects a kitty keyboard protocol key event (CSI
// code:shifted:base ; mods ; text u) that the decoder got wrong. uv's
// parseKittyKeyboard (ultraviolet v0.0.0-20261125122737-8ed499892fb4,
// decoder.go) falls through from the base-layout key into the shifted
// key, so whenever the terminal reports a base-layout key the event's
// ShiftedCode holds that instead, and so does the text the decoder
// derives from it: CSI 103:71:103;2u (shift+g on a layout whose g is
// elsewhere) is g, not G. Here the first parameter is split again and the
// shifted key (0 when its field is empty), the base-layout key and that
// text are set from it. A parameter that doesn't read as one to three
// code points leaves the decoder's event as it is. An alt press (ESC and
// the sequence) is split the same way; a text parameter of 0 is no text,
// as the decoder reads it.
// TestDecoderBaseIntoShifted says when the decoder is fixed and this can
// go.
func kittyAlternates(f []byte, ev uv.Event) uv.Event {
	var k uv.Key
	switch e := ev.(type) {
	case uv.KeyPressEvent:
		k = uv.Key(e)
	case uv.KeyReleaseEvent:
		k = uv.Key(e)
	default:
		return ev
	}
	if len(f) > 1 && f[0] == esc && f[1] == esc {
		// alt: ESC before the key's sequence, which the decoder takes as
		// alt and the key; an Escape it gives instead (before a release)
		// isn't that key.
		if k.Code == uv.KeyEscape || k.Mod&uv.ModAlt == 0 {
			return ev
		}
		f = f[1:]
	}
	if len(f) < 4 || f[0] != esc || f[1] != '[' || f[len(f)-1] != 'u' {
		return ev
	}
	params := bytes.Split(f[2:len(f)-1], []byte(";"))
	fields := bytes.Split(params[0], []byte(":"))
	if len(fields) < 2 || len(fields) > 3 || len(fields[0]) == 0 {
		return ev
	}
	var codes [3]rune
	for i, field := range fields {
		r, ok := codePoint(field)
		if !ok {
			return ev
		}
		if i > 0 && !unicode.IsPrint(r) {
			r = 0 // as the decoder takes them
		}
		codes[i] = r
	}
	shifted, base := codes[1], codes[2]
	if k.ShiftedCode == shifted && k.BaseCode == base {
		return ev
	}
	k.ShiftedCode, k.BaseCode = shifted, base
	// The decoder's text when the sequence has none: the shifted key for
	// shift (or caps lock) and a printable key, and nothing more.
	hasText := false // a text code point other than 0, as the decoder reads them
	if len(params) > 2 {
		for _, t := range bytes.Split(params[2], []byte(":")) {
			if r, ok := codePoint(t); !ok || r != 0 {
				hasText = true
			}
		}
	}
	mods := k.Mod &^ uv.ModNumLock
	printMod := mods == uv.ModShift || mods == uv.ModCapsLock || mods == uv.ModShift|uv.ModCapsLock
	if !hasText && printMod && unicode.IsPrint(k.Code) {
		switch {
		case shifted != 0:
			k.Text = string(shifted)
		default:
			k.Text = string(unicode.ToUpper(k.Code))
		}
	}
	if _, release := ev.(uv.KeyReleaseEvent); release {
		return uv.KeyReleaseEvent(k)
	}
	return uv.KeyPressEvent(k)
}

// codePoint reads a field of decimal digits as a code point; an empty
// field is 0.
func codePoint(b []byte) (rune, bool) {
	if len(b) > 7 {
		return 0, false
	}
	var n rune
	for _, c := range b {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + rune(c-'0')
	}
	return n, n <= unicode.MaxRune
}
