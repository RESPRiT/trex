package client

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/RESPRiT/trex/internal/rex"
)

// Targets are tmux's -t forms (cmd-find.c), cut to what Rex's view
// expresses:
//
//	mouse         := "=" | "{mouse}"
//	target-window := session ":" wpart | wpart
//	target-pane   := session ":" wpart ["." ppart] | wpart "." ppart | "." ppart | bare
//	session       := "" | the attached session's label | its ID
//	wpart         := "" | ["="] digits | ["="] name
//	               | "{start}" | "^" | "{end}" | "$" | "{last}" | "!"
//	               | "{next}" | "+" | "{previous}" | "-" | ("+"|"-") digits
//	ppart         := "" | digits | "{last}" | "!" | "{next}" | "+"
//	               | "{previous}" | "-" | ("+"|"-") digits
//	bare          := a ppart in the current window, or failing that a wpart
//	                 other than {start}, {end}, another {...} or =name
//
// A mouse target is the whole target: the pane or window of the mouse
// event that ran the command (mousePane, mouseWindow). Otherwise a target
// splits at its first ':', and a pane target's rest at its last '.'; '.'
// is not special in a window target. An empty wpart is the current window
// (the Ctx's pane's, else the active one), and an empty ppart the window's
// focused pane, or the current pane (the Ctx's) in the current window.
//
// Digits are a number: a window's position in the view, counted from
// base-index, as the status line shows, or a pane's in paneOrder, counted
// from pane-base-index (index.go); window digits naming no window are
// tried as an exact name, never as a prefix (unlike tmux, where -t 12
// reaches a window named 123). A name matches the shown name (windowLabel)
// exactly, or else as a unique prefix; =name matches
// exactly only, and a name that matches several windows matches none.
// {start} and ^ are the first window, {end} and $ the last, {last} and !
// the last window or pane (targetEnv's lastWindow, lastPane), and {next},
// +, {previous}, - and +N, -N are offsets from the current window or pane,
// wrapping around.
//
// Not supported, and so not found: @id, %id and $id forms (any target
// starting with $, a lone $ too, as in tmux), fnmatch patterns, {marked}
// and ~ (tmux's "no marked target"), geometric tokens such as {left-of}
// or {top}, other sessions, and names holding ':' (or '.' in a pane
// target). Errors are tmux's: "can't find session: S", "can't find
// window: W" and "can't find pane: P" name the part that failed (W without
// its =, a token in its short form, {last} as !; a bare target whole),
// and "no mouse target". A target that needs the current window or pane
// once the Ctx's pane has closed fails with errCtxPaneClosed.

// notFoundError is a well-formed target that names nothing.
type notFoundError struct{ kind, target string }

func (e *notFoundError) Error() string { return "can't find " + e.kind + ": " + e.target }

// errNoMarkedTarget is tmux's error for {marked} or ~ with no marked
// pane, which trex never has.
var errNoMarkedTarget = errors.New("no marked target")

// targetEnv is what a target resolves against: the view, the current
// window and pane (the Ctx's), and the last window and panes.
type targetEnv struct {
	view       *rex.View
	session    string                     // the attached session's ID
	cur        *rex.Window                // the window "" names; nil if none
	pane       string                     // the pane "" names; "" if none
	curGone    bool                       // no cur because the Ctx's pane has closed
	label      func(*rex.Window) string   // the name as shown
	lastWindow func() *rex.Window         // nil if none
	lastPane   func(w *rex.Window) string // "" if none
	windowNums numbering                  // window digits (base-index)
	paneNums   numbering                  // pane digits (pane-base-index)
}

// findWindow resolves a window target (see Targets above) to a window of
// the view.
func findWindow(e *targetEnv, target string) (*rex.Window, error) {
	sess, wpart, ok := strings.Cut(target, ":")
	if !ok {
		if err := idForm(target); err != nil {
			return nil, err
		}
		wpart = target
	} else if err := e.checkSession(sess); err != nil {
		return nil, err
	}
	return e.window(wpart)
}

