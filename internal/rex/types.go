package rex

import (
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// View is the result of session.view: a session's windows and layouts.
type View struct {
	Revision       uint64   `json:"revision"`
	SessionID      string   `json:"session_id"`
	Label          string   `json:"label"`
	ActiveWindowID string   `json:"active_window_id"`
	Windows        []Window `json:"windows"`
}

// Window is one window (a tab) in a session.
type Window struct {
	WindowID           string  `json:"window_id"`
	Label              string  `json:"label"`
	FocusedBlockID     string  `json:"focused_block_id"`
	ZoomedBlockID      string  `json:"zoomed_block_id"`
	TiledZoomedBlockID string  `json:"tiled_zoomed_block_id"`
	Layers             []Layer `json:"layers"`
}

// Layer is a window's tiled layer or one of its floating layers.
type Layer struct {
	LayerID string     `json:"layer_id"`
	Kind    string     `json:"kind"`
	Bounds  [4]float64 `json:"bounds"`
	State   string     `json:"state"`
	Layout  *Node      `json:"layout"`
	Blocks  []Block    `json:"blocks"`
}

// Node is a node in a layer's split tree: either a block or a split.
type Node struct {
	Rect    [4]float64 `json:"rect"`
	BlockID string     `json:"block_id"`
	Split   *Split     `json:"split"`
}

// Split divides a node in two.
type Split struct {
	SplitID   string  `json:"split_id"`
	Direction string  `json:"direction"` // horizontal: before|after; vertical: before above after
	Ratio     float64 `json:"ratio"`
	Before    Node    `json:"before"`
	After     Node    `json:"after"`
}

// Block describes a block placed in a layer.
type Block struct {
	BlockID     string `json:"block_id"`
	Label       string `json:"label"`
	CreatorName string `json:"creator_name"`
	Flavor      string `json:"flavor"`
	Owner       string `json:"owner"`
}

// Tiled returns the window's tiled layer, or nil.
func (w *Window) Tiled() *Layer {
	for i := range w.Layers {
		if w.Layers[i].Kind == "tiled" {
			return &w.Layers[i]
		}
	}
	return nil
}

// Window returns the window with id, or nil.
func (v *View) Window(id string) *Window {
	for i := range v.Windows {
		if v.Windows[i].WindowID == id {
			return &v.Windows[i]
		}
	}
	return nil
}

// SessionInfo is one entry from session.list.
type SessionInfo struct {
	SessionID string `json:"session_id"`
	Label     string `json:"label"`
}

// DefaultSocket finds the local server's unix socket: $REX_SERVER when it is
// a unix:// URL, otherwise the platform default location.
func DefaultSocket() string {
	if s := os.Getenv("REX_SERVER"); strings.HasPrefix(s, "unix://") {
		if u, err := url.Parse(s); err == nil && u.Path != "" {
			return u.Path
		}
	}
	if runtime.GOOS == "darwin" {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, "Library", "Application Support", "rex", "server.sock")
	}
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		return filepath.Join(d, "rex", "server.sock")
	}
	return filepath.Join("/run/user", itoa(os.Getuid()), "rex", "server.sock")
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
