// Package status draws trex's status line from a plain model, like tmux's
// status.c with its default format: the session, the window list, and any
// indicators on the right, which win over the window list (but not the
// session) when the row is too narrow for all of them. While a message
// shows it takes the whole row instead, as tmux's status_message_redraw
// does.
//
// Text is laid out by display width, a character (grapheme cluster) at a
// time with lineedit's widths, so a wide character takes two cells and is
// never cut in half at the row's edge.
package status

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/clipperhouse/displaywidth"

	"github.com/RESPRiT/trex/internal/lineedit"
	"github.com/RESPRiT/trex/internal/render"
)

var (
	styleStatus = render.Style{Fg: render.Color{Kind: render.ColorPalette, V: 0}, Bg: render.Color{Kind: render.ColorPalette, V: 2}}
	styleActive = render.Style{Fg: render.Color{Kind: render.ColorPalette, V: 0}, Bg: render.Color{Kind: render.ColorPalette, V: 2}, Attrs: render.AttrBold}
	// styleBell is an inactive window's with a bell: the status style
	// reversed, as tmux's window-status-bell-style reverse draws it.
	styleBell = render.Style{Fg: render.Color{Kind: render.ColorPalette, V: 0}, Bg: render.Color{Kind: render.ColorPalette, V: 2}, Attrs: render.AttrInverse}
	// styleRight is tmux's default message-style as it renders under
	// theme terminal, for both a message and the indicators. stylePrompt
	// in internal/client/prompt.go is the same value.
	styleRight = render.Style{Fg: render.Color{Kind: render.ColorPalette, V: 0}, Bg: render.Color{Kind: render.ColorPalette, V: 3}}
)

// Window is one entry in the window list. Its number is its position
// plus Model.Base.
type Window struct {
	Label  string
	Active bool
	Bell   bool // a bell rang in it since it was last active
	Last   bool // the last window, current before the active one
	Zoomed bool // a pane of it is zoomed (tmux's window_zoomed_flag)
}

// Model is what the status line shows.
type Model struct {
	Session string
	Windows []Window
	// Base is the number shown for the first window (base-index); the
	// others follow it in order.
	Base int
	// Message, if set, replaces the whole row; otherwise Indicators are
	// shown on the right, in order and space-separated, such as the
	// prefix key while it is pending.
	Message    string
	Indicators []string
	// Alert, if set, is a warning that wins over everything else on the
	// row, in its forms from the longest to the shortest (the last can be
	// as short as "!"). Draw shows the longest form that fits, never cut:
	// before the indicators, ahead of a message, and in place of the
	// session and the window list if the row is too narrow for them.
	Alert []string
	// Style, if set, is the row's style (status-style): the session, the
	// windows, the spaces and the cut marks. The active window's is it
	// in bold and a bell's it reversed, as with the default. Nil is
	// tmux's default, green.
	Style *render.Style
}

// rowStyles are the styles of a row's parts.
type rowStyles struct{ status, active, bell render.Style }

// styles is m's rowStyles: from m.Style, or the default ones.
func (m *Model) styles() rowStyles {
	if m.Style == nil {
		return rowStyles{styleStatus, styleActive, styleBell}
	}
	st := *m.Style
	// TODO: a row style that is already bold (or reverse) makes the
	// active (or a bell's) window look like the rest but for its flag;
	// tmux's window-status-current-style and -bell-style would tell them
	// apart.
	active, bell := st, st
	active.Attrs |= render.AttrBold
	bell.Attrs |= render.AttrInverse
	return rowStyles{st, active, bell}
}

// Span is the columns a window's entry takes on the status line, from
// Start up to End (not included): the part of its index, name and flags
// (* for the active window, ! for a bell, - for the last window, Z for a
// zoomed one; or the space standing in for them, see flags) drawn, not
// the separator after it.
type Span struct{ Start, End int }

// Layout is where Draw put things on the row.
type Layout struct {
	// Windows is where each window's entry is, indexed by the window's
	// position: the i'th span is window i's, empty (Start == End) if none
	// of it is drawn, and the slice ends at the last window drawn, so it
	// is shorter than Model.Windows when the list is cut on the right. A
	// click is on window i when it falls in the i'th span; no span covers
	// a cut mark or the space between entries.
	Windows []Span
	// List is the columns the window list was given: after "[session] "
	// and before the indicators, including any it left blank, its cut
	// marks and the spaces between entries. Columns before it are the
	// session's, columns after it the indicators'.
	List Span
}

