package status

import (
	"strings"
	"testing"

	"github.com/RESPRiT/trex/internal/render"
)

// row renders row y as text and as a style code per cell: '-' plain status,
// 'B' active window, 'M' message/indicator.
func row(t *testing.T, f *render.Frame, y int) (text, styles string) {
	t.Helper()
	var tb, sb strings.Builder
	for x := 0; x < f.W; x++ {
		c := f.At(x, y)
		if c.Width != 1 {
			t.Fatalf("cell %d has width %d", x, c.Width)
		}
		tb.WriteString(c.Text)
		switch c.Style {
		case styleStatus:
			sb.WriteByte('-')
		case styleActive:
			sb.WriteByte('B')
		case styleRight:
			sb.WriteByte('M')
		default:
			t.Fatalf("cell %d has unexpected style %+v", x, c.Style)
		}
	}
	return tb.String(), sb.String()
}

func TestDraw(t *testing.T) {
	tests := []struct {
		name   string
		w      int
		m      Model
		text   string
		styles string
	}{
		{
			name:   "empty",
			w:      12,
			m:      Model{Session: "s"},
			text:   "[s]         ",
			styles: "------------",
		},
		{
			name:   "windows",
			w:      30,
			m:      Model{Session: "work", Windows: []Window{{Label: "vim"}, {Label: "sh", Active: true}, {Label: "logs"}}},
			text:   "[work] 0:vim 1:sh* 2:logs     ",
			styles: "-------------BBBBBB-----------",
		},
		{
			name:   "indicator",
			w:      30,
			m:      Model{Session: "work", Windows: []Window{{Label: "sh", Active: true}}, Indicators: []string{"ctrl+b"}},
			text:   "[work] 0:sh*           ctrl+b ",
			styles: "-------BBBBBB---------MMMMMMMM",
		},
		{
			name:   "message wins over indicator",
			w:      30,
			m:      Model{Session: "work", Windows: []Window{{Label: "sh", Active: true}}, Message: "unknown command: q", Indicators: []string{"ctrl+b"}},
			text:   "[work] 0:sh*  unknown command:",
			styles: "-------BBBBBBMMMMMMMMMMMMMMMMM",
		},
		{
			name:   "right text collides with window list",
			w:      24,
			m:      Model{Session: "work", Windows: []Window{{Label: "alpha"}, {Label: "beta", Active: true}}, Message: "hello"},
			text:   "[work] 0:alpha 1:beta*  ",
			styles: "---------------BBBBBBBBM",
		},
		{
			name:   "window list wider than the frame",
			w:      16,
			m:      Model{Session: "work", Windows: []Window{{Label: "alpha"}, {Label: "beta", Active: true}}, Indicators: []string{"ctrl+b"}},
			text:   "[work] 0:alpha 1",
			styles: "---------------B",
		},
		{
			name:   "indicators in order",
			w:      24,
			m:      Model{Session: "s", Indicators: []string{"ctrl+b", "copy"}},
			text:   "[s]         ctrl+b copy ",
			styles: "-----------MMMMMMMMMMMMM",
		},
		{
			name:   "non-ASCII labels count runes",
			w:      20,
			m:      Model{Session: "é", Windows: []Window{{Label: "日本", Active: true}}, Message: "ok…"},
			text:   "[é] 0:日本*       ok… ",
			styles: "----BBBBBB-----MMMMM",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := render.NewFrame(tt.w, 3)
			Draw(f, 2, tt.m)
			text, styles := row(t, f, 2)
			if text != tt.text || styles != tt.styles {
				t.Errorf("got\n %q\n %q\nwant\n %q\n %q", text, styles, tt.text, tt.styles)
			}
			for y := 0; y < 2; y++ {
				for x := 0; x < tt.w; x++ {
					if c := f.At(x, y); c != (render.Cell{Text: " ", Width: 1}) {
						t.Fatalf("Draw touched (%d, %d): %+v", x, y, c)
					}
				}
			}
		})
	}
}
