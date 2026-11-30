package tunnel

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	for in, want := range map[string]Target{
		"ssh://h":                   {Host: "h"},
		"ssh://@h/":                 {Host: "h"},
		"ssh://u@h:22/run/a b.sock": {user: "u", port: "22", Host: "h", socket: "/run/a b.sock"},
		"ssh://[::1]:22":            {port: "22", Host: "::1"},
	} {
		if got, err := Parse(in); err != nil || got != want {
			t.Errorf("Parse(%q) = %+v, %v; want %+v", in, got, err, want)
		}
	}
	for _, in := range []string{"ssh://", "ssh:///p", "ssh://u:p@h", "ssh://h?q", "ssh://h#f", "ssh://-oProxyCommand=x",
		"ssh://-l@h", "ssh://h/a:b", "ssh://h/a%25d", "ssh://h/$HOME", "http://h", "ssh://a%20b@h",
		"ssh://h/" + strings.Repeat("a", 103)} {
		if got, err := Parse(in); err == nil {
			t.Errorf("Parse(%q) = %+v, want an error", in, got)
		}
	}
}

// fakeSSH puts an ssh on PATH that logs a line per run and then runs body:
// $n is which run it is, $batch whether it may ask nothing, $LAST the
// remote command. Asked for the forward, it makes the local socket.
func fakeSSH(t *testing.T, body string) (dir string) {
	t.Helper()
	dir = t.TempDir()
	script := `#!/bin/sh
batch=no
for a in "$@"; do
  LAST=$a
  case $a in
  -G) exit 0;;
  BatchMode=yes) batch=yes;;
  -O) forward=yes;;
  /*:/*) SOCK=${a%%:*}; echo "$a" >>"` + dir + `/forwards";;
  esac
done
[ "$forward" ] && { : >"$SOCK"; exit 0; }
echo "$$ run" >>"` + dir + `/runs"
n=$(wc -l <"` + dir + `/runs" | tr -d " ")
ready() { printf "title"; echo; echo "` + mark + `$1"; exec cat >/dev/null; }
` + body + "\n"
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	// Short: t.TempDir is too long for a socket on macOS.
	tmp, err := os.MkdirTemp("/tmp", "tt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(tmp) })
	t.Setenv("XDG_RUNTIME_DIR", "")
	t.Setenv("TMPDIR", tmp)
	old := restartMin
	restartMin = 10 * time.Millisecond
	t.Cleanup(func() { restartMin = old })
	return dir
}

// pids are the process IDs of the fake ssh's runs so far.
func pids(dir string) (ps []int) {
	b, _ := os.ReadFile(filepath.Join(dir, "runs"))
	for line := range strings.Lines(string(b)) {
		if !strings.HasSuffix(line, "\n") {
			break
		}
		p, _ := strconv.Atoi(strings.Fields(line)[0])
		ps = append(ps, p)
	}
	return ps
}

func eventually(t *testing.T, what string, f func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if f() {
			return
		}
	}
	t.Fatalf("never: %s", what)
}

func gone(pid int) bool { return syscall.Kill(pid, 0) != nil }

var target = Target{Host: "h", socket: "/r/s"}

func noDirs(t *testing.T) {
	t.Helper()
	if m, _ := filepath.Glob(os.Getenv("TMPDIR") + "/*"); len(m) > 0 {
		t.Errorf("left behind: %v", m)
	}
}