// Draw draws m across row y of f, and nowhere else, and returns where it
// put the windows and the list; the zero Layout while a message shows.
//
// With a message, the row is filled in the message style and the message
// is drawn from the left edge, cut at the right edge if it is too long;
// nothing else is drawn.
//
// Otherwise the row shows the session and the window list from the left,
// and the indicators against the right edge. When they don't all fit, the
// window list gives way first, as tmux's window list gives way to
// status-right: the indicators are drawn in full and the window list gets
// the columns between "[session] " and them. "[session] " is never cut by
// them; if it and the indicators don't fit, the indicators keep their
// right end (as tmux keeps status-right's) and lose their left, and a
// session wider than the row is cut at its edge.
//
// A window shows as its number (Base and its position), ':', its label
// and its flags, then a space: '*' for the active window, '!' for another
// in which a bell rang, which is drawn in the bell style, '-' for the
// last window and 'Z' for a zoomed one, in that order as tmux orders
// them; the active window never shows '!' or '-'. A window without a flag
// shows a space in their place, as tmux's default window-status-format
// (#I:#W#{?window_flags,#{window_flags}, }) does, so an entry that loses
// its only flag ('*' or '-') keeps its width and the names after it don't
// move when the current window changes.
//
// When the window list is wider than its columns, they show the part of
// it around the active window, with '<' and '>' where it goes on past
// them, as tmux does (see list). Text is cut on a character boundary, and
// no text is read further than clip allows.
//
// An alert (Model.Alert) is drawn first and whole, in the longest of its
// forms that fits the row: with a message, ahead of it ("alert message",
// the message cut at the edge); otherwise against the indicators' left,
// or the right edge, padded with a space on each side if they fit, and
// the indicators, the session and the window list get what is left.
func Draw(f *render.Frame, y int, m Model) Layout {
	if y < 0 || y >= f.H || f.W <= 0 {
		return Layout{}
	}
	if m.Message != "" {
		f.Fill(0, y, f.W, 1, render.Cell{Text: " ", Width: 1, Style: styleRight})
		l := line{f: f, y: y, end: f.W}
		if a := pickAlert(m.Alert, f.W, false); a != "" {
			l.text(a, styleRight)
			l.text(" ", styleRight)
		}
		l.text(clip(m.Message, f.W), styleRight)
		return Layout{}
	}
	rs := m.styles()
	f.Fill(0, y, f.W, 1, render.Cell{Text: " ", Width: 1, Style: rs.status})
	// The session and each window are drawn in parts, so a long name is
	// never copied.
	session := clip(m.Session, f.W)
	left := line{f: f, y: y, end: f.W}
	alert := pickAlert(m.Alert, f.W, true)
	aw := widthUpTo(alert, f.W)
	if len(m.Indicators) > 0 {
		ind := make([]string, len(m.Indicators))
		for i, s := range m.Indicators {
			ind[i] = clipTail(s, f.W)
		}
		if s := strings.Join(ind, " "); s != "" {
			room := f.W - 3 - widthUpTo(session, f.W)
			if alert != "" {
				// The alert's trailing space is the indicators' leading
				// one; an alert without its spaces leaves them no room.
				// As without it, they don't cut "[session] ".
				// TODO: when the indicators are cut, the one beside the
				// alert loses a character to the space they share.
				room -= aw - 1
				if alert[len(alert)-1] != ' ' {
					room = 0
				}
			}
			left.end = indicators(f, y, " "+s+" ", room)
		}
	}
	if alert != "" {
		x := f.W - aw
		if left.end < f.W {
			x = left.end + 1 - aw
		}
		f.Fill(x, y, aw, 1, render.Cell{Text: " ", Width: 1, Style: styleRight})
		l := line{f: f, y: y, x: x, end: x + aw}
		l.text(alert, styleRight)
		left.end = x
	}
	left.text("[", rs.status)
	left.text(session, rs.status)
	left.text("] ", rs.status)
	if left.cut {
		return Layout{List: Span{left.x, left.x}} // the session took the row
	}
	return Layout{
		Windows: list(f, y, left.x, left.end, f.W, m.Windows, m.Base, rs),
		List:    Span{left.x, left.end},
	}
}

// pickAlert is the longest of forms that fits in w cells: with a space on
// each side if padded and they fit, else bare; or "" if none fits.
func pickAlert(forms []string, w int, padded bool) string {
	for _, a := range forms {
		if a == "" {
			continue
		}
		if padded && widthUpTo(a, w)+2 <= w {
			return " " + a + " "
		}
		if widthUpTo(a, w) <= w {
			return a
		}
	}
	return ""
}

