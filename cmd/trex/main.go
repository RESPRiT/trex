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
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/RESPRiT/trex/internal/client"
	"github.com/RESPRiT/trex/internal/keys"
	"github.com/RESPRiT/trex/internal/rex"
)

var version = "0.0.1-dev"

func usage() {
	fmt.Fprintf(os.Stderr, `usage: trex [flags] [command]

commands:
  attach [SESSION]   attach to a session (default: the first session)
  new [LABEL]        create a session and attach to it
  ls                 list sessions

flags:
`)
	flag.PrintDefaults()
}

func main() {
	socket := flag.String("S", rex.DefaultSocket(), "Rex server unix socket")
	prefix := flag.String("prefix", "ctrl+b", "prefix key for trex commands")
	truecolor := flag.Bool("truecolor", detectTruecolor(), "use 24-bit color")
	mouse := flag.Bool("mouse", true, "use the mouse, like tmux's mouse option (-mouse=false leaves it to the terminal)")
	title := flag.Bool("title", true, "set the terminal's title, like tmux's set-titles on (-title=false leaves it alone)")
	flag.Usage = usage
	flag.Parse()
	// Before any server call, so a bad prefix creates no session.
	if *prefix != "" {
		if _, err := keys.Parse(*prefix); err != nil {
			fatal(fmt.Errorf("prefix: %w", err))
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

	args := flag.Args()
	cmd := "attach"
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	conn, err := rex.Dial(ctx, *socket, version)
	cancel()
	if err != nil {
		fatal(err)
	}

	switch cmd {
	case "ls", "list":
		sessions, err := list(conn)
		if err != nil {
			fatal(err)
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "LABEL\tID")
		for _, s := range sessions {
			fmt.Fprintf(tw, "%s\t%s\n", s.Label, s.SessionID)
		}
		tw.Flush()
		conn.Close()
	case "attach", "a":
		target := ""
		if len(args) > 0 {
			target = args[0]
		}
		id, err := resolve(conn, target)
		if err != nil {
			fatal(err)
		}
		attach(conn, id, client.Options{Prefix: *prefix, Truecolor: *truecolor, Mouse: *mouse, Titles: *title})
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
		attach(conn, res.SessionID, client.Options{Prefix: *prefix, Truecolor: *truecolor, Mouse: *mouse, Titles: *title})
	default:
		usage()
		os.Exit(2)
	}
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
	opts.SignalStatus = signalStatus
	err := client.Attach(conn, id, os.Stdin, os.Stdout, opts)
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
	return "trex: " + err.Error(), true, 1
}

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
	fmt.Fprintln(os.Stderr, "trex:", err)
	os.Exit(1)
}
