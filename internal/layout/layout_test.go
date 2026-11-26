package layout

import (
	"testing"

	"github.com/RESPRiT/trex/internal/rex"
)

func window(root rex.Node) *rex.Window {
	return &rex.Window{Layers: []rex.Layer{{Kind: "tiled", Layout: &root}}}
}

func TestSplits(t *testing.T) {
	// left | (top / bottom)
	w := window(rex.Node{Split: &rex.Split{
		Direction: "horizontal", Ratio: 0.5,
		Before: rex.Node{BlockID: "a"},
		After: rex.Node{Split: &rex.Split{
			Direction: "vertical", Ratio: 0.5,
			Before: rex.Node{BlockID: "b"},
			After:  rex.Node{BlockID: "c"},
		}},
	}})
	res := Compute(w, Rect{0, 0, 81, 25})
	want := map[string]Rect{
		"a": {0, 0, 40, 25},
		"b": {41, 0, 40, 12},
		"c": {41, 13, 40, 12},
	}
	if len(res.Panes) != 3 {
		t.Fatalf("got %d panes", len(res.Panes))
	}
	for _, p := range res.Panes {
		if p.Rect != want[p.BlockID] {
			t.Errorf("%s: got %+v, want %+v", p.BlockID, p.Rect, want[p.BlockID])
		}
	}
	if !res.IsBorder(40, 0) || !res.IsBorder(41, 12) || res.IsBorder(39, 0) {
		t.Error("border mask wrong")
	}
	if r := res.BorderRune(40, 12); r != '├' {
		t.Errorf("junction = %q, want ├", r)
	}
}

func TestZoom(t *testing.T) {
	w := window(rex.Node{Split: &rex.Split{Direction: "horizontal", Ratio: 0.5,
		Before: rex.Node{BlockID: "a"}, After: rex.Node{BlockID: "b"}}})
	w.TiledZoomedBlockID = "b"
	res := Compute(w, Rect{0, 0, 80, 24})
	if len(res.Panes) != 1 || res.Panes[0].BlockID != "b" || res.Panes[0].Rect != (Rect{0, 0, 80, 24}) {
		t.Errorf("zoom: %+v", res.Panes)
	}
}

func TestTooSmall(t *testing.T) {
	w := window(rex.Node{Split: &rex.Split{Direction: "horizontal", Ratio: 0.5,
		Before: rex.Node{BlockID: "a"}, After: rex.Node{BlockID: "b"}}})
	res := Compute(w, Rect{0, 0, 2, 5})
	if len(res.Panes) != 1 || res.Panes[0].BlockID != "a" {
		t.Errorf("tiny area should show only the first pane: %+v", res.Panes)
	}
}