// findPane resolves a pane target (see Targets above) to a block of the
// view and its window.
func findPane(e *targetEnv, target string) (*rex.Window, string, error) {
	sess, rest, ok := strings.Cut(target, ":")
	if ok {
		if err := e.checkSession(sess); err != nil {
			return nil, "", err
		}
	} else {
		rest = target
	}
	i := strings.LastIndexByte(rest, '.')
	switch {
	case i >= 0:
		w, err := e.window(rest[:i])
		if err != nil {
			return nil, "", err
		}
		return e.paneIn(w, rest[i+1:])
	case ok:
		w, err := e.window(rest)
		if err != nil {
			return nil, "", err
		}
		return e.paneIn(w, "")
	}
	if err := idForm(target); err != nil {
		return nil, "", err
	}
	// A bare target is a ppart of the current window first: "", digits,
	// ! and the offsets (+, -, +N, -N) are relative, and once the Ctx's
	// pane has closed they fail rather than fall back to a window (bare 1
	// would be window 1). Tokens are judged in their short forms, {last}
	// as !, {next} as + and {previous} as -. Names and ^ aren't pparts:
	// they name a window, which is absolute.
	s := short(target, paneTokens)
	if _, off := offset(s); e.cur == nil && e.curGone && (s == "" || s == "!" || isDigits(s) || off) {
		return nil, "", errCtxPaneClosed
	}
	if e.cur != nil {
		if w, b, err := e.paneIn(e.cur, target); err == nil {
			return w, b, nil
		}
	}
	// Failing that, a window's focused pane, but as in tmux never for
	// {start}, {end}, another {...} or =name: {last}, {next} and
	// {previous} fall back as !, + and - do.
	if !strings.HasPrefix(s, "{") && !strings.HasPrefix(s, "=") {
		w, err := e.window(s)
		if err == nil {
			if b := e.base(w); b != "" {
				return w, b, nil
			}
		} else if errors.Is(err, errCtxPaneClosed) {
			return nil, "", err
		}
	}
	return nil, "", &notFoundError{"pane", s}
}

// windowTokens and paneTokens are the long forms of tokens, by their
// short ones, which tmux uses for them and names in its errors.
var (
	windowTokens = map[string]string{"{start}": "^", "{end}": "$", "{last}": "!", "{next}": "+", "{previous}": "-"}
	paneTokens   = map[string]string{"{last}": "!", "{next}": "+", "{previous}": "-"}
)

// short is s in its short form, if tokens has one.
func short(s string, tokens map[string]string) string {
	if t, ok := tokens[s]; ok {
		return t
	}
	return s
}

// idForm is the error for a target with neither ':' nor '.' that tmux
// would take as an ID or the marked pane, which trex doesn't support, or
// nil. As in tmux, even a lone $ is a session ID here; :$ is the last
// window.
func idForm(target string) error {
	switch {
	case target == "~" || target == "{marked}":
		return errNoMarkedTarget
	case strings.HasPrefix(target, "$"):
		return &notFoundError{"session", target}
	case strings.HasPrefix(target, "@"):
		return &notFoundError{"window", target}
	case strings.HasPrefix(target, "%"):
		return &notFoundError{"pane", target}
	}
	return nil
}

// checkSession fails unless s names the attached session.
func (e *targetEnv) checkSession(s string) error {
	if s == "" || s == e.session || e.view != nil && e.view.Label != "" && s == e.view.Label {
		return nil
	}
	return &notFoundError{"session", s}
}

// windows is the view's windows, nil if there is no view.
func (e *targetEnv) windows() []rex.Window {
	if e.view == nil {
		return nil
	}
	return e.view.Windows
}

