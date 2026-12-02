package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/RESPRiT/trex/internal/client"
	"github.com/RESPRiT/trex/internal/rex"
)

func TestMain(m *testing.M) {
	if os.Getenv("TREX_TEST_MAIN") == "1" {
		os.Args = append([]string{"trex"}, strings.Fields(os.Getenv("TREX_TEST_ARGS"))...)
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// testEnv is the environment for running trex's main in a subprocess:
// this one's without $REX_BLOCK, so the tests run the same inside a Rex
// pane as outside one.
func testEnv() []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "REX_BLOCK=") })
}

// A bad -prefix fails before trex dials the server, so "new" creates
// nothing. The socket doesn't exist: reaching it would fail differently.
func TestBadPrefixBeforeServer(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "none.sock")
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(testEnv(), "TREX_TEST_MAIN=1", "TREX_TEST_ARGS=-S "+sock+" -prefix junk new")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("succeeded: %s", out)
	}
	if got := strings.TrimSpace(string(out)); got != "trex: prefix: unknown key: junk" {
		t.Errorf("output %q", got)
	}
}

// A -f file that doesn't exist ends trex before it dials the server.
func TestMissingConfigBeforeServer(t *testing.T) {
	dir := t.TempDir()
	sock, conf := filepath.Join(dir, "none.sock"), filepath.Join(dir, "nope.conf")
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(testEnv(), "HOME="+dir, "XDG_CONFIG_HOME=", "TREX_TEST_MAIN=1", "TREX_TEST_ARGS=-S "+sock+" -f "+conf+" new")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("succeeded: %s", out)
	}
	if got := strings.TrimSpace(string(out)); got != "trex: config: "+conf+": no such file or directory" {
		t.Errorf("output %q", got)
	}
}

// What trex prints, where, and its exit status, for each way Attach can
// end.
func TestAttachResult(t *testing.T) {
	for _, tc := range []struct {
		err      error
		line     string
		toStderr bool
		status   int
	}{
		{nil, "[detached]", false, 0},
		{client.ErrExited, "[exited]", false, 0},
		{fmt.Errorf("wrapped: %w", client.ErrExited), "[exited]", false, 0},
		{errors.New("lost connection to the Rex server: x"), "trex: lost connection to the Rex server: x", true, 1},
		{&client.SignalError{Signal: syscall.SIGHUP}, "[detached]", false, 0},
		{&client.SignalError{Signal: syscall.SIGTERM}, "", false, 143},
		{&client.SignalError{Signal: syscall.SIGINT}, "", false, 130},
		{fmt.Errorf("wrapped: %w", &client.SignalError{Signal: syscall.SIGTERM}), "", false, 143},
		{&client.SignalError{Signal: syscall.SIGUSR1}, "trex: ended by signal: user defined signal 1", true, 1},
		{errors.New("server: label \u202eevil\x1b[2J"), "trex: server: label evil[2J", true, 1},
	} {
		line, toStderr, status := attachResult(tc.err)
		if line != tc.line || toStderr != tc.toStderr || status != tc.status {
			t.Errorf("attachResult(%v) = %q, %v, %d; want %q, %v, %d", tc.err, line, toStderr, status, tc.line, tc.toStderr, tc.status)
		}
	}
}

// The status for each stop signal, whether Attach returned or trex had
// to exit by itself.
func TestSignalStatus(t *testing.T) {
	for sig, want := range map[os.Signal]int{syscall.SIGHUP: 0, syscall.SIGTERM: 143, syscall.SIGINT: 130, syscall.SIGUSR1: 1} {
		if got := signalStatus(sig); got != want {
			t.Errorf("signalStatus(%v) = %d, want %d", sig, got, want)
		}
	}
}

// Text from the server is printed without control characters or bidi
// controls, and never cut short.
func TestSafeText(t *testing.T) {
	long := strings.Repeat("é日", 300) // 1500 bytes
	for _, tc := range []struct{ in, want string }{
		{"plain", "plain"},
		{"evil\u202egpj.exe", "evilgpj.exe"},
		{"a\x1b]0;x\x07b\nc\td", "a]0;xb c d"},
		{"line one\r\nline two\rthree\n", "line one line two three "},
		{"a\xffb\tc", "ab c"},
		{"\u2066x\u2069\u200e", "x"},
		{long, long},
		{long + "\u202e" + long, long + long},
		{strings.Repeat("a", 255) + "日", strings.Repeat("a", 255) + "日"},
		{fmt.Sprintf("no session matches %q", "x\u202ey"), `no session matches "x\u202ey"`},
	} {
		if got := safeText(tc.in); got != tc.want {
			t.Errorf("safeText(%+q) = %+q, want %+q", tc.in, got, tc.want)
		}
	}
}

