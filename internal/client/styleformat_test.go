package client

import (
	"bytes"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/RESPRiT/trex/internal/render"
)

// exampleStyle is a status-style that colours the bar by whether this
// client's terminal is in a user option's list.
const exampleStyle = `set -g status-style "bg=#{?#{m:* #{client_tty} *,#{@remote-clients}},colour114,colour117},fg=colour232"`

// The formats the expander takes give what tmux 3.8 gives for them, each
// result measured with display-message -p on a private server (client_tty
// empty there, as for a client tmux has no terminal for).
func TestFormatMeasured(t *testing.T) {
	c, _ := testClient(t, "")
	type row struct{ s, want string }
	check := func(rows []row) {
		t.Helper()
		for _, r := range rows {
			got, err := c.condFormat(r.s, "b0")
			if got != r.want || err != nil {
				t.Errorf("%q: %q, %v; want %q (tmux)", r.s, got, err, r.want)
			}
		}
	}
	check([]row{
		{"#{client_tty}x", "x"},
		{"#{?client_tty,T,F}", "F"},
		{"#{m:*,#{client_tty}}", "1"},
		{"#{@remote-clients}", ""},
		{"#{@nosuch}", ""},
		{"a#{@nosuch}b", "ab"},
		{"#{?#{m:* #{client_tty} *,#{@remote-clients}},colour114,colour117}", "colour117"},
		// Escapes, and a # that is itself.
		{"x#,y", "x,y"},
		{"##", "#"},
		{"x#}y", "x}y"},
		{"#0 #9 #a #z #. #漢 #-", "#0 #9 #a #z #. #漢 #-"},
		{"#A #B #C #E #G #Z #b #c #d #e #f #y", "#A #B #C #E #G #Z #b #c #d #e #f #y"},
		// Comparison: the second argument runs to the }.
		{"#{==:a,a}", "1"}, {"#{==:a,b}", "0"}, {"#{!=:a,b}", "1"}, {"#{!=:a,a}", "0"},
		{"#{==:,}", "1"}, {"#{==:a,a,b}", "0"}, {"#{!=:a,a,b}", "1"},
		{"#{==:a#,b,a#,b}", "1"}, {"#{==:a,b,c}", "0"},
		// Boolean operators.
		{"#{&&:1,1}", "1"}, {"#{&&:1,0}", "0"}, {"#{&&:1,}", "0"}, {"#{&&:1,1,1}", "1"},
		{"#{&&:1,1,0}", "0"}, {"#{||:0,0}", "0"}, {"#{||:0,1}", "1"}, {"#{||:0,0,1}", "1"},
		{"#{||:,}", "0"}, {"#{&&:1}", "1"}, {"#{&&:}", "0"}, {"#{||:1}", "1"}, {"#{&&:1,1#,1}", "1"},
		{"#{!:1}", "0"}, {"#{!:0}", "1"}, {"#{!:}", "1"}, {"#{!:abc}", "0"}, {"#{!!:abc}", "1"},
		{"#{!:1,0}", "0"},
		{"#{?#{&&:1,#{==:a,a}},y,n}", "y"},
		// fnmatch.
		{"#{m:a*,abc}", "1"}, {"#{m:A*,abc}", "0"}, {"#{m/i:A*,abc}", "1"},
		{"#{m:a?c,abc}", "1"}, {"#{m:a?c,abbc}", "0"},
		{"#{m:[ab]c,bc}", "1"}, {"#{m:[!ab]c,bc}", "0"}, {"#{m:[!ab]c,xc}", "1"}, {"#{m:[^ab]c,xc}", "1"},
		{`#{m:a\*c,a*c}`, "1"}, {`#{m:a\*c,abc}`, "0"}, {`#{m:\a,a}`, "1"},
		{"#{m:*,}", "1"}, {"#{m:,}", "1"}, {"#{m:abc,abc}", "1"}, {"#{m:ab,abc}", "0"},
		{"#{m:a/b,a/b}", "1"}, {"#{m:a*,a/b}", "1"}, {"#{m:.b,.b}", "1"}, {"#{m:*b,.b}", "1"},
		{"#{m:*/*,a/b/c}", "1"}, {"#{m:a*c,a/c}", "1"},
		{"#{m:[a-c]x,bx}", "1"}, {"#{m:[z-a]x,bx}", "0"},
		{"#{m:[[:digit:]]x,5x}", "1"}, {"#{m:[[:upper:]]x,Ax}", "1"}, {"#{m:[[:foo:]]x,ax}", "0"},
		{"#{m/i:[[:upper:]]x,ax}", "0"}, {"#{m/i:[A-C]x,bx}", "1"},
		{"#{m:[]]x,]x}", "1"}, {"#{m:[!]]x,ax}", "1"}, {`#{m:[\]]x,]x}`, "1"},
		{`#{m:[a\-z]x,-x}`, "1"}, {`#{m:[a\-z]x,bx}`, "0"}, {"#{m:[a-]x,-x}", "1"},
		{"#{m:é?,éa}", "1"}, {"#{m:?,é}", "1"}, {"#{m:a##b,a#b}", "1"},
		{"#{m:a#,b,a#,b}", "1"}, {"#{m:a#,*,a,b}", "1"},
		{"#{m:a,b,c}", "0"}, {"#{m:a*,abc,x}", "1"}, {"#{m:*c,abc,x}", "0"}, {"#{m:abc,abc,x}", "0"},
		{"#{m:#{?#{==:a,a},a*,b*},abc}", "1"},
		// Regular expressions.
		{"#{m/r:^a.c$,abc}", "1"}, {"#{m/r:B,abc}", "0"}, {"#{m/ri:B,abc}", "1"}, {"#{m/ir:B,abc}", "1"},
		{"#{m/ri:^B,abc}", "0"}, {"#{m/r:a|b,b}", "1"}, {"#{m/r:^(a|b)+$,abba}", "1"},
		// Conditionals.
		{"#{?,yes,no}", "no"},
		{"#{?@unset,yes,no}", "no"},
		{"#{?#{==:a,a},y,n}", "y"}, {"#{?#{==:a,b},y,n}", "n"},
		{"#{?#{==:a,a},y}", "y"}, {"#{?#{==:a,b},y}", ""},
		{"#{?#{==:a,a},x#{?#{==:a,a},{,}y,z}", "x{y"},
		{"#{?#{==:a,a},a#,b,c}", "a,b"}, {"#{?#{==:a,b},a#,b,c}", "c"},
		{"#{?#{==:a,a},a#}b,c}", "a}b"}, {"#{?#{==:a,a},a}b,c}", "ab,c}"}, {"#{?#{==:a,a},a{b,c}", "a{b"},
		{"#{?#{==:a,b},a,#{==:a,a},b,c}", "b"}, {"#{?#{==:a,b},a,#{==:a,b},b,c}", "c"},
		{"#{?#{==:a,a},#{?#{==:b,b},in1,in2},out}", "in1"},
		{"#{?#{==:a,a},(,)}", "("},
		{"#{?#{==:a,a},a##b,c}", "a#b"},
		{"#{?#{==:a,a},,c}", ""}, {"#{?#{==:a,b},b,}", ""},
		{"#{?#{==:a,b}x,y,n}", "y"}, {"#{?x#{==:a,b},y,n}", "y"},
		// Unterminated: what came before stands.
		{"a#{?#{==:a,a},b,c", "a"}, {"a#{==:a,a", "a"},
	})
	mustRun(t, c, "set -g @flag 1", "set -g @n '#{session_name}'")
	check([]row{
		{"#{?@flag,yes,no}", "yes"}, {"#{?#{@flag},yes,no}", "yes"}, {"#{==:#{@flag},1}", "1"},
		{"#{?#{==:#{@flag},1},colour114,colour117}", "colour114"},
		{"#{@n}", "#{session_name}"}, // a user option's value isn't expanded
		{"#{?#{@n},y,n}", "y"},
		{"#{?#{==:a,a},#{@n},c}", "#{session_name}"},
	})
	mustRun(t, c, "set -g @remote-clients ' /dev/ttys999 '")
	check([]row{
		{"#{@remote-clients}", " /dev/ttys999 "},
		{"#{m:* /dev/ttys999 *,#{@remote-clients}}", "1"},
		{"#{m:*/ttys999 *,#{@remote-clients}}", "1"},
		{"#{m:* /dev/ttys998 *,#{@remote-clients}}", "0"},
	})
	mustRun(t, c, "set -g @remote-clients ' /dev/ttys001 /dev/ttys002 '")
	check([]row{{"#{m:* /dev/ttys002 *,#{@remote-clients}}", "1"}})
	// A condition's truth: false only for "" and "0".
	for v, want := range map[string]string{"0": "F F 1 0 0", "00": "T T 0 1 1", "": "F F 1 0 0",
		" ": "T T 0 1 1", "x": "T T 0 1 1", "01": "T T 0 1 1", "1": "T T 0 1 1"} {
		mustRun(t, c, "set -g @v '"+v+"'")
		check([]row{{"#{?@v,T,F} #{?#{@v},T,F} #{!:#{@v}} #{&&:#{@v},1} #{||:#{@v},0}", want}})
	}
}

