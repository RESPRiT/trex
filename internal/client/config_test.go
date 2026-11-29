package client

import (
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/RESPRiT/trex/internal/lineedit"
	"github.com/RESPRiT/trex/internal/render"
)

// configHome makes a scratch HOME with files (relative paths), sets
// HOME and XDG_CONFIG_HOME to it, and returns it.
func configHome(t *testing.T, files map[string]string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	for name, src := range files {
		p := filepath.Join(home, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

// configClient is testClient with config files read at startup, as
// cmd/trex reads them (LoadConfig) and newClient runs them.
func configClient(t *testing.T, opts Options, paths ...ConfigPath) (*Client, *fakeLink) {
	t.Helper()
	cfg, err := LoadConfig(paths)
	if err != nil {
		t.Fatal(err)
	}
	opts.Config = cfg
	c, err := newClient(opts)
	if err != nil {
		t.Fatal(err)
	}
	rec := newFakeLink()
	c.setLink(rec, "me")
	c.setSession(newSessionState("sess", testView()))
	for _, b := range []string{"b0", "b1", "b2"} {
		c.panes[b] = &paneState{}
	}
	c.r = &fakeScreen{}
	c.w, c.h = 40, 10
	c.applyView()
	pump(c)
	rec.calls = nil
	return c, rec
}

func msgTexts(c *Client, skip bool) []string {
	var out []string
	for _, m := range c.confMsgs {
		if m.skip == skip && !m.head {
			out = append(out, m.text)
		}
	}
	return out
}

const sampleConfig = `# A tmux.conf of the classic stanzas.
unbind C-b
set -g prefix C-a
bind C-a send-prefix

# Splits in the current directory.
bind | split-window -h -c "#{pane_current_path}"
bind - split-window -v -c "#{pane_current_path}"
unbind '"'
unbind %

# Vim-style pane keys.
bind h select-pane -L
bind j select-pane -D
bind k select-pane -U
bind l select-pane -R
bind -r H resize-pane -L 5
bind -r L resize-pane -R 5

set -g mouse on
set -g base-index 1
setw -g pane-base-index 1
set -sg escape-time 0
set -g history-limit 50000
set -g mode-keys vi
bind-key -T copy-mode-vi v send -X begin-selection
bind-key -T copy-mode-vi y send -X copy-pipe-and-cancel "pbcopy"

# Plugins.
set -g @plugin 'tmux-plugins/tpm'
set -g @plugin 'tmux-plugins/tmux-sensible'
run '~/.tmux/plugins/tpm/tpm'

if-shell 'uname | grep -q Darwin' 'set -g default-command "reattach-to-user-namespace -l $SHELL"'
%if "#{==:#{host},myhost}"
set -g status-right "on myhost"
%endif
bind v {
  split-window -h
  select-pane -L
}
bind r source-file ~/.tmux.conf \; display "reloaded"
new-window
set -g nosuchoption on
bind x nosuchcommand
`

// A realistic config through the real startup path: what binds, what is
// set, what is an error and what is skipped, and the reload binding.
func TestSampleConfig(t *testing.T) {
	home := configHome(t, map[string]string{".tmux.conf": sampleConfig})
	c, rec := configClient(t, Options{Titles: true}, defaultPaths(home)...)
	for _, tc := range []struct{ table, key, cmds string }{
		{"prefix", "C-a", "send-prefix"},
		{"prefix", "|", "split-window -h -c '#{pane_current_path}'"},
		{"prefix", "h", "select-pane -L"},
		{"prefix", "H", "resize-pane -L 5"},
		{"prefix", "L", "resize-pane -R 5"},
		{"prefix", "v", "split-window -h ; select-pane -L"},
		{"prefix", "r", "source-file " + filepath.Join(home, ".tmux.conf") + " ; display reloaded"},
		{"copy-mode-vi", "v", "send -X begin-selection"},
		{"copy-mode-vi", "y", "send -X copy-pipe-and-cancel pbcopy"},
	} {
		if b := c.binding(tc.table, tc.key); b == nil || b.Cmds.String() != tc.cmds {
			t.Errorf("%s %s: %+v, want %q", tc.table, tc.key, b, tc.cmds)
		}
	}
	for _, k := range []string{"C-b", `"`, "%"} {
		if c.binding("prefix", k) != nil {
			t.Errorf("%s still bound", k)
		}
	}
	if c.prefixName != "C-a" || !c.opts.Mouse || c.opt.String("@plugin") != "tmux-plugins/tmux-sensible" || c.opt.Number("base-index") != 1 {
		t.Errorf("prefix %q, mouse %v, @plugin %q, base-index %d", c.prefixName, c.opts.Mouse, c.opt.String("@plugin"), c.opt.Number("base-index"))
	}
	wantErrs := []string{
		"~/.tmux.conf:44: invalid option: nosuchoption",
		"~/.tmux.conf:45: unknown command: nosuchcommand",
	}
	if got := msgTexts(c, false); !slices.Equal(got, wantErrs) {
		t.Errorf("errors\n%s", strings.Join(got, "\n"))
	}
	wantSkips := []string{
		"~/.tmux.conf:23: escape-time: no effect in trex",
		"~/.tmux.conf:24: history-limit: no effect in trex",
		"~/.tmux.conf:32: not supported in trex: run-shell",
		"~/.tmux.conf:34: if-shell without -F runs a shell command: not supported in trex",
		"~/.tmux.conf:43: new-window: not run from a config file",
	}
	if got := msgTexts(c, true); !slices.Equal(got, wantSkips) {
		t.Errorf("skips\n%s", strings.Join(got, "\n"))
	}
	if c.confMsgs[0].text != "loaded ~/.tmux.conf: 2 errors, 5 skipped" || !c.confMsgs[0].head {
		t.Errorf("header %+v", c.confMsgs[0])
	}
	if c.message != "config: 2 errors (C-a : show-messages)" {
		t.Errorf("message %q", c.message)
	}
	checkCalls(t, "startup", rec.calls)

	// prefix r reloads: the same bindings, no new table, a header per
	// load, and the load's summary joins the binding's own message.
	tables := c.tables.Names()
	before := len(c.tables.Find("prefix").List())
	for range 2 {
		press(c, "C-a", "r")
		pump(c)
	}
	if got := len(c.tables.Find("prefix").List()); got != before || !slices.Equal(c.tables.Names(), tables) {
		t.Errorf("after reloads: %d prefix bindings (was %d), tables %v (was %v)", got, before, c.tables.Names(), tables)
	}
	heads := 0
	for _, m := range c.confMsgs {
		if m.head {
			heads++
		}
	}
	if got := len(msgTexts(c, false)); got != 6 || heads != 3 {
		t.Errorf("%d errors, %d headers after two reloads", got, heads)
	}
	if c.message != "config: 2 errors (C-a : show-messages); reloaded" {
		t.Errorf("message after reload %q", c.message)
	}
	checkCalls(t, "reload", rec.calls)

	// show-messages lists them, newest last, under the loads' headers.
	mustRun(t, c, "show-messages")
	h := openedHelp(t, c)
	if last := h.raw[len(h.raw)-1]; last.key != "error" || !strings.HasSuffix(last.text, "unknown command: nosuchcommand") {
		t.Errorf("last line %+v", last)
	}
	if !slices.ContainsFunc(h.raw, func(l helpLine) bool { return l.heading && l.text == "loaded ~/.tmux.conf: 2 errors, 5 skipped" }) {
		t.Errorf("no header in %+v", h.raw)
	}
}

func defaultPaths(home string) []ConfigPath {
	return []ConfigPath{
		{Path: filepath.Join(home, ".tmux.conf")},
		{Path: filepath.Join(home, ".config", "trex", "trex.conf")},
	}
}

// A structural error runs nothing of that file, assigns nothing; the next
// file runs.
func TestConfigStructuralError(t *testing.T) {
	home := configHome(t, map[string]string{
		".tmux.conf":             "TREXTEST_S=1\nset -g @a 1\nbind x {\n  display a\nset -g @b 2\n",
		".config/trex/trex.conf": "set -g @c 3\n%if 1\nset -g @d 4\n",
		"third.conf":             "set -g @e 5\n%bogus\n",
		"fourth.conf":            "set -g @f 6\nset -g @q 'never\nends\n",
		"fifth.conf":             "set -g @g 7\n",
	})
	var paths []ConfigPath
	paths = append(paths, defaultPaths(home)...)
	for _, f := range []string{"third.conf", "fourth.conf", "fifth.conf"} {
		paths = append(paths, ConfigPath{Path: filepath.Join(home, f)})
	}
	c, _ := configClient(t, Options{}, paths...)
	for _, o := range []string{"@a", "@b", "@c", "@d", "@e", "@f", "@q"} {
		if c.opt.IsSet(o) {
			t.Errorf("%s set", o)
		}
	}
	if !c.opt.IsSet("@g") {
		t.Error("the file after them didn't run")
	}
	if _, ok := lookupVar("TREXTEST_S"); ok {
		t.Error("a file that didn't run assigned a variable")
	}
	want := []string{
		"~/.tmux.conf:6: syntax error (an unterminated {): nothing in the file run",
		"~/.config/trex/trex.conf:4: syntax error (a %if without %endif): nothing in the file run",
		"~/third.conf:2: syntax error (unknown directive %bogus): nothing in the file run",
		"~/fourth.conf:2: unterminated single quote: nothing in the file run", // where it opened
	}
	if got := msgTexts(c, false); !slices.Equal(got, want) {
		t.Errorf("errors\n%s", strings.Join(got, "\n"))
	}
}

// source-file: nesting stops at 50, relative paths are the working
// directory's (as tmux 3.8 resolves them), globs, -q, -n, a missing path
// among others, an empty path.
func TestSourceFile(t *testing.T) {
	files := map[string]string{}
	for i := range 60 {
		files[fmt.Sprintf("chain/%d.conf", i)] = fmt.Sprintf("set -g @n%d x\nsource-file chain/%d.conf\n", i, i+1)
	}
	files["d/a.conf"] = "set -g @ga 1\n"
	files["d/b.conf"] = "set -g @gb 1\n"
	files["parse.conf"] = "TREXTEST_N=1\nset -g @parsed 1\nbogus\n"
	files["main.conf"] = "source-file d/*.conf\nsource-file -q nope.conf\nsource-file -n parse.conf\nsource-file nope2.conf\n"
	files["s/rel.conf"] = "source-file only.conf\n"
	files["s/only.conf"] = "set -g @beside 1\n"
	files["only.conf"] = "set -g @incwd 1\n"
	home := configHome(t, files)
	t.Chdir(home)
	c, _ := configClient(t, Options{}, ConfigPath{Path: filepath.Join(home, "chain/0.conf")}, ConfigPath{Path: filepath.Join(home, "main.conf")}, ConfigPath{Path: filepath.Join(home, "s/rel.conf")})
	n := 0
	for i := range 60 {
		if c.opt.IsSet(fmt.Sprintf("@n%d", i)) {
			n++
		}
	}
	if n != 50 { // as tmux runs (measured: 50 files, the 51st refused)
		t.Errorf("%d chained files ran", n)
	}
	if !c.opt.IsSet("@ga") || !c.opt.IsSet("@gb") || c.opt.IsSet("@parsed") {
		t.Errorf("@ga %v @gb %v @parsed %v", c.opt.IsSet("@ga"), c.opt.IsSet("@gb"), c.opt.IsSet("@parsed"))
	}
	if _, ok := lookupVar("TREXTEST_N"); ok {
		t.Error("source-file -n assigned a variable")
	}
	if !c.opt.IsSet("@incwd") || c.opt.IsSet("@beside") {
		t.Errorf("relative path: @incwd %v @beside %v", c.opt.IsSet("@incwd"), c.opt.IsSet("@beside"))
	}
	errs := msgTexts(c, false)
	for _, w := range []string{
		"~/chain/49.conf:2: too many nested files",
		"~/parse.conf:3: unknown command: bogus",
		"~/main.conf:4: No such file or directory: nope2.conf",
	} {
		if !slices.Contains(errs, w) {
			t.Errorf("no %q in\n%s", w, strings.Join(errs, "\n"))
		}
	}

	// From the prompt: view changes skipped there too; a missing path
	// among others is reported and the others run; an empty path.
	os.WriteFile("v.conf", []byte("new-window\nset -g @fromprompt 1\nif -F 1 next-window\n"), 0o644)
	os.WriteFile("w.conf", []byte("set -g @w 1\n"), 0o644)
	c2, rec := testClient(t, "")
	mustRun(t, c2, "source v.conf")
	if !c2.opt.IsSet("@fromprompt") || len(rec.calls) != 0 {
		t.Errorf("@fromprompt %v, calls %v", c2.opt.IsSet("@fromprompt"), rec.calls)
	}
	if got := msgTexts(c2, true); len(got) != 2 || got[1] != "~/v.conf:3: next-window: not run from a config file" {
		t.Errorf("skips %q", got)
	}
	if err := runCmd(c2, SrcPrompt, "source v.conf nope.conf w.conf"); err == nil || err.Error() != "No such file or directory: nope.conf" || !c2.opt.IsSet("@w") {
		t.Errorf("a missing path among others: %v, @w %v", err, c2.opt.IsSet("@w"))
	}
	if err := runCmd(c2, SrcPrompt, "source ''"); err == nil || err.Error() != "source-file: empty path" {
		t.Errorf("empty path: %v", err)
	}
	mustRun(t, c2, "source -q nope.conf", "source -q 'nomatch*.conf'")
}

// A file sourcing itself is refused; a load has a budget of files, past
// which it stops with one message.
func TestSourceLoops(t *testing.T) {
	home := configHome(t, map[string]string{
		"self.conf": "set -g @self 1\nsource-file self.conf\nsource-file self.conf\n",
		"a.conf":    "source-file b.conf\nsource-file b.conf\nsource-file b.conf\n",
		"b.conf":    "source-file c.conf\nsource-file c.conf\nsource-file c.conf\n",
		"c.conf":    "source-file d.conf\nsource-file d.conf\nsource-file d.conf\n",
		"d.conf":    "source-file e.conf\nsource-file e.conf\nsource-file e.conf\n",
		"e.conf":    "source-file f.conf\nsource-file f.conf\nsource-file f.conf\n",
		"f.conf":    "set -g @leaf 1\n",
	})
	t.Chdir(home)
	c, _ := testClient(t, "")
	mustRun(t, c, "source self.conf")
	if got := msgTexts(c, false); !slices.Equal(got, []string{
		"~/self.conf:2: ~/self.conf is already being sourced",
		"~/self.conf:3: ~/self.conf is already being sourced",
	}) {
		t.Errorf("self: %q", got)
	}
	c.confMsgs = nil
	mustRun(t, c, "source a.conf") // 3^5 = 243 leaves: past the budget
	errs := msgTexts(c, false)
	if len(errs) != 1 || !strings.HasSuffix(errs[0], fmt.Sprintf("more than %d files in one load: the rest not run", maxLoadFiles)) {
		t.Errorf("budget: %q", errs)
	}
}

// Only regular files are read: a FIFO, a device, a socket, a directory or
// a symbolic link loop is reported, never opened to block, by -f, as a
// default file, by source-file and through a glob.
func TestConfigFileKinds(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	fifo := filepath.Join(dir, "fifo.conf")
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "sock.conf")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	os.Mkdir(filepath.Join(dir, "dir.conf"), 0o755)
	os.Symlink(filepath.Join(dir, "loop2.conf"), filepath.Join(dir, "loop1.conf"))
	os.Symlink(filepath.Join(dir, "loop1.conf"), filepath.Join(dir, "loop2.conf"))
	cases := map[string]string{
		fifo:                             "not a regular file",
		sock:                             "not a regular file",
		"/dev/zero":                      "not a regular file",
		filepath.Join(dir, "dir.conf"):   "is a directory",
		filepath.Join(dir, "loop1.conf"): "too many levels of symbolic links",
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for path, want := range cases {
			for _, required := range []bool{true, false} {
				cfg, err := LoadConfig([]ConfigPath{{Path: path, Required: required}})
				if err != nil {
					t.Errorf("%s: %v", path, err)
					continue
				}
				r := cfg.load.reports
				if len(r) != 1 || len(r[0].msgs) != 1 || !strings.HasSuffix(r[0].msgs[0].text, ": "+want) {
					t.Errorf("%s (required %v): %+v", path, required, r)
				}
			}
		}
		c, _ := testClient(t, "")
		for path, want := range cases {
			c.confMsgs = nil
			runCmd(c, SrcPrompt, "source "+path)
			if errs := msgTexts(c, false); len(errs) != 1 || !strings.HasSuffix(errs[0], ": "+want) {
				t.Errorf("source %s: %q", path, errs)
			}
		}
		c.confMsgs = nil
		mustRun(t, c, "source '"+dir+"/*.conf'")
		if errs := msgTexts(c, false); len(errs) != 5 {
			t.Errorf("glob: %q", errs)
		}
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("reading a config blocked")
	}
}

// Files trex can't read are reported, startup goes on; a -f file that is
// missing is LoadConfig's error; a file's messages are capped.
func TestConfigFileProblems(t *testing.T) {
	big := strings.Repeat("set -g @x 1\n", maxConfigBytes/12+10)
	bad := strings.Repeat("nosuchcommand\n", 300) // well formed, every line an error
	home := configHome(t, map[string]string{"big.conf": big, "bad.conf": bad, "ok.conf": "set -g @ok 1\n"})
	if _, err := LoadConfig([]ConfigPath{{Path: filepath.Join(home, "nope.conf"), Required: true}}); err == nil {
		t.Error("a missing -f file loaded")
	}
	c, _ := configClient(t, Options{},
		ConfigPath{Path: filepath.Join(home, "nope.conf")},
		ConfigPath{Path: filepath.Join(home, "big.conf")},
		ConfigPath{Path: filepath.Join(home, "bad.conf")},
		ConfigPath{Path: filepath.Join(home, "ok.conf")})
	if !c.opt.IsSet("@ok") {
		t.Error("ok.conf didn't run")
	}
	errs := msgTexts(c, false)
	if errs[0] != fmt.Sprintf("~/big.conf: larger than %d bytes", maxConfigBytes) {
		t.Errorf("errors %q", errs[0])
	}
	badLines := 0
	for _, e := range errs {
		if strings.HasPrefix(e, "~/bad.conf") {
			badLines++
		}
	}
	if badLines != maxFileMessages+1 || errs[len(errs)-1] != fmt.Sprintf("~/bad.conf: %d more not shown", 300-maxFileMessages) {
		t.Errorf("%d lines for bad.conf, last %q", badLines, errs[len(errs)-1])
	}
	if c.confMsgs[0].text != "loaded ~/big.conf, ~/bad.conf, ~/ok.conf: 301 errors, 0 skipped" {
		t.Errorf("header %q", c.confMsgs[0].text)
	}
}

// CR LF and a byte order mark are taken.
func TestConfigCRLFAndBOM(t *testing.T) {
	home := configHome(t, map[string]string{".tmux.conf": "\uFEFFset -g @a 1\r\nbind x {\r\n  display a\r\n}\r\nset -g @b \"two\"\r\n"})
	c, _ := configClient(t, Options{}, defaultPaths(home)...)
	if c.opt.String("@a") != "1" || c.opt.String("@b") != "two" || c.binding("prefix", "x") == nil {
		t.Errorf("@a %q @b %q x %v; messages %v", c.opt.String("@a"), c.opt.String("@b"), c.binding("prefix", "x"), c.confMsgs)
	}
}

// The flags are applied over the config: -prefix, -mouse, -title win;
// without them the config decides, and -u goes back to the flag's value.
func TestConfigThenFlags(t *testing.T) {
	home := configHome(t, map[string]string{".tmux.conf": "set -g prefix C-s\nset -g mouse off\nset -g set-titles off\n"})
	c, _ := configClient(t, Options{Mouse: true, Titles: true}, defaultPaths(home)...)
	if c.prefixName != "C-s" || c.opts.Mouse || c.titles() {
		t.Errorf("config alone: prefix %q mouse %v titles %v", c.prefixName, c.opts.Mouse, c.titles())
	}
	c, _ = configClient(t, Options{Prefix: "C-a", Mouse: true, MouseGiven: true, Titles: true, TitleGiven: true}, defaultPaths(home)...)
	if c.prefixName != "C-a" || !c.opts.Mouse || !c.titles() {
		t.Errorf("flags: prefix %q mouse %v titles %v", c.prefixName, c.opts.Mouse, c.titles())
	}
	mustRun(t, c, "set -g prefix C-x", "set -gu prefix")
	if c.prefixName != "C-a" {
		t.Errorf("-u: %q", c.prefixName)
	}
}

// Assignments set trex's variables, which the config and the prompt
// expand; single quotes never do; an empty value is a value.
func TestConfigVariables(t *testing.T) {
	home := configHome(t, map[string]string{".tmux.conf": "TREXTEST_V=hello\nset -g @v \"$TREXTEST_V world\"\nset -g @h ~/x\nset -g @s '$TREXTEST_V'\nset -g @e \"\"\nset -g @u $TREXTEST_UNSET\n"})
	c, _ := configClient(t, Options{}, defaultPaths(home)...)
	if c.opt.String("@v") != "hello world" || c.opt.String("@h") != home+"/x" || c.opt.String("@s") != "$TREXTEST_V" {
		t.Errorf("@v %q @h %q @s %q", c.opt.String("@v"), c.opt.String("@h"), c.opt.String("@s"))
	}
	if !c.opt.IsSet("@e") || !c.opt.IsSet("@u") || len(msgTexts(c, false)) != 0 {
		t.Errorf("empty values: @e %v @u %v errors %q", c.opt.IsSet("@e"), c.opt.IsSet("@u"), msgTexts(c, false))
	}
	mustRun(t, c, "set -g @p $TREXTEST_V", "set -g @q '$TREXTEST_V'", `display "~/y"`)
	if c.opt.String("@p") != "hello" || c.opt.String("@q") != "$TREXTEST_V" || c.message != home+"/y" {
		t.Errorf("prompt: @p %q @q %q message %q", c.opt.String("@p"), c.opt.String("@q"), c.message)
	}
	delete(vars, "TREXTEST_V")
}

// %if as tmux 3.8 reads it (measured): $VAR in the format, a comment after
// it, on one line; %1 at a line's start is a command (an error for that
// line, the file goes on); ==, != and the host; an unjudged %if runs no
// branch, said in the flash.
func TestConfigConditions(t *testing.T) {
	host, _ := os.Hostname()
	short, _, _ := strings.Cut(host, ".")
	src := `TREXTEST_C=abc
%if "#{==:$TREXTEST_C,abc}" # a comment
set -g @var yes
%endif
%if 1 set -g @one yes %endif
%if #{!=:#{host},` + host + `} set -g @host no %else set -g @host yes %endif
%if #{==:#{host_short},` + short + `}
set -g @short yes
%endif
%1 hello
set -g @after yes
%if "#{version}"
set -g @never 1
%else
set -g @never 2
%endif
`
	home := configHome(t, map[string]string{".tmux.conf": src})
	c, _ := configClient(t, Options{}, defaultPaths(home)...)
	for o, want := range map[string]string{"@var": "yes", "@one": "yes", "@host": "yes", "@short": "yes", "@after": "yes"} {
		if got := c.opt.String(o); got != want {
			t.Errorf("%s = %q, want %q", o, got, want)
		}
	}
	if c.opt.IsSet("@never") {
		t.Error("an unjudged %if ran a branch")
	}
	if got := msgTexts(c, false); !slices.Equal(got, []string{"~/.tmux.conf:10: unknown command: %1"}) {
		t.Errorf("errors %q", got)
	}
	if c.message != "config: 1 error, 1 condition not understood (C-b : show-messages)" {
		t.Errorf("message %q", c.message)
	}
	delete(vars, "TREXTEST_C")
}

// A { } block is parsed as a config file when it is bound or run: %if
// and assignments in it work; a block across a %if's end is a structural
// error.
func TestBlockDirectives(t *testing.T) {
	home := configHome(t, map[string]string{
		".tmux.conf": "bind x {\n  %if 1\n  display yes\n  %else\n  display no\n  %endif\n}\nbind y { TREXTEST_B=1 ; display $TREXTEST_B }\n",
		"bad.conf":   "%if 1\nbind F9 {\n%endif\n}\n",
	})
	c, _ := configClient(t, Options{}, append(defaultPaths(home), ConfigPath{Path: filepath.Join(home, "bad.conf")})...)
	if b := c.binding("prefix", "x"); b == nil || b.Cmds.String() != "display yes" {
		t.Errorf("x: %+v", b)
	}
	if b := c.binding("prefix", "y"); b == nil || b.Cmds.String() != "= TREXTEST_B 1 ; display 1" {
		t.Errorf("y: %+v", b)
	}
	if _, ok := lookupVar("TREXTEST_B"); ok {
		t.Error("an assignment in a bound block applied at the bind")
	}
	press(c, "C-b", "y")
	if v, _ := lookupVar("TREXTEST_B"); v != "1" {
		t.Errorf("after the press: %q", v)
	}
	if c.binding("prefix", "F9") != nil || len(msgTexts(c, false)) != 1 {
		t.Errorf("F9 %v, errors %q", c.binding("prefix", "F9"), msgTexts(c, false))
	}
	delete(vars, "TREXTEST_B")
}

// One word expanding past 1 MiB fails its command; the file goes on.
func TestExpansionBounds(t *testing.T) {
	t.Setenv("TREXTEST_BIG", strings.Repeat("x", 600<<10))
	home := configHome(t, map[string]string{".tmux.conf": "set -g @big $TREXTEST_BIG$TREXTEST_BIG\nset -g @after 1\n"})
	c, _ := configClient(t, Options{}, defaultPaths(home)...)
	if c.opt.IsSet("@big") || !c.opt.IsSet("@after") {
		t.Errorf("@big %v @after %v", c.opt.IsSet("@big"), c.opt.IsSet("@after"))
	}
	if got := msgTexts(c, false); len(got) != 1 || !strings.HasSuffix(got[0], fmt.Sprintf("a word longer than %d bytes", 1<<20)) {
		t.Errorf("errors %q", got)
	}
}

// Only the commands marked Spec.Config run from a config file: every
// other registered command, in any shape, at the top of a startup config
// or inside if-shell, with no connection and no terminal, panics, calls,
// quits and changes nothing.
func TestConfigAllowlist(t *testing.T) {
	shapes := []string{"", " -t 1", " x", " -h x y", " C-l", " -X cancel", " -a", " -q"}
	for _, s := range commands.Specs() {
		var src strings.Builder
		for _, sh := range shapes {
			fmt.Fprintf(&src, "%s%s\n", s.Name, sh)
			fmt.Fprintf(&src, "if -F 1 '%s%s'\n", s.Name, sh)
		}
		home := configHome(t, map[string]string{".tmux.conf": src.String()})
		cfg, err := LoadConfig(defaultPaths(home))
		if err != nil {
			t.Fatal(err)
		}
		c, err := newClient(Options{Config: cfg})
		if err != nil {
			t.Fatal(err)
		}
		rec := newFakeLink()
		c.setLink(rec, "me")
		pump(c)
		if c.quit != nil || len(rec.calls) != 0 {
			t.Errorf("%s: quit %v, calls %v", s.Name, c.quit, rec.calls)
		}
		skipped := false
		for _, m := range c.confMsgs {
			if strings.HasSuffix(m.text, " "+s.Name+": not run from a config file") {
				skipped = true
			}
		}
		if !s.Config && !skipped {
			t.Errorf("%s isn't marked Config and wasn't said to be skipped", s.Name)
		}
		if s.Config && skipped {
			t.Errorf("%s is marked Config and was skipped", s.Name)
		}
	}
	for _, name := range []string{"set-option", "set-window-option", "bind-key", "unbind-key", "source-file", "if-shell", "display-message"} {
		if s, _ := commands.Lookup(name); !s.Config {
			t.Errorf("%s isn't allowed in a config", name)
		}
	}
}

// show-options prints what tmux 3.8 prints (measured), in help's viewer.
func TestShowOptions(t *testing.T) {
	c, _ := testClient(t, "")
	mustRun(t, c,
		"set -g @plain abc", "set -g @sp 'a b'", `set -g @dq 'say "hi"'`, `set -g @sq "it's"`,
		"set -g @hash '#{x}'", `set -g @dollar '$HOME'`, `set -g @tilde '~/x'`, "set -g @semi 'a;b'",
		`set -g @bs 'a\b'`, "set -g @nl \"a\\nb\"", "set -g status-left 'x y'", "set -s user-keys[3] k",
		"set -g mouse off", "set -g @lonesemi ';'", "set -g @lonedollar '$'", `set -g @ctl "a\001b\tc\033d"`,
		"set -g @cr \"a\\rb\"", "set -g @e ''", `set -ga terminal-overrides ",x:Tc"`)
	mustRun(t, c, "show")
	h := openedHelp(t, c)
	for key, text := range map[string]string{
		"@plain": "abc", "@sp": `"a b"`, "@dq": `"say \"hi\""`, "@sq": `"it's"`, "@hash": `"#{x}"`,
		"@dollar": `"\$HOME"`, "@tilde": `\~/x`, "@semi": `"a;b"`, "@bs": `a\\b`, "@nl": `a\nb`,
		"status-left": `"x y"`, "mouse": "off", "@lonesemi": `\;`, "@lonedollar": `\$`,
		"@ctl": `a\001b\tc\033d`, "@cr": `a\rb`, "@e": "''",
	} {
		if !hasLine(h, key, text) {
			t.Errorf("show: no %s %s in %+v", key, text, h.raw)
		}
	}
	if hasLine(h, "user-keys[3]", "k") || hasLine(h, "display-time", "3000") {
		t.Error("show without -g lists another scope's or unset options")
	}
	mustRun(t, c, "show -g")
	if h := openedHelp(t, c); !hasLine(h, "display-time", "3000") || !hasLine(h, "@plain", "abc") {
		t.Error("show -g")
	}
	mustRun(t, c, "show -s")
	if h := openedHelp(t, c); !hasLine(h, "user-keys[3]", "k") || !hasLine(h, "terminal-overrides[1]", "x:Tc") {
		t.Errorf("show -s %+v", h.raw)
	}
	mustRun(t, c, "show -gv @nl")
	if h := openedHelp(t, c); !hasLine(h, "", "a") || !hasLine(h, "", "b") {
		t.Errorf("-v %+v", h.raw)
	}
	mustRun(t, c, "set -g base-index 1", "setw -g pane-base-index 2", "show -g base-index")
	if h := openedHelp(t, c); !hasLine(h, "base-index", "1") {
		t.Errorf("base-index %+v", h.raw)
	}
	mustRun(t, c, "show -gw pane-base-index")
	if h := openedHelp(t, c); !hasLine(h, "pane-base-index", "2") {
		t.Errorf("pane-base-index %+v", h.raw)
	}
	mustRun(t, c, "show -g status-po")
	if h := openedHelp(t, c); !hasLine(h, "status-position", "bottom") {
		t.Errorf("prefix %+v", h.raw)
	}
	for line, want := range map[string]string{"show -g nosuch": "invalid option: nosuch", "show -g @unset": "invalid option: @unset", "show -g status-r": "ambiguous option: status-r"} {
		if err := runCmd(c, SrcPrompt, line); err == nil || err.Error() != want {
			t.Errorf("%s: %v", line, err)
		}
	}
	mustRun(t, c, "show -gq nosuch", "show -gq @unset")
}

// The viewer wraps a long line rather than cutting it; a file's own
// errors aren't hidden by files it sources; a control character in a
// file's name can't split the log's line; a file error names the file
// once.
func TestConfigMessageDetails(t *testing.T) {
	long := strings.Repeat("word ", 40)
	files := map[string]string{
		"own.conf":   "source-file noisy.conf\nset -g @own nosuch\n" + "set -g " + long + "x\n",
		"noisy.conf": strings.Repeat("nosuchcommand\n", 80),
	}
	home := configHome(t, files)
	t.Chdir(home)
	os.Mkdir(filepath.Join(home, "H"), 0o755)
	c, _ := testClient(t, "")
	c.w = 40
	mustRun(t, c, "source own.conf")
	errs := msgTexts(c, false)
	if !slices.ContainsFunc(errs, func(e string) bool { return strings.HasPrefix(e, "~/own.conf:3:") }) {
		t.Errorf("own.conf's error hidden: %q", errs)
	}
	c.confMsgs = nil
	mustRun(t, c, "source H")
	if errs := msgTexts(c, false); !slices.Equal(errs, []string{"~/H: is a directory"}) {
		t.Errorf("directory: %q", errs)
	}
	mustRun(t, c, "show-messages")
	h := openedHelp(t, c)
	f := render.NewFrame(40, 10)
	h.Draw(c, f)
	for _, l := range h.lines {
		if lineedit.Width(l.text)+l.keyW+1 > 40 {
			t.Errorf("line not wrapped: %+v", l)
		}
	}
	name := filepath.Join(home, "a\nb.conf")
	if err := os.WriteFile(name, []byte("nosuchcommand\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var logged strings.Builder
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	mustRun(t, c, `source "`+strings.ReplaceAll(name, "\n", `\n`)+`"`)
	for _, l := range strings.Split(logged.String(), "\n") {
		if strings.HasPrefix(l, "b.conf") {
			t.Errorf("a log line split: %q", logged.String())
		}
	}
}

// trex's own refusals of what tmux takes are skips, worded so.
func TestConfigSkipWording(t *testing.T) {
	home := configHome(t, map[string]string{".tmux.conf": `bind a new-window htop
bind b split-window -h "htop"
bind c send-keys C-l
bind d send -X pipe "cat"
bind e if -F "#{client_prefix}" "display x"
source-file -F "#{d}"
bind f resize-pane -T
bind g command-prompt 'display ${HOME}/%%'
`})
	c, _ := configClient(t, Options{}, defaultPaths(home)...)
	if errs := msgTexts(c, false); len(errs) != 0 {
		t.Errorf("errors %q", errs)
	}
	want := []string{
		"~/.tmux.conf:1: new-window: trex runs no command given to it",
		"~/.tmux.conf:2: split-window: trex runs no command given to it",
		"~/.tmux.conf:3: send-keys: only -X and -M are supported",
		"~/.tmux.conf:4: send-keys -X pipe: not supported in trex",
		"~/.tmux.conf:5: if-shell: unsupported format: #{client_prefix}",
		"~/.tmux.conf:6: source-file -F: not supported in trex",
		"~/.tmux.conf:7: resize-pane -T: not supported in trex",
	}
	if got := msgTexts(c, true); !slices.Equal(got, want) {
		t.Errorf("skips\n%s", strings.Join(got, "\n"))
	}
	if c.binding("prefix", "g") == nil {
		t.Error("a template with ${HOME} wasn't bound")
	}
}

// Every command that parses arguments again says so (Spec.Reparses), so
// prompt templates follow placeholders through it; a command added must
// be put in one list or the other here.
func TestReparseMarks(t *testing.T) {
	reparses := []string{"if-shell", "bind-key", "command-prompt", "confirm-before"}
	parsesNone := []string{
		"=", "copy-mode", "detach-client", "display-message", "display-panes", "join-pane", "kill-pane", "kill-session", "kill-window", "last-pane", "last-window", "list-keys", "move-window", "new-window", "next-window",
		"previous-window", "refresh-client", "rename-session", "rename-window", "resize-pane", "select-pane",
		"select-window", "send-keys", "send-prefix", "set-option", "set-window-option", "show-messages",
		"show-options", "show-window-options", "source-file", "split-window", "swap-pane", "swap-window", "unbind-key",
		"new-pane", "break-pane", "join-pane", "move-pane", "minimize-pane", "switch-client",
	}
	for _, s := range commands.Specs() {
		switch {
		case strings.HasPrefix(s.Name, "test-") || slices.Contains([]string{"pvc", "pvc2", "pmark", "pfail"}, s.Name):
		case slices.Contains(reparses, s.Name):
			if s.Reparses == nil {
				t.Errorf("%s parses arguments again but has no Reparses", s.Name)
			}
		case slices.Contains(parsesNone, s.Name):
			if s.Reparses != nil {
				t.Errorf("%s has Reparses", s.Name)
			}
		default:
			t.Errorf("%s: does it parse an argument as commands? Mark it (Spec.Reparses) and list it here", s.Name)
		}
	}
}

// The reviewer's reproductions through a real prompt: refused, nothing
// else runs.
func TestPromptTemplateRefusals(t *testing.T) {
	c, _ := testClient(t, "")
	for line, want := range map[string]string{
		`bind z command-prompt -p q "command-prompt -p q 'test-prompt-record -- a \"%%\" b'"`: "template: in a nested command-prompt's template (%%)",
		`bind z command-prompt "test-prompt-record -- a {p '%%' s} b"`:                        "template: in a { } block test-prompt-record doesn't parse again (%%)",
		`bind z command-prompt "bind '%1' F5 'test-prompt-record -- %2 '"`:                    "template: where bind reads a flag, a key or a condition (%1)",
	} {
		if err := runCmd(c, SrcPrompt, line); err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %q", line, err, want)
		}
	}
}

// A load's command budget holds at any depth: if-shell's commands count.
func TestLoadCommandBudget(t *testing.T) {
	flat := strings.Repeat("set -g @x 1\n", maxLoadCommands+50) + "set -g @after 1\n"
	block := "if -F 1 {\n" + strings.Repeat("set -g @y 1\n", maxLoadCommands+50) + "}\nset -g @after2 1\n"
	home := configHome(t, map[string]string{"flat.conf": flat, "block.conf": block})
	for _, f := range []string{"flat.conf", "block.conf"} {
		c, _ := configClient(t, Options{}, ConfigPath{Path: filepath.Join(home, f)})
		errs := msgTexts(c, false)
		if len(errs) != 1 || !strings.Contains(errs[0], fmt.Sprintf("more than %d commands in one load: the rest not run", maxLoadCommands)) {
			t.Errorf("%s: %q", f, errs)
		}
		if c.opt.IsSet("@after") || c.opt.IsSet("@after2") {
			t.Errorf("%s: ran past the budget", f)
		}
		if !strings.Contains(c.confMsgs[0].text, ": 1 error,") {
			t.Errorf("%s: header %q", f, c.confMsgs[0].text)
		}
	}
	// A parse at the prompt has a limit of its own.
	c, _ := testClient(t, "")
	t.Setenv("TREXTEST_HUGE", strings.Repeat("x", 600<<10))
	if err := runCmd(c, SrcPrompt, "display $TREXTEST_HUGE$TREXTEST_HUGE"); err == nil {
		t.Error("a 1.2 MiB expansion at the prompt")
	}
}

// Assignments apply when they run, never when checked or bound.
func TestAssignmentsRunTime(t *testing.T) {
	defer func() {
		for _, n := range []string{"TA", "TB", "TC", "TD", "TE"} {
			delete(vars, "TREXTEST_"+n)
		}
	}()
	home := configHome(t, map[string]string{
		".tmux.conf": "if -F 0 { TREXTEST_A=x }\nbind -n F8 { TREXTEST_B=x }\nif -F 1 { TREXTEST_C=x ; set -g @c $TREXTEST_C }\n",
		"n.conf":     "if -F 1 { TREXTEST_D=x }\n",
	})
	c, _ := configClient(t, Options{}, defaultPaths(home)...)
	if _, ok := lookupVar("TREXTEST_A"); ok {
		t.Error("an untaken branch assigned")
	}
	if _, ok := lookupVar("TREXTEST_B"); ok {
		t.Error("a bind assigned")
	}
	if v, _ := lookupVar("TREXTEST_C"); v != "x" || c.opt.String("@c") != "x" {
		t.Errorf("a taken branch: %q, @c %q", v, c.opt.String("@c"))
	}
	press(c, "F8")
	if v, _ := lookupVar("TREXTEST_B"); v != "x" {
		t.Error("the bound block didn't assign when pressed")
	}
	t.Chdir(home)
	mustRun(t, c, "source -n n.conf")
	if _, ok := lookupVar("TREXTEST_D"); ok {
		t.Error("source-file -n assigned")
	}
	if err := runCmd(c, SrcPrompt, "TREXTEST_E=x ; nosuchcommand"); err == nil {
		t.Error("a refused line ran")
	}
	if _, ok := lookupVar("TREXTEST_E"); ok {
		t.Error("a refused line assigned")
	}
	mustRun(t, c, "TREXTEST_E=y") // tmux's prompt takes it (measured)
	if v, _ := lookupVar("TREXTEST_E"); v != "y" {
		t.Errorf("the prompt's assignment: %q", v)
	}
}

// Small things: #{==:a} is an error; /dev/null reads as empty; a missing
// file from the prompt is recorded; a long message keeps the notice;
// set -gF with a format and send-keys with keys are skips, worded the
// same in a file and in a binding; a quoted CR LF is LF.
func TestConfigSmallThings(t *testing.T) {
	c, _ := testClient(t, "")
	if err := runCmd(c, SrcPrompt, "bind x if -F '#{==:a}' next"); err == nil || !strings.Contains(err.Error(), "takes two arguments") {
		t.Errorf("#{==:a}: %v", err)
	}
	cfg, err := LoadConfig([]ConfigPath{{Path: os.DevNull, Required: true}})
	if err != nil || len(cfg.load.reports) != 1 || len(cfg.load.reports[0].msgs) != 0 {
		t.Errorf("-f /dev/null: %v %+v", err, cfg)
	}
	mustRun(t, c, "source "+os.DevNull)
	if errs := msgTexts(c, false); len(errs) != 0 {
		t.Errorf("source /dev/null: %q", errs)
	}
	c.confMsgs = nil
	runCmd(c, SrcPrompt, "source /nosuch/file.conf")
	if len(c.confMsgs) != 2 || c.confMsgs[0].text != "loaded /nosuch/file.conf: 1 error, 0 skipped" || c.confMsgs[1].text != "/nosuch/file.conf: No such file or directory" {
		t.Errorf("missing: %+v", c.confMsgs)
	}

	home := configHome(t, map[string]string{
		"e.conf":     "nosuchcommand\n",
		".tmux.conf": "set -gF @a '#{pane_id}'\nsend-keys q\nbind x send-keys q\nset -g @m \"a\r\nb\"\nset -g @s 'c\r\nd'\n",
	})
	t.Chdir(home)
	long := strings.Repeat("r", 600)
	mustRun(t, c, `bind r source-file e.conf \; display `+long)
	press(c, "C-b", "r")
	pump(c)
	if !strings.HasPrefix(c.message, "config: 1 error (C-b : show-messages); rrr") {
		t.Errorf("message %q", c.message[:min(80, len(c.message))])
	}
	c2, _ := configClient(t, Options{}, defaultPaths(home)...)
	if got := msgTexts(c2, true); !slices.Equal(got, []string{
		"~/.tmux.conf:1: set-option -F: trex doesn't expand formats: #{pane_id}",
		"~/.tmux.conf:2: send-keys: only -X and -M are supported",
		"~/.tmux.conf:3: send-keys: only -X and -M are supported",
	}) {
		t.Errorf("skips %q", got)
	}
	if c2.opt.String("@m") != "a\nb" || c2.opt.String("@s") != "c\nd" {
		t.Errorf("@m %q @s %q", c2.opt.String("@m"), c2.opt.String("@s"))
	}
}

// The 200-file budget stop is an error, counted in the load's header.
func TestLoadFileBudget(t *testing.T) {
	files := map[string]string{"top.conf": strings.Repeat("source-file leaf.conf\n", maxLoadFiles+5), "leaf.conf": "set -g @l 1\n"}
	home := configHome(t, files)
	t.Chdir(home)
	c, _ := testClient(t, "")
	mustRun(t, c, "source top.conf")
	errs := msgTexts(c, false)
	if len(errs) != 1 || !strings.Contains(errs[0], fmt.Sprintf("more than %d files in one load: the rest not run", maxLoadFiles)) {
		t.Errorf("errors %q", errs)
	}
	if !strings.HasPrefix(c.confMsgs[0].text, "loaded top.conf: 1 error,") {
		t.Errorf("header %q", c.confMsgs[0].text)
	}
}

// The round-3 items: the reviewer's live injection refused or exact; the
// variable cap and names; a prompt's expansion limit worded for itself;
// the file stop reported for the sourcing line.
func TestRound3Config(t *testing.T) {
	c, _ := testClient(t, "")
	defer func() { promptRecord, promptArgs = nil, nil }()
	for _, answer := range []string{`ZTREXPH1Q' ; kill-pane #`, `ZTREXPH1Q`, `ZTREXPH0Q" ; test-prompt-record INJ #`} {
		promptRecord, promptArgs = nil, nil
		openPrompt(t, c, `command-prompt "test-prompt-record -- '%1' ; test-prompt-record \"renamed to %1\""`)
		typeText(c, answer)
		press(c, "Enter")
		pump(c)
		if len(promptArgs) != 2 || !slices.Equal(promptArgs[0], []string{answer}) || !slices.Equal(promptArgs[1], []string{"renamed to " + answer}) {
			t.Errorf("%q: ran %q, message %q", answer, promptArgs, c.message)
		}
	}

	defer func() { clear(vars) }()
	clear(vars)
	if err := runCmd(c, SrcPrompt, "= 1A x"); err == nil || !strings.Contains(err.Error(), "not a variable name") {
		t.Errorf("= 1A x: %v", err)
	}
	for i := range maxVars {
		if err := setVar(fmt.Sprintf("TREXTEST_V%d", i), "x"); err != nil {
			t.Fatal(err)
		}
	}
	if err := runCmd(c, SrcPrompt, "TREXTEST_OVER=1"); err == nil || !strings.Contains(err.Error(), "more than 1000 variables") {
		t.Errorf("past the cap: %v", err)
	}
	mustRun(t, c, "TREXTEST_V0=again") // an existing one may change
	clear(vars)

	t.Setenv("TREXTEST_HUGE", strings.Repeat("x", 1<<20))
	if err := runCmd(c, SrcPrompt, "display $TREXTEST_HUGE$TREXTEST_HUGE"); err == nil || err.Error() != "too much expanded" {
		t.Errorf("prompt limit: %v", err)
	}

	home := configHome(t, map[string]string{
		"top.conf":  "set -g @t 1\n" + strings.Repeat("source-file leaf.conf\n", maxLoadFiles+5),
		"leaf.conf": "set -g @l 1\n",
	})
	t.Chdir(home)
	c.confMsgs = nil
	mustRun(t, c, "source top.conf")
	errs := msgTexts(c, false)
	if want := fmt.Sprintf("~/top.conf:%d: more than %d files in one load: the rest not run", maxLoadFiles+1, maxLoadFiles); len(errs) != 1 || errs[0] != want {
		t.Errorf("file stop %q, want %q", errs, want)
	}
}
