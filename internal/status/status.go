// Package status draws trex's status line from a plain model, like tmux's
// status.c with its default format: the session, the window list, and a
// message or indicator on the right.
package status

import (
	"strconv"
	"strings"

	"github.com/RESPRiT/trex/internal/render"
)

var (
	styleStatus = render.Style{Fg: render.Color{Kind: render.ColorPalette, V: 0}, Bg: render.Color{Kind: render.ColorPalette, V: 2}}
	styleActive = render.Style{Fg: render.Color{Kind: render.ColorPalette, V: 0}, Bg: render.Color{Kind: render.ColorPalette, V: 2}, Attrs: render.AttrBold}
	styleRight  = render.Style{Fg: render.Color{Kind: render.ColorPalette, V: 0}, Bg: render.Color{Kind: render.ColorPalette, V: 3}}
)

// Window is one entry in the window list. Its index is its position.
type Window struct {
	Label  string
	Active bool
}

// Model is what the status line shows.
type Model struct {
	Session string
	Windows []Window
	// Message, if set, is shown on the right; otherwise Indicators are,
	// in order and space-separated, such as the prefix key while it is
	// pending.
	Message    string
	Indicators []string
}

// Draw draws m across row y of f. The right-hand text never covers the
// window list; when they collide it is cut off at the frame's edge.
func Draw(f *render.Frame, y int, m Model) {
	f.Fill(0, y, f.W, 1, render.Cell{Text: " ", Width: 1, Style: styleStatus})
	x := f.Text(0, y, "["+m.Session+"] ", styleStatus)
	for i, w := range m.Windows {
		s := strconv.Itoa(i) + ":" + w.Label
		st := styleStatus
		if w.Active {
			s += "*"
			st = styleActive
		}
		x = f.Text(x, y, s+" ", st)
	}
	right := m.Message
	if right == "" {
		right = strings.Join(m.Indicators, " ")
	}
	if right != "" {
		right = " " + right + " "
		f.Text(max(f.W-len([]rune(right)), x), y, right, styleRight)
	}
}