// clipBytes is the least clip keeps of a string: more than any row needs
// in practice.
const clipBytes = 1024

// clip is s cut to what a row w cells wide can show of it: clipBytes
// bytes, or 16 per cell if that is more (a cell holds a character of up
// to 17 code points, but rarely more than a few bytes). Text past that is
// never read, so a huge name costs no more to draw than a long one.
//
// The cut falls between characters (grapheme clusters, split as lineedit
// splits them), so no joiner or half a flag is left dangling at the end,
// unless the first character alone is longer than the limit: then it is
// cut inside, between code points. Finding the boundary reads at most
// twice the limit. Bytes that aren't valid UTF-8 are characters of their
// own, so a run of them is cut where the limit falls.
func clip(s string, w int) string {
	n := max(clipBytes, 16*w)
	if len(s) <= n {
		return s
	}
	n = runeCut(s, n)
	// The last character starting before n, and where the character
	// there really ends: segment from its start, reading no further than
	// n bytes past it.
	last := 0
	for g, at := displaywidth.StringGraphemes(s[:n]), 0; g.Next(); {
		last, at = at, at+len(g.Value())
	}
	if last == 0 {
		return s[:n] // one character, longer than the limit
	}
	g := displaywidth.StringGraphemes(s[last:min(len(s), last+n)])
	if g.Next() && last+len(g.Value()) > n {
		return s[:last] // the cut fell inside it: leave it out
	}
	return s[:n]
}

// clipTail is s cut from the left, as clip cuts from the right, keeping
// its end: for the indicators, which lose their left when the row is
// short. The cut falls on a code point boundary; a character it splits
// shows its part after the cut (zero-width marks there join nothing and
// are dropped, see lineedit.Chars).
func clipTail(s string, w int) string {
	n := max(clipBytes, 16*w)
	if len(s) <= n {
		return s
	}
	i := len(s) - n
	for k := 0; k < utf8.UTFMax-1 && i < len(s) && !utf8.RuneStart(s[i]); k++ {
		i++
	}
	if !utf8.RuneStart(s[i]) {
		i = len(s) - n // a run of stray continuation bytes: cut anywhere
	}
	return s[i:]
}

// runeCut is where to cut s, n bytes in: n, or the start of the code
// point n falls inside. It looks back at most utf8.UTFMax-1 bytes, so a
// run of stray continuation bytes (invalid UTF-8, each shown as U+FFFD)
// is cut at n rather than erased.
func runeCut(s string, n int) int {
	for i := n; i > 0 && i > n-utf8.UTFMax; i-- {
		if utf8.RuneStart(s[i]) {
			if r, size := utf8.DecodeRuneInString(s[i:]); (r != utf8.RuneError || size > 1) && i+size > n {
				return i
			}
			return n
		}
	}
	return n
}

