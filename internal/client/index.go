package client

// Window and pane numbers. Rex has no window numbers of its own: trex
// numbers windows densely by their position in the view, from
// base-index, and panes by their place in paneOrder, from
// pane-base-index. Everything that shows a number (the status line, the
// title and #I, #P) or reads one (targets: select-window -t N, :=N,
// .N; prefix 0 to 9 through select-window -t :=N) converts through
// numbering, so changing either option renumbers at once.

// numbering converts a position (from 0) to the number shown, and back.
type numbering struct{ base int }

// shown is the number for position pos.
func (n numbering) shown(pos int) int { return n.base + pos }

// pos is the position numbered shown, ok if one of count positions has
// it.
func (n numbering) pos(shown, count int) (int, bool) {
	p := shown - n.base
	return p, shown >= n.base && p < count
}

// windowNumbers is how windows are numbered (base-index).
func (c *Client) windowNumbers() numbering {
	return numbering{base: int(c.opt.Number("base-index"))}
}

// paneNumbers is how panes are numbered (pane-base-index).
func (c *Client) paneNumbers() numbering {
	return numbering{base: int(c.opt.Number("pane-base-index"))}
}