// What trex refuses where tmux gives a value (shown): a shell command,
// a variable trex doesn't know, malformed items, and an unclosed [ whose
// meaning depends on the C library.
func TestFormatRefused(t *testing.T) {
	c, _ := testClient(t, "")
	for s, tmux := range map[string]string{
		"#(echo hi)":                   "",
		"#{?1,#(echo hi),no}":          "no",
		"#{nosuchvar}":                 "",
		"#{?nosuchvar,yes,no}":         "no",
		"#{?1,yes,no}":                 "no", // the variable 1
		"#{m:[,[}":                     "0",
		"#{m:a[b,a[b}":                 "0",
		"#{m/r:(,x}":                   "0",
		"#{m:abc}":                     "",
		"#{==:a}":                      "",
		"#{?#{==:a,a}}":                "1",
		"#{E:@nosuch}":                 "",
		"#S":                           "m",
		"#{m/x:a*,abc}":                "1",
		"#{session_name}":              "m",
		"#{?0,a,b}":                    "b",
		"#{?#{==:a,a},a,#{nosuchvar}}": "a",
	} {
		if got, err := c.condFormat(s, "b0"); err == nil {
			t.Errorf("%q: %q, no error (tmux gives %q)", s, got, tmux)
		}
	}
	// Without a client (a config's %if), a user option and client_tty
	// aren't known; their shape is.
	var none *Client
	if err := checkCondFormat("#{@a#{pane_in_mode}}"); err == nil {
		t.Error("#{@a#{pane_in_mode}}'s shape: no error")
	}
	for _, s := range []string{"#{@x}", "#{client_tty}", "#{?@x,a,b}"} {
		if _, err := none.condFormat(s, ""); err == nil {
			t.Errorf("%q without a client: no error", s)
		}
		if err := checkCondFormat(s); err != nil {
			t.Errorf("%q's shape: %v", s, err)
		}
	}
}

