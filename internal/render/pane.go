package render

import (
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"go.mitchellh.com/libghostty"
)

// MaxLinkURI is the longest URI, once percent-encoded, a link may have;
// a longer one is drawn as plain text, never cut.
const MaxLinkURI = 2083

// Links says where a PaneDrawer finds the hyperlinks of the cells it
// draws. The zero value draws none. Term is the terminal rs was last
// updated from, its viewport unchanged since; Scope names the pane, so
// links in different scopes never share an id.
//
// Held says Term has moved on since rs was last updated from it (its
// program holds its output: synchronized output, mode 2026), so the
// terminal no longer shows what rs holds: the Draw then looks no link up,
// drawing a row whose links it doesn't know without them, and leaves the
// row for a Draw after the next Update. Rows it knows keep their links.
//
// Two rules keep the drawer's cache of links true (see PaneDrawer): rs
// must have been updated from Term, and from no other terminal since the
// last Draw of rs; and Term must be drawn through one render state only,
// because the terminal hands the rows that changed to whichever render
// state it updates next.
type Links struct {
	Term  *libghostty.Terminal
	Scope string
	Held  bool
}

// linkBudget is how much looking links up may cost a frame (from one
// Pending to the next), in bytes of URI copied out of the terminal plus
// lookupCost for each lookup. A Draw starts a row that needs lookups
// only while the frame's budget lasts, except that each Draw may start
// one such row whatever is left, so a pane drawn after one flooding the
// frame with changed links still gets its own; a row once started is
// finished. A frame so spends at most the budget plus one row for each
// Draw: a row of w lookups, each of a URI libghostty keeps under 2 KiB,
// about 0.5 MiB for 200 columns, so four such panes add about 2 MiB.
//
// A known limit: a Draw's one row past the budget is the first row that
// needs lookups, so in a pane drawn after one that spends the budget
// every frame, a linked row that itself changes every frame takes it
// each time, and the pane's other changed rows get their links only once
// the flood ends. They are late, never wrong. A variable for tests.
var linkBudget = 1 << 20

// lookupCost is what a lookup costs beyond its URI's bytes: the cgo
// calls and allocations, about as long as copying 512 bytes of URI.
const lookupCost = 512

// keepFrames is how many frames a render state's rows, and a scope's
// links, are kept for without a Draw.
const keepFrames = 64

// linkSeq numbers the links of every PaneDrawer, so no two links trex
// makes ever share an id, even after a drawer forgets them.
var linkSeq atomic.Uint64

// knownRow is a row as a Draw built it: its cells, by column, as many as
// the Draw read (a spacer, Width 0, is not set in the frame), and if any
// of them has a link, the links of its first len(links) columns.
type knownRow struct {
	cells []Cell
	links []*Link
	draw  uint64 // the Draw that last drew the row
	// plain says cells are as Set leaves them in a row blanked before:
	// each wide cell followed by its spacer, carrying its style and
	// link, and no other spacer. putRow then copies them as they are.
	plain bool
}

// stateLinks are the rows of one render state that a Draw built, by row
// id, as drawn from term for scope (both nil and "" for a Draw without
// links) into a rectangle w×h. A row's entry is good while the render
// state doesn't mark the row dirty: libghostty keeps a row's id and
// leaves it clean only while its contents, links among them, are
// unchanged (TestDirtyContract).
type stateLinks struct {
	term  *libghostty.Terminal
	scope string
	w, h  int
	rows  map[libghostty.RenderStateRowID]*knownRow
	frame uint64 // the frame that last drew it
}

// scopeLinks are the links of a scope, so a URI keeps its *Link and id
// while it stays on screen. They are the links of the last Draw of the
// scope that looked links up, and of any it took from cached rows.
type scopeLinks struct {
	last  *libghostty.RenderState // the render state last drawn for the scope
	links map[string]*Link        // by percent-encoded URI
	raw   map[string]*rawLink     // by URI as the terminal holds it
	frame uint64                  // the frame that last drew it
}

// rawLink is a URI as the terminal holds it: its Link, nil if drawn
// plain, and the Draw that last looked it up.
type rawLink struct {
	link *Link
	draw uint64
}

