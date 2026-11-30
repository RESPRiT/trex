// Package tunnel forwards a Rex server's unix socket on another machine to
// one on this machine, over ssh, and keeps it forwarded: the ssh that
// forwards it is started again whenever it ends.
package tunnel

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Tuning. Variables so tests can shorten them.
var (
	// restartMin and restartMax bound the wait before ssh is started
	// again, which doubles each time one ends within restartStable.
	restartMin    = 250 * time.Millisecond
	restartMax    = 5 * time.Second
	restartStable = 10 * time.Second
	// readyTimeout bounds how long an ssh that can't ask anything may take
	// to connect and forward.
	readyTimeout = 30 * time.Second
	// killDelay is how long ssh has to end after SIGTERM: one that is
	// asking for a password turns the terminal's echo back on first.
	killDelay = 500 * time.Millisecond
)

// maxSocketPath is the longest socket path trex makes: a sockaddr_un's
// (macOS's, the shorter) with its NUL, less the suffix of up to 17 bytes
// some versions of ssh add to a socket's name while making it.
const maxSocketPath = 103 - 17

// Target is what an ssh:// address names.
type Target struct {
	dest string // the destination, as ssh takes it
	// Host is the machine's name, for messages.
	Host string
	// socket is the Rex server's socket there, "" to look for it.
	socket string
}

// IsAddress reports whether s is written as an ssh:// address.
func IsAddress(s string) bool { return strings.HasPrefix(s, "ssh://") }

