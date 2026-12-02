package main

import (
	"context"
	"time"

	"github.com/RESPRiT/trex/internal/hosts"
	"github.com/RESPRiT/trex/internal/rex"
)

// lsTimeout is how long trex ls waits for the hosts, all at once, and
// trex for this machine's server when it looks up hosts or sessions there
// before connecting elsewhere.
const lsTimeout = 3 * time.Second

// rows is trex ls's table: this server's sessions, then each host's, as
// LABEL@HOST, which trex attach takes, then a row for each host that
// couldn't be listed.
func rows(sessions []rex.SessionInfo, listings []hosts.Listing) [][2]string {
	var out [][2]string
	for _, s := range sessions {
		out = append(out, [2]string{s.Label, s.SessionID})
	}
	var failed [][2]string
	for _, l := range listings {
		if l.Err != nil {
			failed = append(failed, [2]string{hosts.JoinTarget("", l.Host), "unreachable"})
		}
		for _, s := range l.Sessions {
			out = append(out, [2]string{hosts.JoinTarget(s.Label, l.Host), s.SessionID})
		}
	}
	return append(out, failed...)
}

// localSession reports whether this machine's server has a session with
// the label or ID s, which trex attach s means rather than a SESSION@HOST.
// A server that doesn't answer has none.
func localSession(s string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), lsTimeout)
	defer cancel()
	conn, err := rex.Dial(ctx, rex.DefaultSocket(), version)
	if err != nil {
		return false
	}
	defer conn.Close()
	sessions, err := hosts.Sessions(ctx, conn)
	return err == nil && exact(sessions, s) != ""
}

// exact is the ID of the session with the label or ID s, or "".
func exact(sessions []rex.SessionInfo, s string) string {
	for _, x := range sessions {
		if x.Label == s || x.SessionID == s {
			return x.SessionID
		}
	}
	return ""
}
