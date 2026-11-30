package client

import (
	"slices"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/RESPRiT/trex/internal/layout"
	"github.com/RESPRiT/trex/internal/render"
)

func pal(n uint32) render.Color { return render.Color{Kind: render.ColorPalette, V: n} }

func TestParseStyle(t *testing.T) {
	for _, tc := range []struct {
		in      string
		want    render.Style
		ignored []string
	}{
		{"bg=red,fg=colour33", render.Style{Fg: pal(33), Bg: pal(1)}, nil},
		{"fg=#ff8000 bg=brightblue", render.Style{Fg: render.Color{Kind: render.ColorRGB, V: 0xff8000}, Bg: pal(12)}, nil},
		{"bg=themegreen,fg=themeblack", render.Style{Fg: pal(0), Bg: pal(2)}, nil},
		{"bg=red,bold,reverse,nobold", render.Style{Bg: pal(1), Attrs: render.AttrInverse}, nil},
		{"fg=red,default", render.Style{}, nil},
		{"bg=red,align=left,range=left", render.Style{Bg: pal(1)}, []string{"align=left", "range=left"}},
		{"bg=red,#{session_name}", render.Style{Bg: pal(1)}, []string{"#{session_name}"}}, // left unexpanded
		{"bg=orange", render.Style{}, []string{"bg=orange"}},
	} {
		got, ign := parseStyle(tc.in)
		if got != tc.want || !slices.Equal(ign, tc.ignored) {
			t.Errorf("%q: %+v ignoring %q, want %+v ignoring %q", tc.in, got, ign, tc.want, tc.ignored)
		}
	}
}

// status-bg and status-fg, unless default, win over status-style's
// colours whichever was set last (tmux 3.8, measured); none set is nil.
func TestStatusStyleInterplay(t *testing.T) {
	c, _ := testClient(t, "")
	if c.statusStyle != nil {
		t.Fatal("a style with nothing set")
	}
	steps := []struct {
		line string
		want render.Style
	}{
		{"set -g status-bg red", render.Style{Fg: pal(0), Bg: pal(1)}},
		{"set -g status-style bg=yellow", render.Style{Bg: pal(1)}},
		{"set -g status-bg default", render.Style{Bg: pal(3)}},
		{"set -g status-fg colour33", render.Style{Fg: pal(33), Bg: pal(3)}},
		{"set -g status-style fg=#ff0000,bg=yellow,bold", render.Style{Fg: pal(33), Bg: pal(3), Attrs: render.AttrBold}},
		{"set -gu status-fg", render.Style{Fg: render.Color{Kind: render.ColorRGB, V: 0xff0000}, Bg: pal(3), Attrs: render.AttrBold}},
	}
	for _, s := range steps {
		mustRun(t, c, s.line)
		if c.statusStyle == nil || *c.statusStyle != s.want {
			t.Errorf("%s: %+v, want %+v", s.line, c.statusStyle, s.want)
		}
		if m := c.statusModel(); m.Style != c.statusStyle {
			t.Errorf("%s: the model's style isn't it", s.line)
		}
	}
	mustRun(t, c, "set -gu status-style")
	if c.statusStyle != nil {
		t.Errorf("all unset: %+v", c.statusStyle)
	}
}

// status off gives the panes the status row; a message and the prompt
// take it back over the panes while they show; the pending prefix
// doesn't show. status-position top puts the row at the top, the panes,
// help and the viewer under it.
func TestStatusRow(t *testing.T) {
	c, _ := testClient(t, "ctrl+b")
	addDrawer(t, c)
	if a := c.lay.Area; a != (layout.Rect{W: 40, H: 9}) || c.statusRow() != 9 {
		t.Fatalf("default: area %+v, row %d", a, c.statusRow())
	}
	mustRun(t, c, "set -g status off")
	if a := c.lay.Area; a != (layout.Rect{W: 40, H: 10}) || c.statusRow() != -1 || c.lay.Panes[0].Rect.H != 10 {
		t.Fatalf("off: area %+v, row %d, panes %+v", a, c.statusRow(), c.lay.Panes)
	}
	rows := frameRows(t, c)
	if strings.Contains(rows[9], "[work]") {
		t.Errorf("off: row 9 %q", rows[9])
	}
	press(c, "ctrl+b")
	if rows := frameRows(t, c); strings.Contains(rows[9], "^B") || strings.Contains(rows[9], "C-b") {
		t.Errorf("off: the prefix shows: %q", rows[9])
	}
	press(c, "Escape")
	c.flash("hello")
	if rows := frameRows(t, c); !strings.HasPrefix(rows[9], "hello") {
		t.Errorf("off: message row %q", rows[9])
	}
	c.message = ""
	openPrompt(t, c, "command-prompt")
	if rows := frameRows(t, c); !strings.HasPrefix(rows[9], ":") {
		t.Errorf("off: prompt row %q", rows[9])
	}
	press(c, "Escape")

	mustRun(t, c, "set -g status on", "set -g status-position top")
	if a := c.lay.Area; a != (layout.Rect{Y: 1, W: 40, H: 9}) || c.lay.Panes[0].Rect.Y != 1 {
		t.Fatalf("top: area %+v, panes %+v", a, c.lay.Panes)
	}
	rows = frameRows(t, c)
	if !strings.HasPrefix(rows[0], "[work] 0:one*") || strings.Contains(rows[9], "[work]") {
		t.Errorf("top: rows 0 %q, 9 %q", rows[0], rows[9])
	}
	c.flash("hello")
	if rows := frameRows(t, c); !strings.HasPrefix(rows[0], "hello") {
		t.Errorf("top: message row %q", rows[0])
	}
	c.message = ""
	openPrompt(t, c, "command-prompt")
	if rows := frameRows(t, c); !strings.HasPrefix(rows[0], ":") {
		t.Errorf("top: prompt row %q", rows[0])
	}
	press(c, "Escape")
	mustRun(t, c, "list-keys -N")
	rows = frameRows(t, c)
	if !strings.HasPrefix(rows[0], "[work]") || !strings.HasSuffix(strings.TrimRight(rows[1], " "), "]") {
		t.Errorf("top: help rows 0 %q, 1 %q", rows[0], rows[1])
	}
	press(c, "q")

	mustRun(t, c, "set -g status-position top", "set -g status off")
	c.flash("hi")
	if rows := frameRows(t, c); !strings.HasPrefix(rows[0], "hi") {
		t.Errorf("off and top: message row %q", rows[0])
	}
}

