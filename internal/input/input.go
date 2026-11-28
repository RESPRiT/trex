// Package input turns the bytes read from the outer terminal into events.
//
// A terminal sends a key, a mouse report or a reply as a sequence of
// bytes that a read may split anywhere, most often over ssh or through
// another multiplexer. A Parser frames the bytes into whole sequences
// before it decodes them with uv.EventDecoder, so a sequence split across
// reads decodes as if it had arrived in one. What is left at the end of
// the bytes so far waits for more, until a deadline (see EscTimeout and
// SeqTimeout); then a lone ESC is the Escape key, and other incomplete
// input is dropped and logged rather than typed as keys.
//
// A bracketed paste is collected as the raw bytes between its markers,
// never decoded as keys, and emitted as uv.PasteEvent pieces (one, unless
// it pauses or is very large), then a PasteEnd.
//
// A Parser is not safe for concurrent use; it reads no clock of its own.
package input

import (
	"bytes"
	"fmt"
	"time"
	"unicode/utf8"

	uv "github.com/charmbracelet/ultraviolet"
)

// EscTimeout is how long ESC bytes, or ESC and one more byte, wait for
// what may follow, counted from the first ESC. It decides between the
// Escape key and an escape sequence split across reads, so on a terminal
// without the kitty keyboard protocol (inside tmux, say) Escape takes
// effect this late, and Escape and another key within it are read as
// alt+key. With the protocol (trex asks for it) Escape and alt+key are
// sequences themselves, and no key waits.
//
// tmux has one wait for both, its escape-time, 10 ms by default; trex
// waits a little longer here and much longer once a sequence has begun
// (SeqTimeout), since it is meant to be run over ssh. The config work
// will make these settable.
const EscTimeout = 20 * time.Millisecond

// SeqTimeout is how long a sequence whose body has begun waits for the
// rest: a CSI, SS3 or UTF-8 character counted from its body's first
// byte, a string (OSC, DCS…) from its last byte, so a reply streaming
// steadily isn't cut off. It is also how long the rest of a CSI or SS3
// dropped at its deadline is still recognised and discarded. The rest
// of a string, dropped at its deadline or for being longer than MaxSeq,
// is discarded up to its terminator however long it takes, unless
// PasteLost passes without a byte.
const SeqTimeout = 200 * time.Millisecond

// A bracketed paste that goes PasteIdle without a byte, or PasteLimit
// since the last piece was delivered, delivers what has arrived as a
// paste piece and goes on collecting: everything until the end marker is
// pasted text, never keys. It ends without its marker only after
// PasteLost with no byte at all, the recovery from a lost end marker:
// until then, typing is pasted text.
const (
	PasteIdle  = 500 * time.Millisecond
	PasteLimit = 30 * time.Second
	PasteLost  = 5 * time.Second
)

// MaxSeq bounds the bytes of one escape sequence. A longer one is
// discarded up to its end, and logged: a CSI or SS3 while its bytes keep
// coming (SeqTimeout apart), a string up to its terminator or until
// PasteLost passes without a byte.
const MaxSeq = 4096

// MaxPaste bounds the bytes a paste buffers. A longer paste is emitted in
// pieces of about this size, each a uv.PasteEvent, in order.
const MaxPaste = 1 << 20

// logEvery is the least time between two log lines about bad input.
const logEvery = time.Second

const (
	esc = 0x1b
	bel = 0x07
	can = 0x18
	sub = 0x1a
)

var pasteEnd = []byte("\x1b[201~")

// PasteEnd is the event a Parser emits when a bracketed paste ends: on
// its end marker, after PasteLost without a byte, or at the end of the
// input. The paste's text comes before it as one or more uv.PasteEvent
// pieces; it tells a consumer that the next PasteEvent is a new paste.
type PasteEnd struct{}