// PaneDrawer copies a libghostty render state into a frame. It keeps its
// iterators between frames to avoid reallocating them, and the links it
// drew, so a link keeps its *Link and id from one frame to the next.
//
// Reading a row's cells, and looking its links up, is costly, so it
// remembers each row of each render state it draws, cells and links,
// and reads again only the rows the render state marks dirty. It clears
// the dirty flag of each row it remembers, so it must be the only reader
// of the row dirty flags of the render states it draws, and each must
// follow the rules of Links. It forgets a render state's rows when the
// render state is drawn from another terminal or for another scope, with
// links or without when it was drawn the other way, into a rectangle of
// another size, is wholly redrawn (another screen, a resize, scrolling:
// whatever libghostty marks RenderStateDirtyFull), or hasn't been drawn
// for keepFrames frames, and when Invalidate is called; and a scope's
// links when they are no longer drawn. A row it doesn't remember is read
// whatever its flag says.
//
// Lookups have a budget per frame: see Pending.
type PaneDrawer struct {
	rows  *libghostty.RenderStateRowIterator
	cells *libghostty.RenderStateRowCells
	gbuf  []uint32
	tbuf  []byte

	layout cellLayout // where a packed cell keeps its content tag

	states  map[*libghostty.RenderState]*stateLinks
	scopes  map[string]*scopeLinks
	draw    uint64 // Draws so far
	frame   uint64 // Pending calls so far
	budget  int    // left in this frame
	pending bool   // a Draw in this frame left rows unlooked
	looked  bool   // this Draw looked links up

	// reread makes every Draw read every row and remember none, as the
	// drawer did before it kept rows: tests compare the two.
	reread bool
	// reads counts the rows Draws have read from render states (RowsRead).
	reads uint64
}

// RowsRead is how many rows Draws have read from render states so far,
// not counting rows copied from what the drawer remembers.
func (d *PaneDrawer) RowsRead() uint64 { return d.reads }

// NewPaneDrawer allocates a drawer.
func NewPaneDrawer() (*PaneDrawer, error) {
	ri, err := libghostty.NewRenderStateRowIterator()
	if err != nil {
		return nil, err
	}
	rc, err := libghostty.NewRenderStateRowCells()
	if err != nil {
		ri.Close()
		return nil, err
	}
	return &PaneDrawer{
		rows: ri, cells: rc, layout: packedCell(),
		states: map[*libghostty.RenderState]*stateLinks{}, scopes: map[string]*scopeLinks{},
		budget: linkBudget,
	}, nil
}

// Close frees the drawer.
func (d *PaneDrawer) Close() {
	d.rows.Close()
	d.cells.Close()
}

// Invalidate forgets every row the drawer remembers, so each Draw after
// it reads its rows afresh. The links of the scopes stay, so a URI keeps
// its *Link. A nil drawer does nothing.
func (d *PaneDrawer) Invalidate() {
	if d == nil {
		return
	}
	for _, st := range d.states {
		clear(st.rows)
	}
}

// Pending reports whether a Draw since the last call left rows without
// their links because the lookup budget ran out, and starts a new budget.
// The caller draws another frame when it is true.
//
// Each Draw looks up at least the first row it finds that needs it, so
// on a screen that doesn't change, Pending is true only until every row
// has its links. Pending also ends a frame: render states and scopes not
// drawn for keepFrames frames are forgotten.
func (d *PaneDrawer) Pending() bool {
	p := d.pending
	d.pending = false
	d.budget = linkBudget
	d.frame++
	for rs, st := range d.states {
		if d.frame-st.frame > keepFrames {
			delete(d.states, rs)
		}
	}
	for s, sl := range d.scopes {
		if d.frame-sl.frame > keepFrames {
			delete(d.scopes, s)
		}
	}
	return p
}