// Clicks and the wheel on the status row hit it at the top; with status
// off that row is the panes'.
func TestStatusRowMouse(t *testing.T) {
	c, rec := mouseClient(t)
	mustRun(t, c, "set -g status-position top")
	redraw(t, c)
	rec.calls = nil
	click(c, 15, 0, left, 0) // "1:zsh" on row 0
	// The switch is trex's alone: w1's pane sized, no call.
	checkCalls(t, "click on 1:zsh at the top", rec.calls, resizeB1)
	if c.win != "w1" {
		t.Errorf("click on 1:zsh at the top shows %s", c.win)
	}
	setWin(c, "w0")
	rec.calls = nil
	c.handleInput(uv.MouseWheelEvent{X: 15, Y: 0, Button: uv.MouseWheelDown})
	checkCalls(t, "wheel on the status row", rec.calls)
	if c.win != "w1" {
		t.Errorf("wheel on the status row shows %s", c.win)
	}
	if h := c.hit(5, 9); h.Kind == hitStatus {
		t.Error("row 9 is the status line with it at the top")
	}

	mustRun(t, c, "set -g status off")
	redraw(t, c)
	for _, y := range []int{0, 9} {
		if h := c.hit(5, y); h.Kind == hitStatus || h.Block == "" {
			t.Errorf("status off: row %d hits %+v", y, h)
		}
	}
}

// At the prompt, what trex doesn't take is a message.
func TestStatusStylePromptMessage(t *testing.T) {
	c, _ := testClient(t, "")
	for line, want := range map[string]string{
		"set -g status-bg SlateBlue":      "status-bg: trex ignores SlateBlue",
		`set -g status-style "fg=nosuch"`: "status-style not applied: trex can't take fg=nosuch",
		"set -g status 2":                 "status 2: trex shows one status line",
	} {
		c.message = ""
		mustRun(t, c, line)
		if c.message != want {
			t.Errorf("%s: message %q, want %q", line, c.message, want)
		}
	}
}

// From a config file at startup: the options apply, and what trex
// doesn't take is a skip line, one for a style; show-options shows them.
func TestStatusOptionsConfig(t *testing.T) {
	home := configHome(t, map[string]string{".tmux.conf": strings.Join([]string{
		"set -g status 3",
		"set -g status-position top",
		"set -g status-style 'bg=blue,#{?client_prefix,red,blue},align=left'",
		"set -g status-fg orange",
		"set -g status-left '#S'",
	}, "\n") + "\n"})
	c, _ := configClient(t, Options{}, defaultPaths(home)...)
	want := []string{
		"~/.tmux.conf:1: status 3: trex shows one status line",
		"~/.tmux.conf:4: status-fg: trex ignores orange",
		"~/.tmux.conf:5: status-left: no effect in trex",
	}
	if got := msgTexts(c, true); !slices.Equal(got, want) {
		t.Errorf("skips\n%s", strings.Join(got, "\n"))
	}
	// status-style, with a format, is judged when drawn: not applied at
	// all, its default look, and one skip line.
	c.statusModel()
	if got := msgTexts(c, true); len(got) != len(want)+1 || got[len(got)-1] != "status-style not applied: unsupported format: #{client_prefix}" {
		t.Errorf("after a frame, skips\n%s", strings.Join(got, "\n"))
	}
	if !c.statusOn() || !c.statusTop() || c.statusStyle == nil || *c.statusStyle != statusDefault {
		t.Errorf("on %v top %v style %+v", c.statusOn(), c.statusTop(), c.statusStyle)
	}
	mustRun(t, c, "show -g status", "show -g status-position")
	for _, l := range []string{"show -g status", "show -g status-position", "show -g status-style", "show -g status-fg"} {
		mustRun(t, c, l)
		name := strings.TrimPrefix(l, "show -g ")
		val := map[string]string{"status": "3", "status-position": "top", "status-style": `"bg=blue,#{?client_prefix,red,blue},align=left"`, "status-fg": "orange"}[name]
		if h := openedHelp(t, c); !hasLine(h, name, val) {
			t.Errorf("%s: %+v", l, h.raw)
		}
	}
}