// client_tty is the outer terminal's path.
func TestFormatClientTTY(t *testing.T) {
	c, _ := testClient(t, "")
	c.opts.tty = "/dev/pts/7"
	if got, err := c.condFormat("#{client_tty}", ""); got != "/dev/pts/7" || err != nil {
		t.Errorf("client_tty: %q, %v", got, err)
	}
}

// server_host is the server's label or host, with or without a client and
// for a shape check, and a config's %if can test it.
func TestFormatServerHost(t *testing.T) {
	t.Cleanup(func() { SetServerHost("") })
	src := `set -g @style local
%if "#{server_host}"
set -g @style remote
%endif
`
	for _, tc := range []struct{ host, style string }{{"", "local"}, {"moon", "remote"}} {
		SetServerHost(tc.host)
		home := configHome(t, map[string]string{".tmux.conf": src})
		c, _ := configClient(t, Options{}, defaultPaths(home)...)
		if got := c.opt.String("@style"); got != tc.style {
			t.Errorf("host %q: @style = %q, want %q", tc.host, got, tc.style)
		}
		if c.message != "" {
			t.Errorf("host %q: message %q", tc.host, c.message)
		}
		// The status line names the session as trex attach takes it.
		c.view.Label = "work"
		want := "work"
		if tc.host != "" {
			want += "@" + tc.host
		}
		if got := c.statusModel().Session; got != want {
			t.Errorf("host %q: status session %q, want %q", tc.host, got, want)
		}
		var none *Client
		for _, c := range []*Client{c, none} {
			if got, err := c.condFormat("#{server_host}", ""); got != tc.host || err != nil {
				t.Errorf("server_host: %q, %v; want %q", got, err, tc.host)
			}
		}
	}
	if err := checkCondFormat("#{server_host}"); err != nil {
		t.Error(err)
	}
}