// Parser frames and decodes terminal input. The zero value is ready to
// use with the defaults above.
type Parser struct {
	// These override the defaults of the same names when positive.
	EscTimeout time.Duration
	SeqTimeout time.Duration
	PasteIdle  time.Duration
	PasteLimit time.Duration
	PasteLost  time.Duration
	MaxSeq     int
	MaxPaste   int
	// Mouse says the terminal reports the mouse, so ESC [ may be the
	// start of a mouse report split by a slow link: it then waits
	// SeqTimeout rather than EscTimeout before it is alt+[, and for
	// SeqTimeout after a lone ESC is taken as the Escape key, the rest
	// of an SGR mouse report ([<…M or m) is dropped rather than typed.
	Mouse bool
	// Logf, if set, is told about input that is dropped, by its kind and
	// length (never its bytes, which may be typed text): invalid bytes,
	// incomplete or over-long sequences, unterminated pastes. At most
	// one line per second; the lines held back are counted in the next.
	Logf func(format string, args ...any)

	dec uv.EventDecoder

	run      int       // ESC bytes waiting, with nothing after them yet (buf is empty)
	buf      []byte    // bytes not yet framed: the frame waiting, and after it
	scanned  int       // how far frame got into buf without finding its end
	escSince time.Time // when the waiting input began
	seqSince time.Time // when its body began, if it has
	last     time.Time // when bytes last arrived
	settled  time.Time // the latest deadline settled

	// discard is a sequence being discarded up to its end: '[' or 'O' for
	// an over-long CSI or SS3, or the introducer of a string that was
	// over-long or dropped at its deadline.
	discard byte
	tail    tail // the rest of a CSI or SS3 dropped at its deadline, or of a mouse report
	// markRest is the rest of an end marker whose start a lost paste
	// held, discarded as far as the next bytes match it, however late
	// they come: the first byte that doesn't match cancels it.
	markRest []byte

	pasting    bool
	paste      []byte    // the piece being collected
	pieceSince time.Time // when its first byte arrived
	heldOnly   bool      // paste holds only a cut-short character or CR kept back at a delivery

	work int // bytes frame has looked at, for tests of linear scanning

	logged     time.Time
	suppressed int
}

// tail is the rest of a CSI or SS3 dropped at its deadline, discarded
// if it arrives before until, so it isn't typed as keys; or, with kind
// '<', the rest of an SGR mouse report whose ESC was taken as the Escape
// key, dropped if all of it arrives before until.
type tail struct {
	kind  byte // '[', 'O' or '<'; 0 when not discarding
	inter bool // a CSI past its parameter bytes
	until time.Time
}

func (p *Parser) escTimeout() time.Duration { return pos(p.EscTimeout, EscTimeout) }
func (p *Parser) seqTimeout() time.Duration { return pos(p.SeqTimeout, SeqTimeout) }
func (p *Parser) pasteIdle() time.Duration  { return pos(p.PasteIdle, PasteIdle) }
func (p *Parser) pasteLimit() time.Duration { return pos(p.PasteLimit, PasteLimit) }
func (p *Parser) pasteLost() time.Duration  { return pos(p.PasteLost, PasteLost) }
func (p *Parser) maxSeq() int               { return pos(p.MaxSeq, MaxSeq) }
func (p *Parser) maxPaste() int             { return pos(p.MaxPaste, MaxPaste) }

func pos[T int | time.Duration](v, def T) T {
	if v > 0 {
		return v
	}
	return def
}

// Feed takes the bytes read at now and returns the events they complete,
// in order. First it settles any deadline now has passed, as Expire
// does: the time the bytes were read decides, not when Feed is called.
// Bytes that may begin a sequence are kept for the next Feed; Deadline
// says until when.
//
// A stamp a little older than one already used (the reader stamps a
// chunk just before handing it over, so it may predate the clock reading
// of an expiry the loop ran meanwhile) is taken as that later time: the
// bytes come after what was settled, never before it, and the last-byte
// time never goes back. Feeding no bytes changes nothing.
func (p *Parser) Feed(b []byte, now time.Time) []uv.Event {
	if len(b) == 0 {
		return nil
	}
	evs := p.Expire(now)
	now = latest(now, p.last, p.settled)
	p.last = now
	if p.tail.kind != 0 && !now.Before(p.tail.until) {
		p.tail = tail{}
	}
	p.buf = append(p.buf, b...)
	return p.scan(evs, now)
}

