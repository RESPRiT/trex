package hosts

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/RESPRiT/trex/internal/tunnel"
)

// defaultPort is the port a Rex server listens on if its address doesn't
// say, besides https's own.
const defaultPort = "7297"

// Endpoint is one address of a Rex server. One of Socket, SSH and URLs is
// set.
type Endpoint struct {
	Text   string         // as written
	Socket string         // a unix socket's path
	SSH    *tunnel.Target // a server to reach over ssh
	URLs   []string       // http and https URLs, to try in order
	host   string         // the machine's name, "" for a socket
}

// ParseEndpoint reads a server address, in the forms rex -S takes: a
// socket's path, unix://PATH, ssh://[USER@]HOST[:PORT][/SOCKET],
// http[s]://HOST[:PORT][/PATH], HOST:PORT (https, then http) or HOST
// (https, then https and http on Rex's own port).
func ParseEndpoint(s string) (Endpoint, error) {
	e := Endpoint{Text: s}
	bad := func(why string) (Endpoint, error) {
		return Endpoint{}, fmt.Errorf("bad server address: %s", why)
	}
	scheme, _, hasScheme := strings.Cut(s, "://")
	switch {
	case s == "":
		return bad("it is empty")
	case tunnel.IsAddress(s):
		t, err := tunnel.Parse(s)
		if err != nil {
			return Endpoint{}, err
		}
		e.SSH, e.host = &t, t.Host
		return e, nil
	case hasScheme && scheme == "unix":
		u, err := url.Parse(s)
		if err != nil || u.Host != "" || u.Path == "" || u.RawQuery != "" || u.Fragment != "" {
			return bad("want unix:///PATH")
		}
		e.Socket = u.Path
		return e, nil
	case hasScheme && scheme != "http" && scheme != "https":
		return bad(fmt.Sprintf("unsupported scheme %q", scheme))
	case !hasScheme && strings.Contains(s, "/"):
		e.Socket = s
		return e, nil
	}
	raw := s
	if _, err := netip.ParseAddr(s); err == nil && strings.Contains(s, ":") {
		raw = "https://[" + strings.Replace(s, "%", "%25", 1) + "]"
	} else if !hasScheme {
		raw = "https://" + s
	}
	u, err := url.Parse(raw)
	switch {
	case err != nil || u.Hostname() == "": // url.Parse's error may quote a password
		return bad("not a host")
	case u.User != nil:
		return bad("only ssh:// takes a user")
	case u.RawQuery != "" || u.ForceQuery || u.Fragment != "":
		return bad("it has a query or a fragment")
	case strings.HasSuffix(u.Host, ":"):
		return bad("bad port")
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
			return bad("bad port")
		}
	}
	e.host = u.Hostname()
	base := strings.TrimRight(u.String(), "/")
	switch {
	case hasScheme:
		e.URLs = []string{base}
	case u.Port() != "":
		e.URLs = []string{base, at("http", u.Host)}
	default:
		hp := net.JoinHostPort(e.host, defaultPort)
		e.URLs = []string{base, at("https", hp), at("http", hp)}
	}
	return e, nil
}

// at is the URL of host, escaped (an IPv6 zone's % is).
func at(scheme, host string) string { return (&url.URL{Scheme: scheme, Host: host}).String() }

// Server is a Rex server to connect to.
type Server struct {
	// Name names it to the user: a host's label, else the host in its
	// address, "" for a socket.
	Name      string
	Endpoints []Endpoint // in the order to try them
	// unlisted is set if Name may have been meant as a label, but isn't
	// one, and listErr to why the host list couldn't be read, if so.
	unlisted bool
	listErr  error
}

// Resolve finds the server that s names, as -S is given: an address, or
// the label of a host in list, which is only called if s may be one. A
// name with a port or a / is always an address. One that is neither a
// label nor a socket in the working directory is a machine's name.
func Resolve(ctx context.Context, s string, list func(context.Context) ([]Host, error)) (Server, error) {
	if isAddress(s) {
		return address(s)
	}
	all, listErr := list(ctx)
	for _, h := range all {
		if strings.EqualFold(h.Label, s) {
			return h.Server()
		}
	}
	if fi, err := os.Stat(s); err == nil && fi.Mode()&os.ModeSocket != 0 {
		return Server{Endpoints: []Endpoint{{Text: s, Socket: s}}}, nil
	}
	srv, err := address(s)
	switch {
	case err == nil:
		srv.unlisted, srv.listErr = true, listErr
		return srv, nil
	case strings.Contains(s, "@"):
		return Server{}, err // without s, which may hold a password
	case listErr != nil:
		return Server{}, fmt.Errorf("can't read the host list: %w", listErr)
	}
	return Server{}, fmt.Errorf("no host is called %q", s)
}

// isAddress reports whether s can only be an address.
func isAddress(s string) bool {
	if s == "" || strings.Contains(s, "/") {
		return true
	}
	if _, err := netip.ParseAddr(s); err == nil {
		return true
	}
	_, port, err := net.SplitHostPort(s)
	if err != nil {
		return false
	}
	_, err = strconv.Atoi(port)
	return err == nil
}

func address(s string) (Server, error) {
	e, err := ParseEndpoint(s)
	if err != nil {
		return Server{}, err
	}
	return Server{Name: e.host, Endpoints: []Endpoint{e}}, nil
}

// Server is h to connect to, without the endpoints trex can't use. It
// fails if that leaves none.
func (h Host) Server() (Server, error) {
	srv := Server{Name: h.Label}
	var errs []error
	for _, text := range h.Endpoints {
		e, err := ParseEndpoint(text)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		srv.Endpoints = append(srv.Endpoints, e)
	}
	if len(srv.Endpoints) == 0 {
		if len(errs) == 0 {
			errs = append(errs, errors.New("it has no address"))
		}
		return Server{}, fmt.Errorf("host %s: %w", h.Label, join(errs))
	}
	return srv, nil
}