// list draws the window list ws along row y from column x0 up to end, and
// returns the spans of the windows it drew (see Layout). full is where
// the list's columns would end without the indicators.
//
// The list is laid out as one strip of entries, each followed by a
// space, and the columns show as much of the strip as they can: all of
// it from its left end when it fits (but for the space after the last
// entry), else the part around the active window, as tmux 3.8 shows it
// (measured from outside, with capture-pane):
//
//   - The active window's entry starts at column area/2 - width/2 of the
//     area (its columns and the entry's, each halved rounding down),
//     unless that leaves the left end of the strip inside the area (then
//     the strip starts at the left) or its right end (then the strip ends
//     at the right).
//   - Where the strip goes on past the left of the area, '<' takes the
//     area's first column; past its right, '>' takes its last. A mark
//     takes a column only if at least one is left for the list: '<' needs
//     two columns, '>' three.
//   - A character only part of which falls inside, or under a mark, is
//     not drawn; its columns stay blank.
//
// Unlike tmux:
//
//   - An active entry too wide to show whole between the marks starts at
//     the area's left (just after '<' if windows precede it), so its index
//     always shows; tmux centres it, showing only the middle of its name.
//   - The indicators (the pending prefix, "reconnecting…") come and go,
//     and the list doesn't move when they do: it is placed as if they
//     weren't there, from x0 to full, then moved left only as far as it
//     must be for the active entry to show whole before them (and the
//     '>' that then marks the cut). tmux re-centres in what status-right
//     leaves.
//
// Cost: finding the active window reads every Window (no text); beyond
// that only the entries within about one row's width of it are measured
// and drawn, each read no further than clip allows.
func list(f *render.Frame, y, x0, end, full int, ws []Window, base int, rs rowStyles) []Span {
	area, wide := end-x0, full-x0
	if area <= 0 || len(ws) == 0 {
		return nil
	}
	a := 0 // the active window, or the first if none is
	for i := range ws {
		if ws[i].Active {
			a = i
			break
		}
	}
	label := func(i int) string { return clip(ws[i].Label, f.W) }
	// Columns are counted along the strip from the active entry's start.
	// first is the first entry drawn (or that might be) and start where
	// it begins: walk back until an entry starts at least a row's width
	// before the active one, which no layout below shows past. Each entry
	// walked is measured in full (as clipped): its start must be exact.
	first, start := a, 0
	for first > 0 && start > -wide {
		first--
		start -= entryWidth(base+first, ws[first], label(first), -1) + 1
	}
	before := -start // exact if first is 0; otherwise more than wide anyway
	if first > 0 {
		before = wide + 1
	}
	// after is the strip from the active entry's start to its end, and aw
	// the active entry's width; either one, once past wide, is only known
	// to be past it.
	aw := entryWidth(base+a, ws[a], label(a), wide)
	after := aw
	for i := a + 1; i < len(ws) && after <= wide; i++ {
		after += 1 + entryWidth(base+i, ws[i], label(i), wide)
	}
	v := place(wide, aw, before, after) // the strip's column shown in x0
	if area < wide && before+after > area {
		// The indicators cover the right of the list: move it left as
		// far as the active entry and a '>' need, if it is cut there.
		gt := v+area < after && area >= 3
		if aw > v+area-btoi(gt) {
			if aw <= area-2 {
				v = max(v, min(aw-area+1, after-area))
			} else {
				v = place(area, aw, before, after)
			}
		}
	}
	var lt, gt bool
	if before+after > area {
		lt = v > -before && area >= 2
		gt = v+area < after && area >= 3
	}
	s := strip{f: f, y: y, x0: x0 - v, lo: v, hi: v + area, pos: start}
	if lt {
		s.lo++
	}
	if gt {
		s.hi--
	}
	var spans []Span
	for i := first; i < len(ws) && s.pos < s.hi; i++ {
		w := ws[i]
		// The space after a window is in the status style, as tmux's
		// window-status-separator is, except after the active window,
		// whose bold a space doesn't show.
		st, sep := rs.status, rs.status
		switch {
		case w.Active:
			st, sep = rs.active, rs.active
		case w.Bell:
			st = rs.bell
		}
		flag := flags(w)
		s.from, s.to = -1, -1
		s.text(strconv.Itoa(base+i)+":", st)
		s.text(label(i), st)
		s.text(flag, st)
		if s.from >= 0 {
			if spans == nil {
				// Those before aren't drawn: empty. Each entry after
				// takes at least three columns with its space.
				spans = make([]Span, 0, i+min(len(ws)-i, area/3+1))
			}
			for len(spans) < i {
				spans = append(spans, Span{}) // not drawn: empty
			}
			spans = append(spans, Span{s.from, s.to})
		}
		s.text(" ", sep)
	}
	if lt {
		f.Set(x0, y, render.Cell{Text: "<", Width: 1, Style: rs.status})
	}
	if gt {
		f.Set(end-1, y, render.Cell{Text: ">", Width: 1, Style: rs.status})
	}
	return spans
}