// Deadline returns when Expire must be called to settle input that is
// waiting, or the zero time if none is.
func (p *Parser) Deadline() time.Time {
	switch {
	case p.pasting:
		d := p.last.Add(p.pasteLost())
		if len(p.paste) > 0 && !p.heldOnly {
			d = earliest(d, p.last.Add(p.pasteIdle()), p.pieceSince.Add(p.pasteLimit()))
		}
		return d
	case p.discard != 0 && !isStringIntro(p.discard):
		// An over-long CSI or SS3 is discarded while bytes keep coming.
		return p.last.Add(p.seqTimeout())
	case p.discard != 0 && len(p.buf) > 0:
		// An ESC held after a discarded string's bytes: its ST, if a \
		// follows soon, or else the Escape key. It waits from when it
		// arrived, or from the deadline that dropped the string.
		return latest(p.last, p.settled).Add(p.escTimeout())
	case p.discard != 0:
		// A string is discarded up to its terminator, through pauses, or
		// until the input stops for as long as a lost paste end needs.
		return p.last.Add(p.pasteLost())
	case p.tail.kind == '<' && len(p.buf) > 0:
		// What may be the rest of a mouse report waits for its end.
		return p.tail.until
	case !p.waiting():
		return time.Time{}
	case p.inString():
		return p.last.Add(p.seqTimeout())
	case p.body():
		return p.seqSince.Add(p.seqTimeout())
	case p.Mouse && len(p.buf) > 0 && string(p.buf[escs(p.buf):]) == "[":
		// ESC [ may be a mouse report's start (see Mouse).
		return p.escSince.Add(p.seqTimeout())
	}
	return p.escSince.Add(p.escTimeout())
}

// Expire settles the waiting input for every deadline now has reached,
// and returns the events that gives:
//
//   - ESC is the Escape key, two are alt+Escape, and three or more are an
//     Escape each;
//   - ESC and one more byte is that key with alt (alt+[ for ESC [);
//   - a CSI or SS3 is dropped, and the rest of it is discarded if it
//     arrives within SeqTimeout;
//   - a string is dropped, and the rest of it discarded up to its
//     terminator, unless PasteLost passes without a byte (nothing of a
//     string is ever typed);
//   - a paste delivers what it has as a piece and goes on, or after
//     PasteLost ends;
//   - anything else incomplete (a UTF-8 character) is dropped.
//
// Dropped input is logged.
func (p *Parser) Expire(now time.Time) []uv.Event {
	var evs []uv.Event
	for d := p.Deadline(); !d.IsZero() && !now.Before(d); d = p.Deadline() {
		evs = append(evs, p.flush(d)...)
		p.settled = latest(p.settled, d)
	}
	return evs
}

// Close settles everything waiting, whatever the time: at the end of the
// input. A paste delivers what it has, and ends.
func (p *Parser) Close() []uv.Event {
	var evs []uv.Event
	if p.pasting {
		evs = p.addPaste(evs, p.buf, p.last)
		p.buf, p.scanned = nil, 0
		evs = p.endPaste(evs)
	}
	p.markRest = nil
	for p.discard != 0 || p.waiting() {
		evs = append(evs, p.flush(p.last)...)
	}
	return evs
}

func latest(t time.Time, ts ...time.Time) time.Time {
	for _, u := range ts {
		if u.After(t) {
			t = u
		}
	}
	return t
}

func earliest(t time.Time, ts ...time.Time) time.Time {
	for _, u := range ts {
		if u.Before(t) {
			t = u
		}
	}
	return t
}

// waiting reports whether bytes wait to be framed.
func (p *Parser) waiting() bool { return p.run > 0 || len(p.buf) > 0 }

// escs returns how many ESC bytes begin b.
func escs(b []byte) int {
	k := 0
	for k < len(b) && b[k] == esc {
		k++
	}
	return k
}

// body reports whether the waiting input is past its ESC bytes and one
// byte after them.
func (p *Parser) body() bool {
	if len(p.buf) == 0 {
		return false
	}
	k := escs(p.buf)
	return k == 0 || len(p.buf) > k+1 || k < len(p.buf) && p.buf[k] >= utf8.RuneSelf
}

