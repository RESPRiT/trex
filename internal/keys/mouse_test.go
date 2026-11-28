package keys

import (
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
)

func TestMouseName(t *testing.T) {
	for _, c := range []struct {
		kind   string
		button int
		loc    string
		mod    uv.KeyMod
		want   string
	}{
		{MouseDown, 1, LocPane, 0, "MouseDown1Pane"},
		{MouseUp, 3, LocStatus, 0, "MouseUp3Status"},
		{MouseDrag, 1, LocBorder, 0, "MouseDrag1Border"},
		{MouseDragEnd, 2, LocPane, 0, "MouseDragEnd2Pane"},
		{MouseDown, 11, LocStatusDefault, 0, "MouseDown11StatusDefault"},
		{WheelUp, 4, LocPane, 0, "WheelUpPane"},
		{WheelDown, 0, LocStatus, 0, "WheelDownStatus"},
		{MouseMove, 0, LocPane, 0, "MouseMovePane"},
		{MouseDown, 1, LocPane, uv.ModShift | uv.ModCtrl | uv.ModAlt, "C-M-S-MouseDown1Pane"},
		{MouseDown, 1, LocPane, uv.ModMeta, "M-MouseDown1Pane"},
	} {
		if got := MouseName(c.kind, c.button, c.loc, c.mod); got != c.want {
			t.Errorf("MouseName(%s, %d, %s, %v) = %q, want %q", c.kind, c.button, c.loc, c.mod, got, c.want)
		}
	}
}

func TestParseMouse(t *testing.T) {
	for in, want := range map[string]string{
		"MouseDown1Pane":       "MouseDown1Pane",
		"mousedown1pane":       "MouseDown1Pane",
		"M-c-MouseUp3Status":   "C-M-MouseUp3Status",
		"MouseDragEnd1Pane":    "MouseDragEnd1Pane",
		"MouseDrag10Border":    "MouseDrag10Border",
		"WheelUpStatusLeft":    "WheelUpStatusLeft",
		"DoubleClick1Pane":     "DoubleClick1Pane",
		"S-TripleClick1Pane":   "S-TripleClick1Pane",
		"MouseDown1Control9":   "MouseDown1Control9",
		"MouseMoveStatusRight": "MouseMoveStatusRight",
	} {
		if got, ok := ParseMouse(in); !ok || got != want {
			t.Errorf("ParseMouse(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "a", "C-b", "MouseDown", "MouseDown1", "MouseDown4Pane", "MouseDown1Window",
		"WheelUp1Pane", "MouseDown1PaneX", "Mouse", "MouseDragEndPane"} {
		if got, ok := ParseMouse(in); ok {
			t.Errorf("ParseMouse(%q) = %q, want none", in, got)
		}
	}
	// Every name MouseName makes parses back to itself.
	for _, k := range mouseKinds {
		for _, loc := range mouseLocs {
			name := MouseName(k.name, 1, loc, uv.ModCtrl)
			if got, ok := ParseMouse(name); !ok || got != name {
				t.Errorf("ParseMouse(%q) = %q, %v", name, got, ok)
			}
		}
	}
}
