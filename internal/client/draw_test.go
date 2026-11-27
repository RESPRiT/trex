package client

import (
	"strconv"
	"testing"
	"time"

	"github.com/RESPRiT/trex/internal/render"
)

// legacyDrawStatus is drawStatus from before the status package, kept as
// an oracle.
func legacyDrawStatus(c *Client, f *render.Frame) {
	var (
		styleStatus       = render.Style{Fg: render.Color{Kind: render.ColorPalette, V: 0}, Bg: render.Color{Kind: render.ColorPalette, V: 2}}
		styleStatusActive = render.Style{Fg: render.Color{Kind: render.ColorPalette, V: 0}, Bg: render.Color{Kind: render.ColorPalette, V: 2}, Attrs: render.AttrBold}
		styleMessage      = render.Style{Fg: render.Color{Kind: render.ColorPalette, V: 0}, Bg: render.Color{Kind: render.ColorPalette, V: 3}}
	)
	prefix := c.table != "root"
	y := c.h - 1
	f.Fill(0, y, c.w, 1, render.Cell{Text: " ", Width: 1, Style: styleStatus})
	x := f.Text(0, y, "["+c.view.Label+"] ", styleStatus)
	for i, w := range c.view.Windows {
		label := w.Label
		if label == "" {
			label = windowName(&w)
		}
		s := strconv.Itoa(i) + ":" + label
		st := styleStatus
		if w.WindowID == c.view.ActiveWindowID {
			s += "*"
			st = styleStatusActive
		}
		x = f.Text(x, y, s+" ", st)
	}
	right := ""
	st := styleStatus
	if c.message != "" && time.Now().Before(c.msgUntil) {
		right, st = " "+c.message+" ", styleMessage
	} else if prefix {
		right = " " + c.opts.Prefix + " "
		st = styleMessage
	}
	if right != "" {
		f.Text(max(c.w-len([]rune(right)), x), y, right, st)
	}
}

func TestStatusMatchesLegacy(t *testing.T) {
	type setup func(c *Client)
	cases := map[string]setup{
		"plain":  func(c *Client) {},
		"active": func(c *Client) { c.view.ActiveWindowID = "w1" },
		"prefix": func(c *Client) { c.view.ActiveWindowID = "w0"; c.table = "prefix" },
		"message": func(c *Client) {
			c.table = "prefix"
			c.message, c.msgUntil = "unknown command: q", time.Now().Add(time.Minute)
		},
		"expired": func(c *Client) { c.message, c.msgUntil = "old", time.Now().Add(-time.Second) },
		"expired with prefix": func(c *Client) {
			c.table = "prefix"
			c.message, c.msgUntil = "old", time.Now().Add(-time.Second)
		},
		"narrow": func(c *Client) { c.w = 18; c.view.ActiveWindowID = "w1"; c.table = "prefix" },
		"long message": func(c *Client) {
			c.view.ActiveWindowID = "w0"
			c.message, c.msgUntil = "a message much longer than the gap", time.Now().Add(time.Minute)
		},
		"unnamed window": func(c *Client) {
			c.view.Windows[1].Layers[0].Blocks[0].Label = ""
			c.view.Label = "日本語"
		},
	}
	for name, set := range cases {
		c, _ := testClient(t, "ctrl+b")
		set(c)
		want := render.NewFrame(c.w, c.h)
		legacyDrawStatus(c, want)
		got, err := c.frame()
		if err != nil {
			t.Fatal(err)
		}
		y := c.h - 1
		for x := 0; x < c.w; x++ {
			if got.At(x, y) != want.At(x, y) {
				t.Errorf("%s: cell %d = %+v, want %+v", name, x, got.At(x, y), want.At(x, y))
			}
		}
	}
}