// inString reports whether the waiting input is a string past its
// introducer.
func (p *Parser) inString() bool {
	k := escs(p.buf)
	return k > 0 && len(p.buf) > k+1 && isStringIntro(p.buf[k])
}

// flush settles what waits at its deadline, now.
func (p *Parser) flush(now time.Time) []uv.Event {
	var evs []uv.Event
	switch {
	case p.pasting && !now.Before(p.last.Add(p.pasteLost())):
		// The bytes held because they may begin the end marker are
		// dropped, and the rest of that marker with them if it comes.
		p.logf(now, "input: paste not terminated: ended after %v without a byte", p.pasteLost())
		if len(p.buf) > 0 {
			p.markRest = append([]byte(nil), pasteEnd[len(p.buf):]...)
		}
		p.buf, p.scanned = nil, 0
		evs = p.endPaste(evs)
	case p.pasting:
		// Deliver the piece up to a safe boundary; a held part of an end
		// marker stays held, and so do a cut-short character and a CR.
		if cut := safeEnd(p.paste); cut > 0 {
			evs = append(evs, uv.PasteEvent{Content: string(p.paste[:cut])})
			p.paste = append(p.paste[:0], p.paste[cut:]...)
		}
		p.pieceSince, p.heldOnly = now, len(p.paste) > 0
	case p.discard != 0 && isStringIntro(p.discard) && len(p.buf) > 0:
		// The held ESC didn't begin the string's ST: the string ends
		// unterminated, and the ESC is the Escape key, as it would be
		// alone.
		p.discard, p.buf, p.scanned = 0, nil, 0
		evs = append(evs, uv.KeyPressEvent{Code: uv.KeyEscape})
	case p.discard != 0:
		p.logf(now, "input: discarded %s not terminated", kind(p.discard))
		p.discard, p.buf, p.scanned = 0, nil, 0
	case p.tail.kind == '<' && len(p.buf) > 0:
		// Not a mouse report after all: what was held is input.
		p.tail = tail{}
	case p.run > 0:
		if p.run == 1 && p.Mouse {
			p.tail = tail{kind: '<', until: now.Add(p.seqTimeout())}
		}
		switch p.run {
		case 2:
			evs = p.decode(evs, []byte{esc, esc}, now) // alt+Escape
		default:
			for range p.run {
				evs = append(evs, uv.KeyPressEvent{Code: uv.KeyEscape})
			}
		}
		p.run = 0
	case len(p.buf) > 0:
		b := p.buf
		p.buf, p.scanned = nil, 0
		k := escs(b)
		rest := b[k:]
		switch {
		case k == 0:
			p.logf(now, "input: dropped an incomplete UTF-8 character (%d bytes)", len(b))
		case len(rest) == 1 && rest[0] < utf8.RuneSelf:
			// alt+[, alt+O, alt+]… When mouse reporting is enabled (#8),
			// ESC [ wants a longer wait here, so a report split right
			// after its introducer isn't typed; the price is alt+[
			// taking that long.
			evs = p.decode(evs, b, now)
		case isStringIntro(rest[0]):
			// The rest of it is discarded up to its terminator.
			p.logf(now, "input: dropped an unterminated %s (%d bytes)", kind(rest[0]), len(b))
			p.discard = rest[0]
			if b[len(b)-1] == esc {
				p.buf = append(p.buf, esc) // may begin its ST
			}
		case rest[0] == '[' || rest[0] == 'O':
			p.logf(now, "input: dropped an incomplete %s (%d bytes)", kind(rest[0]), len(b))
			t := tail{kind: rest[0], until: now.Add(p.seqTimeout())}
			if t.kind == '[' {
				t.inter = len(rest) > 1 && isInter(rest[len(rest)-1])
			}
			p.tail = t
		default:
			p.logf(now, "input: dropped an incomplete UTF-8 character (%d bytes)", len(b))
		}
	}
	p.escSince, p.seqSince = time.Time{}, time.Time{}
	return p.scan(evs, now)
}