// Draw copies the viewport of rs into f at (x0, y0), clipped to w×h cells.
// Cells of the rectangle that the terminal doesn't cover are left blank. If
// focused, it returns the cursor position in frame coordinates.
//
// A cell with a hyperlink gets a Link if links has a terminal and the
// link's URI is one trex passes on: its scheme is http or https, mailto
// with no '?' and no encoded line break, or file naming a file on this host with nothing that could make it
// name another (see localFile), schemes in any case; and percent-encoding
// every byte outside 0x21 to 0x7E leaves it no longer than MaxLinkURI.
// Any other link is drawn as plain text, so a program in a pane can't
// hand the outer terminal a URI for an arbitrary scheme handler, nor a
// file URI for another host's file, which would open the local file of
// that name. The link's own parameters, its id among them, are dropped:
// cells of one scope with the same URI share a Link, whose id trex makes.
// A row whose links are not known and that the frame has no budget left
// for, once the Draw has looked a row up, is drawn without links (see
// Pending), and so is one while links.Held.
//
// A row the drawer remembers from an earlier Draw of rs (see PaneDrawer)
// is copied from what it remembers; any other is read from rs.
func (d *PaneDrawer) Draw(f *Frame, rs *libghostty.RenderState, x0, y0, w, h int, focused bool, links Links) (Cursor, error) {
	f.Fill(x0, y0, w, h, blank)
	if err := rs.RowIterator(d.rows); err != nil {
		return Cursor{}, err
	}
	d.draw++
	d.looked = false
	st, sl, err := d.begin(rs, links, w, h)
	if err != nil {
		return Cursor{}, err
	}
	y := 0
	for d.rows.Next() && y < h {
		id, err := d.rows.ID()
		if err != nil {
			return Cursor{}, err
		}
		dirty, err := d.rows.Dirty()
		if err != nil {
			return Cursor{}, err
		}
		if r := st.rows[id]; r != nil && !dirty && !d.reread {
			r.draw = d.draw
			for _, l := range r.links {
				if l != nil {
					l.used = d.draw
				}
			}
			putRow(f, x0, y0+y, r)
			y++
			continue
		}
		d.reads++
		if err := d.readRow(f, st, sl, id, x0, y0+y, w, links); err != nil {
			return Cursor{}, err
		}
		y++
	}
	d.end(st, sl)

	var cur Cursor
	if focused {
		c, err := rs.Cursor()
		if err == nil && c.ViewportHasValue && int(c.ViewportX) < w && int(c.ViewportY) < h {
			cur = Cursor{X: x0 + int(c.ViewportX), Y: y0 + int(c.ViewportY), Visible: c.Visible, Shape: shape(c.VisualStyle, c.Blinking)}
		}
	}
	return cur, nil
}

// putRow sets the cells of r, a row the drawer built, in row y of f
// from column x0, over cells Draw has blanked, as Set would one by one.
func putRow(f *Frame, x0, y int, r *knownRow) {
	if r.plain && x0 >= 0 && y >= 0 && y < f.H && x0+len(r.cells) <= f.W {
		// The cells after them, and the one before, are as Set left
		// them when Draw blanked the row, and these change neither.
		copy(f.Cells[y*f.W+x0:], r.cells)
		return
	}
	for x, c := range r.cells {
		if c.Width != 0 {
			f.Set(x0+x, y, c)
		}
	}
}

// TODO: a row is read cell by cell, about four cgo calls a cell, so
// the row the cursor is on costs its whole width at every echo; and
// libghostty marks every row dirty when the screen scrolls (whatever
// RenderStateDirtyFull covers), so a flood rereads every row each
// frame, as before rows were kept. A row-wide getter (as AppendText
// is for text) would cut both.
//
// readRow reads the current row, id, from the render state into row y
// of f from column x0, at most w cells, looking its links up if it may
// have any and the frame allows (rowCache), and remembers it in st,
// clearing its dirty flag, unless it was drawn without links it has.
func (d *PaneDrawer) readRow(f *Frame, st *stateLinks, sl *scopeLinks, id libghostty.RenderStateRowID, x0, y, w int, links Links) error {
	if err := d.rows.Cells(d.cells); err != nil {
		return err
	}
	// Only a row with a link costs more than this check.
	vy, linked, err := d.linkedRow(links)
	if err != nil {
		return err
	}
	var fresh []*Link
	if linked {
		fresh = d.rowCache(w, links.Held)
	}
	var row []Cell
	if r := st.rows[id]; r != nil && cap(r.cells) >= w {
		row = r.cells[:0] // the row's old cells are no longer drawn: reuse them
	} else {
		row = make([]Cell, 0, w)
	}
	x := 0
	for d.cells.Next() && x < w {
		c, hasLink, err := d.cell(fresh != nil)
		if err != nil {
			return err
		}
		if c.Width != 0 {
			if hasLink {
				c.Link = d.link(sl, links.Term, x, vy)
				fresh[x] = c.Link
			}
			if c.Width == 2 && x+1 >= w {
				c = Cell{Text: " ", Width: 1, Style: c.Style, Link: c.Link}
			}
			f.Set(x0+x, y, c)
		}
		row = append(row, c)
		x++
	}
	plain := true
	for i, c := range row {
		switch {
		case c.Width == 2 && (i+1 >= len(row) || row[i+1].Width != 0):
			plain = false
		case c.Width == 0 && (i == 0 || row[i-1].Width != 2):
			plain = false
		case c.Width == 0:
			row[i] = Cell{Width: 0, Style: row[i-1].Style, Link: row[i-1].Link} // as Set makes it
		}
	}
	if linked && fresh == nil || d.reread {
		// Left dirty, so a later Draw reads it again, links and all.
		delete(st.rows, id)
		return nil
	}
	st.rows[id] = &knownRow{cells: row, links: fresh, draw: d.draw, plain: plain}
	if err := d.rows.SetDirty(false); err != nil {
		delete(st.rows, id)
		return err
	}
	return nil
}

