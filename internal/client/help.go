package client

import (
	"fmt"
	"path"
	"slices"
	"strings"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/command"
	"github.com/RESPRiT/trex/internal/input"
	"github.com/RESPRiT/trex/internal/keys"
	"github.com/RESPRiT/trex/internal/lineedit"
	"github.com/RESPRiT/trex/internal/render"
)

// Help is the key help overlay (#29) that list-keys opens: the key
// bindings, one per line, over every row but the status line, scrolled
// with the keys of a pager. It lists trex's tables (the prefix table,
// the root table's keys, copy-mode-vi, any other table), then their
// mouse bindings, then Rex's own bindings (keymap.go), each marked if it
// can't fire in trex. A section with nothing to list is left out.
//
// Within a table the bindings are in tmux's order (helpKeyLess). The
// lines are built when help opens and again when Rex's keymap is fetched
// again; drawing touches only the rows shown, so a long keymap costs
// nothing per frame. Every string from Rex (keys, actions, modes,
// sources, the config path) goes through render.TitleText as the lines
// are built, which drops control characters, bidirectional overrides and
// isolates and other invisible characters, and keeps at most
// render.MaxTitle bytes; trex's own strings go through
// lineedit.Printable. Both are drawn a character at a time at lineedit's
// widths, never past their column, so a wide character is always whole.
//
// Keys: j, k, Up, Down, C-n, C-p, C-e and C-y scroll a line; Space, C-f,
// NPage, C-b and PPage a page; C-d and C-u half a page; g or Home go to
// the top, G or End to the bottom; q, Escape, C-c and Enter close it.
// The prefix key goes through, so prefix commands still work (one that
// opens another overlay, such as prefix :, replaces help). The wheel
// scrolls five lines; other mouse events and pastes do nothing; every
// other key is ignored.
type Help struct {
	table string // the table list-keys -T named, "" for all
	notes bool   // list-keys -N: notes rather than commands
	// fixed, if set, makes help a viewer of other lines (openViewer),
	// under the heading title, rather than of the key bindings.
	fixed func(*Client) []helpLine
	title string
	raw   []helpLine // fixed's lines, before wrapping
	wrapW int        // the width lines were wrapped to (0: not yet)
	lines []helpLine
	top   int // the first line shown
}

// helpLine is one line of help: a heading, or a key and what it does.
type helpLine struct {
	heading bool
	key     string
	text    string
	keyW    int // the widest key in the line's section
}

// rexTable is the pseudo-table list-keys -T names for Rex's bindings.
const rexTable = "rex"

// helpWheel is how many lines a turn of the wheel scrolls, as tmux's
// copy mode does.
const helpWheel = 5

var (
	styleHeading = render.Style{Attrs: render.AttrBold}
	styleHelpDim = render.Style{Attrs: render.AttrFaint}
)

// openHelp opens help on table ("" for all, or rexTable), replacing any
// overlay.
func (c *Client) openHelp(table string, notes bool) *Help {
	h := &Help{table: table, notes: notes}
	h.build(c)
	c.setOverlay(h)
	return h
}

// openViewer opens help's viewer on lines, under title, replacing any
// overlay: show-messages and show-options.
func (c *Client) openViewer(title string, lines func(*Client) []helpLine) *Help {
	h := &Help{fixed: lines, title: title}
	h.build(c)
	c.setOverlay(h)
	return h
}