// Parse reads ssh://[USER@]HOST[:PORT][/SOCKET].
func Parse(s string) (Target, error) {
	bad := func(why string) (Target, error) {
		return Target{}, fmt.Errorf("bad server address: %s (want ssh://[USER@]HOST[:PORT][/SOCKET])", why)
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "ssh" {
		return bad("not an ssh:// URL")
	}
	user := u.User.Username()
	_, password := u.User.Password()
	switch {
	case u.Hostname() == "":
		return bad("no host")
	case password:
		return bad("it has a password")
	case u.RawQuery != "" || u.ForceQuery || u.Fragment != "":
		return bad("it has a query or a fragment")
	case strings.HasPrefix(u.Hostname(), "-") || strings.HasPrefix(user, "-"):
		return bad("a name starts with -")
	case strings.ContainsFunc(u.Hostname()+user, func(r rune) bool { return r <= ' ' || r == 0x7f }):
		return bad("a name has a space or a control character")
	}
	t := Target{dest: (&url.URL{Scheme: "ssh", User: u.User, Host: u.Host}).String(), Host: u.Hostname()}
	if u.Path != "" && u.Path != "/" {
		if !forwardable(u.Path) {
			return bad("ssh can't forward that socket path")
		}
		t.socket = u.Path
	}
	return t, nil
}

// forwardable reports whether path can be a side of ssh's -L, which splits
// at colons, unescapes backslashes, and expands % and ${}.
func forwardable(path string) bool {
	return strings.HasPrefix(path, "/") && !strings.ContainsFunc(path, func(r rune) bool {
		return r < ' ' || r == 0x7f || strings.ContainsRune(`:\%$[]`, r)
	})
}

// Tunnel is a forwarded socket.
type Tunnel struct {
	// Socket is the socket on this machine.
	Socket string
	// Asked reports whether ssh connected only once it could ask the user
	// (for a password, say), so it probably can't connect again by itself.
	Asked bool

	target Target
	dir    string
	cancel context.CancelFunc
	done   chan struct{} // closed when the supervisor has ended its ssh
	once   sync.Once
}

// Open forwards target's server. Until it returns, ssh may ask questions
// on the terminal and write to stderr; after, it does neither. Canceling
// ctx ends an Open in progress, and has no effect later. Close the Tunnel
// to end it. If the process is killed, its ssh ends by itself (see start).
func Open(ctx context.Context, target Target, stderr io.Writer) (*Tunnel, error) {
	if target.socket == "" {
		path, err := find(ctx, target, stderr)
		if err != nil {
			return nil, err
		}
		target.socket = path
	}
	dir, err := makeDir()
	if err != nil {
		return nil, err
	}
	t := &Tunnel{Socket: filepath.Join(dir, "s"), target: target, dir: dir, done: make(chan struct{})}
	run, cancel := context.WithCancel(context.Background())
	t.cancel = cancel
	stop := context.AfterFunc(ctx, cancel)

	// First as every later one is started, so that where nothing needs
	// asking the first ssh, too, is out of reach of the terminal's signals.
	p, err := t.start(run, nil)
	if err != nil && run.Err() == nil {
		t.Asked = true
		p, err = t.start(run, stderr)
	}
	if !stop() || err != nil {
		cancel()
		if p != nil {
			<-p.done
		}
		os.RemoveAll(dir)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("ssh to %s: %w", target.Host, err)
	}
	go t.supervise(run, p)
	return t, nil
}

// Close ends ssh and removes the socket. It is safe to call more than once.
func (t *Tunnel) Close() {
	t.once.Do(func() {
		t.cancel()
		<-t.done
		os.RemoveAll(t.dir)
	})
}

// supervise starts ssh again each time it ends, until ctx ends.
func (t *Tunnel) supervise(ctx context.Context, p *process) {
	defer close(t.done)
	wait, up := restartMin, time.Now()
	for {
		if p != nil {
			<-p.done
			log.Printf("ssh to %s ended: %v", t.target.Host, p.err)
			if time.Since(up) >= restartStable {
				wait = restartMin
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(2*wait, restartMax)
		p = nil
		err := checkDir(t.dir)
		if err == nil {
			p, err = t.start(ctx, nil)
		}
		up = time.Now()
		if err != nil {
			log.Printf("ssh to %s: %v", t.target.Host, err)
		}
	}
}

// process is an ssh that has forwarded the socket.
type process struct {
	done chan struct{} // closed when it has ended
	err  error         // why; read after done
}

// options are for every ssh trex runs: nothing in the user's config may
// put a command, a forward or a fork in the way, and no connection is
// shared, so that a dead shared one can't hold trex up.
var options = []string{
	"-T", "-x", "-a",
	"-o", "ControlMaster=no", "-o", "ControlPath=none",
	"-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=3",
	"-o", "RemoteCommand=none", "-o", "PermitLocalCommand=no",
}

const readyMark = "trex-tunnel-ready"

// start starts an ssh that forwards the socket, and returns once it has.
//
// The ssh runs a cat on the other machine, reading a pipe that only this
// process holds: when trex ends, however it ends (SIGKILL too), the pipe
// closes, so the cat ends, and so does ssh. ssh runs the command only once
// the forward is listening (ExitOnForwardFailure), so the mark the command
// prints means the socket is ready.
//
// With stderr, ssh may ask on the terminal, and what it says goes to
// stderr until the socket is ready, then to the log. With nil it can't
// touch the terminal: it is in a session of its own.
func (t *Tunnel) start(ctx context.Context, stderr io.Writer) (*process, error) {
	ctx, cancel := context.WithCancel(ctx)
	args := append([]string{}, options...)
	if stderr == nil {
		args = append(args, "-o", "BatchMode=yes", "-o", "ConnectTimeout=15")
	}
	args = append(args,
		"-o", "ExitOnForwardFailure=yes", "-o", "StreamLocalBindUnlink=yes", "-o", "StreamLocalBindMask=0177",
		"-L", t.Socket+":"+t.target.socket,
		"--", t.target.dest, "echo "+readyMark+"; cat >/dev/null")
	cmd := command(ctx, args)
	if stderr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	}
	said := &stderrSink{out: stderr}
	cmd.Stderr = said
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	ready := make(chan struct{})
	cmd.Stdout = &markWriter{found: ready}
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, err
	}
	p := &process{done: make(chan struct{})}
	go func() {
		p.err = cmd.Wait()
		stdin.Close()
		cancel()
		close(p.done)
	}()
	var timeout <-chan time.Time
	if stderr == nil {
		timer := time.NewTimer(readyTimeout)
		defer timer.Stop()
		timeout = timer.C
	}
	select {
	case <-ready:
		said.quiet()
		return p, nil
	case <-timeout:
		cancel()
		<-p.done
		return nil, fmt.Errorf("not connected after %v", readyTimeout)
	case <-p.done:
		if last := said.lastLine(); last != "" {
			return nil, errors.New(last)
		}
		return nil, fmt.Errorf("ended early: %v", p.err)
	}
}

// command is an ssh with args that SIGTERM ends when ctx does, or SIGKILL
// after killDelay.
func command(ctx context.Context, args []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "ssh", args...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = killDelay
	return cmd
}

const findMark = "trex-socket:"

// findScript prints the first of a Rex server's default sockets that
// exists. It looks rather than asking rex, which often isn't on the PATH
// of a shell that isn't interactive. One line, without single quotes, so
// that any login shell can pass it on to sh.
const findScript = `for s in "$XDG_RUNTIME_DIR/rex/server.sock" "/run/user/$(id -u)/rex/server.sock" ` +
	`"$HOME/Library/Application Support/rex/server.sock"; do ` +
	`if [ -S "$s" ]; then echo "` + findMark + `$s"; exit 0; fi; done; echo "` + findMark + `"`

// find asks target's machine where its server's socket is.
func find(ctx context.Context, target Target, stderr io.Writer) (string, error) {
	cmd := command(ctx, append(append([]string{}, options...), "--", target.dest, "sh -c '"+findScript+"'"))
	cmd.Stderr = stderr
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "", fmt.Errorf("ssh to %s: %w", target.Host, err)
	}
	sc := bufio.NewScanner(&out)
	for sc.Scan() { // past whatever the shell's startup files print
		path, ok := strings.CutPrefix(strings.TrimSuffix(sc.Text(), "\r"), findMark)
		switch {
		case !ok:
		case path == "":
			return "", fmt.Errorf("no Rex server is running on %s (or name its socket: ssh://HOST/PATH)", target.Host)
		case !forwardable(path):
			return "", fmt.Errorf("ssh can't forward the Rex server's socket on %s: %q", target.Host, path)
		default:
			return path, nil
		}
	}
	return "", fmt.Errorf("couldn't look for a Rex server on %s: no answer from its shell", target.Host)
}

