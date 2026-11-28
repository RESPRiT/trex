package client

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/RESPRiT/trex/internal/rex"
)

// Targets are tmux's -t forms (cmd-find.c). Phase 0 resolves only a
// window index, N or :N, and the mouse's target, = (or {mouse}).

// notFoundError is a well-formed target that names nothing.
type notFoundError struct{ kind, target string }

func (e *notFoundError) Error() string { return "can't find " + e.kind + ": " + e.target }

// findWindow resolves a window target to a window of v.
func findWindow(v *rex.View, target string) (*rex.Window, error) {
	s := strings.TrimPrefix(target, ":")
	if s == "" || strings.Trim(s, "0123456789") != "" {
		return nil, fmt.Errorf("can't find window: %s", target)
	}
	i, err := strconv.Atoi(s)
	if err != nil || i >= len(v.Windows) {
		return nil, &notFoundError{"window", target}
	}
	return &v.Windows[i], nil
}

// findPane resolves a pane target to a block ID. No pane target form is
// supported yet; select-pane handles its relative :.+ itself.
func findPane(_ *rex.View, target string) (string, error) {
	return "", fmt.Errorf("can't find pane: %s", target)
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