// trex ls writes labels and IDs as safeText makes them: a label can't
// reorder or break up its line.
func TestPrintSessions(t *testing.T) {
	var b strings.Builder
	printTable(&b, rows([]rex.SessionInfo{
		{Label: "work", SessionID: "s1"},
		{Label: "evil\u202egpj.exe", SessionID: "s2"},
		{Label: "two\nlines\tand tab", SessionID: "s3\u2067"},
	}, nil))
	want := "LABEL              ID\nwork               s1\nevilgpj.exe        s2\ntwo lines and tab  s3\n"
	if got := b.String(); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// Without -f: every one of tmux's files that exists, in tmux's order, each
// once (unless -tmux-conf=false), then trex's own.
func TestDefaultConfigFiles(t *testing.T) {
	have := map[string]bool{}
	exists := func(p string) bool { return have[p] }
	paths := func(home, xdg string, tmuxConf bool) []string {
		var out []string
		for _, p := range defaultConfigFiles(home, xdg, tmuxConf, exists) {
			if p.Required {
				t.Errorf("%s is required", p.Path)
			}
			out = append(out, p.Path)
		}
		return out
	}
	check := func(what string, got []string, want ...string) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", what, got, want)
		}
	}
	check("none exist", paths("/h", "", true), "/h/.config/trex/trex.conf")
	have["/h/.config/tmux/tmux.conf"] = true
	check("~/.config/tmux", paths("/h", "", true), "/h/.config/tmux/tmux.conf", "/h/.config/trex/trex.conf")
	have["/x/tmux/tmux.conf"] = true
	check("XDG then ~/.config", paths("/h", "/x", true), "/x/tmux/tmux.conf", "/h/.config/tmux/tmux.conf", "/x/trex/trex.conf")
	have["/h/.tmux.conf"] = true
	check("all three", paths("/h", "/x", true), "/h/.tmux.conf", "/x/tmux/tmux.conf", "/h/.config/tmux/tmux.conf", "/x/trex/trex.conf")
	check("XDG is ~/.config: once", paths("/h", "/h/.config/", true), "/h/.tmux.conf", "/h/.config/tmux/tmux.conf", "/h/.config/trex/trex.conf")
	check("-tmux-conf=false", paths("/h", "/x", false), "/x/trex/trex.conf")
	var l fileList
	l.Set("a.conf")
	l.Set("b.conf")
	if len(l) != 2 || !l[0].Required || l.String() != "a.conf,b.conf" {
		t.Errorf("-f list %+v", l)
	}
}

// A tmux config reached by two of tmux's paths, through a symbolic link,
// is read once: ~/.tmux.conf linked to ~/.config/tmux/tmux.conf, or
// ~/.config a link to $XDG_CONFIG_HOME.
func TestTmuxConfigFilesLinks(t *testing.T) {
	home := t.TempDir()
	cfg := filepath.Join(home, ".config", "tmux")
	if err := os.MkdirAll(cfg, 0o755); err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(cfg, "tmux.conf")
	if err := os.WriteFile(conf, []byte("set -g @a 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(conf, filepath.Join(home, ".tmux.conf")); err != nil {
		t.Fatal(err)
	}
	if got := tmuxConfigFiles(home, "", exists); !slices.Equal(got, []string{filepath.Join(home, ".tmux.conf")}) {
		t.Errorf("~/.tmux.conf a link: %q", got)
	}

	home2 := t.TempDir()
	xdg := filepath.Join(home2, "xdg")
	if err := os.MkdirAll(filepath.Join(xdg, "tmux"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(xdg, "tmux", "tmux.conf"), []byte("set -g @b 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(xdg, filepath.Join(home2, ".config")); err != nil {
		t.Fatal(err)
	}
	if got := tmuxConfigFiles(home2, xdg, exists); !slices.Equal(got, []string{filepath.Join(xdg, "tmux", "tmux.conf")}) {
		t.Errorf("~/.config a link to XDG_CONFIG_HOME: %q", got)
	}
	// Two different files are both read.
	if err := os.WriteFile(filepath.Join(home2, ".tmux.conf"), []byte("set -g @c 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := tmuxConfigFiles(home2, xdg, exists); len(got) != 2 {
		t.Errorf("two files: %q", got)
	}
}