// build makes the lines from the key tables and the keymap.
func (h *Help) build(c *Client) {
	h.lines = nil
	add := func(key, text string) {
		key, text = lineedit.Printable(key), lineedit.Printable(text)
		h.lines = append(h.lines, helpLine{key: key, text: text, keyW: lineedit.Width(key)})
	}
	heading := func(s string) {
		if len(h.lines) > 0 {
			h.lines = append(h.lines, helpLine{})
		}
		h.lines = append(h.lines, helpLine{heading: true, text: lineedit.Printable(s)})
	}
	defer h.sectionWidths()
	if h.fixed != nil {
		heading(h.title)
		for _, l := range h.fixed(c) {
			if l.heading {
				heading(l.text)
				continue
			}
			add(l.key, l.text)
		}
		h.raw, h.wrapW = h.lines, 0
		return
	}
	keyText := func(table string, b *command.Binding) string {
		if table == "prefix" {
			return c.prefixHelpName() + " " + b.Key
		}
		return b.Key
	}
	what := func(b *command.Binding) (string, bool) {
		if h.notes {
			return b.Note, b.Note != ""
		}
		if b.Repeat {
			return "-r " + b.Cmds.String(), true // as tmux's bind-key -r
		}
		return b.Cmds.String(), true
	}
	// entries are table's bindings, its mouse ones or the others, with
	// suffix after each text.
	entries := func(table string, mouse bool, suffix string) []helpLine {
		t := c.tables.Find(table)
		if t == nil {
			return nil
		}
		var ls []helpLine
		bs := t.List()
		slices.SortStableFunc(bs, func(a, b *command.Binding) int { return helpKeyCompare(a.Key, b.Key) })
		for _, b := range bs {
			if _, isMouse := keys.ParseMouse(b.Key); isMouse != mouse {
				continue
			}
			if text, ok := what(b); ok {
				ls = append(ls, helpLine{key: keyText(table, b), text: text + suffix})
			}
		}
		return ls
	}
	section := func(title string, ls []helpLine) {
		if len(ls) == 0 {
			return
		}
		heading(title)
		for _, l := range ls {
			add(l.key, l.text)
		}
	}

	switch h.table {
	case "":
		tables := []string{"prefix", "root", "copy-mode-vi"}
		for _, n := range c.tables.Names() {
			if !slices.Contains(tables, n) {
				tables = append(tables, n)
			}
		}
		var mouse []helpLine
		for _, n := range tables {
			section(n, entries(n, false, ""))
			suffix := ""
			if n != "root" {
				suffix = " (" + n + ")"
			}
			mouse = append(mouse, entries(n, true, suffix)...)
		}
		section("Mouse", mouse)
		if c.keymap.fetched {
			h.rex(c, heading, add)
		}
	case rexTable:
		h.rex(c, heading, add)
		switch {
		case !c.keymap.fetched:
			add("", "Rex's key bindings haven't been fetched")
		case len(h.lines) == 0:
			add("", "Rex has no key bindings")
		}
	default:
		section(h.table, append(entries(h.table, false, ""), entries(h.table, true, "")...))
	}
	if len(h.lines) == 0 {
		add("", "no key bindings")
	}
}

// sectionWidths gives each line its section's widest key.
func (h *Help) sectionWidths() {
	for start := 0; start < len(h.lines); {
		end, kw := start, 0
		for ; end < len(h.lines) && !h.lines[end].heading; end++ {
			kw = max(kw, h.lines[end].keyW)
		}
		for i := start; i < end; i++ {
			h.lines[i].keyW = kw
		}
		start = end + 1
	}
}

// rex adds the section of Rex's bindings.
func (h *Help) rex(c *Client, heading func(string), add func(key, text string)) {
	title := "Rex"
	if p := rexText(path.Base(c.keymap.path)); c.keymap.path != "" && p != "" {
		title += " (" + p + ")"
	}
	for i, b := range c.keymap.bindings {
		if i == 0 {
			heading(title)
		}
		ks := make([]string, len(b.Keys))
		for j, k := range b.Keys {
			ks[j] = rexText(k)
		}
		key := strings.Join(ks, " ")
		if b.Mode != "" {
			key = rexText(b.Mode) + "/" + key
		}
		text := rexText(b.Action)
		if b.Action == keymapForward {
			text = "Lua function"
		}
		// The mark before the source, so a narrow screen cuts the source.
		if st := c.rexStatus(b); st != "" {
			text += " [" + st + "]"
		}
		if src := rexText(b.Source); src != "" {
			text += " (" + src + ")"
		}
		add(key, text)
	}
}

// rows is how many rows help covers: all but the status line (all with
// status off), or the one row of a one-row terminal; y0 is the first.
func (h *Help) rows(c *Client) int {
	if a := c.paneArea(); a.H > 0 {
		return a.H
	}
	return max(c.h, 0)
}

func (h *Help) y0(c *Client) int {
	if a := c.paneArea(); a.H > 0 {
		return a.Y
	}
	return 0
}

// maxTop is the furthest down the first line shown can be.
func (h *Help) maxTop(c *Client) int {
	return max(len(h.lines)-h.rows(c), 0)
}

// scroll moves the first line shown by n lines, within the lines.
func (h *Help) scroll(c *Client, n int) {
	h.top = min(max(h.top+n, 0), h.maxTop(c))
}

