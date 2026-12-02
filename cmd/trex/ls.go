package main

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/RESPRiT/trex/internal/hosts"
	"github.com/RESPRiT/trex/internal/rex"
	"github.com/RESPRiT/trex/internal/tunnel"
)

// lsTimeout is how long trex ls waits for the hosts, all at once.
const lsTimeout = 3 * time.Second

// remote is what trex ls found on a host: its sessions, or why it
// couldn't list them.
type remote struct {
	host     string // its label
	sessions []rex.SessionInfo
	err      error
	self     bool // it is the server trex ls is connected to
}

// errUnreachable is what trex ls says of a host that didn't answer in
// time, rather than the step it was on.
var errUnreachable = errors.New("no answer within 3s")

// listRemotes lists the sessions of each host in the host list of the
// server conn is connected to, all at once, within lsTimeout. ssh is never
// let ask for a password: it can't share the terminal with the others.
// A server too old to keep a host list has none.
func listRemotes(conn *rex.Conn) ([]remote, error) {
	ctx, cancel := context.WithTimeout(context.Background(), lsTimeout)
	defer cancel()
	list, err := hosts.List(ctx, conn)
	if apiErr := (*rex.APIError)(nil); errors.As(err, &apiErr) && apiErr.Code == "method_not_found" {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	self, _ := hosts.ServerID(ctx, conn)
	out := make([]remote, len(list))
	var wg sync.WaitGroup
	for i, h := range list {
		out[i].host = h.Label
		if self != "" && h.HostID == self {
			out[i].self = true
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i].sessions, out[i].self, out[i].err = listHost(ctx, h, self)
			if out[i].err != nil && ctx.Err() != nil {
				out[i].err = errUnreachable
			}
		}()
	}
	wg.Wait()
	return out, nil
}

// listHost lists h's sessions; self is set if h turns out to be the
// server whose host_id is self.
func listHost(ctx context.Context, h hosts.Host, self string) ([]rex.SessionInfo, bool, error) {
	srv, err := h.Server()
	if err != nil {
		return nil, false, err
	}
	conn, closeTunnel, err := srv.Connect(ctx, version, quietTunnel)
	if err != nil {
		return nil, false, err
	}
	defer closeTunnel()
	defer conn.Close()
	if id, _ := hosts.ServerID(ctx, conn); self != "" && id == self {
		return nil, true, nil
	}
	var res struct {
		Sessions []rex.SessionInfo `json:"sessions"`
	}
	err = conn.Call(ctx, "session.list", nil, &res)
	return res.Sessions, false, err
}

// quietTunnel is a hosts.OpenTunnel that never lets ssh ask.
func quietTunnel(ctx context.Context, target tunnel.Target) (string, func(), error) {
	t, err := tunnel.Open(ctx, target, nil)
	if err != nil {
		return "", nil, err
	}
	return t.Socket, t.Close, nil
}

// rows is trex ls's table: this server's sessions, then each host's, as
// LABEL@HOST, which trex attach takes, then a row for each host that
// couldn't be listed.
func rows(sessions []rex.SessionInfo, remotes []remote) [][2]string {
	var out [][2]string
	for _, s := range sessions {
		out = append(out, [2]string{s.Label, s.SessionID})
	}
	var failed [][2]string
	for _, r := range remotes {
		if r.err != nil {
			failed = append(failed, [2]string{"@" + r.host, "unreachable"})
		}
		for _, s := range r.sessions {
			out = append(out, [2]string{s.Label + "@" + r.host, s.SessionID})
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
	var res struct {
		Sessions []rex.SessionInfo `json:"sessions"`
	}
	if conn.Call(ctx, "session.list", nil, &res) != nil {
		return false
	}
	for _, x := range res.Sessions {
		if x.Label == s || x.SessionID == s {
			return true
		}
	}
	return false
}