// makeDir makes the directory, private to the user, that the socket is in:
// in the first of these whose path ssh can forward and a socket's name
// can hold.
func makeDir() (string, error) {
	err := errors.New("none is usable")
	for _, base := range []string{os.Getenv("XDG_RUNTIME_DIR"), os.TempDir(), "/tmp"} {
		// MkdirTemp adds at most 10 digits.
		if !forwardable(base) || len(filepath.Join(base, "trex-0123456789", "s")) > maxSocketPath {
			continue
		}
		var dir string
		if dir, err = os.MkdirTemp(base, "trex-"); err == nil { // mode 0700
			return dir, nil
		}
	}
	return "", fmt.Errorf("no directory for the ssh tunnel's socket: %w", err)
}

// checkDir makes dir again if something that cleans up old temporary files
// removed it, and refuses one that isn't the user's alone.
func checkDir(dir string) error {
	if err := os.Mkdir(dir, 0o700); err == nil || !errors.Is(err, os.ErrExist) {
		return err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !fi.IsDir() || fi.Mode().Perm() != 0o700 || !ok || int(st.Uid) != os.Getuid() {
		return fmt.Errorf("%s isn't private anymore", dir)
	}
	return nil
}

// markWriter closes found when a line of what is written is readyMark.
type markWriter struct {
	found chan struct{}
	line  []byte
	over  bool
}

func (w *markWriter) Write(p []byte) (int, error) {
	for _, b := range p {
		switch {
		case w.over:
		case b == '\n':
			if string(bytes.TrimSuffix(w.line, []byte("\r"))) == readyMark {
				w.over = true
				close(w.found)
			}
			w.line = w.line[:0]
		case len(w.line) <= len(readyMark)+1: // longer: no match anyway
			w.line = append(w.line, b)
		}
	}
	return len(p), nil
}

// stderrSink is ssh's stderr: passed on to out, if any, until quiet, and
// logged otherwise.
type stderrSink struct {
	mu   sync.Mutex
	out  io.Writer
	last string
}

func (s *stderrSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.out != nil {
		s.out.Write(p)
	} else {
		log.Printf("ssh: %q", p)
	}
	if t := strings.TrimSpace(string(p)); t != "" {
		s.last = t[strings.LastIndexByte(t, '\n')+1:]
	}
	return len(p), nil
}

func (s *stderrSink) quiet() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.out = nil
}

func (s *stderrSink) lastLine() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.last
}
