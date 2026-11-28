package render

// Without this file, PaneDrawer would read each empty cell's content
// tag through the binding's getter, one cgo call and one allocation per
// empty cell per frame (about 12,000 of each for an empty 200x60 pane).
// If the binding grows an accessor that costs neither (the tag read
// with Raw, or a getter that doesn't allocate), delete this file, the
// layout field of PaneDrawer and the l.ok branches of emptyBg.

import (
	"encoding/json"
	"log"
	"sync"

	"go.mitchellh.com/libghostty"
)

// bits is a field of a packed cell: width bits from bit lsb.
type bits struct{ lsb, width uint }

func (b bits) get(v uint64) uint64 { return v >> b.lsb & (1<<b.width - 1) }

// cellLayout is where a packed cell (libghostty.Cell.PackedValue) keeps
// its content tag and a background-only cell's colour. libghostty
// describes the layout in TypeJSON, the way the binding names to read a
// cell without a cgo call (and an allocation) per field; the bit
// positions may change between versions, so they are read from there,
// never assumed. ok is false if the description isn't what this code
// understands; then the cell's getters are called instead.
type cellLayout struct {
	ok            bool
	tag           bits
	index         bits // BG_COLOR_PALETTE
	red, grn, blu bits // BG_COLOR_RGB
}

// typeSchema is the TypeJSON schema version parseCellLayout understands;
// libghostty asks consumers to reject any other.
const typeSchema = 1

// layoutLog logs that the layout isn't understood. A variable for tests.
var layoutLog = log.Printf

// newPackedCell returns a function giving the layout described by doc,
// read and checked once: if it isn't understood, that is logged once.
func newPackedCell(doc func() string) func() cellLayout {
	return sync.OnceValue(func() cellLayout {
		l := parseCellLayout(doc())
		if !l.ok {
			layoutLog("render: libghostty's cell layout (TypeJSON) is not understood; empty cells are read through the slower getters")
		}
		return l
	})
}

// packedCell is the layout of this libghostty's cells.
var packedCell = newPackedCell(libghostty.TypeJSON)

// parseCellLayout reads the layout of GhosttyCell from a TypeJSON
// document of schema typeSchema: its content tag, whose values must be
// the binding's, and the union arms that hold a background colour, each
// colour field 8 bits. Every field must lie inside the 64 bits.
func parseCellLayout(doc string) cellLayout {
	type field struct {
		LSB   uint                                       `json:"lsb"`
		Width uint                                       `json:"width"`
		Type  string                                     `json:"type"`
		Tag   string                                     `json:"tag"`
		Arms  map[string]struct{ Bits map[string]field } `json:"arms"`
	}
	var d struct {
		Schema int `json:"schema"`
		Types  struct {
			Cell struct {
				Kind       string           `json:"kind"`
				Underlying string           `json:"underlying"`
				Bits       map[string]field `json:"bits"`
			} `json:"GhosttyCell"`
			Tags struct {
				Values map[string]int64 `json:"values"`
			} `json:"GhosttyCellContentTag"`
		} `json:"types"`
	}
	if json.Unmarshal([]byte(doc), &d) != nil || d.Schema != typeSchema {
		return cellLayout{}
	}
	c, vals := d.Types.Cell, d.Types.Tags.Values
	tag, okTag := c.Bits["content_tag"]
	content, okContent := c.Bits["content"]
	if c.Kind != "packed" || c.Underlying != "u64" || !okTag || !okContent ||
		tag.Type != "GhosttyCellContentTag" || content.Tag != "content_tag" {
		return cellLayout{}
	}
	// inside reports whether width bits from lsb lie inside 64, checking
	// each before adding, so no sum wraps.
	inside := func(lsb, width uint) bool { return lsb < 64 && width < 64 && lsb+width <= 64 }
	// apart reports whether two fields share no bit.
	apart := func(a, b bits) bool { return a.lsb+a.width <= b.lsb || b.lsb+b.width <= a.lsb }
	// The tag is a C enum, an int: under 32 bits, and apart from the
	// content it says how to read.
	if !inside(tag.LSB, tag.Width) || tag.Width >= 32 || !inside(content.LSB, content.Width) ||
		!apart(bits{tag.LSB, tag.Width}, bits{content.LSB, content.Width}) {
		return cellLayout{}
	}
	var largest libghostty.CellContentTag
	for name, want := range map[string]libghostty.CellContentTag{
		"CODEPOINT":          libghostty.CellContentCodepoint,
		"CODEPOINT_GRAPHEME": libghostty.CellContentCodepointGrapheme,
		"BG_COLOR_PALETTE":   libghostty.CellContentBgColorPalette,
		"BG_COLOR_RGB":       libghostty.CellContentBgColorRGB,
	} {
		if v, ok := vals[name]; !ok || libghostty.CellContentTag(v) != want {
			return cellLayout{}
		}
		largest = max(largest, want)
	}
	if uint64(largest) >= 1<<tag.Width {
		return cellLayout{} // the field can't hold every tag
	}
	// arm returns field name of the union arm for tag as bits of the
	// cell; it must be 8 bits inside the content, so inside the 64.
	ok := true
	arm := func(tag, name string) bits {
		f, found := content.Arms[tag].Bits[name]
		if !found || f.Width != 8 || !inside(f.LSB, f.Width) || f.LSB+f.Width > content.Width {
			ok = false
			return bits{}
		}
		return bits{content.LSB + f.LSB, f.Width}
	}
	l := cellLayout{
		tag:   bits{tag.LSB, tag.Width},
		index: arm("BG_COLOR_PALETTE", "index"),
		red:   arm("BG_COLOR_RGB", "r"),
		grn:   arm("BG_COLOR_RGB", "g"),
		blu:   arm("BG_COLOR_RGB", "b"),
	}
	l.ok = ok && apart(l.red, l.grn) && apart(l.red, l.blu) && apart(l.grn, l.blu)
	return l
}