// The example: with the user option unset the bar is colour117 under
// colour232; once the list has this client's terminal it is colour114,
// with status-style not set again; out of the list, colour117 again.
func TestStatusStyleExample(t *testing.T) {
	c, _ := testClient(t, "")
	c.opts.tty = "/dev/pts/7"
	mustRun(t, c, exampleStyle)
	want := func(bg uint32) {
		t.Helper()
		m := c.statusModel()
		if w := (render.Style{Fg: pal(232), Bg: pal(bg)}); m.Style == nil || *m.Style != w {
			t.Errorf("style %+v, want %+v", m.Style, w)
		}
	}
	want(117)
	c.dirty = false
	mustRun(t, c, "set -g @remote-clients ' /dev/pts/3 /dev/pts/7 '")
	if !c.dirty {
		t.Error("setting a user option doesn't redraw")
	}
	want(114)
	mustRun(t, c, "set -g @remote-clients ' /dev/pts/3 '")
	want(117)
	mustRun(t, c, "set -gu @remote-clients")
	want(117)
	if got := msgTexts(c, true); len(got) != 0 {
		t.Errorf("skips: %q", got)
	}
}

// The status row carries the style's background across its full width,
// and the terminal is sent it.
func TestStatusStyleFullWidth(t *testing.T) {
	c, _ := testClient(t, "")
	addDrawer(t, c)
	mustRun(t, c, exampleStyle)
	f, err := c.frame()
	if err != nil {
		t.Fatal(err)
	}
	y := c.statusRow()
	for x := range f.W {
		if cell := f.At(x, y); cell.Style.Bg != pal(117) {
			t.Fatalf("cell %d of the status row: %+v", x, cell)
		}
	}
	var out bytes.Buffer
	if err := render.New(&out).Draw(f); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); !strings.Contains(s, "48;5;117") || !strings.Contains(s, "38;5;232") {
		t.Errorf("the terminal got %q", s)
	}
}

// A format reading the focused pane's state is expanded for each frame.
func TestStatusStylePaneState(t *testing.T) {
	c, _ := testClient(t, "")
	mustRun(t, c, `set -g status-style "bg=#{?pane_in_mode,colour1,colour2}"`)
	if m := c.statusModel(); m.Style == nil || m.Style.Bg != pal(2) {
		t.Errorf("not in a mode: %+v", m.Style)
	}
	c.paneModes["b0"] = &fakePaneMode{table: "copy-mode-vi"}
	if m := c.statusModel(); m.Style == nil || m.Style.Bg != pal(1) {
		t.Errorf("in a mode: %+v", m.Style)
	}
}