// place is the strip column (counted from the active entry's start) that
// an area columns wide shows first, for an active entry aw wide with
// before columns of the strip before it and after from its start on
// (see list).
func place(area, aw, before, after int) int {
	switch {
	case before+after <= area:
		return -before // it all fits
	case aw <= area-2:
		return max(min(aw/2-area/2, after-area), -before)
	case before > 0 && area >= 2:
		return -1 // just after '<'
	}
	return 0
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// entryWidth is the width of the entry of the window numbered i: its
// number, ':', label (w's, as clipped) and flags, or more than limit if that is larger and limit
// isn't negative: it then reads no further than limit cells' worth of
// the label.
func entryWidth(i int, w Window, label string, limit int) int {
	n := 2 // a digit and ':'
	for j := i; j >= 10; j /= 10 {
		n++
	}
	n += len(flags(w))
	if limit < 0 {
		return n + widthUpTo(label, int(^uint(0)>>1))
	}
	return n + widthUpTo(label, max(limit-n, 0))
}

// flags is w's flags, in tmux 3.8's order (measured: "!-Z", "*Z"): '!'
// for a bell, '*' for the active window, '-' for the last, 'Z' for a
// zoomed window; the active window never shows '!' or '-'. With none it
// is a single space, as tmux's default window-status-format has it.
//
// TODO: tmux's '#' (activity), '~' (silence) and 'M' (marked pane) have
// no counterpart in trex yet.
func flags(w Window) string {
	var s string
	switch {
	case w.Active:
		s = "*"
	case w.Bell && w.Last:
		s = "!-"
	case w.Bell:
		s = "!"
	case w.Last:
		s = "-"
	}
	if w.Zoomed {
		s += "Z"
	}
	if s == "" {
		return " "
	}
	return s
}

// strip draws text laid out along a strip of columns, of which columns lo
// up to hi (not included) show, column c at x0+c of row y. A character
// is drawn only if it falls wholly inside; from and to are the screen
// columns drawn since they were last reset, from -1 if none.
type strip struct {
	f        *render.Frame
	y, x0    int
	lo, hi   int
	pos      int // the strip column of the next character
	from, to int
}

// text lays s out at s.pos in style st, reading no further than s.hi.
func (s *strip) text(t string, st render.Style) {
	if s.pos >= s.hi {
		return
	}
	for ch := range lineedit.Chars(t) {
		cw := lineedit.CellWidth(ch)
		if s.pos >= s.lo && s.pos+cw <= s.hi {
			set(s.f, s.x0+s.pos, s.y, ch, cw, st)
			if s.from < 0 {
				s.from = s.x0 + s.pos
			}
			s.to = s.x0 + s.pos + cw
		}
		if s.pos += cw; s.pos >= s.hi {
			return
		}
	}
}

// indicators draws s against the right edge of row y in at most room
// cells, dropping characters from its left until it fits, and returns the
// column where its space begins. The whole space is in the indicators'
// style, including a cell left over where a wide character was dropped.
func indicators(f *render.Frame, y int, s string, room int) int {
	chars := lineedit.Graphemes(s)
	w := 0
	for _, ch := range chars {
		w += lineedit.CellWidth(ch)
	}
	room = max(min(room, w), 0)
	start := f.W - room
	f.Fill(start, y, room, 1, render.Cell{Text: " ", Width: 1, Style: styleRight})
	for len(chars) > 0 && w > room {
		w -= lineedit.CellWidth(chars[0])
		chars = chars[1:]
	}
	l := line{f: f, y: y, x: f.W - w, end: f.W}
	for _, ch := range chars {
		l.put(ch, styleRight)
	}
	return start
}

// widthUpTo is s's width, or more than limit if that is larger: it reads
// no further than limit cells' worth of s.
func widthUpTo(s string, limit int) int {
	w := 0
	for ch := range lineedit.Chars(s) {
		if w += lineedit.CellWidth(ch); w > limit {
			break
		}
	}
	return w
}

// line draws text along part of a row, from x up to end.
type line struct {
	f      *render.Frame
	y      int
	x, end int  // the next column, and the column after the last
	cut    bool // the line is full, or something didn't fit: draw nothing more
}

// text draws s at l.x in style st, a character at a time in
// lineedit.CellWidth cells. At the first character that doesn't fit
// before l.end it stops, and so does every later call, so a wide
// character is never half drawn and nothing follows a cut. It reads only
// as many characters of s as fit.
func (l *line) text(s string, st render.Style) {
	if l.cut {
		return
	}
	for ch := range lineedit.Chars(s) {
		if !l.put(ch, st) {
			return
		}
	}
}

// put draws one character at l.x if it fits, and reports whether more
// may follow. A control character shows as its picture, ^X.
func (l *line) put(ch string, st render.Style) bool {
	cw := lineedit.CellWidth(ch)
	if l.cut || l.x+cw > l.end {
		l.cut = true
		return false
	}
	set(l.f, l.x, l.y, ch, cw, st)
	l.x += cw
	if l.x >= l.end {
		l.cut = true // full: stop reading
		return false
	}
	return true
}

// set draws character ch, cw cells wide, at (x, y) in style st. A control
// character shows as its picture, ^X.
func set(f *render.Frame, x, y int, ch string, cw int, st render.Style) {
	if pic := lineedit.Picture(ch); pic != ch {
		f.Set(x, y, render.Cell{Text: pic[:1], Width: 1, Style: st})
		f.Set(x+1, y, render.Cell{Text: pic[1:], Width: 1, Style: st})
		return
	}
	f.Set(x, y, render.Cell{Text: ch, Width: uint8(cw), Style: st})
}
