package client

import (
	"math"

	"github.com/RESPRiT/trex/internal/lineedit"
	"github.com/RESPRiT/trex/internal/render"
)

// What the full-screen list overlays share: help and its viewer
// (help.go), and the pick list of a Rex Lua prompt (luaprompt.go). Each
// covers every row but the status line and moves through its lines with
// a pager's keys.

// listWheel is how many lines a turn of the wheel moves a list, as tmux's
// copy mode scrolls.
const listWheel = 5

// listRows is how many rows a list overlay covers: all but the status
// line (all with status off), or the one row of a one-row terminal;
// listY0 is the first.
func (c *Client) listRows() int {
	if a := c.paneArea(); a.H > 0 {
		return a.H
	}
	return max(c.h, 0)
}

func (c *Client) listY0() int {
	if a := c.paneArea(); a.H > 0 {
		return a.Y
	}
	return 0
}

// listTop and listBottom are steps of pagerStep that go to the first and
// the last line, whatever the list's length (callers clamp).
const (
	listTop    = math.MinInt32
	listBottom = math.MaxInt32
)

// pagerStep is how many lines a pager key moves a list that shows page
// rows: j, k, Up, Down, C-n, C-p, C-e and C-y a line; Space, C-f, NPage,
// C-b and PPage a page; C-d and C-u half a page; g or Home to the top,
// G or End to the bottom (listTop, listBottom). ok is false for any other
// key.
func pagerStep(name string, page int) (n int, ok bool) {
	page = max(page, 1)
	switch name {
	case "j", "Down", "C-n", "C-e":
		return 1, true
	case "k", "Up", "C-p", "C-y":
		return -1, true
	case "Space", "C-f", "NPage":
		return page, true
	case "C-b", "PPage":
		return -page, true
	case "C-d":
		return max(page/2, 1), true
	case "C-u":
		return -max(page/2, 1), true
	case "g", "Home":
		return listTop, true
	case "G", "End":
		return listBottom, true
	}
	return 0, false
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
