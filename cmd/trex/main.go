// Command trex is a terminal client for Rex: it attaches to a Rex session
// from any terminal, the way tmux attach does.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"
	"unicode/utf8"

	"golang.org/x/term"

	"github.com/RESPRiT/trex/internal/client"
	"github.com/RESPRiT/trex/internal/hosts"
	"github.com/RESPRiT/trex/internal/options"
	"github.com/RESPRiT/trex/internal/render"
	"github.com/RESPRiT/trex/internal/rex"
	"github.com/RESPRiT/trex/internal/tunnel"
)

var version = "0.0.1-dev"

func usage() {
	fmt.Fprintf(os.Stderr, `usage: trex [flags] [command]

commands:
  attach [SESSION][@HOST]
                     attach to a session (default: the first session),
                     on HOST if given (a host's label or an address)
  new [LABEL]        create a session and attach to it
  ls [-l]            list sessions, and those of each host (see rex hosts);
                     -l, or -S, for one server's only

flags:
`)
	flag.PrintDefaults()
}

func main() {
	socket := flag.String("S", rex.DefaultSocket(), "Rex server: a host's label (see rex hosts), a unix socket, ssh://[USER@]HOST[:PORT][/SOCKET], http[s]://HOST[:PORT], HOST:PORT or HOST")
	prefix := flag.String("prefix", "C-b", "prefix key for trex commands, as set -g prefix (None for none)")
	truecolor := flag.Bool("truecolor", detectTruecolor(), "use 24-bit color")
	mouse := flag.Bool("mouse", true, "use the mouse, like tmux's mouse option (-mouse=false leaves it to the terminal)")
	title := flag.Bool("title", true, "set the terminal's title, like tmux's set-titles on (-title=false leaves it alone)")
	var files fileList
	flag.Var(&files, "f", "read this config file instead of the default ones (repeatable)")
	tmuxConf := flag.Bool("tmux-conf", true, "read tmux's config file before trex's (-tmux-conf=false: trex's only)")
	flag.Usage = usage
	flag.Parse()
	// -prefix given, even as its default, is applied as set -g prefix
	// (client.Options.Prefix); without it the prefix is the option's.
	prefixFlag := ""
	var mouseGiven, titleGiven, serverGiven bool
	flag.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "S":
			serverGiven = true
		case "prefix":
			prefixFlag = *prefix
		case "mouse":
			mouseGiven = true
		case "title":
			titleGiven = true
		}
	})
	// Before any server call, so a bad prefix creates no session.
	if prefixFlag != "" {
		if _, ok := options.KeyName(prefixFlag); !ok {
			fatal(fmt.Errorf("prefix: unknown key: %s", prefixFlag))
		}
	}

	if path := os.Getenv("TREX_LOG"); path != "" {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err == nil {
			log.SetOutput(f)
		}
	} else {
		log.SetOutput(io.Discard)
	}

	server, err := hosts.Resolve(context.Background(), *socket, listHosts)
	if err != nil {
		fatal(err)
	}

	args := flag.Args()
	cmd := "attach"
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	target := "" // attach's
	if (cmd == "attach" || cmd == "a") && len(args) > 0 {
		target = args[0]
	}
	// SESSION@HOST, unless -S chose the server, or a session here has
	// that label.
	if session, host, ok := hosts.SplitTarget(target); ok && !serverGiven && !localSession(target) {
		if server, err = hosts.Resolve(context.Background(), host, listHosts); err != nil {
			fatal(err)
		}
		target = session
	}
	client.SetServerHost(server.Name) // before the config, whose %if may read it
	// The config files, read and parsed before connecting: a -f file that
	// doesn't exist ends trex here.
	var cfg *client.Config
	if attaches(cmd) {
		paths := []client.ConfigPath(files)
		if len(files) == 0 {
			paths = defaultConfigFiles(os.Getenv("HOME"), os.Getenv("XDG_CONFIG_HOME"), *tmuxConf, exists)
		}
		var err error
		if cfg, err = client.LoadConfig(paths); err != nil {
			fatal(fmt.Errorf("config: %w", err))
		}
	}
	opts := client.Options{Prefix: prefixFlag, Truecolor: *truecolor, Mouse: *mouse, Titles: *title,
		MouseGiven: mouseGiven, TitleGiven: titleGiven, Config: cfg}

	conn, err := connect(server)
	defer func() { closeTunnel() }()
	if err != nil {
		fatal(err)
	}
	// Before any call that attaches or creates, so a refused "new"
	// creates no session, as tmux's refused new-session creates none.
	if block := os.Getenv("REX_BLOCK"); attaches(cmd) && block != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err := nested(ctx, conn, block)
		cancel()
		if err != nil {
			fatal(err)
		}
	}

	switch cmd {
	case "ls", "list":
		localOnly := serverGiven
		for _, a := range args {
			if a != "-l" {
				closeTunnel()
				usage()
				os.Exit(2)
			}
			localOnly = true
		}
		sessions, err := list(conn)
		if err != nil {
			fatal(err)
		}
		var remotes []remote
		var listErr error
		if !localOnly {
			remotes, listErr = listRemotes(conn)
		}
		conn.Close()
		closeTunnel() // before a write that a closed pipe may end trex at
		printTable(os.Stdout, rows(sessions, remotes))
		if listErr != nil {
			fmt.Fprintf(os.Stderr, "trex: can't read the host list: %s\n", safeText(listErr.Error()))
		}
		for _, r := range remotes {
			if r.err != nil {
				fmt.Fprintf(os.Stderr, "trex: %s: %s\n", safeText(r.host), safeText(r.err.Error()))
			}
		}
	case "attach", "a":
		id, err := resolve(conn, target)
		if err != nil {
			fatal(err)
		}
		attach(conn, id, opts)
	case "new":
		payload := map[string]any{
			"initial_windows": []any{map[string]any{"layout": map[string]any{"block": map[string]any{"flavor": "com.superlogical.terminal.shell"}}}},
		}
		if len(args) > 0 {
			payload["label"] = args[0]
		}
		var res struct {
			SessionID string `json:"session_id"`
		}
		if err := conn.Call(context.Background(), "session.create", payload, &res); err != nil {
			fatal(err)
		}
		attach(conn, res.SessionID, opts)
	default:
		closeTunnel()
		usage()
		os.Exit(2)
	}
}