// A style trex can't take whole isn't applied at all: status-style keeps
// the last value it took, or its default, and says so once.
func TestStatusStyleWhole(t *testing.T) {
	c, _ := testClient(t, "")
	for line, msg := range map[string]string{
		`set -g status-style "bg=colour114,fg=bogus"`:                       "status-style not applied: trex can't take fg=bogus",
		`set -g status-style "bg=colour114,fg=colour1,align=left"`:          "status-style not applied: trex can't take align=left",
		`set -g status-style "bg=#(echo colour114),fg=colour1"`:             "status-style not applied: unsupported format: #(",
		`set -g status-style "bg=#{?#(true),colour114,colour1}"`:            "status-style not applied: unsupported format: #(",
		`set -g status-style "bg=#{?client_prefix,colour114,colour1}"`:      "status-style not applied: unsupported format: #{client_prefix}",
		`set -g status-style "bg=#{?#{==:a,a},colour114,colour1},fg=bogus"`: "status-style not applied: trex can't take fg=bogus (expanded: bg=colour114,fg=bogus)",
		`set -g status-style "bg=#{?#{==:a,a},colour114,colour1"`:           "status-style not applied: unterminated format",
		`set -g status-style "bg=#{?#{==:a,a},#D70000,colour1},fg=colour1"`: "status-style not applied: unsupported format: #D",
	} {
		mustRun(t, c, `set -g status-style "bg=colour117,fg=colour232"`)
		c.statusModel()
		c.message, c.confMsgs = "", nil
		mustRun(t, c, line)
		// One with #{ is judged when drawn: a skip line, no message.
		formatted := strings.Contains(line, "#{")
		if want := map[bool]string{false: msg}[formatted]; c.message != want {
			t.Errorf("%s: message %q, want %q", line, c.message, want)
		}
		if m := c.statusModel(); m.Style == nil || *m.Style != (render.Style{Fg: pal(232), Bg: pal(117)}) {
			t.Errorf("%s: %+v, want the last value taken", line, m.Style)
		}
		if got, want := msgTexts(c, true), map[bool][]string{true: {msg}}[formatted]; !slices.Equal(got, want) {
			t.Errorf("%s: skips %q, want %q", line, got, want)
		}
	}
	// From the default: the default; status-bg still applies over it.
	mustRun(t, c, "set -gu status-style", `set -g status-style "bg=colour114,fg=bogus"`)
	if m := c.statusModel(); m.Style == nil || *m.Style != statusDefault {
		t.Errorf("from the default: %+v", m.Style)
	}
	mustRun(t, c, "set -g status-bg red")
	if m := c.statusModel(); m.Style == nil || *m.Style != (render.Style{Fg: pal(0), Bg: pal(1)}) {
		t.Errorf("status-bg over it: %+v", m.Style)
	}
	// A literal #rrggbb isn't expanded without a format beside it.
	mustRun(t, c, "set -gu status-bg", `set -g status-style "bg=#D70000,fg=colour1"`)
	if m := c.statusModel(); m.Style == nil || m.Style.Bg != (render.Color{Kind: render.ColorRGB, V: 0xd70000}) {
		t.Errorf("bg=#D70000: %+v", m.Style)
	}
}

// When a user option turns a format's result into something trex can't
// take, the frame keeps the last style and adds one skip line to
// show-messages, not one per frame; a good value again applies.
func TestStatusStyleWholeLive(t *testing.T) {
	c, _ := testClient(t, "")
	mustRun(t, c, "set -g @c colour117", `set -g status-style "bg=#{@c},fg=colour232"`)
	good := render.Style{Fg: pal(232), Bg: pal(117)}
	if m := c.statusModel(); m.Style == nil || *m.Style != good {
		t.Fatalf("good: %+v", m.Style)
	}
	mustRun(t, c, "set -g @c bogus")
	for range 3 {
		if m := c.statusModel(); m.Style == nil || *m.Style != good {
			t.Errorf("bogus: %+v", m.Style)
		}
	}
	want := []string{"status-style not applied: trex can't take bg=bogus (expanded: bg=bogus,fg=colour232)"}
	if got := msgTexts(c, true); !slices.Equal(got, want) {
		t.Errorf("skips %q, want %q", got, want)
	}
	mustRun(t, c, "set -g @c colour114")
	if m := c.statusModel(); m.Style == nil || m.Style.Bg != pal(114) {
		t.Errorf("good again: %+v", m.Style)
	}
}

// From a config file: the example applies, and a style trex can't take
// is one skip line, the bar keeping its default look.
func TestStatusStyleConfig(t *testing.T) {
	home := configHome(t, map[string]string{".tmux.conf": strings.Join([]string{
		exampleStyle,
		`set -g pane-active-border-style "fg=#{?#{m:* #{client_tty} *,#{@remote-clients}},colour114,colour117}"`,
	}, "\n") + "\n"})
	c, _ := configClient(t, Options{}, defaultPaths(home)...)
	if c.statusStyle == nil || *c.statusStyle != (render.Style{Fg: pal(232), Bg: pal(117)}) {
		t.Errorf("example: %+v", c.statusStyle)
	}
	if bs := c.frameBorders(); bs.active != (render.Style{Fg: pal(117)}) {
		t.Errorf("active border: %+v", bs.active)
	}
	if got := msgTexts(c, true); len(got) != 0 {
		t.Errorf("skips %q", got)
	}

	home = configHome(t, map[string]string{".tmux.conf": `set -g status-style "bg=#{?client_prefix,colour114,colour117},fg=colour232"` + "\n"})
	c, _ = configClient(t, Options{}, defaultPaths(home)...)
	if c.statusStyle == nil || *c.statusStyle != statusDefault {
		t.Errorf("unsupported: %+v", c.statusStyle)
	}
	// Judged when drawn, once.
	if got := msgTexts(c, true); len(got) != 0 {
		t.Errorf("skips before a frame %q", got)
	}
	want := []string{"status-style not applied: unsupported format: #{client_prefix}"}
	for range 2 {
		c.statusModel()
		if got := msgTexts(c, true); !slices.Equal(got, want) {
			t.Errorf("after a frame, skips %q", got)
		}
	}
}