// window resolves a wpart.
func (e *targetEnv) window(s string) (*rex.Window, error) {
	ws := e.windows()
	exact := strings.HasPrefix(s, "=")
	s = strings.TrimPrefix(s, "=")
	if !exact {
		s = short(s, windowTokens)
	}
	nf := &notFoundError{"window", s}
	if !exact || s == "" {
		switch s {
		case "":
			if e.cur == nil {
				return nil, e.noCur(nf)
			}
			return e.cur, nil
		case "^":
			if len(ws) == 0 {
				return nil, nf
			}
			return &ws[0], nil
		case "$":
			if len(ws) == 0 {
				return nil, nf
			}
			return &ws[len(ws)-1], nil
		case "!":
			if e.lastWindow != nil {
				if w := e.lastWindow(); w != nil {
					if i := windowIndex(ws, w.WindowID); i >= 0 {
						return &ws[i], nil
					}
				}
			}
			return nil, nf
		}
		if n, ok := offset(s); ok {
			if e.cur == nil {
				return nil, e.noCur(nf)
			}
			i := windowIndex(ws, e.cur.WindowID)
			if i < 0 {
				return nil, nf
			}
			return &ws[wrap(i, n, len(ws))], nil
		}
		if strings.HasPrefix(s, "{") {
			return nil, nf
		}
	}
	// Digits are an index, or failing that an exact name: never a
	// prefix, so a mistyped index can't reach another window.
	digits := isDigits(s)
	if digits {
		if i, err := strconv.Atoi(s); err == nil {
			if p, ok := e.windowNums.pos(i, len(ws)); ok {
				return &ws[p], nil
			}
		}
	}
	var match *rex.Window
	n := 0
	for i := range ws {
		if e.label(&ws[i]) == s {
			match, n = &ws[i], n+1
		}
	}
	if n == 0 && !exact && !digits {
		for i := range ws {
			if strings.HasPrefix(e.label(&ws[i]), s) {
				match, n = &ws[i], n+1
			}
		}
	}
	if n != 1 {
		return nil, nf
	}
	return match, nil
}

// noCur is the error for a target that needs the current window when
// there is none: errCtxPaneClosed if the Ctx's pane has closed, else nf.
func (e *targetEnv) noCur(nf error) error {
	if e.curGone {
		return errCtxPaneClosed
	}
	return nf
}

// base is the pane an empty ppart names in w: the current pane in the
// current window, else w's focused pane ("" if none).
func (e *targetEnv) base(w *rex.Window) string {
	if w == e.cur && e.pane != "" {
		return e.pane
	}
	return w.FocusedBlockID
}

// paneIn resolves a ppart in w.
func (e *targetEnv) paneIn(w *rex.Window, s string) (*rex.Window, string, error) {
	s = short(s, paneTokens)
	nf := &notFoundError{"pane", s}
	order := paneOrder(w)
	switch s {
	case "":
		if b := e.base(w); b != "" {
			return w, b, nil
		}
		return nil, "", nf
	case "!":
		if e.lastPane != nil {
			if b := e.lastPane(w); b != "" && slices.Contains(order, b) {
				return w, b, nil
			}
		}
		return nil, "", nf
	}
	if n, ok := offset(s); ok {
		walk := walkOrder(w, order, e.base(w)) // minimized floats passed by
		i := slices.Index(walk, e.base(w))
		if i < 0 {
			return nil, "", nf
		}
		return w, walk[wrap(i, n, len(walk))], nil
	}
	if isDigits(s) {
		i, err := strconv.Atoi(s)
		p, ok := e.paneNums.pos(i, len(order))
		if err != nil || !ok {
			return nil, "", nf
		}
		return w, order[p], nil
	}
	return nil, "", nf
}

// offset parses an offset: {next} or + (1), {previous} or - (-1), or +N
// or -N.
func offset(s string) (int, bool) {
	switch s {
	case "{next}", "+":
		return 1, true
	case "{previous}", "-":
		return -1, true
	}
	if len(s) < 2 || s[0] != '+' && s[0] != '-' || !isDigits(s[1:]) {
		return 0, false
	}
	n, err := strconv.Atoi(s[1:])
	if err != nil {
		return 0, false
	}
	if s[0] == '-' {
		n = -n
	}
	return n, true
}