// begin returns the rows remembered of rs for a Draw into a w×h
// rectangle, and the links of links.Scope, nil if links has no terminal.
// It forgets rs's rows if they could be wrong now or could hold links
// the scope forgot: rs was drawn from another terminal, for another
// scope, with links or without when it was drawn the other way, or into
// a rectangle of another size; it was wholly redrawn (another screen,
// whose rows can have the old ones' ids); or the scope was last drawn
// from another render state, whose rows it forgets too.
func (d *PaneDrawer) begin(rs *libghostty.RenderState, links Links, w, h int) (*stateLinks, *scopeLinks, error) {
	dirty, err := rs.Dirty()
	if err != nil {
		return nil, nil, err
	}
	st := d.states[rs]
	if st == nil {
		st = &stateLinks{rows: map[libghostty.RenderStateRowID]*knownRow{}}
		d.states[rs] = st
	}
	var sl *scopeLinks
	if links.Term != nil {
		sl = d.scopes[links.Scope]
		if sl == nil {
			sl = &scopeLinks{links: map[string]*Link{}, raw: map[string]*rawLink{}}
			d.scopes[links.Scope] = sl
		}
		if sl.last != rs {
			if o := d.states[sl.last]; o != nil && o.scope == links.Scope {
				clear(o.rows)
			}
			clear(st.rows)
		}
		sl.last, sl.frame = rs, d.frame
	}
	// Another scope's rows hold its links, and rows drawn without links
	// have none. Another terminal, and a full redraw, are backstops:
	// libghostty marks every row dirty for both.
	if st.term != links.Term || st.scope != links.Scope || st.w != w || st.h != h || dirty == libghostty.RenderStateDirtyFull {
		clear(st.rows)
	}
	if dirty == libghostty.RenderStateDirtyFull {
		// Handled: from here on the row flags say what changed.
		if err := rs.SetDirty(libghostty.RenderStateDirtyPartial); err != nil {
			return nil, nil, err
		}
	}
	st.term, st.scope, st.w, st.h, st.frame = links.Term, links.Scope, w, h, d.frame
	return st, sl, nil
}

// rowCache returns, for a row that has links and that the Draw reads, a
// slice for the links of its w columns, which the Draw is to look up, if
// the terminal shows what the render state holds (not held) and the
// frame has budget left or the Draw has looked no row up yet; else nil,
// and the row is drawn without links and left dirty for a later Draw.
//
// TODO: rows that changed just before a hold began, and were not drawn
// since, show without their links until it ends (at most the client's
// hold limit). Repro: a link printed and then 2026h in one write.
func (d *PaneDrawer) rowCache(w int, held bool) []*Link {
	if held {
		return nil
	}
	if d.budget <= 0 && d.looked {
		d.pending = true
		return nil
	}
	d.looked = true
	return make([]*Link, w)
}

// end forgets the rows of st the Draw didn't draw, and if it looked links
// up, the links of sl it didn't draw.
func (d *PaneDrawer) end(st *stateLinks, sl *scopeLinks) {
	for id, r := range st.rows {
		if r.draw != d.draw {
			delete(st.rows, id)
		}
	}
	if !d.looked || sl == nil {
		return
	}
	for k, r := range sl.raw {
		if r.draw != d.draw {
			delete(sl.raw, k)
		}
	}
	for k, l := range sl.links {
		if l.used != d.draw {
			delete(sl.links, k)
		}
	}
}