// A formatted status-style reading a user option a later line sets is
// not reported as not applied: from a config file, source-file and the
// prompt.
func TestStatusStyleSetLater(t *testing.T) {
	lines := []string{`set -g status-style "bg=#{@c},fg=colour232"`, "set -g @c colour114"}
	home := configHome(t, map[string]string{".tmux.conf": strings.Join(lines, "\n") + "\n"})
	c, _ := configClient(t, Options{}, defaultPaths(home)...)
	check := func(how string) {
		t.Helper()
		if m := c.statusModel(); m.Style == nil || *m.Style != (render.Style{Fg: pal(232), Bg: pal(114)}) {
			t.Errorf("%s: %+v", how, m.Style)
		}
		if got := msgTexts(c, true); len(got) != 0 {
			t.Errorf("%s: skips %q", how, got)
		}
		if c.message != "" {
			t.Errorf("%s: message %q", how, c.message)
		}
	}
	check("config")
	mustRun(t, c, "set -gu @c", "source-file ~/.tmux.conf")
	check("source-file")
	mustRun(t, c, "set -gu @c")
	mustRun(t, c, lines...)
	check("prompt")
}

// A status-style message filtered out by a status-fg change is still
// reported by the next frame; good, bad, good, the same bad reports twice.
func TestStatusStyleSkipNotSwallowed(t *testing.T) {
	c, _ := testClient(t, "")
	mustRun(t, c, "set -g @c colour117", `set -g status-style "bg=#{@c},fg=colour232"`)
	c.statusModel()
	mustRun(t, c, "set -g @c bogus", "set -g status-fg red")
	m := c.statusModel()
	if m.Style == nil || *m.Style != (render.Style{Fg: pal(1), Bg: pal(117)}) {
		t.Errorf("style %+v", m.Style)
	}
	bad := "status-style not applied: trex can't take bg=bogus (expanded: bg=bogus,fg=colour232)"
	if got := msgTexts(c, true); !slices.Equal(got, []string{bad}) {
		t.Errorf("skips %q", got)
	}
	mustRun(t, c, "set -gu status-fg", "set -g @c colour114")
	c.statusModel()
	mustRun(t, c, "set -g @c bogus")
	c.statusModel()
	c.statusModel()
	if got := msgTexts(c, true); !slices.Equal(got, []string{bad, bad}) {
		t.Errorf("good, bad, good, bad: skips %q", got)
	}
}

// ttyPath finds nothing for what is no terminal.
func TestTTYPathNone(t *testing.T) {
	if p := ttyPath(nil); p != "" {
		t.Errorf("nil: %q", p)
	}
	f, err := os.CreateTemp(t.TempDir(), "x")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if p := ttyPath(f); p != "" {
		t.Errorf("a file: %q", p)
	}
}

// fnmatch's cost is bounded by pattern times string.
func TestFnmatchBounded(t *testing.T) {
	start := time.Now()
	ok, err := fnmatch(strings.Repeat("*a", 100)+"b", strings.Repeat("a", 20000), false)
	if ok || err != nil {
		t.Errorf("%v, %v", ok, err)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("took %v", d)
	}
}