// scan frames and decodes as much of buf as it can, appending to evs.
func (p *Parser) scan(evs []uv.Event, now time.Time) []uv.Event {
	for {
		switch {
		case len(p.buf) == 0:
		case p.pasting:
			var done bool
			if evs, done = p.scanPaste(evs, now); done {
				continue
			}
		case p.discard != 0:
			if p.scanDiscard() {
				continue
			}
		case len(p.markRest) > 0:
			p.scanMark()
			continue
		case p.tail.kind != 0:
			if p.scanTail(now) {
				continue
			}
		default:
			var more bool
			if evs, more = p.scanFrame(evs, now); more {
				continue
			}
		}
		break
	}
	switch {
	case !p.waiting() || p.pasting || p.discard != 0:
		p.escSince, p.seqSince = time.Time{}, time.Time{}
	default:
		if p.escSince.IsZero() {
			p.escSince = now
		}
		if p.body() && p.seqSince.IsZero() {
			p.seqSince = now
		}
	}
	return evs
}

// scanFrame frames and decodes the next frame in buf. It reports whether
// to go on: false when what is left waits for more.
func (p *Parser) scanFrame(evs []uv.Event, now time.Time) ([]uv.Event, bool) {
	// A run of ESC bytes: two before another byte are alt and what
	// follows (legacy alt+up is ESC ESC [ A); of three or more, all but
	// the last are Escape keys. Until another byte comes, they wait, as a
	// count.
	if k := escs(p.buf); k > 0 || p.run > 0 {
		if k == len(p.buf) {
			p.run += k
			p.buf, p.scanned = p.buf[:0], 0
			return evs, false
		}
		if n := p.run + k; n > 2 || p.run > 0 {
			keep := 1
			if n == 2 {
				keep = 2
			}
			for range n - keep {
				evs = append(evs, uv.KeyPressEvent{Code: uv.KeyEscape})
			}
			nb := make([]byte, 0, keep+len(p.buf)-k)
			for range keep {
				nb = append(nb, esc)
			}
			p.buf, p.run, p.scanned = append(nb, p.buf[k:]...), 0, 0
		}
	}
	n, st := frame(p.buf, p.scanned)
	p.work += max(n-p.scanned, 1)
	switch st {
	case partial:
		if len(p.buf) > p.maxSeq() {
			k := escs(p.buf)
			p.logf(now, "input: discarding a %s longer than %d bytes", kind(p.buf[k]), p.maxSeq())
			p.discard = p.buf[k]
			if p.discard != '[' && p.discard != 'O' && p.buf[len(p.buf)-1] == esc {
				p.buf = p.buf[len(p.buf)-1:] // may begin its terminator
			} else {
				p.buf = p.buf[:0]
			}
			p.scanned, p.escSince, p.seqSince = 0, time.Time{}, time.Time{}
			return evs, true
		}
		p.scanned = n
		return evs, false
	case invalid:
		p.logf(now, "input: dropped %d invalid bytes", n)
	case complete:
		if n > p.maxSeq() {
			p.logf(now, "input: dropped a sequence of %d bytes", n)
			break
		}
		evs = p.decode(evs, p.buf[:n], now)
	}
	p.buf, p.scanned = p.buf[n:], 0
	p.escSince, p.seqSince = time.Time{}, time.Time{}
	return evs, true
}

// decode appends the event of a complete frame. Only the first event the
// decoder gives counts: it may stop short inside a string, at a byte from
// 0x80 to 0x9F that it takes as a C1 control, and what it would make of
// the rest isn't input. ESC ESC before a sequence that isn't a key is
// Escape and that sequence. A paste start marker starts collecting a
// paste; a stray end marker is dropped. A kitty-protocol key gets its
// alternate keys from the frame (kittyAlternates).
func (p *Parser) decode(evs []uv.Event, f []byte, now time.Time) []uv.Event {
	if string(f) == "�" {
		// The decoder can't tell U+FFFD from an invalid byte.
		return append(evs, uv.KeyPressEvent{Code: utf8.RuneError, Text: "�"})
	}
	n, ev := p.dec.Decode(f)
	switch e := ev.(type) {
	case nil:
	case uv.PasteStartEvent:
		p.pasting, p.paste, p.pieceSince = true, nil, time.Time{}
	case uv.PasteEndEvent:
	case uv.MultiEvent:
		evs = append(evs, e...)
	default:
		evs = append(evs, kittyAlternates(f, ev))
	}
	if n == 1 && len(f) > 2 && f[0] == esc && f[1] == esc {
		return p.decode(evs, f[1:], now)
	}
	return evs
}