// Event implements Overlay.
func (h *Help) Event(c *Client, ev uv.Event) bool {
	switch e := ev.(type) {
	case uv.KeyPressEvent:
		if c.isPrefix(uv.Key(e)) {
			return false
		}
		name := keys.Name(uv.Key(e))
		page := max(h.rows(c), 1)
		switch name {
		case "j", "Down", "C-n", "C-e":
			h.scroll(c, 1)
		case "k", "Up", "C-p", "C-y":
			h.scroll(c, -1)
		case "Space", "C-f", "NPage":
			h.scroll(c, page)
		case "C-b", "PPage":
			h.scroll(c, -page)
		case "C-d":
			h.scroll(c, max(page/2, 1))
		case "C-u":
			h.scroll(c, -max(page/2, 1))
		case "g", "Home":
			h.top = 0
		case "G", "End":
			h.top = h.maxTop(c)
		case "q", "Escape", "C-c", "Enter":
			c.clearOverlay(h)
		}
		return true
	case uv.MouseWheelEvent:
		switch e.Mouse().Button {
		case uv.MouseWheelUp:
			h.scroll(c, -helpWheel)
		case uv.MouseWheelDown:
			h.scroll(c, helpWheel)
		}
		return true
	case uv.MouseEvent, uv.PasteEvent, input.PasteEnd:
		return true
	}
	return false
}

// Close implements Overlay. Help holds nothing to let go of.
func (h *Help) Close(*Client) {}

// Draw implements Overlay: the lines from top, the key column as wide as
// the widest key but at most a third of the screen, text cut with … to
// fit, and at the top right how far the view is from the bottom of the
// lines and how far it can be, as tmux's copy mode shows it ([0/N] at the
// bottom). The cursor is hidden.
func (h *Help) Draw(c *Client, f *render.Frame) error {
	rows := min(h.rows(c), f.H)
	w := f.W
	f.Cursor.Visible = false
	if rows <= 0 || w <= 0 {
		return nil
	}
	if h.fixed != nil && h.wrapW != w {
		h.lines, h.wrapW = wrapHelp(h.raw, w), w
	}
	h.top = min(max(h.top, 0), h.maxTop(c))
	y0 := h.y0(c)
	rows = min(rows, f.H-y0)
	f.Fill(0, y0, w, rows, render.Cell{Text: " ", Width: 1})
	ind := fmt.Sprintf("[%d/%d]", h.maxTop(c)-h.top, h.maxTop(c))
	if len(ind) > w {
		ind = ""
	}
	for r := range rows {
		i, y := h.top+r, y0+r
		if i >= len(h.lines) {
			break
		}
		end := w
		if r == 0 {
			end = w - len(ind) // row 0's text stops where the indicator starts
		}
		l := h.lines[i]
		if l.heading {
			drawCut(f, 0, y, end, l.text, styleHeading)
			continue
		}
		kw := min(l.keyW, max(w/3, 1), end)
		drawCut(f, 0, y, kw, l.key, render.Style{})
		gap := 1
		if h.fixed != nil && kw == 0 {
			gap = 0 // a viewer's lines with no key start at the edge
		}
		if x := kw + gap; x < end {
			st := render.Style{}
			if l.key == "" && h.fixed == nil {
				st = styleHelpDim
			}
			drawCut(f, x, y, end, l.text, st)
		}
	}
	if ind != "" {
		f.Text(w-len(ind), y0, ind, stylePrompt)
	}
	return nil
}

// drawCut draws s from x up to end in st, a character at a time at
// lineedit's widths (a control character as its ^X picture), ending with
// … where it doesn't fit. It touches only cells before end.
func drawCut(f *render.Frame, x, y, end int, s string, st render.Style) {
	if _, cut := drawChars1(f, x, y, end, s, st); !cut || end-x < 1 {
		return
	}
	at, _ := drawChars1(f, x, y, end-1, s, st)
	f.Fill(at, y, end-at, 1, render.Cell{Text: " ", Width: 1, Style: st})
	f.Set(at, y, render.Cell{Text: "…", Width: 1, Style: st})
}

// drawChars1 draws s from x, stopping before a character that would end
// past end, and returns the column after the last one drawn and whether
// it stopped short. It reads no more of s than fits.
func drawChars1(f *render.Frame, x, y, end int, s string, st render.Style) (int, bool) {
	for ch := range lineedit.Chars(s) {
		cw := lineedit.CellWidth(ch)
		if x+cw > end {
			return x, true
		}
		if pic := lineedit.Picture(ch); pic != ch {
			f.Set(x, y, render.Cell{Text: pic[:1], Width: 1, Style: st})
			f.Set(x+1, y, render.Cell{Text: pic[1:], Width: 1, Style: st})
		} else {
			f.Set(x, y, render.Cell{Text: ch, Width: uint8(cw), Style: st})
		}
		x += cw
	}
	return x, false
}

// rexText is a string from Rex made safe to draw, and short: see Help.
func rexText(s string) string { return render.TitleText(s) }

