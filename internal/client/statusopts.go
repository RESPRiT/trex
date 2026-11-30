package client

import (
	"log"
	"strconv"
	"strings"

	"github.com/RESPRiT/trex/internal/layout"
	"github.com/RESPRiT/trex/internal/render"
	"github.com/RESPRiT/trex/internal/rex"
)

// The status line's options (#26, step D): status on or off,
// status-position top or bottom, and the row's colours from status-style,
// status-bg and status-fg. The rest of tmux's status options (formats,
// window-status-*, justify) are kept with no effect.
//
// With status off the panes get the row, and nothing shows there but a
// message or the command prompt, which take the row the status line
// would have (barRow), drawn over the panes for as long as they show, as
// tmux 3.8 does (measured); the pending prefix doesn't show.

// statusOn reports whether the status line shows (status: 2 to 5 count as
// on, trex drawing one line).
func (c *Client) statusOn() bool { return c.opt.String("status") != "off" }

// statusTop reports whether the status line is at the top
// (status-position).
func (c *Client) statusTop() bool { return c.opt.String("status-position") == "top" }

// barRow is the row of the status line, or with status off the row it
// would have, which a message or the prompt takes; -1 for no rows.
func (c *Client) barRow() int {
	switch {
	case c.h <= 0:
		return -1
	case c.statusTop():
		return 0
	}
	return c.h - 1
}

// statusRow is the row the status line is drawn on, -1 with status off.
func (c *Client) statusRow() int {
	if !c.statusOn() {
		return -1
	}
	return c.barRow()
}

// paneArea is the screen but the status line's row: where the panes, help
// and the viewer go.
func (c *Client) paneArea() layout.Rect {
	switch {
	case !c.statusOn():
		return layout.Rect{W: c.w, H: c.h}
	case c.statusTop():
		return layout.Rect{Y: 1, W: c.w, H: max(c.h-1, 0)}
	}
	return layout.Rect{W: c.w, H: max(c.h-1, 0)}
}

// windowArea is where win is laid out: the pane area (paneArea), or,
// while another client sizes trex's window smaller (layout.Within), the
// cells of the pane area that window takes, at its top-left. A window
// other than trex's own is taken to fill the pane area.
func (c *Client) windowArea(win *rex.Window) layout.Rect {
	if c.lay != nil && win != nil && c.layWin == win.WindowID && c.lay.Outside() {
		return c.lay.Area
	}
	return c.paneArea()
}

// commandArea is where x's command measures win in cells: the window as
// laid out (windowArea), unless the command takes the panes (takes),
// which gives the window trex's size before the counts apply: then the
// pane area, as tmux has resized the window to its latest client when
// the command runs.
func (x *Ctx) commandArea(win *rex.Window) layout.Rect {
	if x.takes() {
		return x.c.paneArea()
	}
	return x.c.windowArea(win)
}

// takes reports whether x's command, once done, takes the panes shown: it
// is use (a key's or the prompt's, goView) under a window-size whose use
// takes (claimMode), on a live connection.
func (x *Ctx) takes() bool {
	return x.Src.isUse() && x.c.online() && claimMode(claimUse, x.c.opt.String("window-size")) == "take"
}

// statusOptionChanged applies a status option's new value, reporting what
// trex doesn't take with skip (a config file's skip line, else the log).
func (c *Client) statusOptionChanged(name string, skip func(string)) {
	switch name {
	case "status":
		if v := c.opt.String("status"); v != "on" && v != "off" {
			// TODO: tmux's 2 to 5 lines (status-format's other lines);
			// trex draws one.
			skip("status " + v + ": trex shows one status line")
		}
		fallthrough
	case "status-position":
		if c.sessionState != nil {
			c.applyView() // the panes get or give up the row
		}
		// TODO: help scrolled to its end stays one line off after status
		// is toggled (its top isn't clamped to the new rows until the
		// next scroll).
	case "status-style", "status-bg", "status-fg":
		c.statusStyle = c.resolveStatusStyle(func(opt, msg string) {
			if opt == name { // only what this change set
				skip(msg)
			}
		})
	}
}

