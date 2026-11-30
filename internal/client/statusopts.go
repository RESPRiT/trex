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
// trex doesn't take with skip (a config file's skip line, else the log),
// fromFile when a config file set it.
func (c *Client) statusOptionChanged(name string, skip func(string), fromFile bool) {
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
		// A status-style with a format is judged when drawn
		// (liveStatusStyle), not now: what it reads may be set by a
		// later line (set -g @c colour114). The next frame reports it
		// again if it can't be taken: set from the prompt or a key, as a
		// message too, as a value without a format is now.
		//
		// TODO: from a config file that report is a show-messages line
		// without the file:N: prefix, and not in the load's skipped count;
		// a source-file setting the same value again is no change, so a
		// still-bad value isn't reported again.
		formatted := strings.Contains(c.opt.String("status-style"), "#{")
		if name == "status-style" && formatted {
			c.statusSkip, c.statusFlash = "", !fromFile
		}
		c.statusStyle = c.resolveStatusStyle(name == "status-style", func(opt, msg string) bool {
			if opt != name || opt == "status-style" && formatted {
				return false // only what this change set
			}
			skip(msg)
			return true
		})
	}
}

// liveStatusStyle is the status line's style for a frame. A status-style
// with a format is expanded again for each, as tmux draws it, so that
// what it depends on (a user option, the focused pane's mode) takes
// effect without setting it again; what trex can't take of the result
// is reported once (a skip line in show-messages and the log), until
// the result changes.
func (c *Client) liveStatusStyle() *render.Style {
	if v := c.opt.String("status-style"); c.opt.IsSet("status-style") && strings.Contains(v, "#{") {
		st := c.resolveStatusStyle(false, func(opt, msg string) bool {
			if opt != "status-style" {
				return false
			}
			// TODO: a result alternating between two values trex can't
			// take adds a line at each flip, and between a good and a bad
			// one a line (and a log line) at each change to the bad.
			c.addConfigMessages([]confMsg{{text: msg, skip: true}})
			if c.statusFlash {
				c.flash(msg)
			}
			return true
		})
		if st == nil || c.statusStyle == nil || *st != *c.statusStyle {
			c.statusStyle = st
		}
	}
	return c.statusStyle
}

// resolveStatusStyle is the row's style from status-style, status-bg and
// status-fg, nil while none of them is set (status's default look). As
// tmux 3.8 draws them (measured): status-bg and status-fg, unless default,
// replace status-style's background and foreground, whichever was set
// last; status-style alone is the whole style, a colour it doesn't name
// being the terminal's default.
//
// status-style's formats are expanded first (expandStyle), as tmux does
// for a value with #{ in it, for the focused pane. A value trex can't
// take whole (a format it can't expand, a colour it can't draw, a
// keyword it doesn't have) isn't applied at all: status-style keeps the
// last value it took (statusGood), or its default, and skip is told
// once, unless forced (the option was just set), until what it can't
// take changes. A status-bg or status-fg trex can't draw is its own
// value not applied.
//
// skip is told, by option, what trex doesn't take, and says whether it
// passed it on: status-style's message counts as told (statusSkip) only
// then.
func (c *Client) resolveStatusStyle(force bool, skip func(opt, msg string) bool) *render.Style {
	bg, fg := c.opt.String("status-bg"), c.opt.String("status-fg")
	if !c.opt.IsSet("status-style") {
		c.statusGood, c.statusSkip = nil, ""
		if bg == "default" && fg == "default" {
			return nil
		}
	}
	st := statusDefault
	if c.opt.IsSet("status-style") {
		raw := c.opt.String("status-style")
		parsed, err := c.evalStyle(raw, c.focusedBlock())
		if err == nil {
			st, c.statusGood, c.statusSkip = parsed, &parsed, ""
		} else {
			if c.statusGood != nil {
				st = *c.statusGood
			}
			msg := "status-style not applied: " + err.Error()
			if (force || msg != c.statusSkip) && skip("status-style", msg) {
				c.statusSkip = msg
			}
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

// statusDefault is status-style's default, bg=themegreen,fg=themeblack.
var statusDefault = render.Style{Fg: render.Color{Kind: render.ColorPalette, V: 0}, Bg: render.Color{Kind: render.ColorPalette, V: 2}}

// focusedBlock is the focused pane of trex's window, "" for none.
func (c *Client) focusedBlock() string {
	if c.sessionState == nil {
		return ""
	}
	if w := c.activeWindow(); w != nil {
		return w.FocusedBlockID
	}
	return ""
}

// evalStyle is a style option's value v as trex draws it, its formats
// expanded for block (expandStyle): an error, naming what, for a value
// trex can't take whole.
func (c *Client) evalStyle(v, block string) (render.Style, error) {
	ex, err := c.expandStyle(v, block)
	if err != nil {
		return render.Style{}, err
	}
	st, ignored := parseStyle(ex)
	if len(ignored) > 0 {
		if ex != v {
			return render.Style{}, unsupportedf("trex can't take %s (expanded: %s)", strings.Join(ignored, ", "), ex)
		}
		return render.Style{}, unsupportedf("trex can't take %s", strings.Join(ignored, ", "))
	}
	return st, nil
}

// expandStyle expands the formats in a style option's value v for block,
// as tmux does for a value with #{ in it, and only then (measured: bg=#D70000
// stays a colour, while with a format beside it #D is the pane's id):
// condFormat's formats, an unterminated one being an error. A #(...) is
// an error too, said as such: trex runs no shell (and tmux refuses a
// style with one and no format, measured).
func (c *Client) expandStyle(v, block string) (string, error) {
	if !strings.Contains(v, "#{") && !strings.Contains(v, "#(") {
		return v, nil
	}
	p := &condParser{c: c, block: block, s: v}
	out, err := p.text(0, "")
	if err != nil {
		return "", err
	}
	if p.unterminated {
		return "", unsupportedf("unterminated format")
	}
	return out, nil
}

// parseStyle reads a tmux style: fg=, bg= and attributes, separated by
// commas or spaces, with "default" for the terminal's colours. What it
// doesn't take (a format, align, range, list, fill, colour names other
// than tmux's eight) is returned in ignored.
func parseStyle(s string) (st render.Style, ignored []string) {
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
