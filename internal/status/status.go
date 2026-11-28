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

// Window is one entry in the window list. Its index is its position.
type Window struct {
	Label  string
	Active bool
	Bell   bool // a bell rang in it since it was last active
}

// Model is what the status line shows.
type Model struct {
	Session string
	Windows []Window
	// Message, if set, replaces the whole row; otherwise Indicators are
	// shown on the right, in order and space-separated, such as the
	// prefix key while it is pending.
	Message    string
	Indicators []string
}

// Span is the columns a window's entry takes on the status line, from
// Start up to End (not included): the part of its index, name and flag
// (* for the active window, ! for a bell) drawn, not the space after it.
type Span struct{ Start, End int }

// Draw draws m across row y of f, and nowhere else, and returns where
// each window's entry is, indexed by the window's position: only the
// entries drawn, so fewer than m.Windows when the list is cut, and none
// while a message shows. A click is on window i when it falls in the
// i'th span.
//
// With a message, the row is filled in the message style and the message
// is drawn from the left edge, cut at the right edge if it is too long;
// nothing else is drawn.
//
// Otherwise the row shows the session and the window list from the left,
// and the indicators against the right edge. When they don't all fit, the
// window list gives way first, as tmux's window list gives way to
// status-right: the indicators are drawn in full and the window list is
// cut where they begin. "[session] " is never cut by them; if it and the
// indicators don't fit, the indicators keep their right end (as tmux
// keeps status-right's) and lose their left, and a session wider than the
// row is cut at its edge.
//
// A window shows as its index, ':', its label and its flag, then a space:
// the flag is '*' for the active window and '!' for another in which a
// bell rang, which is drawn in the bell style; the active window never
// shows '!'. A window without a flag has none, so the space follows its
// label.
//
// Text is cut on a character boundary, and once anything is cut nothing
// more is drawn on that side, so a later window's index never appears
// after a cut label.
func Draw(f *render.Frame, y int, m Model) []Span {
	if y < 0 || y >= f.H || f.W <= 0 {
		return nil
	}
	if m.Message != "" {
		f.Fill(0, y, f.W, 1, render.Cell{Text: " ", Width: 1, Style: styleRight})
		l := line{f: f, y: y, end: f.W}
		l.text(m.Message, styleRight)
		return nil
	}
	f.Fill(0, y, f.W, 1, render.Cell{Text: " ", Width: 1, Style: styleStatus})
	// The session and each window are drawn in parts, so a long name is
	// never copied.
	left := line{f: f, y: y, end: f.W}
	if ind := strings.Join(m.Indicators, " "); ind != "" {
		left.end = indicators(f, y, " "+ind+" ", f.W-3-widthUpTo(m.Session, f.W))
	}
	left.text("[", styleStatus)
	left.text(m.Session, styleStatus)
	left.text("] ", styleStatus)
	var spans []Span
	for i, w := range m.Windows {
		// The space after a window is in the status style, as tmux's
		// window-status-separator is, except after the active window,
		// whose bold a space doesn't show.
		st, flag, sep := styleStatus, "", styleStatus
		switch {
		case w.Active:
			st, flag, sep = styleActive, "*", styleActive
		case w.Bell:
			st, flag = styleBell, "!"
		}
		start := left.x
		left.text(strconv.Itoa(i)+":", st)
		left.text(w.Label, st)
		left.text(flag, st) // * active, ! bell
		end := left.x
		left.text(" ", sep)
		if end == start {
			break // nothing of it drawn
		}
		spans = append(spans, Span{start, end})
	}
	return spans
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
	if pic := lineedit.Picture(ch); pic != ch {
		l.f.Set(l.x, l.y, render.Cell{Text: pic[:1], Width: 1, Style: st})
		l.f.Set(l.x+1, l.y, render.Cell{Text: pic[1:], Width: 1, Style: st})
	} else {
		l.f.Set(l.x, l.y, render.Cell{Text: ch, Width: uint8(cw), Style: st})
	}
	l.x += cw
	if l.x >= l.end {
		l.cut = true // full: stop reading
		return false
	}
	return true
}