// helpKeyCompare orders two key names as tmux's list-keys does, which
// sorts by tmux's key codes: keys without modifiers, then those with M-,
// C-, C-M-, S-… (the modifiers are high bits, meta lowest, then ctrl,
// then shift); within each, keys that are characters by code point (Tab,
// Enter and Escape are their control characters, Space a space), then
// tmux's special keys in its order, then mouse events by event, button
// and place. Names tmux doesn't have go last, by name. The order was read
// from tmux 3.8's list-keys output.
func helpKeyCompare(a, b string) int {
	ka, kb := helpKeyOrder(a), helpKeyOrder(b)
	for i := range ka.n {
		if ka.n[i] != kb.n[i] {
			return ka.n[i] - kb.n[i]
		}
	}
	return strings.Compare(a, b)
}

// helpKey is where a key name sorts: n compared in order.
type helpKey struct{ n [5]int }

// helpSpecials are tmux's special keys, in its order.
var helpSpecials = func() map[string]int {
	names := []string{"BSpace"}
	for i := 1; i <= 63; i++ {
		names = append(names, fmt.Sprintf("F%d", i))
	}
	names = append(names, "IC", "DC", "Home", "End", "NPage", "PPage", "BTab", "Up", "Down", "Left", "Right",
		"KP/", "KP*", "KP-", "KP7", "KP8", "KP9", "KP+", "KP4", "KP5", "KP6", "KP1", "KP2", "KP3", "KPEnter", "KP0", "KP.")
	m := map[string]int{}
	for i, n := range names {
		m[n] = i
	}
	return m
}()

// helpMouseEvents and helpMousePlaces are the parts of a mouse event's
// name, in tmux's order.
var (
	// MouseMove, MouseUp, SecondClick, StatusRight and StatusDefault
	// weren't in the output read: their places are guesses.
	helpMouseEvents = []string{"MouseMove", "MouseDown", "MouseUp", "MouseDrag", "MouseDragEnd", "WheelDown", "WheelUp", "SecondClick", "DoubleClick", "TripleClick"}
	helpMousePlaces = []string{"Pane", "Status", "StatusLeft", "StatusRight", "StatusDefault", "Border", "ScrollbarUp", "ScrollbarSlider", "ScrollbarDown", "Empty"}
)

func helpKeyOrder(name string) helpKey {
	mods := 0
	rest := name
	for again := true; again; {
		again = false
		for _, m := range []struct {
			p   string
			bit int
		}{{"M-", 1}, {"C-", 2}, {"S-", 4}, {"Super-", 8}, {"Hyper-", 16}} {
			if len(rest) > len(m.p) && strings.HasPrefix(rest, m.p) {
				mods |= m.bit
				rest = rest[len(m.p):]
				again = true
			}
		}
	}
	switch rest {
	case "Tab":
		return helpKey{[5]int{mods, 0, '\t'}}
	case "Enter":
		return helpKey{[5]int{mods, 0, '\r'}}
	case "Escape":
		return helpKey{[5]int{mods, 0, 0x1b}}
	case "Space":
		return helpKey{[5]int{mods, 0, ' '}}
	}
	if r := []rune(rest); len(r) == 1 {
		return helpKey{[5]int{mods, 0, int(r[0])}}
	}
	if i, ok := helpSpecials[rest]; ok {
		return helpKey{[5]int{mods, 1, i}}
	}
	for ei, ev := range helpMouseEvents {
		after, ok := strings.CutPrefix(rest, ev)
		if !ok {
			continue
		}
		button := 0
		if after != "" && after[0] >= '1' && after[0] <= '9' {
			button, after = int(after[0]-'0'), after[1:]
		}
		if pi := slices.Index(helpMousePlaces, after); pi >= 0 {
			return helpKey{[5]int{mods, 2, ei, button, pi}}
		}
	}
	return helpKey{[5]int{mods, 3}}
}

// wrapHelp wraps a viewer's lines to width w, so nothing is cut: a line
// too long goes on in the text's column on the rows after it, with no
// key; a heading too long goes on as headings.
func wrapHelp(lines []helpLine, w int) []helpLine {
	var out []helpLine
	for _, l := range lines {
		col := 0
		if !l.heading {
			kw := min(l.keyW, max(w/3, 1))
			col = kw + 1
			if kw == 0 {
				col = 0
			}
		}
		tw := max(w-col-1, 8)
		chunks := wrapText(l.text, tw)
		for i, ch := range chunks {
			nl := l
			nl.text = ch
			if i > 0 {
				nl.key = ""
			}
			out = append(out, nl)
		}
	}
	return out
}

// wrapText cuts s into pieces at most w columns wide, at characters.
func wrapText(s string, w int) []string {
	if lineedit.Width(s) <= w {
		return []string{s}
	}
	var out []string
	var cur strings.Builder
	cw := 0
	for _, r := range s {
		rw := lineedit.Width(string(r))
		if cw+rw > w && cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
			cw = 0
		}
		cur.WriteRune(r)
		cw += rw
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}
