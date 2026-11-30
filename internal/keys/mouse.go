package keys

import (
	"strings"

	uv "github.com/charmbracelet/ultraviolet"
)

// Mouse events are named as tmux names them, so they bind in the key
// tables like keys: a kind, a button for the kinds that have one, and
// where the pointer is, such as MouseDown1Pane, MouseDrag1Border,
// WheelUpStatus or MouseDragEnd3Pane, after the modifiers C-, M- and S-.
// The kinds trex makes are these; tmux's click-counting kinds
// (SecondClick, DoubleClick, TripleClick) parse, so a configuration can
// bind them, but trex never makes them.
const (
	MouseDown    = "MouseDown"
	MouseUp      = "MouseUp"
	MouseDrag    = "MouseDrag"
	MouseDragEnd = "MouseDragEnd"
	WheelUp      = "WheelUp"
	WheelDown    = "WheelDown"
	MouseMove    = "MouseMove"
)

// Mouse locations. trex makes Pane, Border, on the status line Status
// (a window's name), StatusLeft (the session), StatusRight (the
// indicators) and StatusDefault (the rest: the window list's other
// columns, or a message), and Control7 to Control9 (a floating pane's
// controls); the others are tmux's, and parse.
const (
	LocPane          = "Pane"
	LocBorder        = "Border"
	LocStatus        = "Status"
	LocStatusLeft    = "StatusLeft"
	LocStatusRight   = "StatusRight"
	LocStatusDefault = "StatusDefault"
)

// mouseKinds lists the kinds tmux names, with whether a button number
// follows; longer names first, so MouseDragEnd isn't read as MouseDrag.
var mouseKinds = []struct {
	name   string
	button bool
}{
	{MouseDragEnd, true}, {MouseDrag, true}, {MouseDown, true}, {MouseUp, true},
	{"SecondClick", true}, {"DoubleClick", true}, {"TripleClick", true},
	{WheelUp, false}, {WheelDown, false}, {MouseMove, false},
}

// mouseButtons are the button numbers tmux names: 4 and 5 are the wheel.
var mouseButtons = []string{"11", "10", "1", "2", "3", "6", "7", "8", "9"}

var mouseLocs = []string{
	"Pane", "StatusLeft", "StatusRight", "StatusDefault", "Status", "Border",
	"ScrollbarUp", "ScrollbarSlider", "ScrollbarDown", "Empty",
	"Control0", "Control1", "Control2", "Control3", "Control4",
	"Control5", "Control6", "Control7", "Control8", "Control9",
}

// MouseName returns the key-table name of a mouse event of kind with
// button (ignored for the kinds without one) at loc, with mod's ctrl,
// alt (or meta) and shift as C-, M- and S-, in Name's order.
func MouseName(kind string, button int, loc string, mod uv.KeyMod) string {
	var b strings.Builder
	if mod&uv.ModCtrl != 0 {
		b.WriteString("C-")
	}
	if mod&(uv.ModAlt|uv.ModMeta) != 0 {
		b.WriteString("M-")
	}
	if mod&uv.ModShift != 0 {
		b.WriteString("S-")
	}
	b.WriteString(kind)
	switch kind {
	case WheelUp, WheelDown, MouseMove:
	default:
		b.WriteString(itoa(button))
	}
	b.WriteString(loc)
	return b.String()
}

func itoa(n int) string {
	if n >= 10 {
		return string(rune('0'+n/10)) + string(rune('0'+n%10))
	}
	return string(rune('0' + n))
}

// ParseMouse reads a mouse event's name as tmux spells it (C-MouseDown1Pane,
// WheelUpStatus; case-insensitive) and returns it as MouseName writes it.
// ok is false for anything that isn't one.
func ParseMouse(s string) (name string, ok bool) {
	var mod uv.KeyMod
	rest := s
outer:
	for {
		for _, p := range tmuxPrefixes[:3] {
			if len(rest) > len(p.prefix) && strings.EqualFold(rest[:len(p.prefix)], p.prefix) {
				mod |= p.mod
				rest = rest[len(p.prefix):]
				continue outer
			}
		}
		break
	}
	for _, k := range mouseKinds {
		if len(rest) < len(k.name) || !strings.EqualFold(rest[:len(k.name)], k.name) {
			continue
		}
		after, button := rest[len(k.name):], 0
		if k.button {
			found := false
			for _, n := range mouseButtons {
				if strings.HasPrefix(after, n) {
					after, found = after[len(n):], true
					button = int(n[0] - '0')
					if len(n) == 2 {
						button = 10 + int(n[1]-'0')
					}
					break
				}
			}
			if !found {
				return "", false
			}
		}
		for _, loc := range mouseLocs {
			if strings.EqualFold(after, loc) {
				return MouseName(k.name, button, loc, mod), true
			}
		}
		return "", false
	}
	return "", false
}
