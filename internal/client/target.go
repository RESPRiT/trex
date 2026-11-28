package client

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/RESPRiT/trex/internal/rex"
)

// Targets are tmux's -t forms (cmd-find.c). Phase 0 resolves only a
// window index, N or :N.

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
