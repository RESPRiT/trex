package hosts

import (
	"context"
	"errors"
	"sync"

	"github.com/RESPRiT/trex/internal/rex"
	"github.com/RESPRiT/trex/internal/tunnel"
)

// Sessions is the sessions of the server c is connected to.
func Sessions(ctx context.Context, c Caller) ([]rex.SessionInfo, error) {
	var res struct {
		Sessions []rex.SessionInfo `json:"sessions"`
	}
	err := c.Call(ctx, "session.list", nil, &res)
	return res.Sessions, err
}

// Listing is a host's sessions, or why they couldn't be listed.
type Listing struct {
	Host     string // its label
	Sessions []rex.SessionInfo
	Err      error
}

// ErrTimedOut is a Listing's Err when its host connected but didn't
// answer before ctx's deadline.
var ErrTimedOut = errors.New("no answer in time")

// ListAll lists the sessions of each host in the host list of the server
// c is connected to, all at once, until ctx's deadline, without letting
// ssh ask for anything: it can't share the terminal with the others. The
// listings are in the list's order, without the hosts that are that
// server (by the host_id in the list, or the one the host reports). A
// server too old to keep a host list has none.
func ListAll(ctx context.Context, c Caller, version string) ([]Listing, error) {
	list, err := List(ctx, c)
	if apiErr := (*rex.APIError)(nil); errors.As(err, &apiErr) && apiErr.Code == "method_not_found" {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	self, _ := ServerID(ctx, c)
	out := make([]Listing, len(list))
	skip := make([]bool, len(list))
	var wg sync.WaitGroup
	for i, h := range list {
		out[i].Host = h.Label
		if self != "" && h.HostID == self {
			skip[i] = true
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i].Sessions, skip[i], out[i].Err = listHost(ctx, h, self, version)
			if errors.Is(out[i].Err, context.DeadlineExceeded) {
				out[i].Err = ErrTimedOut
			}
		}()
	}
	wg.Wait()
	var kept []Listing
	for i, l := range out {
		if !skip[i] {
			kept = append(kept, l)
		}
	}
	return kept, nil
}

// listHost lists h's sessions; isSelf is set if h turns out to be the
// server whose host_id is self.
func listHost(ctx context.Context, h Host, self, version string) (sessions []rex.SessionInfo, isSelf bool, err error) {
	srv, err := h.Server()
	if err != nil {
		return nil, false, err
	}
	conn, closeTunnel, err := srv.Connect(ctx, version, QuietTunnel)
	if err != nil {
		return nil, false, err
	}
	defer closeTunnel()
	defer conn.Close()
	if id, _ := ServerID(ctx, conn); self != "" && id == self {
		return nil, true, nil
	}
	sessions, err = Sessions(ctx, conn)
	return sessions, false, err
}

// QuietTunnel is an OpenTunnel that never lets ssh ask.
func QuietTunnel(ctx context.Context, target tunnel.Target) (string, func(), error) {
	t, err := tunnel.Open(ctx, target, nil)
	if err != nil {
		return "", nil, err
	}
	return t.Socket, t.Close, nil
}