func TestRestartAndClose(t *testing.T) {
	dir := fakeSSH(t, "ready")
	tun, err := Open(t.Context(), target, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	defer tun.Close()
	if tun.Asked {
		t.Error("Asked, though batch mode worked")
	}
	if _, err := os.Stat(tun.Socket); err != nil {
		t.Error(err)
	}
	os.RemoveAll(tun.dir) // as a cleaner of old temporary files would
	syscall.Kill(pids(dir)[0], syscall.SIGKILL)
	eventually(t, "ssh restarted, and the socket back", func() bool {
		_, err := os.Stat(tun.Socket)
		return len(pids(dir)) == 2 && err == nil
	})
	tun.Close()
	if p := pids(dir)[1]; !gone(p) {
		t.Errorf("ssh %d outlived Close", p)
	}
	noDirs(t)
}

// Canceling Open's context once it has returned leaves the tunnel up.
func TestContextAfterOpen(t *testing.T) {
	dir := fakeSSH(t, "ready")
	ctx, cancel := context.WithCancel(context.Background())
	tun, err := Open(ctx, target, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	defer tun.Close()
	cancel()
	time.Sleep(50 * time.Millisecond)
	if ps := pids(dir); len(ps) != 1 || gone(ps[0]) {
		t.Errorf("runs %v after cancel", ps)
	}
}

func TestAsked(t *testing.T) {
	fakeSSH(t, `[ $batch = yes ] && { echo Permission denied >&2; echo closed >&2; exit 255; }; echo hello >&2; sleep 0.3; ready`)
	var out bytes.Buffer
	tun, err := Open(t.Context(), target, &out)
	if err != nil {
		t.Fatal(err)
	}
	tun.Close()
	if !tun.Asked {
		t.Error("not Asked")
	}
	if strings.Contains(out.String(), "denied") || !strings.Contains(out.String(), "hello") {
		t.Errorf("stderr %q has the batch attempt's", out.String())
	}
}

func TestOpenFails(t *testing.T) {
	dir := fakeSSH(t, "echo nope >&2; exit 255")
	if _, err := Open(t.Context(), target, &bytes.Buffer{}); err == nil || err.Error() != "ssh to h: nope" {
		t.Errorf("err %v", err)
	}
	if n := len(pids(dir)); n != 1 {
		t.Errorf("%d tries: only a refusal is worth asking the user", n)
	}
	noDirs(t)
}

func TestOpenCanceled(t *testing.T) {
	dir := fakeSSH(t, "exec sleep 60")
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for len(pids(dir)) == 0 {
			time.Sleep(time.Millisecond)
		}
		cancel()
	}()
	if _, err := Open(ctx, target, &bytes.Buffer{}); err != context.Canceled {
		t.Errorf("err %v", err)
	}
	if ps := pids(dir); len(ps) != 1 || !gone(ps[0]) {
		t.Errorf("runs %v", ps)
	}
	noDirs(t)
}

// A restarted ssh that never connects is given up on and tried again.
func TestRestartHangs(t *testing.T) {
	old := readyTimeout
	readyTimeout = time.Second
	defer func() { readyTimeout = old }()
	dir := fakeSSH(t, `case $n in 2) exec sleep 60;; esac; ready`)
	tun, err := Open(t.Context(), target, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	defer tun.Close()
	syscall.Kill(pids(dir)[0], syscall.SIGKILL)
	eventually(t, "a third ssh", func() bool { return len(pids(dir)) == 3 })
	if !gone(pids(dir)[1]) {
		t.Error("the hung ssh is still there")
	}
}

// A refused restart isn't tried again soon.
func TestRestartRefused(t *testing.T) {
	dir := fakeSSH(t, `[ $n = 1 ] || { echo "u@h: Permission denied (publickey)." >&2; exit 255; }; ready`)
	tun, err := Open(t.Context(), target, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	defer tun.Close()
	syscall.Kill(pids(dir)[0], syscall.SIGKILL)
	eventually(t, "a second ssh", func() bool { return len(pids(dir)) == 2 })
	time.Sleep(300 * time.Millisecond)
	if n := len(pids(dir)); n != 2 {
		t.Errorf("%d runs", n)
	}
}

// An ssh whose socket is removed is replaced.
func TestSocketGone(t *testing.T) {
	old := checkEvery
	checkEvery = 20 * time.Millisecond
	defer func() { checkEvery = old }()
	dir := fakeSSH(t, "ready")
	tun, err := Open(t.Context(), target, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	defer tun.Close()
	os.Remove(tun.Socket)
	eventually(t, "the socket back", func() bool {
		_, err := os.Stat(tun.Socket)
		return len(pids(dir)) == 2 && err == nil
	})
}

// A command ssh started (a ProxyCommand) ends with it.
func TestProxyEnds(t *testing.T) {
	dir := fakeSSH(t, `sleep 60 & echo $! >"${0%/*}/proxy"; ready`)
	tun, err := Open(t.Context(), target, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	tun.Close()
	b, _ := os.ReadFile(filepath.Join(dir, "proxy"))
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if pid == 0 {
		t.Fatal("no proxy")
	}
	eventually(t, "the proxy gone", func() bool { return gone(pid) })
}

func TestFind(t *testing.T) {
	for _, c := range []struct{ out, path, err string }{
		{"ready '/a b/s'", "/a b/s", ""},
		{"ready ''", "", "no Rex server is running there"},
		{"ready /a:b", "", "can't forward"},
	} {
		dir := fakeSSH(t, c.out)
		tun, err := Open(t.Context(), Target{Host: "h"}, os.Stderr)
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s: %v", c.out, err)
			}
			noDirs(t)
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		tun.Close()
		if b, _ := os.ReadFile(filepath.Join(dir, "forwards")); string(b) != tun.Socket+":"+c.path+"\n" {
			t.Errorf("%s: forwarded %q", c.out, b)
		}
	}
}

// The remote command finds a socket, run by a real shell through a login
// shell's quoting, after startup output that leaves its line open.
func TestScript(t *testing.T) {
	if strings.ContainsAny(findScript, "'!\n") {
		t.Error("findScript isn't safe inside single quotes in every shell")
	}
	dir := fakeSSH(t, `printf "open line"; exec sh -c "$LAST"`)
	tmp := os.Getenv("TMPDIR")
	t.Setenv("XDG_RUNTIME_DIR", tmp)
	want := filepath.Join(tmp, "rex", "server.sock")
	if err := os.Mkdir(filepath.Dir(want), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", want)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	tun, err := Open(t.Context(), Target{Host: "h"}, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	tun.Close()
	if b, _ := os.ReadFile(filepath.Join(dir, "forwards")); string(b) != tun.Socket+":"+want+"\n" {
		t.Errorf("forwarded %q, want %q", b, want)
	}
}
