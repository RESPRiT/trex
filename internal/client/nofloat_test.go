package client

import (
	"bytes"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/RESPRiT/trex/internal/pane"
	"github.com/RESPRiT/trex/internal/render"
)

var updateNoFloat = flag.Bool("update-nofloat", false, "rewrite testdata/floats/nofloat-*.golden")

// Views without floating layers draw byte for byte as before floating
// layers were drawn: the goldens were made by main at 5171338, from the
// same scenes, through the renderer, and since remade only for the status
// line's window flags (a zoomed window's Z, a space for no flag). Each
// scene is drawn with pane-border-indicators off: main coloured the whole
// line between two panes as the focused pane's, which off still does,
// where the default
// (colour) now gives each pane half of it, as tmux does (layout's
// ActiveBorder; TestBorderHalves has the frames). The default's frame
// differs from off's only in the styles of border cells (checked
// below), and does differ where two tiled panes have a line between
// them.
func TestNoFloatFramesUnchanged(t *testing.T) {
	for _, tc := range []struct {
		name string
		w, h int
		set  func(t *testing.T, c *Client)
	}{
		{"plain", 40, 10, func(t *testing.T, c *Client) {}},
		{"connecting-narrow", 14, 6, func(t *testing.T, c *Client) {
			c.panes["b0"], c.panes["b2"] = &paneState{}, &paneState{}
		}},
		{"zoomed", 40, 10, func(t *testing.T, c *Client) {
			setWin(c, "w1")
			c.applyView()
		}},
		{"tiled-focus-b2", 40, 10, func(t *testing.T, c *Client) {
			c.view.Windows[0].FocusedBlockID = "b2"
		}},
		{"copy-mode", 40, 10, func(t *testing.T, c *Client) {
			if err := runCmd(c, SrcKey, "copy-mode"); err != nil {
				t.Fatal(err)
			}
		}},
		// Mirrors wider than their panes, with wide characters across
		// the panes' right edges and the border: Frame.Set's repair of
		// cut pairs would show here.
		{"wide-edges", 40, 10, func(t *testing.T, c *Client) {
			for _, b := range []string{"b0", "b2"} {
				p, err := pane.New(b, 7)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(p.Close)
				text := "abcdefghijklmnopqrs世界\r\nabcdefghijklmnopqr世界\r\n世界世界世界世界世界世界世界世界世界世界"
				if err := p.Feed(modeSnapshotSized(t, text, 30, 9)); err != nil || !p.Ready() {
					t.Fatalf("pane not ready: %v", err)
				}
				c.panes[b] = &paneState{p: p}
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := testClient(t, "ctrl+b")
			addDrawer(t, c)
			c.w, c.h = tc.w, tc.h
			c.applyView()
			for _, b := range []string{"b0", "b1", "b2"} {
				c.panes[b] = &paneState{p: modePane(t, b, "wide 世界 text\r\nsecond\x1b[31m red\x1b[m")}
			}
			tc.set(t, c)
			colour, err := c.frame()
			if err != nil {
				t.Fatal(err)
			}
			colour = &render.Frame{W: colour.W, H: colour.H, Cells: append([]render.Cell(nil), colour.Cells...)}
			mustRun(t, c, "set -g pane-border-indicators off")
			f, err := c.frame()
			if err != nil {
				t.Fatal(err)
			}
			differ := 0
			for y := 0; y < f.H; y++ {
				for x := 0; x < f.W; x++ {
					a, b := colour.At(x, y), f.At(x, y)
					if a == b {
						continue
					}
					a.Style = b.Style
					if a != b || !c.lay.IsBorder(x, y) || !c.lay.Area.Contains(x, y) {
						t.Errorf("(%d,%d): colour %+v, off %+v: not a border's style alone", x, y, colour.At(x, y), b)
					}
					differ++
				}
			}
			if two := len(c.lay.Panes) == 2 && c.lay.Shown(c.view.Windows[0].FocusedBlockID); two != (differ > 0) {
				t.Errorf("two tiled panes %v, %d cells differ from off", two, differ)
			}
			var out bytes.Buffer
			if err := render.New(&out).Draw(f); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join("testdata", "floats", "nofloat-"+tc.name+".golden")
			if *updateNoFloat {
				if err := os.WriteFile(file, out.Bytes(), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(out.Bytes(), want) {
				t.Errorf("frame differs from main's:\ngot  %q\nwant %q", out.Bytes(), want)
			}
		})
	}
}

// The differences from main in views without floating layers, intended:
// a pane's placeholder is cut to its pane's width (main let it run on
// into the next pane, where a shorter placeholder left part of it
// showing: "connecting…went awa"); and the status line warns when the
// focused pane can't be seen: a tiled pane behind a tiled zoom or not
// laid out, or any pane in a one-row terminal, whose only row is the
// status line.
func TestNoFloatIntendedDifferences(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	addDrawer(t, c)
	c.panes["b0"] = &paneState{err: errors.New("stream ended: the server went away for a while")}
	c.panes["b2"] = &paneState{}
	f, err := c.frame()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := rowText(f, 0), "error: stream ended:│connecting…        "; got != want {
		t.Errorf("placeholders: %q, want %q (main: %q)", got, want, "error: stream ended:│connecting…went awa")
	}
	for _, tc := range []struct {
		name string
		h    int
		set  func(c *Client)
		want string
	}{
		{"behind a tiled zoom", 10, func(c *Client) {
			c.view.Windows[0].TiledZoomedBlockID = "b2"
		}, "[work] 0:one*Z 1:zs> focus: hidden pane "},
		{"not laid out", 10, func(c *Client) {
			c.view.Windows[0].FocusedBlockID = "b9"
		}, "[work] 0:one* 1:zshZ focus: hidden pane "},
		{"one row", 1, func(c *Client) {}, "[work] 0:one* 1:zshZ focus: hidden pane "},
	} {
		c, _ := testClient(t, "ctrl+b")
		addDrawer(t, c)
		c.h = tc.h
		tc.set(c)
		c.applyView()
		f, err := c.frame()
		if err != nil {
			t.Fatal(err)
		}
		if got := rowText(f, c.h-1); got != tc.want || f.Cursor.Visible {
			t.Errorf("%s: %q (cursor %+v), want %q", tc.name, got, f.Cursor, tc.want)
		}
	}
}
