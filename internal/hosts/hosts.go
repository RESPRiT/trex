// Package hosts knows the Rex servers a user connects to: the host list,
// what a server address means, and how to connect to one.
package hosts

import (
	"context"

	"github.com/RESPRiT/trex/internal/rex"
)

// Host is another Rex server, by the label the user gave it.
type Host struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	// Endpoints are the addresses that reach it, in the order to try them,
	// each in a form ParseEndpoint takes.
	Endpoints []string `json:"endpoints"`
	// HostID is the host_id its server reported when it was added, if known.
	HostID string `json:"host_id"`
}

// Source is a list of hosts that may change.
type Source interface {
	// List returns the hosts, in the server's order: by label.
	List(ctx context.Context) ([]Host, error)
	// Changed receives a value after the list changes (one may stand for
	// several changes). It is closed when the source can't follow the list
	// any more.
	Changed() <-chan struct{}
	Close() error
}

// serverSource is the list a Rex server keeps, over a connection of its
// own, so that it doesn't depend on the server trex is attached to.
//
// TODO: it is the home's list only where the home is that server, as it is
// unless the user chose another (rex home set).
type serverSource struct {
	conn    *rex.Conn
	changed chan struct{}
}

// Open returns the host list of the Rex server at socket, this machine's.
func Open(ctx context.Context, socket, version string) (Source, error) {
	conn, err := dial(ctx, socket, version, dialTimeout)
	if err != nil {
		return nil, err
	}
	s := &serverSource{conn: conn, changed: make(chan struct{}, 1)}
	go s.follow(conn.Events)
	return s, nil
}

// follow reads the connection's events, which the connection waits for,
// until it ends. The server sends hosts_changed to every connection.
func (s *serverSource) follow(events <-chan rex.Event) {
	defer close(s.changed)
	for ev := range events {
		if ev.Type != "hosts_changed" {
			continue
		}
		select {
		case s.changed <- struct{}{}:
		default: // one is waiting already
		}
	}
}

func (s *serverSource) List(ctx context.Context) ([]Host, error) { return List(ctx, s.conn) }

// Caller is the part of *rex.Conn that List uses.
type Caller interface {
	Call(ctx context.Context, method string, payload, out any) error
}

// List is the host list of the server c is connected to, once.
func List(ctx context.Context, c Caller) ([]Host, error) {
	var res struct {
		Hosts []Host `json:"hosts"`
	}
	err := c.Call(ctx, "hosts.list", nil, &res)
	return res.Hosts, err
}

// ServerID is the host_id of the server c is connected to, which a Host's
// HostID is compared with.
func ServerID(ctx context.Context, c Caller) (string, error) {
	var res struct {
		HostID string `json:"host_id"`
	}
	err := c.Call(ctx, "server.status", nil, &res)
	return res.HostID, err
}

func (s *serverSource) Changed() <-chan struct{} { return s.changed }
func (s *serverSource) Close() error             { return s.conn.Close() }
