// Package tunnel forwards a Rex server's unix socket on another machine to
// one on this machine, over ssh, and keeps it forwarded: the ssh that
// forwards it is started again whenever it ends.
package tunnel

import (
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
	// authWait is the wait after ssh was refused for want of an answer
	// only the user could give. Long, so that a host that counts failed
	// logins doesn't shut the user out.
	authWait = 5 * time.Minute
	// checkEvery is how often the socket is checked to be there still.
	checkEvery = 10 * time.Second
	// forwardTimeout bounds asking the connected ssh for the forward.
	forwardTimeout = 10 * time.Second
)

// maxSocketPath is the longest socket path trex makes: a sockaddr_un's
// (macOS's, the shorter) with its NUL, less the suffix of up to 17 bytes
// some versions of ssh add to a socket's name while making it.
const maxSocketPath = 103 - 17

// Target is what an ssh:// address names.
type Target struct {
	user, port string // "" for ssh's own choice
	// Host is the machine's name, as ssh takes it.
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
	case strings.ContainsAny(u.Hostname()+user, "'\"`$\\;&<>|(){}*?!#~"):
		// The user's ssh config may put it in a shell command (%h, %r).
		return bad("a name has a character that is special to a shell")
	}
	t := Target{user: user, port: u.Port(), Host: u.Hostname()}
	if u.Path != "" && u.Path != "/" {
		if !forwardable(u.Path) {
			return bad("ssh can't forward that socket path, or it is too long")
		}
		t.socket = u.Path
	}
	return t, nil
}