// linkedRow reports whether the current row may have links to look up,
// and if so its row in the viewport.
func (d *PaneDrawer) linkedRow(links Links) (vy int32, linked bool, err error) {
	if links.Term == nil {
		return 0, false, nil
	}
	row, err := d.rows.Raw()
	if err != nil {
		return 0, false, err
	}
	if linked, err = row.Hyperlink(); err != nil || !linked {
		return 0, false, err
	}
	if vy, err = d.rows.ViewportY(); err != nil {
		return 0, false, err
	}
	return vy, vy >= 0, nil
}

// link looks up the Link of the cell in column x of row vy of the
// viewport of term, and returns it, or nil if the cell has none or trex
// doesn't pass it on. A render state's rows are the viewport's as it was
// at the update, so the cell is the one drawn as long as the viewport
// hasn't changed since.
func (d *PaneDrawer) link(sl *scopeLinks, term *libghostty.Terminal, x int, vy int32) *Link {
	d.budget -= lookupCost
	ref, err := term.GridRef(libghostty.Point{Tag: libghostty.PointTagViewport, X: uint16(x), Y: uint32(vy)})
	if err != nil {
		return nil
	}
	uri, err := ref.HyperlinkURI()
	d.budget -= len(uri)
	if err != nil || uri == "" {
		return nil
	}
	if r, ok := sl.raw[uri]; ok {
		r.draw = d.draw
		if r.link != nil {
			r.link.used = d.draw
		}
		return r.link
	}
	if len(uri) > MaxLinkURI {
		return nil // encoding never shortens it; not remembered, so no long key is kept
	}
	var l *Link
	if enc, ok := linkURI(uri); ok {
		if l = sl.links[enc]; l == nil {
			l = &Link{id: "trex" + strconv.FormatUint(linkSeq.Add(1), 36), uri: enc}
			sl.links[enc] = l
		}
		l.used = d.draw
	}
	sl.raw[uri] = &rawLink{link: l, draw: d.draw}
	return l
}

// hostname is the local host's name, read once; "" if it can't be read.
// A variable for tests.
var hostname = sync.OnceValue(func() string {
	h, err := os.Hostname()
	if err != nil {
		return ""
	}
	return h
})

// linkURI returns uri with every byte outside 0x21 to 0x7E
// percent-encoded, and whether trex passes it on: it is not empty, it is
// no longer than MaxLinkURI, and allowedURI accepts it. What is left
// can't end or confuse the OSC 8 sequence it goes in: BEL, ESC, the C1
// ST and every other control byte are encoded, and the URI is the
// sequence's last field, which the OSC 8 spec lets hold ';' and ':'.
func linkURI(uri string) (string, bool) {
	n := len(uri)
	for i := 0; i < len(uri); i++ {
		if c := uri[i]; c < 0x21 || c > 0x7e {
			n += 2
		}
	}
	if n == 0 || n > MaxLinkURI {
		return "", false
	}
	enc := uri
	if n != len(uri) {
		const hex = "0123456789ABCDEF"
		b := make([]byte, 0, n)
		for i := 0; i < len(uri); i++ {
			if c := uri[i]; c < 0x21 || c > 0x7e {
				b = append(b, '%', hex[c>>4], hex[c&0xf])
			} else {
				b = append(b, c)
			}
		}
		enc = string(b)
	}
	if !allowedURI(enc) {
		return "", false
	}
	return enc, true
}

// allowedURI reports whether trex passes on the percent-encoded URI u:
// its scheme, compared as ASCII without case, is http or https; or
// mailto, with no '?' (so no headers or body for the mail program to
// fill in) and no encoded line break (%0A, %0D, in either case); or file
// with a local host (see localFile). Anything else, ftp included, is
// drawn as plain text.
func allowedURI(u string) bool {
	scheme, rest, ok := strings.Cut(u, ":")
	if !ok {
		return false
	}
	switch {
	case asciiFold(scheme, "http"), asciiFold(scheme, "https"):
		return true
	case asciiFold(scheme, "mailto"):
		low := strings.ToLower(rest)
		return !strings.Contains(rest, "?") && !strings.Contains(low, "%0a") && !strings.Contains(low, "%0d")
	case asciiFold(scheme, "file"):
		return localFile(rest, hostname())
	}
	return false
}