// scanPaste moves buf into the paste up to the end marker, holding back
// a tail that may begin one. It reports whether the paste ended.
func (p *Parser) scanPaste(evs []uv.Event, now time.Time) ([]uv.Event, bool) {
	if i := bytes.Index(p.buf, pasteEnd); i >= 0 {
		evs = p.addPaste(evs, p.buf[:i], now)
		p.buf = p.buf[i+len(pasteEnd):]
		return p.endPaste(evs), true
	}
	hold := 0
	for k := min(len(pasteEnd)-1, len(p.buf)); k > 0; k-- {
		if bytes.HasPrefix(pasteEnd, p.buf[len(p.buf)-k:]) {
			hold = k
			break
		}
	}
	evs = p.addPaste(evs, p.buf[:len(p.buf)-hold], now)
	p.buf = append(p.buf[:0], p.buf[len(p.buf)-hold:]...)
	return evs, false
}

// addPaste adds b, read at now, to the paste, emitting a piece whenever
// it reaches MaxPaste.
func (p *Parser) addPaste(evs []uv.Event, b []byte, now time.Time) []uv.Event {
	if len(b) == 0 {
		return evs
	}
	if len(p.paste) == 0 || p.heldOnly {
		p.pieceSince = now
	}
	p.heldOnly = false
	p.paste = append(p.paste, b...)
	for len(p.paste) >= p.maxPaste() {
		cut := safeCut(p.paste, p.maxPaste())
		evs = append(evs, uv.PasteEvent{Content: string(p.paste[:cut])})
		p.paste = append(p.paste[:0], p.paste[cut:]...)
		p.pieceSince = now
	}
	return evs
}

// endPaste ends the paste, emitting what it holds unless that is nothing.
func (p *Parser) endPaste(evs []uv.Event) []uv.Event {
	if len(p.paste) > 0 {
		evs = append(evs, uv.PasteEvent{Content: string(p.paste)})
	}
	p.pasting, p.paste, p.pieceSince, p.heldOnly = false, nil, time.Time{}, false
	return append(evs, PasteEnd{})
}

// safeEnd returns how much of b can be delivered now: all of it but a
// UTF-8 character cut short at its end, and a CR there that an LF may
// follow.
func safeEnd(b []byte) int {
	cut := len(b)
	for i := 1; i < utf8.UTFMax && cut-i >= 0; i++ {
		if utf8.RuneStart(b[cut-i]) {
			if !utf8.FullRune(b[cut-i:]) {
				cut -= i
			}
			break
		}
	}
	if cut > 0 && b[cut-1] == '\r' {
		cut--
	}
	return cut
}

// scanMark drops the rest of a lost paste's end marker, as far as it
// matches.
func (p *Parser) scanMark() {
	i := 0
	for i < len(p.buf) && i < len(p.markRest) && p.buf[i] == p.markRest[i] {
		i++
	}
	if i == len(p.markRest) || i < len(p.buf) {
		p.markRest = nil // all of it, or something else came
	} else {
		p.markRest = p.markRest[i:]
	}
	p.buf = p.buf[i:]
}

// safeCut returns where to cut b, at most max bytes in and more than
// none: not inside a UTF-8 character, nor between CR and LF.
func safeCut(b []byte, max int) int {
	cut := max
	for i := 1; i < utf8.UTFMax && cut-i > 0; i++ {
		if utf8.RuneStart(b[cut-i]) {
			if !utf8.FullRune(b[cut-i : cut]) {
				cut -= i
			}
			break
		}
	}
	if cut > 1 && b[cut-1] == '\r' {
		cut--
	}
	if cut <= 0 {
		return max
	}
	return cut
}

