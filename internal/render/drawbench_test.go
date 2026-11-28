package render

import (
	"io"
	"strings"
	"testing"
)

// screen is a pane's worth of one kind of text, as the client draws it:
// built by a real libghostty terminal, so cells are as PaneDrawer makes
// them.
type screen struct {
	name, unit string
	clusters   bool // grapheme clustering (mode 2027) on
	clean      bool // nothing the filter changes: the golden test draws it
	perUnit    int  // cells per unit, if not one per code point
}

// drawScreens are the screens the Draw benchmarks and the golden test
// draw. every-cell-dirty is every cell holding a code point the cell
// filter drops (libghostty puts the RLO in the cell before it);
// shy-marks is the worst a pane can make of that, every cell a soft
// hyphen (which libghostty gives a cell) and 64 marks; flags-split is
// pairs of regional indicators in cells of their own, as libghostty
// stores them with clustering off.
var drawScreens = []screen{
	{"ascii", "abcdefgh", false, true, 0},
	{"cjk", "日本語漢字", false, true, 0},
	{"arabic", "مرحبا بالعالم ", false, true, 0},
	{"emoji-zwj", "\U0001F468\u200d\U0001F469\u200d\U0001F467❤\ufe0f\u200d\U0001F525", true, true, 0},
	{"combining", "e\u0301a\u0308o\u0323\u0302", false, true, 0},
	{"every-cell-dirty", "a\u202e", false, false, 0},
	{"shy-marks", "\u00ad" + strings.Repeat("\u0301", 64), false, false, 1},
	{"korean", "한국어 텍스트 ", false, true, 0},
	{"kana", "ひらがなとカタカナ。", false, true, 0},
	{"emoji-ascii", "\U0001F44D ok \U0001F389 hi ", true, true, 0},
	{"flags", "\U0001F1EB\U0001F1F7\U0001F1E9\U0001F1EA ", true, true, 0},
	{"devanagari", "नमस्ते दुनिया ", true, true, 0},
	{"flags-split", "\U0001F1EB\U0001F1F7\U0001F1E9\U0001F1EA ", false, false, 0},
}

// text returns what to feed a w×h terminal so every row is the unit
// repeated, cut at the right edge.
func (s screen) text(w, h int) string {
	pre := "\x1b[?7l" // no autowrap: each row ends at the edge
	if s.clusters {
		pre += "\x1b[?2027h"
	}
	return pre + benchLines(h, func(y int) string {
		n := len([]rune(s.unit))
		if s.perUnit > 0 {
			n = s.perUnit
		}
		return strings.Repeat(s.unit, w/n+1)
	})
}

func (s screen) frame(t testing.TB, w, h int) *Frame {
	return drawPane(t, newDrawer(t), paneTerm(t, w, h, s.text(w, h)), w, h, "p")
}

// BenchmarkDrawFull redraws every cell of a 200x60 frame per op, and
// reports the bytes a redraw writes (wrote-B).
func BenchmarkDrawFull(b *testing.B) {
	for _, s := range drawScreens {
		b.Run(s.name, func(b *testing.B) {
			f := s.frame(b, benchW, benchH)
			var n countWriter
			r := New(&n)
			b.ReportAllocs()
			for b.Loop() {
				r.Invalidate()
				if err := r.Draw(f); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(n)/float64(b.N), "wrote-B/op")
		})
	}
}

// countWriter counts the bytes written to it.
type countWriter int

func (w *countWriter) Write(p []byte) (int, error) {
	*w += countWriter(len(p))
	return len(p), nil
}

// BenchmarkDrawUnchanged draws a 200x60 frame the same as the last: the
// diff alone.
func BenchmarkDrawUnchanged(b *testing.B) {
	for _, s := range drawScreens {
		b.Run(s.name, func(b *testing.B) {
			f := s.frame(b, benchW, benchH)
			r := New(io.Discard)
			if err := r.Draw(f); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				if err := r.Draw(f); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