// closeTunnel ends the ssh tunnel, if there is one. Everything that exits
// calls it first; if trex is killed, the tunnel ends by itself.
var closeTunnel = func() {}

// releaseSignals stops connect's watch for stop signals: client.Attach
// has its own.
var releaseSignals = func() {}

// listHosts is the host list of this machine's server.
func listHosts(ctx context.Context) ([]hosts.Host, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	src, err := hosts.Open(ctx, rex.DefaultSocket(), version)
	if err != nil {
		return nil, err
	}
	defer src.Close()
	return src.List(ctx)
}

// connect connects to server. Until releaseSignals, a stop signal ends
// trex, closing the tunnel; a second one, or two seconds, ends it whatever
// it is stuck on.
func connect(server hosts.Server) (*rex.Conn, error) {
	sigs := make(chan os.Signal, 1)
	for _, sig := range []os.Signal{syscall.SIGHUP, syscall.SIGTERM, syscall.SIGINT} {
		if !signal.Ignored(sig) {
			signal.Notify(sigs, sig)
		}
	}
	releaseSignals = func() { signal.Stop(sigs) }
	// An ssh ended while it asks for a password may leave echo off.
	stdin := int(os.Stdin.Fd())
	state, stateErr := term.GetState(stdin)
	restore := func() {
		if stateErr == nil {
			term.Restore(stdin, state)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	connected := make(chan struct{})
	go func() {
		sig := <-sigs
		signal.Stop(sigs)
		status := 1
		if s, ok := sig.(syscall.Signal); ok {
			status = 128 + int(s)
		}
		time.AfterFunc(2*time.Second, func() {
			restore()
			os.Exit(status)
		})
		cancel()
		<-connected
		closeTunnel()
		restore()
		os.Exit(status)
	}()
	conn, closeIt, err := server.Connect(ctx, version, openTunnel)
	closeTunnel = closeIt
	close(connected)
	if ctx.Err() != nil {
		select {} // the signal's goroutine exits
	}
	return conn, err
}

// openTunnel is a hosts.OpenTunnel that lets ssh ask on the terminal.
func openTunnel(ctx context.Context, target tunnel.Target) (string, func(), error) {
	t, err := tunnel.Open(ctx, target, os.Stderr)
	if err != nil {
		return "", nil, err
	}
	if t.Asked {
		fmt.Fprintf(os.Stderr, "trex: ssh can't connect to %s without asking you, so trex can't reconnect if the connection drops\n", safeText(target.Host))
	}
	return t.Socket, t.Close, nil
}

// attaches reports whether cmd attaches to a session, taking over the
// terminal.
func attaches(cmd string) bool {
	return cmd == "attach" || cmd == "a" || cmd == "new"
}

// errNested is trex's refusal to attach from inside a pane of the server
// it connects to, worded as tmux 3.8's refusal inside one of its own
// panes ("sessions should be nested with care, unset $TMUX to force", on
// stderr, exit status 1; measured).
var errNested = errors.New("sessions should be nested with care, unset $REX_BLOCK to force")

// caller is the part of *rex.Conn that nested uses.
type caller interface {
	Call(ctx context.Context, method string, payload, out any) error
}

// nested is errNested if block, trex's $REX_BLOCK, is a block of the
// server c is connected to: trex is running in one of its panes. Rex
// sets $REX_BLOCK (the pane's block ID) in each pane, as tmux sets $TMUX;
// the caller skips an empty one, as tmux does an empty $TMUX. As in tmux,
// any pane of that server is refused, whichever session holds it (the
// pane's own session would draw trex inside itself, without end); a block
// the server doesn't know (a pane of another server, or a variable left
// over) is not.
//
// The lookup is one target.resolve with kinds ["session"] and the block's
// full ID as the query, which the server answers by searching every
// session for the block: status "resolved" (the session holding it) if
// it is open there, "not_found" if not; an unknown status counts as
// not_found, as the API says to treat it. If the lookup fails, or answers
// "ambiguous" or not one result, trex can't tell, and refuses (fails
// closed), saying why.
func nested(ctx context.Context, c caller, block string) error {
	var res struct {
		Results []struct {
			Status string `json:"status"`
		} `json:"results"`
	}
	err := c.Call(ctx, "target.resolve", map[string]any{"kinds": []string{"session"}, "queries": []string{block}}, &res)
	switch {
	case err != nil:
		return fmt.Errorf("%w (couldn't look up $REX_BLOCK on the server: %v)", errNested, err)
	case len(res.Results) != 1:
		return fmt.Errorf("%w (couldn't look up $REX_BLOCK on the server: %d results)", errNested, len(res.Results))
	}
	switch res.Results[0].Status {
	case "resolved":
		return errNested
	case "ambiguous":
		return fmt.Errorf("%w (couldn't look up $REX_BLOCK on the server: ambiguous)", errNested)
	}
	return nil
}

// exitedStatus is trex's exit status when the session ended under it,
// as tmux exits 0 when its last window closes.
const exitedStatus = 0

// signalStatus is trex's exit status when a stop signal ended it,
// whether through Attach's return or its own exit (client.Options). A
// SIGTERM or SIGINT exits with 128 plus the signal's number, as the shell
// reports a process the signal killed. A SIGHUP is a detach, as in tmux.
func signalStatus(sig os.Signal) int {
	switch sig {
	case syscall.SIGHUP:
		return 0
	case syscall.SIGTERM:
		return 128 + 15
	case syscall.SIGINT:
		return 128 + 2
	}
	return 1
}

// attach runs the client. Attach closes conn once it has attached, so
// conn isn't closed again here: a second Close would wait on the first.
// On an error, trex exits, which closes it.
func attach(conn *rex.Conn, id string, opts client.Options) {
	opts.SignalStatus = func(sig os.Signal) int { // a forced exit's last step
		closeTunnel()
		return signalStatus(sig)
	}
	releaseSignals()
	err := client.Attach(conn, id, os.Stdin, os.Stdout, opts)
	closeTunnel()
	line, toStderr, status := attachResult(err)
	w := os.Stdout
	if toStderr {
		w = os.Stderr
	}
	if line != "" {
		fmt.Fprintln(w, line) // after a SIGHUP, the terminal may be gone: ignore the error
	}
	os.Exit(status)
}

// attachResult is what trex says ("" for nothing), whether on stderr,
// and its exit status, for what client.Attach returned.
func attachResult(err error) (line string, toStderr bool, status int) {
	var sig *client.SignalError
	switch {
	case err == nil:
		return "[detached]", false, 0
	case errors.Is(err, client.ErrExited):
		return "[exited]", false, exitedStatus
	case errors.As(err, &sig):
		switch sig.Signal {
		case syscall.SIGHUP:
			return "[detached]", false, signalStatus(sig.Signal)
		case syscall.SIGTERM, syscall.SIGINT:
			return "", false, signalStatus(sig.Signal)
		}
	}
	return "trex: " + safeText(err.Error()), true, 1
}

// printSessions writes trex ls's table of sessions to w.
func printSessions(w io.Writer, sessions []rex.SessionInfo) {
	printTable(w, rows(sessions, nil))
}

// printTable writes trex ls's table, of rows of label and ID, to w.
func printTable(w io.Writer, rows [][2]string) {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "LABEL\tID")
	for _, r := range rows {
		fmt.Fprintf(tw, "%s\t%s\n", safeText(r[0]), safeText(r[1]))
	}
	tw.Flush()
}

// safeText is text from the server, or from other clients through it (a
// session's label, an error message), made safe to print to the
// terminal outside the TUI: without control characters, bidirectional
// controls or the rest of what render.TitleText drops, so a label can't
// reorder the rest of its line, say. TitleText keeps at most
// render.MaxTitle bytes; safeText filters s in pieces of at most that
// many, cut at code points, so nothing is cut short. (A joiner at the
// start of a piece, or a flag's tags split from their flag, are dropped
// at a piece's edge, a loss that only text that long can see.) A tab,
// line break or carriage return (or CR LF) becomes a space first, so a
// message of several lines reads as words, not run together.
func safeText(s string) string {
	s = spaces.Replace(s)
	if len(s) <= render.MaxTitle {
		return render.TitleText(s)
	}
	var b strings.Builder
	for len(s) > 0 {
		n := min(len(s), render.MaxTitle)
		for n < len(s) && n > 0 && !utf8.RuneStart(s[n]) {
			n--
		}
		if n == 0 {
			n = min(len(s), render.MaxTitle) // no code point starts here: invalid bytes, dropped anyway
		}
		b.WriteString(render.TitleText(s[:n]))
		s = s[n:]
	}
	return b.String()
}

// spaces turns the whitespace controls safeText would drop into spaces.
var spaces = strings.NewReplacer("\r\n", " ", "\t", " ", "\n", " ", "\r", " ")

func list(conn *rex.Conn) ([]rex.SessionInfo, error) {
	var res struct {
		Sessions []rex.SessionInfo `json:"sessions"`
	}
	err := conn.Call(context.Background(), "session.list", nil, &res)
	return res.Sessions, err
}

// resolve finds a session by label, ID, or ID suffix. An empty target picks
// the first session.
func resolve(conn *rex.Conn, target string) (string, error) {
	sessions, err := list(conn)
	if err != nil {
		return "", err
	}
	if len(sessions) == 0 {
		return "", fmt.Errorf("no sessions; create one with: trex new")
	}
	if target == "" {
		return sessions[0].SessionID, nil
	}
	var matches []rex.SessionInfo
	for _, s := range sessions {
		if s.Label == target || s.SessionID == target {
			return s.SessionID, nil
		}
		if strings.HasSuffix(s.SessionID, target) || strings.HasPrefix(s.Label, target) {
			matches = append(matches, s)
		}
	}
	switch len(matches) {
	case 0:
		return "", fmt.Errorf("no session matches %q", target)
	case 1:
		return matches[0].SessionID, nil
	}
	return "", fmt.Errorf("%q matches %d sessions", target, len(matches))
}

// fileList is -f: config files, in order, each required.
type fileList []client.ConfigPath

func (l *fileList) String() string {
	var ps []string
	for _, p := range *l {
		ps = append(ps, p.Path)
	}
	return strings.Join(ps, ",")
}

func (l *fileList) Set(path string) error {
	*l = append(*l, client.ConfigPath{Path: path, Required: true})
	return nil
}

// defaultConfigFiles are the config files read without -f, in order:
// tmux's (tmuxConfigFile; unless -tmux-conf=false), then trex's own,
// $XDG_CONFIG_HOME/trex/trex.conf or ~/.config/trex/trex.conf. Never the
// system's tmux file. A default file that doesn't exist is passed over.
func defaultConfigFiles(home, xdg string, tmuxConf bool, exists func(string) bool) []client.ConfigPath {
	var paths []client.ConfigPath
	if tmuxConf {
		for _, p := range tmuxConfigFiles(home, xdg, exists) {
			paths = append(paths, client.ConfigPath{Path: p})
		}
	}
	if xdg == "" && home != "" {
		xdg = filepath.Join(home, ".config")
	}
	if xdg != "" {
		paths = append(paths, client.ConfigPath{Path: filepath.Join(xdg, "trex", "trex.conf")})
	}
	return paths
}

// tmuxConfigFiles is which of tmux's config files trex reads: every one
// that exists of ~/.tmux.conf, $XDG_CONFIG_HOME/tmux/tmux.conf and
// ~/.config/tmux/tmux.conf, in that order, as tmux 3.8 reads them
// (measured), a file reached by two of them (named twice, or through a
// symbolic link) read once. Never the system's file.
func tmuxConfigFiles(home, xdg string, exists func(string) bool) []string {
	var cands []string
	if home != "" {
		cands = append(cands, filepath.Join(home, ".tmux.conf"))
	}
	if xdg != "" {
		cands = append(cands, filepath.Join(xdg, "tmux", "tmux.conf"))
	}
	if home != "" {
		cands = append(cands, filepath.Join(home, ".config", "tmux", "tmux.conf"))
	}
	var out []string
	for _, p := range cands {
		if p = filepath.Clean(p); exists(p) && !slices.ContainsFunc(out, func(q string) bool { return q == p || sameFile(q, p) }) {
			out = append(out, p)
		}
	}
	return out
}

// sameFile reports whether paths a and b are the same file, links
// followed.
func sameFile(a, b string) bool {
	sa, err := os.Stat(a)
	if err != nil {
		return false
	}
	sb, err := os.Stat(b)
	return err == nil && os.SameFile(sa, sb)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func detectTruecolor() bool {
	ct := os.Getenv("COLORTERM")
	if ct == "truecolor" || ct == "24bit" {
		return true
	}
	t := os.Getenv("TERM")
	for _, s := range []string{"ghostty", "kitty", "wezterm", "alacritty", "direct", "rex"} {
		if strings.Contains(t, s) {
			return true
		}
	}
	return false
}

func fatal(err error) {
	closeTunnel()
	fmt.Fprintln(os.Stderr, "trex:", safeText(err.Error()))
	os.Exit(1)
}