// A match past maxMatchWork is refused, at once, from a format: for
// fnmatch the slow shape is * then a long literal that mismatches at the
// end; a regular expression is charged its compiled program, so counted
// repetition (a{1000}) can't run long on a long string, nor compile long
// many times over on short ones. The matches of one expansion share the
// budget; at the budget a match is taken.
func TestMatchBudget(t *testing.T) {
	c, _ := testClient(t, "")
	setS := func(n int) { mustRun(t, c, "set -g @s "+strings.Repeat("a", n)) }
	const tooLong = "too long to match"
	refused := func(s, why string) {
		t.Helper()
		start := time.Now()
		_, err := c.condFormat(s, "b0")
		if d := time.Since(start); d > 100*time.Millisecond {
			t.Errorf("%.50q took %v", s, d)
		}
		if err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%.50q: %v", s, err)
		}
		// The shape check, without the user option, takes what only the
		// option's length makes too costly.
		if err := checkCondFormat(s); strings.Contains(s, "#{@s}") && why == tooLong && err != nil {
			t.Errorf("%.50q's shape: %v", s, err)
		}
	}
	setS(80000)
	refused("#{m:*"+strings.Repeat("a", 40000)+"b,#{@s}}", tooLong)
	refused("#{m:*[a-z]b,#{@s}}#{m:*aaaab,#{@s}}", tooLong) // each alone fits
	refused("#{m/r:"+strings.Repeat("a*", 20000)+"b,#{@s}}", "longer than 256 bytes")
	// Counted repetition, each measured slow when charged by pattern
	// length (0.65 to 2.3 s).
	setS(124999)
	refused("#{m/r:a{1000#}b,#{@s}}", tooLong)
	setS(99999)
	refused(`#{m/r:\pL{1000#}b,#{@s}}`, tooLong)
	setS(17542)
	refused("#{m/r:"+strings.Repeat("a{1000#}", 8)+"b,#{@s}}", tooLong)
	refused(strings.Repeat("#{m/r:a{1000#},a}", 60000), tooLong)
	// Compiling is charged on an empty string too.
	refused(strings.Repeat("#{m/r:a{1000#},}", 40), tooLong)
	// An empty pattern or string still costs its other side.
	a := strings.Repeat("a", 600000)
	refused("#{m:"+a+",}#{m:"+a+",}", tooLong)
	refused("#{m:,"+a+"}#{m:,"+a+"}", tooLong)
	// At the budget exactly: taken; one more: refused.
	setS(125000)
	if got, err := c.condFormat("#{m:*aaaaaab,#{@s}}", "b0"); got != "0" || err != nil {
		t.Errorf("at the budget: %q, %v", got, err)
	}
	setS(125001)
	refused("#{m:*aaaaaab,#{@s}}", tooLong)
	// A config's %if refuses it too.
	if _, err := (*Client)(nil).condFormat("#{m:*"+strings.Repeat("a", 2000)+"b,"+strings.Repeat("a", 2000)+"}", ""); err == nil {
		t.Error("%if: no error")
	}
}

// A formatted status-style set at the prompt that can't be applied is
// flashed by the first frame, once; from a config file it is one
// show-messages line and no message. Setting it again (changed) reports
// again.
func TestStatusStyleFlash(t *testing.T) {
	const line = `set -g status-style "bg=#{@nosuch}x"`
	const msg = "status-style not applied: trex can't take bg=x (expanded: bg=x)"
	c, _ := testClient(t, "")
	mustRun(t, c, line)
	if c.message != "" {
		t.Errorf("before a frame: message %q", c.message)
	}
	c.statusModel()
	if c.message != msg {
		t.Errorf("after a frame: message %q, want %q", c.message, msg)
	}
	c.message = ""
	c.statusModel()
	if c.message != "" {
		t.Errorf("a second frame: message %q", c.message)
	}
	if got := msgTexts(c, true); !slices.Equal(got, []string{msg}) {
		t.Errorf("skips %q", got)
	}
	// Set again, to another value with the same result (the same value
	// is no change, which reports nothing, as for every option).
	mustRun(t, c, `set -g status-style "bg=#{@other}x"`)
	c.statusModel()
	if c.message != msg {
		t.Errorf("set again: message %q", c.message)
	}
	if got := msgTexts(c, true); !slices.Equal(got, []string{msg, msg}) {
		t.Errorf("set again: skips %q", got)
	}

	home := configHome(t, map[string]string{".tmux.conf": line + "\n"})
	c, _ = configClient(t, Options{}, defaultPaths(home)...)
	c.message = ""
	c.statusModel()
	c.statusModel()
	if c.message != "" {
		t.Errorf("config: message %q", c.message)
	}
	if got := msgTexts(c, true); !slices.Equal(got, []string{msg}) {
		t.Errorf("config: skips %q", got)
	}
}