// forwardable reports whether path can be a side of ssh's -L, which splits
// at colons, unescapes backslashes, and expands % and ${}, and holds both
// sides to this machine's limit on a socket's path (macOS's 103 here).
func forwardable(path string) bool {
	return len(path) <= 103 && strings.HasPrefix(path, "/") && !strings.ContainsFunc(path, func(r rune) bool {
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
// on the terminal and write to stderr, unless stderr is nil: then it fails
// where it would have to ask. After, it does neither. Canceling
// ctx ends an Open in progress, and has no effect later. Close the Tunnel
// to end it. If the process is killed, its ssh ends by itself (see start).
func Open(ctx context.Context, target Target, stderr io.Writer) (*Tunnel, error) {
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
	if errors.Is(err, errAuth) && stderr != nil && run.Err() == nil {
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
			t.watch(p)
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
			log.Printf("ssh to %s: %q", t.target.Host, err) // it may quote the other machine
		}
		if errors.Is(err, errAuth) {
			wait = authWait
		} else if wait > restartMax {
			wait = restartMin
		}
	}
}

// watch waits for p to end, and ends it if its socket is gone (a cleaner
// of old temporary files, say): its connections would go on, but nothing
// new could connect.
func (t *Tunnel) watch(p *process) {
	tick := time.NewTicker(checkEvery)
	defer tick.Stop()
	for {
		select {
		case <-p.done:
			return
		case <-tick.C:
			if _, err := os.Lstat(t.Socket); errors.Is(err, os.ErrNotExist) {
				log.Printf("ssh to %s: the tunnel's socket is gone", t.target.Host)
				p.cancel()
			}
		}
	}
}

// process is an ssh that has forwarded the socket.
type process struct {
	cancel context.CancelFunc // ends it
	done   chan struct{}      // closed when it has ended
	err    error              // why; read after done
}

// errAuth is start's error when ssh was refused for want of something it
// could have asked the user for: a password, a passphrase, a host key.
var errAuth = errors.New("ssh would have to ask")

// authFailures are what ssh, or the ssh of a jump host, says then.
var authFailures = []string{"Permission denied", "Host key verification failed", "Too many authentication failures"}

// mark begins the line the remote command prints once connected; the
// server's socket follows it.
const mark = "trex-socket:"

// findScript prints the mark and the first of a Rex server's default
// sockets that exists, if any. It looks rather than asking rex, which
// often isn't on the PATH of a shell that isn't interactive.
const findScript = `p=; for s in "$XDG_RUNTIME_DIR/rex/server.sock" "/run/user/$(id -u)/rex/server.sock" ` +
	`"$HOME/Library/Application Support/rex/server.sock"; do ` +
	`if [ -S "$s" ]; then p=$s; break; fi; done; echo "` + mark + `$p"`

// script is the remote command. It is one line, with nothing that any
// login shell treats specially inside single quotes. Its first echo ends
// a line that the shell's startup files may have left open.
func (t Target) script() string {
	find := findScript
	if t.socket != "" {
		find = "echo " + mark
	}
	return "sh -c 'echo; " + find + "; exec cat >/dev/null'"
}

// options are for every ssh that connects. They keep the user's config
// from adding forwards (which may be taken, or be another ssh's), a
// command, a fork or a shared connection.
var options = []string{
	"-T", "-x", "-a",
	"-o", "ClearAllForwardings=yes", "-o", "Tunnel=no",
	"-o", "ControlMaster=yes", "-o", "ControlPersist=no",
	"-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=3", "-o", "ConnectTimeout=15",
	"-o", "RemoteCommand=none", "-o", "PermitLocalCommand=no",
	"-o", "ExitOnForwardFailure=no", "-o", "StreamLocalBindUnlink=yes", "-o", "StreamLocalBindMask=0177",
}

// newOptions do the same, for the settings OpenSSH has had since 8.7. An
// older ssh refuses them, so it is asked first, once.
var newOptions = []string{"-o", "ForkAfterAuthentication=no", "-o", "SessionType=default", "-o", "StdinNull=no"}

func sshOptions(ctx context.Context) []string {
	opts := append([]string{}, options...)
	probe := append([]string{"-F", "/dev/null", "-G"}, newOptions...)
	if command(ctx, append(probe, "--", "localhost")).Run() == nil {
		opts = append(opts, newOptions...)
	}
	return opts
}

// start starts an ssh that forwards the socket, and returns once it has.
//
// The ssh is a private control master without forwards, which is asked
// for trex's once it has connected, since ssh can't be told to ignore the
// config's forwards and not trex's own.
//
// It runs a cat on the other machine, reading a pipe that only this
// process holds: when trex ends, however it ends (SIGKILL too), the pipe
// closes, so the cat ends, and so does ssh.
//
// With stderr, ssh may ask on the terminal, and what it says goes to
// stderr until the socket is ready, then to the log. With nil it can't
// touch the terminal: it is in a session of its own.
func (t *Tunnel) start(ctx context.Context, stderr io.Writer) (*process, error) {
	ctx, cancel := context.WithCancel(ctx)
	control := filepath.Join(t.dir, "c")
	os.Remove(control) // a killed ssh leaves them
	os.Remove(t.Socket)
	args := append(sshOptions(ctx), "-o", "ControlPath="+control)
	if t.target.user != "" {
		args = append(args, "-l", t.target.user)
	}
	if t.target.port != "" {
		args = append(args, "-p", t.target.port)
	}
	batch := stderr == nil
	if batch {
		args = append(args, "-o", "BatchMode=yes")
	}
	cmd := command(ctx, append(args, "--", t.target.Host, t.target.script()))
	if batch {
		// Its own process group too, so that a ProxyCommand or the ssh of
		// a ProxyJump, which ssh leaves behind, can be ended with it.
		// BatchMode doesn't reach those: they mustn't open a dialog.
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
		cmd.Env = append(os.Environ(), "SSH_ASKPASS_REQUIRE=never")
	}
	said := &stderrSink{out: stderr}
	cmd.Stderr = said
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	found := make(chan string, 1)
	cmd.Stdout = &markWriter{found: found}
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, err
	}
	p := &process{cancel: cancel, done: make(chan struct{})}
	go func() {
		p.err = cmd.Wait()
		if batch {
			syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		stdin.Close()
		cancel()
		close(p.done)
	}()
	fail := func(err error) (*process, error) {
		cancel()
		<-p.done
		return nil, err
	}
	var timeout <-chan time.Time
	if batch {
		timer := time.NewTimer(readyTimeout)
		defer timer.Stop()
		timeout = timer.C
	}
	select {
	case path := <-found:
		if t.target.socket == "" {
			switch {
			case path == "":
				return fail(errors.New("no Rex server is running there (or name its socket: ssh://HOST/SOCKET)"))
			case !forwardable(path):
				return fail(fmt.Errorf("ssh can't forward the Rex server's socket %q", path))
			}
			t.target.socket = path
		}
		said.quiet()
		if err := t.forward(ctx, control); err != nil {
			return fail(err)
		}
		return p, nil
	case <-timeout:
		return fail(fmt.Errorf("not connected after %v", readyTimeout))
	case <-p.done:
		return nil, said.failure(p.err)
	}
}

// forward asks the ssh whose control socket is control to forward the
// socket.
func (t *Tunnel) forward(ctx context.Context, control string) error {
	ctx, cancel := context.WithTimeout(ctx, forwardTimeout)
	defer cancel()
	out, err := command(ctx, []string{"-F", "/dev/null", "-o", "ControlPath=" + control,
		"-O", "forward", "-L", t.Socket + ":" + t.target.socket, "--", "trex"}).CombinedOutput()
	if err != nil {
		return fmt.Errorf("forwarding the socket: %v: %s", err, bytes.TrimSpace(out))
	}
	return nil
}

// command is an ssh with args that SIGTERM ends when ctx does, or SIGKILL
// after killDelay.
func command(ctx context.Context, args []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "ssh", args...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = killDelay
	return cmd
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

// markWriter sends found what follows the mark on the first line that
// begins with it.
type markWriter struct {
	found chan string
	line  []byte
	over  bool
}

func (w *markWriter) Write(p []byte) (int, error) {
	for _, b := range p {
		switch {
		case w.over:
		case b == '\n':
			if path, ok := strings.CutPrefix(strings.TrimSuffix(string(w.line), "\r"), mark); ok {
				w.over = true
				w.found <- path
			}
			w.line = w.line[:0]
		case len(w.line) < 4096: // no path is longer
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
	said []byte // the first of it
}

func (s *stderrSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	out := s.out
	if room := 8192 - len(s.said); room > 0 {
		s.said = append(s.said, p[:min(room, len(p))]...)
	}
	s.mu.Unlock()
	// Not under mu: the terminal may have stopped reading.
	if out != nil {
		out.Write(p)
	} else {
		log.Printf("ssh: %q", p)
	}
	return len(p), nil
}

func (s *stderrSink) quiet() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.out = nil
}

// failure is the error for an ssh that ended, with ended, before it had
// connected: the last line it said, if any.
func (s *stderrSink) failure(ended error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	said := strings.TrimSpace(string(s.said))
	last := strings.TrimSpace(said[strings.LastIndexByte(said, '\n')+1:])
	if last == "" {
		last = fmt.Sprintf("ended early: %v", ended)
	}
	for _, f := range authFailures {
		if strings.Contains(said, f) {
			return authError(last)
		}
	}
	return errors.New(last)
}

// authError is an errAuth that says what ssh did.
type authError string

func (e authError) Error() string        { return string(e) }
func (e authError) Is(target error) bool { return target == errAuth }