// localFile reports whether rest, a percent-encoded file URI after
// "file:", names a file on this host, whose name is local: it is "/path"
// with no authority, or "//host/path" where host is empty, "localhost",
// local, or local's first label ("host" for "host.example.com"),
// compared as ASCII without case; never a longer name whose first label
// is local ("host.evil.example" for "host"). The host must be letters, digits, '-' and '.' between non-empty
// labels, so a port, user info, an IPv6 literal or a percent-encoded byte
// makes the URI plain text, as does a path that is empty. Nothing is
// resolved.
//
// A URI that some file handler could read as naming another machine's
// file is plain text, never mended: one with a backslash anywhere (a
// backslash is printable, so encoding leaves it as it is), or whose path
// (up to any '?' or '#') holds "//" or an encoded '/' or '\' (%2F, %5C,
// in either case), as in file:////other/share or file:///%5C%5Cother/share.
func localFile(rest, local string) bool {
	if strings.IndexByte(rest, '\\') >= 0 {
		return false
	}
	auth, ok := strings.CutPrefix(rest, "//")
	if !ok {
		return strings.HasPrefix(rest, "/") && safePath(rest)
	}
	host, path, ok := strings.Cut(auth, "/")
	if !ok || !safePath("/"+path) {
		return false // no path, or one that may name another host
	}
	if host == "" {
		return true
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '-') {
				return false
			}
		}
	}
	if asciiFold(host, "localhost") {
		return true
	}
	if local == "" {
		return false
	}
	first, _, _ := strings.Cut(local, ".")
	return asciiFold(host, local) || asciiFold(host, first)
}

// safePath reports whether the path of a file URI, from its first '/'
// to any '?' or '#', holds no "//" and no %2F or %5C in either case.
func safePath(p string) bool {
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	if strings.Contains(p, "//") {
		return false
	}
	for i := 0; i+2 < len(p); i++ {
		if p[i] == '%' && (p[i+1] == '2' && (p[i+2] == 'f' || p[i+2] == 'F') || p[i+1] == '5' && (p[i+2] == 'c' || p[i+2] == 'C')) {
			return false
		}
	}
	return true
}

// asciiFold reports whether s and t are equal with ASCII letters
// compared without case; any other byte must be equal.
func asciiFold(s, t string) bool {
	if len(s) != len(t) {
		return false
	}
	for i := 0; i < len(s); i++ {
		a, b := s[i], t[i]
		if 'A' <= a && a <= 'Z' {
			a += 'a' - 'A'
		}
		if 'A' <= b && b <= 'Z' {
			b += 'a' - 'A'
		}
		if a != b {
			return false
		}
	}
	return true
}

// cell returns the current cell, and if the row is linked, whether the
// cell has a hyperlink. A cell holding a background colour alone (see
// emptyBg) is a blank of that background.
func (d *PaneDrawer) cell(linked bool) (c Cell, hasLink bool, err error) {
	raw, err := d.cells.Raw()
	if err != nil {
		return Cell{}, false, err
	}
	wide, err := raw.Wide()
	if err != nil {
		return Cell{}, false, err
	}
	c = Cell{Width: 1}
	switch wide {
	case libghostty.CellWideWide:
		c.Width = 2
	case libghostty.CellWideSpacerTail:
		return Cell{Width: 0}, false, nil
	case libghostty.CellWideSpacerHead:
		c.Text = " "
	}
	if linked {
		if hasLink, err = raw.HasHyperlink(); err != nil {
			return Cell{}, false, err
		}
	}

	// The text is the cell's as the terminal holds it, with whatever a
	// snapshot from the server put there, control code points included:
	// Draw filters what it writes (appendCellText), not this.
	d.gbuf, err = d.cells.GraphemesInto(d.gbuf[:0])
	if err != nil {
		return Cell{}, false, err
	}
	if len(d.gbuf) == 0 {
		c.Text = " "
		// No text: the content tag says whether the cell holds a
		// background colour alone. Only a cell without text pays
		// for reading it.
		bg, styled, err := emptyBg(raw, &d.layout)
		if err != nil {
			return Cell{}, false, err
		}
		if !styled {
			c.Style.Bg = bg
			return c, hasLink, nil
		}
	} else if c.Text == "" {
		d.tbuf = d.tbuf[:0]
		for _, cp := range d.gbuf {
			d.tbuf = append(d.tbuf, string(rune(cp))...)
		}
		c.Text = string(d.tbuf)
	}

	st, err := d.cells.Style()
	if err != nil {
		return Cell{}, false, err
	}
	if st != nil && !st.IsDefault() {
		c.Style = convertStyle(st)
	}
	return c, hasLink, nil
}