// wrap is i moved by n, modulo count (> 0).
func wrap(i, n, count int) int {
	return ((i+n%count)%count + count) % count
}

func isDigits(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

// windowIndex is the index of the window with id in ws, or -1.
func windowIndex(ws []rex.Window, id string) int {
	return slices.IndexFunc(ws, func(w rex.Window) bool { return w.WindowID == id })
}

// paneOrder is w's blocks in tmux's pane-index order: the tiled layout's
// tree in order (the server's focus_next_pane order: each split's before
// side, then its after side), then each floating layer in the order they
// were made, which raising or lowering one doesn't change: by layer ID,
// which Rex makes in time order. A layer with no layout gives its blocks
// as listed.
func paneOrder(w *rex.Window) []string {
	var ids []string
	var walk func(n *rex.Node)
	walk = func(n *rex.Node) {
		if n.Split != nil {
			walk(&n.Split.Before)
			walk(&n.Split.After)
		} else if n.BlockID != "" {
			ids = append(ids, n.BlockID)
		}
	}
	add := func(l *rex.Layer) {
		if l.Layout != nil {
			walk(l.Layout)
			return
		}
		for _, b := range l.Blocks {
			ids = append(ids, b.BlockID)
		}
	}
	tiled := w.Tiled()
	if tiled != nil {
		add(tiled)
	}
	var floats []*rex.Layer
	for i := range w.Layers {
		if l := &w.Layers[i]; l != tiled {
			floats = append(floats, l)
		}
	}
	slices.SortStableFunc(floats, func(a, b *rex.Layer) int { return strings.Compare(a.LayerID, b.LayerID) })
	for _, l := range floats {
		add(l)
	}
	return ids
}

// windowOf returns the window of the view holding block, or nil.
func (c *Client) windowOf(block string) *rex.Window {
	for i := range c.view.Windows {
		w := &c.view.Windows[i]
		for _, l := range w.Layers {
			for _, b := range l.Blocks {
				if b.BlockID == block {
					return w
				}
			}
		}
	}
	return nil
}

// errNoMouseTarget is tmux's error for = without a mouse event to name.
var errNoMouseTarget = errors.New("no mouse target")

// isMouseTarget reports whether target is tmux's mouse target: = or
// {mouse}, the pane or window the mouse event that ran the command was on.
func isMouseTarget(target string) bool { return target == "=" || target == "{mouse}" }

// mouseWindow is the window = names, as tmux's cmd_mouse_window has it:
// the window whose name was clicked on the status line, or the window of
// the pane (or border) the event was on, or else the active window.
func (x *Ctx) mouseWindow() (*rex.Window, error) {
	me := x.Mouse
	if me == nil {
		return nil, errNoMouseTarget
	}
	v := x.c.view
	switch me.Hit.Kind {
	case hitStatus:
		if i := me.Hit.Window; i >= 0 && i < len(v.Windows) {
			return &v.Windows[i], nil
		}
	case hitPane, hitBorder:
		if w := x.c.windowOf(me.Hit.Block); w != nil {
			return w, nil
		}
	}
	if w := x.c.activeWindow(); w != nil {
		return w, nil
	}
	return nil, errNoMouseTarget
}

// mousePane is the pane = names, as tmux's cmd_mouse_pane has it: the
// pane the event was on (for a border, the pane beside it), or else the
// focused pane of the window = names.
func (x *Ctx) mousePane() (string, error) {
	me := x.Mouse
	if me == nil {
		return "", errNoMouseTarget
	}
	if b := me.Hit.Block; (me.Hit.Kind == hitPane || me.Hit.Kind == hitBorder) && b != "" && x.c.windowOf(b) != nil {
		return b, nil
	}
	w, err := x.mouseWindow()
	if err != nil {
		return "", err
	}
	if w.FocusedBlockID == "" {
		return "", errNoMouseTarget
	}
	return w.FocusedBlockID, nil
}
