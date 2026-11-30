package client

import (
	"log"
	"strconv"
	"strings"
	"time"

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
		if name == "status-style" {
			c.setStyleOpt(&c.statusOpt, skip, fromFile)
		}
		c.statusStyle = c.statusColours(func(opt, msg string) {
			if opt == name {
				skip(msg) // only what this change set
			}
		})
	}
}

// liveStatusStyle is the status line's style for a frame: status-style
// as liveStyleOpt has it, with status-bg and status-fg over it.
func (c *Client) liveStatusStyle() *render.Style {
	if tr := c.tr; tr != nil {
		defer func(t0 time.Time) { tr.styleNs += time.Since(t0) }(time.Now())
	}
	if c.liveStyleOpt(&c.statusOpt) {
		if st := c.statusColours(nil); st == nil || c.statusStyle == nil || *st != *c.statusStyle {
			c.statusStyle = st
		}
	}
	return c.statusStyle
}

// statusColours is the row's style from status-style (statusOpt, as last
// resolved), status-bg and status-fg, nil while none of them is set
// (status's default look). As tmux 3.8 draws them (measured): status-bg
// and status-fg, unless default, replace status-style's background and
// foreground, whichever was set last; status-style alone is the whole
// style, a colour it doesn't name being the terminal's default, and one
// trex can't take (styleOpt) leaves status's default. A status-bg or
// status-fg trex can't draw is its own value not applied, told to skip
// (by option) unless skip is nil.
func (c *Client) statusColours(skip func(opt, msg string)) *render.Style {
	bg, fg := c.opt.String("status-bg"), c.opt.String("status-fg")
	if !c.opt.IsSet("status-style") && bg == "default" && fg == "default" {
		return nil
	}
	st := c.statusOpt.or(statusDefault)
	for _, o := range []struct {
		name, v string
		to      *render.Color
	}{{"status-bg", bg, &st.Bg}, {"status-fg", fg, &st.Fg}} {
		if o.v == "default" {
			continue
		}
		if col, ok := parseColour(o.v); ok {
			*o.to = col
		} else if skip != nil {
			skip(o.name, o.name+": trex ignores "+o.v)
		}
	}
	return &st
}

// styleOpt is what trex keeps of a style option it draws with
// (status-style, pane-border-style, pane-active-border-style), whose
// value may hold formats.
//
// A value with a format is expanded again for each frame (liveStyleOpt),
// as tmux draws it, so that what it depends on (a user option, the
// focused pane's mode) takes effect without setting it again. A value
// trex can't take whole (a format it can't expand, a colour it can't
// draw, a keyword it doesn't have) isn't applied at all: the option
// keeps the last value it took until it is unset (good), or the
// caller's default, and says so once until what it can't take changes.
type styleOpt struct {
	name string
	// cur is the style drawn: the value as last resolved, or good while
	// that can't be taken; nil for the caller's default.
	cur  *render.Style
	good *render.Style
	// told is the report last given of a value trex can't take, so a
	// frame reports a change once.
	told string
	// flash says a formatted value was last set from the prompt or a
	// key, not a config file: a frame's report of it is flashed too.
	flash bool
}

// or is o's style as drawn, d while o has none.
func (o *styleOpt) or(d render.Style) render.Style {
	if o.cur != nil {
		return *o.cur
	}
	return d
}

// formatted reports whether o is set to a value with a format, which is
// judged when drawn.
func (c *Client) formatted(o *styleOpt) bool {
	return c.opt.IsSet(o.name) && strings.Contains(c.opt.String(o.name), "#{")
}

// setStyleOpt applies o's new value, reporting what trex can't take with
// skip (a config file's skip line, else a message), fromFile when a
// config file set it. A value with a format is judged when drawn
// (liveStyleOpt), not now: what it reads may be set by a later line (set
// -g @c colour114); it is resolved now, unreported, so that a client
// has its style before a frame.
//
// TODO: from a config file a formatted value's report is a
// show-messages line without the file:N: prefix, and not in the load's
// skipped count; a source-file setting the same value again is no
// change, so a still-bad value isn't reported again.
func (c *Client) setStyleOpt(o *styleOpt, skip func(string), fromFile bool) {
	formatted := c.formatted(o)
	if formatted {
		o.told, o.flash = "", !fromFile
	}
	c.resolveStyleOpt(o, true, func(msg string) bool {
		if formatted {
			return false
		}
		skip(msg)
		return true
	})
}

// liveStyleOpt resolves o again for a frame if its value has a format,
// reporting what trex can't take of the result once (a skip line in
// show-messages and the log, and a message if it was set from the
// prompt or a key), until the result changes. It reports whether it
// resolved o.
func (c *Client) liveStyleOpt(o *styleOpt) bool {
	if !c.formatted(o) {
		return false
	}
	c.resolveStyleOpt(o, false, func(msg string) bool {
		// TODO: a result alternating between two values trex can't
		// take adds a line at each flip, and between a good and a bad
		// one a line (and a log line) at each change to the bad.
		c.addConfigMessages([]confMsg{{text: msg, skip: true}})
		if o.flash {
			c.flash(msg)
		}
		return true
	})
	return true
}

// resolveStyleOpt sets o.cur from o's value, its formats expanded for the
// focused pane (evalStyle). A value trex can't take leaves o.cur at
// good, and skip is told why, unless forced (the option was just set)
// only if that changed since it was last told; skip says whether it
// passed it on, which counts as told only then.
func (c *Client) resolveStyleOpt(o *styleOpt, force bool, skip func(msg string) bool) {
	if !c.opt.IsSet(o.name) {
		o.cur, o.good, o.told = nil, nil, ""
		return
	}
	st, err := c.evalStyle(c.opt.String(o.name), c.focusedBlock())
	if err == nil {
		if o.cur == nil || *o.cur != st {
			o.cur = &st
		}
		o.good, o.told = o.cur, ""
		return
	}
	o.cur = o.good
	msg := o.name + " not applied: " + err.Error()
	if (force || msg != o.told) && skip(msg) {
		o.told = msg
	}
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
	c.styleExpands++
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
//
// TODO: tmux's theme names beyond the eight (themelightgrey,
// themedarkgrey) are refused, so tmux's own default fg=themelightgrey is
// refused when set explicitly, and set -ga pane-border-style bold on the
// unset option (appending to that default) is refused with a message
// naming a word the user never typed; likewise set -ga
// pane-active-border-style ... lands on tmux's default format
// (pane_modal_flag, synchronize-panes), which trex can't expand.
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