// scanDiscard drops the bytes of an over-long sequence up to its end. It
// reports whether it got there.
func (p *Parser) scanDiscard() bool {
	b := p.buf
	for i, c := range b {
		if p.discard == '[' || p.discard == 'O' {
			switch {
			case c >= 0x40 && c <= 0x7e: // final byte
				p.buf, p.discard = b[i+1:], 0
				return true
			case c < 0x20 || c > 0x3f:
				p.buf, p.discard = b[i:], 0
				return true
			}
			continue
		}
		switch {
		case c == bel && p.discard == ']', c == can, c == sub:
			p.buf, p.discard = b[i+1:], 0
			return true
		case c == esc:
			if i+1 == len(b) {
				p.buf = b[i:]
				return false
			}
			if b[i+1] == '\\' {
				p.buf, p.discard = b[i+2:], 0
			} else {
				p.buf, p.discard = b[i:], 0 // the ESC begins something new
			}
			return true
		}
	}
	p.buf = p.buf[:0]
	return false
}

// scanTail drops the rest of a CSI or SS3 dropped at its deadline: the
// bytes that can continue it, up to and including its final byte. Any
// other byte ends it and is input. It reports whether it ended.
func (p *Parser) scanTail(now time.Time) bool {
	if p.tail.kind == '<' {
		return p.scanMouseTail(now)
	}
	b := p.buf
	for i, c := range b {
		end, eat := false, true
		if p.tail.kind == '[' {
			switch {
			case !p.tail.inter && isParam(c):
			case isInter(c):
				p.tail.inter = true
			case c >= 0x40 && c <= 0x7e:
				end = true
			default:
				end, eat = true, false
			}
		} else {
			switch {
			case c >= '0' && c <= '9':
			case c >= 0x21 && c <= 0x7e:
				end = true
			default:
				end, eat = true, false
			}
		}
		if end {
			if eat {
				i++
			}
			p.buf, p.tail = b[i:], tail{}
			return true
		}
	}
	p.buf = p.buf[:0]
	return false
}

// scanMouseTail looks for the rest of an SGR mouse report whose ESC was
// taken as the Escape key: [ and <, digits and semicolons, then M or m.
// All of it is dropped. Any other byte ends the wait, and what was held
// is input. It reports whether the wait ended; until then the bytes are
// held, up to the tail's deadline.
func (p *Parser) scanMouseTail(now time.Time) bool {
	b := p.buf
	for i, c := range b {
		var ok bool
		switch {
		case i == 0:
			ok = c == '['
		case i == 1:
			ok = c == '<'
		case c == 'M' || c == 'm':
			p.logf(now, "input: dropped the rest of a mouse report (%d bytes) after an Escape", i+1)
			p.buf, p.tail = b[i+1:], tail{}
			return true
		default:
			ok = (c >= '0' && c <= '9' || c == ';') && i < 32
		}
		if !ok {
			p.tail = tail{}
			return true
		}
	}
	return false
}

func isParam(c byte) bool { return c >= 0x30 && c <= 0x3f }
func isInter(c byte) bool { return c >= 0x20 && c <= 0x2f }

func isStringIntro(c byte) bool {
	return c == ']' || c == 'P' || c == 'X' || c == '^' || c == '_'
}

// kind names a sequence by its introducer, for the log.
func kind(c byte) string {
	switch c {
	case '[':
		return "CSI"
	case 'O':
		return "SS3"
	case ']':
		return "OSC"
	case 'P':
		return "DCS"
	case '_':
		return "APC"
	case '^':
		return "PM"
	case 'X':
		return "SOS"
	}
	return "sequence"
}

// logf logs about dropped input, at most once per logEvery.
func (p *Parser) logf(now time.Time, format string, args ...any) {
	if p.Logf == nil {
		return
	}
	if !p.logged.IsZero() && now.Sub(p.logged) < logEvery && now.Sub(p.logged) >= 0 {
		p.suppressed++
		return
	}
	msg := fmt.Sprintf(format, args...)
	if p.suppressed > 0 {
		msg += fmt.Sprintf(" (and %d more since the last)", p.suppressed)
	}
	p.logged, p.suppressed = now, 0
	p.Logf("%s", msg)
}