// resolveStatusStyle is the row's style from status-style, status-bg and
// status-fg, nil while none of them is set (status's default look). As
// tmux 3.8 draws them (measured): status-bg and status-fg, unless default,
// replace status-style's background and foreground, whichever was set
// last; status-style alone is the whole style, a colour it doesn't name
// being the terminal's default.
//
// skip is told, by option, what trex doesn't take.
func (c *Client) resolveStatusStyle(skip func(opt, msg string)) *render.Style {
	bg, fg := c.opt.String("status-bg"), c.opt.String("status-fg")
	if !c.opt.IsSet("status-style") && bg == "default" && fg == "default" {
		return nil
	}
	st := render.Style{Fg: render.Color{Kind: render.ColorPalette, V: 0}, Bg: render.Color{Kind: render.ColorPalette, V: 2}}
	if c.opt.IsSet("status-style") {
		var ignored []string
		st, ignored = parseStyle(c.opt.String("status-style"))
		for _, s := range ignored {
			skip("status-style", "status-style: trex ignores "+s)
		}
	}
	for _, o := range []struct {
		name, v string
		to      *render.Color
	}{{"status-bg", bg, &st.Bg}, {"status-fg", fg, &st.Fg}} {
		if o.v == "default" {
			continue
		}
		if col, ok := parseColour(o.v); ok {
			*o.to = col
		} else {
			skip(o.name, o.name+": trex ignores "+o.v)
		}
	}
	return &st
}

// parseStyle reads a tmux style: fg=, bg= and attributes, separated by
// commas or spaces, with "default" for the terminal's colours. What it
// doesn't take (formats, align, range, list, fill, colour names other
// than tmux's eight) is returned in ignored.
func parseStyle(s string) (st render.Style, ignored []string) {
	// A format (#{...}, nested) is one thing ignored, its commas included.
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '#' || i+1 >= len(s) || s[i+1] != '{' {
			b.WriteByte(s[i])
			continue
		}
		depth, j := 0, i
		for ; j < len(s); j++ {
			if s[j] == '{' {
				depth++
			} else if s[j] == '}' {
				if depth--; depth == 0 {
					break
				}
			}
		}
		ignored = append(ignored, s[i:min(j+1, len(s))])
		b.WriteByte(',')
		i = j
	}
	s = b.String()
	for _, tok := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' }) {
		k, v, isKV := strings.Cut(tok, "=")
		switch {
		case isKV && (k == "fg" || k == "bg"):
			col, ok := parseColour(v)
			switch {
			case !ok:
				ignored = append(ignored, tok)
			case k == "fg":
				st.Fg = col
			default:
				st.Bg = col
			}
		case !isKV && tok == "default":
			st.Fg, st.Bg = render.Color{}, render.Color{}
		case !isKV && tok == "none":
			st.Attrs = 0
		case !isKV && styleAttrs[tok] != 0:
			st.Attrs |= styleAttrs[tok]
		case !isKV && strings.HasPrefix(tok, "no") && styleAttrs[tok[2:]] != 0:
			st.Attrs &^= styleAttrs[tok[2:]]
		default:
			ignored = append(ignored, tok)
		}
	}
	return st, ignored
}

// styleAttrs are the attributes a style may name, as tmux spells them.
var styleAttrs = map[string]render.Attr{
	"bright": render.AttrBold, "bold": render.AttrBold, "dim": render.AttrFaint,
	"italics": render.AttrItalic, "underscore": render.AttrUnderline, "blink": render.AttrBlink,
	"reverse": render.AttrInverse, "hidden": render.AttrInvisible, "strikethrough": render.AttrStrike,
	"overline": render.AttrOverline,
}

// basicColours are tmux's eight colour names, in palette order.
var basicColours = []string{"black", "red", "green", "yellow", "blue", "magenta", "cyan", "white"}

// parseColour reads a colour as tmux's styles name them: default (and
// terminal), the eight names and their bright and theme variants
// (themegreen is green), colour0 to colour255, or #rrggbb. Other names
// (X11's) trex can't draw: ok is false.
func parseColour(s string) (render.Color, bool) {
	s = strings.ToLower(s)
	switch {
	case s == "default" || s == "terminal":
		return render.Color{}, true
	case strings.HasPrefix(s, "colour") || strings.HasPrefix(s, "color"):
		n, err := strconv.Atoi(strings.TrimPrefix(strings.TrimPrefix(s, "colour"), "color"))
		if err != nil || n < 0 || n > 255 {
			return render.Color{}, false
		}
		return render.Color{Kind: render.ColorPalette, V: uint32(n)}, true
	case len(s) == 7 && s[0] == '#':
		v, err := strconv.ParseUint(s[1:], 16, 32)
		if err != nil {
			return render.Color{}, false
		}
		return render.Color{Kind: render.ColorRGB, V: uint32(v)}, true
	}
	base, bright := strings.TrimPrefix(s, "theme"), uint32(0)
	if b, ok := strings.CutPrefix(base, "bright"); ok {
		base, bright = b, 8
	}
	for i, n := range basicColours {
		if base == n {
			return render.Color{Kind: render.ColorPalette, V: uint32(i) + bright}, true
		}
	}
	return render.Color{}, false
}

// logSkip is a skip reporter for a change not from a config file: the log.
func logSkip(msg string) { log.Printf("set-option: %s", msg) }