// emptyBg reads the content tag of raw, a cell without text, and
// returns the background of a cell that holds a background colour alone,
// or styled true for a cell to take its style from the terminal's style
// table as any other.
//
// Erasing, inserting, deleting and scrolling with a background colour
// set (background colour erase) leave such cells: libghostty stores the
// colour in the cell, with no style, hyperlink or other attribute (see
// Screen.blankCell), so the cell is drawn as a blank of that background
// alone. A palette colour stays an index, as convertColor keeps it.
//
// The tag and colour are decoded with l from the packed cell Raw
// already copied out (see cellLayout), so an empty cell costs no cgo
// call or allocation more than before; the getters are the fallback.
func emptyBg(raw *libghostty.Cell, l *cellLayout) (bg Color, styled bool, err error) {
	v := raw.PackedValue()
	var tag libghostty.CellContentTag
	if l.ok {
		tag = libghostty.CellContentTag(l.tag.get(v))
	} else if tag, err = raw.ContentTag(); err != nil {
		return Color{}, false, err
	}
	switch tag {
	case libghostty.CellContentCodepoint, libghostty.CellContentCodepointGrapheme:
		return Color{}, true, nil
	case libghostty.CellContentBgColorPalette:
		if l.ok {
			return Color{Kind: ColorPalette, V: uint32(l.index.get(v))}, false, nil
		}
		p, err := raw.ColorPalette()
		if err != nil {
			return Color{}, false, err
		}
		return Color{Kind: ColorPalette, V: uint32(p)}, false, nil
	case libghostty.CellContentBgColorRGB:
		if l.ok {
			return Color{Kind: ColorRGB, V: uint32(l.red.get(v)<<16 | l.grn.get(v)<<8 | l.blu.get(v))}, false, nil
		}
		rgb, err := raw.ColorRGB()
		if err != nil {
			return Color{}, false, err
		}
		return Color{Kind: ColorRGB, V: uint32(rgb.R)<<16 | uint32(rgb.G)<<8 | uint32(rgb.B)}, false, nil
	default:
		// A tag this code doesn't know, from a newer libghostty:
		// the cell has no text, so it is drawn as a plain blank.
		// TestContentTags fails until the tag is handled here.
		return Color{}, false, nil
	}
}

func convertStyle(st *libghostty.Style) Style {
	var s Style
	s.Fg = convertColor(st.FgColor())
	s.Bg = convertColor(st.BgColor())
	flags := []struct {
		on bool
		a  Attr
	}{
		{st.Bold(), AttrBold}, {st.Faint(), AttrFaint}, {st.Italic(), AttrItalic},
		{st.Underline() != libghostty.UnderlineNone, AttrUnderline},
		{st.Blink(), AttrBlink}, {st.Inverse(), AttrInverse}, {st.Invisible(), AttrInvisible},
		{st.Strikethrough(), AttrStrike}, {st.Overline(), AttrOverline},
	}
	for _, fl := range flags {
		if fl.on {
			s.Attrs |= fl.a
		}
	}
	return s
}

func convertColor(c libghostty.StyleColor) Color {
	switch c.Tag {
	case libghostty.StyleColorPalette:
		return Color{Kind: ColorPalette, V: uint32(c.Palette)}
	case libghostty.StyleColorRGB:
		return Color{Kind: ColorRGB, V: uint32(c.RGB.R)<<16 | uint32(c.RGB.G)<<8 | uint32(c.RGB.B)}
	}
	return Color{}
}

// shape is the DECSCUSR shape for a pane's cursor style and blink. A
// hollow block, which no DECSCUSR selects, is the pane's default style
// (package pane makes it so, from a snapshot or after DECSCUSR 0): its
// program set no shape, and the outer terminal shows its own (0).
func shape(s libghostty.CursorStyle, blink bool) CursorShape {
	var n CursorShape
	switch s {
	case libghostty.CursorStyleBlockHollow:
		return 0
	case libghostty.CursorStyleUnderline:
		n = 3
	case libghostty.CursorStyleBar:
		n = 5
	default:
		n = 1
	}
	if !blink {
		n++
	}
	return n
}
